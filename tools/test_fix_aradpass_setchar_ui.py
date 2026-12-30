# -*- coding: utf-8 -*-
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import fix_aradpass_setchar_ui as mod


SAMPLE_XUI = (
    '<?xml version="1.0" encoding="UTF-8" ?>\r\n'
    '<ROOT ScriptVer="1.0">\r\n'
    '    <CONTROL>\r\n'
    '        <CNUIControlText IsMouseEventIgnored="BOOL:false" Pos="VECTOR:11, 51" Size="VECTOR:275, 11" TextColor="COLOR:255, 0, 0" lineNum="NUM:5" string="STR:&lt;20::aradpass_set_passchar_msg1&gt;" stringLenth="NUM:275" />\r\n'
    '        <CNUIControlText IsMouseEventIgnored="BOOL:false" Pos="VECTOR:12, 122" Size="VECTOR:275, 12" TextColor="COLOR:255, 255, 255" string="STR:&lt;20::aradpass_set_passchar_msg4&gt;" stringLenth="NUM:275">\r\n'
    '            <CNUIControlText IsMouseEventIgnored="BOOL:false" Pos="VECTOR:0, 13" Size="VECTOR:275, 12" TextColor="COLOR:255, 255, 255" string="STR:&lt;20::aradpass_set_passchar_msg5&gt;" stringLenth="NUM:275">\r\n'
    '                <CNUIControlText IsMouseEventIgnored="BOOL:false" Pos="VECTOR:33, 0" Size="VECTOR:275, 12" TextColor="COLOR:255, 255, 0" string="STR:&lt;20::aradpass_set_passchar_msg6&gt;" stringLenth="NUM:275" />\r\n'
    '            </CNUIControlText>\r\n'
    '        </CNUIControlText>\r\n'
    '        <CNUIControlText ID="STR:SetChar" IsMouseEventIgnored="BOOL:false" Pos="VECTOR:11, 65" Size="VECTOR:275, 62" TextColor="COLOR:255, 0, 0" lineNum="NUM:5" string="STR:&lt;20::aradpass_set_passchar_msg2&gt;" stringLenth="NUM:275" />\r\n'
    '        <CNUIControlText ID="STR:ResetChar" IsMouseEventIgnored="BOOL:false" Pos="VECTOR:11, 65" Size="VECTOR:275, 62" TextColor="COLOR:255, 0, 0" lineNum="NUM:5" string="STR:&lt;20::aradpass_set_passchar_msg3&gt;" stringLenth="NUM:275" />\r\n'
    '    </CONTROL>\r\n'
    '</ROOT>\r\n'
    '\x00'
).encode('utf-16-le')


SAMPLE_BLITZ_XUI = (
    '<?xml version="1.0" encoding="UTF-8" ?>\r\n'
    '<ROOT ScriptVer="1.0">\r\n'
    '    <CONTROL>\r\n'
    '        <CNUIControlText ID="STR:inputPassName0" IsMouseEventIgnored="BOOL:false" Pos="VECTOR:13, 6" Size="VECTOR:302, 55" TextColor="COLOR:255, 255, 255" lineNum="NUM:4" sortType="NUM:1" string="STR:&lt;20::NewCharPassVer2_Passchar_msg0&gt;" stringLenth="NUM:302" />\r\n'
    '        <CNUIControlText IsMouseEventIgnored="BOOL:false" Pos="VECTOR:12, 57" Size="VECTOR:275, 11" TextColor="COLOR:255, 0, 0" lineNum="NUM:5" string="STR:&lt;20::aradpass_set_passchar_msg1&gt;" stringLenth="NUM:275" />\r\n'
    '        <CNUIControlText ID="STR:inputPassName1" IsMouseEventIgnored="BOOL:false" Pos="VECTOR:12, 140" Size="VECTOR:275, 12" TextColor="COLOR:255, 255, 255" string="STR:&lt;20::NewCharPassVer2_PassCharSet02&gt;" stringLenth="NUM:275">\r\n'
    '            <CNUIControlText IsMouseEventIgnored="BOOL:false" Pos="VECTOR:0, 13" Size="VECTOR:275, 12" TextColor="COLOR:255, 255, 255" string="STR:&lt;20::aradpass_set_passchar_msg5&gt;" stringLenth="NUM:275">\r\n'
    '                <CNUIControlText IsMouseEventIgnored="BOOL:false" Pos="VECTOR:33, 0" Size="VECTOR:275, 12" TextColor="COLOR:255, 255, 0" string="STR:&lt;20::aradpass_set_passchar_msg6&gt;" stringLenth="NUM:275" />\r\n'
    '            </CNUIControlText>\r\n'
    '        </CNUIControlText>\r\n'
    '        <CNUIControlText ID="STR:SetChar" IsMouseEventIgnored="BOOL:false" Pos="VECTOR:11, 70" Size="VECTOR:275, 62" TextColor="COLOR:255, 0, 0" lineNum="NUM:5" string="STR:&lt;20::NewCharPassVer2_PassCharSet01&gt;" stringLenth="NUM:275" />\r\n'
    '    </CONTROL>\r\n'
    '</ROOT>\r\n'
    '\x00'
).encode('utf-16-le')


