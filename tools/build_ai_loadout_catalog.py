# -*- coding: utf-8 -*-
"""Build embedded AI loadout catalog (server-us100/cmd/wireprobe/ai_loadout_catalog.json.gz).

Inputs:
  - runtime/atelier-data/<gen>/items.sqlite (indexed US100 items & wardrobe)
  - server-us100/configs/us100/boosters.generated.json.gz (rune_system pools)
  - server-us100/configs/us100/titlebook.generated.json (classic titles)
  - equip_meta.json (from `pvfinspect -equip-meta`: exact [part set index], [minimum level],
    [rarity], [durability], [equipment type], [custom animation])
"""
from __future__ import annotations

import argparse
import collections
import gzip
import json
import os
from pathlib import Path
import re
import sqlite3
import struct
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "tools"))
import atelier_runtime  # noqa: E402
import us100_preflight  # noqa: E402

NPK_KEY = (b"puchikon@neople dungeon and fighter " + b"DNF" * 74)[:255] + b"\0"

JOB_ALIASES: dict[str, str] = {
    "[creator mage]": "[mage]",
    "[demonic swordman]": "[swordman]",
}

AVATAR_SLOTS: set[str] = {"cap", "coat", "pants", "shoes", "hair", "neck", "face", "belt", "skin"}

WEAPON_FOLDER_ALIASES: dict[str, tuple[str, ...]] = {
    "twinsword": ("twinswd",),
    "beamsword": ("beamswd",),
    "hsword": ("lswd", "hsword"),
    "lsword": ("lswd",),
    "ssword": ("sswd",),
    "msword": ("mswd",),
    "katana": ("katana", "ktn"),
    "blunt": ("club", "blunt"),
    "boxglove": ("bglove",),
    "automatic": ("auto",),
    "revolver": ("rev",),
    "hcannon": ("hcannon", "cannon"),
    "chakraweapon": ("chakra", "chakraweapon"),
    "longlance": ("longlance", "lance"),
}

PROFS: list[tuple[int, str]] = [
    (0, "[swordman]"),
    (1, "[fighter]"),
    (2, "[gunner]"),
    (3, "[mage]"),
    (4, "[priest]"),
    (5, "[at gunner]"),
    (6, "[thief]"),
    (7, "[at fighter]"),
    (8, "[at mage]"),
    (9, "[demonic swordman]"),
    (10, "[creator mage]"),
    (11, "[at swordman]"),
    (12, "[knight]"),
    (13, "[demonic lancer]"),
    (14, "[at priest]"),
    (15, "[gun blader]"),
]

AVATAR_CAT_TO_SLOT: dict[str, int] = {
    "时装-帽子": 0,
    "时装-头发": 1,
    "时装-脸部": 2,
    "时装-上衣": 3,
    "时装-下装": 4,
    "时装-鞋子": 5,
    "时装-胸部": 6,
    "时装-腰部": 7,
    "时装-肤色": 8,
    "时装-光环": 9,
    "时装-武器装扮": 10,
}

WARDROBE_SLOT_TO_ID: dict[str, int] = {
    "cap": 0,
    "hair": 1,
    "face": 2,
    "coat": 3,
    "pants": 4,
    "shoes": 5,
    "neck": 6,
    "belt": 7,
    "skin": 8,
    "aura": 9,
    "weapon": 10,
}

ARMOR_ET_TO_SLOT: dict[str, int] = {
    "[coat]": 14,
    "[shoulder]": 15,
    "[pants]": 16,
    "[shoes]": 17,
    "[waist]": 18,
}

ACC_ET_TO_SLOT: dict[str, int] = {
    "[amulet]": 19,
    "[wrist]": 20,
    "[ring]": 21,
}

SPEC_ET_TO_SLOT: dict[str, int] = {
    "[support]": 22,
    "[magic stone]": 23,
    "[earring]": 25,
}

RUNE_IMG_TO_COLOR: dict[str, int] = {
    "terracotta.img": 1,
    "circlemage.img": 2,
    "guardians.img": 3,
    "antiquitylibrary.img": 4,
    "secondpact.img": 5,
}

BAD_KEYWORDS = (
    "clone", "克隆", "透明", "测试", "dummy", "temp", "pvp", "期限",
    "trial", "jumping", "租赁", "qa测试", "dpl", "rental", "test", "体验",
)

BAD_GEAR_KEYWORDS = BAD_KEYWORDS + (
    "深渊之鳞", "abyss", "(旧)", "(old)", "任务用", "活动", "纪念", "网吧", "pc",
)


def is_clean_text(name: str, path: str, extra: tuple[str, ...] = BAD_KEYWORDS) -> bool:
    low = f"{name} {path}".lower()
    return not any(k in low for k in extra)


def jobs_allow(jobs_str: str, prof_tag: str) -> bool:
    if not jobs_str:
        return False
    if jobs_str == "[all]":
        return True
    return prof_tag in jobs_str.split("|")


