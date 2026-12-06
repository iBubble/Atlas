#!/usr/bin/env python3
"""SRVOR NPU 5 按需热切与宿主机只读硬件遥测守护进程。"""
import glob
import hmac
import json
import os
import re
import subprocess
import threading
import time
import urllib.request
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

HOST, PORT = "127.0.0.1", 29195
TOKEN_PATH = "/mnt/data/srvor/webui/data/switch_token"
ALLOWED_MODES = ("dual-resident", "h3-image-4k")
NPU_SMI_BIN = "/usr/local/sbin/npu-smi"
TELEMETRY_INTERVAL_S = 4.0

_lock = threading.Lock()
_state = {
    "switching": False,
    "target_mode": "",
    "stage": "idle",
    "last_error": "",
    "updated_at": datetime.now(timezone.utc).isoformat(),
}

_telemetry_lock = threading.Lock()
_telemetry_ready = threading.Event()
_telemetry_cache = {
    "available": False,
    "collected_at": "",
    "collected_ts": 0.0,
    "npu5_mode": "dual-resident",
    "npus": [],
    "cpu": {},
    "memory": {},
    "error": "telemetry_initializing",
}


def _load_token() -> str:
    with open(TOKEN_PATH, "r", encoding="utf-8") as fp:
        return fp.read().strip()


def _run(cmd, env=None, timeout=60):
    return subprocess.run(cmd, env=env, capture_output=True, text=True, timeout=timeout, shell=False)


def _container_running(name: str) -> bool:
    r = _run(["/usr/bin/docker", "inspect", "-f", "{{.State.Running}}", name], timeout=10)
    return r.returncode == 0 and r.stdout.strip() == "true"


def _qwen_edit_coresident_running() -> bool:
    r = _run(["/usr/bin/docker", "exec", "srvor-z-image", "pgrep", "-f", "Qwen-Image-Edit-2511"], timeout=5)
    return r.returncode == 0


def _port_healthy(port: int) -> bool:
    try:
        with urllib.request.urlopen(f"http://127.0.0.1:{port}/health", timeout=2.0) as resp:
            return resp.status == 200
    except Exception:
        return False


def _no_partials(root: str) -> bool:
    for _, _, fns in os.walk(root):
        for fn in fns:
            if fn.startswith(".boost.") or fn.endswith((".tmp", ".meta", ".incomplete")):
                return False
    return True


def _weights_ready() -> dict:
    z_dir = "/mnt/data/srvor/weights/Z-Image-Turbo"
    q_dir = "/mnt/data/srvor/weights/Qwen-Image-Edit-2511"
    h_dir = "/mnt/data/srvor/weights/MiniMax-H3-Image"
    z_ok = os.path.isfile(f"{z_dir}/model_index.json") and len(glob.glob(f"{z_dir}/transformer/*.safetensors")) >= 3 and _no_partials(z_dir)
    q_ok = False
    if os.path.isfile(f"{q_dir}/model_index.json") and glob.glob(f"{q_dir}/transformer/*.safetensors") and _no_partials(q_dir):
        mpath = "/mnt/data/srvor/logs/manifest_Qwen_Qwen-Image-Edit-2511.json"
        if os.path.isfile(mpath):
            with open(mpath, "r", encoding="utf-8") as mf_fp:
                mf = json.load(mf_fp)
            q_ok = all(os.path.isfile(os.path.join(q_dir, x["Path"])) and os.path.getsize(os.path.join(q_dir, x["Path"])) == int(x["Size"]) for x in mf)
        else:
            q_ok = True
    h_ok = os.path.isfile(f"{h_dir}/model_index.json") and os.path.isfile(f"{h_dir}/text_encoder/config.json") and os.path.isfile(f"{h_dir}/pdd_fused_heads.safetensors") and _no_partials(h_dir)
    return {"z_image": z_ok, "qwen_edit": q_ok, "h3_image": h_ok}


def _build_status() -> dict:
    svcs = {}
    for key, cname, port in [("z_image", "srvor-z-image", 29103), ("qwen_edit", "srvor-qwen-edit", 29105), ("h3_image", "srvor-h3-image", 29106)]:
        running = _container_running(cname)
        if key == "qwen_edit" and not running and _container_running("srvor-z-image"):
            running = _qwen_edit_coresident_running()
        svcs[key] = {
            "container": cname if _container_running(cname) or key != "qwen_edit" else "srvor-z-image(co-resident)",
            "running": running,
            "healthy": _port_healthy(port) if running else False,
            "port": port,
        }
    with _lock:
        snap = dict(_state)
    if snap["switching"]:
        active = "switching"
    elif svcs["h3_image"]["running"]:
        active = "h3-image-4k"
    elif svcs["z_image"]["running"] or svcs["qwen_edit"]["running"]:
        active = "dual-resident"
    else:
        active = "idle"
    return {
        "active_mode": active,
        "switching": snap["switching"],
        "target_mode": snap["target_mode"],
        "stage": snap["stage"],
        "last_error": snap["last_error"],
        "updated_at": snap["updated_at"],
        "services": svcs,
        "weights_ready": _weights_ready(),
    }


