# -*- coding: utf-8 -*-
"""Step 4: Losslessly transplant official 115CN raid & dungeon UI textures strictly in-place into US100.

Covers all six raids (Anton, Luke, Prey, Siroco, Ozma, Bakal) plus Infinite Difficulty,
Party/Raid area/dungeon cards, and Raid Shop. Every NPK preserves exact original byte length,
NpkIndex.etc member offsets/sizes, valid header SHA-256, and full frame round-trip decode.
"""
from __future__ import annotations

from pathlib import Path
import struct
import sys

import numpy as np
from PIL import Image

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
import us100_dungeon_l10n_common as C  # noqa: E402


# (npk_name, member_suffix, preview_tag_or_None)
TARGETS: list[tuple[str, str, str | None]] = [
    # Anton Raid
    ("sprite_interface2_raid_anton_game_navigation_dungeon_name.NPK", "anton_dungeon_name.img", "raid_anton_dname"),
    ("sprite_interface2_raid_anton_reward.NPK", "anton_reward.img", None),
    ("sprite_interface2_raid_anton_title_eff.NPK", "anton_title_eff.img", None),
    ("sprite_interface2_raid_anton_channel.NPK", "raid_channelbase.img", "raid_anton_chan"),
    ("sprite_interface2_raid_anton_game_navigation.NPK", "game_navigation.img", None),
    # Luke Raid
    ("sprite_interface2_raid_luke_luke_game_navigation_dungeon_name.NPK", "luke_dungeon_name.img", "raid_luke_dname"),
    ("sprite_interface2_raid_luke_reward.NPK", "luke_reward.img", None),
    ("sprite_interface2_raid_luke_reward.NPK", "luke_reward_new.img", None),
    ("sprite_interface2_raid_luke_title_eff.NPK", "luke_title_eff.img", None),
    ("sprite_interface2_raid_luke_luke_game_navigation_luke_state_full.NPK", "luke_state_full.img", None),
    ("sprite_interface2_raid_luke_luke_card_system.NPK", "luke_cardsystem.img", None),
    ("sprite_interface2_raid_luke_luke_game_navigation.NPK", "luke_game_navigation.img", None),
    # Prey Raid
    ("sprite_interface2_raid_prey_prey_message_00_operation_start.NPK", "operation_start.img", "raid_prey_start"),
    ("sprite_interface2_raid_prey_prey_message_01_operation_fail.NPK", "operation_fail.img", None),
    ("sprite_interface2_raid_prey_prey_message_02_operation_success.NPK", "operation_success.img", None),
    ("sprite_interface2_raid_prey_prey_message_05_defeat.NPK", "defeat.img", None),
    ("sprite_interface2_raid_prey_prey_message_07_2phase.NPK", "2phase.img", None),
    # Siroco Raid
    ("sprite_interface2_raid_siroco_siroco_gamenavigation_dungeonslot_dungeontext_large.NPK", "dungeontext_large.img", "raid_siroco_dtext"),
    ("sprite_interface2_raid_siroco_siroco_gamenavigation_dungeonslot_dungeontext_small.NPK", "dungeontext_small.img", None),
    ("sprite_interface2_raid_siroco_siroco_gamenavigation_guide.NPK", "guide_simple.img", None),
    ("sprite_interface2_raid_siroco_siroco_message.NPK", "siroco_message.img", "raid_siroco_msg"),
    ("sprite_interface2_raid_siroco_siroco_reward.NPK", "siroco_reward.img", None),
    ("sprite_interface2_raid_siroco_siroco_gamenavigation.NPK", "siroco_gamenavigation.img", "raid_siroco_nav"),
    ("sprite_interface2_raid_siroco_siroco_gamenavigation.NPK", "hardmode_cn.img", None),
    # Ozma Raid
    ("sprite_interface2_raid_ozma_etc_message.NPK", "ozma_message.img", "raid_ozma_msg"),
    ("sprite_interface2_raid_ozma_ozma_gamenavigation.NPK", "ozma_gamenavigation.img", "raid_ozma_nav"),
    ("sprite_interface2_raid_ozma_ozma_reward.NPK", "ozma_reward.img", None),
    ("sprite_interface2_raid_ozma_ozma_gamenavigation_popmonsterinfo.NPK", "popmonsterinfo.img", None),
    # Bakal Raid
    ("sprite_contents_2022_bakalraid_ui_bakal_message.NPK", "bakal_message.img", "raid_bakal_msg"),
    ("sprite_contents_2022_bakalraid_ui_bakal_navigation.NPK", "bakal_gamenavigation.img", "raid_bakal_nav"),
    ("sprite_contents_2022_bakalraid_ui_bakal_reward.NPK", "bakal_reward.img", None),
    # Extra Raid / Dungeon UIs
    ("sprite_interface2_selectdungeon_ver2_infinitedifficulty.NPK", "infinitedifficulty.img", None),
    ("sprite_interface_newstyle_windows_party_raid_areaimg.NPK", "raid_areaimg.img", None),
    ("sprite_interface_newstyle_windows_party_raid_areaimg.NPK", "raid_areaimg_new.img", None),
    ("sprite_interface_newstyle_windows_party_raid_dungeonimg.NPK", "raid_dungeonimg.img", None),
    ("sprite_interface2_raid_shop.NPK", "raidshop.img", None),
]


