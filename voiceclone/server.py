"""SRVOR AI 声纹学习与歌声克隆 FastAPI 微服务（默认监听 127.0.0.1:29110）。"""

from __future__ import annotations

import asyncio
import logging
import os
import shutil
import tempfile
from pathlib import Path
from typing import Any, Optional

from fastapi import FastAPI, File, Form, HTTPException, Request, UploadFile
from fastapi.responses import FileResponse, JSONResponse, Response

try:
    from .engine import VoiceCloneEngine
    from .profiles import VoiceStore
except ImportError:
    from engine import VoiceCloneEngine
    from profiles import VoiceStore

logging.basicConfig(level=logging.INFO, format="[%(asctime)s] [%(levelname)s] %(message)s")
logger = logging.getLogger("srvor-voiceclone")

MAX_UPLOAD_BYTES = int(os.getenv("VOICECLONE_MAX_MB", "200")) * 1024 * 1024
ALLOWED_EXTS = {".mp3", ".wav", ".flac", ".m4a", ".ogg", ".aac", ".webm"}
ALLOWED_MEDIA_EXTS = ALLOWED_EXTS | {".mp4", ".mov", ".mkv", ".avi", ".m4v"}
AUDIO_EXT_LABEL = "mp3/wav/flac/m4a/ogg/aac/webm"
MEDIA_EXT_LABEL = "mp3/wav/flac/m4a/ogg/aac/webm/mp4/mov/mkv/avi/m4v"
AUDIO_MIME = {"flac": "audio/flac", "wav": "audio/wav", "mp3": "audio/mpeg"}

_engine: Optional[VoiceCloneEngine] = None
_json_import = __import__("json")


def get_engine() -> VoiceCloneEngine:
    global _engine
    if _engine is None:
        _engine = VoiceCloneEngine()
    return _engine


def set_engine(eng: Optional[VoiceCloneEngine]) -> None:
    global _engine
    _engine = eng


app = FastAPI(title="SRVOR Voice Clone Service")


async def _save_upload(up: UploadFile, dst: Path, allowed_exts: Optional[set[str]] = None) -> None:
    ext = os.path.splitext(up.filename or "")[1].lower()
    exts = allowed_exts or ALLOWED_EXTS
    is_audio_only = exts <= ALLOWED_EXTS
    kind = "音频" if is_audio_only else "音视频"
    if ext not in exts:
        if exts == ALLOWED_EXTS:
            supported = AUDIO_EXT_LABEL
        elif exts == ALLOWED_MEDIA_EXTS:
            supported = MEDIA_EXT_LABEL
        else:
            supported = "/".join(e.lstrip(".") for e in sorted(exts))
        raise HTTPException(status_code=400, detail=f"不支持的{kind}格式: {ext or '未知'}，请上传 {supported}")
    total = 0
    with open(dst, "wb") as f:
        while True:
            chunk = await up.read(1 << 20)
            if not chunk:
                break
            total += len(chunk)
            if total > MAX_UPLOAD_BYTES:
                raise HTTPException(status_code=413, detail=f"上传{kind}超出大小限制")
            f.write(chunk)
    if total == 0:
        raise HTTPException(status_code=400, detail=f"上传{kind}文件为空")


@app.get("/healthz")
def healthz() -> dict[str, Any]:
    eng = get_engine()
    return {"ok": True, "loaded": bool(eng.loaded), "voices_count": len(eng.store.list_profiles())}


@app.get("/v1/progress")
def get_voiceclone_progress() -> JSONResponse:
    """查询当前声音克隆实时进度与预计剩余秒数。"""
    return JSONResponse(get_engine().get_progress())


@app.post("/v1/cancel")
def cancel_voiceclone() -> JSONResponse:
    """主动中止当前正在执行的声纹学习或声音转换并释放锁。"""
    get_engine().request_cancel()
    return JSONResponse({"ok": True})


