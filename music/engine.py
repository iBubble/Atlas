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
            file_handler = logging.FileHandler(target, encoding="utf-8")
            file_handler.setFormatter(fmt)
            logger.addHandler(file_handler)
        except OSError as exc:
            logger.warning("无法写入音乐日志文件 %s: %s", target, exc)
    return logger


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
    ) -> None:
        configure_music_logger()
        self.yue2_dir = os.getenv("YUE2_MODEL_DIR", yue2_dir)
        self.vae_dir = os.getenv("YUE2_VAE_DIR", vae_dir)
        self.sheetsage_dir = os.getenv("SHEETSAGE2_MODEL_DIR", sheetsage_dir)
        self.mert2_dir = os.getenv("MERT2_MODEL_DIR", mert2_dir)
        self.device_str = detect_compute_device(os.getenv("YUE2_DEVICE", device))
        self.offload_on_decode = offload_on_decode or os.getenv("YUE2_OFFLOAD_ON_DECODE", "0") == "1"
        self._lock = threading.Lock()
        self._pipe = None
        self._sheetsage = None
        self.yue2_loaded = False
        self.vae_loaded = False
        self.sheetsage_loaded = False
        self.load_error: Optional[str] = None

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
    ) -> PlanResult:
        """执行第一阶段 ABC 乐谱规划。"""
        self.ensure_loaded()
        req_id = f"plan-{uuid.uuid4().hex[:12]}"
        used_seed = int(seed) if seed is not None and int(seed) >= 0 else random.randint(1, 2**31 - 1)
        t0 = time.perf_counter()
        abc_sampling = self._sampling_overrides(temperature=temperature, top_p=top_p, base_min_tokens=32)
        with self._lock:
            logger.info("[%s] 开始乐谱规划 cot=%s seed=%d", req_id, cot, used_seed)
            from yue2.protocol import SongRequest
            request = SongRequest(
                style=style, lyrics=lyrics, cot=cot, seed=used_seed,
                cfg_scale=cfg_scale, id=req_id,
            )
            counter = {"n": 0}

            def on_tok(phase: str, _tok: int) -> None:
                counter["n"] += 1
                if counter["n"] % 150 == 0:
                    logger.info("[%s] %s 已生成 %d tokens", req_id, phase, counter["n"])

            plan_obj = self._pipe.plan(request=request, abc_sampling=abc_sampling, on_token=on_tok)
            _empty_device_cache(self.device_str)
        elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
        abc_text = plan_obj.abc or ""
        logger.info("[%s] 乐谱规划完成 abc_len=%d elapsed=%dms", req_id, len(abc_text), elapsed_ms)
        return PlanResult(id=req_id, abc=abc_text, cot=cot, elapsed_ms=elapsed_ms)

    def transcribe(self, audio_path: str, *, melody_only: bool = False) -> TranscribeResult:
        """使用 SheetSage2 对上传音频提取 ABC 乐谱、曲速与调性。"""
        self.ensure_loaded()
        req_id = f"tr-{uuid.uuid4().hex[:12]}"
        t0 = time.perf_counter()
        with self._lock:
            logger.info("[%s] 开始 SheetSage2 音频转谱 file=%s melody_only=%s", req_id, audio_path, melody_only)
            result = self._sheetsage.transcribe(
                audio_path,
                output_dir=None,
                dtype="fp32",
                melody_only=melody_only,
            )
            _empty_device_cache(self.device_str)
        elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
        abc_text = (result.get("abc") or "").strip()
        if not abc_text:
            reason = result.get("abc_error") or "SheetSage2 未能从音频提取有效 ABC 乐谱"
            raise RuntimeError(reason)
        duration_s = round(float(result.get("duration_seconds") or 0.0), 3)
        tempo, key = extract_abc_metadata(abc_text, result.get("labs"))
        logger.info(
            "[%s] SheetSage2 转谱完成 duration=%.2fs tempo=%s key=%s elapsed=%dms",
            req_id, duration_s, tempo, key, elapsed_ms,
        )
        return TranscribeResult(
            id=req_id, abc=abc_text, duration_s=duration_s,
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
    ) -> GenerationResult:
        """执行完整全曲推理（ABC 规划/外置乐谱 -> Semantic -> NAR -> 48kHz VAE 解码）。"""
        self.ensure_loaded()
        req_id = f"song-{uuid.uuid4().hex[:12]}"
        used_seed = int(seed) if seed is not None and int(seed) >= 0 else random.randint(1, 2**31 - 1)
        clean_abc = abc.strip() if isinstance(abc, str) and abc.strip() else None
        if clean_abc is not None and cot == "off":
            cot = "melody"
        semantic_sampling = self._sampling_overrides(
            temperature=temperature, top_p=top_p, max_new_tokens=max_new_tokens, base_min_tokens=200
        )
        t0 = time.perf_counter()
        with self._lock:
            logger.info(
                "[%s] 开始音乐生成 cot=%s seed=%d has_abc=%s max_new_tokens=%s",
                req_id, cot, used_seed, bool(clean_abc), max_new_tokens,
            )
            from yue2.protocol import SongRequest
            request = SongRequest(
                style=style, lyrics=lyrics, cot=cot, seed=used_seed,
                abc=clean_abc, cfg_scale=cfg_scale, id=req_id,
            )
            counter = {"abc": 0, "semantic": 0}

            def on_tok(phase: str, _tok: int) -> None:
                counter[phase] = counter.get(phase, 0) + 1
                if counter[phase] % 250 == 0:
                    logger.info("[%s] 阶段=%s 已生成 %d tokens", req_id, phase, counter[phase])

            plan_obj = self._pipe.plan(request=request, on_token=on_tok)
            logger.info("[%s] Stage1 ABC 完成 (%d tokens), 开始 Stage2 Semantic...", req_id, len(plan_obj.abc_ids))
            if semantic_sampling and "max_tokens" in semantic_sampling:
                from yue2.protocol import CONTEXT
                budget = max(1, CONTEXT - len(plan_obj.prefix))
                if semantic_sampling["max_tokens"] > budget:
                    semantic_sampling["max_tokens"] = budget
                    semantic_sampling["min_tokens"] = min(semantic_sampling.get("min_tokens", 200), budget)
            semantic = self._pipe.generate_semantic(plan_obj, sampling=semantic_sampling, on_token=on_tok)
            logger.info("[%s] Stage2 Semantic 完成 (%d tokens), 开始 Stage3 NAR...", req_id, len(semantic.tokens))
            latents = self._pipe.synthesize(semantic)
            logger.info("[%s] Stage3 NAR 完成 (shape=%s), 开始 Stage4 VAE 解码...", req_id, getattr(latents, "shape", None))
            audio = self._decode_resident(latents)
            _empty_device_cache(self.device_str)
        elapsed_ms = int(round((time.perf_counter() - t0) * 1000))
        duration_s = round(float(len(audio) / 48000.0), 3)
        truncated = bool(plan_obj.truncated or semantic.truncated)
        logger.info("[%s] 音乐生成完成 duration=%.2fs truncated=%s elapsed=%dms", req_id, duration_s, truncated, elapsed_ms)
        return GenerationResult(
            id=req_id,
            audio=audio,
            sample_rate=48000,
            duration_s=duration_s,
            abc=plan_obj.abc or "",
            truncated=truncated,
            elapsed_ms=elapsed_ms,
        )
