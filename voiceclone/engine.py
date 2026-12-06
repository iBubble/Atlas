"""基于 Demucs + CAMPPlus + RMVPE + Seed-VC (F0 44kHz) 的 AI 声纹学习与歌声转换引擎。"""

from __future__ import annotations

import asyncio
import json
import logging
import os
import re
import sys
import tempfile
import threading
import time
from pathlib import Path
from typing import Any, Callable, Dict, Optional, Tuple

os.environ.setdefault("HF_ENDPOINT", "https://hf-mirror.com")

import numpy as np

try:
    from .profiles import (
        VoiceProfile,
        VoiceStore,
        classify_pitch_range,
        compute_auto_pitch_shift,
        mix_cloned_vocal_with_backing,
        normalize_audio_to_wav,
        trim_clean_vocal_segment,
    )
except ImportError:
    from profiles import (
        VoiceProfile,
        VoiceStore,
        classify_pitch_range,
        compute_auto_pitch_shift,
        mix_cloned_vocal_with_backing,
        normalize_audio_to_wav,
        trim_clean_vocal_segment,
    )

logger = logging.getLogger("srvor-voiceclone")

DEFAULT_SEEDVC_DIR = os.getenv("VOICECLONE_SEEDVC_DIR", "/mnt/data/srvor/voiceclone/seed-vc")
DEFAULT_CKPT_DIR = os.getenv("VOICECLONE_CKPT_DIR", "/mnt/data/srvor/weights/voiceclone")


def _crossfade_wave(chunk1: np.ndarray, chunk2: np.ndarray, overlap: int) -> np.ndarray:
    fade_out = np.cos(np.linspace(0, np.pi / 2, overlap)) ** 2
    fade_in = np.cos(np.linspace(np.pi / 2, 0, overlap)) ** 2
    n = min(overlap, len(chunk1), len(chunk2))
    out = chunk2.copy()
    out[:n] = out[:n] * fade_in[:n] + chunk1[-n:] * fade_out[:n]
    return out


