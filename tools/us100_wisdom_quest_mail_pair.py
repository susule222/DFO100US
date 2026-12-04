"""Pair the 4165 quest rewards and account-inventory stone to the batch PVF."""

import argparse
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_legacy_activity_ui_audit import lr, sha
from us100_legacy_batch_preview import put, read
from us100_wisdom_quest_display import EVT, LABELS


STONE = "stackable/50051001/50051693.stk"
STONE_SHA = "e25e0433c1b532aa84c982f3313a1b90a4aaa3d8ee370b5eb87bd81ea2907b17"
FIELDS = ("profile", "inspect", "stock-stone", "out")
RELATIVE = ("wisdom_terminal_arcade_proof", "pixel_encounter_proof", "pixel_material_proof",
            "pixel_fatigue_potion_proof", "welcome_mining_proof", "welcome_mining_mail_proof")


def build(prior, inspect, stock_stone, out):
    root = (Path(__file__).resolve().parent.parent / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(root) or out.exists() or sha(stock_stone) != STONE_SHA:
        raise ValueError("expected fresh staging and the original stone bytes")
    profile = read(prior)
    receipt_path = (prior.parent / profile["client_receipt"]).resolve(strict=True)
    receipt = read(receipt_path)
    client = receipt["candidate_sha256"]
    pvf = receipt_path.parent / "Script.pvf"
    source = (prior.parent / profile["source_bundle"]).resolve(strict=True)
    if receipt["installed"] or sha(pvf) != client or profile["combined_client_files"]["Script.pvf"] != client:
        raise ValueError("unmatched combined PVF")
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".mail-4165-", dir=out) as tmp:
        old_cache = lr.PVF_CACHE
        lr.PVF_CACHE = Path(tmp) / "cache"
        try:
            inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
            dest = out / "wisdom-quest-mail-readback"
            subprocess.run([str(inspect), "-source", str(inner), "-files", f"{EVT},{STONE}",
                            "-tokens", "-output", str(dest)], check=True, timeout=180, capture_output=True)
        finally:
            lr.PVF_CACHE = old_cache
    records = {}
    for row in read(dest / "exports.json"):
        path = row["entry"]["archive_path"]
        raw = dest / row["raw_file"]
        if sha(raw) != row["raw_sha256"] or path in records:
            raise ValueError("damage or duplication in paired script export")
        records[path] = {"path": path, "sha256": row["raw_sha256"], "cells": read(raw.with_suffix(".tokens.json"))}
        if path == STONE and raw.read_bytes() != stock_stone.read_bytes():
            raise ValueError("paired stone differs from the original")
    if set(records) != {EVT, STONE}:
        raise ValueError("missing paired quest evidence")
    cells = records[EVT]["cells"]
    at, = [i for i, c in enumerate(cells) if c["type"] == 3 and c.get("text") == "[quest]"]
    if [cells[at + i * 6].get("text") for i in range(1, 5)] != [zh for _, zh in LABELS]:
        raise ValueError("paired quest text is not the checked Chinese revision")
    put(out / "wisdom-quest-mail-proof.json", {"client_sha256": client,
        "source_sha256": read(source / "source-rules.json")["source"]["checksum"],
        "evt": records[EVT], "stone": records[STONE]})
    for k in RELATIVE:
        path = (prior.parent / profile[k]).resolve(strict=True)
        shutil.copyfile(path, out / path.name)
        profile[k] = path.name
    for name in ("batch-schedule.json", "pixel-encounter-source.json"):
        shutil.copyfile(prior.parent / name, out / name)
    profile["wisdom_quest_mail_proof"] = "wisdom-quest-mail-proof.json"
    put(out / "wisdom-combined-profile.json", profile)
    print("4165: paired 4 Chinese quest labels and original account-inventory stone")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for key in FIELDS:
        parser.add_argument("--" + key, required=True, type=Path)
    args = parser.parse_args()
    build(*(getattr(args, k.replace("-", "_")).resolve(strict=k != "out") for k in FIELDS))
