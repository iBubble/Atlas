"""SRVOR CPU 硬字幕服务单元测试。"""

import json
import os
import sys
import tempfile
import unittest
from types import SimpleNamespace
from unittest.mock import patch

import numpy as np

sys.path.insert(0, os.path.dirname(__file__))

from asr import Cue, WordTiming, is_hallucination  # noqa: E402
from lipsync import (  # noqa: E402
    _extract_aligned_square_face,
    _is_frontal_face,
    _make_mouth_mask_from_kps,
    _singing_fade_weights,
    build_mel_chunks_and_vad,
    compute_wav2lip_mel,
)
from media_analyzer import (  # noqa: E402
    _read_jpeg_size,
    _select_frame_timestamps,
    analyze_media,
    format_mmss,
    merge_transcript_cues,
    parse_time_range,
    probe_media,
)
from mtv_composer import _build_timeline_clips, _build_video_filter_graph, align_lyrics_with_asr, build_lyric_cues, compose_mtv, extract_lyrics_from_audio, extract_singable_lines  # noqa: E402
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


class TestMediaAnalyzer(unittest.TestCase):
    def test_time_range_and_format(self):
        self.assertEqual(format_mmss(65), "01:05")
        self.assertEqual(format_mmss(3661), "1:01:01")
        self.assertEqual(parse_time_range("", 120.0), (None, None))
        self.assertEqual(parse_time_range("00:10-01:30", 120.0), (10.0, 90.0))
        self.assertEqual(parse_time_range("15-300", 120.0), (15.0, 120.0))
        with self.assertRaises(ValueError):
            parse_time_range("01:00-00:30", 120.0)

    def test_merge_transcript_cues_with_offset(self):
        cues = [
            Cue(0.5, 2.0, "大家好", []),
            Cue(2.4, 4.1, "欢迎收看", []),
            Cue(8.0, 10.5, "Next topic", []),
        ]
        res = merge_transcript_cues(cues, offset_sec=10.0)
        self.assertEqual(len(res["segments"]), 2)
        self.assertEqual(res["segments"][0]["start_label"], "00:10")
        self.assertEqual(res["segments"][0]["text"], "大家好欢迎收看")
        self.assertIn("[00:18 - 00:20] Next topic", res["text"])
        self.assertFalse(res["truncated"])

    def test_probe_ignores_mp3_cover_stream(self):
        fake_json = json.dumps({
            "format": {"format_name": "mp3", "duration": "123.4", "bit_rate": "192000"},
            "streams": [
                {"codec_type": "audio", "codec_name": "mp3", "sample_rate": "44100", "channels": 2},
                {"codec_type": "video", "codec_name": "mjpeg", "width": 500, "height": 500, "nb_frames": "1", "disposition": {"attached_pic": 1}},
            ],
        })

        class FakeProc:
            returncode = 0
            stdout = fake_json
            stderr = ""

        with patch("media_analyzer.subprocess.run", return_value=FakeProc()):
            info = probe_media("/tmp/demo.mp3")
        self.assertTrue(info["has_audio"])
        self.assertFalse(info["has_video"])
        self.assertEqual(info["duration"], 123.4)

    def test_select_timestamps_and_jpeg_size(self):
        ts = _select_frame_timestamps("/tmp/a.mp4", 0.0, 40.0, 4, "uniform", "ffmpeg")
        self.assertEqual(ts, [5.0, 15.0, 25.0, 35.0])
        sof_payload = bytes([0xFF, 0xD8, 0xFF, 0xC0, 0x00, 0x0B, 0x08, 0x02, 0xD0, 0x05, 0x00])
        self.assertEqual(_read_jpeg_size(sof_payload, 100, 100), (1280, 720))

    def test_analyze_media_pipeline_mock(self):
        with patch("media_analyzer.probe_media", return_value={"has_video": True, "has_audio": True, "duration": 20.0, "width": 1920, "height": 1080, "fps": 30.0, "format_name": "mp4", "bit_rate": 1000, "video_codec": "h264", "audio_codec": "aac", "sample_rate": 48000, "channels": 2}), \
             patch("media_analyzer.extract_audio_segment_wav", return_value=True), \
             patch("media_analyzer.extract_keyframes", return_value=[{"index": 1, "timestamp": 5.0, "time_label": "00:05", "width": 1024, "height": 576, "bytes": 1200, "url": "data:image/jpeg;base64,abc"}]):
            class FakeEngine:
                def transcribe(self, _wav, _langs):
                    return [Cue(1.0, 3.0, "测试视频解说", [])]

            res = analyze_media("/tmp/test.mp4", "/tmp", FakeEngine(), max_frames=4, time_range="00:00-00:20", lang="zh")
        self.assertEqual(res["media_type"], "video")
        self.assertTrue(res["has_speech"])
        self.assertIn("测试视频解说", res["transcript_text"])
        self.assertEqual(len(res["keyframes"]), 1)


