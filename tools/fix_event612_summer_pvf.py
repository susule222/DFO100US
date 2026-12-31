# -*- coding: utf-8 -*-
r"""Full PVF fix for Summer Attendance (Event 612 / 夏日签到活动).

Targets patched cleanly via `pvfmerge` (verified on read-back with `pvfinspect -tokens`):
  1. `live/event/kor/2021/0722_summer2021attendance/summerattendanceevent.evt`:
     - Extend `[event period]` to `2026-12-01 08:00:00` .. `2027-06-30 08:00:00`.
  2. `live/event/kor/2021/0722_summer2021attendance/selectiondeletebooster.evt`:
     - Update `[event period]` from 2021 to `2026-12-01 08:00:00` .. `2027-06-30 08:00:00`.
  3. `main.xui`, `slot.xui`, `reward.xui`:
     - Fix single-colon `<20:summer_attendance_event_str_00/01/02>` -> `<20::...>`.
     - Fix `reward.xui` `help_text` from `booster_select_00` (`接收全部道具`) to
       `booster_select_01` (`请选择1个所需道具`).
  4. Reward box `.stk` files (`10323961..10323966`):
     - `10323961.stk` & `10323962.stk`: convert `[etc]` + `[action type] [selection delete booster]`
       to standard `[booster selection]` so right-click uses the reliable CMD 160 flow.
     - `10323963.stk` & `10323965.stk`: remove `[only use level up spec target character] 1`,
       remove duplicate `[stackable type] [etc] 0`, remap `10323711` -> `50061225` ([活动]时间引导石).
     - `10323964.stk` & `10323966.stk`: remap `10323884` -> `50052385` (音乐音符).
  5. `string/ui.uv.str`: idiomatic `summer_attendance_event_str_00/02/03`.
  6. `string/event.uv.str`: add missing `event_612_1_mail_title` & `event_612_1_mail_msg`.
  7. `string/stackable.uv.str`: fix names & explanations for `10323957`, `10323961..10323966`.

If `DFO.exe` is running, stages to `runtime/event612-pvf-build/` for automatic apply
on next launch via `tools/us100_client.py`. Always updates
`runtime/arena-swindler-pvf/installed.json` `script_pvf_sha256` upon live install.
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as ET

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from fix_event_detail_ui import render_evt_script  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

BACKUP_DIR = ROOT / 'runtime' / 'event612-pvf-backup'
MANIFEST_PATH = BACKUP_DIR / 'manifest.json'
STAGE_DIR = ROOT / 'runtime' / 'event612-pvf-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
SWINDLER_MARKER = ROOT / 'runtime' / 'arena-swindler-pvf' / 'installed.json'

NEW_PERIOD = ('2026-12-01 08:00:00', '2027-06-30 08:00:00')

SUMMER_EVT = 'live/event/kor/2021/0722_summer2021attendance/summerattendanceevent.evt'
SEL_EVT = 'live/event/kor/2021/0722_summer2021attendance/selectiondeletebooster.evt'
MAIN_XUI = 'live/event/kor/2021/0722_summer2021attendance/main.xui'
SLOT_XUI = 'live/event/kor/2021/0722_summer2021attendance/slot.xui'
REWARD_XUI = 'live/event/kor/2021/0722_summer2021attendance/reward.xui'
STK_61 = 'stackable/10323001/10323961.stk'
STK_62 = 'stackable/10323001/10323962.stk'
STK_63 = 'stackable/10323001/10323963.stk'
STK_64 = 'stackable/10323001/10323964.stk'
STK_65 = 'stackable/10323001/10323965.stk'
STK_66 = 'stackable/10323001/10323966.stk'
UI_STR = 'string/ui.uv.str'
EVENT_STR = 'string/event.uv.str'
STACKABLE_STR = 'string/stackable.uv.str'

ALL_ENTRIES = (
    SUMMER_EVT, SEL_EVT, MAIN_XUI, SLOT_XUI, REWARD_XUI,
    STK_61, STK_62, STK_63, STK_64, STK_65, STK_66,
    UI_STR, EVENT_STR, STACKABLE_STR,
)

UI_STR_OVERRIDES: dict[str, str] = {
    'summer_attendance_event_str_00': '每通关 1 次推荐地下城，所需在线时间减少 1 分钟。',
    'summer_attendance_event_str_02': '夏日签到',
    'summer_attendance_event_str_03': '夏日签到',
}

EVENT_STR_OVERRIDES: dict[str, str] = {
    'event_612_1_mail_title': '夏日签到奖励',
    'event_612_1_mail_msg': '夏日签到活动奖励已送达，请注意查收！',
}

STACKABLE_STR_OVERRIDES: dict[str, str] = {
    'name_10323957': '夏日签到每日礼盒',
    'explain_10323957': '开启后，可获得2个[活动]斗神之吼秘药、2个[活动]精神刺激灵药和1个夏日节特制成长箱。',
    'name_10323961': '夏日签到累计礼盒',
    'explain_10323961': '开启后，可从[活动]时间引导石礼盒 (200个)或音乐音符礼盒 (400个)中选择获得1种。',
    'name_10323962': '夏日签到豪华累计礼盒',
    'explain_10323962': '开启后，可从[活动]时间引导石礼盒 (300个)或音乐音符礼盒 (600个)中选择获得1种。',
    'name_10323963': '[活动]时间引导石礼盒 (200个)',
    'explain_10323963': '开启后，可获得200个[活动]时间引导石。',
    'name_10323964': '音乐音符礼盒 (400个)',
    'explain_10323964': '开启后，可获得400个音乐音符，可在赛丽亚房间的希曼·斯特拉商店兑换奖励。',
    'name_10323965': '[活动]时间引导石礼盒 (300个)',
    'explain_10323965': '开启后，可获得300个[活动]时间引导石。',
    'name_10323966': '音乐音符礼盒 (600个)',
    'explain_10323966': '开启后，可获得600个音乐音符，可在赛丽亚房间的希曼·斯特拉商店兑换奖励。',
}


def _parse_str_table_utf16(raw: bytes) -> dict[str, str]:
    text = raw.decode('utf-16-le', errors='replace').rstrip('\x00')
    out: dict[str, str] = {}
    for line in text.splitlines():
        if '>' in line:
            k, v = line.split('>', 1)
            k = k.lstrip('\ufeff').strip()
            if k:
                out[k] = v
    return out


def _render_str_overlay(overrides: dict[str, str]) -> str:
    return ''.join(f'{k}>{v}\r\n' for k, v in overrides.items())


def _extract_entries(inner_pvf: Path, out_dir: Path) -> tuple[dict[str, Path], dict[str, list[dict]]]:
    go_bin = core.SERVER.parent / 'tools' / 'go' / 'bin' / 'go.exe'
    env = dict(os.environ)
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    env['GOPATH'] = str(core.ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(core.ROOT / 'tools' / 'gocache')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', ','.join(ALL_ENTRIES),
            '-tokens',
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=300,
    )
    if res.returncode != 0:
        raise RuntimeError(f'pvfinspect failed: {(res.stderr or res.stdout)[-800:]}')
    exports = json.loads((out_dir / 'exports.json').read_text(encoding='utf-8'))
    raws: dict[str, Path] = {}
    toks: dict[str, list[dict]] = {}
    for row in exports:
        ap = row['entry']['archive_path'].lower()
        raws[ap] = out_dir / row['raw_file']
        tf = row.get('tokens_file')
        if not tf and row.get('raw_file', '').endswith('.bin'):
            cand = row['raw_file'][:-4] + '.tokens.json'
            if (out_dir / cand).is_file():
                tf = cand
        if tf and (out_dir / tf).is_file():
            toks[ap] = json.loads((out_dir / tf).read_text(encoding='utf-8'))
    return raws, toks


def _patch_period_tokens(tokens: list[dict], start_s: str, end_s: str) -> tuple[list[dict], bool]:
    out = [dict(t) for t in tokens]
    for i, t in enumerate(out):
        if t.get('type') == 3 and t.get('text') == '[event period]':
            if i + 2 >= len(out) or out[i + 1].get('type') != 6 or out[i + 2].get('type') != 6:
                raise ValueError('unexpected [event period] token layout')
            changed = (out[i + 1].get('text') != start_s) or (out[i + 2].get('text') != end_s)
            out[i + 1]['text'] = start_s
            out[i + 2]['text'] = end_s
            return out, changed
    raise ValueError('[event period] not found')


def _patch_stk_selection(tokens: list[dict]) -> tuple[list[dict], bool]:
    """Convert `[etc]` + `[action type] [selection delete booster] [/action type]` -> `[booster selection]`."""
    out: list[dict] = []
    changed = False
    i = 0
    while i < len(tokens):
        t = tokens[i]
        # Remove [action type] ... [/action type]
        if t.get('type') == 3 and t.get('text') == '[action type]':
            j = i + 1
            while j < len(tokens) and not (tokens[j].get('type') == 3 and tokens[j].get('text') == '[/action type]'):
                j += 1
            if j < len(tokens):
                i = j + 1
                changed = True
                continue
        # Remove [action usable place] ... [/action usable place]
        if t.get('type') == 3 and t.get('text') == '[action usable place]':
            j = i + 1
            while j < len(tokens) and not (tokens[j].get('type') == 3 and tokens[j].get('text') == '[/action usable place]'):
                j += 1
            if j < len(tokens):
                i = j + 1
                changed = True
                continue
        # Replace [stackable type] `[etc]` -> `[booster selection]`
        if t.get('type') == 3 and t.get('text') == '[stackable type]' and i + 1 < len(tokens):
            if tokens[i + 1].get('type') == 6 and tokens[i + 1].get('text') == '[etc]':
                out.append(dict(t))
                nt = dict(tokens[i + 1])
                nt['text'] = '[booster selection]'
                out.append(nt)
                i += 2
                changed = True
                continue
        out.append(dict(t))
        i += 1
    return out, changed


def _patch_stk_subbox(tokens: list[dict], old_item: int, new_item: int, *, remove_spec_target: bool, dedup_etc_type: bool) -> tuple[list[dict], bool]:
    out: list[dict] = []
    changed = False
    i = 0
    while i < len(tokens):
        t = tokens[i]
        if remove_spec_target and t.get('type') == 3 and t.get('text') == '[only use level up spec target character]':
            i += 2 if (i + 1 < len(tokens) and tokens[i + 1].get('type') == 0) else 1
            changed = True
            continue
        if dedup_etc_type and t.get('type') == 3 and t.get('text') == '[stackable type]' and i + 2 < len(tokens):
            if tokens[i + 1].get('type') == 6 and tokens[i + 1].get('text') == '[etc]' and tokens[i + 2].get('type') == 0:
                i += 3
                changed = True
                continue
        # Replace item ID inside [booster info] ... [/booster info] -> [etc] 1 <old_item> 1000 <qty>
        if t.get('type') == 0 and t.get('value') == old_item:
            nt = dict(t)
            nt['value'] = new_item
            out.append(nt)
            i += 1
            changed = True
            continue
        out.append(dict(t))
        i += 1
    return out, changed


def _patch_xui_main(text: str) -> tuple[str, bool]:
    orig = text
    text = text.replace('<20:summer_attendance_event_str_00>', '<20::summer_attendance_event_str_00>')
    text = text.replace('<20:summer_attendance_event_str_02>', '<20::summer_attendance_event_str_02>')
    text = text.replace('&lt;20:summer_attendance_event_str_00&gt;', '&lt;20::summer_attendance_event_str_00&gt;')
    text = text.replace('&lt;20:summer_attendance_event_str_02&gt;', '&lt;20::summer_attendance_event_str_02&gt;')
    return text, text != orig


def _patch_xui_slot(text: str) -> tuple[str, bool]:
    orig = text
    text = text.replace('<20:summer_attendance_event_str_01>', '<20::summer_attendance_event_str_01>')
    text = text.replace('&lt;20:summer_attendance_event_str_01&gt;', '&lt;20::summer_attendance_event_str_01&gt;')
    return text, text != orig


def _patch_xui_reward(text: str) -> tuple[str, bool]:
    orig = text
    text = text.replace('<20::booster_select_00>', '<20::booster_select_01>')
    text = text.replace('&lt;20::booster_select_00&gt;', '&lt;20::booster_select_01&gt;')
    return text, text != orig


def _update_swindler_marker(new_sha: str) -> bool:
    if not SWINDLER_MARKER.is_file():
        return False
    marker = json.loads(SWINDLER_MARKER.read_text(encoding='utf-8'))
    if marker.get('installed'):
        marker['script_pvf_sha256'] = new_sha
        SWINDLER_MARKER.write_text(json.dumps(marker, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
        return True
    return False


def _token_int_present(tokens: list[dict], value: int) -> bool:
    return any(t.get('type') == 0 and t.get('value') == value for t in tokens)


def _token_str_present(tokens: list[dict], value: str) -> bool:
    return any(t.get('text') == value for t in tokens)


def run(*, apply: bool) -> dict:
    client_dir = Path(r'D:\DNF\client\100US\DFO')
    live_pvf = client_dir / 'Script.pvf'
    if not live_pvf.is_file():
        raise FileNotFoundError(f'live Script.pvf not found: {live_pvf}')
    fp = lr.pvf_fingerprint(live_pvf)
    inner_source = live_pvf if lr.is_inner_pvf(live_pvf) else Path(lr.ensure_inner_pvf(live_pvf, fp))
    merger = _ensure_merger_binary()

    with tempfile.TemporaryDirectory(prefix='e612-pvf-') as td:
        tmp = Path(td)
        ext_dir = tmp / 'extract'
        ext_dir.mkdir()
        raws, toks = _extract_entries(inner_source, ext_dir)

        s_evt_toks, s_evt_ch = _patch_period_tokens(toks[SUMMER_EVT], *NEW_PERIOD)
        sel_evt_toks, sel_evt_ch = _patch_period_tokens(toks[SEL_EVT], *NEW_PERIOD)

        main_new, main_ch = _patch_xui_main(raws[MAIN_XUI].read_bytes().decode('utf-16-le').rstrip('\x00'))
        slot_new, slot_ch = _patch_xui_slot(raws[SLOT_XUI].read_bytes().decode('utf-16-le').rstrip('\x00'))
        rew_new, rew_ch = _patch_xui_reward(raws[REWARD_XUI].read_bytes().decode('utf-16-le').rstrip('\x00'))

        stk61_t, stk61_ch = _patch_stk_selection(toks[STK_61])
        stk62_t, stk62_ch = _patch_stk_selection(toks[STK_62])
        stk63_t, stk63_ch = _patch_stk_subbox(toks[STK_63], 10323711, 50061225, remove_spec_target=True, dedup_etc_type=True)
        stk64_t, stk64_ch = _patch_stk_subbox(toks[STK_64], 10323884, 50052385, remove_spec_target=False, dedup_etc_type=False)
        stk65_t, stk65_ch = _patch_stk_subbox(toks[STK_65], 10323711, 50061225, remove_spec_target=True, dedup_etc_type=False)
        stk66_t, stk66_ch = _patch_stk_subbox(toks[STK_66], 10323884, 50052385, remove_spec_target=False, dedup_etc_type=False)

        ui_cur = _parse_str_table_utf16(raws[UI_STR].read_bytes())
        ev_cur = _parse_str_table_utf16(raws[EVENT_STR].read_bytes())
        stk_cur = _parse_str_table_utf16(raws[STACKABLE_STR].read_bytes())
        ui_ch = any(ui_cur.get(k) != v for k, v in UI_STR_OVERRIDES.items())
        ev_ch = any(ev_cur.get(k) != v for k, v in EVENT_STR_OVERRIDES.items())
        stk_str_ch = any(stk_cur.get(k) != v for k, v in STACKABLE_STR_OVERRIDES.items())

        changes = {
            'summerattendanceevent.evt': s_evt_ch,
            'selectiondeletebooster.evt': sel_evt_ch,
            'main.xui': main_ch,
            'slot.xui': slot_ch,
            'reward.xui': rew_ch,
            '10323961.stk': stk61_ch,
            '10323962.stk': stk62_ch,
            '10323963.stk': stk63_ch,
            '10323964.stk': stk64_ch,
            '10323965.stk': stk65_ch,
            '10323966.stk': stk66_ch,
            'ui.uv.str': ui_ch,
            'event.uv.str': ev_ch,
            'stackable.uv.str': stk_str_ch,
        }
        summary: dict = {'mode': 'apply' if apply else 'dry_run', 'changes': changes}
        if not any(changes.values()):
            summary['status'] = 'already_up_to_date'
            return summary
        if not apply:
            summary['status'] = 'changes_pending'
            return summary

        layers: list[dict] = []
        prio = 0

        def add_text_layer(pvf_path: str, fname: str, content: str, newline: str = '\n'):
            nonlocal prio
            lp = tmp / fname
            lp.write_text(content, encoding='utf-8', newline=newline)
            layers.append({'path': pvf_path, 'source': str(lp), 'mod_id': 'event612-full-fix', 'priority': prio})
            prio += 1

        if s_evt_ch:
            add_text_layer(SUMMER_EVT, 'summerattendanceevent.evt', render_evt_script(s_evt_toks))
        if sel_evt_ch:
            add_text_layer(SEL_EVT, 'selectiondeletebooster.evt', render_evt_script(sel_evt_toks))
        if main_ch:
            add_text_layer(MAIN_XUI, 'main.xui', main_new, newline='')
        if slot_ch:
            add_text_layer(SLOT_XUI, 'slot.xui', slot_new, newline='')
        if rew_ch:
            add_text_layer(REWARD_XUI, 'reward.xui', rew_new, newline='')
        for flag, path, fn, tk in (
            (stk61_ch, STK_61, '10323961.stk', stk61_t),
            (stk62_ch, STK_62, '10323962.stk', stk62_t),
            (stk63_ch, STK_63, '10323963.stk', stk63_t),
            (stk64_ch, STK_64, '10323964.stk', stk64_t),
            (stk65_ch, STK_65, '10323965.stk', stk65_t),
            (stk66_ch, STK_66, '10323966.stk', stk66_t),
        ):
            if flag:
                add_text_layer(path, fn, render_evt_script(tk))
        if ui_ch:
            add_text_layer(UI_STR, 'ui.uv.str', _render_str_overlay(UI_STR_OVERRIDES), newline='')
        if ev_ch:
            add_text_layer(EVENT_STR, 'event.uv.str', _render_str_overlay(EVENT_STR_OVERRIDES), newline='')
        if stk_str_ch:
            add_text_layer(STACKABLE_STR, 'stackable.uv.str', _render_str_overlay(STACKABLE_STR_OVERRIDES), newline='')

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
            raise RuntimeError('pvfmerge failed: ' + (res.stderr or res.stdout or '')[-800:])

        # Read-back verification across every patched entry
        ver_dir = tmp / 'verify'
        ver_dir.mkdir()
        v_raws, v_toks = _extract_entries(merged_inner, ver_dir)

        for ap in (SUMMER_EVT, SEL_EVT):
            assert _token_str_present(v_toks[ap], NEW_PERIOD[0]) and _token_str_present(v_toks[ap], NEW_PERIOD[1]), f'period verify failed on {ap}'

        for ap, bad in (
            (MAIN_XUI, '20:summer_attendance_event_str_'),
            (SLOT_XUI, '20:summer_attendance_event_str_'),
            (REWARD_XUI, '20::booster_select_00'),
        ):
            xt = v_raws[ap].read_bytes().decode('utf-16-le').rstrip('\x00')
            ET.fromstring(xt.lstrip('\ufeff'))
            assert bad not in xt, f'xui verify failed on {ap}: found {bad}'

        for ap in (STK_61, STK_62):
            assert _token_str_present(v_toks[ap], '[booster selection]'), f'{ap} missing [booster selection]'
            assert not _token_str_present(v_toks[ap], '[selection delete booster]'), f'{ap} still has [selection delete booster]'
        for ap, new_id, old_id in (
            (STK_63, 50061225, 10323711),
            (STK_64, 50052385, 10323884),
            (STK_65, 50061225, 10323711),
            (STK_66, 50052385, 10323884),
        ):
            assert _token_int_present(v_toks[ap], new_id) and not _token_int_present(v_toks[ap], old_id), f'{ap} item remap failed'
            assert not _token_str_present(v_toks[ap], '[only use level up spec target character]'), f'{ap} still has spec target restriction'
        def _has_stackable_type(toks: list[dict], expected: str) -> bool:
            return any(
                toks[i].get('type') == 3 and toks[i].get('text') == '[stackable type]'
                and i + 1 < len(toks) and toks[i + 1].get('text') == expected
                for i in range(len(toks))
            )
        assert not _has_stackable_type(v_toks[STK_63], '[etc]'), f'{STK_63} still has duplicate [etc] stackable type'
        assert _has_stackable_type(v_toks[STK_63], '[booster]'), f'{STK_63} missing [booster] stackable type'

        for ap, overrides in (
            (UI_STR, UI_STR_OVERRIDES),
            (EVENT_STR, EVENT_STR_OVERRIDES),
            (STACKABLE_STR, STACKABLE_STR_OVERRIDES),
        ):
            vm = _parse_str_table_utf16(v_raws[ap].read_bytes())
            for k, v in overrides.items():
                assert vm.get(k) == v, f'str verify failed {ap}:{k}: got {vm.get(k)!r}, want {v!r}'

        BACKUP_DIR.mkdir(parents=True, exist_ok=True)
        bak_path = BACKUP_DIR / 'Script.pvf.bak'
        before_sha = core.digest(live_pvf)
        if not bak_path.exists():
            core.file_copy(live_pvf, bak_path)

        STAGE_DIR.mkdir(parents=True, exist_ok=True)
        staged_pvf = STAGE_DIR / 'Script.pvf'
        after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

        if core.client_up():
            core.atomic(STAGE_MANIFEST, {
                'staged_pvf': str(staged_pvf),
                'target_pvf': str(live_pvf),
                'staged_sha256': after_sha,
                'base_sha256': before_sha,
                'updated_at': datetime.now(timezone.utc).isoformat(),
            })
            summary['status'] = 'staged'
            summary['reason'] = 'DFO.exe is running; will auto-apply on next client launch'
            summary['staged_pvf'] = str(staged_pvf)
            summary['before_sha256'] = before_sha
            summary['staged_sha256'] = after_sha
            return summary

        core.file_copy(staged_pvf, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('live Script.pvf SHA mismatch after write')
        STAGE_MANIFEST.unlink(missing_ok=True)
        staged_pvf.unlink(missing_ok=True)
        sw_updated = _update_swindler_marker(after_sha)

        summary['status'] = 'applied'
        summary['before_sha256'] = before_sha
        summary['after_sha256'] = after_sha
        summary['swindler_marker_updated'] = sw_updated
        summary['updated_at'] = datetime.now(timezone.utc).isoformat()
        MANIFEST_PATH.write_text(json.dumps(summary, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
        return summary


def apply_staged_if_pending() -> str | None:
    if not STAGE_MANIFEST.is_file() or core.client_up():
        return None
    meta = core.read(STAGE_MANIFEST)
    staged_pvf = Path(meta['staged_pvf'])
    target_pvf = Path(meta['target_pvf'])
    expected_sha = meta['staged_sha256']
    if not staged_pvf.is_file() or core.digest(staged_pvf) != expected_sha:
        STAGE_MANIFEST.unlink(missing_ok=True)
        return None
    if target_pvf.is_file() and core.digest(target_pvf) == expected_sha:
        STAGE_MANIFEST.unlink(missing_ok=True)
        staged_pvf.unlink(missing_ok=True)
        _update_swindler_marker(expected_sha)
        return None
    core.file_copy(staged_pvf, target_pvf)
    if core.digest(target_pvf) != expected_sha:
        raise RuntimeError('staged Event 612 Script.pvf checksum mismatch after apply')
    STAGE_MANIFEST.unlink(missing_ok=True)
    staged_pvf.unlink(missing_ok=True)
    _update_swindler_marker(expected_sha)
    return '已自动应用夏日签到（Event 612）全量补丁至 Script.pvf'


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    g = ap.add_mutually_exclusive_group(required=True)
    g.add_argument('--dry-run', action='store_true')
    g.add_argument('--apply', action='store_true')
    g.add_argument('--apply-staged', action='store_true')
    args = ap.parse_args()
    if args.apply_staged:
        print(apply_staged_if_pending() or 'no pending staged patch')
        return 0
    print(json.dumps(run(apply=args.apply), ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
