# -*- coding: utf-8 -*-
r"""Complete Chinese localization for Event 500 (灵魂之铁砧 / ElfAmplify) UI.

Fixes all three client layers cleanly and reversibly:
  1. ImagePacks2/sprite_live_event_kor_2022_0707_elfamplify.NPK:
     Replaces all baked-in Korean/English UI artwork across 13 IMG v2 frames
     (main forge window banner/headers/stamps/footer, lockImage empty-state
     guide, completeImage extracted-state banner, calendar popup banner/
     date/speech bubble, extract popup banner/headers, Complete badges, 4-state
     go-to button, and success/fail banners) with matching Chinese typography.
  2. Script.pvf:
     - Replaces `string="STR:Static Text"` on `base_item_name` in
       `ui/event/20200709_forgeofsouls/upgrade_and_spec.xui`.
     - Replaces machine-translated `branch_of_vandrassil_*` keys in
       `string/ui.uv.str`, fills blank `ElfAmplify_mail_*` keys in
       `string/event.uv.str`, and fixes `50060799`/`50060816`/`50060820` item
       names in `string/stackable.uv.str`.
  3. dstr.dat:
     Updates the 8 Event 500 runtime format strings (66333, 66336, 66337,
     100088591..100088593, 100088822, 100088870) from awkward machine-translated
     "分支增幅/世界树枝" wording to clean "灵魂之石强化" Chinese.
"""
from __future__ import annotations

import argparse
import hashlib
import inspect
import json
import os
from pathlib import Path
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as ET
import zlib

from PIL import Image, ImageDraw, ImageFilter, ImageFont
import numpy as np

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402
import us100_dstr_ui as dstr_ui  # noqa: E402
from us100_localize_events_ui import verify_npk_header_sha256  # noqa: E402
from us100_ui_atlas import _pixels  # noqa: E402

NPK_NAME = 'sprite_live_event_kor_2022_0707_elfamplify.NPK'
FORGE_NPK_NAME = 'sprite_interface2_event_20200709_forgeofsouls.NPK'
FORGE_CLEAN_FALLBACK = Path(r'D:\DNF\client\115US\DFO261006.zip\ImagePacks2') / FORGE_NPK_NAME
NPK_KEY = (b'puchikon@neople dungeon and fighter ' + b'DNF' * 73)[:255] + b'\x00'

MAIN_XUI = 'ui/event/20200709_forgeofsouls/upgrade_and_spec.xui'
UI_STR_ENTRY = 'string/ui.uv.str'
EV_STR_ENTRY = 'string/event.uv.str'
STK_STR_ENTRY = 'string/stackable.uv.str'
PVF_TARGETS = (MAIN_XUI, UI_STR_ENTRY, EV_STR_ENTRY, STK_STR_ENTRY)

BACKUP_DIR = ROOT / 'runtime' / 'ev500-ui-l10n-backup'
PREVIEW_DIR = ROOT / 'runtime' / 'ev500-ui-l10n-preview'

UI_PATCHES: dict[str, str] = {
    'branch_of_vandrassil_title': '灵魂之铁砧',
    'branch_of_vandrassil_00': '灵魂之铁砧',
    'branch_of_vandrassil_01': '强化失败时，灵魂之石的强化等级可能会下降。',
    'branch_of_vandrassil_02': '<第一颗灵魂之石>\\n- 活动期间默认解锁。',
    'branch_of_vandrassil_03': '<第二颗灵魂之石>\\n- 将第一颗灵魂之石强化至 +10 后自动解锁。',
    'branch_of_vandrassil_04': '<第三颗灵魂之石>\\n- 将第二颗灵魂之石强化至 +10 后自动解锁。',
    'branch_of_vandrassil_05': '选择灵魂之石进行强化',
    'branch_of_vandrassil_06': '（仅适用于 +9 及以下灵魂之石）',
    'branch_of_vandrassil_07': '+10 灵魂武器强化券',
    'branch_of_vandrassil_14': '强化 (空格键)',
    'branch_of_vandrassil_15': '累计强化次数 : %d/%d',
    'branch_of_vandrassil_16': '领取',
    'branch_of_vandrassil_17': '每日可领1次',
    'branch_of_vandrassil_18': '每个账号限领1次',
    'branch_of_vandrassil_19': '提取',
    'branch_of_vandrassil_20': '该灵魂之石已完成提取。',
    'branch_of_vandrassil_21': (
        '提取灵魂之石的能量。\\n可获得与当前强化等级对应的武器强化券。\\n\\n'
        '提取完成后，该灵魂之石将无法继续强化，\\n请谨慎确认！\\n\\n如需提取灵魂之石，请在下方输入\\n'
    ),
    'branch_of_vandrassil_22': '开始提取',
    'branch_of_vandrassil_23': '，并点击确认按钮。',
    'branch_of_vandrassil_extract_tooltip': '无法提取。',
    'branch_of_vandrassil_main_tooltip': (
        '* 收集灵魂之石，在灵魂之铁砧上进行强化！\\n'
        '  - 可通过每日领取凯丽的灵魂强化礼盒或通关地下城获取灵魂之石。\\n'
        '  - 强化等级越高，所需消耗的灵魂之石越多。\\n'
        '  - 最高可强化至 +15；达到指定强化等级后即可提取武器强化券与锻造券。\\n\\n'
        '* 解锁更多灵魂之石！\\n'
        '  - 最多可解锁并强化 3 颗灵魂之石。\\n'
        '  - 将当前灵魂之石强化至 +10 后，将自动解锁下一颗灵魂之石。'
    ),
    'branch_of_vandrassil_sub_tooltip': (
        '* 强化灵魂之石，完成累计账号任务。\\n'
        '  - 每次尝试强化灵魂之石，累计强化次数都会增加。\\n'
        '  - 累计强化次数与任务进度按账号共享保存。'
    ),
}

EVENT_PATCHES: dict[str, str] = {
    'ElfAmplify_mail_title': '灵魂之铁砧活动奖励',
    'ElfAmplify_mail_mag_1': '感谢参与灵魂之铁砧活动，您的活动奖励已发放。',
    'ElfAmplify_mail_mag_2': '每日凯丽的灵魂强化礼盒已发放，祝您强化大成功！',
    'ElfAmplify_mail_mag_3': '恭喜达成累计强化次数任务，阶段奖励已发放！',
    'ElfAmplify_mail_mag_4': '灵魂之石提取成功，对应的武器强化券与锻造券已发放！',
    'ElfAmplify_mail_mag_5': '灵魂之铁砧活动奖励已送达，请注意查收。',
    'event_4189_mail_msg': '灵魂之铁砧活动奖励返还已完成。',
}

STACKABLE_PATCHES: dict[str, str] = {
    'name_50060799': '灵魂之石',
    'name_50060816': '凯丽的灵魂强化礼盒',
    'name_50060820': '[活动] 时间引导石礼盒 (500个)',
}

DSTR_PATCHES: dict[str, str] = {
    '66333': '无法与灵魂之铁砧同时使用。',
    '66336': ' %s已成功将灵魂之石强化至 +%d。',
    '66337': ' %s未能将灵魂之石强化至 +%d。',
    '100088591': '灵魂之石强化成功率为 ???\\n强化失败时，强化等级将会降低。',
    '100088592': '灵魂之石强化成功率为 %.0f%%。\\n强化失败时，强化等级将会降低。',
    '100088593': '灵魂之石强化成功率为 %.0f%%。',
    '100088822': '仅可提取 +1 及以上等级的灵魂之石。',
    '100088870': '无法继续使用已提取能量的灵魂之石。',
}


def _sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def _load_font(size: int, heavy: bool = False) -> ImageFont.FreeTypeFont:
    fonts_dir = Path(os.environ.get('WINDIR', r'C:\Windows')) / 'Fonts'
    cands = (
        [
            fonts_dir / 'Source Han Serif SC Heavy (TrueType).ttf',
            fonts_dir / 'Noto Sans SC Bold (TrueType).otf',
            fonts_dir / 'msyhbd.ttc',
            fonts_dir / 'simhei.ttf',
        ]
        if heavy
        else [
            fonts_dir / 'Noto Sans SC Bold (TrueType).otf',
            fonts_dir / 'msyhbd.ttc',
            fonts_dir / 'msyh.ttc',
            fonts_dir / 'simhei.ttf',
        ]
    )
    for p in cands:
        if p.exists():
            return ImageFont.truetype(str(p), size)
    return ImageFont.load_default()


def _dilate_mask(mask: np.ndarray, radius: int = 1) -> np.ndarray:
    """Dilate a 2D boolean mask by `radius` Chebyshev pixels using pure NumPy."""
    if radius <= 0 or not np.any(mask):
        return mask.copy()
    out = mask.copy()
    for _ in range(radius):
        p = np.pad(out, 1, mode='constant', constant_values=False)
        out = (
            p[1:-1, 1:-1]
            | p[:-2, 1:-1] | p[2:, 1:-1] | p[1:-1, :-2] | p[1:-1, 2:]
            | p[:-2, :-2] | p[:-2, 2:] | p[2:, :-2] | p[2:, 2:]
        )
    return out


