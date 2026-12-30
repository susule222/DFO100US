# -*- coding: utf-8 -*-
"""Restore & align Arad Pass Season 11 `通行券角色` (`PassCharTab`) UI.

Root causes fixed:
1. `live/event/kor/2022/1103_newaradpass/aradpass.xui` (`PassCharTab`) uses the
   Season 7-11 layout (left column = Royal Pass Character; right column = 3
   stacked feature panels), whereas `sprite_interface2_ui_aradpass.NPK`
   (`aradpass.img` frame 28) still contained an older Season 1-6 / localized
   background (3 boxes on left + Royal Pass Character on right), causing severe
   collisions between controls and pre-baked sprites/borders.
2. Reconstructs `aradpass.img` frame 28 (`572x316`) using authentic dark stone
   texture, native gold borders, clean item slot frames, left pedestal lighting,
   and the feathered 4-adventurers/Sirocco illustration from the clean original
   backup NPK, while preserving `NpkIndex.etc` offsets/sizes and all other frames
   (including Mission Tab Red X frames 44 & 45).
3. Precision-aligns `PassCharTab` controls and widens `PassChar` tab button in
   `Script.pvf` (`live/event/kor/2022/1103_newaradpass/aradpass.xui`).
"""
from __future__ import annotations

import argparse
import hashlib
import json
import math
import os
import re
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

TOOLS_DIR = Path(__file__).resolve().parent
ROOT = TOOLS_DIR.parent
sys.path[:0] = [str(TOOLS_DIR / 'atelier'), str(TOOLS_DIR)]

import core  # noqa: E402
import fix_aradpass_mission_redx as redx  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402
from sprites import KEY  # noqa: E402

STOCK_NPK_NAME = redx.STOCK_NPK_NAME
STOCK_IMG_KEY = redx.STOCK_IMG_KEY
ARADPASS_XUI_ENTRY = redx.ARADPASS_XUI_ENTRY
ORIG_BACKUP_NPK = ROOT / 'runtime' / 'ext-event-ui-backup' / STOCK_NPK_NAME

BACKUP_DIR = ROOT / 'runtime' / 'aradpass-passchar-backup'
STAGE_DIR = ROOT / 'runtime' / 'aradpass-passchar-stage'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'

FRAME_W = 572
FRAME_H = 316
PASSCHAR_FRAME_INDEX = 28
MISSION_COMPLETE_FRAME_INDEX = 46
MISSION_COMPLETE_W = 552
MISSION_COMPLETE_H = 34
DAILY_ACTIVATE_FRAME_INDEX = 47
DAILY_ACTIVATE_W = 38
DAILY_ACTIVATE_H = 38
MIN_PASSCHAR_FRAME_COUNT = 48

# Native Season 11 color palette sampled from orig_aradpass_frame_28.png
BEZEL_DARK = (8, 8, 9, 255)
INNER_BEVEL = (6, 6, 7, 255)
GOLD_BORDER = (90, 75, 56, 255)
SUBCARD_BORDER = (62, 52, 39, 255)
SUBCARD_FILL = (9, 9, 10, 255)
SLOT_BORDER = (76, 61, 39, 255)
SLOT_FILL = (7, 7, 8, 255)


def load_orig_frame28_rgba(orig_npk_path: Path = ORIG_BACKUP_NPK) -> bytes:
    """Decode original clean `aradpass.img` frame 28 (572x316 RGBA) from backup NPK."""
    if not orig_npk_path.is_file():
        raise FileNotFoundError(f'缺少原始备份 NPK：{orig_npk_path}')
    members = redx.npk_index(orig_npk_path)
    key = STOCK_IMG_KEY.casefold()
    if key not in members:
        raise ValueError(f'{STOCK_IMG_KEY} 缺失于 {orig_npk_path}')
    off, sz = members[key]
    with orig_npk_path.open('rb') as fp:
        fp.seek(off)
        raw_img = fp.read(sz)
    frames = redx.parse_img_v2_lenient(raw_img)
    w, h, rgba = redx.decode_frame_rgba(frames[PASSCHAR_FRAME_INDEX])
    if (w, h) != (FRAME_W, FRAME_H):
        raise ValueError(f'原始 frame 28 尺寸异常：{w}x{h} != {FRAME_W}x{FRAME_H}')
    return rgba


def _tile_stone_texture(tile: Image.Image, w: int, h: int) -> Image.Image:
    """Mirror-tile clean dark stone swatch smoothly across (w, h) without harsh seams."""
    tw, th = tile.size
    m_x = Image.new('RGBA', (tw * 2, th))
    m_x.paste(tile, (0, 0))
    m_x.paste(tile.transpose(Image.FLIP_LEFT_RIGHT), (tw, 0))
    m_xy = Image.new('RGBA', (tw * 2, th * 2))
    m_xy.paste(m_x, (0, 0))
    m_xy.paste(m_x.transpose(Image.FLIP_TOP_BOTTOM), (0, th))

    canvas = Image.new('RGBA', (w, h))
    mw, mh = m_xy.size
    for y in range(0, h, mh):
        for x in range(0, w, mw):
            canvas.paste(m_xy, (x, y))
    return canvas


