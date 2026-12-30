# -*- coding: utf-8 -*-
"""Fix verified machine-translation / terminology issues in US100 dstr.dat.

Idempotent, backs up original dstr.dat with SHA-256 manifest, packs/unpacks
via us100_dstr_ui, and verifies every replaced key + total line count on read-back.
"""
from __future__ import annotations

import hashlib
import json
from pathlib import Path
import re
import sys

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

import us100_dstr_ui as dstr_ui  # noqa: E402

BACKUP_DIR = ROOT / "runtime" / "dstr-full-fix-backup"
BACKUP_FILE = BACKUP_DIR / "dstr.dat"
MANIFEST = BACKUP_DIR / "manifest.json"
LIVE_DSTR = dstr_ui.CLIENT / "dstr.dat"
LIVE_EXE = dstr_ui.CLIENT / "DFO.exe"

# Exact row replacements: key -> (expected_old_or_None, new_value)
EXACT_FIXES: dict[str, tuple[str | None, str]] = {
    "39314": ("卡处理器", "卡片合成 / 升级"),
    "44042": ("动画师", "控偶师"),
    "46132": ("动画师", "控偶师"),
    "49070": ("职业：动画师 (%s)", "职业：控偶师 (%s)"),
    "49071": ("职业：魔法师 (%s)", "职业：附魔师 (%s)"),
    "49072": ("职业：反汇编师 (%s)", "职业：分解师 (%s)"),
}

# Substring fixes for any remaining active rows with these exact MT phrases
SUBSTRING_FIXES: list[tuple[str, str]] = [
    ("我希望你为\"新:胶囊机器\"进行掷骰操作", "真·觉醒扭蛋机"),
    ("我希望你为“新:胶囊机器”进行掷骰操作", "真·觉醒扭蛋机"),
    ("反汇编师", "分解师"),
    ("卡处理器", "卡片合成 / 升级"),
]


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def apply_fixes(text: str) -> tuple[str, list[dict[str, str]]]:
    lines = text.splitlines(keepends=True)
    changes: list[dict[str, str]] = []
    out: list[str] = []
    for ln in lines:
        if ">" not in ln:
            out.append(ln)
            continue
        # Separate line ending
        m = re.match(r"^(.*?)(\r\n|\n|\r)?$", ln, re.S)
        body, eol = m.group(1), m.group(2) or ""
        k, v = body.split(">", 1)
        ks = k.strip()
        if ks.startswith("//") or v.strip().startswith("//"):
            out.append(ln)
            continue
        new_v = v
        if ks in EXACT_FIXES:
            expected, target = EXACT_FIXES[ks]
            if v == target:
                out.append(ln)
                continue
            if expected is not None and v != expected:
                raise ValueError(f"Unexpected value for key {ks}: got {v!r}, expected {expected!r}")
            new_v = target
        else:
            for src, dst in SUBSTRING_FIXES:
                if src in new_v:
                    new_v = new_v.replace(src, dst)
        if new_v != v:
            changes.append({"key": ks, "old": v, "new": new_v})
            out.append(f"{k}>{new_v}{eol}")
        else:
            out.append(ln)
    return "".join(out), changes


def main() -> None:
    keys = dstr_ui.key_pair(LIVE_EXE)
    orig_blob = LIVE_DSTR.read_bytes()
    orig_sha = sha256_bytes(orig_blob)
    raw = dstr_ui.unpack(orig_blob, keys)
    text = raw.decode("utf-8")
    had_bom = text.startswith("\ufeff")
    orig_lines = len(text.splitlines())

    new_text, changes = apply_fixes(text)
    if not changes:
        print(json.dumps({
            "status": "already_fixed",
            "sha256": orig_sha,
            "line_count": orig_lines,
        }, ensure_ascii=False, indent=2))
        return

    # Backup once
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    if not BACKUP_FILE.exists():
        BACKUP_FILE.write_bytes(orig_blob)
        MANIFEST.write_text(json.dumps({
            "source": str(LIVE_DSTR),
            "backup": str(BACKUP_FILE),
            "original_sha256": orig_sha,
            "original_size": len(orig_blob),
            "original_lines": orig_lines,
        }, ensure_ascii=False, indent=2), encoding="utf-8")

    new_raw = new_text.encode("utf-8")
    new_blob = dstr_ui.pack(new_raw, keys)
    new_sha = sha256_bytes(new_blob)

    # Atomic replace
    tmp = LIVE_DSTR.with_suffix(".dat.tmp")
    tmp.write_bytes(new_blob)
    tmp.replace(LIVE_DSTR)

    # Strict read-back verification
    rb_blob = LIVE_DSTR.read_bytes()
    assert sha256_bytes(rb_blob) == new_sha, "SHA-256 mismatch after write"
    rb_text = dstr_ui.unpack(rb_blob, keys).decode("utf-8")
    assert rb_text.startswith("\ufeff") == had_bom, "BOM state changed"
    rb_lines = rb_text.splitlines()
    assert len(rb_lines) == orig_lines, f"Line count changed: {len(rb_lines)} != {orig_lines}"

    kv = {}
    for ln in rb_lines:
        if ">" in ln:
            k, v = ln.split(">", 1)
            kv[k.strip()] = v
    for ch in changes:
        assert kv.get(ch["key"]) == ch["new"], f"Read-back failed for {ch['key']}: {kv.get(ch['key'])!r}"

    print(json.dumps({
        "status": "installed",
        "before_sha256": orig_sha,
        "after_sha256": new_sha,
        "line_count": len(rb_lines),
        "changes": changes,
        "backup": str(BACKUP_FILE),
    }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
