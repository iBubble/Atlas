import json
import os
import sys
import tempfile
import threading
import unittest
import urllib.error
import urllib.request
from http.server import ThreadingHTTPServer

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import npu5_switchd as sw


SAMPLE_NPU_SMI = """+------------------------------------------------------------------------------------------------+
| npu-smi 25.2.0                   Version: 25.2.0                                               |
+---------------------------+---------------+----------------------------------------------------+
| NPU   Name                | Health        | Power(W)    Temp(C)           Hugepages-Usage(page)|
| Chip                      | Bus-Id        | AICore(%)   Memory-Usage(MB)  HBM-Usage(MB)        |
+===========================+===============+====================================================+
| 0     910B4-1             | OK            | 96.8        33                0    / 0             |
| 0                         | 0000:C1:00.0  | 0           0    / 0          61272/ 65536         |
+===========================+===============+====================================================+
| 3     910B4-1             | OK            | NA          -                 0    / 0             |
| 0                         | 0000:82:00.0  | NA          0    / 0          19237/ 65536         |
+===========================+===============+====================================================+
| 4     910B4-1             | OK            | 95.6        39                0    / 0             |
| 0                         | 0000:01:00.0  | 0           0    / 0          58057/ 65536         |
+===========================+===============+====================================================+
| 5     910B4-1             | OK            | 92.2        38                0    / 0             |
| 0                         | 0000:02:00.0  | 0           0    / 0          61069/ 65536         |
+===========================+===============+====================================================+
| 6     910B4-1             | OK            | 353.1       68                0    / 0             |
| 0                         | 0000:41:00.0  | 99          0    / 0          24270/ 65536         |
+===========================+===============+====================================================+
| 7     910B4-1             | OK            | 349.8       69                0    / 0             |
| 0                         | 0000:42:00.0  | 100         0    / 0          36022/ 65536         |
+===========================+===============+====================================================+
+---------------------------+---------------+----------------------------------------------------+
| NPU     Chip              | Process id    | Process name             | Process memory(MB)      |
+===========================+===============+====================================================+
| 4       0                 | 3179871       | VLLMEngineCor            | 54704                   |
| 5       0                 | 1706369       | vllm                     | 30575                   |
| 5       0                 | 1659378       | vllm                     | 27193                   |
| 7       0                 | 3185776       | vLLM-OmniDiff            | 22377                   |
| 7       0                 | 3253087       | python3                  | 10344                   |
+===========================+===============+====================================================+
"""


class Npu5SwitchdTelemetryTest(unittest.TestCase):
    def test_parse_npu_smi_info_and_na_fallback(self):
        cards = sw.parse_npu_smi_info(SAMPLE_NPU_SMI)
        self.assertEqual([c["id"] for c in cards], [0, 3, 4, 5, 6, 7])
        c3 = cards[1]
        self.assertIsNone(c3["power_w"])
        self.assertIsNone(c3["temp_c"])
        self.assertIsNone(c3["aicore_pct"])
        self.assertEqual(c3["hbm_used_mb"], 19237)
        c6 = cards[4]
        self.assertEqual(c6["power_w"], 353.1)
        self.assertEqual(c6["temp_c"], 68.0)
        self.assertEqual(c6["aicore_pct"], 99.0)
        self.assertEqual(c6["bus_id"], "0000:41:00.0")
        c7 = cards[5]
        self.assertEqual(c7["process_count"], 2)
        self.assertEqual(cards[3]["process_count"], 2)
        self.assertEqual(sw.parse_npu_smi_info(""), [])

    def test_parse_proc_stat_and_meminfo(self):
        stat_sample = "cpu  100 0 50 850 0 0 0 0 0 0\ncpu0 10 0 5 85 0 0 0 0 0 0\n"
        self.assertEqual(sw.parse_proc_stat_line(stat_sample), (1000, 850))
        mem_sample = "MemTotal:       104857600 kB\nMemAvailable:    26214400 kB\n"
        mem = sw.parse_proc_meminfo(mem_sample)
        self.assertEqual(mem["total_gb"], 100.0)
        self.assertEqual(mem["avail_gb"], 25.0)
        self.assertEqual(mem["used_gb"], 75.0)
        self.assertEqual(mem["used_pct"], 75.0)

    def test_telemetry_http_auth_and_payload(self):
        with tempfile.NamedTemporaryFile("w", delete=False) as tf:
            tf.write("secret-test-token\n")
            tok_path = tf.name
        orig_tok, orig_cache = sw.TOKEN_PATH, dict(sw._telemetry_cache)
        sw.TOKEN_PATH = tok_path
        with sw._telemetry_lock:
            sw._telemetry_cache.update({
                "available": True,
                "collected_at": "2026-12-06T07:00:00+00:00",
                "collected_ts": 1.0,
                "npu5_mode": "h3-image-4k",
                "npus": sw.parse_npu_smi_info(SAMPLE_NPU_SMI),
                "cpu": {"cores": 192, "used_pct": 14.5, "load1": 8.2},
                "memory": {"total_gb": 1006.3, "used_gb": 850.0, "avail_gb": 156.3, "used_pct": 84.5},
                "error": "",
            })
        sw._telemetry_ready.set()
        srv = ThreadingHTTPServer(("127.0.0.1", 0), sw.Handler)
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            port = srv.server_address[1]
            with self.assertRaises(urllib.error.HTTPError) as ctx:
                urllib.request.urlopen(f"http://127.0.0.1:{port}/telemetry", timeout=2)
            self.assertEqual(ctx.exception.code, 401)
            req = urllib.request.Request(
                f"http://127.0.0.1:{port}/telemetry",
                headers={"X-Switch-Token": "secret-test-token"},
            )
            with urllib.request.urlopen(req, timeout=2) as resp:
                self.assertEqual(resp.status, 200)
                body = json.loads(resp.read().decode("utf-8"))
            self.assertTrue(body["available"])
            self.assertEqual(body["npu5_mode"], "h3-image-4k")
            self.assertEqual(len(body["npus"]), 6)
            self.assertEqual(body["cpu"]["cores"], 192)
            self.assertEqual(body["memory"]["used_pct"], 84.5)
        finally:
            srv.shutdown()
            srv.server_close()
            sw.TOKEN_PATH = orig_tok
            with sw._telemetry_lock:
                sw._telemetry_cache.clear()
                sw._telemetry_cache.update(orig_cache)
            os.unlink(tok_path)


if __name__ == "__main__":
    unittest.main()
