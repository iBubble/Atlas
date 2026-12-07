"""SRVOR YuE2-3B + SheetSage2 FastAPI 推理 HTTP 服务（默认监听 0.0.0.0:29109）。"""

from __future__ import annotations

import asyncio
import base64
import inspect
import io
import os
import shutil
import subprocess
import tempfile
import threading
from contextlib import asynccontextmanager
from pathlib import Path
from typing import Any, Literal, Optional

from fastapi import FastAPI, File, Form, HTTPException, Query, Request, UploadFile
from fastapi.responses import JSONResponse, StreamingResponse
from pydantic import BaseModel, Field

try:
    from .engine import GenerationCancelledError, MusicEngine, configure_music_logger, encode_audio_bytes, logger
    from .task_manager import MusicTaskManager
except ImportError:
    from engine import GenerationCancelledError, MusicEngine, configure_music_logger, encode_audio_bytes, logger
    from task_manager import MusicTaskManager

ALLOWED_AUDIO_UPLOAD_EXTS = {".mp3", ".wav", ".flac", ".m4a", ".ogg", ".aac", ".webm"}
AUDIO_CONTENT_TYPES = {
    "flac": "audio/flac",
    "wav": "audio/wav",
    "mp3": "audio/mpeg",
}
MAX_UPLOAD_BYTES = int(os.getenv("YUE2_MAX_UPLOAD_MB", "100")) * 1024 * 1024

_engine: Optional[MusicEngine] = None
_task_manager: Optional[MusicTaskManager] = None


def get_engine() -> MusicEngine:
    global _engine
    if _engine is None:
        _engine = MusicEngine()
    return _engine


def set_engine(engine: Optional[MusicEngine]) -> None:
    global _engine, _task_manager
    if _task_manager is not None:
        _task_manager.shutdown()
        _task_manager = None
    _engine = engine


def get_task_manager() -> MusicTaskManager:
    global _task_manager
    if _task_manager is None:
        _task_manager = MusicTaskManager(get_engine)
    return _task_manager


@asynccontextmanager
async def lifespan(_app: FastAPI):
    configure_music_logger()
    eng = get_engine()
    if os.getenv("YUE2_PRELOAD", "1") == "1":
        await asyncio.to_thread(eng.ensure_loaded)
    get_task_manager()
    try:
        yield
    finally:
        if _task_manager is not None:
            _task_manager.shutdown()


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


async def _run_request_cancellable(request: Request, fn, *args, **kwargs):
    """在后台线程运行推理期间监听客户端断连；一旦断开立即触发 cancel_event 安全中止并放锁。"""
    cancel_event = threading.Event()
    call_kwargs = dict(kwargs)
    try:
        sig = inspect.signature(fn)
        if "cancelled" in sig.parameters or any(
            p.kind == inspect.Parameter.VAR_KEYWORD for p in sig.parameters.values()
        ):
            call_kwargs["cancelled"] = cancel_event.is_set
    except (TypeError, ValueError):
        pass

    task = asyncio.create_task(asyncio.to_thread(fn, *args, **call_kwargs))

    async def _watch_disconnect() -> None:
        while not task.done():
            await asyncio.sleep(0.5)
            try:
                if await request.is_disconnected():
                    logger.warning("检测到客户端断开连接，立即触发 YuE2 请求安全中止")
                    cancel_event.set()
                    return
            except Exception:
                return

    watcher = asyncio.create_task(_watch_disconnect())
    try:
        return await task
    finally:
        cancel_event.set()
        watcher.cancel()


