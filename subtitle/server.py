"""SRVOR CPU 同步硬字幕边车 HTTP 服务（FastAPI，默认监听 127.0.0.1:29196）。"""

from __future__ import annotations

import asyncio
import base64
import logging
import os
import shutil
import subprocess
import tempfile
import time
from contextlib import asynccontextmanager
from typing import List, Optional

from fastapi import FastAPI, File, Form, HTTPException, Query, UploadFile
from fastapi.responses import JSONResponse, Response

from asr import ASREngine, Cue, extract_audio_wav
from lipsync import LipSyncEngine
from media_analyzer import analyze_media
from mtv_composer import compose_mtv, extract_lyrics_from_audio
from postprocess import refine_and_translate, split_cues
from renderer import build_ass, burn_hard_subtitles, probe_video
from whitemodel import ALLOWED_MODES, WhiteModelEngine, generate_whitemodel_video

logging.basicConfig(level=logging.INFO, format="[%(asctime)s] [%(levelname)s] %(message)s")
logger = logging.getLogger("srvor-subtitle")

TMP_BASE = os.getenv("SUBTITLE_TMP_DIR", "/mnt/data/srvor/subtitle/tmp")
OUTPUTS_DIR = os.getenv("SUBTITLE_OUTPUTS_DIR", "/mnt/data/srvor/outputs")
FFMPEG_BIN = os.getenv("SUBTITLE_FFMPEG_BIN", "/usr/bin/ffmpeg")
MAX_CONCURRENT = max(1, int(os.getenv("SUBTITLE_MAX_CONCURRENT", "2")))
MAX_MEDIA_UPLOAD_BYTES = int(os.getenv("SUBTITLE_MAX_MEDIA_MB", "200")) * 1024 * 1024
ALLOWED_MEDIA_EXTS = {
    ".mp3", ".wav", ".m4a", ".ogg", ".flac", ".aac", ".opus", ".wma",
    ".mp4", ".mov", ".webm", ".mkv", ".avi", ".m4v",
}

engine = ASREngine()
whitemodel_engine = WhiteModelEngine()
lipsync_engine = LipSyncEngine()
burn_sem = asyncio.Semaphore(MAX_CONCURRENT)
thumb_sem = asyncio.Semaphore(4)


@asynccontextmanager
async def lifespan(_app: FastAPI):
    os.makedirs(TMP_BASE, exist_ok=True)
    if os.getenv("SUBTITLE_PRELOAD", "1") == "1":
        loop = asyncio.get_running_loop()
        loop.run_in_executor(None, engine.ensure_loaded)
    yield


app = FastAPI(title="SRVOR CPU Subtitle Service", lifespan=lifespan)


def parse_langs(raw: str) -> List[str]:
    """按固定顺序 [zh, en] 解析并去重字幕语言参数。"""
    seen = {p.strip().lower() for p in (raw or "").split(",") if p.strip()}
    invalid = seen - {"zh", "en"}
    if invalid:
        raise HTTPException(status_code=400, detail=f"不支持的字幕语言: {', '.join(sorted(invalid))}")
    langs = [code for code in ("zh", "en") if code in seen]
    if not langs:
        raise HTTPException(status_code=400, detail="请至少指定一种字幕语言（zh 或 en）")
    return langs


def format_preview(cues: List[Cue], langs: List[str]) -> str:
    """生成紧凑 UTF-8 字幕预览文本并限制大小在 4KB 内。"""
    lines: List[str] = []
    for c in cues:
        if langs == ["zh", "en"]:
            txt = f"{c.zh or c.text} / {c.en}".strip(" /")
        elif langs == ["en"]:
            txt = c.en or c.text
        else:
            txt = c.zh or c.text
        lines.append(f"[{c.start:.1f}s-{c.end:.1f}s] {txt}")
    joined = "\n".join(lines).encode("utf-8")[:3800]
    return joined.decode("utf-8", errors="ignore")


def _process_burn(input_mp4: str, output_mp4: str, work_dir: str, langs: List[str], prompt: str):
    wav_path = os.path.join(work_dir, "audio.wav")
    width, height, has_audio = probe_video(input_mp4)
    if not has_audio or not extract_audio_wav(input_mp4, wav_path):
        return None, 0, ""

    raw_cues = engine.transcribe(wav_path, langs)
    if not raw_cues:
        return None, 0, ""

    cues = split_cues(raw_cues)
    if not cues:
        return None, 0, ""

    cues = refine_and_translate(cues, langs, prompt=prompt)
    ass_content = build_ass(cues, langs, width=width, height=height)
    burn_hard_subtitles(input_mp4, ass_content, output_mp4, work_dir=work_dir)
    with open(output_mp4, "rb") as f:
        out_bytes = f.read()
    return out_bytes, len(cues), format_preview(cues, langs)


