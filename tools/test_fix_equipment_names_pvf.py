# -*- coding: utf-8 -*-
from __future__ import annotations

import sys
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
if str(HERE) not in sys.path:
    sys.path.insert(0, str(HERE))

import fix_equipment_names_pvf as mod  # noqa: E402


def _encode_uv_str(text: str, *, nul4: bool = True) -> bytes:
    body = text.encode('utf-16-le')
    return body + (b'\x00\x00\x00\x00' if nul4 else b'')


class TestFixEquipmentNamesPvf(unittest.TestCase):
    def test_parse_uv_str_utf16_preserves_chinese_and_requires_nul4(self) -> None:
        raw = _encode_uv_str('name_1>破极兵刃\r\n//comment\r\nchn_name_406010090>精灵浮风棍 [活动]\r\n')
        parsed = mod.parse_uv_str_utf16(raw)
        self.assertEqual(parsed['name_1'], '破极兵刃')
        self.assertEqual(parsed['chn_name_406010090'], '精灵浮风棍 [活动]')

        bad_nul = _encode_uv_str('name_1>test\r\n', nul4=False)
        with self.assertRaises(ValueError):
            mod.parse_uv_str_utf16(bad_nul)

    def test_missing_detection_and_idempotency(self) -> None:
        self.assertEqual(len(mod.CHN_EQUIP_NAMES), 21)
        partial = {'chn_name_406010090': '精灵浮风棍 [活动]'}
        updates = mod.find_missing_or_mismatched_keys(partial)
        self.assertEqual(len(updates), 20)
        self.assertNotIn('chn_name_406010090', updates)

        overlay = mod.render_uv_str_overlay(updates)
        self.assertTrue(overlay.endswith('\r\n'))
        self.assertIn('chn_name_400320126>无言的猜忌 [活动]\r\n', overlay)

        merged = dict(partial)
        for line in overlay.splitlines():
            k, v = line.split('>', 1)
            merged[k] = v
        self.assertEqual(mod.find_missing_or_mismatched_keys(merged), {})
        self.assertEqual(mod.render_uv_str_overlay({}), '')


if __name__ == '__main__':
    unittest.main()
