# -*- coding: utf-8 -*-
import sys
import unittest
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE)]

import us100_localize_auction_search_pvf as loc  # noqa: E402


class LocalizeAuctionSearchPVFTest(unittest.TestCase):
    def test_parse_uv_item_names_prefers_name_over_aliases(self):
        text = (
            'uv_name_3037>旧无色\n'
            'chn_name_3037>中无色\n'
            'name_3037>无色小晶块\n'
            'name_3038>   \n'
            'chn_name_3038>黑色大晶体\n'
        )
        raw = b'\xff\xfe' + text.encode('utf-16-le')
        got = loc.parse_uv_item_names(raw)
        self.assertEqual(got[3037], '无色小晶块')
        self.assertEqual(got[3038], '黑色大晶体')

    def test_rewrite_r_iteminfo_category_aware_no_collision_and_sanitizes(self):
        stk_names = {
            3037: '无色小晶块',
            3600: '光之城主赛格哈特  卡片',
            2050: '华丽的红色徽章 [力量]',
        }
        eq_names = {
            101040221: '加持的密制追光剑',
            116030312: '魔法铸灵武器 : 源力剑',
            116030313: '魔法封印 既有武器',
            999: '带`反引号\n武器',
        }
        cr_names = {
            2050: '皇家阿拉德高中 SD 男魔法师 [25~30Lv]',
            63005: '灵魂宠物胶囊',
        }
        sample = (
            '3037 1 1 `Clear Cube Fragment` `` 13002 0 0 0 '
            '3600 3 1 `Light Castellan Sieghart Card` `` 36100 1 4 0 '
            '101040221 3 70 `Powerful Magic Hit Solar Sabre` `` 10106 0 0 0 '
            '-116030312 2 105 `Magic Sealed Core Blade` `` 10905 0 0 0 '
            '-116030313 2 105 `Magic Sealed Existing` `` 10905 0 0 0 '
            '2050 2 1 `Red Emblem` `` 30001 0 0 0 '
            '63005 1 1 `Creature Capsule A` `` 14001 0 0 0 '
            '999 1 1 `Bad` `` 10101 0 0 0 '
            '8888 0 1 `` `` 16105 0 0 0'
        )
        out, stats = loc.rewrite_r_iteminfo_script(
            sample, stk_names, eq_names, cr_names, expected_bin_tokens=9 * 9,
        )
        self.assertEqual(stats['rows'], 9)
        self.assertEqual(stats['localized'], 8)
        self.assertEqual(stats['kept_empty'], 1)
        by_id, cjk = loc._index_r_iteminfo_rows(out)
        self.assertEqual(cjk, 8)
        self.assertEqual(by_id[3037], '无色小晶块')
        self.assertEqual(by_id[3600], '光之城主赛格哈特  卡片')
        self.assertEqual(by_id[101040221], '加持的密制追光剑')
        self.assertEqual(by_id[-116030312], '魔法封印 魔法铸灵武器 : 源力剑')
        self.assertEqual(by_id[-116030313], '魔法封印 既有武器')
        self.assertEqual(by_id[2050], '华丽的红色徽章 [力量]')
        self.assertEqual(by_id[63005], '灵魂宠物胶囊')
        self.assertEqual(by_id[999], "带'反引号武器")
        self.assertEqual(by_id[8888], '')

    def test_rewrite_weaponskin_script(self):
        stk_names = {}
        eq_names = {27000: '破损的铁剑'}
        sample = '27000 1 `LV.1 Damaged Iron Sword` 35102 0 27999 5 `` 35102 0'
        out, stats = loc.rewrite_weaponskin_script(sample, stk_names, eq_names, expected_bin_tokens=10)
        self.assertEqual(stats['rows'], 2)
        self.assertEqual(stats['localized'], 1)
        self.assertEqual(stats['kept_empty'], 1)
        by_id, cjk = loc._index_weaponskin_rows(out)
        self.assertEqual(cjk, 1)
        self.assertEqual(by_id[27000], 'Lv.1 破损的铁剑')
        self.assertEqual(by_id[27999], '')

    def test_token_count_mismatch_raises(self):
        with self.assertRaises(ValueError):
            loc.rewrite_r_iteminfo_script('3037 1 1 `A` `` 13002 0 0 0', {}, {}, {}, expected_bin_tokens=99)


if __name__ == '__main__':
    unittest.main()
