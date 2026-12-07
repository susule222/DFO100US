# -*- coding: utf-8 -*-
r"""In-place Simplified Chinese UI texture localizer for US100's 11 extended event NPKs.

Covers Events:
  - 519 (Present for Mintai)            sprite_live_event_kor_2022_0414_presentformintai.NPK
  - 514 (Valentine & White Day)         sprite_live_event_kor_2022_0210_sweetmachine.NPK
  - 320 (Assault Ready Daily Gift)      sprite_live_event_kor_2021_1223_assaultready.NPK
  - 518 (Himan Stella's New Song)       sprite_live_event_kor_2022_0707_newroadmap.NPK
  - 413 (Newbie Festival Season 5)      sprite_live_event_univ_2022_1108_newbie.NPK
  - 617 (Arcade Legend Online / Bits)   sprite_live_event_kor_2021_1021_legendofbits.NPK
  - 620 (Dalbi's Secret Closet)         sprite_live_event_kor_2021_1216_dalbi.NPK
  - 511 (Hendon Myre Music Festival)    sprite_live_event_kor_2021_0805_festival16.NPK &
                                        sprite_interface2_event_20210805_musicfestival.NPK
  - 599 (Attendance War)                sprite_live_event_kor_2022_0224_attendancewar.NPK
  - 802 (Blitz Pass)                    sprite_interface2_ui_newcharpass.NPK
  - 516 (New Arad Pass)                 sprite_interface2_ui_aradpass.NPK

Uses `fit_frame_in_place` and strict NPK header SHA-256 verification so every
NPK maintains its exact file length, index table, and Neople integrity hash.
"""
from __future__ import annotations

import argparse
from dataclasses import dataclass
import hashlib
import json
from pathlib import Path
import shutil
import struct
import sys
from typing import Callable

from PIL import Image, ImageDraw, ImageFilter
import numpy as np

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / "atelier"), str(HERE)]

import us100_localize_events_ui as eui  # noqa: E402
import us100_ui_atlas as atlas  # noqa: E402

DEFAULT_BACKUP_DIR = ROOT / "runtime" / "ext-event-ui-backup"
DEFAULT_PREVIEW_DIR = ROOT / "runtime" / "ext-event-ui-preview"


def split_img_lenient(data: bytes) -> list[atlas.Frame | int]:
    """Parse Neople v2 IMG frames, tolerating benign trailing padding bytes."""
    if data[:16] != b"Neople Img File\0" or len(data) < 32:
        raise ValueError("not a Neople image")
    table, _, version, count = struct.unpack_from("<4I", data, 16)
    if version != 2 or count > 4096 or table > 36 * count or 32 + table > len(data):
        raise ValueError(f"unsupported v2 image header: ver={version} cnt={count}")
    pos, pixels = 32, 32 + table
    frames: list[atlas.Frame | int] = []
    for i in range(count):
        kind, comp = struct.unpack_from("<II", data, pos)
        if kind == 17:
            frames.append(comp)
            pos += 8
            continue
        if kind not in (14, 15, 16) or pos + 36 > 32 + table:
            raise ValueError(f"frame {i} format: {kind}")
        size, = struct.unpack_from("<I", data, pos + 16)
        if size > len(data) - pixels:
            raise ValueError(f"frame {i} payload truncated")
        frames.append(atlas.Frame(data[pos : pos + 36], data[pixels : pixels + size]))
        pos += 36
        pixels += size
    if pos != 32 + table or pixels > len(data):
        raise ValueError("corrupted image layout")
    return frames


def patch_npk_in_place_ext(
    src_path: Path,
    img_specs: dict[str, dict[int, Callable[[Image.Image], Image.Image]]],
) -> tuple[bytes, list[tuple[str, int, Image.Image]]]:
    """In-place NPK frame patcher supporting both exact and trailing-padded v2 IMGs."""
    orig_bytes = src_path.read_bytes()
    buf = bytearray(orig_bytes)
    rows = atlas.index(src_path)
    spans: list[tuple[int, int]] = []
    preview_items: list[tuple[str, int, Image.Image]] = []
    seen_member_offsets: set[int] = set()

    for img_name, frame_patchers in img_specs.items():
        key = img_name.casefold()
        if key not in rows:
            raise KeyError(f"{img_name} not found in {src_path.name}")
        member_off, member_len = rows[key]
        if member_off in seen_member_offsets:
            continue
        seen_member_offsets.add(member_off)

        raw_img = orig_bytes[member_off : member_off + member_len]
        table_len, = struct.unpack_from("<I", raw_img, 16)
        frames = split_img_lenient(raw_img)
        cursor = member_off + 32 + table_len
        for idx, frame in enumerate(frames):
            if not isinstance(frame, atlas.Frame):
                continue
            start = cursor
            end = start + len(frame.raw)
            cursor = end
            if idx not in frame_patchers:
                continue
            if orig_bytes[start:end] != frame.raw:
                raise AssertionError(f"byte offset mismatch for {img_name} #{idx}")
            fn = frame_patchers[idx]
            orig_im = frame.image().convert("RGBA")
            updated_im = fn(orig_im.copy())
            compact_fn = getattr(fn, "compact_fallback", None)
            compact_cands = compact_fn(orig_im.copy()) if compact_fn else None
            fitted_blob, decoded_im = eui.fit_frame_in_place(frame, updated_im, compact_cands)
            buf[start:end] = fitted_blob
            spans.append((start, end))
            preview_items.append((img_name, idx, decoded_im))
        if cursor > member_off + member_len:
            raise AssertionError(f"IMG overflow for {img_name}")

    if len(buf) != len(orig_bytes):
        raise AssertionError("NPK total length changed")
    pos = 0
    for left, right in sorted(spans):
        if left < pos:
            raise AssertionError("overlapping frame spans")
        if buf[pos:left] != orig_bytes[pos:left]:
            raise AssertionError(f"unexpected byte mutation outside spans at {pos}..{left}")
        pos = right
    if buf[pos:] != orig_bytes[pos:]:
        raise AssertionError(f"unexpected trailing byte mutation at {pos}..")
    result = bytes(buf)
    if not eui.verify_npk_header_sha256(result):
        raise AssertionError(f"NPK header SHA-256 verification failed for {src_path.name}")
    return result, preview_items


# ---------------------------------------------------------------------------
# Compact CJK label & button helpers
# ---------------------------------------------------------------------------

def _transparent_label(
    w: int,
    h: int,
    text: str,
    fill: tuple[int, int, int, int],
    *,
    max_size: int = 12,
    min_size: int = 9,
    stroke_fill: tuple[int, int, int, int] | None = None,
    stroke_width: int = 1,
    align: str = "center",
    bold: bool = True,
) -> Image.Image:
    im = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    eui.draw_fitted_text(
        im,
        (0, 0, w, h),
        text,
        fill=fill,
        stroke_fill=stroke_fill,
        stroke_width=stroke_width if stroke_fill else 0,
        max_size=max_size,
        min_size=min_size,
        align=align,
        bold=bold,
        line_spacing=1,
    )
    return im


def make_label_patcher(
    text: str,
    fill: tuple[int, int, int, int],
    *,
    max_size: int = 12,
    min_size: int = 9,
    stroke_fill: tuple[int, int, int, int] | None = None,
    stroke_width: int = 1,
    align: str = "center",
    bold: bool = True,
) -> Callable[[Image.Image], Image.Image]:
    def _fn(im: Image.Image) -> Image.Image:
        return _transparent_label(
            im.width,
            im.height,
            text,
            fill,
            max_size=max_size,
            min_size=min_size,
            stroke_fill=stroke_fill,
            stroke_width=stroke_width,
            align=align,
            bold=bold,
        )

    def _compact(im: Image.Image) -> list[Image.Image]:
        return [
            eui.draw_compact_button(
                Image.new("RGBA", im.size, (0, 0, 0, 0)),
                text,
                fill,
                bg_mode="clear",
                keep=(0, 0, 0, 0),
                size=s,
            )
            for s in (min_size, 9, 8)
        ]

    _fn.compact_fallback = _compact  # type: ignore[attr-defined]
    return _fn


