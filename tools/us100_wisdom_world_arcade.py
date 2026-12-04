"""Read back and pair the 4165 corridor scripts from the uninstalled client PVF."""

import argparse
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr
from us100_legacy_activity_ui_audit import sha
from us100_legacy_batch_preview import put, read


SOURCE = {
    "pillar": ("passiveobject/kcontents3/hell/obj/hellpillar.obj", "8ff828a0cc58704add1332a26ec4617612b07af670c7d1cea3b72d1f61638361"),
    "dummy": ("monster/kcontents3/hell/dummy/dummy.mob", "11c9290b36a39a302f1a83c210650d7b82dfad37bfe270909fde0341e6ccf8d1"),
    "groups": ("etc/hellparty.etc", "d3007f62e317c0fde0dc26b67106af7ad17545bc0086e242bd776b57ae6ac9f0"),
    "index": ("list/passiveobject.lst", "c1c35ef7a081e0d3645d0cf522d7cae42c5c4e734fc0104a9f7f7d82eb908160"),
    "gate0": ("passiveobject/kcontents3/hell/move_map_renewal/0_1.obj", "b851cf313262aa89995f6466854ced422fbf0c8527e2cf70daa6f3d28e63cd28"),
    "gate1": ("passiveobject/kcontents3/hell/move_map_renewal/1_2.obj", "1e6ca11e4b9035918bc0048370a274a8aeb40e044a087e4de3ca77f019cc4df5"),
    "gate2": ("passiveobject/kcontents3/hell/move_map_renewal/2_3.obj", "5d3b6b20f361584538e4b6a29232b1d329a7ceb33d0e4bf9511bf7dcc4f31a6e"),
    "start": ("map/kcontents3/hell/100000221.map", "566938aaf0f1c3c849b7cc18a8312d0ff5ab09f76eea971553bf061242d02ee3"),
    "end": ("map/kcontents3/hell/100000222.map", "3f972bfd031560177e1e68b5e622725a687069e50139d9c1e2a5fc7961848d03"),
    "end_script": ("monster/kcontents3/hell/dummy/action/proc.act", "33e65ade7ccc26e2211de36c6a7bbb6d00a6b8ae039cb640f5a97213f4541f67"),
    "visual_symbols": ("map/kcontents3/hell/action/random.act", "6d612057d41988a25afe4a61638178a3fea0ca4ce1c299c28279e0c9fce06a3d"),
}
GATE_IDS = (109072688, 109072689, 109072690)


def build(prior, inspect, out):
    staging = (ROOT / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists():
        raise ValueError("choose a fresh workspace staging directory")
    profile = read(prior)
    receipt_path = (prior.parent / profile["client_receipt"]).resolve(strict=True)
    receipt = read(receipt_path)
    pvf = receipt_path.parent / "Script.pvf"
    client = receipt["candidate_sha256"]
    bundle = (prior.parent / profile["source_bundle"]).resolve(strict=True)
    source = read(bundle/"source-rules.json")["source"]["checksum"]
    if (receipt["installed"] or sha(pvf) != client
            or profile["combined_client_files"]["Script.pvf"] != client
            or not profile.get("historical_entry_evidence")):
        raise ValueError("mismatched combined 4165 source or client")
    wanted = {p for p, _ in SOURCE.values()}
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".wisdom-arcade-", dir=out) as tmp:
        old = lr.PVF_CACHE
        lr.PVF_CACHE = Path(tmp)/"cache"
        try:
            inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
            export = out/"arcade-readback"
            subprocess.run([str(inspect), "-source", str(inner), "-files", ",".join(sorted(wanted)),
                            "-output", str(export), "-tokens"], check=True, timeout=180, capture_output=True)
            rows = {r["entry"]["archive_path"]: r for r in read(export/"exports.json")}
            if set(rows) != wanted:
                raise ValueError("incomplete 4165 terminal readback")
            assets = {}
            for key, (path, digest) in SOURCE.items():
                row = rows[path]
                raw = export/row["raw_file"]
                if sha(raw) != digest or row["raw_sha256"] != digest:
                    raise ValueError(f"4165 source mismatch: {path}")
                assets[key] = {"path": path, "sha256": digest, "cells": read(raw.with_suffix(".tokens.json"))}
        finally:
            lr.PVF_CACHE = old
    tokens = assets["index"]["cells"]
    keep = []
    for n, gate_id in enumerate(GATE_IDS):
        matched = [tokens[i:i+2] for i, t in enumerate(tokens) if t["type"] == 0 and t["value"] == gate_id]
        if len(matched) != 1 or len(matched[0]) != 2 or matched[0][1]["type"] != 6 or matched[0][1]["text"].lower() != SOURCE[f"gate{n}"][0]:
            raise ValueError(f"wrong 4165 passive index row: {gate_id}")
        keep.extend(matched[0])
    assets["index"]["cells"] = keep
    put(out/"wisdom-terminal-arcade-proof.json", {
        "client_sha256": client, "source_sha256": source,
        **{k: assets[k] for k in ("pillar", "dummy", "groups", "index")},
        "gates": [assets[f"gate{n}"] for n in range(3)],
    })
    for k in ("pixel_encounter_proof", "pixel_material_proof"):
        old = (prior.parent/profile[k]).resolve(strict=True)
        shutil.copyfile(old, out/old.name)
        profile[k] = old.name
    for name in ("pixel-encounter-source.json", "batch-schedule.json"):
        shutil.copyfile(prior.parent/name, out/name)
    for k in ("client_receipt", "source_bundle", "exchange_evidence", "ticket_evidence", "historical_entry_evidence", "pixel_open_proof"):
        profile[k] = str((prior.parent/profile[k]).resolve(strict=True))
    profile["wisdom_terminal_arcade_proof"] = "wisdom-terminal-arcade-proof.json"
    put(out/"wisdom-combined-profile.json", profile)
    print("4165: 11 source readbacks and 3 exact corridor object index bindings")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    fields = ("profile", "inspect", "out")
    for field in fields:
        parser.add_argument("--" + field, type=Path, required=True)
    args = parser.parse_args()
    build(*(getattr(args, f).resolve() for f in fields))