def _build_status_payload() -> dict[str, Any]:
    eng = get_engine()
    eng_stat = eng.get_status() if hasattr(eng, "get_status") else {
        "ready": bool(eng.yue2_loaded and eng.vae_loaded and eng.sheetsage_loaded),
        "device": getattr(eng, "device_str", "unknown"),
        "busy": False,
        "npu7_active": False,
        "waiting_for_video": False,
        "video_busy": False,
        "video_running": 0,
        "video_waiting": 0,
        "lock_waiters": 0,
        "active_job": None,
    }
    q_stat = get_task_manager().queue_summary()
    return {
        "ok": bool(eng_stat["ready"]),
        "model": "YuE2-3B",
        "ready": bool(eng_stat["ready"]),
        "device": eng_stat["device"],
        "busy": bool(eng_stat["busy"] or q_stat["running_count"] > 0),
        "npu7_active": bool(eng_stat["npu7_active"]),
        "waiting_for_video": bool(eng_stat["waiting_for_video"]),
        "video_busy": bool(eng_stat["video_busy"]),
        "video_running": int(eng_stat["video_running"]),
        "video_waiting": int(eng_stat["video_waiting"]),
        "running_count": int(q_stat["running_count"]) if q_stat["running_count"] else (1 if eng_stat["busy"] else 0),
        "queued_count": int(q_stat["queued_count"]),
        "sync_waiters": int(eng_stat["lock_waiters"]),
        "active_job": eng_stat["active_job"],
        "active_task": q_stat["active_task"],
        "queued_tasks": q_stat["queued_tasks"],
    }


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


@app.get("/v1/status")
@app.get("/v1/music/status")
def get_service_status() -> dict[str, Any]:
    return _build_status_payload()


@app.get("/v1/queue")
@app.get("/v1/music/queue")
def get_service_queue() -> dict[str, Any]:
    return _build_status_payload()


