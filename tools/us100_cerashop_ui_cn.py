# -*- coding: utf-8 -*-
"""Lossless in-place Chinese localization for US100 Cera Shop inner pages & UI.

Covers:
  1. sprite_interface2_cs_shop.NPK
     - sprite/interface2/cs_shop/cs_promotion.img (v2, 176 frames):
         * f4, f5, f6: promo corner badges (打折 / 推荐 / 热卖)
         * f173: The Neo: Awakened Ones (新：觉醒者礼包) — upgraded to k=16 ARGB8888
         * f174: Danjin's Pick of the Month (丹青的本月精选) — upgraded to k=16 ARGB8888
         * f175: Canna's Limited Sales Shop Season 6 (限时特惠商店 第6季！) — upgraded to k=16 ARGB8888
     - sprite/interface2/cs_shop/cs_test.img (v2, 9 frames):
         * f1..f4: Purchase -> 购买 (k=16)
         * f5..f8: Gift -> 赠送 (k=16)
     - sprite/interface2/cs_shop/cs_shop.img (v2, 277 frames):
         * f74: 今日見た商品 -> 今日浏览商品
         * f81: Inventory -> 物品栏
         * f82: Avatar Inventory -> 装扮栏
         * f83: Creature -> 宠物栏
         * f123: OPTION -> 选项
     - sprite/interface2/cs_shop/cs_calendar.img (v2, 7 frames):
         * f0..f6: all 7 calendar sidebar cards
  2. sprite_interface_cashshop.NPK
     - sprite/interface/cashshop/cs_buywindow.img (v5, 33 frames):
         * f13..f24: official CN115 购买 / 取消 / 点券充值
         * f29..f32: 赠送
     - sprite/interface/cashshop/cs_eventtag.img (v5, 20 frames):
         * patches the 2 shared atlases (k=16 128x128 & k=14 68x64) strictly in-place
         * keeps existing 新品 frames (f0, f11, f12, f13) untouched
         * localizes f2/f3 (活动), f4 (限量出售), f6 (终止出售), f7/f8 (限量出售),
           f9/f10 (热卖), f17 (即将结束), f18/f19 (特惠)
  3. sprite_interface2_ceraitem.NPK
     - sprite/interface2/ceraitem/ceraitem.img (v2, 19 frames):
         * f0, f1, f2, f3, f4, f10, f11: Bonus -> 奖励, Booster x2 -> 双倍加速
         * f15, f16, f17, f18: Item Acquired!! -> 获得道具!
     - sprite/interface2/ceraitem/ceraitem_preview.img (v2, 17 frames):
         * f0, f1: official CN115 preview windows (奇迹缝纫机)
         * f2..f11: SS/A 등급 -> 特级 / 高级
         * f12..f15: official CN115 前往商城

All NPK replacements strictly preserve exact byte length, NpkIndex.etc offsets,
and valid 32-byte header SHA-256. Pure lossless zlib/zopfli only (no quantization).
"""
from __future__ import annotations

import hashlib
from pathlib import Path
import shutil
import struct
import sys
import zlib

import numpy as np
from PIL import Image, ImageDraw, ImageFilter, ImageFont
import zopfli.zlib as zz

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

import us100_ui_atlas as atlas  # noqa: E402
from us100_img5 import views as v5_views  # noqa: E402
from us100_fest511_ui_cn import _replace_npk_members_in_place  # noqa: E402
from us100_localize_events_ui import (  # noqa: E402
    _clean_transparent_pixels,
    encode_pixels_native,
    verify_npk_header_sha256,
)
from us100_dungeon_l10n_common import (  # noqa: E402
    FONT_BOLD,
    FONT_REG,
    US100_PACKS,
    CN115_PACKS,
    parse_v2_raw,
    decode_v2_frame,
    make_v2_frame_from_image,
    pack_v2_in_place,
    _clean_px_from_frame,
    _quantize_argb8888_lsb,
    _serialize_v2,
    _verify_v2_blob,
    _verify_any_img_blob,
    read_member,
    sha256_file,
)
from us100_core_ui_common import repack_v5_in_place, strip_low_alpha  # noqa: E402

BACKUP_DIR = ROOT / "runtime" / "cerashop-l10n-backup"
PREVIEW_DIR = ROOT / "runtime" / "cerashop-l10n-preview"

TARGET_NPKS = (
    "sprite_interface2_cs_shop.NPK",
    "sprite_interface_cashshop.NPK",
    "sprite_interface2_ceraitem.NPK",
)


def ensure_backup(npk_name: str) -> Path:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak = BACKUP_DIR / npk_name
    live = US100_PACKS / npk_name
    if not bak.exists():
        shutil.copy2(live, bak)
    return bak


def _font(size: int, bold: bool = True) -> ImageFont.FreeTypeFont:
    path = FONT_BOLD if bold else FONT_REG
    return ImageFont.truetype(str(path), size)


def render_text_layer(
    size: tuple[int, int],
    text: str,
    xy: tuple[float, float],
    font_size: int,
    fill: tuple[int, int, int, int],
    *,
    bold: bool = True,
    anchor: str = "lm",
    stroke_width: int = 0,
    stroke_fill: tuple[int, int, int, int] = (0, 0, 0, 255),
    shadow: tuple[int, int, tuple[int, int, int, int]] | None = None,
    shadow_blur: float = 0.0,
    grad_bottom: tuple[int, int, int, int] | None = None,
    ss: int = 4,
) -> Image.Image:
    """Render supersampled crisp RGBA text layer."""
    w, h = size
    sw, sh = w * ss, h * ss
    sx, sy = xy[0] * ss, xy[1] * ss
    f = _font(font_size * ss, bold=bold)
    sw_px = int(round(stroke_width * ss))

    out = Image.new("RGBA", (sw, sh), (0, 0, 0, 0))

    if shadow is not None:
        dx, dy, scol = shadow
        sh_layer = Image.new("RGBA", (sw, sh), (0, 0, 0, 0))
        sd = ImageDraw.Draw(sh_layer)
        sd.text((sx + dx * ss, sy + dy * ss), text, font=f, anchor=anchor, fill=scol,
                stroke_width=sw_px, stroke_fill=scol)
        if shadow_blur > 0:
            sh_layer = sh_layer.filter(ImageFilter.GaussianBlur(shadow_blur * ss))
        out = Image.alpha_composite(out, sh_layer)

    if stroke_width > 0:
        st_layer = Image.new("RGBA", (sw, sh), (0, 0, 0, 0))
        ImageDraw.Draw(st_layer).text(
            (sx, sy), text, font=f, anchor=anchor, fill=stroke_fill,
            stroke_width=sw_px, stroke_fill=stroke_fill,
        )
        out = Image.alpha_composite(out, st_layer)

    fg = Image.new("RGBA", (sw, sh), (0, 0, 0, 0))
    ImageDraw.Draw(fg).text((sx, sy), text, font=f, anchor=anchor, fill=fill)
    if grad_bottom is not None:
        arr = np.array(fg, dtype=np.uint8)
        ys = np.where(arr[:, :, 3] > 0)[0]
        if len(ys) > 0:
            y0, y1 = int(ys.min()), int(ys.max())
            span = max(1, y1 - y0)
            t = np.clip((np.arange(sh) - y0) / span, 0.0, 1.0)[:, None]
            for c in range(3):
                grad_c = np.rint(fill[c] * (1.0 - t) + grad_bottom[c] * t).astype(np.uint8)
                arr[:, :, c] = np.where(arr[:, :, 3] > 0, grad_c, 0)
            fg = Image.fromarray(arr)
    out = Image.alpha_composite(out, fg)
    return out.resize((w, h), Image.Resampling.LANCZOS)


def draw_text(
    im: Image.Image,
    text: str,
    xy: tuple[float, float],
    font_size: int,
    fill: tuple[int, int, int, int],
    **kwargs,
) -> None:
    layer = render_text_layer(im.size, text, xy, font_size, fill, **kwargs)
    im.alpha_composite(layer)


def draw_rich_line(
    im: Image.Image,
    segments: list[tuple[str, tuple[int, int, int, int], bool]],
    x: float,
    y: float,
    font_size: int,
    *,
    shadow: tuple[int, int, tuple[int, int, int, int]] | None = None,
    ss: int = 4,
) -> float:
    """Draw multi-colored inline segments left-to-right at baseline middle y."""
    w, h = im.size
    cx = float(x)
    probe = ImageDraw.Draw(Image.new("RGBA", (1, 1)))
    for text, color, is_bold in segments:
        layer = render_text_layer(
            (w, h), text, (cx, y), font_size, color,
            bold=is_bold, anchor="lm", shadow=shadow, ss=ss,
        )
        im.alpha_composite(layer)
        f = _font(font_size * ss, bold=is_bold)
        adv = probe.textlength(text, font=f) / ss
        cx += adv
    return cx


def lerp_rect_v(arr: np.ndarray, x0: int, y0: int, x1: int, y1: int, blur_r: float = 0.0) -> None:
    """Fill arr[y0:y1, x0:x1, :3] by vertical linear interpolation from rows y0-1 and y1."""
    h = y1 - y0
    top = arr[y0 - 1, x0:x1, :3].astype(np.float32)
    bot = arr[y1, x0:x1, :3].astype(np.float32)
    t = (np.arange(1, h + 1, dtype=np.float32) / (h + 1))[:, None, None]
    patch = np.rint(top[None, :, :] * (1.0 - t) + bot[None, :, :] * t).astype(np.uint8)
    if blur_r > 0:
        patch = np.array(Image.fromarray(patch).filter(ImageFilter.GaussianBlur(blur_r)))
    arr[y0:y1, x0:x1, :3] = patch


def lerp_rect_h(arr: np.ndarray, x0: int, y0: int, x1: int, y1: int, blur_r: float = 0.0) -> None:
    """Fill arr[y0:y1, x0:x1, :3] by horizontal linear interpolation from cols x0-1 and x1."""
    w = x1 - x0
    left = arr[y0:y1, x0 - 1, :3].astype(np.float32)
    right = arr[y0:y1, x1, :3].astype(np.float32)
    t = (np.arange(1, w + 1, dtype=np.float32) / (w + 1))[None, :, None]
    patch = np.rint(left[:, None, :] * (1.0 - t) + right[:, None, :] * t).astype(np.uint8)
    if blur_r > 0:
        patch = np.array(Image.fromarray(patch).filter(ImageFilter.GaussianBlur(blur_r)))
    arr[y0:y1, x0:x1, :3] = patch


def fill_mask_inpaint(arr: np.ndarray, mask: np.ndarray, *, smooth_iters: int = 4, blur_r: float = 0.8) -> None:
    """Iterative diffusion inpaint strictly inside boolean mask (same shape as arr[:2])."""
    a = arr[:, :, :3].astype(np.float32)
    missing = mask.copy()
    for _ in range(max(40, int(np.sqrt(mask.sum())) * 2)):
        if not missing.any():
            break
        ready = ~missing
        cnt = np.zeros(mask.shape, dtype=np.float32)
        tot = np.zeros_like(a)
        for dy, dx in ((-1, 0), (1, 0), (0, -1), (0, 1)):
            r_shift = np.roll(ready, dy, axis=0)
            r_shift = np.roll(r_shift, dx, axis=1)
            a_shift = np.roll(a, dy, axis=0)
            a_shift = np.roll(a_shift, dx, axis=1)
            if dy == 1:
                r_shift[0, :] = False
            elif dy == -1:
                r_shift[-1, :] = False
            if dx == 1:
                r_shift[:, 0] = False
            elif dx == -1:
                r_shift[:, -1] = False
            cnt += r_shift
            tot += a_shift * r_shift[:, :, None]
        front = missing & (cnt > 0)
        if not front.any():
            break
        a[front] = tot[front] / cnt[front, None]
        missing[front] = False
    for _ in range(smooth_iters):
        sm = np.array(Image.fromarray(np.rint(a).clip(0, 255).astype(np.uint8)).filter(ImageFilter.GaussianBlur(blur_r)), dtype=np.float32)
        a[mask] = sm[mask]
    arr[:, :, :3] = np.rint(a).clip(0, 255).astype(np.uint8)


def save_compare(name: str, pairs: list[tuple[str, Image.Image, Image.Image]], *, scale: int = 1) -> None:
    PREVIEW_DIR.mkdir(parents=True, exist_ok=True)
    pad = 10
    lh = 18
    total_h = pad
    max_w = 0
    for lbl, b, a in pairs:
        bw, bh = b.width * scale, b.height * scale
        aw, ah = a.width * scale, a.height * scale
        total_h += lh + max(bh, ah) + pad
        max_w = max(max_w, pad + bw + pad + aw + pad)
    canvas = Image.new("RGBA", (max(max_w, 320), max(total_h, 80)), (20, 22, 28, 255))
    d = ImageDraw.Draw(canvas)
    y = pad
    for lbl, b, a in pairs:
        b_im = b.resize((b.width * scale, b.height * scale), Image.Resampling.NEAREST) if scale != 1 else b
        a_im = a.resize((a.width * scale, a.height * scale), Image.Resampling.NEAREST) if scale != 1 else a
        col_gap = max(pad, 90 - b_im.width) if b_im.width < 80 else pad
        d.text((pad, y), f"BEF: {lbl}", fill=(255, 190, 120, 255))
        d.text((pad + b_im.width + col_gap, y), f"AFT: {lbl}", fill=(120, 255, 160, 255))
        canvas.alpha_composite(b_im, (pad, y + lh))
        canvas.alpha_composite(a_im, (pad + b_im.width + col_gap, y + lh))
        y += lh + max(b_im.height, a_im.height) + pad
    canvas.save(PREVIEW_DIR / f"{name}.png")