def make_rects_patcher(
    specs: list[tuple[tuple[int, int, int, int], str, dict]],
) -> Callable[[Image.Image], Image.Image]:
    def _fn(im: Image.Image) -> Image.Image:
        for box, text, kw in specs:
            eui.patch_rect(im, box, text, **kw)
        return im

    def _compact(im: Image.Image) -> list[Image.Image]:
        cands: list[Image.Image] = []
        for sz in (11, 10, 9):
            out = im.copy().convert("RGBA")
            font = eui.load_compact_font(sz)
            for box, text, kw in specs:
                fill = kw.get("fill", (255, 255, 255, 255))
                bg_mode = "clear" if kw.get("bg_mode") == "clear" else "solid"
                eui.fill_sampled_bg(out, box, mode=bg_mode, color=kw.get("bg_color"))
                mask = Image.new("1", out.size, 0)
                d = ImageDraw.Draw(mask)
                x0, y0, x1, y1 = box
                lines = text.split("\n")
                align = kw.get("align", "center")
                line_metrics = []
                for ln in lines:
                    bb = d.textbbox((0, 0), ln, font=font)
                    line_metrics.append((ln, bb[2] - bb[0], bb[3] - bb[1], bb[0], bb[1]))
                spacing = kw.get("line_spacing", 2)
                total_h = sum(m[2] for m in line_metrics) + spacing * max(0, len(lines) - 1)
                cy = y0 + max(0, (y1 - y0 - total_h) // 2)
                for ln, lw, lh, bx, by in line_metrics:
                    if align == "left":
                        tx = x0 + 2 - bx
                    elif align == "right":
                        tx = x1 - 2 - lw - bx
                    else:
                        tx = x0 + (x1 - x0 - lw) // 2 - bx
                    d.text((tx, cy - by), ln, font=font, fill=1)
                    cy += lh + spacing
                out.paste(fill, (0, 0), mask)
            cands.append(out)
        return cands

    _fn.compact_fallback = _compact  # type: ignore[attr-defined]
    return _fn


def fn_group(
    indices: tuple[int, ...] | list[int] | range,
    fn: Callable[[Image.Image], Image.Image],
) -> dict[int, Callable[[Image.Image], Image.Image]]:
    return {idx: fn for idx in indices}


def make_clear_btn(
    text: str,
    fill: tuple[int, int, int, int],
    *,
    bg_mode: str = "solid",
    keep: tuple[int, int, int, int] = (3, 3, 3, 3),
    max_size: int = 13,
    stroke_fill: tuple[int, int, int, int] | None = None,
) -> Callable[[Image.Image], Image.Image]:
    fn = eui.make_button_patcher(
        text,
        fill=fill,
        bg_mode=bg_mode,
        keep_left=keep[0],
        keep_top=keep[1],
        keep_right=keep[2],
        keep_bottom=keep[3],
        max_size=max_size,
        stroke_fill=stroke_fill,
        stroke_width=1 if stroke_fill else 0,
    )
    return fn


def make_bottom_label_patcher(
    text: str,
    *,
    box: tuple[int, int, int, int] | None = None,
    fill: tuple[int, int, int, int] = (255, 255, 255, 255),
    stroke_fill: tuple[int, int, int, int] | None = (20, 20, 20, 255),
    bg_mode: str = "solid",
    max_size: int = 12,
) -> Callable[[Image.Image], Image.Image]:
    def _fn(im: Image.Image) -> Image.Image:
        b = box if box is not None else (0, max(0, im.height - 20), im.width, im.height)
        eui.patch_rect(
            im,
            b,
            text,
            bg_mode=bg_mode,
            fill=fill,
            stroke_fill=stroke_fill,
            stroke_width=1 if stroke_fill else 0,
            max_size=max_size,
            min_size=9,
        )
        return im

    def _compact(im: Image.Image) -> list[Image.Image]:
        out = im.copy()
        b = box if box is not None else (0, max(0, im.height - 20), im.width, im.height)
        x0, y0, x1, y1 = b
        eui.fill_sampled_bg(out, b, mode=bg_mode)
        sub = eui.draw_compact_button(
            Image.new("RGBA", (x1 - x0, y1 - y0), (0, 0, 0, 0)),
            text,
            fill,
            bg_mode="clear",
            keep=(0, 0, 0, 0),
            size=10,
        )
        out.alpha_composite(sub, (x0, y0))
        return [out]

    _fn.compact_fallback = _compact  # type: ignore[attr-defined]
    return _fn


# ---------------------------------------------------------------------------
# Beautification & alignment helpers (texture-preserving, low-entropy fills)
# ---------------------------------------------------------------------------

def _feathered_banner_fill(
    im: Image.Image,
    box: tuple[int, int, int, int],
    *,
    pad_x: int = 16,
    feather_x: int = 12,
    feather_y: int = 3,
) -> None:
    """Inpaint a banner region horizontally from outer margin strips with smooth feathering."""
    arr = np.asarray(im, dtype=np.float32).copy()
    h, w = arr.shape[:2]
    x0, y0, x1, y1 = max(0, box[0]), max(0, box[1]), min(w, box[2]), min(h, box[3])
    if x1 <= x0 or y1 <= y0:
        return
    lx0, lx1 = max(0, x0 - pad_x), max(0, x0 - 2)
    rx0, rx1 = min(w, x1 + 2), min(w, x1 + pad_x)
    bg_rows = np.zeros((y1 - y0, 4), dtype=np.float32)
    for idx, y in enumerate(range(y0, y1)):
        samples = []
        if lx1 > lx0:
            samples.append(arr[y, lx0:lx1])
        if rx1 > rx0:
            samples.append(arr[y, rx0:rx1])
        if samples:
            cat = np.concatenate(samples, axis=0)
            bg_rows[idx] = np.median(cat, axis=0)
        else:
            bg_rows[idx] = arr[y, x0]
    # Gentle vertical smoothing so scanlines stay clean without sharp steps
    if y1 - y0 >= 5:
        sm = bg_rows.copy()
        sm[1:-1] = 0.25 * bg_rows[:-2] + 0.5 * bg_rows[1:-1] + 0.25 * bg_rows[2:]
        sm[2:-2] = 0.25 * sm[1:-3] + 0.5 * sm[2:-2] + 0.25 * sm[3:-1]
        bg_rows = sm
    bw = x1 - x0
    bh = y1 - y0
    wx = np.ones(bw, dtype=np.float32)
    fx = min(feather_x, bw // 4)
    if fx > 0:
        ramp = np.linspace(0.15, 1.0, fx, dtype=np.float32)
        wx[:fx] = ramp
        wx[-fx:] = ramp[::-1]
    wy = np.ones(bh, dtype=np.float32)
    fy = min(feather_y, bh // 4)
    if fy > 0:
        rampy = np.linspace(0.25, 1.0, fy, dtype=np.float32)
        wy[:fy] = rampy
        wy[-fy:] = rampy[::-1]
    alpha = (wy[:, None] * wx[None, :])[:, :, None]
    patch = bg_rows[:, None, :]
    arr[y0:y1, x0:x1, :3] = arr[y0:y1, x0:x1, :3] * (1.0 - alpha) + patch[:, :, :3] * alpha
    arr[y0:y1, x0:x1, 3] = np.maximum(arr[y0:y1, x0:x1, 3], patch[:, :, 3])
    im.paste(Image.fromarray(np.clip(arr, 0, 255).astype(np.uint8), "RGBA"))


def _chamfer_interior_fill(
    im: Image.Image,
    box: tuple[int, int, int, int],
    color: tuple[int, int, int, int],
    chamfer: int = 8,
) -> None:
    """Fill inside an octagonal chamfered frame without overwriting its glowing border."""
    x0, y0, x1, y1 = box
    d = ImageDraw.Draw(im)
    pts = [
        (x0 + chamfer, y0),
        (x1 - chamfer, y0),
        (x1, y0 + chamfer),
        (x1, y1 - chamfer),
        (x1 - chamfer, y1),
        (x0 + chamfer, y1),
        (x0, y1 - chamfer),
        (x0, y0 + chamfer),
    ]
    d.polygon(pts, fill=color)


def _scanline_fill(
    im: Image.Image,
    box: tuple[int, int, int, int],
    sample_xs: slice,
    *,
    feather_x: int = 10,
) -> None:
    """Preserve horizontal scanline texture sampled from `sample_xs` across `box`."""
    arr = np.asarray(im, dtype=np.float32).copy()
    x0, y0, x1, y1 = box
    bw = x1 - x0
    wx = np.ones(bw, dtype=np.float32)
    fx = min(feather_x, bw // 5)
    if fx > 0:
        ramp = np.linspace(0.2, 1.0, fx, dtype=np.float32)
        wx[:fx] = ramp
        wx[-fx:] = ramp[::-1]
    for y in range(y0, y1):
        col = np.median(arr[y, sample_xs], axis=0)
        arr[y, x0:x1, :3] = arr[y, x0:x1, :3] * (1.0 - wx[:, None]) + col[:3] * wx[:, None]
        arr[y, x0:x1, 3] = 255.0
    im.paste(Image.fromarray(np.clip(arr, 0, 255).astype(np.uint8), "RGBA"))


def make_bubble_patcher(
    region: tuple[int, int, int, int],
    text: str,
    *,
    fill: tuple[int, int, int, int] = (230, 238, 224, 255),
    bg_color: tuple[int, int, int, int] = (14, 14, 14, 255),
    max_size: int = 10,
) -> Callable[[Image.Image], Image.Image]:
    """Erase original monochrome text inside a rounded dark speech bubble strictly inside its 1px border."""
    def _interior_mask(im: Image.Image) -> tuple[np.ndarray, tuple[int, int, int, int]]:
        arr = np.asarray(im.convert("RGBA"))
        h, w = arr.shape[:2]
        x0, y0, x1, y1 = max(0, region[0]), max(0, region[1]), min(w, region[2]), min(h, region[3])
        r = arr[:, :, 0].astype(np.int16)
        g = arr[:, :, 1].astype(np.int16)
        b = arr[:, :, 2].astype(np.int16)
        a = arr[:, :, 3]
        mono = (a == 255) & (np.maximum(np.maximum(r, g), b) < 185) & (
            (np.maximum(np.maximum(r, g), b) - np.minimum(np.minimum(r, g), b)) < 24
        )
        scoped = np.zeros_like(mono)
        scoped[y0:y1, x0:x1] = mono[y0:y1, x0:x1]
        # Erode 2px inside opaque dark interior so 1px rounded border & tail remain untouched
        eroded = scoped.copy()
        for _ in range(2):
            p = eroded
            eroded = (
                p
                & np.roll(p, 1, axis=0)
                & np.roll(p, -1, axis=0)
                & np.roll(p, 1, axis=1)
                & np.roll(p, -1, axis=1)
            )
            eroded[0, :] = False
            eroded[-1, :] = False
            eroded[:, 0] = False
            eroded[:, -1] = False
        ys, xs = np.where(eroded)
        if len(xs) == 0:
            return eroded, (x0 + 2, y0 + 2, max(x0 + 6, x1 - 2), max(y0 + 6, y1 - 2))
        return eroded, (int(xs.min()) + 2, int(ys.min()) + 2, int(xs.max()) - 1, int(ys.max()) - 1)

    def _fn(im: Image.Image) -> Image.Image:
        out = im.copy().convert("RGBA")
        mask, safe_box = _interior_mask(out)
        arr = np.asarray(out).copy()
        arr[mask] = bg_color
        out = Image.fromarray(arr, "RGBA")
        txt_layer = Image.new("RGBA", out.size, (0, 0, 0, 0))
        eui.draw_fitted_text(
            txt_layer,
            safe_box,
            text,
            fill=fill,
            max_size=max_size,
            min_size=9,
            align="center",
            bold=False,
            auto_wrap=False,
            line_spacing=2,
        )
        t_arr = np.asarray(txt_layer).copy()
        t_arr[~mask, 3] = 0
        out.alpha_composite(Image.fromarray(t_arr, "RGBA"))
        return out

    def _compact(im: Image.Image) -> list[Image.Image]:
        cands: list[Image.Image] = []
        mask, safe_box = _interior_mask(im)
        for sz in (10, 9):
            out = im.copy().convert("RGBA")
            arr = np.asarray(out).copy()
            arr[mask] = bg_color
            out = Image.fromarray(arr, "RGBA")
            tmask = Image.new("1", out.size, 0)
            d = ImageDraw.Draw(tmask)
            font = eui.load_compact_font(sz)
            lines = text.split("\n")
            x0, y0, x1, y1 = safe_box
            metrics = []
            for ln in lines:
                bb = d.textbbox((0, 0), ln, font=font)
                metrics.append((ln, bb[2] - bb[0], bb[3] - bb[1], bb[0], bb[1]))
            total_h = sum(m[2] for m in metrics) + 2 * max(0, len(lines) - 1)
            cy = y0 + max(0, (y1 - y0 - total_h) // 2)
            for ln, lw, lh, bx, by in metrics:
                tx = x0 + (x1 - x0 - lw) // 2 - bx
                d.text((tx, cy - by), ln, font=font, fill=1)
                cy += lh + 2
            m_arr = np.asarray(tmask) & mask
            o_arr = np.asarray(out).copy()
            o_arr[m_arr] = fill
            cands.append(Image.fromarray(o_arr, "RGBA"))
        return cands

    _fn.compact_fallback = _compact  # type: ignore[attr-defined]
    return _fn


# ---------------------------------------------------------------------------
# Event 519: Present for Mintai
# ---------------------------------------------------------------------------

def _build_519_mintai() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    dark_txt = (72, 46, 28, 255)
    orange_txt = (232, 102, 24, 255)
    muted_txt = (120, 108, 98, 255)
    slots = [
        (7, 16, "上衣"),
        (8, 17, "下装"),
        (9, 18, "流苏"),
        (10, 19, "帽子"),
        (11, 20, "脸部"),
        (12, 21, "护肩"),
        (13, 22, "手镯"),
        (14, 23, "腰部"),
        (15, 24, "捕梦网"),
    ]
    main: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((78, 6, 336, 46), "给敏泰的礼物", {"bg_mode": "edge_h", "fill": (255, 242, 196, 255), "stroke_fill": (182, 74, 48, 255), "stroke_width": 2, "max_size": 26}),
            ((118, 44, 276, 62), "长期开放", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": (118, 36, 26, 255), "max_size": 12}),
            ((24, 62, 382, 93), "暴风雪山的居民正在为敏泰准备圣诞礼物！\n快去帮帮他们一起制作吧！", {"bg_mode": "solid", "bg_color": (236, 226, 217, 255), "fill": (74, 92, 98, 255), "max_size": 11, "line_spacing": 1}),
        ]),
        26: make_label_patcher("制作完成", (110, 246, 86, 255), stroke_fill=(24, 54, 16, 255), max_size=12),
        27: make_label_patcher("制作完成", (110, 246, 86, 255), stroke_fill=(24, 54, 16, 255), max_size=12),
        47: make_label_patcher("制作礼物", (255, 248, 232, 255), stroke_fill=(68, 46, 28, 255), max_size=12),
        48: make_label_patcher("累计制作奖励", (255, 248, 232, 255), stroke_fill=(68, 46, 28, 255), max_size=12),
        49: make_label_patcher("制作答谢礼", (255, 248, 232, 255), stroke_fill=(68, 46, 28, 255), max_size=12),
        50: make_label_patcher("重复制作奖励", (255, 248, 232, 255), stroke_fill=(68, 46, 28, 255), max_size=12),
        **fn_group(
            [61, 62, 63],
            make_clear_btn("放入", (255, 255, 255, 255), keep=(3, 3, 3, 3), max_size=12, stroke_fill=(16, 90, 96, 255)),
        ),
        64: make_clear_btn("放入", (220, 220, 220, 255), keep=(3, 3, 3, 3), max_size=12, stroke_fill=(70, 70, 70, 255)),
        79: make_label_patcher("敏泰", (32, 112, 164, 255), max_size=11, align="left"),
        80: make_label_patcher("布万加", (32, 112, 164, 255), max_size=11, align="left"),
        81: make_label_patcher("拉宾休尔", (32, 112, 164, 255), max_size=11, align="left"),
        82: make_label_patcher("马拉加", (32, 112, 164, 255), max_size=11, align="left"),
        83: make_label_patcher("拉里", (32, 112, 164, 255), max_size=11, align="left"),
        84: make_label_patcher("巴尔雷娜", (32, 112, 164, 255), max_size=11, align="left"),
        85: make_label_patcher("里诺", (32, 112, 164, 255), max_size=11, align="left"),
        86: make_label_patcher("奥尔卡", (32, 112, 164, 255), max_size=11, align="left"),
        87: make_label_patcher("敏泰", (32, 112, 164, 255), max_size=11, align="left"),
    }
    for norm_idx, act_idx, lbl in slots:
        main[norm_idx] = make_label_patcher(lbl, dark_txt, max_size=11, min_size=9)
        main[act_idx] = make_label_patcher(lbl, orange_txt, max_size=11, min_size=9)
    main[25] = make_label_patcher("捕梦网", muted_txt, max_size=11, min_size=9)

    cal: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((12, 6, 256, 42), "给敏泰的礼物", {"bg_mode": "edge_h", "fill": (255, 242, 196, 255), "stroke_fill": (182, 74, 48, 255), "stroke_width": 2, "max_size": 22}),
            ((58, 44, 206, 64), "长期开放", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": (118, 36, 26, 255), "max_size": 11}),
            ((14, 92, 174, 198), "大家正准备送给敏泰一套新衣！\n你能来搭把手吗？\n在推荐地下城击败怪物收集材料\n一起制作温暖礼物吧！", {"bg_mode": "solid", "bg_color": (244, 240, 232, 255), "fill": (74, 52, 34, 255), "max_size": 11, "auto_wrap": True}),
            ((52, 224, 214, 244), "主要奖励", {"bg_mode": "solid", "bg_color": (122, 42, 38, 255), "fill": (255, 224, 164, 255), "max_size": 12}),
        ]),
        **fn_group(
            [1, 2, 3],
            make_clear_btn("前往制作礼物", (255, 255, 255, 255), keep=(6, 4, 6, 4), max_size=13, stroke_fill=(14, 90, 96, 255)),
        ),
        4: make_clear_btn("前往制作礼物", (220, 220, 220, 255), keep=(6, 4, 6, 4), max_size=13, stroke_fill=(70, 70, 70, 255)),
    }
    return {
        "sprite/live/event/kor/2022/0414_presentformintai/0414_presentformintai.img": main,
        "sprite/live/event/kor/2022/0414_presentformintai/0414_presentformintai_calender.img": cal,
    }


# ---------------------------------------------------------------------------
# Event 514: Valentine & White Day (Sweet Machine)
# ---------------------------------------------------------------------------

def _build_514_valentine() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    main_patch: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((62, 6, 488, 52), "甜蜜惊喜糖果机", {"bg_mode": "edge_h", "fill": (255, 232, 212, 255), "stroke_fill": (82, 34, 24, 255), "stroke_width": 2, "max_size": 28}),
            ((192, 57, 352, 77), "长期开放", {"bg_mode": "solid", "fill": (255, 226, 200, 255), "max_size": 12}),
            ((272, 96, 524, 120), "巧克力礼盒一览", {"bg_mode": "solid", "fill": (255, 210, 142, 255), "max_size": 15}),
            ((264, 169, 474, 190), "今日剩余可获取礼物次数", {"bg_mode": "solid", "fill": (236, 196, 152, 255), "max_size": 11, "align": "left"}),
            ((264, 191, 474, 214), "距离下次获得还需通关", {"bg_mode": "solid", "fill": (236, 196, 152, 255), "max_size": 11, "align": "left"}),
            ((268, 215, 528, 234), "每日最多可获取 5 次礼物", {"bg_mode": "solid", "fill": (200, 166, 134, 255), "max_size": 11}),
            ((272, 252, 524, 276), "限定表情一览", {"bg_mode": "solid", "fill": (255, 210, 142, 255), "max_size": 15}),
            ((268, 279, 415, 297), "当前礼物点数", {"bg_mode": "solid", "fill": (255, 204, 134, 255), "max_size": 12, "align": "right"}),
            ((268, 299, 528, 315), "每领取 1 次礼物可获得 1 点礼物点数", {"bg_mode": "solid", "fill": (200, 166, 134, 255), "max_size": 11}),
            ((6, 437, 144, 458), "可抽取礼物次数", {"bg_mode": "row_lr", "fill": (255, 208, 148, 255), "max_size": 12, "align": "right"}),
        ]),
        **fn_group(
            [4, 5, 6],
            make_clear_btn("抽取 1 次", (255, 255, 255, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(136, 38, 48, 255)),
        ),
        7: make_clear_btn("抽取 1 次", (225, 225, 225, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(70, 70, 70, 255)),
        **fn_group(
            [8, 9, 10],
            make_clear_btn("抽取 5 次", (255, 255, 255, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(136, 38, 48, 255)),
        ),
        11: make_clear_btn("抽取 5 次", (225, 225, 225, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(70, 70, 70, 255)),
        **fn_group(
            [12, 13, 14],
            make_clear_btn("确定", (255, 255, 255, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(130, 82, 10, 255)),
        ),
        15: make_clear_btn("确定", (225, 225, 225, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(70, 70, 70, 255)),
        16: make_clear_btn("今日礼物已全部领取！", (255, 198, 94, 255), keep=(6, 4, 6, 4), max_size=14, stroke_fill=(64, 30, 12, 255)),
        20: make_bottom_label_patcher("领取", box=(2, 57, 64, 78), fill=(72, 42, 12, 255), stroke_fill=None, max_size=12),
        21: make_bottom_label_patcher("已获得", box=(2, 57, 64, 78), fill=(255, 210, 210, 255), stroke_fill=(60, 18, 20, 255), max_size=11),
        22: make_rects_patcher([((206, 172, 342, 190), "获得结果", {"bg_mode": "solid", "fill": (255, 232, 192, 255), "max_size": 13})]),
        24: make_bottom_label_patcher("领取", box=(2, 57, 64, 78), fill=(72, 42, 12, 255), stroke_fill=None, max_size=12),
        26: make_bottom_label_patcher("6 积分", box=(2, 57, 64, 78), fill=(240, 240, 240, 255), stroke_fill=(40, 40, 40, 255), max_size=11),
        35: make_rects_patcher([
            ((14, 96, 242, 124), "查看可抽取的巧克力奖励清单！", {"bg_mode": "solid", "fill": (64, 42, 20, 255), "max_size": 11}),
            ((14, 166, 242, 224), "每通关2次推荐地下城可获1次礼物！\n每日最多获得5次！", {"bg_mode": "solid", "fill": (64, 42, 20, 255), "max_size": 11, "auto_wrap": True}),
            ((14, 250, 242, 294), "累计每获得6个礼物即可\n兑换1个限定表情！", {"bg_mode": "solid", "fill": (64, 42, 20, 255), "max_size": 11}),
            ((14, 412, 242, 438), "可自由选择抽取 1 次或 5 次！", {"bg_mode": "solid", "fill": (64, 42, 20, 255), "max_size": 11}),
        ]),
        36: make_bottom_label_patcher("6 积分", box=(2, 57, 64, 78), fill=(255, 240, 210, 255), stroke_fill=(64, 34, 16, 255), max_size=11),
    }
    cal_patch: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((8, 4, 288, 42), "甜蜜惊喜糖果机", {"bg_mode": "edge_h", "fill": (255, 232, 212, 255), "stroke_fill": (82, 34, 24, 255), "stroke_width": 2, "max_size": 23}),
            ((92, 51, 222, 70), "长期开放", {"bg_mode": "solid", "fill": (255, 214, 188, 255), "max_size": 11}),
            ((20, 88, 278, 116), "快来品尝甜蜜好礼吧！", {"bg_mode": "solid", "bg_color": (232, 46, 108, 255), "fill": (255, 246, 230, 255), "max_size": 13}),
            ((12, 123, 134, 144), "1. 8种巧克力", {"bg_mode": "solid", "fill": (255, 236, 204, 255), "max_size": 11}),
            ((138, 123, 286, 144), "2. 8种表情礼盒", {"bg_mode": "solid", "fill": (255, 236, 204, 255), "max_size": 11}),
            ((14, 236, 294, 300), "通关推荐地下城即可赢取礼物！\n还有情人节限定表情礼盒等你兑换！", {"bg_mode": "edge_v", "fill": (255, 224, 206, 255), "max_size": 11}),
        ]),
        **fn_group(
            [1, 2, 3],
            make_clear_btn("前往领取礼物", (255, 255, 255, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(136, 38, 48, 255)),
        ),
        4: make_clear_btn("前往领取礼物", (225, 225, 225, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(70, 70, 70, 255)),
    }
    return {
        "sprite/live/event/kor/2022/0210_sweetmachine/0210_sweetmachine.img": main_patch,
        "sprite/live/event/kor/2022/0210_sweetmachine/0210_sweetmachine_calendar.img": cal_patch,
        "sprite/live/event/kor/2022/0210_sweetmachine/0303_sweetmachine.img": main_patch,
        "sprite/live/event/kor/2022/0210_sweetmachine/0303_sweetmachine_calendar.img": cal_patch,
    }


# ---------------------------------------------------------------------------
# Event 320: Assault Ready Daily Gift
# ---------------------------------------------------------------------------

def _build_320_assault() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    def _patch_f0(im: Image.Image) -> Image.Image:
        out = im.copy().convert("RGBA")
        # 1. Title canopy (preserve cyber grid edges smoothly)
        _feathered_banner_fill(out, (8, 4, 274, 48), pad_x=10, feather_x=14, feather_y=4)
        eui.draw_fitted_text(
            out, (10, 6, 272, 46), "合金战士起航准备",
            fill=(248, 254, 255, 255), stroke_fill=(26, 20, 68, 255), stroke_width=2,
            max_size=24, min_size=14, align="center", bold=True,
        )
        # 2. Sub-date strip
        _feathered_banner_fill(out, (16, 49, 266, 74), pad_x=10, feather_x=14, feather_y=2)
        eui.draw_fitted_text(
            out, (20, 50, 262, 73), "长期开放",
            fill=(178, 232, 240, 255), stroke_fill=(10, 24, 34, 255), stroke_width=1,
            max_size=12, min_size=9, align="center", bold=True,
        )
        # 3. Chamfered cyber speech box (preserve cyan octagonal border & bottom arrow)
        _chamfer_interior_fill(out, (82, 97, 200, 134), (24, 65, 74, 255), chamfer=8)
        eui.draw_fitted_text(
            out, (84, 98, 198, 132), "合金战士准备就绪\nStand by",
            fill=(212, 244, 248, 255), max_size=12, min_size=9, align="center", bold=True, line_spacing=2,
        )
        # 4. Bottom terminal (preserve horizontal scanlines & green hacker code above/below)
        _scanline_fill(out, (64, 254, 266, 311), slice(266, 274), feather_x=10)
        eui.draw_fitted_text(
            out, (70, 255, 264, 309), "赛丽亚旅馆出现的神秘机械！\n每日 06:00 前往 AT-SO Walker\n即可领取特别启动补给！",
            fill=(198, 248, 238, 255), max_size=12, min_size=9, align="left", bold=True, line_spacing=3,
        )
        return out

    def _make_assault_btn(fill: tuple[int, int, int, int], arrow_fill: tuple[int, int, int, int], stroke_fill: tuple[int, int, int, int]) -> Callable[[Image.Image], Image.Image]:
        def _btn(im: Image.Image) -> Image.Image:
            out = im.copy().convert("RGBA")
            box = (8, 4, out.width - 8, out.height - 4)
            eui.fill_sampled_bg(out, box, mode="solid")
            # Center text slightly left of drawn vector chevron arrow
            tbox = (10, 4, out.width - 24, out.height - 4)
            eui.draw_fitted_text(
                out, tbox, "前往 AT-SO Walker",
                fill=fill, stroke_fill=stroke_fill, stroke_width=1,
                max_size=13, min_size=10, align="center", bold=True,
            )
            ax = out.width - 26
            ay = out.height // 2
            pts = [(ax, ay - 5), (ax + 4, ay - 5), (ax + 8, ay), (ax + 4, ay + 5), (ax, ay + 5)]
            ImageDraw.Draw(out).polygon(pts, fill=arrow_fill, outline=stroke_fill)
            return out

        def _compact(im: Image.Image) -> list[Image.Image]:
            cands: list[Image.Image] = []
            for sz in (11, 10):
                out = eui.draw_compact_button(
                    im, "前往 AT-SO Walker", fill, bg_mode="solid", keep=(8, 4, 22, 4), size=sz
                )
                ax = out.width - 25
                ay = out.height // 2
                pts = [(ax, ay - 5), (ax + 4, ay - 5), (ax + 8, ay), (ax + 4, ay + 5), (ax, ay + 5)]
                ImageDraw.Draw(out).polygon(pts, fill=arrow_fill)
                cands.append(out)
            return cands

        _btn.compact_fallback = _compact  # type: ignore[attr-defined]
        return _btn

    cal = {
        0: _patch_f0,
        **fn_group([1, 2, 3], _make_assault_btn((246, 254, 254, 255), (168, 248, 246, 255), (72, 18, 42, 255))),
        4: _make_assault_btn((214, 214, 214, 255), (190, 190, 190, 255), (65, 65, 65, 255)),
    }
    return {"sprite/live/event/kor/2021/1223_assaultready/1223_assaultready_calendar.img": cal}


# ---------------------------------------------------------------------------
# Event 518: Himan Stella's New Song (New Roadmap)
# ---------------------------------------------------------------------------

def _build_518_himan() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    def _patch_roadmap_f0(im: Image.Image) -> Image.Image:
        out = im.copy().convert("RGBA")
        # Blend title & date strictly left of Himan Stella's hair (x < 284)
        _feathered_banner_fill(out, (62, 4, 282, 46), pad_x=24, feather_x=18, feather_y=4)
        eui.draw_fitted_text(
            out, (66, 5, 278, 44), "新绿之路",
            fill=(230, 255, 194, 255), stroke_fill=(24, 62, 22, 255), stroke_width=2,
            max_size=28, min_size=16, align="center", bold=True,
        )
        _feathered_banner_fill(out, (54, 48, 294, 71), pad_x=18, feather_x=14, feather_y=2)
        eui.draw_fitted_text(
            out, (58, 49, 286, 70), "长期开放",
            fill=(226, 250, 198, 255), stroke_fill=(20, 42, 20, 255), stroke_width=1,
            max_size=11, min_size=9, align="center", bold=True,
        )
        # Centered label inside the dark ornamental vine pill (146..242, 85..104)
        eui.patch_rect(
            out, (150, 86, 240, 103), "持有自然音符",
            bg_mode="solid", bg_color=(18, 31, 25, 255), fill=(236, 250, 216, 255),
            max_size=12, min_size=9, align="center", bold=True,
        )
        return out

    def _patch_cal_f0(im: Image.Image) -> Image.Image:
        out = im.copy().convert("RGBA")
        _feathered_banner_fill(out, (28, 3, 234, 46), pad_x=18, feather_x=16, feather_y=4)
        eui.draw_fitted_text(
            out, (30, 4, 232, 45), "新绿之路",
            fill=(232, 255, 198, 255), stroke_fill=(26, 66, 22, 255), stroke_width=2,
            max_size=24, min_size=14, align="center", bold=True,
        )
        for box, text, kw in [
            ((10, 50, 250, 76), "长期开放", {"bg_mode": "solid", "bg_color": (46, 86, 28, 255), "fill": (222, 248, 196, 255), "max_size": 11}),
            ((12, 80, 250, 148), "冒险家！要一起走上新绿之路吗！？\n在推荐地下城击败最终领主怪物\n即可获得【自然音符】！", {"bg_mode": "solid", "bg_color": (216, 222, 198, 255), "fill": (52, 72, 34, 255), "max_size": 11, "auto_wrap": True}),
            ((46, 158, 214, 184), "希曼·斯特拉商店主要奖励", {"bg_mode": "solid", "bg_color": (24, 44, 34, 255), "fill": (204, 246, 134, 255), "max_size": 11}),
            ((22, 184, 238, 226), "获得的自然音符可在路线图中\n兑换各种丰厚成长奖励！", {"bg_mode": "solid", "bg_color": (24, 44, 34, 255), "fill": (226, 234, 218, 255), "max_size": 11}),
        ]:
            eui.patch_rect(out, box, text, **kw)
        return out

    roadmap: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: _patch_roadmap_f0,
        **fn_group(
            [20, 21, 22],
            make_clear_btn("领取", (255, 255, 255, 255), keep=(3, 3, 3, 3), max_size=12, stroke_fill=(56, 86, 12, 255)),
        ),
        23: make_clear_btn("领取", (215, 215, 215, 255), keep=(3, 3, 3, 3), max_size=12, stroke_fill=(70, 70, 70, 255)),
        31: make_clear_btn("可重复兑换!", (194, 255, 120, 255), keep=(2, 2, 2, 5), max_size=10, stroke_fill=(20, 48, 10, 255)),
        32: make_bubble_patcher((46, 0, 125, 67), "听说世界树正\n逐渐重获生机！", fill=(230, 238, 222, 255)),
        33: make_bubble_patcher((0, 0, 123, 41), "和精灵一起\n走新绿之路！", fill=(230, 238, 222, 255)),
        34: make_bubble_patcher((0, 0, 127, 42), "世界树正在\n重获生机！", fill=(230, 238, 222, 255)),
        35: make_bubble_patcher((0, 0, 107, 42), "走这边？\n还是这边！？", fill=(230, 238, 222, 255)),
        36: make_bubble_patcher((0, 0, 134, 56), "新绿之路真美！\n下次还一起走！", fill=(230, 238, 222, 255)),
    }
    cal: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: _patch_cal_f0,
        **fn_group(
            [1, 2, 3],
            make_clear_btn("查看新绿之路", (255, 255, 255, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(56, 86, 12, 255)),
        ),
        4: make_clear_btn("查看新绿之路", (220, 220, 220, 255), keep=(5, 4, 5, 4), max_size=13, stroke_fill=(70, 70, 70, 255)),
    }
    return {
        "sprite/live/event/kor/2022/0707_newroadmap/0707_roadmap_roadmap.img": roadmap,
        "sprite/live/event/kor/2022/0707_newroadmap/0707_roadmap_calendar.img": cal,
    }


# ---------------------------------------------------------------------------
# Event 413: Newbie Festival (Season 5)
# ---------------------------------------------------------------------------

def _build_413_newbie() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    dark_b = (74, 78, 88, 255)
    hdr_w = (255, 255, 255, 255)
    red_em = (206, 62, 62, 255)
    grn_em = (68, 152, 54, 255)
    main: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((18, 4, 368, 34), "新手狂欢：好友击掌！", {"bg_mode": "edge_h", "fill": (255, 240, 154, 255), "stroke_fill": (28, 52, 98, 255), "stroke_width": 2, "max_size": 20}),
            ((154, 36, 232, 53), "第 5 季", {"bg_mode": "solid", "fill": (255, 255, 255, 255), "max_size": 11}),
        ]),
        1: make_rects_patcher([
            ((86, 4, 288, 22), "活动参与奖励", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((120, 24, 366, 82), "老手冒险家你好！\n与新手冒险家互加好友一起畅玩吧！\n最多可领取3次加好友好礼！", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 11, "align": "left"}),
            ((156, 92, 195, 109), "1名好友", {"bg_mode": "solid", "bg_color": (108, 136, 200, 255), "fill": hdr_w, "max_size": 10}),
            ((232, 92, 274, 109), "2名好友", {"bg_mode": "solid", "bg_color": (108, 136, 200, 255), "fill": hdr_w, "max_size": 10}),
            ((310, 92, 353, 109), "3名好友", {"bg_mode": "solid", "bg_color": (108, 136, 200, 255), "fill": hdr_w, "max_size": 10}),
            ((146, 121, 340, 139), "好友奖励将通过邮件发送。", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 11, "align": "left"}),
            ((86, 154, 288, 174), "好友活跃奖励", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((86, 304, 288, 322), "新手好友列表", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((34, 326, 144, 344), "角色名称", {"bg_mode": "solid", "bg_color": (132, 152, 208, 255), "fill": hdr_w, "max_size": 11}),
            ((208, 326, 324, 344), "在线状态", {"bg_mode": "solid", "bg_color": (132, 152, 208, 255), "fill": hdr_w, "max_size": 11}),
        ]),
        2: make_rects_patcher([
            ((94, 2, 280, 21), "新手任务介绍", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((118, 24, 364, 96), "当前为老手冒险家身份。\n与新手冒险家组队通关指定地下城\n可获【温暖问候】！\n参与升级活动还能获得【萌芽新绿】！", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 11, "align": "left"}),
            ((86, 112, 288, 132), "新手任务材料获取", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((24, 138, 168, 158), "【老手冒险家】", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": (48, 122, 86, 255), "max_size": 11}),
            ((204, 138, 348, 158), "【新手冒险家】", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": (48, 122, 86, 255), "max_size": 11}),
            ((12, 196, 178, 260), "与新手组队通关地下城\n即可获【温暖问候】，\n可在新手商店兑换奖励！", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 10}),
            ((194, 196, 360, 260), "与老手组队通关地下城\n即可获【萌芽新绿】，\n可在新手商店兑换奖励！", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 10}),
            ((86, 276, 288, 296), "新手任务主要奖励", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((24, 304, 168, 322), "温暖问候商店", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": red_em, "max_size": 11}),
            ((204, 304, 348, 322), "萌芽新绿商店", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": grn_em, "max_size": 11}),
            ((20, 386, 352, 414), "前往伙伴招募栏寻找新手冒险家吧！", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 11}),
        ]),
        3: make_rects_patcher([
            ((86, 4, 288, 22), "活动参与奖励", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((120, 24, 366, 78), "新手冒险家你好！\n绑定老手冒险家并一起挑战每周任务，\n即可领取丰厚好友奖励！", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 11, "align": "left"}),
            ((156, 92, 236, 110), "好友奖励", {"bg_mode": "solid", "bg_color": (108, 136, 200, 255), "fill": hdr_w, "max_size": 11}),
            ((146, 121, 340, 139), "好友奖励将通过邮件发送。", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 11, "align": "left"}),
            ((86, 154, 288, 174), "每周任务列表", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((86, 304, 288, 322), "绑定老手冒险家", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((34, 326, 144, 344), "角色名称", {"bg_mode": "solid", "bg_color": (132, 152, 208, 255), "fill": hdr_w, "max_size": 11}),
            ((208, 326, 324, 344), "在线状态", {"bg_mode": "solid", "bg_color": (132, 152, 208, 255), "fill": hdr_w, "max_size": 11}),
            ((20, 386, 352, 414), "前往伙伴招募栏寻找老手冒险家吧！", {"bg_mode": "solid", "bg_color": (255, 255, 255, 255), "fill": dark_b, "max_size": 11}),
        ]),
        4: make_rects_patcher([
            ((94, 4, 280, 22), "新手任务介绍", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((134, 26, 366, 98), "当前为新手冒险家身份。\n立即与老手及新手伙伴组队冒险吧！\n每次通关指定地下城均可获得\n【温暖问候】与【萌芽新绿】！", {"bg_mode": "solid", "fill": dark_b, "max_size": 11, "align": "left"}),
            ((86, 114, 288, 132), "新手任务奖励", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((24, 142, 168, 160), "【温暖问候】", {"bg_mode": "solid", "fill": red_em, "max_size": 11}),
            ((204, 142, 348, 160), "【萌芽新绿】", {"bg_mode": "solid", "fill": grn_em, "max_size": 11}),
            ((12, 164, 178, 212), "与老手组队通关地下城，\n在【温暖问候】商店兑换好礼！", {"bg_mode": "solid", "fill": dark_b, "max_size": 10}),
            ((194, 164, 360, 212), "与老手组队通关地下城，\n在【萌芽新绿】商店兑换好礼！", {"bg_mode": "solid", "fill": dark_b, "max_size": 10}),
            ((86, 282, 288, 300), "新手每周特别任务", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((24, 398, 348, 418), "对DNF有任何疑问都可以随时向伙伴请教！", {"bg_mode": "solid", "fill": dark_b, "max_size": 11}),
        ]),
        5: make_rects_patcher([
            ((78, 4, 286, 22), "好友活跃奖励", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((28, 108, 336, 142), "接受新手冒险家的好友申请后即可参与。", {"bg_mode": "solid", "fill": dark_b, "max_size": 12}),
        ]),
        6: make_rects_patcher([
            ((78, 4, 286, 22), "新手好友列表", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((28, 108, 336, 142), "可在游戏内组队或社区频道招募新手冒险家。", {"bg_mode": "solid", "fill": dark_b, "max_size": 12}),
        ]),
        7: make_rects_patcher([
            ((78, 4, 286, 22), "每周任务列表", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
            ((28, 108, 336, 142), "绑定老手冒险家后即可进行每周任务。", {"bg_mode": "solid", "fill": dark_b, "max_size": 12}),
        ]),
        8: make_rects_patcher([
            ((78, 4, 286, 22), "绑定老手冒险家", {"bg_mode": "edge_h", "fill": hdr_w, "max_size": 12}),
        ]),
        **fn_group(
            [9, 10, 11],
            make_clear_btn("好友任务", (255, 255, 255, 255), keep=(8, 3, 20, 3), max_size=12, stroke_fill=(28, 56, 86, 255)),
        ),
        **fn_group(
            [12, 13, 14],
            make_clear_btn("新手任务", (255, 255, 255, 255), keep=(8, 3, 20, 3), max_size=12, stroke_fill=(26, 76, 48, 255)),
        ),
        15: make_bottom_label_patcher("已完成", box=(186, 4, 266, 32), fill=(255, 255, 255, 255), stroke_fill=(24, 48, 96, 255), max_size=13),
    }
    cal: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((112, 6, 180, 20), "第 5 季", {"bg_mode": "solid", "fill": hdr_w, "max_size": 10}),
            ((30, 20, 260, 62), "新手狂欢：好友击掌！", {"bg_mode": "edge_h", "fill": (255, 240, 154, 255), "stroke_fill": (28, 52, 98, 255), "stroke_width": 2, "max_size": 21}),
            ((80, 66, 210, 82), "长期开放", {"bg_mode": "solid", "fill": hdr_w, "max_size": 11}),
            ((14, 92, 166, 112), "好友结伴活动", {"bg_mode": "edge_h", "fill": (24, 54, 82, 255), "max_size": 12, "align": "left"}),
            ((12, 118, 198, 232), "快与新手冒险家互加好友！\n每次成为好友均可获\n【活动金绿柱石】奖励，\n新手好友完成周常还将额外获赠！", {"bg_mode": "solid", "fill": dark_b, "max_size": 10, "align": "left", "auto_wrap": True}),
            ((14, 248, 166, 268), "新手组队活动", {"bg_mode": "edge_h", "fill": (20, 66, 44, 255), "max_size": 12, "align": "left"}),
            ((12, 274, 212, 358), "通关指定地下城，老手可获【温暖问候】、\n新手可获【萌芽新绿】！\n参与升级活动也能共同赢取丰厚奖励！", {"bg_mode": "solid", "fill": dark_b, "max_size": 10, "align": "left", "auto_wrap": True}),
        ]),
    }
    return {
        "sprite/live/event/univ/2022/1108_newbie/1108_newbie_evenui.img": main,
        "sprite/live/event/univ/2022/1108_newbie/1108_newbie_calendarui.img": cal,
    }


# ---------------------------------------------------------------------------
# Event 617: Arcade Legend Online (Legend of Bits)
# ---------------------------------------------------------------------------

def _build_617_bits() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    q_color = (28, 44, 128, 255)
    b_fill = (255, 255, 255, 255)
    b_stroke = (16, 16, 24, 255)
    img: dict[int, Callable[[Image.Image], Image.Image]] = {
        138: make_label_patcher("持有材料不足。", q_color, max_size=12, align="center"),
        139: make_label_patcher("是否切换装备？", q_color, max_size=12, align="center"),
        140: make_label_patcher("确认重置吗？", q_color, max_size=12, align="center"),
        141: make_label_patcher("要关闭《像素勇士传说》吗？", q_color, max_size=12, align="center"),
        142: make_label_patcher("派遣自动狩猎？", q_color, max_size=11, min_size=9, align="center"),
        143: make_label_patcher("停止自动狩猎？", q_color, max_size=11, min_size=9, align="center"),
        144: make_label_patcher("返回城镇？", q_color, max_size=11, min_size=9, align="center"),
        145: make_label_patcher("合成该道具？", q_color, max_size=11, min_size=9, align="center"),
        146: make_label_patcher("出售道具？", q_color, max_size=11, min_size=9, align="center"),
        147: make_label_patcher("购买道具？", q_color, max_size=11, min_size=9, align="center"),
        159: make_label_patcher("良好", (110, 232, 82, 255), stroke_fill=(20, 48, 16, 255), max_size=11),
    }
    for idx in (1, 2, 3, 4):
        img[idx] = make_bottom_label_patcher("结局", box=(0, idx == 4 and 54 or (idx == 3 and 52 or 53), 56, 68), fill=b_fill, stroke_fill=b_stroke, bg_mode="clear", max_size=11)
    for idx in (5, 6, 7, 8):
        img[idx] = make_bottom_label_patcher("冒险家", box=(0, 52, 65, 68), fill=b_fill, stroke_fill=b_stroke, bg_mode="clear", max_size=11)
    for idx in (9, 10, 11, 12):
        img[idx] = make_bottom_label_patcher("背包", box=(0, 52, 64, 68), fill=b_fill, stroke_fill=b_stroke, bg_mode="clear", max_size=11)
    for idx in (13, 14, 15, 16):
        img[idx] = make_bottom_label_patcher("自动狩猎", box=(0, 50, 63, 66), fill=b_fill, stroke_fill=b_stroke, bg_mode="clear", max_size=11)
    for idx in (17, 18, 19, 20):
        img[idx] = make_bottom_label_patcher("成就", box=(0, 50, 65, 66), fill=b_fill, stroke_fill=b_stroke, bg_mode="clear", max_size=11)
    for idx in (152, 153, 154):
        c = (158, 224, 246, 255) if idx != 154 else (210, 238, 250, 255)
        img[idx] = make_label_patcher("— 开始 —", c, stroke_fill=(14, 42, 82, 255), max_size=12)
    img[158] = make_rects_patcher([
        ((32, 4, 142, 25), "移动小地图", {"bg_mode": "clear", "fill": (255, 255, 255, 255), "stroke_fill": (24, 24, 28, 255), "stroke_width": 1, "max_size": 12}),
        ((244, 4, 380, 25), "移动角色", {"bg_mode": "clear", "fill": (255, 255, 255, 255), "stroke_fill": (24, 24, 28, 255), "stroke_width": 1, "max_size": 12}),
    ])
    return {"sprite/live/event/kor/2021/1021_legendofbits/legendofbits.img": img}


# ---------------------------------------------------------------------------
# Event 620: Dalbi's Secret Closet
# ---------------------------------------------------------------------------

def _build_620_dalbi() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    evt: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((66, 2, 226, 70), "达尔维的\n秘密衣橱", {"bg_mode": "edge_h", "fill": (48, 14, 92, 255), "stroke_fill": (255, 228, 246, 255), "stroke_width": 2, "max_size": 25, "line_spacing": 2}),
            ((52, 72, 242, 97), "长期开放", {"bg_mode": "solid", "bg_color": (152, 60, 108, 255), "fill": (255, 242, 250, 255), "max_size": 11}),
            ((10, 96, 290, 140), "每周累计游玩DNF满 2 小时，\n即可领取达尔维珍藏的哥特萝莉装扮！", {"bg_mode": "row_lr", "fill": (255, 252, 255, 255), "stroke_fill": (74, 20, 96, 255), "stroke_width": 1, "max_size": 11}),
            ((78, 150, 220, 174), "本周累计在线时间", {"bg_mode": "row_lr", "fill": (255, 232, 250, 255), "max_size": 13}),
            ((70, 204, 228, 229), "达尔维准备的礼物", {"bg_mode": "row_lr", "fill": (255, 236, 174, 255), "max_size": 14}),
            ((48, 344, 244, 368), "可预览全职业装扮外观！", {"bg_mode": "row_lr", "fill": (244, 224, 255, 255), "max_size": 12}),
            ((4, 406, 292, 444), "• 获得的装扮均为无法交易、合成、分解、染色状态。", {"bg_mode": "solid", "bg_color": (28, 28, 30, 255), "fill": (212, 212, 220, 255), "max_size": 11, "auto_wrap": True}),
        ]),
        3: make_rects_patcher([
            ((24, 8, 274, 52), "本周参与已完成！\n每周四 06:00 后可再次参与。", {"bg_mode": "solid", "fill": (255, 238, 186, 255), "max_size": 13, "line_spacing": 3}),
        ]),
        **fn_group(
            [6, 7, 8],
            make_clear_btn("领取", (62, 34, 6, 255), keep=(3, 3, 3, 3), max_size=12),
        ),
        9: make_clear_btn("领取", (76, 76, 82, 255), keep=(3, 3, 3, 3), max_size=12),
        **fn_group(
            [12, 13, 14],
            make_clear_btn("参观达尔维的衣橱", (62, 34, 6, 255), keep=(5, 4, 5, 4), max_size=13),
        ),
        15: make_clear_btn("参观达尔维的衣橱", (76, 76, 82, 255), keep=(5, 4, 5, 4), max_size=13),
        16: make_rects_patcher([
            ((0, 132, 84, 150), "鬼剑士(男)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((84, 132, 174, 150), "鬼剑士(女)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((174, 132, 258, 150), "格斗家(男)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((258, 132, 348, 150), "格斗家(女)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((348, 132, 434, 150), "魔法师(男)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((434, 132, 524, 150), "魔法师(女)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((524, 132, 597, 150), "守护者", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((0, 326, 84, 344), "神枪手(男)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((84, 326, 174, 344), "神枪手(女)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((174, 326, 266, 344), "圣职者(男)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((266, 326, 354, 344), "圣职者(女)", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((354, 326, 442, 344), "魔枪士", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((442, 326, 524, 344), "枪剑士", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((524, 326, 597, 344), "暗夜使者", {"bg_mode": "clear", "fill": (96, 72, 42, 255), "max_size": 11}),
            ((120, 356, 476, 371), "全部职业哥特萝莉装扮外观展示", {"bg_mode": "clear", "fill": (96, 88, 96, 255), "max_size": 11}),
        ]),
    }
    cal: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((60, 4, 212, 72), "达尔维的\n秘密衣橱", {"bg_mode": "edge_h", "fill": (48, 14, 92, 255), "stroke_fill": (255, 228, 246, 255), "stroke_width": 2, "max_size": 24, "line_spacing": 2}),
            ((44, 76, 226, 98), "长期开放", {"bg_mode": "solid", "bg_color": (152, 60, 108, 255), "fill": (255, 242, 250, 255), "max_size": 10}),
            ((8, 114, 266, 156), "每周累计游玩DNF满 2 小时，\n即可获取达尔维珍藏的哥特萝莉装扮！", {"bg_mode": "row_lr", "fill": (255, 252, 255, 255), "stroke_fill": (74, 20, 96, 255), "stroke_width": 1, "max_size": 11}),
            ((12, 174, 206, 294), "希尔斯将达尔维珍藏的装扮礼盒\n精心改制并作为礼物送给冒险家！\n\n每周只需游玩 2 小时（共 5 周），\n即可集齐无期限哥特萝莉装扮\n及灿烂的徽章自选礼盒！", {"bg_mode": "edge_h", "fill": (244, 232, 255, 255), "max_size": 11, "align": "left", "auto_wrap": True}),
        ]),
    }
    return {
        "sprite/live/event/kor/2021/1216_dalbi/1216_weeklyattendance_eventui.img": evt,
        "sprite/live/event/kor/2021/1216_dalbi/1216_weeklyattendance_calendarui.img": cal,
    }


# ---------------------------------------------------------------------------
# Event 511: Hendon Myre Music Festival
# ---------------------------------------------------------------------------

def _build_511_specs(prefix: str, *, music_variant: bool = False) -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    if music_variant:
        evt0_rects = [
            ((154, 4, 512, 34), "~ 赫顿玛尔音乐节 ~", {"bg_mode": "row_lr", "fill": (255, 246, 174, 255), "stroke_fill": (24, 46, 118, 255), "stroke_width": 2, "max_size": 21}),
            ((208, 36, 452, 54), "长期开放", {"bg_mode": "solid", "bg_color": (12, 62, 146, 255), "fill": (240, 248, 255, 255), "max_size": 11}),
            ((54, 274, 474, 310), "通过希曼·斯特拉活动任务获取【音乐节宣传单】。\n持有宣传单与阿拉德NPC对话可提升庆典进度！", {"bg_mode": "solid", "bg_color": (10, 32, 76, 255), "fill": (242, 248, 255, 255), "max_size": 12}),
            ((24, 342, 108, 364), "增益列表", {"bg_mode": "solid", "bg_color": (176, 206, 238, 255), "fill": (22, 46, 88, 255), "max_size": 11}),
            ((112, 344, 155, 362), "当前等级", {"bg_mode": "solid", "bg_color": (218, 234, 248, 255), "fill": (22, 46, 88, 255), "max_size": 10}),
            ((194, 342, 624, 364), "每日可选择1种增益。宣传进度达 75% 时将提升增益等级！", {"bg_mode": "solid", "bg_color": (176, 206, 238, 255), "fill": (34, 56, 98, 255), "max_size": 11, "align": "left"}),
        ]
    else:
        evt0_rects = [
            ((148, 2, 516, 30), "~ 赫顿玛尔音乐节 ~", {"bg_mode": "row_lr", "fill": (255, 246, 174, 255), "stroke_fill": (24, 46, 118, 255), "stroke_width": 2, "max_size": 21}),
            ((258, 31, 404, 50), "长期开放", {"bg_mode": "solid", "bg_color": (12, 62, 146, 255), "fill": (240, 248, 255, 255), "max_size": 11}),
            ((20, 268, 504, 304), "通过希曼·斯特拉活动任务获取【音乐节宣传单】。\n持有宣传单与阿拉德NPC对话可提升庆典进度！", {"bg_mode": "solid", "bg_color": (10, 32, 76, 255), "fill": (242, 248, 255, 255), "max_size": 12}),
            ((18, 334, 65, 354), "增益列表", {"bg_mode": "solid", "bg_color": (176, 206, 238, 255), "fill": (22, 46, 88, 255), "max_size": 11}),
            ((68, 336, 127, 351), "当前等级", {"bg_mode": "solid", "bg_color": (218, 234, 248, 255), "fill": (22, 46, 88, 255), "max_size": 10}),
            ((160, 334, 626, 354), "每日可选择1种增益。宣传进度达 75% 时将提升增益等级！", {"bg_mode": "solid", "bg_color": (176, 206, 238, 255), "fill": (34, 56, 98, 255), "max_size": 11, "align": "left"}),
        ]
    evt: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher(evt0_rects),
        18: make_rects_patcher([
            ((12, 10, 256, 148), "• 每日可选择1种增益，效果全账号生效至次日06:00。\n• 本周已选过的增益无法重复选择，每周四06:00重置。\n• 宣传进度达 75% 以上时，可消耗4张【宣传单】每周使用1次增益返场。", {"bg_mode": "solid", "fill": (22, 44, 82, 255), "max_size": 10, "align": "left", "auto_wrap": True}),
        ]),
        19: make_rects_patcher([
            ((52, 102, 268, 148), "完成希曼·斯特拉活动任务即可改善赫顿玛尔城镇风貌！", {"bg_mode": "solid", "fill": (20, 38, 72, 255), "max_size": 11}),
            ((416, 144, 578, 194), "拖动滚动条可浏览整个赫顿玛尔庆典街道！", {"bg_mode": "solid", "fill": (20, 38, 72, 255), "max_size": 11}),
            ((164, 248, 360, 294), "提升庆典宣传进度，在指定节点可领取丰厚奖励！", {"bg_mode": "solid", "fill": (20, 38, 72, 255), "max_size": 11}),
            ((416, 404, 578, 450), "每日任选1种实用增益助力地下城冒险！", {"bg_mode": "solid", "fill": (20, 38, 72, 255), "max_size": 11}),
        ]),
        21: make_rects_patcher([
            ((2, 1, 90, 16), "庆典筹备进度", {"bg_mode": "edge_h", "fill": (236, 248, 255, 255), "max_size": 11, "align": "left"}),
        ]),
        **fn_group(
            [34, 35, 36],
            make_clear_btn("增益返场", (255, 255, 255, 255), keep=(22, 5, 6, 5), max_size=12, stroke_fill=(14, 54, 112, 255)),
        ),
        37: make_clear_btn("增益返场", (220, 220, 220, 255), keep=(22, 5, 6, 5), max_size=12, stroke_fill=(65, 65, 65, 255)),
    }
    cal: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((6, 2, 274, 32), "~ 赫顿玛尔音乐节 ~", {"bg_mode": "row_lr", "fill": (255, 246, 174, 255), "stroke_fill": (24, 46, 118, 255), "stroke_width": 2, "max_size": 21}),
            ((40, 34, 248, 57), "长期开放", {"bg_mode": "solid", "bg_color": (16, 56, 128, 255), "fill": (242, 248, 255, 255), "max_size": 11}),
            ((6, 58, 282, 100), "完成赛丽亚旅馆希曼·斯特拉的每日任务\n即可获得【音乐节宣传单】！", {"bg_mode": "row_lr", "fill": (242, 248, 255, 255), "max_size": 11}),
            ((102, 108, 264, 146), "持宣传单与阿拉德NPC对话吧！", {"bg_mode": "solid", "bg_color": (236, 240, 248, 255), "fill": (24, 48, 86, 255), "max_size": 11, "auto_wrap": True}),
            ((106, 184, 264, 226), "每达指定宣传进度即可领奖！", {"bg_mode": "solid", "bg_color": (236, 240, 248, 255), "fill": (24, 48, 86, 255), "max_size": 11, "auto_wrap": True}),
            ((10, 240, 278, 282), "活动期间可自由选择实用冒险增益！\n推进庆典筹备进度还能解锁更高阶增益效果！", {"bg_mode": "solid", "bg_color": (132, 174, 224, 255), "fill": (22, 46, 86, 255), "max_size": 11, "auto_wrap": True}),
        ]),
    }
    return {
        f"{prefix}210805_festival16_eventui.img": evt,
        f"{prefix}210805_festival16_calendarui.img": cal,
    }


# ---------------------------------------------------------------------------
# Event 599: Attendance War
# ---------------------------------------------------------------------------

def _build_599_attendance() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    main: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: make_rects_patcher([
            ((40, 2, 268, 68), "倒计时：\n考勤大作战", {"bg_mode": "edge_h", "fill": (255, 246, 200, 255), "stroke_fill": (52, 18, 18, 255), "stroke_width": 2, "max_size": 22, "line_spacing": 2}),
            ((36, 70, 268, 94), "长期开放", {"bg_mode": "row_lr", "fill": (255, 244, 226, 255), "max_size": 12}),
            ((92, 106, 212, 128), "第 8 季", {"bg_mode": "solid", "bg_color": (32, 20, 14, 255), "fill": (222, 208, 198, 255), "max_size": 12}),
            ((88, 156, 214, 180), "每日在线考勤", {"bg_mode": "solid", "bg_color": (36, 18, 18, 255), "fill": (255, 218, 114, 255), "max_size": 15}),
            ((10, 180, 304, 246), "抉择时刻即将到来。\n请每日领取圣职者教团提供的物资支援吧！\n每日累计在线满 30分钟 可领每日礼包，\n累计在线满 60分钟 可领周内特典奖励！", {"bg_mode": "solid", "bg_color": (56, 22, 24, 255), "fill": (244, 224, 210, 255), "max_size": 11, "line_spacing": 2}),
            ((74, 330, 228, 356), "教团支援品信息", {"bg_mode": "solid", "bg_color": (34, 14, 14, 255), "fill": (255, 218, 114, 255), "max_size": 15}),
            ((8, 356, 304, 398), "教团准备了丰厚的支援补给。\n点击【目录】按钮即可查看各礼盒详情。", {"bg_mode": "solid", "bg_color": (34, 14, 14, 255), "fill": (244, 224, 210, 255), "max_size": 11, "line_spacing": 2}),
        ]),
        6: make_label_patcher("在线 30 分钟\n每日特别奖励", (255, 222, 134, 255), stroke_fill=(38, 20, 10, 255), max_size=11),
        7: make_label_patcher("在线 60 分钟\n周内特典奖励", (164, 242, 132, 255), stroke_fill=(20, 42, 14, 255), max_size=11),
        **fn_group(
            [8, 9, 10],
            make_clear_btn("领取", (62, 34, 6, 255), keep=(3, 3, 3, 3), max_size=12),
        ),
        11: make_clear_btn("领取", (76, 76, 82, 255), keep=(3, 3, 3, 3), max_size=12),
        **fn_group(
            [14, 15, 16],
            make_clear_btn("目录", (62, 34, 6, 255), keep=(3, 6, 3, 3), max_size=11),
        ),
        17: make_clear_btn("目录", (76, 76, 82, 255), keep=(3, 6, 3, 3), max_size=11),
    }
    return {"sprite/live/event/kor/2022/0224_attendancewar/0224_attendancewar.img": main}


# ---------------------------------------------------------------------------
# Event 802: Blitz Pass
# ---------------------------------------------------------------------------

def _build_802_blitz() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    p2: dict[int, Callable[[Image.Image], Image.Image]] = {}
    for idx in (11, 42, 47):
        p2[idx] = make_label_patcher("已完成", (236, 178, 92, 255), stroke_fill=(30, 18, 8, 255), max_size=11)
    p2[19] = make_rects_patcher([
        ((4, 34, 38, 128), "免费\n奖励", {"bg_mode": "solid", "fill": (212, 208, 198, 255), "max_size": 11}),
        ((4, 182, 38, 254), "通行证", {"bg_mode": "solid", "fill": (182, 232, 246, 255), "max_size": 11}),
    ])
    for idx in (33, 52):
        p2[idx] = make_rects_patcher([
            ((6, 2, 40, 18), "等级", {"bg_mode": "solid", "fill": (222, 198, 146, 255), "max_size": 11}),
            ((52, 2, 252, 18), "任务（完成次数）", {"bg_mode": "solid", "fill": (222, 198, 146, 255), "max_size": 11}),
            ((258, 2, 336, 18), "免费", {"bg_mode": "solid", "fill": (222, 198, 146, 255), "max_size": 11}),
            ((342, 2, 420, 18), "通行证", {"bg_mode": "solid", "fill": (164, 236, 236, 255), "max_size": 11}),
        ])
    for idx, body_txt in (
        (27, "已成功指定通行证角色！\n点击界面右下角活动图标即可领取专属奖励！"),
        (48, "已成功指定通行证角色！\n点击界面右下角活动图标即可领取专属奖励！"),
        (32, "已成功指定通行证角色！\n解锁通行证即可获得额外豪华奖励！"),
        (51, "已成功指定通行证角色！\n解锁通行证即可获得额外豪华奖励！"),
    ):
        p2[idx] = make_rects_patcher([
            ((86, 8, 438, 48), "合金战士通行证角色", {"bg_mode": "edge_h", "fill": (255, 214, 118, 255), "stroke_fill": (40, 22, 8, 255), "stroke_width": 2, "max_size": 24}),
            ((190, 48, 335, 65), "长期开放", {"bg_mode": "edge_h", "fill": (198, 224, 255, 255), "max_size": 11}),
            ((40, 194, 485, 246), body_txt, {"bg_mode": "solid", "fill": (255, 196, 108, 255), "max_size": 13, "line_spacing": 3}),
            ((26, 248, 498, 266), "合金战士通行证角色专属福利已激活，快去冒险升级吧！", {"bg_mode": "solid", "fill": (198, 214, 238, 255), "max_size": 11}),
        ])
    for idx in (30, 44, 49):
        p2[idx] = make_label_patcher("合金通行证\n限定装扮", (255, 206, 98, 255), stroke_fill=(32, 18, 6, 255), max_size=12)
    for idx in (31, 45, 50):
        p2[idx] = make_label_patcher("合金通行证\n指定角色", (255, 206, 98, 255), stroke_fill=(32, 18, 6, 255), max_size=12)
    return {"sprite/interface2/ui/newcharpass/newcharacterpass_2.img": p2}


# ---------------------------------------------------------------------------
# Event 516: New Arad Pass
# ---------------------------------------------------------------------------

def _build_516_aradpass() -> dict[str, dict[int, Callable[[Image.Image], Image.Image]]]:
    def _patch_aradpass_f28(im: Image.Image) -> Image.Image:
        out = im.copy().convert("RGBA")
        arr = np.asarray(out).copy()
        dark_bg = (13, 13, 13, 255)
        gold_ln = (88, 73, 54, 255)
        gap_ln = (17, 17, 18, 255)
        # 1. Row 1: erase 4 unused black squares (150..298, 60..99) + vertical divider at 356..361 + English 'Royal Pass Character' (363..565, 3..25)
        arr[60:100, 150:299] = dark_bg
        arr[6:104, 356:362] = dark_bg
        arr[6:26, 363:565] = dark_bg
        # 2. Row 2: copy 4 mini NPC + witch sprites from (193..357, 110..207) -> right side (398..562, 110..207), clear original region
        sprite_crop = arr[110:207, 193:357].copy()
        arr[108:208, 192:362] = dark_bg
        arr[110:207, 398:562] = sprite_crop
        # Smooth horizontal divider continuity across x=356..362 at y=104..107 and y=208..211
        for y, c in ((104, gold_ln), (105, gap_ln), (106, gap_ln), (107, gold_ln), (208, gold_ln), (209, gap_ln), (210, gap_ln), (211, gold_ln)):
            arr[y, 354:364] = c
        out = Image.fromarray(arr, "RGBA")
        # Crisp right-side section label in Row 1 clear of PassReward0..3 (482..541) and RetakeReward (459..559, 80..104)
        eui.draw_fitted_text(
            out, (404, 24, 476, 42), "皇家奖励",
            fill=(241, 218, 97, 255), max_size=12, min_size=10, align="right", bold=True,
        )
        return out

    def _aradpass_f28_compact(im: Image.Image) -> list[Image.Image]:
        return [_patch_aradpass_f28(im)]

    _patch_aradpass_f28.compact_fallback = _aradpass_f28_compact  # type: ignore[attr-defined]

    ap: dict[int, Callable[[Image.Image], Image.Image]] = {
        14: make_bottom_label_patcher("皇家", box=(6, 1, 60, 16), fill=(246, 224, 134, 255), stroke_fill=(36, 26, 6, 255), bg_mode="clear", max_size=11),
        15: make_bottom_label_patcher("皇家", box=(6, 1, 60, 16), fill=(255, 236, 144, 255), stroke_fill=(36, 26, 6, 255), bg_mode="clear", max_size=11),
        16: make_label_patcher("已完成", (236, 178, 92, 255), stroke_fill=(30, 18, 8, 255), max_size=11),
        27: make_rects_patcher([
            ((4, 34, 38, 128), "免费\n奖励", {"bg_mode": "solid", "fill": (212, 208, 198, 255), "max_size": 11}),
            ((4, 182, 38, 254), "进阶", {"bg_mode": "solid", "fill": (182, 232, 246, 255), "max_size": 11}),
        ]),
        28: _patch_aradpass_f28,
        36: make_rects_patcher([
            ((64, 10, 462, 48), "阿拉德皇家通行证角色", {"bg_mode": "edge_h", "fill": (255, 218, 124, 255), "stroke_fill": (40, 22, 8, 255), "stroke_width": 2, "max_size": 23}),
            ((186, 56, 338, 76), "长期开放", {"bg_mode": "edge_h", "fill": (198, 224, 255, 255), "max_size": 11}),
            ((68, 78, 458, 104), "皇家通行证专属奖励已解锁！", {"bg_mode": "edge_h", "fill": (255, 224, 134, 255), "max_size": 14}),
            ((86, 154, 438, 178), "点击右下角领取按钮即可领取专属奖励。", {"bg_mode": "solid", "bg_color": (16, 16, 16, 255), "fill": (255, 198, 98, 255), "max_size": 12}),
            ((80, 186, 444, 220), "皇家通行证角色专属特权！千万别忘记领取奖励！", {"bg_mode": "solid", "bg_color": (20, 26, 32, 255), "fill": (196, 212, 232, 255), "max_size": 11}),
        ]),
        37: make_rects_patcher([
            ((40, 2, 274, 22), "~ 更多超值好礼等你解锁！ ~", {"bg_mode": "edge_h", "fill": (255, 255, 255, 255), "max_size": 13}),
            ((34, 22, 280, 50), "购买赛季通行证", {"bg_mode": "edge_h", "fill": (246, 198, 88, 255), "max_size": 17}),
            ((25, 55, 108, 84), "奖励未免太多了吧？", {"bg_mode": "solid", "bg_color": (242, 229, 198, 255), "fill": (52, 34, 18, 255), "max_size": 10, "auto_wrap": True}),
            ((122, 60, 190, 80), "我也想要！", {"bg_mode": "solid", "bg_color": (242, 229, 198, 255), "fill": (52, 34, 18, 255), "max_size": 10}),
            ((224, 57, 270, 81), "算我一个！", {"bg_mode": "solid", "bg_color": (242, 229, 198, 255), "fill": (52, 34, 18, 255), "max_size": 10}),
            ((12, 132, 300, 174), "升级进阶或皇家通行证后即可领取以下全部等级奖励。", {"bg_mode": "solid", "bg_color": (16, 12, 10, 255), "fill": (244, 226, 188, 255), "max_size": 10}),
            ((120, 176, 192, 196), "进阶奖励", {"bg_mode": "solid", "bg_color": (16, 14, 14, 255), "fill": (176, 228, 255, 255), "max_size": 11}),
            ((116, 310, 196, 336), "皇家奖励", {"bg_mode": "solid", "bg_color": (16, 14, 14, 255), "fill": (255, 224, 124, 255), "max_size": 11}),
            ((16, 370, 298, 404), "已在当前版本全数开启进阶与皇家通行证特权！", {"bg_mode": "solid", "bg_color": (16, 12, 10, 255), "fill": (244, 226, 188, 255), "max_size": 10}),
        ]),
        38: make_rects_patcher([
            ((40, 2, 274, 22), "~ 更多超值好礼等你解锁！ ~", {"bg_mode": "edge_h", "fill": (255, 255, 255, 255), "max_size": 13}),
            ((34, 22, 280, 50), "购买赛季通行证", {"bg_mode": "edge_h", "fill": (246, 198, 88, 255), "max_size": 17}),
            ((24, 57, 108, 84), "奖励未免太多了吧？", {"bg_mode": "solid", "bg_color": (242, 229, 198, 255), "fill": (52, 34, 18, 255), "max_size": 10, "auto_wrap": True}),
            ((124, 61, 183, 79), "我也想要！", {"bg_mode": "solid", "bg_color": (242, 229, 198, 255), "fill": (52, 34, 18, 255), "max_size": 10}),
            ((224, 57, 270, 81), "算我一个！", {"bg_mode": "solid", "bg_color": (242, 229, 198, 255), "fill": (52, 34, 18, 255), "max_size": 10}),
            ((2, 136, 310, 178), "皇家通行证特权已在服务器直接启用，无需前往商城购买！", {"bg_mode": "solid", "bg_color": (16, 12, 10, 255), "fill": (255, 232, 186, 255), "max_size": 11}),
        ]),
    }
    return {"sprite/interface2/ui/aradpass/aradpass.img": ap}


# ---------------------------------------------------------------------------
# Unified Build / Preview / Install / Rollback
# ---------------------------------------------------------------------------

def build_localization_plan() -> dict[str, dict[str, dict[int, Callable[[Image.Image], Image.Image]]]]:
    return {
        "sprite_live_event_kor_2022_0414_presentformintai.NPK": _build_519_mintai(),
        "sprite_live_event_kor_2022_0210_sweetmachine.NPK": _build_514_valentine(),
        "sprite_live_event_kor_2021_1223_assaultready.NPK": _build_320_assault(),
        "sprite_live_event_kor_2022_0707_newroadmap.NPK": _build_518_himan(),
        "sprite_live_event_univ_2022_1108_newbie.NPK": _build_413_newbie(),
        "sprite_live_event_kor_2021_1021_legendofbits.NPK": _build_617_bits(),
        "sprite_live_event_kor_2021_1216_dalbi.NPK": _build_620_dalbi(),
        "sprite_live_event_kor_2021_0805_festival16.NPK": _build_511_specs("sprite/live/event/kor/2021/0805_festival16/", music_variant=False),
        "sprite_interface2_event_20210805_musicfestival.NPK": _build_511_specs("sprite/interface2/event/20210805_musicfestival/", music_variant=True),
        "sprite_live_event_kor_2022_0224_attendancewar.NPK": _build_599_attendance(),
        "sprite_interface2_ui_newcharpass.NPK": _build_802_blitz(),
        "sprite_interface2_ui_aradpass.NPK": _build_516_aradpass(),
    }


def run_build(
    client_packs: Path = eui.DEFAULT_CLIENT_PACKS,
    preview_dir: Path | None = None,
    install: bool = False,
    backup_dir: Path = DEFAULT_BACKUP_DIR,
) -> dict:
    if install and eui.is_dfo_running():
        raise RuntimeError("检测到 DFO.exe 正在运行，请先关闭客户端再安装 NPK 贴图")

    plan = build_localization_plan()
    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)
    if install:
        backup_dir.mkdir(parents=True, exist_ok=True)

    manifest_path = backup_dir / "manifest.json"
    manifest: dict[str, dict] = {}
    if manifest_path.is_file():
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))

    results = []
    for npk_name, img_specs in plan.items():
        live_npk = client_packs / npk_name
        if not live_npk.is_file():
            raise FileNotFoundError(f"缺少客户端 NPK：{live_npk}")
        src_npk = live_npk
        if install and (backup_dir / npk_name).is_file():
            # Always patch deterministically from backed-up pristine NPK when available
            src_npk = backup_dir / npk_name
        elif install:
            orig_bytes = live_npk.read_bytes()
            (backup_dir / npk_name).write_bytes(orig_bytes)
            manifest[npk_name] = {
                "live": str(live_npk),
                "orig_sha256": hashlib.sha256(orig_bytes).hexdigest(),
                "size": len(orig_bytes),
            }

        patched_bytes, preview_items = patch_npk_in_place_ext(src_npk, img_specs)
        if not eui.verify_npk_header_sha256(patched_bytes):
            raise AssertionError(f"header SHA-256 verification failed: {npk_name}")

        if preview_dir is not None:
            for img_name, idx, im in preview_items:
                leaf = img_name.rsplit("/", 1)[-1].replace(".img", "")
                im.save(preview_dir / f"{npk_name.replace('.NPK','')}__{leaf}__f{idx}.png")

        if install:
            tmp_path = live_npk.with_suffix(".NPK.tmp")
            tmp_path.write_bytes(patched_bytes)
            shutil.move(str(tmp_path), str(live_npk))
            if not eui.verify_npk_header_sha256(live_npk.read_bytes()):
                raise AssertionError(f"post-install verify failed: {npk_name}")

        results.append({
            "npk": npk_name,
            "frames_patched": len(preview_items),
            "bytes": len(patched_bytes),
            "sha256": hashlib.sha256(patched_bytes).hexdigest(),
            "installed": install,
        })

    if install:
        manifest_path.write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding="utf-8")

    return {"status": "installed" if install else "preview_only", "packs": results}


