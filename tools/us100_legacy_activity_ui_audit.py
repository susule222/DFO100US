"""Read-only audit of the eight US100 legacy events' native XUI dependencies."""
from __future__ import annotations

import argparse
from collections import Counter, defaultdict
import hashlib
import json
from pathlib import Path
import re
import struct
import subprocess
import tempfile

from us100_halloween_assets import lr
from us100_halloween_ui_cn import native_xml, palette4_frames
from us100_img5 import views
from us100_ui_atlas import index, split_img
from us100_arad_pass_mission_frames import NEW_IMG as PASS_IMG, NEW_PACK as PASS_PACK


PRIMARY = {
    "imageIndex", "UpImg", "DownImg", "OverImg", "DisableImg", "highlightImg",
    "OverImgIndex", "DisableImgIndex", "BaseImgIndex", "MaxImgIndex",
    "CheckImgIndex", "DisCheckImgIndex", "UncheckImgIndex",
    "normal_img_index", "press_img_index",
}
BOARD = {
    "LeftImgIndex", "RightImgIndex", "CenterImgIndex", "TopImgIndex", "BottomImgIndex",
    "LeftBottomImgIndex", "LeftTopImgIndex", "RightBottomIndex", "RightTopImgIndex", "MiddleImgIndex",
}
SECONDARY = {
    "addImagePath": {"addImageIndex", "addImageDownIndex", "addImageOverIndex", "disableAddImageIndex"},
    "patternImgPack": None,
    "PatternImagePack": BOARD,
    "UserImagePackName": {"TileStartingFrame"},
    "thumbImagePath": set(),
    "buttonImagePath": set(),
    "TooltipImagePackStr": set(),
    "ImagePack": PRIMARY,
}


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def virtual(v):
    return v.removeprefix("STR:").strip().replace("\\", "/").casefold().removeprefix("sprite/")


def xui_deps(path, raw):
    _, root = native_xml(raw)
    imgs, children, unusual = defaultdict(set), set(), set()
    for e in root.iter():
        for name, v in e.attrib.items():
            rel = virtual(v)
            if rel.endswith(".xui") and name == "UIPath":
                children.add(rel)
            if not rel.endswith(".img"):
                continue
            frames = imgs[rel]
            if name not in SECONDARY:
                unusual.add(f"{path}:{name}")
                continue
            attrs = BOARD if name == "ImagePack" and e.tag == "CNBoardImage" else SECONDARY[name]
            for a, value in e.attrib.items():
                if not (a in attrs if attrs is not None else re.fullmatch(r"Pattern(Left|Middle|Right)ImgIndex_\w+", a)):
                    continue
                if not re.fullmatch(r"NUM:[0-9]+", value):
                    # Negative values are used as absent-button sentinels.
                    continue
                n = int(value[4:])
                if a == "TileStartingFrame":
                    if e.get("TileType") not in ("NUM:0", "NUM:1", None):
                        frames.update(range(n, n+9))  # include the nine-slice border
                elif a in ("BaseImgIndex", "MaxImgIndex"):
                    frames.add(n)  # endpoints only; animation internals aren't inferred
                else:
                    frames.add(n)
    return imgs, children, unusual


def frame_summary(blob, refs):
    if blob[:16] != b"Neople Img File\0" or len(blob) < 32:
        raise ValueError("not an IMG member")
    ver, count = struct.unpack_from("<2I", blob, 24)
    if not 0 < count <= 4096:
        raise ValueError("invalid frame count")
    out_of_range = sorted(n for n in refs if n >= count)
    if ver not in (2, 4, 5):
        return {"version": ver, "count": count, "out_of_range": out_of_range, "pixel_decoder": False}
    frames = {2: split_img, 4: lambda raw: palette4_frames(raw, count), 5: views}[ver](blob)
    transparent, invalid = [], []
    for n in sorted(refs.difference(out_of_range)):
        try:
            at, seen = n, set()
            while isinstance(frames[at], int):
                if at in seen:
                    raise ValueError("cyclic frame alias")
                seen.add(at)
                at = frames[at]
                if not 0 <= at < count:
                    raise ValueError("alias outside image")
            pixel = frames[at] if ver == 4 else frames[at].image()
            if pixel.getchannel("A").getbbox() is None:
                transparent.append(n)
        except (ValueError, IndexError, OSError) as exc:
            invalid.append({"frame": n, "reason": str(exc)})
    return {"version": ver, "count": count, "out_of_range": out_of_range, "pixel_decoder": True,
            "transparent": transparent, "invalid": invalid}


