"""music 服务契约与音频编解码本地单元测试（使用 Mock 推理引擎，无需远端 NPU）。"""

from __future__ import annotations

import base64
import io
import os
import sys
import threading
import time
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
import task_manager as tm_mod  # noqa: E402


class FakeMusicEngine:
    """模拟常驻 NPU 7 的 YuE2 + SheetSage2 推理引擎。"""

    def __init__(self) -> None:
        self.device_str = "npu:0"
        self.yue2_loaded = True
        self.vae_loaded = True
        self.sheetsage_loaded = True
        self.calls: list[tuple[str, dict]] = []
        self.npu7_active = False
        self.video_busy = False

    def ensure_loaded(self) -> None:
        return None

    def _probe_video_busy(self):
        return self.video_busy, {"running": 1 if self.video_busy else 0, "waiting": 0}

    def get_status(self):
        return {
            "ready": True,
            "device": self.device_str,
            "busy": self.npu7_active,
            "npu7_active": self.npu7_active,
            "waiting_for_video": False,
            "video_busy": self.video_busy,
            "video_running": 1 if self.video_busy else 0,
            "video_waiting": 0,
            "lock_waiters": 0,
            "active_job": None,
        }

    def plan(self, **kwargs):
        kwargs.pop("cancelled", None)
        kwargs.pop("on_progress", None)
        kwargs.pop("req_id", None)
        self.calls.append(("plan", kwargs))
        return engine_mod.PlanResult(
            id="plan-mock001",
            abc="X:1\nM:4/4\nQ:1/4=120\nK:C\n\"C\"C2 E2 G2 c2 |]\n",
            cot=kwargs.get("cot", "full"),
            elapsed_ms=123,
        )

    def transcribe(self, audio_path: str, *, melody_only: bool = False, **kwargs):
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
        cancelled = kwargs.pop("cancelled", None)
        on_progress = kwargs.pop("on_progress", None)
        kwargs.pop("req_id", None)
        self.calls.append(("generate", kwargs))
        if cancelled is not None and cancelled():
            raise engine_mod.GenerationCancelledError("cancelled")
        if on_progress is not None:
            on_progress({"stage": "semantic", "abc_tokens": 0, "semantic_tokens": 25})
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


def test_status_queue_and_async_task_lifecycle(tmp_path, monkeypatch):
    monkeypatch.setenv("YUE2_ASYNC_TASK_DIR", str(tmp_path / "tasks"))
    fake = FakeMusicEngine()
    server_mod.set_engine(fake)
    try:
        with TestClient(server_mod.app) as c:
            st = c.get("/v1/status")
            assert st.status_code == 200
            assert st.json()["ok"] is True
            assert st.json()["npu7_active"] is False

            q = c.get("/v1/music/queue")
            assert q.status_code == 200
            assert q.json()["queued_count"] == 0

            bad = c.post("/v1/tasks", json={"style": "", "lyrics": ""})
            assert bad.status_code == 400

            sub = c.post("/v1/music/tasks", json={
                "style": "cinematic synthwave",
                "lyrics": "[chorus]\nStarlight",
                "cot": "off",
                "max_new_tokens": 200,
                "response_format": "wav",
            })
            assert sub.status_code == 200
            tid = sub.json()["id"]
            assert tid.startswith("music_task_")

            final = None
            for _ in range(50):
                polled = c.get(f"/v1/music/tasks/{tid}")
                assert polled.status_code == 200
                final = polled.json()
                if final["status"] == "completed":
                    break
                time.sleep(0.02)
            assert final is not None and final["status"] == "completed"
            assert final["duration_s"] == 0.25

            lst = c.get("/v1/tasks")
            assert lst.status_code == 200
            assert any(item["id"] == tid for item in lst.json()["data"])

            raw_wav = c.get(f"/v1/tasks/{tid}/content")
            assert raw_wav.status_code == 200
            assert raw_wav.content[:4] == b"RIFF"

            as_json = c.get(f"/v1/music/tasks/{tid}/content?format=json")
            assert as_json.status_code == 200
            assert base64.b64decode(as_json.json()["audio_b64"])[:4] == b"RIFF"

            deleted = c.delete(f"/v1/tasks/{tid}")
            assert deleted.status_code == 200
            assert c.get(f"/v1/tasks/{tid}").status_code == 404
    finally:
        server_mod.set_engine(None)


def test_async_task_cancel_queued_and_running(tmp_path, monkeypatch):
    monkeypatch.setenv("YUE2_ASYNC_TASK_DIR", str(tmp_path / "tasks_cancel"))
    started = threading.Event()
    release = threading.Event()

    class SlowCancelEngine(FakeMusicEngine):
        def generate(self, **kwargs):
            cancelled = kwargs.get("cancelled")
            started.set()
            while not release.is_set():
                if cancelled is not None and cancelled():
                    raise engine_mod.GenerationCancelledError("aborted during test")
                time.sleep(0.01)
            return super().generate(**kwargs)

    server_mod.set_engine(SlowCancelEngine())
    try:
        with TestClient(server_mod.app) as c:
            t1 = c.post("/v1/tasks", json={"style": "pop", "lyrics": "one", "response_format": "wav"}).json()
            assert started.wait(timeout=2.0)
            t2 = c.post("/v1/tasks", json={"style": "pop", "lyrics": "two", "response_format": "wav"}).json()
            assert t2["status"] == "queued"
            assert t2["queue_position"] == 1

            c2 = c.delete(f"/v1/tasks/{t2['id']}")
            assert c2.status_code == 200
            assert c2.json()["task"]["status"] == "canceled"

            c1 = c.post(f"/v1/tasks/{t1['id']}/cancel")
            assert c1.status_code == 200
            for _ in range(50):
                cur = c.get(f"/v1/tasks/{t1['id']}").json()
                if cur["status"] == "canceled":
                    break
                time.sleep(0.02)
            assert cur["status"] == "canceled"
            assert c.get(f"/v1/tasks/{t1['id']}/content").status_code == 409
    finally:
        release.set()
        server_mod.set_engine(None)



