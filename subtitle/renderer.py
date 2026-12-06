"""ASS 字幕渲染与 FFmpeg 纯 CPU 硬字幕烧录模块。"""

from __future__ import annotations

import json
import os
import subprocess
from typing import List, Tuple

from asr import Cue
from postprocess import visual_width


def probe_video(mp4_path: str, ffprobe_bin: str = "/usr/bin/ffprobe") -> Tuple[int, int, bool]:
    """探测视频分辨率 (width, height) 与是否含音频流。"""
    cmd = [
        ffprobe_bin,
        "-v",
        "error",
        "-show_entries",
        "stream=codec_type,width,height",
        "-of",
        "json",
        mp4_path,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, check=True)
    data = json.loads(res.stdout or "{}")
    width, height, has_audio = 1280, 720, False
    for st in data.get("streams") or []:
        ctype = st.get("codec_type")
        if ctype == "video" and st.get("width") and st.get("height"):
            width = int(st["width"])
            height = int(st["height"])
        elif ctype == "audio":
            has_audio = True
    return width, height, has_audio


def format_ass_time(sec: float) -> str:
    """将秒数格式化为 ASS 时间戳 H:MM:SS.cs。"""
    total_cs = max(0, int(round(sec * 100)))
    cs = total_cs % 100
    total_s = total_cs // 100
    s = total_s % 60
    total_m = total_s // 60
    m = total_m % 60
    h = total_m // 60
    return f"{h}:{m:02d}:{s:02d}.{cs:02d}"


def escape_ass_text(text: str) -> str:
    """转义 ASS 控制符并规范换行。"""
    s = (text or "").replace("\\", "\\\\").replace("{", "\\{").replace("}", "\\}")
    return s.replace("\r\n", " ").replace("\n", " ").strip()


def wrap_line(text: str, max_width: int) -> str:
    """按视觉宽度软换行（最多 2 行），防止溢出屏幕边缘。"""
    clean = escape_ass_text(text)
    if visual_width(clean) <= max_width:
        return clean
    mid = len(clean) // 2
    if " " in clean:
        best_idx = -1
        best_dist = len(clean)
        for i, ch in enumerate(clean):
            if ch == " " and abs(i - mid) < best_dist:
                best_idx = i
                best_dist = abs(i - mid)
        if best_idx > 0:
            return clean[:best_idx].strip() + r"\N" + clean[best_idx + 1 :].strip()
    return clean[:mid] + r"\N" + clean[mid:]


SUBTITLE_STYLE_PRESETS = {
    "classic": {
        "font": "Noto Sans CJK SC",
        "primary": "&H00FFFFFF",
        "outline_col": "&H00000000",
        "back_col": "&H64000000",
        "bold": -1,
        "italic": 0,
        "spacing": 0,
        "outline": 2.6,
        "shadow": 1.0,
        "scale": 1.0,
        "tag": "",
    },
    "serif_cinema": {
        "font": "Noto Serif CJK SC",
        "primary": "&H00E8F2FA",
        "outline_col": "&H00121824",
        "back_col": "&H78000000",
        "bold": -1,
        "italic": 0,
        "spacing": 2,
        "outline": 2.2,
        "shadow": 1.5,
        "scale": 1.0,
        "tag": "{\\blur0.6}",
    },
    "neon_cyber": {
        "font": "Noto Sans CJK SC Black",
        "primary": "&H00FFE880",
        "outline_col": "&H00D42BFF",
        "back_col": "&H803A0066",
        "bold": -1,
        "italic": 0,
        "spacing": 1,
        "outline": 3.2,
        "shadow": 0.0,
        "scale": 1.04,
        "tag": "{\\blur3.5}",
    },
    "gold_luxury": {
        "font": "Noto Serif CJK SC",
        "primary": "&H007CD6FF",
        "outline_col": "&H00121A32",
        "back_col": "&H78000000",
        "bold": -1,
        "italic": 0,
        "spacing": 2,
        "outline": 2.8,
        "shadow": 2.0,
        "scale": 1.04,
        "tag": "{\\blur0.8}",
    },
    "calligraphy": {
        "font": "AR PL UKai CN",
        "primary": "&H00F4FAFF",
        "outline_col": "&H00161616",
        "back_col": "&H68000000",
        "bold": 0,
        "italic": 0,
        "spacing": 3,
        "outline": 2.4,
        "shadow": 1.8,
        "scale": 1.12,
        "tag": "{\\blur0.7}",
    },
    "minimal_float": {
        "font": "Noto Sans CJK SC",
        "primary": "&H00F5F7FA",
        "outline_col": "&H40000000",
        "back_col": "&H78000000",
        "bold": 0,
        "italic": 0,
        "spacing": 2,
        "outline": 1.0,
        "shadow": 2.4,
        "scale": 0.88,
        "tag": "{\\blur0.5}",
    },
    "brush_ink": {
        "font": "Ma Shan Zheng",
        "primary": "&H00F6FAFF",
        "outline_col": "&H00121212",
        "back_col": "&H70000000",
        "bold": 0,
        "italic": 0,
        "spacing": 3,
        "outline": 2.8,
        "shadow": 2.2,
        "scale": 1.24,
        "tag": "{\\blur0.9}",
    },
    "cursive_wind": {
        "font": "Long Cang",
        "primary": "&H00FFF6EE",
        "outline_col": "&H00261E1A",
        "back_col": "&H68000000",
        "bold": 0,
        "italic": 0,
        "spacing": 2,
        "outline": 2.2,
        "shadow": 1.8,
        "scale": 1.20,
        "tag": "{\\blur0.7}",
    },
    "xiaowei_art": {
        "font": "ZCOOL XiaoWei",
        "primary": "&H00EAF5FF",
        "outline_col": "&H0024202E",
        "back_col": "&H70000000",
        "bold": 0,
        "italic": 0,
        "spacing": 2,
        "outline": 2.2,
        "shadow": 1.6,
        "scale": 1.08,
        "tag": "{\\blur0.5}",
    },
    "cinnabar_seal": {
        "font": "Ma Shan Zheng",
        "primary": "&H00F2F7FF",
        "outline_col": "&H002C28BA",
        "back_col": "&H78080820",
        "bold": 0,
        "italic": 0,
        "spacing": 3,
        "outline": 3.4,
        "shadow": 2.0,
        "scale": 1.22,
        "tag": "{\\blur1.4}",
    },
    "aurora_dream": {
        "font": "ZCOOL XiaoWei",
        "primary": "&H00FFD2FC",
        "outline_col": "&H00DC6C18",
        "back_col": "&H80301040",
        "bold": 0,
        "italic": 0,
        "spacing": 2,
        "outline": 3.0,
        "shadow": 0.0,
        "scale": 1.08,
        "tag": "{\\blur3.2}",
    },
    "retro_amber": {
        "font": "Noto Serif CJK SC",
        "primary": "&H0048AAFF",
        "outline_col": "&H00120B06",
        "back_col": "&H80000000",
        "bold": -1,
        "italic": -1,
        "spacing": 3,
        "outline": 2.4,
        "shadow": 2.4,
        "scale": 1.02,
        "tag": "{\\blur0.6}",
    },
}