def rollback_all(backup_dir: Path = DEFAULT_BACKUP_DIR) -> dict:
    if eui.is_dfo_running():
        raise RuntimeError("检测到 DFO.exe 正在运行，请先关闭客户端再回滚 NPK")
    manifest_path = backup_dir / "manifest.json"
    if not manifest_path.is_file():
        raise FileNotFoundError(f"未找到备份清单：{manifest_path}")
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    restored = []
    for npk_name, info in manifest.items():
        bak = backup_dir / npk_name
        live = Path(info["live"])
        data = bak.read_bytes()
        if hashlib.sha256(data).hexdigest() != info["orig_sha256"]:
            raise RuntimeError(f"备份校验和不匹配：{npk_name}")
        live.write_bytes(data)
        restored.append(npk_name)
    return {"status": "rolled_back", "packs": restored}


def main():
    ap = argparse.ArgumentParser(description="Localize 11 extended event NPK textures into Simplified Chinese")
    ap.add_argument("--preview-dir", type=Path, default=None, help="Export rendered frames to this folder")
    ap.add_argument("--install", action="store_true", help="Install localized NPKs into client ImagePacks2")
    ap.add_argument("--rollback", action="store_true", help="Restore backed-up original NPKs")
    args = ap.parse_args()
    if args.rollback:
        res = rollback_all()
    else:
        res = run_build(preview_dir=args.preview_dir, install=args.install)
    print(json.dumps(res, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
