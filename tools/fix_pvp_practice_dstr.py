# -*- coding: utf-8 -*-
r"""Fix Arena Practice Mode strings in D:\DNF\client\100US\DFO\dstr.dat.

Both keys are verified to be referenced ONLY inside CPvPPracticeWindow:
  - 100089052 (0x5f73cdc): "%s 护甲" -> "%s"     (fixes duplicate "轻甲 护甲")
  - 100088968 (0x5f73c88): "%d ms"   -> "%d 毫秒" (unifies with practice.xui "999 毫秒")
"""
from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
import shutil
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

import us100_dstr_ui as du  # noqa: E402

BACKUP_DIR = ROOT / 'runtime' / 'pvp-practice-dstr-backup'
LIVE_DSTR = Path(r'D:\DNF\client\100US\DFO\dstr.dat')
LIVE_EXE = Path(r'D:\DNF\client\100US\DFO\DFO.exe')

REPLACEMENTS: dict[str, tuple[str, str]] = {
    '100089052': ('%s 护甲', '%s'),
    '100088968': ('%d ms', '%d 毫秒'),
}


def sha256_bytes(b: bytes) -> str:
    return hashlib.sha256(b).hexdigest()


def run(*, apply: bool) -> dict:
    keys = du.key_pair(LIVE_EXE)
    orig_blob = LIVE_DSTR.read_bytes()
    raw = du.unpack(orig_blob, keys)
    text = raw.decode('utf-8')
    orig_rows = {m.group(1): m.group(2) for m in du.ROW.finditer(text)}
    changes = {}

    def sub_row(m):
        k, old = m.group(1), m.group(2)
        if k in REPLACEMENTS:
            expected, new = REPLACEMENTS[k]
            if old == new:
                return m.group(0)
            if old != expected:
                raise ValueError(f'dstr key {k}: unexpected current value {old!r} (expected {expected!r})')
            changes[k] = {'old': old, 'new': new}
            return f'{k}>{new}'
        return m.group(0)

    new_text = du.ROW.sub(sub_row, text)
    summary = {
        'mode': 'apply' if apply else 'dry_run',
        'total_rows': len(orig_rows),
        'changes': changes,
    }
    if not changes:
        summary['status'] = 'already_up_to_date'
        return summary
    if not apply:
        summary['status'] = 'changes_pending'
        return summary

    new_raw = new_text.encode('utf-8')
    new_blob = du.pack(new_raw, keys)

    # Verify round-trip before touching live file
    check_raw = du.unpack(new_blob, keys)
    check_rows = {m.group(1): m.group(2) for m in du.ROW.finditer(check_raw.decode('utf-8'))}
    assert len(check_rows) == len(orig_rows), f'row count changed: {len(check_rows)} != {len(orig_rows)}'
    for k, (_, want) in REPLACEMENTS.items():
        assert check_rows.get(k) == want, f'verify key {k}: got {check_rows.get(k)!r}, want {want!r}'

    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak = BACKUP_DIR / 'dstr.dat.bak'
    if not bak.exists():
        shutil.copy2(LIVE_DSTR, bak)

    tmp = LIVE_DSTR.with_suffix('.dat.tmp')
    tmp.write_bytes(new_blob)
    tmp.replace(LIVE_DSTR)

    # Re-read live dstr.dat and verify
    live_check = du.unpack(LIVE_DSTR.read_bytes(), keys)
    live_rows = {m.group(1): m.group(2) for m in du.ROW.finditer(live_check.decode('utf-8'))}
    assert len(live_rows) == len(orig_rows)
    for k, (_, want) in REPLACEMENTS.items():
        assert live_rows.get(k) == want

    summary['status'] = 'applied'
    summary['before_sha256'] = sha256_bytes(orig_blob)
    summary['after_sha256'] = sha256_bytes(new_blob)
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