class TestFixAradPassSetCharUI(unittest.TestCase):
    def test_patch_dstr_text_replaces_row_39491_idempotently(self):
        src = '39490>通行券角色\r\n39491>选择角色\r\n39492>其他\r\n'
        patched, changed = mod.patch_dstr_text(src)
        self.assertTrue(changed)
        self.assertEqual(patched, '39490>通行券角色\r\n39491>指定角色\r\n39492>其他\r\n')
        self.assertEqual(patched.count('\r\n'), src.count('\r\n'))

        patched2, changed2 = mod.patch_dstr_text(patched)
        self.assertFalse(changed2)
        self.assertEqual(patched2, patched)

    def test_patch_xui_fixes_msg6_overlap_and_is_idempotent(self):
        patched, count = mod.patch_setpasscharconfirm_xui_bytes(SAMPLE_XUI)
        self.assertEqual(count, 6)
        self.assertTrue(patched.endswith(b'\x00\x00'))
        txt = patched.decode('utf-16-le').rstrip('\x00')
        self.assertIn('Pos="VECTOR:80, 0"', txt)
        self.assertIn('aradpass_set_passchar_msg6', txt)
        self.assertNotIn('Pos="VECTOR:33, 0"', txt)

        patched2, count2 = mod.patch_setpasscharconfirm_xui_bytes(patched)
        self.assertEqual(count2, 0)
        self.assertEqual(patched2, patched)

    def test_patch_blitz_xui_fixes_msg6_overlap_and_is_idempotent(self):
        patched, count = mod.patch_blitz_setpasscharconfirm_xui_bytes(SAMPLE_BLITZ_XUI)
        self.assertEqual(count, 5)
        self.assertTrue(patched.endswith(b'\x00\x00'))
        txt = patched.decode('utf-16-le').rstrip('\x00')
        self.assertIn('Pos="VECTOR:80, 0"', txt)
        self.assertIn('NewCharPassVer2_PassCharSet01', txt)
        self.assertNotIn('Pos="VECTOR:33, 0"', txt)

        patched2, count2 = mod.patch_blitz_setpasscharconfirm_xui_bytes(patched)
        self.assertEqual(count2, 0)
        self.assertEqual(patched2, patched)

    def test_uv_str_overlay_valid_and_clean(self):
        ov = mod.render_uv_str_overlay(mod.UI_STRING_PATCHES)
        raw = (ov + '\x00').encode('utf-16-le')
        kv = mod.parse_uv_str_utf16(raw)
        self.assertEqual(kv['aradpass_set_passchar_msg6'], '指定角色')
        self.assertEqual(kv['aradpass_sel_passchar_msg3'], '确定前往角色选择界面吗？')
        self.assertIn('NewCharPassVer2_Passchar_msg0', kv)
        self.assertIn('NewCharPassVer2_PassCharSet01', kv)
        self.assertIn('NewCharPassVer2_PassCharSet02', kv)
        self.assertEqual(len(kv), len(mod.UI_STRING_PATCHES))


if __name__ == '__main__':
    unittest.main()