def _draw_bordered_panel(draw: ImageDraw.ImageDraw, x0: int, y0: int, x1: int, y1: int, *, border=GOLD_BORDER, inner_bevel=INNER_BEVEL) -> None:
    """Draw 1px antique-gold panel frame with an optional 1px dark inner bevel."""
    draw.rectangle([x0, y0, x1, y1], outline=border)
    if inner_bevel is not None and (x1 - x0) >= 4 and (y1 - y0) >= 4:
        draw.rectangle([x0 + 1, y0 + 1, x1 - 1, y1 - 1], outline=inner_bevel)


def _draw_pedestal_glow(canvas: Image.Image, cx: int, cy: int) -> None:
    """Blend a subtle Season 11 floor spotlight & faint ellipse rim under CharPreviewPos."""
    px = canvas.load()
    rx, ry = 60.0, 16.0
    x_min = max(5, int(cx - rx - 2))
    x_max = min(193, int(cx + rx + 2))
    y_min = max(37, int(cy - ry - 2))
    y_max = min(310, int(cy + ry + 2))
    for y in range(y_min, y_max + 1):
        dy = (y - cy) / ry
        for x in range(x_min, x_max + 1):
            dx = (x - cx) / rx
            d2 = dx * dx + dy * dy
            if d2 >= 1.0:
                continue
            r, g, b, a = px[x, y]
            # Soft center radial glow
            falloff = (1.0 - d2) ** 1.8
            add_r = 22.0 * falloff
            add_g = 24.0 * falloff
            add_b = 34.0 * falloff
            # Faint outer elliptical rim around d ~ 0.80..0.90
            d = math.sqrt(d2)
            rim_dist = abs(d - 0.82) / 0.10
            if rim_dist < 1.0:
                rim = (1.0 - rim_dist * rim_dist) * 0.55
                add_r += 32.0 * rim
                add_g += 28.0 * rim
                add_b += 24.0 * rim
            px[x, y] = (
                min(255, int(r + add_r)),
                min(255, int(g + add_g)),
                min(255, int(b + add_b)),
                a,
            )


def _feather_illustration(crop_im: Image.Image, margin: int = 10) -> Image.Image:
    """Apply smooth edge alpha feathering and suppress pure background noise for clean blending."""
    w, h = crop_im.size
    out = crop_im.convert('RGBA')
    px = out.load()
    for y in range(h):
        wy = min(1.0, min(y, h - 1 - y) / float(margin))
        for x in range(w):
            wx = min(1.0, min(x, w - 1 - x) / float(margin))
            w_edge = wx * wy
            r, g, b, _ = px[x, y]
            # Fade near-black edges out smoothly while keeping darker floor rock inside intact
            alpha = int(255 * (w_edge ** 0.85))
            px[x, y] = (r, g, b, alpha)
    return out


