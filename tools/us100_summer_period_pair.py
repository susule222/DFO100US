"""Build and audit the 612 date-aligned combined PVF; never install it."""
from __future__ import annotations

import argparse
from datetime import datetime, timedelta
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

from fix_event_detail_ui import render_evt_script
from us100_halloween_assets import ROOT, lr, rewrap_inner_to_client_pvf
from us100_legacy_activity_ui_audit import sha
from us100_legacy_batch_preview import put, read
from us100_legacy_hud_pair import semantic

BASELINE = "504840c6afbdbdffc7a07806573b9d6104fc5e385848d49ac74fda2c4d650ac4"
ENTRY = "live/event/kor/2021/0722_summer2021attendance/summerattendanceevent.evt"
ORIGINAL = ("2021-07-08 06:00:00", "2021-09-02 06:00:00")
ENTRY_SHA = "01120c4557aea9a61a8bd9cbb2ffdfaac5d9d0c24c2c0da50c6d148f8c2a5345"
EVT_PROOF = "native-summer-period.evt"


def patch_period(cells, start, end):
    expected = [(3, "[event period]"), *((6, x) for x in ORIGINAL)]
    tags = [i for i, c in enumerate(cells) if c["type"] == 3 and c.get("text") == "[event period]"]
    if len(tags) != 1 or semantic(cells[tags[0]:tags[0]+3]) != expected:
        raise ValueError("not the exact source 612 date field")
    i = tags[0]
    result = [dict(cell) for cell in cells]
    for n, t in enumerate((start, end), i+1):
        result[n]["text"] = t.strftime("%Y-%m-%d %H:%M:%S")
    return i, result


def period(schedule):
    if schedule.get("kind") != "us100-legacy-batch-schedule-v1":
        raise ValueError("612 calendar requires a private batch schedule")
    config = schedule["summer_attendance"]
    start, end = (datetime.fromisoformat(config[k]) for k in ("starts_at", "ends_at"))
    if (set(config) != {"enabled", "starts_at", "ends_at"} or config["enabled"] is not True or
            start.utcoffset() is None or start.utcoffset() != end.utcoffset() or
            not timedelta(0) < end-start <= timedelta(days=120) or
            not 0 < start.timestamp() < end.timestamp() <= 2147483647 or start.microsecond or end.microsecond):
        raise ValueError("invalid 612 window; the native EVT requires whole seconds in one fixed UTC offset")
    return start, end


