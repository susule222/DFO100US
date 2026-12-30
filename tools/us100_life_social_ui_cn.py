# -*- coding: utf-8 -*-
"""Zero-blur pure-lossless Simplified Chinese UI localization for Profession / Guild / Auction NPKs (Batch 4B).

Targets:
  4. sprite_interface2_expertjob_enchanter.NPK           (v2: enchanter.img f0, f1, f10)
  5. sprite_interface2_expertjob_enchanterconsumable.NPK (v2: enchanter_consumable.img f0, f1)
  6. sprite_interface2_expertjob_expertshop.NPK          (v5: expertshop.img f8, f9)
  7. sprite_interface2_community_guild.NPK               (v2: guildrecruit.img f4, f7..10, f20, f22)
  8. sprite_interface2_auction_buying.NPK                (v2: buying.img f1)
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import sys

import numpy as np
from PIL import Image, ImageDraw, ImageFont

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
from us100_img5 import views as v5_views  # noqa: E402
from us100_core_ui_common import (  # noqa: E402
    FONT_BOLD,
    FONT_REG,
    clean_bar_horizontal,
    clean_bar_lerp_h,
    clean_bar_vertical_edges,
    clean_box_solid,
    composite_centered,
    ensure_backup,
    install_npk_in_place,
    make_transparent_text,
    read_member,
    repack_v2_in_place,
    repack_v5_in_place,
    render_text_ss,
    save_compare,
    strip_low_alpha,
)

NPK_ENCH = "sprite_interface2_expertjob_enchanter.NPK"
NPK_ENCH_C = "sprite_interface2_expertjob_enchanterconsumable.NPK"
NPK_ESHOP = "sprite_interface2_expertjob_expertshop.NPK"
NPK_GUILD = "sprite_interface2_community_guild.NPK"
NPK_BUY = "sprite_interface2_auction_buying.NPK"

IMG_ENCH = "sprite/interface2/expertjob/enchanter/enchanter.img"
IMG_ENCH_C = "sprite/interface2/expertjob/enchanterconsumable/enchanter_consumable.img"
IMG_ESHOP = "sprite/interface2/expertjob/expertshop/expertshop.img"
IMG_GUILD = "sprite/interface2/community/guild/guildrecruit.img"
IMG_BUY = "sprite/interface2/auction/buying/buying.img"


def _patch_slot_center(im: Image.Image, cx: int, cy: int, label: str, half_w: int = 13, half_h: int = 8) -> Image.Image:
    arr = np.array(im.copy())
    sx0, sx1 = cx - half_w, cx + half_w
    sy0, sy1 = cy - half_h, cy + half_h
    bg = np.median(arr[sy0 - 3:sy0, sx0:sx1].reshape(-1, 4), axis=0).astype(np.uint8)
    arr[sy0:sy1, sx0:sx1] = bg
    out = Image.fromarray(arr)
    bmp = ImageFont.truetype(r"C:\Windows\Fonts\simsun.ttc", 12)
    d = ImageDraw.Draw(out)
    bb = d.textbbox((0, 0), label, font=bmp)
    tw, th = bb[2] - bb[0], bb[3] - bb[1]
    tx, ty = cx - tw // 2 - bb[0], cy - th // 2 - bb[1]
    d.text((tx + 1, ty + 1), label, font=bmp, fill=(0, 0, 0, 230))
    d.text((tx, ty), label, font=bmp, fill=(216, 212, 198, 255))
    return out


def patch_enchanter(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    im0 = frames[0].copy()
    arr0 = np.array(im0)
    clean_box_solid(arr0, 4, 26, 13, 25, (8, 9, 22, 13))
    im0 = Image.fromarray(arr0)
    bmp = ImageFont.truetype(r"C:\Windows\Fonts\simsun.ttc", 11)
    d = ImageDraw.Draw(im0)
    bb = d.textbbox((0, 0), "耐久", font=bmp)
    tw, th = bb[2] - bb[0], bb[3] - bb[1]
    d.text((15 - tw // 2 - bb[0], 19 - th // 2 - bb[1]), "耐久", font=bmp, fill=(22, 16, 10, 255))
    im0 = _patch_slot_center(im0, 76, 32, "装备", 14, 10)
    im0 = _patch_slot_center(im0, 180, 32, "卡片", 14, 10)
    out[0] = im0

    out[1] = _patch_slot_center(frames[1], 115, 31, "卡片", 14, 10)

    im10 = frames[10].copy()
    arr10 = np.array(im10)
    arr10[0:12, :] = 0
    im10 = Image.fromarray(arr10)
    d10 = ImageDraw.Draw(im10)
    bb10 = d10.textbbox((0, 0), "耐久", font=bmp)
    d10.text((17 - (bb10[2] - bb10[0]) // 2 - bb10[0], 6 - (bb10[3] - bb10[1]) // 2 - bb10[1]), "耐久", font=bmp, fill=(112, 206, 196, 255))
    out[10] = im10
    return out


def patch_enchanter_consumable(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    im0 = _patch_slot_center(frames[0], 76, 32, "装备", 13, 9)
    im0 = _patch_slot_center(im0, 180, 32, "卡片", 13, 9)
    out[0] = im0
    out[1] = _patch_slot_center(frames[1], 115, 31, "卡片", 13, 9)
    return out


def patch_expertshop_v5(raw: bytes) -> tuple[bytes, dict[int, Image.Image], dict[int, Image.Image]]:
    vs = v5_views(raw)
    before = {8: vs[8].image(), 9: vs[9].image()}
    GOLD_TOP = (255, 224, 130, 255)
    patches = {}

    bmp = ImageFont.truetype(r"C:\Windows\Fonts\simsun.ttc", 12)
    for fi, label in ((8, "附魔商店"), (9, "分解机")):
        arr = np.array(before[fi].copy())
        orig_arr = np.array(before[fi], dtype=np.float32)
        # Row-identical quantized magenta horizontal gradient for dramatic LZ77 savings (matches stock look!)
        end_x = 112 if fi == 8 else 116
        xs = np.arange(end_x, dtype=np.float32)
        w_curve = np.exp(-0.5 * ((xs - 70.0) / 28.0) ** 2)
        base_row = np.clip(
            np.array([32.0, 0.0, 56.0, 255.0])[None, :] * (1.0 - w_curve[:, None])
            + np.array([218.0, 0.0, 246.0, 255.0])[None, :] * w_curve[:, None],
            0, 255,
        )
        # Round to multiples of 8 for compact lossless repetition without visible banding
        base_row[:, :3] = np.round(base_row[:, :3] / 8.0) * 8.0
        base_row_u8 = base_row.astype(np.uint8)
        for y in range(2, arr.shape[0] - 2):
            if fi == 9:
                for x in range(end_x):
                    if x < 98:
                        arr[y, x] = base_row_u8[x]
                    else:
                        r, g, b, _ = orig_arr[y, x]
                        if (g > 20) or (r < 65) or (r > 180 and b < 120):
                            arr[y, x] = base_row_u8[x]
            else:
                arr[y, :end_x] = base_row_u8
        arr[:, :3] = orig_arr[:, :3].astype(np.uint8)
        im = Image.fromarray(arr)
        d = ImageDraw.Draw(im)
        bb = d.textbbox((0, 0), label, font=bmp)
        tw, th = bb[2] - bb[0], bb[3] - bb[1]
        tx, ty = 66 - tw // 2 - bb[0], 11 - th // 2 - bb[1]
        for dx, dy in ((-1, 0), (1, 0), (0, -1), (0, 1), (1, 1)):
            d.text((tx + dx, ty + dy), label, font=bmp, fill=(0, 0, 0, 255))
        d.text((tx, ty), label, font=bmp, fill=GOLD_TOP)
        patches[fi] = im

    nb, _st = repack_v5_in_place(raw, patches, img_name="expertshop.img")
    return nb, before, patches


def patch_guildrecruit(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    GOLD = (224, 198, 132, 255)
    BLUE = (146, 206, 255, 255)

    # f4: 266x170 — Korean banner "홍보하고 싶은 이야기를 적으세요." inside ribbon y=22..46, x=54..236
    arr = np.array(frames[4].copy())
    clean_bar_lerp_h(arr, 54, 236, 23, 46)
    im4 = Image.fromarray(arr)
    composite_centered(im4, render_text_ss("请输入公会招募宣传语。", FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1), 144, 34)
    out[4] = im4

    # f7..10: 33x25 dropdown buttons with Korean "가" on left side (x=4..18, y=5..20)
    for fi in (7, 8, 9, 10):
        arr = np.array(frames[fi].copy())
        bg = np.median(arr[6:19, 18:21].reshape(-1, 4), axis=0).astype(np.uint8)
        arr[5:20, 4:18] = bg
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss("文", FONT_REG, 10, (220, 212, 186, 255), (0, 0, 0, 180), 0), 11, 12)
        out[fi] = im

    # f20 (321x197) & f22 (321x222): small blue Korean title "길드 모집" at top center (y=2..16)
    for fi in (20, 22):
        arr = np.array(frames[fi].copy())
        clean_bar_horizontal(arr, 136, 186, 2, 16, 100, 125)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss("公会招募", FONT_BOLD, 9, BLUE, (0, 0, 0, 220), 1), 160, 8)
        out[fi] = im
    return out


def patch_buying(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    # f1: 142x20 transparent "Purchasing items."
    return {1: make_transparent_text(142, 20, "正在购买物品...", FONT_BOLD, 13, (238, 196, 98, 255), (0, 0, 0, 230), 1, "center")}


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--apply", action="store_true")
    args = parser.parse_args()
    results = {}

    for npk, img_key, fn, idxs, tag in (
        (NPK_ENCH, IMG_ENCH, patch_enchanter, [0, 1, 10], "4b_ench"),
        (NPK_ENCH_C, IMG_ENCH_C, patch_enchanter_consumable, [0, 1], "4b_ench_c"),
        (NPK_GUILD, IMG_GUILD, patch_guildrecruit, [4, 7, 8, 9, 10, 20, 22], "4b_guild"),
        (NPK_BUY, IMG_BUY, patch_buying, [1], "4b_buy"),
    ):
        bak = ensure_backup(npk)
        raw = read_member(bak, img_key)
        sp = atlas.split_img(raw)
        bef = {i: sp[i].image() for i in idxs}
        aft = fn(bef)
        nb, st = repack_v2_in_place(raw, aft, img_name=Path(img_key).name)
        save_compare(f"{tag}_{idxs[0]}", bef[idxs[0]], aft[idxs[0]])
        if args.apply:
            results[npk] = {"status": "installed", "sha256": install_npk_in_place(npk, bak, {img_key: nb}), "stats": st}
        else:
            results[npk] = {"status": "dry_run", "bytes": bak.stat().st_size, "stats": st}

    # v5 expertshop
    bak_e = ensure_backup(NPK_ESHOP)
    raw_e = read_member(bak_e, IMG_ESHOP)
    nb_e, bef_e, aft_e = patch_expertshop_v5(raw_e)
    for k in (8, 9):
        save_compare(f"4b_eshop_{k}", bef_e[k], aft_e[k])
    if args.apply:
        results[NPK_ESHOP] = {"status": "installed", "sha256": install_npk_in_place(NPK_ESHOP, bak_e, {IMG_ESHOP: nb_e}), "patched_frames": len(aft_e)}
    else:
        results[NPK_ESHOP] = {"status": "dry_run", "bytes": bak_e.stat().st_size, "patched_frames": len(aft_e)}

    print(json.dumps(results, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
