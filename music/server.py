"""SRVOR YuE2-3B + SheetSage2 FastAPI 推理 HTTP 服务（默认监听 0.0.0.0:29109）。"""

from __future__ import annotations

import asyncio
import base64
import io
import os
import shutil
import subprocess
import tempfile
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any, Literal, Optional

from fastapi import FastAPI, File, Form, HTTPException, UploadFile
from fastapi.responses import JSONResponse, StreamingResponse
from pydantic import BaseModel, Field

try:
    from .engine import MusicEngine, configure_music_logger, encode_audio_bytes, logger
except ImportError:
    from engine import MusicEngine, configure_music_logger, encode_audio_bytes, logger

ALLOWED_AUDIO_UPLOAD_EXTS = {".mp3", ".wav", ".flac", ".m4a", ".ogg", ".aac", ".webm"}
AUDIO_CONTENT_TYPES = {
    "flac": "audio/flac",
    "wav": "audio/wav",
    "mp3": "audio/mpeg",
}
MAX_UPLOAD_BYTES = int(os.getenv("YUE2_MAX_UPLOAD_MB", "100")) * 1024 * 1024

_engine: Optional[MusicEngine] = None


def get_engine() -> MusicEngine:
    global _engine
    if _engine is None:
        _engine = MusicEngine()
    return _engine


def set_engine(engine: Optional[MusicEngine]) -> None:
    global _engine
    _engine = engine


@asynccontextmanager
async def lifespan(_app: FastAPI):
    configure_music_logger()
    eng = get_engine()
    if os.getenv("YUE2_PRELOAD", "1") == "1":
        await asyncio.to_thread(eng.ensure_loaded)
    yield


app = FastAPI(title="SRVOR YuE2-3B + SheetSage2 Music Service", lifespan=lifespan)


class PlanRequest(BaseModel):
    style: str = ""
    lyrics: str = ""
    cot: Literal["full", "melody"] = "full"
    seed: Optional[int] = None
    temperature: Optional[float] = Field(default=None, gt=0.0, le=5.0)
    top_p: Optional[float] = Field(default=None, gt=0.0, le=1.0)
    cfg_scale: Optional[float] = Field(default=None, ge=0.0, le=20.0)


class GenerationRequest(BaseModel):
    model: str = "YuE2-3B"
    style: str = ""
    lyrics: str = ""
    cot: Literal["full", "melody", "off"] = "full"
    abc: Optional[str] = None
    seed: Optional[int] = None
    cfg_scale: Optional[float] = Field(default=None, ge=0.0, le=20.0)
    temperature: Optional[float] = Field(default=None, gt=0.0, le=5.0)
    top_p: Optional[float] = Field(default=None, gt=0.0, le=1.0)
    max_new_tokens: Optional[int] = Field(default=None, ge=1, le=24576)
    response_format: Literal["json", "flac", "wav", "mp3"] = "flac"
    format: Optional[Literal["flac", "wav", "mp3"]] = None
    audio_format: Optional[Literal["flac", "wav", "mp3"]] = None


class SpeechRequest(BaseModel):
    model: str = "YuE2-3B"
    input: str = ""
    instructions: str = ""
    response_format: Literal["flac", "wav", "mp3"] = "mp3"
    abc: Optional[str] = None
    cot: Literal["full", "melody", "off"] = "full"
    seed: Optional[int] = None
    cfg_scale: Optional[float] = Field(default=None, ge=0.0, le=20.0)
    temperature: Optional[float] = Field(default=None, gt=0.0, le=5.0)
    top_p: Optional[float] = Field(default=None, gt=0.0, le=1.0)
    max_new_tokens: Optional[int] = Field(default=None, ge=1, le=24576)