def load_equip_meta(equip_meta_path: Path | None) -> tuple[dict[int, dict], set[int], set[int]]:
    if equip_meta_path and equip_meta_path.is_file():
        with equip_meta_path.open("r", encoding="utf-8") as f:
            rows = json.load(f)
        valid_psi: set[int] = set()
        vp_path = equip_meta_path.with_name("valid_partsets.json")
        if vp_path.is_file():
            with vp_path.open("r", encoding="utf-8") as f:
                valid_psi = {int(x) for x in json.load(f)}
        valid_epsi: set[int] = set()
        vep_path = equip_meta_path.with_name("valid_effect_partsets.json")
        if vep_path.is_file():
            with vep_path.open("r", encoding="utf-8") as f:
                valid_epsi = {int(x) for x in json.load(f)}
        return {int(r["id"]): r for r in rows}, valid_psi, valid_epsi

    # Generate on the fly from inner PVF using pvfinspect -equip-meta
    pvf_cache_dir = ROOT / "runtime" / "atelier-data" / "pvf-cache"
    inners = sorted(pvf_cache_dir.glob("*.inner.pvf"))
    if not inners:
        raise FileNotFoundError(f"no *.inner.pvf found in {pvf_cache_dir}")
    inner_pvf = inners[0]
    go_exe = ROOT / "tools" / "go" / "bin" / "go.exe"
    env = os.environ.copy()
    env["GOPATH"] = str(ROOT / "tools" / "gopath")
    env["GOCACHE"] = str(ROOT / "tools" / "gocache")
    with tempfile.TemporaryDirectory() as tmpdir:
        subprocess.run(
            [
                str(go_exe), "run", "./cmd/pvfinspect",
                "-source", str(inner_pvf),
                "-equip-meta",
                "-output", tmpdir,
            ],
            cwd=str(ROOT / "server-us100"),
            env=env,
            check=True,
        )
        with (Path(tmpdir) / "equip_meta.json").open("r", encoding="utf-8") as f:
            rows = json.load(f)
        with (Path(tmpdir) / "valid_partsets.json").open("r", encoding="utf-8") as f:
            valid_psi = {int(x) for x in json.load(f)}
        with (Path(tmpdir) / "valid_effect_partsets.json").open("r", encoding="utf-8") as f:
            valid_epsi = {int(x) for x in json.load(f)}
        return {int(r["id"]): r for r in rows}, valid_psi, valid_epsi


def has_valid_partset(
    iid: int,
    meta_by_id: dict[int, dict],
    valid_psi: set[int],
    valid_epsi: set[int] | None = None,
) -> bool:
    m = meta_by_id.get(int(iid))
    if not m:
        return False
    psi = int(m.get("psi", 0) or 0)
    if psi > 0 and valid_psi and psi not in valid_psi:
        return False
    epsi = int(m.get("epsi", 0) or 0)
    if epsi > 0 and valid_epsi and epsi not in valid_epsi:
        return False
    return True


def _default_npk_dir() -> Path:
    cdir = us100_preflight.client_dir()
    if cdir is not None:
        return Path(cdir) / "ImagePacks2"
    return Path(r"D:\DNF\client\100US\DFO\ImagePacks2")


def load_npk_index(npk_dir: Path) -> dict[str, tuple[Path, int, int]]:
    if not npk_dir.is_dir():
        raise FileNotFoundError(f"NPK directory not found: {npk_dir}")
    img_loc: dict[str, tuple[Path, int, int]] = {}
    key = NPK_KEY
    key_len = len(key)
    npk_files = sorted(
        (p for p in npk_dir.iterdir() if p.is_file() and p.suffix.lower() == ".npk"),
        key=lambda p: p.name.lower(),
    )
    for npk_path in npk_files:
        try:
            with npk_path.open("rb") as f:
                hdr = f.read(20)
                if len(hdr) < 20 or hdr[:16] != b"NeoplePack_Bill\0":
                    continue
                (count,) = struct.unpack_from("<I", hdr, 16)
                if count <= 0 or count > 70000:
                    continue
                idx_bytes = f.read(count * 264)
                if len(idx_bytes) < count * 264:
                    continue
        except OSError:
            continue
        for i in range(count):
            base = i * 264
            offset, size = struct.unpack_from("<II", idx_bytes, base)
            raw_name = idx_bytes[base + 8 : base + 264]
            chars = bytearray()
            for j in range(min(256, key_len)):
                b = raw_name[j] ^ key[j]
                if b == 0:
                    break
                chars.append(b)
            name = chars.decode("cp949", "replace").replace("\\", "/").lstrip("/").lower()
            if name:
                img_loc[name] = (npk_path, offset, size)
    return img_loc


def _resolve_img_key(path: str, img_loc: dict[str, tuple[Path, int, int]]) -> str | None:
    norm = (path or "").replace("\\", "/").lstrip("/").lower()
    if not norm:
        return None
    if norm in img_loc:
        return norm
    if not norm.startswith("sprite/"):
        pref = "sprite/" + norm
        if pref in img_loc:
            return pref
    return None


