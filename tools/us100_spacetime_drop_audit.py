"""Read the source drop EQU/STK definitions back through the paired client PVF."""
import argparse
from collections import Counter, defaultdict
from pathlib import Path
import subprocess
import tempfile

from us100_legacy_activity_ui_audit import lr, sha, virtual
from us100_pass_item_audit import non_expiry_cells
from us100_wisdom_icon_audit import check_frames
from us100_wisdom_quest_display import read, write


def audit(receipt, rules, inspect, out):
    cfg, defs = read(receipt), read(rules)["spacetime_drop_items"]
    candidate, live = receipt.parent / "Script.pvf", Path(cfg["client_source"])
    if sha(candidate) != cfg["candidate_sha256"] or sha(live) != cfg["source_sha256"]:
        raise ValueError("unmatched client candidate or baseline")
    if {k: len(v) for k, v in defs.items()} != {"equipment": 244, "stackable": 14}:
        raise ValueError("bad Spacetime source roster")
    paths = {}
    for group, by_id in defs.items():
        for id, info in by_id.items():
            path = info["path"]
            if path in paths:
                raise ValueError(f"duplicate source item script {path}")
            paths[path] = (id, group, info)
    imgs, kinds = defaultdict(set), Counter()
    raw_delta, semantic_delta, dated = {}, [], {}
    with tempfile.TemporaryDirectory(prefix=".spacetime-drop-audit-", dir=out.parent) as temp:
        work = Path(temp)
        lr.PVF_CACHE = work / "cache"
        inner = lr.ensure_inner_pvf(candidate, lr.pvf_fingerprint(candidate))
        ordered = sorted(paths)
        for begin in range(0, len(ordered), 64):
            batch, target = ordered[begin:begin+64], work / str(begin)
            subprocess.run([str(inspect), "-source", str(inner), "-output", str(target),
                            "-files", ",".join(batch), "-tokens"], timeout=180, check=True)
            rows = read(target / "exports.json")
            if len(rows) != len(batch):
                raise ValueError("missing candidate gear file")
            for row, expected in zip(rows, batch, strict=True):
                path = row["entry"]["archive_path"]
                id, kind, info = paths[path]
                if path != expected:
                    raise ValueError(f"gear path mismatch: {path}")
                cells = read(target / Path(row["raw_file"]).with_suffix(".tokens.json"))
                if row["raw_sha256"] != info["sha256"]:
                    raw_delta[id] = path
                if non_expiry_cells(cells) != non_expiry_cells(info["cells"]):
                    semantic_delta.append({"id": id, "path": path})
                src = info["cells"]
                exp = [src[i+1]["text"] for i, c in enumerate(src) if c["type"] == 3 and c.get("text") == "[expiration date]"]
                if exp:
                    dated[id] = exp
                icons = 0
                for i, cell in enumerate(cells):
                    if cell["type"] != 3 or cell.get("text") not in ("[icon]", "[icon mark]", "[field image]"):
                        continue
                    loc, frame = cells[i+1:i+3]
                    name = virtual(loc.get("text", ""))
                    if loc["type"] != 6 or frame["type"] != 0 or frame["value"] < 0 or not name.endswith(".img"):
                        raise ValueError(f"invalid image binding for {id}")
                    imgs[name].add(frame["value"])
                    kinds[kind] += 1
                    icons += cell.get("text") == "[icon]"
                if icons != 1:
                    raise ValueError(f"unexpected equipment icon count for {id}")
    images, missing, unresolved, unreadable = check_frames(imgs, live.parent / "ImagePacks2")
    meta = {
        "status": "static_only", "candidate_sha256": cfg["candidate_sha256"], "source_rules_sha256": sha(rules),
        "items": len(paths), "bindings": kinds, "distinct_frames": sum(map(len, imgs.values())),
        "images": images, "missing": missing, "unresolved_owners": unresolved, "unreadable_npks": unreadable,
        "raw_delta": raw_delta, "non_expiry_semantic_delta": semantic_delta, "original_dated_items": dated,
        "native_visual_verified": False,
    }
    write(out, meta)
    print(f"513 drop assets: {len(paths)} script matches, {sum(kinds.values())} image bindings, "
          f"{meta['distinct_frames']} distinct frames, {len(missing)} missing, {len(unresolved)} unresolved")
    return not (missing or unresolved)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    for arg in ("receipt", "rules", "inspect", "out"):
        p.add_argument("--" + arg, type=Path, required=True)
    a = p.parse_args()
    raise SystemExit(0 if audit(*(getattr(a, k).resolve() for k in ("receipt", "rules", "inspect", "out"))) else 1)
