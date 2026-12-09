# -*- coding: utf-8 -*-
"""Patch US100 Script.pvf for Event 500 (Forge of Souls / Anvil of Souls).

Fixes three client-side Event 500 defects verified against DFO.exe:
1. `event/upgradablestoneeventscript.evt`:
   - DFO.exe (`UpgradableStoneEventScript::Load` @ 0x145482dcb..0x145483123)
     expects `[upgrade base item index]` to contain `[id] <slotIdx>` and
     `[item index list] <id0>..<id15>` for slots 0, 1, 2. The stock 2021 flat
     list (`50060800..50060815`) caused an empty slot-0 map and missing slots
     1/2, leaving the anvil and slot tooltips stuck on `+0 变化的灵魂石`.
   - Rebase `[event period]` from `2021-06-11..2021-09-17` to the active
     `2026-12-01 08:00:00` .. `2027-01-05 08:00:00` window.
2. `ui/event/20200709_forgeofsouls/upgrade_and_spec.xui`:
   - Replace stale 2020 item placeholders (`material_item=10316934`,
     `base_item=10316935`, `base_item_0..2=10316945..10316947`) with
     `50060799` / `50060800`.
3. `string/stackable.uv.str`:
   - Clean stale 2021 maintenance dates (`AUG 10、2021` / `JUL 27`) from
     `explain_50060800..explain_50060815`.
   - Fix garbled locked-slot fallback names `name_10334957..name_10334959`
     used by Window 0x2ab when a slot is uninitialized/locked.
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

EVT_ENTRY = 'event/upgradablestoneeventscript.evt'
XUI_ENTRY = 'ui/event/20200709_forgeofsouls/upgrade_and_spec.xui'
STR_ENTRY = 'string/stackable.uv.str'

EXPECTED_PERIOD_START = '2026-12-01 08:00:00'
EXPECTED_PERIOD_END = '2027-01-05 08:00:00'
BASE_STONE_IDS = tuple(range(50060800, 50060816))
SLOT_IDS = (0, 1, 2)

STALE_DATE_CLAUSE = (
    r'可在 AUG 10、2021 维护前，或在使用灵魂提取功能前使用。\n'
    r'“灵魂提取”功能可从 JUL 27 维护阶段开始使用。'
)
CLEAN_DATE_CLAUSE = (
    r'可在活动期间或使用灵魂提取功能前持续强化。\n'
    r'达到 +1 以上即可使用“灵魂提取”功能。'
)
SLOT_NAME_UPDATES = {
    'name_10334957': '第一颗变化之魂石',
    'name_10334958': '第二颗变化之魂石',
    'name_10334959': '第三颗变化之魂石',
}

XUI_ITEM_PATCHES = (
    ('material_item', '10316934', '50060799'),
    ('base_item', '10316935', '50060800'),
    ('base_item_0', '10316945', '50060800'),
    ('base_item_1', '10316946', '50060800'),
    ('base_item_2', '10316947', '50060800'),
)

STAGE_DIR = ROOT / 'runtime' / 'ev500-pvf-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'ev500-pvf-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'


def _format_token(tok: dict) -> str:
    t = tok.get('type')
    if t == 0:
        return str(int(tok['value']))
    if t == 2:
        return repr(float(tok['number']))
    if t == 3:
        return tok['text']
    if t == 6:
        return f"`{tok['text']}`"
    if t == 8:
        return tok['reference']
    raise ValueError(f'unsupported PVF token type {t}: {tok!r}')


def _is_evt_already_patched(tokens: list[dict]) -> bool:
    has_period = False
    slot_lists: dict[int, list[int]] = {}
    i = 0
    while i < len(tokens):
        tok = tokens[i]
        if tok.get('type') == 3 and tok.get('text') == '[event period]':
            if (
                i + 2 < len(tokens)
                and tokens[i + 1].get('type') == 6
                and tokens[i + 1].get('text') == EXPECTED_PERIOD_START
                and tokens[i + 2].get('type') == 6
                and tokens[i + 2].get('text') == EXPECTED_PERIOD_END
            ):
                has_period = True
        elif tok.get('type') == 3 and tok.get('text') == '[upgrade base item index]':
            j = i + 1
            while j < len(tokens) and not (
                tokens[j].get('type') == 3 and tokens[j].get('text') == '[/upgrade base item index]'
            ):
                j += 1
            block = tokens[i + 1 : j]
            if (
                len(block) == 4 + len(BASE_STONE_IDS)
                and block[0].get('type') == 3
                and block[0].get('text') == '[id]'
                and block[1].get('type') == 0
                and block[2].get('type') == 3
                and block[2].get('text') == '[item index list]'
                and block[-1].get('type') == 3
                and block[-1].get('text') == '[/item index list]'
            ):
                sid = int(block[1]['value'])
                items = [int(b['value']) for b in block[3:-1] if b.get('type') == 0]
                if len(items) == len(BASE_STONE_IDS):
                    slot_lists[sid] = items
            i = j
        i += 1

    return has_period and all(
        slot_lists.get(sid) == list(BASE_STONE_IDS) for sid in SLOT_IDS
    ) and len(slot_lists) == len(SLOT_IDS)


def rebuild_ev500_evt_text(tokens: list[dict]) -> tuple[str, dict]:
    """Rebuild `event/upgradablestoneeventscript.evt` script text with active dates
    and 3 `[upgrade base item index]` slot blocks (`[id]` 0..2 + `[item index list]`)."""
    if not tokens:
        raise ValueError('empty token stream for upgradablestoneeventscript.evt')

    if _is_evt_already_patched(tokens):
        return _tokens_to_script_text(tokens), {'changed': False, 'slots': list(SLOT_IDS)}

    out_tokens: list[dict] = []
    period_updated = False
    base_blocks_replaced = False
    i = 0
    while i < len(tokens):
        tok = tokens[i]
        t_type = tok.get('type')
        t_text = tok.get('text')
        if t_type == 3 and t_text == '[event period]' and i + 2 < len(tokens):
            out_tokens.append(tok)
            out_tokens.append({'type': 6, 'text': EXPECTED_PERIOD_START})
            out_tokens.append({'type': 6, 'text': EXPECTED_PERIOD_END})
            if tokens[i + 1].get('type') == 6 and tokens[i + 2].get('type') == 6:
                i += 3
                if i < len(tokens) and tokens[i].get('type') == 3 and tokens[i].get('text') == '[/event period]':
                    out_tokens.append(tokens[i])
                    i += 1
                period_updated = True
                continue
        if t_type == 3 and t_text == '[upgrade base item index]':
            j = i + 1
            while j < len(tokens) and not (
                tokens[j].get('type') == 3 and tokens[j].get('text') == '[/upgrade base item index]'
            ):
                j += 1
            if j >= len(tokens):
                raise ValueError('unclosed [upgrade base item index] block')
            # Skip any subsequent already-present [upgrade base item index] blocks
            while (
                j + 1 < len(tokens)
                and tokens[j + 1].get('type') == 3
                and tokens[j + 1].get('text') == '[upgrade base item index]'
            ):
                k = j + 2
                while k < len(tokens) and not (
                    tokens[k].get('type') == 3 and tokens[k].get('text') == '[/upgrade base item index]'
                ):
                    k += 1
                if k >= len(tokens):
                    raise ValueError('unclosed [upgrade base item index] block')
                j = k

            if not base_blocks_replaced:
                for sid in SLOT_IDS:
                    out_tokens.append({'type': 3, 'text': '[upgrade base item index]'})
                    out_tokens.append({'type': 3, 'text': '[id]'})
                    out_tokens.append({'type': 0, 'value': sid})
                    out_tokens.append({'type': 3, 'text': '[item index list]'})
                    for item_id in BASE_STONE_IDS:
                        out_tokens.append({'type': 0, 'value': item_id})
                    out_tokens.append({'type': 3, 'text': '[/item index list]'})
                    out_tokens.append({'type': 3, 'text': '[/upgrade base item index]'})
                base_blocks_replaced = True
            i = j + 1
            continue

        out_tokens.append(tok)
        i += 1

    if not period_updated:
        raise ValueError('did not find [event period] in upgradablestoneeventscript.evt')
    if not base_blocks_replaced:
        raise ValueError('did not find [upgrade base item index] in upgradablestoneeventscript.evt')

    return _tokens_to_script_text(out_tokens), {
        'changed': True,
        'period_updated': period_updated,
        'slots': list(SLOT_IDS),
    }


def _tokens_to_script_text(tokens: list[dict]) -> str:
    lines: list[str] = []
    cur: list[str] = []
    for tok in tokens:
        t = tok.get('type')
        s = _format_token(tok)
        if t == 3:
            if cur:
                lines.append(' '.join(cur))
                cur = []
            lines.append(s)
        else:
            cur.append(s)
    if cur:
        lines.append(' '.join(cur))
    return '\r\n'.join(lines) + '\r\n'


def patch_ev500_xui(text: str) -> tuple[str, dict]:
    """Update stale 2020 ItemIndex placeholders in `upgrade_and_spec.xui`."""
    out = text
    updated: list[str] = []
    for ctrl_id, old_idx, new_idx in XUI_ITEM_PATCHES:
        pattern = re.compile(
            rf'(<ItemControl\b[^>]*\bID="STR:{re.escape(ctrl_id)}"[^>]*\bItemIndex="NUM:)({re.escape(old_idx)}|{re.escape(new_idx)})(")'
        )
        m = pattern.search(out)
        if not m:
            raise ValueError(f'control {ctrl_id!r} with expected ItemIndex not found in upgrade_and_spec.xui')
        if m.group(2) == old_idx:
            out = pattern.sub(rf'\g<1>{new_idx}\g<3>', out, count=1)
            updated.append(f'{ctrl_id}:{old_idx}->{new_idx}')
    return out, {'changed': bool(updated), 'updated': updated}


def patch_ev500_stackable_str(text: str) -> tuple[str, dict]:
    """Clean stale 2021 dates on 50060800..50060815 and fix garbled locked-slot names."""
    lines = text.splitlines(keepends=True)
    out_lines: list[str] = []
    changed_pairs: list[tuple[str, str]] = []
    target_explains = {f'explain_{tid}' for tid in BASE_STONE_IDS}

    seen_keys: set[str] = set()
    for line in lines:
        if '>' not in line:
            out_lines.append(line)
            continue
        k, rest = line.split('>', 1)
        eol = ''
        if rest.endswith('\r\n'):
            val, eol = rest[:-2], '\r\n'
        elif rest.endswith('\n'):
            val, eol = rest[:-1], '\n'
        else:
            val = rest

        new_val = val
        if k in SLOT_NAME_UPDATES:
            seen_keys.add(k)
            new_val = SLOT_NAME_UPDATES[k]
        elif k in target_explains:
            seen_keys.add(k)
            if STALE_DATE_CLAUSE in new_val:
                new_val = new_val.replace(STALE_DATE_CLAUSE, CLEAN_DATE_CLAUSE)

        if new_val != val:
            changed_pairs.append((k, new_val))
        out_lines.append(f'{k}>{new_val}{eol}')

    missing = (target_explains | set(SLOT_NAME_UPDATES)) - seen_keys
    if missing:
        raise ValueError(f'missing expected stackable.uv.str keys: {sorted(missing)[:5]}')

    return ''.join(out_lines), {
        'changed': bool(changed_pairs),
        'updated_keys': [k for k, _ in changed_pairs],
        'changed_kv_lines': '\r\n'.join(f'{k}>{v}' for k, v in changed_pairs) + ('\r\n' if changed_pairs else ''),
    }


def _run_pvfinspect(inner_pvf: Path, entries: tuple[str, ...], out_dir: Path, tokens: bool = False) -> None:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    cmd = [
        str(go_bin), 'run', './cmd/pvfinspect',
        '-source', str(inner_pvf),
        '-files', ','.join(entries),
        '-output', str(out_dir),
    ]
    if tokens:
        cmd.append('-tokens')
    res = subprocess.run(
        cmd,
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 失败：' + (res.stderr or res.stdout or '')[-600:])


def _verify_merged(inner_pvf: Path, verify_dir: Path) -> None:
    _run_pvfinspect(inner_pvf, (EVT_ENTRY, XUI_ENTRY, STR_ENTRY), verify_dir, tokens=True)
    evt_tokens = json.loads((verify_dir / '00-upgradablestoneeventscript.evt.tokens.json').read_text(encoding='utf-8'))
    if not _is_evt_already_patched(evt_tokens):
        raise RuntimeError('post-merge verify failed: upgradablestoneeventscript.evt tokens mismatch')
    # Verify all existing <23::...> refs survived intact
    refs = {t.get('reference') for t in evt_tokens if t.get('type') == 8}
    for req_ref in ('<23::event_500_payback_mail_title_0>', '<23::event_500_change_mail_title_0>', '<23::event_500_question_msg>'):
        if req_ref not in refs:
            raise RuntimeError(f'post-merge verify failed: missing {req_ref}')

    xui_text = (verify_dir / '01-upgrade_and_spec.xui.txt').read_text(encoding='utf-8')
    _, xui_res = patch_ev500_xui(xui_text)
    if xui_res['changed']:
        raise RuntimeError(f'post-merge verify failed: XUI still has unpatched placeholders: {xui_res}')

    str_text = (verify_dir / '02-stackable.uv.str.txt').read_text(encoding='utf-8')
    _, str_res = patch_ev500_stackable_str(str_text)
    if str_res['changed']:
        raise RuntimeError(f'post-merge verify failed: stackable.uv.str still needs updates: {str_res["updated_keys"]}')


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


def rollback_live_pvf() -> dict:
    if core.client_up():
        raise RuntimeError('检测到 DFO.exe 正在运行，请先关闭游戏客户端再回滚 Script.pvf')
    if not BACKUP_MANIFEST.is_file():
        raise FileNotFoundError(f'未找到备份清单：{BACKUP_MANIFEST}')
    meta = core.read(BACKUP_MANIFEST)
    backup_pvf = Path(meta['backup_pvf'])
    live_pvf = Path(meta['live_pvf'])
    expected = meta['original_sha256']
    if core.digest(backup_pvf) != expected:
        raise RuntimeError('备份 Script.pvf 校验和不匹配，中止回滚')
    core.file_copy(backup_pvf, live_pvf)
    if core.digest(live_pvf) != expected:
        raise RuntimeError('回滚写入后校验和不匹配')
    return {'status': 'rolled_back', 'live_pvf': str(live_pvf), 'sha256': expected}


def check_or_apply(apply_live: bool = False, stage_only: bool = False, inner_override: Path | None = None) -> dict:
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

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        ext_dir = tmp / 'extracted'
        ext_dir.mkdir()
        _run_pvfinspect(inner_source, (EVT_ENTRY, XUI_ENTRY, STR_ENTRY), ext_dir, tokens=True)

        evt_tokens = json.loads((ext_dir / '00-upgradablestoneeventscript.evt.tokens.json').read_text(encoding='utf-8'))
        evt_text, evt_res = rebuild_ev500_evt_text(evt_tokens)

        xui_text = (ext_dir / '01-upgrade_and_spec.xui.txt').read_text(encoding='utf-8')
        new_xui_text, xui_res = patch_ev500_xui(xui_text)

        str_text = (ext_dir / '02-stackable.uv.str.txt').read_text(encoding='utf-8')
        _, str_res = patch_ev500_stackable_str(str_text)

        layers = []
        ov_dir = tmp / 'overlays'
        ov_dir.mkdir()
        if evt_res['changed']:
            evt_ov = ov_dir / 'upgradablestoneeventscript.evt'
            evt_ov.write_text(evt_text, encoding='utf-8', newline='')
            layers.append({'path': EVT_ENTRY, 'source': str(evt_ov), 'mod_id': 'ev500-soul-anvil', 'priority': 0})
        if xui_res['changed']:
            xui_ov = ov_dir / 'upgrade_and_spec.xui'
            xui_ov.write_text(new_xui_text, encoding='utf-8', newline='')
            layers.append({'path': XUI_ENTRY, 'source': str(xui_ov), 'mod_id': 'ev500-soul-anvil', 'priority': 1})
        if str_res['changed']:
            str_ov = ov_dir / 'stackable.uv.str'
            str_ov.write_text(str_res['changed_kv_lines'], encoding='utf-8', newline='')
            layers.append({'path': STR_ENTRY, 'source': str(str_ov), 'mod_id': 'ev500-soul-anvil', 'priority': 2})

        summary = {
            'evt': evt_res,
            'xui': xui_res,
            'str': {'changed': str_res['changed'], 'updated_keys': str_res['updated_keys']},
        }
        if not layers:
            return {'status': 'already_patched', 'sha256': before_sha, **summary}
        if not apply_live and not stage_only:
            return {'status': 'needs_patch', 'sha256': before_sha, **summary}

        merger = _ensure_merger_binary()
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

        verify_dir = tmp / 'verify'
        verify_dir.mkdir()
        _verify_merged(merged_inner, verify_dir)

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    result_base = {
        'before_sha256': before_sha,
        'after_sha256': after_sha,
        'merge_report': merge_report,
        **summary,
    }
    if apply_live and not stage_only and not core.client_up():
        backup_pvf = _backup_live_pvf(live_pvf, before_sha)
        core.file_copy(staged_pvf, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('写入 Script.pvf 校验失败')
        staged_pvf.unlink(missing_ok=True)
        STAGE_MANIFEST.unlink(missing_ok=True)
        return {'status': 'installed', 'backup_pvf': str(backup_pvf), **result_base}

    core.atomic(STAGE_MANIFEST, {'live_pvf': str(live_pvf), 'staged_pvf': str(staged_pvf), **result_base})
    return {'status': 'staged_pending_client_close', 'staged_pvf': str(staged_pvf), **result_base}


def main() -> None:
    p = argparse.ArgumentParser(description='Patch US100 Script.pvf for Event 500 (Forge of Souls)')
    g = p.add_mutually_exclusive_group()
    g.add_argument('--check', action='store_true', help='Read-only check')
    g.add_argument('--apply', action='store_true', help='Patch and install into live Script.pvf')
    g.add_argument('--stage-only', action='store_true', help='Build and verify without replacing live Script.pvf')
    g.add_argument('--rollback', action='store_true', help='Restore Script.pvf from backup')
    p.add_argument('--inner-source', type=Path, default=None, help='Optional baseline inner PVF path')
    args = p.parse_args()
    if args.rollback:
        res = rollback_live_pvf()
    else:
        res = check_or_apply(apply_live=args.apply, stage_only=args.stage_only, inner_override=args.inner_source)
    print(json.dumps(res, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
