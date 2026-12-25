# -*- coding: utf-8 -*-
import struct
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path[:0] = [str(ROOT / 'tools')]

import fix_seria_event_npcs as mod  # noqa: E402


class TestFixSeriaEventNPCs(unittest.TestCase):
    def test_patch_gate_seria_map_inserts_npcs_idempotently(self):
        tokens = [
            {'type': 3, 'value': 38418376, 'text': '[NPC]'},
            {'type': 0, 'value': 2},
            {'type': 6, 'value': 146359016, 'text': '[right]'},
            {'type': 0, 'value': 555},
            {'type': 0, 'value': 146},
            {'type': 0, 'value': 0},
            {'type': 0, 'value': 20673},
            {'type': 6, 'value': 146355922, 'text': '[left]'},
            {'type': 0, 'value': 340},
            {'type': 0, 'value': 0},
            {'type': 0, 'value': 0},
            {'type': 0, 'value': 22},
            {'type': 6, 'value': 146359016, 'text': '[right]'},
            {'type': 0, 'value': 367},
            {'type': 0, 'value': 200},
            {'type': 0, 'value': 0},
            {'type': 3, 'value': 43304144, 'text': '[/NPC]'},
        ]
        raw = b''.join(struct.pack('<Bi', t['type'], t['value']) for t in tokens)
        patched, changed = mod.patch_gate_seria_map_bytes(raw, tokens)
        self.assertEqual(changed, [22, 100000827, 500000169, 100000592, 100001505, 100001526])
        self.assertEqual(len(patched), len(raw) + 5 * 25)
        # Verify NPC 22 relocated in-place to (350, 185)
        self.assertEqual(struct.unpack_from('<Bi', patched, 13 * 5), (0, 350))
        self.assertEqual(struct.unpack_from('<Bi', patched, 14 * 5), (0, 185))
        # Verify [/NPC] remains at the tail
        self.assertEqual(patched[-5:], struct.pack('<Bi', 3, 43304144))

        # Decode back into tokens and verify idempotency
        toks2 = []
        for off in range(0, len(patched), 5):
            tt, val = struct.unpack_from('<Bi', patched, off)
            t = {'type': tt, 'value': val}
            if val == 38418376:
                t['text'] = '[NPC]'
            elif val == 43304144:
                t['text'] = '[/NPC]'
            elif val == 146359016:
                t['text'] = '[right]'
            elif val == 146355922:
                t['text'] = '[left]'
            toks2.append(t)
        patched2, changed2 = mod.patch_gate_seria_map_bytes(patched, toks2)
        self.assertEqual(changed2, [])
        self.assertEqual(patched2, patched)

    def test_patch_dnl_tutorial_cos(self):
        orig = ('\r\n[intro npc index] 100001488\r\n[intro npc pos]\t279 219 \r\n').encode('utf-16-le') + b'\x00\x00'
        patched, changed = mod.patch_dnl_tutorial_cos(orig)
        self.assertTrue(changed)
        self.assertTrue(patched.endswith(b'\x00\x00'))
        self.assertIn('[intro npc pos]\t225 225 \r\n', patched[:-2].decode('utf-16-le'))
        patched2, changed2 = mod.patch_dnl_tutorial_cos(patched)
        self.assertFalse(changed2)
        self.assertEqual(patched2, patched)

    def test_patch_himan_npc_visible_event(self):
        tokens = [
            {'type': 3, 'value': 174592612, 'text': '[default npc visible]'},
            {'type': 0, 'value': 0},
            {'type': 3, 'value': 174592570, 'text': '[open visible event]'},
            {'type': 0, 'value': 426},
        ]
        raw = b''.join(struct.pack('<Bi', t['type'], t['value']) for t in tokens)
        patched, changed = mod.patch_himan_npc_visible_event(raw, tokens)
        self.assertTrue(changed)
        tt, val = struct.unpack_from('<Bi', patched, 15)
        self.assertEqual((tt, val), (0, 614))

        tokens[3]['value'] = 614
        patched2, changed2 = mod.patch_himan_npc_visible_event(patched, tokens)
        self.assertFalse(changed2)
        self.assertEqual(patched2, patched)

    def test_etc_string_patches_popup_menu_640(self):
        self.assertIn(mod.ETC_STR_ENTRY, mod.TARGET_ENTRIES)
        self.assertEqual(mod.ETC_STRING_PATCHES.get('popup_menu_640'), '闪电动员准备')
        overlay = mod.render_uv_str_overlay(mod.ETC_STRING_PATCHES)
        raw = overlay.encode('utf-16-le') + b'\x00\x00\x00\x00'
        parsed = mod.parse_uv_str_utf16(raw)
        self.assertEqual(parsed, mod.ETC_STRING_PATCHES)

    def test_ui_string_patches_common_event_00(self):
        self.assertIn(mod.UI_STR_ENTRY, mod.TARGET_ENTRIES)
        self.assertEqual(mod.UI_STRING_PATCHES.get('common_event_00'), '额外')
        overlay = mod.render_uv_str_overlay(mod.UI_STRING_PATCHES)
        raw = overlay.encode('utf-16-le') + b'\x00\x00\x00\x00'
        parsed = mod.parse_uv_str_utf16(raw)
        self.assertEqual(parsed, mod.UI_STRING_PATCHES)


if __name__ == '__main__':
    unittest.main()