def _harmonic_inpaint(
    im: Image.Image,
    roi: tuple[int, int, int, int],
    mask: np.ndarray,
    iters: int = 180,
    margin: int = 8,
) -> None:
    """Smoothly reconstruct ONLY `mask == True` pixels inside `roi` from untouched neighbors.

    100% of pixels where `mask == False` remain byte-identical to the source artwork
    (borders, wings, starry sky, cosmic glow, translucent room, portraits).
    Uses multi-scale pyramid initialization + Red-Black Gauss-Seidel Laplace relaxation.
    """
    if not np.any(mask):
        return
    x0, y0, x1, y1 = roi
    w, h = im.size
    px0, py0 = max(0, x0 - margin), max(0, y0 - margin)
    px1, py1 = min(w, x1 + margin), min(h, y1 + margin)
    arr = np.asarray(im, dtype=np.uint8).copy()
    sub = arr[py0:py1, px0:px1].astype(np.float32)

    full_mask = np.zeros((py1 - py0, px1 - px0), dtype=bool)
    ox, oy = x0 - px0, y0 - py0
    full_mask[oy:oy + (y1 - y0), ox:ox + (x1 - x0)] = mask

    # Multi-scale pull-push initializer on RGB so thick glyph centers start near local background
    valid = ~full_mask
    if not np.any(valid):
        return
    rgb = sub[:, :, :3].copy()

    def _pull_push(vals: np.ndarray, m_valid: np.ndarray) -> np.ndarray:
        mh, mw = m_valid.shape
        if mh <= 2 or mw <= 2 or np.all(m_valid):
            return vals
        # Pad to even dimensions for clean 2x2 averaging
        ph, pw = mh + (mh & 1), mw + (mw & 1)
        v_pad = np.pad(vals, ((0, ph - mh), (0, pw - mw), (0, 0)), mode='edge')
        m_pad = np.pad(m_valid, ((0, ph - mh), (0, pw - mw)), mode='edge')
        w_f = m_pad.astype(np.float32)
        w2 = w_f[0::2, 0::2] + w_f[1::2, 0::2] + w_f[0::2, 1::2] + w_f[1::2, 1::2]
        v2 = (
            v_pad[0::2, 0::2] * w_f[0::2, 0::2, None]
            + v_pad[1::2, 0::2] * w_f[1::2, 0::2, None]
            + v_pad[0::2, 1::2] * w_f[0::2, 1::2, None]
            + v_pad[1::2, 1::2] * w_f[1::2, 1::2, None]
        )
        m2 = w2 > 0
        coarse = np.zeros_like(v2)
        coarse[m2] = v2[m2] / w2[m2, None]
        coarse_filled = _pull_push(coarse, m2)
        up = np.repeat(np.repeat(coarse_filled, 2, axis=0), 2, axis=1)[:mh, :mw]
        out = vals.copy()
        out[~m_valid] = up[~m_valid]
        return out

    u = _pull_push(rgb, valid)
    known = rgb.copy()
    sh, sw = full_mask.shape
    yy, xx = np.ogrid[:sh, :sw]
    red = full_mask & (((yy + xx) & 1) == 0)
    blk = full_mask & (((yy + xx) & 1) == 1)
    omega = 1.65  # SOR over-relaxation for fast harmonic convergence

    for _ in range(iters):
        p = np.pad(u, ((1, 1), (1, 1), (0, 0)), mode='edge')
        nb = 0.25 * (p[:-2, 1:-1] + p[2:, 1:-1] + p[1:-1, :-2] + p[1:-1, 2:])
        u[red] = (1.0 - omega) * u[red] + omega * nb[red]
        u[valid] = known[valid]
        p = np.pad(u, ((1, 1), (1, 1), (0, 0)), mode='edge')
        nb = 0.25 * (p[:-2, 1:-1] + p[2:, 1:-1] + p[1:-1, :-2] + p[1:-1, 2:])
        u[blk] = (1.0 - omega) * u[blk] + omega * nb[blk]
        u[valid] = known[valid]

    out_roi = arr[y0:y1, x0:x1]
    out_rgb = np.clip(np.rint(u[oy:oy + (y1 - y0), ox:ox + (x1 - x0)]), 0, 255).astype(np.uint8)
    out_roi[mask, :3] = out_rgb[mask]
    arr[y0:y1, x0:x1] = out_roi
    im.paste(Image.fromarray(arr, 'RGBA'))


def _mask_by_pred(
    im: Image.Image,
    roi: tuple[int, int, int, int],
    pred,
    dilate: int = 1,
    outline_lum_below: int | None = None,
    outline_radius: int = 2,
) -> np.ndarray:
    """Compute boolean text mask inside `roi` and optionally capture adjacent dark glyph outlines."""
    x0, y0, x1, y1 = roi
    sub = np.asarray(im.convert('RGBA'))[y0:y1, x0:x1]
    fg = pred(sub)
    if outline_lum_below is not None and np.any(fg):
        lum = 0.299 * sub[:, :, 0] + 0.587 * sub[:, :, 1] + 0.114 * sub[:, :, 2]
        near = _dilate_mask(fg, outline_radius)
        fg = fg | (near & (lum < outline_lum_below))
    return _dilate_mask(fg, dilate)


def _inpaint_light_text(
    im: Image.Image,
    roi: tuple[int, int, int, int],
    lum_thresh: float = 85.0,
    dilate: int = 1,
    iters: int = 180,
) -> None:
    mask = _mask_by_pred(
        im, roi,
        lambda s: (0.299 * s[:, :, 0] + 0.587 * s[:, :, 1] + 0.114 * s[:, :, 2]) > lum_thresh,
        dilate=dilate,
    )
    _harmonic_inpaint(im, roi, mask, iters=iters)


def _draw_centered_text(
    im: Image.Image,
    box: tuple[int, int, int, int],
    text: str,
    font: ImageFont.FreeTypeFont,
    fill: tuple[int, int, int, int],
    stroke_width: int = 0,
    stroke_fill: tuple[int, int, int, int] = (0, 0, 0, 255),
    shadow: tuple[int, int, tuple[int, int, int, int]] | None = None,
) -> None:
    draw = ImageDraw.Draw(im)
    x0, y0, x1, y1 = box
    bbox = draw.textbbox((0, 0), text, font=font, stroke_width=stroke_width)
    tw, th = bbox[2] - bbox[0], bbox[3] - bbox[1]
    tx = x0 + (x1 - x0 - tw) // 2 - bbox[0]
    ty = y0 + (y1 - y0 - th) // 2 - bbox[1]
    if shadow is not None:
        sx, sy, sc = shadow
        draw.text((tx + sx, ty + sy), text, font=font, fill=sc, stroke_width=stroke_width, stroke_fill=sc)
    draw.text((tx, ty), text, font=font, fill=fill, stroke_width=stroke_width, stroke_fill=stroke_fill)


