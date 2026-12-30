# -*- coding: utf-8 -*-
from __future__ import annotations

import re
import sys
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE), str(HERE / 'atelier')]

import us100_localize_catalog_items_pvf as mod  # noqa: E402


def _empty_tables() -> dict[str, tuple[dict[str, str], dict[str, str]]]:
    return {
        'stackable': ({}, {}),
        'equipment': ({}, {}),
        'creature': ({}, {}),
        'skill': ({}, {}),
        'character': ({}, {}),
    }


class TestCatalogItemsPvfLocalization(unittest.TestCase):
    def test_curated_maps_are_valid_simplified_chinese_without_hangul(self):
        ko_re = re.compile(r'[\uac00-\ud7a3]')
        zh_re = re.compile(r'[\u4e00-\u9fff]')
        for name_map in (mod.CURATED_STK_NAMES, mod.CURATED_STK_EXPLAINS, mod.CURATED_EQ_NAMES, mod.CURATED_CR_NAMES):
            self.assertGreater(len(name_map), 0)
            for k, v in name_map.items():
                self.assertTrue(k and '>' not in k, f'bad key {k!r}')
                self.assertTrue(v.strip(), f'empty value for {k}')
                self.assertFalse(ko_re.search(v), f'Hangul remained in {k}={v!r}')
                self.assertTrue(zh_re.search(v), f'missing Chinese in {k}={v!r}')
                self.assertNotIn('\n', v)
                self.assertNotIn('\r', v)

    def test_event_599_children_all_covered_in_curated_tables(self):
        for iid in [10327769, 10331935, 10331936, 10331937] + list(range(10331888, 10331935)):
            self.assertIn(f'name_{iid}', mod.CURATED_STK_NAMES)

    def test_never_overwrites_existing_nonempty_values(self):
        tables = _empty_tables()
        tables['stackable'] = (
            {
                'name_10331935': '装备修理优惠券',
                'name_10338375': '',
                'explain_10331935': '自定义说明',
            },
            {
                'name_10331935': '데릴라의 수리 쿠폰 (1부위)',
                'name_10338375': '로얄 패스 아시아 여행[몽골] 아바타 풀세트 상자[기간제]',
            },
        )
        patches = mod.compute_catalog_patches(tables)
        stk_p = patches[mod.STK_UV_ENTRY]
        self.assertNotIn('name_10331935', stk_p)
        self.assertNotIn('explain_10331935', stk_p)
        self.assertIn('name_10338375', stk_p)
        self.assertEqual(stk_p['name_10338375'], '皇家通行证亚洲旅行[蒙古]装扮全套礼盒 [期限]')

    def test_structured_templates_and_morpheme_segmentation(self):
        tables = _empty_tables()
        tables['skill'] = (
            {'skill_name_1': '残影之凯贾'},
            {'skill_name_1': '잔영의 케이가'},
        )
        tables['stackable'] = (
            {
                'name_1': '纯净的黄金增幅书',
            },
            {
                'name_1': '순수한 황금 증폭서',
            },
        )
        tr = mod.CatalogTranslator(tables)

        cases = [
            ('51프로 +10 장비 강화권 [이벤트]', '+10 装备强化券 (51%%) [活动]'),
            ('100프로 +6 장비 재련권 [이벤트]', '+6 装备锻造券 (100%%) [活动]'),
            ('찬란한 붉은빛 엠블렘[힘]', '灿烂的红色徽章 [力量]'),
            ('플래티넘 엠블렘[잔영의 케이가]', '白金徽章 [残影之凯贾]'),
            ('105Lv 고정 옵션 머리어깨 에픽 장비 선택 상자(가죽)', 'Lv105 固定属性头肩史诗装备自选礼盒 (皮甲)'),
            ('성장형 모험가의 판금 상의[기간제]', '成长型冒险家板甲上衣 [期限]'),
            ('4대룡 쁘띠 네이저[고결한]', '四龙迷你奈泽 [高洁]'),
            ('순수한 황금 증폭서 [이벤트]', '纯净的黄金增幅书 [活动]'),
        ]
        for kr, want in cases:
            got = tr.translate('name_test', kr, 'stackable')
            self.assertEqual(got, want, f'{kr!r} -> {got!r}')
            self.assertFalse(mod.KO_RE.search(got))

    def test_compound_word_boundaries_and_phonetic_safety(self):
        tables = _empty_tables()
        tr = mod.CatalogTranslator(tables)
        # Ensure '용' in '대회용' does not split into '龙'
        got_tourney = tr.translate('name_t1', '숙련된 싸움꾼의 천 상의 [대회용]', 'equipment')
        self.assertIn('[大赛用]', got_tourney)
        self.assertFalse(mod.KO_RE.search(got_tourney))
        # Ensure unknown proper nouns transliterate with 0 Hangul remaining
        got_rare = tr.translate('name_t2', '아라드 겔드라허 코스프레 [A타입]', 'equipment')
        self.assertFalse(mod.KO_RE.search(got_rare))
        self.assertTrue(mod.ZH_RE.search(got_rare))

    def test_utf16_overlay_roundtrip(self):
        sample = {'name_10331935': '德利拉的修理券 (单部位)', 'name_10338375': '皇家通行证亚洲旅行[蒙古]装扮全套礼盒 [期限]'}
        txt = mod.render_uv_str_overlay(sample)
        self.assertTrue(txt.endswith('\r\n'))
        raw = ('\ufeff' + txt).encode('utf-16-le') + b'\x00\x00'
        parsed = mod.parse_uv_str_utf16(raw)
        self.assertEqual(parsed, sample)


if __name__ == '__main__':
    unittest.main()
