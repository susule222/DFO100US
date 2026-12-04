"""Pair the untouched 617 encounter roster to the staged combined PVF."""

import argparse
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr
from us100_legacy_activity_ui_audit import sha
from us100_legacy_batch_preview import read, put

EVIDENCE_SHA = "8dca0b45f2fdc2d25299288570a3c600295fa27afebcf05e8269d5ae7cb2795d"


def build(prior, original, inspect, out):
    staging = (ROOT / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists():
        raise ValueError("choose a fresh, offline preview directory")
    profile = read(prior)
    receipt_path = (prior.parent / profile["client_receipt"]).resolve(strict=True)
    receipt = read(receipt_path)
    pvf = receipt_path.parent / "Script.pvf"
    if (receipt["installed"] or not profile.get("pixel_open_proof") or
            receipt["candidate_sha256"] != sha(pvf) or profile["combined_client_files"]["Script.pvf"] != receipt["candidate_sha256"] or
            sha(original) != EVIDENCE_SHA):
        raise ValueError("mismatched r68 preview or original 617 roster")
    data = read(original)
    records = [data["index"], data["layout"], *data["scripts"].values()]
    paths = {r["path"]: r["sha256"] for r in records}
    if len(records) != 28 or len(paths) != 28:
        raise ValueError("expected one original map, one index and 26 original monster scripts")
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".pixel-encounters-", dir=out) as tmp:
        previous = lr.PVF_CACHE
        lr.PVF_CACHE = Path(tmp) / "cache"
        try:
            inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
            export = out / "encounter-readback"
            subprocess.run([str(inspect), "-source", str(inner), "-files", ",".join(paths),
                            "-output", str(export), "-tokens"], check=True, timeout=180, capture_output=True)
            rows = {r["entry"]["archive_path"]: r for r in read(export/"exports.json")}
            if set(rows) != set(paths):
                raise ValueError("missing paired client roster assets")
            for rec in records:
                row = rows[rec["path"]]
                raw = export/row["raw_file"]
                actual = read(raw.with_suffix(".tokens.json"))
                if rec is data["layout"]:
                    # The source bundle captured the full raw digest but
                    # retained only the typed [monster] placement section.
                    start = [n for n,t in enumerate(actual) if (t["type"],t.get("text")) == (3,"[monster]")]
                    end = [n for n,t in enumerate(actual) if (t["type"],t.get("text")) == (3,"[/monster]")]
                    if len(start) != 1 or len(end) != 1 or start[0] >= end[0]:
                        raise ValueError("invalid 617 runtime placement section")
                    actual = actual[start[0]:end[0]+1]
                if sha(raw) != rec["sha256"] or row["raw_sha256"] != rec["sha256"] or actual != rec["cells"]:
                    raise ValueError(f"client monster or placement differs: {rec['path']}")
        finally:
            lr.PVF_CACHE = previous
    shutil.copyfile(original, out/"pixel-encounter-source.json")
    source = (prior.parent/profile["source_bundle"]).resolve(strict=True)
    put(out/"pixel-encounter-proof.json", {
        "client_sha256": receipt["candidate_sha256"], "source_sha256": read(source/"source-rules.json")["source"]["checksum"],
        "entries": paths, "original_archive_evidence_sha256": EVIDENCE_SHA,
    })
    for k in ("client_receipt", "source_bundle", "exchange_evidence", "ticket_evidence", "historical_entry_evidence", "pixel_open_proof"):
        profile[k] = str((prior.parent/profile[k]).resolve(strict=True))
    profile["pixel_encounter_proof"] = "pixel-encounter-proof.json"
    put(out/"wisdom-combined-profile.json", profile)
    shutil.copyfile(prior.parent/"batch-schedule.json", out/"batch-schedule.json")
    print("617: 28 raw digests, 27 full token tables and the map placement block match.")


if __name__ == "__main__":
    cmd = argparse.ArgumentParser(description=__doc__)
    fields = ("profile", "original", "inspect", "out")
    for field in fields:
        cmd.add_argument("--"+field, type=Path, required=True)
    args = cmd.parse_args()
    build(*(getattr(args, f).resolve() for f in fields))