def build_season11_passchar_frame28(orig_f28_rgba: bytes, w: int = FRAME_W, h: int = FRAME_H) -> Image.Image:
    """Construct clean Season 11 `PassCharTab` background matching `live/.../aradpass.xui`."""
    if len(orig_f28_rgba) != w * h * 4:
        raise ValueError(f'输入 frame 28 像素长度异常：{len(orig_f28_rgba)}')
    orig_im = Image.frombytes('RGBA', (w, h), orig_f28_rgba)

    # 1. Tile authentic dark stone texture from clean right column of orig_f28
    stone_swatch = orig_im.crop((365, 30, 564, 308))
    canvas = _tile_stone_texture(stone_swatch, w, h)
    draw = ImageDraw.Draw(canvas)

    # 2. Outer 3px bezel & 2px inter-panel separators
    draw.rectangle([0, 0, w - 1, 2], fill=BEZEL_DARK)
    draw.rectangle([0, h - 3, w - 1, h - 1], fill=BEZEL_DARK)
    draw.rectangle([0, 0, 2, h - 1], fill=BEZEL_DARK)
    draw.rectangle([w - 3, 0, w - 1, h - 1], fill=BEZEL_DARK)
    draw.rectangle([196, 3, 197, 312], fill=BEZEL_DARK)
    draw.rectangle([198, 112, 568, 113], fill=BEZEL_DARK)
    draw.rectangle([198, 218, 568, 219], fill=BEZEL_DARK)

    # 3. Left Column: Royal Pass Character (x=3..195, y=3..312, center x=99)
    _draw_bordered_panel(draw, 3, 3, 195, 312)
    # Subtle slightly warmer/brighter header band (y=4..34) + separator line at y=35
    px = canvas.load()
    for y in range(4, 35):
        for x in range(4, 195):
            r, g, b, a = px[x, y]
            px[x, y] = (min(255, r + 4), min(255, g + 4), min(255, b + 3), a)
    draw.line([4, 35, 194, 35], fill=GOLD_BORDER)
    draw.line([4, 36, 194, 36], fill=INNER_BEVEL)
    _draw_pedestal_glow(canvas, 99, 240)

    # 4. Right Box 1: Rental Exclusive Equipment (x=198..568, y=3..111)
    _draw_bordered_panel(draw, 198, 3, 568, 111)
    draw.rectangle([454, 9, 563, 106], fill=SUBCARD_FILL, outline=SUBCARD_BORDER)
    # Four 30x30 item slot frames around 28x28 PassReward0..3 icons
    for sx, sy in ((481, 14), (512, 14), (481, 44), (512, 44)):
        draw.rectangle([sx, sy, sx + 29, sy + 29], fill=SLOT_FILL, outline=SLOT_BORDER)

    # 5. Right Box 2: Various Game Benefits (x=198..568, y=114..217)
    _draw_bordered_panel(draw, 198, 114, 568, 217)
    illus = _feather_illustration(orig_im.crop((188, 110, 356, 204)), margin=10)
    canvas.alpha_composite(illus, dest=(398, 119))

    # 6. Right Box 3: Royal Pass Daily Gift (x=198..568, y=220..312)
    _draw_bordered_panel(draw, 198, 220, 568, 312)
    draw.rectangle([367, 243, 561, 291], fill=SUBCARD_FILL, outline=SUBCARD_BORDER)
    draw.rectangle([374, 253, 403, 282], fill=SLOT_FILL, outline=SLOT_BORDER)

    return canvas


def build_mission_complete_frame46(w: int = MISSION_COMPLETE_W, h: int = MISSION_COMPLETE_H) -> Image.Image:
    """Build additive (LINEARDODGE) golden highlight pulse for `Notice_MissionComplete.ani` (frame 46)."""
    im = Image.new('RGBA', (w, h), (0, 0, 0, 0))
    px = im.load()
    for y in range(h):
        dy_edge = min(y, h - 1 - y)
        for x in range(w):
            dx_edge = min(x, w - 1 - x)
            d = min(dx_edge, dy_edge)
            if d == 0:
                px[x, y] = (220, 155, 60, 110)
            elif d == 1:
                px[x, y] = (255, 224, 132, 210)
            elif d == 2:
                px[x, y] = (255, 210, 110, 105)
            elif d == 3:
                px[x, y] = (255, 200, 95, 58)
            else:
                px[x, y] = (255, 200, 95, 32)
    return im


def build_daily_activate_frame47(w: int = DAILY_ACTIVATE_W, h: int = DAILY_ACTIVATE_H) -> Image.Image:
    """Build additive (LINEARDODGE) golden border glow for `DailyReward_Activate.ani` (frame 47).

    Placed at offset (-5, -5) relative to 28x28 `royalDailyRewardItem`, so icon spans (5..32, 5..32).
    """
    im = Image.new('RGBA', (w, h), (0, 0, 0, 0))
    px = im.load()
    x0, y0, x1, y1 = 4, 4, w - 5, h - 5  # (4, 4, 33, 33) radiant 1px frame
    for y in range(h):
        for x in range(w):
            if 6 <= x <= w - 7 and 6 <= y <= h - 7:
                continue  # keep 26x26 center interior clear
            if (x in (5, w - 6) and 5 <= y <= h - 6) or (y in (5, h - 6) and 5 <= x <= w - 6):
                px[x, y] = (255, 215, 110, 90)
                continue
            if (x in (x0, x1) and y0 <= y <= y1) or (y in (y0, y1) and x0 <= x <= x1):
                is_corner = (x in (x0, x1)) and (y in (y0, y1))
                px[x, y] = (255, 245, 185, 255) if is_corner else (255, 232, 145, 240)
                continue
            # Outward halo fading cleanly to 0 at 0 and w-1 / h-1
            dx_out = max(x0 - x, 0, x - x1)
            dy_out = max(y0 - y, 0, y - y1)
            dist = math.hypot(dx_out, dy_out)
            if dist <= 0.0 or dist >= 4.0:
                continue
            falloff = ((4.0 - dist) / 4.0) ** 1.7
            alpha = int(165 * falloff)
            if alpha > 0:
                px[x, y] = (245, 185, 80, alpha)
    return im