def _parse_float(token: str):
    val = token.strip()
    if not val or val.upper() in ("NA", "N/A", "-"):
        return None
    try:
        return round(float(val), 1)
    except ValueError:
        return None


def _parse_int(token: str) -> int:
    val = token.strip()
    if not val or val.upper() in ("NA", "N/A", "-"):
        return 0
    try:
        return int(float(val))
    except ValueError:
        return 0


def parse_npu_smi_info(text: str) -> list:
    """解析 npu-smi info 输出文本，返回按卡号升序排列的各 NPU 功耗、温度、AICore 与 HBM 状态。"""
    cards = {}
    last_card_id = None
    in_process_table = False
    for raw_line in (text or "").splitlines():
        line = raw_line.strip()
        if not line.startswith("|") or not line.endswith("|"):
            continue
        if "Process id" in line and "Process name" in line:
            in_process_table = True
            continue
        cols = [c.strip() for c in line.strip("|").split("|")]
        if in_process_table:
            if len(cols) >= 4:
                m_proc = re.match(r"^(\d+)\s+\d+$", cols[0])
                if m_proc and cols[1].isdigit():
                    nid = int(m_proc.group(1))
                    if nid in cards:
                        cards[nid]["process_count"] += 1
            continue
        if len(cols) != 3:
            continue
        m_card = re.match(r"^(\d+)\s+(\S.*)$", cols[0])
        if m_card:
            nid = int(m_card.group(1))
            metrics = cols[2].split()
            power_w = _parse_float(metrics[0]) if len(metrics) >= 1 else None
            temp_c = _parse_float(metrics[1]) if len(metrics) >= 2 else None
            cards[nid] = {
                "id": nid,
                "name": m_card.group(2).strip(),
                "health": cols[1],
                "power_w": power_w,
                "temp_c": temp_c,
                "bus_id": "",
                "aicore_pct": None,
                "hbm_used_mb": 0,
                "hbm_total_mb": 0,
                "process_count": 0,
            }
            last_card_id = nid
            continue
        m_chip = re.match(r"^(\d+)$", cols[0])
        if m_chip and last_card_id is not None:
            m_metrics = re.match(
                r"^(\S+)\s+(?:\S+\s*/\s*\S+)\s+(\S+)\s*/\s*(\S+)$",
                cols[2],
            )
            aicore = _parse_float(m_metrics.group(1)) if m_metrics else None
            hbm_used = _parse_int(m_metrics.group(2)) if m_metrics else 0
            hbm_total = _parse_int(m_metrics.group(3)) if m_metrics else 0
            cards[last_card_id]["bus_id"] = cols[1]
            cards[last_card_id]["aicore_pct"] = aicore
            cards[last_card_id]["hbm_used_mb"] = hbm_used
            cards[last_card_id]["hbm_total_mb"] = hbm_total
    return [cards[k] for k in sorted(cards)]


def parse_proc_stat_line(stat_text: str):
    """解析 /proc/stat 首行 cpu 计数，返回 (total_jiffies, idle_jiffies)。"""
    for line in (stat_text or "").splitlines():
        if line.startswith("cpu "):
            parts = [int(x) for x in line.split()[1:] if x.isdigit()]
            if len(parts) >= 4:
                idle = parts[3] + (parts[4] if len(parts) > 4 else 0)
                return sum(parts), idle
    return None


def parse_proc_meminfo(mem_text: str) -> dict:
    """解析 /proc/meminfo 文本，计算宿主机总内存、已用内存与可用内存（GB 与百分比）。"""
    kv = {}
    for line in (mem_text or "").splitlines():
        if ":" not in line:
            continue
        k, rest = line.split(":", 1)
        m_num = re.search(r"(\d+)", rest)
        if m_num:
            kv[k.strip()] = int(m_num.group(1))
    total_kb = kv.get("MemTotal", 0)
    avail_kb = kv.get("MemAvailable")
    if avail_kb is None:
        avail_kb = kv.get("MemFree", 0) + kv.get("Buffers", 0) + kv.get("Cached", 0)
    used_kb = max(0, total_kb - avail_kb)
    total_gb = round(total_kb / (1024 * 1024), 1)
    avail_gb = round(avail_kb / (1024 * 1024), 1)
    used_gb = round(used_kb / (1024 * 1024), 1)
    used_pct = round((used_kb / total_kb) * 100.0, 1) if total_kb > 0 else 0.0
    return {"total_gb": total_gb, "used_gb": used_gb, "avail_gb": avail_gb, "used_pct": used_pct}


