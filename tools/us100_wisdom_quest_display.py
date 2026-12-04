"""Carry a verified batch forward with the four Wisdom Simulator goal strings."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr, rewrap_inner_to_client_pvf
from us100_legacy_activity_ui_audit import sha

EVT = "event/universal/guideofwisdomsimulator.evt"
ITEMS = "event/universal/guideofwisdomsimulatoritem.evt"
LABELS = (
    ("Obtain 10 items", "获得10件装备"),
    ("Disassemble 30 items", "分解30件装备"),
    ("Obtain 1 Mythic (Drop only)", "从掉落中获得1件神话装备"),
    ("Complete all upgrades", "完成全部升级"),
)


def read(path):
    return json.loads(path.read_text(encoding="utf-8-sig"))


def write(path, data):
    with path.open("x", encoding="utf-8") as f:
        json.dump(data, f, indent=2, ensure_ascii=False)
        f.write("\n")


def goal_cells(old, new):
    headers = [i for (i, c) in enumerate(old) if c.get("text") == "[quest]" and c["type"] == 3]
    if len(headers) != 1 or len(old) != len(new):
        raise ValueError("Wisdom EVT goal schema or script length changed")
    start = headers[0]
    cells = [start + 6 * i for i in range(1, 5)]
    for i, (before, after) in enumerate(zip(old, new, strict=True)):
        if i in cells:
            src, dst = LABELS[cells.index(i)]
            if before.get("text") != src or after.get("text") != dst or before["type"] != 6 or after["type"] != 6:
                raise ValueError(f"incorrect display-only Wisdom cell {i}")
        elif before != after:
            raise ValueError(f"unexpected change in Wisdom EVT cell {i}")
    return cells


def build(previous, out):
    previous, out = previous.resolve(strict=True), out.resolve()
    runtime = (ROOT / "runtime").resolve(strict=True)
    if not out.is_relative_to(runtime) or not previous.is_relative_to(runtime) or out.exists():
        raise ValueError("both directories must be isolated; output must be new")
    rec = read(previous)
    base = (previous.parent / "Script.pvf").resolve(strict=True)
    live = Path(rec["client_source"]).resolve(strict=True)
    if rec["installed"] or sha(base) != rec["candidate_sha256"] or sha(live) != rec["source_sha256"]:
        raise ValueError("previous batch or original live fingerprint changed")
    art = rec["pass_mission_repairs"]
    rel = Path(art["pack"])
    if rel.is_absolute() or "\\" in art["pack"] or rel.parts[0] != "ImagePacks2" or len(rel.parts) != 2:
        raise ValueError("invalid paired NPK path")
    npk = previous.parent / rel
    if sha(npk) != art["pack_sha256"] or (live.parent / rel).exists():
        raise ValueError("pass NPK changed or is unexpectedly present in live client")
    out.mkdir()
    env = dict(os.environ, GOCACHE=str(ROOT / "tools/gocache"), GOPATH=str(ROOT / "tools/gopath"))

    def run(exe, *args):
        subprocess.run([str(exe), *map(str, args)], cwd=ROOT / "server-us100",
                       env=env, check=True, timeout=180)

    paths = [EVT, ITEMS, *rec["paths_changed"]]
    with tempfile.TemporaryDirectory(prefix=".wisdom-", dir=out) as w:
        t = Path(w)
        lr.PVF_CACHE = t / "cache"
        base_fp = lr.pvf_fingerprint(base)
        src = lr.ensure_inner_pvf(base, base_fp)
        go = ROOT / "tools/go/bin/go.exe"
        locale, inspect = t / "pvflocalize.exe", t / "pvfinspect.exe"
        for exe in (locale, inspect):
            run(go, "build", "-o", exe, "./cmd/" + exe.stem)
        tables, plan = t / "empty-uv", t / "quest.json"
        tables.mkdir()
        write(plan, {EVT: [{"field": "[quest display]", "source": a, "target": b, "count": 1}
                           for a, b in LABELS]})
        merged, candidate = t / "translated.inner.pvf", out / "Script.pvf"
        run(locale, "-source", src, "-dir", tables, "-inline-plan", plan, "-output", merged)
        if base_fp["inner"]:
            merged.rename(candidate)
        else:
            rewrap_inner_to_client_pvf(merged, candidate, live.parent)
        dst = lr.ensure_inner_pvf(candidate, lr.pvf_fingerprint(candidate))
        exports = []
        for archive, phase in ((src, "before"), (dst, "after")):
            dest = t / phase
            run(inspect, "-source", archive, "-output", dest, "-files", ",".join(paths))
            indexes = {row["entry"]["archive_path"]: row["raw_sha256"]
                       for row in read(dest / "exports.json")}
            run(inspect, "-source", archive, "-output", dest / "typed", "-files", EVT, "-tokens")
            if set(indexes) != set(paths):
                raise ValueError("round-trip archive verification did not cover the whole batch")
            exports.append((indexes, read(dest / "typed" / ("00-" + Path(EVT).name + ".tokens.json"))))
        (a, words_a), (b, words_b) = exports
        if {p for p in paths if a[p] != b[p]} != {EVT}:
            raise ValueError("unexpected raw script delta in checked batch entries")
        cells = goal_cells(words_a, words_b)
    (out / rel.parent).mkdir()
    shutil.copyfile(npk, out / rel)
    if sha(out / rel) != art["pack_sha256"] or sha(live) != rec["source_sha256"] or (live.parent / rel).exists():
        raise ValueError("paired NPK or live PVF changed during readback")
    rec.update(candidate=str(candidate), candidate_sha256=sha(candidate), paths_changed=[*rec["paths_changed"], EVT])
    rec["wisdom_quest_display"] = {
        "path": EVT, "changed_cells": cells, "labels": list(LABELS),
        "verified_unchanged_entries": sorted(set(paths) - {EVT}),
        "native_visual_verified": False,
    }
    write(out / "receipt.json", rec)


if __name__ == "__main__":
    args = argparse.ArgumentParser(description=__doc__)
    args.add_argument("--previous", type=Path, required=True)
    args.add_argument("--out", type=Path, required=True)
    ns = args.parse_args()
    build(ns.previous, ns.out)
