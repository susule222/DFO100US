# -*- coding: utf-8 -*-
"""Localize the US100 Arena Channel Select popup UI (`选择决斗场频道`) into Simplified Chinese.

Patches `sprite/interface2/pvp02/channel/channel2.img` inside
`sprite_interface2_pvp02_channel.NPK` in-place:
  - Keeps `pvp_channel.img` (1,645,378 bytes) and untouched `channel2.img` frames
    (0, 1, 2, 3, 19, 20, 25) visually identical (100% lossless zlib pooling only).
  - Localizes 21 frames:
      * #4 (`260x83`): `ARENA 6 / SEASON` -> `决斗场` + `赛季` + untouched fiery `6` (x>=198)
      * #5, #6, #26, #27 (`122x24`): `决斗场` / `新增参战角色` / `公正决斗场` / `全新战斗系统`
      * #15..#18 (`82x18`): `选择频道` (Normal / Hover / Pressed / Disabled; removes Korean ghost)
      * #7..#10 (`183x135`): `排位决斗场` (4 states)
      * #11..#14 (`183x135`): `自由决斗场` (4 states)
      * #21..#24 (`183x135`): Korean DPL cards -> Chinese 4-line notice (keeps DPL crest)
  - Strictly asserts `quantized == 0` on `repack_img_member_in_place` so exact IMG length
    (`1,113,972`), exact NPK length (`2,759,930`), header SHA-256, and `NpkIndex.etc` remain intact.

Usage:
  python tools/us100_pvp02_channel_ui_cn.py --dry-run --preview-dir runtime/pvp02-channel-preview
  python tools/us100_pvp02_channel_ui_cn.py --apply --preview-dir runtime/pvp02-channel-preview
  python tools/us100_pvp02_channel_ui_cn.py --rollback
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import shutil
import struct
import sys

import numpy as np
from PIL import Image, ImageDraw, ImageFilter, ImageFont

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
from us100_localize_events_ui import (  # noqa: E402
    repack_img_member_in_place,
    verify_npk_header_sha256,
)
from us100_combatbanner_ui_cn import (  # noqa: E402
    ARENA_RAMP,
    SEASON_RAMP,
    _ensure_dfo_closed,
    _is_dfo_running,
    _sprite_visible_bbox,
    dilate_4conn,
    dilate_8conn,
    laplace_inpaint,
    render_bitmap_line,
    render_slanted_logo,
)

DEFAULT_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_interface2_pvp02_channel.NPK")
DEFAULT_BACKUP_DIR = Path(__file__).resolve().parent.parent / "runtime" / "pvp02-channel-backup"
TARGET_IMG = "sprite/interface2/pvp02/channel/channel2.img"

FONT_LOGO = Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf")
FONT_PILL_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Medium (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyh.ttc"),
)
FONT_BITMAP = Path(r"C:\Windows\Fonts\simsun.ttc")

PILL_TEXTS = {
    5: "决斗场",
    6: "新增参战角色",
    26: "公正决斗场",
    27: "全新战斗系统",
}

RANK_TITLE = "排位决斗场"
RANK_DESC = ("按决斗段位自动匹配对手", "可获得奖励及熟练度经验")
PRACTICE_TITLE = "自由决斗场"
PRACTICE_DESC = ("在决斗房间中自由练习对决", "无法获得奖励与熟练度经验")
DPL_LINES = (
    "19:00 ~ 22:00 限时开放",
    "按专属匹配分自动匹配",
    "可获得熟练度经验与奖励",
    "按排名晋级线下预选赛",
)


def _resolve_pill_font() -> Path:
    for p in FONT_PILL_CANDIDATES:
        if p.is_file():
            return p
    raise FileNotFoundError("No pill font found (Noto Sans SC Medium / msyh.ttc)")


def _check_glyphs(font: ImageFont.FreeTypeFont, texts: list[str]) -> None:
    notdef_bm = font.getmask("\ufffe")
    notdef_bytes = bytes(notdef_bm)
    notdef_size = notdef_bm.size
    for text in texts:
        for ch in set(text):
            if ch.isspace():
                continue
            bm = font.getmask(ch)
            if bm.size == notdef_size and bytes(bm) == notdef_bytes:
                raise ValueError(f"font missing glyph {ch!r} (U+{ord(ch):04X})")


def _clip_right_alpha(im: Image.Image, max_x_exclusive: int, paste_x: int) -> Image.Image:
    keep_w = max(0, min(im.width, max_x_exclusive - paste_x))
    if keep_w >= im.width:
        return im
    arr = np.asarray(im, dtype=np.uint8).copy()
    arr[:, keep_w:, 3] = 0
    return Image.fromarray(arr, "RGBA")


def patch_logo_frame4(orig_im: Image.Image) -> Image.Image:
    """#4 (260x83): ARENA 6 / SEASON -> 决斗场 + 赛季 + untouched fiery 6 (x>=198)."""
    orig = np.asarray(orig_im.convert("RGBA"), dtype=np.uint8)
    if orig.shape[:2] != (83, 260):
        raise ValueError(f"unexpected #4 shape: {orig.shape}")

    out_arr = orig.copy()
    orig_six = orig[:, 198:].copy()

    # Clear left side (ARENA & SEASON) with smooth 2px feather before fiery 6
    out_arr[:, :196, :] = 0
    out_arr[:, 196, 3] = (out_arr[:, 196, 3].astype(np.float32) * 0.25).astype(np.uint8)
    out_arr[:, 197, 3] = (out_arr[:, 197, 3].astype(np.float32) * 0.60).astype(np.uint8)

    comp = Image.fromarray(out_arr, "RGBA")

    title_sp = render_slanted_logo(
        "决斗场",
        FONT_LOGO,
        font_size=46,
        tracking=8,
        shear=0.16,
        ramp_stops=ARENA_RAMP,
        rim_rgba=(26, 18, 14, 175),
        shadow_rgba=(8, 5, 4, 195),
        shadow_off=(2, 2),
        bevel=True,
    )
    tvx0, tvy0, tvx1, tvy1 = _sprite_visible_bbox(title_sp)
    tvw, tvh = tvx1 - tvx0, tvy1 - tvy0
    tx = 8 + (185 - tvw) // 2 - tvx0
    ty = 8 + (50 - tvh) // 2 - tvy0
    if tx + tvx1 > 195:
        tx = 195 - tvx1
    title_sp = _clip_right_alpha(title_sp, 198, tx)
    comp.alpha_composite(title_sp, (tx, ty))

    seas_sp = render_slanted_logo(
        "赛季",
        FONT_LOGO,
        font_size=15,
        tracking=6,
        shear=0.16,
        ramp_stops=SEASON_RAMP,
        rim_rgba=(30, 14, 8, 180),
        shadow_rgba=(10, 5, 3, 200),
        shadow_off=(1, 2),
        bevel=False,
    )
    svx0, svy0, svx1, svy1 = _sprite_visible_bbox(seas_sp)
    svh = svy1 - svy0
    sx = 192 - svx1
    sy = 60 + (17 - svh) // 2 - svy0
    seas_sp = _clip_right_alpha(seas_sp, 198, sx)
    comp.alpha_composite(seas_sp, (sx, sy))

    res = np.asarray(comp, dtype=np.uint8)
    if not np.array_equal(res[:, 198:], orig_six):
        raise AssertionError("#4 fiery 6 region (x>=198) was mutated!")
    return Image.fromarray(res, "RGBA")


