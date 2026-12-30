# -*- coding: utf-8 -*-
"""Clean redundant whitespace before 卡片 / 高级卡片 / 特级卡片 / 宝珠 in Script.pvf string/stackable.uv.str.

Prevents dynamic monster card titles in DFO.exe (e.g. '破坏之狂龙赫斯  卡片') from wasting
~2 full-width characters inside the narrow top pill bar and truncating into '破坏之狂龙赫斯  ...'.
"""
from __future__ import annotations

import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / "atelier"), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402
from us100_localize_events_pvf import parse_uv_str_utf16 as parse_uv_str, render_uv_str_overlay  # noqa: E402
from us100_pvf_full_l10n import extract_tables  # noqa: E402

BACKUP_DIR = ROOT / "runtime" / "card-l10n-backup"
STAGE_DIR = ROOT / "runtime" / "card-l10n-pvf-build"
TARGET_ENTRY = "string/stackable.uv.str"
CARD_SPACE_RE = re.compile(r"[ \t]+((?:高级|特级)?卡片|宝珠)$")
PH_RE = re.compile(r"(#\+%d#|%%|%d|<decimal\d>|<quorum>|<npc::\d+>)")


def build_patches(tbl: dict[str, str]) -> dict[str, str]:
    patches: dict[str, str] = {}
    for k, v in tbl.items():
        if k.startswith("//") or not k.startswith("name_"):
            continue
        nv = CARD_SPACE_RE.sub(r"\1", v)
        if nv != v:
            assert sorted(PH_RE.findall(v)) == sorted(PH_RE.findall(nv)), f"Placeholder drift on {k}"
            assert v.count("\\n") == nv.count("\\n"), f"Newline drift on {k}"
            patches[k] = nv
    return patches


def main() -> None:
    live_pvf = Path(r"D:\DNF\client\100US\DFO\Script.pvf")
    if not live_pvf.is_file():
        raise FileNotFoundError(live_pvf)

    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak_pvf = BACKUP_DIR / "Script.pvf"
    if not bak_pvf.exists():
        shutil.copy2(live_pvf, bak_pvf)

    before_sha = core.digest(live_pvf)
    inner_source = lr.ensure_inner_pvf(live_pvf, lr.pvf_fingerprint(live_pvf))

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix=".card-") as td:
        tmp = Path(td)
        ext_dir = tmp / "orig"
        ext_dir.mkdir()
        orig_tables, _ = extract_tables(inner_source, [TARGET_ENTRY], ext_dir)
        tbl = orig_tables[TARGET_ENTRY]
        patches = build_patches(tbl)
        print(f"Found {len(patches)} card/bead name entries with redundant spaces before suffix.")
        for sk in ("name_10336289", "name_10336290", "name_3600", "name_3773"):
            if sk in patches:
                print(f"  {sk}: {tbl[sk]!r} -> {patches[sk]!r}")
        if not patches:
            print("Already clean; nothing to do.")
            return

        ov = tmp / "00-stackable.uv.str"
        ov.write_text(render_uv_str_overlay(patches), encoding="utf-8")
        plan_file = tmp / "plan.json"
        plan_file.write_text(
            json.dumps({"layers": [{
                "path": TARGET_ENTRY,
                "source": str(ov),
                "mod_id": "us100-card-space-clean",
                "priority": 0,
            }]}, ensure_ascii=False),
            encoding="utf-8",
        )
        merged_inner = tmp / "merged.inner.pvf"
        merger = _ensure_merger_binary()
        env = dict(os.environ)
        env["GOGC"] = "10"
        res = subprocess.run(
            [str(merger), "-source", str(inner_source), "-plan", str(plan_file), "-output", str(merged_inner)],
            cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors="replace",
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0), timeout=600,
        )
        if res.returncode != 0:
            raise RuntimeError(f"pvfmerge failed: {(res.stderr or res.stdout)[-800:]}")

        # Read-back verify merged inner PVF before rewrapping
        ver_dir = tmp / "verify"
        ver_dir.mkdir()
        ver_tables, _ = extract_tables(merged_inner, [TARGET_ENTRY], ver_dir)
        vtbl = ver_tables[TARGET_ENTRY]
        for k, nv in patches.items():
            assert vtbl.get(k) == nv, f"Read-back mismatch {k}: {vtbl.get(k)!r} != {nv!r}"
        remaining = [k for k, v in vtbl.items() if k.startswith("name_") and not k.startswith("//") and CARD_SPACE_RE.search(v)]
        assert not remaining, f"Remaining dirty entries: {remaining[:10]}"
        assert vtbl.get("name_10336289") == "破坏之狂龙赫斯卡片"

        wrapped = tmp / "Script.pvf"
        rewrap_inner_to_client_pvf(merged_inner, wrapped, live_pvf.parent)
        after_sha = core.digest(wrapped)

        # Atomic replace
        live_tmp = live_pvf.with_suffix(".pvf.tmp")
        shutil.copy2(wrapped, live_tmp)
        live_tmp.replace(live_pvf)

        # Update manifest
        (BACKUP_DIR / "pvf_manifest.json").write_text(
            json.dumps({
                "before_sha256": before_sha,
                "after_sha256": after_sha,
                "patched_keys": len(patches),
                "sample": {k: [tbl[k], patches[k]] for k in ("name_10336289", "name_10336290", "name_3600", "name_3773") if k in patches},
            }, ensure_ascii=False, indent=2),
            encoding="utf-8",
        )
        print(f"INSTALLED Script.pvf! patched={len(patches)} sha256={before_sha[:12]} -> {after_sha[:12]}")


if __name__ == "__main__":
    main()
