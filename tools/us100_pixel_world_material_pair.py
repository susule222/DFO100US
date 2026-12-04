"""Pair the stock 617 Goblin material record to the uninstalled combined PVF."""

import argparse
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr
from us100_legacy_activity_ui_audit import sha
from us100_legacy_batch_preview import PIXEL, read, put
from us100_pixel_encounter_pair import EVIDENCE_SHA


ENTRIES = {
    "monster": ("monster/goblin.evt", "2fa22912679ca09ef00eebf8b4b2f397a4f4427403377621eb8d0041b77dc600"),
    "index": ("item.evt", "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067"),
    "item": ("item/material/13.evt", "1589f1770cecf838afefb3240bd702660a56a984cbdc13759096f4ac446944c0"),
}


def build(prior, inspect, out):
    staging = (ROOT / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists():
        raise ValueError("choose a fresh workspace staging directory")
    p = read(prior)
    encounter_proof = (prior.parent / p["pixel_encounter_proof"]).resolve(strict=True)
    encounter = read(encounter_proof)
    orig_path = encounter_proof.parent / "pixel-encounter-source.json"
    pvf_receipt = (prior.parent / p["client_receipt"]).resolve(strict=True)
    receipt = read(pvf_receipt)
    open_proof = read((prior.parent / p["pixel_open_proof"]).resolve(strict=True))
    pvf = pvf_receipt.parent / "Script.pvf"
    client, source = encounter["client_sha256"], encounter["source_sha256"]
    if (receipt["installed"] or receipt["candidate_sha256"] != client or sha(pvf) != client
            or p["combined_client_files"]["Script.pvf"] != client
            or sha(orig_path) != EVIDENCE_SHA
            or open_proof["Client"] != client or open_proof["Source"] != source):
        raise ValueError("mismatched combined 617 cold trial")
    paths = {k: PIXEL + row[0] for k, row in ENTRIES.items()}
    orig = read(orig_path)
    proof = {"client_sha256": client, "source_sha256": source}
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".pixel-material-", dir=out) as tmp:
        previous = lr.PVF_CACHE
        lr.PVF_CACHE = Path(tmp) / "cache"
        try:
            inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
            export = out / "material-readback"
            subprocess.run([str(inspect), "-source", str(inner), "-files", ",".join(paths.values()),
                            "-output", str(export), "-tokens"], check=True, timeout=180, capture_output=True)
            rows = {r["entry"]["archive_path"]: r for r in read(export/"exports.json")}
            if set(rows) != set(paths.values()):
                raise ValueError("incomplete 617 material readback")
            for key, path in paths.items():
                row = rows[path]
                raw = export / row["raw_file"]
                expected = ENTRIES[key][1]
                if sha(raw) != expected or row["raw_sha256"] != expected:
                    raise ValueError(f"different roster/material record: {path}")
                proof[key] = {"path": path, "sha256": expected, "cells": read(raw.with_suffix(".tokens.json"))}
        finally:
            lr.PVF_CACHE = previous
    if proof["monster"] != orig["scripts"][paths["monster"]] or proof["index"] != open_proof["Index"]:
        raise ValueError("material tables did not match the existing source pair")
    for k in ("client_receipt", "source_bundle", "exchange_evidence", "ticket_evidence", "historical_entry_evidence", "pixel_open_proof"):
        p[k] = str((prior.parent / p[k]).resolve(strict=True))
    shutil.copyfile(encounter_proof, out / "pixel-encounter-proof.json")
    shutil.copyfile(orig_path, out / orig_path.name)
    shutil.copyfile(prior.parent / "batch-schedule.json", out / "batch-schedule.json")
    p["pixel_encounter_proof"] = "pixel-encounter-proof.json"
    p["pixel_material_proof"] = "pixel-material-proof.json"
    put(out / p["pixel_material_proof"], proof)
    put(out / "wisdom-combined-profile.json", p)
    print("617 Goblin, item index, material 14: 3 exact combined-client readbacks")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    fields = ("profile", "inspect", "out")
    for field in fields:
        parser.add_argument("--" + field, type=Path, required=True)
    args = parser.parse_args()
    build(*(getattr(args, f).resolve() for f in fields))
