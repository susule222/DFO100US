"""Read-only check of the 4165 icons that live in EVT, not the XUI."""
import argparse
from collections import defaultdict
from pathlib import Path
import struct
import subprocess
import tempfile

from us100_legacy_activity_ui_audit import frame_summary, index, lr, sha, virtual
from us100_wisdom_quest_display import EVT, ITEMS, read, write


def parse(main, items):
    refs = defaultdict(set)

    def tag(cells, name):
        return [i for i, cell in enumerate(cells) if cell["type"] == 3 and cell.get("text") == name]

    def register(path, frame):
        if path["type"] != 6 or frame["type"] != 0 or frame["value"] < 0:
            raise ValueError("invalid Wisdom icon binding")
        name = virtual(path["text"])
        if not name.endswith(".img"):
            raise ValueError(f"not an IMG binding: {name}")
        refs[name].add(frame["value"])

    shop = tag(main, "[icon image]")
    start, = tag(main, "[item field img]")
    end, = tag(main, "[/item field img]")
    inventory = tag(items, "[icon image]")
    if len(shop) != 8 or end - start != 34 or len(inventory) != 170:
        raise ValueError("unexpected Wisdom shop / field / inventory binding roster")
    for i in shop:
        register(main[i + 1], main[i + 2])
    for i in range(start + 1, end, 3):
        register(main[i + 1], main[i + 2])
    for i in inventory:
        if items[i + 2].get("text") != "[icon image index]":
            raise ValueError("Wisdom item icon index tag moved")
        register(items[i + 1], items[i + 3])
    return refs, {"shop": len(shop), "field": 11, "inventory": len(inventory)}


def audit(receipt, inspect, out):
    rec = read(receipt)
    live, candidate = Path(rec["client_source"]), receipt.parent / "Script.pvf"
    if sha(live) != rec["source_sha256"] or sha(candidate) != rec["candidate_sha256"]:
        raise ValueError("unmatched Wisdom candidate")
    with tempfile.TemporaryDirectory(prefix=".wisdom-icons-", dir=out.parent) as work:
        p = Path(work)
        lr.PVF_CACHE = p / "cache"
        inner = lr.ensure_inner_pvf(candidate, lr.pvf_fingerprint(candidate))
        extract = p / "entries"
        subprocess.run([str(inspect), "-source", str(inner), "-output", str(extract),
                        "-files", f"{EVT},{ITEMS}", "-tokens"], timeout=180, check=True)
        refs, counts = parse(*(read(extract / f"{i:02d}-{Path(path).name}.tokens.json")
                               for i, path in enumerate((EVT, ITEMS))))
    images, missing, unresolved, unreadable = check_frames(refs, live.parent / "ImagePacks2")
    report = {
        "candidate_sha256": rec["candidate_sha256"], "scope": "4165 script-defined EVT icon references only",
        "bindings": counts, "unique_path_frames": sum(map(len, refs.values())), "images": images,
        "missing": missing, "unresolved_owners": unresolved, "unreadable_npks": unreadable,
        "native_visual_verified": False,
    }
    write(out, report)
    print(f"4165 icons: {sum(counts.values())} bindings / {len(images)} IMG / "
          f"{report['unique_path_frames']} unique frames; missing {len(missing)}, unresolved owners {len(unresolved)}")
    return not (unresolved or missing)


def check_frames(refs, root):
    names = {"sprite/" + p: p for p in refs}
    images = {p: {"frames": sorted(fs), "owners": []} for p, fs in sorted(refs.items())}
    unreadable = []
    for pack in sorted(root.glob("*.NPK")):
        try:
            entries = index(pack)
        except (ValueError, OSError, struct.error) as e:
            unreadable.append({"pack": pack.name, "reason": str(e)})
            continue
        for key in names.keys() & entries.keys():
            path = names[key]
            start, length = entries[key]
            try:
                if length > 64 * 1024 * 1024:
                    raise ValueError("IMG exceeds size limit")
                with pack.open("rb") as f:
                    f.seek(start)
                    blob = f.read(length)
                if len(blob) != length:
                    raise ValueError("truncated IMG")
                got = frame_summary(blob, refs[path])
                images[path]["owners"].append({"pack": pack.name, **got})
            except (ValueError, OSError, struct.error, IndexError) as e:
                images[path]["owners"].append({"pack": pack.name, "error": str(e)})
    missing, unresolved = [], []
    for path, meta in images.items():
        if not meta["owners"]:
            missing.append(path)
        for owner in meta["owners"]:
            if (not owner.get("pixel_decoder") or owner.get("out_of_range") or owner.get("invalid")
                    or owner.get("transparent") or owner.get("error")):
                unresolved.append({"path": path, **owner})
    return images, missing, unresolved, unreadable


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    for arg in ("receipt", "inspect", "out"):
        cli.add_argument("--" + arg, type=Path, required=True)
    a = cli.parse_args()
    raise SystemExit(0 if audit(a.receipt.resolve(), a.inspect.resolve(), a.out.resolve()) else 1)
