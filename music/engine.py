"""YuE2-3B + YuE2-Vae + SheetSage2 推理引擎封装与昇腾 NPU (torch_npu) 适配。"""

from __future__ import annotations

import io
import logging
import os
import random
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
import uuid
import wave

# 隔离 venv 复用系统 site-packages 时屏蔽系统 kernels 包，避免与 transformers==4.57.6 冲突。
sys.modules.setdefault("kernels", None)
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Callable, Dict, Optional, Tuple

import numpy as np

logger = logging.getLogger("srvor-music")

DEFAULT_YUE2_DIR = "/mnt/data/srvor/weights/YuE2-3B"
DEFAULT_VAE_DIR = "/mnt/data/srvor/weights/YuE2-Vae"
DEFAULT_SHEETSAGE_DIR = "/mnt/data/srvor/weights/SheetSage2"
DEFAULT_MERT2_DIR = "/root/.cache/yue2/MERT-v2-FullSong"
DEFAULT_LOG_PATH = "/logs/yue2.log"
DEFAULT_VIDEO_URL = "http://127.0.0.1:29102"


class GenerationCancelledError(InterruptedError):
    """客户端断连或用户主动取消音乐任务时抛出的受控中止异常。"""


def _is_same_stream_file(target: str) -> bool:
    """检查标准输出是否已重定向到目标日志文件，避免 FileHandler 重复输出同一行。"""
    try:
        out_stat = os.fstat(sys.stdout.fileno())
        tgt_stat = os.stat(target)
        return (out_stat.st_dev, out_stat.st_ino) == (tgt_stat.st_dev, tgt_stat.st_ino)
    except OSError:
        return False


def configure_music_logger(log_path: Optional[str] = None) -> logging.Logger:
    """配置同时输出到标准输出与 /logs/yue2.log 的进度日志记录器。"""
    target = log_path or os.getenv("YUE2_LOG_PATH", DEFAULT_LOG_PATH)
    fmt = logging.Formatter("[%(asctime)s] [%(levelname)s] %(message)s")
    logger.setLevel(logging.INFO)
    logger.propagate = False
    if not logger.handlers:
        stream_handler = logging.StreamHandler(sys.stdout)
        stream_handler.setFormatter(fmt)
        logger.addHandler(stream_handler)
    has_file = any(isinstance(h, logging.FileHandler) for h in logger.handlers)
    if target and not has_file:
        try:
            Path(target).parent.mkdir(parents=True, exist_ok=True)
            if not _is_same_stream_file(target):
                file_handler = logging.FileHandler(target, encoding="utf-8")
                file_handler.setFormatter(fmt)
                logger.addHandler(file_handler)
        except OSError as exc:
            logger.warning("无法写入音乐日志文件 %s: %s", target, exc)
    return logger


def probe_video_busy(video_url: str, timeout: float = 1.5) -> Tuple[bool, Dict[str, int]]:
    """探测 MiniMax-H3 /metrics，判断 NPU 6-7 当前是否有音视频推理或排队任务。"""
    base = (video_url or "").strip().rstrip("/")
    if not base or base.lower() in {"off", "none", "disabled", "false"}:
        return False, {}
    url = f"{base}/metrics"
    try:
        req = urllib.request.Request(url, method="GET")
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            if getattr(resp, "status", 200) != 200:
                return False, {}
            raw = resp.read(512 * 1024).decode("utf-8", errors="replace")
    except Exception:
        return False, {}

    vllm_run = omni_run = vllm_wait = omni_wait = stage_wait = 0.0
    for line in raw.splitlines():
        ln = line.strip()
        if not ln or ln.startswith("#"):
            continue
        if "{" in ln and "}" in ln:
            idx = ln.index("{")
            end = ln.index("}", idx)
            name = ln[:idx].strip()
            rest = ln[end + 1 :].strip().split()
        else:
            parts = ln.split()
            if len(parts) < 2:
                continue
            name, rest = parts[0], parts[1:]
        if not rest:
            continue
        try:
            val = float(rest[0])
        except ValueError:
            continue
        if name == "vllm:num_requests_running":
            vllm_run += val
        elif name == "vllm_omni:num_requests_running":
            omni_run += val
        elif name == "vllm:num_requests_waiting":
            vllm_wait += val
        elif name == "vllm_omni:num_requests_waiting":
            omni_wait += val
        elif name == "vllm_omni:stage_waiting_requests":
            stage_wait += val

    running = int(round(max(vllm_run, omni_run)))
    waiting = int(round(max(vllm_wait, omni_wait, stage_wait)))
    return (running > 0 or waiting > 0), {"running": running, "waiting": waiting}


