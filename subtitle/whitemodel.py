"""纯 CPU ONNX 3D 白模驱动视频生成引擎（Zero-PyTorch, Zero-NPU）。"""

from __future__ import annotations

import base64
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
import io
import json
import logging
import os
import queue
import subprocess
import threading
import time
from typing import Any, Dict, Iterator, List, Optional, Tuple

import av
import numpy as np
import onnxruntime as ort
from PIL import Image

from whitemodel_shader import (
    compose_clay_frame,
    interpolate_sequence,
    resolve_clip_duration,
    resolve_target_canvas,
)

logger = logging.getLogger("srvor-whitemodel")

DEFAULT_MODEL_DIR = "/mnt/data/srvor/subtitle/models/whitemodel"
DEPTH_MODEL_FILE = "depth_anything_v2_small_q8.onnx"
RMBG_MODEL_FILE = "rmbg_1_4_q8.onnx"
ALLOWED_MODES = ("subject_clay", "full_clay", "passthrough")
MAX_OUTPUT_BYTES = 48 * 1024 * 1024


class WhiteModelEngine:
    """线程安全的懒加载 ONNX CPU 并发会话池推理引擎（Depth-Anything-V2-Small + RMBG-1.4）。"""

    def __init__(
        self,
        model_dir: Optional[str] = None,
        cpu_threads: Optional[int] = None,
        workers: Optional[int] = None,
    ):
        self.model_dir = model_dir or os.getenv("WHITEMODEL_MODEL_DIR", DEFAULT_MODEL_DIR)
        self.workers = workers or max(1, min(4, int(os.getenv("WHITEMODEL_WORKERS", "3"))))
        self.cpu_threads = cpu_threads or max(4, min(24, int(os.getenv("WHITEMODEL_CPU_THREADS", "12"))))
        self._lock = threading.Lock()
        self._depth_pool: Optional[queue.Queue[ort.InferenceSession]] = None
        self._rmbg_pool: Optional[queue.Queue[ort.InferenceSession]] = None

    @property
    def ready(self) -> bool:
        return (
            os.path.isfile(os.path.join(self.model_dir, DEPTH_MODEL_FILE))
            and os.path.isfile(os.path.join(self.model_dir, RMBG_MODEL_FILE))
        )

    def _new_session(self, filename: str) -> ort.InferenceSession:
        path = os.path.join(self.model_dir, filename)
        if not os.path.isfile(path):
            raise FileNotFoundError(f"缺少白模推理权重文件: {path}")
        opts = ort.SessionOptions()
        opts.intra_op_num_threads = self.cpu_threads
        opts.inter_op_num_threads = 1
        opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
        return ort.InferenceSession(path, sess_options=opts, providers=["CPUExecutionProvider"])

    def ensure_loaded(self, need_rmbg: bool = True) -> None:
        with self._lock:
            if self._depth_pool is None:
                pool: queue.Queue[ort.InferenceSession] = queue.Queue()
                for _ in range(self.workers):
                    pool.put(self._new_session(DEPTH_MODEL_FILE))
                self._depth_pool = pool
                logger.info("已加载深度估计 ONNX 会话池 (%d workers × %d threads)", self.workers, self.cpu_threads)
            if need_rmbg and self._rmbg_pool is None:
                rpool: queue.Queue[ort.InferenceSession] = queue.Queue()
                for _ in range(self.workers):
                    rpool.put(self._new_session(RMBG_MODEL_FILE))
                self._rmbg_pool = rpool
                logger.info("已加载前景分割 ONNX 会话池 (%d workers × %d threads)", self.workers, self.cpu_threads)

    @contextmanager
    def _borrow(self, pool: queue.Queue[ort.InferenceSession]) -> Iterator[ort.InferenceSession]:
        sess = pool.get()
        try:
            yield sess
        finally:
            pool.put(sess)

    def infer_depth(self, rgb: np.ndarray) -> np.ndarray:
        self.ensure_loaded(need_rmbg=False)
        assert self._depth_pool is not None
        h, w = rgb.shape[:2]
        # ViT-S/14 要求输入宽高均为 14 的倍数
        scale = 518.0 / float(max(h, w))
        in_w = max(14, int(round(w * scale / 14.0)) * 14)
        in_h = max(14, int(round(h * scale / 14.0)) * 14)
        img = Image.fromarray(rgb).resize((in_w, in_h), Image.BILINEAR)
        arr = np.asarray(img, dtype=np.float32) / 255.0
        mean = np.array([0.485, 0.456, 0.406], dtype=np.float32)
        std = np.array([0.229, 0.224, 0.225], dtype=np.float32)
        tensor = np.transpose((arr - mean) / std, (2, 0, 1))[None, ...]
        with self._borrow(self._depth_pool) as sess:
            inp_name = sess.get_inputs()[0].name
            out_name = sess.get_outputs()[0].name
            pred = sess.run([out_name], {inp_name: tensor})[0]
        depth_2d = np.squeeze(pred).astype(np.float32)
        d_min, d_max = float(depth_2d.min()), float(depth_2d.max())
        norm = ((depth_2d - d_min) / (d_max - d_min + 1e-6)).astype(np.float32)
        resized = Image.fromarray(norm, mode="F").resize((w, h), Image.BILINEAR)
        return np.clip(np.asarray(resized, dtype=np.float32), 0.0, 1.0)

    def infer_mask(self, rgb: np.ndarray) -> np.ndarray:
        self.ensure_loaded(need_rmbg=True)
        assert self._rmbg_pool is not None
        h, w = rgb.shape[:2]
        img = Image.fromarray(rgb).resize((1024, 1024), Image.BILINEAR)
        arr = (np.asarray(img, dtype=np.float32) / 255.0) - 0.5
        tensor = np.transpose(arr, (2, 0, 1))[None, ...]
        with self._borrow(self._rmbg_pool) as sess:
            inp_name = sess.get_inputs()[0].name
            out_name = sess.get_outputs()[0].name
            pred = sess.run([out_name], {inp_name: tensor})[0]
        mask_2d = np.squeeze(pred).astype(np.float32)
        m_min, m_max = float(mask_2d.min()), float(mask_2d.max())
        if m_max > 1.0 or m_min < 0.0:
            mask_2d = (mask_2d - m_min) / (m_max - m_min + 1e-6)
        mask_2d = np.clip(mask_2d, 0.0, 1.0)
        resized = Image.fromarray((mask_2d * 255.0).round().astype(np.uint8)).resize((w, h), Image.BILINEAR)
        return np.asarray(resized, dtype=np.float32) / 255.0


