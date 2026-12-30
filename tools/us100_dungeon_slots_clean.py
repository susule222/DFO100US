# -*- coding: utf-8 -*-
"""Step 2: Restore pristine text-free lossless ARGB8888 dungeon slot artwork across all selectdungeonslot NPKs.

Fixes:
  - Double overlapping text on dungeon slots (e.g. Luke Raid '机械王座：暗') caused by baked CN100 titles
    colliding with DFO.exe dynamic font rendering.
  - Lossy ARGB1555/4444 downgrades (e.g. tower.img, bladescenario.img) from legacy batch scripts.
  - Residual Korean baked text in sprite_worldmap_selectdungeonslot_levelacc.NPK (000.img).
"""
from __future__ import annotations

from pathlib import Path
import struct
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
import us100_dungeon_l10n_common as C  # noqa: E402

# Members in sprite_worldmap_selectdungeonslot.NPK where 115US != 115CN,
# visually verified to be pristine text-free artwork in 115US.
TEXT_FREE_UC_DIFF = {
    "anton.img",
    "chesttown.img",
    "darkdimension_evil.img",
    "forestofsilent.img",
    "granfloris.img",
    "harlem.img",
    "luke_normal.img",
    "luke_raid.img",
    "ozmascenario.img",
    "sirocoscenariodungeon.img",
    "skycastle.img",
    "suju.img",
    "tower.img",
}

# Members to leave untouched in sprite_worldmap_selectdungeonslot.NPK:
#   - 180619_fiendwar.img: 100US is text-free 800x600 (115US is 1067x600).
#   - anton_single.img / spacetrain.img: handled separately (avoiding EN/KR baked titles).
#   - cn_dungeonslot, darkelftemple, defenseguild, demension, demensioncrack, icewall:
#     already identical crisp Chinese in 100US/115US/115CN.
#   - dpl, gothloli: identical logo/title across all three clients.
SKIP_MAIN_SLOTS = {
    "180619_fiendwar.img",
    "anton_single.img",
    "spacetrain.img",
    "cn_dungeonslot.img",
    "darkelftemple.img",
    "defenseguild.img",
    "demension.img",
    "demensioncrack.img",
    "icewall.img",
    "dpl.img",
    "gothloli.img",
}


def clean_main_selectdungeonslot() -> dict:
    npk = "sprite_worldmap_selectdungeonslot.NPK"
    p0 = C.US100_PACKS / npk
    pu = C.US115_PACKS / npk
    pc = C.CN115_PACKS / npk
    i0, iu, ic = atlas.index(p0), atlas.index(pu), atlas.index(pc)
    b0, bu, bc = p0.read_bytes(), pu.read_bytes(), pc.read_bytes()

    replacements: dict[str, bytes] = {}
    stats = {"updated": [], "already_exact": 0, "skipped_cfg": 0, "failed": []}
    previews: dict[str, tuple[list, list]] = {}

    for k in sorted(i0):
        name = Path(k).name.lower()
        if name in SKIP_MAIN_SLOTS:
            stats["skipped_cfg"] += 1
            continue
        if k not in iu:
            continue
        o0, s0 = i0[k]
        d0 = b0[o0:o0 + s0]
        du = bu[iu[k][0]:iu[k][0] + iu[k][1]]
        dc = bc[ic[k][0]:ic[k][0] + ic[k][1]] if k in ic else None

        is_neutral = (dc is not None and du == dc)
        is_whitelisted = (name in TEXT_FREE_UC_DIFF)
        if not (is_neutral or is_whitelisted):
            continue

        # Already identical to 115US (check payload prefix if zero-padded)
        if d0 == du:
            stats["already_exact"] += 1
            continue

        h0, f0 = C.parse_v2_raw(d0)
        hu, fu = C.parse_v2_raw(du)
        # Ensure frame count & dimensions match 100US exactly
        if len(fu) < len(f0):
            stats["failed"].append((name, f"nU={len(fu)} < n0={len(f0)}"))
            continue
        fu_use = fu[:len(f0)]
        hu_use = hu[:28] + struct.pack("<I", len(fu_use))

        dims_ok = all(
            (a[0] == "A" and b[0] == "A")
            or (a[0] == "F" and b[0] == "F" and a[3:5] == b[3:5])
            for a, b in zip(f0, fu_use)
        )
        if not dims_ok:
            stats["failed"].append((name, "dims_mismatch"))
            continue

        # Skip if already pixel-exact (avoid pointless recompression)
        try:
            # Quick check: if 100US already starts with exact 115US bytes and rest is zeros
            if len(du) <= s0 and d0[:len(du)] == du and all(x == 0 for x in d0[len(du):]):
                stats["already_exact"] += 1
                continue
            blob, mode = C.pack_v2_in_place(hu_use, fu_use, s0, allow_lsb_quant=True, max_quant=4, zopfli_iters=15)
            replacements[k] = blob
            stats["updated"].append((name, mode, s0, len(du)))
            if name in ("luke_raid.img", "metrocenter.img", "tower.img", "anton.img", "harlem.img", "luke_normal.img"):
                before_ims = [C.decode_v2_frame(f, f0) for f in f0[:16]]
                _, fa = C.parse_v2_raw(blob)
                after_ims = [C.decode_v2_frame(f, fa) for f in fa[:16]]
                previews[name[:-4]] = (before_ims, after_ims)
        except Exception as e:
            stats["failed"].append((name, str(e)))

    if replacements:
        sha = C.install_npk_strict(npk, replacements)
        stats["sha256"] = sha
        for ptag, (bims, aims) in previews.items():
            C.save_grid_compare(f"slot_{ptag}", bims, aims, cols=4, cell_w=168, cell_h=73, limit=16)

    print(f"[{npk}] updated={len(stats['updated'])} exact={stats['already_exact']} skipped={stats['skipped_cfg']} failed={len(stats['failed'])}")
    modes: dict[str, int] = {}
    for name, mode, s0, su in stats["updated"]:
        modes[mode] = modes.get(mode, 0) + 1
    print(f"  modes: {modes}")
    if stats["failed"]:
        print(f"  FAILED: {stats['failed']}")
    return stats


