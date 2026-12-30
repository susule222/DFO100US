# -*- coding: utf-8 -*-
from __future__ import annotations

from pathlib import Path
import struct
import sys
import unittest

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import fix_ev802_pass_exp_pvf as mod  # noqa: E402


def _make_cell(cell_type: int, value: int) -> bytes:
    return struct.pack('<BI', cell_type, value)


def _sample_stream(include_univ_tag: bool = True) -> tuple[bytes, list[dict]]:
    cells: list[tuple[bytes, dict]] = [
        (_make_cell(3, 1), {'type': 3, 'value': 1, 'text': '[control panel]'}),
        (_make_cell(6, 2), {'type': 6, 'value': 2, 'text': ''}),
        (_make_cell(6, 3), {'type': 6, 'value': 3, 'text': mod.EXPECTED_PERIOD_START}),
        (_make_cell(6, 4), {'type': 6, 'value': 4, 'text': mod.EXPECTED_PERIOD_END}),
        (_make_cell(3, 5), {'type': 3, 'value': 5, 'text': '[/control panel]'}),
    ]
    if include_univ_tag:
        cells.append((
            _make_cell(3, 0x1309f910),
            {'type': 3, 'value': 0x1309f910, 'text': mod.UNIV_TAG},
        ))
    cells.append((_make_cell(3, 6), {'type': 3, 'value': 6, 'text': '[pass level info]'}))

    xp_by_level = [
        0, 300, 600, 900, 1200, 1600, 2000, 2400, 2800, 3200,
        3600, 4000, 4400, 4800, 5200, 5700, 6200, 6700, 7200, 7700,
        8300, 8900, 9500, 10100, 10700, 11300, 11900, 12500, 13100, 13700,
        14400, 15100, 15800, 16500, 17200, 17900, 18600, 19300, 20000, 20700,
    ]
    for lv, xp in enumerate(xp_by_level, start=1):
        cells.append((_make_cell(0, lv), {'type': 0, 'value': lv}))
        cells.append((_make_cell(0, xp), {'type': 0, 'value': xp}))

    cells.append((_make_cell(3, 7), {'type': 3, 'value': 7, 'text': '[/pass level info]'}))
    raw = b''.join(c for c, _ in cells)
    tokens = [t for _, t in cells]
    return raw, tokens


class FixEv802PassExpPvfTest(unittest.TestCase):
    def test_strip_univ_pass_tag_removes_only_tag_cell(self):
        raw, tokens = _sample_stream(include_univ_tag=True)
        patched, summary = mod.strip_univ_pass_tag(raw, tokens)

        self.assertEqual(summary['removed_count'], 1)
        self.assertEqual(summary['removed_indices'], [5])
        self.assertEqual(summary['orig_len'] - summary['new_len'], 5)
        self.assertEqual(summary['lv22_xp'], 8900)
        self.assertEqual(summary['lv23_xp'], 9500)
        self.assertEqual(summary['lv40_xp'], 20700)

        expected_raw, expected_tokens = _sample_stream(include_univ_tag=False)
        self.assertEqual(patched, expected_raw)
        mod._verify_patched_tokens(expected_tokens)

    def test_strip_univ_pass_tag_is_idempotent(self):
        raw, tokens = _sample_stream(include_univ_tag=False)
        patched, summary = mod.strip_univ_pass_tag(raw, tokens)

        self.assertEqual(summary['removed_count'], 0)
        self.assertEqual(summary['removed_indices'], [])
        self.assertEqual(patched, raw)

    def test_verify_rejects_univ_tag_or_incomplete_levels(self):
        _, with_tag = _sample_stream(include_univ_tag=True)
        with self.assertRaises(RuntimeError):
            mod._verify_patched_tokens(with_tag)

        _, no_tag = _sample_stream(include_univ_tag=False)
        truncated = no_tag[: -5] + [no_tag[-1]]
        with self.assertRaises(ValueError):
            mod._verify_patched_tokens(truncated)

    def test_invalid_lengths_and_token_mismatches_raise(self):
        raw, tokens = _sample_stream(include_univ_tag=True)
        with self.assertRaises(ValueError):
            mod.strip_univ_pass_tag(raw[:-1], tokens)
        with self.assertRaises(ValueError):
            mod.strip_univ_pass_tag(raw, tokens[:-1])


if __name__ == '__main__':
    unittest.main()