def audit(receipt: Path, evidence: Path, out: Path, *, installed_pair: bool = False,
          installed_reference_sha256: str | None = None, candidate_dir: Path | None = None,
          installed_atlas_baseline: Path | None = None):
    cfg = json.loads(receipt.read_text(encoding="utf-8-sig"))
    candidate_dir = candidate_dir or receipt.parent
    candidate = (candidate_dir / "Script.pvf").resolve(strict=True)
    live = Path(cfg["client_source"]).resolve(strict=True)
    if installed_reference_sha256 is not None and (
        not installed_pair or not re.fullmatch(r"[0-9a-f]{64}", installed_reference_sha256)
    ):
        raise ValueError("an installed reference requires --installed-pair and a lowercase SHA-256")
    if installed_atlas_baseline is not None and not installed_pair:
        raise ValueError("an atlas baseline backup requires --installed-pair")
    expected_on_disk = (installed_reference_sha256 or cfg["candidate_sha256"]) if installed_pair else cfg["source_sha256"]
    if sha(candidate) != cfg["candidate_sha256"] or sha(live) != expected_on_disk:
        raise ValueError("the current live source or the candidate has changed")
    old_dir = evidence / "raw"
    old_index = json.loads((old_dir / "exports.json").read_text(encoding="utf-8-sig"))
    activities = json.loads((evidence / "text-candidates.json").read_text(encoding="utf-8-sig"))
    paths = {p.casefold(): k for k, v in activities.items() for p in v["files"]}
    originals = {x["entry"]["archive_path"].casefold(): x for x in old_index}
    if len(paths) != 115 or set(paths) != set(originals):
        raise ValueError("activity XUI inventory is incomplete")
    with tempfile.TemporaryDirectory(prefix=".legacy-xui-", dir=out.parent) as tmp:
        t = Path(tmp)
        lr.PVF_CACHE = t / "pvf-cache"  # do not prune or write the workspace's regular cache
        inner = lr.ensure_inner_pvf(candidate, lr.pvf_fingerprint(candidate))
        export = t / "xui-export"
        subprocess.run([str(evidence / "pvfinspect.exe"), "-source", str(inner), "-output", str(export),
                        "-files", ",".join(paths)], check=True, timeout=180, capture_output=True)
        rows = json.loads((export / "exports.json").read_text(encoding="utf-8-sig"))
        deps = {phase: defaultdict(set) for phase in ("before", "candidate")}
        children = defaultdict(set)
        unusual, changed = set(), []
        for row in rows:
            xui = row["entry"]["archive_path"].casefold()
            for phase, base, meta in (("before", old_dir, originals[xui]), ("candidate", export, row)):
                raw = base / meta["raw_file"]
                if sha(raw) != meta["raw_sha256"]:
                    raise ValueError(f"incorrect XUI export: {xui}")
                images, child, other = xui_deps(xui, raw.read_bytes())
                children[phase].update(child)
                unusual.update(other)
                for rel, frames in images.items():
                    deps[phase][rel].update(frames)
            if row["raw_sha256"] != originals[xui]["raw_sha256"]:
                if xui not in cfg["paths_changed"]:
                    raise ValueError(f"unrecorded XUI modification: {xui}")
                changed.append(xui)
        if len(rows) != len(paths):
            raise ValueError("candidate XUI export incomplete")
    owners, unreadable = defaultdict(list), []
    wanted = {"sprite/" + p: p for p in deps["candidate"]}
    for pack in sorted((live.parent / "ImagePacks2").glob("*.NPK")):
        try:
            for key, (offset, size) in index(pack).items():
                if key in wanted:
                    owners[wanted[key]].append((pack, offset, size))
        except (ValueError, OSError, struct.error) as exc:
            unreadable.append({"pack": pack.name, "reason": str(exc)})
    paired = {}
    proof = cfg.get("pass_mission_repairs")
    if installed_pair and not proof:
        raise ValueError("matching installed audit requires the pinned Arad Pass repair pack")
    if proof:
        extra = candidate_dir / "ImagePacks2" / PASS_PACK
        if (proof["pack"] != f"ImagePacks2/{PASS_PACK}" or proof["img"] != PASS_IMG or
                sha(extra) != proof["pack_sha256"] or
                PASS_IMG not in deps["candidate"] or deps["candidate"][PASS_IMG] != {0,1}):
            raise ValueError("Arad Pass paired asset missing, conflicting, changed or unused")
        key = "sprite/" + PASS_IMG
        assets = index(extra)
        if set(assets) != {key}:
            raise ValueError("unexpected entries in Arad Pass paired asset")
        installed_pack = live.parent / "ImagePacks2" / PASS_PACK
        if installed_pair:
            if owners.get(PASS_IMG) != [(installed_pack, *assets[key])] or sha(installed_pack) != proof["pack_sha256"]:
                raise ValueError("installed Arad Pass asset missing or not the unique pinned owner")
        else:
            if owners.get(PASS_IMG):
                raise ValueError("Arad Pass paired asset conflicts with installed resources")
            owners[PASS_IMG].append((extra, *assets[key]))
        paired[PASS_PACK] = proof["pack_sha256"]
    # The 612 text is baked into a stock atlas used by the native image code.
    # When auditing a combined candidate, simulate replacement of that exact
    # pack, never a second owner of the same virtual IMG paths.
    replacements = cfg.get("stock_npk_replacements", {})
    replacement_inputs = []
    installed_replacements = {}
    if replacements:
        from us100_summer_atlas_cn import EXPECTED as SUMMER_STOCK, PACK as SUMMER_PACK

        if set(replacements) != {SUMMER_PACK}:
            raise ValueError("unexpected candidate stock NPK replacement")
        spec = replacements[SUMMER_PACK]
        on_disk_pack, after_pack = live.parent / "ImagePacks2" / SUMMER_PACK, candidate_dir / "ImagePacks2" / SUMMER_PACK
        on_disk_sha = sha(on_disk_pack)
        replaced = installed_pair and on_disk_sha == spec["candidate_sha256"]
        if replaced and installed_atlas_baseline is None:
            raise ValueError("the installed replacement requires the pinned original atlas backup for comparison")
        if installed_atlas_baseline is not None and not replaced:
            raise ValueError("an atlas backup is only used to compare an already installed paired replacement")
        before_pack = installed_atlas_baseline if replaced else on_disk_pack
        if spec["source_sha256"] != SUMMER_STOCK or sha(before_pack) != SUMMER_STOCK or sha(after_pack) != spec["candidate_sha256"]:
            raise ValueError("summer atlas replacement hash mismatch")
        before_index, after_index = index(before_pack), index(after_pack)
        if len(before_index) != 4 or set(before_index) != set(after_index):
            raise ValueError("summer atlas replacement changed virtual paths")
        hits = set(before_index) & wanted.keys()
        if len(hits) != 2:
            raise ValueError("summer xui atlas bindings differ")
        for key in hits:
            rel = wanted[key]
            installed_index = after_index if replaced else before_index
            if owners.get(rel) != [(on_disk_pack, *installed_index[key])]:
                raise ValueError(f"ambiguous installed summer owner: {rel}")
            if not replaced:
                owners[rel] = [(after_pack, *after_index[key])]
        replacement_inputs = [(before_pack, SUMMER_STOCK), (after_pack, spec["candidate_sha256"])]
        if replaced:
            replacement_inputs.append((on_disk_pack, on_disk_sha))
            installed_replacements[SUMMER_PACK] = on_disk_sha
    elif installed_atlas_baseline is not None:
        raise ValueError("receipt has no authored stock atlas replacement")
    image_results = {}
    for rel, refs in sorted(deps["candidate"].items()):
        bases = deps["before"].get(rel, set())
        result = {"frames": sorted(refs), "new_frames": sorted(refs-bases), "owners": []}
        for pack, off, size in owners[rel]:
            try:
                if size > 64*1024*1024:
                    raise ValueError("IMG exceeds audit size limit")
                with pack.open("rb") as f:
                    f.seek(off)
                    blob = f.read(size)
                if len(blob) != size:
                    raise ValueError("truncated IMG")
                meta = frame_summary(blob, refs)
            except (ValueError, OSError, struct.error, IndexError) as exc:
                meta = {"error": str(exc)}
            result["owners"].append({"pack": pack.name, **meta})
        image_results[rel] = result
    if sha(live) != expected_on_disk or sha(candidate) != cfg["candidate_sha256"] or (
        installed_pair and sha(installed_pack) != proof["pack_sha256"]
    ) or any(sha(p) != expected for p, expected in replacement_inputs):
        raise ValueError("PVF or installed paired NPK changed during static readback")
    result = {
        "status": "static_only", "client_sha256": cfg["candidate_sha256"],
        "xuis": dict(sorted(Counter(paths.values()).items())), "changed_xuis": sorted(changed),
        "unrecognized_img_attributes": sorted(unusual), "unreadable_npks": unreadable,
        "child_xui_paths": sorted(children["candidate"]),
        "child_xui_outside_inventory": sorted(children["candidate"] - paths.keys()),
        "added_child_xui_paths": sorted(children["candidate"]-children["before"]),
        "images": image_results,
        "paired_candidate_npks": paired,
        "simulated_stock_npk_replacements": {name: spec for name, spec in replacements.items()
                                              if name not in installed_replacements},
        "verified_installed_npk_replacements": installed_replacements,
        "missing_in_readable_packs": [p for p, v in image_results.items() if not v["owners"]],
        "rendering_verified": False,
        **({"readback": "matching_installed_pvf_and_pass_npk"} if installed_pair else {}),
    }
    if installed_reference_sha256 is not None:
        result["installed_reference_sha256"] = installed_reference_sha256
        result["readback"] = "separate_candidate_pvf_using_pinned_installed_atlas"
    elif installed_replacements:
        result["readback"] = "matching_installed_pvf_pass_and_replacement_atlas"
    return result


