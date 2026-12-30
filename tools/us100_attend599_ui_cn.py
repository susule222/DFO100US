# -*- coding: utf-8 -*-
"""Highest-tier 100% lossless Simplified Chinese localizer for Event 599 (`倒计时：考勤大作战`).

Always reads pristine original frames from:
  `runtime/ext-event-ui-backup/sprite_live_event_kor_2022_0224_attendancewar.NPK` (`77,824` bytes)

Uses official read-only high-res NPC favor portraits from:
  `D:\\DNF\\client\\100US\\DFO\\ImagePacks2\\sprite_interface2_npcwindow_favor_system.NPK`
    - Frame #324 (`310x300`): Lucile Redmayne (left blonde knight, `scale=0.640`, `paste=(-80, 4)`)
    - Frame #288 (`325x296`, flipped): Oberith Rosenbach (right red-haired priestess, `scale=0.690`, `paste=(183, 2)`)

Preserves:
  - Exact NPK length (`77,824`), exact member sizes (`74,896` & `2,348`), valid header SHA-256
  - `0224_attendancewar_numberset.img` (15 frames) 100% bit-for-bit untouched
  - All 7 untouched frames (`#1..#5, #12, #13`) of `0224_attendancewar.img` bit-for-bit identical
  - Strict pure lossless repack assertion: `stats == {"lossless": 11}` (zero `step_*`, zero `quantized`)

Usage:
  python tools/us100_attend599_ui_cn.py --dry-run --preview-dir runtime/attend599-ui-preview
  python tools/us100_attend599_ui_cn.py --apply --preview-dir runtime/attend599-ui-preview
  python tools/us100_attend599_ui_cn.py --rollback
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import shutil
import sys

import numpy as np
from PIL import Image, ImageDraw, ImageFont

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
from us100_combatbanner_ui_cn import (  # noqa: E402
    _check_font_glyphs,
    _ensure_dfo_closed,
    _is_dfo_running,
    dilate_4conn,
    dilate_8conn,
    laplace_inpaint,
)
from us100_dalbi_ui_cn import (  # noqa: E402
    _composite_centered,
    _dilate_n,
    _draw_bitmap_rich_line,
    _draw_bitmap_text,
    _render_ss_text,
)
from us100_neomachine_ui_cn import (  # noqa: E402
    _apply_affine_color,
    _fit_affine_color,
    _refine_donor_pos,
    _render_donor_layer,
)
from us100_localize_events_ui import (  # noqa: E402
    repack_img_member_in_place,
    verify_npk_header_sha256,
)

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_SOURCE_NPK = REPO_ROOT / "runtime" / "ext-event-ui-backup" / "sprite_live_event_kor_2022_0224_attendancewar.NPK"
DEFAULT_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_live_event_kor_2022_0224_attendancewar.NPK")
DEFAULT_BACKUP_DIR = REPO_ROOT / "runtime" / "attend599-ui-backup"
DEFAULT_FAVOR_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_interface2_npcwindow_favor_system.NPK")
FAVOR_IMG = "sprite/interface2/npcwindow/favor_system/favor_img.img"

MAIN_IMG = "sprite/live/event/kor/2022/0224_attendancewar/0224_attendancewar.img"
NUM_IMG = "sprite/live/event/kor/2022/0224_attendancewar/0224_attendancewar_numberset.img"

EXPECTED_NPK_LEN = 77_824
EXPECTED_MAIN_OFF = 580
EXPECTED_MAIN_LEN = 74_896
EXPECTED_NUM_OFF = 75_476
EXPECTED_NUM_LEN = 2_348

FONT_BITMAP = Path(r"C:\Windows\Fonts\simsun.ttc")
FONT_BOLD_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
)


def _resolve_bold_font() -> Path:
    for p in FONT_BOLD_CANDIDATES:
        if p.is_file():
            return p
    raise FileNotFoundError("No bold CJK font found (Noto Sans SC Bold / msyhbd.ttc)")


def _render_slanted_metallic(
    text: str,
    font_path: Path,
    size: int,
    *,
    c_top: tuple[int, int, int],
    c_bot: tuple[int, int, int],
    stroke_rgb: tuple[int, int, int],
    stroke_width: float = 1.6,
    shadow_rgba: tuple[int, int, int, int] = (14, 4, 8, 225),
    shadow_off: tuple[int, int] = (1, 2),
    shear: float = 0.14,
    tracking: float = 0.8,
    scale: int = 4,
    alpha_threshold: int | None = 112,
) -> Image.Image:
    """Render 4x-supersampled slanted chrome/ice-blue metallic RGBA title sprite."""
    ft = ImageFont.truetype(str(font_path), size=int(round(size * scale)))
    _check_font_glyphs(ft, [text])
    pad = int(np.ceil((stroke_width + max(abs(shadow_off[0]), abs(shadow_off[1])) + 6) * scale))

    total_adv = sum(ft.getlength(ch) for ch in text) + tracking * scale * max(0, len(text) - 1)
    min_y, max_y = 10**9, -10**9
    for ch in text:
        bb = ft.getbbox(ch)
        min_y = min(min_y, bb[1])
        max_y = max(max_y, bb[3])
    cw = max(1, int(np.ceil(total_adv)) + pad * 2 + int(abs(shear) * (max_y - min_y)) + 8 * scale)
    ch_h = max(1, (max_y - min_y) + pad * 2)
    cy = float(pad - min_y)

    glyph_l = Image.new("L", (cw, ch_h), 0)
    dg = ImageDraw.Draw(glyph_l)
    cx = float(pad + 4 * scale)
    sw = max(1, int(round(stroke_width * scale)))
    stroke_l = Image.new("L", (cw, ch_h), 0)
    ds = ImageDraw.Draw(stroke_l)
    for ch in text:
        dg.text((cx, cy), ch, font=ft, fill=255)
        ds.text((cx, cy), ch, font=ft, fill=255, stroke_width=sw, stroke_fill=255)
        cx += ft.getlength(ch) + tracking * scale

    mid_y = ch_h * 0.5
    coeffs = (1.0, shear, -shear * mid_y, 0.0, 1.0, 0.0)
    glyph_s = glyph_l.transform((cw, ch_h), Image.Transform.AFFINE, coeffs, resample=Image.Resampling.BICUBIC)
    stroke_s = stroke_l.transform((cw, ch_h), Image.Transform.AFFINE, coeffs, resample=Image.Resampling.BICUBIC)

    sprite = Image.new("RGBA", (cw, ch_h), (0, 0, 0, 0))
    # Drop shadow
    sh = Image.new("L", (cw, ch_h), 0)
    sh.paste(stroke_s, (int(round(shadow_off[0] * scale)), int(round(shadow_off[1] * scale))))
    sh_rgba = Image.new("RGBA", (cw, ch_h), (shadow_rgba[0], shadow_rgba[1], shadow_rgba[2], 0))
    sh_a = (np.asarray(sh, dtype=np.float32) * (shadow_rgba[3] / 255.0)).clip(0, 255).astype(np.uint8)
    sh_rgba.putalpha(Image.fromarray(sh_a, "L"))
    sprite.alpha_composite(sh_rgba)

    # Dark metallic rim
    st_rgba = Image.new("RGBA", (cw, ch_h), (stroke_rgb[0], stroke_rgb[1], stroke_rgb[2], 0))
    st_rgba.putalpha(stroke_s)
    sprite.alpha_composite(st_rgba)

    # Vertical chrome/ice-blue gradient fill
    ga = np.asarray(glyph_s, dtype=np.float32)
    ys, _ = np.where(ga > 8)
    y0_g = int(ys.min()) if len(ys) else 0
    y1_g = int(ys.max()) if len(ys) else ch_h - 1
    t = np.clip((np.arange(ch_h, dtype=np.float32) - y0_g) / max(1, y1_g - y0_g), 0.0, 1.0)
    c0, c1 = np.array(c_top, dtype=np.float32), np.array(c_bot, dtype=np.float32)
    col = (c0[None, :] * (1.0 - t[:, None]) + c1[None, :] * t[:, None]).clip(0, 255).astype(np.uint8)
    fill_arr = np.zeros((ch_h, cw, 4), dtype=np.uint8)
    fill_arr[:, :, :3] = col[:, None, :]
    fill_arr[:, :, 3] = ga.astype(np.uint8)
    sprite.alpha_composite(Image.fromarray(fill_arr, "RGBA"))

    small = sprite.resize((max(1, cw // scale), max(1, ch_h // scale)), Image.Resampling.LANCZOS)
    if alpha_threshold is not None:
        sa = np.asarray(small).copy()
        sa[:, :, 3] = np.where(sa[:, :, 3] >= alpha_threshold, 255, 0).astype(np.uint8)
        small = Image.fromarray(sa, "RGBA")
    bb = small.getbbox()
    return small.crop(bb) if bb else small


def _patch_main_00(
    im: Image.Image,
    bold_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
    donor_lucile: Image.Image,
    donor_oberith: Image.Image,
    previews: dict[str, Image.Image] | None = None,
) -> Image.Image:
    orig = np.asarray(im.convert("RGBA")).copy()
    arr = orig.copy()
    h, w, _ = arr.shape

    # 1. Exact diagonal split lines separating Crimson (left), Obsidian (center), Gold (right)
    yy, xx = np.mgrid[0:h, 0:w]
    x_left = 85.0 + 0.59 * yy
    x_right = 232.0 - 0.57 * yy

    zone_L = xx < (x_left - 2.0)
    zone_C = (xx >= (x_left + 2.0)) & (xx <= (x_right - 2.0))
    zone_R = xx > (x_right + 2.0)

    # 2. Title & date masks (for selective analytical restoration, ZERO Laplace blur!)
    m_title = np.zeros((h, w), dtype=bool)
    tr_roi = orig[0:74, 44:272]
    rr = tr_roi[:, :, 0].astype(np.int16)
    rg = tr_roi[:, :, 1].astype(np.int16)
    rb = tr_roi[:, :, 2].astype(np.int16)
    t_bright = (((rr + rg + rb) > 320) & (rb >= rr - 40)) | ((rr > 215) & (rg > 195))
    t_shad = (rr < 55) & (rg < 30) & (rb < 35) & _dilate_n(t_bright, 3, conn8=True)
    m_title[0:74, 44:272] = dilate_8conn(t_bright | t_shad)

    m_date = np.zeros((h, w), dtype=bool)
    d_roi = orig[75:95, 36:272]
    dr, dg, db = d_roi[:, :, 0].astype(np.int16), d_roi[:, :, 1].astype(np.int16), d_roi[:, :, 2].astype(np.int16)
    d_white = (dr > 96) & (dg > 82) & (db > 82)
    d_dark = (dr < 58) & (dg < 44) & (db < 36)
    m_date[75:95, 36:272] = dilate_8conn(d_white | d_dark)
    m_date[75:95, 92:236] = True

    # 3. Analytical zero-blur 3-zone vertical gradients across y=0..95
    # Matched strictly to clean surrounding crimson, obsidian, and gold tones (no dark cut-out boxes!)
    t_top = np.clip(yy.astype(np.float32) / 95.0, 0.0, 1.0)
    grad_L = np.stack([
        142.0 * (1.0 - t_top) + 98.0 * t_top,
        46.0 * (1.0 - t_top) + 28.0 * t_top,
        56.0 * (1.0 - t_top) + 36.0 * t_top,
    ], axis=-1)
    grad_C = np.stack([
        34.0 * (1.0 - t_top) + 12.0 * t_top,
        16.0 * (1.0 - t_top) + 6.0 * t_top,
        18.0 * (1.0 - t_top) + 8.0 * t_top,
    ], axis=-1)
    grad_R = np.stack([
        198.0 * (1.0 - t_top) + 132.0 * t_top,
        162.0 * (1.0 - t_top) + 100.0 * t_top,
        6.0 * (1.0 - t_top) + 2.0 * t_top,
    ], axis=-1)

    # Soft analytical anti-aliased zone weights across the two diagonal cuts
    w_L = np.clip((x_left - xx + 1.0) / 2.0, 0.0, 1.0)
    w_R = np.clip((xx - x_right + 1.0) / 2.0, 0.0, 1.0)
    w_C = np.clip(1.0 - w_L - w_R, 0.0, 1.0)
    clean_3z = grad_L * w_L[:, :, None] + grad_C * w_C[:, :, None] + grad_R * w_R[:, :, None]

    # Crisp 1.5px glowing diagonal slash edges along x_left and x_right (no cloudy blur!)
    gl_w = np.exp(-0.5 * ((xx - x_left) / 0.85) ** 2)
    gr_w = np.exp(-0.5 * ((xx - x_right) / 0.85) ** 2)
    clean_3z[:, :, 0] += 58.0 * gl_w + 56.0 * gr_w
    clean_3z[:, :, 1] += 14.0 * gl_w + 46.0 * gr_w
    clean_3z[:, :, 2] += 16.0 * gl_w + 8.0 * gr_w
    clean_3z = np.clip(np.round(clean_3z), 0, 255).astype(np.uint8)

    # Replace the FULL title+date header rectangle (x=44..268, y=0..95) smoothly before donor compositing
    # so there are ZERO jagged cutout silhouettes or dark boxes!
    top_rep = (yy < 95) & (xx >= 44) & (xx < 268)
    edge_feath = np.clip(np.minimum((xx - 44.0) / 8.0, (268.0 - xx) / 8.0), 0.0, 1.0)
    edge_feath = np.where(yy >= 74, 1.0, edge_feath)
    a_mix = (edge_feath * top_rep.astype(np.float32))[:, :, None]
    arr[:, :, :3] = np.clip(
        np.round(arr[:, :, :3].astype(np.float32) * (1.0 - a_mix) + clean_3z.astype(np.float32) * a_mix),
        0, 255,
    ).astype(np.uint8)

    # 4. Official donor splicing — ZERO blur over Lucile (#324) & Oberith (#288 flipped) across y=0..95!
    pos_l = _refine_donor_pos(donor_lucile, orig, 0.640, (-80, 4), (4, 6, 48, 66), radius=2)
    layer_l = _render_donor_layer(donor_lucile, (w, h), 0.640, pos_l)
    ref_l = np.zeros((h, w), dtype=bool)
    ref_l[6:66, 4:48] = layer_l[6:66, 4:48, 3] > 220
    gain_l, bias_l = _fit_affine_color(layer_l[:, :, :3], orig[:, :, :3], ref_l, gain_bounds=(0.78, 1.22))
    col_l = _apply_affine_color(layer_l[:, :, :3], gain_l, bias_l)

    pos_r = _refine_donor_pos(donor_oberith, orig, 0.690, (183, 2), (268, 10, 316, 66), radius=2)
    layer_r = _render_donor_layer(donor_oberith, (w, h), 0.690, pos_r)
    ref_r = np.zeros((h, w), dtype=bool)
    ref_r[10:66, 268:316] = layer_r[10:66, 268:316, 3] > 220
    gain_r, bias_r = _fit_affine_color(layer_r[:, :, :3], orig[:, :, :3], ref_r, gain_bounds=(0.78, 1.22))
    col_r = _apply_affine_color(layer_r[:, :, :3], gain_r, bias_r)

    # Blend crisp Lucile over restored header band (x=42..96, y=0..95)
    mt_l = np.zeros((h, w), dtype=bool)
    mt_l[0:95, 42:96] = top_rep[0:95, 42:96] & (layer_l[0:95, 42:96, 3] > 16)
    a_l = layer_l[:, :, 3:4].astype(np.float32) / 255.0
    bl_l = np.clip(np.round(col_l.astype(np.float32) * a_l + arr[:, :, :3].astype(np.float32) * (1.0 - a_l)), 0, 255).astype(np.uint8)
    arr[:, :, :3][mt_l] = bl_l[mt_l]

    # Blend crisp Oberith over restored header band (x=215..272, y=0..95), keeping clean inner cutout
    mt_r = np.zeros((h, w), dtype=bool)
    mt_r[0:95, 215:272] = top_rep[0:95, 215:272] & (layer_r[0:95, 215:272, 3] > 16)
    mt_r[44:74, :254] = False
    a_r = layer_r[:, :, 3:4].astype(np.float32) / 255.0
    bl_r = np.clip(np.round(col_r.astype(np.float32) * a_r + arr[:, :, :3].astype(np.float32) * (1.0 - a_r)), 0, 255).astype(np.uint8)
    arr[:, :, :3][mt_r] = bl_r[mt_r]

    # 5. Apply smooth uniform translucent dark ribbon overlay over restored date strip (y=75..95)
    # Feathered softly at y=75 and y=94 so there is ZERO hard dark-brown rectangular block!
    rib_alpha = np.zeros((20, 1, 1), dtype=np.float32)
    rib_alpha[:, 0, 0] = 0.52
    rib_alpha[0, 0, 0] = 0.28
    rib_alpha[-1, 0, 0] = 0.28
    rib_tint = np.array([12.0, 4.0, 6.0], dtype=np.float32)[None, None, :]
    d_slice = arr[75:95, 44:268, :3].astype(np.float32)
    arr[75:95, 44:268, :3] = np.clip(
        np.round(d_slice * (1.0 - rib_alpha) + rib_tint * rib_alpha), 0, 255
    ).astype(np.uint8)

    # 6. `Season8.` (x=120..202, y=109..125) — preserve diagonal obsidian/gold background (NO brown box!)
    ms = np.zeros((h, w), dtype=bool)
    s_roi = arr[109:125, 120:202]
    sr, sg, sb = s_roi[:, :, 0].astype(np.int16), s_roi[:, :, 1].astype(np.int16), s_roi[:, :, 2].astype(np.int16)
    ms[109:125, 120:202] = dilate_8conn((sr > 62) | (sg > 50) | (sb > 44))
    arr = laplace_inpaint(arr, ms, iterations=220, roi_slice=(slice(108, 127), slice(118, 204)))

    # 7. Middle header (`일일 출석 체크`, strictly between crosses x=103..217, y=160..186)
    # Smooth 1D linear vertical burgundy gradient (ZERO horizontal stripes / ZERO blur!)
    th = np.linspace(0.0, 1.0, 26, dtype=np.float32)[:, None, None]
    h_top = np.array([58.0, 21.0, 26.0], dtype=np.float32)[None, None, :]
    h_bot = np.array([68.0, 26.0, 31.0], dtype=np.float32)[None, None, :]
    arr[160:186, 103:217, :3] = np.clip(np.round(h_top * (1.0 - th) + h_bot * th), 0, 255).astype(np.uint8)

    # 8. Middle body text (`y=186..248`, x=16..304) — clean solid burgundy matching row 185 seamlessly!
    arr[186:248, 16:304, :3] = (68, 26, 31)

    # 9. Bottom section (`教团支援品信息`, exact solid dark burgundy (32, 8, 8) — ZERO Korean residue!)
    # Strictly between crosses x=80..91 and x=229..240
    arr[338:359, 95:226, :3] = (32, 8, 8)
    arr[362:405, 10:311, :3] = (32, 8, 8)

    clean = Image.fromarray(arr, "RGBA")
    if previews is not None:
        previews["main_00_clean_bg"] = clean.copy()

    out = clean.copy()
    # Render slanted metallic silver/ice-blue hero title
    t1 = _render_slanted_metallic(
        "倒计时：", bold_font, 22,
        c_top=(255, 255, 255), c_bot=(216, 226, 238),
        stroke_rgb=(28, 12, 16), stroke_width=1.6,
        shadow_rgba=(16, 4, 8, 220), shadow_off=(1, 2),
        shear=0.14, tracking=0.8, scale=4, alpha_threshold=112,
    )
    t2 = _render_slanted_metallic(
        "考勤大作战", bold_font, 25,
        c_top=(246, 252, 255), c_bot=(174, 206, 228),
        stroke_rgb=(22, 12, 18), stroke_width=1.8,
        shadow_rgba=(12, 4, 8, 225), shadow_off=(1, 2),
        shear=0.14, tracking=0.8, scale=4, alpha_threshold=112,
    )
    _composite_centered(out, t1, 146, 5)
    _composite_centered(out, t2, 178, 35)

    # Crisp date strip text
    _draw_bitmap_text(out, "长期开放", 160, 79, (246, 238, 228), font=bmp_font, shadow_rgb=(20, 8, 8), anchor="mt")

    # Crisp Season label
    s8 = _render_ss_text(
        "第 8 季", bold_font, 13,
        fill=(206, 198, 190, 255),
        shadow_rgba=(12, 8, 8, 220), shadow_off=(0, 1),
        scale=2, tracking=0.8, alpha_threshold=112,
    )
    _composite_centered(out, s8, 160, 110)

    # Gold section headers (both crosses untouched!)
    h1 = _render_ss_text(
        "每日在线考勤", bold_font, 15,
        gradient=((255, 222, 112), (236, 174, 52)),
        shadow_rgba=(32, 10, 10, 225), shadow_off=(0, 1),
        scale=2, tracking=0.8, alpha_threshold=112,
    )
    h2 = _render_ss_text(
        "教团支援品信息", bold_font, 15,
        gradient=((255, 222, 112), (236, 174, 52)),
        shadow_rgba=(32, 10, 10, 225), shadow_off=(0, 1),
        scale=2, tracking=0.8, alpha_threshold=112,
    )
    _composite_centered(out, h1, 160, 163)
    _composite_centered(out, h2, 160, 339)

    # Middle 4-line crisp 12px SimSun mode-"1" bitmap body
    cream = (232, 206, 198)
    gold = (255, 208, 98)
    hi_cream = (255, 226, 148)
    sh = (30, 10, 10)
    _draw_bitmap_text(out, "抉择的时刻即将到来。", 160, 188, cream, font=bmp_font, shadow_rgb=sh, anchor="mt")
    _draw_bitmap_text(out, "请每日领取圣职者教团提供的支援物资！", 160, 203, cream, font=bmp_font, shadow_rgb=sh, anchor="mt")
    _draw_bitmap_rich_line(
        out,
        [("每日累计在线 ", cream), ("30分钟", gold), (" 可领 ", cream), ("每日特别奖励", gold), ("，", cream)],
        160, 218, font=bmp_font, shadow_rgb=sh,
    )
    _draw_bitmap_rich_line(
        out,
        [("60分钟", gold), (" 可领 ", cream), ("每日额外奖励", gold), ("。", cream)],
        160, 233, font=bmp_font, shadow_rgb=sh,
    )

    # Bottom 2-line crisp 12px SimSun mode-"1" bitmap body
    _draw_bitmap_rich_line(
        out,
        [("教团准备了", cream), ("丰富多样的支援礼盒", hi_cream), ("。", cream)],
        160, 366, font=bmp_font, shadow_rgb=(18, 4, 4),
    )
    _draw_bitmap_rich_line(
        out,
        [("点击", cream), ("【目录】", hi_cream), ("按钮即可查看详细礼盒内容。", cream)],
        160, 383, font=bmp_font, shadow_rgb=(18, 4, 4),
    )

    out_arr = np.asarray(out).copy()
    out_arr[:, :, 3] = 255
    return Image.fromarray(out_arr, "RGBA")


def _render_compact_label_line(
    text: str,
    bold_font: Path,
    size: int,
    fill: tuple[int, int, int],
    shadow: tuple[int, int, int],
) -> Image.Image:
    """Render razor-sharp 2-color compact label line (zero zlib bloat, zero AA fringe)."""
    sp = _render_ss_text(
        text, bold_font, size,
        fill=(fill[0], fill[1], fill[2], 255),
        shadow_rgba=(shadow[0], shadow[1], shadow[2], 255), shadow_off=(0, 1),
        scale=2, alpha_threshold=96,
    )
    a = np.asarray(sp).copy()
    on = a[:, :, 3] > 0
    lum = a[:, :, 0].astype(np.int16) * 3 + a[:, :, 1].astype(np.int16) * 6 + a[:, :, 2].astype(np.int16)
    mid = ((fill[0] + shadow[0]) * 3 + (fill[1] + shadow[1]) * 6 + (fill[2] + shadow[2])) // 2
    a[on & (lum >= mid), :3] = fill
    a[on & (lum < mid), :3] = shadow
    return Image.fromarray(a, "RGBA")


def _patch_label_6(im: Image.Image, bold_font: Path) -> Image.Image:
    out = Image.new("RGBA", im.size, (0, 0, 0, 0))
    l1 = _render_compact_label_line("在线30分钟", bold_font, 10, (255, 217, 134), (42, 20, 8))
    l2 = _render_compact_label_line("每日特别奖励", bold_font, 10, (255, 217, 134), (42, 20, 8))
    _composite_centered(out, l1, im.width // 2, 0)
    _composite_centered(out, l2, im.width // 2, 12)
    return out


def _patch_label_7(im: Image.Image, bold_font: Path) -> Image.Image:
    out = Image.new("RGBA", im.size, (0, 0, 0, 0))
    l1 = _render_compact_label_line("在线60分钟", bold_font, 10, (154, 232, 108), (20, 44, 14))
    l2 = _render_compact_label_line("额外奖励！", bold_font, 10, (255, 228, 138), (42, 24, 8))
    _composite_centered(out, l1, im.width // 2, 0)
    _composite_centered(out, l2, im.width // 2, 12)
    return out


def _patch_btn_bitmap(
    im: Image.Image,
    label: str,
    bmp_font: ImageFont.FreeTypeFont,
    *,
    keep: tuple[int, int, int, int],
    fill: tuple[int, int, int],
    shadow_rgb: tuple[int, int, int] | None = None,
    cy: int | None = None,
    y_shift: int = 0,
) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape
    kl, kt, kr, kb = keep
    left_s = arr[kt : h - kb, max(0, kl - 1) : kl + 2, :3]
    right_s = arr[kt : h - kb, max(0, w - kr - 2) : min(w, w - kr + 1), :3]
    row_rgb = np.median(np.concatenate([left_s, right_s], axis=1), axis=1).round().astype(np.uint8)
    arr[kt : h - kb, kl : w - kr, :3] = row_rgb[:, None, :]
    out = Image.fromarray(arr, "RGBA")
    target_cy = (h // 2 if cy is None else cy) + y_shift
    _draw_bitmap_text(out, label, w // 2, target_cy, fill, font=bmp_font, shadow_rgb=shadow_rgb, anchor="mm")
    return out


def build_localized_npk(source_npk: Path, preview_dir: Path | None = None) -> tuple[bytes, dict]:
    raw_npk = source_npk.read_bytes()
    if len(raw_npk) != EXPECTED_NPK_LEN:
        raise ValueError(f"unexpected NPK length {len(raw_npk)} != {EXPECTED_NPK_LEN}")
    if not verify_npk_header_sha256(raw_npk):
        raise ValueError(f"source NPK header SHA-256 invalid: {source_npk}")

    idx = atlas.index(source_npk)
    m_off, m_sz = idx[MAIN_IMG.casefold()]
    n_off, n_sz = idx[NUM_IMG.casefold()]
    if (m_off, m_sz) != (EXPECTED_MAIN_OFF, EXPECTED_MAIN_LEN):
        raise ValueError(f"unexpected main IMG layout: {(m_off, m_sz)}")
    if (n_off, n_sz) != (EXPECTED_NUM_OFF, EXPECTED_NUM_LEN):
        raise ValueError(f"unexpected numberset IMG layout: {(n_off, n_sz)}")

    main_raw = raw_npk[m_off : m_off + m_sz]
    num_raw = raw_npk[n_off : n_off + n_sz]

    bold_font = _resolve_bold_font()
    bmp_font = ImageFont.truetype(str(FONT_BITMAP), size=12)

    # Load official read-only NPC favor portraits (#324 Lucile, #288 flipped Oberith)
    fav_frames = atlas.split_img(atlas.member(DEFAULT_FAVOR_NPK, FAVOR_IMG))
    donor_lucile = fav_frames[324].image().convert("RGBA")
    donor_oberith = fav_frames[288].image().convert("RGBA").transpose(Image.Transpose.FLIP_LEFT_RIGHT)

    previews: dict[str, Image.Image] = {}

    patchers = {
        0: lambda im: _patch_main_00(im, bold_font, bmp_font, donor_lucile, donor_oberith, previews),
        6: lambda im: _patch_label_6(im, bold_font),
        7: lambda im: _patch_label_7(im, bold_font),
        8: lambda im: _patch_btn_bitmap(im, "领取", bmp_font, keep=(3, 3, 3, 3), fill=(255, 244, 188), shadow_rgb=(120, 72, 6)),
        9: lambda im: _patch_btn_bitmap(im, "领取", bmp_font, keep=(3, 3, 3, 3), fill=(255, 254, 200), shadow_rgb=(152, 98, 12)),
        10: lambda im: _patch_btn_bitmap(im, "领取", bmp_font, keep=(3, 3, 3, 3), fill=(255, 254, 200), shadow_rgb=(152, 98, 12), y_shift=1),
        11: lambda im: _patch_btn_bitmap(im, "领取", bmp_font, keep=(3, 3, 3, 3), fill=(206, 206, 210), shadow_rgb=(72, 72, 76)),
        14: lambda im: _patch_btn_bitmap(im, "目录", bmp_font, keep=(3, 6, 3, 3), fill=(58, 34, 4), cy=13),
        15: lambda im: _patch_btn_bitmap(im, "目录", bmp_font, keep=(3, 6, 3, 3), fill=(72, 42, 6), cy=13),
        16: lambda im: _patch_btn_bitmap(im, "目录", bmp_font, keep=(3, 6, 3, 3), fill=(72, 42, 6), cy=13, y_shift=1),
        17: lambda im: _patch_btn_bitmap(im, "目录", bmp_font, keep=(3, 6, 3, 3), fill=(46, 46, 50), cy=13),
    }

    stats: dict[str, int] = {}
    rebuilt_main, _ = repack_img_member_in_place(main_raw, patchers, img_name=MAIN_IMG, stats=stats)
    if len(rebuilt_main) != m_sz:
        raise AssertionError(f"main IMG size mismatch: {len(rebuilt_main)} != {m_sz}")
    if stats != {"lossless": len(patchers)}:
        raise AssertionError(f"main IMG not purely lossless: {stats}")

    buf = bytearray(raw_npk)
    buf[m_off : m_off + m_sz] = rebuilt_main
    new_npk = bytes(buf)
    if len(new_npk) != len(raw_npk):
        raise AssertionError("NPK length mismatch")
    if new_npk[n_off : n_off + n_sz] != num_raw:
        raise AssertionError("numberset IMG unexpectedly modified")
    if not verify_npk_header_sha256(new_npk):
        raise AssertionError("rebuilt NPK header SHA-256 invalid")

    dec = atlas.split_img(rebuilt_main)
    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)
        for name, pim in previews.items():
            pim.save(preview_dir / f"{name}.png")

        m0 = dec[0].image().convert("RGBA")
        m0.save(preview_dir / "main_00_localized.png")
        m0.crop((0, 0, 320, 140)).resize((640, 280), Image.Resampling.NEAREST).save(preview_dir / "main_00_zoom_top.png")

        # Contact sheet of labels & buttons
        osh = Image.new("RGBA", (360, 128), (44, 18, 18, 255))
        dr = ImageDraw.Draw(osh)
        items = [
            (6, 10, 18), (7, 100, 18),
            (8, 180, 18), (9, 228, 18), (10, 276, 18), (11, 180, 62),
            (14, 10, 74), (15, 52, 74), (16, 94, 74), (17, 136, 74),
        ]
        for fi, lx, ly in items:
            fim = dec[fi].image().convert("RGBA")
            osh.alpha_composite(fim, (lx, ly))
            dr.text((lx, ly - 12), f"#{fi}", fill=(255, 255, 140, 255))
        osh.save(preview_dir / "other_localized.png")

        # Full composite preview
        win = m0.copy()
        win.alpha_composite(dec[1].image().convert("RGBA"), (18, 254))
        win.alpha_composite(dec[2].image().convert("RGBA"), (62, 271))
        win.alpha_composite(dec[6].image().convert("RGBA"), (125, 294))
        win.alpha_composite(dec[7].image().convert("RGBA"), (248, 294))
        for ci in range(8):
            win.alpha_composite(dec[13 if ci == 7 else 12].image().convert("RGBA"), (10 + ci * 38, 404))
            win.alpha_composite(dec[14].image().convert("RGBA"), (12 + ci * 38, 452))
        win.save(preview_dir / "composite_window.png")

    report = {
        "source_npk": str(source_npk),
        "npk_len": len(new_npk),
        "header_sha256_valid": True,
        "main_img": {"off": m_off, "len": m_sz, "patched_count": len(patchers), "stats": stats},
        "numberset_untouched": True,
    }
    return new_npk, report


def apply_localization(
    source_npk: Path,
    npk_path: Path,
    backup_dir: Path,
    preview_dir: Path | None,
    dry_run: bool,
) -> dict:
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
    bak_path = backup_dir / f"{npk_path.name}.bak"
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

    # Verify untouched frames and numberset IMG bit-for-bit
    patched_ids = {0, 6, 7, 8, 9, 10, 11, 14, 15, 16, 17}
    src_m = atlas.split_img(atlas.member(source_npk, MAIN_IMG))
    dst_m = atlas.split_img(atlas.member(npk_path, MAIN_IMG))
    for i, (sf, df) in enumerate(zip(src_m, dst_m)):
        if isinstance(sf, atlas.Frame):
            if i not in patched_ids:
                if sf.image().tobytes() != df.image().tobytes():
                    raise AssertionError(f"untouched frame #{i} pixel mismatch")
            else:
                df.image()
    if atlas.member(source_npk, NUM_IMG) != atlas.member(npk_path, NUM_IMG):
        raise AssertionError("numberset IMG mismatch")

    patched_sha = atlas.digest(npk_path)
    manifest = {
        "mode": "apply",
        "target_npk": str(npk_path),
        "source_npk": str(source_npk),
        "backup_npk": str(bak_path),
        "source_sha256": source_sha,
        "patched_sha256": patched_sha,
        "updated_at": datetime.now(timezone.utc).isoformat(),
        **report,
    }
    (backup_dir / "manifest.json").write_text(
        json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    return manifest


def rollback_localization(source_npk: Path, npk_path: Path, backup_dir: Path) -> dict:
    bak_path = backup_dir / f"{npk_path.name}.bak"
    restore = source_npk if source_npk.exists() else bak_path
    if not restore.exists():
        raise FileNotFoundError(f"no backup NPK found at {source_npk} or {bak_path}")
    _ensure_dfo_closed()
    shutil.copy2(restore, npk_path)
    return {
        "mode": "rollback",
        "restored_from": str(restore),
        "restored_npk": str(npk_path),
        "sha256": atlas.digest(npk_path),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source-npk", type=Path, default=DEFAULT_SOURCE_NPK)
    parser.add_argument("--npk", type=Path, default=DEFAULT_NPK)
    parser.add_argument("--backup-dir", type=Path, default=DEFAULT_BACKUP_DIR)
    parser.add_argument("--preview-dir", type=Path, default=None)
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--dry-run", action="store_true")
    group.add_argument("--apply", action="store_true")
    group.add_argument("--rollback", action="store_true")
    args = parser.parse_args()

    if args.rollback:
        res = rollback_localization(args.source_npk, args.npk, args.backup_dir)
    else:
        res = apply_localization(
            args.source_npk,
            args.npk,
            args.backup_dir,
            args.preview_dir,
            dry_run=args.dry_run,
        )
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
