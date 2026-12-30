# -*- coding: utf-8 -*-
import sys
import unittest
from pathlib import Path

TOOLS_DIR = Path(__file__).resolve().parent
sys.path.insert(0, str(TOOLS_DIR))

import fix_charinfo_status_layout as mod  # noqa: E402
import us100_dstr_ui as dstr_ui  # noqa: E402


def _sample_dstr_text() -> str:
    rows = [
        '42000>角色信息 (%s)',
        '42006>生命值',
        '42007>魔法值',
        '100087436>物理减伤率',
        '100087437>魔法减伤率',
        '35073>独立攻击力',
        '21548>恢复生命值',
        '21549>恢复魔法值',
        '21374>击打延迟',
        '4090>击打恢复',
        '21540>火焰伤害',
        '21541>防火抗性。',
        '21542>水伤害。',
        '21543>抗水性。',
        '21544>轻击伤害。',
        '21545>抗光性。',
        '21546>暗影伤害',
        '21547>抗暗影。',
        '52033>魔法攻击力。',
        '999999>保留原样。',
    ]
    return '\r\n'.join(rows) + '\r\n'


class FixCharinfoStatusLayoutTests(unittest.TestCase):
    def test_patch_dstr_updates_all_18_rows_preserves_crlf_and_is_idempotent(self) -> None:
        src = _sample_dstr_text()
        patched, changed = mod.patch_dstr_text(src)
        self.assertEqual(set(changed), set(mod.CHARINFO_DSTR_PATCHES.keys()))
        self.assertEqual(len(changed), 18)
        self.assertEqual(patched.count('\r\n'), src.count('\r\n'))

        rows = mod.extract_rows(patched, set(mod.CHARINFO_DSTR_PATCHES.keys()) | {'42000', '999999'})
        for key, expected in mod.CHARINFO_DSTR_PATCHES.items():
            self.assertEqual(rows[key], expected)
        self.assertEqual(rows['42000'], '角色信息 (%s)')
        self.assertEqual(rows['999999'], '保留原样。')

        patched2, changed2 = mod.patch_dstr_text(patched)
        self.assertEqual(changed2, [])
        self.assertEqual(patched2, patched)

    def test_missing_key_raises_value_error(self) -> None:
        src = '\r\n'.join(
            f'{k}>{v}' for k, v in mod.CHARINFO_DSTR_PATCHES.items() if k != '42006'
        ) + '\r\n'
        with self.assertRaises(ValueError):
            mod.patch_dstr_text(src)

    def test_labels_strip_trailing_period_and_fit_status_columns(self) -> None:
        for key, val in mod.CHARINFO_DSTR_PATCHES.items():
            self.assertFalse(val.endswith('。'), f'{key} still has trailing period: {val!r}')

        font_path = dstr_ui.CLIENT / 'Fonts' / 'tahoma.ttf'
        if not font_path.is_file():
            self.skipTest(f'font not found: {font_path}')
        from PIL import ImageFont  # noqa: WPS433

        font = ImageFont.truetype(str(font_path), 12)
        col_w = 118.0
        worst_cases = {
            '42006': '349467/349467',
            '42007': '228001/228001',
            '100087436': '100.0%',
            '100087437': '100.0%',
            '35073': '99999',
            '21548': '9999.9',
            '21549': '9999.9',
            '21374': '100.0%',
            '4090': '9999',
            '21540': '+450',
            '21541': '+120',
            '21542': '+450',
            '21543': '+120',
            '21544': '+450',
            '21545': '+120',
            '21546': '+450',
            '21547': '+120',
            '52033': '+100%',
        }
        for key, sample_val in worst_cases.items():
            gap = col_w - font.getlength(mod.CHARINFO_DSTR_PATCHES[key]) - font.getlength(sample_val)
            self.assertGreaterEqual(gap, 10.0, f'{key} gap too tight: {gap:.1f}px')


if __name__ == '__main__':
    unittest.main()
