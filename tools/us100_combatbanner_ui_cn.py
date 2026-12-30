# -*- coding: utf-8 -*-
"""Localize the US100 Arena Season 6 channel banner into Simplified Chinese.

Patches `sprite/interface2/channel/channelselect/combatbanner/combatbanner.img` inside
`sprite_interface2_channel_channelselect_combatbanner.NPK` in-place:
  - Keeps `combatbanner2.img` (used read-only as bottom-bar character donor at dy=+2, dx=0)
    and `dpl_channel.img` (90 frames) bit-for-bit untouched.
  - Restores the left smoky background behind `ARENA` / `SEASON` via harmonic Laplace
    diffusion strictly inside `x < 186` (preserving the fiery `6` + glow bit-identically).
  - Restores the bottom-right dark bar behind `You can use new characters to enjoy fighting.`
    using `combatbanner2.img`-calibrated recovery + dark-bar-bounded (`y=67..83`) Laplace
    diffusion strictly inside the exact 1px 4-connected outline mask.
  - Renders 4x-supersampled slanted metallic-to-ember `决斗场`, fiery `第` / `季` flanking
    the untouched fiery `6`, and crisp 12px SimSun mode-"1" bitmap bottom-right text
    `可使用新角色畅享决斗乐趣。` with exact 1px 4-connected black outline.
  - Packs losslessly into the exact original `109392`-byte zlib slot, preserving NPK length
    (`6402793`), 32-byte header SHA-256, and `NpkIndex.etc` offsets.

Usage:
  python tools/us100_combatbanner_ui_cn.py --dry-run --preview-dir runtime/combatbanner-ui-preview
  python tools/us100_combatbanner_ui_cn.py --apply --preview-dir runtime/combatbanner-ui-preview
  python tools/us100_combatbanner_ui_cn.py --rollback
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import shutil
import struct
import subprocess
import sys

import numpy as np
from PIL import Image, ImageDraw, ImageFilter, ImageFont

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
from us100_quest_act import inflate_exact  # noqa: E402
from us100_localize_events_ui import (  # noqa: E402
    _try_compress_exact_any_hdr,
    encode_pixels_native,
    verify_npk_header_sha256,
)

DEFAULT_NPK = Path(
    r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_interface2_channel_channelselect_combatbanner.NPK"
)
DEFAULT_BACKUP_DIR = Path(__file__).resolve().parent.parent / "runtime" / "combatbanner-ui-backup"
DEFAULT_LOGO_FONT = Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf")
DEFAULT_BITMAP_FONT = Path(r"C:\Windows\Fonts\simsun.ttc")

TARGET_IMG = "sprite/interface2/channel/channelselect/combatbanner/combatbanner.img"
DONOR_IMG = "sprite/interface2/channel/channelselect/combatbanner/combatbanner2.img"

TITLE_TEXT = "决斗场"
PREFIX_TEXT = "第"
SUFFIX_TEXT = "季"
BOTTOM_TEXT = "可使用新角色畅享决斗乐趣。"

BOTTOM_FILL_RGB = (164, 115, 71)
BOTTOM_FILL_RGBA = (164, 115, 71, 255)
OUTLINE_BLACK = (0, 0, 0, 255)

ARENA_RAMP = (
    (0.00, (78, 152, 148)),
    (0.24, (142, 198, 162)),
    (0.45, (122, 156, 138)),
    (0.66, (198, 162, 114)),
    (0.85, (226, 138, 86)),
    (1.00, (248, 188, 102)),
)
SEASON_RAMP = (
    (0.00, (235, 168, 72)),
    (0.50, (216, 126, 52)),
    (1.00, (196, 98, 40)),
)


def _is_dfo_running() -> bool:
    out = subprocess.run(
        ["tasklist", "/FI", "IMAGENAME eq DFO.exe", "/NH"],
        capture_output=True,
        text=True,
        check=False,
    )
    return "DFO.exe" in (out.stdout or "")


def _ensure_dfo_closed() -> None:
    if _is_dfo_running():
        raise RuntimeError(
            "DFO.exe is currently running; please close DFO.exe before applying or rolling back the NPK."
        )


def dilate_4conn(mask: np.ndarray) -> np.ndarray:
    """1px 4-connected binary dilation using pure numpy."""
    h, w = mask.shape
    out = mask.copy()
    if h > 1:
        out[1:, :] |= mask[:-1, :]
        out[:-1, :] |= mask[1:, :]
    if w > 1:
        out[:, 1:] |= mask[:, :-1]
        out[:, :-1] |= mask[:, 1:]
    return out


def dilate_8conn(mask: np.ndarray) -> np.ndarray:
    """1px 8-connected binary dilation using pure numpy."""
    h, w = mask.shape
    out = np.zeros_like(mask, dtype=bool)
    for dy in (-1, 0, 1):
        for dx in (-1, 0, 1):
            y0, y1 = max(0, dy), h + min(0, dy)
            x0, x1 = max(0, dx), w + min(0, dx)
            out[y0:y1, x0:x1] |= mask[y0 - dy : y1 - dy, x0 - dx : x1 - dx]
    return out


def laplace_inpaint(
    rgb_arr: np.ndarray,
    mask: np.ndarray,
    iterations: int = 250,
    roi_slice: tuple[slice, slice] | None = None,
) -> np.ndarray:
    """Pure-numpy harmonic boundary diffusion strictly inside `mask` (bounded to `roi_slice`)."""
    out = rgb_arr.copy()
    if roi_slice is not None:
        sy, sx = roi_slice
        sub_rgb = out[sy, sx, :3].astype(np.float64)
        sub_mask = mask[sy, sx].astype(bool)
    else:
        sub_rgb = out[:, :, :3].astype(np.float64)
        sub_mask = mask.astype(bool)

    if not sub_mask.any():
        return out

    h, w, _ = sub_rgb.shape
    # Initialize masked interior with mean of immediate known neighbors for faster convergence
    known = ~sub_mask
    if known.any():
        init_color = sub_rgb[known].mean(axis=0)
        sub_rgb[sub_mask] = init_color

    u = sub_rgb.copy()
    for _ in range(iterations):
        # Pad by edge replication strictly within ROI so pixels outside ROI never bleed in
        p = np.pad(u, ((1, 1), (1, 1), (0, 0)), mode="edge")
        avg = 0.25 * (p[:-2, 1:-1] + p[2:, 1:-1] + p[1:-1, :-2] + p[1:-1, 2:])
        u[sub_mask] = avg[sub_mask]

    res = np.clip(np.round(u), 0, 255).astype(np.uint8)
    if roi_slice is not None:
        out[sy, sx, :3] = res
    else:
        out[:, :, :3] = res
    return out


def _eval_color_ramp(
    height: int,
    stops: tuple[tuple[float, tuple[int, int, int]], ...],
) -> np.ndarray:
    """Return (height, 3) float32 vertical color ramp interpolated across stops."""
    ts = np.array([s[0] for s in stops], dtype=np.float32)
    cols = np.array([s[1] for s in stops], dtype=np.float32)
    y_t = np.linspace(0.0, 1.0, max(1, height), dtype=np.float32)
    ramp = np.empty((max(1, height), 3), dtype=np.float32)
    for c in range(3):
        ramp[:, c] = np.interp(y_t, ts, cols[:, c])
    return ramp


def _check_font_glyphs(font: ImageFont.FreeTypeFont, texts: list[str]) -> None:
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


def render_bitmap_line(text: str, font: ImageFont.FreeTypeFont) -> np.ndarray:
    """Render single line with SimSun 12px mode-'1' bitmap strike, tightly cropped to bbox."""
    canvas_w = max(320, len(text) * 16 + 32)
    tmp = Image.new("1", (canvas_w, 30), 0)
    ImageDraw.Draw(tmp).text((4, 4), text, font=font, fill=1)
    bbox = tmp.getbbox()
    if bbox is None:
        raise ValueError(f"empty bitmap rendered for {text!r}")
    x0, y0, x1, y1 = bbox
    return np.asarray(tmp, dtype=bool)[y0:y1, x0:x1]


def render_slanted_logo(
    text: str,
    font_path: Path,
    font_size: int,
    tracking: float,
    shear: float,
    ramp_stops: tuple[tuple[float, tuple[int, int, int]], ...],
    rim_rgba: tuple[int, int, int, int],
    shadow_rgba: tuple[int, int, int, int],
    shadow_off: tuple[int, int],
    bevel: bool = True,
) -> Image.Image:
    """Render a 4x-supersampled slanted metallic/fiery RGBA logo sprite."""
    scale = 4
    ft = ImageFont.truetype(str(font_path), size=font_size * scale)
    _check_font_glyphs(ft, [text])

    # Measure individual glyphs
    glyphs: list[tuple[Image.Image, int, int]] = []
    min_top = 10**9
    max_bot = -10**9
    for ch in text:
        bb = ft.getbbox(ch)
        adv = ft.getlength(ch)
        gw = max(1, int(np.ceil(max(adv, bb[2]) + 4)))
        min_top = min(min_top, bb[1])
        max_bot = max(max_bot, bb[3])
        glyphs.append((ch, bb, gw))

    total_h = (max_bot - min_top) + 20 * scale
    total_w = sum(int(round(ft.getlength(ch))) for ch in text) + int(
        round(tracking * scale * max(0, len(text) - 1))
    ) + 24 * scale

    hi = Image.new("L", (total_w, total_h), 0)
    draw = ImageDraw.Draw(hi)
    cx = 12 * scale
    cy = 10 * scale - min_top
    for ch in text:
        draw.text((cx, cy), ch, font=ft, fill=255)
        cx += ft.getlength(ch) + tracking * scale

    # Forward italic shear: x_src = x_dst + shear * (y_dst - h/2) -> tops lean right
    mid_y = total_h * 0.5
    coeffs = (1.0, shear, -shear * mid_y, 0.0, 1.0, 0.0)
    sheared = hi.transform(
        (total_w, total_h),
        Image.Transform.AFFINE,
        coeffs,
        resample=Image.Resampling.BICUBIC,
    )
    bb = sheared.getbbox()
    if bb is None:
        raise ValueError(f"empty sheared logo for {text!r}")

    # Pad slightly before downscaling so edges never clip
    pad = 2 * scale
    x0 = max(0, bb[0] - pad)
    y0 = max(0, bb[1] - pad)
    x1 = min(total_w, bb[2] + pad)
    y1 = min(total_h, bb[3] + pad)
    cropped = sheared.crop((x0, y0, x1, y1))

    # Ensure dimensions divisible cleanly for downscale
    dw = max(1, int(round(cropped.width / scale)))
    dh = max(1, int(round(cropped.height / scale)))
    alpha_im = cropped.resize((dw, dh), resample=Image.Resampling.LANCZOS)
    alpha = np.asarray(alpha_im, dtype=np.float32) / 255.0

    # Colorize interior with vertical gradient
    ys_nz = np.where(alpha.max(axis=1) > 0.1)[0]
    y_top = int(ys_nz[0]) if len(ys_nz) else 0
    y_bot = int(ys_nz[-1]) if len(ys_nz) else dh - 1
    span_h = max(1, y_bot - y_top + 1)
    ramp_span = _eval_color_ramp(span_h, ramp_stops)
    ramp_full = np.empty((dh, 3), dtype=np.float32)
    for y in range(dh):
        idx = int(np.clip(y - y_top, 0, span_h - 1))
        ramp_full[y] = ramp_span[idx]
    rgb = np.broadcast_to(ramp_full[:, None, :], (dh, dw, 3)).copy()

    if bevel:
        # Subtle brushed-metal horizontal wave shading (+/-5)
        wave = 5.0 * np.cos(np.linspace(0.0, 2.0 * np.pi, span_h, dtype=np.float32))
        wave_full = np.zeros((dh,), dtype=np.float32)
        for y in range(dh):
            wave_full[y] = wave[int(np.clip(y - y_top, 0, span_h - 1))]
        rgb += wave_full[:, None, None]

        # Top-edge specular highlight & warm bottom rim glow
        shift_down = np.vstack([np.zeros((1, dw), dtype=np.float32), alpha[:-1, :]])
        shift_up = np.vstack([alpha[1:, :], np.zeros((1, dw), dtype=np.float32)])
        top_edge = np.clip(alpha - shift_down, 0.0, 1.0)
        bot_edge = np.clip(alpha - shift_up, 0.0, 1.0)
        rgb += top_edge[:, :, None] * 22.0
        rgb[:, :, 0] += bot_edge * 20.0
        rgb[:, :, 1] += bot_edge * 10.0

    rgb_u8 = np.clip(np.round(rgb), 0, 255).astype(np.uint8)
    a_u8 = np.clip(np.round(alpha * 255.0), 0, 255).astype(np.uint8)
    glyph_im = Image.fromarray(np.dstack([rgb_u8, a_u8]), "RGBA")

    # Build final sprite canvas with room for rim + shadow
    sx, sy = shadow_off
    pad_l = 3
    pad_t = 3
    pad_r = 3 + max(0, sx)
    pad_b = 3 + max(0, sy)
    cw, ch = dw + pad_l + pad_r, dh + pad_t + pad_b

    out = Image.new("RGBA", (cw, ch), (0, 0, 0, 0))

    # 1. Soft drop shadow
    sh_alpha = Image.new("L", (cw, ch), 0)
    sh_alpha.paste(alpha_im, (pad_l + sx, pad_t + sy))
    sh_alpha = sh_alpha.filter(ImageFilter.GaussianBlur(1.2))
    sh_a = np.asarray(sh_alpha, dtype=np.float32) / 255.0 * (shadow_rgba[3] / 255.0)
    sh_layer = Image.new("RGBA", (cw, ch), (*shadow_rgba[:3], 255))
    sh_layer.putalpha(Image.fromarray(np.clip(np.round(sh_a * 255.0), 0, 255).astype(np.uint8), "L"))
    out.alpha_composite(sh_layer)

    # 2. 1px dark rim (dilate(alpha) - alpha)
    full_a = np.zeros((ch, cw), dtype=np.float32)
    full_a[pad_t : pad_t + dh, pad_l : pad_l + dw] = alpha
    dil_a = np.zeros_like(full_a)
    for dy in (-1, 0, 1):
        for dx in (-1, 0, 1):
            y0s, y1s = max(0, dy), ch + min(0, dy)
            x0s, x1s = max(0, dx), cw + min(0, dx)
            dil_a[y0s:y1s, x0s:x1s] = np.maximum(
                dil_a[y0s:y1s, x0s:x1s],
                full_a[y0s - dy : y1s - dy, x0s - dx : x1s - dx],
            )
    rim_a = np.clip(dil_a - full_a, 0.0, 1.0) * (rim_rgba[3] / 255.0)
    rim_layer = Image.new("RGBA", (cw, ch), (*rim_rgba[:3], 255))
    rim_layer.putalpha(Image.fromarray(np.clip(np.round(rim_a * 255.0), 0, 255).astype(np.uint8), "L"))
    out.alpha_composite(rim_layer)

    # 3. Glyph fill
    out.alpha_composite(glyph_im, (pad_l, pad_t))
    return out


def _sprite_visible_bbox(im: Image.Image, alpha_thresh: int = 128) -> tuple[int, int, int, int]:
    a = np.asarray(im, dtype=np.uint8)[:, :, 3]
    ys, xs = np.where(a >= alpha_thresh)
    if not len(ys):
        return (0, 0, im.width, im.height)
    return (int(xs.min()), int(ys.min()), int(xs.max()) + 1, int(ys.max()) + 1)


def restore_combatbanner_background(im1: np.ndarray, im2: np.ndarray) -> tuple[np.ndarray, dict]:
    """Restore clean background on combatbanner.img preserving fiery 6 and untouched pixels."""
    clean = im1.copy()

    # 1. Left side: erase ARENA (y=14..55, x=12..185) including its dark drop-shadow pixels,
    #    and SEASON (y=61..73, x=135..185), keeping x >= 186 completely untouched (fiery 6 + glow)!
    left_mask = np.zeros(clean.shape[:2], dtype=bool)
    arena_roi = im1[14:56, 12:186, :3].astype(np.float32)
    a_sat = arena_roi.max(axis=2) - arena_roi.min(axis=2)
    a_lum = arena_roi.mean(axis=2)
    # Tight glyph + glow + dark drop shadow mask (prevents dark shadow border bleeding)
    a_dirty = (a_sat > 11.0) | (a_lum > 45.0) | (a_lum < 18.0)
    a_dirty = dilate_8conn(dilate_8conn(a_dirty))
    left_mask[14:56, 12:186] = a_dirty

    seas_roi = im1[60:74, 135:186, :3].astype(np.float32)
    s_sat = seas_roi.max(axis=2) - seas_roi.min(axis=2)
    s_lum = seas_roi.mean(axis=2)
    s_dirty = (s_sat > 16.0) | (s_lum > 54.0)
    s_dirty = dilate_8conn(s_dirty)
    left_mask[60:74, 135:186] = s_dirty

    clean = laplace_inpaint(
        clean,
        left_mask,
        iterations=400,
        roi_slice=(slice(8, 78), slice(6, 188)),
    )

    # 2. Bottom-right bar: exact English text + 4-conn black outline + 0.415x diagonal corners
    sy0, sy1, sx0, sx1 = 67, 84, 340, 580
    diag_alpha_keep = 0.415  # measured uniform multiplier on (dil8 \ dil4): R=0.409 G=0.417 B=0.419
    sub1 = im1[sy0:sy1, sx0:sx1].copy().astype(np.float64)
    is_t1 = (
        (im1[sy0:sy1, sx0:sx1, 0] == BOTTOM_FILL_RGB[0])
        & (im1[sy0:sy1, sx0:sx1, 1] == BOTTOM_FILL_RGB[1])
        & (im1[sy0:sy1, sx0:sx1, 2] == BOTTOM_FILL_RGB[2])
    )
    fill_count = int(is_t1.sum())
    if fill_count != 495:
        raise ValueError(f"unexpected bottom fill pixel count: {fill_count} (expected 495)")
    dil4_1 = is_t1 | dilate_4conn(is_t1)
    dil8_1 = is_t1 | dilate_8conn(is_t1)
    ring_count = int((dil4_1 & ~is_t1).sum())
    if ring_count != 896:
        raise ValueError(f"unexpected bottom 4-conn ring count: {ring_count} (expected 896)")
    diag_1 = dil8_1 & (~dil4_1)

    # Analytically invert the uniform 0.415x darkening on im1 diagonal corners
    sub1[diag_1, :3] = np.clip(sub1[diag_1, :3] / diag_alpha_keep, 0.0, 255.0)

    # Donor combatbanner2.img aligned at dy=+2, dx=0 -> im2[69:86, 340:580]
    sub2_u8 = im2[sy0 + 2 : sy1 + 2, sx0:sx1]
    sub2 = sub2_u8.copy().astype(np.float64)
    is_t2 = (
        (sub2_u8[:, :, 0] == BOTTOM_FILL_RGB[0])
        & (sub2_u8[:, :, 1] == BOTTOM_FILL_RGB[1])
        & (sub2_u8[:, :, 2] == BOTTOM_FILL_RGB[2])
    )
    dil4_2 = is_t2 | dilate_4conn(is_t2)
    dil8_2 = is_t2 | dilate_8conn(is_t2)
    diag_2 = dil8_2 & (~dil4_2)
    # Also un-darken donor diagonal corners so zero dark dots can ever leak into im1
    sub2[diag_2, :3] = np.clip(sub2[diag_2, :3] / diag_alpha_keep, 0.0, 255.0)

    fit_mask = (~dil8_1) & (~dil8_2)
    recovered_from_donor = dil4_1 & (~dil4_2)
    overlap_mask = dil4_1 & dil4_2

    for ch in range(3):
        x_fit = sub2[fit_mask, ch]
        y_fit = sub1[fit_mask, ch]
        a_mat = np.column_stack([x_fit, np.ones_like(x_fit)])
        slope, intercept = np.linalg.lstsq(a_mat, y_fit, rcond=None)[0]
        pred = np.clip(
            slope * sub2[recovered_from_donor, ch] + intercept,
            0.0,
            255.0,
        )
        sub1[recovered_from_donor, ch] = pred

    # Replace diagonal corners cleanly with donor when donor is clean & un-occluded
    diag_use_donor = diag_1 & (~dil8_2)
    for ch in range(3):
        x_fit = sub2[fit_mask, ch]
        y_fit = sub1[fit_mask, ch]
        a_mat = np.column_stack([x_fit, np.ones_like(x_fit)])
        slope, intercept = np.linalg.lstsq(a_mat, y_fit, rcond=None)[0]
        pred_d = np.clip(slope * sub2[diag_use_donor, ch] + intercept, 0.0, 255.0)
        # Blend 75% donor / 25% analytical un-darkened for super smooth noise-free tone
        sub1[diag_use_donor, ch] = 0.75 * pred_d + 0.25 * sub1[diag_use_donor, ch]

    clean[sy0:sy1, sx0:sx1, :3] = np.clip(np.round(sub1[:, :, :3]), 0, 255).astype(np.uint8)

    # Finish overlap pixels strictly bounded inside y=67..83 so y=66 / y=84 never bleed in
    full_overlap = np.zeros(clean.shape[:2], dtype=bool)
    full_overlap[sy0:sy1, sx0:sx1] = overlap_mask
    clean = laplace_inpaint(
        clean,
        full_overlap,
        iterations=300,
        roi_slice=(slice(sy0, sy1), slice(sx0, sx1)),
    )

    stats = {
        "arena_dirty_px": int(a_dirty.sum()),
        "season_dirty_px": int(s_dirty.sum()),
        "bottom_fill_px": fill_count,
        "bottom_ring4_px": ring_count,
        "bottom_diag_px": int(diag_1.sum()),
        "donor_recovered_px": int(recovered_from_donor.sum()),
        "overlap_inpainted_px": int(overlap_mask.sum()),
    }
    return clean, stats


def build_localized_npk(
    source_npk: Path,
    logo_font: Path = DEFAULT_LOGO_FONT,
    bitmap_font: Path = DEFAULT_BITMAP_FONT,
    preview_dir: Path | None = None,
) -> tuple[bytes, dict]:
    orig_npk = source_npk.read_bytes()
    entries = atlas.index(source_npk)
    for req in (TARGET_IMG, DONOR_IMG):
        if req.casefold() not in entries:
            raise KeyError(f"{req} not found in {source_npk}")

    t_off, t_sz = entries[TARGET_IMG.casefold()]
    d_off, d_sz = entries[DONOR_IMG.casefold()]
    orig_img = orig_npk[t_off : t_off + t_sz]
    donor_img = orig_npk[d_off : d_off + d_sz]

    orig_frames = atlas.split_img(orig_img)
    donor_frames = atlas.split_img(donor_img)
    if len(orig_frames) != 1 or len(donor_frames) != 1:
        raise ValueError("expected single-frame combatbanner.img and combatbanner2.img")

    f1 = orig_frames[0]
    kind, comp, w, h, orig_sz, ox, oy, cw, ch = struct.unpack("<IIIIIiiII", f1.meta)
    if (kind, comp, w, h) != (16, 6, 590, 86):
        raise ValueError(f"unexpected combatbanner.img spec: {(kind, comp, w, h, orig_sz)}")

    im1 = np.asarray(f1.image().convert("RGBA"), dtype=np.uint8)
    im2 = np.asarray(donor_frames[0].image().convert("RGBA"), dtype=np.uint8)
    orig_six_region = im1[8:77, 187:238].copy()

    clean_arr, bg_stats = restore_combatbanner_background(im1, im2)
    clean_im = Image.fromarray(clean_arr, "RGBA")

    comp_im = clean_im.copy()

    # 1. Main title "决斗场"
    title_sprite = render_slanted_logo(
        TITLE_TEXT,
        logo_font,
        font_size=39,
        tracking=6,
        shear=0.16,
        ramp_stops=ARENA_RAMP,
        rim_rgba=(26, 18, 14, 170),
        shadow_rgba=(8, 5, 4, 190),
        shadow_off=(2, 2),
        bevel=True,
    )
    tvx0, tvy0, tvx1, tvy1 = _sprite_visible_bbox(title_sprite)
    tvw, tvh = tvx1 - tvx0, tvy1 - tvy0
    # Center horizontally across x=16..182, vertically across y=15..55
    tx = 16 + (166 - tvw) // 2 - tvx0
    ty = 15 + (40 - tvh) // 2 - tvy0
    # Clamp strictly left of fiery 6 (x <= 184)
    if tx + tvx1 > 184:
        tx = 184 - tvx1
    comp_im.alpha_composite(title_sprite, (tx, ty))

    # 2. Season emblem "第" + untouched fiery 6 + "季"
    pre_sprite = render_slanted_logo(
        PREFIX_TEXT,
        logo_font,
        font_size=16,
        tracking=0,
        shear=0.16,
        ramp_stops=SEASON_RAMP,
        rim_rgba=(30, 14, 8, 180),
        shadow_rgba=(10, 5, 3, 200),
        shadow_off=(1, 2),
        bevel=False,
    )
    pvx0, pvy0, pvx1, pvy1 = _sprite_visible_bbox(pre_sprite)
    pvh = pvy1 - pvy0
    px = 184 - pvx1  # right visible edge sits at x=184, strictly left of fiery 6
    py = 58 + (16 - pvh) // 2 - pvy0
    # Keep fiery 6 region (x=187..237, y=8..76) bit-for-bit untouched by soft shadow tail
    pre_clip_x = max(0, min(pre_sprite.width, 187 - px))
    if pre_clip_x < pre_sprite.width:
        pre_arr = np.asarray(pre_sprite, dtype=np.uint8).copy()
        pre_arr[:, pre_clip_x:, 3] = 0
        pre_sprite = Image.fromarray(pre_arr, "RGBA")
    comp_im.alpha_composite(pre_sprite, (px, py))

    suf_sprite = render_slanted_logo(
        SUFFIX_TEXT,
        logo_font,
        font_size=16,
        tracking=0,
        shear=0.16,
        ramp_stops=SEASON_RAMP,
        rim_rgba=(30, 14, 8, 180),
        shadow_rgba=(10, 5, 3, 200),
        shadow_off=(1, 2),
        bevel=False,
    )
    svx0, svy0, svx1, svy1 = _sprite_visible_bbox(suf_sprite)
    svh = svy1 - svy0
    sx_pos = 239 - svx0  # left visible edge starts at x=239, strictly right of fiery 6
    sy_pos = 58 + (16 - svh) // 2 - svy0
    suf_clip_x = max(0, min(suf_sprite.width, 238 - sx_pos))
    if suf_clip_x > 0:
        suf_arr = np.asarray(suf_sprite, dtype=np.uint8).copy()
        suf_arr[:, :suf_clip_x, 3] = 0
        suf_sprite = Image.fromarray(suf_arr, "RGBA")
    comp_im.alpha_composite(suf_sprite, (sx_pos, sy_pos))

    out_arr = np.asarray(comp_im, dtype=np.uint8).copy()

    # Assert fiery 6 region is 100% untouched before bottom text draw
    if not np.array_equal(out_arr[8:77, 187:238], orig_six_region):
        raise AssertionError("fiery 6 region (x=187..237, y=8..76) was modified!")

    # 3. Bottom-right crisp 12px SimSun mode-"1" bitmap text with 1px 4-conn black outline
    bt_font = ImageFont.truetype(str(bitmap_font), size=12)
    _check_font_glyphs(bt_font, [BOTTOM_TEXT])
    glyph = render_bitmap_line(BOTTOM_TEXT, bt_font)
    gh, gw = glyph.shape
    bx = 569 - gw  # rightmost glyph pixel sits at x=568
    by = 69  # glyph y=69..80, 1px outline y=68..81 inside dark bar y=67..83
    if bx - 1 < 340 or bx + gw + 1 > 580 or by - 1 < 67 or by + gh + 1 > 84:
        raise ValueError(f"bottom text box {(bx-1, by-1, bx+gw+1, by+gh+1)} out of dark bar bounds")
    full_mask = np.zeros((h, w), dtype=bool)
    full_mask[by : by + gh, bx : bx + gw] = glyph
    outline_mask = dilate_4conn(full_mask) & ~full_mask
    out_arr[outline_mask] = OUTLINE_BLACK
    out_arr[full_mask] = BOTTOM_FILL_RGBA

    # Preserve original zero-alpha pixels verbatim
    orig_alpha0 = im1[:, :, 3] == 0
    out_arr[orig_alpha0] = im1[orig_alpha0]

    # Verify fiery 6 remained untouched
    if not np.array_equal(out_arr[8:77, 187:238], orig_six_region):
        raise AssertionError("fiery 6 region modified after bottom text draw!")

    final_im = Image.fromarray(out_arr, "RGBA")
    raw_px = encode_pixels_native(final_im, kind)
    blob = _try_compress_exact_any_hdr(raw_px, orig_sz, f1.raw[:2])
    if blob is None:
        import zlib
        best = len(zlib.compress(raw_px, 9))
        raise ValueError(
            f"combatbanner.img failed lossless exact-slot pack: min_z9={best} > orig_sz={orig_sz}"
        )
    expected_len = w * h * 4
    if len(blob) != orig_sz or inflate_exact(blob, expected_len) != raw_px:
        raise AssertionError("combatbanner.img lossless round-trip verification failed")

    rebuilt_img = orig_img[:16] + struct.pack("<I", len(f1.meta)) + orig_img[20:32] + f1.meta + blob
    if len(rebuilt_img) != len(orig_img):
        raise AssertionError(f"IMG size mismatch: {len(rebuilt_img)} != {len(orig_img)}")

    # Splice in-place into NPK
    new_npk_buf = bytearray(orig_npk)
    new_npk_buf[t_off : t_off + t_sz] = rebuilt_img
    new_npk = bytes(new_npk_buf)

    if len(new_npk) != len(orig_npk):
        raise AssertionError(f"NPK size mismatch: {len(new_npk)} != {len(orig_npk)}")
    if new_npk[:t_off] != orig_npk[:t_off]:
        raise AssertionError("NPK header bytes mutated")
    if new_npk[t_off + t_sz :] != orig_npk[t_off + t_sz :]:
        raise AssertionError("trailing NPK members mutated")
    if not verify_npk_header_sha256(new_npk):
        raise AssertionError("NPK header SHA-256 invalid")

    decoded_im = atlas.split_img(rebuilt_img)[0].image().convert("RGBA")
    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)
        Image.fromarray(im1, "RGBA").save(preview_dir / "combatbanner_orig.png")
        clean_im.save(preview_dir / "combatbanner_clean_bg.png")
        decoded_im.save(preview_dir / "combatbanner_localized.png")
        cmp_im = Image.new("RGBA", (w, h * 2 + 4), (40, 44, 52, 255))
        cmp_im.paste(Image.fromarray(im1, "RGBA"), (0, 0))
        cmp_im.paste(decoded_im, (0, h + 4))
        cmp_im.save(preview_dir / "combatbanner_compare.png")

    report = {
        "source_npk": str(source_npk),
        "npk_len": len(new_npk),
        "img_off": t_off,
        "img_len": len(rebuilt_img),
        "orig_slot": orig_sz,
        "packed_size": len(blob),
        "header_sha256_valid": True,
        "fiery_6_untouched": True,
        "title_bbox": [tx + tvx0, ty + tvy0, tx + tvx1, ty + tvy1],
        "prefix_bbox": [px + pvx0, py + pvy0, px + pvx1, py + pvy1],
        "suffix_bbox": [sx_pos + svx0, sy_pos + svy0, sx_pos + svx1, sy_pos + svy1],
        "bottom_bbox": [bx - 1, by - 1, bx + gw + 1, by + gh + 1],
        "bg_stats": bg_stats,
    }
    return new_npk, report


def apply_localization(
    npk_path: Path,
    backup_dir: Path,
    logo_font: Path,
    bitmap_font: Path,
    preview_dir: Path | None,
    dry_run: bool,
) -> dict:
    bak_path = backup_dir / f"{npk_path.name}.bak"
    manifest_path = backup_dir / "manifest.json"
    source_npk = bak_path if bak_path.exists() else npk_path
    source_sha = atlas.digest(source_npk)

    out_bytes, report = build_localized_npk(
        source_npk,
        logo_font=logo_font,
        bitmap_font=bitmap_font,
        preview_dir=preview_dir,
    )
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
        "logo_font": str(logo_font),
        "bitmap_font": str(bitmap_font),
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
    parser.add_argument("--logo-font", type=Path, default=DEFAULT_LOGO_FONT)
    parser.add_argument("--bitmap-font", type=Path, default=DEFAULT_BITMAP_FONT)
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
            args.logo_font,
            args.bitmap_font,
            args.preview_dir,
            dry_run=args.dry_run,
        )
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
