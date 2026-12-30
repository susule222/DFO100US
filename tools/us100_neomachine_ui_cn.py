# -*- coding: utf-8 -*-
"""100% lossless Simplified Chinese localizer for Neo: Capsule Machine UI.

Target NPK:
  `D:\\DNF\\client\\100US\\DFO\\ImagePacks2\\sprite_live_else_univ_2023_0221_neo_machine.NPK` (`4,449,152` bytes)

IMG members (all `kind=16` ARGB8888):
  - `sprite/live/else/univ/2023/0221_neo_machine/0221_neopackage.img` (`4,304,536` bytes, 87 frames)
    Localizes 18 frames (`#0, #12, #16..#31`); leaves 69 animation/capsule/VFX frames untouched.
  - `sprite/live/else/univ/2023/0221_neo_machine/0221_neopackage_cal.img` (`144,036` bytes, 1 frame)
    Localizes `#0` (`268x330`).

Strictly asserts exact byte lengths, valid 32-byte header SHA-256, and pure lossless repacking:
  - `pkg_stats == {"lossless": 18}`
  - `cal_stats == {"lossless": 1}`

Usage:
  python tools/us100_neomachine_ui_cn.py --dry-run --preview-dir runtime/neomachine-ui-preview
  python tools/us100_neomachine_ui_cn.py --apply --preview-dir runtime/neomachine-ui-preview
  python tools/us100_neomachine_ui_cn.py --rollback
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
    _ensure_dfo_closed,
    _is_dfo_running,
    dilate_4conn,
    dilate_8conn,
    laplace_inpaint,
)
from us100_dalbi_ui_cn import (  # noqa: E402
    _composite_centered,
    _dilate_n,
    _draw_bitmap_text,
    _render_ss_text,
)
from us100_localize_events_ui import (  # noqa: E402
    repack_img_member_in_place,
    verify_npk_header_sha256,
)

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_live_else_univ_2023_0221_neo_machine.NPK")
DEFAULT_BACKUP_DIR = REPO_ROOT / "runtime" / "neomachine-ui-backup"
DEFAULT_AW3_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_interface2_awakening3_awakening3_cha.NPK")
AW3_IMG = "sprite/interface2/awakening3/awakening3_cha/awakening3_cha.img"

PKG_IMG = "sprite/live/else/univ/2023/0221_neo_machine/0221_neopackage.img"
CAL_IMG = "sprite/live/else/univ/2023/0221_neo_machine/0221_neopackage_cal.img"

EXPECTED_NPK_LEN = 4_449_152
EXPECTED_PKG_OFF = 580
EXPECTED_PKG_LEN = 4_304_536
EXPECTED_CAL_OFF = 4_305_116
EXPECTED_CAL_LEN = 144_036

FONT_BITMAP = Path(r"C:\Windows\Fonts\simsun.ttc")
FONT_BOLD_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
)
FONT_SERIF_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Source Han Serif SC Heavy (TrueType).ttf"),
    Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
)


def _resolve_font(candidates: tuple[Path, ...], label: str) -> Path:
    for p in candidates:
        if p.is_file():
            return p
    raise FileNotFoundError(f"No {label} font found among: {candidates}")


def _draw_outlined_bitmap_centered(
    canvas: Image.Image,
    text: str,
    cx: int,
    y: int,
    color: tuple[int, int, int],
    outline_rgb: tuple[int, int, int],
    bmp_font: ImageFont.FreeTypeFont,
) -> None:
    """Stamp crisp 12px SimSun mode-'1' bitmap line with 1px 4-connected outline, centered at (cx, y)."""
    tmp = Image.new("1", (max(320, len(text) * 16 + 32), 30), 0)
    ImageDraw.Draw(tmp).text((4, 4), text, font=bmp_font, fill=1)
    bb = tmp.getbbox()
    if bb is None:
        return
    pad = 2
    m = np.asarray(tmp, dtype=bool)[bb[1] : bb[3], bb[0] : bb[2]]
    m = np.pad(m, ((pad, pad), (pad, pad)), mode="constant", constant_values=False)
    om = dilate_4conn(m) & (~m)
    bh, bw = m.shape
    px = int(round(cx - bw / 2.0))
    py = int(y) - pad

    arr = np.asarray(canvas).copy()
    h, w, _ = arr.shape

    def _stamp(mask: np.ndarray, rgb: tuple[int, int, int]) -> None:
        sy0 = max(0, -py)
        sx0 = max(0, -px)
        sy1 = min(bh, h - py)
        sx1 = min(bw, w - px)
        if sy1 <= sy0 or sx1 <= sx0:
            return
        sub = mask[sy0:sy1, sx0:sx1]
        dst = arr[py + sy0 : py + sy1, px + sx0 : px + sx1]
        dst[sub, 0] = rgb[0]
        dst[sub, 1] = rgb[1]
        dst[sub, 2] = rgb[2]
        dst[sub, 3] = 255

    _stamp(om, outline_rgb)
    _stamp(m, color)
    canvas.paste(Image.fromarray(arr, "RGBA"))


def _patch_pkg_00(im: Image.Image, bold_font: Path, bmp_font: ImageFont.FreeTypeFont) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape

    # 1. `Reward item list` (x=418..541, y=16..34) — keep ◆ diamonds at x=407..415 and x=544..552 untouched
    m = np.zeros((h, w), dtype=bool)
    r_roi = arr[16:34, 418:541]
    rr, rg, rb = r_roi[:, :, 0].astype(np.int16), r_roi[:, :, 1].astype(np.int16), r_roi[:, :, 2].astype(np.int16)
    m[16:34, 418:541] = dilate_8conn((rr > 66) | (rg > 56) | (rb > 48))
    arr = laplace_inpaint(arr, m, iterations=200, roi_slice=(slice(13, 37), slice(416, 543)))

    # 2. `Skip switch` (x=240..298, y=347..365)
    m2 = np.zeros((h, w), dtype=bool)
    s_roi = arr[347:365, 240:298]
    sr, sg, sb = s_roi[:, :, 0].astype(np.int16), s_roi[:, :, 1].astype(np.int16), s_roi[:, :, 2].astype(np.int16)
    m2[347:365, 240:298] = dilate_8conn((sr > 82) | (sg > 48) | (sb > 40))
    arr = laplace_inpaint(arr, m2, iterations=200, roi_slice=(slice(344, 368), slice(238, 300)))

    # 3. `Remain capsule :` (x=424..516, y=434..449) — keep chamfered border & dynamic count slot x>=518 untouched
    m3 = np.zeros((h, w), dtype=bool)
    c_roi = arr[434:449, 424:516]
    cr, cg, cb = c_roi[:, :, 0].astype(np.int16), c_roi[:, :, 1].astype(np.int16), c_roi[:, :, 2].astype(np.int16)
    m3[434:449, 424:516] = dilate_8conn((cr > 44) | (cg > 34) | (cb > 28))
    arr = laplace_inpaint(arr, m3, iterations=200, roi_slice=(slice(432, 451), slice(422, 518)))

    out = Image.fromarray(arr, "RGBA")
    hdr = _render_ss_text(
        "奖励道具列表", bold_font, 15,
        fill=(164, 146, 138, 255),
        shadow_rgba=(22, 18, 14, 195), shadow_off=(0, 1),
        scale=2, tracking=1.0,
    )
    _composite_centered(out, hdr, 479, 17)
    _draw_bitmap_text(out, "跳过动画", 269, 350, (168, 126, 114), font=bmp_font, shadow_rgb=(36, 14, 10), anchor="mt")
    _draw_bitmap_text(out, "剩余扭蛋：", 482, 436, (156, 120, 106), font=bmp_font, shadow_rgb=(14, 10, 8), anchor="mt")
    return out


def _render_donor_layer(
    donor_pil: Image.Image,
    canvas_size: tuple[int, int],
    scale: float,
    paste_pos: tuple[int, int],
) -> np.ndarray:
    """Scale and place high-res donor portrait onto a transparent canvas of `canvas_size` (w, h)."""
    nw = max(1, int(round(donor_pil.width * scale)))
    nh = max(1, int(round(donor_pil.height * scale)))
    scaled = donor_pil.resize((nw, nh), Image.Resampling.LANCZOS)
    canvas = Image.new("RGBA", canvas_size, (0, 0, 0, 0))
    canvas.paste(scaled, paste_pos)
    return np.asarray(canvas).copy()


def _refine_donor_pos(
    donor_pil: Image.Image,
    target_arr: np.ndarray,
    scale: float,
    base_pos: tuple[int, int],
    ref_box: tuple[int, int, int, int],
    radius: int = 2,
) -> tuple[int, int]:
    """Local ±radius MAE refinement locking sub-pixel donor placement onto untouched portrait pixels."""
    x0, y0, x1, y1 = ref_box
    h, w, _ = target_arr.shape
    tgt = target_arr[y0:y1, x0:x1, :3].astype(np.float32)
    best_pos = base_pos
    best_mae = 1e18
    nw = max(1, int(round(donor_pil.width * scale)))
    nh = max(1, int(round(donor_pil.height * scale)))
    scaled_arr = np.asarray(donor_pil.resize((nw, nh), Image.Resampling.LANCZOS))
    for dy in range(-radius, radius + 1):
        for dx in range(-radius, radius + 1):
            px, py = base_pos[0] + dx, base_pos[1] + dy
            sx0, sy0 = x0 - px, y0 - py
            sx1, sy1 = sx0 + (x1 - x0), sy0 + (y1 - y0)
            if sx0 < 0 or sy0 < 0 or sx1 > nw or sy1 > nh:
                continue
            patch = scaled_arr[sy0:sy1, sx0:sx1]
            am = patch[:, :, 3] > 200
            if am.sum() < 100:
                continue
            mae = float(np.abs(patch[:, :, :3].astype(np.float32)[am] - tgt[am]).mean())
            if mae < best_mae:
                best_mae = mae
                best_pos = (px, py)
    return best_pos


def _fit_affine_color(
    src_rgb: np.ndarray,
    dst_rgb: np.ndarray,
    valid_mask: np.ndarray,
    *,
    gain_bounds: tuple[float, float] = (0.15, 1.35),
) -> tuple[np.ndarray, np.ndarray]:
    """Per-channel least-squares `gain * src + bias` matching donor brightness/tint to target."""
    gain = np.ones(3, dtype=np.float32)
    bias = np.zeros(3, dtype=np.float32)
    if valid_mask.sum() < 40:
        return gain, bias
    for c in range(3):
        x = src_rgb[valid_mask, c].astype(np.float64)
        y = dst_rgb[valid_mask, c].astype(np.float64)
        A = np.vstack([x, np.ones_like(x)]).T
        g, b = np.linalg.lstsq(A, y, rcond=None)[0]
        g = float(np.clip(g, gain_bounds[0], gain_bounds[1]))
        # Re-center bias at clamped gain so mean brightness matches exactly
        b = float(np.mean(y) - g * np.mean(x))
        gain[c] = g
        bias[c] = np.clip(b, -60.0, 60.0)
    return gain, bias


def _apply_affine_color(rgb: np.ndarray, gain: np.ndarray, bias: np.ndarray) -> np.ndarray:
    return np.clip(np.round(rgb.astype(np.float32) * gain[None, None, :] + bias[None, None, :]), 0, 255).astype(np.uint8)


def _inpaint_diagonal_stripes(
    arr: np.ndarray,
    mask: np.ndarray,
    clean_box: tuple[int, int, int, int],
    roi_slice: tuple[slice, slice],
    iterations: int = 320,
    period: int = 3,
) -> np.ndarray:
    """Inpaint periodic 3px `(x - y) % 3` diagonal stripes cleanly with zero blurry smudge."""
    cx0, cy0, cx1, cy1 = clean_box
    patch = arr[cy0:cy1, cx0:cx1, :3].astype(np.float32)
    ph, pw, _ = patch.shape
    # Subtract 3px horizontal moving average to isolate pure stripe oscillation
    smooth = patch.copy()
    if pw >= 3:
        smooth[:, 1:-1, :] = (patch[:, :-2, :] + patch[:, 1:-1, :] + patch[:, 2:, :]) / 3.0
        smooth[:, 0, :] = smooth[:, 1, :]
        smooth[:, -1, :] = smooth[:, -2, :]
    resid = patch - smooth
    yy_c, xx_c = np.mgrid[cy0:cy1, cx0:cx1]
    phase_c = (xx_c - yy_c) % period
    delta = np.zeros((period, 3), dtype=np.float32)
    for k in range(period):
        mk = phase_c == k
        if mk.any():
            delta[k] = np.median(resid[mk], axis=0)
    # Zero-mean per channel so stripe re-injection never shifts base brightness
    delta -= delta.mean(axis=0, keepdims=True)

    # First run smooth Laplace diffusion for base color field
    base = laplace_inpaint(arr, mask, iterations=iterations, roi_slice=roi_slice)
    out = base.copy()
    h, w, _ = out.shape
    yy, xx = np.mgrid[0:h, 0:w]
    phase = (xx - yy) % period
    stripe_layer = delta[phase]  # (h, w, 3)

    # Re-inject crisp diagonal stripe strictly inside mask (respecting roi_slice bounds)
    sy, sx = roi_slice
    m_roi = np.zeros((h, w), dtype=bool)
    m_roi[sy, sx] = mask[sy, sx]
    out_rgb = out[:, :, :3].astype(np.float32)
    out_rgb[m_roi] = np.clip(np.round(out_rgb[m_roi] + stripe_layer[m_roi]), 0, 255)
    out[:, :, :3] = out_rgb.astype(np.uint8)
    return out


def _patch_pkg_12(
    im: Image.Image,
    bold_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
    donor_fmech: Image.Image,
    donor_witch: Image.Image,
    previews: dict[str, Image.Image] | None = None,
) -> Image.Image:
    """Restore crisp 3px diagonal stripes + official #27/#18 donor portraits, then stamp neon CN title."""
    orig = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = orig.shape
    m = np.zeros((h, w), dtype=bool)

    def _title_mask(roi: np.ndarray, *, protect_portrait: bool) -> np.ndarray:
        rr = roi[:, :, 0].astype(np.int16)
        rg = roi[:, :, 1].astype(np.int16)
        rb = roi[:, :, 2].astype(np.int16)
        purp = ((rb > rg + 20) & (rb > 88)) | ((rr > 132) & (rg < 86) & (rb > 60) & ((rr - rg) > 65))
        if protect_portrait:
            fill = (rr > 205) & (rg > 170) & (rb > 130) & _dilate_n(purp, 5, conn8=True)
            shad = (rr < 68) & (rg < 30) & (rb < 48) & _dilate_n(purp, 4, conn8=True)
        else:
            fill = (rr > 172) & (rg > 152)
            shad = (rr < 68) & (rg < 30) & (rb < 48) & _dilate_n(purp, 5, conn8=True)
        return dilate_8conn(purp | fill | shad)

    # Full title mask across center + left (`the`) + right (`ne`)
    m[1:50, 82:264] = _title_mask(orig[1:50, 82:264], protect_portrait=False)
    for x0, x1 in ((40, 84), (263, 300)):
        m[20:50, x0:x1] = _title_mask(orig[20:50, x0:x1], protect_portrait=True)

    # Step A: crisp 3px diagonal-striped background synthesis for title & date
    arr = _inpaint_diagonal_stripes(
        orig, m, clean_box=(92, 52, 116, 62), roi_slice=(slice(0, 52), slice(38, 302)), iterations=340
    )

    # Date strip cleanup (x=118..222, y=50..65) with crisp diagonal stripes
    md = np.zeros((h, w), dtype=bool)
    d = arr[50:65, 118:222]
    dr, dg, db = d[:, :, 0].astype(np.int16), d[:, :, 1].astype(np.int16), d[:, :, 2].astype(np.int16)
    d_core = (dr < 105) & (dg < 58) & (db < 84)
    d_glow = (dr > 155) & (dg > 72) & (db > 98) & _dilate_n(d_core, 3, conn8=True)
    md[50:65, 118:222] = dilate_8conn(d_core | d_glow)
    arr = _inpaint_diagonal_stripes(
        arr, md, clean_box=(92, 52, 116, 62), roi_slice=(slice(49, 66), slice(115, 225)), iterations=240
    )

    # Step B: right donor (#18 Neo: Witch) over masked `ne` pixels (x=250..302),
    # with smooth horizontal alpha feather matching Neople's original fade into the stripes.
    pos_r = _refine_donor_pos(donor_witch, orig, 0.5325, (183, -51), (298, 6, 336, 58), radius=2)
    layer_r = _render_donor_layer(donor_witch, (w, h), 0.5325, pos_r)
    ref_mask_r = np.zeros((h, w), dtype=bool)
    ref_mask_r[6:58, 298:336] = layer_r[6:58, 298:336, 3] > 220
    gain_r, bias_r = _fit_affine_color(layer_r[:, :, :3], orig[:, :, :3], ref_mask_r, gain_bounds=(0.75, 1.25))
    col_r = _apply_affine_color(layer_r[:, :, :3], gain_r, bias_r)
    xs_grid = np.arange(w, dtype=np.float32)[None, :, None]
    fade_r = np.clip((xs_grid - 252.0) / 18.0, 0.0, 1.0)
    m_r = np.zeros((h, w), dtype=bool)
    m_r[:, 250:302] = m[:, 250:302] & (layer_r[:, 250:302, 3] > 0)
    a_r = (layer_r[:, :, 3:4].astype(np.float32) / 255.0) * fade_r
    blended_r = np.clip(np.round(col_r.astype(np.float32) * a_r + arr[:, :, :3].astype(np.float32) * (1.0 - a_r)), 0, 255).astype(np.uint8)
    arr[:, :, :3][m_r] = blended_r[m_r]

    # Step C: left donor (#27 Neo: Female Mechanic) over masked `the` pixels (x=38..92),
    # excluding cool neutral mech backpack (both dark gray & shiny light plate!) + smooth right fade.
    pos_l = _refine_donor_pos(donor_fmech, orig, 0.545, (-92, -31), (4, 14, 36, 54), radius=2)
    layer_l = _render_donor_layer(donor_fmech, (w, h), 0.545, pos_l)
    ref_mask_l = np.zeros((h, w), dtype=bool)
    ref_mask_l[14:54, 4:36] = layer_l[14:54, 4:36, 3] > 220
    gain_l, bias_l = _fit_affine_color(layer_l[:, :, :3], orig[:, :, :3], ref_mask_l, gain_bounds=(0.75, 1.25))
    col_l = _apply_affine_color(layer_l[:, :, :3], gain_l, bias_l)
    lr, lg, lb = layer_l[:, :, 0].astype(np.int16), layer_l[:, :, 1].astype(np.int16), layer_l[:, :, 2].astype(np.int16)
    is_cool_mech = np.abs(lr - lb) < 28
    is_warm_hair_skin = (lr > lb + 22) & (~is_cool_mech)
    fade_l = np.clip((92.0 - xs_grid) / 18.0, 0.0, 1.0)
    m_l = np.zeros((h, w), dtype=bool)
    m_l[:, 38:92] = m[:, 38:92] & is_warm_hair_skin[:, 38:92] & (layer_l[:, 38:92, 3] > 16)
    # Strictly drop the stray upper-right mech shoulder plate near (x=82..92, y=0..24)
    m_l[:24, 82:] = False
    a_l = (layer_l[:, :, 3:4].astype(np.float32) / 255.0) * fade_l
    blended_l = np.clip(np.round(col_l.astype(np.float32) * a_l + arr[:, :, :3].astype(np.float32) * (1.0 - a_l)), 0, 255).astype(np.uint8)
    arr[:, :, :3][m_l] = blended_l[m_l]

    clean = Image.fromarray(arr, "RGBA")
    if previews is not None:
        previews["pkg_12_clean_bg"] = clean.copy()

    out = clean.copy()
    t1 = _render_ss_text(
        "邀你一起转动", bold_font, 16,
        gradient=((248, 255, 200), (182, 252, 162)),
        stroke_fill=(108, 66, 204, 255), stroke_width=2.0,
        shadow_rgba=(38, 12, 58, 215), shadow_off=(0, 2),
        scale=4, tracking=1.5,
    )
    t2 = _render_ss_text(
        "真·觉醒扭蛋机", bold_font, 24,
        gradient=((255, 246, 224), (255, 196, 168)),
        stroke_fill=(194, 42, 124, 255), stroke_width=2.4,
        shadow_rgba=(42, 8, 36, 235), shadow_off=(0, 2),
        scale=4, tracking=1.6,
    )
    _composite_centered(out, t1, 170, 0)
    _composite_centered(out, t2, 170, 18)
    _draw_outlined_bitmap_centered(out, "长期开放", 170, 52, (44, 14, 28), (238, 134, 182), bmp_font)
    return out