def patch_pill_frame(orig_im: Image.Image, text: str, bg_strip: np.ndarray, pill_font: Path) -> Image.Image:
    """#5/#6/#26/#27 (122x24): preserve exact borders, fill clean vertical strip, draw 2x crisp text."""
    arr = np.asarray(orig_im.convert("RGBA"), dtype=np.uint8).copy()
    if arr.shape[:2] != (24, 122):
        raise ValueError(f"unexpected pill shape: {arr.shape}")

    # Preserve exact 2px top/bottom/left/right border pixels; fill interior x=3..119, y=2..21
    arr[2:21, 3:119] = bg_strip[:, None, :]

    # 2x supersampled crisp typography
    scale = 2
    ft = ImageFont.truetype(str(pill_font), size=13 * scale)
    _check_glyphs(ft, [text])
    hi_w, hi_h = 122 * scale, 24 * scale
    mask = Image.new("L", (hi_w, hi_h), 0)
    d = ImageDraw.Draw(mask)
    bb = d.textbbox((0, 0), text, font=ft)
    lw, lh = bb[2] - bb[0], bb[3] - bb[1]
    tx = (hi_w - lw) // 2 - bb[0]
    ty = 2 * scale + (19 * scale - lh) // 2 - bb[1]
    d.text((tx, ty), text, font=ft, fill=255)
    alpha_im = mask.resize((122, 24), resample=Image.Resampling.LANCZOS)

    comp = Image.fromarray(arr, "RGBA")
    # 1px drop shadow (+1, +1)
    sh = Image.new("RGBA", (122, 24), (8, 6, 4, 255))
    sh_a = np.asarray(alpha_im, dtype=np.float32) * (210.0 / 255.0)
    sh.putalpha(Image.fromarray(np.clip(np.round(sh_a), 0, 255).astype(np.uint8), "L"))
    comp.alpha_composite(sh, (1, 1))

    fg = Image.new("RGBA", (122, 24), (205, 162, 82, 255))
    fg.putalpha(alpha_im)
    comp.alpha_composite(fg, (0, 0))
    return comp