class VoiceCloneEngine:
    """单机 192 核 CPU 常驻的 Demucs + CAMPPlus + RMVPE + Seed-VC 声音克隆与唱腔转换引擎。"""

    def __init__(
        self,
        voices_dir: Optional[str] = None,
        seed_vc_dir: str = DEFAULT_SEEDVC_DIR,
        ckpt_dir: str = DEFAULT_CKPT_DIR,
    ) -> None:
        self.store = VoiceStore(voices_dir) if voices_dir else VoiceStore()
        self.seed_vc_dir = seed_vc_dir
        self.ckpt_dir = Path(ckpt_dir)
        self.ckpt_dir.mkdir(parents=True, exist_ok=True)
        os.environ.setdefault("HF_HUB_CACHE", str(self.ckpt_dir / "hf"))
        os.environ.setdefault("TORCH_HOME", str(self.ckpt_dir / "torch"))

        self._lock = threading.Lock()
        self._cancel_event = threading.Event()
        self._prog_lock = threading.Lock()
        self._progress: Dict[str, Any] = {
            "active": False,
            "stage": "idle",
            "stage_label": "",
            "detail": "",
            "progress": 0,
            "eta_seconds": -1,
            "chunk": 0,
            "total_chunks": 0,
            "updated_at": 0.0,
        }
        self.loaded = False
        self.device = None
        self.sr = 44100
        self.hop_length = 512
        self._demucs = None
        self._dit_model = None
        self._semantic_fn: Optional[Callable] = None
        self._f0_fn: Optional[Callable] = None
        self._vocoder_fn: Optional[Callable] = None
        self._campplus = None
        self._mel_fn: Optional[Callable] = None

    def _set_progress(
        self,
        active: bool,
        stage: str,
        stage_label: str,
        detail: str,
        progress: int,
        eta_seconds: int = -1,
        chunk: int = 0,
        total_chunks: int = 0,
    ) -> None:
        with self._prog_lock:
            self._progress = {
                "active": bool(active),
                "stage": stage,
                "stage_label": stage_label,
                "detail": detail,
                "progress": max(0, min(100, int(progress))),
                "eta_seconds": int(eta_seconds),
                "chunk": int(chunk),
                "total_chunks": int(total_chunks),
                "updated_at": time.time(),
            }

    def get_progress(self) -> Dict[str, Any]:
        """返回当前声纹学习/转换的实时进度及剩余时间估算。"""
        with self._prog_lock:
            snap = dict(self._progress)
        eta = int(snap.get("eta_seconds", -1))
        upd = float(snap.get("updated_at") or 0.0)
        if snap.get("active") and eta >= 0 and upd > 0:
            rem = eta - int(max(0.0, time.time() - upd))
            snap["eta_seconds"] = max(0, rem)
        return snap

    def request_cancel(self) -> None:
        """通知正在进行的推理任务尽快安全中止并释放处理锁。"""
        self._cancel_event.set()

    def _check_cancel(self) -> None:
        if self._cancel_event.is_set():
            raise RuntimeError("任务已被用户取消")

    def ensure_demucs_loaded(self) -> None:
        """按需仅加载 Demucs (htdemucs) 至 CPU，供 MTV 对口型等纯人声分离流程快速调用。"""
        if self._demucs is not None:
            return
        with self._lock:
            if self._demucs is not None:
                return
            import torch
            from demucs.pretrained import get_model as get_demucs_model

            cpu_threads = min(32, max(4, (os.cpu_count() or 8) // 4))
            torch.set_num_threads(cpu_threads)
            if self.device is None:
                self.device = torch.device("cpu")
            self._demucs = get_demucs_model("htdemucs").eval().to(self.device)

    def ensure_loaded(self) -> None:
        if self.loaded:
            return
        with self._lock:
            if not self.loaded:
                self._load_locked()

    def _load_locked(self) -> None:
        import torch
        import yaml
        from huggingface_hub import hf_hub_download

        t0 = time.perf_counter()
        cpu_threads = min(32, max(4, (os.cpu_count() or 8) // 4))
        torch.set_num_threads(cpu_threads)
        self.device = torch.device("cpu")
        logger.info("正在加载 Demucs + CAMPPlus + RMVPE + Seed-VC(44k F0) 至 CPU (threads=%d)...", cpu_threads)
        self._set_progress(
            True,
            "encoding",
            "正在预热加载 AI 声纹克隆模型",
            "首次启动正在加载 Demucs / Seed-VC / BigVGAN 权重至内存（约 60 秒）…",
            5,
            65,
        )
        try:
            if self.seed_vc_dir not in sys.path:
                sys.path.insert(0, self.seed_vc_dir)
            os.chdir(self.seed_vc_dir)
            ckpt_link = Path(self.seed_vc_dir) / "checkpoints"
            if not ckpt_link.exists():
                ckpt_link.symlink_to(self.ckpt_dir)

            if self._demucs is None:
                from demucs.pretrained import get_model as get_demucs_model
                self._demucs = get_demucs_model("htdemucs").eval().to(self.device)

            from modules.commons import build_model, load_checkpoint, recursive_munch
            from modules.audio import mel_spectrogram
            from modules.rmvpe import RMVPE
            from modules.campplus.DTDNN import CAMPPlus
            from modules.bigvgan import bigvgan
            from transformers import AutoFeatureExtractor, WhisperModel

            dit_ckpt = hf_hub_download("Plachta/Seed-VC", "DiT_seed_v2_uvit_whisper_base_f0_44k_bigvgan_pruned_ft_ema_v2.pth", cache_dir=str(self.ckpt_dir))
            dit_cfg = hf_hub_download("Plachta/Seed-VC", "config_dit_mel_seed_uvit_whisper_base_f0_44k.yml", cache_dir=str(self.ckpt_dir))
            cfg = yaml.safe_load(open(dit_cfg, "r"))
            self.sr = int(cfg["preprocess_params"]["sr"])
            self.hop_length = int(cfg["preprocess_params"]["spect_params"]["hop_length"])

            mp = recursive_munch(cfg["model_params"])
            mp.dit_type = "DiT"
            dit_model = build_model(mp, stage="DiT")
            dit_model, _, _, _ = load_checkpoint(dit_model, None, dit_ckpt, load_only_params=True, ignore_modules=[], is_distributed=False)
            for k in dit_model:
                dit_model[k].eval().to(self.device)
            dit_model.cfm.estimator.setup_caches(max_batch_size=1, max_seq_length=8192)
            self._dit_model = dit_model

            rmvpe_path = hf_hub_download("lj1995/VoiceConversionWebUI", "rmvpe.pt", cache_dir=str(self.ckpt_dir))
            self._f0_fn = RMVPE(rmvpe_path, is_half=False, device=self.device).infer_from_audio

            camp_path = hf_hub_download("funasr/campplus", "campplus_cn_common.bin", cache_dir=str(self.ckpt_dir))
            camp = CAMPPlus(feat_dim=80, embedding_size=192)
            camp.load_state_dict(torch.load(camp_path, map_location="cpu"))
            self._campplus = camp.eval().to(self.device)

            bgv = bigvgan.BigVGAN.from_pretrained(mp.vocoder.name, use_cuda_kernel=False)
            bgv.remove_weight_norm()
            self._vocoder_fn = bgv.eval().to(self.device)

            w_name = mp.speech_tokenizer.name
            whisper_m = WhisperModel.from_pretrained(w_name, torch_dtype=torch.float32).to(self.device).eval()
            del whisper_m.decoder
            w_fe = AutoFeatureExtractor.from_pretrained(w_name)

            def semantic_fn(waves_16k):
                ori = w_fe([waves_16k.squeeze(0).cpu().numpy()], return_tensors="pt", return_attention_mask=True)
                inp = whisper_m._mask_input_features(ori.input_features, attention_mask=ori.attention_mask).to(self.device)
                with torch.no_grad():
                    out = whisper_m.encoder(inp.float(), head_mask=None, output_attentions=False, output_hidden_states=False, return_dict=True)
                return out.last_hidden_state.float()[:, :waves_16k.size(-1) // 320 + 1]

            self._semantic_fn = semantic_fn
            sp = cfg["preprocess_params"]["spect_params"]
            mel_args = {
                "n_fft": sp["n_fft"], "win_size": sp["win_length"], "hop_size": sp["hop_length"],
                "num_mels": sp["n_mels"], "sampling_rate": self.sr,
                "fmin": sp.get("fmin", 0), "fmax": None if sp.get("fmax", "None") == "None" else 8000, "center": False,
            }
            self._mel_fn = lambda x: mel_spectrogram(x, **mel_args)
            self.loaded = True
            logger.info("声纹克隆全栈模型加载完成，耗时 %.2fs", time.perf_counter() - t0)
        finally:
            self._set_progress(False, "idle", "", "", 0, -1)

    def _separate_stems(self, audio_path: Path, out_dir: Path) -> Tuple[Path, Path]:
        """利用 htdemucs 将歌曲或导入音频拆分为干净人声干声 (44.1kHz) 与立体声伴奏。"""
        import soundfile as sf
        import torch
        from demucs.apply import apply_model

        stereo_wav = out_dir / "demucs_in.wav"
        normalize_audio_to_wav(audio_path, stereo_wav, sample_rate=self._demucs.samplerate, channels=2)
        wav_np, _ = sf.read(str(stereo_wav), dtype="float32", always_2d=True)
        wav_2d = torch.from_numpy(wav_np.T).to(self.device)
        ref = wav_2d.mean(0)
        ref_mean = ref.mean()
        ref_std = ref.std() + 1e-8
        mix_norm = ((wav_2d - ref_mean) / ref_std).unsqueeze(0)
        with torch.no_grad():
            sources = apply_model(self._demucs, mix_norm, shifts=0, split=True, overlap=0.25, progress=False)
        sources = sources * ref_std + ref_mean
        names = list(self._demucs.sources)
        v_idx = names.index("vocals")
        vocals = sources[0, v_idx].cpu().numpy().T
        backing = sources[0, [i for i in range(len(names)) if i != v_idx]].sum(dim=0).cpu().numpy().T
        vocals_p = out_dir / "vocals.wav"
        backing_p = out_dir / "backing.wav"
        sf.write(str(vocals_p), vocals.mean(axis=1), self._demucs.samplerate)
        sf.write(str(backing_p), backing, self._demucs.samplerate)
        return vocals_p, backing_p

    def _extract_speaker_and_f0(self, wav_44k: np.ndarray):
        import torch
        import torchaudio

        wav_t = torch.from_numpy(wav_44k).unsqueeze(0).float().to(self.device)
        wav_16k = torchaudio.functional.resample(wav_t, self.sr, 16000)
        feat = torchaudio.compliance.kaldi.fbank(wav_16k, num_mel_bins=80, dither=0, sample_frequency=16000)
        feat = feat - feat.mean(dim=0, keepdim=True)
        with torch.no_grad():
            emb = self._campplus(feat.unsqueeze(0))
            f0 = torch.from_numpy(self._f0_fn(wav_16k[0], thred=0.03)).to(self.device)[None]
        return emb, wav_t, wav_16k, f0

    def learn_voice(self, audio_path: Path, name: str, source_filename: str = "") -> Dict[str, Any]:
        """导入人声 -> Demucs 去伴奏提纯 -> CAMPPlus 学习 192 维声纹 -> RMVPE 测定音域 -> 入库。"""
        self.ensure_loaded()
        import librosa
        import torch

        t0 = time.perf_counter()
        self._set_progress(True, "encoding", "正在学习上传人声音频声纹特征", "正在使用 Demucs 分离干净人声并去除伴奏…", 10, 35)
        try:
            with self._lock, tempfile.TemporaryDirectory(prefix="vc_learn_") as td:
                self._cancel_event.clear()
                work = Path(td)
                vocals_wav, _ = self._separate_stems(audio_path, work)
                self._check_cancel()
                self._set_progress(True, "encoding", "正在提取 192 维声纹特征与音域档案", "正在提纯主唱人声并测算 F0 音域…", 65, 8)
                clean_wav = work / "clean_vocal.wav"
                dur_s = trim_clean_vocal_segment(vocals_wav, clean_wav, max_sec=16.0)
                wav_arr, _ = librosa.load(str(clean_wav), sr=self.sr)
                emb, _, _, f0 = self._extract_speaker_and_f0(wav_arr)
                voiced = f0[f0 > 1].cpu().numpy()
                if len(voiced) > 5:
                    f0_med = float(np.median(voiced))
                    f0_min = float(np.percentile(voiced, 5))
                    f0_max = float(np.percentile(voiced, 95))
                else:
                    f0_med, f0_min, f0_max = 0.0, 0.0, 0.0
                emb_file = work / "speaker_emb.pt"
                torch.save(emb.cpu(), emb_file)
                vid = self.store.new_voice_id()
                prof = VoiceProfile(
                    id=vid,
                    name=(name or "").strip()[:48] or f"声纹_{vid[-6:]}",
                    created_at=time.strftime("%Y-%m-%dT%H:%M:%S%z"),
                    duration_s=dur_s,
                    f0_median_hz=round(f0_med, 1),
                    f0_min_hz=round(f0_min, 1),
                    f0_max_hz=round(f0_max, 1),
                    pitch_label=classify_pitch_range(f0_med),
                    embedding_dim=int(emb.shape[-1]),
                    separated_backing=True,
                    source_filename=source_filename or audio_path.name,
                )
                saved = self.store.save_profile(prof, clean_wav, emb_file)
                saved["elapsed_ms"] = int((time.perf_counter() - t0) * 1000)
                return saved
        finally:
            self._set_progress(False, "idle", "", "", 0, -1)

    def _encode_long_whisper(self, waves_16k):
        import torch

        chunk_samples = 16000 * 30
        if waves_16k.size(-1) <= chunk_samples:
            return self._semantic_fn(waves_16k)
        ov_sec = 5
        ov_samples = 16000 * ov_sec
        pieces = []
        buf = None
        cursor = 0
        while cursor < waves_16k.size(-1):
            if buf is None:
                chunk = waves_16k[:, cursor:cursor + chunk_samples]
                cursor += chunk_samples
            else:
                chunk = torch.cat([buf, waves_16k[:, cursor:cursor + (chunk_samples - ov_samples)]], dim=-1)
                cursor += chunk.size(-1) - ov_samples
            s_part = self._semantic_fn(chunk)
            pieces.append(s_part if buf is None else s_part[:, 50 * ov_sec:])
            buf = chunk[:, -ov_samples:]
        return torch.cat(pieces, dim=1)

    def _vocode_mel_chunked(
        self,
        vc_mel,
        on_batch_progress: Optional[Callable[[int, int], None]] = None,
    ) -> np.ndarray:
        """批量+分块运行 BigVGAN 声码器（关闭 aarch64 mkldnn，batch=8 提速 2.2x 并稳控内存）。"""
        import torch

        prev_mkldnn = torch.backends.mkldnn.enabled
        torch.backends.mkldnn.enabled = False
        try:
            total_frames = int(vc_mel.size(2))
            chunk_frames = 128
            ov_frames = 16
            if total_frames <= chunk_frames + ov_frames:
                wav_out = self._vocoder_fn(vc_mel.float()).squeeze().cpu().numpy()
                if on_batch_progress is not None:
                    on_batch_progress(1, 1)
                return wav_out

            slices = []
            f_pos = 0
            while f_pos < total_frames:
                end = min(total_frames, f_pos + chunk_frames)
                slices.append((f_pos, end, end >= total_frames))
                if end >= total_frames:
                    break
                f_pos = end - ov_frames

            waves = []
            max_batch = 8
            total_batches = max(1, (len(slices) + max_batch - 1) // max_batch)
            for b_idx, bi in enumerate(range(0, len(slices), max_batch), start=1):
                self._check_cancel()
                batch_meta = slices[bi:bi + max_batch]
                max_len = max(e - s for s, e, _ in batch_meta)
                if len(batch_meta) > 1 and all((e - s) == max_len for s, e, _ in batch_meta):
                    batched = torch.cat([vc_mel[:, :, s:e].float() for s, e, _ in batch_meta], dim=0)
                    out = self._vocoder_fn(batched).squeeze(1).cpu().numpy()
                    waves.extend([out[k] for k in range(len(batch_meta))])
                else:
                    for s, e, _ in batch_meta:
                        waves.append(self._vocoder_fn(vc_mel[:, :, s:e].float()).squeeze().cpu().numpy())
                if on_batch_progress is not None:
                    on_batch_progress(b_idx, total_batches)

            ov_samples = ov_frames * self.hop_length
            parts = []
            prev_tail = None
            for idx, ((_, _, is_last), w) in enumerate(zip(slices, waves)):
                if idx == 0:
                    parts.append(w[:-ov_samples])
                    prev_tail = w[-ov_samples:]
                elif is_last:
                    parts.append(_crossfade_wave(prev_tail, w, ov_samples))
                else:
                    parts.append(_crossfade_wave(prev_tail, w[:-ov_samples], ov_samples))
                    prev_tail = w[-ov_samples:]
            return np.concatenate(parts) if parts else np.zeros(0, dtype=np.float32)
        finally:
            torch.backends.mkldnn.enabled = prev_mkldnn

    def convert_song(
        self,
        song_path: Path,
        voice_id: str,
        output_path: Path,
        *,
        output_format: str = "flac",
        auto_pitch: bool = True,
        diffusion_steps: int = 16,
        cfg_rate: float = 0.7,
        separate_bgm: bool = True,
    ) -> Dict[str, Any]:
        """提取源音频人声 -> 用学习到的目标声纹完成零样本转换 -> 可选伴奏无损重混输出。"""
        self.ensure_loaded()
        import librosa
        import soundfile as sf
        import torch
        import torchaudio

        t0 = time.perf_counter()
        v_dir = self.store.get_dir(voice_id)
        meta = json.loads((v_dir / "meta.json").read_text(encoding="utf-8"))
        steps = max(8, min(30, int(diffusion_steps)))

        if separate_bgm:
            self._set_progress(True, "encoding", "正在分离原音频人声与伴奏 (Demucs)", "正在解析并分离纯净人声干声与立体声伴奏…", 12, -1)
        else:
            self._set_progress(True, "encoding", "正在读取音频与目标声纹", "正在规范化采样率并加载声纹特征…", 12, -1)

        try:
            with self._lock, tempfile.TemporaryDirectory(prefix="vc_song_") as td:
                self._cancel_event.clear()
                work = Path(td)
                if separate_bgm:
                    src_vocals_p, backing_p = self._separate_stems(song_path, work)
                else:
                    src_vocals_p = work / "dry_src.wav"
                    normalize_audio_to_wav(song_path, src_vocals_p, sample_rate=self.sr, channels=1)
                    backing_p = None
                self._check_cancel()
                src_arr, _ = librosa.load(str(src_vocals_p), sr=self.sr)
                ref_arr, _ = librosa.load(str(v_dir / "clean_vocal.wav"), sr=self.sr)
                ref_arr = ref_arr[:self.sr * 12]

                audio_sec = max(0.5, len(src_arr) / float(self.sr))
                scale = 0.55 + 0.45 * (steps / 16.0)
                est_feat_sec = max(3.0, audio_sec * 0.9)
                est_synth_sec = max(8.0, audio_sec * (10.5 if audio_sec < 30 else 15.5) * scale)
                est_mix_sec = max(2.0, audio_sec * 0.08)
                self._set_progress(
                    True,
                    "encoding",
                    "正在提取声学特征、音高与语义对齐",
                    f"音频时长 {audio_sec:.1f}s · 正在运行 RMVPE 与 Whisper 特征编码…",
                    20,
                    int(est_feat_sec + est_synth_sec + est_mix_sec),
                )

                logger.info("VoiceClone[1/4] 分离/载入完成 (%.1fs)，开始提取声纹与 F0...", time.perf_counter() - t0)

                ref_emb, ref_t, ref_16k, f0_ori = self._extract_speaker_and_f0(ref_arr)
                saved_emb_p = v_dir / "speaker_emb.pt"
                if saved_emb_p.is_file():
                    ref_emb = torch.load(saved_emb_p, map_location="cpu").to(self.device)

                src_t = torch.from_numpy(src_arr).unsqueeze(0).float().to(self.device)
                src_16k = torchaudio.functional.resample(src_t, self.sr, 16000)
                f0_alt = torch.from_numpy(self._f0_fn(src_16k[0], thred=0.03)).to(self.device)[None]

                s_alt = self._encode_long_whisper(src_16k)
                s_ori = self._semantic_fn(ref_16k)
                mel_src = self._mel_fn(src_t)
                mel_ref = self._mel_fn(ref_t)

                shift_semi = 0
                shifted_f0 = f0_alt.clone()
                voiced_src = f0_alt[f0_alt > 1]
                voiced_ref = f0_ori[f0_ori > 1]
                if len(voiced_src) > 10 and len(voiced_ref) > 10 and auto_pitch:
                    src_med = float(torch.median(voiced_src).item())
                    ref_med = float(torch.median(voiced_ref).item())
                    shift_semi = compute_auto_pitch_shift(src_med, ref_med)
                    if shift_semi != 0:
                        shifted_f0[f0_alt > 1] = f0_alt[f0_alt > 1] * (2.0 ** (shift_semi / 12.0))

                t_len = torch.LongTensor([mel_src.size(2)]).to(self.device)
                r_len = torch.LongTensor([mel_ref.size(2)]).to(self.device)
                with torch.no_grad():
                    cond, _, _, _, _ = self._dit_model.length_regulator(s_alt, ylens=t_len, n_quantizers=3, f0=shifted_f0)
                    p_cond, _, _, _, _ = self._dit_model.length_regulator(s_ori, ylens=r_len, n_quantizers=3, f0=f0_ori)

                    max_ctx = self.sr // self.hop_length * 30
                    max_src_win = max(64, max_ctx - mel_ref.size(2))
                    ov_frames = 16
                    ov_samples = ov_frames * self.hop_length
                    total_cond_frames = int(cond.size(1))
                    chunk_ranges = []
                    tmp_pos = 0
                    while tmp_pos < total_cond_frames:
                        win_len = min(max_src_win, total_cond_frames - tmp_pos)
                        end_pos = tmp_pos + win_len
                        chunk_ranges.append((tmp_pos, end_pos, end_pos >= total_cond_frames))
                        if end_pos >= total_cond_frames:
                            break
                        tmp_pos += max(1, win_len - ov_frames)

                    total_chunks = max(1, len(chunk_ranges))
                    total_work = float(max(1, sum(e - s for s, e, _ in chunk_ranges)))
                    synth_t0 = time.perf_counter()
                    done_work = 0.0

                    def _report_synth(chunk_idx: int, phase_note: str, cur_done: float) -> None:
                        frac = min(1.0, max(0.0, cur_done / total_work))
                        pct = 28 + int(round(frac * 67))
                        if cur_done > 0.0:
                            elapsed_synth = time.perf_counter() - synth_t0
                            rate = elapsed_synth / cur_done
                            rem_sec = int(max(0.0, (total_work - cur_done) * rate) + est_mix_sec)
                        else:
                            rem_sec = int(est_synth_sec + est_mix_sec)
                        self._set_progress(
                            True,
                            "diffusing",
                            f"Seed-VC 正在渲染目标音色（第 {chunk_idx}/{total_chunks} 段）",
                            phase_note,
                            pct,
                            rem_sec,
                            chunk=chunk_idx,
                            total_chunks=total_chunks,
                        )

                    chunks = []
                    prev_tail = None
                    for c_idx, (pos, end_pos, is_last) in enumerate(chunk_ranges, start=1):
                        self._check_cancel()
                        win = cond[:, pos:end_pos]
                        c_frames = float(end_pos - pos)
                        cat = torch.cat([p_cond, win], dim=1)
                        _report_synth(c_idx, f"第 {c_idx}/{total_chunks} 段 · DiT 声纹扩散采样中 ({steps} 步)…", done_work)
                        logger.info("VoiceClone[3/4] DiT 扩散合成块 %d/%d pos=%d/%d (frames=%d)...", c_idx, total_chunks, pos, cond.size(1), cat.size(1))
                        vc_mel = self._dit_model.cfm.inference(
                            cat, torch.LongTensor([cat.size(1)]).to(self.device),
                            mel_ref, ref_emb, None, steps, inference_cfg_rate=cfg_rate,
                        )
                        self._check_cancel()
                        vc_mel = vc_mel[:, :, mel_ref.size(-1):]
                        done_work += c_frames * 0.50
                        _report_synth(c_idx, f"第 {c_idx}/{total_chunks} 段 · BigVGAN 声码器波形重建中…", done_work)
                        logger.info("VoiceClone[4/4] BigVGAN 分块声码合成 (frames=%d)...", vc_mel.size(2))

                        voc_base = done_work
                        voc_weight = c_frames * 0.50

                        def _on_voc_batch(bi: int, tb: int, _ci=c_idx, _vb=voc_base, _vw=voc_weight) -> None:
                            cur_d = _vb + _vw * (bi / float(max(1, tb)))
                            _report_synth(_ci, f"第 {_ci}/{total_chunks} 段 · BigVGAN 波形重建 ({bi}/{tb} 批)…", cur_d)

                        wave = self._vocode_mel_chunked(vc_mel, on_batch_progress=_on_voc_batch)
                        done_work = voc_base + voc_weight
                        if pos == 0:
                            if is_last:
                                chunks.append(wave)
                                break
                            chunks.append(wave[:-ov_samples])
                            prev_tail = wave[-ov_samples:]
                        elif is_last:
                            chunks.append(_crossfade_wave(prev_tail, wave, ov_samples))
                            break
                        else:
                            chunks.append(_crossfade_wave(prev_tail, wave[:-ov_samples], ov_samples))
                            prev_tail = wave[-ov_samples:]

                self._set_progress(
                    True,
                    "decoding",
                    "正在母带混音与导出高保真音频",
                    f"正在合成为 48 kHz {output_format.upper()} 音频文件…",
                    96,
                    max(2, int(round(est_mix_sec))),
                    chunk=total_chunks,
                    total_chunks=total_chunks,
                )
                cloned_arr = np.concatenate(chunks) if chunks else src_arr
                cloned_wav_p = work / "cloned_vocal.wav"
                sf.write(str(cloned_wav_p), cloned_arr, self.sr)
                dur_s = mix_cloned_vocal_with_backing(cloned_wav_p, backing_p, output_path, audio_format=output_format)
                return {
                    "voice_id": voice_id,
                    "voice_name": meta.get("name", voice_id),
                    "pitch_shift": shift_semi,
                    "duration_s": dur_s,
                    "elapsed_ms": int((time.perf_counter() - t0) * 1000),
                }
        finally:
            self._set_progress(False, "idle", "", "", 0, -1)

    @staticmethod
    def select_tts_voice(text: str, tts_voice: str = "auto", f0_median_hz: float = 0.0) -> str:
        chosen = (tts_voice or "auto").strip()
        if chosen and chosen.lower() != "auto":
            return chosen
        has_zh = bool(re.search(r"[\u4e00-\u9fff]", text or ""))
        is_female = f0_median_hz >= 175.0
        if has_zh:
            return "zh-CN-XiaoxiaoNeural" if is_female else "zh-CN-YunxiNeural"
        return "en-US-AriaNeural" if is_female else "en-US-AndrewNeural"

    def tts_clone(
        self,
        text: str,
        voice_id: str,
        output_path: Path,
        *,
        tts_voice: str = "auto",
        tts_rate: str = "+0%",
        output_format: str = "flac",
        auto_pitch: bool = True,
        diffusion_steps: int = 12,
        cfg_rate: float = 0.7,
    ) -> Dict[str, Any]:
        """将输入文字合成为自然语音，再通过目标声纹进行零样本声音克隆。"""
        clean_text = (text or "").strip()
        if not clean_text:
            raise ValueError("请输入要克隆合成的文本内容")
        import edge_tts

        v_dir = self.store.get_dir(voice_id)
        meta = json.loads((v_dir / "meta.json").read_text(encoding="utf-8"))
        f0_med = float(meta.get("f0_median_hz") or 0.0)
        chosen_voice = self.select_tts_voice(clean_text, tts_voice=tts_voice, f0_median_hz=f0_med)
        rate_str = (tts_rate or "+0%").strip()
        if not re.match(r"^[+-]\d+%$", rate_str):
            rate_str = "+0%"

        est_speech_s = max(2.0, len(clean_text) / 4.2)
        est_total = int(max(12.0, est_speech_s * (3.8 + 0.38 * int(diffusion_steps))))
        self._set_progress(
            True,
            "encoding",
            "正在合成自然语言基础语音 (TTS)",
            f"文本共 {len(clean_text)} 字 · 正在生成自然语调干声并准备声纹迁移…",
            8,
            est_total,
        )
        try:
            with tempfile.TemporaryDirectory(prefix="vc_tts_") as td:
                raw_mp3 = Path(td) / "tts_raw.mp3"
                asyncio.run(edge_tts.Communicate(clean_text, chosen_voice, rate=rate_str).save(str(raw_mp3)))
                if not raw_mp3.is_file() or raw_mp3.stat().st_size == 0:
                    raise RuntimeError("语音合成未返回有效音频")
                res = self.convert_song(
                    raw_mp3,
                    voice_id,
                    output_path,
                    output_format=output_format,
                    auto_pitch=auto_pitch,
                    diffusion_steps=diffusion_steps,
                    cfg_rate=cfg_rate,
                    separate_bgm=False,
                )
                res["tts_voice"] = chosen_voice
                return res
        except Exception:
            self._set_progress(False, "idle", "", "", 0, -1)
            raise

    def separate_vocals_16k(self, song_path: Path, out_wav: Path) -> Dict[str, Any]:
        """使用 Demucs 提取混合歌曲主唱干声并重采样为 16kHz 单声道 WAV，供 MTV 口型同步使用。"""
        src = Path(song_path)
        if not src.is_file() or src.stat().st_size == 0:
            raise ValueError("输入歌曲文件为空或不存在")
        import subprocess
        import wave

        self.ensure_demucs_loaded()
        t0 = time.perf_counter()
        self._set_progress(True, "encoding", "正在分离歌曲纯净人声", "正在运行 Demucs (htdemucs) 剥离伴奏以便对齐人物口型…", 15, 20)
        try:
            with self._lock, tempfile.TemporaryDirectory(prefix="vc_sep_work_") as td:
                self._cancel_event.clear()
                vocals_wav, _ = self._separate_stems(src, Path(td))
                self._check_cancel()
                dst = Path(out_wav)
                dst.parent.mkdir(parents=True, exist_ok=True)
                proc = subprocess.run(
                    ["ffmpeg", "-y", "-i", str(vocals_wav), "-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", str(dst)],
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.PIPE,
                )
                if proc.returncode != 0:
                    err_tail = proc.stderr.decode("utf-8", errors="ignore")[-400:]
                    raise RuntimeError(f"FFmpeg 导出 16kHz 人声失败: {err_tail}")
            with wave.open(str(dst), "rb") as wf:
                dur_s = float(wf.getnframes()) / float(wf.getframerate() or 16000)
            return {
                "duration_s": round(dur_s, 3),
                "sample_rate": 16000,
                "elapsed_ms": int((time.perf_counter() - t0) * 1000),
            }
        finally:
            self._set_progress(False, "idle", "", "", 0, -1)