def test_engine_cancellable_lock_and_video_busy_avoidance(monkeypatch):
    import types
    fake_protocol = types.ModuleType("yue2.protocol")

    class _FakeSongRequest:
        def __init__(self, **kwargs):
            self.kwargs = kwargs

    fake_protocol.SongRequest = _FakeSongRequest
    fake_protocol.CONTEXT = 24576
    fake_yue2 = types.ModuleType("yue2")
    fake_yue2.protocol = fake_protocol
    monkeypatch.setitem(sys.modules, "yue2", fake_yue2)
    monkeypatch.setitem(sys.modules, "yue2.protocol", fake_protocol)

    busy_flag = {"busy": True}

    def fake_probe():
        if busy_flag["busy"]:
            return True, {"running": 1, "waiting": 0}
        return False, {"running": 0, "waiting": 0}

    eng = engine_mod.MusicEngine(
        device="cpu",
        video_url="http://127.0.0.1:29102",
        video_busy_probe=fake_probe,
        video_poll_interval=0.05,
    )
    eng.yue2_loaded = True
    eng.vae_loaded = True
    eng.sheetsage_loaded = True

    class DummyPlan:
        abc = "X:1\nK:C\nC|"
        abc_ids = [1, 2]
        prefix = [1, 2, 3]
        truncated = False

    class DummySem:
        tokens = [10, 20]
        truncated = False

    class DummyPipe:
        def plan(self, request, cancelled=None, on_token=None, **kwargs):
            assert eng.get_status()["npu7_active"] is True
            if cancelled and cancelled():
                raise InterruptedError("plan cancelled")
            return DummyPlan()

        def generate_semantic(self, plan_obj, sampling=None, cancelled=None, on_token=None):
            if cancelled and cancelled():
                raise InterruptedError("sem cancelled")
            return DummySem()

        def synthesize(self, semantic, cancelled=None):
            if cancelled and cancelled():
                raise InterruptedError("nar cancelled")
            return np.zeros((4, 64), dtype=np.float32)

    eng._pipe = DummyPipe()
    monkeypatch.setattr(eng, "_decode_resident", lambda latents: np.zeros((4800, 2), dtype=np.float32))

    seen_stages: list[tuple[str, bool]] = []
    res_box: dict = {}

    def run_gen():
        res_box["res"] = eng.generate(
            style="pop", lyrics="hi",
            on_progress=lambda p: seen_stages.append((p.get("stage", ""), bool(p.get("waiting_for_video")))),
        )

    th = threading.Thread(target=run_gen)
    th.start()
    deadline = time.time() + 2.0
    while time.time() < deadline:
        st = eng.get_status()
        if st["waiting_for_video"]:
            assert st["npu7_active"] is False
            break
        time.sleep(0.01)
    assert eng.get_status()["waiting_for_video"] is True

    busy_flag["busy"] = False
    th.join(timeout=3.0)
    assert "res" in res_box and res_box["res"].duration_s == 0.1
    assert any(st == ("waiting_npu", True) for st in seen_stages)
    assert eng.get_status()["npu7_active"] is False
    assert eng.get_status()["busy"] is False

    # 取消等待视频的场景 & 排队等锁期间取消的场景
    busy_flag["busy"] = True
    cancel_ev = threading.Event()

    def abort_soon():
        time.sleep(0.08)
        cancel_ev.set()

    threading.Thread(target=abort_soon).start()
    with pytest.raises(engine_mod.GenerationCancelledError):
        eng.generate(style="pop", lyrics="wait cancel", cancelled=cancel_ev.is_set)
    assert eng.get_status()["waiting_for_video"] is False
    assert eng.get_status()["npu7_active"] is False

    # 持锁阻塞时第二个请求在排队期间取消立即退出
    eng._lock.acquire()
    try:
        ev2 = threading.Event()
        threading.Timer(0.06, ev2.set).start()
        with pytest.raises(engine_mod.GenerationCancelledError):
            eng.generate(style="pop", lyrics="lock cancel", cancelled=ev2.is_set)
    finally:
        eng._lock.release()



def test_sync_request_disconnect_triggers_cancel(monkeypatch):
    import asyncio
    from fastapi import Request

    fake = FakeMusicEngine()
    started = threading.Event()
    aborted = threading.Event()

    def slow_gen(**kwargs):
        cancelled = kwargs.get("cancelled")
        started.set()
        for _ in range(200):
            if cancelled is not None and cancelled():
                aborted.set()
                raise engine_mod.GenerationCancelledError("disconnect abort")
            time.sleep(0.01)
        return fake.generate(**kwargs)

    class DisconnectingReq:
        def __init__(self) -> None:
            self.calls = 0

        async def is_disconnected(self) -> bool:
            self.calls += 1
            return self.calls >= 1

    async def run_check():
        req = DisconnectingReq()
        with pytest.raises(engine_mod.GenerationCancelledError):
            await server_mod._run_request_cancellable(req, slow_gen)

    asyncio.run(run_check())
    assert started.is_set() and aborted.is_set()
