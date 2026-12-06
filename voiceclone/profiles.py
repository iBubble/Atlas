"""声纹档案存储、音域标注、音频规整与伴奏/克隆人声混音母带处理工具。"""

from __future__ import annotations

import json
import math
import os
import re
import shutil
import subprocess
import uuid
from dataclasses import asdict, dataclass
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Dict, List, Optional

DEFAULT_VOICES_DIR = os.getenv("VOICECLONE_VOICES_DIR", "/mnt/data/srvor/outputs/voices")
_SAFE_ID_RE = re.compile(r"^[a-zA-Z0-9_-]{4,64}$")


@dataclass
class VoiceProfile:
    id: str
    name: str
    created_at: str
    duration_s: float
    f0_median_hz: float
    f0_min_hz: float
    f0_max_hz: float
    pitch_label: str
    embedding_dim: int
    separated_backing: bool
    source_filename: str


def classify_pitch_range(f0_hz: float) -> str:
    """根据歌手基频中位数估算音域特征标签。"""
    if f0_hz <= 0:
        return "待测定音域"
    if f0_hz < 135:
        return f"浑厚低音 (~{int(round(f0_hz))} Hz)"
    if f0_hz < 185:
        return f"温暖中低音 (~{int(round(f0_hz))} Hz)"
    if f0_hz < 250:
        return f"清亮中音 (~{int(round(f0_hz))} Hz)"
    return f"高亢清透高音 (~{int(round(f0_hz))} Hz)"


def compute_auto_pitch_shift(src_f0_hz: float, tgt_f0_hz: float) -> int:
    """计算源唱腔与目标歌手音域之间的自然半音移调（限 -12~+12 半音，避免跨音域破音）。"""
    if src_f0_hz <= 20 or tgt_f0_hz <= 20:
        return 0
    semi = int(round(12.0 * math.log2(tgt_f0_hz / src_f0_hz)))
    # 微小音高差保持原调，仅当跨越超过 4 个半音（约半个八度以上）时自动适配移调
    if abs(semi) < 4:
        return 0
    return max(-12, min(12, semi))