def detect_compute_device(preferred: str = "auto") -> str:
    """优先检测昇腾 NPU (npu:0)，其次 CUDA/CPU。"""
    pref = (preferred or "auto").strip()
    if pref != "auto":
        return pref
    try:
        import torch
        try:
            import torch_npu  # noqa: F401
        except ImportError:
            pass
        if hasattr(torch, "npu") and torch.npu.is_available():
            return "npu:0"
        if torch.cuda.is_available():
            return "cuda:0"
    except Exception:
        pass
    return "cpu"


def _patch_yue2_for_npu() -> None:
    """修补 YuE2 在昇腾 NPU 上可能不兼容的 SDPA GQA 与 CUDA 假设。"""
    import torch
    import torch.nn.functional as F

    try:
        from yue2 import modeling_yue2, nar, pipeline as yue2_pipeline, sampling as yue2_sampling
    except ImportError:
        return

    if not getattr(torch, "_yue2_npu_multinomial_patched", False):
        orig_multinomial = torch.multinomial

        def npu_safe_multinomial(input_tensor, num_samples, replacement=False, *, generator=None, out=None):
            if generator is not None and input_tensor.device.type == "npu" and generator.device.type != "npu":
                picked = orig_multinomial(input_tensor.cpu(), num_samples, replacement=replacement, generator=generator)
                res = picked.to(input_tensor.device)
                if out is not None:
                    out.copy_(res)
                    return out
                return res
            return orig_multinomial(input_tensor, num_samples, replacement=replacement, generator=generator, out=out)

        torch.multinomial = npu_safe_multinomial
        torch._yue2_npu_multinomial_patched = True

    if not getattr(yue2_sampling, "_npu_patched", False):
        orig_sync = yue2_sampling.synchronize

        def npu_safe_sync(device):
            dev = torch.device(device)
            if dev.type == "npu" and hasattr(torch, "npu"):
                torch.npu.synchronize(dev)
                return
            orig_sync(device)

        yue2_sampling.synchronize = npu_safe_sync
        yue2_pipeline.synchronize = npu_safe_sync
        yue2_sampling._npu_patched = True

    if not getattr(modeling_yue2, "_npu_patched", False):
        orig_sdpa = modeling_yue2.sdpa

        def npu_safe_sdpa(query, key, value, *, attn_mask=None, is_causal=False):
            if query.device.type == "npu" and query.shape[1] != key.shape[1]:
                groups = query.shape[1] // key.shape[1]
                key = key.repeat_interleave(groups, dim=1)
                value = value.repeat_interleave(groups, dim=1)
                return F.scaled_dot_product_attention(
                    query, key, value, attn_mask=attn_mask, is_causal=is_causal, enable_gqa=False
                )
            return orig_sdpa(query, key, value, attn_mask=attn_mask, is_causal=is_causal)

        modeling_yue2.sdpa = npu_safe_sdpa
        modeling_yue2._npu_patched = True

    if not getattr(nar, "_npu_patched", False):
        orig_attn = nar.attention

        def npu_safe_attention(q, k, v, *, causal=False, backend="sdpa", query_chunk_size=None):
            if q.device.type == "npu" and q.shape[1] != k.shape[1]:
                groups = q.shape[1] // k.shape[1]
                k = k.repeat_interleave(groups, dim=1)
                v = v.repeat_interleave(groups, dim=1)
            return orig_attn(q, k, v, causal=causal, backend=backend, query_chunk_size=query_chunk_size)

        nar.attention = npu_safe_attention
        nar._npu_patched = True


def _empty_device_cache(device_str: str) -> None:
    try:
        import torch
        if device_str.startswith("npu") and hasattr(torch, "npu"):
            torch.npu.empty_cache()
        elif device_str.startswith("cuda") and torch.cuda.is_available():
            torch.cuda.empty_cache()
    except Exception:
        pass


def _write_wav_bytes(arr: np.ndarray, sample_rate: int) -> bytes:
    buf = io.BytesIO()
    try:
        import soundfile as sf
        sf.write(buf, arr, sample_rate, format="WAV", subtype="PCM_16")
        return buf.getvalue()
    except ImportError:
        pcm = np.clip(arr, -1.0, 1.0)
        pcm16 = (pcm * 32767.0).astype(np.int16)
        channels = 1 if pcm16.ndim == 1 else pcm16.shape[1]
        with wave.open(buf, "wb") as wf:
            wf.setnchannels(channels)
            wf.setsampwidth(2)
            wf.setframerate(sample_rate)
            wf.writeframes(pcm16.tobytes())
        return buf.getvalue()