def img_frame_count(
    img_path: str,
    img_loc: dict[str, tuple[Path, int, int]],
    frame_cache: dict[str, int],
) -> int:
    key = _resolve_img_key(img_path, img_loc)
    if key is None:
        return -1
    cached = frame_cache.get(key)
    if cached is not None:
        return cached
    npk_path, offset, size = img_loc[key]
    count = -1
    if size >= 32:
        try:
            with npk_path.open("rb") as f:
                f.seek(offset)
                hdr = f.read(32)
            if len(hdr) >= 32 and hdr[:16] == b"Neople Img File\0":
                (count,) = struct.unpack_from("<I", hdr, 28)
            elif len(hdr) >= 28 and hdr[:18] == b"Neople Image File\0":
                (count,) = struct.unpack_from("<I", hdr, 24)
        except OSError:
            count = -1
    frame_cache[key] = count
    return count


def has_valid_npk_visual(
    job_tag: str,
    slot_num: int,
    item_tuple: tuple,
    poses: dict[str, dict],
    img_loc: dict[str, tuple[Path, int, int]],
    frame_cache: dict[str, int],
) -> bool:
    name, path, cat, rar, jobs, img, visual = item_tuple
    try:
        data = json.loads(visual or "[[],[]]")
    except Exception:
        return False
    spec = data[0] if len(data) > 0 and isinstance(data[0], list) else []
    aura_still = data[1] if len(data) > 1 and isinstance(data[1], list) else []
    aura_anim = data[2] if len(data) > 2 and isinstance(data[2], list) else []

    if slot_num == 9:
        refs: list[dict] = []
        for entry in aura_still:
            if isinstance(entry, dict):
                refs.append(entry)
        for track in aura_anim:
            if isinstance(track, dict):
                for fr in track.get("Frames") or []:
                    if isinstance(fr, dict):
                        refs.append(fr)
        if not refs:
            return False
        for ref in refs:
            img_p = ref.get("Image")
            if not img_p or not isinstance(img_p, str):
                return False
            try:
                frame_idx = int(ref.get("Frame", 0))
            except (TypeError, ValueError):
                return False
            cnt = img_frame_count(img_p, img_loc, frame_cache)
            if cnt <= 0 or not (0 <= frame_idx < cnt):
                return False
        return True

    pose = poses.get(job_tag)
    if not pose:
        return False
    template = (pose.get("Image") or "").replace("\\", "/").lstrip("/").lower()
    if not template:
        return False
    template_name = template.rsplit("/", 1)[-1]
    prefix = template_name.split("_body")[0]
    root = template.rsplit("/", 2)[0]
    alias_job = JOB_ALIASES.get(job_tag, "")
    parts = [s for s in spec if isinstance(s, dict) and s.get("Job", "") in ("", job_tag, alias_job, "[all]")]
    if not parts:
        return "bald" in (path or "").lower()

    slot_name = next((k for k, v in WARDROBE_SLOT_TO_ID.items() if v == slot_num), "")
    for s in parts:
        try:
            v_num = int(s["V"])
            c_num = int(s["C"])
        except (KeyError, TypeError, ValueError):
            return False
        var = f"{v_num:02}{c_num:02}"
        base_var = f"{v_num:02}00"
        tag = str(s.get("Layer") or "").lower()

        candidates: list[str] = []
        if slot_num == 10:
            m = re.fullmatch(r"([a-z0-9]+)([a-z][0-9]*)", tag.split("_")[-1])
            if not m:
                return False
            stem, suffix = m.groups()
            weapon_root = f"{root.rsplit('/avatar', 1)[0]}/weapon"
            folder_names: list[str] = [stem]
            stem_names: list[str] = [stem]
            expand = str(s.get("Path") or "").replace("\\", "/").strip("/").lower()
            if "/weapon/" in expand:
                sub = expand.split("/weapon/", 1)[1].split("/")[0]
                if sub and sub not in folder_names:
                    folder_names.append(sub)
                if sub and sub not in stem_names:
                    stem_names.append(sub)
            for alt in WEAPON_FOLDER_ALIASES.get(stem, ()):
                if alt not in folder_names:
                    folder_names.append(alt)
                if alt not in stem_names:
                    stem_names.append(alt)
            for fn in folder_names:
                folder = f"{weapon_root}/{fn}"
                for sn in stem_names:
                    for bname in (
                        f"{prefix}_{sn}{var}{suffix}.img",
                        f"{sn}{var}{suffix}.img",
                        f"(tn){prefix}_{sn}{var}{suffix}.img",
                        f"(tn){sn}{var}{suffix}.img",
                    ):
                        candidates.append(f"{folder}/{bname}")
                    if c_num > 0:
                        for bname in (
                            f"{prefix}_{sn}{base_var}{suffix}.img",
                            f"{sn}{base_var}{suffix}.img",
                            f"(tn){prefix}_{sn}{base_var}{suffix}.img",
                            f"(tn){sn}{base_var}{suffix}.img",
                        ):
                            candidates.append(f"{folder}/{bname}")
        elif slot_name == "skin" and tag == "body":
            candidates.append(template % (100 * v_num + c_num))
            if c_num > 0:
                candidates.append(template % (100 * v_num))
            if v_num == 0 and c_num > 0:
                candidates.append(template.replace("%04d", "0000"))
        else:
            target_slot = slot_name
            if "_" in tag:
                head_part, suffix = tag.rsplit("_", 1)
                if head_part in AVATAR_SLOTS:
                    target_slot = head_part
            else:
                suffix = tag[len(slot_name):] if tag.startswith(slot_name) else ""
            stem = "body" if target_slot == "skin" else target_slot
            folder = f"{root}/{target_slot}"
            candidates.append(f"{folder}/{prefix}_{stem}{var}{suffix}.img")
            candidates.append(f"{folder}/(tn){prefix}_{stem}{var}{suffix}.img")
            if c_num > 0:
                candidates.append(f"{folder}/{prefix}_{stem}{base_var}{suffix}.img")
                candidates.append(f"{folder}/(tn){prefix}_{stem}{base_var}{suffix}.img")

        if not any(_resolve_img_key(c, img_loc) is not None for c in candidates):
            return False
    return True