def build_ass(
    cues: List[Cue],
    langs: List[str],
    width: int,
    height: int,
    subtitle_style: str = "classic",
) -> str:
    """根据画面尺寸、语言与艺术字风格生成完整 ASS 字幕脚本。"""
    preset = SUBTITLE_STYLE_PRESETS.get((subtitle_style or "classic").strip().lower(), SUBTITLE_STYLE_PRESETS["classic"])
    short_edge = max(320, min(width, height))
    bilingual = ("zh" in langs) and ("en" in langs)
    base_size = short_edge * (0.048 if bilingual else 0.052) * preset["scale"]
    main_size = max(20, int(base_size))
    en_size = max(16, int(short_edge * 0.032))
    margin_v = max(24, int(height * 0.055))
    margin_lr = max(28, int(width * 0.06))
    font_name = os.getenv("SUBTITLE_FONT_NAME") or preset["font"]

    header = "\n".join(
        [
            "[Script Info]",
            "ScriptType: v4.00+",
            f"PlayResX: {width}",
            f"PlayResY: {height}",
            "WrapStyle: 2",
            "ScaledBorderAndShadow: yes",
            "",
            "[V4+ Styles]",
            "Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, "
            "Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, "
            "Shadow, Alignment, MarginL, MarginR, MarginV, Encoding",
            f"Style: Default,{font_name},{main_size},{preset['primary']},&H000000FF,{preset['outline_col']},{preset['back_col']},"
            f"{preset['bold']},{preset['italic']},0,0,100,100,{preset['spacing']},0,1,{preset['outline']},{preset['shadow']},2,{margin_lr},{margin_lr},{margin_v},1",
            "",
            "[Events]",
            "Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text",
        ]
    )

    events: List[str] = []
    max_w = 34 if width >= height else 26
    fx_tag = preset["tag"]
    for c in cues:
        start_s = format_ass_time(c.start)
        end_s = format_ass_time(max(c.start + 0.25, c.end))
        if bilingual:
            zh_line = wrap_line(c.zh or c.text, max_w)
            en_line = escape_ass_text(c.en)
            if en_line:
                body = f"{fx_tag}{zh_line}\\N{{\\fs{en_size}\\b0\\c&H00C8F2FF&}}{en_line}"
            else:
                body = f"{fx_tag}{zh_line}"
        elif langs == ["en"]:
            body = f"{fx_tag}{wrap_line(c.en or c.text, max_w + 8)}"
        else:
            body = f"{fx_tag}{wrap_line(c.zh or c.text, max_w)}"
        events.append(f"Dialogue: 0,{start_s},{end_s},Default,,0,0,0,,{body}")
    return header + "\n" + "\n".join(events) + "\n"


def burn_hard_subtitles(
    input_mp4: str,
    ass_content: str,
    output_mp4: str,
    work_dir: str,
    ffmpeg_bin: str = "/usr/bin/ffmpeg",
) -> None:
    """使用 FFmpeg libass 滤镜将 ASS 字幕纯 CPU 硬烧录至 MP4（音频流直接 copy 无损）。"""
    ass_path = os.path.join(work_dir, "sub.ass")
    with open(ass_path, "w", encoding="utf-8") as f:
        f.write(ass_content)

    ffmpeg_threads = max(1, min(16, int(os.getenv("SUBTITLE_FFMPEG_THREADS", "8"))))
    cmd = [
        ffmpeg_bin,
        "-y",
        "-i",
        input_mp4,
        "-vf",
        "ass=sub.ass",
        "-c:v",
        "libx264",
        "-preset",
        "fast",
        "-crf",
        "18",
        "-pix_fmt",
        "yuv420p",
        "-threads",
        str(ffmpeg_threads),
        "-c:a",
        "copy",
        "-movflags",
        "+faststart",
        output_mp4,
    ]
    res = subprocess.run(cmd, cwd=work_dir, capture_output=True, text=True, check=False)
    if res.returncode != 0:
        raise RuntimeError(f"FFmpeg 硬字幕烧录失败 (code={res.returncode}): {(res.stderr or '')[-400:]}")
    if not os.path.exists(output_mp4) or os.path.getsize(output_mp4) == 0:
        raise RuntimeError("FFmpeg 输出视频文件为空")