def _png_b64(rgb: np.ndarray) -> str:
    buf = io.BytesIO()
    Image.fromarray(rgb).save(buf, format="PNG")
    return base64.b64encode(buf.getvalue()).decode("ascii")


def probe_video_meta(video_path: str, ffprobe_bin: str = "/usr/bin/ffprobe") -> Dict[str, Any]:
    """探测输入视频宽高、原始时长、帧率及音轨状态。"""
    cmd = [
        ffprobe_bin, "-v", "error",
        "-show_entries", "stream=codec_type,width,height,r_frame_rate,duration:format=duration",
        "-of", "json", video_path,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, check=True)
    data = json.loads(res.stdout or "{}")
    width, height, has_audio, dur = 0, 0, False, 0.0
    for st in data.get("streams") or []:
        if st.get("codec_type") == "video" and st.get("width") and st.get("height"):
            width, height = int(st["width"]), int(st["height"])
            if st.get("duration") not in (None, "", "N/A"):
                dur = float(st["duration"])
        elif st.get("codec_type") == "audio":
            has_audio = True
    if dur <= 0:
        fmt_dur = (data.get("format") or {}).get("duration")
        if fmt_dur not in (None, "", "N/A"):
            dur = float(fmt_dur)
    if width <= 0 or height <= 0:
        raise ValueError("输入文件不包含有效的视频画面流")
    return {"width": width, "height": height, "duration": dur, "has_audio": has_audio}