class TestMTVComposer(unittest.TestCase):
    def test_extract_singable_lines_and_cues(self):
        lyrics = "[intro]\n(Soft piano)\n\n[verse]\n窗外的雨 停了又下\n\n[chorus]\n告别这座城市\n"
        lines = extract_singable_lines(lyrics)
        self.assertEqual(lines, ["窗外的雨 停了又下", "告别这座城市"])

        cues = build_lyric_cues(lyrics, 30.0)
        self.assertEqual(len(cues), 2)
        self.assertGreater(cues[0].start, 0.5)
        self.assertLessEqual(cues[0].end, cues[1].start)
        self.assertLess(cues[1].end, 30.0)

    def test_build_timeline_clips_modes(self):
        seq_full = _build_timeline_clips([("a.mp4", 10.0), ("b.mp4", 10.0)], 25.0, "full_song")
        self.assertEqual(seq_full, [(0, 10.0), (1, 10.0), (0, 5.0)])
        seq_match = _build_timeline_clips([("a.mp4", 10.0), ("b.mp4", 8.0)], 25.0, "match_video")
        self.assertEqual(seq_match, [(0, 10.0), (1, 8.0)])

    def test_extract_lyrics_from_audio_buckets(self):
        class FakeASR:
            def transcribe(self, _wav, _langs):
                return [
                    Cue(12.0, 16.0, "窗外的霓虹灯亮了", []),
                    Cue(32.0, 38.0, "转身离开这座城市", []),
                ]

        with patch("mtv_composer.probe_media_duration", return_value=45.0), \
             patch("asr.extract_audio_wav", return_value=True):
            res = extract_lyrics_from_audio("/tmp/demo.flac", "/tmp", FakeASR(), target_clip_dur=15.0)
        self.assertEqual(res["duration_s"], 45.0)
        self.assertEqual(res["cue_count"], 2)
        self.assertEqual(len(res["segments"]), 3)
        self.assertIn("窗外的霓虹灯亮了", res["formatted_lyrics"])
        self.assertIn("[chorus]", res["formatted_lyrics"])

    def test_align_lyrics_with_asr_skips_intro_and_interlude(self):
        lyrics = "[intro]\n(Piano solo)\n[verse]\n窗外的霓虹灯亮了\n收拾好行囊\n[bridge]\n(Guitar interlude)\n[chorus]\n转身离开这座城市"
        # 模拟：前奏 0-18s 纯音乐，18-28s 主歌，28-45s 间奏纯音乐，45-52s 副歌
        asr_cues = [
            Cue(18.2, 22.0, "窗外的霓虹灯亮", []),
            Cue(22.5, 26.8, "收起行囊", []),
            Cue(45.5, 51.0, "转身离开这个城市", []),
        ]
        aligned = align_lyrics_with_asr(lyrics, asr_cues, 60.0)
        self.assertEqual(len(aligned), 3)
        # 在实际歌声 18.2s 前 ~1 秒提前显示，并在 22.0s 同步消失
        self.assertAlmostEqual(aligned[0].start, 17.2, delta=0.1)
        self.assertLessEqual(aligned[0].end, 22.2)
        self.assertLess(aligned[1].end, 27.2)
        # 第三句必须跳到 44.5s (45.5s 开唱前 1 秒)，不得落进 28-44s 间奏区
        self.assertAlmostEqual(aligned[2].start, 44.5, delta=0.1)
        self.assertAlmostEqual(aligned[2].end, 51.08, delta=0.1)

    def test_crossfade_and_fade_white_filter_graph(self):
        filters, v_out, total_dur = _build_video_filter_graph([(0, 10.0), (1, 10.0), (2, 10.0)], 1280, 720, "crossfade")
        joined = ";".join(filters)
        self.assertEqual(v_out, "[vcat]")
        self.assertIn("blend=all_expr=", joined)
        self.assertIn("concat=n=5", joined)
        self.assertAlmostEqual(total_dur, 29.0, places=2)

        filters_w, _, dur_w = _build_video_filter_graph([(0, 8.0), (1, 8.0)], 1280, 720, "fade_white")
        self.assertIn(":color=white", ";".join(filters_w))
        self.assertAlmostEqual(dur_w, 16.0, places=2)

    def test_artistic_subtitle_styles_ass_presets(self):
        cues = [Cue(1.0, 4.0, "水墨霓虹测试", [], zh="水墨霓虹测试")]
        ass_brush = build_ass(cues, ["zh"], 1280, 720, subtitle_style="brush_ink")
        self.assertIn("Ma Shan Zheng", ass_brush)
        ass_neon = build_ass(cues, ["zh"], 1280, 720, subtitle_style="neon_cyber")
        self.assertIn("{\\blur3.5}", ass_neon)
        ass_cinn = build_ass(cues, ["zh"], 1280, 720, subtitle_style="cinnabar_seal")
        self.assertIn("&H002C28BA", ass_cinn)
        ass_long = build_ass(cues, ["zh"], 1280, 720, subtitle_style="cursive_wind")
        self.assertIn("Long Cang", ass_long)

    def test_wav2lip_mel_and_vad_gate(self):
        t = np.linspace(0.0, 1.0, 16000, endpoint=False, dtype=np.float32)
        sine = (0.3 * np.sin(2.0 * np.pi * 440.0 * t)).astype(np.float32)
        mel = compute_wav2lip_mel(sine)
        self.assertEqual(mel.shape[0], 80)
        self.assertEqual(mel.dtype, np.float32)
        self.assertGreaterEqual(float(mel.min()), -4.0001)
        self.assertLessEqual(float(mel.max()), 4.0001)

        silent = np.zeros(16000, dtype=np.float32)
        mel_sil = compute_wav2lip_mel(silent)
        chunks, active = build_mel_chunks_and_vad(silent, mel_sil, fps=24.0, total_frames=24)
        self.assertEqual(len(chunks), 24)
        self.assertEqual(chunks[0].shape, (80, 16))
        self.assertFalse(bool(active.any()))

    def test_compose_mtv_with_lipsync_order(self):
        with tempfile.TemporaryDirectory() as td:
            clip = os.path.join(td, "clip_0.mp4")
            audio = os.path.join(td, "song.flac")
            vocals = os.path.join(td, "vocals.wav")
            out_mp4 = os.path.join(td, "out.mp4")
            for p in (clip, audio, vocals):
                with open(p, "wb") as f:
                    f.write(b"DATA")

            stages = []

            def fake_run(cmd, cwd=None, capture_output=True, text=True, check=False):
                out_file = cmd[-1]
                stages.append("ffmpeg:" + os.path.basename(out_file))
                with open(out_file, "wb") as f:
                    f.write(b"MP4")
                return SimpleNamespace(returncode=0, stderr="")

            def fake_sync(vp, ap, op, work_dir="", ffmpeg_bin="ffmpeg"):
                stages.append("lipsync:" + os.path.basename(ap))
                with open(op, "wb") as f:
                    f.write(b"SYNCED")
                return {"synced_frames": 72, "total_frames": 96}

            fake_ls = SimpleNamespace(ready=True, sync_video=fake_sync)
            with patch("mtv_composer.probe_media_duration", return_value=6.0), \
                 patch("mtv_composer.probe_clip_video", return_value=(1280, 720, 6.0)), \
                 patch("mtv_composer.subprocess.run", side_effect=fake_run):
                meta = compose_mtv(
                    [clip], audio, out_mp4, td,
                    burn_lyrics=True, lyrics="[verse]\n星辰大海在唱歌",
                    lip_sync=True, vocals_path=vocals, lipsync_engine=fake_ls,
                )
            self.assertEqual(meta["lipsync_frames"], 72)
            self.assertEqual(stages, ["ffmpeg:mtv_stitched.mp4", "lipsync:vocals.wav", "ffmpeg:out.mp4"])

    def test_frontal_face_gate_and_mouth_mask(self):
        box = np.array([110.0, 90.0, 190.0, 210.0], dtype=np.float32)
        frontal_kps = np.array(
            [[130.0, 130.0], [170.0, 130.0], [150.0, 155.0], [138.0, 180.0], [162.0, 180.0]],
            dtype=np.float32,
        )
        self.assertTrue(_is_frontal_face(box, frontal_kps))

        side_kps = frontal_kps.copy()
        side_kps[2, 0] = 167.0
        self.assertFalse(_is_frontal_face(box, side_kps))

        tilted_kps = frontal_kps.copy()
        tilted_kps[1] = [165.0, 150.0]
        self.assertFalse(_is_frontal_face(box, tilted_kps))

        img = np.full((220, 220, 3), 120, dtype=np.uint8)
        sq, kps_rot, meta = _extract_aligned_square_face(img, box, frontal_kps)
        side = meta[3]
        self.assertEqual(sq.shape, (side, side, 3))
        self.assertGreater(int(sq.min()), 100)
        mask = _make_mouth_mask_from_kps(side, kps_rot, 1.0)
        self.assertEqual(mask.shape, (side, side, 1))
        eye_y = int(round(kps_rot[0, 1]))
        self.assertAlmostEqual(float(mask[:eye_y, :, 0].max()), 0.0, places=5)
        mcx = int(round(0.5 * (kps_rot[3, 0] + kps_rot[4, 0])))
        mcy = int(round(0.5 * (kps_rot[3, 1] + kps_rot[4, 1])))
        self.assertGreater(float(mask[mcy, mcx, 0]), 0.9)

        w = _singing_fade_weights(np.array([False, True, True, True, True, True, False]))
        self.assertAlmostEqual(float(w[1]), 0.35, places=3)
        self.assertAlmostEqual(float(w[3]), 1.0, places=3)
        self.assertAlmostEqual(float(w[5]), 0.35, places=3)


if __name__ == "__main__":
    unittest.main()