@app.get("/healthz")
def healthz():
    return {
        "ok": True,
        "device": "cpu",
        "model": engine.model_size,
        "loaded": engine.loaded,
        "cpu_threads": engine.cpu_threads,
        "whitemodel_ready": whitemodel_engine.ready,
        "lipsync_ready": lipsync_engine.ready,
    }


@app.post("/v1/subtitles/burn")
async def burn_subtitles(
    video: UploadFile = File(...),
    langs: str = Form("zh"),
    prompt: str = Form(""),
):
    started = time.monotonic()
    parsed_langs = parse_langs(langs)
    os.makedirs(TMP_BASE, exist_ok=True)
    work_dir = tempfile.mkdtemp(prefix="burn_", dir=TMP_BASE)

    try:
        input_mp4 = os.path.join(work_dir, "input.mp4")
        output_mp4 = os.path.join(work_dir, "output.mp4")
        content = await video.read()
        if not content:
            raise HTTPException(status_code=400, detail="上传的视频文件为空")
        with open(input_mp4, "wb") as f:
            f.write(content)

        async with burn_sem:
            out_bytes, count, preview = await asyncio.to_thread(
                _process_burn, input_mp4, output_mp4, work_dir, parsed_langs, prompt
            )

        elapsed_ms = int((time.monotonic() - started) * 1000)
        if out_bytes is None:
            return JSONResponse(
                status_code=200,
                content={"status": "no_speech", "message": "未检测到有效人声对白", "elapsed_ms": elapsed_ms},
            )

        preview_b64 = base64.b64encode(preview.encode("utf-8")).decode("ascii")
        headers = {
            "X-Subtitle-Status": "burned",
            "X-Subtitle-Langs": ",".join(parsed_langs),
            "X-Subtitle-Count": str(count),
            "X-Subtitle-Elapsed-Ms": str(elapsed_ms),
            "X-Subtitle-Preview-B64": preview_b64,
        }
        return Response(content=out_bytes, media_type="video/mp4", headers=headers)
    except HTTPException:
        raise
    except Exception as exc:
        logger.exception("硬字幕烧录失败: %s", exc)
        raise HTTPException(status_code=500, detail=f"硬字幕生成失败: {exc}") from exc
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


async def _save_upload_stream(upload: UploadFile, dst_path: str, max_bytes: int) -> int:
    """分块流式保存上传媒体文件并校验非空与体积上限。"""
    total = 0
    with open(dst_path, "wb") as out:
        while True:
            chunk = await upload.read(1024 * 1024)
            if not chunk:
                break
            total += len(chunk)
            if total > max_bytes:
                raise HTTPException(status_code=413, detail=f"媒体文件超过 {max_bytes >> 20}MB 上限")
            out.write(chunk)
    if total == 0:
        raise HTTPException(status_code=400, detail="上传的媒体文件为空")
    return total


@app.post("/v1/media/understand")
async def understand_media(
    file: UploadFile = File(...),
    max_frames: int = Form(8),
    frame_mode: str = Form("uniform"),
    time_range: str = Form(""),
    lang: str = Form("auto"),
    lossless: str = Form("false"),
):
    """提取音视频元数据、语音 ASR 逐字稿（带时间戳）与视频关键帧图像。"""
    started = time.monotonic()
    ext = os.path.splitext(file.filename or "")[1].lower()
    if ext not in ALLOWED_MEDIA_EXTS:
        raise HTTPException(status_code=400, detail=f"不支持的音视频格式: {ext or '未知'}")
    if lang not in {"auto", "zh", "en"}:
        raise HTTPException(status_code=400, detail=f"不支持的识别语言参数: {lang}")

    os.makedirs(TMP_BASE, exist_ok=True)
    work_dir = tempfile.mkdtemp(prefix="media_", dir=TMP_BASE)
    try:
        input_path = os.path.join(work_dir, f"input{ext}")
        await _save_upload_stream(file, input_path, MAX_MEDIA_UPLOAD_BYTES)
        use_lossless = str(lossless).strip().lower() in {"1", "true", "yes", "on"}
        async with burn_sem:
            result = await asyncio.to_thread(
                analyze_media,
                input_path,
                work_dir,
                engine,
                max_frames=max(0, min(16, int(max_frames))),
                frame_mode=frame_mode,
                time_range=time_range,
                lang=lang,
                lossless=use_lossless,
            )
        result["elapsed_ms"] = int((time.monotonic() - started) * 1000)
        return JSONResponse(status_code=200, content=result)
    except HTTPException:
        raise
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    except Exception as exc:
        logger.exception("音视频解析失败: %s", exc)
        raise HTTPException(status_code=500, detail=f"音视频解析失败: {exc}") from exc
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