def _read_host_cpu_mem(prev_sample):
    cur_sample = None
    cpu_used_pct = 0.0
    try:
        with open("/proc/stat", "r", encoding="utf-8") as fp:
            cur_sample = parse_proc_stat_line(fp.read())
        if prev_sample and cur_sample and cur_sample[0] > prev_sample[0]:
            d_total = cur_sample[0] - prev_sample[0]
            d_idle = cur_sample[1] - prev_sample[1]
            cpu_used_pct = round(max(0.0, min(100.0, (1.0 - d_idle / d_total) * 100.0)), 1)
    except Exception:
        pass
    load1, load5, load15 = 0.0, 0.0, 0.0
    try:
        with open("/proc/loadavg", "r", encoding="utf-8") as fp:
            parts = fp.read().split()
            if len(parts) >= 3:
                load1, load5, load15 = round(float(parts[0]), 2), round(float(parts[1]), 2), round(float(parts[2]), 2)
    except Exception:
        pass
    mem = {"total_gb": 0.0, "used_gb": 0.0, "avail_gb": 0.0, "used_pct": 0.0}
    try:
        with open("/proc/meminfo", "r", encoding="utf-8") as fp:
            mem = parse_proc_meminfo(fp.read())
    except Exception:
        pass
    cpu = {
        "cores": os.cpu_count() or 1,
        "used_pct": cpu_used_pct,
        "load1": load1,
        "load5": load5,
        "load15": load15,
    }
    return cpu, mem, cur_sample


def _resolve_npu5_mode() -> str:
    with _lock:
        switching = bool(_state["switching"])
    if switching:
        return "switching"
    try:
        if _container_running("srvor-h3-image"):
            return "h3-image-4k"
    except Exception:
        pass
    return "dual-resident"


def _collect_telemetry_once(prev_sample):
    npus = []
    err_msg = ""
    try:
        r = _run([NPU_SMI_BIN, "info"], timeout=8)
        if r.returncode == 0 and r.stdout:
            npus = parse_npu_smi_info(r.stdout)
            if not npus:
                err_msg = "npu-smi output parsed 0 cards"
        else:
            err_msg = (r.stderr or r.stdout or f"npu-smi exit {r.returncode}").strip()[:200]
    except Exception as exc:
        err_msg = str(exc)[:200]
    cpu, mem, next_sample = _read_host_cpu_mem(prev_sample)
    npu5_mode = _resolve_npu5_mode()
    now_ts = time.time()
    with _telemetry_lock:
        _telemetry_cache.update({
            "available": len(npus) > 0,
            "collected_at": datetime.now(timezone.utc).isoformat(),
            "collected_ts": now_ts,
            "npu5_mode": npu5_mode,
            "npus": npus,
            "cpu": cpu,
            "memory": mem,
            "error": err_msg,
        })
    _telemetry_ready.set()
    return next_sample


def _telemetry_loop():
    prev_sample = None
    try:
        with open("/proc/stat", "r", encoding="utf-8") as fp:
            prev_sample = parse_proc_stat_line(fp.read())
    except Exception:
        prev_sample = None
    time.sleep(0.25)
    while True:
        prev_sample = _collect_telemetry_once(prev_sample)
        time.sleep(TELEMETRY_INTERVAL_S)


def _get_telemetry_snapshot() -> dict:
    if not _telemetry_ready.is_set():
        _telemetry_ready.wait(timeout=1.5)
    with _telemetry_lock:
        snap = dict(_telemetry_cache)
    ts = snap.pop("collected_ts", 0.0)
    snap["age_seconds"] = round(max(0.0, time.time() - ts), 1) if ts > 0 else None
    return snap


def _set_state(**kw):
    with _lock:
        _state.update(kw)
        _state["updated_at"] = datetime.now(timezone.utc).isoformat()


def _stop_containers(names):
    for n in names:
        _run(["/usr/bin/docker", "stop", "-t", "15", n], timeout=30)
        _run(["/usr/bin/docker", "rm", "-f", n], timeout=20)


def _wait_npu5_free(timeout_s=30):
    deadline = time.time() + timeout_s
    while time.time() < deadline:
        r = _run([NPU_SMI_BIN, "info"], timeout=10)
        if r.returncode == 0 and not re.search(r"^\|\s*5\s+0\s+\|", r.stdout, re.MULTILINE):
            return True
        time.sleep(1.0)
    return False


