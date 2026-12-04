"""Verify the original 617 finite reward and its private calendar without rewriting the PVF."""

import argparse
from datetime import datetime, timedelta
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_legacy_activity_ui_audit import lr, sha
from us100_legacy_batch_preview import put, read


EVT = "live/event/kor/2021/1021_legendofbits/evt/legendofbitsevent.evt"
STK = "stackable/50081001/50081934.stk"
HASHES = {EVT: "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6",
          STK: "ee37d9330e844a2d0eb64f6557eacfedb53db41bd3e8259fe89e634084ef524c"}
RELATIVE = ("wisdom_terminal_arcade_proof", "pixel_encounter_proof", "pixel_material_proof",
            "pixel_fatigue_potion_proof", "welcome_mining_proof", "welcome_mining_mail_proof", "wisdom_quest_mail_proof")


def build(prior, inspect, out):
    runtime = (Path(__file__).resolve().parent.parent / "runtime/legacy-events-batch-20261130").resolve()
    if out.exists() or not out.is_relative_to(runtime):
        raise ValueError("choose a fresh runtime directory")
    profile = read(prior)
    receipt_path = (prior.parent / profile["client_receipt"]).resolve(strict=True)
    receipt = read(receipt_path)
    client, pvf = receipt["candidate_sha256"], receipt_path.parent / "Script.pvf"
    source = (prior.parent / profile["source_bundle"]).resolve(strict=True)
    if receipt["installed"] or client != profile["combined_client_files"]["Script.pvf"] or sha(pvf) != client:
        raise ValueError("expected the paired uninstalled client")
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".mail-617-", dir=out) as tmp:
        saved_cache = lr.PVF_CACHE
        lr.PVF_CACHE = Path(tmp) / "cache"
        try:
            inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
            dest = out / "pixel-mission-mail-readback"
            subprocess.run([str(inspect), "-source", str(inner), "-files", f"{EVT},{STK}",
                            "-tokens", "-output", str(dest)], check=True, timeout=180, capture_output=True)
        finally:
            lr.PVF_CACHE = saved_cache
    rows = {}
    for row in read(dest / "exports.json"):
        path, raw = row["entry"]["archive_path"], dest / row["raw_file"]
        if path in rows or sha(raw) != HASHES[path] or row["raw_sha256"] != HASHES[path]:
            raise ValueError("paired reward or mission bytes differ from the original")
        rows[path] = {"path": path, "sha256": row["raw_sha256"], "cells": read(raw.with_suffix(".tokens.json"))}
    start = datetime.fromisoformat(profile["window"]["starts_at"])
    put(out / "pixel-mission-mail-proof.json", {
        "client_sha256": client, "source_sha256": read(source / "source-rules.json")["source"]["checksum"],
        "evt": rows[EVT], "reward": rows[STK], "daily_reset_hour_utc": 9,
        "candidate_window": {"enabled": True, "starts_at": start.isoformat(),
                             "ends_at": (start + timedelta(days=42)).isoformat()},
    })
    for key in RELATIVE:
        old = (prior.parent / profile[key]).resolve(strict=True)
        shutil.copyfile(old, out / old.name)
        profile[key] = old.name
    for name in ("batch-schedule.json", "pixel-encounter-source.json"):
        shutil.copyfile(prior.parent / name, out / name)
    profile["pixel_mission_mail_proof"] = "pixel-mission-mail-proof.json"
    put(out / "wisdom-combined-profile.json", profile)
    print("617: original limited quest reward verified; separate 42-day candidate calendar, 09:00 UTC reset")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("profile", "inspect", "out"):
        parser.add_argument("--" + key, type=Path, required=True)
    a = parser.parse_args()
    build(a.profile.resolve(strict=True), a.inspect.resolve(strict=True), a.out.resolve())