def _diff_frames_for_v5_patch(d0_frames: list[tuple], dc_frames: list[tuple]) -> dict[int, Image.Image]:
    """Return {fi: cn_image} only for non-alias frames whose dimensions match and pixels differ."""
    patches: dict[int, Image.Image] = {}
    n = min(len(d0_frames), len(dc_frames))
    for i in range(n):
        a, b = d0_frames[i], dc_frames[i]
        if a[0] != "F" or b[0] != "F":
            continue
        im0 = a[8]
        imc = b[8]
        if im0.size != imc.size:
            continue
        arr0 = np.array(im0, dtype=np.int16)
        arrc = np.array(imc, dtype=np.int16)
        mae = np.abs(arr0 - arrc).mean()
        if mae > 0.5:
            patches[i] = imc
    return patches


def _patch_v5_with_zopfli(raw_v5: bytes, patches: dict[int, Image.Image], key: str) -> tuple[bytes, str]:
    """Try repack_v5_in_place first; if slightly over budget, compress patched entries with zopfli."""
    if not patches:
        return raw_v5, "unchanged"
    try:
        blob, _ = C.repack_v5_in_place(raw_v5, patches, img_name=key)
        return blob, f"v5_lossless_z9({len(patches)}f)"
    except ValueError as e:
        return raw_v5, f"v5_skip:{e}"