def _find_stock_img_span(npk_bytes: bytes) -> tuple[int, int]:
    if len(npk_bytes) < 20 or npk_bytes[:16] != b'NeoplePack_Bill\0':
        raise ValueError('invalid NPK header')
    count = struct.unpack_from('<I', npk_bytes, 16)[0]
    for i in range(count):
        pos = 20 + i * 264
        off, sz = struct.unpack_from('<II', npk_bytes, pos)
        enc = npk_bytes[pos + 8:pos + 264]
        name = bytes(enc[j] ^ KEY[j] for j in range(256)).split(b'\x00', 1)[0].decode('latin1')
        if name.casefold() == STOCK_IMG_KEY.casefold():
            return off, sz
    raise ValueError(f'{STOCK_IMG_KEY} missing from {STOCK_NPK_NAME}')


def patch_aradpass_npk_frames(
    npk_bytes: bytes,
    new_f28_rgba: bytes,
    new_f46_rgba: bytes,
    new_f47_rgba: bytes,
) -> tuple[bytes, bool]:
    """Update `aradpass.img` frame 28 and embed frames 46 & 47 in-place inside `sprite_interface2_ui_aradpass.NPK`.

    Preserves exact NPK size, offsets/sizes (`NpkIndex.etc` safe), and frames 0..27, 29..45 (including 44/45).
    """
    if len(new_f28_rgba) != FRAME_W * FRAME_H * 4:
        raise ValueError('new_f28_rgba size mismatch')
    if len(new_f46_rgba) != MISSION_COMPLETE_W * MISSION_COMPLETE_H * 4:
        raise ValueError('new_f46_rgba size mismatch')
    if len(new_f47_rgba) != DAILY_ACTIVATE_W * DAILY_ACTIVATE_H * 4:
        raise ValueError('new_f47_rgba size mismatch')

    off, sz = _find_stock_img_span(npk_bytes)
    orig_img = npk_bytes[off:off + sz]
    frames = redx.parse_img_v2_lenient(orig_img)
    if len(frames) < 46:
        raise ValueError(f'aradpass.img frame count too small (<46): {len(frames)}')

    def _matches(idx: int, want_w: int, want_h: int, want_rgba: bytes) -> bool:
        if len(frames) <= idx or frames[idx]['kind'] == 17:
            return False
        cw, ch, crgba = redx.decode_frame_rgba(frames[idx])
        return (cw, ch) == (want_w, want_h) and crgba == want_rgba

    if (
        len(frames) >= MIN_PASSCHAR_FRAME_COUNT
        and _matches(PASSCHAR_FRAME_INDEX, FRAME_W, FRAME_H, new_f28_rgba)
        and _matches(MISSION_COMPLETE_FRAME_INDEX, MISSION_COMPLETE_W, MISSION_COMPLETE_H, new_f46_rgba)
        and _matches(DAILY_ACTIVATE_FRAME_INDEX, DAILY_ACTIVATE_W, DAILY_ACTIVATE_H, new_f47_rgba)
    ):
        return npk_bytes, False

    if frames[redx.EXP_FRAME_INDEX]['kind'] == 17 or frames[redx.COVER_FRAME_INDEX]['kind'] == 17:
        raise ValueError('Mission Red X 帧 44/45 尚未嵌入或为链接帧')
    want_44 = redx.decode_frame_rgba(frames[redx.EXP_FRAME_INDEX])
    want_45 = redx.decode_frame_rgba(frames[redx.COVER_FRAME_INDEX])

    new_frames = list(frames)
    new_frames[PASSCHAR_FRAME_INDEX] = redx.encode_rgba_frame(new_f28_rgba, FRAME_W, FRAME_H)
    f46_encoded = redx.encode_rgba_frame(new_f46_rgba, MISSION_COMPLETE_W, MISSION_COMPLETE_H)
    f47_encoded = redx.encode_rgba_frame(new_f47_rgba, DAILY_ACTIVATE_W, DAILY_ACTIVATE_H)
    stub = redx.encode_rgba_frame(b'\x00\x00\x00\x00', 1, 1)
    while len(new_frames) < MIN_PASSCHAR_FRAME_COUNT:
        new_frames.append(stub)
    new_frames[MISSION_COMPLETE_FRAME_INDEX] = f46_encoded
    new_frames[DAILY_ACTIVATE_FRAME_INDEX] = f47_encoded

    repacked = redx._repack_img_v2(new_frames, sz)
    out = bytearray(npk_bytes)
    out[off:off + sz] = repacked

    # Round-trip sanity check
    rt = redx.parse_img_v2_lenient(bytes(out[off:off + sz]))
    if len(rt) != len(new_frames):
        raise RuntimeError(f'回读帧数不匹配：{len(rt)} != {len(new_frames)}')
    if redx.decode_frame_rgba(rt[PASSCHAR_FRAME_INDEX]) != (FRAME_W, FRAME_H, new_f28_rgba):
        raise RuntimeError('回读 frame 28 像素不匹配')
    if redx.decode_frame_rgba(rt[MISSION_COMPLETE_FRAME_INDEX]) != (MISSION_COMPLETE_W, MISSION_COMPLETE_H, new_f46_rgba):
        raise RuntimeError('回读 frame 46 像素不匹配')
    if redx.decode_frame_rgba(rt[DAILY_ACTIVATE_FRAME_INDEX]) != (DAILY_ACTIVATE_W, DAILY_ACTIVATE_H, new_f47_rgba):
        raise RuntimeError('回读 frame 47 像素不匹配')
    if redx.decode_frame_rgba(rt[redx.EXP_FRAME_INDEX]) != want_44 or redx.decode_frame_rgba(rt[redx.COVER_FRAME_INDEX]) != want_45:
        raise RuntimeError('回读发现 Mission Red X 帧 44/45 意外改变')
    return bytes(out), True