@app.post("/v1/whitemodel/generate")
async def whitemodel_generate(
    video: UploadFile = File(...),
    mode: str = Form("subject_clay"),
    duration: float = Form(0.0),
    keep_audio: str = Form("false"),
    stride: int = Form(3),
):
    """纯 CPU ONNX 生成 3D 白模驱动视频，输出兼容 H3 Ref2VA 规格的 MP4 与首帧图。"""
    clean_mode = (mode or "subject_clay").strip().lower()
    if clean_mode not in ALLOWED_MODES:
        raise HTTPException(status_code=400, detail=f"不支持的白模模式: {clean_mode}")

    ext = os.path.splitext(video.filename or "")[1].lower()
    if ext not in {".mp4", ".mov", ".webm", ".mkv", ".avi", ".m4v"}:
        ext = ".mp4"

    os.makedirs(TMP_BASE, exist_ok=True)
    work_dir = tempfile.mkdtemp(prefix="clay_", dir=TMP_BASE)
    try:
        input_path = os.path.join(work_dir, f"input{ext}")
        await _save_upload_stream(video, input_path, MAX_MEDIA_UPLOAD_BYTES)
        use_audio = str(keep_audio).strip().lower() in {"1", "true", "yes", "on"}
        async with burn_sem:
            result = await asyncio.to_thread(
                generate_whitemodel_video,
                input_path,
                work_dir,
                whitemodel_engine,
                mode=clean_mode,
                duration=float(duration or 0.0),
                keep_audio=use_audio,
                stride=int(stride or 3),
            )
        return JSONResponse(status_code=200, content=result)
    except HTTPException:
        raise
    except (ValueError, FileNotFoundError) as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    except Exception as exc:
        logger.exception("白模视频生成失败: %s", exc)
        raise HTTPException(status_code=500, detail=f"白模视频生成失败: {exc}") from exc
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


@app.post("/v1/mtv/compose")
async def mtv_compose(
    audio: UploadFile = File(...),
    clips: List[UploadFile] = File(...),
    duration_mode: str = Form("full_song"),
    transition: str = Form("fade_black"),
    burn_lyrics: str = Form("false"),
    lyrics: str = Form(""),
    subtitle_style: str = Form("classic"),
    lip_sync: str = Form("false"),
    vocals: Optional[UploadFile] = File(None),
):
    """纯 CPU 将多段 MiniMax-H3 视频与 YuE2 歌曲合成为完整 MTV MP4（支持可选歌词字幕与 AI 对口型）。"""
    started = time.monotonic()
    if not clips:
        raise HTTPException(status_code=400, detail="请至少上传 1 个视频片段 (clips)")
    os.makedirs(TMP_BASE, exist_ok=True)
    work_dir = tempfile.mkdtemp(prefix="mtv_", dir=TMP_BASE)
    try:
        audio_ext = os.path.splitext(audio.filename or "")[1].lower()
        if audio_ext not in {".flac", ".wav", ".mp3", ".m4a", ".ogg", ".aac"}:
            audio_ext = ".flac"
        audio_path = os.path.join(work_dir, f"song{audio_ext}")
        await _save_upload_stream(audio, audio_path, MAX_MEDIA_UPLOAD_BYTES)

        vocals_path: Optional[str] = None
        if vocals is not None and (vocals.filename or "").strip():
            vp = os.path.join(work_dir, "vocals.wav")
            await _save_upload_stream(vocals, vp, MAX_MEDIA_UPLOAD_BYTES)
            if os.path.isfile(vp) and os.path.getsize(vp) > 0:
                vocals_path = vp

        clip_paths: List[str] = []
        for idx, cl in enumerate(clips):
            cp = os.path.join(work_dir, f"clip_{idx}.mp4")
            await _save_upload_stream(cl, cp, MAX_MEDIA_UPLOAD_BYTES)
            clip_paths.append(cp)

        out_mp4 = os.path.join(work_dir, "mtv_output.mp4")
        do_burn = str(burn_lyrics).strip().lower() in {"1", "true", "yes", "on"}
        do_lipsync = str(lip_sync).strip().lower() in {"1", "true", "yes", "on"}
        async with burn_sem:
            meta = await asyncio.to_thread(
                compose_mtv,
                clip_paths,
                audio_path,
                out_mp4,
                work_dir,
                duration_mode=(duration_mode or "full_song").strip().lower(),
                transition=(transition or "fade_black").strip().lower(),
                burn_lyrics=do_burn,
                lyrics=lyrics or "",
                subtitle_langs=None,
                subtitle_style=(subtitle_style or "classic").strip().lower(),
                asr_engine=engine,
                lip_sync=do_lipsync,
                vocals_path=vocals_path,
                lipsync_engine=lipsync_engine,
            )
        with open(out_mp4, "rb") as f:
            mp4_bytes = f.read()
        elapsed_ms = int((time.monotonic() - started) * 1000)
        headers = {
            "X-MTV-Duration": f"{meta['duration_s']:.3f}",
            "X-MTV-Clip-Count": str(meta["clip_count"]),
            "X-MTV-Timeline-Segments": str(meta["timeline_segments"]),
            "X-MTV-Cue-Count": str(meta["cue_count"]),
            "X-MTV-LipSync-Frames": str(meta.get("lipsync_frames", 0)),
            "X-MTV-Elapsed-Ms": str(elapsed_ms),
        }
        return Response(content=mp4_bytes, media_type="video/mp4", headers=headers)
    except HTTPException:
        raise
    except (ValueError, FileNotFoundError) as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    except Exception as exc:
        logger.exception("MTV 合成失败: %s", exc)
        raise HTTPException(status_code=500, detail=f"MTV 合成失败: {exc}") from exc
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