def _normalize_to_mp4(
    src_path: str, dst_path: str, out_w: int, out_h: int, clip_dur: float,
    keep_audio: bool, has_audio: bool, ffmpeg_bin: str = "/usr/bin/ffmpeg",
) -> None:
    """将任意视频规范化为 24fps、32倍数分辨率、2~15s、H.264 MP4。"""
    threads = max(1, min(16, int(os.getenv("SUBTITLE_FFMPEG_THREADS", "8"))))
    vf = (
        f"fps=24,scale={out_w}:{out_h}:force_original_aspect_ratio=decrease,"
        f"pad={out_w}:{out_h}:(ow-iw)/2:(oh-ih)/2:color=black,"
        f"tpad=stop_mode=clone:stop_duration=3.0"
    )
    cmd = [
        ffmpeg_bin, "-y", "-i", src_path, "-t", f"{clip_dur:.3f}",
        "-vf", vf, "-r", "24", "-c:v", "libx264", "-preset", "fast",
        "-crf", "17", "-pix_fmt", "yuv420p", "-threads", str(threads),
    ]
    if keep_audio and has_audio:
        cmd.extend(["-af", "apad", "-c:a", "aac", "-b:a", "128k"])
    else:
        cmd.append("-an")
    cmd.extend(["-movflags", "+faststart", dst_path])
    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if res.returncode != 0 or not os.path.isfile(dst_path):
        raise RuntimeError(f"视频规范化失败: {(res.stderr or '')[-400:]}")


def _encode_frames_to_mp4(
    frames: List[np.ndarray], audio_src: Optional[str], out_path: str,
    crf: int = 18, ffmpeg_bin: str = "/usr/bin/ffmpeg",
) -> None:
    """将 RGB 帧序列编码为 H.264 MP4（可选无损复用规范化后的 AAC 音轨）。"""
    h, w = frames[0].shape[:2]
    threads = max(1, min(16, int(os.getenv("SUBTITLE_FFMPEG_THREADS", "8"))))
    cmd = [
        ffmpeg_bin, "-y", "-f", "rawvideo", "-vcodec", "rawvideo",
        "-pix_fmt", "rgb24", "-s", f"{w}x{h}", "-r", "24", "-i", "pipe:0",
    ]
    if audio_src:
        cmd.extend(["-i", audio_src, "-map", "0:v:0", "-map", "1:a:0?", "-c:a", "copy", "-shortest"])
    else:
        cmd.append("-an")
    cmd.extend([
        "-c:v", "libx264", "-preset", "fast", "-crf", str(crf),
        "-pix_fmt", "yuv420p", "-threads", str(threads),
        "-movflags", "+faststart", out_path,
    ])
    proc = subprocess.Popen(cmd, stdin=subprocess.PIPE, stderr=subprocess.PIPE)
    assert proc.stdin is not None
    try:
        for fr in frames:
            proc.stdin.write(fr.tobytes())
        proc.stdin.close()
        stderr = proc.stderr.read().decode("utf-8", errors="ignore") if proc.stderr else ""
        code = proc.wait()
        if code != 0 or not os.path.isfile(out_path):
            raise RuntimeError(f"白模视频编码失败 (code={code}): {stderr[-400:]}")
    finally:
        if proc.poll() is None:
            proc.kill()