async def _run_cancellable(request: Request, fn, *args, **kwargs):
    """在后台线程执行推理期间监听客户端断连（如 WebUI 点击取消），断连即触发引擎中止。"""
    task = asyncio.create_task(asyncio.to_thread(fn, *args, **kwargs))

    async def _watch_disconnect() -> None:
        while not task.done():
            await asyncio.sleep(1.0)
            try:
                if await request.is_disconnected():
                    logger.warning("检测到调用方断开连接，触发声音克隆任务安全中止")
                    get_engine().request_cancel()
                    return
            except Exception:
                return

    watcher = asyncio.create_task(_watch_disconnect())
    try:
        return await task
    finally:
        watcher.cancel()


@app.get("/v1/voices")
def list_voices() -> JSONResponse:
    return JSONResponse({"voices": get_engine().store.list_profiles()})


@app.post("/v1/voices/learn")
async def learn_voice(
    request: Request,
    audio: UploadFile = File(...),
    name: str = Form(""),
):
    """上传人声参考音频，自动去除伴奏并学习高维声纹向量与音域档案。"""
    with tempfile.TemporaryDirectory(prefix="vc_api_learn_") as td:
        ext = os.path.splitext(audio.filename or "")[1].lower() or ".wav"
        src = Path(td) / f"in{ext}"
        await _save_upload(audio, src)
        try:
            profile = await _run_cancellable(request, get_engine().learn_voice, src, name, audio.filename or "")
            return JSONResponse({"voice": profile})
        except HTTPException:
            raise
        except Exception as exc:
            logger.exception("AI 声纹学习失败: %s", exc)
            raise HTTPException(status_code=500, detail=str(exc) or type(exc).__name__) from exc


@app.get("/v1/voices/{voice_id}/sample")
def get_voice_sample(voice_id: str):
    """返回已清洗提纯的目标歌手标准声纹试听音频 (WAV)。"""
    try:
        vdir = get_engine().store.get_dir(voice_id)
        wav = vdir / "clean_vocal.wav"
        if not wav.is_file():
            raise HTTPException(status_code=404, detail="声纹样本音频不存在")
        return FileResponse(str(wav), media_type="audio/wav", filename=f"{voice_id}.wav")
    except (ValueError, FileNotFoundError) as exc:
        raise HTTPException(status_code=404, detail=str(exc)) from exc


@app.delete("/v1/voices/{voice_id}")
def delete_voice(voice_id: str):
    try:
        ok = get_engine().store.delete_profile(voice_id)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    if not ok:
        raise HTTPException(status_code=404, detail="声纹档案不存在")
    return JSONResponse({"deleted": True, "id": voice_id})


@app.post("/v1/voices/convert")
async def convert_song(
    request: Request,
    song: UploadFile = File(...),
    voice_id: str = Form(...),
    output_format: str = Form("flac"),
    auto_pitch: str = Form("true"),
    diffusion_steps: int = Form(16),
    separate_bgm: str = Form("true"),
):
    """将输入歌曲/音频人声克隆替换为指定声纹档案并可选保持原伴奏混音输出。"""
    fmt = (output_format or "flac").strip().lower()
    if fmt not in AUDIO_MIME:
        fmt = "flac"
    do_auto_pitch = str(auto_pitch).strip().lower() in {"1", "true", "yes", "on"}
    do_sep_bgm = str(separate_bgm).strip().lower() in {"1", "true", "yes", "on"}
    with tempfile.TemporaryDirectory(prefix="vc_api_conv_") as td:
        ext = os.path.splitext(song.filename or "")[1].lower() or ".flac"
        src = Path(td) / f"song{ext}"
        out = Path(td) / f"cloned.{fmt}"
        await _save_upload(song, src)
        try:
            res = await _run_cancellable(
                request,
                get_engine().convert_song,
                src, voice_id, out,
                output_format=fmt, auto_pitch=do_auto_pitch, diffusion_steps=diffusion_steps, separate_bgm=do_sep_bgm,
            )
            data = out.read_bytes()
            headers = {
                "X-VoiceClone-Voice-Id": str(res["voice_id"]),
                "X-VoiceClone-Voice-Name": str(res["voice_name"]).encode("ascii", errors="ignore").decode("ascii"),
                "X-VoiceClone-Pitch-Shift": str(res["pitch_shift"]),
                "X-VoiceClone-Duration": f"{res['duration_s']:.3f}",
                "X-VoiceClone-Elapsed-Ms": str(res["elapsed_ms"]),
            }
            return Response(content=data, media_type=AUDIO_MIME[fmt], headers=headers)
        except (ValueError, FileNotFoundError) as exc:
            raise HTTPException(status_code=404, detail=str(exc)) from exc
        except Exception as exc:
            logger.exception("歌声声纹克隆失败: %s", exc)
            raise HTTPException(status_code=500, detail=str(exc) or type(exc).__name__) from exc