def _draw_gradient_title(
    im: Image.Image,
    box: tuple[int, int, int, int],
    text: str,
    font: ImageFont.FreeTypeFont,
    top_rgb: tuple[int, int, int],
    bot_rgb: tuple[int, int, int],
    outline_px: int = 2,
    outline_rgba: tuple[int, int, int, int] = (10, 18, 15, 255),
    glow_rgba: tuple[int, int, int, int] | None = (200, 245, 180, 110),
) -> None:
    """Render DNF-style metallic gradient title text with soft outer glow and crisp dark outline."""
    x0, y0, x1, y1 = box
    w, h = x1 - x0, y1 - y0
    tmp = Image.new('RGBA', (w, h), (0, 0, 0, 0))
    td = ImageDraw.Draw(tmp)
    bbox = td.textbbox((0, 0), text, font=font, stroke_width=outline_px)
    tw, th = bbox[2] - bbox[0], bbox[3] - bbox[1]
    tx = (w - tw) // 2 - bbox[0]
    ty = (h - th) // 2 - bbox[1]

    if glow_rgba is not None:
        glow = Image.new('RGBA', (w, h), (0, 0, 0, 0))
        gd = ImageDraw.Draw(glow)
        gd.text((tx, ty), text, font=font, fill=glow_rgba, stroke_width=outline_px + 2, stroke_fill=glow_rgba)
        glow = glow.filter(ImageFilter.GaussianBlur(radius=3))
        im.alpha_composite(glow, (x0, y0))

    outline_layer = Image.new('RGBA', (w, h), (0, 0, 0, 0))
    od = ImageDraw.Draw(outline_layer)
    shadow_col = (max(0, outline_rgba[0] // 2), max(0, outline_rgba[1] // 2), max(0, outline_rgba[2] // 2), 235)
    od.text((tx, ty + 1), text, font=font, fill=shadow_col, stroke_width=outline_px + 1, stroke_fill=shadow_col)
    od.text((tx, ty), text, font=font, fill=outline_rgba, stroke_width=outline_px, stroke_fill=outline_rgba)
    im.alpha_composite(outline_layer, (x0, y0))

    mask = Image.new('L', (w, h), 0)
    md = ImageDraw.Draw(mask)
    md.text((tx, ty), text, font=font, fill=255)
    grad = Image.new('RGBA', (w, h), (0, 0, 0, 0))
    gp = grad.load()
    y_start = max(0, ty + bbox[1])
    y_end = min(h - 1, ty + bbox[3])
    span = max(1, y_end - y_start)
    for y in range(y_start, y_end + 1):
        t = (y - y_start) / span
        r = int(top_rgb[0] * (1 - t) + bot_rgb[0] * t)
        g = int(top_rgb[1] * (1 - t) + bot_rgb[1] * t)
        b = int(top_rgb[2] * (1 - t) + bot_rgb[2] * t)
        for x in range(w):
            gp[x, y] = (r, g, b, 255)
    grad.putalpha(mask)
    im.alpha_composite(grad, (x0, y0))


def _patch_elfampify_main_bg(im: Image.Image) -> Image.Image:
    """Patch 0618_elfampify.img[0] (380x507): text-only localization preserving wings, glow & stone grain."""
    out = im.copy().convert('RGBA')

    # 1. Top banner strictly between left/right wings (wings <= 52 and >= 329; text spans 54..325)
    b_roi = (53, 8, 327, 52)
    b_mask = _mask_by_pred(
        out, b_roi,
        lambda s: (0.299 * s[:, :, 0] + 0.587 * s[:, :, 1] + 0.114 * s[:, :, 2]) > 118,
        dilate=1, outline_lum_below=62, outline_radius=2,
    )
    _harmonic_inpaint(out, b_roi, b_mask, iters=220)
    _draw_gradient_title(
        out, (54, 7, 326, 51), '强化！灵魂之铁砧',
        _load_font(27, heavy=True),
        top_rgb=(255, 252, 220), bot_rgb=(172, 238, 198),
        outline_px=2, glow_rgba=(215, 250, 175, 65),
    )

    # 2. Section header 1: 필요 재료 -> 所需材料
    _inpaint_light_text(out, (158, 258, 222, 274), lum_thresh=78.0, dilate=2)
    _draw_centered_text(
        out, (120, 255, 260, 276), '所需材料',
        _load_font(13, heavy=False),
        fill=(224, 196, 132, 255), stroke_width=1, stroke_fill=(14, 12, 10, 255),
    )

    # 3. Section header 2: 누적 계정 미션 -> 累计账号任务
    _inpaint_light_text(out, (148, 343, 232, 359), lum_thresh=78.0, dilate=2)
    _draw_centered_text(
        out, (110, 341, 270, 362), '累计账号任务',
        _load_font(13, heavy=False),
        fill=(224, 196, 132, 255), stroke_width=1, stroke_fill=(14, 12, 10, 255),
    )

    # 4. 6 completed card labels: 완료 -> 已完成
    f_done = _load_font(12, heavy=False)
    for idx in range(6):
        cx = 40 + idx * 60
        _inpaint_light_text(out, (cx - 18, 430, cx + 18, 444), lum_thresh=66.0, dilate=2)
        _draw_centered_text(out, (cx - 24, 427, cx + 24, 447), '已完成', f_done, fill=(104, 106, 108, 255))

    # 5. Bottom footer: preserve envelope icon at x<=97
    _inpaint_light_text(out, (100, 484, 326, 502), lum_thresh=42.0, dilate=2)
    _draw_centered_text(
        out, (100, 482, 314, 501), '账号任务奖励将直接发放至角色背包。',
        _load_font(11, heavy=False),
        fill=(146, 148, 150, 255),
    )
    return out


def _patch_elfampify_lock_image(im: Image.Image) -> Image.Image:
    """Patch 0618_elfampify.img[2] (364x170): preserve dark anvil-room background, replace text only."""
    out = im.copy().convert('RGBA')
    anvil_icon = out.crop((197, 59, 215, 77))

    # Erase golden Korean heading
    h_roi = (50, 30, 312, 58)
    h_mask = _mask_by_pred(
        out, h_roi,
        lambda s: (s[:, :, 0] > 42) & (s[:, :, 1] > 32),
        dilate=2,
    )
    _harmonic_inpaint(out, h_roi, h_mask, iters=180)

    # Erase orange Korean body lines + old inline anvil icon while preserving dark green/brown room silhouette
    b_roi = (38, 56, 326, 146)
    def _body_pred(s: np.ndarray) -> np.ndarray:
        is_orange_or_gold = (s[:, :, 0] > 48) & (s[:, :, 0] > s[:, :, 2] + 12)
        # Include old inline anvil icon rectangle at relative x=196..216, y=58..78
        yy, xx = np.ogrid[:s.shape[0], :s.shape[1]]
        icon_box = (xx >= (195 - b_roi[0])) & (xx <= (217 - b_roi[0])) & (yy >= (57 - b_roi[1])) & (yy <= (79 - b_roi[1]))
        return is_orange_or_gold | icon_box
    b_mask = _mask_by_pred(out, b_roi, _body_pred, dilate=2)
    _harmonic_inpaint(out, b_roi, b_mask, iters=180)

    _draw_gradient_title(
        out, (20, 26, 344, 52), '没有已登记的灵魂之石。',
        _load_font(19, heavy=False),
        top_rgb=(210, 178, 112), bot_rgb=(142, 110, 56),
        outline_px=1, glow_rgba=None,
    )

    f_body = _load_font(13, heavy=False)
    draw = ImageDraw.Draw(out)
    left_text = '点击疲劳值上方的'
    right_text = '图标，'
    gap = 3
    lw = int(round(draw.textlength(left_text, font=f_body)))
    rw = int(round(draw.textlength(right_text, font=f_body)))
    total_w = lw + gap + anvil_icon.width + gap + rw
    start_x = (out.width - total_w) // 2

    bb_ref = draw.textbbox((0, 0), '点击图标', font=f_body)
    th = bb_ref[3] - bb_ref[1]
    ty = 60 + (18 - th) // 2 - bb_ref[1]
    icon_y = 60 + (18 - anvil_icon.height) // 2

    orange = (255, 123, 0, 255)
    shadow = (0, 0, 0, 220)
    draw.text((start_x + 1, ty + 1), left_text, font=f_body, fill=shadow)
    draw.text((start_x, ty), left_text, font=f_body, fill=orange)
    out.paste(anvil_icon, (start_x + lw + gap, icon_y))
    rx = start_x + lw + gap + anvil_icon.width + gap
    draw.text((rx + 1, ty + 1), right_text, font=f_body, fill=shadow)
    draw.text((rx, ty), right_text, font=f_body, fill=orange)

    for box, line in (
        ((12, 81, 352, 99), '获取并登记灵魂之石。'),
        ((12, 102, 352, 120), '右键点击消耗品栏中的灵魂之石道具，'),
        ((12, 123, 352, 141), '即可登记至灵魂之铁砧。'),
    ):
        _draw_centered_text(out, box, line, f_body, fill=orange, shadow=(1, 1, shadow))
    return out


def _patch_elfampify_complete_image(im: Image.Image) -> Image.Image:
    """Patch 0618_elfampify.img[7] (364x170): preserve dark anvil-room background, replace text only."""
    out = im.copy().convert('RGBA')
    roi = (56, 68, 308, 102)
    mask = _mask_by_pred(
        out, roi,
        lambda s: (s[:, :, 0] > 42) & (s[:, :, 1] > 32),
        dilate=2,
    )
    _harmonic_inpaint(out, roi, mask, iters=180)
    _draw_gradient_title(
        out, (20, 68, 344, 102), '所有灵魂之石提取已完成。',
        _load_font(19, heavy=False),
        top_rgb=(210, 178, 112), bot_rgb=(142, 110, 56),
        outline_px=1, glow_rgba=None,
    )
    return out


def _patch_elfampify_cal_0(im: Image.Image) -> Image.Image:
    """Patch 0618_elfampify_cal.img[0] (287x370): preserve wings, glow, bubble border & gradient."""
    out = im.copy().convert('RGBA')

    # 1. Top banner strictly between wings (wings <= 22 and >= 263; text spans 26..258)
    b_roi = (24, 3, 261, 36)
    b_mask = _mask_by_pred(
        out, b_roi,
        lambda s: (0.299 * s[:, :, 0] + 0.587 * s[:, :, 1] + 0.114 * s[:, :, 2]) > 118,
        dilate=1, outline_lum_below=60, outline_radius=2,
    )
    _harmonic_inpaint(out, b_roi, b_mask, iters=200)
    _draw_gradient_title(
        out, (24, 2, 262, 37), '强化！灵魂之铁砧',
        _load_font(22, heavy=True),
        top_rgb=(255, 252, 220), bot_rgb=(172, 238, 198),
        outline_px=2, glow_rgba=(215, 250, 175, 65),
    )

    # 2. Date ribbon (strictly text inside ribbon)
    _inpaint_light_text(out, (36, 38, 252, 53), lum_thresh=105.0, dilate=1)
    _draw_centered_text(
        out, (24, 38, 263, 54), '活动时间：长期开放',
        _load_font(11, heavy=False),
        fill=(145, 232, 188, 255), stroke_width=1, stroke_fill=(12, 32, 26, 220),
    )

    # 3. Speech bubble interior (border is outside x=12..161, y=73..169) — preserve smooth parchment gradient
    bub_roi = (13, 75, 160, 167)
    bub_mask = _mask_by_pred(
        out, bub_roi,
        lambda s: ((0.299 * s[:, :, 0] + 0.587 * s[:, :, 1] + 0.114 * s[:, :, 2]) < 168)
        | (s[:, :, 0].astype(np.int16) - s[:, :, 2].astype(np.int16) > 25),
        dilate=1,
    )
    _harmonic_inpaint(out, bub_roi, bub_mask, iters=180)
    draw = ImageDraw.Draw(out)
    f_bub = _load_font(11, heavy=False)
    lines = [
        ('灵魂之石中蕴含着', (38, 32, 26, 255)),
        ('强化装备的神秘力量！', (178, 38, 32, 255)),
        ('将灵魂之石强化后，', (38, 32, 26, 255)),
        ('随时可提取为对应等级的', (178, 38, 32, 255)),
        ('武器强化券与锻造券哦！', (38, 32, 26, 255)),
    ]
    y = 80
    for text, color in lines:
        draw.text((19, y), text, font=f_bub, fill=color)
        y += 16
    return out


def _patch_elfampify_cal_1(im: Image.Image) -> Image.Image:
    """Patch 0618_elfampify_cal.img[1] (284x299): preserve wings, neon brackets, glow & card stripes."""
    out = im.copy().convert('RGBA')

    # 1. Top banner strictly between wings
    b_roi = (24, 2, 260, 35)
    b_mask = _mask_by_pred(
        out, b_roi,
        lambda s: (0.299 * s[:, :, 0] + 0.587 * s[:, :, 1] + 0.114 * s[:, :, 2]) > 118,
        dilate=1, outline_lum_below=60, outline_radius=2,
    )
    _harmonic_inpaint(out, b_roi, b_mask, iters=200)
    _draw_gradient_title(
        out, (23, 1, 261, 35), '强化！灵魂之铁砧',
        _load_font(21, heavy=True),
        top_rgb=(255, 252, 220), bot_rgb=(172, 238, 198),
        outline_px=2, glow_rgba=(215, 250, 175, 65),
    )

    # 2. Sub-banner strictly between neon brackets (brackets sit at x=62..78 and x=205..227)
    s_roi = (86, 39, 197, 51)
    s_mask = _mask_by_pred(
        out, s_roi,
        lambda s: (0.299 * s[:, :, 0] + 0.587 * s[:, :, 1] + 0.114 * s[:, :, 2]) > 165,
        dilate=1, outline_lum_below=45, outline_radius=1,
    )
    _harmonic_inpaint(out, s_roi, s_mask, iters=180)
    _draw_centered_text(
        out, (80, 36, 202, 54), '灵魂之石提取',
        _load_font(13, heavy=False),
        fill=(242, 252, 246, 255), stroke_width=1, stroke_fill=(12, 36, 28, 240),
    )

    # 3. Date bar
    _inpaint_light_text(out, (32, 54, 252, 69), lum_thresh=105.0, dilate=1)
    _draw_centered_text(
        out, (22, 54, 262, 70), '活动时间：长期开放',
        _load_font(11, heavy=False),
        fill=(145, 232, 188, 255), stroke_width=1, stroke_fill=(12, 32, 26, 220),
    )

    # 4. Three extraction row headers
    f_row = _load_font(12, heavy=False)
    rows = [
        ((34, 80, 250, 99), '第一颗灵魂之石提取', (198, 176, 118, 255), 62.0),
        ((34, 152, 250, 171), '第二颗灵魂之石提取', (130, 178, 194, 255), 62.0),
        ((34, 224, 250, 243), '第三颗灵魂之石提取', (196, 112, 112, 255), 62.0),
    ]
    for box, label, color, thr in rows:
        _inpaint_light_text(out, (box[0] + 8, box[1] + 2, box[2] - 8, box[3] - 2), lum_thresh=thr, dilate=2)
        _draw_centered_text(out, box, label, f_row, fill=color, stroke_width=1, stroke_fill=(8, 8, 8, 255))
    return out


def _patch_complete_badge(im: Image.Image, text: str, font_size: int) -> Image.Image:
    """Replace English Complete! badge with matching golden glowing Chinese text."""
    w, h = im.size
    if w < 120:
        out = Image.new('RGBA', (w, h), (0, 0, 0, 0))
    else:
        out = im.copy().convert('RGBA')
        roi = (40, 6, w - 40, h - 6)
        mask = _mask_by_pred(
            out, roi,
            lambda s: (0.299 * s[:, :, 0] + 0.587 * s[:, :, 1] + 0.114 * s[:, :, 2]) > 55,
            dilate=2,
        )
        _harmonic_inpaint(out, roi, mask, iters=180)
    _draw_gradient_title(
        out, (2, 1, w - 2, h - 1), text,
        _load_font(font_size, heavy=False),
        top_rgb=(255, 238, 128), bot_rgb=(245, 196, 78),
        outline_px=1, glow_rgba=None,
    )
    return out


def _patch_goto_button(im: Image.Image, disabled: bool = False) -> Image.Image:
    """Replace Korean button label (210x23) while preserving exact vertical chrome & bevel."""
    out = im.copy().convert('RGBA')
    # Button interior x=22..188 is a pure 1D vertical gradient; replicate clean edge column x=18 row-by-row
    arr = np.asarray(out, dtype=np.uint8).copy()
    arr[4:19, 22:188] = arr[4:19, 18:19]
    out = Image.fromarray(arr, 'RGBA')
    fill = (160, 160, 160, 255) if disabled else (238, 224, 174, 255)
    _draw_centered_text(
        out, (12, 1, 198, 22), '前往凯丽的强化铁砧 >',
        _load_font(12, heavy=False),
        fill=fill, stroke_width=1, stroke_fill=(12, 34, 26, 255) if not disabled else (22, 22, 22, 255),
    )
    return out


def _patch_result_banner(im: Image.Image, text: str, top_rgb: tuple[int, int, int], bot_rgb: tuple[int, int, int]) -> Image.Image:
    """Replace Korean success/fail popup text banner (167x20) cleanly on transparent canvas."""
    w, h = im.size
    out = Image.new('RGBA', (w, h), (0, 0, 0, 0))
    _draw_gradient_title(
        out, (0, 0, w, h), text,
        _load_font(16, heavy=True),
        top_rgb=top_rgb, bot_rgb=bot_rgb,
        outline_px=2, glow_rgba=None,
    )
    return out


def _forge_banner_pred(s: np.ndarray) -> np.ndarray:
    """Detect fiery gold/orange 'Anvil of Souls' glyphs strictly without touching cool Kiri colors."""
    r = s[:, :, 0].astype(np.int16)
    g = s[:, :, 1].astype(np.int16)
    b = s[:, :, 2].astype(np.int16)
    return (r > 125) & (g > 45) & (r - b > 55)


def patch_forge_cal_0(im: Image.Image) -> Image.Image:
    """Text-only Chinese localization for 20200709_forgeofsouls_calendar.img[0] (332x473)."""
    out = im.copy().convert('RGBA')

    # 1. Fiery banner title 'Anvil of Souls' (preserve starry nebula & sparks)
    t_roi = (38, 10, 298, 56)
    t_mask = _mask_by_pred(out, t_roi, _forge_banner_pred, dilate=1, outline_lum_below=58, outline_radius=3)
    _harmonic_inpaint(out, t_roi, t_mask, iters=220)
    _draw_gradient_title(
        out, (38, 10, 294, 54), '灵魂之铁砧',
        _load_font(28, heavy=True),
        top_rgb=(255, 232, 92), bot_rgb=(245, 118, 12),
        outline_px=2, outline_rgba=(68, 18, 4, 255), glow_rgba=(255, 148, 24, 65),
    )

    # 2. Date 'JUL 13 - AUG 10' -> '长期开放'
    _inpaint_light_text(out, (92, 51, 244, 70), lum_thresh=88.0, dilate=2)
    _draw_centered_text(
        out, (92, 51, 240, 70), '长期开放',
        _load_font(12, heavy=False),
        fill=(252, 224, 152, 255), stroke_width=1, stroke_fill=(32, 12, 6, 255),
    )

    # 3. Speech bubble interior strictly inside 1px grey border (border at x=147..320, y=90..202)
    _inpaint_light_text(out, (152, 96, 314, 197), lum_thresh=82.0, dilate=1)
    draw = ImageDraw.Draw(out)
    f_bub = _load_font(12, heavy=False)
    lines = [
        '听说从天而降的巨大',
        '灵魂之铁砧了吗？',
        '伴随铁砧降落的灵魂石',
        '能让武器变得更强！',
        '要不要来试试看？',
    ]
    ty = 104
    for line in lines:
        draw.text((158 + 1, ty + 1), line, font=f_bub, fill=(0, 0, 0, 200))
        draw.text((158, ty), line, font=f_bub, fill=(236, 202, 174, 255))
        ty += 17

    # 4. Box header 'Kiri's Box of Soul Reinforcement' & footer 'Obtainable once per day'
    _inpaint_light_text(out, (153, 229, 306, 258), lum_thresh=82.0, dilate=1)
    _draw_centered_text(
        out, (153, 228, 307, 259), '凯丽的灵魂强化礼盒',
        _load_font(13, heavy=False),
        fill=(238, 198, 108, 255), stroke_width=1, stroke_fill=(12, 10, 8, 255),
    )
    _inpaint_light_text(out, (151, 320, 306, 338), lum_thresh=82.0, dilate=1)
    _draw_centered_text(
        out, (152, 320, 306, 338), '每日限领 1 次',
        _load_font(12, heavy=False),
        fill=(228, 212, 192, 255), stroke_width=1, stroke_fill=(12, 10, 8, 255),
    )

    # 5. Bottom green line 'Extract Soul Stones...'
    g_roi = (30, 427, 302, 462)
    g_mask = _mask_by_pred(
        out, g_roi,
        lambda s: (s[:, :, 1].astype(np.int16) - s[:, :, 0].astype(np.int16) > 15) & (s[:, :, 1] > 70),
        dilate=2,
    )
    _harmonic_inpaint(out, g_roi, g_mask, iters=180)
    _draw_centered_text(
        out, (20, 430, 312, 460), '提取灵魂之石并应用于武器！',
        _load_font(13, heavy=False),
        fill=(124, 228, 114, 255), stroke_width=1, stroke_fill=(10, 18, 10, 255),
    )
    return out


def patch_forge_cal_1(im: Image.Image) -> Image.Image:
    """Text-only Chinese localization for 20200709_forgeofsouls_calendar.img[1] (333x380)."""
    out = im.copy().convert('RGBA')

    t_roi = (38, 10, 298, 56)
    t_mask = _mask_by_pred(out, t_roi, _forge_banner_pred, dilate=1, outline_lum_below=58, outline_radius=3)
    _harmonic_inpaint(out, t_roi, t_mask, iters=220)
    _draw_gradient_title(
        out, (38, 10, 295, 54), '灵魂之铁砧',
        _load_font(28, heavy=True),
        top_rgb=(255, 232, 92), bot_rgb=(245, 118, 12),
        outline_px=2, outline_rgba=(68, 18, 4, 255), glow_rgba=(255, 148, 24, 65),
    )

    _inpaint_light_text(out, (92, 51, 244, 70), lum_thresh=88.0, dilate=2)
    _draw_centered_text(
        out, (92, 51, 241, 70), '长期开放',
        _load_font(12, heavy=False),
        fill=(252, 224, 152, 255), stroke_width=1, stroke_fill=(32, 12, 6, 255),
    )

    # Speech bubble strictly inside left/top/right borders (left border ~x=84)
    _inpaint_light_text(out, (86, 97, 316, 185), lum_thresh=82.0, dilate=1)
    draw = ImageDraw.Draw(out)
    f_bub = _load_font(12, heavy=False)
    lines = [
        '通过不断锻造灵魂之石，',
        '可随时提取变化之灵魂石；',
        '请自由选择【强化】或【锻造】',
        '作为您的提取方式。',
    ]
    ty = 102
    for line in lines:
        draw.text((94 + 1, ty + 1), line, font=f_bub, fill=(0, 0, 0, 200))
        draw.text((94, ty), line, font=f_bub, fill=(236, 202, 174, 255))
        ty += 17
    return out


def patch_forge_main_0(im: Image.Image) -> Image.Image:
    """Text-only Chinese localization for 20200709_forgeofsouls.img[0] (382x441)."""
    out = im.copy().convert('RGBA')

    # Keep Kiri portrait untouched at left; detect fiery banner text cleanly across x=64..332
    t_roi = (64, 12, 332, 57)
    def _main_banner_pred(s: np.ndarray) -> np.ndarray:
        gold = _forge_banner_pred(s)
        # Avoid Kiri's warm orange hair ribbon/chin at x < 72
        yy, xx = np.ogrid[:s.shape[0], :s.shape[1]]
        return gold & ((xx + 64) >= 66) & ~(((xx + 64) < 74) & ((yy + 12) > 40))
    t_mask = _mask_by_pred(out, t_roi, _main_banner_pred, dilate=1, outline_lum_below=52, outline_radius=2)
    _harmonic_inpaint(out, t_roi, t_mask, iters=220)
    _draw_gradient_title(
        out, (76, 10, 332, 54), '灵魂之铁砧',
        _load_font(28, heavy=True),
        top_rgb=(255, 232, 92), bot_rgb=(245, 118, 12),
        outline_px=2, outline_rgba=(68, 18, 4, 255), glow_rgba=(255, 148, 24, 65),
    )

    # 'Combine Souls' -> '合成灵魂' on stone bar
    _inpaint_light_text(out, (140, 358, 242, 374), lum_thresh=78.0, dilate=2)
    _draw_centered_text(
        out, (100, 355, 282, 375), '合成灵魂',
        _load_font(13, heavy=False),
        fill=(232, 214, 184, 255), stroke_width=1, stroke_fill=(14, 12, 10, 255),
    )
    return out


def patch_forge_main_2(im: Image.Image) -> Image.Image:
    """Text-only Chinese localization for 20200709_forgeofsouls.img[2] (382x530)."""
    out = im.copy().convert('RGBA')

    t_roi = (64, 12, 332, 57)
    def _main_banner_pred(s: np.ndarray) -> np.ndarray:
        gold = _forge_banner_pred(s)
        yy, xx = np.ogrid[:s.shape[0], :s.shape[1]]
        return gold & ((xx + 64) >= 66) & ~(((xx + 64) < 74) & ((yy + 12) > 40))
    t_mask = _mask_by_pred(out, t_roi, _main_banner_pred, dilate=1, outline_lum_below=52, outline_radius=2)
    _harmonic_inpaint(out, t_roi, t_mask, iters=220)
    _draw_gradient_title(
        out, (76, 10, 332, 54), '灵魂之铁砧',
        _load_font(28, heavy=True),
        top_rgb=(255, 232, 92), bot_rgb=(245, 118, 12),
        outline_px=2, outline_rgba=(68, 18, 4, 255), glow_rgba=(255, 148, 24, 65),
    )

    f_hdr = _load_font(13, heavy=False)
    for roi, box, label in (
        ((158, 252, 224, 269), (100, 250, 282, 270), '所需材料'),
        ((158, 312, 224, 329), (100, 310, 282, 330), '活动任务'),
        ((82, 425, 300, 444), (62, 424, 320, 444), '重复任务（强化）'),
    ):
        _inpaint_light_text(out, roi, lum_thresh=78.0, dilate=2)
        _draw_centered_text(out, box, label, f_hdr, fill=(232, 214, 184, 255), stroke_width=1, stroke_fill=(14, 12, 10, 255))

    _inpaint_light_text(out, (18, 502, 364, 522), lum_thresh=76.0, dilate=2)
    _draw_centered_text(
        out, (18, 502, 364, 524), '完成重复任务后，奖励将通过邮件发放。',
        _load_font(11, heavy=False),
        fill=(216, 198, 174, 255), stroke_width=1, stroke_fill=(12, 10, 10, 255),
    )
    return out


def _decode_img_v2_frames(buf: bytes) -> tuple[int, int, list[dict]]:
    if not buf.startswith(b'Neople Img File\x00'):
        raise ValueError('unsupported IMG header')
    idx_sz, keep_zero, ver, fcnt = struct.unpack_from('<IIII', buf, 16)
    if ver != 2:
        raise ValueError(f'expected IMG v2, got v{ver}')
    pos = 32
    frames: list[dict] = []
    for _ in range(fcnt):
        fmt = struct.unpack_from('<I', buf, pos)[0]
        pos += 4
        if fmt == 0x11:
            link = struct.unpack_from('<I', buf, pos)[0]
            pos += 4
            frames.append({'fmt': 0x11, 'link': link})
        else:
            comp, w, h, sz, x, y, mw, mh = struct.unpack_from('<IIIIIIII', buf, pos)
            pos += 32
            frames.append({
                'fmt': fmt, 'comp': comp, 'w': w, 'h': h, 'sz': sz,
                'x': x, 'y': y, 'mw': mw, 'mh': mh,
            })
    data_pos = 32 + idx_sz
    for f in frames:
        if f['fmt'] == 0x11:
            continue
        f['data'] = buf[data_pos:data_pos + f['sz']]
        data_pos += f['sz']
    return keep_zero, ver, frames


def _frame_to_pil(f: dict) -> Image.Image:
    fmt = f['fmt']
    if fmt == 0x10:
        raw = zlib.decompress(f['data']) if f['comp'] == 6 else f['data']
        return Image.frombytes('RGBA', (f['w'], f['h']), raw, 'raw', 'BGRA')
    if fmt in (0x0E, 0x0F):
        return _pixels(fmt, f['comp'], f['w'], f['h'], f['data']).convert('RGBA')
    raise ValueError(f'unsupported IMG v2 frame format: {fmt:#x}')


def _encode_pixels_native(im: Image.Image, fmt: int) -> bytes:
    """Encode PIL RGBA image into the frame's exact native Neople pixel layout (0x0E/0x0F/0x10)."""
    rgba = im.convert('RGBA')
    if fmt == 0x10:
        return rgba.tobytes('raw', 'BGRA')
    arr = np.asarray(rgba, dtype=np.uint16)
    if fmt == 0x0F:
        val = (
            ((arr[:, :, 3] >> 4) << 12)
            | ((arr[:, :, 0] >> 4) << 8)
            | ((arr[:, :, 1] >> 4) << 4)
            | (arr[:, :, 2] >> 4)
        )
        return val.astype('<u2').tobytes()
    if fmt == 0x0E:
        val = (
            ((arr[:, :, 3] >= 128).astype(np.uint16) << 15)
            | ((arr[:, :, 0] >> 3) << 10)
            | ((arr[:, :, 1] >> 3) << 5)
            | (arr[:, :, 2] >> 3)
        )
        return val.astype('<u2').tobytes()
    raise ValueError(f'unsupported IMG v2 frame format: {fmt:#x}')


def _pil_to_frame(f: dict, im: Image.Image, level: int = 9, preserve_fmt: bool = True) -> dict:
    rgba = im.convert('RGBA')
    w, h = rgba.size
    fmt = f['fmt'] if (preserve_fmt and f.get('fmt') in (0x0E, 0x0F, 0x10)) else 0x10
    raw = _encode_pixels_native(rgba, fmt)
    comp_data = zlib.compress(raw, level=level)
    nf = dict(f)
    nf['fmt'] = fmt
    nf['comp'] = 6
    nf['w'] = w
    nf['h'] = h
    nf['sz'] = len(comp_data)
    nf['data'] = comp_data
    return nf


def _encode_img_v2(keep_zero: int, ver: int, frames: list[dict]) -> bytes:
    idx = bytearray()
    payload = bytearray()
    for f in frames:
        if f['fmt'] == 0x11:
            idx += struct.pack('<II', 0x11, f['link'])
        else:
            idx += struct.pack(
                '<IIIIIIIII',
                f['fmt'], f['comp'], f['w'], f['h'], len(f['data']),
                f['x'], f['y'], f['mw'], f['mh'],
            )
            payload += f['data']
    hdr = b'Neople Img File\x00' + struct.pack('<IIII', len(idx), keep_zero, ver, len(frames))
    return bytes(hdr + idx + payload)


def parse_npk(raw: bytes) -> list[tuple[str, bytes]]:
    if not raw.startswith(b'NeoplePack_Bill\x00'):
        raise ValueError('invalid NPK header')
    count = struct.unpack_from('<I', raw, 16)[0]
    entries: list[tuple[str, bytes]] = []
    pos = 20
    for _ in range(count):
        off, sz = struct.unpack_from('<II', raw, pos)
        enc = raw[pos + 8:pos + 264]
        name = bytes(enc[j] ^ NPK_KEY[j] for j in range(256)).split(b'\x00', 1)[0].decode('cp949')
        entries.append((name, raw[off:off + sz]))
        pos += 264
    return entries


def build_npk(entries: list[tuple[str, bytes]]) -> bytes:
    count = len(entries)
    header_len = 20 + count * 264
    # Include the standard 32-byte NPK SHA-256 verification digest after the directory
    table = bytearray(b'NeoplePack_Bill\x00' + struct.pack('<I', count))
    data_offset = header_len + 32
    blobs = bytearray()
    for name, blob in entries:
        nb = name.encode('cp949')
        padded = nb + b'\x00' * (256 - len(nb))
        enc = bytes(padded[j] ^ NPK_KEY[j] for j in range(256))
        table += struct.pack('<II', data_offset + len(blobs), len(blob)) + enc
        blobs += blob
    digest_input = bytes(table[: (len(table) // 17) * 17])
    digest = hashlib.sha256(digest_input).digest()
    return bytes(table) + digest + bytes(blobs)


def _elfamplify_img_specs() -> dict[str, dict[int, object]]:
    return {
        'sprite/live/event/kor/2022/0707_elfamplify/0618_elfampify.img': {
            0: _patch_elfampify_main_bg,
            2: _patch_elfampify_lock_image,
            7: _patch_elfampify_complete_image,
        },
        'sprite/live/event/kor/2022/0707_elfamplify/0618_elfampify_cal.img': {
            0: _patch_elfampify_cal_0,
            1: _patch_elfampify_cal_1,
            2: lambda im: _patch_complete_badge(im, '已完成', 15),
            3: lambda im: _patch_complete_badge(im, '已全部完成！', 18),
            4: lambda im: _patch_goto_button(im, disabled=False),
            5: lambda im: _patch_goto_button(im, disabled=False),
            6: lambda im: _patch_goto_button(im, disabled=False),
            7: lambda im: _patch_goto_button(im, disabled=True),
        },
        'sprite/live/event/kor/2022/0707_elfamplify/0618_elfampify_ui_ani.img': {
            10: lambda im: _patch_result_banner(im, '强化成功！', (255, 246, 178), (118, 240, 255)),
            11: lambda im: _patch_result_banner(im, '强化失败！', (255, 224, 178), (255, 118, 56)),
        },
    }


def _forgeofsouls_img_specs() -> dict[str, dict[int, object]]:
    return {
        'sprite/interface2/event/20200709_forgeofsouls/20200709_forgeofsouls_calendar.img': {
            0: patch_forge_cal_0,
            1: patch_forge_cal_1,
        },
        'sprite/interface2/event/20200709_forgeofsouls/20200709_forgeofsouls.img': {
            0: patch_forge_main_0,
            2: patch_forge_main_2,
        },
    }


def _fit_img_member_exact_size(
    kz: int,
    ver: int,
    frames: list[dict],
    target_size: int,
    patched_images: dict[int, Image.Image] | None = None,
) -> bytes:
    """Losslessly encode IMG v2 into exact `target_size` bytes so NPK member offsets/sizes stay identical.

    Preserves each frame's native pixel format (0x0E/0x0F/0x10) and compresses losslessly
    with zlib level 9. Zeroes RGB only on fully transparent (alpha==0) pixels if extra slack
    is needed, then recompresses untouched comp==6 frames at level 9. Never applies lossy
    color quantization that causes mosaic/banding artifacts.
    """
    blob = _encode_img_v2(kz, ver, frames)
    if len(blob) > target_size and patched_images:
        for idx, im in sorted(patched_images.items(), key=lambda kv: kv[1].width * kv[1].height, reverse=True):
            arr = np.asarray(im.convert('RGBA')).copy()
            zero_alpha = arr[:, :, 3] == 0
            if np.any(zero_alpha):
                arr[zero_alpha] = 0
                cand = _pil_to_frame(frames[idx], Image.fromarray(arr, 'RGBA'), level=9, preserve_fmt=True)
                if cand['sz'] < frames[idx]['sz']:
                    frames[idx] = cand
                    blob = _encode_img_v2(kz, ver, frames)
                    if len(blob) <= target_size:
                        break
    if len(blob) > target_size:
        order = sorted(
            (i for i, f in enumerate(frames) if f.get('fmt') != 0x11 and f.get('comp') == 6),
            key=lambda i: len(frames[i]['data']),
            reverse=True,
        )
        for i in order:
            raw = zlib.decompress(frames[i]['data'])
            recomp = zlib.compress(raw, level=9)
            if len(recomp) < len(frames[i]['data']):
                frames[i] = dict(frames[i], data=recomp, sz=len(recomp))
                blob = _encode_img_v2(kz, ver, frames)
                if len(blob) <= target_size:
                    break
    if len(blob) > target_size:
        try:
            import zopfli.zlib as zopfli_zlib
        except ImportError:
            zopfli_zlib = None
        if zopfli_zlib is not None:
            order = sorted(
                (i for i, f in enumerate(frames) if f.get('fmt') != 0x11 and f.get('comp') == 6),
                key=lambda i: len(frames[i]['data']),
                reverse=True,
            )
            for i in order:
                raw = zlib.decompress(frames[i]['data'])
                recomp = zopfli_zlib.compress(raw, numiterations=5)
                if len(recomp) < len(frames[i]['data']):
                    frames[i] = dict(frames[i], data=recomp, sz=len(recomp))
                    blob = _encode_img_v2(kz, ver, frames)
                    if len(blob) <= target_size:
                        break
    if len(blob) > target_size:
        raise RuntimeError(f'lossless IMG member exceeds original byte span: {len(blob)} > {target_size}')
    if len(blob) < target_size:
        blob += b'\x00' * (target_size - len(blob))
    return blob


def _patch_npk_in_place(
    src_path: Path,
    specs: dict[str, dict[int, object]],
    expected_count: int,
    preview_dir: Path | None = None,
) -> bytes:
    """Patch localized IMG frames while keeping EVERY NPK member offset/size byte-identical."""
    orig_bytes = src_path.read_bytes()
    if not orig_bytes.startswith(b'NeoplePack_Bill\x00'):
        raise ValueError(f'invalid NPK header: {src_path}')
    count = struct.unpack_from('<I', orig_bytes, 16)[0]
    buf = bytearray(orig_bytes)
    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)

    pos = 20
    patched_count = 0
    seen_spans: set[tuple[int, int]] = set()
    for _ in range(count):
        off, sz = struct.unpack_from('<II', orig_bytes, pos)
        enc = orig_bytes[pos + 8:pos + 264]
        name = bytes(enc[j] ^ NPK_KEY[j] for j in range(256)).split(b'\x00', 1)[0].decode('cp949')
        pos += 264
        low = name.lower()
        frame_patchers = specs.get(low)
        if not frame_patchers:
            continue
        if (off, sz) in seen_spans:
            raise RuntimeError(f'unexpected shared NPK span for {name}: {(off, sz)}')
        seen_spans.add((off, sz))
        img_raw = orig_bytes[off:off + sz]
        kz, ver, frames = _decode_img_v2_frames(img_raw)
        patched_imgs: dict[int, Image.Image] = {}
        for idx, fn in frame_patchers.items():
            pil_in = _frame_to_pil(frames[idx])
            if len(inspect.signature(fn).parameters) == 2:
                im = fn(pil_in, frames)
            else:
                im = fn(pil_in)
            patched_imgs[idx] = im
            frames[idx] = _pil_to_frame(frames[idx], im, level=9, preserve_fmt=True)
            if preview_dir is not None:
                im.save(preview_dir / f'{Path(low).stem}_{idx:02d}.png')
            patched_count += 1
        fitted = _fit_img_member_exact_size(kz, ver, frames, sz, patched_images=patched_imgs)
        buf[off:off + sz] = fitted

    patched = bytes(buf)
    if patched_count != expected_count:
        raise RuntimeError(f'expected {expected_count} patched frames in {src_path.name}, got {patched_count}')
    if len(patched) != len(orig_bytes):
        raise RuntimeError(f'in-place NPK size drift: {len(patched)} != {len(orig_bytes)}')
    if not verify_npk_header_sha256(patched):
        raise RuntimeError('patched NPK failed 32-byte header SHA-256 verification')
    return patched


def patch_elfamplify_npk_in_place(src_path: Path, preview_dir: Path | None = None) -> bytes:
    """Patch all 13 localized Event 500 frames in `sprite_live_event_kor_2022_0707_elfamplify.NPK`."""
    return _patch_npk_in_place(src_path, _elfamplify_img_specs(), expected_count=13, preview_dir=preview_dir)


def patch_forgeofsouls_npk_in_place(src_path: Path, preview_dir: Path | None = None) -> bytes:
    """Patch all 4 localized Event 500 frames in `sprite_interface2_event_20200709_forgeofsouls.NPK`."""
    return _patch_npk_in_place(src_path, _forgeofsouls_img_specs(), expected_count=4, preview_dir=preview_dir)


def patch_elfamplify_npk_bytes(raw: bytes, preview_dir: Path | None = None) -> bytes:
    with tempfile.TemporaryDirectory(prefix='ev500-npk-') as td:
        tmp_src = Path(td) / NPK_NAME
        tmp_src.write_bytes(raw)
        return patch_elfamplify_npk_in_place(tmp_src, preview_dir=preview_dir)


def patch_forgeofsouls_npk_bytes(raw: bytes, preview_dir: Path | None = None) -> bytes:
    with tempfile.TemporaryDirectory(prefix='ev500-forge-npk-') as td:
        tmp_src = Path(td) / FORGE_NPK_NAME
        tmp_src.write_bytes(raw)
        return patch_forgeofsouls_npk_in_place(tmp_src, preview_dir=preview_dir)


def patch_upgrade_and_spec_xui(text: str) -> tuple[str, bool]:
    """Replace literal `Static Text` placeholder on `base_item_name` with Chinese UI string key."""
    pat = re.compile(r'(<CNUIControlText\b[^>]*\bID="STR:base_item_name"[^>]*\bstring=")STR:Static Text(")')
    new_text, n = pat.subn(r'\1STR:&lt;20::branch_of_vandrassil_05&gt;\2', text, count=1)
    if n == 0 and 'STR:&lt;20::branch_of_vandrassil_05&gt;' not in text:
        raise ValueError('failed to locate base_item_name Static Text in upgrade_and_spec.xui')
    ET.fromstring(new_text.rstrip('\x00').lstrip('\ufeff'))
    return new_text, n > 0


def render_uv_str_overlay(patches: dict[str, str]) -> str:
    return '\r\n'.join(f'{k}>{v}' for k, v in sorted(patches.items())) + '\r\n'


def patch_dstr_plain(plain: str) -> tuple[str, int]:
    """Replace the 8 Event 500 strings in decoded UTF-8 dstr.dat text, preserving exact line endings."""
    changed = 0
    lines = plain.splitlines(keepends=True)
    out: list[str] = []
    seen: set[str] = set()
    for line in lines:
        if '>' in line:
            k, rest = line.split('>', 1)
            if k in DSTR_PATCHES:
                eol = '\r\n' if line.endswith('\r\n') else ('\n' if line.endswith('\n') else '')
                new_line = f'{k}>{DSTR_PATCHES[k]}{eol}'
                if new_line != line:
                    changed += 1
                out.append(new_line)
                seen.add(k)
                continue
        out.append(line)
    missing = set(DSTR_PATCHES) - seen
    if missing:
        raise ValueError(f'missing expected dstr.dat keys: {sorted(missing)}')
    return ''.join(out), changed


def _extract_pvf_targets(inner_pvf: Path, out_dir: Path) -> dict[str, bytes]:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', ','.join(PVF_TARGETS),
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect failed: ' + (res.stderr or res.stdout or '')[-500:])
    manifest = json.loads((out_dir / 'exports.json').read_text(encoding='utf-8'))
    out: dict[str, bytes] = {}
    for row in manifest:
        ap = row['entry']['archive_path'] if 'entry' in row else row['archive_path']
        out[ap] = (out_dir / row['raw_file']).read_bytes()
    return out


def apply_all(preview_only: bool = False, npk_only: bool = False) -> dict:
    client_dir = core.pre.client_exe().parent
    npk_path = client_dir / 'ImagePacks2' / NPK_NAME
    forge_npk_path = client_dir / 'ImagePacks2' / FORGE_NPK_NAME
    pvf_path = client_dir / 'Script.pvf'
    dstr_path = client_dir / 'dstr.dat'
    exe_path = client_dir / 'DFO.exe'

    # Always derive both in-place NPKs from clean untouched backups so
    # prior solid-box edits or NpkIndex.etc offset drifts never pollute results.
    clean_npk_src = (BACKUP_DIR / NPK_NAME) if (BACKUP_DIR / NPK_NAME).exists() else npk_path
    orig_npk = clean_npk_src.read_bytes()
    new_npk = patch_elfamplify_npk_in_place(clean_npk_src, preview_dir=PREVIEW_DIR)
    if len(parse_npk(new_npk)) != len(parse_npk(orig_npk)):
        raise RuntimeError('NPK entry count mismatch after in-place patch')

    clean_forge_src = (
        (BACKUP_DIR / FORGE_NPK_NAME) if (BACKUP_DIR / FORGE_NPK_NAME).exists()
        else (FORGE_CLEAN_FALLBACK if FORGE_CLEAN_FALLBACK.exists() else forge_npk_path)
    )
    orig_forge_npk = clean_forge_src.read_bytes()
    new_forge_npk = patch_forgeofsouls_npk_in_place(clean_forge_src, preview_dir=PREVIEW_DIR)
    if len(parse_npk(new_forge_npk)) != len(parse_npk(orig_forge_npk)):
        raise RuntimeError('Forge NPK entry count mismatch after in-place patch')

    if preview_only:
        return {
            'preview_only': True,
            'preview_dir': str(PREVIEW_DIR),
            'npk_before_sha': _sha256(orig_npk),
            'npk_after_sha': _sha256(new_npk),
            'npk_size': len(new_npk),
            'forge_npk_before_sha': _sha256(orig_forge_npk),
            'forge_npk_after_sha': _sha256(new_forge_npk),
            'forge_npk_size': len(new_forge_npk),
        }

    if npk_only:
        if core.client_up():
            raise RuntimeError('DFO.exe is currently running; close game before replacing NPKs')
        BACKUP_DIR.mkdir(parents=True, exist_ok=True)
        if not (BACKUP_DIR / NPK_NAME).exists():
            shutil.copy2(npk_path, BACKUP_DIR / NPK_NAME)
        if not (BACKUP_DIR / FORGE_NPK_NAME).exists():
            src_bak = FORGE_CLEAN_FALLBACK if FORGE_CLEAN_FALLBACK.exists() else forge_npk_path
            shutil.copy2(src_bak, BACKUP_DIR / FORGE_NPK_NAME)
        for target, data in ((npk_path, new_npk), (forge_npk_path, new_forge_npk)):
            tmp_out = target.with_suffix(target.suffix + '.tmp')
            tmp_out.write_bytes(data)
            os.replace(tmp_out, target)
        return {
            'npk_only': True,
            'npk_path': str(npk_path),
            'npk_size': len(new_npk),
            'npk_before_sha': _sha256(orig_npk),
            'npk_after_sha': _sha256(new_npk),
            'forge_npk_path': str(forge_npk_path),
            'forge_npk_size': len(new_forge_npk),
            'forge_npk_before_sha': _sha256(orig_forge_npk),
            'forge_npk_after_sha': _sha256(new_forge_npk),
        }

    if core.client_up():
        raise RuntimeError('DFO.exe is currently running; close game before applying client asset patches')

    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    # Back up originals once (never overwrite first clean backup)
    for src, bname in (
        (npk_path, NPK_NAME),
        (FORGE_CLEAN_FALLBACK if FORGE_CLEAN_FALLBACK.exists() else forge_npk_path, FORGE_NPK_NAME),
        (dstr_path, 'dstr.dat'),
        (pvf_path, 'Script.pvf'),
    ):
        dst = BACKUP_DIR / bname
        if not dst.exists():
            shutil.copy2(src, dst)

    # 2. Patch dstr.dat with round-trip verification
    keys = dstr_ui.key_pair(exe_path)
    orig_dstr = dstr_path.read_bytes()
    plain_dstr = dstr_ui.unpack(orig_dstr, keys).decode('utf-8')
    patched_dstr_txt, dstr_changed = patch_dstr_plain(plain_dstr)
    new_dstr = dstr_ui.pack(patched_dstr_txt.encode('utf-8'), keys)
    if dstr_ui.unpack(new_dstr, keys).decode('utf-8') != patched_dstr_txt:
        raise RuntimeError('dstr.dat round-trip verification failed')

    # 3. Patch Script.pvf (upgrade_and_spec.xui + string/ui.uv.str + event.uv.str + stackable.uv.str)
    fp = lr.pvf_fingerprint(pvf_path)
    is_inner = bool(fp and fp.get('inner'))
    inner_pvf = pvf_path if is_inner else lr.ensure_inner_pvf(pvf_path, fp)
    with tempfile.TemporaryDirectory(prefix='ev500-pvf-') as td:
        tmp = Path(td)
        extracted = _extract_pvf_targets(inner_pvf, tmp / 'before')
        raw_xui = extracted[MAIN_XUI]
        has_bom = raw_xui.startswith(b'\xff\xfe')
        xui_txt = raw_xui.decode('utf-16-le')
        new_xui_txt, xui_changed = patch_upgrade_and_spec_xui(xui_txt)
        new_xui_bytes = (b'\xff\xfe' if has_bom and not new_xui_txt.startswith('\ufeff') else b'') + new_xui_txt.encode('utf-16-le')

        xui_file = tmp / 'upgrade_and_spec.xui'
        xui_file.write_bytes(new_xui_bytes)
        layers = [
            {'path': MAIN_XUI, 'source': str(xui_file), 'mod_id': 'ev500-ui-l10n', 'priority': 0},
        ]
        for idx, (entry, patches) in enumerate((
            (UI_STR_ENTRY, UI_PATCHES),
            (EV_STR_ENTRY, EVENT_PATCHES),
            (STK_STR_ENTRY, STACKABLE_PATCHES),
        ), start=1):
            ov = tmp / f'{idx:02d}-{Path(entry).name}'
            ov.write_text(render_uv_str_overlay(patches), encoding='utf-8', newline='')
            layers.append({'path': entry, 'source': str(ov), 'mod_id': 'ev500-ui-l10n', 'priority': idx})

        plan_file = tmp / 'plan.json'
        plan_file.write_text(json.dumps({'layers': layers}, ensure_ascii=False), encoding='utf-8')
        merged_inner = tmp / 'merged.inner.pvf'
        merger = _ensure_merger_binary()
        env = dict(os.environ)
        env['GOGC'] = '10'
        res = subprocess.run(
            [str(merger), '-source', str(inner_pvf), '-plan', str(plan_file), '-output', str(merged_inner)],
            cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
            creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=600,
        )
        if res.returncode != 0:
            raise RuntimeError('pvfmerge failed: ' + (res.stderr or res.stdout or '')[-600:])

        # Read-back verify every patched entry in merged_inner
        after = _extract_pvf_targets(merged_inner, tmp / 'after')
        after_xui = after[MAIN_XUI].decode('utf-16-le')
        if 'STR:Static Text' in after_xui:
            raise RuntimeError('upgrade_and_spec.xui still contains Static Text after merge')
        for entry, patches in (
            (UI_STR_ENTRY, UI_PATCHES),
            (EV_STR_ENTRY, EVENT_PATCHES),
            (STK_STR_ENTRY, STACKABLE_PATCHES),
        ):
            v_raw = after[entry]
            if not v_raw.endswith(b'\x00\x00\x00\x00') or '\x00' in v_raw[:-4].decode('utf-16-le'):
                raise RuntimeError(f'post-merge UTF-16LE NUL check failed for {entry}')
            txt = v_raw.decode('utf-16-le').lstrip('\ufeff')
            kv = dict(line.split('>', 1) for line in txt.splitlines() if '>' in line)
            for k, want in patches.items():
                if kv.get(k) != want:
                    raise RuntimeError(f'post-merge mismatch in {entry} key {k}: got {kv.get(k)!r}, want {want!r}')

        wrapped_pvf = tmp / 'Script.pvf.new'
        if is_inner:
            core.file_copy(merged_inner, wrapped_pvf)
        else:
            rewrap_inner_to_client_pvf(merged_inner, wrapped_pvf, client_dir)

        # Atomic swaps for NPKs, dstr.dat, and Script.pvf
        for target, src_bytes in ((npk_path, new_npk), (forge_npk_path, new_forge_npk), (dstr_path, new_dstr)):
            tmp_out = target.with_suffix(target.suffix + '.tmp')
            tmp_out.write_bytes(src_bytes)
            os.replace(tmp_out, target)
        tmp_pvf = pvf_path.with_suffix('.pvf.tmp')
        core.file_copy(wrapped_pvf, tmp_pvf)
        os.replace(tmp_pvf, pvf_path)

    # Refresh inner PVF cache so launcher/tools see the new Script.pvf immediately
    new_fp = lr.pvf_fingerprint(pvf_path)
    if new_fp and not new_fp.get('inner'):
        lr.ensure_inner_pvf(pvf_path, new_fp)

    manifest = {
        'npk': {'path': str(npk_path), 'before': _sha256(orig_npk), 'after': _sha256(new_npk)},
        'forge_npk': {'path': str(forge_npk_path), 'before': _sha256(orig_forge_npk), 'after': _sha256(new_forge_npk)},
        'dstr': {'path': str(dstr_path), 'before': _sha256(orig_dstr), 'after': _sha256(new_dstr), 'changed_rows': dstr_changed},
        'pvf': {'path': str(pvf_path), 'after': core.digest(pvf_path), 'xui_changed': xui_changed},
    }
    (BACKUP_DIR / 'applied.json').write_text(json.dumps(manifest, indent=2, ensure_ascii=False), encoding='utf-8')
    return manifest


def main() -> int:
    ap = argparse.ArgumentParser(description='Localize Event 500 (灵魂之铁砧 / ElfAmplify) UI assets')
    ap.add_argument('--preview-only', '--preview', action='store_true', dest='preview_only',
                    help='Only render NPK sprite previews without touching live client files')
    ap.add_argument('--npk-only', action='store_true', help='Rebuild and install only the in-place Event 500 NPKs')
    ap.add_argument('--apply', action='store_true', help='Rebuild and install Event 500 NPKs, dstr.dat, and Script.pvf UI assets')
    args = ap.parse_args()
    result = apply_all(preview_only=args.preview_only, npk_only=args.npk_only)
    print(json.dumps(result, indent=2, ensure_ascii=False))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