def pack_v2_zopfli_priority(
    hdr32: bytes,
    frames: list[tuple],
    target_size: int,
    modified_indices: set[int],
    *,
    zopfli_iters: int = 15,
) -> tuple[bytes, str]:
    """Pure lossless v2 packer: zopfli on modified frames, then largest untouched frames until fit."""
    cur = list(frames)

    def try_fit() -> bytes | None:
        b = _serialize_v2(hdr32, cur, target_size=None)
        if len(b) <= target_size:
            return b + b"\x00" * (target_size - len(b))
        return None

    out = try_fit()
    if out is not None:
        _verify_v2_blob(out, len(cur))
        return out, f"lossless_asis(slack={target_size - len(_serialize_v2(hdr32, cur)):+d})"

    # First zopfli modified frames
    for i in sorted(modified_indices, key=lambda idx: -len(cur[idx][9]) if cur[idx][0] == "F" else 0):
        f = cur[i]
        if f[0] != "F" or f[2] not in (5, 6):
            continue
        px_clean, kind, w, h = _clean_px_from_frame(f)
        zp = zz.compress(px_clean, numiterations=zopfli_iters)
        if len(zp) < len(f[9]):
            cur[i] = ("F", kind, 6, w, h, f[5], f[6], f[7], f[8], zp)
            out = try_fit()
            if out is not None:
                _verify_v2_blob(out, len(cur))
                return out, f"lossless_zopfli_mod(slack={target_size - len(_serialize_v2(hdr32, cur)):+d})"

    # Next zopfli largest untouched frames
    untouched = sorted(
        [i for i, f in enumerate(cur) if f[0] == "F" and f[2] in (5, 6) and i not in modified_indices and len(f[9]) >= 256],
        key=lambda idx: -len(cur[idx][9]),
    )
    saved_total = 0
    for i in untouched:
        f = cur[i]
        px_clean, kind, w, h = _clean_px_from_frame(f)
        zp = zz.compress(px_clean, numiterations=zopfli_iters)
        if len(zp) < len(f[9]):
            saved_total += len(f[9]) - len(zp)
            cur[i] = ("F", kind, 6, w, h, f[5], f[6], f[7], f[8], zp)
            out = try_fit()
            if out is not None:
                _verify_v2_blob(out, len(cur))
                return out, f"lossless_zopfli_all(saved={saved_total},slack={target_size - len(_serialize_v2(hdr32, cur)):+d})"

    b_final = _serialize_v2(hdr32, cur, target_size=None)
    raise ValueError(f"v2 IMG over budget: {len(b_final)} > {target_size} (delta={len(b_final) - target_size:+d})")


# =============================================================================
# 1. cs_promotion.img (f4, f5, f6, f173, f174, f175)
# =============================================================================

