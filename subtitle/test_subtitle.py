"""SRVOR CPU 硬字幕服务单元测试。"""

import json
import os
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, os.path.dirname(__file__))

from asr import Cue, WordTiming, is_hallucination  # noqa: E402
from postprocess import parse_llm_items, refine_and_translate, split_cues  # noqa: E402
from renderer import build_ass, format_ass_time  # noqa: E402


class TestSubtitlePipeline(unittest.TestCase):
    def test_format_ass_time(self):
        self.assertEqual(format_ass_time(0.0), "0:00:00.00")
        self.assertEqual(format_ass_time(5.256), "0:00:05.26")
        self.assertEqual(format_ass_time(65.5), "0:01:05.50")

    def test_hallucination_filter(self):
        self.assertTrue(is_hallucination("", 0.1, -0.2, 1.0))
        self.assertTrue(is_hallucination("正常语音", 0.85, -0.2, 2.0))
        self.assertTrue(is_hallucination("Thank you.", 0.5, -0.4, 0.8))
        self.assertFalse(is_hallucination("海浪拍打礁石", 0.1, -0.3, 2.0))

    def test_split_cues_word_level(self):
        words = [
            WordTiming(0.0, 0.4, "今"),
            WordTiming(0.4, 0.8, "天"),
            WordTiming(0.8, 1.2, "天"),
            WordTiming(1.2, 1.5, "气"),
            WordTiming(1.5, 1.8, "很"),
            WordTiming(1.8, 2.1, "好"),
            WordTiming(2.1, 2.3, "，"),
            WordTiming(2.3, 2.6, "适"),
            WordTiming(2.6, 2.9, "合"),
            WordTiming(2.9, 3.2, "出"),
            WordTiming(3.2, 3.5, "海"),
            WordTiming(3.5, 3.8, "旅"),
            WordTiming(3.8, 4.1, "行"),
            WordTiming(4.1, 4.3, "。"),
        ]
        cues = split_cues([Cue(0.0, 4.3, "今天天气很好，适合出海旅行。", words)], max_width=24)
        self.assertGreaterEqual(len(cues), 2)
        self.assertLessEqual(cues[0].end, cues[1].start)

    def test_build_ass_modes(self):
        cues = [Cue(0.2, 2.5, "你好世界", [], zh="你好世界", en="Hello world")]
        ass_zh = build_ass(cues, ["zh"], 1344, 768)
        self.assertIn("PlayResX: 1344", ass_zh)
        self.assertIn("Noto Sans CJK SC", ass_zh)
        self.assertIn("你好世界", ass_zh)

        ass_en = build_ass(cues, ["en"], 1344, 768)
        self.assertIn("Hello world", ass_en)

        ass_bi = build_ass(cues, ["zh", "en"], 1344, 768)
        self.assertIn("你好世界\\N{\\fs", ass_bi)
        self.assertIn("Hello world", ass_bi)

    def test_parse_llm_and_fallback(self):
        raw = "<think>ok</think>\n```json\n[{\"id\":1,\"zh\":\"你好\",\"en\":\"Hello\"}]\n```"
        parsed = parse_llm_items(raw, 1)
        self.assertEqual(parsed, [{"id": 1, "zh": "你好", "en": "Hello"}])
        self.assertIsNone(parse_llm_items("[{\"id\":1}]", 2))

        cues = [Cue(0.0, 1.5, "测试台词", [])]
        with patch("urllib.request.urlopen", side_effect=OSError("offline")):
            out = refine_and_translate(cues, ["zh", "en"], llm_base_url="http://127.0.0.1:1")
        self.assertEqual(out[0].zh, "测试台词")

        class FakeResp:
            def __enter__(self):
                return self

            def __exit__(self, *args):
                return False

            def read(self):
                return json.dumps(
                    {"choices": [{"message": {"content": '[{"id":1,"zh":"测试台词","en":"Test line"}]'}}]}
                ).encode("utf-8")

        cues2 = [Cue(0.0, 1.5, "测试台词", [])]
        with patch("urllib.request.urlopen", return_value=FakeResp()):
            out2 = refine_and_translate(cues2, ["zh", "en"], llm_base_url="http://127.0.0.1:29101")
        self.assertEqual(out2[0].zh, "测试台词")
        self.assertEqual(out2[0].en, "Test line")


if __name__ == "__main__":
    unittest.main()
