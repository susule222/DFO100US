# -*- coding: utf-8 -*-
r"""Patch live Script.pvf so Event 617 (Legend of Bits / 像素勇士) initializes and opens cleanly.

Root causes verified against DFO_unpacked.exe + live Script.pvf:
  1. `live/event/kor/2021/1021_legendofbits/evt/legendofbitsevent.evt` carries
     `[do not initialize client]` (tag 0xfa2), which sets `[Event617Data + 0x48] = 0`
     at `0x1455d641b`, causing `0x140523010` to return 0 so:
       - `Event617::OnEventStart` skips `LegendOfBitsManager::Initialize()`;
       - `NOTI 2157` drops the server's pixel trial snapshot;
       - `CUIEventLegendOfBits::Open` (`0x1404750cd`) returns false silently.
  2. Its `[event period]` dates are expired (`2022-05-17 09:00:00` .. `2022-06-28 09:00:00`).
     This tool reuses the existing active `'2026-12-01 08:00:00'` and `'2027-01-05 08:00:00'`
     5-byte token cells from `summerattendanceevent.evt` in the same PVF.

All non-target 5-byte token cells are preserved verbatim, strict post-merge token
read-back verification is performed, and a rollback backup is stored before installing.
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

EVT_ENTRY = 'live/event/kor/2021/1021_legendofbits/evt/legendofbitsevent.evt'
SUMMER_EVT_ENTRY = 'live/event/kor/2021/0722_summer2021attendance/summerattendanceevent.evt'
TARGET_ENTRIES = (EVT_ENTRY, SUMMER_EVT_ENTRY)

EXPECTED_PERIOD_START = '2026-12-01 08:00:00'
EXPECTED_PERIOD_END = '2027-01-05 08:00:00'

STAGE_DIR = ROOT / 'runtime' / 'pixel-pvf-fix-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'pixel-pvf-fix-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'


def patch_legendofbits_evt(
    raw: bytes,
    tokens: list[dict],
    period_cells: tuple[bytes, bytes] | None = None,
) -> tuple[bytes, dict]:
    """Strip `[do not initialize client]` and optionally update `[event period]` date cells."""
    if not raw or len(raw) % 5 != 0:
        raise ValueError(f'invalid compiled script length {len(raw)} (must be non-empty multiple of 5)')
    if len(tokens) != len(raw) // 5:
        raise ValueError(f'token count {len(tokens)} does not match byte cell count {len(raw) // 5}')

    if period_cells is not None:
        if len(period_cells) != 2:
            raise ValueError('period_cells must be a 2-tuple of 5-byte cells')
        start_cell, end_cell = period_cells
        if len(start_cell) != 5 or start_cell[0] != 6 or len(end_cell) != 5 or end_cell[0] != 6:
            raise ValueError('period_cells entries must be 5-byte type-6 string tokens')
        if (
            len(tokens) < 3
            or tokens[0].get('type') != 3
            or tokens[0].get('text') != '[event period]'
            or tokens[1].get('type') != 6
            or tokens[2].get('type') != 6
        ):
            raise ValueError(f'unexpected [event period] header tokens: {tokens[:3]!r}')

    out = bytearray()
    removed = 0
    period_updated = 0
    for idx, tok in enumerate(tokens):
        cell = raw[idx * 5 : (idx + 1) * 5]
        if tok.get('type') == 3 and tok.get('text') == '[do not initialize client]':
            removed += 1
            continue
        if period_cells is not None and idx == 1:
            replacement = period_cells[0]
            if cell != replacement:
                period_updated += 1
            out.extend(replacement)
            continue
        if period_cells is not None and idx == 2:
            replacement = period_cells[1]
            if cell != replacement:
                period_updated += 1
            out.extend(replacement)
            continue
        out.extend(cell)

    summary = {
        'removed_do_not_init': removed,
        'period_cells_updated': period_updated,
        'orig_len': len(raw),
        'patched_len': len(out),
    }
    return bytes(out), summary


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


def _extract_evt_entries(inner_pvf: Path, out_dir: Path) -> dict[str, tuple[bytes, list[dict]]]:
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

    out: dict[str, tuple[bytes, list[dict]]] = {}
    for idx, entry in enumerate(TARGET_ENTRIES):
        name = Path(entry).name
        bf = out_dir / f'{idx:02d}-{name}.bin'
        tf = out_dir / f'{idx:02d}-{name}.tokens.json'
        if not bf.is_file() or not tf.is_file():
            raise FileNotFoundError(f'PVF 缺少活动脚本或其 tokens：{entry}')
        out[entry] = (bf.read_bytes(), json.loads(tf.read_text(encoding='utf-8')))
    return out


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
        extracted = _extract_evt_entries(inner_source, ext_dir)
        orig_raw, orig_tokens = extracted[EVT_ENTRY]
        summer_raw, summer_tokens = extracted[SUMMER_EVT_ENTRY]
        period_cells = _extract_summer_period_cells(summer_raw, summer_tokens)

        patched_raw, summary = patch_legendofbits_evt(orig_raw, orig_tokens, period_cells=period_cells)
        if patched_raw == orig_raw and inner_override is None:
            return {
                'status': 'already_patched',
                'sha256': before_sha,
                'removed_do_not_init': 0,
                'event_period': [EXPECTED_PERIOD_START, EXPECTED_PERIOD_END],
                'evt_len': len(orig_raw),
            }

        ov = tmp / 'legendofbitsevent.evt'
        ov.write_bytes(patched_raw)
        plan_file = tmp / 'plan.json'
        plan_file.write_text(
            json.dumps({
                'layers': [{
                    'path': EVT_ENTRY,
                    'source': str(ov),
                    'mod_id': 'pixel-event617-enable',
                    'priority': 0,
                }],
            }, ensure_ascii=False),
            encoding='utf-8',
        )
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
        verified = _extract_evt_entries(merged_inner, verify_dir)
        v_raw, v_tokens = verified[EVT_ENTRY]
        if v_raw != patched_raw:
            raise RuntimeError(f'合并后字节读回不一致: got={len(v_raw)} want={len(patched_raw)}')
        if any(t.get('text') == '[do not initialize client]' for t in v_tokens):
            raise RuntimeError('合并后仍存在 [do not initialize client]')
        if len(v_tokens) < 5 or [v_tokens[i].get('text') for i in range(3)] != [
            '[event period]',
            EXPECTED_PERIOD_START,
            EXPECTED_PERIOD_END,
        ]:
            raise RuntimeError(f'合并后活动时间校对失败: {v_tokens[:5]!r}')
        if (
            v_tokens[3].get('type') != 3
            or v_tokens[3].get('text') != '[default gold]'
            or v_tokens[4].get('type') != 0
            or v_tokens[4].get('value') != 500
        ):
            raise RuntimeError(f'合并后 [default gold] 校对失败: {v_tokens[3:5]!r}')

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    result_base = {
        'removed_do_not_init': summary['removed_do_not_init'],
        'period_cells_updated': summary['period_cells_updated'],
        'event_period': [EXPECTED_PERIOD_START, EXPECTED_PERIOD_END],
        'orig_len': summary['orig_len'],
        'patched_len': summary['patched_len'],
        'before_sha256': before_sha,
        'after_sha256': after_sha,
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
        description='Remove [do not initialize client] and update [event period] for Event 617 in live Script.pvf'
    )
    p.add_argument('--stage-only', action='store_true', help='Build and verify without replacing live Script.pvf')
    p.add_argument('--rollback', action='store_true', help='Restore original Script.pvf from backup')
    p.add_argument('--inner-source', type=Path, default=None, help='Optional baseline inner PVF path')
    args = p.parse_args()
    if args.rollback:
        result = rollback_live_pvf()
    else:
        result = build_and_apply(stage_only=args.stage_only, inner_override=args.inner_source)
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
