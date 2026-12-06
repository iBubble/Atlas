"""纯 CPU 音视频元信息探测、分段语音识别与关键帧抽取模块。"""

from __future__ import annotations

import base64
import json
import os
import re
import subprocess
from typing import Any, Dict, List, Optional, Tuple

from asr import ASREngine

DEFAULT_FFMPEG = os.getenv("SUBTITLE_FFMPEG_BIN", "/usr/bin/ffmpeg")
DEFAULT_FFPROBE = os.getenv("SUBTITLE_FFPROBE_BIN", "/usr/bin/ffprobe")


def format_mmss(sec: float) -> str:
    """将秒数格式化为 MM:SS（超一小时自动显示 H:MM:SS）。"""
    total = max(0, int(round(sec)))
    h, rem = divmod(total, 3600)
    m, s = divmod(rem, 60)
    return f"{h}:{m:02d}:{s:02d}" if h > 0 else f"{m:02d}:{s:02d}"


def _parse_single_time(token: str) -> float:
    parts = [p.strip() for p in token.strip().split(":")]
    if not parts or len(parts) > 3:
        raise ValueError(f"时间格式无效: {token}")
    vals = [float(p) for p in parts]
    if any(v < 0 for v in vals):
        raise ValueError(f"时间不能为负数: {token}")
    if len(vals) == 1:
        return vals[0]
    if len(vals) == 2:
        return vals[0] * 60 + vals[1]
    return vals[0] * 3600 + vals[1] * 60 + vals[2]


def parse_time_range(spec: str, duration: float) -> Tuple[Optional[float], Optional[float]]:
    """解析形如 00:10-01:30 或 15-90 的时间区间，返回 (start_sec, end_sec)。"""
    raw = (spec or "").strip().replace("—", "-").replace("–", "-").replace("~", "-").replace("至", "-")
    if not raw:
        return None, None
    m = re.match(r"^\s*([0-9:.]+)\s*-\s*([0-9:.]+)\s*$", raw)
    if not m:
        raise ValueError("时间区间格式应为 MM:SS-MM:SS 或 秒数-秒数，例如 00:15-01:30")
    start = _parse_single_time(m.group(1))
    end = _parse_single_time(m.group(2))
    if duration > 0:
        start = min(start, max(0.0, duration - 0.1))
        end = min(end, duration)
    if end <= start:
        raise ValueError("时间区间结束时间必须大于开始时间")
    return round(start, 3), round(end, 3)


def _parse_fps(raw_fps: str) -> float:
    if not raw_fps or raw_fps == "0/0":
        return 0.0
    if "/" in raw_fps:
        a, b = raw_fps.split("/", 1)
        den = float(b)
        return round(float(a) / den, 2) if den > 0 else 0.0
    return round(float(raw_fps), 2)


def probe_media(media_path: str, ffprobe_bin: str = DEFAULT_FFPROBE) -> Dict[str, Any]:
    """探测音频或视频文件的容器格式、时长、分辨率、编码及音视频流状态。"""
    cmd = [ffprobe_bin, "-v", "error", "-show_format", "-show_streams", "-of", "json", media_path]
    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if res.returncode != 0:
        raise ValueError(f"无法读取媒体文件元信息: {(res.stderr or '').strip()[:200]}")
    data = json.loads(res.stdout or "{}")
    fmt = data.get("format") or {}
    streams = data.get("streams") or []
    info: Dict[str, Any] = {
        "format_name": str(fmt.get("format_name") or ""),
        "duration": round(float(fmt.get("duration") or 0.0), 2),
        "bit_rate": int(float(fmt.get("bit_rate") or 0)),
        "has_video": False,
        "has_audio": False,
        "width": 0,
        "height": 0,
        "fps": 0.0,
        "video_codec": "",
        "audio_codec": "",
        "sample_rate": 0,
        "channels": 0,
    }
    for st in streams:
        ctype = st.get("codec_type")
        if ctype == "video" and not info["has_video"]:
            codec = str(st.get("codec_name") or "")
            disp = st.get("disposition") or {}
            # 跳过 MP3 等音频文件内嵌的静态专辑封面流
            if disp.get("attached_pic") == 1 or codec in {"mjpeg", "png"} and int(st.get("nb_frames") or 0) <= 1:
                continue
            info["has_video"] = True
            info["width"] = int(st.get("width") or 0)
            info["height"] = int(st.get("height") or 0)
            info["fps"] = _parse_fps(str(st.get("avg_frame_rate") or st.get("r_frame_rate") or ""))
            info["video_codec"] = codec
        elif ctype == "audio" and not info["has_audio"]:
            info["has_audio"] = True
            info["audio_codec"] = str(st.get("codec_name") or "")
            info["sample_rate"] = int(st.get("sample_rate") or 0)
            info["channels"] = int(st.get("channels") or 0)
        if not info["duration"] and st.get("duration"):
            info["duration"] = round(float(st["duration"]), 2)
    if not info["has_video"] and not info["has_audio"]:
        raise ValueError("未在文件中检测到有效的视频流或音频流")
    return info