def patch_select_button(orig_im: Image.Image, state_idx: int, bm_font: ImageFont.FreeTypeFont) -> Image.Image:
    """#15..#18 (82x18): clear interior (including Korean ghost on #16/#17) & draw crisp 12px 选择频道."""
    arr = np.asarray(orig_im.convert("RGBA"), dtype=np.uint8).copy()
    if arr.shape[:2] != (18, 82):
        raise ValueError(f"unexpected button shape: {arr.shape}")

    interior_px = arr[9, 4].copy()
    arr[2:16, 3:79] = interior_px

    glyph = render_bitmap_line("选择频道", bm_font)
    gh, gw = glyph.shape
    gx = (82 - gw) // 2
    gy = (18 - gh) // 2

    if state_idx == 15:  # Normal
        fill_rgba, shadow_rgba, outline_mode, ox, oy = (132, 132, 132, 255), (0, 0, 0, 170), False, gx, gy
    elif state_idx == 16:  # Hover
        fill_rgba, shadow_rgba, outline_mode, ox, oy = (240, 240, 240, 255), (0, 0, 0, 200), True, gx, gy
    elif state_idx == 17:  # Pressed
        fill_rgba, shadow_rgba, outline_mode, ox, oy = (218, 218, 218, 255), (0, 0, 0, 200), True, gx + 1, gy + 1
    else:  # #18 Disabled
        fill_rgba, shadow_rgba, outline_mode, ox, oy = (76, 76, 76, 255), (0, 0, 0, 140), False, gx, gy

    # Bounds guard
    oy = max(1, min(18 - gh - 1, oy))
    ox = max(2, min(82 - gw - 2, ox))

    mask = np.zeros((18, 82), dtype=bool)
    mask[oy : oy + gh, ox : ox + gw] = glyph

    comp = Image.fromarray(arr, "RGBA")
    overlay = np.zeros((18, 82, 4), dtype=np.uint8)
    if outline_mode:
        out_m = dilate_4conn(mask) & ~mask
        overlay[out_m] = shadow_rgba
    else:
        sh_m = np.zeros((18, 82), dtype=bool)
        sy1 = min(18, oy + gh + 1)
        sx1 = min(82, ox + gw + 1)
        sh_m[oy + 1 : sy1, ox + 1 : sx1] = glyph[: sy1 - (oy + 1), : sx1 - (ox + 1)]
        sh_m &= ~mask
        overlay[sh_m] = shadow_rgba
    overlay[mask] = fill_rgba
    comp.alpha_composite(Image.fromarray(overlay, "RGBA"))
    return comp