def _process_video_lipsync(
    input_mp4: str,
    vocals_path: Optional[str],
    output_mp4: str,
    work_dir: str,
):
    """在独立视频 MP4 上执行 CPU AI 对口型并与原音频无损合流。"""
    synced_only = os.path.join(work_dir, "synced_noaudio.mp4")
    sync_src = vocals_path if (vocals_path and os.path.isfile(vocals_path) and os.path.getsize(vocals_path) > 0) else input_mp4
    meta = lipsync_engine.sync_video(input_mp4, sync_src, synced_only, work_dir=work_dir, ffmpeg_bin=FFMPEG_BIN)
    synced_frames = int(meta.get("synced_frames", 0))
    total_frames = int(meta.get("total_frames", 0))
    if synced_frames <= 0 or not os.path.isfile(synced_only) or os.path.getsize(synced_only) == 0:
        return None, 0, total_frames

    cmd = [
        FFMPEG_BIN, "-y", "-i", synced_only, "-i", input_mp4,
        "-map", "0:v:0", "-map", "1:a?", "-c:v", "copy", "-c:a", "copy",
        "-shortest", "-movflags", "+faststart", output_mp4,
    ]
    proc = subprocess.run(cmd, cwd=work_dir, capture_output=True, text=True, check=False)
    if proc.returncode != 0 or not os.path.isfile(output_mp4):
        raise RuntimeError(f"FFmpeg 音视频对口型合流失败: {(proc.stderr or '')[-800:]}")
    with open(output_mp4, "rb") as f:
        return f.read(), synced_frames, total_frames


@app.post("/v1/videos/lip-sync")
async def video_lip_sync(
    video: UploadFile = File(...),
    vocals: Optional[UploadFile] = File(None),
):
    """在 CPU 上为已生成的带声 MP4 对齐说话/演唱人物唇形（无脸或无声时无损降级提示）。"""
    if not lipsync_engine.ready:
        return JSONResponse(status_code=503, content={"detail": "CPU 对口型模型尚未就绪"})
    started = time.monotonic()
    os.makedirs(TMP_BASE, exist_ok=True)
    work_dir = tempfile.mkdtemp(prefix="vls_", dir=TMP_BASE)
    try:
        input_mp4 = os.path.join(work_dir, "input.mp4")
        output_mp4 = os.path.join(work_dir, "output.mp4")
        await _save_upload_stream(video, input_mp4, MAX_MEDIA_UPLOAD_BYTES)
        if not os.path.isfile(input_mp4) or os.path.getsize(input_mp4) == 0:
            raise HTTPException(status_code=400, detail="上传的视频文件为空")

        vocals_path: Optional[str] = None
        if vocals is not None and (vocals.filename or "").strip():
            vp = os.path.join(work_dir, "vocals.wav")
            await _save_upload_stream(vocals, vp, MAX_MEDIA_UPLOAD_BYTES)
            if os.path.isfile(vp) and os.path.getsize(vp) > 0:
                vocals_path = vp

        async with burn_sem:
            out_bytes, synced_frames, total_frames = await asyncio.to_thread(
                _process_video_lipsync, input_mp4, vocals_path, output_mp4, work_dir
            )
        elapsed_ms = int((time.monotonic() - started) * 1000)
        if out_bytes is None:
            return JSONResponse({
                "status": "no_face_or_speech",
                "synced_frames": 0,
                "total_frames": total_frames,
                "elapsed_ms": elapsed_ms,
                "message": "未检测到清晰可对齐的人脸或有效人声，已保留原始音视频",
            })
        headers = {
            "X-LipSync-Status": "synced",
            "X-LipSync-Frames": str(synced_frames),
            "X-LipSync-Total-Frames": str(total_frames),
            "X-LipSync-Elapsed-Ms": str(elapsed_ms),
        }
        return Response(content=out_bytes, media_type="video/mp4", headers=headers)
    except HTTPException:
        raise
    except (ValueError, FileNotFoundError) as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    except Exception as exc:
        logger.exception("音视频对口型失败: %s", exc)
        raise HTTPException(status_code=500, detail=f"音视频对口型失败: {exc}") from exc
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


