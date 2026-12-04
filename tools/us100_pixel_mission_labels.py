"""Stage two source-proven 617 Chinese label corrections without installing."""
import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr, rewrap_inner_to_client_pvf
from us100_halloween_ui_cn import decode_uv, verify_uv
from us100_legacy_activity_ui_audit import sha

UV = "string/event.uv.str"
EVT = "live/event/kor/2021/1021_legendofbits/evt/legendofbitsevent.evt"
EVT_SHA = "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6"
PREV_PVF = "3e9ee52325b065a1117e289b73ea22046effe9bd573209b411c03557a2a81550"
NPK = "ImagePacks2/sprite_interface2_ui_aradpass_us100_legacy516_mission_row.NPK"


def read(path):
    return json.loads(path.read_text(encoding="utf-8-sig"))


def corrections(rows, old_uv):
    first, = (i for i, r in enumerate(rows) if r["type"] == 3 and r.get("text") == "[limited mission]")
    last, = (i for i, r in enumerate(rows) if r["type"] == 3 and r.get("text") == "[/limited mission]")
    if last - first - 1 != 121:
        raise ValueError("unexpected source limited mission length")
    old = decode_uv(old_uv)
    result = {}
    for i, current, goal in ((8, 15, 20), (9, 20, 30)):
        cells = rows[first+1+11*i:first+1+11*(i+1)]
        label = f"lob_limitmission_{i:02d}"
        if cells[0].get("text") != "ending" or (cells[2]["type"], cells[2]["value"]) != (0, goal) or (
            cells[6]["type"], cells[6].get("reference")
        ) != (8, f"<23::{label}>"):
            raise ValueError(f"missing exact goal/key binding: {label}")
        if [v for k, v in old if k == label] != [f"收集{current}个结局"]:
            raise ValueError(f"old localization differs from reviewed source: {label}")
        result[label] = f"收集{goal}个结局"
    return result


def build(previous, evidence, out):
    previous, evidence, out = (p.resolve() for p in (previous, evidence, out))
    runtime = (ROOT / "runtime").resolve()
    if not all(p.is_relative_to(runtime) for p in (previous, evidence, out)) or out.exists():
        raise ValueError("use a new isolated runtime output directory")
    prior, src_root = read(previous), previous.parent
    files = prior["candidate_sha256_by_file"]
    if set(files) != {"Script.pvf", "dstr.dat", NPK} or files["Script.pvf"] != PREV_PVF or any(
        sha(src_root / name) != h for name, h in files.items()
    ):
        raise ValueError("paired baseline has changed")
    xuis = sorted(x["entry"]["archive_path"] for x in read(evidence / "raw" / "exports.json"))
    if len(xuis) != 115 or len(set(xuis)) != 115 or any(not p.endswith(".xui") for p in xuis):
        raise ValueError("baseline does not supply 115 exact activity XUIs")
    contracts = [EVT, "list/event.lst", "stackable/50081001/50081934.stk"]
    paths = [*xuis, UV, *contracts]
    env = dict(os.environ, GOCACHE=str(ROOT / "tools/gocache"), GOPATH=str(ROOT / "tools/gopath"))
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".pixel-label-", dir=out) as scratch:
        t = Path(scratch)
        lr.PVF_CACHE = t / "cache"
        def extract(outer, dest):
            inner = lr.ensure_inner_pvf(outer, lr.pvf_fingerprint(outer))
            subprocess.run([str(evidence / "pvfinspect.exe"), "-source", str(inner), "-output", str(dest),
                            "-files", ",".join(paths), "-tokens"], check=True, env=env, timeout=180, capture_output=True)
            rows = {x["entry"]["archive_path"]: x for x in read(dest / "exports.json")}
            if set(rows) != set(paths) or any(sha(dest / r["raw_file"]) != r["raw_sha256"] for r in rows.values()):
                raise ValueError("incomplete or corrupt exact export")
            return inner, rows
        before, after = t / "before", t / "after"
        inner, base = extract(src_root / "Script.pvf", before)
        evt_path = before / base[EVT]["raw_file"]
        if sha(evt_path) != EVT_SHA:
            raise ValueError("617 source gameplay EVT changed")
        base_uv = (before / base[UV]["raw_file"]).read_bytes()
        changes = corrections(read(evt_path.with_suffix(".tokens.json")), base_uv)
        layer, plan, packed = t / "event.uv.str", t / "plan.json", t / "merged.inner.pvf"
        layer.write_bytes("".join(f"{k}>{v}\r\n" for k, v in changes.items()).encode("utf-8"))
        plan.write_text(json.dumps({"layers": [{"path": UV, "source": str(layer), "priority": 0,
                                                "mod_id": "pixel-mission-source-labels"}]}), encoding="utf-8")
        go, merge = ROOT / "tools/go/bin/go.exe", t / "pvfmerge.exe"
        for cmd in ([go, "build", "-o", merge, "./cmd/pvfmerge"],
                    [merge, "-source", inner, "-plan", plan, "-output", packed]):
            subprocess.run([str(x) for x in cmd], cwd=ROOT / "server-us100", env=env, check=True, timeout=240)
        candidate = out / "Script.pvf"
        if lr.pvf_fingerprint(src_root / "Script.pvf")["inner"]:
            packed.rename(candidate)
        else:
            rewrap_inner_to_client_pvf(packed, candidate, Path("D:/DNF/client/100US/DFO"))
        _, check = extract(candidate, after)
        if [p for p in paths if base[p]["raw_sha256"] != check[p]["raw_sha256"]] != [UV]:
            raise ValueError("unrelated XUI, binding or item changed")
        verify_uv(base_uv, (after / check[UV]["raw_file"]).read_bytes(), changes)
    for name in ("dstr.dat", NPK):
        target = out / name
        target.parent.mkdir(exist_ok=True)
        shutil.copyfile(src_root / name, target)
        if sha(target) != files[name]:
            raise ValueError(f"paired companion changed: {name}")
    report = {
        "status": "offline_candidate_only", "installed": False, "rendering_verified": False,
        "predecessor_sha256": PREV_PVF, "required_live_exe_sha256": prior["required_live_exe_sha256"],
        "candidate_sha256_by_file": {name: sha(out / name) for name in files},
        "scope": "only two player-facing event UV labels; the isolated claim fixture is not packed",
        "changed_entry": UV, "labels": changes, "unchanged_activity_xuis": len(xuis),
        "unchanged_contract_entries": contracts,
    }
    (out / "receipt.json").write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    print(json.dumps(report, ensure_ascii=False))


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--previous", type=Path, required=True)
    p.add_argument("--baseline-evidence", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    a = p.parse_args()
    build(a.previous, a.baseline_evidence, a.out)
