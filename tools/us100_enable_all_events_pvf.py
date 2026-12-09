# -*- coding: utf-8 -*-
r"""Rebase expired `[event period]`, `[count down target time]`, and `[control panel]`
date tokens across all safe US100 `list/event.lst` `.evt` files in live `Script.pvf`.

Reuses the existing active `'2026-12-01 08:00:00'` and `'2027-01-05 08:00:00'` 5-byte
token cells from `summerattendanceevent.evt` without mutating `stringtable.bin`.
Preserves all other 5-byte token cells verbatim and performs post-merge token
read-back verification and atomic backup/rollback.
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

SUMMER_EVT_ENTRY = 'live/event/kor/2021/0722_summer2021attendance/summerattendanceevent.evt'
EXPECTED_PERIOD_START = '2026-12-01 08:00:00'
EXPECTED_PERIOD_END = '2027-01-05 08:00:00'

TARGET_EVT_ENTRIES = (
    'live/event/kor/2021/0805_16thevent/musicfestival/musicfestivalevent.evt',
    'live/event/kor/2021/0916_aradwanderingwithdanjin/epicdropbuffevent.evt',
    'live/event/kor/2021/0916_aradwanderingwithdanjin/jarshopevent.evt',
    'live/event/kor/2021/1216_dalbi/weeklytimeattendanceevent.evt',
    'live/event/kor/2021/1223_assaultready/dailygiftevent.evt',
    'live/event/kor/2022/0113_newbiefestival/newfriendhighfiveevent.evt',
    'live/event/kor/2022/0113_newbiefestival/newbiepartyeventscript.evt',
    'live/event/kor/2022/0210_valentineandwhiteday/valentineandwhiteday.evt',
    'live/event/kor/2022/0224_attendancewar/attendancewarevent.evt',
    'live/event/kor/2022/0414_presentformintai/presentformintai.evt',
    'live/event/kor/2022/0707_himanstellanewsong/himanstellanewsong.evt',
    'live/event/kor/2022/0804_thingsspecialmission/dnf17thbirthdayevent.evt',
    'live/event/kor/2022/1103_newaradpass/newaradpassevent.evt',
    'live/event/kor/2021/1118_roadmap/jobsupportevent.evt',
    'live/event/kor/2022/0113_newcharacterpass/newcharacterpassevent.evt',
)

ALL_EXTRACT_ENTRIES = (SUMMER_EVT_ENTRY,) + TARGET_EVT_ENTRIES
_DATE_RE = re.compile(r'^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$')

STAGE_DIR = ROOT / 'runtime' / 'all-events-pvf-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'all-events-pvf-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'


def _is_date_token(tok: dict) -> bool:
    return tok.get('type') == 6 and isinstance(tok.get('text'), str) and bool(_DATE_RE.match(tok['text']))


def patch_evt_dates(
    raw: bytes,
    tokens: list[dict],
    period_cells: tuple[bytes, bytes],
) -> tuple[bytes, dict]:
    """Update `[event period]`, `[count down target time]`, and `[control panel]` date cells."""
    if not raw or len(raw) % 5 != 0:
        raise ValueError(f'invalid compiled script length {len(raw)} (must be non-empty multiple of 5)')
    if len(tokens) != len(raw) // 5:
        raise ValueError(f'token count {len(tokens)} does not match byte cell count {len(raw) // 5}')
    if len(period_cells) != 2:
        raise ValueError('period_cells must be a 2-tuple of 5-byte cells')
    start_cell, end_cell = period_cells
    if len(start_cell) != 5 or start_cell[0] != 6 or len(end_cell) != 5 or end_cell[0] != 6:
        raise ValueError('period_cells entries must be 5-byte type-6 string tokens')

    out = bytearray(raw)
    replacements: dict[int, bytes] = {}
    matched_tags = 0

    for i, tok in enumerate(tokens):
        if tok.get('type') != 3:
            continue
        tag = tok.get('text')
        if tag == '[event period]' and i + 2 < len(tokens):
            if tokens[i + 1].get('type') == 6 and tokens[i + 2].get('type') == 6:
                replacements[i + 1] = start_cell
                replacements[i + 2] = end_cell
                matched_tags += 1
        elif tag == '[count down target time]' and i + 1 < len(tokens):
            if tokens[i + 1].get('type') == 6:
                replacements[i + 1] = end_cell
                matched_tags += 1
        elif tag == '[control panel]' and i + 3 < len(tokens):
            if _is_date_token(tokens[i + 2]) and _is_date_token(tokens[i + 3]):
                replacements[i + 2] = start_cell
                replacements[i + 3] = end_cell
                matched_tags += 1

    updated = 0
    for idx, cell in replacements.items():
        pos = idx * 5
        if out[pos : pos + 5] != cell:
            out[pos : pos + 5] = cell
            updated += 1

    return bytes(out), {
        'matched_tags': matched_tags,
        'cells_updated': updated,
        'len': len(raw),
    }


def _extract_summer_period_cells(summer_raw: bytes, summer_tokens: list[dict]) -> tuple[bytes, bytes]:
    if len(summer_raw) < 15 or len(summer_raw) % 5 != 0 or len(summer_tokens) != len(summer_raw) // 5:
        raise RuntimeError('summerattendanceevent.evt 格式异常')
    if (
        summer_tokens[0].get('type') != 3
        or summer_tokens[0].get('text') != '[event period]'
        or summer_tokens[1].get('type') != 6
        or summer_tokens[1].get('text') != EXPECTED_PERIOD_START
        or summer_tokens[2].get('type') != 6
        or summer_tokens[2].get('text') != EXPECTED_PERIOD_END
    ):
        raise RuntimeError(f'summerattendanceevent.evt 活动时间不符合预期: {summer_tokens[:3]!r}')
    return summer_raw[5:10], summer_raw[10:15]


def _extract_entries(inner_pvf: Path, entries: tuple[str, ...], out_dir: Path) -> dict[str, tuple[bytes, list[dict]]]:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', ','.join(entries),
            '-tokens',
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 提取失败：' + (res.stderr or res.stdout or '')[-600:])

    out: dict[str, tuple[bytes, list[dict]]] = {}
    for idx, entry in enumerate(entries):
        name = Path(entry).name
        bf = out_dir / f'{idx:02d}-{name}.bin'
        tf = out_dir / f'{idx:02d}-{name}.tokens.json'
        if not bf.is_file() or not tf.is_file():
            raise FileNotFoundError(f'PVF 缺少活动脚本或其 tokens：{entry}')
        out[entry] = (bf.read_bytes(), json.loads(tf.read_text(encoding='utf-8')))
    return out


def _verify_patched_tokens(entry: str, tokens: list[dict]) -> None:
    checked = 0
    for i, tok in enumerate(tokens):
        if tok.get('type') != 3:
            continue
        tag = tok.get('text')
        if tag == '[event period]' and i + 2 < len(tokens):
            if tokens[i + 1].get('text') != EXPECTED_PERIOD_START or tokens[i + 2].get('text') != EXPECTED_PERIOD_END:
                raise RuntimeError(f'{entry} [event period] 校对失败: {tokens[i:i+3]!r}')
            checked += 1
        elif tag == '[count down target time]' and i + 1 < len(tokens):
            if tokens[i + 1].get('text') != EXPECTED_PERIOD_END:
                raise RuntimeError(f'{entry} [count down target time] 校对失败: {tokens[i:i+2]!r}')
            checked += 1
        elif tag == '[control panel]' and i + 3 < len(tokens) and _is_date_token(tokens[i + 2]):
            if tokens[i + 2].get('text') != EXPECTED_PERIOD_START or tokens[i + 3].get('text') != EXPECTED_PERIOD_END:
                raise RuntimeError(f'{entry} [control panel] 校对失败: {tokens[i:i+4]!r}')
            checked += 1
    if checked == 0:
        raise RuntimeError(f'{entry} 未检测到预期日期标签')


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
    if not backup_pvf.is_file():
        raise FileNotFoundError(f'未找到备份文件：{backup_pvf}')
    if core.digest(backup_pvf) != expected:
        raise RuntimeError('备份 Script.pvf 校验和不匹配，中止回滚')
    core.file_copy(backup_pvf, live_pvf)
    if core.digest(live_pvf) != expected:
        raise RuntimeError('回滚写入后校验和不匹配')
    return {'status': 'rolled_back', 'live_pvf': str(live_pvf), 'sha256': expected}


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
        extracted = _extract_entries(inner_source, ALL_EXTRACT_ENTRIES, ext_dir)
        summer_raw, summer_tokens = extracted[SUMMER_EVT_ENTRY]
        period_cells = _extract_summer_period_cells(summer_raw, summer_tokens)

        layers = []
        patched_map: dict[str, bytes] = {}
        file_summaries: dict[str, dict] = {}
        ov_dir = tmp / 'overlays'
        ov_dir.mkdir()

        for idx, entry in enumerate(TARGET_EVT_ENTRIES):
            orig_raw, orig_tokens = extracted[entry]
            patched_raw, summary = patch_evt_dates(orig_raw, orig_tokens, period_cells)
            if summary['matched_tags'] == 0:
                raise RuntimeError(f'{entry} 未匹配到可更新的日期字段')
            file_summaries[entry] = summary
            if patched_raw != orig_raw:
                ov = ov_dir / f'{idx:02d}-{Path(entry).name}'
                ov.write_bytes(patched_raw)
                patched_map[entry] = patched_raw
                layers.append({
                    'path': entry,
                    'source': str(ov),
                    'mod_id': 'all-events-period-enable',
                    'priority': idx,
                })

        if not layers and inner_override is None:
            return {
                'status': 'already_patched',
                'sha256': before_sha,
                'event_period': [EXPECTED_PERIOD_START, EXPECTED_PERIOD_END],
                'checked_entries': len(TARGET_EVT_ENTRIES),
                'updated_entries': 0,
            }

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
        verified = _extract_entries(merged_inner, TARGET_EVT_ENTRIES, verify_dir)
        for entry in TARGET_EVT_ENTRIES:
            v_raw, v_tokens = verified[entry]
            expected_raw = patched_map.get(entry, extracted[entry][0])
            if v_raw != expected_raw:
                raise RuntimeError(f'{entry} 合并后字节读回不一致: got={len(v_raw)} want={len(expected_raw)}')
            _verify_patched_tokens(entry, v_tokens)

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    result_base = {
        'event_period': [EXPECTED_PERIOD_START, EXPECTED_PERIOD_END],
        'checked_entries': len(TARGET_EVT_ENTRIES),
        'updated_entries': len(layers),
        'before_sha256': before_sha,
        'after_sha256': after_sha,
        'files': file_summaries,
        'merge_report': merge_report,
    }

    if not stage_only and not core.client_up():
        backup_pvf = _backup_live_pvf(live_pvf, before_sha)
        core.file_copy(staged_pvf, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('写入 Script.pvf 校验失败')
        staged_pvf.unlink(missing_ok=True)
        STAGE_MANIFEST.unlink(missing_ok=True)
        return {
            'status': 'installed',
            'backup_pvf': str(backup_pvf),
            **result_base,
        }

    core.atomic(STAGE_MANIFEST, {
        'live_pvf': str(live_pvf),
        'staged_pvf': str(staged_pvf),
        **result_base,
    })
    return {
        'status': 'staged_pending_client_close',
        'staged_pvf': str(staged_pvf),
        **result_base,
    }


def main():
    p = argparse.ArgumentParser(
        description='Rebase event dates for all safe US100 list/event.lst entries in live Script.pvf'
    )
    p.add_argument('--stage-only', action='store_true', help='Build and verify without replacing live Script.pvf')
    p.add_argument('--rollback', action='store_true', help='Restore Script.pvf from all-events backup')
    p.add_argument('--inner-source', type=Path, default=None, help='Optional baseline inner PVF path')
    args = p.parse_args()
    if args.rollback:
        result = rollback_live_pvf()
    else:
        result = build_and_apply(stage_only=args.stage_only, inner_override=args.inner_source)
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
