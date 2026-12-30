# -*- coding: utf-8 -*-
"""Populate SwindlerApcInfo0..99 Arena AI Duelist names in string/etc.uv.str.

Root cause verified from DFO_unpacked.exe (0x142673950, 0x1426753fc) and Script.pvf:
  - etc/pvphiddenapcmatching/swindlerapcinfo.etc references <4::SwindlerApcInfo0>..
    <4::SwindlerApcInfo99> inside [Name List].
  - In stock US100 Script.pvf, string/etc.uv.str leaves SwindlerApcInfo0..92 and 94..99
    empty (and SwindlerApcInfo93 is `?`).
  - This tool populates all 100 entries cleanly with unique ASCII Duelist names using
    pvfmerge, verifies readback via pvfinspect, rewraps & installs Script.pvf safely
    when DFO.exe is not running (never kills DFO.exe), and writes
    runtime/arena-swindler-pvf/installed.json so the server enables NOTI 1218.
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

ETC_UV_ENTRY = 'string/etc.uv.str'
STAGE_DIR = ROOT / 'runtime' / 'arena-swindler-pvf'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
INSTALLED_MANIFEST = STAGE_DIR / 'installed.json'
BACKUP_DIR = STAGE_DIR / 'backup'

_FIRST_NAMES = (
    'Valkyrie', 'Kaze', 'Riven', 'Sora', 'Nero', 'Aegis', 'Draven', 'Lyra',
    'Zeph', 'Tsubasa', 'Cain', 'Vex', 'Kira', 'Ryu', 'Ashen', 'Nova',
    'Blade', 'Iris', 'Jett', 'Faye',
)
_LAST_TAGS = ('01', '77', 'X', '99', 'Pro')

SWINDLER_NAMES: tuple[str, ...] = tuple(
    f'{_FIRST_NAMES[i % len(_FIRST_NAMES)]}{_LAST_TAGS[i // len(_FIRST_NAMES)]}'
    for i in range(100)
)


def render_swindler_str_overlay() -> str:
    """Return a UTF-8 `.str` overlay mapping SwindlerApcInfo0..99 to ASCII names."""
    return '\n'.join(f'SwindlerApcInfo{i}>{name}' for i, name in enumerate(SWINDLER_NAMES)) + '\n'


def _verify_swindler_entries(inner_pvf: Path) -> dict:
    ins = ROOT / 'runtime' / 'legacy-events-batch-20261130' / 'wisdom-entry-native-r30' / 'pvfinspect.exe'
    if not ins.is_file():
        raise FileNotFoundError(f'pvfinspect.exe missing: {ins}')
    with tempfile.TemporaryDirectory(prefix='swindler-verify-') as td:
        out = Path(td)
        res = subprocess.run(
            [str(ins), '-source', str(inner_pvf), '-files', ETC_UV_ENTRY, '-output', str(out)],
            capture_output=True, text=True, errors='replace',
            creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=120,
        )
        if res.returncode != 0:
            raise RuntimeError('pvfinspect failed: ' + (res.stderr or res.stdout)[-400:])
        txt_files = sorted(out.glob('*.txt'))
        if not txt_files:
            raise RuntimeError('pvfinspect produced no text dump for ' + ETC_UV_ENTRY)
        txt = txt_files[0].read_text(encoding='utf-8', errors='replace')
    found = {}
    for m in re.finditer(r'^SwindlerApcInfo(\d+)>(.*)$', txt, flags=re.M):
        found[int(m.group(1))] = m.group(2).strip()
    missing = [i for i in range(100) if not found.get(i) or found.get(i) == '?']
    if missing:
        raise RuntimeError(f'SwindlerApcInfo entries still blank/placeholder: {missing[:10]}')
    return {'verified_count': len(found), 'sample_0': found[0], 'sample_93': found[93], 'sample_99': found[99]}


def build_and_apply(stage_only: bool = False, verify_only: bool = False, inner_override: Path | None = None) -> dict:
    client_dir = core.pre.client_exe().parent
    live_pvf = client_dir / 'Script.pvf'
    if not live_pvf.is_file():
        raise FileNotFoundError(f'未找到客户端 Script.pvf：{live_pvf}')

    before_sha = core.digest(live_pvf)
    fp = lr.pvf_fingerprint(live_pvf)
    is_inner = bool(fp and fp.get('inner'))
    inner_source = (
        Path(inner_override).resolve()
        if inner_override is not None
        else (live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp))
    )

    if verify_only:
        info = _verify_swindler_entries(inner_source)
        return {'status': 'verified', 'sha256': before_sha, 'inner_pvf': str(inner_source), **info}

    merger = _ensure_merger_binary()
    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as td:
        tmp = Path(td)
        sf = tmp / 'etc.uv.str'
        sf.write_text(render_swindler_str_overlay(), encoding='utf-8')
        plan_file = tmp / 'plan.json'
        plan_file.write_text(
            json.dumps({'layers': [{'path': ETC_UV_ENTRY, 'source': str(sf), 'mod_id': 'arena-swindler-names', 'priority': 0}]}),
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
            raise RuntimeError('pvfmerge failed: ' + (res.stderr or res.stdout)[-800:])
        merge_report = json.loads((res.stdout or '{}').strip().splitlines()[-1])
        verify_info = _verify_swindler_entries(merged_inner)

        cached_inner = STAGE_DIR / 'merged.inner.pvf'
        core.file_copy(merged_inner, cached_inner)

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    result = {
        'before_sha256': before_sha,
        'after_sha256': after_sha,
        'cached_inner_pvf': str(cached_inner),
        'merge_report': merge_report,
        **verify_info,
    }
    if not stage_only and not core.client_up():
        BACKUP_DIR.mkdir(parents=True, exist_ok=True)
        backup_pvf = BACKUP_DIR / 'Script.pvf.bak'
        if not backup_pvf.exists():
            core.file_copy(live_pvf, backup_pvf)
        core.file_copy(staged_pvf, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('Script.pvf post-install SHA-256 mismatch')
        staged_pvf.unlink(missing_ok=True)
        STAGE_MANIFEST.unlink(missing_ok=True)
        core.atomic(INSTALLED_MANIFEST, {
            'installed': True,
            'script_pvf': str(live_pvf),
            'script_pvf_sha256': after_sha,
            'backup_pvf': str(backup_pvf),
        })
        return {'status': 'installed', 'backup_pvf': str(backup_pvf), **result}

    core.atomic(STAGE_MANIFEST, {'live_pvf': str(live_pvf), 'staged_pvf': str(staged_pvf), **result})
    return {'status': 'staged_pending_client_close', 'staged_pvf': str(staged_pvf), **result}


def main() -> None:
    ap = argparse.ArgumentParser(description='Populate SwindlerApcInfo0..99 names in US100 Script.pvf')
    ap.add_argument('--stage-only', action='store_true')
    ap.add_argument('--verify-only', action='store_true')
    ap.add_argument('--inner-source', type=Path, default=None)
    args = ap.parse_args()
    print(json.dumps(build_and_apply(stage_only=args.stage_only, verify_only=args.verify_only, inner_override=args.inner_source), ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
