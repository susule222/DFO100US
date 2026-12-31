# -*- coding: utf-8 -*-
import sys
import unittest
from pathlib import Path
import xml.etree.ElementTree as ET

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import fix_event615_pvf as f615  # noqa: E402

SAMPLE_SLOT_XUI = (
    '<?xml version="1.0" encoding="UTF-8" ?>\r\n'
    '<ROOT ScriptVer="1.0"><CONTROL>'
    '<CNUIControlText string="STR:&lt;20:summer_attendance_event_str_01&gt;" />'
    '</CONTROL></ROOT>\r\n'
)

SAMPLE_SHOP_XUI = (
    '<?xml version="1.0" encoding="UTF-8" ?>\r\n'
    '<ROOT ScriptVer="1.0"><CONTROL>'
    '<ItemControl ID="STR:dummyItem" ItemIndex="NUM:10337722" Pos="VECTOR:-10, -37" Size="VECTOR:28, 28" />'
    '<CNLabelHyperLink ID="STR:hyper" Pos="VECTOR:548, 326" Size="VECTOR:77, 13" />'
    '</CONTROL></ROOT>\r\n'
)


class FixEvent615PVFTests(unittest.TestCase):
    def test_jar_button_label_short_enough(self):
        self.assertEqual(f615.UI_STR_OVERRIDES['danjin_jarshop_3'], '查看道具')
        self.assertLessEqual(len(f615.UI_STR_OVERRIDES['danjin_jarshop_3']), 4)

    def test_jar_titles_match_npk_headers(self):
        self.assertEqual(f615.EVENT_STR_OVERRIDES['event_615_jar_title_1'], '阿琳的袖珍罐')
        self.assertEqual(f615.EVENT_STR_OVERRIDES['event_615_jar_title_2'], '曼锦的袖珍罐')
        self.assertEqual(f615.EVENT_STR_OVERRIDES['event_615_jar_title_3'], '波金的袖珍罐')
        self.assertEqual(f615.EVENT_STR_OVERRIDES['event_615_jar_title_4'], '前辈的袖珍罐')

    def test_itemlistslot_patch_is_idempotent(self):
        patched, changed = f615.patch_itemlistslot_xui_text(SAMPLE_SLOT_XUI)
        self.assertTrue(changed)
        self.assertIn('20::summer_attendance_event_str_01', patched)
        self.assertNotIn('20:summer_attendance_event_str_01', patched)
        ET.fromstring(patched)
        patched2, changed2 = f615.patch_itemlistslot_xui_text(patched)
        self.assertFalse(changed2)
        self.assertEqual(patched, patched2)

    def test_shop_xui_patch_is_idempotent(self):
        patched, stats = f615.patch_shop_xui_text(SAMPLE_SHOP_XUI)
        self.assertEqual(stats['dummy_item_patched'], 1)
        self.assertEqual(stats['hyper_hidden'], 1)
        self.assertIn('ItemIndex="NUM:50061226"', patched)
        self.assertIn('IsVisible="BOOL:false"', patched)
        self.assertIn('Pos="VECTOR:-2000, -2000"', patched)
        ET.fromstring(patched)
        patched2, stats2 = f615.patch_shop_xui_text(patched)
        self.assertEqual(stats2['dummy_item_patched'], 0)
        self.assertEqual(stats2['hyper_hidden'], 0)
        self.assertEqual(patched, patched2)

    def test_utf16_str_overlay_roundtrip(self):
        raw = f615.render_str_overlay(f615.STACKABLE_STR_OVERRIDES).encode('utf-16-le') + b'\x00\x00'
        parsed = f615._parse_str_table_utf16(raw)
        for k, v in f615.STACKABLE_STR_OVERRIDES.items():
            self.assertEqual(parsed[k], v)


if __name__ == '__main__':
    unittest.main()