@app.post("/v1/voices/tts-clone")
async def tts_clone_endpoint(
    request: Request,
    text: str = Form(...),
    voice_id: str = Form(...),
    tts_voice: str = Form("auto"),
    tts_rate: str = Form("+0%"),
    output_format: str = Form("flac"),
    auto_pitch: str = Form("true"),
    diffusion_steps: int = Form(12),
):
    """将文字合成为语音并克隆为指定目标声纹的说话音频。"""
    fmt = (output_format or "flac").strip().lower()
    if fmt not in AUDIO_MIME:
        fmt = "flac"
    do_auto_pitch = str(auto_pitch).strip().lower() in {"1", "true", "yes", "on"}
    with tempfile.TemporaryDirectory(prefix="vc_api_tts_") as td:
        out = Path(td) / f"tts_cloned.{fmt}"
        try:
            res = await _run_cancellable(
                request,
                get_engine().tts_clone,
                text, voice_id, out,
                tts_voice=tts_voice, tts_rate=tts_rate,
                output_format=fmt, auto_pitch=do_auto_pitch, diffusion_steps=diffusion_steps,
            )
            data = out.read_bytes()
            headers = {
                "X-VoiceClone-Voice-Id": str(res["voice_id"]),
                "X-VoiceClone-Voice-Name": str(res["voice_name"]).encode("ascii", errors="ignore").decode("ascii"),
                "X-VoiceClone-Pitch-Shift": str(res["pitch_shift"]),
                "X-VoiceClone-Duration": f"{res['duration_s']:.3f}",
                "X-VoiceClone-Elapsed-Ms": str(res["elapsed_ms"]),
                "X-VoiceClone-TTS-Voice": str(res.get("tts_voice", "")),
            }
            return Response(content=data, media_type=AUDIO_MIME[fmt], headers=headers)
        except (ValueError, FileNotFoundError) as exc:
            raise HTTPException(status_code=404, detail=str(exc)) from exc
        except Exception as exc:
            logger.exception("文字转声音克隆失败: %s", exc)
            raise HTTPException(status_code=500, detail=str(exc) or type(exc).__name__) from exc


@app.post("/v1/voices/separate-vocals")
async def separate_vocals_endpoint(
    request: Request,
    song: UploadFile = File(...),
):
    """使用 Demucs 剥离输入歌曲伴奏，仅返回 16kHz 单声道纯人声 WAV（供 MTV 对口型使用）。"""
    with tempfile.TemporaryDirectory(prefix="vc_api_sep_") as td:
        ext = os.path.splitext(song.filename or "")[1].lower() or ".flac"
        src = Path(td) / f"song{ext}"
        out = Path(td) / "vocals_16k.wav"
        await _save_upload(song, src, allowed_exts=ALLOWED_MEDIA_EXTS)
        try:
            res = await _run_cancellable(request, get_engine().separate_vocals_16k, src, out)
            data = out.read_bytes()
            headers = {
                "X-VoiceClone-Duration": f"{res['duration_s']:.3f}",
                "X-VoiceClone-Elapsed-Ms": str(res["elapsed_ms"]),
            }
            return Response(content=data, media_type="audio/wav", headers=headers)
        except (ValueError, FileNotFoundError) as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        except Exception as exc:
            logger.exception("人声伴奏分离失败: %s", exc)
            raise HTTPException(status_code=500, detail=str(exc) or type(exc).__name__) from exc
