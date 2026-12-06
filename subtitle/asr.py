"""CPU 语音活动检测与自动语音识别模块（基于 faster-whisper int8）。"""

from __future__ import annotations

import json
import os
import re
import subprocess
import wave
from dataclasses import dataclass
from typing import List, Optional

import numpy as np


HALLUCINATION_PHRASES = {
    "thank you",
    "thank you.",
    "thanks for watching",
    "thanks for watching.",
    "谢谢观看",
    "感谢观看",
    "字幕由amara.org社区提供",
    "请不吝点赞 订阅 转发 打赏支持明镜与点点栏目",
    "you",
    ".",
    "...",
    "。",
}


@dataclass
class WordTiming:
    start: float
    end: float
    text: str


@dataclass
class Cue:
    start: float
    end: float
    text: str
    words: List[WordTiming]
    zh: str = ""
    en: str = ""


def has_audio_stream(mp4_path: str, ffprobe_bin: str = "/usr/bin/ffprobe") -> bool:
    """使用 ffprobe 检测视频文件是否包含音频流。"""
    cmd = [
        ffprobe_bin,
        "-v",
        "error",
        "-select_streams",
        "a",
        "-show_entries",
        "stream=index",
        "-of",
        "json",
        mp4_path,
    ]
    res = subprocess.run(cmd, capture_output=True, text=True, check=False)
    if res.returncode != 0:
        return False
    try:
        payload = json.loads(res.stdout or "{}")
        return len(payload.get("streams") or []) > 0
    except json.JSONDecodeError:
        return False


def extract_audio_wav(
    mp4_path: str,
    wav_path: str,
    ffmpeg_bin: str = "/usr/bin/ffmpeg",
    ffprobe_bin: str = "/usr/bin/ffprobe",
) -> bool:
    """从 MP4 抽取单声道 16kHz WAV 音轨；若无音频流返回 False。"""
    if not has_audio_stream(mp4_path, ffprobe_bin=ffprobe_bin):
        return False
    cmd = [
        ffmpeg_bin,
        "-y",
        "-i",
        mp4_path,
        "-vn",
        "-ac",
        "1",
        "-ar",
        "16000",
        "-f",
        "wav",
        wav_path,
    ]
    subprocess.run(cmd, capture_output=True, text=True, check=True)
    return os.path.exists(wav_path) and os.path.getsize(wav_path) > 44


def is_hallucination(text: str, no_speech_prob: float, avg_logprob: float, duration: float) -> bool:
    """过滤静音误识别或高噪声置信度低片段，防止幻觉字幕。"""
    cleaned = text.strip()
    if not cleaned:
        return True
    if no_speech_prob > 0.72:
        return True
    if avg_logprob < -1.15:
        return True
    lower = cleaned.lower().strip("，。！？,.!?:;\"' ")
    if lower in HALLUCINATION_PHRASES or cleaned.lower() in HALLUCINATION_PHRASES:
        if no_speech_prob > 0.35 or duration < 1.2:
            return True
    return False


def load_wav_float32(wav_path: str) -> np.ndarray:
    """使用标准库 wave 读取 16-bit PCM WAV 为 float32 一维数组（绕过 PyAV 版本兼容差异）。"""
    with wave.open(wav_path, "rb") as wf:
        frames = wf.readframes(wf.getnframes())
    if not frames:
        return np.zeros(0, dtype=np.float32)
    return np.frombuffer(frames, dtype=np.int16).astype(np.float32) / 32768.0