def patch_promo_badge_f6(cn_f6: Image.Image) -> Image.Image:
    """Replace 推荐 on CN115 purple peel sticker (34x34) with crisp 热卖."""
    arr = np.array(cn_f6.convert("RGBA")).copy()
    # White text sits inside y=10..21, x=4..29, above the white peel curve (y>=20 at right)
    roi = arr[10:22, 4:30]
    r, g, b, a = roi[:, :, 0].astype(int), roi[:, :, 1].astype(int), roi[:, :, 2].astype(int), roi[:, :, 3]
    # Pure white/pale lavender text pixels (not the bottom peel!)
    ys = np.arange(10, 22)[:, None]
    xs = np.arange(4, 30)[None, :]
    # Peel is below roughly y = 21 - 0.1*(x-16) for x>=16? Actually check visually: white peel starts at y=20..21 around x=16..28
    in_peel = (xs >= 18) & (ys >= 20)
    is_text = (a > 180) & (g > 150) & (r > 190) & (b > 190) & (~in_peel)
    # Also include dark purple outline halo around text
    text_dil = np.array(Image.fromarray((is_text.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    text_dil = text_dil & (~in_peel) & (a > 200)
    full_mask = np.zeros(arr.shape[:2], dtype=bool)
    full_mask[10:22, 4:30] = text_dil
    # Fill strictly inside sticker body using purple neighbor diffusion
    fill_mask_inpaint(arr, full_mask, smooth_iters=5, blur_r=0.9)
    im = Image.fromarray(arr)
    draw_text(
        im, "热卖", (16.5, 15.5), 11, (255, 255, 255, 255),
        bold=True, anchor="mm", stroke_width=1.0, stroke_fill=(88, 12, 108, 255),
    )
    im.putalpha(cn_f6.getchannel("A"))
    return im


def harmonic_inpaint(arr: np.ndarray, mask: np.ndarray, *, iters: int = 180, omega: float = 1.65) -> None:
    """Red-black SOR discrete Laplace inpainting (Δu = 0) strictly inside boolean mask.

    Zero Gaussian blur: every pixel outside `mask` stays 100% bit-exact untouched.
    `arr` is HxWx3 or HxWx4 uint8 (modified in place on RGB channels only).
    """
    if not mask.any():
        return
    h, w = mask.shape
    a = arr[:, :, :3].astype(np.float32)

    # Fast nearest-boundary diffusion initialization so SOR converges rapidly
    missing = mask.copy()
    for _ in range(max(12, int(np.sqrt(mask.sum())))):
        if not missing.any():
            break
        ready = ~missing
        cnt = np.zeros((h, w), dtype=np.float32)
        tot = np.zeros_like(a)
        for dy, dx in ((-1, 0), (1, 0), (0, -1), (0, 1)):
            r_s = np.roll(ready, dy, axis=0)
            r_s = np.roll(r_s, dx, axis=1)
            a_s = np.roll(a, dy, axis=0)
            a_s = np.roll(a_s, dx, axis=1)
            if dy == 1:
                r_s[0, :] = False
            elif dy == -1:
                r_s[-1, :] = False
            if dx == 1:
                r_s[:, 0] = False
            elif dx == -1:
                r_s[:, -1] = False
            cnt += r_s
            tot += a_s * r_s[:, :, None]
        front = missing & (cnt > 0)
        if not front.any():
            break
        a[front] = tot[front] / cnt[front, None]
        missing[front] = False

    # Pad 1px edge-replicated border for clean vectorized neighbor access
    p = np.pad(a, ((1, 1), (1, 1), (0, 0)), mode="edge")
    m = mask.copy()
    # Don't relax pixels outside mask
    ys, xs = np.indices((h, w))
    red = m & (((ys + xs) & 1) == 0)
    black = m & (((ys + xs) & 1) == 1)

    for _ in range(iters):
        for phase in (red, black):
            if not phase.any():
                continue
            avg = 0.25 * (
                p[:-2, 1:-1] + p[2:, 1:-1] + p[1:-1, :-2] + p[1:-1, 2:]
            )
            p[1:-1, 1:-1][phase] = (1.0 - omega) * p[1:-1, 1:-1][phase] + omega * avg[phase]

    arr[:, :, :3][mask] = np.rint(p[1:-1, 1:-1][mask]).clip(0, 255).astype(np.uint8)


def fit_quadratic_surface_2d(
    arr: np.ndarray, x0: int, y0: int, x1: int, y1: int, valid_mask: np.ndarray
) -> np.ndarray:
    """Fit 6-term 2D quadratic polynomial [1, xn, yn, xn^2, xn*yn, yn^2] per RGB channel."""
    h, w = y1 - y0, x1 - x0
    yn, xn = np.mgrid[0:h, 0:w].astype(np.float64)
    xn = (xn / max(1, w - 1)) * 2.0 - 1.0
    yn = (yn / max(1, h - 1)) * 2.0 - 1.0
    # Full design matrix (h*w, 6)
    Xf = np.column_stack([
        np.ones(h * w),
        xn.ravel(),
        yn.ravel(),
        (xn * xn).ravel(),
        (xn * yn).ravel(),
        (yn * yn).ravel(),
    ])
    vm = valid_mask.ravel()
    Xv = Xf[vm]
    roi = arr[y0:y1, x0:x1, :3].reshape(-1, 3).astype(np.float64)
    surf = np.empty((h * w, 3), dtype=np.float32)
    for c in range(3):
        coef, *_ = np.linalg.lstsq(Xv, roi[vm, c], rcond=None)
        surf[:, c] = np.clip(Xf @ coef, 0.0, 255.0).astype(np.float32)
    return surf.reshape(h, w, 3)


def _local_filter_rgb(roi_rgb: np.ndarray, filt_cls, size: int) -> np.ndarray:
    """Apply PIL MaxFilter/MinFilter per RGB channel without changing dtype/shape."""
    out = np.empty_like(roi_rgb)
    for c in range(3):
        out[:, :, c] = np.array(Image.fromarray(roi_rgb[:, :, c]).filter(filt_cls(size)))
    return out


def patch_promo_f173(src: Image.Image) -> Image.Image:
    """The Neo: Awakened Ones -> 新：觉醒者礼包 (552x380, k=16 ARGB8888, zero-distortion Laplace SOR)."""
    orig = src.convert("RGBA")
    arr = np.array(orig).copy()

    # Save exact 3 item icons pixel-untouched before any edits
    icon_boxes = [(286, 168, 321, 202), (286, 210, 321, 243), (286, 251, 321, 285)]
    saved_icons = [(b, orig.crop(b)) for b in icon_boxes]

    # 1. Title: "The Neo: Awakened Ones" (x=48..515, y=22..65)
    #    Tight 1px-dilated crimson/dark stroke mask + Laplace SOR (zero Gaussian blur!)
    t_rgb = arr[22:65, 48:515, :3]
    t_sky = _local_filter_rgb(t_rgb, ImageFilter.MaxFilter, 11).astype(np.int16)
    tr, tg, tb = t_rgb[:, :, 0].astype(np.int16), t_rgb[:, :, 1].astype(np.int16), t_rgb[:, :, 2].astype(np.int16)
    t_mask = ((tr - tg) > 14) | ((t_sky.mean(axis=2) - t_rgb.mean(axis=2)) > 18)
    t_mask = np.array(Image.fromarray((t_mask.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    full_t = np.zeros(arr.shape[:2], dtype=bool)
    full_t[22:65, 48:515] = t_mask
    harmonic_inpaint(arr, full_t, iters=200, omega=1.65)

    # 2. Subtitle: "Sales Period: FEB 21 - MAY 2, 2023 UTC" (x=102..462, y=66..90)
    #    Tight stroke mask protecting bright white angel wing feathers!
    s_rgb = arr[66:90, 102:462, :3]
    s_sky = _local_filter_rgb(s_rgb, ImageFilter.MaxFilter, 11).astype(np.int16)
    sr, sg = s_rgb[:, :, 0].astype(np.int16), s_rgb[:, :, 1].astype(np.int16)
    s_mask = ((sr - sg) > 14) | ((s_sky.mean(axis=2) - s_rgb.mean(axis=2)) > 18)
    s_mask = np.array(Image.fromarray((s_mask.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    full_s = np.zeros(arr.shape[:2], dtype=bool)
    full_s[66:90, 102:462] = s_mask
    harmonic_inpaint(arr, full_s, iters=200, omega=1.65)

    # 3. Right header above dark card (x=264..495, y=104..143)
    #    NO lerp_rect_v! Mask ONLY thin gray text strokes + 1px dilate + Laplace SOR.
    h_rgb = arr[104:143, 264:495, :3]
    h_cloud = _local_filter_rgb(h_rgb, ImageFilter.MaxFilter, 7).astype(np.float32)
    h_mask = (h_cloud.mean(axis=2) - h_rgb.astype(np.float32).mean(axis=2)) > 9.0
    h_mask = np.array(Image.fromarray((h_mask.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    full_h = np.zeros(arr.shape[:2], dtype=bool)
    full_h[104:143, 264:495] = h_mask
    harmonic_inpaint(arr, full_h, iters=140, omega=1.65)

    # 4. Right dark card (x=271..527, y=151..328)
    #    NO lerp_rect_v! 2D quadratic surface fit on clean dark card pixels ONLY.
    cx0, cy0, cx1, cy1 = 271, 151, 527, 328
    c_card = arr[cy0:cy1, cx0:cx1, :3]
    c_min = _local_filter_rgb(c_card, ImageFilter.MinFilter, 7).astype(np.float32)
    c_mean = c_card.astype(np.float32).mean(axis=2)
    valid_card = (c_mean <= 78.0) & ((c_mean - c_min.mean(axis=2)) <= 12.0)
    # Exclude the 3 icon boxes from fit samples
    for ix0, iy0, ix1, iy1 in icon_boxes:
        lx0, ly0 = max(0, ix0 - cx0 - 2), max(0, iy0 - cy0 - 2)
        lx1, ly1 = min(cx1 - cx0, ix1 - cx0 + 2), min(cy1 - cy0, iy1 - cy0 + 2)
        valid_card[ly0:ly1, lx0:lx1] = False
    surf = fit_quadratic_surface_2d(arr, cx0, cy0, cx1, cy1, valid_card)
    # Replace ONLY bright text strokes inside x=324..524, y=156..324
    tx0, ty0, tx1, ty1 = 324, 156, 524, 324
    sub_surf = surf[ty0 - cy0:ty1 - cy0, tx0 - cx0:tx1 - cx0]
    sub_px = arr[ty0:ty1, tx0:tx1, :3].astype(np.float32)
    t_stroke = (sub_px.mean(axis=2) - sub_surf.mean(axis=2)) > 7.0
    t_stroke = np.array(Image.fromarray((t_stroke.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    arr[ty0:ty1, tx0:tx1, :3][t_stroke] = np.rint(sub_surf[t_stroke]).clip(0, 255).astype(np.uint8)

    # 5. Price "CERA" strictly to the right of "3,980" (x=160..228, y=278..305)
    c_rgb = arr[278:305, 160:228, :3]
    cr, cg, cb = c_rgb[:, :, 0].astype(np.int16), c_rgb[:, :, 1].astype(np.int16), c_rgb[:, :, 2].astype(np.int16)
    c_red = ((cr - cg) > 38) & ((cr - cb) > 38)
    c_halo = np.array(Image.fromarray((c_red.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    full_c = np.zeros(arr.shape[:2], dtype=bool)
    full_c[278:305, 160:228] = c_halo
    harmonic_inpaint(arr, full_c, iters=140, omega=1.65)

    # 6. Tradable pill (x=52..234, y=316..329)
    #    NO flat overwrite! Per-column linear interpolation from clean rows y=315 and y=330
    #    applied ONLY to bright text strokes (1px dilated).
    p_top = arr[315, 52:234, :3].astype(np.float32)
    p_bot = arr[330, 52:234, :3].astype(np.float32)
    ph = 329 - 316
    pt = (np.arange(1, ph + 1, dtype=np.float32) / (ph + 2))[:, None, None]
    pill_est = p_top[None, :, :] * (1.0 - pt) + p_bot[None, :, :] * pt
    pill_px = arr[316:329, 52:234, :3].astype(np.float32)
    p_mask = (pill_px.mean(axis=2) - pill_est.mean(axis=2)) > 10.0
    p_mask = np.array(Image.fromarray((p_mask.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    arr[316:329, 52:234, :3][p_mask] = np.rint(pill_est[p_mask]).clip(0, 255).astype(np.uint8)

    im = Image.fromarray(arr)
    for box, ic in saved_icons:
        im.paste(ic, box[:2])

    # Render crisp Chinese typography
    draw_text(
        im, "新：觉醒者礼包", (276, 42), 34, (148, 34, 24, 255),
        grad_bottom=(102, 16, 12, 255), bold=True, anchor="mm",
        stroke_width=0.6, stroke_fill=(255, 245, 238, 120),
        shadow=(0, 1, (255, 245, 242, 180)), shadow_blur=1.6,
    )
    draw_text(
        im, "销售时间：2023年2月21日 - 5月2日 UTC", (276, 78), 14, (78, 22, 18, 255),
        bold=True, anchor="mm",
        shadow=(0, 0, (255, 248, 244, 210)), shadow_blur=1.4,
    )
    draw_text(im, "不要错过本礼包中的", (268, 114), 12, (108, 98, 102, 255), bold=False, anchor="lm")
    draw_text(im, "以下超值核心道具！", (268, 131), 12, (108, 98, 102, 255), bold=False, anchor="lm")

    WHITE = (248, 246, 244, 255)
    GRAY = (196, 188, 188, 255)
    draw_text(im, "启迪之光环", (332, 177), 13, WHITE, bold=True, anchor="lm")
    draw_text(im, "（全新毕业级光环）", (328, 195), 11, GRAY, bold=False, anchor="lm")

    draw_text(im, "真·启迪称号", (332, 219), 13, WHITE, bold=True, anchor="lm")
    draw_text(im, "（Buff强化技能 Lv+3 称号）", (328, 237), 11, GRAY, bold=False, anchor="lm")

    draw_text(im, "新·觉醒胶囊机硬币", (332, 261), 13, WHITE, bold=True, anchor="lm")
    draw_text(im, "（有机会获得新·觉醒者", (328, 281), 11, GRAY, bold=False, anchor="lm")
    draw_text(im, "专属武器装扮！）", (328, 298), 11, GRAY, bold=False, anchor="lm")

    draw_text(
        im, "点券", (193, 291), 21, (148, 32, 22, 255),
        grad_bottom=(104, 14, 12, 255), bold=True, anchor="mm",
        stroke_width=1.4, stroke_fill=(255, 252, 250, 235),
    )

    draw_text(im, "购买后可交易 1 次", (143, 322.5), 11, (248, 244, 244, 255), bold=False, anchor="mm")
    return im


def patch_promo_f174(src: Image.Image) -> Image.Image:
    """Danjin's Pick of the Month -> 丹青的本月精选 (552x380, k=16 ARGB8888, zero-distortion Laplace SOR)."""
    orig = src.convert("RGBA")
    arr = np.array(orig).copy()

    feb_box = (39, 134, 96, 211)
    saved_feb = orig.crop(feb_box)

    # 1. Title: "Danjin's Pick of the Month" (x=18..392, y=28..78)
    #    Use a tight shadow-inclusive mask (expand dark/red/orange title letters including soft shadow
    #    inside x=280..390 so "Month" leaves zero dark silhouette!), then Laplace SOR harmonic inpaint.
    t_rgb = arr[28:78, 18:392, :3]
    tr, tg, tb = t_rgb[:, :, 0].astype(np.int16), t_rgb[:, :, 1].astype(np.int16), t_rgb[:, :, 2].astype(np.int16)
    # Measure clean background reference (y=24 row vs y=80 row) to catch dark drop shadows too
    bg_top = arr[24, 18:392, :3].astype(np.float32)
    bg_bot = arr[106, 18:392, :3].astype(np.float32)
    ys_f = (np.arange(50, dtype=np.float32) / 82.0)[:, None, None]
    bg_est = bg_top[None, :, :] * (1.0 - ys_f) + bg_bot[None, :, :] * ys_f
    lum_diff = t_rgb.astype(np.float32).mean(axis=2) - bg_est.mean(axis=2)
    t_mask = (
        ((tr - tb) > 55) & ((tr > 130) | (tg > 110))  # gold/orange/red letters
        | (lum_diff < -12.0)                          # dark drop shadow behind "Month"
        | ((tr > 180) & (tg < 130))                   # crimson "Month" core
    )
    # Dilate 3px (MaxFilter(7)) ONLY inside x=18..392 to erase the entire "Month" dark shadow cleanly
    t_mask = np.array(Image.fromarray((t_mask.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(5))) > 0
    full_t = np.zeros(arr.shape[:2], dtype=bool)
    full_t[28:78, 18:392] = t_mask
    harmonic_inpaint(arr, full_t, iters=260, omega=1.65)

    # 2. Subtitle: "Sales Period: FEB 21 - MAR 21 UTC" (x=16..300, y=80..106)
    s_rgb = arr[80:106, 16:300, :3]
    s_dark = _local_filter_rgb(s_rgb, ImageFilter.MinFilter, 7).astype(np.int16)
    s_mask = np.max(s_rgb.astype(np.int16) - s_dark, axis=2) > 22
    s_mask = np.array(Image.fromarray((s_mask.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    full_s = np.zeros(arr.shape[:2], dtype=bool)
    full_s[80:106, 16:300] = s_mask
    harmonic_inpaint(arr, full_s, iters=120, omega=1.65)

    # 3. Dark card text areas (NO lerp_rect_v! Keeps ALL magic-circle lines & highlights bit-exact!)
    for bx0, by0, bx1, by1 in (
        (100, 155, 522, 205),  # item title + binding
        (36, 214, 515, 265),   # description 2 lines
        (100, 285, 452, 310),  # expiry line strictly below dotted divider y=281
    ):
        roi_rgb = arr[by0:by1, bx0:bx1, :3]
        roi_dark = _local_filter_rgb(roi_rgb, ImageFilter.MinFilter, 9).astype(np.int16)
        bm = np.max(roi_rgb.astype(np.int16) - roi_dark, axis=2) > 14
        bm = np.array(Image.fromarray((bm.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
        full_b = np.zeros(arr.shape[:2], dtype=bool)
        full_b[by0:by1, bx0:bx1] = bm
        harmonic_inpaint(arr, full_b, iters=140, omega=1.65)

    # 4. Bottom footer (x=135..418, y=322..346)
    f_rgb = arr[322:346, 135:418, :3]
    f_dark = _local_filter_rgb(f_rgb, ImageFilter.MinFilter, 7).astype(np.int16)
    f_mask = np.max(f_rgb.astype(np.int16) - f_dark, axis=2) > 22
    f_mask = np.array(Image.fromarray((f_mask.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    full_f = np.zeros(arr.shape[:2], dtype=bool)
    full_f[322:346, 135:418] = f_mask
    harmonic_inpaint(arr, full_f, iters=120, omega=1.65)

    im = Image.fromarray(arr)
    im.paste(saved_feb, feb_box[:2])

    draw_text(
        im, "丹青的本月精选", (22, 54), 38, (255, 224, 92, 255),
        grad_bottom=(228, 72, 42, 255), bold=True, anchor="lm",
        stroke_width=1.4, stroke_fill=(68, 22, 8, 255),
        shadow=(2, 3, (35, 16, 4, 210)), shadow_blur=1.5,
    )
    draw_text(
        im, "销售时间：2月21日 - 3月21日 UTC", (22, 93), 16, (252, 246, 232, 255),
        bold=False, anchor="lm", shadow=(1, 1, (38, 20, 4, 220)), shadow_blur=0.8,
    )
    draw_text(im, "[丹青] 白银增幅书自选礼盒", (105, 169), 18, (244, 206, 132, 255), bold=True, anchor="lm")
    draw_text(im, "（账号绑定）", (103, 193), 14, (244, 238, 226, 255), bold=False, anchor="lm")

    CREAM = (242, 232, 214, 255)
    CORAL = (238, 108, 92, 255)
    draw_rich_line(im, [("内含 ", CREAM, False), ("2本可交易", CORAL, True), (" 白银增幅书", CREAM, False)], 40, 226, 15)
    draw_rich_line(im, [("或 ", CREAM, False), ("3本账号绑定", CORAL, True), (" 白银增幅书，可自选其一。", CREAM, False)], 40, 248, 15)

    draw_text(im, "将于 2023年4月4日 10:00 (UTC) 删除", (276, 298), 13, (186, 148, 98, 255), bold=False, anchor="mm")
    draw_text(
        im, "更多详情请前往官方网站查看。", (276, 333), 13, (226, 202, 164, 255),
        bold=False, anchor="mm", shadow=(0, 1, (48, 28, 8, 200)),
    )
    return im


def patch_promo_f175(src: Image.Image) -> Image.Image:
    """CANNA'S LIMITED SALES SHOP SEASON 6! -> 限时特惠商店 第6季！ (552x380, k=16 ARGB8888, zero-distortion Laplace SOR)."""
    orig = src.convert("RGBA")
    arr = np.array(orig).copy()

    chest_box = (64, 124, 99, 156)
    saved_chest = orig.crop(chest_box)
    row_icons_box = (64, 259, 251, 295)
    saved_icons = orig.crop(row_icons_box)

    # 1. Top-left red corner ribbon: tight white text mask + Laplace SOR
    rb = arr[0:92, 0:92, :3]
    rg, rb_ = rb[:, :, 1].astype(np.int16), rb[:, :, 2].astype(np.int16)
    in_ribbon_band = np.fromfunction(lambda y, x: (x + y >= 18) & (x + y <= 98), (92, 92))
    is_wtxt = in_ribbon_band & (rg > 90) & (rb_ > 85)
    is_wtxt = np.array(Image.fromarray((is_wtxt.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    is_wtxt &= in_ribbon_band
    full_rb = np.zeros(arr.shape[:2], dtype=bool)
    full_rb[0:92, 0:92] = is_wtxt
    harmonic_inpaint(arr, full_rb, iters=120, omega=1.65)

    # 2. Top green pill (x=228..324, y=20..43): clean uniform green interior [57,115,49]
    arr[20:43, 228:324, :3] = np.array([57, 115, 49], dtype=np.uint8)

    # 3. Main title "LIMITED SALES SHOP SEASON 6!" (x=45..512, y=47..96) using clean brown diamond tile
    clean_tile = orig.crop((390, 0, 510, 45))
    tile_arr = np.array(clean_tile)
    for ty in range(47, 96):
        src_y = ty % 45 if ty < 91 else (ty - 45) % 45
        for tx in range(45, 512):
            if tx + ty <= 105:
                continue
            arr[ty, tx, :3] = tile_arr[src_y, (tx - 45) % 120, :3]

    # 4. Parchment card interior (NO lerp_rect_v! Tight dark/red stroke mask + Laplace SOR!)
    for bx0, by0, bx1, by1 in (
        (101, 126, 360, 155),  # heading next to chest
        (62, 160, 486, 213),   # item title + description
        (62, 214, 455, 237),   # price line (above divider y=242)
        (255, 254, 480, 304),  # right of 6 bottom icons
    ):
        roi_rgb = arr[by0:by1, bx0:bx1, :3]
        roi_cream = _local_filter_rgb(roi_rgb, ImageFilter.MaxFilter, 9).astype(np.int16)
        pm = np.max(roi_cream - roi_rgb.astype(np.int16), axis=2) > 14
        pm = np.array(Image.fromarray((pm.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
        full_p = np.zeros(arr.shape[:2], dtype=bool)
        full_p[by0:by1, bx0:bx1] = pm
        harmonic_inpaint(arr, full_p, iters=120, omega=1.65)

    # 5. Bottom footer (x=150..405, y=322..346): tight bright-stroke mask + Laplace SOR
    f_rgb = arr[322:346, 150:405, :3]
    f_dark = _local_filter_rgb(f_rgb, ImageFilter.MinFilter, 7).astype(np.int16)
    f_mask = np.max(f_rgb.astype(np.int16) - f_dark, axis=2) > 22
    f_mask = np.array(Image.fromarray((f_mask.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    full_f = np.zeros(arr.shape[:2], dtype=bool)
    full_f[322:346, 150:405] = f_mask
    harmonic_inpaint(arr, full_f, iters=120, omega=1.65)

    im = Image.fromarray(arr)
    im.paste(saved_chest, chest_box[:2])
    im.paste(saved_icons, row_icons_box[:2])

    rib = Image.new("RGBA", (120, 120), (0, 0, 0, 0))
    draw_text(rib, "2月21日", (60, 42), 14, (255, 250, 244, 255), bold=True, anchor="mm")
    draw_text(rib, "更新", (60, 60), 14, (255, 250, 244, 255), bold=True, anchor="mm")
    rib_rot = rib.rotate(45, resample=Image.Resampling.BICUBIC, expand=True)
    im.alpha_composite(rib_rot, (33 - rib_rot.width // 2, 33 - rib_rot.height // 2))

    draw_text(im, "坎娜商店", (276, 31), 16, (192, 246, 132, 255), bold=True, anchor="mm",
              shadow=(0, 1, (26, 62, 16, 200)))

    draw_text(
        im, "限时特惠商店 第6季！", (278, 71), 32, (255, 232, 92, 255),
        grad_bottom=(238, 126, 22, 255), bold=True, anchor="mm",
        stroke_width=2.6, stroke_fill=(56, 26, 10, 255),
        shadow=(0, 3, (36, 16, 6, 210)), shadow_blur=1.0,
    )

    draw_text(im, "第6季全新上架道具", (104, 140), 21, (82, 42, 18, 255), bold=True, anchor="lm")
    draw_text(im, "[每月] 装备属性完美成长/传送券礼盒", (66, 173), 15, (56, 30, 14, 255), bold=True, anchor="lm")
    draw_text(im, "内含 1张装备属性完美成长券 与 1张装备属性传送券。", (66, 198), 13, (82, 52, 28, 255), bold=False, anchor="lm")

    draw_rich_line(
        im,
        [("1,000,000 金币", (214, 34, 22, 255), True), ("  （每账号每月限购 1 次）", (128, 98, 74, 255), False)],
        66, 226, 15,
    )

    draw_text(im, "更多赛季特惠道具同步上架！", (262, 262), 13, (82, 52, 28, 255), bold=False, anchor="lm")
    draw_text(im, "欢迎前往官方网站", (262, 280), 13, (82, 52, 28, 255), bold=False, anchor="lm")
    draw_text(im, "查看更多详情。", (262, 298), 13, (82, 52, 28, 255), bold=False, anchor="lm")

    draw_text(
        im, "更多详情请前往官方网站查看。", (276, 333), 13, (220, 184, 142, 255),
        bold=False, anchor="mm", shadow=(0, 1, (48, 24, 12, 190)),
    )
    return im


def build_cs_promotion(bak_shop: Path, cn_shop: Path) -> tuple[bytes, list]:
    raw = read_member(bak_shop, "sprite/interface2/cs_shop/cs_promotion.img")
    hdr, frames = parse_v2_raw(raw)
    cn_raw = read_member(cn_shop, "sprite/interface2/cs_shop/cs_promotion.img")
    _, cn_frames = parse_v2_raw(cn_raw)

    new_frames = list(frames)
    pairs = []

    # f4 (打折, 34x34)
    cn_f4 = decode_v2_frame(cn_frames[4])
    b_f4 = decode_v2_frame(frames[4])
    new_frames[4] = make_v2_frame_from_image(cn_f4, kind=16, ox=frames[4][5], oy=frames[4][6], cw=frames[4][7], ch=frames[4][8])
    pairs.append(("promo f4", b_f4, cn_f4))

    # f5 (推荐, centered 34x34 onto 41x34)
    cn_f5 = decode_v2_frame(cn_frames[5])
    b_f5 = decode_v2_frame(frames[5])
    a_f5 = Image.new("RGBA", (41, 34), (0, 0, 0, 0))
    a_f5.alpha_composite(cn_f5, (3, 0))
    new_frames[5] = make_v2_frame_from_image(a_f5, kind=16, ox=frames[5][5], oy=frames[5][6], cw=frames[5][7], ch=frames[5][8])
    pairs.append(("promo f5", b_f5, a_f5))

    # f6 (热卖, 34x34)
    cn_f6 = decode_v2_frame(cn_frames[6])
    b_f6 = decode_v2_frame(frames[6])
    a_f6 = patch_promo_badge_f6(cn_f6)
    new_frames[6] = make_v2_frame_from_image(a_f6, kind=16, ox=frames[6][5], oy=frames[6][6], cw=frames[6][7], ch=frames[6][8])
    pairs.append(("promo f6", b_f6, a_f6))

    save_compare("promo_badges_compare", pairs, scale=3)

    # Active promo pages f173, f174, f175 upgraded to k=16
    for idx, fn, out_name in (
        (173, patch_promo_f173, "promo_f173_compare"),
        (174, patch_promo_f174, "promo_f174_compare"),
        (175, patch_promo_f175, "promo_f175_compare"),
    ):
        bef = decode_v2_frame(frames[idx])
        aft = fn(bef)
        new_frames[idx] = make_v2_frame_from_image(aft, kind=16, ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        save_compare(out_name, [(f"cs_promotion f{idx}", bef, aft)], scale=1)

    mod = {4, 5, 6, 173, 174, 175}
    blob, mode = pack_v2_zopfli_priority(hdr, new_frames, len(raw), mod, zopfli_iters=15)
    print(f"  [cs_promotion.img] {mode}")
    return blob, pairs


# =============================================================================
# 2. cs_test.img (f1..f4 Purchase -> 购买, f5..f8 Gift -> 赠送)
# =============================================================================

def patch_promo_button(src: Image.Image, label: str, fill: tuple[int, int, int, int], stroke: tuple[int, int, int, int]) -> Image.Image:
    arr = np.array(src.convert("RGBA")).copy()
    # Button is 98x28; clean vertical bevel gradient strictly across text band x=18..80, y=5..23
    # Sample pure clean background column at x=12 and x=85
    left_col = arr[5:23, 12, :3].astype(np.float32)
    right_col = arr[5:23, 85, :3].astype(np.float32)
    avg = np.rint((left_col + right_col) * 0.5).astype(np.uint8)
    arr[5:23, 18:80, :3] = avg[:, None, :]
    im = Image.fromarray(arr)
    draw_text(im, label, (49, 13.5), 14, fill, bold=True, anchor="mm", stroke_width=1.0, stroke_fill=stroke)
    im.putalpha(src.getchannel("A"))
    return im


def build_cs_test(bak_shop: Path) -> bytes:
    raw = read_member(bak_shop, "sprite/interface2/cs_shop/cs_test.img")
    hdr, frames = parse_v2_raw(raw)
    new_frames = list(frames)
    pairs = []

    btn_specs = {
        1: ("购买", (242, 224, 168, 255), (12, 38, 22, 255)),
        2: ("购买", (255, 244, 196, 255), (12, 54, 34, 255)),
        3: ("购买", (236, 214, 152, 255), (10, 34, 18, 255)),
        4: ("购买", (184, 184, 184, 255), (48, 48, 48, 255)),
        5: ("赠送", (236, 232, 214, 255), (12, 28, 56, 255)),
        6: ("赠送", (255, 248, 224, 255), (14, 42, 78, 255)),
        7: ("赠送", (226, 220, 198, 255), (10, 24, 48, 255)),
        8: ("赠送", (184, 184, 184, 255), (48, 48, 48, 255)),
    }
    for idx, (lbl, fill, stroke) in btn_specs.items():
        bef = decode_v2_frame(frames[idx])
        aft = patch_promo_button(bef, lbl, fill, stroke)
        new_frames[idx] = make_v2_frame_from_image(aft, kind=16, ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        pairs.append((f"cs_test f{idx}", bef, aft))

    save_compare("cs_test_btns_compare", pairs, scale=2)
    blob, mode = pack_v2_zopfli_priority(hdr, new_frames, len(raw), set(btn_specs.keys()), zopfli_iters=15)
    print(f"  [cs_test.img] {mode}")
    return blob


# =============================================================================
# 3. cs_shop.img extras (f74, f81, f82, f83, f123)
# =============================================================================

def build_cs_shop_extras(bak_shop: Path) -> bytes:
    raw = read_member(bak_shop, "sprite/interface2/cs_shop/cs_shop.img")
    hdr, frames = parse_v2_raw(raw)
    new_frames = list(frames)
    pairs = []

    # f74 (99x194): 今日見た商品 -> 今日浏览商品 (keep left clipboard icon x<20)
    b74 = decode_v2_frame(frames[74])
    a74 = b74.copy()
    arr74 = np.array(a74)
    # Clean top bar text area x=20..94, y=4..19 using solid gray sampled at (50, 24)
    bg_gray = arr74[24, 50, :3]
    arr74[4:19, 20:94, :3] = bg_gray
    a74 = Image.fromarray(arr74)
    draw_text(a74, "今日浏览商品", (57, 11.5), 11, (242, 210, 128, 255), bold=True, anchor="mm",
              stroke_width=0.9, stroke_fill=(24, 18, 12, 255))
    new_frames[74] = make_v2_frame_from_image(a74, kind=frames[74][1], ox=frames[74][5], oy=frames[74][6], cw=frames[74][7], ch=frames[74][8])
    pairs.append(("cs_shop f74", b74.crop((0, 0, 99, 32)), a74.crop((0, 0, 99, 32))))

    # f81 (75x12): Inventory -> 物品栏 (icon x=0..13)
    # f82 (116x13): Avatar Inventory -> 装扮栏 (icon x=0..14)
    # f83 (68x11): Creature -> 宠物栏 (icon x=0..12)
    tab_specs = {
        81: (16, "物品栏", 45, 6.0, 10),
        82: (16, "装扮栏", 64, 6.5, 11),
        83: (14, "宠物栏", 41, 5.5, 10),
    }
    for idx, (x_start, lbl, tx, ty, fs) in tab_specs.items():
        bef = decode_v2_frame(frames[idx])
        aft = Image.new("RGBA", bef.size, (0, 0, 0, 0))
        aft.paste(bef.crop((0, 0, x_start, bef.height)), (0, 0))
        draw_text(
            aft, lbl, (tx, ty), fs, (255, 240, 168, 255),
            grad_bottom=(216, 152, 62, 255), bold=True, anchor="mm",
            stroke_width=0.8, stroke_fill=(26, 16, 8, 255),
        )
        new_frames[idx] = make_v2_frame_from_image(aft, kind=frames[idx][1], ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        pairs.append((f"cs_shop f{idx}", bef, aft))

    # f123 (17x32): vertical OPTION -> 选项 (vertical 选 / 项)
    b123 = decode_v2_frame(frames[123])
    arr123 = np.array(b123).copy()
    # Clean interior x=3..13, y=2..30 with horizontal gradient from clean edge col x=2..3? Wait: x=2..3 is steel-blue panel
    lerp_rect_h(arr123, 3, 2, 14, 30, blur_r=0.4)
    a123 = Image.fromarray(arr123)
    draw_text(a123, "选", (8.5, 9.5), 10, (176, 250, 252, 255), bold=True, anchor="mm",
              stroke_width=0.9, stroke_fill=(12, 28, 38, 255))
    draw_text(a123, "项", (8.5, 21.5), 10, (176, 250, 252, 255), bold=True, anchor="mm",
              stroke_width=0.9, stroke_fill=(12, 28, 38, 255))
    a123.putalpha(b123.getchannel("A"))
    new_frames[123] = make_v2_frame_from_image(a123, kind=frames[123][1], ox=frames[123][5], oy=frames[123][6], cw=frames[123][7], ch=frames[123][8])
    pairs.append(("cs_shop f123", b123, a123))

    save_compare("cs_shop_extras_compare", pairs, scale=3)
    blob, mode = pack_v2_zopfli_priority(hdr, new_frames, len(raw), {74, 81, 82, 83, 123}, zopfli_iters=15)
    print(f"  [cs_shop.img] {mode}")
    return blob


# =============================================================================
# 4. cs_calendar.img (f0..f6)
# =============================================================================

def _mask_wipe(arr: np.ndarray, x0: int, y0: int, x1: int, y1: int, cond_fn, dilate: int = 5, smooth: int = 5, blur: float = 0.9) -> None:
    roi = arr[y0:y1, x0:x1]
    m = cond_fn(roi[:, :, 0].astype(int), roi[:, :, 1].astype(int), roi[:, :, 2].astype(int))
    m = np.array(Image.fromarray((m.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(dilate))) > 0
    full = np.zeros(arr.shape[:2], dtype=bool)
    full[y0:y1, x0:x1] = m
    fill_mask_inpaint(arr, full, smooth_iters=smooth, blur_r=blur)


def patch_cal_f0(src: Image.Image) -> Image.Image:
    """Luxurious Wedding (278x367)."""
    arr = np.array(src.convert("RGBA")).copy()
    # Title "Luxurious Wedding" + "PACKAGE"
    _mask_wipe(arr, 18, 12, 258, 56, lambda r, g, b: (r < 175) & (g < 145) & (b < 145), dilate=5)
    # Date pill interior: pure solid pill RGB sampled from (139, 60)
    arr[59:73, 94:183, :3] = np.array([159, 105, 105], dtype=np.uint8)
    # "Get a Wedding Coin for / Every Purchase!"
    _mask_wipe(arr, 66, 78, 212, 108, lambda r, g, b: (r < 190) & (g < 165) & (b < 155), dilate=5)
    # Dark bottom text strips (keep 7 icon slots at y=240..275!)
    lerp_rect_v(arr, 35, 224, 245, 240, blur_r=0.5)
    lerp_rect_v(arr, 14, 279, 264, 297, blur_r=0.5)
    arr[306:321, 78:192, :3] = arr[313, 196, :3]
    im = Image.fromarray(arr)
    draw_text(im, "纯白花嫁礼包", (139, 34), 28, (132, 62, 102, 255), grad_bottom=(96, 48, 72, 255), bold=True, anchor="mm",
              shadow=(0, 1, (255, 248, 246, 200)), shadow_blur=1.0)
    draw_text(im, "9月6日 - 11月8日", (139, 66), 11, (252, 246, 246, 255), bold=True, anchor="mm")
    draw_text(im, "每次购买均可获得花嫁硬币！", (139, 91), 12, (124, 86, 68, 255), bold=True, anchor="mm",
              shadow=(0, 0, (255, 250, 246, 200)), shadow_blur=1.0)
    draw_text(im, "前往赛丽亚房间硬币商店！", (139, 232), 11, (228, 184, 118, 255), bold=True, anchor="mm")
    draw_text(im, "丰富奖励道具等你兑换！", (139, 288), 11, (228, 184, 118, 255), bold=False, anchor="mm")
    draw_text(im, "累计购买：", (86, 313), 12, (238, 206, 152, 255), bold=True, anchor="lm")
    return im


def patch_cal_f1(src: Image.Image) -> Image.Image:
    """DANJI Season 1 Finale (278x367)."""
    arr = np.array(src.convert("RGBA")).copy()
    # Keep Danjin mascot on right (x>=165, y<=74) and icon slot (x=22..72, y=108..154)
    # "Season 1 Finale" purple strip
    arr[42:53, 24:134, :3] = np.array([80, 53, 79], dtype=np.uint8)
    # Date "OCT 25 - NOV 8"
    _mask_wipe(arr, 22, 56, 138, 72, lambda r, g, b: (r > 160) & (g > 110) & (b < 140), dilate=5)
    # Banner bar "SEASON 1 FINALE"
    arr[81:97, 16:262, :3] = np.array([80, 53, 79], dtype=np.uint8)
    # Right of icon description (solid dark brown [30,19,14])
    arr[107:170, 82:268, :3] = np.array([30, 19, 14], dtype=np.uint8)
    # "NOTICE" teal bar
    arr[178:194, 16:262, :3] = np.array([56, 87, 92], dtype=np.uint8)
    # Notice bullets interior (solid dark brown [30,19,14])
    arr[197:316, 10:268, :3] = np.array([30, 19, 14], dtype=np.uint8)
    im = Image.fromarray(arr)
    draw_text(im, "第1季 终章", (79, 47.5), 10, (246, 222, 168, 255), bold=True, anchor="mm")
    draw_text(im, "10月25日 - 11月8日", (79, 64), 11, (252, 202, 108, 255), bold=True, anchor="mm",
              shadow=(0, 1, (32, 18, 8, 220)))
    draw_text(im, "第1季 终章", (139, 89), 12, (242, 188, 232, 255), bold=True, anchor="mm")
    TX = (224, 184, 128, 255)
    draw_text(im, "活动期间使用丹青罐子", (86, 117), 11, TX, anchor="lm")
    draw_text(im, "获得的积分双倍累计！", (86, 134), 11, TX, anchor="lm")
    draw_text(im, "累计积分即可领取", (86, 151), 11, TX, anchor="lm")
    draw_text(im, "超值特别奖励！", (86, 166), 11, TX, anchor="lm")
    draw_text(im, "活动说明", (139, 186), 12, (166, 232, 240, 255), bold=True, anchor="mm")
    BUL = (212, 182, 136, 255)
    draw_text(im, "· 丹青积分获取规则请以官网公告为准。", (14, 210), 10, BUL, anchor="lm")
    draw_text(im, "· 赛季结束前丹青积分不会重置。", (14, 232), 10, BUL, anchor="lm")
    draw_text(im, "  （领完所有奖励后积分将重置，", (14, 248), 10, (186, 166, 128, 255), anchor="lm")
    draw_text(im, "  可从头继续累计。）", (14, 264), 10, (186, 166, 128, 255), anchor="lm")
    draw_text(im, "· 赛季结束：2022年11月8日 UTC", (14, 286), 10, (244, 210, 146, 255), anchor="lm")
    draw_text(im, "· 丹青特别奖励领取次数不限。", (14, 305), 10, BUL, anchor="lm")
    return im


def patch_cal_f2(src: Image.Image) -> Image.Image:
    """Waltz of the Butterflies (278x367)."""
    arr = np.array(src.convert("RGBA")).copy()
    _mask_wipe(arr, 10, 14, 268, 56, lambda r, g, b: (r < 120) & (g < 120) & (b < 165), dilate=5)
    # Pure solid date pill RGB [91,86,135]
    _mask_wipe(arr, 56, 38, 222, 57, lambda r, g, b: (r < 190) & (g < 175) & (b < 165), dilate=5)
    arr[60:73, 94:183, :3] = np.array([91, 86, 135], dtype=np.uint8)
    _mask_wipe(arr, 68, 78, 210, 118, lambda r, g, b: (r < 140) & (g < 125) & (b < 160), dilate=5)
    lerp_rect_v(arr, 35, 224, 245, 240, blur_r=0.5)
    lerp_rect_v(arr, 14, 279, 264, 297, blur_r=0.5)
    arr[306:321, 78:192, :3] = arr[313, 196, :3]
    im = Image.fromarray(arr)
    draw_text(im, "蝶舞华尔兹礼包", (139, 32), 27, (46, 56, 112, 255), grad_bottom=(92, 68, 138, 255), bold=True, anchor="mm",
              shadow=(0, 0, (255, 255, 255, 220)), shadow_blur=1.4)
    draw_text(im, "11月8日 - 1月3日", (139, 66.5), 11, (248, 248, 255, 255), bold=True, anchor="mm")
    draw_text(im, "每次购买礼包均可获得", (139, 86), 12, (62, 48, 108, 255), bold=True, anchor="mm",
              shadow=(0, 0, (255, 255, 255, 220)), shadow_blur=1.2)
    draw_text(im, "额外奖励与活动硬币！", (139, 103), 12, (62, 48, 108, 255), bold=True, anchor="mm",
              shadow=(0, 0, (255, 255, 255, 220)), shadow_blur=1.2)
    draw_text(im, "前往赛丽亚房间硬币商店！", (139, 232), 11, (192, 212, 248, 255), bold=True, anchor="mm")
    draw_text(im, "丰富奖励道具等你兑换！", (139, 288), 11, (192, 212, 248, 255), bold=False, anchor="mm")
    draw_text(im, "累计购买：", (86, 313), 12, (214, 228, 252, 255), bold=True, anchor="lm")
    return im


def patch_cal_f3(src: Image.Image) -> Image.Image:
    """DANJI Season 2 Finale (278x367)."""
    arr = np.array(src.convert("RGBA")).copy()
    # Keep left Danjin and right slime mascot intact!
    arr[42:53, 72:204, :3] = np.array([42, 68, 86], dtype=np.uint8)
    _mask_wipe(arr, 78, 56, 198, 72, lambda r, g, b: (g > 150) & (b > 140), dilate=5)
    arr[81:97, 16:262, :3] = np.array([106, 75, 36], dtype=np.uint8)
    arr[107:170, 82:268, :3] = np.array([30, 19, 14], dtype=np.uint8)
    arr[178:194, 16:262, :3] = np.array([106, 75, 36], dtype=np.uint8)
    arr[197:316, 10:268, :3] = np.array([30, 19, 14], dtype=np.uint8)
    im = Image.fromarray(arr)
    draw_text(im, "第2季 终章", (139, 47.5), 10, (246, 224, 174, 255), bold=True, anchor="mm")
    draw_text(im, "2月7日 - 2月21日", (139, 64), 11, (158, 232, 242, 255), bold=True, anchor="mm",
              shadow=(0, 1, (22, 16, 10, 220)))
    draw_text(im, "第2季 终章", (139, 89), 12, (252, 224, 152, 255), bold=True, anchor="mm")
    TX = (224, 184, 128, 255)
    draw_text(im, "活动期间使用丹青罐子", (86, 117), 11, TX, anchor="lm")
    draw_text(im, "获得的积分双倍累计！", (86, 134), 11, TX, anchor="lm")
    draw_text(im, "累计积分即可领取", (86, 151), 11, TX, anchor="lm")
    draw_text(im, "超值特别奖励！", (86, 166), 11, TX, anchor="lm")
    draw_text(im, "活动说明", (139, 186), 12, (252, 224, 152, 255), bold=True, anchor="mm")
    BUL = (212, 182, 136, 255)
    draw_text(im, "· 丹青积分获取规则请以官网公告为准。", (14, 210), 10, BUL, anchor="lm")
    draw_text(im, "· 赛季结束前丹青积分不会重置。", (14, 232), 10, BUL, anchor="lm")
    draw_text(im, "  （领完所有奖励后积分将重置，", (14, 248), 10, (164, 206, 212, 255), anchor="lm")
    draw_text(im, "  可从头继续累计。）", (14, 264), 10, (164, 206, 212, 255), anchor="lm")
    draw_text(im, "· 赛季结束：2023年2月21日 UTC", (14, 286), 10, (244, 210, 146, 255), anchor="lm")
    draw_text(im, "· 丹青特别奖励领取次数不限。", (14, 305), 10, BUL, anchor="lm")
    return im


def patch_cal_f4(src: Image.Image) -> Image.Image:
    """DANJI Season 3 (278x367)."""
    arr = np.array(src.convert("RGBA")).copy()
    _mask_wipe(arr, 34, 52, 154, 72, lambda r, g, b: (r > 150) & (g > 110) & (b < 140), dilate=5)
    arr[81:97, 16:262, :3] = np.array([108, 58, 84], dtype=np.uint8)
    arr[107:170, 82:268, :3] = np.array([30, 14, 29], dtype=np.uint8)
    arr[178:194, 16:262, :3] = np.array([108, 58, 84], dtype=np.uint8)
    arr[197:316, 10:268, :3] = np.array([30, 14, 29], dtype=np.uint8)
    im = Image.fromarray(arr)
    draw_text(im, "2月21日 - 5月30日", (94, 62), 12, (252, 204, 132, 255), bold=True, anchor="mm",
              shadow=(0, 1, (38, 12, 28, 220)))
    draw_text(im, "第 3 季", (139, 89.5), 12, (248, 206, 142, 255), bold=True, anchor="mm")
    TX = (224, 198, 214, 255)
    draw_text(im, "活动期间使用丹青罐子", (86, 117), 11, TX, anchor="lm")
    draw_text(im, "获得的积分双倍累计！", (86, 134), 11, TX, anchor="lm")
    draw_text(im, "累计丹青积分即可领取", (86, 151), 11, TX, anchor="lm")
    draw_text(im, "超值特别奖励！", (86, 166), 11, TX, anchor="lm")
    draw_text(im, "全新内容", (139, 186), 12, (248, 206, 142, 255), bold=True, anchor="mm")
    PALE = (214, 194, 206, 255)
    GOLD = (242, 198, 128, 255)
    draw_rich_line(im, [("· 丹青罐子新增 ", PALE, False), ("黄金丹青硬币礼盒", GOLD, True), ("！", PALE, False)], 14, 210, 10)
    draw_text(im, "· 开启礼盒可获得黄金丹青硬币。", (14, 232), 10, PALE, anchor="lm")
    draw_rich_line(im, [("· 可在西海岸 ", PALE, False), ("丹青NPC商店", GOLD, True), (" 兑换", PALE, False)], 14, 254, 10)
    draw_text(im, "  特别道具。", (14, 270), 10, PALE, anchor="lm")
    draw_text(im, "· 赛季结束时间：2023年5月30日 UTC", (14, 294), 10, PALE, anchor="lm")
    return im


def patch_cal_f5(src: Image.Image) -> Image.Image:
    """Arad Pass Season 3 (278x420)."""
    orig = src.convert("RGBA")
    arr = np.array(orig).copy()
    # Title "ARAD PASS" (x=28..252, y=6..40)
    _mask_wipe(arr, 28, 6, 252, 41, lambda r, g, b: (r > 130) & (g > 110) & (b > 70), dilate=5)
    # Brown pill "SEASON 3" (x=104..174, y=49..62)
    lerp_rect_v(arr, 104, 49, 174, 62, blur_r=0.4)
    # Date "MAR 7 - MAY 2" (x=88..190, y=68..84)
    _mask_wipe(arr, 88, 68, 190, 85, lambda r, g, b: (r > 140) & (g > 125) & (b > 80), dilate=5)
    # Left & right icon captions
    lerp_rect_v(arr, 8, 178, 134, 214, blur_r=0.4)
    lerp_rect_v(arr, 144, 178, 270, 214, blur_r=0.4)
    # "- Main Rewards -"
    lerp_rect_v(arr, 80, 232, 198, 248, blur_r=0.4)
    # "Arad Royal Pass 2,980 CERA" (keep Royal crest background on right by selective text wipe!)
    _mask_wipe(arr, 54, 314, 268, 336, lambda r, g, b: (r > 175) & (g > 158) & (b > 110), dilate=3, smooth=4, blur=0.7)
    # Bottom 2-line caption
    lerp_rect_v(arr, 12, 355, 266, 386, blur_r=0.4)
    im = Image.fromarray(arr)
    draw_text(im, "阿拉德探险记", (139, 25), 29, (242, 224, 168, 255), grad_bottom=(182, 152, 92, 255), bold=True, anchor="mm",
              stroke_width=1.4, stroke_fill=(36, 26, 18, 255), shadow=(0, 2, (16, 12, 8, 200)))
    draw_text(im, "第 3 季", (139, 55.5), 11, (252, 246, 228, 255), bold=True, anchor="mm")
    draw_text(im, "3月7日 - 5月2日", (139, 76), 12, (238, 214, 146, 255), bold=True, anchor="mm",
              shadow=(0, 1, (22, 16, 12, 200)))
    LIME = (192, 228, 124, 255)
    draw_text(im, "每日完成任务", (71, 189), 11, LIME, anchor="mm")
    draw_text(im, "提升探险记等级！", (71, 204), 11, LIME, anchor="mm")
    draw_text(im, "根据探险记等级", (207, 189), 11, LIME, anchor="mm")
    draw_text(im, "领取对应奖励！", (207, 204), 11, LIME, anchor="mm")
    draw_text(im, "- 主要奖励 -", (139, 240), 11, (222, 246, 172, 255), bold=True, anchor="mm")
    draw_text(im, "阿拉德豪华通行证 2,980 点券", (162, 324), 14, (248, 228, 168, 255), bold=True, anchor="mm",
              shadow=(0, 1, (28, 18, 8, 220)))
    MUTED = (146, 172, 108, 255)
    draw_text(im, "升级豪华通行证，即可获得", (139, 363), 11, MUTED, anchor="mm")
    draw_text(im, "更多专属奖励与特权。", (139, 378), 11, MUTED, anchor="mm")
    return im


def patch_cal_f6(src: Image.Image) -> Image.Image:
    """The Neo: Awakened Ones sidebar (278x367)."""
    arr = np.array(src.convert("RGBA")).copy()
    _mask_wipe(arr, 12, 12, 266, 40, lambda r, g, b: (r - g > 25) | ((r < 165) & (g < 120) & (b < 120)), dilate=5)
    # Pure solid date pill RGB [196,149,162]
    arr[45:59, 94:183, :3] = np.array([196, 149, 162], dtype=np.uint8)
    _mask_wipe(arr, 66, 64, 214, 108, lambda r, g, b: (r - g > 20) & (r < 175), dilate=5)
    lerp_rect_v(arr, 35, 224, 245, 240, blur_r=0.5)
    lerp_rect_v(arr, 14, 279, 264, 297, blur_r=0.5)
    arr[306:321, 78:192, :3] = arr[313, 196, :3]
    im = Image.fromarray(arr)
    draw_text(im, "新：觉醒者礼包", (139, 26), 25, (144, 34, 24, 255), grad_bottom=(96, 18, 12, 255), bold=True, anchor="mm",
              shadow=(0, 0, (255, 248, 244, 210)), shadow_blur=1.4)
    draw_text(im, "2月21日 - 5月2日", (139, 52), 11, (252, 244, 244, 255), bold=True, anchor="mm")
    draw_text(im, "每次购买礼包均可获得", (139, 75), 11, (118, 36, 38, 255), bold=True, anchor="mm",
              shadow=(0, 0, (255, 248, 248, 210)), shadow_blur=1.2)
    draw_text(im, "额外奖励与活动硬币！", (139, 91), 11, (118, 36, 38, 255), bold=True, anchor="mm",
              shadow=(0, 0, (255, 248, 248, 210)), shadow_blur=1.2)
    draw_text(im, "前往赛丽亚房间硬币商店！", (139, 232), 11, (218, 118, 134, 255), bold=True, anchor="mm")
    draw_text(im, "丰富奖励道具等你兑换！", (139, 288), 11, (218, 118, 134, 255), bold=False, anchor="mm")
    draw_text(im, "累计购买：", (86, 313), 12, (226, 148, 158, 255), bold=True, anchor="lm")
    return im


def build_cs_calendar(bak_shop: Path) -> bytes:
    raw = read_member(bak_shop, "sprite/interface2/cs_shop/cs_calendar.img")
    hdr, frames = parse_v2_raw(raw)
    new_frames = list(frames)
    fns = [patch_cal_f0, patch_cal_f1, patch_cal_f2, patch_cal_f3, patch_cal_f4, patch_cal_f5, patch_cal_f6]
    pairs = []
    for i, fn in enumerate(fns):
        bef = decode_v2_frame(frames[i])
        aft = fn(bef)
        new_frames[i] = make_v2_frame_from_image(aft, kind=16, ox=frames[i][5], oy=frames[i][6], cw=frames[i][7], ch=frames[i][8])
        pairs.append((f"cal f{i}", bef, aft))
    save_compare("cs_calendar_compare", pairs, scale=1)
    blob, mode = pack_v2_in_place(hdr, new_frames, len(raw), allow_lsb_quant=True, max_quant=2, zopfli_iters=15)
    print(f"  [cs_calendar.img] {mode}")
    return blob


# =============================================================================
# 5. sprite_interface_cashshop.NPK (cs_buywindow.img, cs_eventtag.img)
# =============================================================================

def _replace_v5_raw_chunks(raw: bytes, replacements: dict[int, tuple[bytes, bytes]]) -> bytes:
    """Replace inline compressed payloads in a v5 IMG by exact start offset, fitting exact length via zopfli.

    replacements: {raw_start_offset: (old_compressed_bytes, new_uncompressed_bytes)}
    """
    buf = bytearray(raw)
    # Build table of all unique (start, raw_len) chunks sorted by start
    vs = v5_views(raw)
    seen = {}
    for v in vs:
        if isinstance(v, int):
            continue
        p = v.pixels
        if p.start not in seen:
            seen[p.start] = (p.raw, p.kind, p.width, p.height)

    # First check total raw slack if we compress each modified chunk with zopfli(15)
    # For v5, header/table stores per-chunk size AND offset is sequential, so easiest & safest is
    # fitting each chunk strictly into its own len(old_raw) slot!
    for start, (old_c, new_px) in replacements.items():
        slot_len = len(old_c)
        assert raw[start:start + slot_len] == old_c, f"v5 chunk mismatch at {start}"
        best = zlib.compress(new_px, level=9)
        if len(best) > slot_len:
            best = zz.compress(new_px, numiterations=15)
        if len(best) > slot_len:
            best = zz.compress(new_px, numiterations=60)
        if len(best) > slot_len:
            raise ValueError(f"v5 chunk at {start} over budget: {len(best)} > {slot_len} (+{len(best)-slot_len}B)")
        # Verify zlib round-trip
        assert zlib.decompress(best) == new_px
        buf[start:start + slot_len] = best + b"\x00" * (slot_len - len(best))
    # Verify parses cleanly
    v5_views(bytes(buf))
    return bytes(buf)


    # Make sure we catch _detect_img5_rotation before build_cs_eventtag
def _detect_img5_rotation(atlas_im: Image.Image, v) -> str:
    x0, y0, x1, y1 = v.crop
    sub = atlas_im.crop((x0, y0, x1, y1))
    logical = v.image()
    if np.array_equal(np.array(sub.transpose(Image.Transpose.ROTATE_270)), np.array(logical)):
        return "cw_store"
    if np.array_equal(np.array(sub.transpose(Image.Transpose.ROTATE_90)), np.array(logical)):
        return "ccw_store"
    if np.array_equal(np.array(sub.transpose(Image.Transpose.FLIP_LEFT_RIGHT).transpose(Image.Transpose.ROTATE_90)), np.array(logical)):
        return "flip_90"
    raise ValueError(f"cannot determine img5 rotation for crop={v.crop}")


def _repack_v5_surfaces_in_place(raw: bytes, surf_images: dict[int, Image.Image], *, img_name: str = "") -> tuple[bytes, str]:
    """Repack v5 shared atlas surfaces sequentially inside EXACT len(raw).

    Tries pure lossless zopfli(60) first, then optional gentle LSB rounding
    (step=2, then step=4 max) ONLY on kind==16 surfaces (alpha untouched).
    """
    table, unk1, version, count, n_surf, total, palette = struct.unpack_from("<7I", raw, 16)
    if version != 5 or palette != 0:
        raise ValueError(f"{img_name}: unsupported v5 header")
    desc_off = 44
    meta_off = desc_off + n_surf * 28
    payload_off = meta_off + table
    orig_body_len = len(raw) - payload_off

    surf_descs = []
    surf_raws = []
    surf_px_clean = []
    pos = payload_off
    for sid in range(n_surf):
        flags, kind, ident, sz, exp_sz, w, h = struct.unpack_from("<7I", raw, desc_off + 28 * sid)
        surf_descs.append([flags, kind, ident, sz, exp_sz, w, h])
        old_blob = raw[pos:pos + sz]
        pos += sz
        if sid in surf_images:
            im = _clean_transparent_pixels(surf_images[sid])
            px = encode_pixels_native(im, kind)
        else:
            px = zlib.decompress(old_blob)
        surf_px_clean.append(px)
        surf_raws.append(zlib.compress(px, 9))

    def _build_with(blobs: list[bytes]) -> bytes | None:
        blen = sum(len(b) for b in blobs)
        if blen > orig_body_len:
            return None
        pad = orig_body_len - blen
        new_desc = bytearray(raw[desc_off:meta_off])
        for sid, b in enumerate(blobs):
            # Absorb slack strictly inside last surface blob length? No — pad trailing zero bytes inside last zlib stream?
            # Actually zlib streams ignore trailing bytes or we keep total==len(raw) and pad last surface's sz!
            sz_out = len(b) + (pad if sid == n_surf - 1 else 0)
            struct.pack_into("<I", new_desc, sid * 28 + 12, sz_out)
            struct.pack_into("<I", new_desc, sid * 28 + 16, len(surf_px_clean[sid]))
        body = b"".join(blobs) + b"\x00" * pad
        hdr = struct.pack("<16s7I", raw[:16], table, unk1, version, count, n_surf, len(raw), palette)
        out = hdr + bytes(new_desc) + raw[meta_off:payload_off] + body
        assert len(out) == len(raw)
        chk = v5_views(out)
        for v in chk:
            if not isinstance(v, int):
                v.image()
        return out

    out = _build_with(surf_raws)
    if out is not None:
        return out, f"lossless_z9(slack={orig_body_len - sum(len(b) for b in surf_raws):+d})"

    # Stage 1: pure lossless zopfli(60)
    zp_raws = [zz.compress(px, numiterations=60) for px in surf_px_clean]
    zp_best = [a if len(a) <= len(b) else b for a, b in zip(zp_raws, surf_raws)]
    out = _build_with(zp_best)
    if out is not None:
        return out, f"lossless_zopfli60(slack={orig_body_len - sum(len(b) for b in zp_best):+d})"

    # Stage 2: gentle LSB rounding (step=2, then step=4) ONLY on kind==16 surfaces (alpha untouched)
    for step in (2, 4):
        cand = list(zp_best)
        for sid in range(n_surf):
            flags, kind, ident, sz, exp_sz, w, h = surf_descs[sid]
            if kind != 16:
                continue
            px_q = _quantize_argb8888_lsb(surf_px_clean[sid], w, h, step)
            zp_q = zz.compress(px_q, numiterations=60)
            if len(zp_q) < len(cand[sid]):
                cand[sid] = zp_q
        out = _build_with(cand)
        if out is not None:
            return out, f"lsb_q{step}_zopfli60(slack={orig_body_len - sum(len(b) for b in cand):+d})"

    raise ValueError(f"{img_name}: over budget {sum(len(b) for b in cand)} > {orig_body_len} (+{sum(len(b) for b in cand) - orig_body_len}B)")


def build_cs_buywindow(bak_cash: Path, cn_cash: Path) -> tuple[bytes, list]:
    raw = read_member(bak_cash, "sprite/interface/cashshop/cs_buywindow.img")
    cn_raw = read_member(cn_cash, "sprite/interface/cashshop/cs_buywindow.img")
    vs = v5_views(raw)
    _, cn_fr = parse_v2_raw(cn_raw)

    patches: dict[int, Image.Image] = {}
    pairs = []
    # f13..f24 direct CN115 transplant (all 86x33, k=14)
    for idx in range(13, 25):
        v = vs[idx]
        bef = v.image()
        cn_im = decode_v2_frame(cn_fr[idx])
        patches[idx] = cn_im
        if idx in (13, 17, 21):
            pairs.append((f"buywin f{idx}", bef, cn_im))

    # f29..f32 Gift -> 赠送 (86x33, k=14)
    gift_specs = {
        29: ((238, 232, 208, 255), (14, 30, 58, 255)),
        30: ((255, 248, 224, 255), (16, 44, 80, 255)),
        31: ((226, 220, 198, 255), (12, 26, 52, 255)),
        32: ((196, 196, 196, 255), (48, 48, 48, 255)),
    }
    for idx, (fill, stroke) in gift_specs.items():
        v = vs[idx]
        bef = v.image()
        arr = np.array(bef).copy()
        # "Gift" starts around x=31 (wipe x=29..76 cleanly using clean column x=79)
        arr[6:26, 29:76, :3] = arr[6:26, 79:80, :3]
        aft = Image.fromarray(arr)
        draw_text(aft, "赠送", (53, 16), 14, fill, bold=True, anchor="mm", stroke_width=1.0, stroke_fill=stroke)
        aft.putalpha(bef.getchannel("A"))
        patches[idx] = aft
        if idx in (29, 32):
            pairs.append((f"buywin f{idx}", bef, aft))

    out, stats = repack_v5_in_place(raw, patches, img_name="cs_buywindow.img")
    assert len(out) == len(raw)
    chk = v5_views(out)
    for i, v in enumerate(chk):
        if not isinstance(v, int):
            assert v.image().size == vs[i].image().size
    print(f"  [cs_buywindow.img] repack_v5_in_place OK ({stats})")
    return out, pairs


def _make_tag_text_badge(size: tuple[int, int], text: str, fg: tuple[int, int, int, int], outline: tuple[int, int, int, int], fs: int, stroke: float = 0.9) -> Image.Image:
    im = Image.new("RGBA", size, (0, 0, 0, 0))
    draw_text(im, text, (size[0] / 2.0, size[1] / 2.0), fs, fg, bold=True, anchor="mm",
              stroke_width=stroke, stroke_fill=outline)
    return strip_low_alpha(im, cutoff=20)


def _make_glow_tag(size: tuple[int, int], text: str, color: tuple[int, int, int, int]) -> Image.Image:
    """Compact soft glow underlay matching US100 f1/f3/f10/f19."""
    im = Image.new("RGBA", size, (0, 0, 0, 0))
    draw_text(im, text, (size[0] / 2.0, size[1] / 2.0), min(size[1] - 4, 12), color, bold=True, anchor="mm",
              stroke_width=1.4, stroke_fill=color)
    return strip_low_alpha(im.filter(ImageFilter.GaussianBlur(0.7)), cutoff=24)


def build_cs_eventtag(bak_cash: Path, cn_cash: Path) -> tuple[bytes, list]:
    raw = read_member(bak_cash, "sprite/interface/cashshop/cs_eventtag.img")
    cn_raw = read_member(cn_cash, "sprite/interface/cashshop/cs_eventtag.img")
    vs = v5_views(raw)
    cvs = v5_views(cn_raw)

    # Map surface start -> (sid, pixel_obj, pil_im)
    table, unk1, version, count, n_surf, total, palette = struct.unpack_from("<7I", raw, 16)
    desc_off = 44
    meta_off = desc_off + n_surf * 28
    payload_off = meta_off + table
    pos = payload_off
    sid_by_start = {}
    surf_images: dict[int, Image.Image] = {}
    for sid in range(n_surf):
        flags, kind, ident, sz, exp_sz, w, h = struct.unpack_from("<7I", raw, desc_off + 28 * sid)
        px = zlib.decompress(raw[pos:pos + sz])
        surf_images[sid] = atlas._pixels(kind, 5, w, h, px)
        sid_by_start[pos] = sid
        pos += sz

    rot_mode = None
    for v in vs:
        if v.rotated:
            rot_mode = _detect_img5_rotation(surf_images[sid_by_start[v.pixels.start]], v)
            break
    print(f"  [cs_eventtag.img] detected rotation mode: {rot_mode}")

    def paste_patch(idx: int, patch: Image.Image) -> None:
        v = vs[idx]
        aim = surf_images[sid_by_start[v.pixels.start]]
        x0, y0, x1, y1 = v.crop
        if v.rotated:
            st = patch.transpose(Image.Transpose.ROTATE_90) if rot_mode == "cw_store" else patch.transpose(Image.Transpose.ROTATE_270)
            assert st.size == (x1 - x0, y1 - y0), f"f{idx} rot size {st.size} != {(x1-x0, y1-y0)}"
            aim.paste(st, (x0, y0))
        else:
            assert patch.size == (x1 - x0, y1 - y0), f"f{idx} size {patch.size} != {(x1-x0, y1-y0)}"
            aim.paste(patch, (x0, y0))

    pairs = []

    def center_onto(src: Image.Image, target_size: tuple[int, int]) -> Image.Image:
        out = Image.new("RGBA", target_size, (0, 0, 0, 0))
        out.alpha_composite(src, ((target_size[0] - src.width) // 2, (target_size[1] - src.height) // 2))
        return out

    # f2 (38x13): CN115 活动 (24x14 -> crop 13h centered)
    b2 = vs[2].image()
    c2 = cvs[2].image().crop((0, 0, 24, 13))
    a2 = center_onto(c2, b2.size)
    paste_patch(2, a2)
    pairs.append(("evtag f2", b2, a2))

    # f3 (41x17): compact green glow
    b3 = vs[3].image()
    a3 = _make_glow_tag(b3.size, "活动", (48, 200, 32, 220))
    paste_patch(3, a3)
    pairs.append(("evtag f3", b3, a3))

    # f4 (37x37): CN115 限量出售
    b4 = vs[4].image()
    a4 = cvs[4].image()
    paste_patch(4, a4)
    pairs.append(("evtag f4", b4, a4))

    # f6 (31x31): CN115 终止出售
    b6 = vs[6].image()
    a6 = cvs[6].image()
    paste_patch(6, a6)
    pairs.append(("evtag f6", b6, a6))

    # f7 & f8 (36x10): 限量出售 green text
    for idx in (7, 8):
        bef = vs[idx].image()
        aft = _make_tag_text_badge(bef.size, "限量出售", (138, 255, 118, 255), (12, 52, 8, 255), 8, stroke=0.9)
        paste_patch(idx, aft)
        pairs.append((f"evtag f{idx}", bef, aft))

    # f9 (28x13) & f10 (32x17): 热卖
    b9 = vs[9].image()
    a9 = _make_tag_text_badge(b9.size, "热卖", (255, 118, 42, 255), (68, 12, 4, 255), 11, stroke=0.9)
    paste_patch(9, a9)
    pairs.append(("evtag f9", b9, a9))

    b10 = vs[10].image()
    a10 = _make_glow_tag(b10.size, "热卖", (210, 48, 16, 220))
    paste_patch(10, a10)
    pairs.append(("evtag f10", b10, a10))

    # f17 (37x37): red orb 마감임박 -> 即将 / 结束
    b17 = vs[17].image()
    arr17 = np.array(b17).copy()
    _mask_wipe(arr17, 7, 7, 30, 30, lambda r, g, b: (g > 90) & (b > 90), dilate=3, smooth=4, blur=0.7)
    a17 = Image.fromarray(arr17)
    draw_text(a17, "即将", (18.5, 13.5), 10, (255, 250, 240, 255), bold=True, anchor="mm",
              stroke_width=0.9, stroke_fill=(96, 12, 8, 255))
    draw_text(a17, "结束", (18.5, 23.5), 10, (255, 250, 240, 255), bold=True, anchor="mm",
              stroke_width=0.9, stroke_fill=(96, 12, 8, 255))
    a17.putalpha(b17.getchannel("A"))
    a17 = strip_low_alpha(a17, cutoff=20)
    paste_patch(17, a17)
    pairs.append(("evtag f17", b17, a17))

    # f18 (28x15) & f19 (30x17): 特惠
    b18 = vs[18].image()
    a18 = _make_tag_text_badge(b18.size, "特惠", (255, 152, 54, 255), (72, 18, 4, 255), 11, stroke=0.9)
    paste_patch(18, a18)
    pairs.append(("evtag f18", b18, a18))

    b19 = vs[19].image()
    a19 = _make_glow_tag(b19.size, "特惠", (228, 88, 24, 220))
    paste_patch(19, a19)
    pairs.append(("evtag f19", b19, a19))

    out, mode = _repack_v5_surfaces_in_place(raw, surf_images, img_name="cs_eventtag.img")
    print(f"  [cs_eventtag.img] {mode}")
    return out, pairs


# =============================================================================
# 6. sprite_interface2_ceraitem.NPK (ceraitem.img, ceraitem_preview.img)
# =============================================================================

def _patch_booster_ribbon(im: Image.Image) -> Image.Image:
    """Replace 'Booster x2' diagonal ribbon in top-right of f2/f3 with crisp '双倍加速'."""
    arr = np.array(im.convert("RGBA")).copy()
    # Top-right ribbon occupies roughly x=138..216, y=0..30
    roi = arr[0:30, 136:216]
    rr, rg, rb = roi[:, :, 0].astype(int), roi[:, :, 1].astype(int), roi[:, :, 2].astype(int)
    # Bright white/yellow "Booster x2" text over red ribbon
    is_txt = (rr > 180) & (rg > 140)
    is_txt = np.array(Image.fromarray((is_txt.astype(np.uint8) * 255)).filter(ImageFilter.MaxFilter(3))) > 0
    # Only inside red ribbon region
    is_ribbon = (arr[0:30, 136:216, 3] > 200) & (rr > 100)
    full_m = np.zeros(arr.shape[:2], dtype=bool)
    full_m[0:30, 136:216] = is_txt & is_ribbon
    fill_mask_inpaint(arr, full_m, smooth_iters=4, blur_r=0.7)
    out = Image.fromarray(arr)
    draw_text(
        out, "双倍加速", (179, 10), 11, (255, 242, 168, 255),
        bold=True, anchor="mm", stroke_width=1.0, stroke_fill=(108, 12, 8, 255),
    )
    out.putalpha(im.getchannel("A"))
    return out


def build_ceraitem(bak_ci: Path, cn_ci: Path) -> bytes:
    raw = read_member(bak_ci, "sprite/interface2/ceraitem/ceraitem.img")
    hdr, frames = parse_v2_raw(raw)
    cn_raw = read_member(cn_ci, "sprite/interface2/ceraitem/ceraitem.img")
    _, cn_frames = parse_v2_raw(cn_raw)

    new_frames = list(frames)
    pairs = []
    mod = set()

    # Bonus badge transplant from CN115 (matches exact bottom-left badge on f0,f1,f2,f3,f4,f10,f11)
    for idx in (0, 1, 2, 3, 4, 10, 11):
        bef = decode_v2_frame(frames[idx])
        cn_im = decode_v2_frame(cn_frames[idx])
        aft = bef.copy()
        # Measure Bonus badge strip on left side: x=0..62, y=60..115 (covers all heights)
        bh = min(bef.height, cn_im.height)
        bw = min(bef.width, cn_im.width)
        if bef.size == cn_im.size and idx not in (2, 3):
            aft = cn_im.copy()
        else:
            # Copy exact Bonus badge region from CN115 (same y offset from bottom? Check y=66..96)
            y_src = 64 if idx in (0, 1, 2, 10) else 72
            crop = cn_im.crop((4, y_src, 56, min(y_src + 24, cn_im.height)))
            aft.paste(crop, (4, y_src))
            if idx in (2, 3):
                aft = _patch_booster_ribbon(aft)
        # Keep f1 native k=14 or upgrade if slack allows; keep native kind for safety
        new_frames[idx] = make_v2_frame_from_image(aft, kind=frames[idx][1], ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        mod.add(idx)
        pairs.append((f"ceraitem f{idx}", bef, aft))

    # f15, f16, f17 direct CN115 ("获得道具!")
    for idx in (15, 16, 17):
        bef = decode_v2_frame(frames[idx])
        aft = decode_v2_frame(cn_frames[idx])
        assert bef.size == aft.size
        new_frames[idx] = make_v2_frame_from_image(aft, kind=frames[idx][1], ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        mod.add(idx)
        pairs.append((f"ceraitem f{idx}", bef, aft))

    # f18: paste top "获得道具!" banner strip from CN115 f18 onto US100 f18
    b18 = decode_v2_frame(frames[18])
    c18 = decode_v2_frame(cn_frames[18])
    a18 = b18.copy()
    strip = c18.crop((68, 12, 148, 36))
    a18.paste(strip, (68, 12))
    new_frames[18] = make_v2_frame_from_image(a18, kind=frames[18][1], ox=frames[18][5], oy=frames[18][6], cw=frames[18][7], ch=frames[18][8])
    mod.add(18)
    pairs.append(("ceraitem f18", b18, a18))

    save_compare("ceraitem_compare", pairs, scale=1)
    blob, mode = pack_v2_zopfli_priority(hdr, new_frames, len(raw), mod, zopfli_iters=15)
    print(f"  [ceraitem.img] {mode}")
    return blob


def _patch_grade_tab(bef: Image.Image, label: str, fill: tuple[int, int, int, int], stroke: tuple[int, int, int, int]) -> Image.Image:
    """Clean Korean 'SS 등급' / 'A 등급' inside 110x27 parallelogram tab (preserving translucent alpha!) and draw Chinese label."""
    arr = np.array(bef.convert("RGBA")).copy()
    is_red = float(np.median(arr[13, 20:90, 0])) > float(np.median(arr[13, 20:90, 2])) + 40
    if is_red:
        # Red active tab (f6/f11) is opaque — clean interior RGB per row
        for dy in range(19):
            row = arr[4 + dy]
            xs = np.where(row[:, 3] >= 220)[0]
            if len(xs) < 20:
                continue
            lx, rx = int(xs[0]) + 4, int(xs[-1]) - 4
            arr[4 + dy, lx:rx, :3] = np.array([218, 38, 0], dtype=np.uint8)
        im = Image.fromarray(arr)
        draw_text(im, label, (55, 13.5), 14, fill, bold=True, anchor="mm", stroke_width=1.0, stroke_fill=stroke)
        im.putalpha(bef.getchannel("A"))
        return im
    # Translucent cyan parallelogram tabs (f3/f4/f8/f9): clean BOTH RGB and alpha using clean column x=20
    # inside the slanted tab body (where Korean text previously stamped alpha=255!).
    # First measure exact slanted interior bounds per row using alpha>0 edges, inset 3px.
    clean_col = arr[:, 20].copy()  # (27, 4) — pure vertical glow/border profile with zero text!
    for y in range(3, 24):
        xs = np.where(arr[y, :, 3] > 0)[0]
        if len(xs) < 20:
            continue
        lx, rx = int(xs[0]) + 4, int(xs[-1]) - 4
        arr[y, lx:rx] = clean_col[y]
    im = Image.fromarray(arr)
    # Composite crisp Chinese text directly onto the clean translucent cyan tab (preserving text alpha!)
    draw_text(im, label, (55, 13.5), 14, fill, bold=True, anchor="mm", stroke_width=1.0, stroke_fill=stroke)
    return im


def build_ceraitem_preview(bak_ci: Path, cn_ci: Path) -> bytes:
    raw = read_member(bak_ci, "sprite/interface2/ceraitem/ceraitem_preview.img")
    hdr, frames = parse_v2_raw(raw)
    cn_raw = read_member(cn_ci, "sprite/interface2/ceraitem/ceraitem_preview.img")
    _, cn_frames = parse_v2_raw(cn_raw)

    new_frames = list(frames)
    pairs = []
    mod = set()

    # f0, f1 direct CN115 (779x401)
    for idx in (0, 1):
        bef = decode_v2_frame(frames[idx])
        aft = decode_v2_frame(cn_frames[idx])
        assert bef.size == aft.size
        new_frames[idx] = make_v2_frame_from_image(aft, kind=16, ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        mod.add(idx)
        pairs.append((f"preview f{idx}", bef.resize((390, 200), Image.Resampling.LANCZOS), aft.resize((390, 200), Image.Resampling.LANCZOS)))

    # f2, f5 (61x21): center CN115 特级 (38x21)
    for idx in (2, 5):
        bef = decode_v2_frame(frames[idx])
        cn = decode_v2_frame(cn_frames[idx])
        aft = Image.new("RGBA", bef.size, (0, 0, 0, 0))
        aft.alpha_composite(cn, ((bef.width - cn.width) // 2, 0))
        new_frames[idx] = make_v2_frame_from_image(aft, kind=16, ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        mod.add(idx)
        pairs.append((f"preview f{idx}", bef, aft))

    # f3, f4, f6 (110x27): 特级
    for idx, fill, stroke in (
        (3, (176, 232, 232, 255), (12, 34, 42, 255)),
        (4, (226, 252, 252, 255), (14, 48, 56, 255)),
        (6, (255, 246, 208, 255), (108, 22, 6, 255)),
    ):
        bef = decode_v2_frame(frames[idx])
        aft = _patch_grade_tab(bef, "特级", fill, stroke)
        new_frames[idx] = make_v2_frame_from_image(aft, kind=16, ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        mod.add(idx)
        pairs.append((f"preview f{idx}", bef, aft))

    # f7, f10 (55x21): center CN115 高级 (38x22 -> crop 21h)
    for idx in (7, 10):
        bef = decode_v2_frame(frames[idx])
        cn = decode_v2_frame(cn_frames[idx]).crop((0, 0, 38, 21))
        aft = Image.new("RGBA", bef.size, (0, 0, 0, 0))
        aft.alpha_composite(cn, ((bef.width - cn.width) // 2, 0))
        new_frames[idx] = make_v2_frame_from_image(aft, kind=16, ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        mod.add(idx)
        pairs.append((f"preview f{idx}", bef, aft))

    # f8, f9, f11 (110x27): 高级
    for idx, fill, stroke in (
        (8, (176, 232, 232, 255), (12, 34, 42, 255)),
        (9, (226, 252, 252, 255), (14, 48, 56, 255)),
        (11, (255, 246, 208, 255), (108, 22, 6, 255)),
    ):
        bef = decode_v2_frame(frames[idx])
        aft = _patch_grade_tab(bef, "高级", fill, stroke)
        new_frames[idx] = make_v2_frame_from_image(aft, kind=16, ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        mod.add(idx)
        pairs.append((f"preview f{idx}", bef, aft))

    # f12..f15 (123x31): direct CN115 前往商城
    for idx in (12, 13, 14, 15):
        bef = decode_v2_frame(frames[idx])
        aft = decode_v2_frame(cn_frames[idx])
        assert bef.size == aft.size
        new_frames[idx] = make_v2_frame_from_image(aft, kind=16, ox=frames[idx][5], oy=frames[idx][6], cw=frames[idx][7], ch=frames[idx][8])
        mod.add(idx)
        pairs.append((f"preview f{idx}", bef, aft))

    save_compare("ceraitem_preview_compare", pairs, scale=1)
    blob, mode = pack_v2_zopfli_priority(hdr, new_frames, len(raw), mod, zopfli_iters=15)
    print(f"  [ceraitem_preview.img] {mode}")
    return blob


def install_npk_local(npk_name: str, member_blobs: dict[str, bytes]) -> str:
    bak = ensure_backup(npk_name)
    bak_bytes = bak.read_bytes()
    bak_idx = atlas.index(bak)
    norm = {}
    for k, v in member_blobs.items():
        lk = k.casefold()
        exp_sz = bak_idx[lk][1]
        if len(v) != exp_sz:
            raise AssertionError(f"{npk_name} :: {k}: size {len(v)} != {exp_sz}")
        _verify_any_img_blob(v, f"{npk_name}::{k}")
        norm[lk] = v
    # Build strictly on top of backup for idempotency
    out = _replace_npk_members_in_place(bak_bytes, norm)
    assert len(out) == len(bak_bytes)
    assert verify_npk_header_sha256(out)
    live = US100_PACKS / npk_name
    tmp = US100_PACKS / f".{npk_name}.tmp"
    tmp.write_bytes(out)
    assert atlas.index(tmp) == bak_idx
    tmp.replace(live)
    return sha256_file(live)


def main() -> None:
    PREVIEW_DIR.mkdir(parents=True, exist_ok=True)
    for name in TARGET_NPKS:
        ensure_backup(name)

    # 1. sprite_interface2_cs_shop.NPK
    print("=== Building sprite_interface2_cs_shop.NPK ===")
    bak_shop = BACKUP_DIR / "sprite_interface2_cs_shop.NPK"
    cn_shop = CN115_PACKS / "sprite_interface2_cs_shop.NPK"
    promo_blob, _ = build_cs_promotion(bak_shop, cn_shop)
    test_blob = build_cs_test(bak_shop)
    shop_blob = build_cs_shop_extras(bak_shop)
    cal_blob = build_cs_calendar(bak_shop)
    h1 = install_npk_local("sprite_interface2_cs_shop.NPK", {
        "sprite/interface2/cs_shop/cs_promotion.img": promo_blob,
        "sprite/interface2/cs_shop/cs_test.img": test_blob,
        "sprite/interface2/cs_shop/cs_shop.img": shop_blob,
        "sprite/interface2/cs_shop/cs_calendar.img": cal_blob,
    })
    print(f"  INSTALLED sprite_interface2_cs_shop.NPK sha256={h1[:16]}...")

    # 2. sprite_interface_cashshop.NPK
    print("=== Building sprite_interface_cashshop.NPK ===")
    bak_cash = BACKUP_DIR / "sprite_interface_cashshop.NPK"
    cn_cash = CN115_PACKS / "sprite_interface_cashshop.NPK"
    buy_blob, buy_pairs = build_cs_buywindow(bak_cash, cn_cash)
    tag_blob, tag_pairs = build_cs_eventtag(bak_cash, cn_cash)
    save_compare("cashshop_buywin_evtag_compare", buy_pairs + tag_pairs, scale=2)
    h2 = install_npk_local("sprite_interface_cashshop.NPK", {
        "sprite/interface/cashshop/cs_buywindow.img": buy_blob,
        "sprite/interface/cashshop/cs_eventtag.img": tag_blob,
    })
    print(f"  INSTALLED sprite_interface_cashshop.NPK sha256={h2[:16]}...")

    # 3. sprite_interface2_ceraitem.NPK
    print("=== Building sprite_interface2_ceraitem.NPK ===")
    bak_ci = BACKUP_DIR / "sprite_interface2_ceraitem.NPK"
    cn_ci = CN115_PACKS / "sprite_interface2_ceraitem.NPK"
    ci_blob = build_ceraitem(bak_ci, cn_ci)
    cip_blob = build_ceraitem_preview(bak_ci, cn_ci)
    h3 = install_npk_local("sprite_interface2_ceraitem.NPK", {
        "sprite/interface2/ceraitem/ceraitem.img": ci_blob,
        "sprite/interface2/ceraitem/ceraitem_preview.img": cip_blob,
    })
    print(f"  INSTALLED sprite_interface2_ceraitem.NPK sha256={h3[:16]}...")
    print("DONE. Previews saved to:", PREVIEW_DIR)


if __name__ == "__main__":
    main()
