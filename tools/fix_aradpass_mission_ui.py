# -*- coding: utf-8 -*-
"""Restore & align Arad Pass Mission Tab (Normal & Season) layout and Mileage EXP text.

Root causes fixed:
1. `live/event/kor/2022/1103_newaradpass/aradpass.xui` (`MissionBG` Size="VECTOR:563, 248")
   places 7 x 34px mission rows (`MissionType0..6` at y=16,50,84,118,152,186,220 with
   `missionCover0..6` at x=6..557, y=6..243), while stock `aradpass.img` frame 29 was still
   the older Season 6/7 559x244 sprite carrying an obsolete 24px column-header bar (y=0..23)
   and 6 x 36px stripes. Rebuilding frame 29 in-place as 563x248 with 7 x 34px alternating
   bands eliminates all row/header misalignment in both Normal and Season Mission tabs.
2. Normalizes `MissionExpImage0..6` Y offset to `Pos="VECTOR:331, 0"` (rows 5 and 6 had `-1`).
3. Cleans up awkward Mileage EXP purchase text in `string/ui.uv.str` and `dstr.dat`
   (keys `39482`, `39483`, `66370`).
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

from PIL import Image, ImageDraw

TOOLS_DIR = Path(__file__).resolve().parent
ROOT = TOOLS_DIR.parent
sys.path[:0] = [str(TOOLS_DIR / 'atelier'), str(TOOLS_DIR)]

import core  # noqa: E402
import fix_aradpass_mission_redx as redx  # noqa: E402
import fix_aradpass_setchar_ui as setchar  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402
import us100_dstr_ui as dstr_ui  # noqa: E402
from sprites import KEY  # noqa: E402

STOCK_NPK_NAME = redx.STOCK_NPK_NAME
STOCK_IMG_KEY = redx.STOCK_IMG_KEY
ARADPASS_XUI_ENTRY = redx.ARADPASS_XUI_ENTRY
UI_STR_ENTRY = setchar.UI_STR_ENTRY
TARGET_ENTRIES = (ARADPASS_XUI_ENTRY, UI_STR_ENTRY)

MISSION_BG_FRAME_INDEX = 29
MISSION_BG_W = 563
MISSION_BG_H = 248
ROW_X0 = 6
ROW_W = 552
ROW_X1 = ROW_X0 + ROW_W - 1  # 557
ROW_Y0 = 6
ROW_H = 34
ROW_COUNT = 7

# Native Season 11 MissionBG palette (sampled verbatim from stock frame 29)
BORDER_EDGE = (39, 28, 23, 179)
BORDER_CORNER = (39, 28, 23, 105)
DARK_EVEN_FILL = (0, 0, 0, 179)
STRIPE_ODD_FILL = (14, 14, 14, 182)
ROW_DIVIDER_FILL = (32, 26, 20, 160)

DSTR_PATCHES: dict[str, str] = {
    '39482': '最多可购买 %s 通行券经验值',
    '39483': r'购买通行券经验值 %d 次\n将消耗 %s 积分。\n确定要购买吗？',
    '66370': '积分不足，无法购买。',
}

UI_STRING_PATCHES: dict[str, str] = {
    'aradpass_mission_mileage_exp_info': '可用积分购买等同于之前未完成的普通任务所提供的通行券经验值。',
    'aradpass_mission_buy_pass_exp_info': r'购买1次\n将消耗25积分\n获得100点通行券经验值。\n请输入购买次数。',
}

BACKUP_DIR = ROOT / 'runtime' / 'aradpass-mission-ui-backup'
STAGE_DIR = ROOT / 'runtime' / 'aradpass-mission-ui-stage'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'

_EXP_IMG_RE = re.compile(r'<CNUIControlImage\b[^>]*?>')
_EXP_ID_RE = re.compile(r'\bID="STR:(MissionExpImage([0-6]))"')
_POS_ATTR_RE = re.compile(r'(\bPos=")[^"]*(")')


def build_mission_bg_rgba() -> bytes:
    """Build the clean 563x248 MissionBG sprite aligned with 7 x 34px Season 11 rows."""
    im = Image.new('RGBA', (MISSION_BG_W, MISSION_BG_H), DARK_EVEN_FILL)
    draw = ImageDraw.Draw(im)

    # Outer 1px border (native frame 29 warm brown rim with softened corner pixels).
    draw.rectangle((0, 0, MISSION_BG_W - 1, MISSION_BG_H - 1), outline=BORDER_EDGE)
    for cx, cy in (
        (0, 0),
        (MISSION_BG_W - 1, 0),
        (0, MISSION_BG_H - 1),
        (MISSION_BG_W - 1, MISSION_BG_H - 1),
    ):
        im.putpixel((cx, cy), BORDER_CORNER)

    # 7 alternating 34px mission rows (x=6..557, y=6..243), no obsolete top header bar.
    for row in range(ROW_COUNT):
        y_top = ROW_Y0 + row * ROW_H
        y_bot = y_top + ROW_H - 1
        fill = DARK_EVEN_FILL if (row % 2 == 0) else STRIPE_ODD_FILL
        draw.rectangle((ROW_X0, y_top, ROW_X1, y_bot), fill=fill)
        if row < ROW_COUNT - 1:
            draw.line((ROW_X0, y_bot, ROW_X1, y_bot), fill=ROW_DIVIDER_FILL)

    return im.tobytes('raw', 'RGBA')


def patch_mission_bg_npk_bytes(orig_npk: bytes) -> tuple[bytes, bool]:
    """Replace Frame 29 (`aradpass.img`) in-place while preserving all other frames & slot size."""
    if len(orig_npk) < 20 or orig_npk[:16] != b'NeoplePack_Bill\0':
        raise ValueError('invalid NPK header')
    count = struct.unpack_from('<I', orig_npk, 16)[0]
    target_off = None
    target_sz = None
    for i in range(count):
        pos = 20 + i * 264
        off, sz = struct.unpack_from('<II', orig_npk, pos)
        enc = orig_npk[pos + 8:pos + 264]
        name = bytes(enc[j] ^ KEY[j] for j in range(256)).split(b'\x00', 1)[0].decode('latin1')
        if name.casefold() == STOCK_IMG_KEY.casefold():
            target_off, target_sz = off, sz
            break
    if target_off is None or target_sz is None:
        raise ValueError(f'{STOCK_IMG_KEY} missing from {STOCK_NPK_NAME}')

    orig_img = orig_npk[target_off:target_off + target_sz]
    frames = redx.parse_img_v2_lenient(orig_img)
    if len(frames) <= MISSION_BG_FRAME_INDEX:
        raise ValueError(f'unexpected aradpass.img frame count {len(frames)}')

    want_rgba = build_mission_bg_rgba()
    cur_f = frames[MISSION_BG_FRAME_INDEX]
    if cur_f['kind'] != 17 and (cur_f['w'], cur_f['h']) == (MISSION_BG_W, MISSION_BG_H):
        if redx.decode_frame_rgba(cur_f) == (MISSION_BG_W, MISSION_BG_H, want_rgba):
            return orig_npk, False

    new_frames = list(frames)
    new_frames[MISSION_BG_FRAME_INDEX] = redx.encode_rgba_frame(
        want_rgba, MISSION_BG_W, MISSION_BG_H, 0, 0, MISSION_BG_W, MISSION_BG_H
    )

    repacked = redx._repack_img_v2(new_frames, target_sz)
    out = bytearray(orig_npk)
    out[target_off:target_off + target_sz] = repacked

    rt = redx.parse_img_v2_lenient(bytes(out[target_off:target_off + target_sz]))
    if len(rt) != len(frames):
        raise RuntimeError(f'round-trip frame count mismatch: {len(rt)} != {len(frames)}')
    if redx.decode_frame_rgba(rt[MISSION_BG_FRAME_INDEX]) != (MISSION_BG_W, MISSION_BG_H, want_rgba):
        raise RuntimeError('round-trip frame 29 pixel mismatch')
    return bytes(out), True


def patch_mission_xui_bytes(raw_xui: bytes) -> tuple[bytes, int]:
    """Normalize `MissionExpImage0..6` Pos to `VECTOR:331, 0` cleanly and idempotently."""
    if raw_xui.startswith(b'\xff\xfe') or raw_xui.startswith(b'\xfe\xff'):
        raise ValueError('unexpected BOM in aradpass.xui')
    text = raw_xui.decode('utf-16-le')
    seen_ids: set[str] = set()
    changed_count = 0

    def repl(match: re.Match[str]) -> str:
        nonlocal changed_count
        tag = match.group(0)
        m_id = _EXP_ID_RE.search(tag)
        if not m_id:
            return tag
        ctrl_id = m_id.group(1)
        seen_ids.add(ctrl_id)
        new_tag = _POS_ATTR_RE.sub(r'\g<1>VECTOR:331, 0\g<2>', tag, count=1)
        if new_tag != tag:
            changed_count += 1
        return new_tag

    patched_text = _EXP_IMG_RE.sub(repl, text)
    expected = {f'MissionExpImage{i}' for i in range(ROW_COUNT)}
    if seen_ids != expected:
        raise ValueError(f'aradpass.xui missing MissionExpImage controls: {sorted(expected - seen_ids)}')
    has_nul_term = raw_xui.endswith(b'\x00\x00') and '\x00' not in text.rstrip('\x00')
    if changed_count == 0 and has_nul_term:
        return raw_xui, 0
    if changed_count == 0 and not has_nul_term:
        changed_count = ROW_COUNT
    body = patched_text.rstrip('\x00') + '\x00'
    return body.encode('utf-16-le'), changed_count


def patch_dstr_text(text: str) -> tuple[str, list[str]]:
    """Patch Mileage EXP dstr entries (`39482`, `39483`, `66370`) preserving line endings."""
    updated = text
    changed_keys: list[str] = []
    for key, val in DSTR_PATCHES.items():
        pat = re.compile(rf'(?m)^({re.escape(key)}>)([^\r\n]*)(\r?)$')
        matches = list(pat.finditer(updated))
        if len(matches) != 1:
            raise ValueError(f'expected exactly 1 row for dstr key {key}, got {len(matches)}')
        m = matches[0]
        if m.group(2) == val:
            continue
        updated = updated[:m.start()] + m.group(1) + val + m.group(3) + updated[m.end():]
        changed_keys.append(key)
    if updated.count('\r\n') != text.count('\r\n'):
        raise ValueError('dstr patch modified physical CRLF line count')
    return updated, changed_keys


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
    stock_npk = client_dir / 'ImagePacks2' / STOCK_NPK_NAME
    exe_path = client_dir / 'DFO.exe'
    dstr_path = client_dir / 'dstr.dat'
    live_pvf = client_dir / 'Script.pvf'
    for req in (stock_npk, exe_path, dstr_path, live_pvf):
        if not req.is_file():
            raise FileNotFoundError(f'缺少客户端文件：{req}')

    # 1. Inspect NPK Frame 29
    orig_npk = stock_npk.read_bytes()
    npk_before_sha = hashlib.sha256(orig_npk).hexdigest()
    new_npk, npk_changed = patch_mission_bg_npk_bytes(orig_npk)

    # 2. Inspect dstr.dat
    keys = dstr_ui.key_pair(exe_path)
    orig_dstr_bytes = dstr_path.read_bytes()
    dstr_before_sha = hashlib.sha256(orig_dstr_bytes).hexdigest()
    orig_dstr_text = dstr_ui.unpack(orig_dstr_bytes, keys).decode('utf-8')
    new_dstr_text, dstr_changed_keys = patch_dstr_text(orig_dstr_text)
    dstr_changed = bool(dstr_changed_keys)
    new_dstr_bytes = orig_dstr_bytes
    if dstr_changed:
        new_dstr_bytes = dstr_ui.pack(new_dstr_text.encode('utf-8'), keys)
        rt_text = dstr_ui.unpack(new_dstr_bytes, keys).decode('utf-8')
        if rt_text != new_dstr_text or patch_dstr_text(rt_text)[1]:
            raise RuntimeError('dstr.dat 打包回读校验失败')

    # 3. Inspect Script.pvf
    pvf_before_sha = core.digest(live_pvf)
    fp = lr.pvf_fingerprint(live_pvf)
    is_inner = bool(fp and fp.get('inner'))
    inner_source = live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp)

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        ext = tmp / 'ext'
        ext.mkdir()
        raws = _extract_entries(inner_source, ext)

        orig_xui = raws[ARADPASS_XUI_ENTRY]
        new_xui, xui_changed = patch_mission_xui_bytes(orig_xui)

        orig_ui_str_raw = raws[UI_STR_ENTRY]
        orig_ui_str_kv = setchar.parse_uv_str_utf16(orig_ui_str_raw)
        missing_str = {k: v for k, v in UI_STRING_PATCHES.items() if orig_ui_str_kv.get(k) != v}
        bad_str_nul = not orig_ui_str_raw.endswith(b'\x00\x00\x00\x00')
        pvf_changed = xui_changed > 0 or bool(missing_str) or bad_str_nul

        if not npk_changed and not dstr_changed and not pvf_changed:
            return {
                'status': 'already_patched',
                'npk_sha256': npk_before_sha,
                'dstr_sha256': dstr_before_sha,
                'pvf_sha256': pvf_before_sha,
            }
        if not apply and not stage_only:
            return {
                'status': 'needs_patch',
                'npk_changed': npk_changed,
                'dstr_keys_changed': dstr_changed_keys,
                'xui_controls_changed': xui_changed,
                'ui_strings_changed': sorted(missing_str.keys()),
                'npk_sha256': npk_before_sha,
                'dstr_sha256': dstr_before_sha,
                'pvf_sha256': pvf_before_sha,
            }

        pvf_after_sha = pvf_before_sha
        staged_pvf = STAGE_DIR / 'Script.pvf'
        if pvf_changed:
            merger = _ensure_merger_binary()
            layers = []
            if xui_changed > 0:
                xui_utf8 = new_xui.decode('utf-16-le').rstrip('\x00').replace('\r\r\n', '\r\n')
                xui_ov = tmp / '00-aradpass.xui'
                xui_ov.write_bytes(xui_utf8.encode('utf-8'))
                layers.append({'path': ARADPASS_XUI_ENTRY, 'source': str(xui_ov), 'mod_id': 'aradpass-mission-ui', 'priority': 0})
            if missing_str or bad_str_nul:
                str_ov = tmp / '01-ui.uv.str'
                str_ov.write_bytes(setchar.render_uv_str_overlay(UI_STRING_PATCHES).encode('utf-8'))
                layers.append({'path': UI_STR_ENTRY, 'source': str(str_ov), 'mod_id': 'aradpass-mission-ui', 'priority': 1})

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

            vdir = tmp / 'verify'
            vdir.mkdir()
            v_raws = _extract_entries(merged_inner, vdir)
            v_xui = v_raws[ARADPASS_XUI_ENTRY]
            if not v_xui.endswith(b'\x00\x00') or '\x00' in v_xui[:-2].decode('utf-16-le'):
                raise RuntimeError('合并后 aradpass.xui UTF-16LE NUL 终止符异常')
            if patch_mission_xui_bytes(v_xui)[1] != 0:
                raise RuntimeError('合并后 aradpass.xui 校验仍有未更新项')

            v_str_raw = v_raws[UI_STR_ENTRY]
            if not v_str_raw.endswith(b'\x00\x00\x00\x00') or '\x00' in v_str_raw[:-4].decode('utf-16-le'):
                raise RuntimeError('合并后 string/ui.uv.str UTF-16LE NUL 终止符异常')
            v_kv = setchar.parse_uv_str_utf16(v_str_raw)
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

        if npk_changed:
            _backup_file(stock_npk, npk_before_sha)
        if dstr_changed:
            _backup_file(dstr_path, dstr_before_sha)
        if pvf_changed:
            _backup_file(live_pvf, pvf_before_sha)

        if stage_only or core.client_up():
            staged_npk = STAGE_DIR / STOCK_NPK_NAME
            if npk_changed:
                staged_npk.write_bytes(new_npk)
            staged_dstr = STAGE_DIR / 'dstr.dat'
            if dstr_changed:
                staged_dstr.write_bytes(new_dstr_bytes)
            core.atomic(STAGE_MANIFEST, {
                'target_npk': str(stock_npk),
                'staged_npk': str(staged_npk) if npk_changed else None,
                'target_dstr': str(dstr_path),
                'staged_dstr': str(staged_dstr) if dstr_changed else None,
                'target_pvf': str(live_pvf),
                'staged_pvf': str(staged_pvf) if pvf_changed else None,
                'pvf_sha256': pvf_after_sha if pvf_changed else None,
            })
            return {
                'status': 'staged',
                'reason': 'DFO.exe is running' if core.client_up() else 'stage_only',
                'npk_changed': npk_changed,
                'dstr_keys_changed': dstr_changed_keys,
                'xui_controls_changed': xui_changed,
                'ui_strings_changed': sorted(missing_str.keys()),
            }

        npk_after_sha = npk_before_sha
        if npk_changed:
            tmp_npk = stock_npk.with_suffix('.NPK.tmp')
            tmp_npk.write_bytes(new_npk)
            os.replace(tmp_npk, stock_npk)
            npk_after_sha = core.digest(stock_npk)

        dstr_after_sha = dstr_before_sha
        if dstr_changed:
            tmp_dstr = client_dir / 'dstr.dat.tmppatch'
            tmp_dstr.write_bytes(new_dstr_bytes)
            os.replace(tmp_dstr, dstr_path)
            dstr_after_sha = core.digest(dstr_path)

        if pvf_changed:
            core.file_copy(staged_pvf, live_pvf)
            if core.digest(live_pvf) != pvf_after_sha:
                raise RuntimeError('写入 Script.pvf 校验和不匹配')
            staged_pvf.unlink(missing_ok=True)
            pvf_after_sha = core.digest(live_pvf)

        STAGE_MANIFEST.unlink(missing_ok=True)
        return {
            'status': 'applied',
            'npk_changed': npk_changed,
            'npk_before_sha256': npk_before_sha,
            'npk_after_sha256': npk_after_sha,
            'dstr_changed': dstr_changed,
            'dstr_keys_changed': dstr_changed_keys,
            'dstr_before_sha256': dstr_before_sha,
            'dstr_after_sha256': dstr_after_sha,
            'pvf_changed': pvf_changed,
            'pvf_before_sha256': pvf_before_sha,
            'pvf_after_sha256': pvf_after_sha,
            'xui_controls_changed': xui_changed,
            'ui_strings_changed': sorted(missing_str.keys()),
        }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description='Restore Arad Pass Mission Tab alignment & Mileage EXP strings')
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--apply', action='store_true', help='Apply patch to live NPK, dstr.dat and Script.pvf')
    mode.add_argument('--check', action='store_true', help='Check patch status without modifying files (default)')
    mode.add_argument('--stage-only', action='store_true', help='Build and stage artifacts without overwriting live files')
    args = parser.parse_args(argv)
    res = run_fix(apply=args.apply, stage_only=args.stage_only)
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