def normalize_audio_to_wav(src_path: Path, dst_wav: Path, sample_rate: int = 44100, channels: int = 1) -> None:
    """用 ffmpeg 将任意音频转为指定采样率 PCM WAV。"""
    ffmpeg = shutil.which("ffmpeg") or "/usr/bin/ffmpeg"
    cmd = [
        ffmpeg, "-y", "-v", "error", "-nostdin", "-i", str(src_path),
        "-vn", "-ac", str(channels), "-ar", str(sample_rate), "-c:a", "pcm_s16le", str(dst_wav),
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if res.returncode != 0 or not dst_wav.is_file():
        raise RuntimeError(f"音频转码失败: {(res.stderr or '')[-400:]}")


def trim_clean_vocal_segment(src_wav: Path, dst_wav: Path, max_sec: float = 16.0) -> float:
    """剥离前后静音并返回截取后干声时长（秒），作为 Seed-VC 参考声纹提示音频。"""
    ffmpeg = shutil.which("ffmpeg") or "/usr/bin/ffmpeg"
    ffprobe = shutil.which("ffprobe") or "/usr/bin/ffprobe"
    filt = "silenceremove=start_periods=1:start_duration=0.1:start_threshold=-42dB:stop_periods=-1:stop_duration=0.35:stop_threshold=-42dB"
    cmd = [
        ffmpeg, "-y", "-v", "error", "-nostdin", "-i", str(src_wav),
        "-af", filt, "-t", f"{max_sec:.2f}", "-ac", "1", "-ar", "44100", "-c:a", "pcm_s16le", str(dst_wav),
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if res.returncode != 0 or not dst_wav.is_file() or dst_wav.stat().st_size < 4000:
        # 回退仅按时长裁剪原始音频
        subprocess.run(
            [ffmpeg, "-y", "-v", "error", "-nostdin", "-i", str(src_wav), "-t", f"{max_sec:.2f}", "-ac", "1", "-ar", "44100", str(dst_wav)],
            check=True, capture_output=True,
        )
    pr = subprocess.run(
        [ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "json", str(dst_wav)],
        capture_output=True, text=True, check=False,
    )
    try:
        return round(float((json.loads(pr.stdout or "{}").get("format") or {}).get("duration") or 0.0), 3)
    except Exception:
        return 0.0


def mix_cloned_vocal_with_backing(
    cloned_vocal_wav: Path,
    backing_wav: Optional[Path],
    output_path: Path,
    audio_format: str = "flac",
) -> float:
    """将克隆主唱人声高通滤波润色后，与原曲立体声伴奏对齐混音为 48kHz 成品并探测时长。"""
    ffmpeg = shutil.which("ffmpeg") or "/usr/bin/ffmpeg"
    ffprobe = shutil.which("ffprobe") or "/usr/bin/ffprobe"
    fmt = (audio_format or "flac").strip().lower()
    if fmt not in {"flac", "wav", "mp3"}:
        fmt = "flac"

    codec_args = ["-c:a", "flac"] if fmt == "flac" else (["-c:a", "libmp3lame", "-b:a", "320k"] if fmt == "mp3" else ["-c:a", "pcm_s16le"])
    if backing_wav and backing_wav.is_file():
        filt = (
            "[0:a]aresample=48000,pan=stereo|c0=c0|c1=c0,highpass=f=85,volume=1.18[v];"
            "[1:a]aresample=48000,volume=0.92[b];"
            "[v][b]amix=inputs=2:duration=longest:dropout_transition=2,alimiter=limit=0.96[out]"
        )
        cmd = [ffmpeg, "-y", "-v", "error", "-i", str(cloned_vocal_wav), "-i", str(backing_wav), "-filter_complex", filt, "-map", "[out]", "-ar", "48000", *codec_args, str(output_path)]
    else:
        cmd = [ffmpeg, "-y", "-v", "error", "-i", str(cloned_vocal_wav), "-af", "aresample=48000,pan=stereo|c0=c0|c1=c0,highpass=f=85", "-ar", "48000", *codec_args, str(output_path)]

    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if res.returncode != 0 or not output_path.is_file():
        raise RuntimeError(f"人声伴奏混音合成失败: {(res.stderr or '')[-500:]}")
    pr = subprocess.run([ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "json", str(output_path)], capture_output=True, text=True, check=False)
    try:
        return round(float((json.loads(pr.stdout or "{}").get("format") or {}).get("duration") or 0.0), 3)
    except Exception:
        return 0.0


class VoiceStore:
    """持久化声纹档案磁盘仓库（每个 voice_id 独立目录存放 meta.json / clean_vocal.wav / speaker_emb.pt）。"""

    def __init__(self, root_dir: str = DEFAULT_VOICES_DIR) -> None:
        self.root = Path(root_dir)
        self.root.mkdir(parents=True, exist_ok=True)

    def _safe_dir(self, voice_id: str) -> Path:
        if not _SAFE_ID_RE.match(voice_id or ""):
            raise ValueError(f"非法的声纹 ID: {voice_id!r}")
        p = self.root / voice_id
        return p

    def new_voice_id(self) -> str:
        ts = datetime.now(timezone.utc).strftime("%Y%m%d_%H%M%S")
        return f"vc_{ts}_{uuid.uuid4().hex[:6]}"

    def list_profiles(self) -> List[Dict[str, Any]]:
        items: List[Dict[str, Any]] = []
        for entry in sorted(self.root.iterdir(), key=lambda p: p.name, reverse=True):
            meta_file = entry / "meta.json"
            if not entry.is_dir() or not meta_file.is_file():
                continue
            try:
                items.append(json.loads(meta_file.read_text(encoding="utf-8")))
            except Exception:
                continue
        return items

    def get_dir(self, voice_id: str) -> Path:
        d = self._safe_dir(voice_id)
        if not (d / "meta.json").is_file():
            raise FileNotFoundError(f"未找到声纹档案: {voice_id}")
        return d

    def save_profile(self, profile: VoiceProfile, clean_wav: Path, emb_path: Optional[Path] = None) -> Dict[str, Any]:
        d = self._safe_dir(profile.id)
        d.mkdir(parents=True, exist_ok=True)
        shutil.copy2(clean_wav, d / "clean_vocal.wav")
        if emb_path and emb_path.is_file():
            shutil.copy2(emb_path, d / "speaker_emb.pt")
        data = asdict(profile)
        (d / "meta.json").write_text(json.dumps(data, ensure_ascii=False, indent=2), encoding="utf-8")
        return data

    def delete_profile(self, voice_id: str) -> bool:
        d = self._safe_dir(voice_id)
        if not d.exists():
            return False
        shutil.rmtree(d, ignore_errors=True)
        return True
