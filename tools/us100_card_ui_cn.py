# -*- coding: utf-8 -*-
"""Lossless in-place Simplified Chinese localization for US100 card UI NPKs (5 NPKs).

Targets:
  1. sprite_interface2_itemtoolwindow_windows4_card_farming_effect.NPK (card_farming_effect.img, v2)
  2. sprite_interface2_raid_luke_luke_monstertarot.NPK                 (monster_tarot.img, v2)
  3. sprite_interface2_gcontents_200114_mobmockbattle_monstercard_large.NPK (monstercard_large.img, v2)
  4. sprite_interface_monstercard.NPK                                  (cut_cardimage.img, v2; other 7 untouched)
  5. sprite_interface2_cardfair.NPK                                    (cardfair.img, v5)
"""
from __future__ import annotations

from pathlib import Path
import shutil
import struct
import sys

import numpy as np
from PIL import Image, ImageDraw, ImageFont

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
import us100_dungeon_l10n_common as C  # noqa: E402

BACKUP_DIR = C.ROOT / "runtime" / "card-l10n-backup"
PREVIEW_DIR = C.ROOT / "runtime" / "card-l10n-preview"


def _ensure_backup(npk_name: str) -> Path:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak = BACKUP_DIR / npk_name
    live = C.US100_PACKS / npk_name
    if not bak.exists():
        shutil.copy2(live, bak)
    return bak


def _install_strict(npk_name: str, member_blobs: dict[str, bytes]) -> str:
    bak = _ensure_backup(npk_name)
    src_bytes = bak.read_bytes()
    bak_idx = atlas.index(bak)
    norm = {}
    for k, v in member_blobs.items():
        lk = k.casefold()
        exp_sz = bak_idx[lk][1]
        if len(v) != exp_sz:
            raise AssertionError(f"{npk_name} :: {k}: size {len(v)} != expected {exp_sz}")
        C._verify_any_img_blob(v, f"{npk_name}::{k}")
        norm[lk] = v
    live = C.US100_PACKS / npk_name
    live_bytes = live.read_bytes()
    assert len(live_bytes) == len(src_bytes)
    assert atlas.index(live) == bak_idx
    out = C._replace_npk_members_in_place(live_bytes, norm)
    assert len(out) == len(src_bytes)
    assert C.verify_npk_header_sha256(out)
    tmp = C.US100_PACKS / f".{npk_name}.tmp"
    tmp.write_bytes(out)
    try:
        assert atlas.index(tmp) == bak_idx
        tmp.replace(live)
    except PermissionError:
        if tmp.exists():
            tmp.unlink()
        raise
    return C.sha256_file(live)