def encode_audio_bytes(audio: np.ndarray, sample_rate: int, fmt: str) -> bytes:
    """将浮点立体声波形编码为 flac / wav / mp3 字节流。"""
    norm_fmt = fmt.lower().strip()
    if norm_fmt not in {"flac", "wav", "mp3"}:
        raise ValueError(f"不支持的音频格式: {fmt}")
    arr = np.asarray(audio, dtype=np.float32)
    if arr.ndim == 2 and arr.shape[0] <= 8 and arr.shape[1] > arr.shape[0]:
        # soundfile 期望 [samples, channels]
        arr = arr.T
    if norm_fmt == "wav":
        return _write_wav_bytes(arr, sample_rate)
    if norm_fmt == "flac":
        import soundfile as sf
        buf = io.BytesIO()
        sf.write(buf, arr, sample_rate, format="FLAC", subtype="PCM_24")
        return buf.getvalue()
    # mp3 通过 ffmpeg 从内存 WAV 管道转码
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg:
        raise RuntimeError("转码 mp3 需要安装 ffmpeg")
    wav_bytes = _write_wav_bytes(arr, sample_rate)
    proc = subprocess.run(
        [ffmpeg, "-v", "error", "-nostdin", "-f", "wav", "-i", "pipe:0",
         "-c:a", "libmp3lame", "-b:a", "320k", "-f", "mp3", "pipe:1"],
        input=wav_bytes, capture_output=True, timeout=180, check=False,
    )
    if proc.returncode != 0 or not proc.stdout:
        err = proc.stderr.decode("utf-8", errors="replace")[-600:]
        raise RuntimeError(f"ffmpeg 转码 mp3 失败: {err}")
    return proc.stdout


def extract_abc_metadata(abc: str, labs: Optional[Dict[str, str]] = None) -> Tuple[Optional[int], Optional[str]]:
    """从 ABC 乐谱或 SheetSage2 lab 文本提取曲速 (BPM) 与调性。"""
    tempo: Optional[int] = None
    key: Optional[str] = None
    if abc:
        q_match = re.search(r"^Q:\s*(?:\d+/\d+\s*=\s*)?(\d+(?:\.\d+)?)", abc, re.MULTILINE)
        if q_match:
            try:
                tempo = int(round(float(q_match.group(1))))
            except ValueError:
                tempo = None
        k_match = re.search(r"^K:\s*([^\r\n%]+)", abc, re.MULTILINE)
        if k_match:
            key = k_match.group(1).strip() or None
    if labs:
        if key is None and labs.get("key"):
            first_line = labs["key"].strip().splitlines()[0]
            parts = first_line.split("\t")
            if len(parts) >= 3:
                key = parts[2].strip() or None
        if tempo is None and labs.get("beat"):
            times = []
            for line in labs["beat"].strip().splitlines():
                cols = line.split("\t")
                if cols:
                    try:
                        times.append(float(cols[0]))
                    except ValueError:
                        pass
            if len(times) >= 2:
                diffs = np.diff(times)
                diffs = diffs[diffs > 0.05]
                if len(diffs) > 0:
                    tempo = int(round(60.0 / float(np.median(diffs))))
    return tempo, key


@dataclass
class PlanResult:
    id: str
    abc: str
    cot: str
    elapsed_ms: int


@dataclass
class TranscribeResult:
    id: str
    abc: str
    duration_s: float
    tempo: Optional[int]
    key: Optional[str]
    elapsed_ms: int


@dataclass
class GenerationResult:
    id: str
    audio: np.ndarray
    sample_rate: int
    duration_s: float
    abc: str
    truncated: bool
    elapsed_ms: int


