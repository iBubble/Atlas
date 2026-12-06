"""SRVOR 声音克隆服务单元测试（无需大模型权重或联网）。"""

import json
import os
import sys
import tempfile
import types
import unittest
from pathlib import Path
from unittest import mock

import numpy as np
import torch

sys.path.insert(0, os.path.dirname(__file__))

from fastapi.testclient import TestClient  # noqa: E402
from profiles import VoiceProfile, VoiceStore, classify_pitch_range, compute_auto_pitch_shift  # noqa: E402
from server import app, set_engine  # noqa: E402


class _FakeVoiceEngine:
    def __init__(self, tmp_dir: str) -> None:
        self.store = VoiceStore(tmp_dir)
        self.loaded = True
        self.cancelled = False

    def request_cancel(self) -> None:
        self.cancelled = True

    def get_progress(self) -> dict:
        return {
            "active": True,
            "stage": "diffusing",
            "stage_label": "Seed-VC 语音克隆推理中",
            "detail": "第 1/2 块",
            "progress": 55,
            "eta_seconds": 18,
            "chunk": 1,
            "total_chunks": 2,
        }

    def learn_voice(self, audio_path: Path, name: str, source_filename: str = "") -> dict:
        vid = self.store.new_voice_id()
        dummy_wav = audio_path.parent / "dummy_clean.wav"
        dummy_wav.write_bytes(b"RIFF-CLEAN-VOCAL")
        prof = VoiceProfile(
            id=vid, name=name or "我的声音", created_at="2026-12-03T18:50:00+0800",
            duration_s=12.4, f0_median_hz=210.5, f0_min_hz=150.0, f0_max_hz=310.0,
            pitch_label=classify_pitch_range(210.5), embedding_dim=192,
            separated_backing=True, source_filename=source_filename or "ref.wav",
        )
        out = self.store.save_profile(prof, dummy_wav)
        out["elapsed_ms"] = 85
        return out

    def convert_song(self, song_path: Path, voice_id: str, output_path: Path, **kwargs) -> dict:
        d = self.store.get_dir(voice_id)
        meta = json.loads((d / "meta.json").read_text(encoding="utf-8"))
        output_path.write_bytes(b"fLaC-CLONED-SONG" if kwargs.get("separate_bgm", True) else b"fLaC-CLONED-DRY")
        return {
            "voice_id": voice_id,
            "voice_name": meta["name"],
            "pitch_shift": 5,
            "duration_s": 62.5,
            "elapsed_ms": 1200,
        }

    def tts_clone(self, text: str, voice_id: str, output_path: Path, **kwargs) -> dict:
        d = self.store.get_dir(voice_id)
        meta = json.loads((d / "meta.json").read_text(encoding="utf-8"))
        output_path.write_bytes(b"fLaC-TTS-CLONED")
        return {
            "voice_id": voice_id,
            "voice_name": meta["name"],
            "pitch_shift": 0,
            "duration_s": 3.8,
            "elapsed_ms": 950,
            "tts_voice": "zh-CN-YunxiNeural",
        }


