# -*- coding: utf-8 -*-
"""Fix Royal Arad Pass / Blitz Pass character designation confirmation check and UI layout/text.

Root causes fixed:
1. `dstr.dat` index `0x9a43` (`39491`) held `'选择角色'`, while `string/ui.uv.str`
   (`aradpass_set_passchar_msg6`, `NewCharPass_SetPassChar`) instructed players
   to type `'指定角色'`. Aligning `dstr[39491]` -> `'指定角色'` makes typing `指定角色`
   enable the `确定` (`Ok`) button in both SetPassCharConfirm and Blitz Confirm.
2. `ui/aradpass/setpasscharconfirm.xui` kept the English `"Enter ["` X offset
   (`Pos="VECTOR:33, 0"`) on `<20::aradpass_set_passchar_msg6>`, causing yellow
   `指定角色` to overlap `请在下方输入[`. Adjusting it to `Pos="VECTOR:80, 0"`
   with `[              ]` eliminates the overlap completely.
3. Replaces awkward/mistranslated Chinese text in `string/ui.uv.str` for
   `aradpass_set_passchar_msg0..6` and `aradpass_sel_passchar_msg0..3`.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

TOOLS_DIR = Path(__file__).resolve().parent
ROOT = TOOLS_DIR.parent
sys.path[:0] = [str(TOOLS_DIR / 'atelier'), str(TOOLS_DIR)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402
import us100_dstr_ui as dstr_ui  # noqa: E402

SET_CONFIRM_XUI_ENTRY = 'ui/aradpass/setpasscharconfirm.xui'
BLITZ_SET_CONFIRM_XUI_ENTRY = 'live/event/kor/2022/0113_newcharacterpass/ui/setpasscharconfirm.xui'
UI_STR_ENTRY = 'string/ui.uv.str'
TARGET_ENTRIES = (SET_CONFIRM_XUI_ENTRY, BLITZ_SET_CONFIRM_XUI_ENTRY, UI_STR_ENTRY)

DSTR_TARGET_KEY = '39491'
DSTR_TARGET_VALUE = '指定角色'

BACKUP_DIR = ROOT / 'runtime' / 'aradpass-setchar-backup'
STAGE_DIR = ROOT / 'runtime' / 'aradpass-setchar-stage'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'

UI_STRING_PATCHES: dict[str, str] = {
    'aradpass_set_passchar_msg0': r'确定将该角色指定为皇家通行证角色吗？\n在完成指定前，\n可随时更换为其他角色。',
    'aradpass_set_passchar_msg1': r'注意！在下方输入“指定角色”并确认后，',
    'aradpass_set_passchar_msg2': r'该角色将成为您的皇家通行证角色。\n指定后仅可更换一次皇家通行证角色，\n且在通行证活动结束前无法删除该角色。',
    'aradpass_set_passchar_msg3': r'该角色将成为您的皇家通行证角色。\n更换次数已用尽，无法再次更改，\n且在通行证活动结束前无法删除该角色。',
    'aradpass_set_passchar_msg4': r'若确认将该角色指定为皇家通行证角色，',
    'aradpass_set_passchar_msg5': r'请在下方输入[              ]。',
    'aradpass_set_passchar_msg6': '指定角色',
    'aradpass_sel_passchar_msg0': r'将前往角色选择界面以指定\n皇家通行证角色。',
    'aradpass_sel_passchar_msg1': r'每个账号仅可指定一个通行证角色，\n指定后可更换一次。',
    'aradpass_sel_passchar_msg2': r'每个账号仅可更换一次通行证角色。\n更换角色将消耗唯一一次更换机会，\n并取消原角色的通行证加成效果。',
    'aradpass_sel_passchar_msg3': '确定前往角色选择界面吗？',
    'NewCharPassVer2_Passchar_msg0': r'确定将该角色指定为 %s 通行证角色吗？\n在完成指定前，\n可随时更换为其他角色。',
    'NewCharPassVer2_PassCharSet01': r'该角色将成为您的 %s 通行证角色。\n%s 通行证角色指定后无法更换，\n在通行证活动结束前无法删除，且无法变更转职。',
    'NewCharPassVer2_PassCharSet02': r'若确认将该角色指定为 %s 通行证角色，',
}

# Target layout adjustments on CNUIControlText controls in setpasscharconfirm.xui, keyed by message key substring.
XUI_TEXT_LAYOUT: dict[str, dict[str, str]] = {
    'aradpass_set_passchar_msg1': {'Pos': 'VECTOR:11, 55', 'Size': 'VECTOR:302, 14', 'stringLenth': 'NUM:302'},
    'aradpass_set_passchar_msg2': {'Pos': 'VECTOR:11, 71', 'Size': 'VECTOR:302, 50', 'stringLenth': 'NUM:302'},
    'aradpass_set_passchar_msg3': {'Pos': 'VECTOR:11, 71', 'Size': 'VECTOR:302, 50', 'stringLenth': 'NUM:302'},
    'aradpass_set_passchar_msg4': {'Pos': 'VECTOR:12, 125', 'Size': 'VECTOR:302, 14', 'stringLenth': 'NUM:302'},
    'aradpass_set_passchar_msg5': {'Pos': 'VECTOR:0, 15', 'Size': 'VECTOR:302, 14', 'stringLenth': 'NUM:302'},
    'aradpass_set_passchar_msg6': {'Pos': 'VECTOR:80, 0', 'Size': 'VECTOR:120, 14', 'stringLenth': 'NUM:120'},
}

BLITZ_XUI_TEXT_LAYOUT: dict[str, dict[str, str]] = {
    'aradpass_set_passchar_msg1': {'Pos': 'VECTOR:12, 57', 'Size': 'VECTOR:302, 14', 'stringLenth': 'NUM:302'},
    'NewCharPassVer2_PassCharSet01': {'Pos': 'VECTOR:12, 73', 'Size': 'VECTOR:302, 60', 'stringLenth': 'NUM:302'},
    'NewCharPassVer2_PassCharSet02': {'Pos': 'VECTOR:12, 138', 'Size': 'VECTOR:302, 14', 'stringLenth': 'NUM:302'},
    'aradpass_set_passchar_msg5': {'Pos': 'VECTOR:0, 15', 'Size': 'VECTOR:302, 14', 'stringLenth': 'NUM:302'},
    'aradpass_set_passchar_msg6': {'Pos': 'VECTOR:80, 0', 'Size': 'VECTOR:120, 14', 'stringLenth': 'NUM:120'},
}

_TEXT_TAG_RE = re.compile(r'<CNUIControlText\b[^>]*?>')


def patch_dstr_text(text: str) -> tuple[str, bool]:
    """Ensure dstr row `39491` (0x9a43) equals `'指定角色'` while preserving line endings."""
    pat = re.compile(rf'(?m)^({re.escape(DSTR_TARGET_KEY)}>)([^\r\n]*)(\r?)$')
    matches = list(pat.finditer(text))
    if len(matches) != 1:
        raise ValueError(f'expected exactly 1 row for dstr key {DSTR_TARGET_KEY}, got {len(matches)}')
    m = matches[0]
    if m.group(2) == DSTR_TARGET_VALUE:
        return text, False
    updated = text[:m.start()] + m.group(1) + DSTR_TARGET_VALUE + m.group(3) + text[m.end():]
    if updated.count('\r\n') != text.count('\r\n'):
        raise ValueError('dstr patch modified physical CRLF line count')
    return updated, True


def _set_attr(tag: str, attr: str, value: str) -> str:
    attr_re = re.compile(rf'(\b{re.escape(attr)}=")[^"]*(")')
    if not attr_re.search(tag):
        raise ValueError(f'control tag missing expected attribute {attr}: {tag}')
    return attr_re.sub(rf'\g<1>{value}\g<2>', tag, count=1)


def _patch_xui_layout_bytes(raw_xui: bytes, layout: dict[str, dict[str, str]], label: str) -> tuple[bytes, int]:
    """Fix layout widths and eliminate msg6 X-offset overlap in a pass confirmation XUI."""
    if raw_xui.startswith(b'\xff\xfe') or raw_xui.startswith(b'\xfe\xff'):
        raise ValueError(f'unexpected BOM in {label}')
    text = raw_xui.decode('utf-16-le')
    seen: set[str] = set()
    changed_count = 0

    def repl(match: re.Match[str]) -> str:
        nonlocal changed_count
        tag = match.group(0)
        matched_key = None
        for msg_key in layout:
            if f'&lt;20::{msg_key}&gt;' in tag or f'<20::{msg_key}>' in tag:
                matched_key = msg_key
                break
        if matched_key is None:
            return tag
        seen.add(matched_key)
        new_tag = tag
        for attr, val in layout[matched_key].items():
            new_tag = _set_attr(new_tag, attr, val)
        if new_tag != tag:
            changed_count += 1
        return new_tag

    patched_text = _TEXT_TAG_RE.sub(repl, text)
    expected = set(layout.keys())
    if seen != expected:
        raise ValueError(f'{label} missing expected controls: {sorted(expected - seen)}')
    has_nul_term = raw_xui.endswith(b'\x00\x00') and '\x00' not in text.rstrip('\x00')
    if changed_count == 0 and has_nul_term:
        return raw_xui, 0
    if changed_count == 0 and not has_nul_term:
        changed_count = len(expected)
    body = patched_text.rstrip('\x00') + '\x00'
    return body.encode('utf-16-le'), changed_count


def patch_setpasscharconfirm_xui_bytes(raw_xui: bytes) -> tuple[bytes, int]:
    """Fix layout widths and eliminate msg6 X-offset overlap in `setpasscharconfirm.xui`."""
    return _patch_xui_layout_bytes(raw_xui, XUI_TEXT_LAYOUT, 'setpasscharconfirm.xui')


def patch_blitz_setpasscharconfirm_xui_bytes(raw_xui: bytes) -> tuple[bytes, int]:
    """Fix layout widths and eliminate msg6 X-offset overlap in Blitz `setpasscharconfirm.xui`."""
    return _patch_xui_layout_bytes(raw_xui, BLITZ_XUI_TEXT_LAYOUT, '0113_newcharacterpass/ui/setpasscharconfirm.xui')


def render_uv_str_overlay(patches: dict[str, str]) -> str:
    lines: list[str] = []
    for k, v in sorted(patches.items()):
        if '>' in k or '\n' in k or '\r' in k:
            raise ValueError(f'invalid key: {k!r}')
        if '\n' in v or '\r' in v:
            raise ValueError(f'invalid value with raw newline for {k}: {v!r}')
        lines.append(f'{k}>{v}')
    return '\r\n'.join(lines) + '\r\n'


def parse_uv_str_utf16(raw: bytes) -> dict[str, str]:
    txt = raw.decode('utf-16-le').lstrip('\ufeff')
    kv: dict[str, str] = {}
    for line in txt.splitlines():
        if '>' in line:
            k, v = line.split('>', 1)
            if k:
                kv[k] = v
    return kv


def _extract_entries(inner_pvf: Path, out_dir: Path) -> dict[str, bytes]:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', ','.join(TARGET_ENTRIES),
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 提取失败：' + (res.stderr or res.stdout or '')[-600:])
    raws: dict[str, bytes] = {}
    for idx, entry in enumerate(TARGET_ENTRIES):
        bf = out_dir / f'{idx:02d}-{Path(entry).name}.bin'
        if not bf.is_file():
            raise FileNotFoundError(f'PVF 缺少条目：{entry}')
        raws[entry] = bf.read_bytes()
    return raws


def _backup_file(path: Path, digest_hex: str) -> None:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    target = BACKUP_DIR / f'{path.name}.{digest_hex[:16]}.bak'
    if not target.exists():
        core.file_copy(path, target)


def run_fix(*, apply: bool = False, stage_only: bool = False) -> dict:
    client_dir = core.pre.client_dir()
    if client_dir is None:
        raise FileNotFoundError('未找到 US100 客户端目录')
    exe_path = client_dir / 'DFO.exe'
    dstr_path = client_dir / 'dstr.dat'
    live_pvf = client_dir / 'Script.pvf'
    for req_file in (exe_path, dstr_path, live_pvf):
        if not req_file.is_file():
            raise FileNotFoundError(f'缺少客户端文件：{req_file}')

    # 1. Check & build dstr.dat update
    keys = dstr_ui.key_pair(exe_path)
    orig_dstr_bytes = dstr_path.read_bytes()
    dstr_before_sha = hashlib.sha256(orig_dstr_bytes).hexdigest()
    orig_dstr_text = dstr_ui.unpack(orig_dstr_bytes, keys).decode('utf-8')
    new_dstr_text, dstr_changed = patch_dstr_text(orig_dstr_text)
    new_dstr_bytes = orig_dstr_bytes
    if dstr_changed:
        new_dstr_bytes = dstr_ui.pack(new_dstr_text.encode('utf-8'), keys)
        rt_text = dstr_ui.unpack(new_dstr_bytes, keys).decode('utf-8')
        if rt_text != new_dstr_text or patch_dstr_text(rt_text)[1]:
            raise RuntimeError('dstr.dat 打包回读校验失败')

    # 2. Check & build Script.pvf update
    pvf_before_sha = core.digest(live_pvf)
    fp = lr.pvf_fingerprint(live_pvf)
    is_inner = bool(fp and fp.get('inner'))
    inner_source = live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp)

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        ext_dir = tmp / 'ext'
        ext_dir.mkdir()
        raws = _extract_entries(inner_source, ext_dir)

        orig_xui = raws[SET_CONFIRM_XUI_ENTRY]
        new_xui, xui_changed = patch_setpasscharconfirm_xui_bytes(orig_xui)

        orig_blitz_xui = raws[BLITZ_SET_CONFIRM_XUI_ENTRY]
        new_blitz_xui, blitz_xui_changed = patch_blitz_setpasscharconfirm_xui_bytes(orig_blitz_xui)

        orig_ui_str_raw = raws[UI_STR_ENTRY]
        orig_ui_str_kv = parse_uv_str_utf16(orig_ui_str_raw)
        missing_str = {k: v for k, v in UI_STRING_PATCHES.items() if orig_ui_str_kv.get(k) != v}
        bad_str_nul = not orig_ui_str_raw.endswith(b'\x00\x00\x00\x00')
        total_xui_changed = xui_changed + blitz_xui_changed
        pvf_changed = total_xui_changed > 0 or bool(missing_str) or bad_str_nul

        if not dstr_changed and not pvf_changed:
            return {
                'status': 'already_patched',
                'dstr_sha256': dstr_before_sha,
                'pvf_sha256': pvf_before_sha,
            }
        if not apply and not stage_only:
            return {
                'status': 'needs_patch',
                'dstr_changed': dstr_changed,
                'xui_controls_changed': total_xui_changed,
                'ui_strings_changed': sorted(missing_str.keys()),
                'dstr_sha256': dstr_before_sha,
                'pvf_sha256': pvf_before_sha,
            }

        pvf_after_sha = pvf_before_sha
        staged_pvf = STAGE_DIR / 'Script.pvf'
        if pvf_changed:
            merger = _ensure_merger_binary()
            layers = []
            # Normalize CRLF line endings cleanly when compiling XUI UTF-8 -> UTF-16LE
            if xui_changed > 0:
                xui_utf8 = new_xui.decode('utf-16-le').rstrip('\x00').replace('\r\r\n', '\r\n')
                xui_ov = tmp / '00-setpasscharconfirm.xui'
                xui_ov.write_bytes(xui_utf8.encode('utf-8'))
                layers.append({'path': SET_CONFIRM_XUI_ENTRY, 'source': str(xui_ov), 'mod_id': 'aradpass-setchar', 'priority': 0})

            if blitz_xui_changed > 0:
                blitz_utf8 = new_blitz_xui.decode('utf-16-le').rstrip('\x00').replace('\r\r\n', '\r\n')
                blitz_ov = tmp / '01-blitz-setpasscharconfirm.xui'
                blitz_ov.write_bytes(blitz_utf8.encode('utf-8'))
                layers.append({'path': BLITZ_SET_CONFIRM_XUI_ENTRY, 'source': str(blitz_ov), 'mod_id': 'aradpass-setchar', 'priority': 1})

            str_ov = tmp / '02-ui.uv.str'
            str_ov.write_bytes(render_uv_str_overlay(UI_STRING_PATCHES).encode('utf-8'))
            layers.append({'path': UI_STR_ENTRY, 'source': str(str_ov), 'mod_id': 'aradpass-setchar', 'priority': 2})

            plan_file = tmp / 'plan.json'
            plan_file.write_text(json.dumps({'layers': layers}, ensure_ascii=False), encoding='utf-8')
            merged_inner = tmp / 'merged.inner.pvf'

            env = dict(os.environ)
            env['GOGC'] = '10'
            res = subprocess.run(
                [str(merger), '-source', str(inner_source), '-plan', str(plan_file), '-output', str(merged_inner)],
                cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
                creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=600,
            )
            if res.returncode != 0:
                raise RuntimeError('pvfmerge 失败：' + (res.stderr or res.stdout or '')[-800:])

            # Strict post-merge verification
            vdir = tmp / 'verify'
            vdir.mkdir()
            v_raws = _extract_entries(merged_inner, vdir)
            v_xui = v_raws[SET_CONFIRM_XUI_ENTRY]
            if not v_xui.endswith(b'\x00\x00') or '\x00' in v_xui[:-2].decode('utf-16-le'):
                raise RuntimeError('合并后 setpasscharconfirm.xui UTF-16LE NUL 终止符异常')
            if patch_setpasscharconfirm_xui_bytes(v_xui)[1] != 0:
                raise RuntimeError('合并后 setpasscharconfirm.xui 校验仍有未更新项')

            v_blitz_xui = v_raws[BLITZ_SET_CONFIRM_XUI_ENTRY]
            if not v_blitz_xui.endswith(b'\x00\x00') or '\x00' in v_blitz_xui[:-2].decode('utf-16-le'):
                raise RuntimeError('合并后 blitz setpasscharconfirm.xui UTF-16LE NUL 终止符异常')
            if patch_blitz_setpasscharconfirm_xui_bytes(v_blitz_xui)[1] != 0:
                raise RuntimeError('合并后 blitz setpasscharconfirm.xui 校验仍有未更新项')

            v_str_raw = v_raws[UI_STR_ENTRY]
            if not v_str_raw.endswith(b'\x00\x00\x00\x00') or '\x00' in v_str_raw[:-4].decode('utf-16-le'):
                raise RuntimeError('合并后 string/ui.uv.str UTF-16LE NUL 终止符异常')
            v_kv = parse_uv_str_utf16(v_str_raw)
            if len(v_kv) < len(orig_ui_str_kv):
                raise RuntimeError(f'合并后 ui.uv.str 词条数异常减少：{len(v_kv)} < {len(orig_ui_str_kv)}')
            for k, expected_v in UI_STRING_PATCHES.items():
                if v_kv.get(k) != expected_v:
                    raise RuntimeError(f'合并后 ui.uv.str 校验失败 {k}: got={v_kv.get(k)!r}')

            if is_inner:
                core.file_copy(merged_inner, staged_pvf)
                pvf_after_sha = core.digest(staged_pvf)
            else:
                pvf_after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

        if dstr_changed:
            _backup_file(dstr_path, dstr_before_sha)
        if pvf_changed:
            _backup_file(live_pvf, pvf_before_sha)

        if stage_only or core.client_up():
            staged_dstr = STAGE_DIR / 'dstr.dat'
            if dstr_changed:
                staged_dstr.write_bytes(new_dstr_bytes)
            core.atomic(STAGE_MANIFEST, {
                'target_dstr': str(dstr_path),
                'staged_dstr': str(staged_dstr) if dstr_changed else None,
                'target_pvf': str(live_pvf),
                'staged_pvf': str(staged_pvf) if pvf_changed else None,
                'pvf_sha256': pvf_after_sha if pvf_changed else None,
            })
            return {
                'status': 'staged',
                'reason': 'DFO.exe is running' if core.client_up() else 'stage_only',
                'dstr_changed': dstr_changed,
                'xui_controls_changed': total_xui_changed,
                'ui_strings_changed': sorted(missing_str.keys()),
            }

        if dstr_changed:
            tmp_dstr = client_dir / 'dstr.dat.tmppatch'
            tmp_dstr.write_bytes(new_dstr_bytes)
            os.replace(tmp_dstr, dstr_path)
        dstr_after_sha = core.digest(dstr_path)

        if pvf_changed:
            core.file_copy(staged_pvf, live_pvf)
            staged_pvf.unlink(missing_ok=True)
            pvf_after_sha = core.digest(live_pvf)
        STAGE_MANIFEST.unlink(missing_ok=True)

        return {
            'status': 'applied',
            'dstr_changed': dstr_changed,
            'dstr_before_sha256': dstr_before_sha,
            'dstr_after_sha256': dstr_after_sha,
            'pvf_changed': pvf_changed,
            'pvf_before_sha256': pvf_before_sha,
            'pvf_after_sha256': pvf_after_sha,
            'xui_controls_changed': total_xui_changed,
            'ui_strings_changed': sorted(missing_str.keys()),
        }


def main() -> int:
    ap = argparse.ArgumentParser(description='Fix Arad Pass character designation check and UI text/layout')
    ap.add_argument('--apply', action='store_true', help='Apply patch to live dstr.dat and Script.pvf (or stage if DFO.exe is running)')
    ap.add_argument('--stage-only', action='store_true', help='Stage artifacts without writing live files')
    args = ap.parse_args()
    do_apply = args.apply or not args.stage_only
    # Default to applying when invoked directly without flags unless --stage-only is passed
    result = run_fix(apply=do_apply, stage_only=args.stage_only)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