def build_avatars(
    cur: sqlite3.Cursor,
    items: dict[int, tuple],
    meta_by_id: dict[int, dict],
    valid_psi: set[int],
    valid_epsi: set[int],
    poses: dict[str, dict],
    img_loc: dict[str, tuple[Path, int, int]],
    frame_cache: dict[str, int],
) -> dict[str, dict]:
    out: dict[str, dict] = {}
    # Collect [all] auras first as universal fallback / diversity for jobs like [gun blader]
    all_auras = [
        iid for iid, it in items.items()
        if it[2] == "时装-光环" and it[4] == "[all]" and is_clean_text(it[0], it[1])
        and has_valid_partset(iid, meta_by_id, valid_psi, valid_epsi)
        and has_valid_npk_visual("[swordman]", 9, it, poses, img_loc, frame_cache)
    ]
    all_auras.sort()

    for pid, jtag in PROFS:
        sets: list[dict[str, int]] = []
        seen_sets: set[tuple[tuple[str, int], ...]] = set()
        for (set_id,) in cur.execute(
            "SELECT id FROM wardrobe WHERE job=? AND mode='set' ORDER BY id DESC", (jtag,)
        ).fetchall():
            it = items.get(set_id)
            if not it or not it[6]:
                continue
            s_name, s_path, *_ = it
            if not is_clean_text(s_name, s_path):
                continue
            try:
                piece_ids = json.loads(it[6])
            except Exception:
                continue
            slot_map: dict[str, int] = {}
            bad = False
            for aid in piece_ids:
                pit = items.get(int(aid))
                if not pit:
                    continue
                if not has_valid_partset(int(aid), meta_by_id, valid_psi, valid_epsi):
                    bad = True
                    break
                pname, ppath, pcat, prar, pjobs, *_ = pit
                if not is_clean_text(pname, ppath):
                    bad = True
                    break
                slot = AVATAR_CAT_TO_SLOT.get(pcat)
                if slot is not None:
                    if not has_valid_npk_visual(jtag, slot, pit, poses, img_loc, frame_cache):
                        bad = True
                        break
                    if str(slot) not in slot_map:
                        slot_map[str(slot)] = int(aid)
            if bad or len(slot_map) < 8:
                continue
            sig = tuple(sorted(slot_map.items()))
            if sig in seen_sets:
                continue
            seen_sets.add(sig)
            sets.append(slot_map)
            if len(sets) >= 35:
                break

        singles: dict[str, list[int]] = {}
        for wslot, slot_num in WARDROBE_SLOT_TO_ID.items():
            rows = cur.execute(
                "SELECT w.id FROM wardrobe w JOIN item i ON w.id=i.id "
                "WHERE w.job=? AND w.mode='single' AND w.slot=? ORDER BY w.id DESC",
                (jtag, wslot),
            ).fetchall()
            picked: list[int] = []
            for (aid,) in rows:
                pit = items.get(int(aid))
                if not pit:
                    continue
                if not has_valid_partset(int(aid), meta_by_id, valid_psi, valid_epsi):
                    continue
                pname, ppath, pcat, prar, pjobs, *_ = pit
                if not is_clean_text(pname, ppath):
                    continue
                if not has_valid_npk_visual(jtag, slot_num, pit, poses, img_loc, frame_cache):
                    continue
                picked.append(int(aid))
                if len(picked) >= 40:
                    break
            if slot_num == 9:
                # Merge [all] auras so every profession (including Gunblader) has plenty of clean auras.
                existing = set(picked)
                for aid in all_auras:
                    if aid not in existing:
                        picked.append(aid)
                        existing.add(aid)
                    if len(picked) >= 40:
                        break
            singles[str(slot_num)] = picked

        out[str(pid)] = {"sets": sets, "singles": singles}
    return out


def item_entry(iid: int, m: dict) -> dict:
    lv = int(m.get("lv", 0) or 0)
    if lv <= 0:
        lv = 1
    rar = int(m.get("rar", 0) or 0)
    dur = int(m.get("dur", 0) or 0)
    e = {"id": int(iid), "lv": lv, "rar": rar}
    if dur > 0:
        e["dur"] = dur
    return e


