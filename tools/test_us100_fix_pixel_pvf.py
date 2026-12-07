import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_fix_pixel_pvf as fix  # noqa: E402


def _cell(tok_type: int, value: int) -> bytes:
    return bytes([tok_type]) + int(value).to_bytes(4, 'little', signed=True)


class TestFixPixelPVF(unittest.TestCase):
    def test_strip_do_not_init_and_update_period_idempotent(self):
        c_period = _cell(3, 312968762)
        c_old_start = _cell(6, 318767238)
        c_old_end = _cell(6, 211064428)
        c_do_not_init = _cell(3, 318767278)
        c_def_gold = _cell(3, 317097972)
        c_500 = _cell(0, 500)

        c_new_start = _cell(6, 322620848)
        c_new_end = _cell(6, 322620888)

        raw = b''.join([c_period, c_old_start, c_old_end, c_do_not_init, c_def_gold, c_500])
        tokens = [
            {'type': 3, 'text': '[event period]'},
            {'type': 6, 'text': '2022-05-17 09:00:00'},
            {'type': 6, 'text': '2022-06-28 09:00:00'},
            {'type': 3, 'text': '[do not initialize client]'},
            {'type': 3, 'text': '[default gold]'},
            {'type': 0, 'value': 500},
        ]

        patched, info = fix.patch_legendofbits_evt(raw, tokens, period_cells=(c_new_start, c_new_end))
        self.assertEqual(info['removed_do_not_init'], 1)
        self.assertEqual(info['period_cells_updated'], 2)
        self.assertEqual(info['orig_len'], 30)
        self.assertEqual(info['patched_len'], 25)
        self.assertEqual(
            patched,
            b''.join([c_period, c_new_start, c_new_end, c_def_gold, c_500]),
        )

        # Second pass must be an exact no-op.
        tokens2 = [
            {'type': 3, 'text': '[event period]'},
            {'type': 6, 'text': '2026-12-01 08:00:00'},
            {'type': 6, 'text': '2027-01-05 08:00:00'},
            {'type': 3, 'text': '[default gold]'},
            {'type': 0, 'value': 500},
        ]
        patched2, info2 = fix.patch_legendofbits_evt(patched, tokens2, period_cells=(c_new_start, c_new_end))
        self.assertEqual(patched2, patched)
        self.assertEqual(info2['removed_do_not_init'], 0)
        self.assertEqual(info2['period_cells_updated'], 0)

    def test_rejects_malformed_lengths(self):
        with self.assertRaises(ValueError):
            fix.patch_legendofbits_evt(b'\x03\x00\x00\x00', [])
        with self.assertRaises(ValueError):
            fix.patch_legendofbits_evt(_cell(3, 1), [{'type': 3, 'text': '[default gold]'}, {'type': 0, 'value': 1}])


if __name__ == '__main__':
    unittest.main()
