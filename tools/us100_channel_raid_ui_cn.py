# -*- coding: utf-8 -*-
"""Zero-blur pure-lossless Simplified Chinese UI localization for Server/Channel/Raid NPKs (Batch 4C).

Targets:
  9.  sprite_interface2_channel_channelselect_channelbase.NPK (v2: channelbase.img, channelbase2.img; kor untouched)
  10. sprite_interface2_channel_serverselect.NPK              (v2: serverselect.img f1, f2)
  11. sprite_interface2_channel_channelselect_raid.NPK        (v2: raidchannel.img, raidchannelslot.img; kor untouched)
  12. sprite_interface2_raid_channelselect.NPK                (v2: raid_channel.img f4, raid_channel_slot.img f0..11; effect untouched)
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
from us100_core_ui_common import (  # noqa: E402
    FONT_BOLD,
    FONT_REG,
    clean_bar_horizontal,
    clean_bar_vertical_edges,
    clean_box_solid,
    composite_centered,
    ensure_backup,
    install_npk_in_place,
    make_transparent_text,
    read_member,
    repack_v2_in_place,
    render_text_ss,
    save_compare,
    strip_low_alpha,
)

NPK_CHBASE = "sprite_interface2_channel_channelselect_channelbase.NPK"
NPK_SRV = "sprite_interface2_channel_serverselect.NPK"
NPK_CHRAID = "sprite_interface2_channel_channelselect_raid.NPK"
NPK_RCH = "sprite_interface2_raid_channelselect.NPK"

IMG_CHBASE1 = "sprite/interface2/channel/channelselect/channelbase/channelbase.img"
IMG_CHBASE2 = "sprite/interface2/channel/channelselect/channelbase/channelbase2.img"
IMG_SRV = "sprite/interface2/channel/serverselect/serverselect.img"
IMG_RCHAN = "sprite/interface2/channel/channelselect/raid/raidchannel.img"
IMG_RSLOT = "sprite/interface2/channel/channelselect/raid/raidchannelslot.img"
IMG_KR_RCH = "sprite/interface2/raid/channelselect/raid_channel.img"
IMG_KR_RSL = "sprite/interface2/raid/channelselect/raid_channel_slot.img"


def patch_channelbase(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    GOLD = (232, 198, 128, 255)
    return {
        9: make_transparent_text(67, 18, "秒后，", FONT_BOLD, 12, GOLD, (0, 0, 0, 230), 1, "center"),
        10: make_transparent_text(250, 19, "将自动移动至临时频道。", FONT_BOLD, 12, GOLD, (0, 0, 0, 230), 1, "center"),
        11: make_transparent_text(246, 19, "将自动移动至普通频道。", FONT_BOLD, 12, GOLD, (0, 0, 0, 230), 1, "center"),
    }


def patch_serverselect(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    # f1: 159x52 transparent "选择服务器 / 请选择要进入的服务器。" (compact 1px outline, zero AA noise)
    im1 = Image.new("RGBA", (159, 52), (0, 0, 0, 0))
    t1 = strip_low_alpha(render_text_ss("选择服务器", FONT_BOLD, 24, (242, 206, 134, 255), (56, 40, 20, 245), 1, ss=2), 28)
    bmp = ImageFont.truetype(r"C:\Windows\Fonts\simsun.ttc", 12)
    composite_centered(im1, t1, 79, 16)
    d1 = ImageDraw.Draw(im1)
    sub = "请选择要进入的服务器。"
    bb = d1.textbbox((0, 0), sub, font=bmp)
    sx, sy = 79 - (bb[2] - bb[0]) // 2 - bb[0], 41 - (bb[3] - bb[1]) // 2 - bb[1]
    d1.text((sx + 1, sy + 1), sub, font=bmp, fill=(32, 24, 12, 240))
    d1.text((sx, sy), sub, font=bmp, fill=(206, 180, 128, 255))

    # f2: 283x16 transparent "类型    服务器名称    角色"
    im2 = Image.new("RGBA", (283, 16), (0, 0, 0, 0))
    d2 = ImageDraw.Draw(im2)
    col = (182, 146, 94, 255)
    outline = (22, 14, 6, 245)
    for cx, lbl in ((16, "类型"), (130, "服务器名称"), (248, "角色")):
        b = d2.textbbox((0, 0), lbl, font=bmp)
        tx, ty = cx - (b[2] - b[0]) // 2 - b[0], 8 - (b[3] - b[1]) // 2 - b[1]
        for dx, dy in ((-1, 0), (1, 0), (0, -1), (0, 1)):
            d2.text((tx + dx, ty + dy), lbl, font=bmp, fill=outline)
        d2.text((tx, ty), lbl, font=bmp, fill=col)
    return {1: im1, 2: im2}


def patch_raidchannel(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    GOLD = (224, 180, 118, 255)
    RED = (255, 86, 28, 255)
    GRAY = (188, 188, 188, 255)

    for fi, txt in ((3, "宿命之意志"), (4, "宿命之意志"), (5, "不渝之咏"), (6, "不渝之咏")):
        arr = np.array(frames[fi].copy())
        # Keep icon on left (x=0..50), clear only text region (x=50..end)
        arr[:, 50:] = 0
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(txt, FONT_BOLD, 12, GOLD, (0, 0, 0, 245), 1), 88, 25)
        out[fi] = im

    # f8: 105x135 "Can't Enter / Not opened today." inside flat gray circle y=36..96
    arr8 = np.array(frames[8].copy())
    bg8 = np.median(arr8[14:26, 36:70].reshape(-1, 4), axis=0).astype(np.uint8)
    # Only replace text inside the solid gray circle (x=4..101, y=28..96) keeping circle alpha intact
    mask8 = arr8[28:96, 4:101, 3] > 200
    arr8[28:96, 4:101][mask8] = bg8
    im8 = Image.fromarray(arr8)
    composite_centered(im8, render_text_ss("无法入场", FONT_BOLD, 16, RED, (0, 0, 0, 245), 1), 52, 48)
    composite_centered(im8, render_text_ss("今日未开放", FONT_BOLD, 12, GRAY, (0, 0, 0, 245), 1), 52, 73)
    out[8] = im8

    # f10: 71x70 "Can't Enter" at bottom y=50..70
    arr10 = np.array(frames[10].copy())
    arr10[52:70, :] = 0
    im10 = Image.fromarray(arr10)
    composite_centered(im10, render_text_ss("无法入场", FONT_BOLD, 13, RED, (0, 0, 0, 245), 1), 35, 60)
    out[10] = im10
    return out


def patch_raidchannelslot(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    GOLD = (224, 188, 126, 255)

    # Vertical banner frames: f3 (Anton), f4 (Luke), f5 (Fiend War), f6 (Prey-Isys), f12 (Siroco), f15 (Ozma)
    vertical_specs = (
        (3, 120, 178, 78, "Lv.85\n安徒恩攻坚战", 11),
        (4, 130, 192, 78, "Lv.90\n卢克攻坚战", 11),
        (5, 168, 232, 90, "Lv.95\n超时空漩涡", 11),
        (6, 168, 232, 87, "Lv.95\n普雷·伊希斯", 11),
        (12, 168, 236, 87, "Lv.100\n希洛克攻坚战", 11),
        (15, 168, 236, 87, "Lv.100\n奥兹玛攻坚战", 11),
    )
    for fi, y0, y1, cx, txt, fsz in vertical_specs:
        arr = np.array(frames[fi].copy())
        # Preserve outer borders; clear only the inner dark text strip
        x0 = max(4, cx - 32)
        x1 = min(arr.shape[1] - 4, cx + 32)
        clean_bar_horizontal(arr, x0, x1, y0, y1, x0 - 2 if x0 > 4 else 4, x0)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(txt, FONT_BOLD, fsz, GOLD, (0, 0, 0, 240), 1), cx, (y0 + y1) // 2)
        out[fi] = im

    # Horizontal bar frames: f10 (Anton), f11 (Luke)
    for fi, txt in ((10, "Lv.85 安徒恩攻坚战"), (11, "Lv.90 卢克攻坚战")):
        arr = np.array(frames[fi].copy())
        clean_box_solid(arr, 78, 190, 14, 42, (100, 48, 180, 62))
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(txt, FONT_BOLD, 12, GOLD, (0, 0, 0, 240), 1), 132, 28)
        out[fi] = im

    # Larger card frames: f13 (Fiend War), f14 (Prey-Isys)
    for fi, txt in ((13, "Lv.95\n超时空漩涡攻坚战"), (14, "Lv.95\n普雷·伊希斯攻坚战")):
        arr = np.array(frames[fi].copy())
        clean_bar_horizontal(arr, 78, 198, 12, 56, 175, 196)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(txt, FONT_BOLD, 12, GOLD, (0, 0, 0, 240), 1), 134, 34)
        out[fi] = im

    return out


def patch_kr_raid_channel(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    # f4: 120x191 Korean "입장 불가 / 입장가능한 날이 아닙니다." inside dark area y=58..112
    arr = np.array(frames[4].copy())
    clean_bar_horizontal(arr, 12, 108, 54, 122, 4, 12)
    im = Image.fromarray(arr)
    composite_centered(im, render_text_ss("无法入场", FONT_BOLD, 14, (255, 86, 28, 255), (0, 0, 0, 245), 1), 60, 72)
    composite_centered(im, render_text_ss("今日未开放", FONT_REG, 11, (190, 190, 190, 255), (0, 0, 0, 240), 1), 60, 96)
    return {4: im}


def patch_kr_raid_slot(frames: dict[int, Image.Image]) -> dict[int, Image.Image]:
    out = {}
    GOLD = (224, 188, 126, 255)
    for fi in range(12):
        if fi <= 3:
            txt = "Lv.85\n安徒恩攻坚战"
        elif fi <= 7:
            txt = "Lv.90\n卢克攻坚战"
        else:
            txt = "Lv.95\n超时空漩涡"
        arr = np.array(frames[fi].copy())
        # Text band near bottom y=195..238, x=24..116
        clean_bar_horizontal(arr, 20, 120, 192, 238, 12, 20)
        im = Image.fromarray(arr)
        composite_centered(im, render_text_ss(txt, FONT_BOLD, 11, GOLD, (0, 0, 0, 240), 1), 70, 214)
        out[fi] = im
    return out


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--apply", action="store_true")
    args = parser.parse_args()
    results = {}

    # 9. channelbase (channelbase.img + channelbase2.img, leave kor.img untouched!)
    bak9 = ensure_backup(NPK_CHBASE)
    repl9, st9 = {}, {}
    for ik in (IMG_CHBASE1, IMG_CHBASE2):
        raw = read_member(bak9, ik)
        sp = atlas.split_img(raw)
        bef = {i: sp[i].image() for i in (9, 10, 11)}
        aft = patch_channelbase(bef)
        nb, st = repack_v2_in_place(raw, aft, img_name=Path(ik).name)
        repl9[ik] = nb
        st9[Path(ik).name] = st
        if ik == IMG_CHBASE1:
            save_compare("4c_chbase_10", bef[10], aft[10])
    results[NPK_CHBASE] = {"status": "installed" if args.apply else "dry_run",
                           "sha256": install_npk_in_place(NPK_CHBASE, bak9, repl9) if args.apply else None,
                           "stats": st9}

    # 10. serverselect
    bak10 = ensure_backup(NPK_SRV)
    raw10 = read_member(bak10, IMG_SRV)
    sp10 = atlas.split_img(raw10)
    bef10 = {1: sp10[1].image(), 2: sp10[2].image()}
    aft10 = patch_serverselect(bef10)
    nb10, st10 = repack_v2_in_place(raw10, aft10, img_name="serverselect.img")
    save_compare("4c_srvsel_1", bef10[1], aft10[1])
    save_compare("4c_srvsel_2", bef10[2], aft10[2])
    results[NPK_SRV] = {"status": "installed" if args.apply else "dry_run",
                        "sha256": install_npk_in_place(NPK_SRV, bak10, {IMG_SRV: nb10}) if args.apply else None,
                        "stats": st10}

    # 11. channelselect_raid (leave kor.img untouched!)
    bak11 = ensure_backup(NPK_CHRAID)
    raw_rc = read_member(bak11, IMG_RCHAN)
    sp_rc = atlas.split_img(raw_rc)
    bef_rc = {i: sp_rc[i].image() for i in (3, 4, 5, 6, 8, 10)}
    aft_rc = patch_raidchannel(bef_rc)
    nb_rc, st_rc = repack_v2_in_place(raw_rc, aft_rc, img_name="raidchannel.img")

    raw_rs = read_member(bak11, IMG_RSLOT)
    sp_rs = atlas.split_img(raw_rs)
    bef_rs = {i: sp_rs[i].image() for i in (3, 4, 5, 6, 10, 11, 12, 13, 14, 15)}
    aft_rs = patch_raidchannelslot(bef_rs)
    nb_rs, st_rs = repack_v2_in_place(raw_rs, aft_rs, img_name="raidchannelslot.img")
    save_compare("4c_rchan_8", bef_rc[8], aft_rc[8])
    save_compare("4c_rslot_10", bef_rs[10], aft_rs[10])
    save_compare("4c_rslot_13", bef_rs[13], aft_rs[13])
    results[NPK_CHRAID] = {"status": "installed" if args.apply else "dry_run",
                           "sha256": install_npk_in_place(NPK_CHRAID, bak11, {IMG_RCHAN: nb_rc, IMG_RSLOT: nb_rs}) if args.apply else None,
                           "stats": {"raidchannel.img": st_rc, "raidchannelslot.img": st_rs}}

    # 12. raid_channelselect (leave effect.img untouched!)
    bak12 = ensure_backup(NPK_RCH)
    raw_krc = read_member(bak12, IMG_KR_RCH)
    sp_krc = atlas.split_img(raw_krc)
    bef_krc = {4: sp_krc[4].image()}
    aft_krc = patch_kr_raid_channel(bef_krc)
    nb_krc, st_krc = repack_v2_in_place(raw_krc, aft_krc, img_name="raid_channel.img")

    raw_krs = read_member(bak12, IMG_KR_RSL)
    sp_krs = atlas.split_img(raw_krs)
    bef_krs = {i: sp_krs[i].image() for i in range(12)}
    aft_krs = patch_kr_raid_slot(bef_krs)
    nb_krs, st_krs = repack_v2_in_place(raw_krs, aft_krs, img_name="raid_channel_slot.img")
    save_compare("4c_kr_rchan_4", bef_krc[4], aft_krc[4])
    save_compare("4c_kr_rslot_0", bef_krs[0], aft_krs[0])
    results[NPK_RCH] = {"status": "installed" if args.apply else "dry_run",
                        "sha256": install_npk_in_place(NPK_RCH, bak12, {IMG_KR_RCH: nb_krc, IMG_KR_RSL: nb_krs}) if args.apply else None,
                        "stats": {"raid_channel.img": st_krc, "raid_channel_slot.img": st_krs}}

    print(json.dumps(results, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
