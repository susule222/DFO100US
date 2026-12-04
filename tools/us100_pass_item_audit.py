"""Inspect pass reward/permit icons and historical expiration in a candidate PVF."""
import argparse
from collections import Counter, defaultdict
from pathlib import Path
import subprocess
import tempfile

from us100_legacy_activity_ui_audit import lr, sha, virtual
from us100_wisdom_icon_audit import check_frames
from us100_wisdom_quest_display import read, write


def non_expiry_cells(tokens):
    result = []
    i = 0
    while i < len(tokens):
        cell = tokens[i]
        if cell["type"] == 3 and cell.get("text") == "[expiration date]":
            if i + 1 >= len(tokens) or tokens[i + 1]["type"] != 6:
                raise ValueError("malformed expiration cell")
            i += 2
            continue
        result.append((cell["type"], cell.get("text", cell["value"])))
        i += 1
    return result


def audit(receipt, rules, inspect, out):
    rec, src = read(receipt), read(rules)
    live, candidate = Path(rec["client_source"]), receipt.parent / "Script.pvf"
    if sha(live) != rec["source_sha256"] or sha(candidate) != rec["candidate_sha256"]:
        raise ValueError("unmatched pass candidate")
    roster = src["pass_items"]
    if set(roster) != {"516", "802"} or (len(roster["516"]), len(roster["802"])) != (39, 19):
        raise ValueError("unexpected pass item roster")
    entries = {}
    for pass_id, items in roster.items():
        for key, record in items.items():
            item = record["item"]
            path = item["Script"]["path"]
            if path in entries or item["id"] != int(key):
                raise ValueError("duplicate path or wrong pass item ID")
            entries[path] = (pass_id, record)
    bindings, counts, expiry = defaultdict(set), Counter(), defaultdict(Counter)
    differences, non_expiry = [], []
    with tempfile.TemporaryDirectory(prefix=".pass-icons-", dir=out.parent) as work:
        p = Path(work)
        lr.PVF_CACHE = p / "cache"
        inner = lr.ensure_inner_pvf(candidate, lr.pvf_fingerprint(candidate))
        export = p / "entries"
        subprocess.run([str(inspect), "-source", str(inner), "-output", str(export), "-tokens",
                        "-files", ",".join(entries)], timeout=180, check=True)
        result = {row["entry"]["archive_path"]: row for row in read(export / "exports.json")}
        if set(result) != set(entries):
            raise ValueError("pass source and client item identities differ")
        for path, (pass_id, record) in entries.items():
            row = result[path]
            if row["raw_sha256"] != record["item"]["Script"]["sha256"]:
                differences.append(path)
            tokens = read(export / Path(row["raw_file"]).with_suffix(".tokens.json"))
            if non_expiry_cells(tokens) != non_expiry_cells(record["item"]["Script"]["cells"]):
                non_expiry.append(path)
            ex = []
            seen = Counter()
            for i, tok in enumerate(tokens):
                label = tok.get("text")
                if tok["type"] != 3:
                    continue
                if label == "[expiration date]":
                    ex.append(tokens[i + 1].get("text"))
                if label in ("[icon]", "[icon mark]"):
                    asset, frame = tokens[i + 1:i + 3]
                    if asset["type"] != 6 or frame["type"] != 0 or frame["value"] < 0:
                        raise ValueError(f"invalid icon binding: {path}")
                    img = virtual(asset["text"])
                    if not img.endswith(".img"):
                        raise ValueError(f"invalid icon IMG path: {path}")
                    bindings[img].add(frame["value"])
                    counts[pass_id] += 1
                    seen[label] += 1
            if len(ex) > 1 or seen["[icon]"] != 1 or seen["[icon mark]"] > 1 or any(not x for x in ex):
                raise ValueError(f"ambiguous expiry or icon schema: {path}, expiry={ex!r}, icons={seen!r}")
            expiry[pass_id][ex[0] if ex else "<not present>"] += 1
    images, missing, unresolved, unreadable = check_frames(bindings, live.parent / "ImagePacks2")
    report = {
        "candidate_sha256": rec["candidate_sha256"], "raw_base_differences": differences,
        "semantic_delta_excluding_expiry": non_expiry,
        "item_counts": {k: len(v) for k, v in roster.items()},
        "bindings": counts, "distinct_frames": sum(map(len, bindings.values())),
        "client_expirations": expiry,
        "source_expirations": {k: Counter(r["original_expiry"] for r in v.values()) for k, v in roster.items()},
        "images": images, "missing": missing,
        "unresolved_owners": unresolved, "unreadable_npks": unreadable, "native_visual_verified": False,
    }
    write(out, report)
    print(f"pass item icons: {sum(counts.values())} bindings, {report['distinct_frames']} distinct frames; "
          f"client expirations: {dict(expiry)}; non-expiry diffs {len(non_expiry)}; "
          f"missing {len(missing)}, unresolved owners {len(unresolved)}")
    return not (unresolved or missing)


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    for arg in ("receipt", "rules", "inspect", "out"):
        cli.add_argument("--" + arg, type=Path, required=True)
    args = cli.parse_args()
    raise SystemExit(0 if audit(*(getattr(args, k).resolve() for k in ("receipt", "rules", "inspect", "out"))) else 1)
