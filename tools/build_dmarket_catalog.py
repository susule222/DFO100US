# -*- coding: utf-8 -*-
"""Build embedded official US100 DMarket avatar set catalog.

Parses all 14 DMarket/DAvatar_*.etc text exports (produced by `pvfinspect -files`)
and emits server-us100/cmd/wireprobe/dmarket_sets.json.gz.

ID formulas verified against live events.jsonl and DMarket/ravatar_watch_list.etc:
  show_id  = prof*100000 + (group-1)*10000 + set_idx
  title_id = 10000000 + prof*100000 + (group-1)*10000 + set_idx*10 + type_idx

Slot mapping matching inventory/bag.go & DMarket:
  [hat]=0, [hair]=1, [face]=2, [coat]=3, [pants]=4, [shoes]=5, [neck]=6, [belt]=7, [skin]=8
"""
from __future__ import annotations

import argparse
import gzip
import json
from pathlib import Path
import re

ROOT = Path(__file__).resolve().parents[1]

PROF_FILES: list[tuple[int, str]] = [
    (0, "davatar_swordman.etc.txt"),
    (1, "davatar_fighter.etc.txt"),
    (2, "davatar_gunner.etc.txt"),
    (3, "davatar_mage.etc.txt"),
    (4, "davatar_priest.etc.txt"),
    (5, "davatar_atgunner.etc.txt"),
    (6, "davatar_thief.etc.txt"),
    (7, "davatar_atfighter.etc.txt"),
    (8, "davatar_atmage.etc.txt"),
    (11, "davatar_atswordman.etc.txt"),
    (12, "davatar_knight.etc.txt"),
    (13, "davatar_demonic_lancer.etc.txt"),
    (14, "davatar_atpriest.etc.txt"),
    (15, "davatar_gun_blader.etc.txt"),
]

SLOT_TAGS: dict[str, int] = {
    "[hat]": 0,
    "[cap]": 0,
    "[hair]": 1,
    "[face]": 2,
    "[coat]": 3,
    "[pants]": 4,
    "[shoes]": 5,
    "[neck]": 6,
    "[belt]": 7,
    "[skin]": 8,
}

TOKEN_RE = re.compile(r"\[[^\]]+\]|-?\d+")


def parse_davatar_file(prof: int, text: str) -> list[dict]:
    tokens = TOKEN_RE.findall(text)
    sets: list[dict] = []
    group = 0
    set_idx = -1
    type_idx = -1
    cur_set: dict | None = None
    cur_type: dict | None = None

    def flush_type() -> None:
        nonlocal cur_type
        if cur_type is not None and cur_type["items"] and cur_set is not None:
            cur_type["items"].sort(key=lambda kv: kv[0])
            cur_set["types"].append(cur_type)
        cur_type = None

    def flush_set() -> None:
        nonlocal cur_set
        flush_type()
        if cur_set is not None and cur_set["types"]:
            sets.append(cur_set)
        cur_set = None

    i = 0
    n = len(tokens)
    while i < n:
        tok = tokens[i]
        if tok == "[group index]" and i + 1 < n and not tokens[i + 1].startswith("["):
            flush_set()
            group = int(tokens[i + 1])
            i += 2
            continue
        if tok == "[set]":
            flush_set()
            set_idx = -1
            cur_set = {
                "prof": prof,
                "group": group,
                "set_idx": 0,
                "show_id": 0,
                "types": [],
            }
            i += 1
            continue
        if tok == "[set index]" and i + 1 < n and not tokens[i + 1].startswith("["):
            set_idx = int(tokens[i + 1])
            if cur_set is not None:
                cur_set["set_idx"] = set_idx
                g_off = max(0, group - 1)
                cur_set["show_id"] = prof * 100000 + g_off * 10000 + set_idx
            i += 2
            continue
        if tok == "[type]":
            flush_type()
            type_idx = -1
            cur_type = {"type_idx": 0, "title_id": 0, "items": []}
            i += 1
            continue
        if tok == "[type index]" and i + 1 < n and not tokens[i + 1].startswith("["):
            type_idx = int(tokens[i + 1])
            if cur_type is not None and cur_set is not None:
                g_off = max(0, group - 1)
                cur_type["type_idx"] = type_idx
                cur_type["title_id"] = (
                    10000000
                    + prof * 100000
                    + g_off * 10000
                    + cur_set["set_idx"] * 10
                    + type_idx
                )
            i += 2
            continue
        if tok == "[/type]":
            flush_type()
            i += 1
            continue
        if tok == "[/set]":
            flush_set()
            i += 1
            continue
        if tok in SLOT_TAGS and cur_type is not None:
            slot = SLOT_TAGS[tok]
            nums: list[int] = []
            j = i + 1
            while j < n and not tokens[j].startswith("["):
                try:
                    nums.append(int(tokens[j]))
                except ValueError:
                    break
                j += 1
            if nums:
                item_id = nums[-1]
                if item_id > 0:
                    # Deduplicate slot if repeated.
                    cur_type["items"] = [
                        kv for kv in cur_type["items"] if kv[0] != slot
                    ]
                    cur_type["items"].append([slot, item_id])
            i = j
            continue
        i += 1

    flush_set()
    return sets


def find_export(export_dir: Path, suffix: str) -> Path:
    for p in sorted(export_dir.glob("*.txt")):
        if p.name.lower().endswith(suffix.lower()):
            return p
    raise FileNotFoundError(f"missing export ending with {suffix} in {export_dir}")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--export-dir", required=True, type=Path)
    parser.add_argument(
        "--out",
        type=Path,
        default=ROOT / "server-us100" / "cmd" / "wireprobe" / "dmarket_sets.json.gz",
    )
    args = parser.parse_args()

    all_sets: list[dict] = []
    for prof, suffix in PROF_FILES:
        src = find_export(args.export_dir, suffix)
        text = src.read_text(encoding="utf-8", errors="replace")
        parsed = parse_davatar_file(prof, text)
        all_sets.extend(parsed)
        print(f"prof {prof:2d} ({suffix}): {len(parsed)} sets")

    payload = {
        "version": 1,
        "sets": all_sets,
    }
    raw = json.dumps(payload, separators=(",", ":")).encode("utf-8")
    args.out.parent.mkdir(parents=True, exist_ok=True)
    with gzip.GzipFile(filename="", mode="wb", fileobj=args.out.open("wb"), mtime=0) as gz:
        gz.write(raw)

    print(
        f"wrote {args.out}: sets={len(all_sets)} raw={len(raw)}B gz={args.out.stat().st_size}B"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