def extract_audio_segment_wav(
    media_path: str,
    wav_path: str,
    start_sec: Optional[float] = None,
    end_sec: Optional[float] = None,
    ffmpeg_bin: str = DEFAULT_FFMPEG,
) -> bool:
    """提取指定时间区间的 16kHz 单声道 WAV 音轨供语音识别使用。"""
    cmd = [ffmpeg_bin, "-y"]
    if start_sec is not None and start_sec > 0:
        cmd.extend(["-ss", f"{start_sec:.3f}"])
    cmd.extend(["-i", media_path])
    if end_sec is not None:
        span = end_sec - (start_sec or 0.0)
        if span > 0:
            cmd.extend(["-t", f"{span:.3f}"])
    cmd.extend(["-vn", "-ac", "1", "-ar", "16000", "-f", "wav", wav_path])
    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    return res.returncode == 0 and os.path.exists(wav_path) and os.path.getsize(wav_path) > 44


def merge_transcript_cues(cues: List[Any], offset_sec: float = 0.0, max_chars: int = 24000) -> Dict[str, Any]:
    """将细粒度语音识别结果按语义停顿聚合为带绝对时间戳的连续段落。"""
    merged: List[Dict[str, Any]] = []
    for cue in cues:
        txt = (getattr(cue, "text", "") or "").strip()
        if not txt:
            continue
        st = round(float(cue.start) + offset_sec, 2)
        ed = round(float(cue.end) + offset_sec, 2)
        if merged and (st - merged[-1]["end"] <= 1.4) and (len(merged[-1]["text"]) + len(txt) + 1 <= 120):
            sep = "" if ("\u4e00" <= txt[0] <= "\u9fff") else " "
            merged[-1]["text"] = f"{merged[-1]['text']}{sep}{txt}"
            merged[-1]["end"] = max(merged[-1]["end"], ed)
            merged[-1]["end_label"] = format_mmss(merged[-1]["end"])
        else:
            merged.append(
                {
                    "start": st,
                    "end": ed,
                    "start_label": format_mmss(st),
                    "end_label": format_mmss(ed),
                    "text": txt,
                }
            )

    lines: List[str] = []
    total_len = 0
    truncated = False
    for seg in merged:
        line = f"[{seg['start_label']} - {seg['end_label']}] {seg['text']}"
        if total_len + len(line) + 1 > max_chars:
            truncated = True
            break
        lines.append(line)
        total_len += len(line) + 1
    return {"segments": merged, "text": "\n".join(lines), "truncated": truncated}


def _read_jpeg_size(jpeg_bytes: bytes, fallback_w: int, fallback_h: int) -> Tuple[int, int]:
    """从 JPEG 字节流解析真实像素宽高。"""
    idx = 2
    n = len(jpeg_bytes)
    while idx + 4 < n:
        if jpeg_bytes[idx] != 0xFF:
            break
        marker = jpeg_bytes[idx + 1]
        if marker in (0xC0, 0xC1, 0xC2):
            if idx + 9 <= n:
                h = int.from_bytes(jpeg_bytes[idx + 5 : idx + 7], "big")
                w = int.from_bytes(jpeg_bytes[idx + 7 : idx + 9], "big")
                return w, h
            break
        seg_len = int.from_bytes(jpeg_bytes[idx + 2 : idx + 4], "big")
        if seg_len < 2:
            break
        idx += 2 + seg_len
    return fallback_w, fallback_h


def _detect_scene_timestamps(
    media_path: str,
    eff_start: float,
    eff_end: float,
    limit: int,
    ffmpeg_bin: str = DEFAULT_FFMPEG,
) -> List[float]:
    """在较短区间内快速检测画面显著切换的时间点。"""
    span = max(0.0, eff_end - eff_start)
    if span <= 0.5 or span > 180.0:
        return []
    cmd = [ffmpeg_bin, "-v", "info"]
    if eff_start > 0:
        cmd.extend(["-ss", f"{eff_start:.3f}"])
    cmd.extend(
        [
            "-i",
            media_path,
            "-t",
            f"{span:.3f}",
            "-vf",
            "fps=2,select='gt(scene,0.28)',showinfo",
            "-vsync",
            "vfr",
            "-f",
            "null",
            "-",
        ]
    )
    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    hits: List[float] = []
    for m in re.finditer(r"pts_time:([0-9]+(?:\.[0-9]+)?)", res.stderr or ""):
        ts = round(eff_start + float(m.group(1)), 2)
        if not hits or ts - hits[-1] >= 1.0:
            hits.append(ts)
        if len(hits) >= limit:
            break
    return hits


