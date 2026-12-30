# -*- coding: utf-8 -*-
"""Cleanly re-localize Event 620 (`达尔维的秘密衣橱` / Dalbi's Secret Closet) into Simplified Chinese.

Always reads pristine original frames from:
  `runtime/ext-event-ui-backup/sprite_live_event_kor_2021_1216_dalbi.NPK`
and patches `sprite_live_event_kor_2021_1216_dalbi.NPK` strictly in-place:
  - Preserves exact member sizes (`53,995` and `125,356`), exact NPK size (`179,931`),
    32-byte header SHA-256, and `NpkIndex.etc` offsets.
  - Strictly asserts `quantized == 0` for both IMGs (zero mosaic / zero palette loss).
  - Keeps decorative cursive `"Secret"` script, Dalbi's portrait (hair, eyepatch, face,
    collar, bow, dress), gothic watermark, arrow dividers, and chibi sprite intact.
  - Uses 4x-supersampled `Noto Sans SC Bold` for the gothic title, 2x-supersampled
    `Noto Sans SC Bold` for headers/buttons with faithful original colors, and crisp
    12px `simsun.ttc` mode-"1" bitmap strike for small text on `kind=14` ARGB1555 frames.

Usage:
  python tools/us100_dalbi_ui_cn.py --dry-run --preview-dir runtime/dalbi-ui-preview
  python tools/us100_dalbi_ui_cn.py --apply --preview-dir runtime/dalbi-ui-preview
  python tools/us100_dalbi_ui_cn.py --rollback
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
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
    dilate_4conn,
    dilate_8conn,
    laplace_inpaint,
    render_bitmap_line,
)
from us100_localize_events_ui import (  # noqa: E402
    repack_img_member_in_place,
    verify_npk_header_sha256,
)

REPO_ROOT = Path(__file__).resolve().parent.parent
DEFAULT_SOURCE_NPK = REPO_ROOT / "runtime" / "ext-event-ui-backup" / "sprite_live_event_kor_2021_1216_dalbi.NPK"
DEFAULT_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_live_event_kor_2021_1216_dalbi.NPK")
DEFAULT_BACKUP_DIR = REPO_ROOT / "runtime" / "dalbi-ui-backup"

CAL_IMG = "sprite/live/event/kor/2021/1216_dalbi/1216_weeklyattendance_calendarui.img"
EVT_IMG = "sprite/live/event/kor/2021/1216_dalbi/1216_weeklyattendance_eventui.img"

FONT_BOLD_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
)
FONT_BITMAP = Path(r"C:\Windows\Fonts\simsun.ttc")


def _resolve_bold_font() -> Path:
    for p in FONT_BOLD_CANDIDATES:
        if p.is_file():
            return p
    raise FileNotFoundError("No bold CJK font found (Noto Sans SC Bold / msyhbd.ttc)")


def _dilate_n(mask: np.ndarray, n: int, conn8: bool = True) -> np.ndarray:
    out = mask.astype(bool).copy()
    fn = dilate_8conn if conn8 else dilate_4conn
    for _ in range(n):
        out = fn(out)
    return out


def _draw_bitmap_text(
    canvas: Image.Image,
    text: str,
    x: int,
    y: int,
    color: tuple[int, int, int],
    *,
    font: ImageFont.FreeTypeFont,
    shadow_rgb: tuple[int, int, int] | None = None,
    shadow_off: tuple[int, int] = (1, 1),
    outline_rgb: tuple[int, int, int] | None = None,
    anchor: str = "lt",
) -> int:
    """Stamp crisp 12px SimSun mode-'1' bitmap line onto RGBA canvas; returns rendered width."""
    _check_font_glyphs(font, [text])
    bm = render_bitmap_line(text, font)
    bh, bw = bm.shape
    if anchor == "mt":
        px = int(round(x - bw / 2.0))
        py = int(y)
    elif anchor == "mm":
        px = int(round(x - bw / 2.0))
        py = int(round(y - bh / 2.0))
    else:
        px, py = int(x), int(y)

    arr = np.asarray(canvas).copy()
    h, w, _ = arr.shape

    def _stamp(mask: np.ndarray, dx: int, dy: int, rgb: tuple[int, int, int]) -> None:
        sy0 = max(0, -(py + dy))
        sx0 = max(0, -(px + dx))
        sy1 = min(bh, h - (py + dy))
        sx1 = min(bw, w - (px + dx))
        if sy1 <= sy0 or sx1 <= sx0:
            return
        sub = mask[sy0:sy1, sx0:sx1]
        dst = arr[py + dy + sy0 : py + dy + sy1, px + dx + sx0 : px + dx + sx1]
        dst[sub, 0] = rgb[0]
        dst[sub, 1] = rgb[1]
        dst[sub, 2] = rgb[2]
        dst[sub, 3] = 255

    if outline_rgb is not None:
        for dy in (-1, 0, 1):
            for dx in (-1, 0, 1):
                if dx or dy:
                    _stamp(bm, dx, dy, outline_rgb)
    if shadow_rgb is not None:
        _stamp(bm, shadow_off[0], shadow_off[1], shadow_rgb)
    _stamp(bm, 0, 0, color)
    canvas.paste(Image.fromarray(arr, "RGBA"))
    return bw


def _draw_bitmap_rich_line(
    canvas: Image.Image,
    segments: list[tuple[str, tuple[int, int, int]]],
    cx: int,
    y: int,
    *,
    font: ImageFont.FreeTypeFont,
    shadow_rgb: tuple[int, int, int] | None = None,
    outline_rgb: tuple[int, int, int] | None = None,
    align: str = "center",
) -> list[tuple[int, int]]:
    """Stamp multi-color bitmap segments on one crisp baseline; returns [(x0, x1), ...] per segment."""
    full = "".join(s for s, _ in segments)
    _check_font_glyphs(font, [full])
    canvas_w = max(360, len(full) * 16 + 40)
    tmp = Image.new("1", (canvas_w, 30), 0)
    d = ImageDraw.Draw(tmp)
    d.text((4, 4), full, font=font, fill=1)
    bb = tmp.getbbox()
    if bb is None:
        return []
    full_w = bb[2] - bb[0]
    full_h = bb[3] - bb[1]
    start_x = int(round(cx - full_w / 2.0)) if align == "center" else int(cx)
    base_y = int(y) - bb[1]

    # Build per-segment masks aligned to the exact same advance positions as full line
    seg_masks: list[tuple[np.ndarray, tuple[int, int, int], tuple[int, int]]] = []
    pos = 0
    for text, color in segments:
        if not text:
            seg_masks.append((np.zeros((full_h, full_w), dtype=bool), color, (0, 0)))
            continue
        prefix_adv = d.textlength(full[:pos], font=font)
        seg_adv = d.textlength(text, font=font)
        seg_im = Image.new("1", (canvas_w, 30), 0)
        ImageDraw.Draw(seg_im).text((4 + prefix_adv, 4), text, font=font, fill=1)
        m = np.asarray(seg_im, dtype=bool)[bb[1] : bb[3], bb[0] : bb[2]]
        x0 = start_x + int(round(prefix_adv + 4 - bb[0]))
        x1 = x0 + int(round(seg_adv))
        seg_masks.append((m, color, (x0, x1)))
        pos += len(text)

    union = np.zeros((full_h, full_w), dtype=bool)
    for m, _, _ in seg_masks:
        union |= m

    arr = np.asarray(canvas).copy()
    h, w, _ = arr.shape
    py = int(y)
    px = start_x

    def _stamp(mask: np.ndarray, dx: int, dy: int, rgb: tuple[int, int, int]) -> None:
        sy0 = max(0, -(py + dy))
        sx0 = max(0, -(px + dx))
        sy1 = min(full_h, h - (py + dy))
        sx1 = min(full_w, w - (px + dx))
        if sy1 <= sy0 or sx1 <= sx0:
            return
        sub = mask[sy0:sy1, sx0:sx1]
        dst = arr[py + dy + sy0 : py + dy + sy1, px + dx + sx0 : px + dx + sx1]
        dst[sub, 0] = rgb[0]
        dst[sub, 1] = rgb[1]
        dst[sub, 2] = rgb[2]
        dst[sub, 3] = 255

    if outline_rgb is not None:
        for dy in (-1, 0, 1):
            for dx in (-1, 0, 1):
                if dx or dy:
                    _stamp(union, dx, dy, outline_rgb)
    if shadow_rgb is not None:
        _stamp(union, 1, 1, shadow_rgb)
    for m, color, _ in seg_masks:
        _stamp(m, 0, 0, color)
    canvas.paste(Image.fromarray(arr, "RGBA"))
    return [span for _, _, span in seg_masks]


def _render_ss_text(
    text: str,
    font_path: Path,
    size: int,
    *,
    fill: tuple[int, int, int, int] | None = None,
    gradient: tuple[tuple[int, int, int], tuple[int, int, int]] | None = None,
    stroke_fill: tuple[int, int, int, int] | None = None,
    stroke_width: float = 0.0,
    shadow_rgba: tuple[int, int, int, int] | None = None,
    shadow_off: tuple[int, int] = (0, 1),
    shadow_blur: float = 0.0,
    scale: int = 2,
    tracking: float = 0.0,
    alpha_threshold: int | None = None,
) -> Image.Image:
    """Render supersampled text sprite with optional vertical/horizontal gradient, outline, and shadow."""
    ft = ImageFont.truetype(str(font_path), size=int(round(size * scale)))
    _check_font_glyphs(ft, [text])
    pad = int(np.ceil((stroke_width + shadow_blur + max(abs(shadow_off[0]), abs(shadow_off[1])) + 4) * scale))

    # Measure total width with tracking
    total_adv = sum(ft.getlength(ch) for ch in text) + tracking * scale * max(0, len(text) - 1)
    min_y, max_y = 10**9, -10**9
    for ch in text:
        bb = ft.getbbox(ch)
        min_y = min(min_y, bb[1])
        max_y = max(max_y, bb[3])
    cw = max(1, int(np.ceil(total_adv)) + pad * 2)
    ch_h = max(1, (max_y - min_y) + pad * 2)

    glyph_l = Image.new("L", (cw, ch_h), 0)
    dg = ImageDraw.Draw(glyph_l)
    cx = float(pad)
    cy = float(pad - min_y)
    for ch in text:
        dg.text((cx, cy), ch, font=ft, fill=255)
        cx += ft.getlength(ch) + tracking * scale

    sprite = Image.new("RGBA", (cw, ch_h), (0, 0, 0, 0))

    if shadow_rgba is not None:
        sh = Image.new("L", (cw, ch_h), 0)
        sh_src = glyph_l
        if stroke_width > 0:
            # Draw stroked silhouette for shadow
            st_tmp = Image.new("L", (cw, ch_h), 0)
            ds = ImageDraw.Draw(st_tmp)
            cx2 = float(pad)
            for ch in text:
                ds.text((cx2, cy), ch, font=ft, fill=255, stroke_width=int(round(stroke_width * scale)), stroke_fill=255)
                cx2 += ft.getlength(ch) + tracking * scale
            sh_src = st_tmp
        sh.paste(sh_src, (int(round(shadow_off[0] * scale)), int(round(shadow_off[1] * scale))))
        if shadow_blur > 0:
            sh = sh.filter(ImageFilter.GaussianBlur(radius=shadow_blur * scale))
        sh_rgba = Image.new("RGBA", (cw, ch_h), (shadow_rgba[0], shadow_rgba[1], shadow_rgba[2], 0))
        sh_a = (np.asarray(sh, dtype=np.float32) * (shadow_rgba[3] / 255.0)).clip(0, 255).astype(np.uint8)
        sh_rgba.putalpha(Image.fromarray(sh_a, "L"))
        sprite.alpha_composite(sh_rgba)

    if stroke_fill is not None and stroke_width > 0:
        st_l = Image.new("L", (cw, ch_h), 0)
        dst = ImageDraw.Draw(st_l)
        cx2 = float(pad)
        sw = max(1, int(round(stroke_width * scale)))
        for ch in text:
            dst.text((cx2, cy), ch, font=ft, fill=255, stroke_width=sw, stroke_fill=255)
            cx2 += ft.getlength(ch) + tracking * scale
        st_rgba = Image.new("RGBA", (cw, ch_h), (stroke_fill[0], stroke_fill[1], stroke_fill[2], 0))
        st_a = (np.asarray(st_l, dtype=np.float32) * (stroke_fill[3] / 255.0)).clip(0, 255).astype(np.uint8)
        st_rgba.putalpha(Image.fromarray(st_a, "L"))
        sprite.alpha_composite(st_rgba)

    if gradient is not None:
        arr_g = np.asarray(glyph_l, dtype=np.float32)
        ys, _ = np.where(arr_g > 8)
        y0_g = int(ys.min()) if len(ys) else 0
        y1_g = int(ys.max()) if len(ys) else ch_h - 1
        t = np.clip((np.arange(ch_h, dtype=np.float32) - y0_g) / max(1, y1_g - y0_g), 0.0, 1.0)
        c0, c1 = np.array(gradient[0], dtype=np.float32), np.array(gradient[1], dtype=np.float32)
        col = (c0[None, :] * (1.0 - t[:, None]) + c1[None, :] * t[:, None]).clip(0, 255).astype(np.uint8)
        fill_arr = np.zeros((ch_h, cw, 4), dtype=np.uint8)
        fill_arr[:, :, :3] = col[:, None, :]
        fill_arr[:, :, 3] = arr_g.astype(np.uint8)
        sprite.alpha_composite(Image.fromarray(fill_arr, "RGBA"))
    elif fill is not None:
        f_rgba = Image.new("RGBA", (cw, ch_h), (fill[0], fill[1], fill[2], 0))
        fa = (np.asarray(glyph_l, dtype=np.float32) * (fill[3] / 255.0)).clip(0, 255).astype(np.uint8)
        f_rgba.putalpha(Image.fromarray(fa, "L"))
        sprite.alpha_composite(f_rgba)

    out_w = max(1, int(round(cw / scale)))
    out_h = max(1, int(round(ch_h / scale)))
    small = sprite.resize((out_w, out_h), Image.Resampling.LANCZOS)
    if alpha_threshold is not None:
        sa = np.asarray(small).copy()
        sa[:, :, 3] = np.where(sa[:, :, 3] >= alpha_threshold, 255, 0).astype(np.uint8)
        small = Image.fromarray(sa, "RGBA")
    bb = small.getbbox()
    return small.crop(bb) if bb else small


def _render_ss_hgradient_text(
    text: str,
    font_path: Path,
    size: int,
    c_left: tuple[int, int, int],
    c_right: tuple[int, int, int],
    *,
    shadow_rgba: tuple[int, int, int, int] = (36, 20, 62, 200),
    shadow_off: tuple[int, int] = (0, 1),
    scale: int = 2,
) -> Image.Image:
    ft = ImageFont.truetype(str(font_path), size=int(round(size * scale)))
    _check_font_glyphs(ft, [text])
    pad = 4 * scale
    bb = ft.getbbox(text)
    cw = max(1, int(np.ceil(bb[2] - bb[0])) + pad * 2)
    ch_h = max(1, int(np.ceil(bb[3] - bb[1])) + pad * 2)

    glyph_l = Image.new("L", (cw, ch_h), 0)
    ImageDraw.Draw(glyph_l).text((pad - bb[0], pad - bb[1]), text, font=ft, fill=255)
    sprite = Image.new("RGBA", (cw, ch_h), (0, 0, 0, 0))

    sh = Image.new("L", (cw, ch_h), 0)
    sh.paste(glyph_l, (shadow_off[0] * scale, shadow_off[1] * scale))
    sh_rgba = Image.new("RGBA", (cw, ch_h), (shadow_rgba[0], shadow_rgba[1], shadow_rgba[2], 0))
    sh_a = (np.asarray(sh, dtype=np.float32) * (shadow_rgba[3] / 255.0)).clip(0, 255).astype(np.uint8)
    sh_rgba.putalpha(Image.fromarray(sh_a, "L"))
    sprite.alpha_composite(sh_rgba)

    arr_g = np.asarray(glyph_l, dtype=np.float32)
    _, xs = np.where(arr_g > 8)
    x0_g = int(xs.min()) if len(xs) else 0
    x1_g = int(xs.max()) if len(xs) else cw - 1
    t = np.clip((np.arange(cw, dtype=np.float32) - x0_g) / max(1, x1_g - x0_g), 0.0, 1.0)
    cl, cr = np.array(c_left, dtype=np.float32), np.array(c_right, dtype=np.float32)
    col = (cl[None, :] * (1.0 - t[:, None]) + cr[None, :] * t[:, None]).clip(0, 255).astype(np.uint8)
    fill_arr = np.zeros((ch_h, cw, 4), dtype=np.uint8)
    fill_arr[:, :, :3] = col[None, :, :]
    fill_arr[:, :, 3] = arr_g.astype(np.uint8)
    sprite.alpha_composite(Image.fromarray(fill_arr, "RGBA"))

    small = sprite.resize((max(1, cw // scale), max(1, ch_h // scale)), Image.Resampling.LANCZOS)
    sbb = small.getbbox()
    return small.crop(sbb) if sbb else small


def _render_ss_rich_line(
    segments: list[tuple[str, tuple[int, int, int]]],
    font_path: Path,
    size: int,
    *,
    stroke_rgb: tuple[int, int, int] | None = None,
    stroke_width: float = 0.0,
    shadow_rgba: tuple[int, int, int, int] | None = None,
    shadow_off: tuple[int, int] = (0, 1),
    scale: int = 2,
    tracking: float = 0.0,
) -> Image.Image:
    """Render supersampled multi-color line with unified outline and shadow."""
    full = "".join(s for s, _ in segments)
    ft = ImageFont.truetype(str(font_path), size=int(round(size * scale)))
    _check_font_glyphs(ft, [full])
    pad = int(np.ceil((stroke_width + max(abs(shadow_off[0]), abs(shadow_off[1])) + 3) * scale))

    total_adv = sum(ft.getlength(ch) for ch in full) + tracking * scale * max(0, len(full) - 1)
    min_y, max_y = 10**9, -10**9
    for ch in full:
        bb = ft.getbbox(ch)
        min_y = min(min_y, bb[1])
        max_y = max(max_y, bb[3])
    cw = max(1, int(np.ceil(total_adv)) + pad * 2)
    ch_h = max(1, (max_y - min_y) + pad * 2)
    cy = float(pad - min_y)

    # Full mask for unified stroke/shadow
    union_l = Image.new("L", (cw, ch_h), 0)
    du = ImageDraw.Draw(union_l)
    cx = float(pad)
    char_pos: list[float] = []
    for ch in full:
        char_pos.append(cx)
        du.text((cx, cy), ch, font=ft, fill=255)
        cx += ft.getlength(ch) + tracking * scale

    sprite = Image.new("RGBA", (cw, ch_h), (0, 0, 0, 0))
    sw = max(1, int(round(stroke_width * scale))) if stroke_width > 0 else 0

    if shadow_rgba is not None:
        sh_src = Image.new("L", (cw, ch_h), 0)
        dsh = ImageDraw.Draw(sh_src)
        for x_c, ch in zip(char_pos, full):
            if sw > 0:
                dsh.text((x_c, cy), ch, font=ft, fill=255, stroke_width=sw, stroke_fill=255)
            else:
                dsh.text((x_c, cy), ch, font=ft, fill=255)
        sh = Image.new("L", (cw, ch_h), 0)
        sh.paste(sh_src, (int(round(shadow_off[0] * scale)), int(round(shadow_off[1] * scale))))
        sh_rgba = Image.new("RGBA", (cw, ch_h), (shadow_rgba[0], shadow_rgba[1], shadow_rgba[2], 0))
        sh_a = (np.asarray(sh, dtype=np.float32) * (shadow_rgba[3] / 255.0)).clip(0, 255).astype(np.uint8)
        sh_rgba.putalpha(Image.fromarray(sh_a, "L"))
        sprite.alpha_composite(sh_rgba)

    if stroke_rgb is not None and sw > 0:
        st_l = Image.new("L", (cw, ch_h), 0)
        dst = ImageDraw.Draw(st_l)
        for x_c, ch in zip(char_pos, full):
            dst.text((x_c, cy), ch, font=ft, fill=255, stroke_width=sw, stroke_fill=255)
        st_rgba = Image.new("RGBA", (cw, ch_h), (stroke_rgb[0], stroke_rgb[1], stroke_rgb[2], 0))
        st_rgba.putalpha(st_l)
        sprite.alpha_composite(st_rgba)

    idx = 0
    for text, rgb in segments:
        if not text:
            continue
        seg_l = Image.new("L", (cw, ch_h), 0)
        ds = ImageDraw.Draw(seg_l)
        for j, ch in enumerate(text):
            ds.text((char_pos[idx + j], cy), ch, font=ft, fill=255)
        seg_rgba = Image.new("RGBA", (cw, ch_h), (rgb[0], rgb[1], rgb[2], 0))
        seg_rgba.putalpha(seg_l)
        sprite.alpha_composite(seg_rgba)
        idx += len(text)

    out_w = max(1, int(round(cw / scale)))
    out_h = max(1, int(round(ch_h / scale)))
    small = sprite.resize((out_w, out_h), Image.Resampling.LANCZOS)
    sbb = small.getbbox()
    return small.crop(sbb) if sbb else small


def _composite_centered(canvas: Image.Image, sprite: Image.Image, cx: int, y: int) -> None:
    canvas.alpha_composite(sprite, (int(round(cx - sprite.width / 2.0)), int(y)))


def _flatten_rgb_on_canvas(canvas: Image.Image, sprite: Image.Image, x: int, y: int) -> None:
    """Alpha-composite sprite onto an opaque canvas keeping alpha=255 (friendly to ARGB1555)."""
    patch = canvas.copy()
    patch.alpha_composite(sprite, (x, y))
    arr = np.asarray(patch).copy()
    arr[:, :, 3] = 255
    canvas.paste(Image.fromarray(arr, "RGBA"))


def _clean_dalbi_title_mask(arr: np.ndarray, x0: int, y0: int, x1: int, y1: int, *, side: str) -> np.ndarray:
    """Build tight mask of deep indigo-purple Korean title strokes without touching 'Secret' or Dalbi."""
    h, w, _ = arr.shape
    mask = np.zeros((h, w), dtype=bool)
    roi = arr[y0:y1, x0:x1]
    r = roi[:, :, 0].astype(np.int16)
    g = roi[:, :, 1].astype(np.int16)
    b = roi[:, :, 2].astype(np.int16)

    is_white_secret = (r > 195) & (g > 175) & (b > 195)
    # Catch full deep-violet fill plus sparkle-tinted strokes (G up to 88 when B > G + 25)
    core = (r < 165) & (g < 88) & (b > 60) & ((b - g) > 24) & (~is_white_secret)

    # Anti-aliased magenta/violet fringe directly attached to core strokes
    fringe = (r < 215) & (g < 125) & (b > 75) & ((b - g) > 18) & (~is_white_secret)

    # Protect Dalbi's pastel hair/face/eyepatch!
    yy, xx = np.mgrid[y0:y1, x0:x1]
    if side == "right":
        # evt_00: Dalbi's hair starts around x=216..226; only the rightmost `ㅏ` tick of `장`
        # pokes into x=216..225 with G<=24, R<=40, B>=75.
        dalbi_protect = (xx >= 216) & ~((r < 48) & (g < 28) & (b > 70) & (xx <= 225))
    else:
        # cal_00: Dalbi's hair/hat sits on the left x<75; strictly protect pixels with G>=58 or R>=125
        dalbi_protect = (xx < 75) & ~((r < 115) & (g < 52) & (b > 70))

    core &= ~dalbi_protect
    dil = _dilate_n(core, 1, conn8=True)
    tight = core | (dil & (fringe | (~is_white_secret & ~dalbi_protect)))
    mask[y0:y1, x0:x1] = tight
    return mask


def _quantize_alpha_levels(sprite: Image.Image, levels: int = 2) -> Image.Image:
    """Crisp alpha quantization on RGBA sprite to keep button/ARGB1555 zlib compact and sharp."""
    arr = np.asarray(sprite.convert("RGBA")).copy()
    a = arr[:, :, 3].astype(np.float32)
    if levels <= 2:
        arr[:, :, 3] = np.where(a >= 112, 255, 0).astype(np.uint8)
    else:
        step = 255.0 / (levels - 1)
        arr[:, :, 3] = np.clip(np.round(a / step) * step, 0, 255).astype(np.uint8)
    return Image.fromarray(arr, "RGBA")


def _inpaint_title_pink_clean(arr: np.ndarray, mask: np.ndarray, y0: int, y1: int, x0: int, x1: int) -> np.ndarray:
    """Inpaint pink diamond-grid title area smoothly using pure harmonic Laplace diffusion."""
    return laplace_inpaint(arr, mask, iterations=460, roi_slice=(slice(y0, y1), slice(x0, x1)))


def _patch_evt_00(im: Image.Image, bold_font: Path, bmp_font: Path, previews: dict[str, Image.Image] | None) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape

    # 1. Title (`달비의 비밀 옷장`): keep white cursive "Secret" and Dalbi's hair/eyepatch untouched
    m_title = _clean_dalbi_title_mask(arr, 68, 4, 226, 78, side="right")
    # Remove the sparkle-tinted purple pixel in `달` (x=115..160, y=6..26)
    sp = arr[6:26, 115:160]
    sr, sg, sb = sp[:, :, 0].astype(np.int16), sp[:, :, 1].astype(np.int16), sp[:, :, 2].astype(np.int16)
    m_sp = (sg < 120) & ((sb - sg) > 14) & (sr < 240)
    m_title[6:26, 115:160] |= _dilate_n(m_sp, 1, conn8=True)
    # Remove faint dark title drop-shadow immediately under `비밀 옷장` (y=71..79, x=72..215)
    bs = arr[71:79, 72:215]
    bsr, bsg, bsb = bs[:, :, 0].astype(np.int16), bs[:, :, 1].astype(np.int16), bs[:, :, 2].astype(np.int16)
    m_title[71:79, 72:215] |= (bsg < 116) & (bsr < 220)
    arr = _inpaint_title_pink_clean(arr, m_title, 0, 82, 60, 232)

    # 2. Subtitle (`y=103..140`): split cleanly at Dalbi's outfit silhouette
    m_sub = np.zeros((h, w), dtype=bool)
    # 2a. Line 1 pink-bg region (x=72..213, y=104..120)
    r1 = arr[104:120, 72:213]
    rr, rg, rb = r1[:, :, 0].astype(np.int16), r1[:, :, 1].astype(np.int16), r1[:, :, 2].astype(np.int16)
    l1_core = ((rg > 165) & (rr + rg + rb > 500)) | ((rr > 205) & (rg > 188) & (rb < 165))
    l1_shad = (rr < 175) | (rg < 82) | (rb < 140)
    m_sub[104:120, 72:213] = _dilate_n(l1_core | l1_shad, 1, conn8=True)

    # 2b. Line 1 right tip overlapping Dalbi hair/collar (x=213..226, y=105..120)
    r1r = arr[105:120, 213:226]
    rr, rg, rb = r1r[:, :, 0].astype(np.int16), r1r[:, :, 1].astype(np.int16), r1r[:, :, 2].astype(np.int16)
    l1r_dark = (np.maximum(np.maximum(rr, rg), rb) <= 95) | (rg <= 72)
    l1r_white = (rr >= 220) & (rg >= 215) & (rb >= 220)
    l1r_glyph = l1r_white & _dilate_n(l1r_dark, 3, conn8=True)
    m_sub[105:120, 213:226] = l1r_glyph | (l1r_dark & _dilate_n(l1r_glyph, 2, conn8=True))

    # 2c. Line 2 pink-bg region (x=20..199, y=120..140) — extends to x=199 to catch yellow `타` cleanly
    r2 = arr[120:140, 20:199]
    rr, rg, rb = r2[:, :, 0].astype(np.int16), r2[:, :, 1].astype(np.int16), r2[:, :, 2].astype(np.int16)
    l2_core = ((rg > 160) & (rr + rg + rb > 480)) | ((rr > 195) & (rg > 175) & (rb < 170))
    l2_shad = (rr < 178) | (rg < 86) | (rb < 142)
    m_sub[120:140, 20:199] = _dilate_n(l2_core | l2_shad, 1, conn8=True)

    # 2d. Line 2 Dalbi vest/sleeve overlap (x=199..281, y=122..136):
    #     Mask Korean `도 받아볼까요?` band cleanly while protecting her red bow (r - g > 38)
    #     and keeping clean top collar (y<=121) & bottom dress/lace (y>=137) as Laplace anchors.
    r2r = arr[122:137, 199:281]
    rr, rg, rb = r2r[:, :, 0].astype(np.int16), r2r[:, :, 1].astype(np.int16), r2r[:, :, 2].astype(np.int16)
    is_red_bow = (rr - rg) > 38
    m_sub[122:137, 199:281] = ~is_red_bow

    # Inpaint pink subtitle area & Dalbi vest seam separately so pink never bleeds onto dark vest!
    m_pink = m_sub.copy()
    m_pink[104:120, 213:] = False
    m_pink[120:, 196:] = False
    arr = laplace_inpaint(arr, m_pink, iterations=340, roi_slice=(slice(102, 142), slice(16, 215)))

    m_vest = m_sub.copy()
    m_vest[104:120, :213] = False
    m_vest[120:, :196] = False
    arr = laplace_inpaint(arr, m_vest, iterations=260, roi_slice=(slice(105, 140), slice(195, 285)))

    # 3. Date pill interior (x=60..232, y=84..98)
    arr[84:99, 60:233, 0] = 156
    arr[84:99, 60:233, 1] = 65
    arr[84:99, 60:233, 2] = 106
    arr[84:99, 60:233, 3] = 255

    # 4. Middle purple Header 1 (`이번 주 접속 시간`, x=98..200, y=154..174)
    h1 = arr[154:174, 98:200]
    hr, hg, hb = h1[:, :, 0].astype(np.int16), h1[:, :, 1].astype(np.int16), h1[:, :, 2].astype(np.int16)
    col_med = np.median(arr[150:155, 98:200, :3].astype(np.int16), axis=0)
    m_h1_local = ((hr - col_med[:, 0]) > 24) | ((hg - col_med[:, 1]) > 24) | ((hb - col_med[:, 2]) > 24)
    m_h1 = np.zeros((h, w), dtype=bool)
    m_h1[154:174, 98:200] = _dilate_n(m_h1_local | ((hr > 152) & (hg > 116) & (hb > 198)), 1, conn8=True)
    arr = laplace_inpaint(arr, m_h1, iterations=200, roi_slice=(slice(150, 178), slice(90, 208)))

    # 5. Middle purple Header 2 (`달비가 준비한 선물`, x=80..224, y=206..230; arrow divider starts at y>=232)
    h2 = arr[206:230, 80:224]
    hr, hg, hb = h2[:, :, 0].astype(np.int16), h2[:, :, 1].astype(np.int16), h2[:, :, 2].astype(np.int16)
    h2_core = ((hr > 158) & (hg > 122)) | ((hr > 185) & (hg > 155) & (hb < 168))
    h2_dark = (hr < 102) & (hg < 70) & (hb < 165)
    m_h2 = np.zeros((h, w), dtype=bool)
    m_h2[206:230, 80:224] = _dilate_n(h2_core, 1, conn8=True) | (h2_dark & _dilate_n(h2_core, 3, conn8=True))
    arr = laplace_inpaint(arr, m_h2, iterations=240, roi_slice=(slice(202, 232), slice(74, 228)))

    # 6. Bottom dark-indigo banner (`아바타 외형을 확인할 수 있어요!`, x=60..238, y=348..370)
    b3 = arr[348:370, 60:238]
    br, bg, bb = b3[:, :, 0].astype(np.int16), b3[:, :, 1].astype(np.int16), b3[:, :, 2].astype(np.int16)
    b3_core = (br > 52) | (bg > 42) | (bb > 128)
    b3_dark = (br < 26) & (bg < 20) & (bb < 90)
    m_b3 = np.zeros((h, w), dtype=bool)
    m_b3[348:370, 60:238] = _dilate_n(b3_core, 1, conn8=True) | (b3_dark & _dilate_n(b3_core, 2, conn8=True))
    arr = laplace_inpaint(arr, m_b3, iterations=220, roi_slice=(slice(344, 374), slice(54, 244)))

    # 7. Bottom charcoal notice bar (`y=412..446`)
    arr[412:447, 4:295, :3] = (24, 24, 24)
    arr[412:447, 4:295, 3] = 255

    clean = Image.fromarray(arr, "RGBA")
    if previews is not None:
        previews["evt_00_clean_bg"] = clean.copy()

    out = clean.copy()
    # Render Title (crisp 4x supersampled Noto Sans SC Bold, NO Gaussian blur, slightly shifted right of 'Secret')
    t1 = _render_ss_text(
        "达尔维的", bold_font, 25,
        gradient=((104, 24, 140), (42, 10, 96)),
        stroke_fill=(255, 236, 248, 255), stroke_width=1.4,
        scale=4, tracking=1.0, alpha_threshold=112,
    )
    t2 = _render_ss_text(
        "秘密衣橱", bold_font, 27,
        gradient=((96, 22, 136), (34, 8, 88)),
        stroke_fill=(255, 236, 248, 255), stroke_width=1.4,
        scale=4, tracking=1.2, alpha_threshold=112,
    )
    _composite_centered(out, t1, 149, 6)
    _composite_centered(out, t2, 149, 39)

    # Date pill crisp 12px bitmap
    _draw_bitmap_text(out, "长期开放", 146, 85, (255, 246, 252), font=bmp_font, shadow_rgb=(90, 30, 62), anchor="mt")

    # Subtitle crisp 12px SimSun mode-'1' bitmap (razor sharp in ARGB1555 & tiny zlib!)
    _draw_bitmap_rich_line(
        out,
        [("每周累计游玩DNF满 2 小时，", (255, 255, 255))],
        149, 105, font=bmp_font, shadow_rgb=(42, 12, 68), outline_rgb=(68, 20, 92),
    )
    _draw_bitmap_rich_line(
        out,
        [
            ("即可领取达尔维珍藏的", (255, 255, 255)),
            ("哥特萝莉装扮", (255, 240, 106)),
            ("！", (255, 255, 255)),
        ],
        149, 123, font=bmp_font, shadow_rgb=(42, 12, 68), outline_rgb=(68, 20, 92),
    )

    # Middle headers crisp 12px SimSun / sharp bold (100% ARGB1555-friendly!)
    _draw_bitmap_text(
        out, "本周累计在线时间", 149, 159, (226, 218, 255),
        font=bmp_font, shadow_rgb=(54, 28, 108), anchor="mt",
    )

    hdr2 = _render_ss_rich_line(
        [("达尔维准备的", (255, 255, 255)), ("礼物", (255, 232, 98))],
        bold_font, 14,
        shadow_rgba=(46, 18, 90, 220), shadow_off=(0, 1),
        scale=2, tracking=0.3,
    )
    _composite_centered(out, _quantize_alpha_levels(hdr2, levels=2), 149, 210)

    # Bottom dark-indigo banner header crisp 12px bitmap
    _draw_bitmap_text(
        out, "可预览全职业装扮外观！", 149, 355, (228, 220, 255),
        font=bmp_font, outline_rgb=(18, 12, 68), shadow_rgb=(12, 8, 48), anchor="mt",
    )

    # Bottom charcoal notice (crisp 12px SimSun mode-'1' bitmap)
    _draw_bitmap_text(
        out, "• 获得的装扮均为无法交易、合成、分解、", 10, 417, (172, 172, 178), font=bmp_font
    )
    _draw_bitmap_text(
        out, "  染色状态。", 10, 431, (172, 172, 178), font=bmp_font
    )

    out_arr = np.asarray(out).copy()
    out_arr[:, :, 3] = 255
    return Image.fromarray(out_arr, "RGBA")


def _patch_cal_00(im: Image.Image, bold_font: Path, bmp_font: Path, previews: dict[str, Image.Image] | None) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape

    # 1. Title (`달비의 비밀 옷장`): protect Dalbi on left (x<75) and white "Secret" on right (x>=195)
    m_title = _clean_dalbi_title_mask(arr, 50, 4, 216, 78, side="left")
    sp = arr[6:26, 100:160]
    sr, sg, sb = sp[:, :, 0].astype(np.int16), sp[:, :, 1].astype(np.int16), sp[:, :, 2].astype(np.int16)
    m_title[6:26, 100:160] |= _dilate_n((sg < 120) & ((sb - sg) > 14) & (sr < 240), 1, conn8=True)
    bs = arr[71:79, 52:214]
    bsr, bsg, bsb = bs[:, :, 0].astype(np.int16), bs[:, :, 1].astype(np.int16), bs[:, :, 2].astype(np.int16)
    m_title[71:79, 52:214] |= (bsg < 116) & (bsr < 220)
    arr = _inpaint_title_pink_clean(arr, m_title, 0, 82, 46, 222)

    # 2. Date pill interior (x=52..226, y=84..98), leaving left bow overlap intact
    arr[84:99, 52:227, 0] = 156
    arr[84:99, 52:227, 1] = 65
    arr[84:99, 52:227, 2] = 106
    arr[84:99, 52:227, 3] = 255

    # 3. Purple subtitle (`y=114..160`), keep arrow divider (y>=165) intact
    s_roi = arr[114:160, 8:270]
    sr, sg, sb = s_roi[:, :, 0].astype(np.int16), s_roi[:, :, 1].astype(np.int16), s_roi[:, :, 2].astype(np.int16)
    s_core = ((sr > 170) & (sg > 135)) | ((sr > 195) & (sg > 175) & (sb < 170))
    s_dark = (sr < 118) & (sg < 72) & (sb < 168)
    m_sub = np.zeros((h, w), dtype=bool)
    m_sub[114:160, 8:270] = _dilate_n(s_core, 1, conn8=True) | (s_dark & _dilate_n(s_core, 3, conn8=True))
    arr = laplace_inpaint(arr, m_sub, iterations=260, roi_slice=(slice(111, 163), slice(4, 274)))

    # 4. Body paragraph (`x=11..203, y=176..306`), keep chibi (x>=209) untouched
    b_roi = arr[176:306, 11:203]
    br, bg, bb = b_roi[:, :, 0].astype(np.int16), b_roi[:, :, 1].astype(np.int16), b_roi[:, :, 2].astype(np.int16)
    b_core = ((br > 160) & (bg > 125) & (bb > 190)) | ((br > 198) & (bg < 195) & (bb > 172))
    b_dark = (br < 82) & (bg < 64) & (bb < 152)
    m_body = np.zeros((h, w), dtype=bool)
    m_body[176:306, 11:203] = _dilate_n(b_core, 1, conn8=True) | (b_dark & _dilate_n(b_core, 2, conn8=True))
    arr = laplace_inpaint(arr, m_body, iterations=260, roi_slice=(slice(174, 310), slice(6, 206)))

    clean = Image.fromarray(arr, "RGBA")
    if previews is not None:
        previews["cal_00_clean_bg"] = clean.copy()

    out = clean.copy()
    # Title (crisp unblurred, lossless ARGB1555!)
    t1 = _render_ss_text(
        "达尔维的", bold_font, 23,
        gradient=((104, 24, 140), (42, 10, 96)),
        stroke_fill=(255, 236, 248, 255), stroke_width=1.4,
        scale=4, tracking=1.0, alpha_threshold=112,
    )
    t2 = _render_ss_text(
        "秘密衣橱", bold_font, 25,
        gradient=((96, 22, 136), (34, 8, 88)),
        stroke_fill=(255, 236, 248, 255), stroke_width=1.4,
        scale=4, tracking=1.2, alpha_threshold=112,
    )
    _composite_centered(out, t1, 136, 7)
    _composite_centered(out, t2, 136, 39)

    # Date pill crisp 12px bitmap
    _draw_bitmap_text(out, "长期开放", 139, 85, (255, 246, 252), font=bmp_font, shadow_rgb=(90, 30, 62), anchor="mt")

    # Purple subtitle with yellow highlight + 3 small yellow dots above `2 小时`
    s1_txt = [("每周 ", (255, 240, 106)), ("2 小时", (255, 240, 106)), (" 游玩DNF，", (255, 255, 255))]
    s1_spans = _draw_bitmap_rich_line(
        out, s1_txt, 139, 123, font=bmp_font, shadow_rgb=(46, 18, 90), outline_rgb=(66, 26, 108)
    )
    # 3 small yellow dots (2x2) centered over "2 小时"
    if len(s1_spans) >= 2:
        dx0, dx1 = s1_spans[1]
        d = ImageDraw.Draw(out)
        dcx = (dx0 + dx1) // 2
        for off in (-12, 0, 12):
            d.rectangle([dcx + off - 1, 117, dcx + off, 118], fill=(255, 240, 106, 255))

    _draw_bitmap_rich_line(
        out,
        [("即可领取达尔维珍藏的", (255, 255, 255)), ("哥特萝莉装扮", (255, 240, 106)), ("！", (255, 255, 255))],
        139, 141, font=bmp_font, shadow_rgb=(46, 18, 90), outline_rgb=(66, 26, 108),
    )

    # Body paragraph (crisp 12px SimSun mode-'1' bitmap, x=16, exact pink highlights)
    white = (246, 238, 255)
    pink = (255, 152, 244)
    sh = (42, 18, 84)
    _draw_bitmap_text(out, "希尔斯将达尔维珍藏的", 16, 186, white, font=bmp_font, shadow_rgb=sh)
    _draw_bitmap_text(out, "装扮套装精心改良后，", 16, 204, white, font=bmp_font, shadow_rgb=sh)
    _draw_bitmap_text(out, "作为礼物送给冒险家！", 16, 222, white, font=bmp_font, shadow_rgb=sh)

    _draw_bitmap_text(out, "每周游玩 2 小时，满 5 周", 16, 250, white, font=bmp_font, shadow_rgb=sh)
    _draw_bitmap_rich_line(
        out, [("即可获得", white), ("无期限哥特萝莉装扮", pink)], 16, 268, font=bmp_font, shadow_rgb=sh, align="left"
    )
    _draw_bitmap_rich_line(
        out, [("与", white), ("灿烂的徽章自选礼盒", pink), ("。", white)], 16, 286, font=bmp_font, shadow_rgb=sh, align="left"
    )

    out_arr = np.asarray(out).copy()
    out_arr[:, :, 3] = 255
    return Image.fromarray(out_arr, "RGBA")


def _patch_evt_03(im: Image.Image, bold_font: Path, bmp_font: Path) -> Image.Image:
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape

    m = np.zeros((h, w), dtype=bool)
    # Line 1 green/yellow title (x=58..242, y=12..31)
    r1 = arr[12:31, 58:242]
    rr, rg, rb = r1[:, :, 0].astype(np.int16), r1[:, :, 1].astype(np.int16), r1[:, :, 2].astype(np.int16)
    m[12:31, 58:242] = _dilate_n((rg > 115) & (rr + rg + rb > 250), 1, conn8=True)
    # Line 2 lavender text (x=30..268, y=32..48)
    r2 = arr[32:48, 30:268]
    rr, rg, rb = r2[:, :, 0].astype(np.int16), r2[:, :, 1].astype(np.int16), r2[:, :, 2].astype(np.int16)
    m[32:48, 30:268] = _dilate_n((rr > 130) & (rg > 105) & (rb > 155), 1, conn8=True)

    arr = laplace_inpaint(arr, m, iterations=240, roi_slice=(slice(10, 50), slice(24, 274)))
    out = Image.fromarray(arr, "RGBA")

    title = _render_ss_hgradient_text(
        "本周参与已完成！", bold_font, 15,
        (236, 238, 112), (72, 230, 112),
        shadow_rgba=(36, 20, 62, 200), shadow_off=(0, 1), scale=2,
    )
    _composite_centered(out, title, 149, 13)
    _draw_bitmap_text(
        out, "每周四 06:00 后可再次参与。", 149, 34, (226, 198, 250),
        font=bmp_font, shadow_rgb=(42, 22, 70), anchor="mt",
    )
    out_arr = np.asarray(out).copy()
    out_arr[:, :, 3] = 255
    return Image.fromarray(out_arr, "RGBA")


def _patch_button(
    im: Image.Image,
    text: str,
    bold_font: Path,
    *,
    fill: tuple[int, int, int],
    outline: tuple[int, int, int],
    keep: tuple[int, int, int, int],
    font_size: int,
    y_shift: int = 0,
) -> Image.Image:
    """Reconstruct clean gradient button interior from side strips and stamp crisp bold label."""
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w, _ = arr.shape
    kl, kt, kr, kb = keep

    # Reconstruct each interior row from median of left & right clean inner strips
    left_s = arr[kt : h - kb, max(0, kl - 1) : kl + 2, :3]
    right_s = arr[kt : h - kb, max(0, w - kr - 2) : min(w, w - kr + 1), :3]
    strips = np.concatenate([left_s, right_s], axis=1)
    row_rgb = np.median(strips, axis=1).round().astype(np.uint8)
    arr[kt : h - kb, kl : w - kr, :3] = row_rgb[:, None, :]

    out = Image.fromarray(arr, "RGBA")
    # Crisp 2-color button label: pure solid fill + thin crisp dark-brown shadow/outline
    # (zero FASTOCTREE speckle, authentic DNF contrast, and 100% lossless zlib!)
    sprite = _render_ss_text(
        text, bold_font, font_size,
        fill=(fill[0], fill[1], fill[2], 255),
        stroke_fill=(outline[0], outline[1], outline[2], 255), stroke_width=0.6,
        shadow_rgba=(outline[0], outline[1], outline[2], 255), shadow_off=(0, 1),
        scale=2, alpha_threshold=112,
    )
    sp_arr = np.asarray(sprite).copy()
    on = sp_arr[:, :, 3] > 0
    lum = sp_arr[:, :, 0].astype(np.int16) * 3 + sp_arr[:, :, 1].astype(np.int16) * 6 + sp_arr[:, :, 2].astype(np.int16)
    mid_lum = ((fill[0] + outline[0]) * 3 + (fill[1] + outline[1]) * 6 + (fill[2] + outline[2])) // 2
    sp_arr[on & (lum >= mid_lum), :3] = fill
    sp_arr[on & (lum < mid_lum), :3] = outline
    px = int(round((w - sprite.width) / 2.0))
    py = int(round((h - sprite.height) / 2.0)) - 1 + y_shift
    out.alpha_composite(Image.fromarray(sp_arr, "RGBA"), (px, py))
    return out


def _patch_evt_16(im: Image.Image, bmp_font: Path) -> Image.Image:
    """Clear only pure-text transparent bands of all-class preview sheet and stamp crisp bitmap labels."""
    arr = np.asarray(im.convert("RGBA")).copy()
    # Character sprites end strictly at y=126 and y=320
    arr[132:150, :, :] = 0
    arr[326:345, :, :] = 0
    arr[356:371, :, :] = 0
    out = Image.fromarray(arr, "RGBA")

    brown = (148, 115, 57)
    row1 = [
        ("鬼剑士(男)", 29),
        ("鬼剑士(女)", 119),
        ("格斗家(男)", 209),
        ("格斗家(女)", 298),
        ("魔法师(男)", 389),
        ("魔法师(女)", 478),
        ("守护者", 567),
    ]
    row2 = [
        ("神枪手(男)", 29),
        ("神枪手(女)", 112),
        ("圣职者(男)", 209),
        ("圣职者(女)", 298),
        ("魔枪士", 392),
        ("枪剑士", 475),
        ("暗夜使者", 567),
    ]
    for label, cx in row1:
        _draw_bitmap_text(out, label, cx, 136, brown, font=bmp_font, anchor="mt")
    for label, cx in row2:
        _draw_bitmap_text(out, label, cx, 330, brown, font=bmp_font, anchor="mt")
    _draw_bitmap_text(out, "可预览全职业哥特萝莉装扮外观！", 298, 359, (123, 123, 123), font=bmp_font, anchor="mt")
    return out


def build_localized_npk(source_npk: Path, preview_dir: Path | None = None) -> tuple[bytes, dict]:
    raw_npk = source_npk.read_bytes()
    if not verify_npk_header_sha256(raw_npk):
        raise ValueError(f"source NPK header SHA-256 verification failed: {source_npk}")

    idx = atlas.index(source_npk)
    cal_off, cal_sz = idx[CAL_IMG.casefold()]
    evt_off, evt_sz = idx[EVT_IMG.casefold()]

    cal_raw = raw_npk[cal_off : cal_off + cal_sz]
    evt_raw = raw_npk[evt_off : evt_off + evt_sz]

    bold_font_path = _resolve_bold_font()
    bmp_font = ImageFont.truetype(str(FONT_BITMAP), size=12)

    previews: dict[str, Image.Image] = {}

    cal_patchers = {
        0: lambda im: _patch_cal_00(im, bold_font_path, bmp_font, previews),
    }
    evt_patchers = {
        0: lambda im: _patch_evt_00(im, bold_font_path, bmp_font, previews),
        3: lambda im: _patch_evt_03(im, bold_font_path, bmp_font),
        6: lambda im: _patch_button(
            im, "领取", bold_font_path,
            fill=(255, 242, 168), outline=(116, 76, 18), keep=(4, 4, 4, 4), font_size=11,
        ),
        7: lambda im: _patch_button(
            im, "领取", bold_font_path,
            fill=(255, 252, 192), outline=(136, 94, 28), keep=(4, 4, 4, 4), font_size=11,
        ),
        8: lambda im: _patch_button(
            im, "领取", bold_font_path,
            fill=(255, 252, 192), outline=(136, 94, 28), keep=(4, 4, 4, 4), font_size=11, y_shift=1,
        ),
        9: lambda im: _patch_button(
            im, "领取", bold_font_path,
            fill=(228, 228, 232), outline=(84, 84, 90), keep=(4, 4, 4, 4), font_size=11,
        ),
        12: lambda im: _patch_button(
            im, "参观达尔维的衣橱", bold_font_path,
            fill=(255, 244, 184), outline=(110, 72, 16), keep=(5, 4, 5, 4), font_size=13,
        ),
        13: lambda im: _patch_button(
            im, "参观达尔维的衣橱", bold_font_path,
            fill=(255, 252, 200), outline=(132, 92, 24), keep=(5, 4, 5, 4), font_size=13,
        ),
        14: lambda im: _patch_button(
            im, "参观达尔维的衣橱", bold_font_path,
            fill=(255, 252, 200), outline=(132, 92, 24), keep=(5, 4, 5, 4), font_size=13, y_shift=1,
        ),
        15: lambda im: _patch_button(
            im, "参观达尔维的衣橱", bold_font_path,
            fill=(228, 228, 232), outline=(82, 82, 88), keep=(5, 4, 5, 4), font_size=13,
        ),
        16: lambda im: _patch_evt_16(im, bmp_font),
    }

    cal_stats: dict[str, int] = {}
    cal_rebuilt, _ = repack_img_member_in_place(cal_raw, cal_patchers, img_name=CAL_IMG, stats=cal_stats)
    if len(cal_rebuilt) != cal_sz:
        raise AssertionError(f"calendar IMG size mismatch: {len(cal_rebuilt)} != {cal_sz}")
    if any(k != "lossless" for k in cal_stats):
        raise AssertionError(f"calendar IMG not purely lossless (disallowed): {cal_stats}")

    evt_stats: dict[str, int] = {}
    evt_rebuilt, _ = repack_img_member_in_place(evt_raw, evt_patchers, img_name=EVT_IMG, stats=evt_stats)
    if len(evt_rebuilt) != evt_sz:
        raise AssertionError(f"event IMG size mismatch: {len(evt_rebuilt)} != {evt_sz}")
    if any(k != "lossless" for k in evt_stats):
        raise AssertionError(f"event IMG not purely lossless (disallowed): {evt_stats}")

    buf = bytearray(raw_npk)
    buf[cal_off : cal_off + cal_sz] = cal_rebuilt
    buf[evt_off : evt_off + evt_sz] = evt_rebuilt
    new_npk = bytes(buf)
    if len(new_npk) != len(raw_npk):
        raise AssertionError("NPK length mismatch")
    if not verify_npk_header_sha256(new_npk):
        raise AssertionError("rebuilt NPK header SHA-256 invalid")

    # Decode directly from rebuilt IMG bytes for truthful ARGB1555/ARGB8888 previews
    cal_dec = atlas.split_img(cal_rebuilt)
    evt_dec = atlas.split_img(evt_rebuilt)

    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)
        for name, img in previews.items():
            img.save(preview_dir / f"{name}.png")

        evt0 = evt_dec[0].image().convert("RGBA")
        cal0 = cal_dec[0].image().convert("RGBA")
        evt3 = evt_dec[3].image().convert("RGBA")
        evt16 = evt_dec[16].image().convert("RGBA")

        evt0.save(preview_dir / "evt_00_localized.png")
        cal0.save(preview_dir / "cal_00_localized.png")
        evt3.save(preview_dir / "evt_03_localized.png")
        evt16.save(preview_dir / "evt_16_localized.png")

        # Zoomed crops (4x nearest) for Dalbi hair/title & collar/subtitle inspection
        zoom_hair = evt0.crop((30, 0, 260, 82))
        zoom_hair.resize((zoom_hair.width * 3, zoom_hair.height * 3), Image.Resampling.NEAREST).save(
            preview_dir / "evt_00_zoom_hair.png"
        )
        zoom_collar = evt0.crop((14, 100, 286, 144))
        zoom_collar.resize((zoom_collar.width * 3, zoom_collar.height * 3), Image.Resampling.NEAREST).save(
            preview_dir / "evt_00_zoom_collar.png"
        )

        # Button states contact sheet (2x nearest)
        bsheet = Image.new("RGBA", (360, 190), (48, 36, 68, 255))
        db = ImageDraw.Draw(bsheet)
        for col, bi in enumerate((6, 7, 8, 9)):
            bim = evt_dec[bi].image().convert("RGBA")
            bsheet.alpha_composite(bim, (14 + col * 84, 20))
            db.text((14 + col * 84, 6), f"#{bi}", fill=(255, 255, 160, 255))
        for row, bi in enumerate((12, 13, 14, 15)):
            bim = evt_dec[bi].image().convert("RGBA")
            bsheet.alpha_composite(bim, (14, 60 + row * 32))
            db.text((184, 68 + row * 32), f"#{bi} ({bim.width}x{bim.height})", fill=(255, 255, 160, 255))
        bsheet.save(preview_dir / "buttons_localized.png")

    report = {
        "source_npk": str(source_npk),
        "npk_len": len(new_npk),
        "header_sha256_valid": True,
        "cal_img": {"off": cal_off, "len": cal_sz, "stats": cal_stats},
        "evt_img": {"off": evt_off, "len": evt_sz, "stats": evt_stats},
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

    # Verify untouched frames are bit-for-bit identical to pristine source
    src_evt = atlas.split_img(atlas.member(source_npk, EVT_IMG))
    dst_evt = atlas.split_img(atlas.member(npk_path, EVT_IMG))
    for i in (1, 2, 4, 5, 10, 11, 17, 18, 19):
        if src_evt[i].image().tobytes() != dst_evt[i].image().tobytes():
            raise AssertionError(f"untouched frame evt #{i} pixel mismatch")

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