def clean_extra_slot_npks() -> list[dict]:
    # (npk_name, trim_to_n0, preview_tag_or_None)
    targets = [
        ("sprite_contents_2021_blade_scenario_worldmap_selectdungeonslot.NPK", True, "bladescenario"),
        ("sprite_worldmap_selectdungeonslot_assaultmode.NPK", True, "harlem_assault"),
        ("sprite_worldmap_selectdungeonslot_chn_3kingdoms.NPK", True, None),
        ("sprite_worldmap_selectdungeonslot_chn_kronos.NPK", True, None),
        ("sprite_worldmap_selectdungeonslot_chn_proga.NPK", True, None),
        ("sprite_worldmap_selectdungeonslot_levelacc.NPK", True, "levelacc"),
    ]
    results = []
    for npk, trim, ptag in targets:
        p0 = C.US100_PACKS / npk
        pu = C.US115_PACKS / npk
        pc = C.CN115_PACKS / npk
        if not (p0.exists() and pu.exists()):
            continue
        i0, iu = atlas.index(p0), atlas.index(pu)
        ic = atlas.index(pc) if pc.exists() else {}
        b0, bu = p0.read_bytes(), pu.read_bytes()
        bc = pc.read_bytes() if pc.exists() else b""
        repl: dict[str, bytes] = {}
        info = {"npk": npk, "updated": [], "failed": []}
        for k in sorted(i0):
            if k not in iu:
                continue
            o0, s0 = i0[k]
            d0 = b0[o0:o0 + s0]
            du = bu[iu[k][0]:iu[k][0] + iu[k][1]]
            dc = bc[ic[k][0]:ic[k][0] + ic[k][1]] if k in ic else None
            # For chn_proga, only update neutral members (U==C); levelacc is verified text-free in 115US
            if npk == "sprite_worldmap_selectdungeonslot_chn_proga.NPK" and not (dc is not None and du == dc):
                continue
            if len(du) <= s0 and d0[:len(du)] == du and all(x == 0 for x in d0[len(du):]):
                continue
            h0, f0 = C.parse_v2_raw(d0)
            hu, fu = C.parse_v2_raw(du)
            if trim and len(fu) > len(f0):
                fu = fu[:len(f0)]
                hu = hu[:28] + struct.pack("<I", len(fu))
            if len(fu) != len(f0):
                info["failed"].append((Path(k).name, f"nU={len(fu)} != n0={len(f0)}"))
                continue
            try:
                blob, mode = C.pack_v2_in_place(hu, fu, s0, allow_lsb_quant=True, max_quant=4, zopfli_iters=15)
                repl[k] = blob
                info["updated"].append((Path(k).name, mode, s0, len(du)))
                if ptag:
                    bims = [C.decode_v2_frame(f, f0) for f in f0[:16]]
                    _, fa = C.parse_v2_raw(blob)
                    aims = [C.decode_v2_frame(f, fa) for f in fa[:16]]
                    C.save_grid_compare(f"slot_{ptag}", bims, aims, cols=4, cell_w=168, cell_h=73, limit=min(16, len(f0)))
            except Exception as e:
                info["failed"].append((Path(k).name, str(e)))
        if repl:
            info["sha256"] = C.install_npk_strict(npk, repl)
        print(f"[{npk}] updated={info['updated']} failed={info['failed']}")
        results.append(info)
    return results


def main() -> None:
    clean_main_selectdungeonslot()
    clean_extra_slot_npks()


if __name__ == "__main__":
    main()
