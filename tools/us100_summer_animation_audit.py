"""Read-only audit of the 612 XUI's direct ANI frame dependencies.

Input folders are exact pvfinspect -files -tokens exports from the same PVF.
This doesn't check game rendering or claim that baked Korean captions are localized.
"""

import argparse
from collections import defaultdict
import json
from pathlib import Path
import re

from us100_halloween_ui_cn import native_xml
from us100_legacy_activity_ui_audit import sha, virtual
from us100_wisdom_icon_audit import check_frames


def read_json(path):
    return json.loads(path.read_text(encoding="utf-8-sig"))


def export_entries(folder, suffix):
    result = {}
    for row in read_json(folder / "exports.json"):
        name = virtual(row["entry"]["archive_path"])
        if not name.endswith(suffix):
            continue
        raw = folder / row["raw_file"]
        if name in result or sha(raw) != row["raw_sha256"]:
            raise ValueError(f"duplicate or mismatched export: {name}")
        result[name] = (row["raw_sha256"], raw)
    return result


def extract_frames(tokens):
    def tag(name):
        return [i for i, cell in enumerate(tokens) if cell["type"] == 3 and cell.get("text") == name]

    (left,), (right,), (max_i,) = tag("[IMAGE PATH]"), tag("[/IMAGE PATH]"), tag("[FRAME MAX]")
    paths = tokens[left + 1:right]
    if not paths or any(c["type"] != 6 or not virtual(c["text"]).endswith(".img") for c in paths):
        raise ValueError("unexpected 612 ANI path table")
    refs = []
    for i in tag("[IMAGE EX]"):
        slot, frame = tokens[i + 1:i + 3]
        if slot["type"] != 0 or frame["type"] != 0 or not 0 <= slot["value"] < len(paths) or frame["value"] < 0:
            raise ValueError("unexpected 612 ANI image binding")
        refs.append((virtual(paths[slot["value"]]["text"]), frame["value"]))
    frames = [cell for cell in tokens if re.fullmatch(r"\[FRAME\d+\]", cell.get("text", ""))]
    if tokens[max_i + 1]["type"] != 0 or len(frames) != tokens[max_i + 1]["value"] or len(refs) != len(frames):
        raise ValueError("incomplete 612 ANI frame table")
    return refs


def audit(xui, ani, npk):
    views = export_entries(xui, ".xui")
    clips = export_entries(ani, ".ani")
    required = {virtual(value) for _, raw in views.values() for node in native_xml(raw.read_bytes())[1].iter()
                for value in node.attrib.values() if virtual(value).endswith(".ani")}
    if len(views) != 5 or len(required) != 37 or set(clips) != required:
        raise ValueError("incorrect 612 direct XUI/ANI roster")
    clips_report, refs = {}, defaultdict(set)
    for name, (raw_sha, raw) in sorted(clips.items()):
        frames = extract_frames(read_json(raw.with_suffix(".tokens.json")))
        for path, frame in frames:
            refs[path].add(frame)
        clips_report[name] = {"sha256": raw_sha, "frame_bindings": len(frames)}
    images, missing, bad, unreadable = check_frames(refs, npk)
    owners = sorted({o["pack"] for img in images.values() for o in img["owners"]})
    return {
        "scope": "612 direct XUI ANI references; no client launch or visual verification",
        "views": {p: digest for p, (digest, _) in views.items()}, "clips": clips_report,
        "frame_bindings": sum(d["frame_bindings"] for d in clips_report.values()),
        "unique_path_frames": sum(map(len, refs.values())), "images": images,
        "owner_sha256": {name: sha(npk / name) for name in owners},
        "missing": missing, "bad": bad, "unreadable": unreadable, "rendering_verified": False,
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("xui", "ani", "npk", "output"):
        parser.add_argument("--" + key, type=Path, required=True)
    args = parser.parse_args()
    report = audit(args.xui, args.ani, args.npk)
    with args.output.open("x", encoding="utf-8") as dest:
        json.dump(report, dest, ensure_ascii=False, indent=2)
        dest.write("\n")
    print(f"{len(report['clips'])} ANI / {len(report['images'])} IMG / {report['unique_path_frames']} path frames")
    raise SystemExit(1 if report["missing"] or report["bad"] or report["unreadable"] else 0)