class ASREngine:
    """纯 CPU 运行的 faster-whisper 语音识别引擎。"""

    def __init__(
        self,
        model_size: Optional[str] = None,
        model_dir: Optional[str] = None,
        cpu_threads: Optional[int] = None,
    ) -> None:
        self.model_size = model_size or os.getenv("SUBTITLE_WHISPER_MODEL", "small")
        self.model_dir = model_dir or os.getenv("SUBTITLE_MODEL_DIR", "/mnt/data/srvor/subtitle/models")
        self.cpu_threads = cpu_threads or max(1, min(16, int(os.getenv("SUBTITLE_CPU_THREADS", "12"))))
        self._model = None

    @property
    def loaded(self) -> bool:
        return self._model is not None

    def ensure_loaded(self) -> None:
        """懒加载或启动预热 WhisperModel（优先本地离线目录，纯 CPU int8）。"""
        if self._model is not None:
            return
        os.makedirs(self.model_dir, exist_ok=True)
        from faster_whisper import WhisperModel

        local_dir = os.path.join(self.model_dir, f"faster-whisper-{self.model_size}")
        if os.path.isdir(self.model_size) and os.path.isfile(os.path.join(self.model_size, "model.bin")):
            self._model = WhisperModel(
                self.model_size,
                device="cpu",
                compute_type="int8",
                cpu_threads=self.cpu_threads,
                num_workers=1,
                local_files_only=True,
            )
            return
        if os.path.isfile(os.path.join(local_dir, "model.bin")):
            self._model = WhisperModel(
                local_dir,
                device="cpu",
                compute_type="int8",
                cpu_threads=self.cpu_threads,
                num_workers=1,
                local_files_only=True,
            )
            return

        self._model = WhisperModel(
            self.model_size,
            device="cpu",
            compute_type="int8",
            cpu_threads=self.cpu_threads,
            num_workers=1,
            download_root=self.model_dir,
        )

    def transcribe(self, wav_path: str, langs: List[str]) -> List[Cue]:
        """对 16kHz 单声道 WAV 执行 VAD + ASR 识别并返回词级时间戳列表。"""
        self.ensure_loaded()
        audio_arr = load_wav_float32(wav_path)
        if audio_arr.size == 0:
            return []
        kwargs = {
            "vad_filter": True,
            "vad_parameters": {"min_silence_duration_ms": 350, "speech_pad_ms": 150},
            "word_timestamps": True,
            "beam_size": 5,
            "condition_on_previous_text": False,
        }
        if langs == ["zh"]:
            kwargs["initial_prompt"] = "以下是普通话简体中文字幕。"
        elif langs == ["en"]:
            kwargs["initial_prompt"] = "Clear English dialogue subtitles."

        segments, _ = self._model.transcribe(audio_arr, **kwargs)
        cues: List[Cue] = []
        for seg in segments:
            text = (seg.text or "").strip()
            dur = max(0.0, float(seg.end) - float(seg.start))
            if is_hallucination(text, float(getattr(seg, "no_speech_prob", 0.0)), float(getattr(seg, "avg_logprob", 0.0)), dur):
                continue
            words: List[WordTiming] = []
            for w in getattr(seg, "words", None) or []:
                wt = (w.word or "").strip()
                if not wt:
                    continue
                words.append(WordTiming(start=float(w.start), end=float(w.end), text=wt))
            cues.append(Cue(start=float(seg.start), end=float(seg.end), text=text, words=words))
        return cues

    def transcribe_singing(self, wav_path: str, lyrics: str = "") -> List[Cue]:
        """专为带伴奏歌曲人声优化的 ASR：禁用误杀歌声的 VAD，利用歌词词表引导并保留词级时间戳。"""
        self.ensure_loaded()
        audio_arr = load_wav_float32(wav_path)
        if audio_arr.size == 0:
            return []

        clean_lines = [
            ln.strip()
            for ln in (lyrics or "").replace("\r\n", "\n").split("\n")
            if ln.strip() and not re.match(r"^\[[^\]]+\]$", ln.strip())
        ]
        joined = " ".join(clean_lines)
        has_zh = any("\u4e00" <= ch <= "\u9fff" for ch in joined)
        has_en = any(("a" <= ch <= "z") or ("A" <= ch <= "Z") for ch in joined)

        kwargs = {
            "vad_filter": False,
            "word_timestamps": True,
            "beam_size": 5,
            "condition_on_previous_text": False,
            "no_speech_threshold": 0.90,
            "log_prob_threshold": -2.5,
        }
        if has_zh and not has_en:
            kwargs["language"] = "zh"
            kwargs["initial_prompt"] = "以下是普通话简体中文歌曲歌词。"
        elif has_en and not has_zh:
            kwargs["language"] = "en"
            kwargs["initial_prompt"] = "Clear English song lyrics."
        elif joined:
            kwargs["initial_prompt"] = "以下是中英文歌曲歌词。"

        segments, _ = self._model.transcribe(audio_arr, **kwargs)
        cues: List[Cue] = []
        for seg in segments:
            text = re.sub(r"[\u200b\ufeff]+", "", (seg.text or "")).strip()
            has_alnum = bool(re.search(r"[0-9a-zA-Z\u4e00-\u9fff]", text))
            dur = max(0.0, float(seg.end) - float(seg.start))
            if not has_alnum or dur < 0.25:
                continue
            words: List[WordTiming] = []
            for w in getattr(seg, "words", None) or []:
                wt = re.sub(r"[\u200b\ufeff]+", "", (w.word or "")).strip()
                if not wt or not re.search(r"[0-9a-zA-Z\u4e00-\u9fff]", wt):
                    continue
                words.append(WordTiming(start=float(w.start), end=float(w.end), text=wt))
            c_start = words[0].start if words else float(seg.start)
            c_end = words[-1].end if words else float(seg.end)
            if c_end > c_start + 0.15:
                cues.append(Cue(start=c_start, end=c_end, text=text, words=words))
        return cues
