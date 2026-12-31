# -*- coding: utf-8 -*-
r"""Fix Arena Practice Mode (决斗练习) strings in US100 Script.pvf (`string/ui.uv.str`).

Overrides:
  - PvpPractice_Ui_07: `内` -> `居中对齐`
  - PvpPractice_Ui_09: `更改左右方向` -> `左右互换`
  - PvpPractice_Ui_22: align hotkey tooltip wording with `居中对齐` / `左右互换`

Also updates `runtime/arena-swindler-pvf/installed.json` `script_pvf_sha256` if
present with `installed: true` so Swindler APC matching stays enabled.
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

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

BACKUP_DIR = ROOT / 'runtime' / 'pvp-practice-pvf-backup'
MANIFEST_PATH = BACKUP_DIR / 'manifest.json'
SWINDLER_MARKER = ROOT / 'runtime' / 'arena-swindler-pvf' / 'installed.json'

UI_STR_ENTRY = 'string/ui.uv.str'

UI_STR_OVERRIDES: dict[str, str] = {
    'PvpPractice_Ui_07': '居中对齐',
    'PvpPractice_Ui_09': '左右互换',
    'PvpPractice_Ui_22': (
        '居中对齐 : BackSpace + ↑\\n'
        '左对齐 : BackSpace + ←\\n'
        '右对齐 : BackSpace + →\\n'
        '左右互换 : BackSpace + ↓'
    ),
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


def _extract_ui_str(inner_pvf: Path, out_dir: Path) -> Path:
    go_bin = core.SERVER.parent / 'tools' / 'go' / 'bin' / 'go.exe'
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', UI_STR_ENTRY,
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=300,
    )
    if res.returncode != 0:
        raise RuntimeError(f'pvfinspect failed: {(res.stderr or res.stdout)[-600:]}')
    for p in sorted(out_dir.glob('*ui.uv.str.bin')):
        return p
    raise RuntimeError('extracted ui.uv.str.bin not found')


def run(*, apply: bool) -> dict:
    client_dir = Path(r'D:\DNF\client\100US\DFO')
    live_pvf = client_dir / 'Script.pvf'
    if not live_pvf.is_file():
        raise FileNotFoundError(f'live Script.pvf not found: {live_pvf}')
    if apply and core.client_up():
        raise RuntimeError('DFO.exe is currently running; close the client before patching Script.pvf')
    fp = lr.pvf_fingerprint(live_pvf)
    inner_source = live_pvf if lr.is_inner_pvf(live_pvf) else Path(lr.ensure_inner_pvf(live_pvf, fp))
    merger = _ensure_merger_binary()

    with tempfile.TemporaryDirectory(prefix='pvp-prac-pvf-') as td:
        tmp = Path(td)
        ext_dir = tmp / 'extract'
        ext_dir.mkdir()
        ui_bin = _extract_ui_str(inner_source, ext_dir)
        cur = _parse_str_table_utf16(ui_bin.read_bytes())
        needs = {k: {'old': cur.get(k), 'new': v} for k, v in UI_STR_OVERRIDES.items() if cur.get(k) != v}
        summary: dict = {
            'mode': 'apply' if apply else 'dry_run',
            'live_pvf': str(live_pvf),
            'inner_source': str(inner_source),
            'needs_update': needs,
        }
        if not needs:
            summary['status'] = 'already_up_to_date'
            return summary
        if not apply:
            summary['status'] = 'changes_pending'
            return summary

        overlay = tmp / 'ui.uv.str'
        overlay.write_text(_render_str_overlay(UI_STR_OVERRIDES), encoding='utf-8')
        plan_file = tmp / 'plan.json'
        plan_file.write_text(json.dumps({
            'layers': [{
                'path': UI_STR_ENTRY,
                'source': str(overlay),
                'mod_id': 'pvp-practice-ui-fix',
                'priority': 0,
            }]
        }, ensure_ascii=False), encoding='utf-8')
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

        verify_dir = tmp / 'verify'
        verify_dir.mkdir()
        v_bin = _extract_ui_str(merged_inner, verify_dir)
        v_map = _parse_str_table_utf16(v_bin.read_bytes())
        for k, v in UI_STR_OVERRIDES.items():
            if v_map.get(k) != v:
                raise RuntimeError(f'post-merge verify failed {k}: got {v_map.get(k)!r}, want {v!r}')

        BACKUP_DIR.mkdir(parents=True, exist_ok=True)
        bak_path = BACKUP_DIR / 'Script.pvf.bak'
        before_sha = core.digest(live_pvf)
        if not bak_path.exists():
            core.file_copy(live_pvf, bak_path)

        staged = tmp / 'Script.pvf.staged'
        after_sha = rewrap_inner_to_client_pvf(merged_inner, staged, client_dir)
        core.file_copy(staged, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('live Script.pvf SHA mismatch after write')

        swindler_updated = False
        if SWINDLER_MARKER.is_file():
            marker = json.loads(SWINDLER_MARKER.read_text(encoding='utf-8'))
            if marker.get('installed'):
                marker['script_pvf_sha256'] = after_sha
                SWINDLER_MARKER.write_text(json.dumps(marker, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
                swindler_updated = True

        # Verify directly against rewrapped live Script.pvf
        live_fp = lr.pvf_fingerprint(live_pvf)
        live_inner = live_pvf if lr.is_inner_pvf(live_pvf) else Path(lr.ensure_inner_pvf(live_pvf, live_fp))
        live_verify_dir = tmp / 'verify_live'
        live_verify_dir.mkdir()
        lv_bin = _extract_ui_str(live_inner, live_verify_dir)
        lv_map = _parse_str_table_utf16(lv_bin.read_bytes())
        for k, v in UI_STR_OVERRIDES.items():
            if lv_map.get(k) != v:
                raise RuntimeError(f'live Script.pvf verify failed {k}: got {lv_map.get(k)!r}, want {v!r}')

        summary['status'] = 'applied'
        summary['before_sha256'] = before_sha
        summary['after_sha256'] = after_sha
        summary['swindler_marker_updated'] = swindler_updated
        summary['updated_at'] = datetime.now(timezone.utc).isoformat()
        MANIFEST_PATH.write_text(json.dumps(summary, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
        return summary


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument('--dry-run', action='store_true')
    group.add_argument('--apply', action='store_true')
    args = parser.parse_args()
    print(json.dumps(run(apply=args.apply), ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