if __name__ == "__main__":
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("--receipt", type=Path, required=True)
    cli.add_argument("--baseline-evidence", type=Path, required=True)
    cli.add_argument("--out", type=Path, required=True)
    cli.add_argument("--installed-pair", action="store_true",
                     help="audit the on-disk candidate PVF and exactly matching unique pass NPK; does not modify either")
    cli.add_argument("--installed-reference-sha256",
                     help="with --installed-pair, audit a separate candidate against this pinned on-disk client PVF and its unique NPK")
    cli.add_argument("--candidate-dir", type=Path, help="candidate resource directory; defaults to the receipt directory")
    cli.add_argument("--installed-atlas-baseline", type=Path,
                     help="verified stock atlas backup for an already installed candidate atlas")
    args = cli.parse_args()
    if args.out.exists():
        raise SystemExit("refusing to replace prior audit")
    r = audit(args.receipt.resolve(), args.baseline_evidence.resolve(), args.out.resolve(),
              installed_pair=args.installed_pair, installed_reference_sha256=args.installed_reference_sha256,
              candidate_dir=args.candidate_dir.resolve(strict=True) if args.candidate_dir else None,
              installed_atlas_baseline=args.installed_atlas_baseline.resolve(strict=True) if args.installed_atlas_baseline else None)
    with args.out.open("x", encoding="utf-8") as f:
        json.dump(r, f, ensure_ascii=False, indent=2)
        f.write("\n")
    print(f"XUI={sum(r['xuis'].values())} IMG={len(r['images'])} unresolved={len(r['missing_in_readable_packs'])} -> {args.out}")
