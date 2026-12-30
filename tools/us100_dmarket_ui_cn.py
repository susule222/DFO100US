# -*- coding: utf-8 -*-
"""100% lossless Simplified Chinese localizer for US100 Avatar Market UI (`sprite_interface2_dmarket.NPK`).

Patches `sprite/interface2/dmarket/dmarket.img` (19 `kind=16` ARGB8888 frames) strictly in-place:
  - Leaves `sprite/interface2/dmarket/dmarket_fs.img` (225,618 bytes) and all 70 untouched frames
    of `dmarket.img` 100% bit-for-bit identical (only lossless zlib level-9 pooling if needed).
  - Strictly asserts exact IMG length (`1,164,528`), exact NPK length (`1,390,726`),
    valid 32-byte header SHA-256, and `stats == {"lossless": 19}` (zero stepping / zero quantization).

Frames localized:
  - #80 (462x331): Wish List empty-state overlay (with original 14x13 star sprite from frame #15)
  - #81 (413x344): Showcase Avatar empty-state overlay
  - #82 (426x344): Avatar Market sale list empty-state overlay
  - #73 (219x213): `Purchase Complete` -> `购买完成`
  - #11 (98x100), #84 (131x100): Avatar slot grid labels
  - #25..#28: `Normal` -> `普通` (preserves top radial glow on #26/#27)
  - #29..#32: `Package` -> `礼包` (preserves top radial glow on #30/#31)
  - #33..#36: `Rare` -> `稀有` (preserves top radial glow on #34/#35)
  - #55 (52x16): `Season` -> `赛季`

Usage:
  python tools/us100_dmarket_ui_cn.py --dry-run --preview-dir runtime/dmarket-ui-preview
  python tools/us100_dmarket_ui_cn.py --apply --preview-dir runtime/dmarket-ui-preview
  python tools/us100_dmarket_ui_cn.py --rollback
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
    render_bitmap_line,
)
from us100_dalbi_ui_cn import (  # noqa: E402
    _composite_centered,
    _draw_bitmap_text,
    _render_ss_text,
)
from us100_localize_events_ui import (  # noqa: E402
    repack_img_member_in_place,
    verify_npk_header_sha256,
)

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_interface2_dmarket.NPK")
DEFAULT_BACKUP_DIR = REPO_ROOT / "runtime" / "dmarket-ui-backup"

DMARKET_IMG = "sprite/interface2/dmarket/dmarket.img"
DMARKET_FS_IMG = "sprite/interface2/dmarket/dmarket_fs.img"

EXPECTED_NPK_LEN = 1_390_726
EXPECTED_DM_LEN = 1_164_528
EXPECTED_DMFS_OFF = 1_165_108
EXPECTED_DMFS_LEN = 225_618

FONT_BITMAP = Path(r"C:\Windows\Fonts\simsun.ttc")
FONT_MED_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Medium (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyh.ttc"),
)
FONT_BOLD_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
)
FONT_SERIF_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Source Han Serif SC Heavy (TrueType).ttf"),
    Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
)

TAN_RGB = (147, 118, 57)
HI_GOLD_RGB = (218, 174, 83)
BUBBLE_GOLD = (255, 200, 0)
BUBBLE_BOLD = (255, 214, 38)
OUTLINE_BLACK = (0, 0, 0)
SLOT_TEXT_RGB = (76, 70, 80)


def _resolve_font(candidates: tuple[Path, ...], label: str) -> Path:
    for p in candidates:
        if p.is_file():
            return p
    raise FileNotFoundError(f"No {label} font found among: {candidates}")


def laplace_inpaint_rgba(
    rgba_arr: np.ndarray,
    mask: np.ndarray,
    iterations: int = 220,
    roi_slice: tuple[slice, slice] | None = None,
) -> np.ndarray:
    """Pure-numpy 4-channel (RGBA) harmonic diffusion strictly inside `mask` bounded to `roi_slice`."""
    out = rgba_arr.copy()
    if roi_slice is not None:
        sy, sx = roi_slice
        sub = out[sy, sx, :].astype(np.float64)
        sub_mask = mask[sy, sx].astype(bool)
    else:
        sub = out.astype(np.float64)
        sub_mask = mask.astype(bool)

    if not sub_mask.any():
        return out

    known = ~sub_mask
    if known.any():
        sub[sub_mask] = sub[known].mean(axis=0)

    u = sub.copy()
    for _ in range(iterations):
        p = np.pad(u, ((1, 1), (1, 1), (0, 0)), mode="edge")
        avg = 0.25 * (p[:-2, 1:-1] + p[2:, 1:-1] + p[1:-1, :-2] + p[1:-1, 2:])
        u[sub_mask] = avg[sub_mask]

    res = np.clip(np.round(u), 0, 255).astype(np.uint8)
    if roi_slice is not None:
        out[sy, sx, :] = res
    else:
        out = res
    return out


def _render_mixed_weight_line(
    segments: list[tuple[str, bool, tuple[int, int, int]]],
    med_font: Path,
    bold_font: Path,
    size: int,
    *,
    shadow_rgba: tuple[int, int, int, int] = (12, 8, 2, 220),
    shadow_off: tuple[int, int] = (0, 1),
    scale: int = 2,
) -> Image.Image:
    """Render 2x-supersampled single line mixing Medium and Bold segments cleanly on one baseline."""
    f_med = ImageFont.truetype(str(med_font), size=int(round(size * scale)))
    f_bold = ImageFont.truetype(str(bold_font), size=int(round(size * scale)))
    for text, is_bold, _ in segments:
        _check_font_glyphs(f_bold if is_bold else f_med, [text])

    pad = 4 * scale
    total_w = 0.0
    min_y, max_y = 10**9, -10**9
    for text, is_bold, _ in segments:
        ft = f_bold if is_bold else f_med
        total_w += ft.getlength(text)
        bb = ft.getbbox(text)
        min_y = min(min_y, bb[1])
        max_y = max(max_y, bb[3])
    cw = max(1, int(np.ceil(total_w)) + pad * 2)
    ch = max(1, (max_y - min_y) + pad * 2)
    base_y = float(pad - min_y)

    sprite = Image.new("RGBA", (cw, ch), (0, 0, 0, 0))
    sh_l = Image.new("L", (cw, ch), 0)
    dsh = ImageDraw.Draw(sh_l)
    cx = float(pad)
    positions: list[tuple[float, str, bool, tuple[int, int, int]]] = []
    for text, is_bold, rgb in segments:
        ft = f_bold if is_bold else f_med
        positions.append((cx, text, is_bold, rgb))
        dsh.text((cx, base_y), text, font=ft, fill=255)
        cx += ft.getlength(text)

    sh_shift = Image.new("L", (cw, ch), 0)
    sh_shift.paste(sh_l, (shadow_off[0] * scale, shadow_off[1] * scale))
    sh_rgba = Image.new("RGBA", (cw, ch), (shadow_rgba[0], shadow_rgba[1], shadow_rgba[2], 0))
    sh_a = (np.asarray(sh_shift, dtype=np.float32) * (shadow_rgba[3] / 255.0)).clip(0, 255).astype(np.uint8)
    sh_rgba.putalpha(Image.fromarray(sh_a, "L"))
    sprite.alpha_composite(sh_rgba)

    for px, text, is_bold, rgb in positions:
        ft = f_bold if is_bold else f_med
        gl = Image.new("L", (cw, ch), 0)
        ImageDraw.Draw(gl).text((px, base_y), text, font=ft, fill=255)
        g_rgba = Image.new("RGBA", (cw, ch), (rgb[0], rgb[1], rgb[2], 0))
        g_rgba.putalpha(gl)
        sprite.alpha_composite(g_rgba)

    small = sprite.resize((max(1, cw // scale), max(1, ch // scale)), Image.Resampling.LANCZOS)
    # Keep crisp DNF-authentic alpha (0/255) so translucent bubble text stays razor sharp & compact for zlib
    sa = np.asarray(small).copy()
    sa[:, :, 3] = np.where(sa[:, :, 3] >= 96, 255, 0).astype(np.uint8)
    small = Image.fromarray(sa, "RGBA")
    bb = small.getbbox()
    return small.crop(bb) if bb else small


def _stamp_outlined_bitmap_segments(
    canvas: Image.Image,
    items: list[tuple[str, tuple[int, int, int]] | tuple[str, Image.Image]],
    cx: int,
    y: int,
    *,
    bmp_font: ImageFont.FreeTypeFont,
    outline_rgb: tuple[int, int, int] = OUTLINE_BLACK,
) -> None:
    """Stamp crisp 12px SimSun mode-'1' bitmap segments (and optional inline RGBA icon) centered at (cx, y).

    Every text glyph gets an exact 1px 8-connected black outline matching original DNF bottom notices.
    """
    # Compute exact advance metrics in full-line canvas coordinates
    parts: list[tuple[str, object, int]] = []
    # Check if any icon is present; measure text widths cleanly with font.getlength
    total_w = 0
    for item in items:
        if item[0] == "__icon__":
            ic = item[1]
            assert isinstance(ic, Image.Image)
            parts.append(("icon", ic, ic.width))
            total_w += ic.width
        else:
            text, rgb = item
            assert isinstance(text, str) and isinstance(rgb, tuple)
            _check_font_glyphs(bmp_font, [text])
            w_adv = int(round(bmp_font.getlength(text)))
            parts.append(("text", (text, rgb), w_adv))
            total_w += w_adv

    # Determine unified top baseline via reference CJK glyph
    ref_im = Image.new("1", (64, 30), 0)
    ImageDraw.Draw(ref_im).text((4, 4), "中", font=bmp_font, fill=1)
    ref_bb = ref_im.getbbox()
    assert ref_bb is not None
    ref_h = ref_bb[3] - ref_bb[1]
    draw_y = 4 - ref_bb[1]

    # Build text masks in a single padded buffer so outlines never clip or double-darken neighboring glyphs
    pad = 4
    buf_w = max(480, total_w + pad * 2 + 16)
    buf_h = ref_h + pad * 2 + 8
    union_m = np.zeros((buf_h, buf_w), dtype=bool)
    seg_layers: list[tuple[np.ndarray, tuple[int, int, int]]] = []
    icon_draws: list[tuple[Image.Image, int]] = []

    cursor_x = pad
    for kind, payload, w_adv in parts:
        if kind == "icon":
            assert isinstance(payload, Image.Image)
            icon_draws.append((payload, cursor_x))
            cursor_x += w_adv
        else:
            text, rgb = payload  # type: ignore[misc]
            tmp = Image.new("1", (buf_w, buf_h), 0)
            ImageDraw.Draw(tmp).text((cursor_x, pad + draw_y - 4), text, font=bmp_font, fill=1)
            m = np.asarray(tmp, dtype=bool)
            union_m |= m
            seg_layers.append((m, rgb))
            cursor_x += w_adv

    # Tight horizontal bbox of actual rendered text + icons
    ys_u, xs_u = np.where(union_m)
    min_x = int(xs_u.min()) if len(xs_u) else pad
    max_x = int(xs_u.max()) + 1 if len(xs_u) else cursor_x
    for ic, ix in icon_draws:
        min_x = min(min_x, ix)
        max_x = max(max_x, ix + ic.width)
    actual_w = max_x - min_x

    # Place onto canvas centered at cx, top of reference glyph at y
    dst_x0 = int(round(cx - actual_w / 2.0)) - min_x
    dst_y0 = int(y) - pad

    outline_m = dilate_4conn(union_m) & (~union_m)
    arr = np.asarray(canvas).copy()
    ch, cw, _ = arr.shape

    def _stamp_mask(mask: np.ndarray, rgb: tuple[int, int, int]) -> None:
        my0 = max(0, -dst_y0)
        mx0 = max(0, -dst_x0)
        my1 = min(buf_h, ch - dst_y0)
        mx1 = min(buf_w, cw - dst_x0)
        if my1 <= my0 or mx1 <= mx0:
            return
        sub = mask[my0:my1, mx0:mx1]
        dst = arr[dst_y0 + my0 : dst_y0 + my1, dst_x0 + mx0 : dst_x0 + mx1]
        dst[sub, 0] = rgb[0]
        dst[sub, 1] = rgb[1]
        dst[sub, 2] = rgb[2]
        dst[sub, 3] = 255

    _stamp_mask(outline_m, outline_rgb)
    for m, rgb in seg_layers:
        _stamp_mask(m, rgb)

    out = Image.fromarray(arr, "RGBA")
    for ic, ix in icon_draws:
        iy = int(y) + (ref_h - ic.height) // 2
        out.alpha_composite(ic, (dst_x0 + ix, iy))
    canvas.paste(out)


def _restore_speech_bubble(
    arr: np.ndarray,
    box: tuple[int, int, int, int],
) -> np.ndarray:
    """Restore translucent speech bubble interior strictly inside `box` (x0, y0, x1, y1) via 4-ch Laplace."""
    x0, y0, x1, y1 = box
    h, w, _ = arr.shape
    roi = arr[y0:y1, x0:x1]
    r = roi[:, :, 0].astype(np.int16)
    g = roi[:, :, 1].astype(np.int16)
    b = roi[:, :, 2].astype(np.int16)
    m_sub = (r > 76) | (g > 60) | (b > 55)
    m_sub = dilate_8conn(m_sub)
    full_m = np.zeros((h, w), dtype=bool)
    full_m[y0:y1, x0:x1] = m_sub
    return laplace_inpaint_rgba(arr, full_m, iterations=220, roi_slice=(slice(y0, y1), slice(x0, x1)))


def _patch_empty_overlay(
    im: Image.Image,
    *,
    bubble_box: tuple[int, int, int, int],
    bubble_cx: int,
    bubble_y1: int,
    bubble_y2: int,
    line1_segs: list[tuple[str, bool, tuple[int, int, int]]],
    line2_segs: list[tuple[str, bool, tuple[int, int, int]]],
    bot_cx: int,
    bot_lines: list[list[tuple[str, tuple[int, int, int]] | tuple[str, Image.Image]]],
    med_font: Path,
    bold_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
    clean_preview_out: dict[str, Image.Image] | None = None,
    preview_key: str | None = None,
) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    arr = _restore_speech_bubble(arr, bubble_box)
    # Rows y=288..291 are verified completely transparent across #80/#81/#82
    arr[290:, :, :] = 0

    clean = Image.fromarray(arr, "RGBA")
    if clean_preview_out is not None and preview_key is not None:
        clean_preview_out[preview_key] = clean.copy()

    out = clean.copy()
    b1 = _render_mixed_weight_line(line1_segs, med_font, bold_font, 11, scale=2)
    b2 = _render_mixed_weight_line(line2_segs, med_font, bold_font, 11, scale=2)
    _composite_centered(out, b1, bubble_cx, bubble_y1)
    _composite_centered(out, b2, bubble_cx, bubble_y2)

    for li, segs in enumerate(bot_lines):
        _stamp_outlined_bitmap_segments(out, segs, bot_cx, 291 + li * 13, bmp_font=bmp_font)

    return out


def _patch_dm_73(im: Image.Image, serif_font: Path) -> Image.Image:
    """Restore dark-brown H monogram wallpaper behind `Purchase Complete` and stamp golden `购买完成`."""
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape
    roi = arr[158:176, 47:188]
    r = roi[:, :, 0].astype(np.int16)
    g = roi[:, :, 1].astype(np.int16)
    m = np.zeros((h, w), dtype=bool)
    m[158:176, 47:188] = dilate_8conn((r > 66) & (g > 50))
    arr = laplace_inpaint(arr, m, iterations=240, roi_slice=(slice(155, 179), slice(44, 192)))

    out = Image.fromarray(arr, "RGBA")
    title = _render_ss_text(
        "购买完成", serif_font, 18,
        gradient=((242, 212, 118), (196, 148, 56)),
        shadow_rgba=(14, 10, 4, 220), shadow_off=(0, 1),
        scale=4, tracking=2.0, alpha_threshold=104,
    )
    _composite_centered(out, title, 110, 157)
    return out


def _patch_slot_grid(
    im: Image.Image,
    cells: list[tuple[int, int, str]],
    bmp_font: ImageFont.FreeTypeFont,
) -> Image.Image:
    """Clear only interior of each active 32x32 cell (keeping 2px borders untouched) and stamp crisp 12px label."""
    arr = np.asarray(im.convert("RGBA")).copy()
    for cx, cy, _ in cells:
        arr[cy + 3 : cy + 29, cx + 3 : cx + 29] = (0, 0, 0, 255)
    out = Image.fromarray(arr, "RGBA")
    for cx, cy, label in cells:
        _draw_bitmap_text(
            out, label, cx + 16, cy + 16, SLOT_TEXT_RGB,
            font=bmp_font, anchor="mm",
        )
    return out


def _patch_plain_tab(
    im: Image.Image,
    text: str,
    color: tuple[int, int, int],
    bold_font: Path,
    font_size: int = 12,
) -> Image.Image:
    w, h = im.size
    out = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    sp = _render_ss_text(
        text, bold_font, font_size,
        fill=(color[0], color[1], color[2], 255),
        shadow_rgba=(12, 10, 8, 220), shadow_off=(0, 1),
        scale=2, tracking=0.5, alpha_threshold=104,
    )
    px = int(round((w - sp.width) / 2.0))
    py = int(round((h - sp.height) / 2.0))
    out.alpha_composite(sp, (px, py))
    return out


def _patch_glow_tab(
    im: Image.Image,
    text: str,
    color: tuple[int, int, int],
    bold_font: Path,
    *,
    y_text: int,
    font_size: int = 13,
) -> Image.Image:
    """Preserve top radial glow bar (y=0..6) untouched, reconstruct decaying tail (y=7..13), stamp label."""
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape
    # Measure exact vertical alpha decay ratio from clean side columns (x=20..52)
    ref_row6 = float(arr[6, 20:52, 3].mean())
    row6_rgb = arr[6, 56:136, :3].astype(np.float32)
    row6_a = arr[6, 56:136, 3].astype(np.float32)

    # Clear old English text below y=14 completely
    arr[14:, :, :] = 0
    # Reconstruct decaying radial glow tail in y=7..13 strictly across x=56..136
    for y in range(7, min(14, h)):
        ratio = float(arr[y, 20:52, 3].mean()) / ref_row6 if ref_row6 > 0 else 0.0
        arr[y, 56:136, :3] = np.clip(np.round(row6_rgb), 0, 255).astype(np.uint8)
        arr[y, 56:136, 3] = np.clip(np.round(row6_a * ratio), 0, 255).astype(np.uint8)

    out = Image.fromarray(arr, "RGBA")
    sp = _render_ss_text(
        text, bold_font, font_size,
        fill=(color[0], color[1], color[2], 255),
        shadow_rgba=(10, 12, 18, 220), shadow_off=(0, 1),
        scale=2, tracking=1.0, alpha_threshold=104,
    )
    _composite_centered(out, sp, w // 2, y_text)
    return out


def build_localized_npk(source_npk: Path, preview_dir: Path | None = None) -> tuple[bytes, dict]:
    raw_npk = source_npk.read_bytes()
    if len(raw_npk) != EXPECTED_NPK_LEN:
        raise ValueError(f"unexpected NPK length {len(raw_npk)} != {EXPECTED_NPK_LEN}")
    if not verify_npk_header_sha256(raw_npk):
        raise ValueError(f"source NPK header SHA-256 invalid: {source_npk}")

    idx = atlas.index(source_npk)
    dm_off, dm_sz = idx[DMARKET_IMG.casefold()]
    fs_off, fs_sz = idx[DMARKET_FS_IMG.casefold()]
    if dm_sz != EXPECTED_DM_LEN or fs_off != EXPECTED_DMFS_OFF or fs_sz != EXPECTED_DMFS_LEN:
        raise ValueError(f"unexpected dmarket NPK layout: dm=({dm_off},{dm_sz}), fs=({fs_off},{fs_sz})")

    dm_raw = raw_npk[dm_off : dm_off + dm_sz]
    fs_raw = raw_npk[fs_off : fs_off + fs_sz]
    src_frames = atlas.split_img(dm_raw)
    star_icon = src_frames[15].image().convert("RGBA")

    bmp_font = ImageFont.truetype(str(FONT_BITMAP), size=12)
    med_font = _resolve_font(FONT_MED_CANDIDATES, "medium CJK")
    bold_font = _resolve_font(FONT_BOLD_CANDIDATES, "bold CJK")
    serif_font = _resolve_font(FONT_SERIF_CANDIDATES, "serif CJK")

    clean_previews: dict[str, Image.Image] = {}

    cells_11 = [
        (0, 0, "头发"), (33, 0, "帽子"), (66, 0, "脸部"),
        (0, 34, "胸部"), (33, 34, "上衣"), (66, 34, "皮肤"),
        (0, 68, "腰部"), (33, 68, "下装"), (66, 68, "鞋子"),
    ]
    cells_84 = [
        (0, 0, "武器"),
        (33, 0, "头发"), (66, 0, "帽子"), (99, 0, "脸部"),
        (33, 34, "胸部"), (66, 34, "上衣"), (99, 34, "皮肤"),
        (33, 68, "腰部"), (66, 68, "下装"), (99, 68, "鞋子"),
    ]

    patchers = {
        11: lambda im: _patch_slot_grid(im, cells_11, bmp_font),
        25: lambda im: _patch_plain_tab(im, "普通", (204, 163, 92), bold_font, 12),
        26: lambda im: _patch_glow_tab(im, "普通", (112, 184, 223), bold_font, y_text=6, font_size=13),
        27: lambda im: _patch_glow_tab(im, "普通", (112, 184, 223), bold_font, y_text=7, font_size=13),
        28: lambda im: _patch_plain_tab(im, "普通", (142, 142, 142), bold_font, 12),
        29: lambda im: _patch_plain_tab(im, "礼包", (216, 177, 100), bold_font, 12),
        30: lambda im: _patch_glow_tab(im, "礼包", (121, 227, 180), bold_font, y_text=6, font_size=13),
        31: lambda im: _patch_glow_tab(im, "礼包", (121, 227, 180), bold_font, y_text=7, font_size=13),
        32: lambda im: _patch_plain_tab(im, "礼包", (155, 155, 155), bold_font, 12),
        33: lambda im: _patch_plain_tab(im, "稀有", (204, 170, 92), bold_font, 12),
        34: lambda im: _patch_glow_tab(im, "稀有", (189, 114, 235), bold_font, y_text=6, font_size=13),
        35: lambda im: _patch_glow_tab(im, "稀有", (189, 114, 235), bold_font, y_text=7, font_size=13),
        36: lambda im: _patch_plain_tab(im, "稀有", (152, 152, 152), bold_font, 12),
        55: lambda im: _patch_plain_tab(im, "赛季", (208, 169, 92), bold_font, 13),
        73: lambda im: _patch_dm_73(im, serif_font),
        80: lambda im: _patch_empty_overlay(
            im,
            bubble_box=(123, 68, 336, 100),
            bubble_cx=229,
            bubble_y1=71,
            bubble_y2=85,
            line1_segs=[("心愿单当前为空。", False, BUBBLE_GOLD)],
            line2_segs=[("请将心仪的装扮登记到 ", False, BUBBLE_GOLD), ("心愿单！", True, BUBBLE_BOLD)],
            bot_cx=231,
            bot_lines=[
                [("在搜索结果中点击", TAN_RGB), ("__icon__", star_icon), ("按钮", HI_GOLD_RGB), ("即可登记心愿装扮。", TAN_RGB)],
                [("心愿单", TAN_RGB), ("最多可登记 12 套", HI_GOLD_RGB), ("装扮，", TAN_RGB)],
                [("进入装扮市场时将自动删除无法购买的道具。", TAN_RGB)],
            ],
            med_font=med_font,
            bold_font=bold_font,
            bmp_font=bmp_font,
            clean_preview_out=clean_previews,
            preview_key="dm_80_clean_bg",
        ),
        81: lambda im: _patch_empty_overlay(
            im,
            bubble_box=(86, 68, 321, 100),
            bubble_cx=203,
            bubble_y1=71,
            bubble_y2=85,
            line1_segs=[("当前未登记展示装扮。", False, BUBBLE_GOLD)],
            line2_segs=[("请登记您的 ", False, BUBBLE_GOLD), ("展示装扮！", True, BUBBLE_BOLD)],
            bot_cx=206,
            bot_lines=[
                [("最多可登记 ", TAN_RGB), ("6 套展示装扮", HI_GOLD_RGB), ("。", TAN_RGB)],
                [("所有装扮均可登记为展示装扮。", TAN_RGB)],
                [("时尚达人殿堂每赛季结束时将重置全部展示装扮。", TAN_RGB)],
                [("入选时尚达人殿堂的冒险家将获得特别奖励！", TAN_RGB)],
            ],
            med_font=med_font,
            bold_font=bold_font,
            bmp_font=bmp_font,
            clean_preview_out=clean_previews,
            preview_key="dm_81_clean_bg",
        ),
        82: lambda im: _patch_empty_overlay(
            im,
            bubble_box=(99, 39, 324, 71),
            bubble_cx=211,
            bubble_y1=42,
            bubble_y2=56,
            line1_segs=[("装扮市场出售列表为空。", False, BUBBLE_GOLD)],
            line2_segs=[("请登记您想要 ", False, BUBBLE_GOLD), ("出售", True, BUBBLE_BOLD), (" 的装扮套装！", False, BUBBLE_GOLD)],
            bot_cx=213,
            bot_lines=[
                [("装扮市场", TAN_RGB), ("最多可登记 12 套", HI_GOLD_RGB), ("装扮。", TAN_RGB)],
                [("过期装扮超过 180 天未领取或未重新登记将被删除。", TAN_RGB)],
                [("设定售价不可超过背包金币携带上限，", TAN_RGB)],
                [("且仅可登记可交易的装扮。", TAN_RGB)],
            ],
            med_font=med_font,
            bold_font=bold_font,
            bmp_font=bmp_font,
            clean_preview_out=clean_previews,
            preview_key="dm_82_clean_bg",
        ),
        84: lambda im: _patch_slot_grid(im, cells_84, bmp_font),
    }

    stats: dict[str, int] = {}
    rebuilt_dm, _ = repack_img_member_in_place(dm_raw, patchers, img_name=DMARKET_IMG, stats=stats)
    if len(rebuilt_dm) != dm_sz:
        raise AssertionError(f"dmarket.img size mismatch: {len(rebuilt_dm)} != {dm_sz}")
    if stats != {"lossless": len(patchers)}:
        raise AssertionError(f"dmarket.img not purely lossless: {stats} (expected {{'lossless': {len(patchers)}}})")

    buf = bytearray(raw_npk)
    buf[dm_off : dm_off + dm_sz] = rebuilt_dm
    new_npk = bytes(buf)
    if len(new_npk) != len(raw_npk):
        raise AssertionError("NPK length mismatch")
    if new_npk[fs_off : fs_off + fs_sz] != fs_raw:
        raise AssertionError("dmarket_fs.img unexpectedly modified")
    if not verify_npk_header_sha256(new_npk):
        raise AssertionError("rebuilt NPK header SHA-256 invalid")

    dec_frames = atlas.split_img(rebuilt_dm)
    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)
        for name, pim in clean_previews.items():
            pim.save(preview_dir / f"{name}.png")

        for idx_p in (80, 81, 82, 73):
            dec_frames[idx_p].image().convert("RGBA").save(preview_dir / f"dm_{idx_p}_localized.png")

        # Composite #80 on dark charcoal backdrop matching real in-game Avatar Market
        im80 = dec_frames[80].image().convert("RGBA")
        dark = Image.new("RGBA", (im80.width + 24, im80.height + 24), (18, 16, 14, 255))
        dark.alpha_composite(im80, (12, 12))
        dark.save(preview_dir / "dm_80_on_dark.png")

        # Contact sheet of all small localized frames (#11, #84, #25..#36, #55) on dark backdrop
        sheet = Image.new("RGBA", (620, 320), (20, 20, 26, 255))
        ds = ImageDraw.Draw(sheet)
        layout = [
            (11, 12, 18), (84, 130, 18), (55, 290, 24),
            (25, 290, 62), (28, 360, 62), (29, 290, 92), (32, 360, 92), (33, 440, 92), (36, 495, 92),
            (26, 12, 142), (27, 220, 142),
            (30, 12, 190), (31, 220, 190),
            (34, 12, 240), (35, 220, 240),
        ]
        for fi, lx, ly in layout:
            fim = dec_frames[fi].image().convert("RGBA")
            sheet.alpha_composite(fim, (lx, ly))
            ds.text((lx, ly - 12), f"#{fi}", fill=(255, 255, 160, 255))
        sheet.save(preview_dir / "dm_small_localized.png")

    report = {
        "source_npk": str(source_npk),
        "npk_len": len(new_npk),
        "header_sha256_valid": True,
        "dmarket_img": {"off": dm_off, "len": dm_sz, "patched_count": len(patchers), "stats": stats},
        "dmarket_fs_untouched": True,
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

    # Verify untouched IMG & untouched frames bit-for-bit
    src_dm = atlas.split_img(atlas.member(source_npk, DMARKET_IMG))
    dst_dm = atlas.split_img(atlas.member(npk_path, DMARKET_IMG))
    patched_ids = {11, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 55, 73, 80, 81, 82, 84}
    for i, (sf, df) in enumerate(zip(src_dm, dst_dm)):
        if isinstance(sf, atlas.Frame):
            if i not in patched_ids:
                if sf.image().tobytes() != df.image().tobytes():
                    raise AssertionError(f"untouched dmarket frame #{i} pixel mismatch")
            else:
                df.image()
    if atlas.member(source_npk, DMARKET_FS_IMG) != atlas.member(npk_path, DMARKET_FS_IMG):
        raise AssertionError("dmarket_fs.img mismatch after apply")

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
