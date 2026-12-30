# -*- coding: utf-8 -*-
"""Pure-lossless official CN115 localization for US100 Arena PvP HUD & linked UIs.

Strictly in-place (`len(live) == len(backup)`, exact `NpkIndex.etc` offsets,
valid 32-byte NPK header SHA-256, `allow_lsb_quant=False` pure lossless zlib/zopfli).

Targets (6 verified NPKs — `replay.img` skipped cleanly due to 54/66 shifted v5 frames):
  1. sprite_interface2_pvp02.NPK
       - remote_ui.img                 (62/62 exact; f16 fixed to disabled 取消游戏)
       - remote_console_bottom_ui.img  (36/36 exact)
       - skirmish_roomlist_ui.img      (30/30 exact)
       - skirmish_room_ui.img          (64/65 exact; f16 准备 centered onto 33x12)
       - conversion.img                (1/1 exact: 每日任务)
       - rank_ui.img                   (f2 Search -> 搜索)
       - matching.img                  (safe CN115 transplant; keeps US100 f76/79/107/108/123/161/168/180/194)
  2. sprite_interface2_pvp02_matching.NPK
       - matching/matching.img         (same safe CN115 transplant)
  3. sprite_interface2_pvp02_mission.NPK
       - mission/mission.img           (7/7 exact)
       - mission/pvp_mission.img       (20/24 exact + 4 same-height text sprites)
       - mission/mission_card.img      (CN f0..f27 skipping 1x1 stubs; keeps US f28..f29)
  4. sprite_interface2_pvp02_matching_individual.NPK (loading_back.img, matching_back.img)
  5. sprite_interface2_pvp02_matching_leader.NPK     (loading_back.img, matching_back.img)
  6. sprite_interface2_pvp02_matching_team.NPK       (loading_back.img, matching_back.img)
"""
from __future__ import annotations

import hashlib
from pathlib import Path
import shutil
import struct
import sys

import numpy as np
from PIL import Image, ImageDraw

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

import us100_ui_atlas as atlas  # noqa: E402
from us100_fest511_ui_cn import _replace_npk_members_in_place  # noqa: E402
from us100_localize_events_ui import verify_npk_header_sha256  # noqa: E402
from us100_dungeon_l10n_common import (  # noqa: E402
    US100_PACKS,
    CN115_PACKS,
    parse_v2_raw,
    decode_v2_frame,
    make_v2_frame_from_image,
    pack_v2_in_place,
    _verify_any_img_blob,
    read_member,
    sha256_file,
)
from us100_cerashop_ui_cn import draw_text, save_compare  # noqa: E402

BACKUP_DIR = ROOT / "runtime" / "pvp02-hud-backup"
PREVIEW_DIR = ROOT / "runtime" / "pvp02-hud-preview"

TARGET_NPKS = (
    "sprite_interface2_pvp02.NPK",
    "sprite_interface2_pvp02_matching.NPK",
    "sprite_interface2_pvp02_mission.NPK",
    "sprite_interface2_pvp02_matching_individual.NPK",
    "sprite_interface2_pvp02_matching_leader.NPK",
    "sprite_interface2_pvp02_matching_team.NPK",
)

# In matching.img, keep US100 for 1x1 CN stubs, altered layout/colors, taller frames,
# and keep US100 k=16/untouched f189 (519x369 identical art, CN is +10KB bloat).
MATCHING_KEEP_US = frozenset({76, 79, 107, 108, 123, 161, 168, 180, 189, 194})
# Keep native US100 pixel kind (k=14 -> k=14, never inflating 2x) on large frames f120/f121
# when pure lossless zopfli budget requires it — saves ~114 KB while transplanting official CN115 Chinese!
MATCHING_NATIVE_KIND = frozenset({120, 121})


def ensure_backup(npk_name: str) -> Path:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak = BACKUP_DIR / npk_name
    live = US100_PACKS / npk_name
    if not bak.exists():
        shutil.copy2(live, bak)
    return bak


def install_npk_local(npk_name: str, member_blobs: dict[str, bytes]) -> str:
    bak = ensure_backup(npk_name)
    bak_bytes = bak.read_bytes()
    bak_idx = atlas.index(bak)
    norm = {}
    for k, v in member_blobs.items():
        lk = k.casefold()
        exp_sz = bak_idx[lk][1]
        if len(v) != exp_sz:
            raise AssertionError(f"{npk_name} :: {k}: size {len(v)} != {exp_sz}")
        _verify_any_img_blob(v, f"{npk_name}::{k}")
        norm[lk] = v
    out = _replace_npk_members_in_place(bak_bytes, norm)
    assert len(out) == len(bak_bytes)
    assert verify_npk_header_sha256(out)
    live = US100_PACKS / npk_name
    tmp = US100_PACKS / f".{npk_name}.tmp"
    tmp.write_bytes(out)
    assert atlas.index(tmp) == bak_idx
    tmp.replace(live)
    return sha256_file(live)