class TestVoiceClone(unittest.TestCase):
    def test_pitch_helpers(self):
        self.assertIn("浑厚低音", classify_pitch_range(115))
        self.assertIn("清亮中音", classify_pitch_range(215))
        self.assertEqual(compute_auto_pitch_shift(220.0, 210.0), 0)
        self.assertEqual(compute_auto_pitch_shift(110.0, 220.0), 12)
        self.assertEqual(compute_auto_pitch_shift(220.0, 110.0), -12)

    def test_voice_api_learn_list_convert_delete(self):
        with tempfile.TemporaryDirectory() as td:
            set_engine(_FakeVoiceEngine(td))
            client = TestClient(app)

            r = client.post("/v1/voices/learn", data={"name": "测试男声"}, files={"audio": ("demo.wav", b"RIFF-RAW", "audio/wav")})
            self.assertEqual(r.status_code, 200, r.text)
            vid = r.json()["voice"]["id"]
            self.assertEqual(r.json()["voice"]["name"], "测试男声")
            self.assertEqual(r.json()["voice"]["embedding_dim"], 192)

            r_list = client.get("/v1/voices")
            self.assertEqual(len(r_list.json()["voices"]), 1)

            r_prog = client.get("/v1/progress")
            self.assertEqual(r_prog.status_code, 200)
            self.assertTrue(r_prog.json()["active"])
            self.assertEqual(r_prog.json()["eta_seconds"], 18)

            r_cancel = client.post("/v1/cancel")
            self.assertEqual(r_cancel.status_code, 200)
            self.assertTrue(r_cancel.json()["ok"])

            r_smp = client.get(f"/v1/voices/{vid}/sample")
            self.assertEqual(r_smp.status_code, 200)
            self.assertEqual(r_smp.content, b"RIFF-CLEAN-VOCAL")

            r_conv = client.post(
                "/v1/voices/convert",
                data={"voice_id": vid, "output_format": "flac", "auto_pitch": "true", "diffusion_steps": "16"},
                files={"song": ("yue2.flac", b"fLaC-SRC", "audio/flac")},
            )
            self.assertEqual(r_conv.status_code, 200, r_conv.text)
            self.assertEqual(r_conv.content, b"fLaC-CLONED-SONG")
            self.assertEqual(r_conv.headers.get("X-VoiceClone-Pitch-Shift"), "5")

            r_dry = client.post(
                "/v1/voices/convert",
                data={"voice_id": vid, "output_format": "flac", "separate_bgm": "false"},
                files={"song": ("dry.wav", b"RIFF-SRC", "audio/wav")},
            )
            self.assertEqual(r_dry.status_code, 200)
            self.assertEqual(r_dry.content, b"fLaC-CLONED-DRY")

            r_tts = client.post(
                "/v1/voices/tts-clone",
                data={"text": "你好皮休科技", "voice_id": vid, "output_format": "flac", "diffusion_steps": "12"},
            )
            self.assertEqual(r_tts.status_code, 200, r_tts.text)
            self.assertEqual(r_tts.content, b"fLaC-TTS-CLONED")
            self.assertEqual(r_tts.headers.get("X-VoiceClone-TTS-Voice"), "zh-CN-YunxiNeural")

            r_del = client.delete(f"/v1/voices/{vid}")
            self.assertEqual(r_del.status_code, 200)
            self.assertEqual(client.get("/v1/voices").json()["voices"], [])
            set_engine(None)

    def test_convert_song_keeps_tempdir_and_lock_until_write(self):
        import engine as vc_engine

        with tempfile.TemporaryDirectory() as td:
            eng = vc_engine.VoiceCloneEngine(voices_dir=td, seed_vc_dir=td, ckpt_dir=td)
            eng.loaded = True
            eng.device = torch.device("cpu")
            eng.sr = 44100
            eng.hop_length = 512

            dummy_wav = Path(td) / "clean.wav"
            dummy_wav.write_bytes(b"RIFF")
            prof = VoiceProfile(
                id="vp_scope", name="作用域检验", created_at="2026-12-04T22:55:00+0800",
                duration_s=2.0, f0_median_hz=150.0, f0_min_hz=110.0, f0_max_hz=210.0,
                pitch_label=classify_pitch_range(150.0), embedding_dim=192,
                separated_backing=False, source_filename="ref.wav",
            )
            eng.store.save_profile(prof, dummy_wav)

            eng._extract_speaker_and_f0 = lambda arr: (
                torch.zeros((1, 192)),
                torch.zeros((1, 44100)),
                torch.zeros((1, 16000)),
                torch.full((1, 100), 150.0),
            )
            eng._f0_fn = lambda w, thred=0.03: np.full(100, 150.0, dtype=np.float32)
            eng._encode_long_whisper = lambda w: torch.zeros((1, 50, 768))
            eng._semantic_fn = lambda w: torch.zeros((1, 50, 768))
            eng._mel_fn = lambda w: torch.zeros((1, 128, 86))
            eng._vocoder_fn = lambda m: torch.zeros((1, 1, int(m.size(2)) * 512))

            class _FakeCFM:
                def inference(self, cat, tot_len, mel_ref, ref_emb, arg5, steps, inference_cfg_rate=0.7):
                    return torch.zeros((1, 128, int(cat.size(1))))

            eng._dit_model = types.SimpleNamespace(
                length_regulator=lambda s, ylens=None, n_quantizers=3, f0=None: (
                    torch.zeros((1, int(ylens.item()), 128)), None, None, None, None
                ),
                cfm=_FakeCFM(),
            )

            seen = {"dirs": [], "locked_on_write": False}

            fake_sf = types.ModuleType("soundfile")
            def _fake_write(path, arr, sr):
                p = Path(path)
                seen["dirs"].append(p.parent)
                seen["locked_on_write"] = eng._lock.locked()
                self.assertTrue(p.parent.is_dir(), f"tempdir {p.parent} vanished before sf.write!")
                p.write_bytes(b"RIFF-CLONED")
            fake_sf.write = _fake_write

            fake_librosa = types.ModuleType("librosa")
            fake_librosa.load = lambda path, sr=44100: (np.zeros(sr, dtype=np.float32), sr)

            fake_ta = types.ModuleType("torchaudio")
            fake_ta.functional = types.SimpleNamespace(resample=lambda t, o, n: torch.zeros((1, 16000)))

            src_song = Path(td) / "src.mp3"
            src_song.write_bytes(b"ID3")
            out_file = Path(td) / "out.mp3"

            with (
                mock.patch.dict(sys.modules, {"soundfile": fake_sf, "librosa": fake_librosa, "torchaudio": fake_ta}),
                mock.patch.object(vc_engine, "normalize_audio_to_wav", side_effect=lambda src, dst, **kw: Path(dst).write_bytes(b"WAV")),
                mock.patch.object(vc_engine, "mix_cloned_vocal_with_backing", return_value=1.0) as m_mix,
            ):
                res = eng.convert_song(src_song, "vp_scope", out_file, output_format="mp3", diffusion_steps=8, separate_bgm=False)

            self.assertEqual(res["voice_id"], "vp_scope")
            self.assertTrue(seen["locked_on_write"])
            self.assertEqual(len(seen["dirs"]), 1)
            self.assertFalse(seen["dirs"][0].exists(), "tempdir should be cleaned after convert_song returns")
            self.assertFalse(eng._lock.locked(), "lock should be released after convert_song returns")
            m_mix.assert_called_once()

    def test_upload_format_error_messages(self):
        with tempfile.TemporaryDirectory() as td:
            set_engine(_FakeVoiceEngine(td))
            try:
                client = TestClient(app)

                r_learn = client.post(
                    "/v1/voices/learn",
                    data={"name": "测试"},
                    files={"audio": ("demo.mp4", b"ftyp", "video/mp4")},
                )
                self.assertEqual(r_learn.status_code, 400, r_learn.text)
                detail_learn = r_learn.json()["detail"]
                self.assertIn("不支持的音频格式: .mp4", detail_learn)
                self.assertIn("mp3/wav/flac/m4a/ogg/aac/webm", detail_learn)
                self.assertNotIn("mp4", detail_learn.split("请上传 ", 1)[1])

                r_conv = client.post(
                    "/v1/voices/convert",
                    data={"voice_id": "vp_any"},
                    files={"song": ("demo.mp4", b"ftyp", "video/mp4")},
                )
                self.assertEqual(r_conv.status_code, 400, r_conv.text)
                self.assertIn("不支持的音频格式: .mp4", r_conv.json()["detail"])

                r_sep = client.post(
                    "/v1/voices/separate-vocals",
                    files={"song": ("note.txt", b"hello", "text/plain")},
                )
                self.assertEqual(r_sep.status_code, 400, r_sep.text)
                detail_sep = r_sep.json()["detail"]
                self.assertIn("不支持的音视频格式: .txt", detail_sep)
                self.assertIn("mp4", detail_sep)
            finally:
                set_engine(None)


if __name__ == "__main__":
    unittest.main()
