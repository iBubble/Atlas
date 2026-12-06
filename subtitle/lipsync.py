"""SRVOR CPU ONNX 歌手口型同步引擎 (SCRFD-2.5G + Wav2Lip-GAN-96 + GFPGAN-1.4)。"""

import logging
import math
import os
import subprocess
import threading
import time
import wave
from typing import Any, Dict, List, Optional, Tuple

import numpy as np
from PIL import Image, ImageFilter

logger = logging.getLogger("srvor-subtitle.lipsync")

DEFAULT_LIPSYNC_MODEL_DIR = os.environ.get(
    "SUBTITLE_LIPSYNC_MODEL_DIR",
    os.path.join(os.path.dirname(__file__), "models", "lipsync"),
)
LIPSYNC_MODEL_FILES = ("scrfd_2.5g.onnx", "wav2lip_gan_96.onnx", "gfpgan_1.4.onnx")

_SR = 16000
_N_FFT = 800
_HOP = 200
_NUM_MELS = 80
_MEL_STEPS = 16


def _hz_to_mel_slaney(freqs: np.ndarray) -> np.ndarray:
    f_min, f_sp = 0.0, 200.0 / 3.0
    mels = (freqs - f_min) / f_sp
    min_log_hz = 1000.0
    min_log_mel = (min_log_hz - f_min) / f_sp
    logstep = math.log(6.4) / 27.0
    mask = freqs >= min_log_hz
    mels = np.where(mask, min_log_mel + np.log(np.maximum(freqs, 1e-6) / min_log_hz) / logstep, mels)
    return mels


def _mel_to_hz_slaney(mels: np.ndarray) -> np.ndarray:
    f_min, f_sp = 0.0, 200.0 / 3.0
    freqs = f_min + f_sp * mels
    min_log_hz = 1000.0
    min_log_mel = (min_log_hz - f_min) / f_sp
    logstep = math.log(6.4) / 27.0
    mask = mels >= min_log_mel
    return np.where(mask, min_log_hz * np.exp(logstep * (mels - min_log_mel)), freqs)