def _render_card_title(
    text: str,
    ramp_stops: tuple[tuple[float, tuple[int, int, int]], ...],
    rim_rgba: tuple[int, int, int, int],
    shadow_rgba: tuple[int, int, int, int],
    font_size: int = 17,
) -> Image.Image:
    return render_slanted_logo(
        text,
        FONT_LOGO,
        font_size=font_size,
        tracking=1,
        shear=0.0,
        ramp_stops=ramp_stops,
        rim_rgba=rim_rgba,
        shadow_rgba=shadow_rgba,
        shadow_off=(1, 1),
        bevel=False,
    )


def _draw_outlined_bitmap_lines(
    arr: np.ndarray,
    lines: tuple[str, ...],
    ys: tuple[int, ...],
    colors: tuple[tuple[int, int, int, int], ...],
    bm_font: ImageFont.FreeTypeFont,
    outline_alpha: int = 210,
) -> None:
    h, w, _ = arr.shape
    comp = Image.fromarray(arr, "RGBA")
    overlay = np.zeros((h, w, 4), dtype=np.uint8)
    for line, oy, col in zip(lines, ys, colors):
        glyph = render_bitmap_line(line, bm_font)
        gh, gw = glyph.shape
        ox = (w - gw) // 2
        if ox < 3 or ox + gw > w - 3 or oy < 1 or oy + gh > h - 1:
            raise ValueError(f"card line {line!r} out of bounds at ({ox},{oy}) size {gw}x{gh}")
        m = np.zeros((h, w), dtype=bool)
        m[oy : oy + gh, ox : ox + gw] = glyph
        om = dilate_4conn(m) & ~m
        # Only paint outline where no glyph pixel sits
        om &= overlay[:, :, 3] == 0
        overlay[om] = (0, 0, 0, outline_alpha)
        overlay[m] = col
    comp.alpha_composite(Image.fromarray(overlay, "RGBA"))
    arr[:] = np.asarray(comp, dtype=np.uint8)


def _clean_card_bg(orig_arr: np.ndarray, kind: str) -> np.ndarray:
    """Restore clean background strictly on tight glyph+outline masks on 183x135 cards."""
    clean = orig_arr.copy()
    mask = np.zeros((135, 183), dtype=bool)
    rgb = orig_arr[:, :, :3].astype(np.float32)
    lum = rgb.mean(axis=2)
    sat = rgb.max(axis=2) - rgb.min(axis=2)

    if kind == "rank":
        # Title: bright gold text + black shadow strictly inside y=62..80, x=44..139
        tr_l, tr_s = lum[62:80, 44:139], sat[62:80, 44:139]
        tm = dilate_8conn(dilate_8conn((tr_l > 52.0) | (tr_s > 48.0) | (tr_l < 14.0)))
        mask[62:80, 44:139] = tm
        # Desc: white/gray text + dark outline (exact gray or near-black) strictly inside y=85..126, x=6..177
        # Use local high-pass vs dark background so foliage stays razor-sharp!
        dr = lum[85:126, 6:177]
        ds = sat[85:126, 6:177]
        dm = dilate_8conn(((dr > 62.0) & (ds < 14.0)) | (dr < 12.0))
        mask[85:126, 6:177] = dm
        clean = laplace_inpaint(clean, mask, iterations=300, roi_slice=(slice(60, 130), slice(3, 180)))
    elif kind == "practice":
        # Title: cyan text + dark shadow strictly inside y=62..80, x=34..150 (keeps left blue arch!)
        tr_l = lum[62:80, 34:150]
        tr_b = rgb[62:80, 34:150, 2]
        tr_r = rgb[62:80, 34:150, 0]
        tm = dilate_8conn(dilate_8conn(((tr_b - tr_r) > 55.0) | (tr_l > 96.0) | (tr_l < 24.0)))
        mask[62:80, 34:150] = tm
        # Desc: bright neutral text + dark outline strictly inside y=85..112, x=6..177 (keeps blue steps!)
        dr = lum[85:112, 6:177]
        ds = sat[85:112, 6:177]
        dm = dilate_8conn(((dr > 82.0) & (ds < 22.0)) | (dr < 20.0))
        mask[85:112, 6:177] = dm
        clean = laplace_inpaint(clean, mask, iterations=300, roi_slice=(slice(60, 118), slice(3, 180)))
    elif kind == "dpl":
        # Keep DPL crest (y=0..68) 100% untouched!
        # Line 1 (orange time header, y=69..82)
        hr_l, hr_s = lum[69:82, 24:160], sat[69:82, 24:160]
        hm = dilate_8conn(dilate_8conn((hr_l > 78.0) | (hr_s > 60.0) | (hr_l < 16.0)))
        mask[69:82, 24:160] = hm
        # Lines 2-4 (white/gray text + dark outline, y=84..126)
        dr = lum[84:126, 11:173]
        ds = sat[84:126, 11:173]
        dm = dilate_8conn(((dr > 68.0) & (ds < 18.0)) | (dr < 14.0))
        mask[84:126, 11:173] = dm
        clean = laplace_inpaint(clean, mask, iterations=300, roi_slice=(slice(68, 130), slice(3, 180)))
    else:
        raise ValueError(f"unknown card kind: {kind}")
    return clean