def curate_by_level_bucket(cands: list[dict], per_bucket: int = 4) -> list[dict]:
    """Keep diverse, higher-rarity representative items across 5-level bands 1..100."""
    by_bucket: dict[int, list[dict]] = collections.defaultdict(list)
    for c in cands:
        lv = c["lv"]
        if lv <= 25 and c["rar"] not in (0, 1, 2, 3, 4, 6):
            continue
        if lv > 25 and c["rar"] not in (2, 3, 4, 6):
            continue
        b = (lv - 1) // 5
        by_bucket[b].append(c)

    result: list[dict] = []
    # Prefer rarer gear within each bucket without duplicates
    rar_rank = {4: 5, 6: 4, 3: 3, 2: 2, 1: 1, 0: 0}
    for b in sorted(by_bucket):
        bucket = by_bucket[b]
        bucket.sort(key=lambda x: (-rar_rank.get(x["rar"], 0), -x["lv"], x["id"]))
        # Diversify rarities if possible (pick up to per_bucket)
        seen_ids: set[int] = set()
        picked: list[dict] = []
        for pass_rar in (True, False):
            seen_rar: set[int] = set()
            for x in bucket:
                if x["id"] in seen_ids:
                    continue
                if pass_rar and x["rar"] in seen_rar:
                    continue
                seen_ids.add(x["id"])
                seen_rar.add(x["rar"])
                picked.append(x)
                if len(picked) >= per_bucket:
                    break
            if len(picked) >= per_bucket:
                break
        result.extend(picked)
    result.sort(key=lambda x: (x["lv"], x["rar"], x["id"]))
    return result


def build_weapons(items: dict[int, tuple], meta_by_id: dict[int, dict], valid_psi: set[int]) -> dict[str, list[dict]]:
    buckets: dict[str, list[dict]] = collections.defaultdict(list)
    for iid, m in meta_by_id.items():
        if m.get("et") != "[weapon]":
            continue
        if not has_valid_partset(iid, meta_by_id, valid_psi):
            continue
        lv = int(m.get("lv", 0) or 0)
        rar = int(m.get("rar", 0) or 0)
        if lv <= 0 or lv > 100 or rar == 7:
            continue
        it = items.get(iid)
        if not it:
            continue
        name, path, cat, _, jobs, *_ = it
        if not is_clean_text(name, path, BAD_GEAR_KEYWORDS):
            continue
        parts = m["p"].split("/")
        if len(parts) < 5 or parts[0] != "equipment" or parts[1] != "character" or parts[3] != "weapon":
            continue
        subtype = parts[4]
        for pid, jtag in PROFS:
            if jobs_allow(jobs, jtag):
                buckets[f"{pid}:{subtype}"].append(item_entry(iid, m))
    return {k: curate_by_level_bucket(v, per_bucket=5) for k, v in sorted(buckets.items())}