def _wait_health(port: int, timeout_s: int) -> bool:
    deadline = time.time() + timeout_s
    while time.time() < deadline:
        if _port_healthy(port):
            return True
        time.sleep(2.0)
    return False


def _do_switch(mode: str):
    try:
        if mode == "h3-image-4k":
            _set_state(stage="stopping_dual_resident", last_error="")
            _stop_containers(["srvor-z-image", "srvor-qwen-edit"])
            _set_state(stage="waiting_npu5_release")
            if not _wait_npu5_free(30):
                raise RuntimeError("NPU 5 still busy after 30s")
            _set_state(stage="starting_h3_image")
            env = dict(os.environ, H3_IMAGE_PORT="29106")
            r = _run(["/usr/bin/bash", "/mnt/data/srvor/scripts/start_h3_image.sh", "--1p"], env=env, timeout=60)
            if r.returncode != 0:
                raise RuntimeError(f"start_h3_image failed: {r.stderr.strip()[:240]}")
            _set_state(stage="waiting_h3_image_ready")
            if not _wait_health(29106, 360):
                raise RuntimeError("srvor-h3-image (:29106) did not become healthy in 360s")
        elif mode == "dual-resident":
            _set_state(stage="stopping_h3_image", last_error="")
            _stop_containers(["srvor-h3-image"])
            _set_state(stage="waiting_npu5_release")
            if not _wait_npu5_free(30):
                raise RuntimeError("NPU 5 still busy after 30s")
            _set_state(stage="starting_z_image")
            r = _run(["/usr/bin/bash", "/mnt/data/srvor/scripts/start_z_image.sh"], timeout=60)
            if r.returncode != 0:
                raise RuntimeError(f"start_z_image failed: {r.stderr.strip()[:240]}")
            _set_state(stage="waiting_z_image_ready")
            if not _wait_health(29103, 300):
                raise RuntimeError("srvor-z-image (:29103) did not become healthy in 300s")
            wr = _weights_ready()
            if wr["qwen_edit"]:
                _set_state(stage="starting_qwen_edit")
                rq = _run(["/usr/bin/bash", "/mnt/data/srvor/scripts/start_qwen_edit.sh"], timeout=60)
                if rq.returncode != 0:
                    raise RuntimeError(f"start_qwen_edit failed: {rq.stderr.strip()[:240]}")
                _set_state(stage="waiting_qwen_edit_ready")
                if not _wait_health(29105, 360):
                    raise RuntimeError("srvor-qwen-edit (:29105) did not become healthy in 360s")
        _set_state(switching=False, target_mode="", stage="idle", last_error="")
    except Exception as exc:
        _set_state(switching=False, target_mode="", stage="failed", last_error=str(exc))


class Handler(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        return

    def _send(self, code: int, obj: dict):
        body = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _authed(self) -> bool:
        got = self.headers.get("X-Switch-Token", "")
        expected = _load_token()
        return bool(expected) and hmac.compare_digest(got, expected)

    def do_GET(self):
        if not self._authed():
            return self._send(401, {"error": "unauthorized"})
        if self.path == "/status":
            return self._send(200, _build_status())
        if self.path == "/telemetry":
            return self._send(200, _get_telemetry_snapshot())
        return self._send(404, {"error": "not_found"})

    def do_POST(self):
        if not self._authed():
            return self._send(401, {"error": "unauthorized"})
        if self.path != "/switch":
            return self._send(404, {"error": "not_found"})
        try:
            n = int(self.headers.get("Content-Length", "0"))
            if n <= 0 or n > 4096:
                raise ValueError("invalid content-length")
            payload = json.loads(self.rfile.read(n).decode("utf-8"))
        except Exception:
            return self._send(400, {"error": "invalid_json"})
        mode = payload.get("mode") if isinstance(payload, dict) else None
        if mode not in ALLOWED_MODES:
            return self._send(400, {"error": "invalid_mode", "allowed": list(ALLOWED_MODES)})
        with _lock:
            if _state["switching"]:
                return self._send(409, {"error": "switch_in_progress", "target_mode": _state["target_mode"]})
            _state["switching"] = True
            _state["target_mode"] = mode
            _state["stage"] = "queued"
            _state["last_error"] = ""
            _state["updated_at"] = datetime.now(timezone.utc).isoformat()
        threading.Thread(target=_do_switch, args=(mode,), daemon=True).start()
        return self._send(202, {"accepted": True, "target_mode": mode})


if __name__ == "__main__":
    threading.Thread(target=_telemetry_loop, daemon=True).start()
    ThreadingHTTPServer((HOST, PORT), Handler).serve_forever()