def _save_preview(name: str, before_ims, after_ims, *, cols=3, cell_w=200, cell_h=240, limit=6) -> None:
    PREVIEW_DIR.mkdir(parents=True, exist_ok=True)
    n = min(limit, max(len(before_ims), len(after_ims)))
    rows = (n + cols - 1) // cols
    gap = 12
    gw, gh = cols * cell_w, rows * cell_h
    canvas = Image.new("RGBA", (gw * 2 + gap, gh + 20), (18, 20, 26, 255))
    d = ImageDraw.Draw(canvas)
    d.text((6, 3), f"BEFORE: {name}", fill=(255, 190, 120, 255))
    d.text((gw + gap + 6, 3), f"AFTER: {name}", fill=(120, 255, 160, 255))
    for i in range(n):
        cx = (i % cols) * cell_w
        cy = 20 + (i // cols) * cell_h
        for off, arr in ((0, before_ims), (gw + gap, after_ims)):
            im = arr[i] if i < len(arr) else None
            if im is None:
                continue
            sc = min(cell_w / im.width, cell_h / im.height, 1.0)
            im2 = im if sc >= 1.0 else im.resize((max(1, int(im.width * sc)), max(1, int(im.height * sc))), Image.Resampling.LANCZOS)
            canvas.alpha_composite(im2, (off + cx + (cell_w - im2.width) // 2, cy + (cell_h - im2.height) // 2))
    canvas.save(PREVIEW_DIR / f"{name}.png")


def _clean_box_row_median(arr: np.ndarray, x0: int, x1: int, y0: int, y1: int, sx0: int, sx1: int) -> None:
    for y in range(y0, y1):
        med = np.median(arr[y, sx0:sx1], axis=0).astype(np.uint8)
        arr[y, x0:x1] = med


def _clean_box_lerp_h(arr: np.ndarray, x0: int, x1: int, y0: int, y1: int) -> None:
    for y in range(y0, y1):
        lp = arr[y, x0 - 1].astype(np.float32)
        rp = arr[y, x1].astype(np.float32)
        t = np.linspace(0.0, 1.0, x1 - x0, dtype=np.float32)[:, None]
        arr[y, x0:x1] = np.clip(lp * (1.0 - t) + rp * t, 0, 255).astype(np.uint8)


def _draw_ss_fit(dst: Image.Image, text: str, cx: int, cy: int, max_w: int, max_h: int, size: int, fill, stroke_fill=(0, 0, 0, 240), stroke_w: int = 1, bold: bool = True) -> None:
    font = C.FONT_BOLD if bold else C.FONT_REG
    txt = C.render_text_ss(text, font, size, fill, stroke_fill=stroke_fill, stroke_w=stroke_w, ss=3)
    if txt.width > max_w:
        sc = max_w / txt.width
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    if txt.height > max_h:
        sc = max_h / txt.height
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    C.composite_centered(dst, txt, cx, cy)


def fix_card_farming_effect() -> None:
    npk = "sprite_interface2_itemtoolwindow_windows4_card_farming_effect.NPK"
    k = "sprite/interface2/itemtoolwindow/windows4/card_farming_effect/card_farming_effect.img"
    d0 = C.read_member(C.US100_PACKS / npk, k)
    dc = C.read_member(C.CN115_PACKS / npk, k)
    _, f0 = C.parse_v2_raw(d0)
    hc, fc = C.parse_v2_raw(dc)
    assert len(f0) == len(fc)
    blob, mode = C.pack_v2_in_place(hc, fc, len(d0), allow_lsb_quant=False)
    sha = _install_strict(npk, {k: blob})
    _, fa = C.parse_v2_raw(blob)
    _save_preview(
        "card_farming_effect",
        [C.decode_v2_frame(f0[i], f0) for i in (2, 3, 4, 5)],
        [C.decode_v2_frame(fa[i], fa) for i in (2, 3, 4, 5)],
        cols=2, cell_w=220, cell_h=240, limit=4,
    )
    print(f"[{npk}] mode={mode} sha256={sha[:16]}")


def fix_luke_monstertarot() -> None:
    npk = "sprite_interface2_raid_luke_luke_monstertarot.NPK"
    k = "sprite/interface2/raid/luke/luke_monstertarot/monster_tarot.img"
    d0 = C.read_member(C.US100_PACKS / npk, k)
    dc = C.read_member(C.CN115_PACKS / npk, k)
    _, f0 = C.parse_v2_raw(d0)
    hc, fc = C.parse_v2_raw(dc)
    assert len(f0) == len(fc)
    blob, mode = C.pack_v2_in_place(hc, fc, len(d0), allow_lsb_quant=False)
    sha = _install_strict(npk, {k: blob})
    _, fa = C.parse_v2_raw(blob)
    idxs = [0, 9, 10, 11, 12, 13]
    _save_preview(
        "luke_monstertarot",
        [C.decode_v2_frame(f0[i], f0) for i in idxs],
        [C.decode_v2_frame(fa[i], fa) for i in idxs],
        cols=3, cell_w=150, cell_h=240, limit=6,
    )
    print(f"[{npk}] mode={mode} sha256={sha[:16]}")


def fix_mobmockbattle_large() -> None:
    npk = "sprite_interface2_gcontents_200114_mobmockbattle_monstercard_large.NPK"
    p0 = C.US100_PACKS / npk
    pc = C.CN115_PACKS / npk
    k = sorted(atlas.index(p0))[0]
    d0 = C.read_member(p0, k)
    dc = C.read_member(pc, k)
    h0, f0 = C.parse_v2_raw(d0)
    hc, fc = C.parse_v2_raw(dc)
    assert len(f0) == 44 and len(fc) == 42

    # Reference Chinese stat label crop from 115CN[0] (verified diff bbox x=40..94, y=154..207)
    cn_stat_crop = C.decode_v2_frame(fc[0], fc).crop((36, 152, 100, 209))

    new_fs = list(fc)
    for fi in (42, 43):
        im_orig = C.decode_v2_frame(f0[fi], f0).copy()
        im_orig.paste(cn_stat_crop, (36, 152))
        orig_m = f0[fi]
        new_fs.append(C.make_v2_frame_from_image(im_orig, kind=16, ox=orig_m[5], oy=orig_m[6], cw=orig_m[7], ch=orig_m[8], level=9))

    use_h = h0[:28] + struct.pack("<I", len(new_fs))
    blob, mode = C.pack_v2_in_place(use_h, new_fs, len(d0), allow_lsb_quant=True, max_quant=4, zopfli_iters=15)
    sha = _install_strict(npk, {k: blob})
    _, fa = C.parse_v2_raw(blob)
    idxs = [0, 1, 2, 40, 42, 43]
    _save_preview(
        "mobmockbattle_large",
        [C.decode_v2_frame(f0[i], f0) for i in idxs],
        [C.decode_v2_frame(fa[i], fa) for i in idxs],
        cols=3, cell_w=160, cell_h=224, limit=6,
    )
    print(f"[{npk}] mode={mode} sha256={sha[:16]}")


def fix_cut_cardimage() -> None:
    npk = "sprite_interface_monstercard.NPK"
    k = "sprite/interface/monstercard/cut_cardimage.img"
    d0 = C.read_member(C.US100_PACKS / npk, k)
    h0, f0 = C.parse_v2_raw(d0)
    assert len(f0) == 5

    # Exact rarity colors matching the original Korean frames
    colors = [
        ((255, 204, 108, 255), (48, 20, 4, 245)),   # f0 Unique/Legendary orange-gold
        ((255, 138, 245, 255), (48, 8, 48, 245)),   # f1 Pink/Artifact
        ((212, 165, 255, 255), (28, 10, 52, 245)),  # f2 Rare purple
        ((155, 224, 255, 255), (8, 32, 48, 245)),   # f3 Uncommon blue
        ((232, 232, 232, 255), (12, 12, 12, 245)),  # f4 Common white
    ]
    new_fs = []
    before_ims, after_ims = [], []
    for i, f in enumerate(f0):
        im = C.decode_v2_frame(f, f0).copy()
        before_ims.append(im.crop((0, 0, 204, 42)))
        arr = np.array(im, dtype=np.uint8).copy()
        # Clean Korean text strictly inside top pill bar (y=18..31, preserving white bevels y=15/32,
        # left level circle x<45, and right gem/flame x>=164 on f0 or x>=170 on f1..f4)
        x_end = 164 if i == 0 else 170
        _clean_box_row_median(arr, 45, x_end, 18, 31, 45, 50)
        out = Image.fromarray(arr, "RGBA")
        fill, stroke = colors[i]
        # Render crisp Chinese title centered in the pill interior (x=45..170 -> cx=108, cy=24)
        _draw_ss_fit(out, "光之城主赛格哈特", 108, 24, max_w=118, max_h=13, size=11, fill=fill, stroke_fill=stroke, stroke_w=1, bold=True)
        after_ims.append(out.crop((0, 0, 204, 42)))
        new_fs.append(C.make_v2_frame_from_image(out, kind=16, ox=f[5], oy=f[6], cw=f[7], ch=f[8], level=9))

    blob, mode = C.pack_v2_in_place(h0, new_fs, len(d0), allow_lsb_quant=True, max_quant=4, zopfli_iters=15)
    sha = _install_strict(npk, {k: blob})
    _save_preview("cut_cardimage", before_ims, after_ims, cols=1, cell_w=204, cell_h=42, limit=5)
    print(f"[{npk} :: cut_cardimage.img] mode={mode} sha256={sha[:16]}")


def _patch_cardfair_frame(fi: int, im: Image.Image) -> Image.Image:
    w, h = im.size
    arr = np.array(im.convert("RGBA"), dtype=np.uint8).copy()

    if fi == 15:  # REMAINING CHANCE header on parchment card (299x343)
        # Clean text at top y=12..34, x=55..245 by sampling clean parchment strip y=36..44
        for y in range(10, 34):
            # Preserve parchment left-right gradient by blending left(x=48) & right(x=252)
            lp = arr[y, 48].astype(np.float32)
            rp = arr[y, 252].astype(np.float32)
            t = np.linspace(0.0, 1.0, 252 - 48, dtype=np.float32)[:, None]
            arr[y, 48:252] = np.clip(lp * (1.0 - t) + rp * t, 0, 255).astype(np.uint8)
        out = Image.fromarray(arr, "RGBA")
        _draw_ss_fit(out, "剩余机会", w // 2, 22, 160, 20, 16, (255, 224, 120, 255), (65, 32, 8, 240), 1)
        return out

    if fi in (16, 17, 18):  # 298x58 transparent status banners
        msg = {
            16: "游戏次数不足，无法开始。",
            17: "今日游戏次数已全部用完。",
            18: "Lv.20及以上方可参与翻牌活动。",
        }[fi]
        out = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        _draw_ss_fit(out, msg, w // 2, h // 2, w - 16, h - 10, 16, (255, 242, 225, 255), (90, 16, 16, 240) if fi == 18 else (24, 24, 28, 240), 1)
        return out

    if fi in (19, 20, 21):  # START button (blue/hover/disabled)
        # Wipe center text inside blue/gray bevel button
        pad_x = 22 if fi != 20 else 20
        pad_y = 18 if fi != 20 else 16
        _clean_box_lerp_h(arr, pad_x, w - pad_x, pad_y, h - pad_y)
        out = Image.fromarray(arr, "RGBA")
        fill = (240, 240, 240, 255) if fi == 21 else (255, 255, 255, 255)
        stroke = (50, 50, 55, 245) if fi == 21 else (12, 48, 96, 245)
        _draw_ss_fit(out, "开始", w // 2, h // 2, w - 48, h - 30, 22, fill, stroke, 2)
        return out

    if fi == 22:  # 183x91 credit rules transparent panel (keep top/bottom gold flourishes!)
        out = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        # Preserve top flourish y=0..10 and bottom flourish y=66..78
        top_f = im.crop((0, 0, w, 10))
        bot_f = im.crop((0, 66, w, 78))
        out.alpha_composite(top_f, (0, 0))
        out.alpha_composite(bot_f, (0, 66))
        _draw_ss_fit(out, "每日登录获1次机会\n通关推荐地下城3次\n额外获1次 (上限8次)", w // 2, 38, w - 12, 54, 12, (255, 214, 72, 255), (38, 22, 4, 240), 1)
        _draw_ss_fit(out, "每日 09:00 (UTC) 重置次数", w // 2, 84, w - 8, 12, 10, (195, 195, 195, 255), (0, 0, 0, 220), 0, bold=False)
        return out

    if fi == 23:  # 190x244 Reward tab panel
        # Tabs: CHANCE (x=10..86, y=8..26), REWARD (x=104..180, y=8..26)
        _clean_box_lerp_h(arr, 14, 82, 8, 26)
        _clean_box_lerp_h(arr, 108, 176, 8, 26)
        # Header: MATCH THE PAIRS FOR REWARD (x=6..184, y=31..46)
        _clean_box_lerp_h(arr, 6, 184, 31, 46)
        # CLEAR GIFT bar (x=10..180, y=99..114)
        _clean_box_lerp_h(arr, 10, 180, 99, 114)
        # Clear small white/gray text right of icon box (x=62..182, y=54..92) and above bottom slots (x=10..180, y=166..196)
        arr[52:93, 62:184] = 0
        arr[166:196, 10:180] = 0
        out = Image.fromarray(arr, "RGBA")
        _draw_ss_fit(out, "机会", 48, 16, 62, 16, 13, (220, 195, 150, 255), (75, 50, 35, 200), 1)
        _draw_ss_fit(out, "奖励", 142, 16, 62, 16, 13, (255, 200, 45, 255), (65, 18, 4, 240), 1)
        _draw_ss_fit(out, "配对成功即可获得奖励", 95, 38, 170, 14, 12, (255, 196, 48, 255), (58, 10, 4, 240), 1)
        _draw_ss_fit(out, "配齐所有卡片即可获得\n通关奖励。", 122, 72, 116, 36, 11, (235, 235, 235, 255), (0, 0, 0, 230), 1, bold=False)
        _draw_ss_fit(out, "通关奖励", 95, 106, 140, 14, 12, (255, 196, 48, 255), (58, 10, 4, 240), 1)
        _draw_ss_fit(out, "每次配对成功可随机获得\n以下奖励之一。", 95, 181, 164, 28, 11, (235, 235, 235, 255), (0, 0, 0, 230), 1, bold=False)
        return out

    if fi == 24:  # 190x244 Chance tab panel
        _clean_box_lerp_h(arr, 14, 82, 8, 26)
        _clean_box_lerp_h(arr, 108, 176, 8, 26)
        _clean_box_lerp_h(arr, 6, 184, 136, 151)  # HOW TO EARN CREDIT
        _clean_box_lerp_h(arr, 10, 180, 159, 178)  # Login to DFO!
        _clean_box_lerp_h(arr, 10, 180, 200, 222)  # Clear optimal level dungeons
        out = Image.fromarray(arr, "RGBA")
        _draw_ss_fit(out, "机会", 48, 16, 62, 16, 13, (255, 200, 45, 255), (65, 18, 4, 240), 1)
        _draw_ss_fit(out, "奖励", 142, 16, 62, 16, 13, (220, 195, 150, 255), (75, 50, 35, 200), 1)
        _draw_ss_fit(out, "获取游戏次数方式", 95, 143, 170, 14, 12, (255, 196, 48, 255), (58, 10, 4, 240), 1)
        _draw_ss_fit(out, "登录游戏！", 54, 169, 96, 16, 12, (255, 240, 235, 255), (28, 16, 16, 240), 1)
        _draw_ss_fit(out, "通关推荐地下城", 72, 211, 130, 16, 12, (235, 248, 255, 255), (16, 32, 44, 240), 1)
        return out

    if fi == 25:  # 190x91 CREDIT header (keep /9)
        _clean_box_lerp_h(arr, 10, 180, 4, 21)
        out = Image.fromarray(arr, "RGBA")
        _draw_ss_fit(out, "游戏次数", 95, 12, 150, 16, 13, (255, 200, 48, 255), (58, 10, 4, 240), 1)
        return out

    if fi == 26:  # 86x15 Completed badge (atlas)
        out = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        _draw_ss_fit(out, "已完成", w // 2, h // 2, w - 4, h - 1, 12, (120, 225, 255, 255), (10, 35, 55, 245), 1)
        return out

    if fi in (28, 29, 30, 31):  # GO > button (atlas)
        _clean_box_lerp_h(arr, 8, w - 8, 5, h - 6)
        out = Image.fromarray(arr, "RGBA")
        stroke = (45, 45, 50, 245) if fi == 31 else (110, 12, 12, 245)
        _draw_ss_fit(out, "前往>", w // 2, h // 2, w - 12, h - 8, 13, (255, 255, 255, 255), stroke, 1)
        return out

    return im


def fix_cardfair() -> None:
    npk = "sprite_interface2_cardfair.NPK"
    k = "sprite/interface2/cardfair/cardfair.img"
    raw = C.read_member(C.US100_PACKS / npk, k)
    v5f = C.parse_v5_full(raw)

    target_frames = [15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 28, 29, 30, 31]
    patches = {}
    before_ims, after_ims = [], []
    for fi in target_frames:
        im = v5f[fi][8]
        patched = _patch_cardfair_frame(fi, im)
        patches[fi] = patched
        if fi in (16, 19, 22, 23, 24, 25):
            before_ims.append(im)
            after_ims.append(patched)

    blob, st = C.repack_v5_in_place(raw, patches, img_name=k)
    sha = _install_strict(npk, {k: blob})
    _save_preview("cardfair_ui", before_ims, after_ims, cols=3, cell_w=200, cell_h=220, limit=6)
    print(f"[{npk}] stats={st} sha256={sha[:16]}")


def main() -> None:
    fix_card_farming_effect()
    fix_luke_monstertarot()
    fix_mobmockbattle_large()
    fix_cut_cardimage()
    fix_cardfair()


if __name__ == "__main__":
    main()
