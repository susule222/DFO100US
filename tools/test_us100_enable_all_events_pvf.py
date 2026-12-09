import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_enable_all_events_pvf as patcher  # noqa: E402


def _cell(tok_type: int, value: int) -> bytes:
    return bytes([tok_type]) + int(value).to_bytes(4, 'little', signed=True)


class TestEnableAllEventsPVF(unittest.TestCase):
    def test_event_period_and_countdown_idempotent(self):
        c_period = _cell(3, 100)
        c_old_start = _cell(6, 200)
        c_old_end = _cell(6, 201)
        c_countdown = _cell(3, 101)
        c_other_tag = _cell(3, 102)
        c_num = _cell(0, 42)

        c_new_start = _cell(6, 322620848)
        c_new_end = _cell(6, 322620888)

        raw = b''.join([c_period, c_old_start, c_old_end, c_countdown, c_old_end, c_other_tag, c_num])
        tokens = [
            {'type': 3, 'text': '[event period]'},
            {'type': 6, 'text': '2022-02-10 06:00:00'},
            {'type': 6, 'text': '2022-03-17 06:00:00'},
            {'type': 3, 'text': '[count down target time]'},
            {'type': 6, 'text': '2022-03-17 06:00:00'},
            {'type': 3, 'text': '[daily reset time]'},
            {'type': 0, 'value': 42},
        ]

        patched, info = patcher.patch_evt_dates(raw, tokens, (c_new_start, c_new_end))
        self.assertEqual(info['matched_tags'], 2)
        self.assertEqual(info['cells_updated'], 3)
        self.assertEqual(
            patched,
            b''.join([c_period, c_new_start, c_new_end, c_countdown, c_new_end, c_other_tag, c_num]),
        )

        # Second pass must be an exact no-op.
        tokens2 = [
            {'type': 3, 'text': '[event period]'},
            {'type': 6, 'text': patcher.EXPECTED_PERIOD_START},
            {'type': 6, 'text': patcher.EXPECTED_PERIOD_END},
            {'type': 3, 'text': '[count down target time]'},
            {'type': 6, 'text': patcher.EXPECTED_PERIOD_END},
            {'type': 3, 'text': '[daily reset time]'},
            {'type': 0, 'value': 42},
        ]
        patched2, info2 = patcher.patch_evt_dates(patched, tokens2, (c_new_start, c_new_end))
        self.assertEqual(patched2, patched)
        self.assertEqual(info2['cells_updated'], 0)

    def test_control_panel_dates(self):
        c_cp = _cell(3, 300)
        c_id = _cell(6, 3704)
        c_old_s = _cell(6, 301)
        c_old_e = _cell(6, 302)
        c_cp_end = _cell(3, 303)

        c_new_s = _cell(6, 322620848)
        c_new_e = _cell(6, 322620888)

        raw = b''.join([c_cp, c_id, c_old_s, c_old_e, c_cp_end])
        tokens = [
            {'type': 3, 'text': '[control panel]'},
            {'type': 6, 'value': 3704},
            {'type': 6, 'text': '2022-04-19 00:00:00'},
            {'type': 6, 'text': '2022-06-14 09:00:00'},
            {'type': 3, 'text': '[/control panel]'},
        ]

        patched, info = patcher.patch_evt_dates(raw, tokens, (c_new_s, c_new_e))
        self.assertEqual(info['matched_tags'], 1)
        self.assertEqual(info['cells_updated'], 2)
        self.assertEqual(patched, b''.join([c_cp, c_id, c_new_s, c_new_e, c_cp_end]))

    def test_rejects_bad_inputs(self):
        with self.assertRaises(ValueError):
            patcher.patch_evt_dates(b'\x03\x00\x00', [], (_cell(6, 1), _cell(6, 2)))
        with self.assertRaises(ValueError):
            patcher.patch_evt_dates(_cell(3, 1), [{'type': 3, 'text': '[event period]'}], (_cell(0, 1), _cell(6, 2)))


if __name__ == '__main__':
    unittest.main()