@app.post("/v1/plan")
@app.post("/v1/music/plan")
async def plan_score(request: Request, req: PlanRequest) -> dict[str, Any]:
    if not req.style.strip() and not req.lyrics.strip():
        raise HTTPException(status_code=400, detail="请至少填写风格提示词 (style) 或歌词 (lyrics)")
    eng = get_engine()
    try:
        res = await _run_request_cancellable(
            request,
            eng.plan,
            style=req.style,
            lyrics=req.lyrics,
            cot=req.cot,
            seed=req.seed,
            temperature=req.temperature,
            top_p=req.top_p,
            cfg_scale=req.cfg_scale,
        )
    except (GenerationCancelledError, InterruptedError) as exc:
        raise HTTPException(status_code=499, detail=str(exc) or "客户端已断开连接，乐谱规划已安全中止") from exc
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
    request: Request,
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
            res = await _run_request_cancellable(request, eng.transcribe, target_path, melody_only=melody_only)
        except (GenerationCancelledError, InterruptedError) as exc:
            raise HTTPException(status_code=499, detail=str(exc) or "客户端已断开连接，音频转谱已安全中止") from exc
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
    request: Request,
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
        res = await _run_request_cancellable(
            request,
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
    except (GenerationCancelledError, InterruptedError) as exc:
        raise HTTPException(status_code=499, detail=str(exc) or "客户端已断开连接，音乐生成已安全中止") from exc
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
async def generate_music(request: Request, req: GenerationRequest):
    as_json = req.response_format == "json"
    delivery_fmt = (req.format or req.audio_format or "flac") if as_json else req.response_format
    return await _run_generation(
        request,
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
async def audio_speech(request: Request, req: SpeechRequest):
    return await _run_generation(
        request,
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


@app.post("/v1/tasks")
@app.post("/v1/music/tasks")
def create_music_task(req: GenerationRequest) -> dict[str, Any]:
    if not req.style.strip() and not req.lyrics.strip() and not (req.abc or "").strip():
        raise HTTPException(status_code=400, detail="请至少提供 style、lyrics 或 abc 乐谱")
    as_json = req.response_format == "json"
    delivery_fmt = (req.format or req.audio_format or "flac") if as_json else req.response_format
    params = {
        "style": req.style,
        "lyrics": req.lyrics,
        "cot": req.cot,
        "abc": req.abc,
        "seed": req.seed,
        "cfg_scale": req.cfg_scale,
        "temperature": req.temperature,
        "top_p": req.top_p,
        "max_new_tokens": req.max_new_tokens,
    }
    return get_task_manager().submit(params=params, delivery_fmt=delivery_fmt, as_json=as_json)


@app.get("/v1/tasks")
@app.get("/v1/music/tasks")
def list_music_tasks(
    status: Optional[str] = Query(default=None),
    limit: int = Query(default=50, ge=1, le=200),
) -> dict[str, Any]:
    mgr = get_task_manager()
    summary = mgr.queue_summary()
    eng = get_engine()
    video_busy = False
    if hasattr(eng, "_probe_video_busy"):
        video_busy, _ = eng._probe_video_busy()
    return {
        "object": "list",
        "data": mgr.list_tasks(status=status, limit=limit),
        "running_count": summary["running_count"],
        "queued_count": summary["queued_count"],
        "video_busy": bool(video_busy),
    }


@app.get("/v1/tasks/{task_id}")
@app.get("/v1/music/tasks/{task_id}")
def get_music_task(task_id: str) -> dict[str, Any]:
    snap = get_task_manager().get_task(task_id)
    if snap is None:
        raise HTTPException(status_code=404, detail=f"未找到音乐任务: {task_id}")
    return snap


@app.get("/v1/tasks/{task_id}/content")
@app.get("/v1/music/tasks/{task_id}/content")
def get_music_task_content(
    task_id: str,
    format: Optional[str] = Query(default=None),
):
    try:
        snap, audio_bytes = get_task_manager().get_content(task_id)
    except KeyError as exc:
        raise HTTPException(status_code=404, detail=f"未找到音乐任务: {task_id}") from exc
    except FileNotFoundError as exc:
        raise HTTPException(status_code=404, detail=str(exc)) from exc

    if snap["status"] != "completed" or audio_bytes is None:
        detail = snap.get("error") or f"任务当前状态为 {snap['status']}（阶段 {snap.get('stage')}），尚无成品音频"
        raise HTTPException(status_code=409, detail=detail)

    if (format or "").strip().lower() == "json":
        return JSONResponse({
            "id": snap["id"],
            "model": "YuE2-3B",
            "format": snap["format"],
            "sample_rate": snap["sample_rate"],
            "duration_s": snap["duration_s"],
            "abc": snap.get("abc") or "",
            "truncated": bool(snap.get("truncated")),
            "elapsed_ms": snap.get("elapsed_ms") or 0,
            "audio_b64": base64.b64encode(audio_bytes).decode("ascii"),
        })
    return _audio_stream_response(
        audio_bytes,
        snap["format"],
        float(snap.get("duration_s") or 0.0),
        bool(snap.get("truncated")),
        int(snap.get("elapsed_ms") or 0),
    )


@app.post("/v1/tasks/{task_id}/cancel")
@app.post("/v1/music/tasks/{task_id}/cancel")
def cancel_music_task(task_id: str) -> dict[str, Any]:
    snap = get_task_manager().cancel_task(task_id, delete_finished=False)
    if snap is None:
        raise HTTPException(status_code=404, detail=f"未找到音乐任务: {task_id}")
    return snap


@app.delete("/v1/tasks/{task_id}")
@app.delete("/v1/music/tasks/{task_id}")
def delete_or_cancel_music_task(task_id: str) -> dict[str, Any]:
    snap = get_task_manager().cancel_task(task_id, delete_finished=True)
    if snap is None:
        raise HTTPException(status_code=404, detail=f"未找到音乐任务: {task_id}")
    return {"deleted": True, "id": task_id, "task": snap}


if __name__ == "__main__":
    import uvicorn
    host = os.getenv("YUE2_HOST", "0.0.0.0")
    port = int(os.getenv("YUE2_PORT", "29109"))
    uvicorn.run(app, host=host, port=port, log_level="info")