def patch_aradpass_npk_frame28(
    npk_bytes: bytes,
    new_f28_rgba: bytes,
    new_f46_rgba: bytes | None = None,
    new_f47_rgba: bytes | None = None,
) -> tuple[bytes, bool]:
    """Backwards-compatible wrapper that updates frame 28 plus default/supplied frames 46 & 47."""
    f46 = new_f46_rgba if new_f46_rgba is not None else build_mission_complete_frame46().tobytes()
    f47 = new_f47_rgba if new_f47_rgba is not None else build_daily_activate_frame47().tobytes()
    return patch_aradpass_npk_frames(npk_bytes, new_f28_rgba, f46, f47)


def _set_attr(tag: str, attr: str, value: str) -> str:
    attr_re = re.compile(rf'(\b{re.escape(attr)}=")[^"]*(")')
    if not attr_re.search(tag):
        raise ValueError(f'控件标签缺少属性 {attr}：{tag}')
    return attr_re.sub(rf'\g<1>{value}\g<2>', tag, count=1)


# Updates within PassCharTab matched by unique attribute token inside each opening tag.
PASSCHAR_CONTROL_PATCHES: list[tuple[str, dict[str, str]]] = [
    ('arad_pass_season7_pass_charac_0', {'Size': 'VECTOR:180, 14', 'stringLenth': 'NUM:180'}),
    ('arad_pass_season7_pass_charac_1', {'Size': 'VECTOR:242, 52', 'stringLenth': 'NUM:242'}),
    ('ID="STR:PassCharSel"', {'Pos': 'VECTOR:7, 135', 'Size': 'VECTOR:184, 58', 'stringLenth': 'NUM:184'}),
    ('arad_pass_season7_pass_charac_2', {'Size': 'VECTOR:180, 14', 'stringLenth': 'NUM:180'}),
    ('arad_pass_season7_pass_charac_3', {'Size': 'VECTOR:188, 63', 'stringLenth': 'NUM:188'}),
    ('arad_pass_season7_pass_charac_4', {'Size': 'VECTOR:155, 14', 'stringLenth': 'NUM:155'}),
    ('arad_pass_season7_pass_charac_5', {'Size': 'VECTOR:155, 38', 'stringLenth': 'NUM:155'}),
    ('ID="STR:ReselectChar"', {'Pos': 'VECTOR:17, 274', 'Size': 'VECTOR:164, 24', 'ImageXScale': 'NUM:2.928571'}),
    ('ID="STR:CharPreviewPos"', {'Pos': 'VECTOR:99, 239'}),
    ('ID="STR:BuyRoyalPass"', {'Pos': 'VECTOR:36, 274', 'Size': 'VECTOR:126, 24', 'ImageXScale': 'NUM:2.250000'}),
    ('ID="STR:CharName"', {'Pos': 'VECTOR:7, 47', 'Size': 'VECTOR:184, 14', 'stringLenth': 'NUM:184'}),
    ('ID="STR:JobName"', {'Pos': 'VECTOR:0, 15', 'Size': 'VECTOR:184, 14', 'stringLenth': 'NUM:184'}),
    ('ID="STR:RetakeReward"', {'Pos': 'VECTOR:461, 80', 'Size': 'VECTOR:100, 24'}),
    ('arad_pass_season7_pass_charac_6', {'Pos': 'VECTOR:17, 13', 'Size': 'VECTOR:164, 14', 'stringLenth': 'NUM:164'}),
]

_TAG_OPEN_RE = re.compile(r'<[A-Za-z0-9_]+\b[^>]*?>')