def _build_mel_basis() -> np.ndarray:
    fftfreqs = np.fft.rfftfreq(_N_FFT, d=1.0 / _SR)
    min_mel = float(_hz_to_mel_slaney(np.array([55.0]))[0])
    max_mel = float(_hz_to_mel_slaney(np.array([7600.0]))[0])
    mels = np.linspace(min_mel, max_mel, _NUM_MELS + 2)
    mel_f = _mel_to_hz_slaney(mels)
    weights = np.zeros((_NUM_MELS, _N_FFT // 2 + 1), dtype=np.float32)
    fdiff = np.diff(mel_f)
    ramps = mel_f[:, None] - fftfreqs[None, :]
    for i in range(_NUM_MELS):
        lower = -ramps[i] / max(fdiff[i], 1e-8)
        upper = ramps[i + 2] / max(fdiff[i + 1], 1e-8)
        weights[i] = np.maximum(0.0, np.minimum(lower, upper))
    enorm = 2.0 / np.maximum(mel_f[2 : _NUM_MELS + 2] - mel_f[:_NUM_MELS], 1e-8)
    weights *= enorm[:, None]
    return weights.astype(np.float32)


_MEL_BASIS = _build_mel_basis()
_HANN_WIN = np.hanning(_N_FFT).astype(np.float32)


def extract_wav_16k(audio_path: str, wav_path: str, ffmpeg_bin: str = "ffmpeg") -> str:
    """用 FFmpeg 提取 16kHz 单声道 PCM WAV。"""
    proc = subprocess.run(
        [ffmpeg_bin, "-y", "-i", audio_path, "-vn", "-ac", "1", "-ar", str(_SR), "-c:a", "pcm_s16le", wav_path],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.PIPE,
    )
    if proc.returncode != 0 or not os.path.isfile(wav_path):
        err_tail = proc.stderr.decode("utf-8", errors="ignore")[-400:]
        raise RuntimeError(f"提取对口型 16kHz 音频失败: {err_tail}")
    return wav_path


def load_wav_16k(wav_path: str) -> np.ndarray:
    """读取 16kHz 单声道 16-bit WAV 并归一化到 [-1.0, 1.0]。"""
    with wave.open(wav_path, "rb") as wf:
        ch = wf.getnchannels()
        raw = wf.readframes(wf.getnframes())
    pcm = np.frombuffer(raw, dtype=np.int16).astype(np.float32) / 32768.0
    if ch > 1:
        pcm = pcm.reshape(-1, ch).mean(axis=1)
    return pcm


def compute_wav2lip_mel(wav: np.ndarray) -> np.ndarray:
    """计算标准 Wav2Lip 80-bin Mel 频谱，输出形状 [80, T_mel]，值域 [-4.0, 4.0]。"""
    if wav.size == 0:
        return np.full((_NUM_MELS, _MEL_STEPS), -4.0, dtype=np.float32)
    pre = np.empty_like(wav, dtype=np.float32)
    pre[0] = wav[0]
    if wav.size > 1:
        pre[1:] = wav[1:] - 0.97 * wav[:-1]
    pad = _N_FFT // 2
    padded = np.pad(pre, (pad, pad), mode="reflect" if pre.size > pad else "constant")
    n_frames = 1 + max(0, (padded.size - _N_FFT) // _HOP)
    idx = np.arange(_N_FFT)[None, :] + (np.arange(n_frames) * _HOP)[:, None]
    frames = padded[idx] * _HANN_WIN[None, :]
    spec = np.abs(np.fft.rfft(frames, n=_N_FFT, axis=1)).T.astype(np.float32)
    mel = _MEL_BASIS @ spec
    s_db = 20.0 * np.log10(np.maximum(1e-5, mel)) - 20.0
    norm = (2.0 * 4.0) * ((s_db + 100.0) / 100.0) - 4.0
    return np.clip(norm, -4.0, 4.0).astype(np.float32)


def build_mel_chunks_and_vad(
    wav: np.ndarray, mel: np.ndarray, fps: float, total_frames: int
) -> Tuple[List[np.ndarray], np.ndarray]:
    """按视频帧率切片 Mel 窗 [80, 16]，并基于人声干声 RMS 能量判定歌声活跃帧。"""
    fps_safe = max(1.0, float(fps or 24.0))
    mel_mult = 80.0 / fps_safe
    t_mel = mel.shape[1]
    chunks: List[np.ndarray] = []
    rms_arr = np.zeros(max(1, total_frames), dtype=np.float32)

    for i in range(max(1, total_frames)):
        st = int(i * mel_mult)
        if st >= t_mel:
            st = max(0, t_mel - _MEL_STEPS)
        sl = mel[:, st : st + _MEL_STEPS]
        if sl.shape[1] < _MEL_STEPS:
            pad_cols = np.repeat(sl[:, -1:], _MEL_STEPS - sl.shape[1], axis=1)
            sl = np.concatenate([sl, pad_cols], axis=1)
        chunks.append(sl.astype(np.float32))

        a0 = int((i / fps_safe) * _SR)
        a1 = max(a0 + 1, int(((i + 1) / fps_safe) * _SR))
        if a0 < wav.size:
            seg = wav[a0 : min(wav.size, a1)]
            rms_arr[i] = float(np.sqrt(np.mean(seg * seg)))

    nz = rms_arr[rms_arr > 1e-5]
    if nz.size == 0:
        return chunks, np.zeros(max(1, total_frames), dtype=bool)
    p90 = float(np.percentile(nz, 90))
    thr = max(0.012, 0.12 * p90)
    raw_active = rms_arr >= thr
    # 左右各平滑扩展 2 帧，保护咬字起音与尾音连贯
    active = raw_active.copy()
    for shift in (-2, -1, 1, 2):
        if shift < 0:
            active[-shift:] |= raw_active[: raw_active.size + shift]
        else:
            active[:-shift] |= raw_active[shift:]
    return chunks, active


def _box_iou(a: np.ndarray, b: np.ndarray) -> float:
    ix1, iy1 = max(float(a[0]), float(b[0])), max(float(a[1]), float(b[1]))
    ix2, iy2 = min(float(a[2]), float(b[2])), min(float(a[3]), float(b[3]))
    iw, ih = max(0.0, ix2 - ix1), max(0.0, iy2 - iy1)
    inter = iw * ih
    if inter <= 0.0:
        return 0.0
    area_a = max(0.0, float(a[2] - a[0])) * max(0.0, float(a[3] - a[1]))
    area_b = max(0.0, float(b[2] - b[0])) * max(0.0, float(b[3] - b[1]))
    return inter / max(1e-6, area_a + area_b - inter)


def _nms_boxes(boxes: np.ndarray, scores: np.ndarray, iou_thr: float = 0.4) -> List[int]:
    order = np.argsort(-scores)
    keep: List[int] = []
    while order.size > 0:
        i = int(order[0])
        keep.append(i)
        rest = order[1:]
        if rest.size == 0:
            break
        xx1 = np.maximum(boxes[i, 0], boxes[rest, 0])
        yy1 = np.maximum(boxes[i, 1], boxes[rest, 1])
        xx2 = np.minimum(boxes[i, 2], boxes[rest, 2])
        yy2 = np.minimum(boxes[i, 3], boxes[rest, 3])
        inter = np.maximum(0.0, xx2 - xx1) * np.maximum(0.0, yy2 - yy1)
        ai = (boxes[i, 2] - boxes[i, 0]) * (boxes[i, 3] - boxes[i, 1])
        ar = (boxes[rest, 2] - boxes[rest, 0]) * (boxes[rest, 3] - boxes[rest, 1])
        iou = inter / np.maximum(1e-6, ai + ar - inter)
        order = rest[iou <= iou_thr]
    return keep


def _detect_scrfd_face(sess: Any, rgb: np.ndarray, input_size: int = 640, score_thr: float = 0.45) -> Optional[np.ndarray]:
    """用 SCRFD-2.5G 检测画面中面积最大的有效主唱人脸 [x1, y1, x2, y2]。"""
    h, w = rgb.shape[:2]
    scale = min(input_size / max(w, 1), input_size / max(h, 1))
    nw, nh = max(1, int(round(w * scale))), max(1, int(round(h * scale)))
    resized = np.asarray(Image.fromarray(rgb).resize((nw, nh), Image.BILINEAR), dtype=np.float32)
    canvas = np.zeros((input_size, input_size, 3), dtype=np.float32)
    canvas[:nh, :nw] = resized
    blob = np.transpose((canvas - 127.5) / 128.0, (2, 0, 1))[None, ...].astype(np.float32)

    in_name = sess.get_inputs()[0].name
    outputs = sess.run(None, {in_name: blob})
    all_boxes, all_scores = [], []
    for idx, stride in enumerate((8, 16, 32)):
        sc = outputs[idx].reshape(-1)
        bb = outputs[idx + 3].reshape(-1, 4) * float(stride)
        fh, fw = input_size // stride, input_size // stride
        yv, xv = np.mgrid[:fh, :fw]
        centers = np.stack([xv, yv], axis=-1).reshape(-1, 2) * float(stride)
        centers = np.repeat(centers, 2, axis=0)
        if centers.shape[0] != sc.shape[0]:
            n_anch = max(1, sc.shape[0] // max(1, fh * fw))
            centers = np.repeat(np.stack([xv, yv], axis=-1).reshape(-1, 2) * float(stride), n_anch, axis=0)
        mask = sc >= score_thr
        if not np.any(mask):
            continue
        c_m, b_m = centers[mask], bb[mask]
        x1 = np.clip((c_m[:, 0] - b_m[:, 0]) / scale, 0.0, float(w))
        y1 = np.clip((c_m[:, 1] - b_m[:, 1]) / scale, 0.0, float(h))
        x2 = np.clip((c_m[:, 0] + b_m[:, 2]) / scale, 0.0, float(w))
        y2 = np.clip((c_m[:, 1] + b_m[:, 3]) / scale, 0.0, float(h))
        all_boxes.append(np.stack([x1, y1, x2, y2], axis=1))
        all_scores.append(sc[mask])

    if not all_boxes:
        return None
    boxes = np.concatenate(all_boxes, axis=0)
    scores = np.concatenate(all_scores, axis=0)
    keep = _nms_boxes(boxes, scores, 0.4)
    best_box, best_area = None, 0.0
    for k in keep:
        b = boxes[k]
        bw, bh = float(b[2] - b[0]), float(b[3] - b[1])
        if bw >= 48.0 and bh >= 48.0 and (bw * bh) > best_area:
            best_area = bw * bh
            best_box = b.astype(np.float32)
    return best_box


def _expand_face_box(box: np.ndarray, img_w: int, img_h: int) -> Optional[Tuple[int, int, int, int]]:
    x1, y1, x2, y2 = [float(v) for v in box]
    bw, bh = x2 - x1, y2 - y1
    if bw < 32 or bh < 32:
        return None
    nx1 = max(0, int(round(x1 - 0.04 * bw)))
    ny1 = max(0, int(round(y1 - 0.02 * bh)))
    nx2 = min(img_w, int(round(x2 + 0.04 * bw)))
    ny2 = min(img_h, int(round(y2 + 0.12 * bh)))
    if (nx2 - nx1) < 32 or (ny2 - ny1) < 32:
        return None
    return nx1, ny1, nx2, ny2


def _make_lower_face_mask(w: int, h: int) -> np.ndarray:
    """生成聚焦下半脸口鼻与下颌区的椭圆高斯羽化蒙版 [h, w, 1]。"""
    yy, xx = np.mgrid[:h, :w].astype(np.float32)
    cx, cy = 0.5 * w, 0.70 * h
    rx, ry = max(4.0, 0.38 * w), max(4.0, 0.25 * h)
    dist = ((xx - cx) / rx) ** 2 + ((yy - cy) / ry) ** 2
    raw = (dist <= 1.0).astype(np.float32) * 255.0
    # 强制上脸眼部上方及极边缘留白，避免遮挡眼睛或贴出硬边
    raw[: max(1, int(0.42 * h)), :] = 0.0
    pad_edge = max(2, int(0.06 * min(w, h)))
    raw[:, :pad_edge] = 0.0
    raw[:, max(0, w - pad_edge) :] = 0.0
    raw[max(0, h - pad_edge) :, :] = 0.0
    blur_r = max(3.0, 0.08 * min(w, h))
    mask_img = Image.fromarray(raw.astype(np.uint8), mode="L").filter(ImageFilter.GaussianBlur(radius=blur_r))
    return (np.asarray(mask_img, dtype=np.float32) / 255.0)[..., None]


def _blend_synced_mouth(orig_roi: np.ndarray, restored_roi: np.ndarray) -> np.ndarray:
    """带外环肤色均衡的椭圆羽化融合，返回 uint8 RGB ROI。"""
    h, w = orig_roi.shape[:2]
    mask = _make_lower_face_mask(w, h)
    ring = (mask[..., 0] > 0.01) & (mask[..., 0] < 0.15)
    restored_f = restored_roi.astype(np.float32)
    orig_f = orig_roi.astype(np.float32)
    if np.count_nonzero(ring) >= 16:
        shift = np.median(orig_f[ring] - restored_f[ring], axis=0)
        shift = np.clip(shift, -15.0, 15.0)
        restored_f = np.clip(restored_f + shift[None, None, :], 0.0, 255.0)
    blended = restored_f * mask + orig_f * (1.0 - mask)
    return np.clip(blended, 0.0, 255.0).astype(np.uint8)


def _infer_lip_batch(
    wav2lip_sess: Any,
    gfpgan_sess: Optional[Any],
    rois_rgb: List[np.ndarray],
    mels: List[np.ndarray],
) -> List[np.ndarray]:
    """批量运行 Wav2Lip-GAN-96 唇形同步 + GFPGAN-1.4 口鼻锐化恢复。"""
    if not rois_rgb:
        return []
    n_batch = len(rois_rgb)
    bgr_96 = np.empty((n_batch, 96, 96, 3), dtype=np.float32)
    for i, roi in enumerate(rois_rgb):
        small_rgb = np.asarray(Image.fromarray(roi).resize((96, 96), Image.BILINEAR), dtype=np.float32)
        bgr_96[i] = small_rgb[:, :, ::-1] / 255.0

    bgr_nchw = np.transpose(bgr_96, (0, 3, 1, 2))
    masked_nchw = bgr_nchw.copy()
    masked_nchw[:, :, 48:, :] = 0.0
    target_tensor = np.concatenate([masked_nchw, bgr_nchw], axis=1).astype(np.float32)
    mel_tensor = np.stack(mels, axis=0)[:, None, :, :].astype(np.float32)

    pred_nchw = wav2lip_sess.run(None, {"source": mel_tensor, "target": target_tensor})[0]
    pred_nhwc_rgb = np.clip(np.transpose(pred_nchw, (0, 2, 3, 1))[:, :, :, ::-1] * 255.0, 0.0, 255.0).astype(np.uint8)

    out_rois: List[np.ndarray] = []
    for i, orig_roi in enumerate(rois_rgb):
        rh, rw = orig_roi.shape[:2]
        lip_up = np.asarray(Image.fromarray(pred_nhwc_rgb[i]).resize((rw, rh), Image.BILINEAR), dtype=np.uint8)
        pre_blend = _blend_synced_mouth(orig_roi, lip_up)
        if gfpgan_sess is not None:
            gf_in_img = np.asarray(Image.fromarray(pre_blend).resize((512, 512), Image.BILINEAR), dtype=np.float32)
            gf_blob = np.transpose((gf_in_img / 255.0 - 0.5) / 0.5, (2, 0, 1))[None, ...].astype(np.float32)
            gf_out = gfpgan_sess.run(None, {"input": gf_blob})[0][0]
            gf_rgb = np.clip((np.transpose(gf_out, (1, 2, 0)) * 0.5 + 0.5) * 255.0, 0.0, 255.0).astype(np.uint8)
            gf_roi = np.asarray(Image.fromarray(gf_rgb).resize((rw, rh), Image.BILINEAR), dtype=np.uint8)
            final_roi = _blend_synced_mouth(orig_roi, gf_roi)
        else:
            final_roi = pre_blend
        out_rois.append(final_roi)
    return out_rois


class LipSyncEngine:
    """线程安全的 CPU ONNX 对口型引擎，按需懒加载 SCRFD + Wav2Lip + GFPGAN。"""

    def __init__(self, model_dir: str = DEFAULT_LIPSYNC_MODEL_DIR, cpu_threads: Optional[int] = None):
        self.model_dir = model_dir
        self.cpu_threads = cpu_threads or min(16, max(4, (os.cpu_count() or 8) // 8))
        self._lock = threading.Lock()
        self._det_sess: Any = None
        self._lip_sess: Any = None
        self._gf_sess: Any = None

    @property
    def ready(self) -> bool:
        return all(
            os.path.isfile(os.path.join(self.model_dir, fn)) and os.path.getsize(os.path.join(self.model_dir, fn)) > 0
            for fn in LIPSYNC_MODEL_FILES
        )

    def ensure_loaded(self) -> None:
        if self._det_sess is not None and self._lip_sess is not None and self._gf_sess is not None:
            return
        with self._lock:
            if self._det_sess is not None and self._lip_sess is not None and self._gf_sess is not None:
                return
            if not self.ready:
                raise FileNotFoundError(f"缺少对口型 ONNX 权重，请检查目录 {self.model_dir}")
            import onnxruntime as ort

            opts = ort.SessionOptions()
            opts.intra_op_num_threads = self.cpu_threads
            opts.inter_op_num_threads = 1
            opts.graph_optimization_level = ort.GraphOptimizationLevel.ORT_ENABLE_ALL
            self._det_sess = ort.InferenceSession(os.path.join(self.model_dir, "scrfd_2.5g.onnx"), opts, providers=["CPUExecutionProvider"])
            self._lip_sess = ort.InferenceSession(os.path.join(self.model_dir, "wav2lip_gan_96.onnx"), opts, providers=["CPUExecutionProvider"])
            self._gf_sess = ort.InferenceSession(os.path.join(self.model_dir, "gfpgan_1.4.onnx"), opts, providers=["CPUExecutionProvider"])
            logger.info("CPU LipSync ONNX 会话初始化完成 (threads=%d)", self.cpu_threads)

    def sync_video(
        self, video_path: str, audio_path: str, output_mp4: str, work_dir: str, ffmpeg_bin: str = "ffmpeg"
    ) -> Dict[str, int]:
        """按音轨人声对无声视频流执行切镜感知追踪与逐帧口型对齐，写出无声视频 MP4。"""
        import av

        t0 = time.perf_counter()
        self.ensure_loaded()
        wav_16k = extract_wav_16k(audio_path, os.path.join(work_dir, "lipsync_vocals_16k.wav"), ffmpeg_bin=ffmpeg_bin)
        wav = load_wav_16k(wav_16k)
        mel = compute_wav2lip_mel(wav)

        container = av.open(video_path)
        v_stream = container.streams.video[0]
        w, h = int(v_stream.width), int(v_stream.height)
        fps = float(v_stream.average_rate or v_stream.base_rate or 24.0)
        if fps <= 0.1 or fps > 120.0:
            fps = 24.0
        dur_s = float(v_stream.duration * v_stream.time_base) if (v_stream.duration and v_stream.time_base) else 0.0
        est_frames = max(int(v_stream.frames or 0), int(math.ceil(max(dur_s, wav.size / _SR) * fps)) + 16, 1)
        mel_chunks, singing_mask = build_mel_chunks_and_vad(wav, mel, fps, est_frames)

        cmd = [
            ffmpeg_bin, "-y", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{w}x{h}", "-r", f"{fps:.6f}",
            "-i", "-", "-c:v", "libx264", "-preset", "veryfast", "-crf", "18", "-pix_fmt", "yuv420p", "-an", output_mp4,
        ]
        proc = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        synced_frames, detected_faces, total_frames = 0, 0, 0
        ema_box: Optional[np.ndarray] = None
        prev_gray: Optional[np.ndarray] = None
        pending: List[Tuple[np.ndarray, Optional[Tuple[int, int, int, int]], Optional[np.ndarray]]] = []

        def flush_batch() -> None:
            nonlocal synced_frames
            sync_indices = [k for k, (_, bx, _) in enumerate(pending) if bx is not None]
            if sync_indices:
                rois = [pending[k][0][pending[k][1][1] : pending[k][1][3], pending[k][1][0] : pending[k][1][2]] for k in sync_indices]
                mels = [pending[k][2] for k in sync_indices]
                out_rois = _infer_lip_batch(self._lip_sess, self._gf_sess, rois, mels)
                for k, new_roi in zip(sync_indices, out_rois):
                    fr, bx, _ = pending[k]
                    fr[bx[1] : bx[3], bx[0] : bx[2]] = new_roi
                    synced_frames += 1
            for fr, _, _ in pending:
                proc.stdin.write(fr.tobytes())
            pending.clear()

        try:
            for idx, frame in enumerate(container.decode(video=0)):
                rgb = frame.to_ndarray(format="rgb24").copy()
                total_frames += 1
                gray = np.asarray(Image.fromarray(rgb).convert("L").resize((64, 36), Image.BILINEAR), dtype=np.float32)
                scene_cut = prev_gray is not None and float(np.mean(np.abs(gray - prev_gray))) > 28.0
                prev_gray = gray
                if scene_cut:
                    ema_box = None

                is_sing = singing_mask[min(idx, singing_mask.size - 1)]
                if is_sing and (scene_cut or ema_box is None or idx % 3 == 0):
                    det = _detect_scrfd_face(self._det_sess, rgb)
                    if det is not None:
                        detected_faces += 1
                        ema_box = det if (ema_box is None or _box_iou(det, ema_box) < 0.25) else (0.55 * det + 0.45 * ema_box)
                    elif idx % 3 == 0:
                        ema_box = None

                exp_box = _expand_face_box(ema_box, w, h) if (is_sing and ema_box is not None) else None
                mel_sl = mel_chunks[min(idx, len(mel_chunks) - 1)] if exp_box is not None else None
                pending.append((rgb, exp_box, mel_sl))
                if sum(1 for _, bx, _ in pending if bx is not None) >= 16 or len(pending) >= 48:
                    flush_batch()
            flush_batch()
            proc.stdin.close()
            stderr_b = proc.stderr.read() if proc.stderr else b""
            proc.wait()
            if proc.returncode != 0:
                raise RuntimeError(f"FFmpeg 编码对口型视频失败: {stderr_b.decode('utf-8', errors='ignore')[-400:]}")
        finally:
            container.close()
            if proc.stdin and not proc.stdin.closed:
                proc.stdin.close()
            if proc.poll() is None:
                proc.kill()
        return {
            "synced_frames": synced_frames,
            "total_frames": total_frames,
            "detected_faces": detected_faces,
            "elapsed_ms": int((time.perf_counter() - t0) * 1000),
        }
