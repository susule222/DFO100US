"""Read-only static audit of the original normal Guide of Wisdom pillar art."""
import argparse
from collections import defaultdict
import json
from pathlib import Path
import posixpath
import subprocess
import tempfile

from us100_legacy_activity_ui_audit import lr, sha, virtual
from us100_wisdom_icon_audit import check_frames

PILLAR = "passiveobject/kcontents3/hell/obj/hellpillar.obj"


def read(p):
    return json.loads(p.read_text(encoding="utf-8-sig"))


def refs(script, path, suffix):
    return {
        posixpath.normpath(posixpath.join(posixpath.dirname(path), c["text"].replace("\\", "/"))).casefold()
        for c in script if c["type"] == 6 and c.get("text", "").casefold().endswith(suffix)
    }


def audit(receipt, inspect, output):
    rec = read(receipt)
    live, candidate = Path(rec["client_source"]), receipt.parent / "Script.pvf"
    if rec["installed"] or sha(live) != rec["source_sha256"] or sha(candidate) != rec["candidate_sha256"]:
        raise ValueError("wrong baseline or candidate")
    with tempfile.TemporaryDirectory(prefix=".wisdom-pillar-", dir=output.parent) as tmp:
        tmp = Path(tmp)
        lr.PVF_CACHE = tmp / "cache"
        inner = lr.ensure_inner_pvf(candidate, lr.pvf_fingerprint(candidate))

        def extract(src, name, names):
            names = sorted(names)
            where = tmp / name
            subprocess.run([str(inspect), "-source", str(src), "-output", str(where),
                            "-files", ",".join(names), "-tokens"], check=True, timeout=180, capture_output=True)
            manifest = read(where / "exports.json")
            if {m.get("entry", {}).get("archive_path") for m in manifest} != set(names):
                raise ValueError(f"{name} contains a missing script")
            result = {}
            for m in manifest:
                raw = where / m["raw_file"]
                if sha(raw) != m["raw_sha256"]:
                    raise ValueError(f"{name} extracted a mismatched script")
                result[m["entry"]["archive_path"]] = (m["raw_sha256"], read(raw.with_suffix(".tokens.json")))
            return result

        obj = extract(inner, "pillar", [PILLAR])
        acts = extract(inner, "act", refs(obj[PILLAR][1], PILLAR, ".act"))
        anis = set()
        for path, (_, tokens) in acts.items():
            anis.update(refs(tokens, path, ".ani"))
        anim = extract(inner, "ani", anis)
        all_scripts = {**obj, **acts, **anim}
        # Same art scripts as the installed PVF; no edits are needed here.
        previous = extract(lr.ensure_inner_pvf(live, lr.pvf_fingerprint(live)), "baseline", all_scripts)
        if any(previous[p][0] != dig for p, (dig, _) in all_scripts.items()):
            raise ValueError("candidate changed pillar art scripts")

        frames = defaultdict(set)
        uses = 0
        empty = 0
        for p, (_, ani) in anim.items():
            paths = []
            for i, t in enumerate(ani):
                if t.get("text") != "[IMAGE PATH]" or t["type"] != 3:
                    continue
                j = i + 1
                while j < len(ani) and ani[j]["type"] == 6:
                    paths.append(virtual(ani[j]["text"]))
                    j += 1
            for i, t in enumerate(ani):
                if t.get("text") != "[IMAGE EX]" or t["type"] != 3:
                    continue
                a, b = ani[i+1:i+3]
                if a["type"] != 0 or b["type"] != 0:
                    raise ValueError(f"unparsed animation image binding: {p}")
                index, frame = a["value"], b["value"]
                if index == -1 and frame in (-1, 0):
                    empty += 1  # No image path is selected in this step.
                    continue
                if not 0 <= index < len(paths) or frame < 0 or not paths[index].endswith(".img"):
                    raise ValueError(f"invalid animation image binding: {p}")
                frames[paths[index]].add(frame)
                uses += 1

    images, missing, unresolved, unreadable = check_frames(frames, live.parent / "ImagePacks2")
    unresolved, blank = (
        [x for x in unresolved if not x.get("pixel_decoder") or x.get("out_of_range") or x.get("invalid") or x.get("error")],
        [{"path": x["path"], "pack": x["pack"], "frames": x["transparent"]}
         for x in unresolved if x.get("transparent")],
    )
    report = {
        "candidate_sha256": rec["candidate_sha256"], "live_sha256": rec["source_sha256"],
        "scope": "direct image references of normal original Wisdom pillar OBJ -> ACT -> ANI",
        "act_count": len(acts), "ani_count": len(anim), "scripts_equal": True,
        "binding_count": uses, "unique_path_frames": sum(map(len, frames.values())),
        "no_image_steps": empty,
        "images": images, "missing": missing, "unresolved_owners": unresolved,
        "transparent_source_frames": blank,
        "unreadable_npks": unreadable, "game_rendering_verified": False,
    }
    with output.open("x", encoding="utf-8") as handle:
        json.dump(report, handle, indent=2, ensure_ascii=False)
        handle.write("\n")
    print(f"Pillar: {len(acts)} ACTs, {len(anim)} ANIs, {len(images)} IMG, {report['unique_path_frames']} unique frames; "
          f"missing {len(missing)}, unresolved owners {len(unresolved)}, transparent source frames {sum(len(x['frames']) for x in blank)}")


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    for key in ("receipt", "inspect", "out"):
        cli.add_argument("--" + key, required=True, type=Path)
    args = cli.parse_args()
    audit(args.receipt.resolve(strict=True), args.inspect.resolve(strict=True), args.out.resolve())