def build(previous, schedule, out, evidence, batch):
    staging = (ROOT / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists() or not previous.is_relative_to(staging) or not batch.is_relative_to(staging):
        raise ValueError("choose a fresh staging folder under the activity workspace")
    rc = read(previous)
    old_pvf = previous.parent / "Script.pvf"
    if rc["installed"] or rc["candidate_sha256"] != BASELINE or sha(old_pvf) != BASELINE:
        raise ValueError("wrong uninstalled r64 PVF baseline")
    start, end = period(read(schedule))
    extra = {}

    def track(paths):
        for file, digest in paths.items():
            other = extra.setdefault(file, digest)
            if other != digest:
                raise ValueError(f"conflicting baseline readbacks for {file}")

    for r in read(batch / "summer-native-r61/pvf/exports.json"):
        track({r["entry"]["archive_path"]: r["raw_sha256"]})
    pre = read(batch / "combined-preview-r64-paired/pair-readback.json")
    for label, key in (("legacy-server-candidate-20261204-r65/lotus-pvf-readback.json", "entries"),
                       ("legacy-server-candidate-20261204-r66/terminal-pvf-readback.json", "entries")):
        track(read(batch / label)[key])
    mail = read(batch / "legacy-server-candidate-20261204-r67/mail-source-readback.json")
    if mail["pvf_sha256"] != BASELINE or mail["attachment_templates_count"] != 54 or mail["differences_beyond_expiry"]:
        raise ValueError("missing r67 attachment dependency audit")
    track(pre["source_raw_entries"])
    track({p: v["paired_sha256"] for p, v in mail["items_static"].items()})
    track({"string/event.uv.str": mail["paired_event_uv"]["sha256"],
           "ui/event/informationbuttoninfo.evn": rc["pixel_native_hud"]["sha256"]})
    xs = {a["entry"]["archive_path"] for a in read(evidence / "raw/exports.json")}
    paths = sorted(xs | extra.keys())
    if len(xs) != 115 or extra.get(ENTRY) != ENTRY_SHA:
        raise ValueError("required client audit inventory missing")
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".summer-period-", dir=out) as tmp:
        t = Path(tmp)
        saved_cache = lr.PVF_CACHE
        lr.PVF_CACHE = t / "cache"
        env = dict(os.environ, GOCACHE=str(ROOT / "tools/gocache"), GOPATH=str(ROOT / "tools/gopath"))

        def extract(path, dest):
            inner = lr.ensure_inner_pvf(path, lr.pvf_fingerprint(path))
            subprocess.run([str(evidence/"pvfinspect.exe"), "-source", str(inner), "-files", ",".join(paths),
                            "-output", str(dest), "-tokens"], check=True, timeout=180, capture_output=True)
            exports = {r["entry"]["archive_path"]: r for r in read(dest/"exports.json")}
            if set(exports) != set(paths) or any(sha(dest/r["raw_file"]) != r["raw_sha256"] for r in exports.values()):
                raise ValueError("incorrect static archive export")
            return inner, exports

        try:
            original, changed = t/"original", t/"changed"
            old_inner, a = extract(old_pvf, original)
            for file, digest in extra.items():
                if a[file]["raw_sha256"] != digest:
                    raise ValueError(f"source dependency changed before patch: {file}")
            cells_file = (original/a[ENTRY]["raw_file"]).with_suffix(".tokens.json")
            i, cells = patch_period(read(cells_file), start, end)
            mod = t / "summerattendanceevent.evt"
            mod.write_text(render_evt_script(cells), encoding="utf-8")
            plan, merger, packed = t/"plan.json", t/"pvfmerge.exe", t/"patched.inner.pvf"
            put(plan, {"layers": [{"path": ENTRY, "source": str(mod), "mod_id": "native-612-period", "priority": 0}]})
            for cmd in ([ROOT/"tools/go/bin/go.exe", "build", "-o", merger, "./cmd/pvfmerge"],
                        [merger, "-source", old_inner, "-plan", plan, "-output", packed]):
                subprocess.run([str(s) for s in cmd], cwd=ROOT/"server-us100", env=env, check=True, timeout=240)
            pvf = out / "Script.pvf"
            if lr.pvf_fingerprint(old_pvf)["inner"]:
                packed.rename(pvf)
            else:
                rewrap_inner_to_client_pvf(packed, pvf, Path(rc["client_source"]).parent)
            _, b = extract(pvf, changed)
            evt = changed/b[ENTRY]["raw_file"]
            if [p for p in paths if a[p]["raw_sha256"] != b[p]["raw_sha256"]] != [ENTRY] or (
                    semantic(read(evt.with_suffix(".tokens.json"))) != semantic(cells)):
                raise ValueError("archive readback changed more than the two selected 612 cells")
            for f in (evt, evt.with_suffix(".tokens.json")):
                shutil.copyfile(f, out/(EVT_PROOF if f == evt else "native-summer-period.tokens.json"))
        finally:
            lr.PVF_CACHE = saved_cache
    shutil.copytree(previous.parent/"ImagePacks2", out/"ImagePacks2")
    for rel in ("dstr.dat", "atlas-receipt.json", "native-hud.evn"):
        shutil.copyfile(previous.parent/rel, out/rel)
    for rel in ["dstr.dat", *[str(p.relative_to(out)) for p in (out/"ImagePacks2").rglob("*") if p.is_file()]]:
        if sha(out/rel) != sha(previous.parent/rel):
            raise ValueError("the paired text or atlas was not preserved")
    digest = sha(out/"Script.pvf")
    result = {"path": ENTRY, "sha256": sha(out/EVT_PROOF), "predecessor_entry_sha256": ENTRY_SHA, "client_sha256": digest,
              "starts_at": start.isoformat(), "ends_at": end.isoformat(),
              "native_starts": cells[i+1]["text"], "native_ends": cells[i+2]["text"],
              "changed_cells": [i+1,i+2], "rebased_historical_start": ORIGINAL[0], "rebased_historical_end": ORIGINAL[1]}
    rc.update(candidate=str(out/"Script.pvf"), candidate_sha256=digest, paired_pvf_predecessor=BASELINE, summer_attendance_period=result)
    rc["paths_changed"] = sorted(set(rc["paths_changed"]) | {ENTRY})
    put(out/"receipt.json", rc)
    put(out/"period-readback.json", {"installed": False, "rendering_verified": False, "period": result,
        "preserved_archive_entries": {p: b[p]["raw_sha256"] for p in paths if p != ENTRY}, "pass_mail_STKs_preserved": 54})
    print(f"612 date cells: {result['native_starts']} → {result['native_ends']}; {len(paths)-1} other archive entries unchanged; PVF={digest}")


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    fields = ("previous", "schedule", "out", "evidence", "batch")
    for arg in fields:
        p.add_argument("--"+arg, type=Path, required=True)
    args = p.parse_args()
    build(*(getattr(args, name).resolve() for name in fields))
