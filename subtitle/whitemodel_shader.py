"""纯 NumPy 3D 哑光白模（Clay Render）着色与帧间时序平滑模块。"""

from __future__ import annotations

from typing import List, Optional, Tuple

import numpy as np


def resolve_target_canvas(width: int, height: int, short_edge: int = 768) -> Tuple[int, int]:
    """按 H3 Ref2VA 约束计算输出尺寸：宽高比 [0.4, 2.5]，短边 <=768 且对齐 32 倍数。"""
    w = max(256, int(width or 1280))
    h = max(256, int(height or 720))
    ratio = max(0.4, min(2.5, w / float(h)))
    target_short = max(256, min(short_edge, min(w, h)))
    if w >= h:
        out_h = target_short
        out_w = int(round(out_h * ratio))
    else:
        out_w = target_short
        out_h = int(round(out_w / ratio))
    out_w = max(256, (out_w // 32) * 32)
    out_h = max(256, (out_h // 32) * 32)
    if out_w / float(out_h) > 2.5:
        out_w = max(256, (int(out_h * 2.5) // 32) * 32)
    elif out_w / float(out_h) < 0.4:
        out_h = max(256, (int(out_w / 0.4) // 32) * 32)
    return out_w, out_h


def resolve_clip_duration(orig_duration: float, requested_duration: float = 0.0) -> float:
    """夹紧输出时长至 H3 Ref2VA 合法区间 [2.0, 15.0] 秒。"""
    base = requested_duration if requested_duration and requested_duration > 0 else orig_duration
    if not base or base <= 0:
        base = 5.0
    return max(2.0, min(15.0, float(base)))


def box_blur_2d(arr: np.ndarray, radius: int) -> np.ndarray:
    """基于边界填充滑动窗口的 O(H*W) 2D 均值滤波。"""
    r = int(radius)
    if r <= 0:
        return arr.astype(np.float32, copy=False)
    x = arr.astype(np.float32, copy=False)
    k = 2 * r + 1
    padded_x = np.pad(x, ((0, 0), (r, r)), mode="edge")
    cs_x = np.cumsum(np.pad(padded_x, ((0, 0), (1, 0)), mode="constant"), axis=1)
    horiz = (cs_x[:, k:] - cs_x[:, :-k]) / float(k)
    padded_y = np.pad(horiz, ((r, r), (0, 0)), mode="edge")
    cs_y = np.cumsum(np.pad(padded_y, ((1, 0), (0, 0)), mode="constant"), axis=0)
    return ((cs_y[k:, :] - cs_y[:-k, :]) / float(k)).astype(np.float32)


def morph_dilate_and_feather(mask: np.ndarray, dilate_px: int = 2, feather_px: int = 2) -> np.ndarray:
    """轻量前景膨胀与边缘羽化，消除实拍衣物/发丝残留彩边。"""
    m = np.clip(mask.astype(np.float32, copy=False), 0.0, 1.0)
    if dilate_px > 0:
        r = int(dilate_px)
        padded = np.pad(m, ((r, r), (r, r)), mode="edge")
        h, w = m.shape
        acc = m.copy()
        for dy in (-r, 0, r):
            for dx in (-r, 0, r):
                acc = np.maximum(acc, padded[r + dy : r + dy + h, r + dx : r + dx + w])
        m = acc
    if feather_px > 0:
        m = box_blur_2d(m, int(feather_px))
    return np.clip(m, 0.0, 1.0)


def depth_to_clay_rgb(
    depth_map: np.ndarray,
    mask: Optional[np.ndarray] = None,
    normal_strength: float = 22.0,
) -> np.ndarray:
    """将单通道深度图转换为棚拍三点柔和布光的 3D 哑光灰白雕塑泥塑 RGB 图像。"""
    d = depth_map.astype(np.float32, copy=False)
    fg_vals = d[mask > 0.35] if (mask is not None) else np.empty(0, dtype=np.float32)
    if fg_vals.size >= 64:
        p_low, p_high = np.percentile(fg_vals, [2.0, 98.0])
    else:
        p_low, p_high = np.percentile(d, [2.0, 98.0])

    if float(p_high - p_low) > 1e-6:
        d = np.clip((d - float(p_low)) / float(p_high - p_low), 0.0, 1.0)
    else:
        d = np.full_like(d, 0.5, dtype=np.float32)

    smooth = box_blur_2d(d, radius=2)
    gy, gx = np.gradient(smooth)
    gx = np.clip(gx, -0.12, 0.12)
    gy = np.clip(gy, -0.12, 0.12)
    scale = float(normal_strength) * (max(d.shape) / 512.0)
    nx = -gx * scale
    ny = -gy * scale
    nz = np.ones_like(smooth, dtype=np.float32)
    inv_norm = 1.0 / np.sqrt(nx * nx + ny * ny + nz * nz + 1e-8)
    nx, ny, nz = nx * inv_norm, ny * inv_norm, nz * inv_norm

    # 侧顶主光 + 右下补光 + 柔和环境光，确保头发、面部与衣物褶皱呈现清晰立体轮廓
    k_dir = np.array([-0.55, -0.45, 0.70], dtype=np.float32)
    k_dir /= np.linalg.norm(k_dir)
    f_dir = np.array([0.55, 0.25, 0.80], dtype=np.float32)
    f_dir /= np.linalg.norm(f_dir)

    key_dot = np.clip(nx * k_dir[0] + ny * k_dir[1] + nz * k_dir[2], 0.0, 1.0)
    fill_dot = np.clip(nx * f_dir[0] + ny * f_dir[1] + nz * f_dir[2], 0.0, 1.0)
    shade = np.clip(0.20 + 0.56 * key_dot + 0.14 * fill_dot + 0.16 * smooth, 0.18, 0.90)

    gray = (shade * 255.0).round().astype(np.uint8)
    return np.stack([gray, gray, gray], axis=-1)


def compose_clay_frame(
    orig_rgb: np.ndarray,
    depth_map: np.ndarray,
    alpha_mask: Optional[np.ndarray] = None,
    mode: str = "subject_clay",
) -> Tuple[np.ndarray, bool]:
    """合成单帧白模画面；返回 (rgb_uint8, is_low_foreground_area)。"""
    if mode == "passthrough":
        return orig_rgb, False
    if mode == "full_clay" or alpha_mask is None:
        return depth_to_clay_rgb(depth_map, mask=None), False
    fg_ratio = float(np.mean(alpha_mask > 0.35))
    if fg_ratio < 0.015:
        return depth_to_clay_rgb(depth_map, mask=None), True
    clay = depth_to_clay_rgb(depth_map, mask=alpha_mask)
    alpha = morph_dilate_and_feather(alpha_mask, dilate_px=2, feather_px=2)[..., None]
    blended = clay.astype(np.float32) * alpha + orig_rgb.astype(np.float32) * (1.0 - alpha)
    return np.clip(blended, 0.0, 255.0).round().astype(np.uint8), False


def interpolate_sequence(key_indices: List[int], key_arrays: List[np.ndarray], total_frames: int) -> List[np.ndarray]:
    """对关键帧推理序列执行线性插值与轻度 EMA 时序去抖。"""
    if total_frames <= 0 or not key_arrays:
        return []
    out: List[np.ndarray] = []
    pos = 0
    n_keys = len(key_indices)
    for fi in range(total_frames):
        while pos + 1 < n_keys and key_indices[pos + 1] <= fi:
            pos += 1
        i0 = key_indices[pos]
        if pos + 1 >= n_keys or fi <= i0:
            cur = key_arrays[pos].astype(np.float32, copy=False)
        else:
            i1 = key_indices[pos + 1]
            t = (fi - i0) / float(max(1, i1 - i0))
            cur = key_arrays[pos] * (1.0 - t) + key_arrays[pos + 1] * t
        if out:
            cur = 0.78 * cur + 0.22 * out[-1]
        out.append(cur.astype(np.float32))
    return out