def build_armor(items: dict[int, tuple], meta_by_id: dict[int, dict], valid_psi: set[int]) -> tuple[dict, dict]:
    armor_types = ("cloth", "leather", "larmor", "harmor", "plate")
    psi_groups: dict[tuple[str, int], dict[int, list[dict]]] = collections.defaultdict(
        lambda: collections.defaultdict(list)
    )
    singles: dict[str, dict[str, list[dict]]] = {
        at: {str(s): [] for s in ARMOR_ET_TO_SLOT.values()} for at in armor_types
    }

    for iid, m in meta_by_id.items():
        slot = ARMOR_ET_TO_SLOT.get(m.get("et", ""))
        if not slot:
            continue
        if not has_valid_partset(iid, meta_by_id, valid_psi):
            continue
        lv = int(m.get("lv", 0) or 0)
        rar = int(m.get("rar", 0) or 0)
        if lv <= 0 or lv > 100 or rar == 7:
            continue
        it = items.get(iid)
        if not it:
            continue
        name, path, cat, _, jobs, *_ = it
        if jobs != "[all]" or not is_clean_text(name, path, BAD_GEAR_KEYWORDS):
            continue
        parts = m["p"].split("/")
        if len(parts) < 5:
            continue
        atype = parts[4]
        if atype not in armor_types:
            continue
        entry = item_entry(iid, m)
        singles[atype][str(slot)].append(entry)
        psi = int(m.get("psi", 0) or 0)
        if psi > 0 and rar in (2, 3, 4, 6):
            psi_groups[(atype, psi)][slot].append(entry)

    curated_singles = {
        at: {slot: curate_by_level_bucket(lst, per_bucket=4) for slot, lst in slot_map.items()}
        for at, slot_map in singles.items()
    }

    sets_by_type: dict[str, list[dict]] = {at: [] for at in armor_types}
    for (atype, psi), slot_map in sorted(psi_groups.items()):
        if len(slot_map) != 5:
            continue
        pieces: dict[str, dict] = {}
        max_lv = 0
        min_rar = 99
        for s in (14, 15, 16, 17, 18):
            cands = sorted(slot_map[s], key=lambda x: (-x["lv"], -x["rar"], x["id"]))
            pick = cands[0]
            pieces[str(s)] = pick
            if pick["lv"] > max_lv:
                max_lv = pick["lv"]
            if pick["rar"] < min_rar:
                min_rar = pick["rar"]
        if max_lv < 15:
            continue
        sets_by_type[atype].append({
            "psi": psi,
            "lv": max_lv,
            "rar": min_rar,
            "slots": pieces,
        })

    # Keep up to ~45 sets per armor type spread evenly across levels (preferring Lv50..100 + classic low sets)
    for at in armor_types:
        by_lv_rar = collections.defaultdict(list)
        for s in sets_by_type[at]:
            by_lv_rar[(s["lv"] // 5, s["rar"])].append(s)
        kept: list[dict] = []
        for k in sorted(by_lv_rar):
            by_lv_rar[k].sort(key=lambda x: x["psi"])
            kept.extend(by_lv_rar[k][:3])
        kept.sort(key=lambda x: (x["lv"], x["rar"], x["psi"]))
        sets_by_type[at] = kept

    return sets_by_type, curated_singles


def build_acc_or_special(
    items: dict[int, tuple],
    meta_by_id: dict[int, dict],
    et_map: dict[str, int],
    min_set_lv: int,
    valid_psi: set[int],
) -> tuple[list[dict], dict[str, list[dict]]]:
    psi_groups: dict[int, dict[int, list[dict]]] = collections.defaultdict(
        lambda: collections.defaultdict(list)
    )
    singles: dict[str, list[dict]] = {str(s): [] for s in et_map.values()}
    want_slots = tuple(sorted(et_map.values()))

    for iid, m in meta_by_id.items():
        slot = et_map.get(m.get("et", ""))
        if not slot:
            continue
        if not has_valid_partset(iid, meta_by_id, valid_psi):
            continue
        lv = int(m.get("lv", 0) or 0)
        rar = int(m.get("rar", 0) or 0)
        if lv <= 0 or lv > 100 or rar == 7:
            continue
        it = items.get(iid)
        if not it:
            continue
        name, path, cat, _, jobs, *_ = it
        if jobs != "[all]" or not is_clean_text(name, path, BAD_GEAR_KEYWORDS):
            continue
        entry = item_entry(iid, m)
        singles[str(slot)].append(entry)
        psi = int(m.get("psi", 0) or 0)
        if psi > 0 and rar in (2, 3, 4, 6):
            psi_groups[psi][slot].append(entry)

    curated_singles = {slot: curate_by_level_bucket(lst, per_bucket=4) for slot, lst in singles.items()}
    sets: list[dict] = []
    for psi, slot_map in sorted(psi_groups.items()):
        if len(slot_map) != len(want_slots):
            continue
        pieces: dict[str, dict] = {}
        max_lv = 0
        min_rar = 99
        for s in want_slots:
            cands = sorted(slot_map[s], key=lambda x: (-x["lv"], -x["rar"], x["id"]))
            pick = cands[0]
            pieces[str(s)] = pick
            if pick["lv"] > max_lv:
                max_lv = pick["lv"]
            if pick["rar"] < min_rar:
                min_rar = pick["rar"]
        if max_lv < min_set_lv:
            continue
        sets.append({"psi": psi, "lv": max_lv, "rar": min_rar, "slots": pieces})

    by_lv_rar = collections.defaultdict(list)
    for s in sets:
        by_lv_rar[(s["lv"] // 5, s["rar"])].append(s)
    kept: list[dict] = []
    for k in sorted(by_lv_rar):
        by_lv_rar[k].sort(key=lambda x: x["psi"])
        kept.extend(by_lv_rar[k][:3])
    kept.sort(key=lambda x: (x["lv"], x["rar"], x["psi"]))
    return kept, curated_singles


def build_clean_titles(items: dict[int, tuple], meta_by_id: dict[int, dict], valid_psi: set[int]) -> list[int]:
    with (ROOT / "server-us100" / "configs" / "us100" / "titlebook.generated.json").open("r", encoding="utf-8") as f:
        tb = json.load(f)
    excluded = set(range(500330545, 500330555)) | set(range(501330000, 501330100))
    titles: list[int] = []
    seen: set[int] = set()

    # 1) Clean TitleBook classic titles (Item/Title/title.img + classic TitleAnimation/*.ani)
    for tab in tb.get("tabs", []):
        for entry in tab.get("entries", []):
            tid = int(entry.get("reward_item", 0) or 0)
            if tid <= 0 or tid in seen or tid in excluded:
                continue
            m = meta_by_id.get(tid)
            it = items.get(tid)
            if not m or not it or not has_valid_partset(tid, meta_by_id, valid_psi):
                continue
            ani = (m.get("ani") or "").lower()
            img = (it[5] or "").lower()
            if any(b in ani for b in ("2020", "2021", "2022", "2023", "2024", "butterflies", "dfo/")):
                continue
            if "title_cn.img" in img or "title_univ.img" in img:
                continue
            if "title.img" not in img:
                continue
            seen.add(tid)
            titles.append(tid)

    # 2) Clean bracket-only classic titles without oversized custom cutin animations
    for tid in (26002, 26003, 26007, 26008, 26014):
        if (
            tid not in seen
            and tid in meta_by_id
            and meta_by_id[tid].get("et") == "[title name]"
            and has_valid_partset(tid, meta_by_id, valid_psi)
        ):
            seen.add(tid)
            titles.append(tid)

    return titles[:80]


def build_talismans_and_runes(items: dict[int, tuple]) -> tuple[dict, dict]:
    with gzip.open(ROOT / "server-us100" / "configs" / "us100" / "boosters.generated.json.gz", "rt", encoding="utf-8") as f:
        rs = json.load(f).get("rune_system", {}).get("pools", {})

    tag_to_pid = {tag: pid for pid, tag in PROFS}

    tal_out: dict[str, dict[str, list[int]]] = {}
    for pool_key, label in (("2:3", "u100"), ("2:2", "r100"), ("1:3", "u95"), ("1:2", "r95")):
        for entry in rs.get(pool_key, []):
            pid = tag_to_pid.get(entry["j"])
            if pid is None:
                continue
            k = f"{pid}:{entry['g']}"
            bucket = tal_out.setdefault(k, {"u100": [], "r100": [], "u95": [], "r95": []})
            bucket[label] = [int(x) for x in entry.get("i", [])]

    rune_out: dict[str, dict[str, dict[str, list[int]]]] = {}
    for pool_key, label in (("0:3", "u"), ("0:2", "r"), ("0:1", "uc")):
        for entry in rs.get(pool_key, []):
            pid = tag_to_pid.get(entry["j"])
            if pid is None:
                continue
            k = f"{pid}:{entry['g']}"
            bucket = rune_out.setdefault(k, {"u": {}, "r": {}, "uc": {}})
            for rid in entry.get("i", []):
                it = items.get(int(rid))
                if not it:
                    continue
                img_name = (it[5] or "").rsplit("/", 1)[-1].lower()
                color = RUNE_IMG_TO_COLOR.get(img_name)
                if color is None:
                    continue
                bucket[label].setdefault(str(color), []).append(int(rid))

    # Backfill any subclass bucket missing colors (e.g. [at swordman]:5 Blade, [gunner]:5 Assault)
    # from sibling rune .stk files in the same items.sqlite folder.
    folder_runes: dict[str, dict[tuple[str, str], list[int]]] = collections.defaultdict(
        lambda: collections.defaultdict(list)
    )
    rar_to_tier = {"灿烂的": "u", "华丽的": "r", "闪耀的": "uc"}
    for rid, (name, path, cat, rar, jobs, img, visual) in items.items():
        if cat != "rune" or "/" not in path:
            continue
        folder = path.rsplit("/", 1)[0]
        img_name = (img or "").rsplit("/", 1)[-1].lower()
        color = RUNE_IMG_TO_COLOR.get(img_name)
        if color is None:
            continue
        for prefix, tier in rar_to_tier.items():
            if name.startswith(prefix):
                folder_runes[folder][(tier, str(color))].append(int(rid))
                break

    for k, bucket in rune_out.items():
        sample_ids = [rid for cmap in bucket.values() for ids in cmap.values() for rid in ids]
        if not sample_ids:
            continue
        sample_path = items.get(sample_ids[0], ("", ""))[1]
        if "/" not in sample_path:
            continue
        folder = sample_path.rsplit("/", 1)[0]
        sib = folder_runes.get(folder, {})
        for tier in ("u", "r", "uc"):
            for c in ("1", "2", "3", "4", "5"):
                if not bucket[tier].get(c) and sib.get((tier, c)):
                    bucket[tier][c] = sorted(sib[(tier, c)])

    return tal_out, rune_out


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--equip-meta", type=Path, default=None, help="Optional pre-dumped equip_meta.json")
    parser.add_argument("--npk-dir", type=Path, default=None, help="Optional client ImagePacks2 directory")
    parser.add_argument(
        "--out",
        type=Path,
        default=ROOT / "server-us100" / "cmd" / "wireprobe" / "ai_loadout_catalog.json.gz",
    )
    args = parser.parse_args()

    sqlite_dir = atelier_runtime.current()
    if sqlite_dir is None:
        raise RuntimeError("runtime/atelier-data/current.json missing or invalid")
    conn = sqlite3.connect(str(sqlite_dir / "items.sqlite"))
    cur = conn.cursor()
    items = {
        int(row[0]): row[1:]
        for row in cur.execute("SELECT id, name, path, cat, rar, jobs, img, visual FROM item").fetchall()
    }
    poses_row = cur.execute("SELECT v FROM meta WHERE k='poses'").fetchone()
    if not poses_row:
        raise RuntimeError("items.sqlite missing meta key 'poses'")
    poses = json.loads(poses_row[0])

    npk_dir = args.npk_dir or _default_npk_dir()
    img_loc = load_npk_index(npk_dir)
    frame_cache: dict[str, int] = {}
    print(f"Loaded NPK index: {len(img_loc)} unique sprite paths from {npk_dir}")

    meta_by_id, valid_psi, valid_epsi = load_equip_meta(args.equip_meta)
    assert len(valid_psi) >= 2500, f"valid_partsets too small: {len(valid_psi)}"
    assert 10209 not in valid_psi and 10210 not in valid_psi, "known broken partset unexpectedly marked valid"
    assert len(valid_epsi) > 0, "valid_effect_partsets is empty"
    assert 50024 not in valid_epsi and 192 not in valid_epsi, "known broken effect partset unexpectedly marked valid"

    avatars = build_avatars(cur, items, meta_by_id, valid_psi, valid_epsi, poses, img_loc, frame_cache)
    weapons = build_weapons(items, meta_by_id, valid_psi)
    armor_sets, armor_singles = build_armor(items, meta_by_id, valid_psi)
    acc_sets, acc_singles = build_acc_or_special(items, meta_by_id, ACC_ET_TO_SLOT, min_set_lv=5, valid_psi=valid_psi)
    special_sets, special_singles = build_acc_or_special(items, meta_by_id, SPEC_ET_TO_SLOT, min_set_lv=85, valid_psi=valid_psi)
    titles = build_clean_titles(items, meta_by_id, valid_psi)
    talismans, runes = build_talismans_and_runes(items)

    # Assertions: verify every profession has full avatars, weapons, titles, talismans, runes
    for pid, jtag in PROFS:
        av = avatars[str(pid)]
        assert len(av["sets"]) > 0, f"prof {pid} ({jtag}) has no avatar sets"
        for sl in range(11):
            assert len(av["singles"][str(sl)]) > 0, f"prof {pid} ({jtag}) missing avatar slot {sl}"
        has_wep = any(k.startswith(f"{pid}:") and len(v) > 0 for k, v in weapons.items())
        assert has_wep, f"prof {pid} ({jtag}) has no weapons"
        expected_grow = 0 if pid in (9, 10) else 1
        assert f"{pid}:{expected_grow}" in talismans, f"prof {pid}:{expected_grow} missing talismans"
        assert len(talismans[f"{pid}:{expected_grow}"]["u100"]) >= 3, f"prof {pid} <3 u100 talismans"
        for c in ("1", "2", "3", "4", "5"):
            assert len(runes[f"{pid}:{expected_grow}"]["u"].get(c, [])) > 0, f"prof {pid} missing rune color {c}"
    for at in ("cloth", "leather", "larmor", "harmor", "plate"):
        assert len(armor_sets[at]) > 10, f"armor type {at} sets too few: {len(armor_sets[at])}"
    assert len(acc_sets) > 10, f"acc_sets too few: {len(acc_sets)}"
    assert len(special_sets) >= 5, f"special_sets too few: {len(special_sets)}"
    assert len(titles) >= 20, f"titles too few: {len(titles)}"
    for bad_tid in (*range(500330545, 500330555), *range(501330000, 501330030)):
        assert bad_tid not in titles, f"broken title {bad_tid} leaked into titles"

    all_catalog_ids: set[int] = set()
    avatar_ids: set[int] = set()
    for av in avatars.values():
        for sm in av["sets"]:
            avatar_ids.update(sm.values())
        for sl_list in av["singles"].values():
            avatar_ids.update(sl_list)
    all_catalog_ids.update(avatar_ids)
    for lst in weapons.values():
        all_catalog_ids.update(x["id"] for x in lst)
    for lst in armor_sets.values():
        for s in lst:
            all_catalog_ids.update(x["id"] for x in s["slots"].values())
    for m in armor_singles.values():
        for lst in m.values():
            all_catalog_ids.update(x["id"] for x in lst)
    for s in acc_sets + special_sets:
        all_catalog_ids.update(x["id"] for x in s["slots"].values())
    for lst in list(acc_singles.values()) + list(special_singles.values()):
        all_catalog_ids.update(x["id"] for x in lst)
    all_catalog_ids.update(titles)

    for bad_av in (115560523, 115550620):
        assert bad_av not in avatar_ids, f"crashing avatar {bad_av} leaked into avatars"
    for iid in sorted(all_catalog_ids):
        assert has_valid_partset(iid, meta_by_id, valid_psi, valid_epsi), f"item {iid} has invalid partset/effect-partset"

    payload = {
        "avatars": avatars,
        "weapons": weapons,
        "armor_sets": armor_sets,
        "armor_singles": armor_singles,
        "acc_sets": acc_sets,
        "acc_singles": acc_singles,
        "special_sets": special_sets,
        "special_singles": special_singles,
        "titles": titles,
        "talismans": talismans,
        "runes": runes,
    }
    raw = json.dumps(payload, ensure_ascii=False, separators=(",", ":")).encode("utf-8")
    args.out.parent.mkdir(parents=True, exist_ok=True)
    with gzip.open(args.out, "wb", compresslevel=9) as gz:
        gz.write(raw)

    print(
        f"Built {args.out}: gz={args.out.stat().st_size} bytes (json={len(raw)} bytes)\n"
        f"  weapons buckets={len(weapons)}, armor_sets={ {k: len(v) for k, v in armor_sets.items()} }\n"
        f"  acc_sets={len(acc_sets)}, special_sets={len(special_sets)}, titles={len(titles)}\n"
        f"  talisman_keys={len(talismans)}, rune_keys={len(runes)}"
    )


if __name__ == "__main__":
    main()