@app.post("/v1/mtv/extract-lyrics")
async def mtv_extract_lyrics(
    audio: UploadFile = File(...),
    target_clip_duration: float = Form(15.0),
):
    """纯 CPU 从音频文件中读取精确时长，并通过 faster-whisper 识别歌词与时间分段。"""
    started = time.monotonic()
    os.makedirs(TMP_BASE, exist_ok=True)
    work_dir = tempfile.mkdtemp(prefix="mtv_lyr_", dir=TMP_BASE)
    try:
        audio_ext = os.path.splitext(audio.filename or "")[1].lower()
        if audio_ext not in {".flac", ".wav", ".mp3", ".m4a", ".ogg", ".aac"}:
            audio_ext = ".flac"
        audio_path = os.path.join(work_dir, f"song{audio_ext}")
        await _save_upload_stream(audio, audio_path, MAX_MEDIA_UPLOAD_BYTES)

        async with burn_sem:
            res = await asyncio.to_thread(
                extract_lyrics_from_audio,
                audio_path,
                work_dir,
                engine,
                target_clip_duration,
            )
        res["elapsed_ms"] = int((time.monotonic() - started) * 1000)
        return JSONResponse(res)
    except HTTPException:
        raise
    except (ValueError, FileNotFoundError) as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    except Exception as exc:
        logger.exception("音频歌词提取失败: %s", exc)
        raise HTTPException(status_code=500, detail=f"音频歌词提取失败: {exc}") from exc
    finally:
        shutil.rmtree(work_dir, ignore_errors=True)


def _extract_video_thumb_jpeg(video_path: str, max_side: int) -> bytes:
    """使用 ffmpeg 快速抽取视频代表帧并等比缩放为 JPEG 字节。"""
    scale_expr = f"scale='min({max_side},iw)':'min({max_side},ih)':force_original_aspect_ratio=decrease"
    for seek in ("0.5", "0"):
        cmd = [
            FFMPEG_BIN, "-y", "-v", "error", "-ss", seek, "-i", video_path,
            "-frames:v", "1", "-vf", scale_expr, "-q:v", "4",
            "-f", "image2pipe", "-vcodec", "mjpeg", "pipe:1",
        ]
        try:
            proc = subprocess.run(cmd, capture_output=True, timeout=12, check=False)
            if proc.returncode == 0 and len(proc.stdout) >= 4 and proc.stdout.startswith(b"\xff\xd8"):
                return proc.stdout
        except Exception as exc:
            logger.warning("ffmpeg 视频抽帧失败 (seek=%s): %s", seek, exc)
    return b""


@app.get("/v1/media/thumbnail")
async def media_thumbnail(
    filename: str = Query(...),
    max_side: int = Query(480, ge=120, le=1280),
):
    """为画廊视频文件按需抽取缩放后的 JPEG 封面帧。"""
    clean = (filename or "").strip()
    if (
        not clean
        or clean != os.path.basename(clean)
        or ".." in clean
        or "/" in clean
        or "\\" in clean
        or os.path.splitext(clean)[1].lower() not in {".mp4", ".webm"}
    ):
        raise HTTPException(status_code=400, detail="非法视频文件名")

    video_path = os.path.join(OUTPUTS_DIR, "videos", clean)
    if not os.path.isfile(video_path):
        raise HTTPException(status_code=404, detail="视频文件不存在")

    async with thumb_sem:
        jpeg = await asyncio.to_thread(_extract_video_thumb_jpeg, video_path, max_side)
    if not jpeg:
        raise HTTPException(status_code=404, detail="无法抽取视频封面帧")
    return Response(
        content=jpeg,
        media_type="image/jpeg",
        headers={"Cache-Control": "private, max-age=604800"},
    )


