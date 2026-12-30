# -*- coding: utf-8 -*-
r"""Patch US100 `Script.pvf` for Event 802 (New Character / Blitz Pass) EXP bar.

Removes the `[univ pass tag]` 5-byte token cell from
`live/event/kor/2022/0113_newcharacterpass/newcharacterpassevent.evt`.

In US100 `DFO.exe`:
- `NewCharacterPassEvent::LoadScript` writes `[pass level info]` (`1..40`) into
  `[this + 0x94 + level*4]`.
- `[univ pass tag]` sets `this+0x254 = 1`, which makes `GetLevelThreshold` and
  `GetLevelByExp` read `[this + 0x110 + level*4]` instead, returning `0` for
  levels 10..40 and rendering `9000 / 0` on the Lv.22 EXP bar.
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

EVT_ENTRY = 'live/event/kor/2022/0113_newcharacterpass/newcharacterpassevent.evt'
UNIV_TAG = '[univ pass tag]'
EXPECTED_PERIOD_START = '2026-12-01 08:00:00'
EXPECTED_PERIOD_END = '2027-01-05 08:00:00'
EXPECTED_LEVEL_XP = {
    1: 0,
    22: 8900,
    23: 9500,
    40: 20700,
}

STAGE_DIR = ROOT / 'runtime' / 'ev802-pass-exp-pvf-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'ev802-pass-exp-pvf-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'


def _extract_pass_level_info(tokens: list[dict]) -> dict[int, int]:
    for i, tok in enumerate(tokens):
        if tok.get('type') == 3 and tok.get('text') == '[pass level info]':
            j = i + 1
            nums: list[int] = []
            while j < len(tokens):
                t = tokens[j]
                if t.get('type') == 3 and t.get('text') == '[/pass level info]':
                    break
                if t.get('type') != 0:
                    raise ValueError(f'unexpected non-int token inside [pass level info]: {t!r}')
                nums.append(int(t['value']))
                j += 1
            if j >= len(tokens):
                raise ValueError('unclosed [pass level info] block')
            if len(nums) % 2 != 0 or not nums:
                raise ValueError(f'invalid [pass level info] pair count: {len(nums)}')
            levels: dict[int, int] = {}
            for k in range(0, len(nums), 2):
                levels[nums[k]] = nums[k + 1]
            return levels
    raise ValueError('missing [pass level info] block')


def _validate_pass_levels(levels: dict[int, int]) -> None:
    if len(levels) != 40 or set(levels.keys()) != set(range(1, 41)):
        raise ValueError(f'unexpected [pass level info] level keys: count={len(levels)}')
    for lv, expected_xp in EXPECTED_LEVEL_XP.items():
        if levels.get(lv) != expected_xp:
            raise ValueError(f'unexpected Lv.{lv} threshold: got={levels.get(lv)} want={expected_xp}')


def strip_univ_pass_tag(raw: bytes, tokens: list[dict]) -> tuple[bytes, dict]:
    """Remove `[univ pass tag]` 5-byte cell(s) while preserving all other cells."""
    if not raw or len(raw) % 5 != 0:
        raise ValueError(f'invalid compiled script length {len(raw)} (must be non-empty multiple of 5)')
    cell_count = len(raw) // 5
    if len(tokens) != cell_count:
        raise ValueError(f'token count {len(tokens)} does not match byte cell count {cell_count}')

    levels = _extract_pass_level_info(tokens)
    _validate_pass_levels(levels)

    removed_indices = [
        idx
        for idx, tok in enumerate(tokens)
        if tok.get('type') == 3 and tok.get('text') == UNIV_TAG
    ]
    if not removed_indices:
        return raw, {
            'removed_count': 0,
            'removed_indices': [],
            'orig_len': len(raw),
            'new_len': len(raw),
            'max_level': 40,
            'lv22_xp': levels[22],
            'lv23_xp': levels[23],
            'lv40_xp': levels[40],
        }

    remove_set = set(removed_indices)
    out = bytearray()
    for idx in range(cell_count):
        if idx not in remove_set:
            pos = idx * 5
            out.extend(raw[pos : pos + 5])

    patched_raw = bytes(out)
    return patched_raw, {
        'removed_count': len(removed_indices),
        'removed_indices': removed_indices,
        'orig_len': len(raw),
        'new_len': len(patched_raw),
        'max_level': 40,
        'lv22_xp': levels[22],
        'lv23_xp': levels[23],
        'lv40_xp': levels[40],
    }


def _verify_patched_tokens(tokens: list[dict]) -> None:
    for tok in tokens:
        if tok.get('type') == 3 and tok.get('text') == UNIV_TAG:
            raise RuntimeError(f'{EVT_ENTRY} 仍包含 {UNIV_TAG}')

    levels = _extract_pass_level_info(tokens)
    _validate_pass_levels(levels)

    period_ok = False
    for i, tok in enumerate(tokens):
        if (
            tok.get('type') == 3
            and tok.get('text') == '[control panel]'
            and i + 3 < len(tokens)
            and tokens[i + 2].get('type') == 6
            and tokens[i + 2].get('text') == EXPECTED_PERIOD_START
            and tokens[i + 3].get('type') == 6
            and tokens[i + 3].get('text') == EXPECTED_PERIOD_END
        ):
            period_ok = True
            break
    if not period_ok:
        raise RuntimeError(
            f'{EVT_ENTRY} [control panel] 活动时间未保持为 {EXPECTED_PERIOD_START}..{EXPECTED_PERIOD_END}'
        )


def _extract_entry(inner_pvf: Path, out_dir: Path) -> tuple[bytes, list[dict]]:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', EVT_ENTRY,
            '-tokens',
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 提取失败：' + (res.stderr or res.stdout or '')[-600:])

    bf = out_dir / '00-newcharacterpassevent.evt.bin'
    tf = out_dir / '00-newcharacterpassevent.evt.tokens.json'
    if not bf.is_file() or not tf.is_file():
        raise FileNotFoundError(f'PVF 缺少目标文件或其 tokens：{EVT_ENTRY}')
    return bf.read_bytes(), json.loads(tf.read_text(encoding='utf-8'))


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
        orig_raw, orig_tokens = _extract_entry(inner_source, ext_dir)
        patched_raw, summary = strip_univ_pass_tag(orig_raw, orig_tokens)

        if summary['removed_count'] == 0 and inner_override is None:
            _verify_patched_tokens(orig_tokens)
            return {
                'status': 'already_patched',
                'sha256': before_sha,
                **summary,
            }

        ov_dir = tmp / 'overlays'
        ov_dir.mkdir()
        ov_file = ov_dir / 'newcharacterpassevent.evt'
        ov_file.write_bytes(patched_raw)
        layers = [{
            'path': EVT_ENTRY,
            'source': str(ov_file),
            'mod_id': 'ev802-pass-exp-fix',
            'priority': 0,
        }]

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
        v_raw, v_tokens = _extract_entry(merged_inner, verify_dir)
        if v_raw != patched_raw:
            raise RuntimeError(f'{EVT_ENTRY} 合并后字节读回不一致: got={len(v_raw)} want={len(patched_raw)}')
        _verify_patched_tokens(v_tokens)

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    result_base = {
        'entry': EVT_ENTRY,
        'before_sha256': before_sha,
        'after_sha256': after_sha,
        **summary,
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
        description='Fix Blitz Pass (Event 802) EXP bar by removing [univ pass tag] from live Script.pvf'
    )
    p.add_argument('--stage-only', action='store_true', help='Build and verify without replacing live Script.pvf')
    p.add_argument('--rollback', action='store_true', help='Restore Script.pvf from ev802-pass-exp backup')
    p.add_argument('--inner-source', type=Path, default=None, help='Optional baseline inner PVF path')
    args = p.parse_args()
    if args.rollback:
        result = rollback_live_pvf()
    else:
        result = build_and_apply(stage_only=args.stage_only, inner_override=args.inner_source)
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