def generate_whitemodel_video(
    src_path: str,
    work_dir: str,
    engine: WhiteModelEngine,
    mode: str = "subject_clay",
    duration: float = 0.0,
    keep_audio: bool = False,
    stride: int = 3,
    ffmpeg_bin: str = "/usr/bin/ffmpeg",
    ffprobe_bin: str = "/usr/bin/ffprobe",
) -> Dict[str, Any]:
    """将原始视频转换为 3D 白模驱动视频并输出首帧与元数据。"""
    if mode not in ALLOWED_MODES:
        raise ValueError(f"不支持的白模模式: {mode}")
    started = time.monotonic()
    meta = probe_video_meta(src_path, ffprobe_bin=ffprobe_bin)
    out_w, out_h = resolve_target_canvas(meta["width"], meta["height"], short_edge=768)
    clip_dur = resolve_clip_duration(meta["duration"], duration)

    norm_mp4 = os.path.join(work_dir, "normalized.mp4")
    _normalize_to_mp4(
        src_path, norm_mp4, out_w, out_h, clip_dur,
        keep_audio=keep_audio, has_audio=meta["has_audio"], ffmpeg_bin=ffmpeg_bin,
    )

    frames: List[np.ndarray] = []
    with av.open(norm_mp4) as container:
        for frame in container.decode(video=0):
            frames.append(frame.to_ndarray(format="rgb24"))
    if not frames:
        raise RuntimeError("未能从规范化视频中解码出任何帧")

    first_rgb = frames[0]
    fallback_note = ""
    effective_mode = mode
    out_mp4 = os.path.join(work_dir, "whitemodel.mp4")

    if mode == "passthrough":
        with open(norm_mp4, "rb") as f:
            video_bytes = f.read()
        clay_first_rgb = first_rgb
    else:
        step = max(1, min(6, int(stride or 3)))
        key_indices = sorted(set(list(range(0, len(frames), step)) + [len(frames) - 1]))
        engine.ensure_loaded(need_rmbg=(mode == "subject_clay"))

        def _infer_keyframe(idx: int) -> Tuple[np.ndarray, Optional[np.ndarray]]:
            rgb = frames[idx]
            d_map = engine.infer_depth(rgb)
            m_map = engine.infer_mask(rgb) if mode == "subject_clay" else None
            return d_map, m_map

        with ThreadPoolExecutor(max_workers=engine.workers) as pool:
            results = list(pool.map(_infer_keyframe, key_indices))

        depth_keys: List[np.ndarray] = [r[0] for r in results]
        mask_keys: List[np.ndarray] = [r[1] for r in results if r[1] is not None]

        depths = interpolate_sequence(key_indices, depth_keys, len(frames))
        masks = interpolate_sequence(key_indices, mask_keys, len(frames)) if mask_keys else []

        clay_frames: List[np.ndarray] = []
        low_fg_hits = 0
        for i, rgb in enumerate(frames):
            m = masks[i] if masks else None
            rendered, low_fg = compose_clay_frame(rgb, depths[i], m, mode=mode)
            if low_fg:
                low_fg_hits += 1
            clay_frames.append(rendered)
        if mode == "subject_clay" and low_fg_hits > len(frames) // 2:
            effective_mode = "full_clay"
            fallback_note = "主体前景占比较小，已自动回退为全画面 3D 白模以保证动作轮廓清晰"

        clay_first_rgb = clay_frames[0]
        audio_src = norm_mp4 if (keep_audio and meta["has_audio"]) else None
        _encode_frames_to_mp4(clay_frames, audio_src, out_mp4, crf=18, ffmpeg_bin=ffmpeg_bin)
        if os.path.getsize(out_mp4) > MAX_OUTPUT_BYTES:
            _encode_frames_to_mp4(clay_frames, audio_src, out_mp4, crf=24, ffmpeg_bin=ffmpeg_bin)
        with open(out_mp4, "rb") as f:
            video_bytes = f.read()

    actual_dur = round(len(frames) / 24.0, 2)
    return {
        "video_b64": base64.b64encode(video_bytes).decode("ascii"),
        "first_frame_png_b64": _png_b64(first_rgb),
        "clay_frame_png_b64": _png_b64(clay_first_rgb),
        "width": out_w,
        "height": out_h,
        "fps": 24,
        "frame_count": len(frames),
        "duration": actual_dur,
        "has_audio": bool(keep_audio and meta["has_audio"]),
        "effective_mode": effective_mode,
        "fallback_note": fallback_note,
        "size_bytes": len(video_bytes),
        "elapsed_ms": int((time.monotonic() - started) * 1000),
    }