def _normalize_to_wav_if_needed(src_path: Path, dst_wav_path: Path) -> str:
    """对非 wav 音频或含容器封装音频使用 ffmpeg 规范转为 wav。"""
    ext = src_path.suffix.lower()
    if ext == ".wav":
        return str(src_path)
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        return str(src_path)
    proc = subprocess.run(
        [ffmpeg, "-y", "-v", "error", "-nostdin", "-i", str(src_path),
         "-vn", "-ac", "1", "-ar", "24000", "-f", "wav", str(dst_wav_path)],
        capture_output=True, timeout=180, check=False,
    )
    if proc.returncode != 0 or not dst_wav_path.is_file():
        err = proc.stderr.decode("utf-8", errors="replace")[-600:]
        raise HTTPException(status_code=400, detail=f"音频解码失败: {err or '不支持的音频编码'}")
    return str(dst_wav_path)


def _audio_stream_response(audio_bytes: bytes, fmt: str, duration_s: float, truncated: bool, elapsed_ms: int) -> StreamingResponse:
    headers = {
        "X-YuE2-Duration": f"{duration_s:.3f}",
        "X-YuE2-Truncated": "true" if truncated else "false",
        "X-YuE2-Elapsed-Ms": str(elapsed_ms),
    }
    return StreamingResponse(
        io.BytesIO(audio_bytes),
        media_type=AUDIO_CONTENT_TYPES[fmt],
        headers=headers,
    )


@app.get("/healthz")
def healthz() -> dict[str, Any]:
    eng = get_engine()
    ready = bool(eng.yue2_loaded and eng.vae_loaded and eng.sheetsage_loaded)
    return {
        "ok": ready,
        "device": eng.device_str,
        "yue2_loaded": bool(eng.yue2_loaded),
        "vae_loaded": bool(eng.vae_loaded),
        "sheetsage_loaded": bool(eng.sheetsage_loaded),
        "model": "YuE2-3B",
    }


@app.get("/v1/models")
def list_models() -> dict[str, Any]:
    return {
        "object": "list",
        "data": [
            {"id": "YuE2-3B", "object": "model", "owned_by": "m-a-p"},
            {"id": "SheetSage2", "object": "model", "owned_by": "m-a-p"},
        ],
    }


@app.post("/v1/plan")
@app.post("/v1/music/plan")
async def plan_score(req: PlanRequest) -> dict[str, Any]:
    if not req.style.strip() and not req.lyrics.strip():
        raise HTTPException(status_code=400, detail="请至少填写风格提示词 (style) 或歌词 (lyrics)")
    eng = get_engine()
    try:
        res = await asyncio.to_thread(
            eng.plan,
            style=req.style,
            lyrics=req.lyrics,
            cot=req.cot,
            seed=req.seed,
            temperature=req.temperature,
            top_p=req.top_p,
            cfg_scale=req.cfg_scale,
        )
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    except Exception as exc:
        logger.exception("乐谱规划失败")
        raise HTTPException(status_code=500, detail=f"乐谱规划失败: {exc}") from exc
    return {
        "id": res.id,
        "model": "YuE2-3B",
        "abc": res.abc,
        "cot": res.cot,
        "elapsed_ms": res.elapsed_ms,
    }


@app.post("/v1/transcribe")
@app.post("/v1/music/transcribe")
async def transcribe_audio(
    audio: UploadFile = File(...),
    melody_only: bool = Form(False),
) -> dict[str, Any]:
    filename = audio.filename or "audio.wav"
    ext = Path(filename).suffix.lower() or ".wav"
    if ext not in ALLOWED_AUDIO_UPLOAD_EXTS:
        raise HTTPException(status_code=400, detail=f"不支持的音频格式: {ext}，仅支持 mp3/wav/flac/m4a")
    payload = await audio.read()
    if not payload:
        raise HTTPException(status_code=400, detail="上传音频文件为空")
    if len(payload) > MAX_UPLOAD_BYTES:
        raise HTTPException(status_code=413, detail="上传音频超过最大限制")
    eng = get_engine()
    with tempfile.TemporaryDirectory(prefix="yue2_tr_") as tmp_dir:
        src_path = Path(tmp_dir) / f"input{ext}"
        src_path.write_bytes(payload)
        wav_path = Path(tmp_dir) / "normalized.wav"
        target_path = await asyncio.to_thread(_normalize_to_wav_if_needed, src_path, wav_path)
        try:
            res = await asyncio.to_thread(eng.transcribe, target_path, melody_only=melody_only)
        except ValueError as exc:
            raise HTTPException(status_code=400, detail=str(exc)) from exc
        except Exception as exc:
            logger.exception("SheetSage2 转谱失败")
            raise HTTPException(status_code=500, detail=f"SheetSage2 转谱失败: {exc}") from exc
    return {
        "id": res.id,
        "model": "SheetSage2",
        "abc": res.abc,
        "duration_s": res.duration_s,
        "tempo": res.tempo,
        "key": res.key,
        "elapsed_ms": res.elapsed_ms,
    }


