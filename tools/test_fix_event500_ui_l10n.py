# -*- coding: utf-8 -*-
import unittest
from pathlib import Path
import sys

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import fix_event500_ui_l10n as mod


class TestEvent500UIL10n(unittest.TestCase):
    def test_patch_upgrade_and_spec_xui_replaces_static_text(self):
        sample = (
            '<?xml version="1.0" encoding="UTF-16"?>'
            '<ROOT>'
            '<CNUIControlText ID="STR:base_item_name" Pos="VECTOR:45, 74" Size="VECTOR:300, 15" '
            'string="STR:Static Text" stringLenth="NUM:300" />'
            '</ROOT>'
        )
        patched, changed = mod.patch_upgrade_and_spec_xui(sample)
        self.assertTrue(changed)
        self.assertNotIn('Static Text', patched)
        self.assertIn('STR:&lt;20::branch_of_vandrassil_05&gt;', patched)
        # Idempotent on second run
        patched2, changed2 = mod.patch_upgrade_and_spec_xui(patched)
        self.assertFalse(changed2)
        self.assertEqual(patched, patched2)

    def test_patch_dstr_plain_updates_all_8_rows_and_preserves_crlf(self):
        rows = [
            '1>unrelated\r\n',
            '66333>无法与世界树铁砧同时使用。\r\n',
            '66336> %s已成功将世界树分支提升至 +%d。\r\n',
            '66337> %s未能将世界树分支提升至 +%d。\r\n',
            '100088591>分支增幅成功率是 ???\\n如果你失败，其增幅等级将会降低。\r\n',
            '100088592>分支增幅成功率为 %.0f%%。\\n如果你失败，其增幅等级将会降低。\r\n',
            '100088593>分支增幅成功率为 %.0f%%。\r\n',
            '100088822>+1只能提取出至少一个阶段的树枝。\r\n',
            '100088870>无法使用已提取能量的树枝。\r\n',
        ]
        patched, count = mod.patch_dstr_plain(''.join(rows))
        self.assertEqual(count, 8)
        self.assertIn('1>unrelated\r\n', patched)
        self.assertIn('100088593>灵魂之石强化成功率为 %.0f%%。\r\n', patched)
        self.assertNotIn('分支增幅', patched)
        self.assertNotIn('树枝', patched)

    def test_in_place_npk_preserves_exact_offsets_and_size(self):
        backup = mod.BACKUP_DIR / mod.NPK_NAME
        if not backup.exists():
            self.skipTest(f'{backup} not present in workspace')
        orig = backup.read_bytes()
        patched = mod.patch_elfamplify_npk_in_place(backup)
        self.assertEqual(len(patched), len(orig))
        self.assertTrue(mod.verify_npk_header_sha256(patched))
        orig_entries = mod.parse_npk(orig)
        new_entries = mod.parse_npk(patched)
        self.assertEqual(len(new_entries), len(orig_entries))
        for (oname, ob), (nname, nb) in zip(orig_entries, new_entries):
            self.assertEqual(oname, nname)
            self.assertEqual(len(ob), len(nb))
        # Directory header + 32-byte SHA-256 must be byte-for-byte identical for NpkIndex.etc
        header_end = 20 + len(orig_entries) * 264 + 32
        self.assertEqual(patched[:header_end], orig[:header_end])

        # Verify lockImage (frame 2) and completeImage (frame 7) in 0618_elfampify.img were localized
        # and kept their native frame formats (0x0e / 0x10)
        main_name = 'sprite/live/event/kor/2022/0707_elfamplify/0618_elfampify.img'
        orig_main = dict((n.lower(), b) for n, b in orig_entries)[main_name]
        new_main = dict((n.lower(), b) for n, b in new_entries)[main_name]
        _, _, orig_frames = mod._decode_img_v2_frames(orig_main)
        _, _, new_frames = mod._decode_img_v2_frames(new_main)
        for idx in (0, 2, 7):
            self.assertEqual(new_frames[idx]['fmt'], orig_frames[idx]['fmt'])
            o_im = mod._frame_to_pil(orig_frames[idx])
            n_im = mod._frame_to_pil(new_frames[idx])
            self.assertEqual(o_im.size, n_im.size)
            self.assertNotEqual(o_im.tobytes(), n_im.tobytes())

    def test_in_place_forge_npk_preserves_exact_offsets_and_size(self):
        backup = mod.BACKUP_DIR / mod.FORGE_NPK_NAME
        if not backup.exists():
            self.skipTest(f'{backup} not present in workspace')
        orig = backup.read_bytes()
        patched = mod.patch_forgeofsouls_npk_in_place(backup)
        self.assertEqual(len(patched), len(orig))
        self.assertTrue(mod.verify_npk_header_sha256(patched))
        orig_entries = mod.parse_npk(orig)
        new_entries = mod.parse_npk(patched)
        self.assertEqual(len(new_entries), len(orig_entries))
        for (oname, ob), (nname, nb) in zip(orig_entries, new_entries):
            self.assertEqual(oname, nname)
            self.assertEqual(len(ob), len(nb))
        header_end = 20 + len(orig_entries) * 264 + 32
        self.assertEqual(patched[:header_end], orig[:header_end])

        for img_name, idxs in (
            ('sprite/interface2/event/20200709_forgeofsouls/20200709_forgeofsouls_calendar.img', (0, 1)),
            ('sprite/interface2/event/20200709_forgeofsouls/20200709_forgeofsouls.img', (0, 2)),
        ):
            orig_blob = dict((n.lower(), b) for n, b in orig_entries)[img_name]
            new_blob = dict((n.lower(), b) for n, b in new_entries)[img_name]
            _, _, orig_frames = mod._decode_img_v2_frames(orig_blob)
            _, _, new_frames = mod._decode_img_v2_frames(new_blob)
            for idx in idxs:
                self.assertEqual(new_frames[idx]['fmt'], orig_frames[idx]['fmt'])
                o_im = mod._frame_to_pil(orig_frames[idx])
                n_im = mod._frame_to_pil(new_frames[idx])
                self.assertEqual(o_im.size, n_im.size)
                self.assertNotEqual(o_im.tobytes(), n_im.tobytes())


if __name__ == '__main__':
    unittest.main()
