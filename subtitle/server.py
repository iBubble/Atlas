"""SRVOR CPU 同步硬字幕边车 HTTP 服务（FastAPI，默认监听 127.0.0.1:29196）。"""

from __future__ import annotations

import asyncio
import base64
import logging
import os
import shutil
import tempfile
import time
from contextlib import asynccontextmanager
from typing import List

from fastapi import FastAPI, File, Form, HTTPException, UploadFile
from fastapi.responses import JSONResponse, Response

from asr import ASREngine, Cue, extract_audio_wav
from postprocess import refine_and_translate, split_cues
from renderer import build_ass, burn_hard_subtitles, probe_video

logging.basicConfig(level=logging.INFO, format="[%(asctime)s] [%(levelname)s] %(message)s")
logger = logging.getLogger("srvor-subtitle")

TMP_BASE = os.getenv("SUBTITLE_TMP_DIR", "/mnt/data/srvor/subtitle/tmp")
MAX_CONCURRENT = max(1, int(os.getenv("SUBTITLE_MAX_CONCURRENT", "2")))

engine = ASREngine()
burn_sem = asyncio.Semaphore(MAX_CONCURRENT)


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
