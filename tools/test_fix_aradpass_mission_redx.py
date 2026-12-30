# -*- coding: utf-8 -*-
import hashlib
import struct
import sys
import unittest
import zlib
from pathlib import Path

from PIL import Image

TOOLS_DIR = Path(__file__).resolve().parent
if str(TOOLS_DIR) not in sys.path:
    sys.path.insert(0, str(TOOLS_DIR))
if str(TOOLS_DIR / 'atelier') not in sys.path:
    sys.path.insert(0, str(TOOLS_DIR / 'atelier'))

from sprites import KEY
import fix_aradpass_mission_redx as mod


def _make_fake_npk(frame_count: int = 41) -> tuple[bytes, int, int, bytes]:
    """Build a synthetic NPK with an oversized zlib-0 (unoptimal comp) frame + sibling IMG."""
    # Create a large compressible RGBA block compressed at level 1 so level-9 frees lots of room
    raw_px = bytes([10, 20, 30, 255]) * (256 * 256)
    z1 = zlib.compress(raw_px, level=1)
    small_px = zlib.compress(bytes([1, 2, 3, 255]) * 4, level=9)
    frames = [struct.pack('<IIIIIiiII', 16, 6, 256, 256, len(z1), 0, 0, 256, 256)]
    bodies = [z1]
    for _ in range(frame_count - 1):
        frames.append(struct.pack('<IIIIIiiII', 16, 6, 2, 2, len(small_px), 0, 0, 2, 2))
        bodies.append(small_px)
    img1 = b'Neople Img File\0' + struct.pack('<4I', len(frames) * 36, 0, 2, frame_count) + b''.join(frames) + b''.join(bodies)

    stub_body = zlib.compress(b'\xff\xff\xff\xff', level=9)
    img2 = b'Neople Img File\0' + struct.pack('<4I', 36, 0, 2, 1) + struct.pack('<IIIIIiiII', 16, 6, 1, 1, len(stub_body), 0, 0, 1, 1) + stub_body

    names = [mod.STOCK_IMG_KEY, 'sprite/interface2/ui/aradpass/aradpass_emblem.img']
    dir_end = 20 + len(names) * 264
    off1 = dir_end + 32
    off2 = off1 + len(img1)
    hdr = bytearray(b'NeoplePack_Bill\0' + struct.pack('<I', len(names)))
    for off, sz, name in ((off1, len(img1), names[0]), (off2, len(img2), names[1])):
        enc = bytes(a ^ b for a, b in zip(name.encode('ascii').ljust(256, b'\0'), KEY, strict=True))
        hdr += struct.pack('<II', off, sz) + enc
    n = (dir_end // 17) * 17
    digest = hashlib.sha256(hdr[:n]).digest()
    return bytes(hdr) + digest + img1 + img2, off1, len(img1), img2


class TestFixAradPassRedX(unittest.TestCase):
    def test_in_place_npk_patch_preserves_layout_and_is_idempotent(self):
        orig_npk, off1, sz1, sibling_img = _make_fake_npk(41)
        exp_im = Image.new('RGBA', (22, 11), (241, 214, 161, 255))
        cover_im = Image.new('RGBA', (552, 34), (22, 18, 13, 41))
        exp_fr = mod.encode_rgba_frame(exp_im.tobytes(), 22, 11)
        cover_fr = mod.encode_rgba_frame(cover_im.tobytes(), 552, 34)

        patched, changed = mod.patch_aradpass_npk_bytes(orig_npk, exp_fr, cover_fr)
        self.assertTrue(changed)
        self.assertEqual(len(patched), len(orig_npk))
        # Directory table (bytes 0..dir_end+32) and sibling IMG bytes must remain byte-identical!
        self.assertEqual(patched[:off1], orig_npk[:off1])
        self.assertEqual(patched[off1 + sz1:], orig_npk[off1 + sz1:])
        self.assertEqual(patched[off1 + sz1:], sibling_img)

        frames = mod.parse_img_v2_lenient(patched[off1:off1 + sz1])
        self.assertEqual(len(frames), mod.TARGET_FRAME_COUNT)
        self.assertEqual(mod.decode_frame_rgba(frames[mod.EXP_FRAME_INDEX]), (22, 11, exp_im.tobytes()))
        self.assertEqual(mod.decode_frame_rgba(frames[mod.COVER_FRAME_INDEX]), (552, 34, cover_im.tobytes()))

        # Orig frames 0..40 remain pixel-identical!
        orig_frames = mod.parse_img_v2_lenient(orig_npk[off1:off1 + sz1])
        for i in range(41):
            self.assertEqual(mod.decode_frame_rgba(frames[i]), mod.decode_frame_rgba(orig_frames[i]))

        # Idempotent re-run!
        again, changed2 = mod.patch_aradpass_npk_bytes(patched, exp_fr, cover_fr)
        self.assertFalse(changed2)
        self.assertEqual(again, patched)

    def test_patch_aradpass_xui_rebinds_14_controls_utf16le_no_bom(self):
        rows = []
        for i in range(7):
            rows.append(
                f'<CNUIControlImage ID="STR:MissionExpImage{i}" ImagePack="STR:interface2/ui/aradpass/us100_legacy516_mission_row.img" imageIndex="NUM:0" Size="VECTOR:22, 11" />'
            )
            rows.append(
                f'<CNUIControlImage ID="STR:missionCover{i}" ImagePack="STR:interface2/ui/aradpass/us100_legacy516_mission_row.img" imageIndex="NUM:1" Size="VECTOR:552, 34" />'
            )
        xml = '<?xml version="1.0" encoding="UTF-8"?>\r\n<ROOT>\r\n' + '\r\n'.join(rows) + '\r\n</ROOT>\r\n'
        raw = xml.encode('utf-16-le')

        patched, count = mod.patch_aradpass_xui_bytes(raw)
        self.assertEqual(count, 14)
        self.assertFalse(patched.startswith(b'\xff\xfe'))
        txt = patched.decode('utf-16-le')
        self.assertTrue(patched.endswith(b'\x00\x00'))
        self.assertNotIn('\x00', txt[:-1])
        self.assertNotIn('us100_legacy516_mission_row', txt)
        self.assertEqual(txt.count(f'ImagePack="STR:{mod.STOCK_IMG_XUI_PATH}"'), 14)
        self.assertEqual(txt.count('imageIndex="NUM:44"'), 7)
        self.assertEqual(txt.count('imageIndex="NUM:45"'), 7)

        # Idempotent re-run
        again, count2 = mod.patch_aradpass_xui_bytes(patched)
        self.assertEqual(count2, 0)
        self.assertEqual(again, patched)


if __name__ == '__main__':
    unittest.main()
