# -*- coding: utf-8 -*-
r"""Restore missing active event NPCs in US100 Seria's Room (map/common/(r)gate_seria.map).

Root causes verified from live US100 Script.pvf + DFO_unpacked.exe:
  1. Event 614 (Melody for Adventurers / 希曼·斯特拉的准备阶段！) rewards Music Notes
     (50052385) and Golden Music Notes (50052386), whose tooltip directs players to
     exchange them at Himan Stella in Seria's Room. However, NPC 100000827
     (Npc/100000827_event_himan_seria.npc, shop 100000399 -> event_21himan_seria_KDNF.shp)
     was removed from map/common/(r)gate_seria.map in the 2023-02 US100 snapshot,
     gated on inactive `[open visible event] 426` instead of active Event 614, and
     had empty speech-bubble keys (`dialog_100000827_All_1/2`) in string/npc.uv.str.
  2. Event 602 (Ria's Special Cube Lab II / 莉亚的特别魔盒实验室) is active on the server,
     but its Seria's Room NPC 500000169 (Npc/500000169_univ_lia_lab.npc, shop 500000097,
     `[open visible event] 602`) was also absent from map/common/(r)gate_seria.map and
     had blank localization keys (`name_100001400`, `field_role_name_100001400`,
     `role_name1_100001400`, `role_name2_100001400`) in string/npc.uv.str.
  3. Event 500 (Anvil of Souls / 灵魂石的洗礼) is active on the server, but its
     Seria's Room NPC 100000592 (Npc/100000592_event_Npc_Illusion.npc, shop 500000086,
     `[open visible event] 500`) was absent from map/common/(r)gate_seria.map.
  4. Event 320 (AT-SO Walker / 闪电动员准备活动, Npc/100001505_event_ATSOwalker.npc)
     defines its 3rd popup menu option via `[role] [daily gift] 0`, which maps to
     popup menu ID 640 in etc/popupmenu.etc (`<4::popup_menu_640>`). In US100's
     string/etc.uv.str, `popup_menu_640` was commented out (`//popup_menu_640>Mobilization Ready`),
     leaving the popup menu option blank next to its icon.

This tool patches all three PVF entries cleanly via `pvfmerge` (preserving exact 5-byte
binary script cells and UTF-16LE NUL terminators), verifies every token and string on
read-back, backs up live Script.pvf with SHA-256 manifest, rewraps to US100 format, and
installs atomically (or stages for auto-apply on next client launch if DFO.exe is open).
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

MAP_ENTRY = 'map/common/(r)gate_seria.map'
HIMAN_NPC_ENTRY = 'npc/100000827_event_himan_seria.npc'
NPC_STR_ENTRY = 'string/npc.uv.str'
ETC_STR_ENTRY = 'string/etc.uv.str'
UI_STR_ENTRY = 'string/ui.uv.str'
DNL_TUTORIAL_ENTRY = 'contents/2022/dungeonandlife/tutorial/tutorial.cos'
TARGET_ENTRIES = (MAP_ENTRY, HIMAN_NPC_ENTRY, NPC_STR_ENTRY, ETC_STR_ENTRY, DNL_TUTORIAL_ENTRY, UI_STR_ENTRY)

HIMAN_NPC_ID = 100000827
HIMAN_TARGET_EVENT_ID = 614
LIA_LAB_NPC_ID = 500000169
SOUL_ANVIL_NPC_ID = 100000592
ATSO_WALKER_NPC_ID = 100001505
NEWBIE_HELPER_NPC_ID = 100001526
DNL_INTRO_NPC_POS = (225, 225)

# Non-overlapping, walkable positions inside map/common/(r)gate_seria.map
# coordinated with Ah-yi (100001488) in tutorial.cos at (225, 225):
#   Upper ledges: CoinShop (20673) at (340,0), EnchantBook (100001774) at (630,11).
#   Back row (left -> right): AvatarCloset (20543) at (105,255), Ah-yi at (225,225),
#     Storage (22) at (350,185), WisdomSimulator (500000076) at (485,215), Seria (2) at (555,146),
#     NewbieHelper (100001526) at (640,210), HimanStella (100000827) at (730,195), PostBox (32) at (875,185).
#   Front row (left -> right): ATSO (100001505) at (165,340), LiaLab (500000169) at (295,325),
#     DawnSeria (500000209) at (425,330), HalloweenSau (100001806) at (675,320),
#     SoulAnvil (100000592) at (845,345).
SERIA_EVENT_NPCS: tuple[tuple[int, str, int, int, int], ...] = (
    (HIMAN_NPC_ID, '[left]', 730, 195, 0),
    (LIA_LAB_NPC_ID, '[right]', 295, 325, 0),
    (SOUL_ANVIL_NPC_ID, '[left]', 845, 345, 0),
    (ATSO_WALKER_NPC_ID, '[right]', 165, 340, 0),
    (NEWBIE_HELPER_NPC_ID, '[left]', 640, 210, 0),
)

SERIA_NPC_LAYOUT: dict[int, tuple[str, int, int, int]] = {
    20673: ('[left]', 340, 0, 0),
    100001774: ('[right]', 630, 11, 0),
    20543: ('[right]', 105, 255, 0),
    22: ('[right]', 350, 185, 0),
    500000076: ('[right]', 485, 215, 0),
    2: ('[right]', 555, 146, 0),
    NEWBIE_HELPER_NPC_ID: ('[left]', 640, 210, 0),
    HIMAN_NPC_ID: ('[left]', 730, 195, 0),
    32: ('[right]', 875, 185, 0),
    ATSO_WALKER_NPC_ID: ('[right]', 165, 340, 0),
    LIA_LAB_NPC_ID: ('[right]', 295, 325, 0),
    500000209: ('[right]', 425, 330, 0),
    100001806: ('[left]', 675, 320, 0),
    SOUL_ANVIL_NPC_ID: ('[left]', 845, 345, 0),
}

NPC_STRING_PATCHES: dict[str, str] = {
    'dialog_100000827_All_1': '把收集到的音乐音符带给我，就可以兑换各种丰厚奖励哦！',
    'dialog_100000827_All_2': '还可以用音乐音符兑换更珍贵的金色音乐音符！',
    'name_100001400': '莉亚的特别魔盒实验室',
    'field_role_name_100001400': '活动商店',
    'role_name1_100001400': '特别魔盒实验室',
    'role_name2_100001400': '活动说明',
}

ETC_STRING_PATCHES: dict[str, str] = {
    'popup_menu_640': '闪电动员准备',
}

UI_STRING_PATCHES: dict[str, str] = {
    'common_event_00': '额外',
}

STAGE_DIR = ROOT / 'runtime' / 'seria-npc-pvf-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'seria-npc-pvf-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'


def _pack_cell(token_type: int, value: int) -> bytes:
    return struct.pack('<Bi', token_type, value)


def patch_gate_seria_map_bytes(raw: bytes, tokens: list[dict]) -> tuple[bytes, list[int]]:
    """Update existing NPC positions per SERIA_NPC_LAYOUT and insert missing event NPCs before [/NPC]."""
    if len(raw) != len(tokens) * 5:
        raise ValueError(f'map binary size mismatch: {len(raw)} vs {len(tokens) * 5}')

    npc_start = -1
    npc_end = -1
    dir_offsets: dict[str, int] = {}
    existing_rows: list[tuple[int, int]] = []

    for i, t in enumerate(tokens):
        if t.get('type') == 3 and t.get('text') == '[NPC]':
            npc_start = i
            j = i + 1
            while j < len(tokens):
                tj = tokens[j]
                if tj.get('type') == 3 and tj.get('text') == '[/NPC]':
                    npc_end = j
                    break
                if j + 4 < len(tokens) and tj.get('type') == 0 and tokens[j + 1].get('type') == 6:
                    existing_rows.append((int(tj['value']), j))
                    dtxt = str(tokens[j + 1].get('text') or '')
                    if dtxt in ('[left]', '[right]'):
                        dir_offsets[dtxt] = int(tokens[j + 1]['value'])
                    j += 5
                else:
                    j += 1
            break

    if npc_start < 0 or npc_end < 0:
        raise ValueError('map/common/(r)gate_seria.map missing [NPC]..[/NPC] section')
    for needed_dir in ('[left]', '[right]'):
        if needed_dir not in dir_offsets:
            raise ValueError(f'map/common/(r)gate_seria.map missing direction string {needed_dir}')

    out = bytearray(raw)
    changed: list[int] = []
    existing_ids: set[int] = set()
    for npc_id, row_idx in existing_rows:
        existing_ids.add(npc_id)
        if npc_id not in SERIA_NPC_LAYOUT:
            continue
        facing, x, y, flag = SERIA_NPC_LAYOUT[npc_id]
        want_dir = dir_offsets[facing]
        cur_dir = int(tokens[row_idx + 1]['value'])
        cur_x = int(tokens[row_idx + 2]['value'])
        cur_y = int(tokens[row_idx + 3]['value'])
        cur_flag = int(tokens[row_idx + 4]['value'])
        if (cur_dir, cur_x, cur_y, cur_flag) != (want_dir, x, y, flag):
            off = (row_idx + 1) * 5
            out[off:off + 20] = (
                _pack_cell(6, want_dir)
                + _pack_cell(0, x)
                + _pack_cell(0, y)
                + _pack_cell(0, flag)
            )
            changed.append(npc_id)

    insert_cells = bytearray()
    for npc_id, facing, x, y, flag in SERIA_EVENT_NPCS:
        if npc_id in existing_ids:
            continue
        insert_cells += _pack_cell(0, npc_id)
        insert_cells += _pack_cell(6, dir_offsets[facing])
        insert_cells += _pack_cell(0, x)
        insert_cells += _pack_cell(0, y)
        insert_cells += _pack_cell(0, flag)
        changed.append(npc_id)

    if not changed:
        return raw, []

    split_off = npc_end * 5
    return bytes(out[:split_off]) + bytes(insert_cells) + bytes(out[split_off:]), changed


def patch_dnl_tutorial_cos(raw: bytes, target_x: int = DNL_INTRO_NPC_POS[0], target_y: int = DNL_INTRO_NPC_POS[1]) -> tuple[bytes, bool]:
    """Relocate Ah-yi [intro npc pos] in contents/2022/dungeonandlife/tutorial/tutorial.cos."""
    trailing_nul = raw.endswith(b'\x00\x00')
    body_raw = raw[:-2] if trailing_nul else raw
    txt = body_raw.decode('utf-16-le')
    lines = txt.splitlines(keepends=True)
    changed = False
    for idx, line in enumerate(lines):
        stripped = line.rstrip('\r\n')
        if stripped.startswith('[intro npc pos]'):
            nl = line[len(stripped):]
            desired = f'[intro npc pos]\t{target_x} {target_y} {nl}'
            if line != desired:
                lines[idx] = desired
                changed = True
            break
    else:
        raise ValueError('tutorial.cos missing [intro npc pos]')
    if not changed:
        return raw, False
    out = ''.join(lines).encode('utf-16-le')
    if trailing_nul:
        out += b'\x00\x00'
    return out, True


def patch_himan_npc_visible_event(raw: bytes, tokens: list[dict], target_event_id: int = HIMAN_TARGET_EVENT_ID) -> tuple[bytes, bool]:
    """Update [open visible event] value in 100000827_event_himan_seria.npc to active Event 614."""
    if len(raw) != len(tokens) * 5:
        raise ValueError(f'npc binary size mismatch: {len(raw)} vs {len(tokens) * 5}')

    for i, t in enumerate(tokens):
        if t.get('type') == 3 and t.get('text') == '[open visible event]':
            if i + 1 >= len(tokens) or tokens[i + 1].get('type') != 0:
                raise ValueError('malformed [open visible event] value token')
            if int(tokens[i + 1]['value']) == target_event_id:
                return raw, False
            out = bytearray(raw)
            off = (i + 1) * 5
            out[off:off + 5] = _pack_cell(0, target_event_id)
            return bytes(out), True
    raise ValueError('100000827_event_himan_seria.npc missing [open visible event]')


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


def _extract_entries(inner_pvf: Path, out_dir: Path) -> tuple[dict[str, bytes], dict[str, list[dict]]]:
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
            '-tokens',
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 提取失败：' + (res.stderr or res.stdout or '')[-600:])
    raws: dict[str, bytes] = {}
    toks: dict[str, list[dict]] = {}
    for idx, entry in enumerate(TARGET_ENTRIES):
        base = f'{idx:02d}-{Path(entry).name}'
        bf = out_dir / f'{base}.bin'
        if not bf.is_file():
            raise FileNotFoundError(f'PVF 缺少条目：{entry}')
        raws[entry] = bf.read_bytes()
        tf = out_dir / f'{base}.tokens.json'
        if tf.is_file():
            toks[entry] = json.loads(tf.read_text(encoding='utf-8'))
    return raws, toks


def _backup_live_pvf(live_pvf: Path, before_sha: str) -> Path:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    backup_pvf = BACKUP_DIR / 'Script.pvf.bak'
    if not backup_pvf.is_file():
        core.file_copy(live_pvf, backup_pvf)
        core.atomic(BACKUP_MANIFEST, {
            'live_pvf': str(live_pvf),
            'backup_pvf': str(backup_pvf),
            'original_sha256': before_sha,
            'original_size': live_pvf.stat().st_size,
        })
    return backup_pvf


def build_and_apply(stage_only: bool = False, inner_override: Path | None = None) -> dict:
    client_dir = core.pre.client_exe().parent
    live_pvf = client_dir / 'Script.pvf'
    if not live_pvf.is_file():
        raise FileNotFoundError(f'未找到客户端 Script.pvf：{live_pvf}')

    before_sha = core.digest(live_pvf)
    fp = lr.pvf_fingerprint(live_pvf)
    is_inner = bool(fp and fp.get('inner'))
    if inner_override is not None:
        inner_source = Path(inner_override).resolve()
    else:
        inner_source = live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp)
    merger = _ensure_merger_binary()

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        ext_dir = tmp / 'extracted'
        ext_dir.mkdir()
        raws, toks = _extract_entries(inner_source, ext_dir)

        new_map_raw, added_npcs = patch_gate_seria_map_bytes(raws[MAP_ENTRY], toks[MAP_ENTRY])
        new_himan_raw, himan_changed = patch_himan_npc_visible_event(raws[HIMAN_NPC_ENTRY], toks[HIMAN_NPC_ENTRY])
        new_tutorial_raw, tutorial_changed = patch_dnl_tutorial_cos(raws[DNL_TUTORIAL_ENTRY])
        orig_npc_str = parse_uv_str_utf16(raws[NPC_STR_ENTRY])
        missing_str = {k: v for k, v in NPC_STRING_PATCHES.items() if orig_npc_str.get(k) != v}
        bad_nul = (
            not raws[NPC_STR_ENTRY].endswith(b'\x00\x00\x00\x00')
            or '\x00' in raws[NPC_STR_ENTRY][:-4].decode('utf-16-le')
        )
        orig_etc_str = parse_uv_str_utf16(raws[ETC_STR_ENTRY])
        missing_etc_str = {k: v for k, v in ETC_STRING_PATCHES.items() if orig_etc_str.get(k) != v}
        bad_etc_nul = (
            not raws[ETC_STR_ENTRY].endswith(b'\x00\x00\x00\x00')
            or '\x00' in raws[ETC_STR_ENTRY][:-4].decode('utf-16-le')
        )
        orig_ui_str = parse_uv_str_utf16(raws[UI_STR_ENTRY])
        missing_ui_str = {k: v for k, v in UI_STRING_PATCHES.items() if orig_ui_str.get(k) != v}
        bad_ui_nul = (
            not raws[UI_STR_ENTRY].endswith(b'\x00\x00\x00\x00')
            or '\x00' in raws[UI_STR_ENTRY][:-4].decode('utf-16-le')
        )

        if (
            not added_npcs
            and not himan_changed
            and not tutorial_changed
            and not missing_str
            and not bad_nul
            and not missing_etc_str
            and not bad_etc_nul
            and not missing_ui_str
            and not bad_ui_nul
            and inner_override is None
        ):
            return {
                'status': 'already_patched',
                'sha256': before_sha,
            }

        layers = []
        map_ov = tmp / '00-(r)gate_seria.map'
        map_ov.write_bytes(new_map_raw)
        layers.append({'path': MAP_ENTRY, 'source': str(map_ov), 'mod_id': 'seria-event-npcs', 'priority': 0})

        himan_ov = tmp / '01-100000827_event_himan_seria.npc'
        himan_ov.write_bytes(new_himan_raw)
        layers.append({'path': HIMAN_NPC_ENTRY, 'source': str(himan_ov), 'mod_id': 'seria-event-npcs', 'priority': 1})

        str_ov = tmp / '02-npc.uv.str'
        str_ov.write_text(render_uv_str_overlay(NPC_STRING_PATCHES), encoding='utf-8')
        layers.append({'path': NPC_STR_ENTRY, 'source': str(str_ov), 'mod_id': 'seria-event-npcs', 'priority': 2})

        etc_str_ov = tmp / '03-etc.uv.str'
        etc_str_ov.write_text(render_uv_str_overlay(ETC_STRING_PATCHES), encoding='utf-8')
        layers.append({'path': ETC_STR_ENTRY, 'source': str(etc_str_ov), 'mod_id': 'seria-event-npcs', 'priority': 3})

        tutorial_ov = tmp / '04-tutorial.cos'
        tutorial_ov.write_bytes(new_tutorial_raw)
        layers.append({'path': DNL_TUTORIAL_ENTRY, 'source': str(tutorial_ov), 'mod_id': 'seria-event-npcs', 'priority': 4})

        ui_str_ov = tmp / '05-ui.uv.str'
        ui_str_ov.write_text(render_uv_str_overlay(UI_STRING_PATCHES), encoding='utf-8')
        layers.append({'path': UI_STR_ENTRY, 'source': str(ui_str_ov), 'mod_id': 'seria-event-npcs', 'priority': 5})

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
        merge_report = json.loads((res.stdout or '{}').strip().splitlines()[-1])

        # Strict post-merge read-back verification across all 3 patched entries.
        verify_dir = tmp / 'verify'
        verify_dir.mkdir()
        v_raws, v_toks = _extract_entries(merged_inner, verify_dir)

        _, still_missing_npcs = patch_gate_seria_map_bytes(v_raws[MAP_ENTRY], v_toks[MAP_ENTRY])
        if still_missing_npcs:
            raise RuntimeError(f'合并后 (r)gate_seria.map 校验失败 NPC: {still_missing_npcs}')
        _, still_wrong_ev = patch_himan_npc_visible_event(v_raws[HIMAN_NPC_ENTRY], v_toks[HIMAN_NPC_ENTRY])
        if still_wrong_ev:
            raise RuntimeError('合并后 100000827_event_himan_seria.npc [open visible event] 校验失败')
        _, still_wrong_tut = patch_dnl_tutorial_cos(v_raws[DNL_TUTORIAL_ENTRY])
        if still_wrong_tut:
            raise RuntimeError('合并后 tutorial.cos [intro npc pos] 校验失败')

        for str_entry, orig_kv, patches in (
            (NPC_STR_ENTRY, orig_npc_str, NPC_STRING_PATCHES),
            (ETC_STR_ENTRY, orig_etc_str, ETC_STRING_PATCHES),
            (UI_STR_ENTRY, orig_ui_str, UI_STRING_PATCHES),
        ):
            v_str_raw = v_raws[str_entry]
            if not v_str_raw.endswith(b'\x00\x00\x00\x00') or '\x00' in v_str_raw[:-4].decode('utf-16-le'):
                raise RuntimeError(f'合并后 {str_entry} UTF-16LE NUL 终止符异常')
            v_kv = parse_uv_str_utf16(v_str_raw)
            if len(v_kv) < len(orig_kv):
                raise RuntimeError(f'合并后 {str_entry} 词条数异常减少：{len(v_kv)} < {len(orig_kv)}')
            for k, expected_v in patches.items():
                if v_kv.get(k) != expected_v:
                    raise RuntimeError(f'合并后 {str_entry} 校验失败 {k}: got={v_kv.get(k)!r}')

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            staged_sha = core.digest(staged_pvf)
        else:
            staged_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    _backup_live_pvf(live_pvf, before_sha)

    if stage_only or core.client_up():
        core.atomic(STAGE_MANIFEST, {
            'staged_pvf': str(staged_pvf),
            'target_pvf': str(live_pvf),
            'staged_sha256': staged_sha,
            'base_sha256': before_sha,
            'added_npcs': added_npcs,
            'himan_event_id': HIMAN_TARGET_EVENT_ID,
            'npc_strings_patched': len(NPC_STRING_PATCHES),
            'etc_strings_patched': len(ETC_STRING_PATCHES),
        })
        return {
            'status': 'staged',
            'reason': 'DFO.exe is running' if core.client_up() else 'stage_only',
            'staged_pvf': str(staged_pvf),
            'sha256': staged_sha,
            'added_npcs': added_npcs,
            'merge_report': merge_report,
        }

    core.file_copy(staged_pvf, live_pvf)
    after_sha = core.digest(live_pvf)
    if after_sha != staged_sha:
        raise RuntimeError(f'写入 Script.pvf 校验和不匹配：{after_sha} != {staged_sha}')
    STAGE_MANIFEST.unlink(missing_ok=True)
    staged_pvf.unlink(missing_ok=True)
    return {
        'status': 'applied',
        'live_pvf': str(live_pvf),
        'before_sha256': before_sha,
        'after_sha256': after_sha,
        'added_npcs': added_npcs,
        'merge_report': merge_report,
    }


def apply_staged_if_pending() -> str | None:
    """Install staged Seria room event NPC Script.pvf patch when DFO.exe is not running."""
    if not STAGE_MANIFEST.is_file():
        return None
    if core.client_up():
        return None
    meta = core.read(STAGE_MANIFEST)
    staged_pvf = Path(meta['staged_pvf'])
    target_pvf = Path(meta['target_pvf'])
    expected_sha = meta['staged_sha256']
    if not staged_pvf.is_file():
        STAGE_MANIFEST.unlink(missing_ok=True)
        return None
    if core.digest(staged_pvf) != expected_sha:
        STAGE_MANIFEST.unlink(missing_ok=True)
        return None
    if target_pvf.is_file() and core.digest(target_pvf) == expected_sha:
        STAGE_MANIFEST.unlink(missing_ok=True)
        staged_pvf.unlink(missing_ok=True)
        return None
    core.file_copy(staged_pvf, target_pvf)
    if core.digest(target_pvf) != expected_sha:
        raise RuntimeError('应用暂存的赛丽亚房间活动 NPC Script.pvf 补丁后校验和不匹配')
    STAGE_MANIFEST.unlink(missing_ok=True)
    staged_pvf.unlink(missing_ok=True)
    return '已自动应用赛丽亚房间活动 NPC 补丁至 Script.pvf（希曼·斯特拉 + 莉亚魔盒实验室 + 灵魂石的洗礼）'


def main() -> int:
    ap = argparse.ArgumentParser(description='Restore US100 Seria Room event NPCs in Script.pvf')
    ap.add_argument('--stage-only', action='store_true', help='Stage patched Script.pvf without replacing live file')
    ap.add_argument('--apply-staged', action='store_true', help='Apply previously staged Script.pvf if DFO.exe is closed')
    args = ap.parse_args()

    if args.apply_staged:
        msg = apply_staged_if_pending()
        print(msg or 'no pending staged patch')
        return 0

    result = build_and_apply(stage_only=args.stage_only)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
