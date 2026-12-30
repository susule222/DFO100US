# -*- coding: utf-8 -*-
"""Optimize US100 character info status panel DSTR labels to prevent text crowding/overlap.

Verified from live DFO.exe (@ 0x0489aba0 & 0x01492250) and tahoma.ttf (12px):
each 2-column status cell allows ~118px between label-left and right-aligned value.
Long CJK labels such as `生命值` (36px) and `魔法值` (36px) overlap 6-digit values
like `349467/349467` (89px). Shortening labels and removing stray machine-translated
punctuation eliminates overlap across the main and detail status views cleanly.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import sys
from pathlib import Path

TOOLS_DIR = Path(__file__).resolve().parent
ROOT = TOOLS_DIR.parent
sys.path[:0] = [str(TOOLS_DIR / 'atelier'), str(TOOLS_DIR)]

import core  # noqa: E402
import us100_dstr_ui as dstr_ui  # noqa: E402

BACKUP_DIR = ROOT / 'runtime' / 'charinfo-layout-backup'
BACKUP_FILE = BACKUP_DIR / 'before-dstr.dat'
METADATA_FILE = BACKUP_DIR / 'metadata.json'

CHARINFO_DSTR_PATCHES: dict[str, str] = {
    '42006': 'HP',
    '42007': 'MP',
    '100087436': '物理减伤',
    '100087437': '魔法减伤',
    '35073': '独立攻击',
    '21548': 'HP恢复',
    '21549': 'MP恢复',
    '21374': '僵直度',
    '4090': '硬直',
    '21540': '火属强',
    '21541': '火属抗',
    '21542': '冰属强',
    '21543': '冰属抗',
    '21544': '光属强',
    '21545': '光属抗',
    '21546': '暗属强',
    '21547': '暗属抗',
    '52033': '魔法攻击力',
}

_ROW_LINE_RE = re.compile(r'(?m)^([0-9]+>)([^\r\n]*)(\r?)$')


def patch_dstr_text(text: str) -> tuple[str, list[str]]:
    """Patch character status DSTR rows idempotently while preserving CRLF line endings."""
    counts: dict[str, int] = {k: 0 for k in CHARINFO_DSTR_PATCHES}
    changed_keys: list[str] = []

    def _repl(match: re.Match[str]) -> str:
        prefix, current, cr = match.group(1), match.group(2), match.group(3)
        key = prefix[:-1]
        if key not in CHARINFO_DSTR_PATCHES:
            return match.group(0)
        counts[key] += 1
        target = CHARINFO_DSTR_PATCHES[key]
        if current == target:
            return match.group(0)
        changed_keys.append(key)
        return f'{prefix}{target}{cr}'

    updated = _ROW_LINE_RE.sub(_repl, text)
    missing = [k for k, n in counts.items() if n == 0]
    dups = [k for k, n in counts.items() if n > 1]
    if missing:
        raise ValueError(f'missing required DSTR keys: {missing}')
    if dups:
        raise ValueError(f'duplicate DSTR keys found: {dups}')
    if updated.count('\r\n') != text.count('\r\n'):
        raise ValueError('dstr patch modified physical CRLF line count')
    return updated, changed_keys


def extract_rows(text: str, keys: set[str] | dict[str, str]) -> dict[str, str]:
    """Extract current values for requested DSTR keys."""
    want = set(keys)
    found: dict[str, str] = {}
    for m in _ROW_LINE_RE.finditer(text):
        key = m.group(1)[:-1]
        if key in want:
            if key in found:
                raise ValueError(f'duplicate DSTR key: {key}')
            found[key] = m.group(2)
    missing = want - found.keys()
    if missing:
        raise ValueError(f'missing DSTR keys: {sorted(missing)}')
    return found


def _atomic_write_bytes(target: Path, data: bytes) -> None:
    tmp = target.with_name(target.name + f'.{os.getpid()}.tmp')
    try:
        tmp.write_bytes(data)
        os.replace(tmp, target)
    finally:
        if tmp.exists():
            tmp.unlink(missing_ok=True)


def apply_patch(client_dir: Path | None = None) -> dict[str, object]:
    """Apply character status layout DSTR patch to live client dstr.dat with backup."""
    cdir = Path(client_dir) if client_dir is not None else dstr_ui.CLIENT
    dstr_path = cdir / 'dstr.dat'
    exe_path = cdir / 'DFO.exe'
    if core.client_up():
        raise RuntimeError('游戏客户端正在运行，请先退出 DFO.exe 后再修改 dstr.dat。')
    if not dstr_path.is_file():
        raise FileNotFoundError(f'missing dstr.dat: {dstr_path}')
    if not exe_path.is_file():
        raise FileNotFoundError(f'missing DFO.exe: {exe_path}')

    keys = dstr_ui.key_pair(exe_path)
    orig_blob = dstr_path.read_bytes()
    orig_sha = hashlib.sha256(orig_blob).hexdigest()
    orig_raw = dstr_ui.unpack(orig_blob, keys)
    orig_text = orig_raw.decode('utf-8')

    updated_text, changed_keys = patch_dstr_text(orig_text)
    if not changed_keys:
        return {
            'status': 'already_patched',
            'dstr_path': str(dstr_path),
            'sha256': orig_sha,
            'changed_keys': [],
        }

    updated_raw = updated_text.encode('utf-8')
    packed = dstr_ui.pack(updated_raw, keys)
    if dstr_ui.unpack(packed, keys) != updated_raw or dstr_ui.pack(dstr_ui.unpack(packed, keys), keys) != packed:
        raise ValueError('DSTR SC01/AES round-trip verification failed')
    after_sha = hashlib.sha256(packed).hexdigest()

    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    if not BACKUP_FILE.exists():
        _atomic_write_bytes(BACKUP_FILE, orig_blob)
    before_backup_sha = hashlib.sha256(BACKUP_FILE.read_bytes()).hexdigest()
    meta = {
        'dstr_path': str(dstr_path),
        'backup_file': str(BACKUP_FILE),
        'before_sha256': before_backup_sha,
        'after_sha256': after_sha,
        'changed_keys': changed_keys,
        'rows': CHARINFO_DSTR_PATCHES,
    }
    core.atomic(METADATA_FILE, meta)

    if core.client_up():
        raise RuntimeError('游戏客户端刚刚启动，中止写入 dstr.dat。')
    _atomic_write_bytes(dstr_path, packed)
    return {
        'status': 'applied',
        'dstr_path': str(dstr_path),
        'before_sha256': orig_sha,
        'after_sha256': after_sha,
        'changed_keys': changed_keys,
    }


def verify_live(client_dir: Path | None = None) -> dict[str, object]:
    """Verify native DSTR round-trip and all 18 character status rows in live dstr.dat."""
    cdir = Path(client_dir) if client_dir is not None else dstr_ui.CLIENT
    dstr_path = cdir / 'dstr.dat'
    exe_path = cdir / 'DFO.exe'
    keys = dstr_ui.key_pair(exe_path)
    blob = dstr_path.read_bytes()
    raw = dstr_ui.unpack(blob, keys)
    if dstr_ui.pack(raw, keys) != blob:
        raise ValueError('native DSTR round-trip mismatch on live file')
    text = raw.decode('utf-8')
    rows = extract_rows(text, CHARINFO_DSTR_PATCHES)
    mismatched = {k: (rows[k], v) for k, v in CHARINFO_DSTR_PATCHES.items() if rows[k] != v}
    if mismatched:
        raise ValueError(f'unpatched character status rows: {mismatched}')
    return {
        'status': 'verified',
        'dstr_path': str(dstr_path),
        'sha256': hashlib.sha256(blob).hexdigest(),
        'row_count': len(rows),
        'rows': rows,
    }


def rollback_patch(client_dir: Path | None = None) -> dict[str, object]:
    """Restore dstr.dat from runtime/charinfo-layout-backup/before-dstr.dat."""
    cdir = Path(client_dir) if client_dir is not None else dstr_ui.CLIENT
    dstr_path = cdir / 'dstr.dat'
    if core.client_up():
        raise RuntimeError('游戏客户端正在运行，请先退出 DFO.exe 后再回滚 dstr.dat。')
    if not BACKUP_FILE.is_file():
        raise FileNotFoundError(f'backup not found: {BACKUP_FILE}')
    backup_blob = BACKUP_FILE.read_bytes()
    _atomic_write_bytes(dstr_path, backup_blob)
    return {
        'status': 'rolled_back',
        'dstr_path': str(dstr_path),
        'sha256': hashlib.sha256(backup_blob).hexdigest(),
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    group = parser.add_mutually_exclusive_group()
    group.add_argument('--apply', action='store_true', help='Apply character status DSTR optimization (default)')
    group.add_argument('--verify', action='store_true', help='Verify live dstr.dat round-trip and patched rows')
    group.add_argument('--rollback', action='store_true', help='Restore live dstr.dat from backup')
    args = parser.parse_args(argv)

    if args.verify:
        res = verify_live()
    elif args.rollback:
        res = rollback_patch()
    else:
        res = apply_patch()
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