async def _run_generation(
    *,
    style: str,
    lyrics: str,
    cot: str,
    abc: Optional[str],
    seed: Optional[int],
    cfg_scale: Optional[float],
    temperature: Optional[float],
    top_p: Optional[float],
    max_new_tokens: Optional[int],
    delivery_fmt: str,
    as_json: bool,
):
    if not style.strip() and not lyrics.strip() and not (abc or "").strip():
        raise HTTPException(status_code=400, detail="请至少提供 style、lyrics 或 abc 乐谱")
    eng = get_engine()
    try:
        res = await asyncio.to_thread(
            eng.generate,
            style=style,
            lyrics=lyrics,
            cot=cot,
            abc=abc,
            seed=seed,
            cfg_scale=cfg_scale,
            temperature=temperature,
            top_p=top_p,
            max_new_tokens=max_new_tokens,
        )
        audio_bytes = await asyncio.to_thread(encode_audio_bytes, res.audio, res.sample_rate, delivery_fmt)
    except ValueError as exc:
        raise HTTPException(status_code=400, detail=str(exc)) from exc
    except Exception as exc:
        logger.exception("音乐生成失败")
        raise HTTPException(status_code=500, detail=f"音乐生成失败: {exc}") from exc
    if as_json:
        return JSONResponse({
            "id": res.id,
            "model": "YuE2-3B",
            "format": delivery_fmt,
            "sample_rate": res.sample_rate,
            "duration_s": res.duration_s,
            "abc": res.abc,
            "truncated": res.truncated,
            "elapsed_ms": res.elapsed_ms,
            "audio_b64": base64.b64encode(audio_bytes).decode("ascii"),
        })
    return _audio_stream_response(audio_bytes, delivery_fmt, res.duration_s, res.truncated, res.elapsed_ms)


@app.post("/v1/generations")
@app.post("/v1/music/generations")
async def generate_music(req: GenerationRequest):
    as_json = req.response_format == "json"
    delivery_fmt = (req.format or req.audio_format or "flac") if as_json else req.response_format
    return await _run_generation(
        style=req.style,
        lyrics=req.lyrics,
        cot=req.cot,
        abc=req.abc,
        seed=req.seed,
        cfg_scale=req.cfg_scale,
        temperature=req.temperature,
        top_p=req.top_p,
        max_new_tokens=req.max_new_tokens,
        delivery_fmt=delivery_fmt,
        as_json=as_json,
    )


@app.post("/v1/audio/speech")
@app.post("/v1/music/audio/speech")
async def audio_speech(req: SpeechRequest):
    return await _run_generation(
        style=req.instructions,
        lyrics=req.input,
        cot=req.cot,
        abc=req.abc,
        seed=req.seed,
        cfg_scale=req.cfg_scale,
        temperature=req.temperature,
        top_p=req.top_p,
        max_new_tokens=req.max_new_tokens,
        delivery_fmt=req.response_format,
        as_json=False,
    )


if __name__ == "__main__":
    import uvicorn
    host = os.getenv("YUE2_HOST", "0.0.0.0")
    port = int(os.getenv("YUE2_PORT", "29109"))
    uvicorn.run(app, host=host, port=port, log_level="info")
