# -*- coding: utf-8 -*-
import sys
from pathlib import Path
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_fix_arena_swindler_pvf as mod


class TestSwindlerNamePatch(unittest.TestCase):
    def test_names_count_unique_ascii(self):
        self.assertEqual(len(mod.SWINDLER_NAMES), 100)
        self.assertEqual(len(set(mod.SWINDLER_NAMES)), 100)
        for name in mod.SWINDLER_NAMES:
            self.assertTrue(name.isascii())
            self.assertTrue(2 <= len(name) <= 16)

    def test_overlay_lines(self):
        lines = mod.render_swindler_str_overlay().strip().splitlines()
        self.assertEqual(len(lines), 100)
        self.assertTrue(lines[0].startswith('SwindlerApcInfo0>'))
        self.assertTrue(lines[93].startswith('SwindlerApcInfo93>'))
        self.assertNotEqual(lines[93].split('>', 1)[1], '?')
        self.assertTrue(lines[99].startswith('SwindlerApcInfo99>'))


if __name__ == '__main__':
    unittest.main()
