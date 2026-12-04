"""Bind the paired 512 reward table to the combined, uninstalled client."""

import argparse
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr
from us100_legacy_activity_ui_audit import sha
from us100_legacy_batch_preview import put, read


MINE = "live/event/kor/2021/1014_welcomemining/welcomeminingevent.evt"
TICKET = "stackable/50081001/50081863.stk"
SOURCE_HASH = "66236287050c2f34822df5f6063dbeffab95593dc96ef7b79b7118d281a854c4"
HISTORICAL_TICKET = "232bb6211896076e75dea5aa977d5244f927dfbcfd586412336b3999e1bed228"
STAGED_TICKET = "08d3b074775074b282ad2a66ac8ccac1eac9cf67944711a011066b36749df9de"


def build(prior, inspect, original, out):
    staging = (ROOT / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists():
        raise ValueError("choose a fresh workspace staging directory")
    p = read(prior)
    rec = (prior.parent / p["client_receipt"]).resolve(strict=True)
    receipt = read(rec)
    pvf = rec.parent / "Script.pvf"
    client = receipt["candidate_sha256"]
    bundle = (prior.parent / p["source_bundle"]).resolve(strict=True)
    rules = read(bundle / "source-rules.json")
    source = rules["source"]["checksum"]
    ticket = rules["spacetime_ticket_items"]["50081863"]
    if receipt["installed"] or p["combined_client_files"]["Script.pvf"] != client or sha(pvf) != client:
        raise ValueError("mismatched 512 client")
    if sha(original) != SOURCE_HASH or ticket["path"] != TICKET or ticket["sha256"] != HISTORICAL_TICKET:
        raise ValueError("mismatched 512 originals")
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".mining-proof-", dir=out) as temp:
        old = lr.PVF_CACHE
        lr.PVF_CACHE = Path(temp) / "cache"
        try:
            inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
            export = out / "mining-readback"
            subprocess.run([str(inspect), "-source", str(inner), "-files", f"{MINE},{TICKET}", "-tokens",
                            "-output", str(export)], check=True, timeout=180, capture_output=True)
            rows = {r["entry"]["archive_path"]: r for r in read(export / "exports.json")}
            assets = {}
            for path, expected in ((MINE, SOURCE_HASH), (TICKET, STAGED_TICKET)):
                r = rows[path]
                raw = export / r["raw_file"]
                if r["raw_sha256"] != expected or sha(raw) != expected:
                    raise ValueError(f"mining candidate data mismatch: {path}")
                assets[path] = {"path": path, "sha256": expected, "cells": read(raw.with_suffix(".tokens.json"))}
        finally:
            lr.PVF_CACHE = old
    stock = ticket["cells"]
    dates = [i for i, t in enumerate(stock) if t.get("text") == "[expiration date]"]
    if (assets[MINE]["cells"] != read(original.with_suffix(".tokens.json"))
            or len(dates) != 1 or stock[dates[0] + 1].get("text") != "2022-05-31 09:00:00"
            or stock[:dates[0]] + stock[dates[0] + 2:] != assets[TICKET]["cells"]):
        raise ValueError("mining typed data mismatch")
    for k in ("pixel_encounter_proof", "pixel_material_proof", "wisdom_terminal_arcade_proof"):
        old = (prior.parent / p[k]).resolve(strict=True)
        shutil.copyfile(old, out / old.name)
        p[k] = old.name
    for name in ("pixel-encounter-source.json", "batch-schedule.json"):
        shutil.copyfile(prior.parent / name, out / name)
    for k in ("client_receipt", "source_bundle", "exchange_evidence", "ticket_evidence", "historical_entry_evidence", "pixel_open_proof"):
        p[k] = str((prior.parent / p[k]).resolve(strict=True))
    p["welcome_mining_proof"] = "welcome-mining-proof.json"
    put(out / p["welcome_mining_proof"], {"client_sha256": client, "source_sha256": source, "script": assets[MINE],
        "source_ticket_sha256": HISTORICAL_TICKET, "candidate_ticket_sha256": STAGED_TICKET})
    put(out / "wisdom-combined-profile.json", p)
    print("512 table: exact raw and typed readback; item 50081863 differs only by its already removed history expiry")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    fields = ("profile", "inspect", "original", "out")
    for field in fields:
        parser.add_argument("--" + field, type=Path, required=True)
    args = parser.parse_args()
    build(*(getattr(args, f).resolve() for f in fields))