def patch_card_frame(
    orig_im: Image.Image,
    kind: str,
    state: int,  # 0=normal, 1=hover, 2=pressed, 3=disabled
    bm_font: ImageFont.FreeTypeFont,
    clean_cache: dict[str, Image.Image] | None = None,
) -> Image.Image:
    orig_arr = np.asarray(orig_im.convert("RGBA"), dtype=np.uint8)
    if orig_arr.shape[:2] != (135, 183):
        raise ValueError(f"unexpected card shape: {orig_arr.shape}")

    clean_arr = _clean_card_bg(orig_arr, kind)
    if clean_cache is not None and state == 0:
        clean_cache[kind] = Image.fromarray(clean_arr, "RGBA")

    y_shift = 1 if state == 2 else 0

    if kind == "rank":
        if state == 0:
            ramp = ((0.0, (238, 196, 108)), (1.0, (225, 152, 36)))
            desc_col = (186, 174, 152, 255)
        elif state in (1, 2):
            ramp = ((0.0, (255, 224, 140)), (1.0, (242, 176, 62)))
            desc_col = (226, 214, 190, 255)
        else:
            ramp = ((0.0, (136, 136, 136)), (1.0, (102, 102, 102)))
            desc_col = (118, 118, 118, 255)
        title_sp = _render_card_title(
            RANK_TITLE, ramp, (28, 16, 4, 210), (0, 0, 0, 210), font_size=17
        )
        comp = Image.fromarray(clean_arr, "RGBA")
        vx0, vy0, vx1, vy1 = _sprite_visible_bbox(title_sp)
        tx = (183 - (vx1 - vx0)) // 2 - vx0
        ty = 60 + (18 - (vy1 - vy0)) // 2 - vy0 + y_shift
        comp.alpha_composite(title_sp, (tx, ty))
        out_arr = np.asarray(comp, dtype=np.uint8).copy()
        _draw_outlined_bitmap_lines(
            out_arr,
            RANK_DESC,
            (82 + y_shift, 97 + y_shift),
            (desc_col, desc_col),
            bm_font,
        )
        return Image.fromarray(out_arr, "RGBA")

    if kind == "practice":
        if state == 0:
            ramp = ((0.0, (138, 212, 238)), (1.0, (54, 154, 224)))
            desc_col = (176, 194, 210, 255)
        elif state in (1, 2):
            ramp = ((0.0, (172, 232, 255)), (1.0, (82, 182, 246)))
            desc_col = (218, 232, 246, 255)
        else:
            ramp = ((0.0, (132, 132, 132)), (1.0, (98, 98, 98)))
            desc_col = (118, 118, 118, 255)
        title_sp = _render_card_title(
            PRACTICE_TITLE, ramp, (6, 16, 28, 210), (0, 0, 0, 210), font_size=17
        )
        comp = Image.fromarray(clean_arr, "RGBA")
        vx0, vy0, vx1, vy1 = _sprite_visible_bbox(title_sp)
        tx = (183 - (vx1 - vx0)) // 2 - vx0
        ty = 60 + (18 - (vy1 - vy0)) // 2 - vy0 + y_shift
        comp.alpha_composite(title_sp, (tx, ty))
        out_arr = np.asarray(comp, dtype=np.uint8).copy()
        _draw_outlined_bitmap_lines(
            out_arr,
            PRACTICE_DESC,
            (82 + y_shift, 97 + y_shift),
            (desc_col, desc_col),
            bm_font,
        )
        return Image.fromarray(out_arr, "RGBA")

    # DPL
    if state == 0:
        head_col = (236, 178, 84, 255)
        body_col = (192, 200, 204, 255)
    elif state in (1, 2):
        head_col = (252, 204, 116, 255)
        body_col = (224, 232, 236, 255)
    else:
        head_col = (124, 124, 124, 255)
        body_col = (116, 116, 116, 255)
    out_arr = clean_arr.copy()
    _draw_outlined_bitmap_lines(
        out_arr,
        DPL_LINES,
        (71 + y_shift, 87 + y_shift, 102 + y_shift, 117 + y_shift),
        (head_col, body_col, body_col, body_col),
        bm_font,
    )
    return Image.fromarray(out_arr, "RGBA")


