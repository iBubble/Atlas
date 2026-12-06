"""SRVOR CPU 白模生成算法单元测试。"""

import os
import sys
import unittest

import numpy as np

sys.path.insert(0, os.path.dirname(__file__))

from whitemodel_shader import (  # noqa: E402
    box_blur_2d,
    compose_clay_frame,
    depth_to_clay_rgb,
    interpolate_sequence,
    morph_dilate_and_feather,
    resolve_clip_duration,
    resolve_target_canvas,
)


class TestWhiteModelShader(unittest.TestCase):
    def test_resolve_target_canvas_and_duration(self):
        self.assertEqual(resolve_target_canvas(1344, 768), (1344, 768))
        self.assertEqual(resolve_target_canvas(1920, 1080), (1344, 768))
        self.assertEqual(resolve_target_canvas(720, 1280), (704, 1280))
        w, h = resolve_target_canvas(4000, 500)
        self.assertEqual(w % 32, 0)
        self.assertEqual(h % 32, 0)
        self.assertLessEqual(w / h, 2.5)
        w2, h2 = resolve_target_canvas(500, 4000)
        self.assertGreaterEqual(w2 / h2, 0.4)

        self.assertEqual(resolve_clip_duration(1.2, 0.0), 2.0)
        self.assertEqual(resolve_clip_duration(25.0, 0.0), 15.0)
        self.assertEqual(resolve_clip_duration(8.0, 5.0), 5.0)

    def test_depth_to_clay_rgb_shading(self):
        yy, xx = np.mgrid[0:64, 0:64].astype(np.float32)
        cx, cy = 32.0, 32.0
        dist = np.sqrt((xx - cx) ** 2 + (yy - cy) ** 2)
        depth = np.clip(1.0 - dist / 28.0, 0.0, 1.0)
        clay = depth_to_clay_rgb(depth)
        self.assertEqual(clay.shape, (64, 64, 3))
        self.assertEqual(clay.dtype, np.uint8)
        # 球体左上方受光面应显著亮于右下方背光面（验证 3D 雕塑立体对比度）
        self.assertGreater(int(clay[18, 18, 0]) - int(clay[46, 46, 0]), 15)
        self.assertTrue(np.array_equal(clay[..., 0], clay[..., 1]))

        # 前景局部深度窄范围（[0.85, 0.95]）传入 mask 后也应展开出清晰立体明暗对比
        narrow_depth = np.where(dist < 22.0, 0.85 + 0.10 * depth, 0.05).astype(np.float32)
        mask = (dist < 22.0).astype(np.float32)
        local_clay = depth_to_clay_rgb(narrow_depth, mask=mask)
        self.assertGreater(int(local_clay[20, 20, 0]) - int(local_clay[42, 42, 0]), 15)

    def test_compose_modes_and_low_fg_fallback(self):
        orig = np.full((64, 64, 3), 30, dtype=np.uint8)
        orig[..., 0] = 200  # 偏红背景
        depth = np.linspace(0.0, 1.0, 64 * 64, dtype=np.float32).reshape(64, 64)

        mask = np.zeros((64, 64), dtype=np.float32)
        mask[16:48, 16:48] = 1.0
        subj, low_fg = compose_clay_frame(orig, depth, mask, mode="subject_clay")
        self.assertFalse(low_fg)
        # 背景角落应基本保持偏红
        self.assertGreater(int(subj[2, 2, 0]), int(subj[2, 2, 1]) + 100)
        # 主体中心应为灰白泥塑（R==G==B）
        self.assertLess(abs(int(subj[32, 32, 0]) - int(subj[32, 32, 2])), 3)

        tiny_mask = np.zeros((64, 64), dtype=np.float32)
        tiny_mask[0, 0] = 1.0
        full_fb, low_fg2 = compose_clay_frame(orig, depth, tiny_mask, mode="subject_clay")
        self.assertTrue(low_fg2)
        self.assertTrue(np.array_equal(full_fb[..., 0], full_fb[..., 2]))

        pt, low_fg3 = compose_clay_frame(orig, depth, mask, mode="passthrough")
        self.assertFalse(low_fg3)
        self.assertTrue(np.array_equal(pt, orig))

    def test_interpolate_sequence_and_blur(self):
        arr0 = np.zeros((16, 16), dtype=np.float32)
        arr2 = np.ones((16, 16), dtype=np.float32)
        seq = interpolate_sequence([0, 2], [arr0, arr2], 3)
        self.assertEqual(len(seq), 3)
        self.assertGreater(float(seq[1].mean()), 0.3)
        self.assertGreater(float(seq[2].mean()), float(seq[1].mean()))
        blurred = box_blur_2d(arr2, 1)
        self.assertAlmostEqual(float(blurred.mean()), 1.0, places=4)
        feathered = morph_dilate_and_feather(arr0, dilate_px=1, feather_px=1)
        self.assertEqual(feathered.shape, (16, 16))


if __name__ == "__main__":
    unittest.main()
