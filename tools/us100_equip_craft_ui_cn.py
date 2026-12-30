# -*- coding: utf-8 -*-
"""Zero-blur pure-lossless Simplified Chinese UI localization for Equipment Craft NPKs (Batch 4A).

Targets:
  1. sprite_interface2_itemtoolwindow_item_carving_succession.NPK (v2: carving, equipupgrade_season3, succession)
  2. sprite_interface2_itemtoolwindow_item_inherit.NPK             (v2: item_inherit)
  3. sprite_interface2_equipmenttexturechange.NPK                 (v5: material_change)
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import sys

import numpy as np
from PIL import Image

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
from PIL import ImageDraw, ImageFont

NPK_CARV = "sprite_interface2_itemtoolwindow_item_carving_succession.NPK"
NPK_INH = "sprite_interface2_itemtoolwindow_item_inherit.NPK"
NPK_MAT = "sprite_interface2_equipmenttexturechange.NPK"

IMG_CARV = "sprite/interface2/itemtoolwindow/item_carving_succession/carving.img"
IMG_EQUP = "sprite/interface2/itemtoolwindow/item_carving_succession/equipupgrade_season3.img"
IMG_SUCC = "sprite/interface2/itemtoolwindow/item_carving_succession/succession.img"
IMG_INH = "sprite/interface2/itemtoolwindow/item_inherit/item_inherit.img"
IMG_MAT = "sprite/interface2/equipmenttexturechange/material_change.img"


def patch_carving(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    GOLD = (224, 198, 152, 255)
    DIM = (158, 154, 146, 255)
    CREAM = (232, 224, 204, 255)

    arr = np.array(frames[0].copy())
    for y0, y1, label in ((13, 28, "铭刻装备"), (127, 142, "选择铭刻属性"), (324, 339, "铭刻后数值"), (430, 445, "所需材料")):
        clean_bar_horizontal(arr, 115, 327, y0, y1, 20, 60)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(label, FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1), 221, (y0 + y1) // 2)
        arr = np.array(im)
    out[0] = Image.fromarray(arr)

    for idx, label, col in ((3, "强化", (255, 214, 130, 255)), (4, "增幅", (236, 176, 255, 255)), (5, "锻造", (166, 222, 255, 255))):
        arr = np.array(frames[idx].copy())
        clean_bar_horizontal(arr, 8, 91, 5, 27, 2, 7)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(label, FONT_BOLD, 13, col, (0, 0, 0, 240), 1), 49, 16)
        out[idx] = im

    arr = np.array(frames[7].copy())
    for y0, y1, label in ((11, 26, "材料装备"), (123, 138, "铭刻数值"), (232, 247, "获得装备")):
        clean_bar_horizontal(arr, 56, 208, y0, y1, 14, 42)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(label, FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1), 132, (y0 + y1) // 2)
        arr = np.array(im)
    out[7] = Image.fromarray(arr)

    arr = np.array(frames[8].copy())
    clean_bar_horizontal(arr, 118, 290, 18, 42, 40, 80)
    im = Image.fromarray(arr)
    composite_centered(im, render_text_ss("铭刻完成", FONT_BOLD, 14, CREAM, (0, 0, 0, 230), 1), 204, 30)
    out[8] = im

    out[11] = make_transparent_text(429, 17, "可将打造属性铭刻至更高品级的装备。", FONT_REG, 12, DIM, (0, 0, 0, 200), 0, "left")
    out[12] = make_transparent_text(346, 17, "选择属性可预览铭刻后的数值。", FONT_REG, 12, DIM, (0, 0, 0, 200), 0, "left")
    out[17] = make_transparent_text(278, 18, "无强化 / 增幅 / 锻造属性", FONT_REG, 12, DIM, (0, 0, 0, 200), 0, "center")
    for idx in (19, 20, 21):
        out[idx] = make_transparent_text(39, 10, "变更", FONT_REG, 9, CREAM, (0, 0, 0, 220), 0, "center")

    arr = np.array(frames[18].copy())
    for y0, y1, label in ((14, 29, "铭刻装备"), (128, 143, "选择铭刻属性"), (324, 339, "铭刻后数值")):
        clean_bar_horizontal(arr, 115, 327, y0, y1, 20, 60)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(label, FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1), 221, (y0 + y1) // 2)
        arr = np.array(im)
    clean_bar_horizontal(arr, 30, 195, 429, 444, 12, 28)
    clean_bar_horizontal(arr, 245, 415, 429, 444, 416, 432)
    im = Image.fromarray(arr)
    composite_centered(im, render_text_ss("所需材料", FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1), 112, 436)
    composite_centered(im, render_text_ss("额外材料", FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1), 330, 436)
    out[18] = im
    return out


def patch_equipupgrade(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    GOLD = (224, 198, 152, 255)
    DIM = (158, 154, 146, 255)
    CREAM = (232, 224, 204, 255)

    arr = np.array(frames[0].copy())
    for y0, y1, label in ((13, 28, "升级装备"), (127, 142, "选择升级属性"), (324, 339, "升级后数值"), (429, 444, "所需材料")):
        clean_bar_horizontal(arr, 138, 304, y0, y1, 28, 72)
        im = Image.fromarray(arr)
        composite_centered(im, strip_low_alpha(render_text_ss(label, FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1, ss=2), 24), 221, (y0 + y1) // 2)
        arr = np.array(im)
    out[0] = Image.fromarray(arr)

    for idx, label, col in ((3, "强化", (255, 214, 130, 255)), (4, "增幅", (236, 176, 255, 255)), (5, "锻造", (166, 222, 255, 255))):
        arr = np.array(frames[idx].copy())
        clean_bar_horizontal(arr, 8, 91, 5, 27, 2, 7)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(label, FONT_BOLD, 13, col, (0, 0, 0, 240), 1), 49, 16)
        out[idx] = im

    arr = np.array(frames[7].copy())
    for y0, y1, label in ((12, 27, "所需装备"), (122, 137, "升级后数值"), (232, 247, "获得装备")):
        clean_bar_horizontal(arr, 56, 208, y0, y1, 14, 42)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(label, FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1), 132, (y0 + y1) // 2)
        arr = np.array(im)
    out[7] = Image.fromarray(arr)

    arr = np.array(frames[8].copy())
    clean_bar_horizontal(arr, 118, 290, 18, 42, 40, 80)
    im = Image.fromarray(arr)
    composite_centered(im, render_text_ss("升级完成", FONT_BOLD, 14, CREAM, (0, 0, 0, 230), 1), 204, 30)
    out[8] = im

    def _crisp_bmp(w: int, h: int, text: str, col: tuple[int, int, int, int], align: str = "left") -> Image.Image:
        bmp = ImageFont.truetype(r"C:\Windows\Fonts\simsun.ttc", 12)
        im = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        d = ImageDraw.Draw(im)
        lines = text.split("\n")
        lh = 15
        total_h = lh * len(lines)
        y0 = max(0, (h - total_h) // 2)
        for li, ln in enumerate(lines):
            bb = d.textbbox((0, 0), ln, font=bmp)
            lw = bb[2] - bb[0]
            x = 2 if align == "left" else (w - lw) // 2 - bb[0]
            y = y0 + li * lh - bb[1]
            d.text((x + 1, y + 1), ln, font=bmp, fill=(0, 0, 0, 220))
            d.text((x, y), ln, font=bmp, fill=col)
        return im

    out[11] = _crisp_bmp(342, 44, "消耗暗魂水晶可将超界史诗防具、\n普雷首饰与特殊装备升级强化。", DIM, "left")
    out[12] = _crisp_bmp(356, 17, "选择属性可预览升级后的数值。", DIM, "left")
    out[17] = _crisp_bmp(216, 18, "无强化 / 增幅属性", DIM, "center")
    return out


def patch_succession(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    GOLD = (224, 198, 152, 255)
    DIM = (158, 154, 146, 255)
    CREAM = (232, 224, 204, 255)

    for fi, bars in (
        (0, ((13, 28, "继承装备"), (127, 142, "目标装备"), (322, 337, "所需材料"))),
        (3, ((14, 29, "继承装备"), (127, 142, "目标装备"), (322, 337, "所需材料"))),
    ):
        arr = np.array(frames[fi].copy())
        for y0, y1, label in bars:
            clean_bar_horizontal(arr, 115, 327, y0, y1, 20, 60)
            im = Image.fromarray(arr)
            composite_centered(im, render_text_ss(label, FONT_BOLD, 12, GOLD, (0, 0, 0, 220), 1), 221, (y0 + y1) // 2)
            arr = np.array(im)
        out[fi] = Image.fromarray(arr)

    arr = np.array(frames[1].copy())
    clean_bar_horizontal(arr, 118, 290, 18, 42, 40, 80)
    im = Image.fromarray(arr)
    composite_centered(im, render_text_ss("继承完成", FONT_BOLD, 14, CREAM, (0, 0, 0, 230), 1), 204, 30)
    out[1] = im

    out[2] = make_transparent_text(440, 47, "将打造属性继承至同等级其他装备\n（含强化 / 锻造 / 增幅 / 附魔等级）。", FONT_REG, 12, DIM, (0, 0, 0, 200), 0, "left")
    for idx in (4, 5, 6):
        out[idx] = make_transparent_text(39, 10, "变更", FONT_REG, 9, CREAM, (0, 0, 0, 220), 0, "center")
    return out


def patch_inherit(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    WHITE = (232, 240, 248, 255)
    CYAN = (140, 228, 255, 255)
    WARN = (242, 112, 82, 255)

    arr = np.array(frames[0].copy())
    for x0, x1, y0, y1, label, sx0, sx1 in (
        (106, 305, 7, 25, "时间之力解锁目标", 36, 80),
        (132, 278, 116, 134, "选择转移属性", 40, 80),
        (138, 272, 329, 347, "所需材料", 40, 80),
    ):
        clean_bar_horizontal(arr, x0, x1, y0, y1, sx0, sx1)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(label, FONT_BOLD, 12, WHITE, (0, 12, 28, 230), 1), 205, (y0 + y1) // 2)
        arr = np.array(im)
    out[0] = Image.fromarray(arr)

    arr = np.array(frames[3].copy())
    for y0, y1, label in ((6, 22, "所需装备"), (112, 128, "转移属性"), (205, 221, "获得装备")):
        clean_bar_horizontal(arr, 72, 194, y0, y1, 20, 56)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(label, FONT_BOLD, 11, WHITE, (0, 12, 28, 230), 1), 132, (y0 + y1) // 2)
        arr = np.array(im)
    clean_bar_lerp_h(arr, 18, 247, 278, 324)
    im = Image.fromarray(arr)
    composite_centered(im, render_text_ss("是否解锁时间之力？", FONT_BOLD, 11, CYAN, (0, 12, 28, 220), 1), 132, 288)
    composite_centered(im, render_text_ss("！执行后将消耗材料且无法复原", FONT_REG, 10, WARN, (0, 0, 0, 220), 1), 132, 309)
    out[3] = im

    arr = np.array(frames[4].copy())
    # Erase only bright white/cyan letter pixels inside tight text bbox (y=12..40, x=88..310)
    sub = arr[12:40, 88:310].astype(np.float32)
    lum = 0.299 * sub[:, :, 0] + 0.587 * sub[:, :, 1] + 0.114 * sub[:, :, 2]
    # Reconstruct dark blue starry background smoothly across rows only where text glow sits
    clean_bar_lerp_h(arr, 88, 310, 12, 40)
    # Soften blend on left/right 12px edges so zero vertical seam appears
    orig4 = np.array(frames[4], dtype=np.float32)
    for k in range(12):
        a = k / 12.0
        arr[12:40, 88 + k] = np.clip(orig4[12:40, 88 + k] * (1 - a) + arr[12:40, 88 + k].astype(np.float32) * a, 0, 255).astype(np.uint8)
        arr[12:40, 309 - k] = np.clip(orig4[12:40, 309 - k] * (1 - a) + arr[12:40, 309 - k].astype(np.float32) * a, 0, 255).astype(np.uint8)
    im = Image.fromarray(arr)
    composite_centered(im, render_text_ss("已解锁时间之力", FONT_BOLD, 17, (238, 248, 255, 255), (30, 150, 255, 210), 2), 198, 27)
    out[4] = im
    return out


def patch_material_change(raw: bytes) -> tuple[bytes, dict[int, Image.Image], dict[int, Image.Image]]:
    vs = v5_views(raw)
    before = {i: vs[i].image() for i in (0, 1, 2, 3, 4, 12, 22)}
    GOLD = (242, 206, 118, 255)
    CREAM = (232, 224, 200, 255)
    BLUE = (186, 222, 255, 255)
    GRAY = (176, 176, 176, 255)
    patches = {}

    arr = np.array(before[0].copy())
    clean_bar_horizontal(arr, 86, 252, 3, 21, 16, 60)
    clean_bar_horizontal(arr, 96, 242, 110, 130, 50, 86)
    im = Image.fromarray(arr)
    composite_centered(im, render_text_ss("目标装备", FONT_BOLD, 13, GOLD, (0, 0, 0, 230), 1), 168, 12)
    composite_centered(im, render_text_ss("所需材料", FONT_BOLD, 12, GOLD, (0, 0, 0, 230), 1), 168, 120)
    patches[0] = im

    bmp_font = ImageFont.truetype(r"C:\Windows\Fonts\simsun.ttc", 12)
    for fi, col in ((1, BLUE), (2, (230, 246, 255, 255)), (3, (150, 198, 240, 255)), (4, GRAY)):
        arr = np.array(before[fi].copy())
        # Fill button interior cleanly with flat row median for high zlib compressibility (zero blur)
        clean_box_solid(arr, 5, 63, 5, 21, (4, 6, 9, 20))
        im = Image.fromarray(arr)
        d = ImageDraw.Draw(im)
        label = "材质转换"
        bb = d.textbbox((0, 0), label, font=bmp_font)
        tw, th = bb[2] - bb[0], bb[3] - bb[1]
        tx = (im.width - tw) // 2 - bb[0]
        ty = (im.height - th) // 2 - bb[1]
        d.text((tx + 1, ty + 1), label, font=bmp_font, fill=(0, 0, 0, 220))
        d.text((tx, ty), label, font=bmp_font, fill=col)
        patches[fi] = im

    arr = np.array(before[12].copy())
    clean_bar_horizontal(arr, 34, 170, 9, 32, 4, 24)
    clean_bar_horizontal(arr, 30, 174, 86, 102, 14, 28)
    im = Image.fromarray(arr)
    composite_centered(im, strip_low_alpha(render_text_ss("材质转换完成", FONT_BOLD, 14, GOLD, (0, 0, 0, 230), 1, ss=2), 24), 101, 21)
    composite_centered(im, strip_low_alpha(render_text_ss("材质转换结果", FONT_REG, 11, CREAM, (0, 0, 0, 220), 0, ss=2), 24), 101, 94)
    patches[12] = im

    arr = np.array(before[22].copy())
    clean_bar_horizontal(arr, 20, 112, 41, 56, 4, 18)
    clean_bar_horizontal(arr, 150, 244, 41, 56, 246, 259)
    im = Image.fromarray(arr)
    composite_centered(im, strip_low_alpha(render_text_ss("转换前", FONT_REG, 11, CREAM, (0, 0, 0, 220), 0, ss=2), 24), 65, 48)
    composite_centered(im, strip_low_alpha(render_text_ss("转换后", FONT_REG, 11, CREAM, (0, 0, 0, 220), 0, ss=2), 24), 196, 48)
    patches[22] = im

    nb, _st = repack_v5_in_place(raw, patches, img_name="material_change.img")
    return nb, before, patches


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--apply", action="store_true")
    args = parser.parse_args()
    results = {}

    # 1. carving_succession
    bak1 = ensure_backup(NPK_CARV)
    repl1, st1 = {}, {}
    for img_key, fn, idxs in (
        (IMG_CARV, patch_carving, [0, 3, 4, 5, 7, 8, 11, 12, 17, 18, 19, 20, 21]),
        (IMG_EQUP, patch_equipupgrade, [0, 3, 4, 5, 7, 8, 11, 12, 17]),
        (IMG_SUCC, patch_succession, [0, 1, 2, 3, 4, 5, 6]),
    ):
        raw = read_member(bak1, img_key)
        sp = atlas.split_img(raw)
        bef = {i: sp[i].image() for i in idxs}
        aft = fn(bef)
        nb, st = repack_v2_in_place(raw, aft, img_name=Path(img_key).name)
        repl1[img_key] = nb
        st1[Path(img_key).name] = st
        save_compare(f"4a_{Path(img_key).stem}_{idxs[0]}", bef[idxs[0]], aft[idxs[0]])
        if 8 in aft:
            save_compare(f"4a_{Path(img_key).stem}_8", bef[8], aft[8])
    if args.apply:
        results[NPK_CARV] = {"status": "installed", "sha256": install_npk_in_place(NPK_CARV, bak1, repl1), "stats": st1}
    else:
        results[NPK_CARV] = {"status": "dry_run", "bytes": bak1.stat().st_size, "stats": st1}

    # 2. item_inherit
    bak2 = ensure_backup(NPK_INH)
    raw2 = read_member(bak2, IMG_INH)
    sp2 = atlas.split_img(raw2)
    bef2 = {i: sp2[i].image() for i in (0, 3, 4)}
    aft2 = patch_inherit(bef2)
    nb2, st2 = repack_v2_in_place(raw2, aft2, img_name="item_inherit.img")
    for k in (0, 3, 4):
        save_compare(f"4a_inherit_{k}", bef2[k], aft2[k])
    if args.apply:
        results[NPK_INH] = {"status": "installed", "sha256": install_npk_in_place(NPK_INH, bak2, {IMG_INH: nb2}), "stats": st2}
    else:
        results[NPK_INH] = {"status": "dry_run", "bytes": bak2.stat().st_size, "stats": st2}

    # 3. material_change (v5)
    bak3 = ensure_backup(NPK_MAT)
    raw3 = read_member(bak3, IMG_MAT)
    nb3, bef3, aft3 = patch_material_change(raw3)
    for k in (0, 1, 12, 22):
        save_compare(f"4a_mat_{k}", bef3[k], aft3[k])
    if args.apply:
        results[NPK_MAT] = {"status": "installed", "sha256": install_npk_in_place(NPK_MAT, bak3, {IMG_MAT: nb3}), "patched_frames": len(aft3)}
    else:
        results[NPK_MAT] = {"status": "dry_run", "bytes": bak3.stat().st_size, "patched_frames": len(aft3)}

    print(json.dumps(results, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