def build_localized_npk(
    source_npk: Path,
    preview_dir: Path | None = None,
) -> tuple[bytes, dict]:
    pill_font = _resolve_pill_font()
    bm_font = ImageFont.truetype(str(FONT_BITMAP), size=12)
    _check_glyphs(
        bm_font,
        [
            "选择频道",
            *RANK_DESC,
            *PRACTICE_DESC,
            *DPL_LINES,
        ],
    )

    orig_npk = source_npk.read_bytes()
    entries = atlas.index(source_npk)
    if TARGET_IMG.casefold() not in entries:
        raise KeyError(f"{TARGET_IMG} not found in {source_npk}")
    t_off, t_sz = entries[TARGET_IMG.casefold()]
    orig_img = orig_npk[t_off : t_off + t_sz]
    orig_frames = atlas.split_img(orig_img)
    if len(orig_frames) != 28:
        raise ValueError(f"expected 28 frames in {TARGET_IMG}, got {len(orig_frames)}")

    # Sample clean pill vertical interior gradient from #5[2:21, 6]
    f5_arr = np.asarray(orig_frames[5].image().convert("RGBA"), dtype=np.uint8)
    pill_bg_strip = f5_arr[2:21, 6].copy()

    clean_cache: dict[str, Image.Image] = {}
    patchers = {
        4: patch_logo_frame4,
        5: lambda im: patch_pill_frame(im, PILL_TEXTS[5], pill_bg_strip, pill_font),
        6: lambda im: patch_pill_frame(im, PILL_TEXTS[6], pill_bg_strip, pill_font),
        26: lambda im: patch_pill_frame(im, PILL_TEXTS[26], pill_bg_strip, pill_font),
        27: lambda im: patch_pill_frame(im, PILL_TEXTS[27], pill_bg_strip, pill_font),
        15: lambda im: patch_select_button(im, 15, bm_font),
        16: lambda im: patch_select_button(im, 16, bm_font),
        17: lambda im: patch_select_button(im, 17, bm_font),
        18: lambda im: patch_select_button(im, 18, bm_font),
        7: lambda im: patch_card_frame(im, "rank", 0, bm_font, clean_cache),
        8: lambda im: patch_card_frame(im, "rank", 1, bm_font, clean_cache),
        9: lambda im: patch_card_frame(im, "rank", 2, bm_font, clean_cache),
        10: lambda im: patch_card_frame(im, "rank", 3, bm_font, clean_cache),
        11: lambda im: patch_card_frame(im, "practice", 0, bm_font, clean_cache),
        12: lambda im: patch_card_frame(im, "practice", 1, bm_font, clean_cache),
        13: lambda im: patch_card_frame(im, "practice", 2, bm_font, clean_cache),
        14: lambda im: patch_card_frame(im, "practice", 3, bm_font, clean_cache),
        21: lambda im: patch_card_frame(im, "dpl", 0, bm_font, clean_cache),
        22: lambda im: patch_card_frame(im, "dpl", 1, bm_font, clean_cache),
        23: lambda im: patch_card_frame(im, "dpl", 2, bm_font, clean_cache),
        24: lambda im: patch_card_frame(im, "dpl", 3, bm_font, clean_cache),
    }

    stats: dict[str, int] = {}
    rebuilt_img, _previews = repack_img_member_in_place(
        orig_img,
        patchers,
        img_name=TARGET_IMG,
        stats=stats,
    )
    if stats.get("quantized", 0) != 0:
        raise AssertionError(f"refusing quantized output: stats={stats}")
    if len(rebuilt_img) != len(orig_img):
        raise AssertionError(f"IMG size mismatch: {len(rebuilt_img)} != {len(orig_img)}")

    # Splice in-place into NPK so pvp_channel.img and header stay bit-for-bit untouched
    new_npk_buf = bytearray(orig_npk)
    new_npk_buf[t_off : t_off + t_sz] = rebuilt_img
    new_npk = bytes(new_npk_buf)
    if len(new_npk) != len(orig_npk):
        raise AssertionError(f"NPK size mismatch: {len(new_npk)} != {len(orig_npk)}")
    if new_npk[:t_off] != orig_npk[:t_off]:
        raise AssertionError("NPK header bytes mutated")
    if new_npk[t_off + t_sz :] != orig_npk[t_off + t_sz :]:
        raise AssertionError("trailing NPK member (pvp_channel.img) mutated")
    if not verify_npk_header_sha256(new_npk):
        raise AssertionError("NPK header SHA-256 invalid")

    dec_frames = atlas.split_img(rebuilt_img)
    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)

        # 1. Cleaned card backgrounds (before text)
        clean_sheet = Image.new("RGBA", (580, 155), (26, 30, 38, 255))
        dc = ImageDraw.Draw(clean_sheet)
        for col_i, k in enumerate(("rank", "practice", "dpl")):
            if k in clean_cache:
                clean_sheet.alpha_composite(clean_cache[k], (10 + col_i * 190, 15))
                dc.text((10 + col_i * 190, 2), f"clean_{k}", fill=(180, 255, 180, 255))
        clean_sheet.save(preview_dir / "cards_clean_bg.png")

        # 2. Labeled contact sheet decoded directly from rebuilt IMG bytes
        sheet = Image.new("RGBA", (820, 620), (30, 34, 42, 255))
        ds = ImageDraw.Draw(sheet)
        placements = [
            (4, 10, 10),
            (5, 290, 10), (6, 430, 10), (26, 570, 10), (27, 290, 50), (25, 430, 50),
            (15, 480, 50), (16, 580, 50), (17, 680, 50), (18, 480, 80),
            (7, 10, 120), (8, 210, 120), (9, 410, 120), (10, 610, 120),
            (11, 10, 275), (12, 210, 275), (13, 410, 275), (14, 610, 275),
            (21, 10, 430), (22, 210, 430), (23, 410, 430), (24, 610, 430),
        ]
        for idx, x, y in placements:
            im = dec_frames[idx].image().convert("RGBA")
            sheet.alpha_composite(im, (x, y))
            ds.text((x, max(0, y - 11)), f"#{idx} ({im.width}x{im.height})", fill=(180, 255, 180, 255))
        sheet.save(preview_dir / "sheet_localized.png")

        # 3. Full 731x464 window composite preview
        def place_canvas(dst: Image.Image, f: atlas.Frame, base_x: int = 0, base_y: int = 0) -> None:
            _, _, _, _, _, ox, oy, _, _ = struct.unpack("<IIIIIiiII", f.meta)
            dst.alpha_composite(f.image().convert("RGBA"), (base_x + ox, base_y + oy))

        win = Image.new("RGBA", (731, 464), (16, 16, 20, 255))
        place_canvas(win, dec_frames[0])
        place_canvas(win, dec_frames[1])
        # Character art (#3) on left side (anchored near x=-80 like screenshot)
        place_canvas(win, dec_frames[3], -78, 0)
        # Logo (#4) on right panel
        place_canvas(win, dec_frames[4], 380, 56)
        # 3 Feature pills (#26 Fair Arena, #6 Add New Character, #27 New Combat System) + New badges (#25)
        for p_idx, px in ((26, 336), (6, 466), (27, 596)):
            place_canvas(win, dec_frames[p_idx], px, 212)
            place_canvas(win, dec_frames[25], px - 6, 202)
        # Two cards (#7 Rank Arena, #12 Practice Arena hover + #16 hover button)
        place_canvas(win, dec_frames[7], 340, 314)
        place_canvas(win, dec_frames[12], 534, 314)
        place_canvas(win, dec_frames[16], 534 + (183 - 82) // 2, 314 + 112)
        win.save(preview_dir / "composite_window.png")

    report = {
        "source_npk": str(source_npk),
        "npk_len": len(new_npk),
        "img_off": t_off,
        "img_len": len(rebuilt_img),
        "header_sha256_valid": True,
        "pvp_channel_untouched": True,
        "patched_frames": sorted(patchers.keys()),
        "repack_stats": stats,
    }
    return new_npk, report


def apply_localization(
    npk_path: Path,
    backup_dir: Path,
    preview_dir: Path | None,
    dry_run: bool,
) -> dict:
    bak_path = backup_dir / f"{npk_path.name}.bak"
    manifest_path = backup_dir / "manifest.json"
    source_npk = bak_path if bak_path.exists() else npk_path
    source_sha = atlas.digest(source_npk)

    out_bytes, report = build_localized_npk(source_npk, preview_dir=preview_dir)
    if dry_run:
        return {
            "mode": "dry_run",
            "dfo_running": _is_dfo_running(),
            "source_sha256": source_sha,
            **report,
        }

    _ensure_dfo_closed()
    backup_dir.mkdir(parents=True, exist_ok=True)
    if not bak_path.exists():
        shutil.copy2(npk_path, bak_path)

    tmp_path = npk_path.with_suffix(".NPK.tmp")
    tmp_path.write_bytes(out_bytes)
    tmp_path.replace(npk_path)

    installed = npk_path.read_bytes()
    if len(installed) != report["npk_len"]:
        raise AssertionError("installed NPK size mismatch")
    if not verify_npk_header_sha256(installed):
        raise AssertionError("installed NPK header SHA-256 invalid")
    atlas.split_img(atlas.member(npk_path, TARGET_IMG))

    patched_sha = atlas.digest(npk_path)
    manifest = {
        "mode": "apply",
        "target_npk": str(npk_path),
        "backup_npk": str(bak_path),
        "original_sha256": source_sha,
        "patched_sha256": patched_sha,
        "updated_at": datetime.now(timezone.utc).isoformat(),
        **report,
    }
    manifest_path.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return manifest


def rollback_localization(npk_path: Path, backup_dir: Path) -> dict:
    bak_path = backup_dir / f"{npk_path.name}.bak"
    if not bak_path.exists():
        raise FileNotFoundError(f"backup NPK not found: {bak_path}")
    _ensure_dfo_closed()
    shutil.copy2(bak_path, npk_path)
    return {
        "mode": "rollback",
        "restored_npk": str(npk_path),
        "sha256": atlas.digest(npk_path),
        "backup_sha256": atlas.digest(bak_path),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--npk", type=Path, default=DEFAULT_NPK)
    parser.add_argument("--backup-dir", type=Path, default=DEFAULT_BACKUP_DIR)
    parser.add_argument("--preview-dir", type=Path, default=None)
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--dry-run", action="store_true")
    group.add_argument("--apply", action="store_true")
    group.add_argument("--rollback", action="store_true")
    args = parser.parse_args()

    if args.rollback:
        res = rollback_localization(args.npk, args.backup_dir)
    else:
        res = apply_localization(
            args.npk,
            args.backup_dir,
            args.preview_dir,
            dry_run=args.dry_run,
        )
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
