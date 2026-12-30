# -*- coding: utf-8 -*-
"""Unit tests for `tools/fix_aradpass_passchar_ui.py`."""
from __future__ import annotations

import os
import sys
import unittest
from pathlib import Path

from PIL import Image

TOOLS_DIR = Path(__file__).resolve().parent
ROOT = TOOLS_DIR.parent
sys.path[:0] = [str(TOOLS_DIR / 'atelier'), str(TOOLS_DIR)]

import core  # noqa: E402
import fix_aradpass_mission_redx as redx  # noqa: E402
import fix_aradpass_passchar_ui as passchar  # noqa: E402
import live_resources as lr  # noqa: E402


class TestFixAradPassPassCharUI(unittest.TestCase):
    @classmethod
    def setUpClass(cls) -> None:
        cls.orig_f28_rgba = passchar.load_orig_frame28_rgba()
        cls.new_im = passchar.build_season11_passchar_frame28(cls.orig_f28_rgba)

    def test_build_frame28_dimensions_borders_and_clean_left_panel(self) -> None:
        im = self.new_im
        self.assertEqual(im.size, (572, 316))
        self.assertEqual(im.mode, 'RGBA')
        px = im.load()

        # Left panel outer gold border (3..195, 3..312) and header divider (y=35)
        self.assertEqual(px[3, 100], passchar.GOLD_BORDER)
        self.assertEqual(px[195, 100], passchar.GOLD_BORDER)
        self.assertEqual(px[100, 35], passchar.GOLD_BORDER)

        # Right panel stacked 3-box borders
        self.assertEqual(px[198, 50], passchar.GOLD_BORDER)
        self.assertEqual(px[568, 50], passchar.GOLD_BORDER)
        self.assertEqual(px[350, 111], passchar.GOLD_BORDER)
        self.assertEqual(px[350, 114], passchar.GOLD_BORDER)
        self.assertEqual(px[350, 217], passchar.GOLD_BORDER)
        self.assertEqual(px[350, 220], passchar.GOLD_BORDER)

        # 2px dark gap between left & right columns
        self.assertEqual(px[196, 150], passchar.BEZEL_DARK)
        self.assertEqual(px[197, 150], passchar.BEZEL_DARK)

        # Verify 5 item slots (4 rental + 1 daily) have exact SLOT_BORDER corners
        for sx, sy in ((481, 14), (512, 14), (481, 44), (512, 44), (374, 253)):
            self.assertEqual(px[sx, sy], passchar.SLOT_BORDER, f'missing slot corner at {(sx, sy)}')
            self.assertEqual(px[sx + 29, sy + 29], passchar.SLOT_BORDER)

        # Left column above pedestal (y=38..195) must have zero bright leftover sprites from old Season 1 art
        max_luma = max(max(px[x, y][:3]) for y in range(40, 200, 2) for x in range(10, 190, 2))
        self.assertLess(max_luma, 35, f'stale bright pixels detected in left panel: max RGB={max_luma}')

        # Box 2 illustration right area (x=405..560, y=125..208) should contain bright artwork
        max_illus = max(max(px[x, y][:3]) for y in range(125, 208, 2) for x in range(405, 560, 2))
        self.assertGreater(max_illus, 150, 'Box 2 adventurers/Sirocco illustration missing')

    def test_build_frame46_and_frame47_glow_sprites(self) -> None:
        f46 = passchar.build_mission_complete_frame46()
        self.assertEqual(f46.size, (552, 34))
        self.assertEqual(f46.mode, 'RGBA')
        p46 = f46.load()
        self.assertGreater(p46[1, 1][3], 180)
        self.assertLess(p46[276, 17][3], 64)

        f47 = passchar.build_daily_activate_frame47()
        self.assertEqual(f47.size, (38, 38))
        self.assertEqual(f47.mode, 'RGBA')
        p47 = f47.load()
        # Center icon interior (6..31, 6..31) must remain fully transparent
        for y in range(6, 32):
            for x in range(6, 32):
                self.assertEqual(p47[x, y], (0, 0, 0, 0))
        # Outer corners clear, radiant golden border at (4,4) & (33,33)
        self.assertEqual(p47[0, 0][3], 0)
        self.assertGreater(p47[4, 4][3], 220)
        self.assertGreater(p47[18, 4][3], 200)

    def test_patch_aradpass_npk_preserves_size_offsets_and_redx_frames(self) -> None:
        client_dir = core.pre.client_dir()
        if client_dir is None:
            self.skipTest('未找到客户端目录')
        npk_path = client_dir / 'ImagePacks2' / passchar.STOCK_NPK_NAME
        orig_npk = npk_path.read_bytes()
        orig_off, orig_sz = passchar._find_stock_img_span(orig_npk)
        orig_idx = redx.npk_index(npk_path)
        orig_frames = redx.parse_img_v2_lenient(orig_npk[orig_off:orig_off + orig_sz])
        want_44 = redx.decode_frame_rgba(orig_frames[redx.EXP_FRAME_INDEX]) if len(orig_frames) >= 46 else None
        want_45 = redx.decode_frame_rgba(orig_frames[redx.COVER_FRAME_INDEX]) if len(orig_frames) >= 46 else None

        f46 = passchar.build_mission_complete_frame46()
        f47 = passchar.build_daily_activate_frame47()
        patched_npk, changed = passchar.patch_aradpass_npk_frames(
            orig_npk, self.new_im.tobytes(), f46.tobytes(), f47.tobytes(),
        )
        self.assertEqual(len(patched_npk), len(orig_npk))

        # Verify directory entries & emblem slice untouched
        patched_off, patched_sz = passchar._find_stock_img_span(patched_npk)
        self.assertEqual((patched_off, patched_sz), (orig_off, orig_sz))
        emb_off, emb_sz = orig_idx['sprite/interface2/ui/aradpass/aradpass_emblem.img']
        self.assertEqual(patched_npk[emb_off:emb_off + emb_sz], orig_npk[emb_off:emb_off + emb_sz])

        # Verify frames 0..47 + Red X 44/45 preserved + new frames 46/47 match
        p_frames = redx.parse_img_v2_lenient(patched_npk[patched_off:patched_off + patched_sz])
        self.assertEqual(len(p_frames), max(len(orig_frames), passchar.MIN_PASSCHAR_FRAME_COUNT))
        if want_44 is not None:
            self.assertEqual(redx.decode_frame_rgba(p_frames[redx.EXP_FRAME_INDEX]), want_44)
            self.assertEqual(redx.decode_frame_rgba(p_frames[redx.COVER_FRAME_INDEX]), want_45)
        self.assertEqual(redx.decode_frame_rgba(p_frames[46]), (552, 34, f46.tobytes()))
        self.assertEqual(redx.decode_frame_rgba(p_frames[47]), (38, 38, f47.tobytes()))

        # Red X patcher remains compatible & idempotent on 48-frame NPK
        exp_fr, cover_fr = redx.load_mission_row_frames(client_dir / 'ImagePacks2')
        redx_npk, redx_changed = redx.patch_aradpass_npk_bytes(patched_npk, exp_fr, cover_fr)
        self.assertFalse(redx_changed)
        self.assertEqual(redx_npk, patched_npk)

        # Idempotent second pass
        patched_npk2, changed2 = passchar.patch_aradpass_npk_frames(
            patched_npk, self.new_im.tobytes(), f46.tobytes(), f47.tobytes(),
        )
        self.assertFalse(changed2)
        self.assertEqual(patched_npk2, patched_npk)
        if not changed:
            self.assertEqual(patched_npk, orig_npk)

    def test_patch_aradpass_xui_passchar_controls_and_idempotency(self) -> None:
        import tempfile
        client_dir = core.pre.client_dir()
        if client_dir is None:
            self.skipTest('未找到客户端目录')
        live_pvf = client_dir / 'Script.pvf'
        fp = lr.pvf_fingerprint(live_pvf)
        inner = live_pvf if (fp and fp.get('inner')) else lr.ensure_inner_pvf(live_pvf, fp)
        with tempfile.TemporaryDirectory() as td:
            raw_xui = redx._extract_xui(inner, Path(td))

        patched_xui, _ = passchar.patch_aradpass_xui_passchar_bytes(raw_xui)
        self.assertTrue(patched_xui.endswith(b'\x00\x00'))
        txt = patched_xui[:-2].decode('utf-16-le')
        self.assertNotIn('\x00', txt)

        # Check expected aligned attributes in PassCharTab & PassChar tab button
        self.assertIn('ID="STR:PassChar"', txt)
        self.assertIn('ButtonSize="VECTOR:78, 21"', txt)
        self.assertIn('ID="STR:CharPreviewPos" IsMouseEventIgnored="BOOL:false" Pos="VECTOR:99, 239"', txt)
        self.assertIn('ID="STR:RetakeReward"', txt)
        self.assertIn('Pos="VECTOR:461, 80"', txt)
        self.assertIn('Pos="VECTOR:17, 274" Size="VECTOR:164, 24"', txt)
        self.assertIn('Pos="VECTOR:7, 47" Size="VECTOR:184, 14"', txt)

        # Mission Red X bindings must remain intact
        self.assertEqual(redx.patch_aradpass_xui_bytes(patched_xui)[1], 0)

        # Idempotent second pass
        patched_xui2, ch2 = passchar.patch_aradpass_xui_passchar_bytes(patched_xui)
        self.assertEqual(ch2, 0)
        self.assertEqual(patched_xui2, patched_xui)


if __name__ == '__main__':
    unittest.main()
