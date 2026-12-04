"""Pair the full 512 attachment set and mail keys to the uninstalled US100 PVF."""

import argparse
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr
from us100_halloween_ui_cn import decode_uv
from us100_legacy_activity_ui_audit import sha
from us100_legacy_batch_preview import put, read


ITEMS = (50007754, 50007755, 50007756, 50007757, 50007758, 50007759, 50007760, 50007761, 50007770, 50081863)
TITLE = "event_512_mail_title"
BODY = "event_512_mail_msg"
UV = "string/event.uv.str"


def build(prior, inspect, out):
    staging = (ROOT / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists():
        raise ValueError("choose a fresh workspace staging directory")
    profile = read(prior)
    mine = read((prior.parent / profile["welcome_mining_proof"]).resolve(strict=True))
    receipt_path = (prior.parent / profile["client_receipt"]).resolve(strict=True)
    receipt = read(receipt_path)
    pvf = receipt_path.parent / "Script.pvf"
    client = receipt["candidate_sha256"]
    source = (prior.parent / profile["source_bundle"]).resolve(strict=True)
    if (receipt["installed"] or sha(pvf) != client or profile["combined_client_files"]["Script.pvf"] != client
            or mine["client_sha256"] != client or mine["source_sha256"] != read(source / "source-rules.json")["source"]["checksum"]):
        raise ValueError("mismatched combined mining mail source or client")
    paths = {i: f"stackable/{50081001 if i == 50081863 else 50007001}/{i}.stk" for i in ITEMS}
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".mail-512-", dir=out) as tmp:
        old = lr.PVF_CACHE
        lr.PVF_CACHE = Path(tmp) / "cache"
        try:
            inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
            export = out / "mail-readback"
            wanted = [*paths.values(), UV]
            subprocess.run([str(inspect), "-source", str(inner), "-files", ",".join(wanted),
                            "-tokens", "-output", str(export)], check=True, timeout=180, capture_output=True)
            rows = {r["entry"]["archive_path"]: r for r in read(export / "exports.json")}
            if set(rows) != set(wanted):
                raise ValueError("incomplete mining mail source readback")
            for path, row in rows.items():
                if sha(export / row["raw_file"]) != row["raw_sha256"]:
                    raise ValueError(f"mining mail readback damaged: {path}")
            items = {}
            for i, path in paths.items():
                r = rows[path]
                raw = export / r["raw_file"]
                items[i] = {"path": path, "sha256": r["raw_sha256"], "cells": read(raw.with_suffix(".tokens.json"))}
            uv = (export / rows[UV]["raw_file"]).read_bytes()
            keys = [(k, v) for k, v in decode_uv(uv) if k in (TITLE, BODY)]
            if len(keys) != 2 or set(k for k, _ in keys) != {TITLE, BODY} or any(not v.strip() for _, v in keys):
                raise ValueError("incomplete mining mail UV keys")
        finally:
            lr.PVF_CACHE = old
    if items[50081863]["sha256"] != mine["candidate_ticket_sha256"]:
        raise ValueError("wrong mining mail ticket")
    put(out / "welcome-mining-mail-proof.json", {"client_sha256": client, "source_sha256": mine["source_sha256"],
        "title_key": TITLE, "body_key": BODY, "items": items})
    put(out / "welcome-mining-mail-uv-evidence.json", {"path": UV, "sha256": rows[UV]["raw_sha256"],
        "keys": dict(keys), "ascii_fallback_used_by_isolated_inbox": True})
    for k in ("pixel_encounter_proof", "pixel_material_proof", "wisdom_terminal_arcade_proof", "welcome_mining_proof"):
        old = (prior.parent / profile[k]).resolve(strict=True)
        shutil.copyfile(old, out / old.name)
        profile[k] = old.name
    for name in ("pixel-encounter-source.json", "batch-schedule.json"):
        shutil.copyfile(prior.parent / name, out / name)
    for k in ("client_receipt", "source_bundle", "exchange_evidence", "ticket_evidence", "historical_entry_evidence", "pixel_open_proof"):
        profile[k] = str((prior.parent / profile[k]).resolve(strict=True))
    profile["welcome_mining_mail_proof"] = "welcome-mining-mail-proof.json"
    put(out / "wisdom-combined-profile.json", profile)
    print("512: ten original attachment definitions and two mail keys resolved in the paired PVF")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    fields = ("profile", "inspect", "out")
    for field in fields:
        parser.add_argument("--" + field, type=Path, required=True)
    args = parser.parse_args()
    build(*(getattr(args, f).resolve() for f in fields))