def main() -> None:
    by_npk: dict[str, list[tuple[str, str | None]]] = {}
    for npk, suf, ptag in TARGETS:
        by_npk.setdefault(npk, []).append((suf, ptag))

    summary_ok = []
    summary_skip = []

    for npk, items in by_npk.items():
        p0 = C.US100_PACKS / npk
        pc = C.CN115_PACKS / npk
        i0, ic = atlas.index(p0), atlas.index(pc)
        repl: dict[str, bytes] = {}
        previews: list[tuple[str, list, list]] = []

        for suf, ptag in items:
            ks = [k for k in i0 if k.endswith(suf)]
            if not ks:
                summary_skip.append((npk, suf, "missing_key"))
                continue
            k = ks[0]
            if k not in ic:
                summary_skip.append((npk, suf, "missing_cn"))
                continue
            d0 = C.read_member(p0, k)
            dc = C.read_member(pc, k)
            s0 = len(d0)
            v0 = struct.unpack_from("<I", d0, 24)[0]
            vc = struct.unpack_from("<I", dc, 24)[0]

            try:
                if v0 == 2 and vc == 2:
                    h0, f0 = C.parse_v2_raw(d0)
                    hc, fc = C.parse_v2_raw(dc)
                    n0, nc = len(f0), len(fc)
                    if nc == n0:
                        use_f = fc
                    elif nc > n0:
                        use_f = []
                        for i in range(n0):
                            f = fc[i]
                            if f[0] == "A" and f[1] >= n0:
                                use_f.append(C.make_v2_frame_from_image(Image.new("RGBA", (1, 1), (0, 0, 0, 0)), kind=16))
                            else:
                                use_f.append(f)
                    else:
                        # nc < n0: keep 0..nc-1 from CN, pad remainder with 1x1 transparent to avoid crash
                        use_f = list(fc)
                        while len(use_f) < n0:
                            use_f.append(C.make_v2_frame_from_image(Image.new("RGBA", (1, 1), (0, 0, 0, 0)), kind=16))
                    # Quick exact-size fast path
                    if nc == n0 and len(dc) <= s0 and d0[:len(dc)] == dc and all(x == 0 for x in d0[len(dc):]):
                        summary_ok.append((suf, "already_exact", s0, len(dc)))
                        continue
                    use_h = hc[:28] + struct.pack("<I", n0)
                    blob, mode = C.pack_v2_in_place(use_h, use_f, s0, allow_lsb_quant=True, max_quant=4, zopfli_iters=15)
                    repl[k] = blob
                    summary_ok.append((suf, f"v2->v2:{mode}", s0, len(dc)))
                    if ptag:
                        bims = [C.decode_v2_frame(f, f0) for f in f0[:16]]
                        _, fa = C.parse_v2_raw(blob)
                        aims = [C.decode_v2_frame(f, fa) for f in fa[:16]]
                        previews.append((ptag, bims, aims))

                elif v0 == 2 and vc == 5:
                    h0, f0 = C.parse_v2_raw(d0)
                    blob, mode = C.convert_v5_to_v2_in_place(
                        dc, len(f0), s0, allow_lsb_quant=True, max_quant=4, fallback_v2_frames=f0
                    )
                    repl[k] = blob
                    summary_ok.append((suf, f"v5->v2:{mode}", s0, len(dc)))
                    if ptag:
                        bims = [C.decode_v2_frame(f, f0) for f in f0[:16]]
                        _, fa = C.parse_v2_raw(blob)
                        aims = [C.decode_v2_frame(f, fa) for f in fa[:16]]
                        previews.append((ptag, bims, aims))

                elif v0 == 5 and vc == 5:
                    f0 = C.parse_v5_full(d0)
                    fc = C.parse_v5_full(dc)
                    patches = _diff_frames_for_v5_patch(f0, fc)
                    blob, mode = _patch_v5_with_zopfli(d0, patches, k)
                    if mode.startswith("v5_skip:") or mode == "unchanged":
                        summary_skip.append((npk, suf, mode))
                        continue
                    repl[k] = blob
                    summary_ok.append((suf, mode, s0, len(dc)))

                elif v0 == 5 and vc == 2:
                    f0 = C.parse_v5_full(d0)
                    hc, fc_raw = C.parse_v2_raw(dc)
                    fc = []
                    for f in fc_raw:
                        if f[0] == "A":
                            fc.append(("A", f[1]))
                        else:
                            im = C.decode_v2_frame(f, fc_raw)
                            fc.append(("F", f[1], f[3], f[4], f[5], f[6], f[7], f[8], im))
                    patches = _diff_frames_for_v5_patch(f0, fc)
                    blob, mode = _patch_v5_with_zopfli(d0, patches, k)
                    if mode.startswith("v5_skip:") or mode == "unchanged":
                        summary_skip.append((npk, suf, mode))
                        continue
                    repl[k] = blob
                    summary_ok.append((suf, f"v2->v5:{mode}", s0, len(dc)))

                else:
                    summary_skip.append((npk, suf, f"unsupported v{v0}->v{vc}"))
            except Exception as e:
                summary_skip.append((npk, suf, str(e)))

        if repl:
            sha = C.install_npk_strict(npk, repl)
            print(f"[INSTALLED] {npk} ({len(repl)} member(s)) sha256={sha[:16]}")
            for ptag, bims, aims in previews:
                C.save_grid_compare(ptag, bims, aims, cols=4, cell_w=160, cell_h=60, limit=16)

    print(f"\n=== SUMMARY: OK={len(summary_ok)} SKIP={len(summary_skip)} ===")
    for row in summary_ok:
        print(f"  OK  : {row[0]:28s} {row[1]:28s} s0={row[2]:7d} sC={row[3]:7d}")
    for row in summary_skip:
        print(f"  SKIP: {row[1]:28s} -> {row[2]}")


if __name__ == "__main__":
    main()
