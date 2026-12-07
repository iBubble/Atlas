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


def _detect_scrfd_face(
    sess: Any, rgb: np.ndarray, input_size: int = 640, score_thr: float = 0.45
) -> Tuple[Optional[np.ndarray], Optional[np.ndarray]]:
    """用 SCRFD-2.5G 检测画面中面积最大的有效主唱人脸 [x1, y1, x2, y2] 及 5 点关键点 [5, 2]。"""
    h, w = rgb.shape[:2]
    scale = min(input_size / max(w, 1), input_size / max(h, 1))
    nw, nh = max(1, int(round(w * scale))), max(1, int(round(h * scale)))
    resized = np.asarray(Image.fromarray(rgb).resize((nw, nh), Image.BILINEAR), dtype=np.float32)
    canvas = np.zeros((input_size, input_size, 3), dtype=np.float32)
    canvas[:nh, :nw] = resized
    blob = np.transpose((canvas - 127.5) / 128.0, (2, 0, 1))[None, ...].astype(np.float32)

    in_name = sess.get_inputs()[0].name
    outputs = sess.run(None, {in_name: blob})
    all_boxes, all_scores, all_kps = [], [], []
    for idx, stride in enumerate((8, 16, 32)):
        sc = outputs[idx].reshape(-1)
        bb = outputs[idx + 3].reshape(-1, 4) * float(stride)
        kp_raw = outputs[idx + 6].reshape(-1, 10) * float(stride) if len(outputs) >= 9 else None
        fh, fw = input_size // stride, input_size // stride
        yv, xv = np.mgrid[:fh, :fw]
        centers = np.stack([xv, yv], axis=-1).reshape(-1, 2) * float(stride)
        n_anch = max(1, sc.shape[0] // max(1, fh * fw))
        centers = np.repeat(centers, n_anch, axis=0)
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
        if kp_raw is not None:
            kp_m = kp_raw[mask]
            kx = (c_m[:, 0:1] + kp_m[:, 0::2]) / scale
            ky = (c_m[:, 1:2] + kp_m[:, 1::2]) / scale
            all_kps.append(np.stack([kx, ky], axis=-1))

    if not all_boxes:
        return None, None
    boxes = np.concatenate(all_boxes, axis=0)
    scores = np.concatenate(all_scores, axis=0)
    kps_all = np.concatenate(all_kps, axis=0) if all_kps else None
    keep = _nms_boxes(boxes, scores, 0.4)
    best_box, best_kps, best_area = None, None, 0.0
    for k in keep:
        b = boxes[k]
        bw, bh = float(b[2] - b[0]), float(b[3] - b[1])
        if bw >= 48.0 and bh >= 48.0 and (bw * bh) > best_area:
            best_area = bw * bh
            best_box = b.astype(np.float32)
            best_kps = kps_all[k].astype(np.float32) if kps_all is not None else None
    return best_box, best_kps


def _is_frontal_face(box: Optional[np.ndarray], kps: Optional[np.ndarray]) -> bool:
    """严格判定是否接近正脸且滚转角在安全范围内，拦截侧脸/大歪头以免 Wav2Lip 贴出畸形嘴。"""
    if box is None or kps is None or kps.shape != (5, 2):
        return False
    le, re, nose, lm, rm = kps[0], kps[1], kps[2], kps[3], kps[4]
    eye_dx = float(re[0] - le[0])
    mouth_w = float(rm[0] - lm[0])
    if eye_dx <= 6.0 or mouth_w <= 6.0:
        return False
    roll_deg = abs(math.degrees(math.atan2(float(re[1] - le[1]), eye_dx)))
    if roll_deg > 22.0:
        return False
    eye_y = 0.5 * float(le[1] + re[1])
    mouth_y = 0.5 * float(lm[1] + rm[1])
    if not (eye_y < float(nose[1]) < mouth_y):
        return False
    yaw_eye = abs((float(nose[0]) - float(le[0])) / eye_dx - 0.5)
    yaw_mouth = abs((float(nose[0]) - float(lm[0])) / mouth_w - 0.5)
    if yaw_eye > 0.22 or yaw_mouth > 0.28:
        return False
    ratio = mouth_w / eye_dx
    return 0.45 <= ratio <= 1.35


def _extract_aligned_square_face(
    rgb: np.ndarray, box: np.ndarray, kps: np.ndarray
) -> Tuple[np.ndarray, np.ndarray, Tuple[int, int, int, int, float]]:
    """以人脸框中心裁取正方形 ROI 并按双眼连线旋转校平，同步变换 5 点关键点坐标。"""
    h, w = rgb.shape[:2]
    x1, y1, x2, y2 = [float(v) for v in box]
    cx, cy = int(round(0.5 * (x1 + x2))), int(round(0.5 * (y1 + y2)))
    half = max(24, int(round(max(x2 - x1, y2 - y1) * 0.59)))
    side = half * 2
    gx0, gy0, gx1, gy1 = cx - half, cy - half, cx + half, cy + half
    vx0, vy0, vx1, vy1 = max(0, gx0), max(0, gy0), min(w, gx1), min(h, gy1)
    sub = rgb[vy0:vy1, vx0:vx1]
    pad_l, pad_r = max(0, -gx0), max(0, gx1 - w)
    pad_t, pad_b = max(0, -gy0), max(0, gy1 - h)
    sq = np.pad(sub, ((pad_t, pad_b), (pad_l, pad_r), (0, 0)), mode="edge") if (pad_l or pad_r or pad_t or pad_b) else sub.copy()

    roll_deg = math.degrees(math.atan2(float(kps[1, 1] - kps[0, 1]), float(kps[1, 0] - kps[0, 0])))
    if abs(roll_deg) >= 0.5:
        sq = np.asarray(Image.fromarray(sq).rotate(roll_deg, resample=Image.BICUBIC), dtype=np.uint8)
    rad = math.radians(roll_deg)
    ca, sa = math.cos(rad), math.sin(rad)
    dx = kps[:, 0] - float(cx)
    dy = kps[:, 1] - float(cy)
    kps_rot = np.stack([half + dx * ca + dy * sa, half - dx * sa + dy * ca], axis=1).astype(np.float32)
    return sq, kps_rot, (cx, cy, half, side, roll_deg)


def _make_mouth_mask_from_kps(side: int, kps_rot: np.ndarray, alpha_weight: float = 1.0) -> np.ndarray:
    """以校平后双嘴角中点为圆心生成精细口周及下巴椭圆羽化蒙版，严禁波及鼻梁以上与面颊外缘。"""
    _, _, nose, lm, rm = kps_rot
    mouth_cx = 0.5 * float(lm[0] + rm[0])
    mouth_cy = 0.5 * float(lm[1] + rm[1])
    mouth_w = max(8.0, float(rm[0] - lm[0]))
    nose_y = float(nose[1])
    rx = max(10.0, mouth_w * 0.95)
    ry = max(8.0, max(6.0, mouth_cy - nose_y) * 0.95)
    yy, xx = np.mgrid[:side, :side].astype(np.float32)
    raw = (((xx - mouth_cx) / rx) ** 2 + ((yy - mouth_cy) / ry) ** 2 <= 1.0).astype(np.float32) * 255.0
    min_y = max(1, int(round(nose_y + 0.15 * max(2.0, mouth_cy - nose_y))))
    raw[: min(side, min_y), :] = 0.0
    pad = max(2, int(round(0.05 * side)))
    raw[:, :pad] = 0.0
    raw[:, max(0, side - pad) :] = 0.0
    raw[max(0, side - pad) :, :] = 0.0
    blur_r = max(2.2, 0.18 * min(rx, ry))
    mask_img = Image.fromarray(raw.astype(np.uint8), mode="L").filter(ImageFilter.GaussianBlur(radius=blur_r))
    w_scale = max(0.0, min(1.0, float(alpha_weight)))
    return ((np.asarray(mask_img, dtype=np.float32) / 255.0) * w_scale)[..., None]


def _blend_synced_mouth(orig_sq: np.ndarray, restored_sq: np.ndarray, mask: np.ndarray) -> np.ndarray:
    """按精细口周蒙版外环执行中值肤色均衡与羽化混合。"""
    ring = (mask[..., 0] > 0.02) & (mask[..., 0] < 0.18)
    restored_f = restored_sq.astype(np.float32)
    orig_f = orig_sq.astype(np.float32)
    if np.count_nonzero(ring) >= 12:
        shift = np.clip(np.median(orig_f[ring] - restored_f[ring], axis=0), -15.0, 15.0)
        restored_f = np.clip(restored_f + shift[None, None, :], 0.0, 255.0)
    return np.clip(restored_f * mask + orig_f * (1.0 - mask), 0.0, 255.0).astype(np.uint8)


def _infer_lip_batch(
    wav2lip_sess: Any,
    gfpgan_sess: Optional[Any],
    sqs_rgb: List[np.ndarray],
    kps_rot_list: List[np.ndarray],
    mels: List[np.ndarray],
) -> List[np.ndarray]:
    """等比正方形批量运行 Wav2Lip-GAN-96 唇形同步 + GFPGAN-1.4 (RGB) 口鼻细节恢复。"""
    if not sqs_rgb:
        return []
    n_batch = len(sqs_rgb)
    bgr_96 = np.empty((n_batch, 96, 96, 3), dtype=np.float32)
    for i, sq in enumerate(sqs_rgb):
        small_rgb = np.asarray(Image.fromarray(sq).resize((96, 96), Image.BICUBIC), dtype=np.float32)
        bgr_96[i] = small_rgb[:, :, ::-1] / 255.0

    bgr_nchw = np.transpose(bgr_96, (0, 3, 1, 2))
    masked_nchw = bgr_nchw.copy()
    masked_nchw[:, :, 48:, :] = 0.0
    target_tensor = np.concatenate([masked_nchw, bgr_nchw], axis=1).astype(np.float32)
    mel_tensor = np.stack(mels, axis=0)[:, None, :, :].astype(np.float32)

    pred_nchw = wav2lip_sess.run(None, {"source": mel_tensor, "target": target_tensor})[0]
    pred_nhwc_rgb = np.clip(np.transpose(pred_nchw, (0, 2, 3, 1))[:, :, :, ::-1] * 255.0, 0.0, 255.0).astype(np.uint8)

    out_sqs: List[np.ndarray] = []
    for i, (orig_sq, kps_rot) in enumerate(zip(sqs_rgb, kps_rot_list)):
        side = orig_sq.shape[0]
        mask = _make_mouth_mask_from_kps(side, kps_rot, 1.0)
        lip_up = np.asarray(Image.fromarray(pred_nhwc_rgb[i]).resize((side, side), Image.BICUBIC), dtype=np.uint8)
        pre_blend = _blend_synced_mouth(orig_sq, lip_up, mask)
        if gfpgan_sess is not None:
            gf_in = np.asarray(Image.fromarray(pre_blend).resize((512, 512), Image.BICUBIC), dtype=np.float32)
            gf_blob = np.transpose((gf_in / 255.0 - 0.5) / 0.5, (2, 0, 1))[None, ...].astype(np.float32)
            gf_out = gfpgan_sess.run(None, {"input": gf_blob})[0][0]
            gf_rgb = np.clip((np.transpose(gf_out, (1, 2, 0)) * 0.5 + 0.5) * 255.0, 0.0, 255.0).astype(np.uint8)
            gf_sq = np.asarray(Image.fromarray(gf_rgb).resize((side, side), Image.BICUBIC), dtype=np.uint8)
            out_sqs.append(_blend_synced_mouth(orig_sq, gf_sq, mask))
        else:
            out_sqs.append(pre_blend)
    return out_sqs


def _singing_fade_weights(active: np.ndarray) -> np.ndarray:
    """为每个连续歌唱窗口的首尾 2 帧生成 0.35 -> 0.70 -> 1.0 平滑淡入淡出权重。"""
    n = active.size
    weights = active.astype(np.float32)
    i = 0
    while i < n:
        if not active[i]:
            i += 1
            continue
        j = i
        while j + 1 < n and active[j + 1]:
            j += 1
        seg_len = j - i + 1
        if seg_len >= 4:
            weights[i] = 0.35
            weights[i + 1] = 0.70
            weights[j - 1] = min(weights[j - 1], 0.70)
            weights[j] = min(weights[j], 0.35)
        elif seg_len == 3:
            weights[i], weights[i + 1], weights[j] = 0.45, 0.90, 0.45
        elif seg_len == 2:
            weights[i], weights[j] = 0.50, 0.50
        else:
            weights[i] = 0.45
        i = j + 1
    return weights


def _paste_aligned_mouth(
    frame_rgb: np.ndarray,
    restored_sq: np.ndarray,
    kps_rot: np.ndarray,
    patch_meta: Tuple[int, int, int, int, float],
    alpha_weight: float,
) -> None:
    """将校平后的口周同步结果逆旋转回原角度，按口周局部羽化蒙版无痕贴回原帧。"""
    cx, cy, half, side, roll_deg = patch_meta
    h, w = frame_rgb.shape[:2]
    mask_sq = _make_mouth_mask_from_kps(side, kps_rot, alpha_weight)[..., 0]
    if abs(roll_deg) >= 0.5:
        r_unrot = np.asarray(Image.fromarray(restored_sq).rotate(-roll_deg, resample=Image.BICUBIC), dtype=np.float32)
        m_u8 = np.clip(mask_sq * 255.0, 0.0, 255.0).astype(np.uint8)
        m_unrot = np.asarray(Image.fromarray(m_u8, mode="L").rotate(-roll_deg, resample=Image.BILINEAR), dtype=np.float32) / 255.0
    else:
        r_unrot = restored_sq.astype(np.float32)
        m_unrot = mask_sq

    gx0, gy0, gx1, gy1 = cx - half, cy - half, cx + half, cy + half
    vx0, vy0, vx1, vy1 = max(0, gx0), max(0, gy0), min(w, gx1), min(h, gy1)
    if vx1 <= vx0 or vy1 <= vy0:
        return
    px0, py0 = vx0 - gx0, vy0 - gy0
    px1, py1 = px0 + (vx1 - vx0), py0 + (vy1 - vy0)
    m_crop = m_unrot[py0:py1, px0:px1, None]
    r_crop = r_unrot[py0:py1, px0:px1]
    orig_crop = frame_rgb[vy0:vy1, vx0:vx1].astype(np.float32)
    frame_rgb[vy0:vy1, vx0:vx1] = np.clip(orig_crop * (1.0 - m_crop) + r_crop * m_crop, 0.0, 255.0).astype(np.uint8)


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
        """按音轨人声对无声视频流执行切镜与正面门控追踪+校平对齐口型同步，写出无声 MP4。"""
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
        fade_weights = _singing_fade_weights(singing_mask)

        cmd = [
            ffmpeg_bin, "-y", "-loglevel", "error", "-f", "rawvideo", "-pix_fmt", "rgb24", "-s", f"{w}x{h}", "-r", f"{fps:.6f}",
            "-i", "-", "-c:v", "libx264", "-preset", "veryfast", "-crf", "18", "-pix_fmt", "yuv420p", "-an", output_mp4,
        ]
        proc = subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        synced_frames, detected_faces, total_frames = 0, 0, 0
        prev_box: Optional[np.ndarray] = None
        prev_kps: Optional[np.ndarray] = None
        pending: List[Tuple[np.ndarray, Any]] = []

        def flush_batch() -> None:
            nonlocal synced_frames
            sync_indices = [k for k, (_, item) in enumerate(pending) if item is not None]
            if sync_indices:
                sqs = [pending[k][1][0] for k in sync_indices]
                kps_list = [pending[k][1][1] for k in sync_indices]
                mels = [pending[k][1][4] for k in sync_indices]
                out_sqs = _infer_lip_batch(self._lip_sess, self._gf_sess, sqs, kps_list, mels)
                for k, restored_sq in zip(sync_indices, out_sqs):
                    fr, (_, kps_rot, patch_meta, alpha_w, _) = pending[k]
                    _paste_aligned_mouth(fr, restored_sq, kps_rot, patch_meta, alpha_w)
                    synced_frames += 1
            for fr, _ in pending:
                proc.stdin.write(fr.tobytes())
            pending.clear()

        try:
            for idx, frame in enumerate(container.decode(video=0)):
                rgb = frame.to_ndarray(format="rgb24").copy()
                total_frames += 1
                gray = np.asarray(Image.fromarray(rgb).convert("L").resize((64, 36), Image.BILINEAR), dtype=np.float32)
                if idx == 0:
                    prev_gray = gray
                    scene_cut = False
                else:
                    scene_cut = float(np.mean(np.abs(gray - prev_gray))) > 28.0
                    prev_gray = gray
                if scene_cut:
                    prev_box, prev_kps = None, None

                m_idx = min(idx, singing_mask.size - 1)
                is_sing = bool(singing_mask[m_idx])
                alpha_w = float(fade_weights[m_idx])
                sync_item = None
                if is_sing and alpha_w > 0.01:
                    det_box, det_kps = _detect_scrfd_face(self._det_sess, rgb)
                    if det_box is not None:
                        detected_faces += 1
                    if _is_frontal_face(det_box, det_kps):
                        if prev_box is not None and prev_kps is not None:
                            dist = math.hypot(
                                0.5 * float(det_box[0] + det_box[2] - prev_box[0] - prev_box[2]),
                                0.5 * float(det_box[1] + det_box[3] - prev_box[1] - prev_box[3]),
                            )
                            if dist < 4.0 and _box_iou(det_box, prev_box) >= 0.5:
                                cur_box = 0.82 * det_box + 0.18 * prev_box
                                cur_kps = 0.82 * det_kps + 0.18 * prev_kps
                            else:
                                cur_box, cur_kps = det_box, det_kps
                        else:
                            cur_box, cur_kps = det_box, det_kps
                        prev_box, prev_kps = cur_box, cur_kps
                        sq, kps_rot, patch_meta = _extract_aligned_square_face(rgb, cur_box, cur_kps)
                        mel_sl = mel_chunks[min(idx, len(mel_chunks) - 1)]
                        sync_item = (sq, kps_rot, patch_meta, alpha_w, mel_sl)
                    else:
                        prev_box, prev_kps = None, None
                else:
                    prev_box, prev_kps = None, None

                pending.append((rgb, sync_item))
                if sum(1 for _, it in pending if it is not None) >= 16 or len(pending) >= 48:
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
