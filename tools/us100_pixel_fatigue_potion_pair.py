"""Verify the original 617 fatigue item in the staged, uninstalled client."""

import argparse
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_legacy_activity_ui_audit import lr, sha, virtual
from us100_legacy_batch_preview import put, read
from us100_wisdom_icon_audit import check_frames


POTION = "stackable/10325001/10325600.stk"
POTION_SHA = "af021be867826902f8195414eecc602de346a1bc3452cd72b122b86a04fdbfab"
STOCK_EXE_SHA = "5d276d08faca85a19846ea7e595e999316440bec97e4476239b117740f662931"
ICONS = {"item/stackable/consumption_event.img": {343}, "item/iconmark.img": {34}}
RELATIVE_PROOFS = ("pixel_encounter_proof", "pixel_material_proof", "wisdom_terminal_arcade_proof",
                   "welcome_mining_proof", "welcome_mining_mail_proof")


def build(prior, inspect, stock_raw, stock_exe, out):
    staging = (Path(__file__).resolve().parent.parent / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists():
        raise ValueError("choose a fresh workspace staging directory")
    profile = read(prior)
    receipt_path = (prior.parent / profile["client_receipt"]).resolve(strict=True)
    receipt = read(receipt_path)
    bundle = (prior.parent / profile["source_bundle"]).resolve(strict=True)
    client = receipt["candidate_sha256"]
    pvf = receipt_path.parent / "Script.pvf"
    if (receipt["installed"] or sha(pvf) != client or profile["combined_client_files"]["Script.pvf"] != client
            or sha(stock_raw) != POTION_SHA or sha(stock_exe) != STOCK_EXE_SHA):
        raise ValueError("unmatched original client, combined client or fatigue item")
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".fatigue-617-", dir=out) as tmp:
        old_cache = lr.PVF_CACHE
        lr.PVF_CACHE = Path(tmp) / "cache"
        try:
            inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
            export = out / "fatigue-potion-readback"
            subprocess.run([str(inspect), "-source", str(inner), "-files", POTION, "-tokens", "-output", str(export)],
                           check=True, timeout=180, capture_output=True)
        finally:
            lr.PVF_CACHE = old_cache
    row, = read(export / "exports.json")
    raw = export / row["raw_file"]
    if row["entry"]["archive_path"] != POTION or row["raw_sha256"] != POTION_SHA or raw.read_bytes() != stock_raw.read_bytes():
        raise ValueError("staged fatigue item differs from its original")
    cells = read(raw.with_suffix(".tokens.json"))
    refs = {}
    for tag in ("[icon]", "[icon mark]"):
        at, = [i for i, c in enumerate(cells) if c["type"] == 3 and c.get("text") == tag]
        name, frame = cells[at + 1:at + 3]
        if name["type"] != 6 or frame["type"] != 0:
            raise ValueError("fatigue item icon type changed")
        refs[virtual(name["text"])] = {frame["value"]}
    if refs != ICONS:
        raise ValueError("fatigue item icon binding changed")
    src = Path(receipt["client_source"])
    images, missing, unresolved, unreadable = check_frames(refs, src.parent / "ImagePacks2")
    put(out / "fatigue-potion-icons.json", {"images": images, "missing": missing, "unresolved": unresolved,
        "unreadable_npks": unreadable, "visual_verified": False})
    if missing or unresolved:
        raise ValueError("fatigue item has an unresolved icon or icon mark")
    put(out / "pixel-fatigue-potion-proof.json", {"client_sha256": client,
        "source_sha256": read(bundle / "source-rules.json")["source"]["checksum"], "expected_wire_action": 0x10D,
        "potion": {"path": POTION, "sha256": POTION_SHA, "cells": cells}})
    for key in RELATIVE_PROOFS:
        old = (prior.parent / profile[key]).resolve(strict=True)
        shutil.copyfile(old, out / old.name)
        profile[key] = old.name
    for name in ("pixel-encounter-source.json", "batch-schedule.json"):
        shutil.copyfile(prior.parent / name, out / name)
    profile["pixel_fatigue_potion_proof"] = "pixel-fatigue-potion-proof.json"
    put(out / "wisdom-combined-profile.json", profile)
    print("617: original potion bytes and two nontransparent icon frames verified; CMD507 action 269 paired")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    fields = ("profile", "inspect", "stock-raw", "stock-exe", "out")
    for field in fields:
        parser.add_argument("--" + field, type=Path, required=True)
    args = parser.parse_args()
    build(*(getattr(args, f.replace("-", "_")).resolve(strict=f != "out") for f in fields))