def patch_aradpass_xui_passchar_bytes(raw_xui: bytes) -> tuple[bytes, int]:
    """Align `PassChar` tab width and `PassCharTab` control geometry inside `aradpass.xui`."""
    if raw_xui.startswith(b'\xff\xfe') or raw_xui.startswith(b'\xfe\xff'):
        raise ValueError('aradpass.xui 存在意外 BOM')
    text = raw_xui.decode('utf-16-le')
    changed_count = 0

    # 1. Widen PassChar tab button outside PassCharTab so `通行券角色` doesn't hug edges
    seen_tab = False

    def patch_tab_tag(m: re.Match[str]) -> str:
        nonlocal seen_tab, changed_count
        tag = m.group(0)
        if 'ID="STR:PassChar"' not in tag or not tag.startswith('<CNTab '):
            return tag
        seen_tab = True
        new_tag = _set_attr(tag, 'ButtonSize', 'VECTOR:78, 21')
        if new_tag != tag:
            changed_count += 1
        return new_tag

    patched_text = _TAG_OPEN_RE.sub(patch_tab_tag, text)
    if not seen_tab:
        raise ValueError('aradpass.xui 缺少 ID="STR:PassChar" 页签')

    # 2. Scope child control edits strictly to the PassCharTab block
    start_idx = patched_text.find('<IControl ID="STR:PassCharTab"')
    end_idx = patched_text.find('<IControl ID="STR:MainTab"', start_idx)
    if start_idx < 0 or end_idx <= start_idx:
        raise ValueError('aradpass.xui 无法定位 PassCharTab 区块')

    head = patched_text[:start_idx]
    block = patched_text[start_idx:end_idx]
    tail = patched_text[end_idx:]

    seen_tokens: set[str] = set()

    def patch_child_tag(m: re.Match[str]) -> str:
        nonlocal changed_count
        tag = m.group(0)
        matched = None
        for token, attrs in PASSCHAR_CONTROL_PATCHES:
            if token in tag:
                matched = (token, attrs)
                break
        if matched is None:
            return tag
        token, attrs = matched
        seen_tokens.add(token)
        new_tag = tag
        for k, v in attrs.items():
            new_tag = _set_attr(new_tag, k, v)
        if new_tag != tag:
            changed_count += 1
        return new_tag

    patched_block = _TAG_OPEN_RE.sub(patch_child_tag, block)
    expected_tokens = {t for t, _ in PASSCHAR_CONTROL_PATCHES}
    if seen_tokens != expected_tokens:
        raise ValueError(f'PassCharTab 缺少预期控件：{sorted(expected_tokens - seen_tokens)}')

    final_text = head + patched_block + tail
    has_nul_term = raw_xui.endswith(b'\x00\x00') and '\x00' not in text.rstrip('\x00')
    if changed_count == 0 and has_nul_term:
        return raw_xui, 0
    if changed_count == 0 and not has_nul_term:
        changed_count = 1
    body = final_text.rstrip('\x00') + '\x00'
    return body.encode('utf-16-le'), changed_count


def _additive_composite(base: Image.Image, overlay: Image.Image, dest: tuple[int, int]) -> None:
    """Preview helper approximating LINEARDODGE additive blend at integer coordinates."""
    bx, by = dest
    bp = base.load()
    op = overlay.load()
    bw, bh = base.size
    ow, oh = overlay.size
    for oy in range(oh):
        ty = by + oy
        if not (0 <= ty < bh):
            continue
        for ox in range(ow):
            tx = bx + ox
            if not (0 <= tx < bw):
                continue
            sr, sg, sb, sa = op[ox, oy]
            if sa == 0:
                continue
            br, bg, bb, ba = bp[tx, ty]
            k = sa / 255.0
            bp[tx, ty] = (
                min(255, int(br + sr * k)),
                min(255, int(bg + sg * k)),
                min(255, int(bb + sb * k)),
                ba,
            )


