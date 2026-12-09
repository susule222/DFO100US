# -*- coding: utf-8 -*-
"""Unit tests for tools/fix_aradpass_mission_ui.py."""
from __future__ import annotations

import struct
import sys
import unittest
from pathlib import Path

from PIL import Image

TOOLS_DIR = Path(__file__).resolve().parent
sys.path[:0] = [str(TOOLS_DIR / 'atelier'), str(TOOLS_DIR)]

import fix_aradpass_mission_redx as redx  # noqa: E402
import fix_aradpass_mission_ui as mod  # noqa: E402
from sprites import KEY  # noqa: E402


def _build_synthetic_npk(frame_count: int) -> bytes:
    """Build a valid single-member `aradpass.img` NPK with `frame_count` frames."""
    frames = []
    for i in range(frame_count):
        if i == 29:
            # Larger noisy frame 29 slot (~1.2 KB) simulating legacy 559x244 sprite space.
            w, h = 128, 32
            buf = bytearray(w * h * 4)
            for p in range(w * h):
                buf[p * 4 : p * 4 + 4] = bytes([(p * 17) & 0xff, (p * 31) & 0xff, (p * 7) & 0xff, 200])
            frames.append(redx.encode_rgba_frame(bytes(buf), w, h))
        else:
            frames.append(redx.encode_rgba_frame(bytes([10 + (i % 50), 20, 30, 255]) * 4, 2, 2))
    table = b''.join(f['meta'] for f in frames)
    body = b''.join(f['raw'] for f in frames)
    img = b'Neople Img File\0' + struct.pack('<4I', len(table), 0, 2, len(frames)) + table + body + b'\x00' * 1024
    raw_name = mod.STOCK_IMG_KEY.encode('ascii').ljust(256, b'\x00')
    enc_name = bytes(a ^ b for a, b in zip(raw_name, KEY))
    return b'NeoplePack_Bill\0' + struct.pack('<III', 1, 20 + 264, len(img)) + enc_name + img


class FixAradPassMissionUITests(unittest.TestCase):
    def test_build_mission_bg_rgba_geometry_and_alignment(self) -> None:
        rgba = mod.build_mission_bg_rgba()
        im = Image.frombytes('RGBA', (mod.MISSION_BG_W, mod.MISSION_BG_H), rgba)
        self.assertEqual(im.size, (563, 248))

        # Outer corners & border match native Frame 29 palette
        self.assertEqual(im.getpixel((0, 0)), mod.BORDER_CORNER)
        self.assertEqual(im.getpixel((562, 0)), mod.BORDER_CORNER)
        self.assertEqual(im.getpixel((0, 247)), mod.BORDER_CORNER)
        self.assertEqual(im.getpixel((562, 247)), mod.BORDER_CORNER)
        self.assertEqual(im.getpixel((100, 0)), mod.BORDER_EDGE)
        self.assertEqual(im.getpixel((0, 100)), mod.BORDER_EDGE)

        # No obsolete brown column-header bar in y=1..5 or row 0 top
        self.assertEqual(im.getpixel((100, 3)), mod.DARK_EVEN_FILL)
        self.assertEqual(im.getpixel((100, 22)), mod.DARK_EVEN_FILL)

        # Verify all 7 x 34px rows align with MissionType0..6 (y=16 + 34*i)
        for row in range(7):
            y_top = 6 + 34 * row
            y_center = 16 + 34 * row
            y_bot = y_top + 33
            expected_fill = mod.DARK_EVEN_FILL if row % 2 == 0 else mod.STRIPE_ODD_FILL
            self.assertEqual(im.getpixel((200, y_center)), expected_fill)
            self.assertEqual(im.getpixel((6, y_top)), expected_fill)
            self.assertEqual(im.getpixel((557, y_top)), expected_fill)
            if row < 6:
                self.assertEqual(im.getpixel((200, y_bot)), mod.ROW_DIVIDER_FILL)
            else:
                self.assertEqual(im.getpixel((200, y_bot)), expected_fill)

    def test_patch_npk_preserves_size_and_all_frames_for_46_and_48(self) -> None:
        for count in (46, 48):
            orig = _build_synthetic_npk(count)
            patched, changed = mod.patch_mission_bg_npk_bytes(orig)
            self.assertTrue(changed)
            self.assertEqual(len(patched), len(orig))
            # Directory header unchanged
            self.assertEqual(patched[:284], orig[:284])

            # Frame count & other frames remain intact
            off, sz = struct.unpack_from('<II', patched, 20)
            frames = redx.parse_img_v2_lenient(patched[off:off + sz])
            self.assertEqual(len(frames), count)
            self.assertEqual((frames[29]['w'], frames[29]['h']), (563, 248))
            self.assertEqual(redx.decode_frame_rgba(frames[0]), (2, 2, bytes([10, 20, 30, 255]) * 4))
            self.assertEqual(redx.decode_frame_rgba(frames[count - 1]), (2, 2, bytes([10 + ((count - 1) % 50), 20, 30, 255]) * 4))

            # Idempotent re-run
            patched2, changed2 = mod.patch_mission_bg_npk_bytes(patched)
            self.assertFalse(changed2)
            self.assertEqual(patched2, patched)

    def test_patch_mission_xui_normalizes_rows_5_and_6(self) -> None:
        lines = []
        for i in range(7):
            y = -1 if i >= 5 else 0
            lines.append(
                f'<CNUIControlImage ID="STR:MissionExpImage{i}" ImagePack="STR:interface2/ui/aradpass/aradpass.img" '
                f'Pos="VECTOR:331, {y}" Size="VECTOR:22, 11" imageIndex="NUM:44" />'
            )
        raw = ('\r\n'.join(lines) + '\x00').encode('utf-16-le')
        out, changed = mod.patch_mission_xui_bytes(raw)
        self.assertEqual(changed, 2)
        out_txt = out.decode('utf-16-le').rstrip('\x00')
        for i in range(7):
            self.assertIn(f'ID="STR:MissionExpImage{i}"', out_txt)
        self.assertNotIn('VECTOR:331, -1', out_txt)
        self.assertEqual(out_txt.count('VECTOR:331, 0'), 7)

        out2, changed2 = mod.patch_mission_xui_bytes(out)
        self.assertEqual(changed2, 0)
        self.assertEqual(out2, out)

    def test_patch_dstr_preserves_crlf_and_updates_all_three_keys(self) -> None:
        src = (
            '39481>other\r\n'
            '39482>最多可购买 %s 经验值与通行券\r\n'
            '39483>购买通行证 经验 %d 次\\n总欠款为 %s 里程。\\n确定要购买吗？\r\n'
            '66370>购买里程不足。\r\n'
            '66371>keep\r\n'
        )
        patched, keys = mod.patch_dstr_text(src)
        self.assertEqual(keys, ['39482', '39483', '66370'])
        self.assertEqual(patched.count('\r\n'), src.count('\r\n'))
        self.assertIn('39482>最多可购买 %s 通行券经验值\r\n', patched)
        self.assertIn('66370>积分不足，无法购买。\r\n', patched)

        patched2, keys2 = mod.patch_dstr_text(patched)
        self.assertEqual(keys2, [])
        self.assertEqual(patched2, patched)


if __name__ == '__main__':
    unittest.main()