class MusicEngine:
    """单卡常驻 NPU 7 的 YuE2-3B + YuE2-Vae + SheetSage2 推理引擎。"""

    def __init__(
        self,
        yue2_dir: str = DEFAULT_YUE2_DIR,
        vae_dir: str = DEFAULT_VAE_DIR,
        sheetsage_dir: str = DEFAULT_SHEETSAGE_DIR,
        mert2_dir: str = DEFAULT_MERT2_DIR,
        device: str = "auto",
        offload_on_decode: bool = False,
        video_url: Optional[str] = None,
        video_busy_probe: Optional[Callable[[], Tuple[bool, Dict[str, int]]]] = None,
        video_poll_interval: Optional[float] = None,
        video_wait_max_s: Optional[float] = None,
    ) -> None:
        configure_music_logger()
        self.yue2_dir = os.getenv("YUE2_MODEL_DIR", yue2_dir)
        self.vae_dir = os.getenv("YUE2_VAE_DIR", vae_dir)
        self.sheetsage_dir = os.getenv("SHEETSAGE2_MODEL_DIR", sheetsage_dir)
        self.mert2_dir = os.getenv("MERT2_MODEL_DIR", mert2_dir)
        self.device_str = detect_compute_device(os.getenv("YUE2_DEVICE", device))
        self.offload_on_decode = offload_on_decode or os.getenv("YUE2_OFFLOAD_ON_DECODE", "0") == "1"
        raw_vurl = os.getenv("YUE2_VIDEO_URL", DEFAULT_VIDEO_URL) if video_url is None else video_url
        clean_vurl = (raw_vurl or "").strip()
        self.video_url = "" if clean_vurl.lower() in {"", "off", "none", "disabled", "false"} else clean_vurl.rstrip("/")
        self._video_busy_probe = video_busy_probe
        self.video_poll_interval = max(0.05, float(
            video_poll_interval if video_poll_interval is not None else os.getenv("YUE2_VIDEO_POLL_INTERVAL_S", "2.0")
        ))
        self.video_wait_max_s = max(0.0, float(
            video_wait_max_s if video_wait_max_s is not None else os.getenv("YUE2_VIDEO_WAIT_MAX_S", "0")
        ))
        self._lock = threading.Lock()
        self._state_lock = threading.Lock()
        self._npu7_active = False
        self._waiting_for_video = False
        self._active_job: Optional[Dict[str, Any]] = None
        self._lock_waiters = 0
        self._pipe = None
        self._sheetsage = None
        self.yue2_loaded = False
        self.vae_loaded = False
        self.sheetsage_loaded = False
        self.load_error: Optional[str] = None

    def _probe_video_busy(self) -> Tuple[bool, Dict[str, int]]:
        if self._video_busy_probe is not None:
            try:
                return self._video_busy_probe()
            except Exception:
                return False, {}
        return probe_video_busy(self.video_url)

    def _set_job_state(self, **fields: Any) -> Optional[Dict[str, Any]]:
        with self._state_lock:
            has_npu7 = "npu7_active" in fields
            if has_npu7:
                self._npu7_active = bool(fields.pop("npu7_active"))
            has_wait = "waiting_for_video" in fields
            if has_wait:
                self._waiting_for_video = bool(fields.pop("waiting_for_video"))
            if fields.get("clear_job"):
                self._active_job = None
                return None
            fields.pop("clear_job", None)
            if self._active_job is None:
                self._active_job = {}
            self._active_job.update(fields)
            snap = dict(self._active_job)
            if has_wait or "waiting_for_video" not in snap:
                snap["waiting_for_video"] = self._waiting_for_video
            if has_npu7 or "npu7_active" not in snap:
                snap["npu7_active"] = self._npu7_active
            return snap

    @staticmethod
    def _emit_progress(on_progress: Optional[Callable[[Dict[str, Any]], None]], snap: Optional[Dict[str, Any]]) -> None:
        if on_progress is not None and snap is not None:
            try:
                on_progress(dict(snap))
            except Exception:
                pass

    @staticmethod
    def _check_cancelled(cancelled: Optional[Callable[[], bool]], reason: str) -> None:
        if cancelled is not None and cancelled():
            raise GenerationCancelledError(reason)

    def _acquire_lock_cancellable(self, cancelled: Optional[Callable[[], bool]]) -> None:
        with self._state_lock:
            self._lock_waiters += 1
        try:
            while True:
                self._check_cancelled(cancelled, "任务在排队等待引擎锁期间已取消")
                if self._lock.acquire(timeout=0.2):
                    if cancelled is not None and cancelled():
                        self._lock.release()
                        raise GenerationCancelledError("任务在获取引擎锁前已取消")
                    return
        finally:
            with self._state_lock:
                self._lock_waiters = max(0, self._lock_waiters - 1)

    def _wait_for_video_idle(
        self,
        req_id: str,
        kind: str,
        cancelled: Optional[Callable[[], bool]],
        on_progress: Optional[Callable[[Dict[str, Any]], None]],
    ) -> None:
        if not self.video_url and self._video_busy_probe is None:
            return
        busy, info = self._probe_video_busy()
        if not busy:
            return
        snap = self._set_job_state(
            id=req_id, kind=kind, stage="waiting_npu",
            abc_tokens=0, semantic_tokens=0,
            npu7_active=False, waiting_for_video=True,
            started_at=time.time(),
        )
        self._emit_progress(on_progress, snap)
        logger.info(
            "[%s] 检测到 NPU 7 正在执行 MiniMax-H3 视频任务 (running=%d waiting=%d)，排队等待释放...",
            req_id, info.get("running", 0), info.get("waiting", 0),
        )
        wait_start = time.monotonic()
        last_probe = wait_start
        try:
            while True:
                self._check_cancelled(cancelled, "任务在等待 NPU 7 释放期间已取消")
                now_m = time.monotonic()
                if self.video_wait_max_s > 0 and (now_m - wait_start) >= self.video_wait_max_s:
                    logger.warning("[%s] 等待视频释放已达上限 %.1fs，继续尝试推理", req_id, self.video_wait_max_s)
                    return
                if (now_m - last_probe) >= self.video_poll_interval:
                    last_probe = now_m
                    busy, _ = self._probe_video_busy()
                    if not busy:
                        logger.info("[%s] 检测到 NPU 7 视频任务已空闲，立即启动音乐推理", req_id)
                        return
                time.sleep(min(0.2, self.video_poll_interval))
        finally:
            self._set_job_state(waiting_for_video=False)

    def get_status(self) -> Dict[str, Any]:
        """返回当前 YuE2 引擎占用、排队数及 MiniMax-H3 共卡忙碌状态。"""
        with self._state_lock:
            job = dict(self._active_job) if self._active_job is not None else None
            npu7_active = self._npu7_active
            waiting_for_video = self._waiting_for_video
            lock_waiters = self._lock_waiters
        video_busy, vinfo = self._probe_video_busy()
        ready = bool(self.yue2_loaded and self.vae_loaded and self.sheetsage_loaded)
        return {
            "ready": ready,
            "device": self.device_str,
            "busy": job is not None,
            "npu7_active": npu7_active,
            "waiting_for_video": waiting_for_video,
            "video_busy": video_busy,
            "video_running": vinfo.get("running", 0),
            "video_waiting": vinfo.get("waiting", 0),
            "lock_waiters": lock_waiters,
            "active_job": job,
        }

    def ensure_loaded(self) -> None:
        """线程安全地将三个模型全部加载并常驻目标计算设备。"""
        if self.yue2_loaded and self.vae_loaded and self.sheetsage_loaded:
            return
        with self._lock:
            self._load_locked()

    def _load_locked(self) -> None:
        import torch
        if not (self.yue2_loaded and self.vae_loaded):
            t0 = time.perf_counter()
            logger.info("正在加载 YuE2-3B (%s) 与 YuE2-Vae (%s) 至 %s...", self.yue2_dir, self.vae_dir, self.device_str)
            _patch_yue2_for_npu()
            from yue2 import YuE2Pipeline
            from yue2.modeling_vae import YuE2VAE

            pipe = YuE2Pipeline.from_pretrained(
                self.yue2_dir,
                vae=self.vae_dir,
                device=self.device_str,
                backend="torch-eager",
                local_files_only=True,
                verify_hashes=False,
                progress=False,
            )
            pipe._load_model()
            pipe._vae = YuE2VAE.from_pretrained(
                self.vae_dir,
                decoder_only=True,
                device=pipe.device,
                local_files_only=True,
            )
            self._pipe = pipe
            self.yue2_loaded = pipe._model is not None
            self.vae_loaded = pipe._vae is not None
            logger.info("YuE2-3B + YuE2-Vae 常驻加载完成，耗时 %.2fs", time.perf_counter() - t0)

        if not self.sheetsage_loaded:
            t1 = time.perf_counter()
            logger.info("正在加载 SheetSage2 (%s) 至 %s...", self.sheetsage_dir, self.device_str)
            from transformers import AutoModel

            ss_kwargs: Dict[str, Any] = {
                "local_files_only": True,
                "trust_remote_code": True,
            }
            for cand in (self.mert2_dir, "/mnt/data/srvor/weights/MERT-v2-FullSong"):
                if cand and Path(cand).is_dir():
                    ss_kwargs["base_model_path"] = cand
                    break

            model = AutoModel.from_pretrained(
                self.sheetsage_dir,
                **ss_kwargs,
            ).eval().to(torch.device(self.device_str))
            self._sheetsage = model
            self.sheetsage_loaded = True
            logger.info("SheetSage2 常驻加载完成，耗时 %.2fs", time.perf_counter() - t1)
        self.load_error = None


    def _decode_resident(self, latents: np.ndarray) -> np.ndarray:
        """在不卸载常驻模型的前提下执行 VAE 分块解码；若遇显存不足则自动回退 offload。"""
        import torch
        pipe = self._pipe
        z = torch.as_tensor(latents, dtype=torch.float32)
        if z.ndim == 2 and z.shape[1] == 64:
            z = z.T.unsqueeze(0)
        if z.ndim != 3 or z.shape[0] != 1 or z.shape[1] != 64:
            raise ValueError("Expected latents [T,64] or [1,64,T]")
        if self.offload_on_decode:
            audio = pipe.decode(latents)
            pipe._model.to(pipe.device)
            pipe._vae.to(pipe.device)
            _empty_device_cache(self.device_str)
            return audio
        try:
            pipe._vae.to(pipe.device)
            with torch.inference_mode():
                audio = pipe._vae.decode_tiled(
                    z, core_frames=pipe.vae_core_frames, halo_frames=16, output_device="cpu"
                )
            if not torch.isfinite(audio).all():
                raise ValueError("VAE produced non-finite audio")
            _empty_device_cache(self.device_str)
            return audio[0].float().clamp(-1, 1).T.contiguous().numpy()
        except RuntimeError as exc:
            if "memory" not in str(exc).lower() and "oom" not in str(exc).lower():
                raise
            logger.warning("常驻 VAE 解码触发显存紧张，自动切换临时 CPU offload: %s", exc)
            _empty_device_cache(self.device_str)
            audio = pipe.decode(latents)
            pipe._model.to(pipe.device)
            pipe._vae.to(pipe.device)
            _empty_device_cache(self.device_str)
            return audio

    def _sampling_overrides(
        self,
        *,
        temperature: Optional[float] = None,
        top_p: Optional[float] = None,
        max_new_tokens: Optional[int] = None,
        base_min_tokens: int = 200,
    ) -> Optional[Dict[str, Any]]:
        overrides: Dict[str, Any] = {}
        if temperature is not None:
            overrides["temperature"] = float(temperature)
        if top_p is not None:
            overrides["top_p"] = float(top_p)
        if max_new_tokens is not None:
            max_tok = int(max_new_tokens)
            overrides["max_tokens"] = max_tok
            if max_tok < base_min_tokens:
                overrides["min_tokens"] = max(0, min(base_min_tokens, max_tok))
        return overrides or None

    def plan(
        self,
        *,
        style: str,
        lyrics: str,
        cot: str = "full",
        seed: Optional[int] = None,
        temperature: Optional[float] = None,
        top_p: Optional[float] = None,
        cfg_scale: Optional[float] = None,
        cancelled: Optional[Callable[[], bool]] = None,
        on_progress: Optional[Callable[[Dict[str, Any]], None]] = None,
        req_id: Optional[str] = None,
    ) -> PlanResult:
        """执行第一阶段 ABC 乐谱规划。"""
        self._check_cancelled(cancelled, "乐谱规划在初始化前已取消")
        self.ensure_loaded()
        job_id = req_id or f"plan-{uuid.uuid4().hex[:12]}"
        used_seed = int(seed) if seed is not None and int(seed) >= 0 else random.randint(1, 2**31 - 1)
        t0 = time.perf_counter()
        abc_sampling = self._sampling_overrides(temperature=temperature, top_p=top_p, base_min_tokens=32)
        stage_ref = ["abc"]
        self._acquire_lock_cancellable(cancelled)
        try:
            self._wait_for_video_idle(job_id, "plan", cancelled, on_progress)
            snap = self._set_job_state(
                id=job_id, kind="plan", stage="abc",
                abc_tokens=0, semantic_tokens=0,
                npu7_active=True, waiting_for_video=False,
                started_at=time.time(),
            )
            self._emit_progress(on_progress, snap)
            logger.info("[%s] 开始乐谱规划 cot=%s seed=%d", job_id, cot, used_seed)
            from yue2.protocol import SongRequest
            request = SongRequest(
                style=style, lyrics=lyrics, cot=cot, seed=used_seed,
                cfg_scale=cfg_scale, id=job_id,
            )
            counter = {"n": 0}

            def on_tok(phase: str, _tok: int) -> None:
                counter["n"] += 1
                if counter["n"] % 25 == 0:
                    self._emit_progress(on_progress, self._set_job_state(abc_tokens=counter["n"]))
                if counter["n"] % 150 == 0:
                    logger.info("[%s] %s 已生成 %d tokens", job_id, phase, counter["n"])

            plan_obj = self._pipe.plan(
                request=request, abc_sampling=abc_sampling, cancelled=cancelled, on_token=on_tok,
            )
        except InterruptedError as exc:
            elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
            logger.warning("[%s] 任务已中止 stage=%s elapsed=%dms (%s)", job_id, stage_ref[0], elapsed_ms, exc)
            raise GenerationCancelledError(str(exc) or "乐谱规划已中止") from exc
        finally:
            self._set_job_state(npu7_active=False, waiting_for_video=False, clear_job=True)
            _empty_device_cache(self.device_str)
            self._lock.release()
        elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
        abc_text = plan_obj.abc or ""
        logger.info("[%s] 乐谱规划完成 abc_len=%d elapsed=%dms", job_id, len(abc_text), elapsed_ms)
        return PlanResult(id=job_id, abc=abc_text, cot=cot, elapsed_ms=elapsed_ms)

    def transcribe(
        self,
        audio_path: str,
        *,
        melody_only: bool = False,
        cancelled: Optional[Callable[[], bool]] = None,
        on_progress: Optional[Callable[[Dict[str, Any]], None]] = None,
        req_id: Optional[str] = None,
    ) -> TranscribeResult:
        """使用 SheetSage2 对上传音频提取 ABC 乐谱、曲速与调性。"""
        self._check_cancelled(cancelled, "音频转谱在初始化前已取消")
        self.ensure_loaded()
        job_id = req_id or f"tr-{uuid.uuid4().hex[:12]}"
        t0 = time.perf_counter()
        self._acquire_lock_cancellable(cancelled)
        try:
            self._wait_for_video_idle(job_id, "transcribe", cancelled, on_progress)
            self._check_cancelled(cancelled, "音频转谱在开始前已取消")
            snap = self._set_job_state(
                id=job_id, kind="transcribe", stage="transcribe",
                abc_tokens=0, semantic_tokens=0,
                npu7_active=True, waiting_for_video=False,
                started_at=time.time(),
            )
            self._emit_progress(on_progress, snap)
            logger.info("[%s] 开始 SheetSage2 音频转谱 file=%s melody_only=%s", job_id, audio_path, melody_only)
            result = self._sheetsage.transcribe(
                audio_path,
                output_dir=None,
                dtype="fp32",
                melody_only=melody_only,
            )
            self._check_cancelled(cancelled, "音频转谱在返回前已取消")
        except InterruptedError as exc:
            elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
            logger.warning("[%s] 任务已中止 stage=transcribe elapsed=%dms (%s)", job_id, elapsed_ms, exc)
            raise GenerationCancelledError(str(exc) or "音频转谱已中止") from exc
        finally:
            self._set_job_state(npu7_active=False, waiting_for_video=False, clear_job=True)
            _empty_device_cache(self.device_str)
            self._lock.release()
        elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
        abc_text = (result.get("abc") or "").strip()
        if not abc_text:
            reason = result.get("abc_error") or "SheetSage2 未能从音频提取有效 ABC 乐谱"
            raise RuntimeError(reason)
        duration_s = round(float(result.get("duration_seconds") or 0.0), 3)
        tempo, key = extract_abc_metadata(abc_text, result.get("labs"))
        logger.info(
            "[%s] SheetSage2 转谱完成 duration=%.2fs tempo=%s key=%s elapsed=%dms",
            job_id, duration_s, tempo, key, elapsed_ms,
        )
        return TranscribeResult(
            id=job_id, abc=abc_text, duration_s=duration_s,
            tempo=tempo, key=key, elapsed_ms=elapsed_ms,
        )

    def generate(
        self,
        *,
        style: str,
        lyrics: str,
        cot: str = "full",
        abc: Optional[str] = None,
        seed: Optional[int] = None,
        cfg_scale: Optional[float] = None,
        temperature: Optional[float] = None,
        top_p: Optional[float] = None,
        max_new_tokens: Optional[int] = None,
        cancelled: Optional[Callable[[], bool]] = None,
        on_progress: Optional[Callable[[Dict[str, Any]], None]] = None,
        req_id: Optional[str] = None,
    ) -> GenerationResult:
        """执行完整全曲推理（ABC 规划/外置乐谱 -> Semantic -> NAR -> 48kHz VAE 解码）。"""
        self._check_cancelled(cancelled, "音乐生成在初始化前已取消")
        self.ensure_loaded()
        job_id = req_id or f"song-{uuid.uuid4().hex[:12]}"
        used_seed = int(seed) if seed is not None and int(seed) >= 0 else random.randint(1, 2**31 - 1)
        clean_abc = abc.strip() if isinstance(abc, str) and abc.strip() else None
        if clean_abc is not None and cot == "off":
            cot = "melody"
        semantic_sampling = self._sampling_overrides(
            temperature=temperature, top_p=top_p, max_new_tokens=max_new_tokens, base_min_tokens=200
        )
        t0 = time.perf_counter()
        stage_ref = ["abc"]
        self._acquire_lock_cancellable(cancelled)
        try:
            self._wait_for_video_idle(job_id, "generate", cancelled, on_progress)
            self._check_cancelled(cancelled, "音乐生成在开始前已取消")
            init_stage = "semantic" if (clean_abc is not None or cot == "off") else "abc"
            stage_ref[0] = init_stage
            snap = self._set_job_state(
                id=job_id, kind="generate", stage=init_stage,
                abc_tokens=0, semantic_tokens=0,
                npu7_active=True, waiting_for_video=False,
                started_at=time.time(),
            )
            self._emit_progress(on_progress, snap)
            logger.info(
                "[%s] 开始音乐生成 cot=%s seed=%d has_abc=%s max_new_tokens=%s",
                job_id, cot, used_seed, bool(clean_abc), max_new_tokens,
            )
            from yue2.protocol import SongRequest
            request = SongRequest(
                style=style, lyrics=lyrics, cot=cot, seed=used_seed,
                abc=clean_abc, cfg_scale=cfg_scale, id=job_id,
            )
            counter = {"abc": 0, "semantic": 0}

            def on_tok(phase: str, _tok: int) -> None:
                counter[phase] = counter.get(phase, 0) + 1
                if counter[phase] % 25 == 0:
                    key = "abc_tokens" if phase == "abc" else "semantic_tokens"
                    self._emit_progress(on_progress, self._set_job_state(stage=phase, **{key: counter[phase]}))
                if counter[phase] % 250 == 0:
                    logger.info("[%s] 阶段=%s 已生成 %d tokens", job_id, phase, counter[phase])

            plan_obj = self._pipe.plan(request=request, cancelled=cancelled, on_token=on_tok)
            logger.info("[%s] Stage1 ABC 完成 (%d tokens), 开始 Stage2 Semantic...", job_id, len(plan_obj.abc_ids))
            stage_ref[0] = "semantic"
            self._emit_progress(
                on_progress,
                self._set_job_state(stage="semantic", abc_tokens=len(plan_obj.abc_ids)),
            )
            if semantic_sampling and "max_tokens" in semantic_sampling:
                from yue2.protocol import CONTEXT
                budget = max(1, CONTEXT - len(plan_obj.prefix))
                if semantic_sampling["max_tokens"] > budget:
                    semantic_sampling["max_tokens"] = budget
                    semantic_sampling["min_tokens"] = min(semantic_sampling.get("min_tokens", 200), budget)
            semantic = self._pipe.generate_semantic(
                plan_obj, sampling=semantic_sampling, cancelled=cancelled, on_token=on_tok,
            )
            logger.info("[%s] Stage2 Semantic 完成 (%d tokens), 开始 Stage3 NAR...", job_id, len(semantic.tokens))
            stage_ref[0] = "nar"
            self._emit_progress(
                on_progress,
                self._set_job_state(stage="nar", semantic_tokens=len(semantic.tokens)),
            )
            latents = self._pipe.synthesize(semantic, cancelled=cancelled)
            self._check_cancelled(cancelled, "音乐生成在 VAE 解码前已取消")
            logger.info("[%s] Stage3 NAR 完成 (shape=%s), 开始 Stage4 VAE 解码...", job_id, getattr(latents, "shape", None))
            stage_ref[0] = "vae"
            self._emit_progress(on_progress, self._set_job_state(stage="vae"))
            audio = self._decode_resident(latents)
        except InterruptedError as exc:
            elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
            logger.warning("[%s] 任务已中止 stage=%s elapsed=%dms (%s)", job_id, stage_ref[0], elapsed_ms, exc)
            raise GenerationCancelledError(str(exc) or "音乐生成已中止") from exc
        finally:
            self._set_job_state(npu7_active=False, waiting_for_video=False, clear_job=True)
            _empty_device_cache(self.device_str)
            self._lock.release()
        elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
        duration_s = round(float(len(audio) / 48000.0), 3)
        truncated = bool(plan_obj.truncated or semantic.truncated)
        logger.info("[%s] 音乐生成完成 duration=%.2fs truncated=%s elapsed=%dms", job_id, duration_s, truncated, elapsed_ms)
        return GenerationResult(
            id=job_id,
            audio=audio,
            sample_rate=48000,
            duration_s=duration_s,
            abc=plan_obj.abc or "",
            truncated=truncated,
            elapsed_ms=elapsed_ms,
        )