def _patch_insert_btn(
    im: Image.Image,
    serif_font: Path,
    *,
    fill: tuple[int, int, int],
    shadow: tuple[int, int, int, int],
    y_shift: int = 0,
) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape
    roi = arr[6:43, 8:70, :3].astype(np.float32)
    lum = roi[:, :, 0] * 0.299 + roi[:, :, 1] * 0.587 + roi[:, :, 2] * 0.114
    med = float(np.median(lum))
    bright = lum > med + 32
    dark = (lum < med - 18) & _dilate_n(bright, 2, conn8=True)
    m = np.zeros((h, w), dtype=bool)
    m[6:43, 8:70] = dilate_8conn(bright | dark)
    arr = laplace_inpaint(arr, m, iterations=220, roi_slice=(slice(5, 44), slice(7, 71)))

    out = Image.fromarray(arr, "RGBA")
    l1 = _render_ss_text(
        "投入", serif_font, 15,
        fill=(fill[0], fill[1], fill[2], 255),
        shadow_rgba=shadow, shadow_off=(0, 1),
        scale=2, tracking=2.0,
    )
    l2 = _render_ss_text(
        "硬币", serif_font, 15,
        fill=(fill[0], fill[1], fill[2], 255),
        shadow_rgba=shadow, shadow_off=(0, 1),
        scale=2, tracking=2.0,
    )
    _composite_centered(out, l1, w // 2, 7 + y_shift)
    _composite_centered(out, l2, w // 2, 25 + y_shift)
    return out


def _patch_reset_btn(
    im: Image.Image,
    serif_font: Path,
    *,
    fill: tuple[int, int, int],
    shadow: tuple[int, int, int, int],
    y_shift: int = 0,
) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape
    roi = arr[5:24, 10:63, :3].astype(np.float32)
    lum = roi[:, :, 0] * 0.299 + roi[:, :, 1] * 0.587 + roi[:, :, 2] * 0.114
    med = float(np.median(lum))
    bright = lum > med + 20
    dark = (lum < med - 14) & _dilate_n(bright, 2, conn8=True)
    m = np.zeros((h, w), dtype=bool)
    m[5:24, 10:63] = dilate_8conn(bright | dark)
    arr = laplace_inpaint(arr, m, iterations=220, roi_slice=(slice(4, 25), slice(8, 65)))

    out = Image.fromarray(arr, "RGBA")
    sp = _render_ss_text(
        "重置", serif_font, 15,
        fill=(fill[0], fill[1], fill[2], 255),
        shadow_rgba=shadow, shadow_off=(0, 1),
        scale=2, tracking=2.0,
    )
    _composite_centered(out, sp, w // 2, 6 + y_shift)
    return out


def _patch_toggle(
    im: Image.Image,
    label: str,
    bmp_font: ImageFont.FreeTypeFont,
    *,
    fill: tuple[int, int, int],
    shadow_rgb: tuple[int, int, int] | None = None,
) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape
    # Reconstruct each interior row cleanly from outer inner columns x=2..3 and x=17..18
    left_s = arr[2 : h - 2, 2:4, :3]
    right_s = arr[2 : h - 2, w - 4 : w - 2, :3]
    row_rgb = np.median(np.concatenate([left_s, right_s], axis=1), axis=1).round().astype(np.uint8)
    arr[2 : h - 2, 2 : w - 2, :3] = row_rgb[:, None, :]
    out = Image.fromarray(arr, "RGBA")
    _draw_bitmap_text(out, label, w // 2, h // 2, fill, font=bmp_font, shadow_rgb=shadow_rgb, anchor="mm")
    return out


def _patch_cal_00(
    im: Image.Image,
    bold_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
    donor_fmech: Image.Image,
    donor_witch: Image.Image,
    previews: dict[str, Image.Image] | None = None,
) -> Image.Image:
    """Localize `0221_neopackage_cal.img` (`268x330`) with crisp stripes + official #27/#18 donor portraits."""
    orig = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = orig.shape

    # 1. Top striped magenta-plum banner (y=2..68, x=4..264) using crisp 3px diagonal stripe reconstruction
    mt = np.zeros((h, w), dtype=bool)
    t = orig[2:52, 4:264]
    tr, tg, tb = t[:, :, 0].astype(np.int16), t[:, :, 1].astype(np.int16), t[:, :, 2].astype(np.int16)
    t_purp = ((tb > tg + 20) & (tb > 88)) | ((tr > 132) & (tg < 86) & (tb > 60) & ((tr - tg) > 65))
    t_fill = (tr > 172) & (tg > 152)
    t_shad = (tr < 68) & (tg < 30) & (tb < 48) & _dilate_n(t_purp, 5, conn8=True)
    mt[2:52, 4:264] = dilate_8conn(t_purp | t_fill | t_shad)
    dt = orig[50:67, 70:198]
    dr, dg, db = dt[:, :, 0].astype(np.int16), dt[:, :, 1].astype(np.int16), dt[:, :, 2].astype(np.int16)
    d_core = (dr < 105) & (dg < 58) & (db < 84)
    d_glow = (dr > 155) & (dg > 72) & (db > 98) & _dilate_n(d_core, 3, conn8=True)
    mt[50:67, 70:198] = dilate_8conn(d_core | d_glow)
    arr = _inpaint_diagonal_stripes(
        orig, mt, clean_box=(6, 2, 52, 16), roi_slice=(slice(0, 70), slice(2, 266)), iterations=280
    )

    # 2. Build tight English body text mask (strictly avoiding all 5 black item boxes!)
    mb_all = np.zeros((h, w), dtype=bool)
    for y0, y1 in ((80, 146), (188, 274)):
        b = orig[y0:y1, 6:262]
        br, bg, bb = b[:, :, 0].astype(np.int16), b[:, :, 1].astype(np.int16), b[:, :, 2].astype(np.int16)
        lum = br * 0.299 + bg * 0.587 + bb * 0.114
        sat = np.maximum(np.maximum(br, bg), bb) - np.minimum(np.minimum(br, bg), bb)
        b_core = ((lum > 112) & (sat < 85)) | ((br > 175) & (bg > 115) & (bb > 130))
        b_out = (lum < 42) & _dilate_n(b_core, 2, conn8=True)
        mb_all[y0:y1, 6:262] = dilate_8conn(b_core | b_out)

    # Base fallback behind dimmed portraits (for any spot where both donor alphas are 0)
    arr = laplace_inpaint(arr, mb_all, iterations=200, roi_slice=(slice(76, 278), slice(4, 264)))

    # 3. Restore dimmed Neo: Female Mechanic (#27, left) & Neo: Witch (#18, right) strictly inside mb_all!
    pos_l = _refine_donor_pos(donor_fmech, orig, 0.538, (-85, 48), (8, 150, 58, 205), radius=2)
    layer_l = _render_donor_layer(donor_fmech, (w, h), 0.538, pos_l)
    ref_l = np.zeros((h, w), dtype=bool)
    ref_l[150:205, 8:58] = (layer_l[150:205, 8:58, 3] > 220) & (~mb_all[150:205, 8:58])
    gain_l, bias_l = _fit_affine_color(layer_l[:, :, :3], orig[:, :, :3], ref_l, gain_bounds=(0.20, 0.90))
    col_l = _apply_affine_color(layer_l[:, :, :3], gain_l, bias_l)

    pos_r = _refine_donor_pos(donor_witch, orig, 0.505, (107, 34), (208, 150, 258, 205), radius=2)
    layer_r = _render_donor_layer(donor_witch, (w, h), 0.505, pos_r)
    ref_r = np.zeros((h, w), dtype=bool)
    ref_r[150:205, 208:258] = (layer_r[150:205, 208:258, 3] > 220) & (~mb_all[150:205, 208:258])
    gain_r, bias_r = _fit_affine_color(layer_r[:, :, :3], orig[:, :, :3], ref_r, gain_bounds=(0.20, 0.90))
    col_r = _apply_affine_color(layer_r[:, :, :3], gain_r, bias_r)

    # Composite left and right donors cleanly with smooth horizontal feather across x=122..146
    xs_c = np.arange(w, dtype=np.float32)[None, :, None]
    w_r = np.clip((xs_c - 122.0) / 24.0, 0.0, 1.0)
    a_l = (layer_l[:, :, 3:4].astype(np.float32) / 255.0) * (1.0 - w_r)
    a_r = (layer_r[:, :, 3:4].astype(np.float32) / 255.0) * w_r
    a_sum = a_l + a_r
    has_d = mb_all & (a_sum[:, :, 0] > 0.05)
    # Normalize blend where both overlap, fade softly onto base where only one has partial alpha
    base_rgb = arr[:, :, :3].astype(np.float32)
    denom = np.maximum(a_sum, 1.0)
    donor_mix = (col_l.astype(np.float32) * a_l + col_r.astype(np.float32) * a_r) / denom
    keep_base = np.clip(1.0 - a_sum, 0.0, 1.0)
    final_rgb = np.clip(np.round(donor_mix * np.minimum(a_sum, 1.0) + base_rgb * keep_base), 0, 255).astype(np.uint8)
    arr[:, :, :3][has_d] = final_rgb[has_d]

    clean = Image.fromarray(arr, "RGBA")
    if previews is not None:
        previews["cal_00_clean_bg"] = clean.copy()

    out = clean.copy()
    t1 = _render_ss_text(
        "邀你一起转动", bold_font, 14,
        gradient=((248, 255, 200), (182, 252, 162)),
        stroke_fill=(108, 66, 204, 255), stroke_width=1.8,
        shadow_rgba=(38, 12, 58, 215), shadow_off=(0, 2),
        scale=4, tracking=1.0, alpha_threshold=112,
    )
    t2 = _render_ss_text(
        "真·觉醒扭蛋机", bold_font, 20,
        gradient=((255, 246, 224), (255, 196, 168)),
        stroke_fill=(194, 42, 124, 255), stroke_width=2.0,
        shadow_rgba=(42, 8, 36, 235), shadow_off=(0, 2),
        scale=4, tracking=0.8, alpha_threshold=112,
    )
    _composite_centered(out, t1, 134, 3)
    _composite_centered(out, t2, 134, 20)
    _draw_outlined_bitmap_centered(out, "长期开放", 134, 52, (44, 14, 28), (238, 134, 182), bmp_font)

    white = (232, 224, 224)
    outline = (18, 10, 16)
    upper_lines = [
        "特别的扭蛋机降临阿拉德！",
        "前往赛丽亚房间寻找黎明赛丽亚，",
        "消耗「真·觉醒扭蛋机硬币」",
        "即可启动扭蛋机抽取丰厚奖励！",
    ]
    lower_lines = [
        "如何获取「真·觉醒扭蛋机硬币」？",
        "可通过购买真·觉醒礼包获得，",
        "开启真·觉醒礼包额外礼盒",
        "也可同步获取扭蛋机硬币！",
    ]
    for i, line in enumerate(upper_lines):
        _draw_outlined_bitmap_centered(out, line, 134, 85 + i * 15, white, outline, bmp_font)
    for i, line in enumerate(lower_lines):
        _draw_outlined_bitmap_centered(out, line, 134, 198 + i * 16, white, outline, bmp_font)

    return out


def build_localized_npk(source_npk: Path, preview_dir: Path | None = None) -> tuple[bytes, dict]:
    raw_npk = source_npk.read_bytes()
    if len(raw_npk) != EXPECTED_NPK_LEN:
        raise ValueError(f"unexpected NPK length {len(raw_npk)} != {EXPECTED_NPK_LEN}")
    if not verify_npk_header_sha256(raw_npk):
        raise ValueError(f"source NPK header SHA-256 invalid: {source_npk}")

    idx = atlas.index(source_npk)
    pkg_off, pkg_sz = idx[PKG_IMG.casefold()]
    cal_off, cal_sz = idx[CAL_IMG.casefold()]
    if (pkg_off, pkg_sz) != (EXPECTED_PKG_OFF, EXPECTED_PKG_LEN):
        raise ValueError(f"unexpected pkg layout: {(pkg_off, pkg_sz)}")
    if (cal_off, cal_sz) != (EXPECTED_CAL_OFF, EXPECTED_CAL_LEN):
        raise ValueError(f"unexpected cal layout: {(cal_off, cal_sz)}")

    pkg_raw = raw_npk[pkg_off : pkg_off + pkg_sz]
    cal_raw = raw_npk[cal_off : cal_off + cal_sz]

    bold_font = _resolve_font(FONT_BOLD_CANDIDATES, "bold CJK")
    serif_font = _resolve_font(FONT_SERIF_CANDIDATES, "serif CJK")
    bmp_font = ImageFont.truetype(str(FONT_BITMAP), size=12)

    # Load official read-only 3rd Awakening donor portraits (#27 Neo: F.Mechanic, #18 Neo: Witch)
    aw3_frames = atlas.split_img(atlas.member(DEFAULT_AW3_NPK, AW3_IMG))
    donor_fmech = aw3_frames[27].image().convert("RGBA")
    donor_witch = aw3_frames[18].image().convert("RGBA")

    previews: dict[str, Image.Image] = {}

    pkg_patchers = {
        0: lambda im: _patch_pkg_00(im, bold_font, bmp_font),
        12: lambda im: _patch_pkg_12(im, bold_font, bmp_font, donor_fmech, donor_witch, previews),
        16: lambda im: _patch_insert_btn(im, serif_font, fill=(234, 244, 206), shadow=(6, 46, 24, 220)),
        17: lambda im: _patch_insert_btn(im, serif_font, fill=(242, 250, 224), shadow=(8, 76, 40, 220)),
        18: lambda im: _patch_insert_btn(im, serif_font, fill=(242, 250, 224), shadow=(8, 76, 40, 220), y_shift=1),
        19: lambda im: _patch_insert_btn(im, serif_font, fill=(214, 214, 214), shadow=(36, 36, 36, 220)),
        20: lambda im: _patch_reset_btn(im, serif_font, fill=(210, 166, 144), shadow=(48, 18, 10, 220)),
        21: lambda im: _patch_reset_btn(im, serif_font, fill=(232, 186, 152), shadow=(82, 28, 14, 220)),
        22: lambda im: _patch_reset_btn(im, serif_font, fill=(232, 186, 152), shadow=(82, 28, 14, 220), y_shift=1),
        23: lambda im: _patch_reset_btn(im, serif_font, fill=(168, 168, 168), shadow=(36, 36, 36, 220)),
        24: lambda im: _patch_toggle(im, "开", bmp_font, fill=(196, 136, 134)),
        25: lambda im: _patch_toggle(im, "开", bmp_font, fill=(208, 148, 144)),
        26: lambda im: _patch_toggle(im, "开", bmp_font, fill=(208, 148, 144)),
        27: lambda im: _patch_toggle(im, "开", bmp_font, fill=(255, 242, 208), shadow_rgb=(120, 48, 8)),
        28: lambda im: _patch_toggle(im, "关", bmp_font, fill=(196, 136, 134)),
        29: lambda im: _patch_toggle(im, "关", bmp_font, fill=(208, 148, 144)),
        30: lambda im: _patch_toggle(im, "关", bmp_font, fill=(208, 148, 144)),
        31: lambda im: _patch_toggle(im, "关", bmp_font, fill=(255, 242, 208), shadow_rgb=(120, 48, 8)),
    }
    cal_patchers = {
        0: lambda im: _patch_cal_00(im, bold_font, bmp_font, donor_fmech, donor_witch, previews),
    }

    pkg_stats: dict[str, int] = {}
    rebuilt_pkg, _ = repack_img_member_in_place(pkg_raw, pkg_patchers, img_name=PKG_IMG, stats=pkg_stats)
    if len(rebuilt_pkg) != pkg_sz:
        raise AssertionError(f"pkg IMG size mismatch: {len(rebuilt_pkg)} != {pkg_sz}")
    if pkg_stats != {"lossless": len(pkg_patchers)}:
        raise AssertionError(f"pkg IMG not purely lossless: {pkg_stats}")

    cal_stats: dict[str, int] = {}
    rebuilt_cal, _ = repack_img_member_in_place(cal_raw, cal_patchers, img_name=CAL_IMG, stats=cal_stats)
    if len(rebuilt_cal) != cal_sz:
        raise AssertionError(f"cal IMG size mismatch: {len(rebuilt_cal)} != {cal_sz}")
    if cal_stats != {"lossless": len(cal_patchers)}:
        raise AssertionError(f"cal IMG not purely lossless: {cal_stats}")

    buf = bytearray(raw_npk)
    buf[pkg_off : pkg_off + pkg_sz] = rebuilt_pkg
    buf[cal_off : cal_off + cal_sz] = rebuilt_cal
    new_npk = bytes(buf)
    if len(new_npk) != len(raw_npk):
        raise AssertionError("NPK length mismatch")
    if not verify_npk_header_sha256(new_npk):
        raise AssertionError("rebuilt NPK header SHA-256 invalid")

    pkg_dec = atlas.split_img(rebuilt_pkg)
    cal_dec = atlas.split_img(rebuilt_cal)

    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)
        for name, pim in previews.items():
            pim.save(preview_dir / f"{name}.png")

        p0 = pkg_dec[0].image().convert("RGBA")
        p12 = pkg_dec[12].image().convert("RGBA")
        c0 = cal_dec[0].image().convert("RGBA")
        p0.save(preview_dir / "pkg_00_localized.png")
        p12.save(preview_dir / "pkg_12_localized.png")
        c0.save(preview_dir / "cal_00_localized.png")
        p12.resize((p12.width * 2, p12.height * 2), Image.Resampling.NEAREST).save(preview_dir / "pkg_12_zoom.png")

        # Controls contact sheet
        sh = Image.new("RGBA", (420, 196), (32, 24, 22, 255))
        dr = ImageDraw.Draw(sh)
        layout = [
            (16, 10, 18), (17, 102, 18), (18, 194, 18), (19, 286, 18),
            (20, 10, 86), (21, 95, 86), (22, 180, 86), (23, 265, 86),
            (24, 10, 134), (25, 42, 134), (26, 74, 134), (27, 106, 134),
            (28, 10, 168), (29, 42, 168), (30, 74, 168), (31, 106, 168),
        ]
        for fi, lx, ly in layout:
            fim = pkg_dec[fi].image().convert("RGBA")
            sh.alpha_composite(fim, (lx, ly))
            dr.text((lx, ly - 12), f"#{fi}", fill=(255, 255, 140, 255))
        sh.save(preview_dir / "pkg_controls_localized.png")

        # Composite window preview matching real screenshot layout
        win = p0.copy()
        win.alpha_composite(p12, (8, 22))
        win.alpha_composite(pkg_dec[16].image().convert("RGBA"), (20, 405))
        win.alpha_composite(pkg_dec[20].image().convert("RGBA"), (442, 460))
        win.alpha_composite(pkg_dec[24].image().convert("RGBA"), (301, 349))
        win.alpha_composite(pkg_dec[31].image().convert("RGBA"), (322, 349))
        win.save(preview_dir / "composite_window.png")

    report = {
        "source_npk": str(source_npk),
        "npk_len": len(new_npk),
        "header_sha256_valid": True,
        "pkg_img": {"off": pkg_off, "len": pkg_sz, "patched_count": len(pkg_patchers), "stats": pkg_stats},
        "cal_img": {"off": cal_off, "len": cal_sz, "patched_count": len(cal_patchers), "stats": cal_stats},
    }
    return new_npk, report


def apply_localization(
    npk_path: Path,
    backup_dir: Path,
    preview_dir: Path | None,
    dry_run: bool,
) -> dict:
    bak_path = backup_dir / f"{npk_path.name}.bak"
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

    # Verify untouched frames bit-for-bit
    patched_pkg_ids = {0, 12, *range(16, 32)}
    src_pkg = atlas.split_img(atlas.member(source_npk, PKG_IMG))
    dst_pkg = atlas.split_img(atlas.member(npk_path, PKG_IMG))
    for i, (sf, df) in enumerate(zip(src_pkg, dst_pkg)):
        if isinstance(sf, atlas.Frame):
            if i not in patched_pkg_ids:
                if sf.image().tobytes() != df.image().tobytes():
                    raise AssertionError(f"untouched pkg frame #{i} pixel mismatch")
            else:
                df.image()
    dst_cal = atlas.split_img(atlas.member(npk_path, CAL_IMG))
    dst_cal[0].image()

    patched_sha = atlas.digest(npk_path)
    manifest = {
        "mode": "apply",
        "target_npk": str(npk_path),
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