def _select_frame_timestamps(
    media_path: str,
    eff_start: float,
    eff_end: float,
    max_frames: int,
    mode: str,
    ffmpeg_bin: str,
) -> List[float]:
    if max_frames <= 0:
        return []
    span = max(0.0, eff_end - eff_start)
    if span <= 0.05:
        return [round(eff_start, 2)]
    chosen: List[float] = []
    if mode == "scene":
        chosen.extend(_detect_scene_timestamps(media_path, eff_start, eff_end, max_frames, ffmpeg_bin=ffmpeg_bin))
    if len(chosen) < max_frames:
        step = span / max_frames
        for i in range(max_frames):
            ts = round(eff_start + (i + 0.5) * step, 2)
            if all(abs(ts - c) >= max(0.4, step * 0.35) for c in chosen):
                chosen.append(ts)
            if len(chosen) >= max_frames:
                break
    return sorted(chosen[:max_frames])


def extract_keyframes(
    media_path: str,
    work_dir: str,
    info: Dict[str, Any],
    max_frames: int = 8,
    start_sec: Optional[float] = None,
    end_sec: Optional[float] = None,
    mode: str = "uniform",
    lossless: bool = False,
    ffmpeg_bin: str = DEFAULT_FFMPEG,
) -> List[Dict[str, Any]]:
    """按均匀采样或场景变化策略抽取视频关键帧 JPEG 并编码为 data URL。"""
    count = max(0, min(16, int(max_frames)))
    if not info.get("has_video") or count == 0:
        return []

    dur = float(info.get("duration") or 0.0)
    eff_start = max(0.0, float(start_sec or 0.0))
    eff_end = float(end_sec) if end_sec is not None else dur
    if eff_end <= eff_start:
        eff_end = eff_start

    timestamps = _select_frame_timestamps(media_path, eff_start, eff_end, count, mode, ffmpeg_bin)
    max_side = 1440 if lossless else 1024
    q_val = "2" if lossless else "4"
    scale_expr = f"scale='if(gte(iw,ih),min(iw,{max_side}),-2)':'if(lt(iw,ih),min(ih,{max_side}),-2)'"

    frames: List[Dict[str, Any]] = []
    for idx, ts in enumerate(timestamps, start=1):
        out_jpg = os.path.join(work_dir, f"frame_{idx:02d}.jpg")
        cmd = [ffmpeg_bin, "-y", "-ss", f"{ts:.3f}", "-i", media_path, "-frames:v", "1", "-vf", scale_expr, "-q:v", q_val, out_jpg]
        res = subprocess.run(cmd, capture_output=True, text=True, check=False)
        if res.returncode != 0 or not os.path.exists(out_jpg) or os.path.getsize(out_jpg) == 0:
            continue
        with open(out_jpg, "rb") as f:
            raw = f.read()
        fw, fh = _read_jpeg_size(raw, int(info.get("width") or 0), int(info.get("height") or 0))
        b64 = base64.b64encode(raw).decode("ascii")
        frames.append(
            {
                "index": len(frames) + 1,
                "timestamp": ts,
                "time_label": format_mmss(ts),
                "width": fw,
                "height": fh,
                "bytes": len(raw),
                "url": f"data:image/jpeg;base64,{b64}",
            }
        )
    return frames


def analyze_media(
    media_path: str,
    work_dir: str,
    engine: ASREngine,
    max_frames: int = 8,
    frame_mode: str = "uniform",
    time_range: str = "",
    lang: str = "auto",
    lossless: bool = False,
) -> Dict[str, Any]:
    """执行音视频元信息探测、语音转写与关键帧抽取的一体化分析流程。"""
    info = probe_media(media_path)
    start_sec, end_sec = parse_time_range(time_range, float(info.get("duration") or 0.0))

    transcript_segments: List[Dict[str, Any]] = []
    transcript_text = ""
    transcript_truncated = False
    has_speech = False
    if info.get("has_audio"):
        wav_path = os.path.join(work_dir, "audio.wav")
        if extract_audio_segment_wav(media_path, wav_path, start_sec=start_sec, end_sec=end_sec):
            asr_langs = ["zh"] if lang == "zh" else (["en"] if lang == "en" else [])
            cues = engine.transcribe(wav_path, asr_langs)
            if cues:
                has_speech = True
                merged = merge_transcript_cues(cues, offset_sec=float(start_sec or 0.0))
                transcript_segments = merged["segments"]
                transcript_text = merged["text"]
                transcript_truncated = bool(merged["truncated"])

    mode = "scene" if frame_mode == "scene" else "uniform"
    keyframes = extract_keyframes(
        media_path,
        work_dir,
        info,
        max_frames=max_frames,
        start_sec=start_sec,
        end_sec=end_sec,
        mode=mode,
        lossless=lossless,
    )

    media_type = "video" if info.get("has_video") else "audio"
    return {
        "status": "ok",
        "media_type": media_type,
        "has_speech": has_speech,
        "metadata": {
            **info,
            "duration_label": format_mmss(float(info.get("duration") or 0.0)),
            "start_sec": start_sec,
            "end_sec": end_sec,
        },
        "transcript_segments": transcript_segments,
        "transcript_text": transcript_text,
        "transcript_truncated": transcript_truncated,
        "keyframes": keyframes,
    }