def render_passchar_preview(
    frame28_im: Image.Image,
    out_path: Path,
    xui_text: str | None = None,
    frame47_im: Image.Image | None = None,
) -> None:
    """Render composite overlay wireframe preview of frame 28 + PassCharTab controls + frame 47 glow."""
    vis = frame28_im.convert('RGBA').copy()
    if frame47_im is None:
        frame47_im = build_daily_activate_frame47()
    draw = ImageDraw.Draw(vis)
    try:
        font = ImageFont.truetype(r'C:\Windows\Fonts\msyh.ttc', 12)
        font_sm = ImageFont.truetype(r'C:\Windows\Fonts\msyh.ttc', 10)
    except OSError:
        font = ImageFont.load_default()
        font_sm = font

    boxes = [
        ('PassCharTitle', 17, 13, 164, 14, (255, 190, 60), '皇家通行证角色'),
        ('CharName', 7, 47, 184, 14, (220, 200, 110), '[凯恩] 2'),
        ('JobName', 7, 62, 184, 14, (170, 140, 80), '剑影'),
        ('PassCharSel', 7, 135, 184, 58, (210, 125, 90), ''),
        ('ReselectChar', 17, 274, 164, 24, (90, 175, 255), '重新选择皇家通行证 (1/1)'),
        ('Box1Title', 208, 24, 180, 14, (245, 220, 100), '租用独家装备'),
        ('Box1Desc', 208, 44, 242, 52, (140, 130, 100), '限时称号/装扮/宠物与成长史诗全套！'),
        ('PassReward0', 482, 15, 28, 28, (255, 215, 0), '0'),
        ('PassReward1', 513, 15, 28, 28, (255, 215, 0), '1'),
        ('PassReward2', 482, 45, 28, 28, (255, 215, 0), '2'),
        ('PassReward3', 513, 45, 28, 28, (255, 215, 0), '3'),
        ('RetakeReward', 461, 80, 100, 24, (90, 175, 255), '重新接收 (1/1)'),
        ('Box2Title', 208, 131, 180, 14, (245, 220, 100), '各种游戏福利'),
        ('Box2Desc', 208, 151, 188, 63, (140, 130, 100), '更多指定地下城额外材料奖励！'),
        ('Box3Title', 208, 237, 155, 14, (245, 220, 100), '皇家通行证每日好礼'),
        ('Box3Desc', 208, 259, 155, 38, (140, 130, 100), '每天首次登录可获得的奖励！'),
        ('DailyItem', 375, 254, 28, 28, (100, 240, 120), 'D'),
        ('DailyName', 413, 255, 76, 25, (150, 140, 110), '成长材料自选'),
        ('DailyBtn', 494, 255, 60, 24, (90, 175, 255), '领取'),
    ]
    for name, x, y, w, h, color, sample in boxes:
        draw.rectangle([x, y, x + w - 1, y + h - 1], outline=color)
        if sample:
            f = font if h >= 18 else font_sm
            draw.text((x + 3, y + max(0, (h - 14) // 2)), sample, fill=color, font=f)
    # Blend DailyReward_Activate frame 47 at (-5, -5) around DailyItem (375, 254) -> (370, 249)
    _additive_composite(vis, frame47_im, (370, 249))
    # Crosshair at CharPreviewPos (99, 239)
    draw.ellipse([95, 235, 103, 243], outline=(0, 255, 180))
    draw.line([89, 239, 109, 239], fill=(0, 255, 180))
    draw.line([99, 229, 99, 249], fill=(0, 255, 180))
    out_path.parent.mkdir(parents=True, exist_ok=True)
    vis.save(out_path)


def run_fix(*, apply: bool = False, stage_only: bool = False, preview_path: Path | None = None, clean_frame_path: Path | None = None) -> dict:
    client_dir = core.pre.client_dir()
    if client_dir is None:
        raise FileNotFoundError('未找到 US100 客户端目录')
    packs_dir = client_dir / 'ImagePacks2'
    stock_npk = packs_dir / STOCK_NPK_NAME
    live_pvf = client_dir / 'Script.pvf'
    for req in (stock_npk, live_pvf):
        if not req.is_file():
            raise FileNotFoundError(f'缺少客户端文件：{req}')

    orig_f28_rgba = load_orig_frame28_rgba()
    new_f28_im = build_season11_passchar_frame28(orig_f28_rgba)
    new_f46_im = build_mission_complete_frame46()
    new_f47_im = build_daily_activate_frame47()
    if clean_frame_path is not None:
        clean_frame_path.parent.mkdir(parents=True, exist_ok=True)
        new_f28_im.save(clean_frame_path)
    if preview_path is not None:
        render_passchar_preview(new_f28_im, preview_path, frame47_im=new_f47_im)
        new_f46_im.save(preview_path.with_name(preview_path.stem + '_frame46.png'))
        new_f47_im.save(preview_path.with_name(preview_path.stem + '_frame47.png'))

    orig_npk = stock_npk.read_bytes()
    npk_before_sha = hashlib.sha256(orig_npk).hexdigest()
    new_npk, npk_changed = patch_aradpass_npk_frames(
        orig_npk,
        new_f28_im.tobytes(),
        new_f46_im.tobytes(),
        new_f47_im.tobytes(),
    )

    pvf_before_sha = core.digest(live_pvf)
    fp = lr.pvf_fingerprint(live_pvf)
    is_inner = bool(fp and fp.get('inner'))
    inner_source = live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp)

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        ext = tmp / 'ext'
        ext.mkdir()
        raw_xui = redx._extract_xui(inner_source, ext)
        new_xui, xui_changed = patch_aradpass_xui_passchar_bytes(raw_xui)

        if not npk_changed and xui_changed == 0:
            return {
                'status': 'already_patched',
                'npk_sha256': npk_before_sha,
                'pvf_sha256': pvf_before_sha,
            }
        if not apply and not stage_only:
            return {
                'status': 'needs_patch',
                'npk_changed': npk_changed,
                'xui_controls_changed': xui_changed,
                'npk_sha256': npk_before_sha,
                'pvf_sha256': pvf_before_sha,
            }

        pvf_after_sha = pvf_before_sha
        staged_pvf = STAGE_DIR / 'Script.pvf'
        if xui_changed > 0:
            merger = _ensure_merger_binary()
            xui_ov = tmp / '00-aradpass.xui'
            xui_utf8 = new_xui.decode('utf-16-le').rstrip('\x00').replace('\r\r\n', '\r\n')
            xui_ov.write_bytes(xui_utf8.encode('utf-8'))
            plan_file = tmp / 'plan.json'
            plan_file.write_text(json.dumps({
                'layers': [{'path': ARADPASS_XUI_ENTRY, 'source': str(xui_ov), 'mod_id': 'aradpass-passchar', 'priority': 0}]
            }), encoding='utf-8')
            merged_inner = tmp / 'merged.inner.pvf'
            env = dict(os.environ)
            env['GOGC'] = '10'
            res = subprocess.run(
                [str(merger), '-source', str(inner_source), '-plan', str(plan_file), '-output', str(merged_inner)],
                cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
                creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=600,
            )
            if res.returncode != 0:
                raise RuntimeError('pvfmerge 失败：' + (res.stderr or res.stdout or '')[-800:])

            vdir = tmp / 'verify'
            vdir.mkdir()
            v_xui = redx._extract_xui(merged_inner, vdir)
            if not v_xui.endswith(b'\x00\x00') or '\x00' in v_xui[:-2].decode('utf-16-le'):
                raise RuntimeError('合并后 aradpass.xui UTF-16LE NUL 终止符异常')
            if patch_aradpass_xui_passchar_bytes(v_xui)[1] != 0 or redx.patch_aradpass_xui_bytes(v_xui)[1] != 0:
                raise RuntimeError('合并后 aradpass.xui 回读校验失败')
            if is_inner:
                core.file_copy(merged_inner, staged_pvf)
                pvf_after_sha = core.digest(staged_pvf)
            else:
                pvf_after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

        if npk_changed:
            BACKUP_DIR.mkdir(parents=True, exist_ok=True)
            bak = BACKUP_DIR / f'{stock_npk.name}.{npk_before_sha[:16]}.bak'
            if not bak.exists():
                core.file_copy(stock_npk, bak)
        if xui_changed > 0:
            BACKUP_DIR.mkdir(parents=True, exist_ok=True)
            bak = BACKUP_DIR / f'{live_pvf.name}.{pvf_before_sha[:16]}.bak'
            if not bak.exists():
                core.file_copy(live_pvf, bak)

        if stage_only or core.client_up():
            staged_npk = STAGE_DIR / STOCK_NPK_NAME
            if npk_changed:
                staged_npk.write_bytes(new_npk)
            core.atomic(STAGE_MANIFEST, {
                'target_npk': str(stock_npk),
                'staged_npk': str(staged_npk) if npk_changed else None,
                'target_pvf': str(live_pvf),
                'staged_pvf': str(staged_pvf) if xui_changed > 0 else None,
                'pvf_sha256': pvf_after_sha if xui_changed > 0 else None,
            })
            return {
                'status': 'staged',
                'reason': 'DFO.exe is running' if core.client_up() else 'stage_only',
                'npk_changed': npk_changed,
                'xui_controls_changed': xui_changed,
            }

        npk_after_sha = npk_before_sha
        if npk_changed:
            tmp_npk = stock_npk.with_suffix('.NPK.tmp')
            tmp_npk.write_bytes(new_npk)
            os.replace(tmp_npk, stock_npk)
            npk_after_sha = core.digest(stock_npk)
        if xui_changed > 0:
            core.file_copy(staged_pvf, live_pvf)
            if core.digest(live_pvf) != pvf_after_sha:
                raise RuntimeError('写入 Script.pvf 校验和不匹配')
            staged_pvf.unlink(missing_ok=True)
        STAGE_MANIFEST.unlink(missing_ok=True)
        return {
            'status': 'applied',
            'npk_before_sha256': npk_before_sha,
            'npk_after_sha256': npk_after_sha,
            'pvf_before_sha256': pvf_before_sha,
            'pvf_after_sha256': pvf_after_sha,
            'xui_controls_changed': xui_changed,
        }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description='Restore and align Arad Pass Season 11 PassCharTab UI')
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--apply', action='store_true', help='Apply patch to live NPK and Script.pvf')
    mode.add_argument('--check', action='store_true', help='Check patch status without writing')
    mode.add_argument('--stage-only', action='store_true', help='Build and stage patched files without overwriting live')
    parser.add_argument('--preview', type=Path, help='Optional PNG path for annotated wireframe preview')
    parser.add_argument('--clean-frame', type=Path, help='Optional PNG path for clean reconstructed frame 28')
    args = parser.parse_args(argv)
    res = run_fix(
        apply=args.apply,
        stage_only=args.stage_only,
        preview_path=args.preview,
        clean_frame_path=args.clean_frame,
    )
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
