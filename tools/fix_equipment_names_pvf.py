# -*- coding: utf-8 -*-
"""Patch US100 Script.pvf `string/equipment.uv.str` for missing chn_name_* keys.

Restores the 21 missing Chinese equipment name entries referenced by 24 Lv.100
`chn_*` event Epics in `Script.pvf` (including `chn_406010090` ->
`chn_name_406010090` = `精灵浮风棍 [活动]`).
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

STR_ENTRY = 'string/equipment.uv.str'

CHN_EQUIP_NAMES: dict[str, str] = {
    'chn_name_406040089': '世界树之精灵 [活动]',
    'chn_name_406040090': '纯白的祈祷 [活动]',
    'chn_name_406010090': '精灵浮风棍 [活动]',
    'chn_name_406010091': '混沌之种 [活动]',
    'chn_name_406020091': '火焰地狱 [活动]',
    'chn_name_406020092': '魔力之泉 : 加斯达利亚 [活动]',
    'chn_name_406000092': '歼灵灭魂矛 [活动]',
    'chn_name_406000093': '吟唱 : 不灭之魂 [活动]',
    'chn_name_406030101': '世界树的根须 [活动]',
    'chn_name_406030102': '银月的祝福 [活动]',
    'chn_name_401040099': '星之海 : 巴德纳尔 [活动]',
    'chn_name_401040100': '赤光剑路易纳斯 [活动]',
    'chn_name_401020103': '哈蒂 - 赎月者 [活动]',
    'chn_name_401020104': '骚动的冥焰 [活动]',
    'chn_name_401030106': '卡西姆的大剑 [活动]',
    'chn_name_401030107': '神之意象 [活动]',
    'chn_name_401010108': '太极天帝剑 [活动]',
    'chn_name_401010109': '前瞻守卫者 [活动]',
    'chn_name_401000112': '信念徽章 : 自由 [活动]',
    'chn_name_401000113': '战场的热血 : 安格巴迪 [活动]',
    'chn_name_400320126': '无言的猜忌 [活动]',
}

STAGE_DIR = ROOT / 'runtime' / 'equip-names-pvf-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'equip-names-pvf-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'


def parse_uv_str_utf16(raw: bytes, *, require_nul4: bool = True) -> dict[str, str]:
    """Parse a BOM-less UTF-16LE `.uv.str` payload into `{key: value}`."""
    if len(raw) % 2 != 0:
        raise ValueError(f'equipment.uv.str byte length must be even, got {len(raw)}')
    if require_nul4 and not raw.endswith(b'\x00\x00\x00\x00'):
        raise ValueError('equipment.uv.str missing 4-byte UTF-16LE NUL terminator')
    text = raw.decode('utf-16-le').rstrip('\x00')
    entries: dict[str, str] = {}
    for line in text.splitlines():
        if not line or line.startswith('//'):
            continue
        if '>' not in line:
            continue
        key, val = line.split('>', 1)
        if key:
            entries[key] = val
    return entries


def find_missing_or_mismatched_keys(
    entries: dict[str, str],
    expected: dict[str, str] = CHN_EQUIP_NAMES,
) -> dict[str, str]:
    """Return `{key: expected_value}` for missing or differing entries."""
    updates: dict[str, str] = {}
    for key, val in expected.items():
        if entries.get(key) != val:
            updates[key] = val
    return updates


def render_uv_str_overlay(updates: dict[str, str]) -> str:
    """Render UTF-8 `key>value\\r\\n` overlay lines consumed by `pvfmerge`."""
    if not updates:
        return ''
    return '\r\n'.join(f'{k}>{v}' for k, v in updates.items()) + '\r\n'


def _run_pvfinspect_raw(inner_pvf: Path, entry: str, out_dir: Path) -> bytes:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    cmd = [
        str(go_bin), 'run', './cmd/pvfinspect',
        '-source', str(inner_pvf),
        '-files', entry,
        '-output', str(out_dir),
    ]
    res = subprocess.run(
        cmd,
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 失败：' + (res.stderr or res.stdout or '')[-600:])
    bin_path = out_dir / f'00-{Path(entry).name}.bin'
    if not bin_path.is_file():
        raise FileNotFoundError(f'pvfinspect 未输出预期文件：{bin_path}')
    return bin_path.read_bytes()


def _verify_merged(inner_pvf: Path, verify_dir: Path, orig_count: int) -> dict[str, int]:
    raw = _run_pvfinspect_raw(inner_pvf, STR_ENTRY, verify_dir)
    entries = parse_uv_str_utf16(raw, require_nul4=True)
    if len(entries) < orig_count:
        raise RuntimeError(f'post-merge verify failed: entry count shrank {len(entries)} < {orig_count}')
    missing = find_missing_or_mismatched_keys(entries)
    if missing:
        raise RuntimeError(f'post-merge verify failed: missing/mismatched keys: {sorted(missing)[:5]}')
    return {'entry_count': len(entries), 'verified_keys': len(CHN_EQUIP_NAMES)}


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


def check_or_apply(
    apply_live: bool = False,
    stage_only: bool = False,
    strict_verify: bool = False,
    inner_override: Path | None = None,
) -> dict:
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
        raw = _run_pvfinspect_raw(inner_source, STR_ENTRY, ext_dir)
        entries = parse_uv_str_utf16(raw, require_nul4=True)
        updates = find_missing_or_mismatched_keys(entries)

        summary = {
            'entry_count': len(entries),
            'expected_keys': len(CHN_EQUIP_NAMES),
            'pending_keys': list(updates.keys()),
        }
        if not updates:
            return {'status': 'already_patched', 'sha256': before_sha, **summary}
        if strict_verify:
            raise RuntimeError(f'verify failed: Script.pvf still missing keys: {list(updates.keys())}')
        if not apply_live and not stage_only:
            return {'status': 'needs_patch', 'sha256': before_sha, **summary}

        if apply_live and not stage_only and core.client_up():
            raise RuntimeError('检测到 DFO.exe 正在运行，请先关闭游戏客户端再写入 Script.pvf')

        ov_dir = tmp / 'overlays'
        ov_dir.mkdir()
        ov_file = ov_dir / 'equipment.uv.str'
        ov_file.write_text(render_uv_str_overlay(updates), encoding='utf-8', newline='')

        plan_file = tmp / 'plan.json'
        plan_file.write_text(json.dumps({
            'layers': [{
                'path': STR_ENTRY,
                'source': str(ov_file),
                'mod_id': 'equip-names',
                'priority': 0,
            }],
        }, ensure_ascii=False), encoding='utf-8')

        go_bin = core.pre.GO_BIN
        merged_inner = tmp / 'merged.inner.pvf'
        env = dict(os.environ)
        env['GOGC'] = '10'
        env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
        env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
        env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
        res = subprocess.run(
            [str(go_bin), 'run', './cmd/pvfmerge', '-source', str(inner_source), '-plan', str(plan_file), '-output', str(merged_inner)],
            cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
            creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=600,
        )
        if res.returncode != 0:
            raise RuntimeError('pvfmerge 失败：' + (res.stderr or res.stdout or '')[-800:])
        merge_report = json.loads((res.stdout or '{}').strip().splitlines()[-1])

        verify_dir = tmp / 'verify'
        verify_dir.mkdir()
        verify_stats = _verify_merged(merged_inner, verify_dir, len(entries))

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
        'verify': verify_stats,
        **summary,
    }
    if apply_live and not stage_only:
        backup_pvf = _backup_live_pvf(live_pvf, before_sha)
        core.file_copy(staged_pvf, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('写入 Script.pvf 校验失败')
        staged_pvf.unlink(missing_ok=True)
        STAGE_MANIFEST.unlink(missing_ok=True)
        return {'status': 'installed', 'backup_pvf': str(backup_pvf), **result_base}

    core.atomic(STAGE_MANIFEST, {'live_pvf': str(live_pvf), 'staged_pvf': str(staged_pvf), **result_base})
    return {'status': 'staged', 'staged_pvf': str(staged_pvf), **result_base}


def main() -> None:
    p = argparse.ArgumentParser(description='Patch missing chn_name_* equipment names in US100 Script.pvf')
    g = p.add_mutually_exclusive_group()
    g.add_argument('--check', action='store_true', help='Read-only status check')
    g.add_argument('--verify', action='store_true', help='Verify all chn_name_* keys are present and valid')
    g.add_argument('--apply', action='store_true', help='Patch and install into live Script.pvf')
    g.add_argument('--stage-only', action='store_true', help='Build and verify without replacing live Script.pvf')
    g.add_argument('--rollback', action='store_true', help='Restore Script.pvf from backup')
    p.add_argument('--inner-source', type=Path, default=None, help='Optional baseline inner PVF path')
    args = p.parse_args()
    if args.rollback:
        res = rollback_live_pvf()
    else:
        res = check_or_apply(
            apply_live=args.apply,
            stage_only=args.stage_only,
            strict_verify=args.verify,
            inner_override=args.inner_source,
        )
    print(json.dumps(res, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
