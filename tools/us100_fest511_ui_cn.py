# -*- coding: utf-8 -*-
"""Zero-blur pure-lossless Simplified Chinese UI localization for Event 511 (Hendon Myre Music Festival).

Always reads pristine original frames from:
  - `runtime/ext-event-ui-backup/sprite_live_event_kor_2021_0805_festival16.NPK` (active US100 Global)
  - `runtime/ext-event-ui-backup/sprite_interface2_event_20210805_musicfestival.NPK` (companion KOR)

Enforces:
  - Strictly `stats == {"lossless": N}` per patched IMG (ZERO `step_*`, ZERO `quantized`).
  - Exact NPK byte length unchanged, `verify_npk_header_sha256 == True`, and untouched IMGs/frames preserved byte-for-byte.
  - Analytical row/column gradient restoration (ZERO blur / ZERO smudge / ZERO Korean or English ghosting).
  - Crisp 4x-supersampled rainbow 3D title `♪ 赫顿玛尔音乐节 ♬` with custom vector notes (ZERO halo, ZERO top clipping).
  - Intact circular refresh icon on `增益返场` button states `34..37` (`x=0..32` 100% untouched).
  - Crisp 12px `simsun.ttc` mode-"1" bitmap strike for all body, pill, tooltip, callout, and calendar text.

Usage:
  python tools/us100_fest511_ui_cn.py --dry-run --preview-dir runtime/fest511-ui-preview
  python tools/us100_fest511_ui_cn.py --apply --preview-dir runtime/fest511-ui-preview
  python tools/us100_fest511_ui_cn.py --rollback
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import hashlib
import json
from pathlib import Path
import shutil
import sys

import numpy as np
from PIL import Image, ImageDraw, ImageFilter, ImageFont

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
from us100_combatbanner_ui_cn import (  # noqa: E402
    _check_font_glyphs,
    _ensure_dfo_closed,
    _is_dfo_running,
)
from us100_dalbi_ui_cn import (  # noqa: E402
    _composite_centered,
    _draw_bitmap_rich_line,
    _draw_bitmap_text,
)
from us100_localize_events_ui import (  # noqa: E402
    repack_img_member_in_place,
    verify_npk_header_sha256,
)

REPO_ROOT = Path(__file__).resolve().parent.parent
BACKUP_SRC_DIR = REPO_ROOT / "runtime" / "ext-event-ui-backup"
CLIENT_PACKS = Path(r"D:\DNF\client\100US\DFO\ImagePacks2")
DEFAULT_BACKUP_DIR = REPO_ROOT / "runtime" / "fest511-ui-backup"
DEFAULT_PREVIEW_DIR = REPO_ROOT / "runtime" / "fest511-ui-preview"

FONT_BOLD_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
)
FONT_BITMAP = Path(r"C:\Windows\Fonts\simsun.ttc")

PACK_SPECS = (
    {
        "tag": "fest16",
        "npk": "sprite_live_event_kor_2021_0805_festival16.NPK",
        "prefix": "sprite/live/event/kor/2021/0805_festival16/",
        "music_variant": False,
    },
    {
        "tag": "music",
        "npk": "sprite_interface2_event_20210805_musicfestival.NPK",
        "prefix": "sprite/interface2/event/20210805_musicfestival/",
        "music_variant": True,
    },
)


def _resolve_bold_font() -> Path:
    for p in FONT_BOLD_CANDIDATES:
        if p.is_file():
            return p
    raise FileNotFoundError("No bold CJK font found (Noto Sans SC Bold / msyhbd.ttc)")


def _draw_row_interp_rgba(
    arr: np.ndarray,
    x0: int,
    x1: int,
    y0: int,
    y1: int,
    left_cols: slice,
    right_cols: slice,
) -> None:
    """Fill [y0:y1, x0:x1] with exact per-row horizontal linear interpolation over all 4 RGBA channels."""
    w_span = x1 - x0
    if w_span <= 0:
        return
    t = np.linspace(0.0, 1.0, w_span, dtype=np.float32)[None, :, None]
    l_rgb = np.median(arr[y0:y1, left_cols, :].astype(np.float32), axis=1, keepdims=True)
    r_rgb = np.median(arr[y0:y1, right_cols, :].astype(np.float32), axis=1, keepdims=True)
    blended = l_rgb * (1.0 - t) + r_rgb * t
    arr[y0:y1, x0:x1, :] = np.clip(np.round(blended), 0, 255).astype(np.uint8)


def _draw_row_interp_rgb(
    arr: np.ndarray,
    x0: int,
    x1: int,
    y0: int,
    y1: int,
    left_cols: list[int] | slice,
    right_cols: list[int] | slice | None = None,
) -> None:
    """Fill [y0:y1, x0:x1, :3] with exact per-row horizontal interpolation or flat median RGB."""
    if right_cols is None:
        ref = np.median(arr[y0:y1, left_cols, :3].astype(np.float32), axis=1, keepdims=True)
        arr[y0:y1, x0:x1, :3] = np.clip(np.round(ref), 0, 255).astype(np.uint8)
        return
    w_span = x1 - x0
    t = np.linspace(0.0, 1.0, w_span, dtype=np.float32)[None, :, None]
    l_c = np.median(arr[y0:y1, left_cols, :3].astype(np.float32), axis=1, keepdims=True)
    r_c = np.median(arr[y0:y1, right_cols, :3].astype(np.float32), axis=1, keepdims=True)
    arr[y0:y1, x0:x1, :3] = np.clip(np.round(l_c * (1.0 - t) + r_c * t), 0, 255).astype(np.uint8)


def _draw_note_single(size_h: int, scale: int = 4) -> Image.Image:
    """Render crisp vector single eighth note ♪ with gold fill and deep-navy outline."""
    H = size_h * scale
    W = int(round(H * 0.72))
    pad = int(round(3 * scale))
    mask = Image.new("L", (W + pad * 2, H + pad * 2), 0)
    d = ImageDraw.Draw(mask)
    ox, oy = pad, pad
    # Head (tilted ellipse approximated cleanly)
    hw, hh = int(round(W * 0.56)), int(round(H * 0.34))
    hx0, hy0 = ox + int(round(W * 0.06)), oy + H - hh - int(round(H * 0.04))
    d.ellipse([hx0, hy0, hx0 + hw, hy0 + hh], fill=255)
    # Stem
    sw = max(2, int(round(W * 0.16)))
    sx0 = hx0 + hw - sw
    sy0 = oy + int(round(H * 0.08))
    d.rectangle([sx0, sy0, sx0 + sw, hy0 + hh // 2], fill=255)
    # Flag
    flag_pts = [
        (sx0 + sw // 2, sy0),
        (ox + W - int(round(W * 0.04)), sy0 + int(round(H * 0.24))),
        (ox + W - int(round(W * 0.06)), sy0 + int(round(H * 0.50))),
        (sx0 + sw, sy0 + int(round(H * 0.30))),
        (sx0 + sw // 2, sy0 + int(round(H * 0.22))),
    ]
    d.polygon(flag_pts, fill=255)
    return _stylize_note(mask, (255, 240, 152), (255, 186, 68), scale=scale)


def _draw_note_double(size_h: int, scale: int = 4) -> Image.Image:
    """Render crisp vector beamed double eighth note ♬ with pastel pink fill and deep-navy outline."""
    H = size_h * scale
    W = int(round(H * 0.96))
    pad = int(round(3 * scale))
    mask = Image.new("L", (W + pad * 2, H + pad * 2), 0)
    d = ImageDraw.Draw(mask)
    ox, oy = pad, pad
    sw = max(2, int(round(W * 0.12)))
    hw, hh = int(round(W * 0.34)), int(round(H * 0.28))
    # Left head & stem
    lx0, ly0 = ox + int(round(W * 0.04)), oy + H - hh - int(round(H * 0.04))
    d.ellipse([lx0, ly0, lx0 + hw, ly0 + hh], fill=255)
    lsx = lx0 + hw - sw
    lsy = oy + int(round(H * 0.16))
    d.rectangle([lsx, lsy, lsx + sw, ly0 + hh // 2], fill=255)
    # Right head & stem (slightly higher)
    rx0, ry0 = ox + W - hw - int(round(W * 0.04)), oy + H - hh - int(round(H * 0.14))
    d.ellipse([rx0, ry0, rx0 + hw, ry0 + hh], fill=255)
    rsx = rx0 + hw - sw
    rsy = oy + int(round(H * 0.04))
    d.rectangle([rsx, rsy, rsx + sw, ry0 + hh // 2], fill=255)
    # Double slanted beams
    bh = max(2, int(round(H * 0.15)))
    d.polygon([(lsx, lsy), (rsx + sw, rsy), (rsx + sw, rsy + bh), (lsx, lsy + bh)], fill=255)
    off2 = int(round(bh * 1.45))
    bh2 = max(2, int(round(bh * 0.72)))
    d.polygon([(lsx, lsy + off2), (rsx + sw, rsy + off2), (rsx + sw, rsy + off2 + bh2), (lsx, lsy + off2 + bh2)], fill=255)
    return _stylize_note(mask, (255, 206, 238), (255, 130, 208), scale=scale)


def _stylize_note(
    mask: Image.Image,
    c_top: tuple[int, int, int],
    c_bot: tuple[int, int, int],
    scale: int = 4,
) -> Image.Image:
    cw, ch = mask.size
    stroke_r = max(1, int(round(1.9 * scale)))
    stroke = mask.filter(ImageFilter.MaxFilter(2 * stroke_r + 1))

    sprite = Image.new("RGBA", (cw, ch), (0, 0, 0, 0))
    # 3D bottom extrusion
    ext = Image.new("RGBA", (cw, ch), (12, 26, 72, 0))
    ext_m = Image.new("L", (cw, ch), 0)
    ext_m.paste(stroke, (0, int(round(1.2 * scale))))
    ext.putalpha(ext_m)
    sprite.alpha_composite(ext)

    # Navy outline
    st = Image.new("RGBA", (cw, ch), (18, 38, 102, 0))
    st.putalpha(stroke)
    sprite.alpha_composite(st)

    # Vertical gradient fill
    ma = np.asarray(mask, dtype=np.float32)
    ys, _ = np.where(ma > 8)
    y0_g, y1_g = (int(ys.min()), int(ys.max())) if len(ys) else (0, ch - 1)
    t = np.clip((np.arange(ch, dtype=np.float32) - y0_g) / max(1, y1_g - y0_g), 0.0, 1.0)
    col = (
        np.array(c_top, dtype=np.float32)[None, :] * (1.0 - t[:, None])
        + np.array(c_bot, dtype=np.float32)[None, :] * t[:, None]
    ).clip(0, 255).astype(np.uint8)
    fill_arr = np.zeros((ch, cw, 4), dtype=np.uint8)
    fill_arr[:, :, :3] = col[:, None, :]
    fill_arr[:, :, 3] = ma.astype(np.uint8)
    sprite.alpha_composite(Image.fromarray(fill_arr, "RGBA"))

    small = sprite.resize((max(1, cw // scale), max(1, ch // scale)), Image.Resampling.LANCZOS)
    sa = np.asarray(small).copy()
    sa[:, :, 3] = np.where(sa[:, :, 3] >= 96, 255, 0).astype(np.uint8)
    small = Image.fromarray(sa, "RGBA")
    bb = small.getbbox()
    return small.crop(bb) if bb else small


def _render_rainbow_title(
    text: str,
    font_path: Path,
    size: int,
    *,
    note_h: int,
    tracking: float = 1.0,
    stroke_px: float = 2.0,
    extrude_px: float = 1.8,
    scale: int = 4,
    alpha_threshold: int = 96,
) -> Image.Image:
    """Render bold 3D rainbow festival title flanked by crisp vector notes ♪ ... ♬."""
    ft = ImageFont.truetype(str(font_path), size=int(round(size * scale)))
    _check_font_glyphs(ft, [text])
    pad = int(np.ceil((stroke_px + extrude_px + 4) * scale))

    total_adv = sum(ft.getlength(ch) for ch in text) + tracking * scale * max(0, len(text) - 1)
    min_y, max_y = 10**9, -10**9
    for ch in text:
        bb = ft.getbbox(ch)
        min_y = min(min_y, bb[1])
        max_y = max(max_y, bb[3])
    cw = int(np.ceil(total_adv)) + pad * 2
    ch = int(np.ceil(max_y - min_y)) + pad * 2

    glyph = Image.new("L", (cw, ch), 0)
    dg = ImageDraw.Draw(glyph)
    cx = float(pad)
    by = float(pad - min_y)
    for ch_g in text:
        dg.text((cx, by), ch_g, font=ft, fill=255)
        cx += ft.getlength(ch_g) + tracking * scale

    sr = max(1, int(round(stroke_px * scale)))
    stroke = glyph.filter(ImageFilter.MaxFilter(2 * sr + 1))

    sprite = Image.new("RGBA", (cw, ch), (0, 0, 0, 0))

    # Crisp dark drop shadow + 3D extrusion
    ey = int(round(extrude_px * scale))
    for step in range(ey, 0, -1):
        ext_m = Image.new("L", (cw, ch), 0)
        ext_m.paste(stroke, (0, step))
        el = Image.new("RGBA", (cw, ch), (10, 22, 68, 0))
        el.putalpha(ext_m)
        sprite.alpha_composite(el)

    # Thick navy outer stroke
    st = Image.new("RGBA", (cw, ch), (18, 40, 106, 0))
    st.putalpha(stroke)
    sprite.alpha_composite(st)

    # 5-stop horizontal rainbow pastel gradient with subtle bright top sheen
    ga = np.asarray(glyph, dtype=np.float32)
    ys, xs = np.where(ga > 12)
    x0_g, x1_g = int(xs.min()), int(xs.max())
    y0_g, y1_g = int(ys.min()), int(ys.max())
    stops = np.array([
        [255, 236, 134],  # sunny gold
        [168, 248, 162],  # mint green
        [118, 238, 255],  # aqua cyan
        [136, 178, 255],  # periwinkle
        [255, 146, 218],  # orchid pink
    ], dtype=np.float32)
    tx = np.clip((np.arange(cw, dtype=np.float32) - x0_g) / max(1, x1_g - x0_g), 0.0, 1.0)
    seg = tx * (len(stops) - 1)
    idx0 = np.clip(np.floor(seg).astype(int), 0, len(stops) - 2)
    frac = (seg - idx0)[:, None]
    row_rgb = stops[idx0] * (1.0 - frac) + stops[idx0 + 1] * frac  # (cw, 3)

    ty = np.clip((np.arange(ch, dtype=np.float32) - y0_g) / max(1, y1_g - y0_g), 0.0, 1.0)
    sheen = np.where(ty < 0.45, 26.0 * (1.0 - ty / 0.45), -14.0 * ((ty - 0.45) / 0.55))
    rgb = np.clip(row_rgb[None, :, :] + sheen[:, None, None], 0, 255).astype(np.uint8)
    fill_arr = np.zeros((ch, cw, 4), dtype=np.uint8)
    fill_arr[:, :, :3] = rgb
    fill_arr[:, :, 3] = ga.astype(np.uint8)
    sprite.alpha_composite(Image.fromarray(fill_arr, "RGBA"))

    text_im = sprite.resize((max(1, cw // scale), max(1, ch // scale)), Image.Resampling.LANCZOS)
    ta = np.asarray(text_im).copy()
    ta[:, :, 3] = np.where(ta[:, :, 3] >= alpha_threshold, 255, 0).astype(np.uint8)
    text_im = Image.fromarray(ta, "RGBA")
    tbb = text_im.getbbox()
    if tbb:
        text_im = text_im.crop(tbb)

    # Flanking crisp vector music notes
    n1 = _draw_note_single(note_h, scale=scale)
    n2 = _draw_note_double(note_h + 1, scale=scale)
    gap = 4
    total_w = n1.width + gap + text_im.width + gap + n2.width
    total_h = max(text_im.height, n1.height, n2.height)
    out = Image.new("RGBA", (total_w, total_h), (0, 0, 0, 0))
    out.alpha_composite(n1, (0, (total_h - n1.height) // 2 + 1))
    out.alpha_composite(text_im, (n1.width + gap, (total_h - text_im.height) // 2))
    out.alpha_composite(n2, (n1.width + gap + text_im.width + gap, (total_h - n2.height) // 2))
    return out


def _draw_rounded_pill(
    canvas: Image.Image,
    box: tuple[int, int, int, int],
    radius: int,
    fill_rgba: tuple[int, int, int, int],
) -> None:
    """Draw a crisp rounded pill capsule onto canvas."""
    x0, y0, x1, y1 = box
    ov = Image.new("RGBA", canvas.size, (0, 0, 0, 0))
    d = ImageDraw.Draw(ov)
    d.rounded_rectangle([x0, y0, x1, y1], radius=radius, fill=fill_rgba)
    canvas.alpha_composite(ov)


def _draw_tight_bitmap_text(
    canvas: Image.Image,
    text: str,
    x0: int,
    x1: int,
    y: int,
    color: tuple[int, int, int],
    *,
    font: ImageFont.FreeTypeFont,
    tracking: int = -1,
) -> None:
    """Stamp crisp 12px SimSun mode-'1' glyphs with tight tracking centered in [x0, x1]."""
    _check_font_glyphs(font, [text])
    masks: list[np.ndarray] = []
    for ch in text:
        tmp = Image.new("1", (20, 20), 0)
        ImageDraw.Draw(tmp).text((2, 2), ch, font=font, fill=1)
        bb = tmp.getbbox()
        if bb:
            masks.append(np.asarray(tmp, dtype=bool)[bb[1] : bb[3], bb[0] : bb[2]])
    if not masks:
        return
    # Equalize height using top offset? Use common box across all chars
    tmp_all = Image.new("1", (len(text) * 16 + 16, 22), 0)
    da = ImageDraw.Draw(tmp_all)
    cx = 2
    spans: list[tuple[int, int]] = []
    for ch in text:
        t1 = Image.new("1", (20, 22), 0)
        ImageDraw.Draw(t1).text((0, 2), ch, font=font, fill=1)
        bb = t1.getbbox()
        if not bb:
            continue
        gw = bb[2] - bb[0]
        arr_g = np.asarray(t1, dtype=bool)[:, bb[0] : bb[2]]
        # Paste into tmp_all
        tmp_np = np.asarray(tmp_all, dtype=bool).copy()
        tmp_np[:, cx : cx + gw] |= arr_g
        tmp_all = Image.fromarray((tmp_np * 255).astype(np.uint8), "L").convert("1")
        spans.append((cx, cx + gw))
        cx += gw + 1 + tracking
    bb_all = tmp_all.getbbox()
    if not bb_all:
        return
    full_m = np.asarray(tmp_all, dtype=bool)[bb_all[1] : bb_all[3], bb_all[0] : bb_all[2]]
    bh, bw = full_m.shape
    px = int(round((x0 + x1 - bw) / 2.0))
    py = int(y)
    arr = np.asarray(canvas).copy()
    sub = full_m
    dst = arr[py : py + bh, px : px + bw]
    dst[sub, 0] = color[0]
    dst[sub, 1] = color[1]
    dst[sub, 2] = color[2]
    dst[sub, 3] = 255
    canvas.paste(Image.fromarray(arr, "RGBA"))


def _patch_event_f00(
    im: Image.Image,
    *,
    music_variant: bool,
    bold_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
) -> Image.Image:
    orig = np.asarray(im.convert("RGBA")).copy()
    arr = orig.copy()
    h, w, _ = arr.shape

    # 1. Exact row-wise RGBA interpolation across the top title/date header band
    top_y_end = 56 if music_variant else 49
    _draw_row_interp_rgba(arr, 147, 520, 0, top_y_end, slice(140, 146), slice(522, 528))

    # 2. Mid navy instruction bar (zero-blur row-wise clean navy AND reset alpha=245 so ZERO alpha ghost!)
    if music_variant:
        _draw_row_interp_rgba(arr, 20, 502, 274, 312, slice(19, 24), slice(19, 24))
    else:
        _draw_row_interp_rgba(arr, 20, 502, 268, 304, slice(19, 24), slice(19, 24))

    # 3. Lower sky-blue buff header row (keep Current Level pill border & dark right half 100% untouched!)
    if music_variant:
        _draw_row_interp_rgb(arr, 20, 109, 344, 365, slice(615, 636))
        _draw_row_interp_rgb(arr, 192, 634, 344, 365, slice(615, 636))
        arr[348:362, 112:154, :3] = (176, 211, 248)
    else:
        _draw_row_interp_rgb(arr, 18, 65, 339, 358, slice(615, 636))
        _draw_row_interp_rgb(arr, 160, 634, 339, 358, slice(615, 636))
        # Clean ONLY light pill interior (x=68..128, y=341..355), keeping border x=66, y=340/355 & dark half x=129..157 untouched!
        arr[341:355, 68:128, :3] = (180, 214, 255)

    out = Image.fromarray(arr, "RGBA")

    # 4. Crisp 3D rainbow festival title (NEVER clipped at top!)
    if music_variant:
        title = _render_rainbow_title("赫顿玛尔音乐节", bold_font, 23, note_h=20, tracking=1.8, stroke_px=2.0, extrude_px=1.6)
        _composite_centered(out, title, 330, 5)
        _draw_bitmap_text(out, "长期开放", 330, 41, (242, 248, 255), font=bmp_font, shadow_rgb=(4, 18, 52), anchor="mt")
    else:
        title = _render_rainbow_title("赫顿玛尔音乐节", bold_font, 22, note_h=19, tracking=1.8, stroke_px=1.9, extrude_px=1.5)
        _composite_centered(out, title, 330, 2)
        _draw_rounded_pill(out, (278, 34, 382, 47), radius=6, fill_rgba=(4, 48, 126, 232))
        _draw_bitmap_text(out, "长期开放", 330, 35, (244, 250, 255), font=bmp_font, shadow_rgb=(2, 20, 58), anchor="mt")

    # 5. Mid navy instruction text (2 centered crisp 12px lines)
    y_ins = 280 if music_variant else 273
    sh_navy = (4, 16, 48)
    _draw_bitmap_text(out, "通过希曼·斯特拉活动任务获取【音乐节宣传单】。", 263, y_ins, (242, 248, 255), font=bmp_font, shadow_rgb=sh_navy, anchor="mt")
    _draw_bitmap_text(out, "持有宣传单与阿拉德NPC对话可提升庆典进度！", 263, y_ins + 16, (242, 248, 255), font=bmp_font, shadow_rgb=sh_navy, anchor="mt")

    # 6. Lower buff header row
    if music_variant:
        _draw_bitmap_text(out, "增益列表", 56, 349, (12, 40, 88), font=bmp_font, anchor="lt")
        _draw_tight_bitmap_text(out, "当前等级", 112, 154, 349, (14, 44, 94), font=bmp_font, tracking=-2)
        _draw_bitmap_text(out, "每日可选择1种增益。宣传进度达 75% 时将提升增益等级！", 196, 349, (18, 48, 98), font=bmp_font, anchor="lt")
    else:
        _draw_bitmap_text(out, "增益列表", 17, 342, (12, 40, 88), font=bmp_font, anchor="lt")
        _draw_bitmap_text(out, "当前等级", 98, 342, (14, 44, 94), font=bmp_font, anchor="mt")
        _draw_bitmap_text(out, "每日可选择1种增益。宣传进度达 75% 时将提升增益等级！", 164, 342, (18, 48, 98), font=bmp_font, anchor="lt")

    return out


def _patch_event_f18(
    im: Image.Image,
    *,
    music_variant: bool,
    bmp_font: ImageFont.FreeTypeFont,
) -> Image.Image:
    """Buff info tooltip bubble (267×166): clean gradient restore + 3 crisp bullets."""
    arr = np.asarray(im.convert("RGBA")).copy()
    # Preserve rounded border & bottom pointer tail; restore strictly interior from clean LEFT margin
    _draw_row_interp_rgb(arr, 10, 260, 10, 146, slice(6, 9))
    out = Image.fromarray(arr, "RGBA")

    dark = (18, 42, 82)
    blue = (24, 106, 212)
    dot = (92, 138, 212, 255)
    d = ImageDraw.Draw(out)

    bullets = [
        (24, [
            [("每日可选择1种增益，效果全账号生效", dark)],
            [("至次日 06:00。", dark)],
        ]),
        (64, [
            [("本周已选过的增益无法重复选择，", dark)],
            [("每周重置后可再次选择。", dark)],
        ]),
        (104, [
            [("宣传进度达 ", dark), ("75%以上" if not music_variant else "100%以上", blue), (" 时，可消耗4张", dark)],
            [("【", dark), ("音乐节宣传单", blue), ("】每周使用1次", dark), ("增益返场", blue), ("。", dark)],
        ]),
    ]
    for y0, lines in bullets:
        d.ellipse([14, y0 + 3, 19, y0 + 8], fill=dot)
        for li, segs in enumerate(lines):
            _draw_bitmap_rich_line(out, segs, 25, y0 + li * 16, font=bmp_font, align="left")
    return out


def _patch_event_f19(
    im: Image.Image,
    *,
    music_variant: bool,
    bmp_font: ImageFont.FreeTypeFont,
) -> Image.Image:
    """Tutorial dark overlay (661×479): restore 4 speech bubble interiors cleanly + crisp 2-line tips."""
    arr = np.asarray(im.convert("RGBA")).copy()
    if music_variant:
        bubbles = [
            ((59, 93, 261, 150), ["完成希曼·斯特拉活动任务即可", "改善赫顿玛尔城镇风貌！"]),
            ((413, 146, 587, 198), ["拖动滚动条即可浏览", "变化中的赫顿玛尔！"]),
            ((181, 253, 342, 312), ["达到指定宣传进度节点", "即可领取丰厚奖励！"]),
            ((412, 397, 574, 454), ["每日任选1种实用增益", "助力地下城冒险！"]),
        ]
    else:
        bubbles = [
            ((48, 93, 273, 150), ["完成希曼·斯特拉活动任务即可", "改善赫顿玛尔城镇风貌！"]),
            ((413, 146, 587, 198), ["拖动滚动条即可浏览", "变化中的赫顿玛尔！"]),
            ((161, 253, 362, 312), ["达到指定宣传进度节点", "即可领取丰厚奖励！"]),
            ((412, 397, 574, 454), ["每日任选1种实用增益", "助力地下城冒险！"]),
        ]

    # Clean each interior box with exact row-wise clean vertical gradient from bubble's untouched left interior strip
    for (x0, y0, x1, y1), _ in bubbles:
        _draw_row_interp_rgb(arr, x0 + 5, x1 - 5, y0 + 5, y1 - 5, slice(x0 + 4, x0 + 7))

    out = Image.fromarray(arr, "RGBA")
    dark = (16, 40, 80)
    for (x0, y0, x1, y1), lines in bubbles:
        cx = (x0 + x1) // 2
        cy = (y0 + y1) // 2
        total_h = len(lines) * 16 - 4
        sy = cy - total_h // 2
        for li, line in enumerate(lines):
            _draw_bitmap_text(out, line, cx, sy + li * 16, dark, font=bmp_font, anchor="mt")
    return out


def _patch_event_f21(im: Image.Image, bmp_font: ImageFont.FreeTypeFont) -> Image.Image:
    """`Festival Preparations` / `페스티벌 준비` fade ribbon (127×17): zero-blur row tiling + crisp label."""
    orig = np.asarray(im.convert("RGBA")).copy()
    # Exact clean column profile averaged across untouched top (0,1) and bottom (15,16) rows
    col_profile = np.round(np.mean(orig[[0, 1, 15, 16], :, :].astype(np.float32), axis=0)).astype(np.uint8)
    arr = np.broadcast_to(col_profile[None, :, :], orig.shape).copy()
    out = Image.fromarray(arr, "RGBA")
    _draw_bitmap_text(out, "庆典筹备进度", 5, 3, (238, 248, 255), font=bmp_font, shadow_rgb=(6, 16, 36), anchor="lt")
    return out


def _patch_encore_btn(
    im: Image.Image,
    state_idx: int,
    bmp_font: ImageFont.FreeTypeFont,
) -> Image.Image:
    """`Encore Buff` button (104×37): KEEP x=0..32 (circular refresh icon!) 100% untouched."""
    arr = np.asarray(im.convert("RGBA")).copy()
    # Interpolate cleanly across x=33..92, y=6..31 using strictly clean cols 32..34 and 92..94 (avoids 'f' tip at x=90..91!)
    y0, y1 = 6, 31
    _draw_row_interp_rgb(arr, 33, 93, y0, y1, slice(32, 34), slice(92, 94))

    out = Image.fromarray(arr, "RGBA")
    y_off = 1 if state_idx == 36 else 0
    if state_idx == 34:
        fg, sh = (206, 234, 255), (6, 30, 68)
    elif state_idx in (35, 36):
        fg, sh = (244, 252, 255), (0, 48, 108)
    else:  # 37 disabled
        fg, sh = (176, 176, 176), (38, 38, 38)
    _draw_bitmap_text(out, "增益返场", 63, 13 + y_off, fg, font=bmp_font, shadow_rgb=sh, anchor="mt")
    return out


def _fill_vgrad_rgb(
    arr: np.ndarray,
    x0: int,
    x1: int,
    y0: int,
    y1: int,
    c_top: tuple[int, int, int],
    c_bot: tuple[int, int, int],
) -> None:
    """Fill [y0:y1, x0:x1, :3] with a smooth 1D vertical linear RGB gradient (zero blur/seams)."""
    t = np.linspace(0.0, 1.0, max(1, y1 - y0), dtype=np.float32)[:, None, None]
    ct = np.array(c_top, dtype=np.float32)[None, None, :]
    cb = np.array(c_bot, dtype=np.float32)[None, None, :]
    arr[y0:y1, x0:x1, :3] = np.clip(np.round(ct * (1.0 - t) + cb * t), 0, 255).astype(np.uint8)


def _patch_calendar_f00(
    im: Image.Image,
    *,
    music_variant: bool,
    bold_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
) -> Image.Image:
    """Calendar flyer (289×379): distinct layout handling for fest16 (1 slot) vs music (3 slots)."""
    orig = np.asarray(im.convert("RGBA")).copy()
    arr = orig.copy()
    h, w, _ = arr.shape

    if music_variant:
        # Seamless full-width blue vertical gradient over top Korean title (y=0..44)
        _fill_vgrad_rgb(arr, 0, w, 0, 44, (4, 49, 168), (0, 88, 212))
        # Clean dark navy date capsule interior (x=40..249, y=46..58)
        arr[46:58, 40:249, :3] = (4, 49, 128)
        # Seamless full-width blue vertical gradient over Korean subtitle (y=59..100, matching y=100 = (0,98,222))
        _fill_vgrad_rgb(arr, 0, w, 59, 100, (0, 82, 200), (0, 98, 222))
        # Speech bubble (x=108..264, actual top border ~y=114): preserve 3 black slots y=154..190 100% untouched!
        _draw_row_interp_rgb(arr, 110, 265, 116, 151, slice(108, 112))
        _draw_row_interp_rgb(arr, 110, 265, 191, 224, slice(108, 112))
        # Bottom sky-blue banner (x=12..277, y=246..283)
        _draw_row_interp_rgb(arr, 12, 277, 246, 283, slice(8, 12), slice(277, 281))
    else:
        # Seamless full-width blue vertical gradient over top title (y=0..35, removes pink note tip at x=280..288!)
        _fill_vgrad_rgb(arr, 0, w, 0, 35, (10, 44, 134), (4, 60, 172))
        # Clean date capsule interior (x=88..201, y=38..53)
        arr[38:53, 88:201, :3] = (4, 52, 134)
        # Seamless full-width blue vertical gradient over subtitle (y=57..94, matching row 92 = (0,98,218))
        _fill_vgrad_rgb(arr, 0, w, 57, 94, (1, 84, 206), (0, 98, 218))
        # White speech bubble: KEEP " [slot] " y=102..153 100% untouched! Extend right edge to 276 (removes 'n!'!)
        _draw_row_interp_rgb(arr, 109, 276, 155, 221, slice(109, 113))
        # Bottom sky-blue banner (stop at y=281 to cover final speck of old English text)
        _draw_row_interp_rgb(arr, 12, 277, 241, 281, slice(8, 12), slice(277, 281))

    out = Image.fromarray(arr, "RGBA")

    # Title `♪ 赫顿玛尔音乐节 ♬`
    title = _render_rainbow_title("赫顿玛尔音乐节", bold_font, 18, note_h=16, tracking=1.0, stroke_px=1.6, extrude_px=1.3)
    _composite_centered(out, title, w // 2, 4)

    # Date pill text
    if music_variant:
        _draw_bitmap_text(out, "长期开放", w // 2, 46, (244, 250, 255), font=bmp_font, shadow_rgb=(2, 20, 58), anchor="mt")
        sh_sky = (6, 40, 104)
        _draw_bitmap_text(out, "完成赛丽亚旅馆希曼·斯特拉每日任务", w // 2, 64, (244, 250, 255), font=bmp_font, shadow_rgb=sh_sky, anchor="mt")
        _draw_bitmap_rich_line(
            out,
            [("即可获得", (244, 250, 255)), ("【音乐节宣传单】", (255, 228, 76)), ("！", (244, 250, 255))],
            w // 2, 80, font=bmp_font, shadow_rgb=sh_sky,
        )
        # Bubble upper & lower text
        dark = (18, 48, 98)
        _draw_bitmap_text(out, "持宣传单与阿拉德各地", 185, 119, dark, font=bmp_font, anchor="mt")
        _draw_bitmap_text(out, "NPC对话提升进度吧！", 185, 134, dark, font=bmp_font, anchor="mt")
        _draw_bitmap_text(out, "达到指定宣传进度节点", 185, 195, dark, font=bmp_font, anchor="mt")
        _draw_bitmap_text(out, "即可领取丰厚奖励！", 185, 210, dark, font=bmp_font, anchor="mt")
        # Bottom banner
        _draw_bitmap_text(out, "活动期间可自由选择实用冒险增益！", w // 2, 251, (10, 36, 80), font=bmp_font, anchor="mt")
        _draw_bitmap_text(out, "协助筹备庆典可解锁更强增益效果！", w // 2, 267, (28, 66, 120), font=bmp_font, anchor="mt")
    else:
        _draw_rounded_pill(out, (86, 37, 203, 54), radius=8, fill_rgba=(4, 52, 134, 255))
        _draw_bitmap_text(out, "长期开放", w // 2, 40, (244, 250, 255), font=bmp_font, shadow_rgb=(2, 20, 58), anchor="mt")
        sh_sky = (6, 40, 104)
        _draw_bitmap_text(out, "完成赛丽亚旅馆希曼·斯特拉每日任务", w // 2, 62, (244, 250, 255), font=bmp_font, shadow_rgb=sh_sky, anchor="mt")
        _draw_bitmap_rich_line(
            out,
            [("即可获得", (244, 250, 255)), ("【音乐节宣传单】", (255, 228, 76)), ("！", (244, 250, 255))],
            w // 2, 78, font=bmp_font, shadow_rgb=sh_sky,
        )
        # Bubble lower 3 lines (below single black slot!)
        dark = (18, 48, 98)
        _draw_bitmap_text(out, "持有宣传单与阿拉德各地的", 187, 162, dark, font=bmp_font, anchor="mt")
        _draw_bitmap_text(out, "NPC对话提升宣传进度，", 187, 179, dark, font=bmp_font, anchor="mt")
        _draw_bitmap_text(out, "达指定节点即可领取奖励！", 187, 196, dark, font=bmp_font, anchor="mt")
        # Bottom banner
        _draw_bitmap_text(out, "活动期间可自由选择实用冒险增益！", w // 2, 246, (10, 36, 80), font=bmp_font, anchor="mt")
        _draw_bitmap_text(out, "协助筹备庆典可解锁更强增益效果！", w // 2, 263, (28, 66, 120), font=bmp_font, anchor="mt")

    return out


def _replace_npk_members_in_place(src_bytes: bytes, replacements: dict[str, bytes]) -> bytes:
    """Replace IMG members in-place preserving exact offsets, sizes, and updating the 32-byte header SHA-256."""
    import struct
    from sprites import KEY  # noqa: E402

    buf = bytearray(src_bytes)
    count, = struct.unpack_from("<I", buf, 16)
    seen = set()
    for i in range(count):
        p = 20 + 264 * i
        start, size = struct.unpack_from("<II", buf, p)
        enc = bytes(buf[p + 8 : p + 264])
        name = bytes(a ^ b for a, b in zip(enc, KEY)).split(b"\0")[0].decode("cp949", "replace").lower()
        if name in replacements:
            rep = replacements[name]
            if len(rep) != size:
                raise AssertionError(f"member size mismatch for {name}: {len(rep)} != {size}")
            buf[start : start + size] = rep
            seen.add(name)
    if seen != set(replacements):
        raise KeyError(f"missing NPK members: {sorted(set(replacements) - seen)}")
    # Recompute Neople NPK trailing 32-byte header SHA-256
    table_end = 20 + 264 * count
    # Locate the 32-byte digest immediately after NpkIndex table
    digest_off = (table_end // 17) * 17
    buf[table_end : table_end + 32] = hashlib.sha256(bytes(buf[:digest_off])).digest()
    out = bytes(buf)
    if len(out) != len(src_bytes):
        raise AssertionError("NPK length changed!")
    if not verify_npk_header_sha256(out):
        raise AssertionError("NPK header SHA-256 verification failed!")
    return out


def _build_pack(
    spec: dict,
    *,
    bold_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
    preview_dir: Path | None,
) -> tuple[bytes, dict]:
    tag = spec["tag"]
    npk_name = spec["npk"]
    prefix = spec["prefix"]
    music_variant = spec["music_variant"]
    src_npk = BACKUP_SRC_DIR / npk_name
    if not src_npk.is_file():
        raise FileNotFoundError(f"Missing pristine backup NPK: {src_npk}")

    evt_img_name = f"{prefix}210805_festival16_eventui.img"
    cal_img_name = f"{prefix}210805_festival16_calendarui.img"

    evt_raw = atlas.member(src_npk, evt_img_name)
    cal_raw = atlas.member(src_npk, cal_img_name)

    evt_patches = {
        0: lambda im: _patch_event_f00(im, music_variant=music_variant, bold_font=bold_font, bmp_font=bmp_font),
        18: lambda im: _patch_event_f18(im, music_variant=music_variant, bmp_font=bmp_font),
        19: lambda im: _patch_event_f19(im, music_variant=music_variant, bmp_font=bmp_font),
        21: lambda im: _patch_event_f21(im, bmp_font=bmp_font),
        34: lambda im: _patch_encore_btn(im, 34, bmp_font),
        35: lambda im: _patch_encore_btn(im, 35, bmp_font),
        36: lambda im: _patch_encore_btn(im, 36, bmp_font),
        37: lambda im: _patch_encore_btn(im, 37, bmp_font),
    }
    cal_patches = {
        0: lambda im: _patch_calendar_f00(im, music_variant=music_variant, bold_font=bold_font, bmp_font=bmp_font),
    }

    evt_stats: dict[str, int] = {}
    evt_new, evt_prev = repack_img_member_in_place(evt_raw, evt_patches, stats=evt_stats)
    cal_stats: dict[str, int] = {}
    cal_new, cal_prev = repack_img_member_in_place(cal_raw, cal_patches, stats=cal_stats)

    if evt_stats != {"lossless": len(evt_patches)}:
        raise AssertionError(f"{tag} eventui not pure lossless: {evt_stats}")
    if cal_stats != {"lossless": len(cal_patches)}:
        raise AssertionError(f"{tag} calendarui not pure lossless: {cal_stats}")

    patched_npk = _replace_npk_members_in_place(
        src_npk.read_bytes(),
        {evt_img_name.lower(): evt_new, cal_img_name.lower(): cal_new},
    )

    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)
        for fi, im in evt_prev:
            im.save(preview_dir / f"{tag}_evt_f{fi:02d}.png")
        for fi, im in cal_prev:
            im.save(preview_dir / f"{tag}_cal_f{fi:02d}.png")
        # Save zoomed crops for quick inspection
        evt_map = dict(evt_prev)
        evt_map[0].crop((120, 0, 540, 62)).resize((840, 124), Image.Resampling.NEAREST).save(
            preview_dir / f"{tag}_zoom_title.png"
        )
        evt_map[0].crop((10, 332, 420, 368)).resize((820, 72), Image.Resampling.NEAREST).save(
            preview_dir / f"{tag}_zoom_buffrow.png"
        )
        strip = Image.new("RGBA", (104 * 4 + 30, 37 * 3), (20, 30, 50, 255))
        for idx, fi in enumerate((34, 35, 36, 37)):
            z = evt_map[fi].resize((104 * 1, 37 * 1))
            strip.alpha_composite(evt_map[fi].resize((104, 37)), (idx * 110 + 4, 4))
            strip.alpha_composite(z.resize((104, 37)), (idx * 110 + 4, 45))
        # Clean 3x zoomed row of buttons 34..37
        btns_z = Image.new("RGBA", (104 * 4 * 2 + 24, 37 * 2 + 16), (26, 36, 56, 255))
        for idx, fi in enumerate((34, 35, 36, 37)):
            bz = evt_map[fi].resize((104 * 2, 37 * 2), Image.Resampling.NEAREST)
            btns_z.alpha_composite(bz, (idx * (104 * 2 + 6) + 4, 8))
        btns_z.save(preview_dir / f"{tag}_zoom_btns.png")

    info = {
        "tag": tag,
        "npk": npk_name,
        "bytes": len(patched_npk),
        "sha256": hashlib.sha256(patched_npk).hexdigest(),
        "evt_stats": evt_stats,
        "cal_stats": cal_stats,
    }
    return patched_npk, info


def main() -> None:
    ap = argparse.ArgumentParser(description="Zero-blur pure-lossless Event 511 UI localizer")
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--apply", action="store_true")
    ap.add_argument("--rollback", action="store_true")
    ap.add_argument("--preview-dir", type=Path, default=DEFAULT_PREVIEW_DIR)
    args = ap.parse_args()

    if args.rollback:
        _ensure_dfo_closed()
        manifest = DEFAULT_BACKUP_DIR / "manifest.json"
        if not manifest.is_file():
            raise FileNotFoundError(f"No rollback manifest: {manifest}")
        info = json.loads(manifest.read_text(encoding="utf-8"))
        restored = []
        for item in info["packs"]:
            bak = DEFAULT_BACKUP_DIR / item["npk"]
            live = CLIENT_PACKS / item["npk"]
            shutil.copy2(bak, live)
            restored.append(item["npk"])
        print(json.dumps({"status": "rolled_back", "packs": restored}, ensure_ascii=False, indent=2))
        return

    if args.apply:
        _ensure_dfo_closed()

    bold_font = _resolve_bold_font()
    bmp_font = ImageFont.truetype(str(FONT_BITMAP), size=12)

    results = []
    built: list[tuple[dict, bytes, dict]] = []
    for spec in PACK_SPECS:
        patched, info = _build_pack(spec, bold_font=bold_font, bmp_font=bmp_font, preview_dir=args.preview_dir)
        built.append((spec, patched, info))
        results.append(info)

    if args.apply:
        DEFAULT_BACKUP_DIR.mkdir(parents=True, exist_ok=True)
        bak_items = []
        for spec, patched, info in built:
            live = CLIENT_PACKS / spec["npk"]
            bak = DEFAULT_BACKUP_DIR / spec["npk"]
            if not bak.is_file():
                shutil.copy2(live, bak)
            tmp = live.with_suffix(".NPK.tmp")
            tmp.write_bytes(patched)
            shutil.move(str(tmp), str(live))
            if not verify_npk_header_sha256(live.read_bytes()):
                raise AssertionError(f"Post-apply SHA-256 verification failed: {live}")
            bak_items.append({
                "npk": spec["npk"],
                "applied_sha256": info["sha256"],
                "bytes": info["bytes"],
            })
        (DEFAULT_BACKUP_DIR / "manifest.json").write_text(
            json.dumps({"ts": datetime.now(timezone.utc).isoformat(), "packs": bak_items}, ensure_ascii=False, indent=2),
            encoding="utf-8",
        )

    print(json.dumps({
        "status": "applied" if args.apply else "dry_run",
        "dfo_running": _is_dfo_running(),
        "preview_dir": str(args.preview_dir),
        "packs": results,
    }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
