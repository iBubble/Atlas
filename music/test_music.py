"""music 服务契约与音频编解码本地单元测试（使用 Mock 推理引擎，无需远端 NPU）。"""

from __future__ import annotations

import base64
import io
import os
import sys
import wave
from pathlib import Path
from types import SimpleNamespace

import numpy as np
import pytest
from fastapi.testclient import TestClient

MUSIC_DIR = Path(__file__).resolve().parent
if str(MUSIC_DIR) not in sys.path:
    sys.path.insert(0, str(MUSIC_DIR))

os.environ["YUE2_PRELOAD"] = "0"

import engine as engine_mod  # noqa: E402
import server as server_mod  # noqa: E402


class FakeMusicEngine:
    """模拟常驻 NPU 7 的 YuE2 + SheetSage2 推理引擎。"""

    def __init__(self) -> None:
        self.device_str = "npu:0"
        self.yue2_loaded = True
        self.vae_loaded = True
        self.sheetsage_loaded = True
        self.calls: list[tuple[str, dict]] = []

    def ensure_loaded(self) -> None:
        return None

    def plan(self, **kwargs):
        self.calls.append(("plan", kwargs))
        return engine_mod.PlanResult(
            id="plan-mock001",
            abc="X:1\nM:4/4\nQ:1/4=120\nK:C\n\"C\"C2 E2 G2 c2 |]\n",
            cot=kwargs.get("cot", "full"),
            elapsed_ms=123,
        )

    def transcribe(self, audio_path: str, *, melody_only: bool = False):
        self.calls.append(("transcribe", {"audio_path": audio_path, "melody_only": melody_only}))
        assert Path(audio_path).is_file()
        return engine_mod.TranscribeResult(
            id="tr-mock001",
            abc="X:1\nM:4/4\nQ:1/4=96\nK:Am\nA2 c2 e2 a2 |]\n",
            duration_s=2.5,
            tempo=96,
            key="Am",
            elapsed_ms=234,
        )

    def generate(self, **kwargs):
        self.calls.append(("generate", kwargs))
        sr = 48000
        t = np.linspace(0, 0.25, sr // 4, endpoint=False, dtype=np.float32)
        wave_arr = np.stack([0.2 * np.sin(2 * np.pi * 440 * t), 0.2 * np.sin(2 * np.pi * 660 * t)], axis=1)
        return engine_mod.GenerationResult(
            id="song-mock001",
            audio=wave_arr,
            sample_rate=sr,
            duration_s=0.25,
            abc=kwargs.get("abc") or "X:1\nK:C\nCDEF|\n",
            truncated=False,
            elapsed_ms=456,
        )


def _make_wav_bytes() -> bytes:
    buf = io.BytesIO()
    with wave.open(buf, "wb") as wf:
        wf.setnchannels(1)
        wf.setsampwidth(2)
        wf.setframerate(16000)
        wf.writeframes(b"\x00\x00" * 1600)
    return buf.getvalue()


@pytest.fixture()
def client():
    fake = FakeMusicEngine()
    server_mod.set_engine(fake)
    with TestClient(server_mod.app) as c:
        yield c, fake
    server_mod.set_engine(None)


def test_healthz_and_models(client):
    c, _ = client
    hz = c.get("/healthz")
    assert hz.status_code == 200
    assert hz.json() == {
        "ok": True,
        "device": "npu:0",
        "yue2_loaded": True,
        "vae_loaded": True,
        "sheetsage_loaded": True,
        "model": "YuE2-3B",
    }

    models = c.get("/v1/models")
    assert models.status_code == 200
    assert models.json() == {
        "object": "list",
        "data": [
            {"id": "YuE2-3B", "object": "model", "owned_by": "m-a-p"},
            {"id": "SheetSage2", "object": "model", "owned_by": "m-a-p"},
        ],
    }


def test_plan_routes_and_validation(client):
    c, fake = client
    resp = c.post("/v1/plan", json={"style": "Mandopop", "lyrics": "[verse]\nHello", "cot": "melody", "seed": 42})
    assert resp.status_code == 200
    data = resp.json()
    assert data["model"] == "YuE2-3B"
    assert data["cot"] == "melody"
    assert "K:C" in data["abc"]
    assert data["elapsed_ms"] == 123

    alias = c.post("/v1/music/plan", json={"style": "Rock", "lyrics": "[chorus]\nRun"})
    assert alias.status_code == 200
    assert alias.json()["id"] == "plan-mock001"

    bad = c.post("/v1/plan", json={"style": "  ", "lyrics": ""})
    assert bad.status_code == 400


def test_transcribe_routes_and_validation(client):
    c, fake = client
    wav = _make_wav_bytes()
    resp = c.post("/v1/transcribe", files={"audio": ("sample.wav", wav, "audio/wav")})
    assert resp.status_code == 200
    data = resp.json()
    assert data == {
        "id": "tr-mock001",
        "model": "SheetSage2",
        "abc": "X:1\nM:4/4\nQ:1/4=96\nK:Am\nA2 c2 e2 a2 |]\n",
        "duration_s": 2.5,
        "tempo": 96,
        "key": "Am",
        "elapsed_ms": 234,
    }

    alias = c.post("/v1/music/transcribe", files={"audio": ("sample.wav", wav, "audio/wav")}, data={"melody_only": "true"})
    assert alias.status_code == 200
    assert fake.calls[-1][1]["melody_only"] is True

    bad_ext = c.post("/v1/transcribe", files={"audio": ("bad.txt", b"hello", "text/plain")})
    assert bad_ext.status_code == 400

    empty_file = c.post("/v1/transcribe", files={"audio": ("empty.wav", b"", "audio/wav")})
    assert empty_file.status_code == 400


def test_generations_json_and_binary(client, monkeypatch):
    c, fake = client
    r_json = c.post("/v1/generations", json={
        "model": "YuE2-3B",
        "style": "Synthwave",
        "lyrics": "[chorus]\nNight drive",
        "cot": "full",
        "max_new_tokens": 512,
        "response_format": "json",
        "format": "wav",
    })
    assert r_json.status_code == 200
    body = r_json.json()
    assert body["id"] == "song-mock001"
    assert body["model"] == "YuE2-3B"
    assert body["format"] == "wav"
    assert body["sample_rate"] == 48000
    assert body["duration_s"] == 0.25
    assert body["truncated"] is False
    raw = base64.b64decode(body["audio_b64"])
    assert raw[:4] == b"RIFF"

    try:
        import soundfile as _sf  # noqa: F401
    except ImportError:
        orig_encode = engine_mod.encode_audio_bytes

        def _fake_flac_encode(audio, sr, fmt):
            if fmt == "flac":
                return b"fLaC\x00\x00\x00\x22mockflac"
            return orig_encode(audio, sr, fmt)

        monkeypatch.setattr(server_mod, "encode_audio_bytes", _fake_flac_encode)

    r_flac = c.post("/v1/music/generations", json={
        "style": "Jazz",
        "lyrics": "[verse]\nBlue moon",
        "abc": "X:1\nK:C\nCDEF|\n",
        "response_format": "flac",
    })
    assert r_flac.status_code == 200
    assert r_flac.headers["content-type"].startswith("audio/flac")
    assert r_flac.headers["x-yue2-duration"] == "0.250"
    assert r_flac.headers["x-yue2-truncated"] == "false"
    assert r_flac.headers["x-yue2-elapsed-ms"] == "456"
    assert r_flac.content[:4] == b"fLaC"

    bad = c.post("/v1/generations", json={"style": "", "lyrics": ""})
    assert bad.status_code == 400


def test_audio_speech_and_metadata_helpers(client):
    c, fake = client
    r_wav = c.post("/v1/audio/speech", json={
        "model": "YuE2-3B",
        "instructions": "Acoustic folk",
        "input": "[verse]\nMorning sun",
        "response_format": "wav",
        "cot": "melody",
    })
    assert r_wav.status_code == 200
    assert r_wav.headers["content-type"].startswith("audio/wav")
    assert r_wav.content[:4] == b"RIFF"
    assert fake.calls[-1][1]["style"] == "Acoustic folk"
    assert fake.calls[-1][1]["lyrics"] == "[verse]\nMorning sun"

    tempo, key = engine_mod.extract_abc_metadata("X:1\nM:3/4\nQ:1/4=132\nK:F#m\nA|\n")
    assert tempo == 132
    assert key == "F#m"
