# -*- coding: utf-8 -*-
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import fix_ev500_soul_anvil_pvf as mod  # noqa: E402


class TestFixEv500SoulAnvilPVF(unittest.TestCase):
    def test_rebuild_evt_and_idempotency(self) -> None:
        sample_tokens = [
            {'type': 3, 'text': '[db table name]'},
            {'type': 6, 'text': 'event_2007_upgradable_stone'},
            {'type': 3, 'text': '[event period]'},
            {'type': 6, 'text': '2021-06-11 09:00:00'},
            {'type': 6, 'text': '2021-09-17 09:00:00'},
            {'type': 3, 'text': '[/event period]'},
            {'type': 3, 'text': '[upgrade material item index]'},
            {'type': 0, 'value': 50060799},
            {'type': 3, 'text': '[upgrade base item index]'},
            *[{'type': 0, 'value': tid} for tid in range(50060800, 50060816)],
            {'type': 3, 'text': '[/upgrade base item index]'},
            {'type': 3, 'text': '[question icon tooltip]'},
            {'type': 8, 'reference': '<23::event_500_question_msg>'},
            {'type': 0, 'value': -125},
            {'type': 3, 'text': '[/question icon tooltip]'},
        ]

        out_text, res = mod.rebuild_ev500_evt_text(sample_tokens)
        self.assertTrue(res['changed'])
        self.assertIn(f'`{mod.EXPECTED_PERIOD_START}` `{mod.EXPECTED_PERIOD_END}`', out_text)
        self.assertEqual(out_text.count('[upgrade base item index]'), 3)
        self.assertEqual(out_text.count('[/upgrade base item index]'), 3)
        self.assertEqual(out_text.count('[item index list]'), 3)
        self.assertEqual(out_text.count('[/item index list]'), 3)
        for sid in (0, 1, 2):
            self.assertIn(f'[id]\r\n{sid}\r\n[item index list]', out_text)
        self.assertIn('<23::event_500_question_msg>', out_text)

        # Simulate DFO.exe UpgradableStoneEventScript::Load ReadInt(bAdvanceOnFail=True) loop
        import re as _re
        parsed_tokens = []
        for tok_s in _re.findall(r'\[[^\]]+\]|`[^`]*`|<[^>]+>|-?\d+', out_text):
            if tok_s.startswith('[') and tok_s.endswith(']'):
                parsed_tokens.append(('tag', tok_s))
            elif tok_s.startswith('`') and tok_s.endswith('`'):
                parsed_tokens.append(('str', tok_s[1:-1]))
            elif tok_s.startswith('<') and tok_s.endswith('>'):
                parsed_tokens.append(('ref', tok_s))
            else:
                parsed_tokens.append(('int', int(tok_s)))

        idx = 0
        slot_map: dict[int, list[int]] = {}
        seen_question = False
        while idx < len(parsed_tokens):
            kind, val = parsed_tokens[idx]
            idx += 1
            if kind == 'tag' and val == '[question icon tooltip]':
                seen_question = True
            elif kind == 'tag' and val == '[upgrade base item index]':
                cur_id = None
                cur_items: list[int] = []
                while idx < len(parsed_tokens):
                    tk, tv = parsed_tokens[idx]
                    idx += 1
                    if tk == 'tag' and tv == '[/upgrade base item index]':
                        if cur_id is not None:
                            slot_map[cur_id] = cur_items
                        break
                    if tk == 'tag' and tv == '[id]':
                        if idx < len(parsed_tokens) and parsed_tokens[idx][0] == 'int':
                            cur_id = parsed_tokens[idx][1]
                            idx += 1
                    elif tk == 'tag' and tv == '[item index list]':
                        while idx < len(parsed_tokens):
                            ntk, ntv = parsed_tokens[idx]
                            idx += 1  # bAdvanceOnFail=True consumes terminator token!
                            if ntk != 'int':
                                break
                            cur_items.append(ntv)
        self.assertTrue(seen_question)
        self.assertEqual(sorted(slot_map.keys()), [0, 1, 2])
        for sid in (0, 1, 2):
            self.assertEqual(slot_map[sid], list(range(50060800, 50060816)))

        # Old 3-slot tokens missing [/item index list] must be detected as needing patch
        legacy_broken_tokens = [
            {'type': 3, 'text': '[db table name]'},
            {'type': 6, 'text': 'event_2007_upgradable_stone'},
            {'type': 3, 'text': '[event period]'},
            {'type': 6, 'text': mod.EXPECTED_PERIOD_START},
            {'type': 6, 'text': mod.EXPECTED_PERIOD_END},
            {'type': 3, 'text': '[/event period]'},
        ]
        for sid in (0, 1, 2):
            legacy_broken_tokens.extend([
                {'type': 3, 'text': '[upgrade base item index]'},
                {'type': 3, 'text': '[id]'},
                {'type': 0, 'value': sid},
                {'type': 3, 'text': '[item index list]'},
                *[{'type': 0, 'value': tid} for tid in range(50060800, 50060816)],
                {'type': 3, 'text': '[/upgrade base item index]'},
            ])
        legacy_out, legacy_res = mod.rebuild_ev500_evt_text(legacy_broken_tokens)
        self.assertTrue(legacy_res['changed'])
        self.assertEqual(legacy_out.count('[/item index list]'), 3)

        # Build tokens representing already-patched script and confirm idempotency
        patched_tokens = [
            {'type': 3, 'text': '[db table name]'},
            {'type': 6, 'text': 'event_2007_upgradable_stone'},
            {'type': 3, 'text': '[event period]'},
            {'type': 6, 'text': mod.EXPECTED_PERIOD_START},
            {'type': 6, 'text': mod.EXPECTED_PERIOD_END},
            {'type': 3, 'text': '[/event period]'},
        ]
        for sid in (0, 1, 2):
            patched_tokens.extend([
                {'type': 3, 'text': '[upgrade base item index]'},
                {'type': 3, 'text': '[id]'},
                {'type': 0, 'value': sid},
                {'type': 3, 'text': '[item index list]'},
                *[{'type': 0, 'value': tid} for tid in range(50060800, 50060816)],
                {'type': 3, 'text': '[/item index list]'},
                {'type': 3, 'text': '[/upgrade base item index]'},
            ])
        _, res2 = mod.rebuild_ev500_evt_text(patched_tokens)
        self.assertFalse(res2['changed'])

    def test_patch_xui_and_idempotency(self) -> None:
        sample = (
            '<ROOT>\n'
            '<ItemControl ID="STR:material_item" ItemIndex="NUM:10316934" Pos="VECTOR:0,0" />\n'
            '<ItemControl ID="STR:spec_item" ItemIndex="NUM:50060817" />\n'
            '<ItemControl ID="STR:base_item" ItemIndex="NUM:10316935" Pos="VECTOR:1,1" />\n'
            '<ItemControl ID="STR:base_item_0" ItemIndex="NUM:10316945" />\n'
            '<ItemControl ID="STR:base_item_1" ItemIndex="NUM:10316946" />\n'
            '<ItemControl ID="STR:base_item_2" ItemIndex="NUM:10316947" />\n'
            '</ROOT>\n'
        )
        out, res = mod.patch_ev500_xui(sample)
        self.assertTrue(res['changed'])
        self.assertEqual(len(res['updated']), 5)
        self.assertIn('ID="STR:material_item" ItemIndex="NUM:50060799"', out)
        self.assertIn('ID="STR:base_item" ItemIndex="NUM:50060800"', out)
        self.assertIn('ID="STR:base_item_0" ItemIndex="NUM:50060800"', out)
        self.assertIn('ID="STR:base_item_1" ItemIndex="NUM:50060800"', out)
        self.assertIn('ID="STR:base_item_2" ItemIndex="NUM:50060800"', out)
        self.assertIn('ID="STR:spec_item" ItemIndex="NUM:50060817"', out)

        out2, res2 = mod.patch_ev500_xui(out)
        self.assertFalse(res2['changed'])
        self.assertEqual(out2, out)

    def test_patch_stackable_str_and_idempotency(self) -> None:
        lines = [
            'name_10334957>塞戒苏之切特伯恩杰纳穆特加吉\r\n',
            'name_10334958>塞戒苏之头伯恩杰纳穆特加吉\r\n',
            'name_10334959>第三根世界树树枝\r\n',
        ]
        for tid in range(50060800, 50060816):
            lines.append(
                f'explain_{tid}>测试文本\\n{mod.STALE_DATE_CLAUSE}\\n结尾\r\n'
            )
        sample = ''.join(lines)
        out, res = mod.patch_ev500_stackable_str(sample)
        self.assertTrue(res['changed'])
        self.assertEqual(len(res['updated_keys']), 19)
        self.assertIn('name_10334957>第一颗变化之魂石\r\n', out)
        self.assertIn('name_10334958>第二颗变化之魂石\r\n', out)
        self.assertIn('name_10334959>第三颗变化之魂石\r\n', out)
        self.assertNotIn('AUG 10、2021', out)
        self.assertIn(mod.CLEAN_DATE_CLAUSE, out)

        out2, res2 = mod.patch_ev500_stackable_str(out)
        self.assertFalse(res2['changed'])
        self.assertEqual(out2, out)


if __name__ == '__main__':
    unittest.main()