def _pack_lossless(hdr: bytes, frames: list[tuple], target_size: int, label: str) -> bytes:
    blob, mode = pack_v2_in_place(
        hdr, frames, target_size,
        allow_lsb_quant=False,
        zopfli_iters=15,
    )
    print(f"  [{label}] {mode} ({len(blob)}B)")
    return blob


def _transplant_exact_or_safe(
    bak_npk: Path,
    cn_npk: Path,
    member: str,
    *,
    keep_us: frozenset[int] = frozenset(),
    allow_canvas_match: bool = False,
    center_overrides: frozenset[int] = frozenset(),
    native_kind_frames: frozenset[int] = frozenset(),
    post_patch=None,
) -> tuple[bytes, list[tuple[str, Image.Image, Image.Image]]]:
    ub = read_member(bak_npk, member)
    cb = read_member(cn_npk, member)
    uhdr, ufr = parse_v2_raw(ub)
    _, cfr = parse_v2_raw(cb)
    new_frames = list(ufr)
    replaced = 0
    kept = 0
    sample_pairs = []

    for i, uf in enumerate(ufr):
        if i in keep_us or i >= len(cfr):
            kept += 1
            continue
        cf = cfr[i]
        if uf[0] == "A" or cf[0] == "A":
            continue
        uw, uh = uf[3], uf[4]
        cw, ch = cf[3], cf[4]
        # Never overwrite real US100 art with a 1x1 CN stub
        if (cw <= 1 and ch <= 1) and (uw > 1 or uh > 1):
            kept += 1
            continue
        if i in center_overrides:
            ui = decode_v2_frame(uf)
            ci = decode_v2_frame(cf)
            aft = Image.new("RGBA", (uw, uh), (0, 0, 0, 0))
            aft.alpha_composite(ci, ((uw - cw) // 2, (uh - ch) // 2))
            new_frames[i] = make_v2_frame_from_image(aft, kind=uf[1], ox=uf[5], oy=uf[6], cw=uf[7], ch=uf[8])
            replaced += 1
            sample_pairs.append((f"f{i}", ui, aft))
            continue
        exact_dim = (uw, uh) == (cw, ch)
        # Allow canvas match for matching.img text frames (including f1 where CN canvas is 79x17 vs US 79x14)
        canvas_ok = allow_canvas_match and (
            (uf[7], uf[8]) == (cf[7], cf[8])
            or (i == 1 and cw <= uw + 2 and ch <= uh + 4)
        )
        if exact_dim or canvas_ok:
            if i in native_kind_frames and cf[1] != uf[1]:
                ci = decode_v2_frame(cf)
                new_frames[i] = make_v2_frame_from_image(ci, kind=uf[1], ox=cf[5], oy=cf[6], cw=cf[7], ch=cf[8])
            else:
                new_frames[i] = cf
            replaced += 1
        else:
            kept += 1
            continue

    if post_patch is not None:
        post_patch(ufr, cfr, new_frames, sample_pairs)

    print(f"    -> {Path(member).name}: replaced={replaced}, kept_us={kept}")
    blob = _pack_lossless(uhdr, new_frames, len(ub), Path(member).name)
    return blob, sample_pairs


def _patch_remote_ui_f16(ufr: list, cfr: list, new_frames: list, pairs: list) -> None:
    """CN115 remote_ui f16 mistakenly says 开始游戏 (disabled) instead of 取消游戏 (disabled)."""
    cn12 = decode_v2_frame(cfr[12])  # gray disabled 开始游戏 button (166x33)
    arr = np.array(cn12).copy()
    # Clean interior text band x=40..126, y=5..28 using clean vertical column x=20
    clean_col = arr[5:28, 20:21, :3]
    arr[5:28, 40:126, :3] = clean_col
    aft = Image.fromarray(arr)
    draw_text(
        aft, "取消游戏", (83, 16.5), 14, (132, 132, 132, 255),
        bold=True, anchor="mm", stroke_width=0.9, stroke_fill=(24, 24, 24, 255),
    )
    aft.putalpha(cn12.getchannel("A"))
    new_frames[16] = make_v2_frame_from_image(aft, kind=16, ox=ufr[16][5], oy=ufr[16][6], cw=ufr[16][7], ch=ufr[16][8])
    pairs.append(("remote f16 (fixed)", decode_v2_frame(ufr[16]), aft))


def _patch_rank_ui(bak_npk: Path) -> tuple[bytes, list]:
    """Localize rank_ui.img f2 (48x20 k14): Search -> 搜索."""
    member = "sprite/interface2/pvp02/rank_ui.img"
    ub = read_member(bak_npk, member)
    uhdr, ufr = parse_v2_raw(ub)
    new_frames = list(ufr)
    bef = decode_v2_frame(ufr[2])
    arr = np.array(bef).copy()
    # Clean text inside 48x20 button using clean col x=4
    arr[3:17, 6:42, :3] = arr[3:17, 4:5, :3]
    aft = Image.fromarray(arr)
    draw_text(aft, "搜索", (24, 10), 11, (238, 208, 128, 255), bold=True, anchor="mm",
              stroke_width=0.8, stroke_fill=(18, 16, 12, 255))
    aft.putalpha(bef.getchannel("A"))
    new_frames[2] = make_v2_frame_from_image(aft, kind=ufr[2][1], ox=ufr[2][5], oy=ufr[2][6], cw=ufr[2][7], ch=ufr[2][8])
    blob = _pack_lossless(uhdr, new_frames, len(ub), "rank_ui.img")
    return blob, [("rank_ui f2", bef, aft)]


def _sheet_from_indices(bak_npk: Path, live_blob: bytes, member: str, indices: list[int], out_name: str, *, scale: int = 1) -> None:
    _, ufr = parse_v2_raw(read_member(bak_npk, member))
    _, afr = parse_v2_raw(live_blob)
    pairs = []
    for i in indices:
        if i >= len(ufr) or ufr[i][0] == "A" or afr[i][0] == "A":
            continue
        pairs.append((f"{Path(member).stem} f{i}", decode_v2_frame(ufr[i]), decode_v2_frame(afr[i])))
    if pairs:
        save_compare(out_name, pairs, scale=scale)


def main() -> None:
    PREVIEW_DIR.mkdir(parents=True, exist_ok=True)
    for name in TARGET_NPKS:
        ensure_backup(name)

    # 1. sprite_interface2_pvp02.NPK
    print("=== 1. Building sprite_interface2_pvp02.NPK ===")
    bak = BACKUP_DIR / "sprite_interface2_pvp02.NPK"
    cn = CN115_PACKS / "sprite_interface2_pvp02.NPK"
    m_remote, _ = _transplant_exact_or_safe(
        bak, cn, "sprite/interface2/pvp02/remote_ui.img",
        post_patch=_patch_remote_ui_f16,
    )
    m_bottom, _ = _transplant_exact_or_safe(bak, cn, "sprite/interface2/pvp02/remote_console_bottom_ui.img")
    m_list, _ = _transplant_exact_or_safe(bak, cn, "sprite/interface2/pvp02/skirmish_roomlist_ui.img")
    m_room, _ = _transplant_exact_or_safe(
        bak, cn, "sprite/interface2/pvp02/skirmish_room_ui.img",
        center_overrides=frozenset({16}),
    )
    m_conv, _ = _transplant_exact_or_safe(bak, cn, "sprite/interface2/pvp02/conversion.img")
    m_rank, rank_pairs = _patch_rank_ui(bak)
    m_match, _ = _transplant_exact_or_safe(
        bak, cn, "sprite/interface2/pvp02/matching.img",
        keep_us=MATCHING_KEEP_US,
        allow_canvas_match=True,
        native_kind_frames=MATCHING_NATIVE_KIND,
    )

    h1 = install_npk_local("sprite_interface2_pvp02.NPK", {
        "sprite/interface2/pvp02/remote_ui.img": m_remote,
        "sprite/interface2/pvp02/remote_console_bottom_ui.img": m_bottom,
        "sprite/interface2/pvp02/skirmish_roomlist_ui.img": m_list,
        "sprite/interface2/pvp02/skirmish_room_ui.img": m_room,
        "sprite/interface2/pvp02/conversion.img": m_conv,
        "sprite/interface2/pvp02/rank_ui.img": m_rank,
        "sprite/interface2/pvp02/matching.img": m_match,
    })
    print(f"  INSTALLED sprite_interface2_pvp02.NPK sha256={h1[:16]}...")

    # Generate high-res visual previews
    _sheet_from_indices(bak, m_remote, "sprite/interface2/pvp02/remote_ui.img", [1, 3, 5, 7, 9, 11, 12, 13, 15, 16, 17, 21, 25, 29, 33, 48], "remote_ui_compare", scale=2)
    _sheet_from_indices(bak, m_bottom, "sprite/interface2/pvp02/remote_console_bottom_ui.img", [1, 2, 5, 6, 9, 10, 13, 14], "remote_bottom_compare", scale=2)
    _sheet_from_indices(bak, m_list, "sprite/interface2/pvp02/skirmish_roomlist_ui.img", [0, 17, 21, 25], "skirmish_list_compare", scale=1)
    _sheet_from_indices(bak, m_room, "sprite/interface2/pvp02/skirmish_room_ui.img", [5, 9, 12, 14, 16, 30, 39, 44, 47, 62], "skirmish_room_compare", scale=1)
    _, u_conv = parse_v2_raw(read_member(bak, "sprite/interface2/pvp02/conversion.img"))
    _, a_conv = parse_v2_raw(m_conv)
    save_compare("conversion_rank_compare", [("conversion f0", decode_v2_frame(u_conv[0]), decode_v2_frame(a_conv[0]))] + rank_pairs, scale=2)
    _sheet_from_indices(bak, m_match, "sprite/interface2/pvp02/matching.img", [1, 2, 3, 52, 176], "matching_diff_compare", scale=2)

    # 2. sprite_interface2_pvp02_matching.NPK
    print("=== 2. Building sprite_interface2_pvp02_matching.NPK ===")
    bak_m = BACKUP_DIR / "sprite_interface2_pvp02_matching.NPK"
    cn_m = CN115_PACKS / "sprite_interface2_pvp02_matching.NPK"
    mm_blob, _ = _transplant_exact_or_safe(
        bak_m, cn_m, "sprite/interface2/pvp02/matching/matching.img",
        keep_us=MATCHING_KEEP_US,
        allow_canvas_match=True,
        native_kind_frames=MATCHING_NATIVE_KIND,
    )
    h2 = install_npk_local("sprite_interface2_pvp02_matching.NPK", {
        "sprite/interface2/pvp02/matching/matching.img": mm_blob,
    })
    print(f"  INSTALLED sprite_interface2_pvp02_matching.NPK sha256={h2[:16]}...")

    # 3. sprite_interface2_pvp02_mission.NPK
    print("=== 3. Building sprite_interface2_pvp02_mission.NPK ===")
    bak_ms = BACKUP_DIR / "sprite_interface2_pvp02_mission.NPK"
    cn_ms = CN115_PACKS / "sprite_interface2_pvp02_mission.NPK"
    ms1, _ = _transplant_exact_or_safe(bak_ms, cn_ms, "sprite/interface2/pvp02/mission/mission.img")
    ms2, _ = _transplant_exact_or_safe(bak_ms, cn_ms, "sprite/interface2/pvp02/mission/pvp_mission.img", allow_canvas_match=True)
    ms3, _ = _transplant_exact_or_safe(bak_ms, cn_ms, "sprite/interface2/pvp02/mission/mission_card.img")
    h3 = install_npk_local("sprite_interface2_pvp02_mission.NPK", {
        "sprite/interface2/pvp02/mission/mission.img": ms1,
        "sprite/interface2/pvp02/mission/pvp_mission.img": ms2,
        "sprite/interface2/pvp02/mission/mission_card.img": ms3,
    })
    print(f"  INSTALLED sprite_interface2_pvp02_mission.NPK sha256={h3[:16]}...")
    # Mission preview
    _, ums = parse_v2_raw(read_member(bak_ms, "sprite/interface2/pvp02/mission/pvp_mission.img"))
    _, ams = parse_v2_raw(ms2)
    mpairs = []
    for i in (0, 1, 10, 11, 22, 23):
        if i < len(ums) and ums[i][0] == "F" and ams[i][0] == "F":
            mpairs.append((f"pvp_mission f{i}", decode_v2_frame(ums[i]), decode_v2_frame(ams[i])))
    _, ums0 = parse_v2_raw(read_member(bak_ms, "sprite/interface2/pvp02/mission/mission.img"))
    _, ams0 = parse_v2_raw(ms1)
    for i in (0, 1, 2):
        if i < len(ums0) and ums0[i][0] == "F" and ams0[i][0] == "F":
            mpairs.append((f"mission f{i}", decode_v2_frame(ums0[i]), decode_v2_frame(ams0[i])))
    if mpairs:
        save_compare("mission_compare", mpairs, scale=1)

    # 4-6. Matching backdrop NPKs (all exact dim match)
    for npk_name, sub in (
        ("sprite_interface2_pvp02_matching_individual.NPK", "individual"),
        ("sprite_interface2_pvp02_matching_leader.NPK", "leader"),
        ("sprite_interface2_pvp02_matching_team.NPK", "team"),
    ):
        print(f"=== Building {npk_name} ===")
        bk = BACKUP_DIR / npk_name
        cc = CN115_PACKS / npk_name
        repl = {}
        for fn in ("loading_back.img", "matching_back.img"):
            mk = f"sprite/interface2/pvp02/matching/{sub}/{fn}"
            blob, _ = _transplant_exact_or_safe(bk, cc, mk)
            repl[mk] = blob
        hx = install_npk_local(npk_name, repl)
        print(f"  INSTALLED {npk_name} sha256={hx[:16]}...")

    print("DONE. Previews saved to:", PREVIEW_DIR)


if __name__ == "__main__":
    main()
