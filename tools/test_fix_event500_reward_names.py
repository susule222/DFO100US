import re
import unittest

from fix_event500_reward_names import OLD_PREVIEW_IDS, SERVER_REWARDS, item_names, patch_xui, server_rewards


def fixture() -> str:
    rows = ['<?xml version="1.0" encoding="UTF-8" ?>', '<ROOT>']
    for idx, item in enumerate(OLD_PREVIEW_IDS):
        button = f'<CNButton ID="STR:spec_btn_{idx}" />'
        rows.append(f'<IControl ID="STR:spec_{idx}">{button if idx >= 3 else ""}'
                    f'<ItemControl ItemIndex="NUM:{item}" '
                    'StackNumber="NUM:1" IsVisibleStackNumber="BOOL:false" '
                    'IsToolTipVisible="BOOL:true" IsNameVisible="BOOL:false" />'
                    f'{button if idx < 3 else ""}</IControl>')
    rows.extend(['<ItemControl ID="STR:repeat_reward_0" ItemIndex="NUM:10335748" />', '</ROOT>'])
    return '\r\r\n'.join(rows) + '\r\r\n\0\0'


class Event500RewardPreviews(unittest.TestCase):
    def test_rewrite_only_six_reward_controls(self):
        rewards = server_rewards(SERVER_REWARDS.read_text(encoding='utf-8'))
        self.assertEqual(rewards, [(50060817, n) for n in (1, 2, 4, 6, 8)] + [(50060819, 1)])
        before = fixture().encode('utf-16-le')
        after = patch_xui(before, rewards)
        self.assertEqual(patch_xui(after, rewards), after)
        def mask(data):
            return re.sub(r'(<IControl ID="STR:spec_\d+">(?:<CNButton[^>]+>)?<ItemControl )[^>]+', r'\1*',
                          data.decode('utf-16-le'))
        self.assertEqual(mask(before), mask(after))
        self.assertTrue(after.endswith(b'\0\0\0\0'))
        self.assertEqual(after.decode('utf-16-le').count('IsVisibleStackNumber="BOOL:true"'), 4)

    def test_baseline_drift_stops(self):
        src = fixture().replace('ItemIndex="NUM:10335749"', 'ItemIndex="NUM:9999"')
        rewards = server_rewards(SERVER_REWARDS.read_text(encoding='utf-8'))
        with self.assertRaisesRegex(ValueError, 'slot|preview 4'):
            patch_xui(src.encode('utf-16-le'), rewards)

    def test_no_name_alias_or_duplicate(self):
        raw = 'name_10335748>\r\nname_50060817>挑战者灵魂\r\n\0'.encode('utf-16-le')
        self.assertEqual(item_names(raw, {10335748, 50060817}), {10335748: '', 50060817: '挑战者灵魂'})
        with self.assertRaises(ValueError):
            item_names(raw, {77})
        with self.assertRaises(ValueError):
            item_names(raw * 2, {50060817})


if __name__ == '__main__':
    unittest.main()
