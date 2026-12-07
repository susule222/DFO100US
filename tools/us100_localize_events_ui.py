"""Localize US100 event/activity UI v2 IMG frames inside ImagePacks2 NPKs into Simplified Chinese.

Usage:
  python tools/us100_localize_events_ui.py --build --preview-dir runtime/event-ui-preview/after
  python tools/us100_localize_events_ui.py --install
  python tools/us100_localize_events_ui.py --rollback
"""
from __future__ import annotations

import argparse
from dataclasses import dataclass
from functools import lru_cache
import hashlib
import json
from pathlib import Path
import shutil
import struct
import subprocess
import sys
from typing import Callable
import zlib

from PIL import Image, ImageDraw, ImageFilter, ImageFont
import numpy as np

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
from us100_quest_act import compress_exact, inflate_exact  # noqa: E402

DEFAULT_CLIENT_PACKS = Path(r"D:\DNF\client\100US\DFO\ImagePacks2")
DEFAULT_BACKUP_DIR = Path("runtime/event-ui-localize-backup")
DEFAULT_BUILD_DIR = Path("runtime/event-ui-localize-build")

FONT_BOLD_CANDIDATES = (
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
    Path(r"C:\Windows\Fonts\simhei.ttf"),
    Path(r"C:\Windows\Fonts\msyh.ttc"),
)
FONT_REG_CANDIDATES = (
    Path(r"C:\Windows\Fonts\msyh.ttc"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
    Path(r"C:\Windows\Fonts\simhei.ttf"),
)
FONT_COMPACT_CANDIDATES = (
    Path(r"C:\Windows\Fonts\simsun.ttc"),
    Path(r"C:\Windows\Fonts\msyh.ttc"),
    Path(r"C:\Windows\Fonts\simhei.ttf"),
)
FONT_SERIF_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Source Han Serif SC Heavy (TrueType).ttf"),
    Path(r"C:\Windows\Fonts\NotoSerifSC-VF.ttf"),
    *FONT_BOLD_CANDIDATES,
)


@lru_cache(maxsize=64)
def load_font(size: int, bold: bool = True, style: str = "sans") -> ImageFont.FreeTypeFont:
    if style == "serif":
        candidates = FONT_SERIF_CANDIDATES
    else:
        candidates = FONT_BOLD_CANDIDATES if bold else FONT_REG_CANDIDATES
    for path in candidates:
        if path.is_file():
            return ImageFont.truetype(str(path), size=max(8, size))
    raise FileNotFoundError("No Simplified Chinese TrueType font found in C:\\Windows\\Fonts")


@lru_cache(maxsize=256)
def _char_is_supported(font_path: str, size: int, ch: str) -> bool:
    font = ImageFont.truetype(font_path, size=size)
    notdef = font.getmask("\ufffe")
    bm = font.getmask(ch)
    if bm.size != notdef.size:
        return True
    return bytes(bm) != bytes(notdef)


def _font_supports_text(font: ImageFont.FreeTypeFont, text: str) -> bool:
    fpath = getattr(font, "path", None)
    if not fpath:
        return True
    notdef = font.getmask("\ufffe")
    notdef_bytes = bytes(notdef)
    for ch in set(text):
        if ch.isspace():
            continue
        bm = font.getmask(ch)
        if bm.size == notdef.size and bytes(bm) == notdef_bytes:
            return False
    return True


@lru_cache(maxsize=32)
def load_compact_font(size: int) -> ImageFont.FreeTypeFont:
    for path in FONT_COMPACT_CANDIDATES:
        if path.is_file():
            return ImageFont.truetype(str(path), size=max(8, size))
    return load_font(size, bold=False)


def encode_pixels_native(im: Image.Image, kind: int) -> bytes:
    """Encode PIL RGBA image into the frame's exact native Neople pixel layout (kind 14/15/16)."""
    rgba = im.convert("RGBA")
    if kind == 16:
        return rgba.tobytes("raw", "BGRA")
    arr = np.asarray(rgba, dtype=np.uint16)
    if kind == 15:
        # ARGB4444
        val = (
            ((arr[:, :, 3] >> 4) << 12)
            | ((arr[:, :, 0] >> 4) << 8)
            | ((arr[:, :, 1] >> 4) << 4)
            | (arr[:, :, 2] >> 4)
        )
        return val.astype("<u2").tobytes()
    if kind == 14:
        # ARGB1555
        val = (
            ((arr[:, :, 3] >= 128).astype(np.uint16) << 15)
            | ((arr[:, :, 0] >> 3) << 10)
            | ((arr[:, :, 1] >> 3) << 5)
            | (arr[:, :, 2] >> 3)
        )
        return val.astype("<u2").tobytes()
    raise ValueError(f"unsupported v2 IMG pixel kind: {kind}")


def draw_compact_button(
    im: Image.Image,
    text: str,
    fill: tuple[int, int, int, int],
    *,
    bg_mode: str = "solid",
    bg_color: tuple[int, int, int, int] | None = None,
    keep: tuple[int, int, int, int] = (4, 4, 4, 4),
    size: int = 12,
) -> Image.Image:
    """Render crisp 1-bit CJK text onto a flat sampled interior so tight zlib slots fit effortlessly."""
    out = im.copy().convert("RGBA")
    kl, kt, kr, kb = keep
    box = (kl, kt, max(kl + 4, out.width - kr), max(kt + 4, out.height - kb))
    fill_sampled_bg(out, box, mode=bg_mode, color=bg_color)
    x0, y0, x1, y1 = box
    font = load_compact_font(size)
    mask = Image.new("1", out.size, 0)
    d = ImageDraw.Draw(mask)
    bb = d.textbbox((0, 0), text, font=font)
    lw, lh = bb[2] - bb[0], bb[3] - bb[1]
    tx = x0 + (x1 - x0 - lw) // 2 - bb[0]
    ty = y0 + (y1 - y0 - lh) // 2 - bb[1]
    d.text((tx, ty), text, font=font, fill=1)
    out.paste(fill, (0, 0), mask)
    return out


def fit_frame_in_place(
    orig_frame: atlas.Frame,
    updated_im: Image.Image,
    compact_candidates: list[Image.Image] | None = None,
) -> tuple[bytes, Image.Image]:
    """Compress `updated_im` into `orig_frame`'s EXACT original byte slot (`len(orig_frame.raw)`),
    preserving 100% of original NPK header, 32-byte SHA-256, NpkIndex.etc offsets, and Frame.meta."""
    kind, comp, w, h, orig_sz, _x, _y, _cw, _ch = struct.unpack("<IIIIIiiII", orig_frame.meta)
    if comp != 6:
        raise ValueError(f"unsupported frame compression {comp} (expected 6/zlib)")
    if (updated_im.width, updated_im.height) != (w, h):
        raise ValueError(f"frame size mismatch: expected {(w, h)}, got {(updated_im.width, updated_im.height)}")
    hdr = orig_frame.raw[:2]
    expected_len = w * h * (4 if kind == 16 else 2)
    orig_rgba = orig_frame.image().convert("RGBA")
    orig_arr = np.asarray(orig_rgba)
    upd_rgba = updated_im.convert("RGBA")
    upd_arr = np.asarray(upd_rgba)
    delta_mask = np.any(orig_arr != upd_arr, axis=2)

    def _try(cand_im: Image.Image) -> tuple[bytes, Image.Image] | None:
        raw = encode_pixels_native(cand_im, kind)
        try:
            blob = compress_exact(raw, orig_sz, hdr)
        except ValueError:
            return None
        if len(blob) != orig_sz or inflate_exact(blob, expected_len) != raw:
            raise AssertionError("in-place zlib slot verification failed")
        return blob, atlas.Frame(orig_frame.meta, blob).image().convert("RGBA")

    # 1. Exact lossless encoding first
    res = _try(upd_rgba)
    if res is not None:
        return res

    # 2. Gentle progressive quantization strictly on changed pixels (preserves untouched art bit-for-bit)
    for step in (4, 8, 16, 24, 32, 48, 64):
        arr = upd_arr.copy()
        arr[delta_mask, :3] = np.minimum(
            255, ((arr[delta_mask, :3].astype(np.int16) + step // 2) // step) * step
        )
        res = _try(Image.fromarray(arr, "RGBA"))
        if res is not None:
            return res

    # 3. Palette quantization (16/8 colors) strictly on changed pixels
    for colors in (16, 8):
        q = upd_rgba.quantize(colors=colors, method=Image.Quantize.FASTOCTREE).convert("RGBA")
        q_arr = np.asarray(q)
        arr = orig_arr.copy()
        arr[delta_mask] = q_arr[delta_mask]
        res = _try(Image.fromarray(arr, "RGBA"))
        if res is not None:
            return res

    # 4. Crisp 1-bit compact button fallback for tight button slots (cleaner than 4-color quantize!)
    if compact_candidates:
        for cand_im in compact_candidates:
            res = _try(cand_im.convert("RGBA"))
            if res is not None:
                return res
            for colors in (16, 8, 4):
                q = cand_im.convert("RGBA").quantize(colors=colors, method=Image.Quantize.FASTOCTREE).convert("RGBA")
                res = _try(q)
                if res is not None:
                    return res

    # 5. Last resort: 4-color quantization on changed pixels
    q = upd_rgba.quantize(colors=4, method=Image.Quantize.FASTOCTREE).convert("RGBA")
    q_arr = np.asarray(q)
    arr = orig_arr.copy()
    arr[delta_mask] = q_arr[delta_mask]
    res = _try(Image.fromarray(arr, "RGBA"))
    if res is not None:
        return res

    best = len(zlib.compress(encode_pixels_native(upd_rgba, kind), 9))
    raise ValueError(f"cannot fit localized frame ({w}x{h}, kind={kind}) in original {orig_sz}-byte slot (min={best})")


def verify_npk_header_sha256(data: bytes) -> bool:
    """Verify Neople NPK 32-byte header SHA-256 located right after the member index table."""
    if len(data) < 20 or data[:16] != b"NeoplePack_Bill\0":
        return False
    count, = struct.unpack_from("<I", data, 16)
    table_end = 20 + 264 * count
    if table_end + 32 > len(data):
        return False
    first_off = min(struct.unpack_from("<I", data, 20 + 264 * i)[0] for i in range(count))
    if first_off - table_end < 32:
        return True  # legacy NPK without 32-byte checksum gap
    hashed_len = (table_end // 17) * 17
    expected = hashlib.sha256(data[:hashed_len]).digest()
    return data[table_end : table_end + 32] == expected


def split_img_lenient(data: bytes) -> tuple[list[atlas.Frame | int], bytes, int]:
    """Parse Neople v2 IMG frames, tolerating trailing padding bytes. Returns `(frames, tail_bytes, table_len)`."""
    if data[:16] != b"Neople Img File\0" or len(data) < 32:
        raise ValueError("not a Neople image")
    table, _, version, count = struct.unpack_from("<4I", data, 16)
    if version != 2 or count > 4096 or table > 36 * count or 32 + table > len(data):
        raise ValueError(f"unsupported v2 image header: ver={version} cnt={count}")
    pos, pixels = 32, 32 + table
    frames: list[atlas.Frame | int] = []
    for i in range(count):
        if pos + 8 > 32 + table:
            raise ValueError(f"frame {i} metadata truncated")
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
    return frames, data[pixels:], table


def _clean_transparent_pixels(im: Image.Image) -> Image.Image:
    """Zero RGB channels on fully transparent pixels so zlib compresses cleanly with zero visual change."""
    rgba = im.convert("RGBA")
    arr = np.asarray(rgba).copy()
    arr[arr[:, :, 3] == 0] = 0
    return Image.fromarray(arr, "RGBA")


def _try_compress_exact_any_hdr(raw: bytes, target_size: int, orig_hdr: bytes) -> bytes | None:
    hdrs = [orig_hdr]
    for alt in (b"\x78\x9c", b"\x78\xda", b"\x78\x01"):
        if alt not in hdrs:
            hdrs.append(alt)
    for hdr in hdrs:
        try:
            blob = compress_exact(raw, target_size, hdr)
            if len(blob) == target_size:
                return blob
        except ValueError:
            continue
    return None


def _repack_slack_into_frames(
    entries: list[dict],
    slack: int,
    *,
    allow_tail_pad: bool = False,
) -> bytes:
    """Absorb `slack` spare bytes into valid comp==6 zlib streams so total body length matches exactly."""
    if slack == 0:
        return b""
    z_indices = [i for i, e in enumerate(entries) if not e.get("is_link") and e["comp"] == 6]
    if not z_indices:
        if allow_tail_pad:
            return b"\x00" * slack
        raise ValueError(f"no zlib frames available to absorb {slack}-byte IMG slack")

    # Ensure raw_px is available lazily
    def _ensure_raw(idx: int) -> bytes:
        e = entries[idx]
        if "raw_px" not in e:
            e["raw_px"] = zlib.decompress(e["blob"])
        return e["raw_px"]

    # Order candidates: last frames first so earlier frames change minimally
    candidates = list(reversed(z_indices))
    if slack >= 2:
        for idx in candidates:
            e = entries[idx]
            raw_px = _ensure_raw(idx)
            padded = _try_compress_exact_any_hdr(raw_px, len(e["blob"]) + slack, e["blob"][:2])
            if padded is not None:
                e["blob"] = padded
                e["repacked"] = True
                return b""

    # If slack == 1 or single-frame padding missed due to deflate fill % 5 == 1,
    # vary zlib level on one frame to hit an exact length or shift slack >= 2 and split across 2 frames.
    for idx in candidates:
        e = entries[idx]
        raw_px = _ensure_raw(idx)
        base_len = len(e["blob"])
        target_len = base_len + slack
        for lvl in (8, 7, 6, 5, 4, 3, 2, 1):
            c = zlib.compress(raw_px, lvl)
            if len(c) == target_len:
                e["blob"] = c
                e["repacked"] = True
                return b""
            diff = target_len - len(c)
            if diff >= 2:
                padded = _try_compress_exact_any_hdr(raw_px, target_len, c[:2])
                if padded is not None:
                    e["blob"] = padded
                    e["repacked"] = True
                    return b""

    if len(candidates) >= 2:
        for ia in candidates:
            ea = entries[ia]
            raw_a = _ensure_raw(ia)
            # First adjust slack by recompressing ia slightly larger/smaller, then pad ib
            for lvl in (9, 6, 4, 2, 1):
                alt_a = zlib.compress(raw_a, lvl)
                rem_slack = slack + len(ea["blob"]) - len(alt_a)
                if rem_slack < 2:
                    continue
                for ib in candidates:
                    if ib == ia:
                        continue
                    eb = entries[ib]
                    raw_b = _ensure_raw(ib)
                    pad_b = _try_compress_exact_any_hdr(raw_b, len(eb["blob"]) + rem_slack, eb["blob"][:2])
                    if pad_b is not None:
                        ea["blob"] = alt_a
                        ea["repacked"] = True
                        eb["blob"] = pad_b
                        eb["repacked"] = True
                        return b""
            # Split slack explicitly (+delta_a on ia, +(slack-delta_a) on ib)
            for delta_a in (2, 3, 4, 5, 7, 8, 9, 10):
                rem = slack - delta_a
                if rem < 2:
                    continue
                pad_a = _try_compress_exact_any_hdr(raw_a, len(ea["blob"]) + delta_a, ea["blob"][:2])
                if pad_a is None:
                    continue
                for ib in candidates:
                    if ib == ia:
                        continue
                    eb = entries[ib]
                    raw_b = _ensure_raw(ib)
                    pad_b = _try_compress_exact_any_hdr(raw_b, len(eb["blob"]) + rem, eb["blob"][:2])
                    if pad_b is not None:
                        ea["blob"] = pad_a
                        ea["repacked"] = True
                        eb["blob"] = pad_b
                        eb["repacked"] = True
                        return b""

    if allow_tail_pad:
        return b"\x00" * slack
    raise ValueError(f"unable to absorb {slack}-byte IMG slack losslessly")


def repack_img_member_in_place(
    raw_img: bytes,
    frame_patchers: dict[int, Callable[[Image.Image], Image.Image]],
    *,
    img_name: str = "<img?>",
    lenient: bool = False,
    stats: dict[str, int] | None = None,
) -> tuple[bytes, list[tuple[int, Image.Image]]]:
    """Repack an IMG v2 member to its exact byte length (`len(raw_img)`) by pooling zlib level-9 slack
    across frames inside the IMG.

    Preserves 100% of NPK member offsets/lengths (`NpkIndex.etc`), IMG dimensions/origins/canvas,
    and link frames, eliminating posterization and 1-bit quantization across localized event textures.
    """
    frames, orig_tail, table_len = split_img_lenient(raw_img)
    if orig_tail and not lenient:
        raise ValueError(f"unexpected IMG tail ({len(orig_tail)} bytes) in strict mode for {img_name}")

    patched_imgs: dict[int, Image.Image] = {}
    orig_imgs: dict[int, Image.Image] = {}
    for idx, frame in enumerate(frames):
        if idx not in frame_patchers:
            continue
        if not isinstance(frame, atlas.Frame):
            raise ValueError(f"{img_name} frame #{idx} is a link frame and cannot be patched directly")
        orig_im = frame.image().convert("RGBA")
        upd_im = frame_patchers[idx](orig_im.copy()).convert("RGBA")
        _, _, w, h, _, _, _, _, _ = struct.unpack("<IIIIIiiII", frame.meta)
        if (upd_im.width, upd_im.height) != (w, h):
            raise ValueError(f"{img_name} #{idx} size mismatch: expected {(w, h)}, got {(upd_im.width, upd_im.height)}")
        orig_imgs[idx] = orig_im
        patched_imgs[idx] = upd_im

    # Fast path: try lossless fit per patched frame in its exact original frame slot (keeps Frame.meta 100% unchanged)
    fast_blobs: dict[int, bytes] = {}
    fast_ok = True
    for idx, upd_im in patched_imgs.items():
        frame = frames[idx]
        assert isinstance(frame, atlas.Frame)
        kind, comp, w, h, orig_sz, _, _, _, _ = struct.unpack("<IIIIIiiII", frame.meta)
        if comp != 6:
            fast_ok = False
            break
        clean_upd = _clean_transparent_pixels(upd_im)
        raw_clean = encode_pixels_native(clean_upd, kind)
        blob = _try_compress_exact_any_hdr(raw_clean, orig_sz, frame.raw[:2])
        if blob is None:
            raw_orig_alpha = encode_pixels_native(upd_im, kind)
            blob = _try_compress_exact_any_hdr(raw_orig_alpha, orig_sz, frame.raw[:2])
        if blob is None:
            fast_ok = False
            break
        fast_blobs[idx] = blob

    if fast_ok:
        new_frames: list[atlas.Frame | int] = []
        previews: list[tuple[int, Image.Image]] = []
        for idx, frame in enumerate(frames):
            if idx in fast_blobs:
                assert isinstance(frame, atlas.Frame)
                nf = atlas.Frame(frame.meta, fast_blobs[idx])
                new_frames.append(nf)
                previews.append((idx, nf.image().convert("RGBA")))
            else:
                new_frames.append(frame)
        table = b"".join(f.meta if isinstance(f, atlas.Frame) else struct.pack("<II", 17, f) for f in new_frames)
        body = b"".join(f.raw for f in new_frames if isinstance(f, atlas.Frame))
        rebuilt = raw_img[:16] + struct.pack("<I", len(table)) + raw_img[20:32] + table + body + orig_tail
        if len(rebuilt) != len(raw_img):
            raise AssertionError(f"fast-path IMG length drift for {img_name}")
        if stats is not None:
            stats["lossless"] = stats.get("lossless", 0) + len(previews)
        return rebuilt, previews

    # IMG-member-level pooling path: encode patched frames losslessly with zlib level-9
    entries: list[dict] = []
    for idx, frame in enumerate(frames):
        if not isinstance(frame, atlas.Frame):
            entries.append({"is_link": True, "target": frame})
            continue
        kind, comp, w, h, orig_sz, _x, _y, _cw, _ch = struct.unpack("<IIIIIiiII", frame.meta)
        if idx in patched_imgs:
            if comp != 6:
                raise ValueError(f"{img_name} #{idx} unsupported compression {comp}")
            clean_im = _clean_transparent_pixels(patched_imgs[idx])
            raw_px = encode_pixels_native(clean_im, kind)
            blob = zlib.compress(raw_px, 9)
            entries.append({
                "is_link": False,
                "idx": idx,
                "patched": True,
                "meta": frame.meta,
                "kind": kind,
                "comp": comp,
                "w": w,
                "h": h,
                "blob": blob,
                "raw_px": raw_px,
                "orig_im": orig_imgs[idx],
                "upd_im": clean_im,
                "repacked": True,
                "step": 0,
            })
        else:
            entries.append({
                "is_link": False,
                "idx": idx,
                "patched": False,
                "meta": frame.meta,
                "kind": kind,
                "comp": comp,
                "w": w,
                "h": h,
                "blob": frame.raw,
                "repacked": False,
                "recomp_tried": False,
            })

    target_body_len = len(raw_img) - 32 - table_len - len(orig_tail)
    body_len = sum(len(e["blob"]) for e in entries if not e["is_link"])

    # 1. Reclaim slack losslessly from untouched comp==6 frames using zlib level-9
    if body_len > target_body_len:
        untouched = [e for e in entries if not e["is_link"] and not e["patched"] and e["comp"] == 6]
        untouched.sort(key=lambda e: len(e["blob"]), reverse=True)
        for e in untouched:
            raw_px = zlib.decompress(e["blob"])
            c9 = zlib.compress(raw_px, 9)
            if len(c9) < len(e["blob"]):
                body_len -= len(e["blob"]) - len(c9)
                e["blob"] = c9
                e["raw_px"] = raw_px
                e["repacked"] = True
                if body_len <= target_body_len:
                    break

    # 1b. Still 100% visually lossless: zero RGB strictly where alpha == 0 on untouched comp==6 frames
    if body_len > target_body_len:
        untouched = [e for e in entries if not e["is_link"] and not e["patched"] and e["comp"] == 6]
        untouched.sort(key=lambda e: len(e["blob"]), reverse=True)
        for e in untouched:
            raw_cur = e.get("raw_px") or zlib.decompress(e["blob"])
            orig_frame = atlas.Frame(e["meta"], e["blob"])
            clean_im = _clean_transparent_pixels(orig_frame.image())
            raw_clean = encode_pixels_native(clean_im, e["kind"])
            if raw_clean != raw_cur:
                c9 = zlib.compress(raw_clean, 9)
                if len(c9) < len(e["blob"]):
                    body_len -= len(e["blob"]) - len(c9)
                    e["blob"] = c9
                    e["raw_px"] = raw_clean
                    e["repacked"] = True
                    if body_len <= target_body_len:
                        break

    # 2. Only if STILL over budget after lossless pooling: gentle rounding strictly on changed pixels
    max_step_used = 0
    if body_len > target_body_len:
        patched_entries = [e for e in entries if not e["is_link"] and e["patched"]]
        patched_entries.sort(key=lambda e: e["w"] * e["h"], reverse=True)
        for step in (2, 4, 8, 12, 16):
            if body_len <= target_body_len:
                break
            half = step // 2
            for e in patched_entries:
                # ARGB1555 (kind=14) already quantizes channels by 8; ARGB4444 (kind=15) by 16
                if (e["kind"] == 14 and step <= 8) or (e["kind"] == 15 and step <= 12):
                    continue
                orig_arr = np.asarray(e["orig_im"])
                upd_arr = np.asarray(e["upd_im"])
                delta_mask = np.any(orig_arr != upd_arr, axis=2)
                arr = upd_arr.copy()
                arr[delta_mask, :3] = np.minimum(
                    255, ((arr[delta_mask, :3].astype(np.int16) + half) // step) * step
                )
                cand_im = _clean_transparent_pixels(Image.fromarray(arr, "RGBA"))
                raw_px = encode_pixels_native(cand_im, e["kind"])
                cand_blob = zlib.compress(raw_px, 9)
                if len(cand_blob) < len(e["blob"]):
                    body_len -= len(e["blob"]) - len(cand_blob)
                    e["blob"] = cand_blob
                    e["raw_px"] = raw_px
                    e["repacked"] = True
                    e["step"] = step
                    max_step_used = max(max_step_used, step)
                    if body_len <= target_body_len:
                        break

    if body_len > target_body_len:
        raise ValueError(f"{img_name} still exceeds IMG byte budget ({body_len} > {target_body_len})")

    slack = target_body_len - body_len
    extra_tail = _repack_slack_into_frames(entries, slack, allow_tail_pad=lenient)

    table_parts: list[bytes] = []
    body_parts: list[bytes] = []
    previews = []
    for e in entries:
        if e["is_link"]:
            table_parts.append(struct.pack("<II", 17, e["target"]))
            continue
        blob = e["blob"]
        meta = e["meta"][:16] + struct.pack("<I", len(blob)) + e["meta"][20:]
        table_parts.append(meta)
        body_parts.append(blob)
        if e["patched"]:
            previews.append((e["idx"], atlas.Frame(meta, blob).image().convert("RGBA")))
            if stats is not None:
                key = "lossless" if e["step"] == 0 else f"step_{e['step']}"
                stats[key] = stats.get(key, 0) + 1

    new_table = b"".join(table_parts)
    if len(new_table) != table_len:
        raise AssertionError(f"table length drift for {img_name}: {len(new_table)} != {table_len}")
    rebuilt = raw_img[:16] + struct.pack("<I", len(new_table)) + raw_img[20:32] + new_table + b"".join(body_parts) + extra_tail + orig_tail
    if len(rebuilt) != len(raw_img):
        raise AssertionError(f"IMG size drift for {img_name}: {len(rebuilt)} != {len(raw_img)}")
    # Strict verification
    check_frames, _, _ = split_img_lenient(rebuilt) if lenient else (atlas.split_img(rebuilt), b"", table_len)
    if len(check_frames) != len(frames):
        raise AssertionError(f"frame count changed for {img_name}")
    return rebuilt, previews


def patch_npk_in_place(
    src_path: Path,
    img_specs: dict[str, dict[int, Callable[[Image.Image], Image.Image]]],
    *,
    lenient: bool = False,
    stats: dict[str, int] | None = None,
) -> tuple[bytes, list[tuple[str, int, Image.Image]]]:
    """Patch target v2 IMG frames inside their exact original IMG member spans inside `src_path`.

    Guarantees ZERO changes to NPK file size, NPK header, 32-byte NPK SHA-256,
    and NpkIndex.etc member offsets/lengths.
    """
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
        repacked_img, img_previews = repack_img_member_in_place(
            raw_img, frame_patchers, img_name=img_name, lenient=lenient, stats=stats
        )
        if len(repacked_img) != member_len:
            raise AssertionError(f"IMG member length drift for {img_name}: {len(repacked_img)} != {member_len}")
        buf[member_off : member_off + member_len] = repacked_img
        spans.append((member_off, member_off + member_len))
        for idx, decoded_im in img_previews:
            preview_items.append((img_name, idx, decoded_im))

    if len(buf) != len(orig_bytes):
        raise AssertionError("NPK total length changed during in-place patch")
    pos = 0
    for left, right in sorted(spans):
        if left < pos:
            raise AssertionError("overlapping IMG member spans")
        if buf[pos:left] != orig_bytes[pos:left]:
            raise AssertionError(f"unexpected byte mutation outside IMG spans at {pos}..{left}")
        pos = right
    if buf[pos:] != orig_bytes[pos:]:
        raise AssertionError(f"unexpected trailing byte mutation at {pos}..")
    result = bytes(buf)
    if not verify_npk_header_sha256(result):
        raise AssertionError(f"NPK header SHA-256 verification failed for {src_path.name}")
    return result, preview_items


# ---------------------------------------------------------------------------
# Background sampling & crisp CJK typography helpers
# ---------------------------------------------------------------------------

def _median_rgba(pixels: list[tuple[int, int, int, int]]) -> tuple[int, int, int, int]:
    if not pixels:
        return (0, 0, 0, 255)
    n = len(pixels)
    mid = n // 2
    return (
        sorted(p[0] for p in pixels)[mid],
        sorted(p[1] for p in pixels)[mid],
        sorted(p[2] for p in pixels)[mid],
        sorted(p[3] for p in pixels)[mid],
    )


def _clamp_box(im: Image.Image, box: tuple[int, int, int, int]) -> tuple[int, int, int, int]:
    x0, y0, x1, y1 = box
    x0 = max(0, min(im.width - 1, int(x0)))
    y0 = max(0, min(im.height - 1, int(y0)))
    x1 = max(x0 + 1, min(im.width, int(x1)))
    y1 = max(y0 + 1, min(im.height, int(y1)))
    return (x0, y0, x1, y1)


def _harmonic_sor_solve(
    u: np.ndarray,
    mask: np.ndarray,
    iters: int,
    omega: float = 1.75,
) -> np.ndarray:
    """Vectorized 2D Red-Black SOR solver for Laplace equation on interior pixels of `mask`."""
    h, w = mask.shape
    if h < 3 or w < 3 or not mask.any():
        return u
    interior = mask[1:-1, 1:-1]
    if not interior.any():
        return u
    yy = np.arange(1, h - 1)[:, None]
    xx = np.arange(1, w - 1)[None, :]
    parity = (yy + xx) & 1
    red = interior & (parity == 0)
    black = interior & (parity == 1)
    inv_omega = 1.0 - omega
    q_omega = 0.25 * omega
    for _ in range(iters):
        if red.any():
            avg = u[:-2, 1:-1] + u[2:, 1:-1] + u[1:-1, :-2] + u[1:-1, 2:]
            u[1:-1, 1:-1][red] = inv_omega * u[1:-1, 1:-1][red] + q_omega * avg[red]
        if black.any():
            avg = u[:-2, 1:-1] + u[2:, 1:-1] + u[1:-1, :-2] + u[1:-1, 2:]
            u[1:-1, 1:-1][black] = inv_omega * u[1:-1, 1:-1][black] + q_omega * avg[black]
    return u


def _solve_harmonic_multigrid(u_float: np.ndarray, mask: np.ndarray, iters: int) -> np.ndarray:
    """Coarse-to-fine 2D harmonic initialization + Red-Black SOR refinement on a single-pixel-padded grid."""
    h, w, c = u_float.shape
    if h == 0 or w == 0 or not mask.any():
        return u_float
    if min(h, w) >= 16 and mask.sum() > 24:
        h2, w2 = h // 2, w // 2
        sub_u = u_float[: h2 * 2, : w2 * 2].reshape(h2, 2, w2, 2, c)
        sub_v = (~mask[: h2 * 2, : w2 * 2]).reshape(h2, 2, w2, 2)
        cnt = sub_v.sum(axis=(1, 3))
        coarse_mask = cnt == 0
        coarse_u = np.zeros((h2, w2, c), dtype=np.float32)
        valid_c = cnt > 0
        coarse_u[valid_c] = (
            (sub_u * sub_v[:, :, :, :, None]).sum(axis=(1, 3))[valid_c]
            / cnt[valid_c, None]
        )
        if coarse_mask.any():
            if valid_c.any():
                coarse_u[coarse_mask] = coarse_u[valid_c].mean(axis=0)
            coarse_solved = _solve_harmonic_multigrid(coarse_u, coarse_mask, max(35, iters // 2))
            up_list = []
            for ch in range(c):
                ch_im = Image.fromarray(np.clip(coarse_solved[:, :, ch], 0, 255).astype(np.uint8), "L")
                up_ch = np.asarray(ch_im.resize((w, h), Image.Resampling.BILINEAR), dtype=np.float32)
                up_list.append(up_ch)
            up_u = np.stack(up_list, axis=2)
            u_float = u_float.copy()
            u_float[mask] = up_u[mask]
    elif mask.any() and (~mask).any():
        u_float = u_float.copy()
        u_float[mask] = u_float[~mask].mean(axis=0)

    upad = np.pad(u_float, ((1, 1), (1, 1), (0, 0)), mode="edge")
    mpad = np.pad(mask, ((1, 1), (1, 1)), mode="constant", constant_values=False)
    _harmonic_sor_solve(upad, mpad, iters=iters)
    return upad[1:-1, 1:-1]


def inpaint_harmonic(
    arr_rgba: np.ndarray,
    mask: np.ndarray,
    *,
    iters: int = 80,
    preserve_alpha: bool = True,
) -> np.ndarray:
    """Inpaint `mask` pixels in `arr_rgba` seamlessly via multi-scale 2D Laplace diffusion."""
    eff_mask = mask & (arr_rgba[:, :, 3] >= 128) if preserve_alpha else mask
    if not eff_mask.any():
        return arr_rgba
    ys, xs = np.where(eff_mask)
    pad = 8
    y0 = max(0, int(ys.min()) - pad)
    y1 = min(arr_rgba.shape[0], int(ys.max()) + 1 + pad)
    x0 = max(0, int(xs.min()) - pad)
    x1 = min(arr_rgba.shape[1], int(xs.max()) + 1 + pad)

    roi_orig = arr_rgba[y0:y1, x0:x1]
    roi_m = eff_mask[y0:y1, x0:x1]
    # Treat unmasked transparent outer pixels as neutral boundary filled from opaque valid neighbors
    if preserve_alpha:
        trans = (~roi_m) & (roi_orig[:, :, 3] < 128)
        opaque_valid = (~roi_m) & (~trans)
        if trans.any() and opaque_valid.any():
            solve_u = roi_orig.astype(np.float32).copy()
            solve_m = roi_m | trans
            solve_u[trans] = solve_u[opaque_valid].mean(axis=0)
            solved = _solve_harmonic_multigrid(solve_u, solve_m, iters=iters)
        else:
            solved = _solve_harmonic_multigrid(roi_orig.astype(np.float32), roi_m, iters=iters)
    else:
        solved = _solve_harmonic_multigrid(roi_orig.astype(np.float32), roi_m, iters=iters)

    out = arr_rgba.copy()
    sub_out = out[y0:y1, x0:x1]
    sub_out[roi_m] = np.clip(np.round(solved[roi_m]), 0, 255).astype(np.uint8)
    return out


def _clean_box_boundary(
    arr: np.ndarray,
    x0: int,
    y0: int,
    x1: int,
    y1: int,
    k: int,
) -> np.ndarray:
    """Apply 1D median filter + outlier-side rejection on the 1px outer ring around `(x0, y0, x1, y1)`."""
    out = arr.copy()
    h, w = arr.shape[:2]
    r = max(0, k // 2)

    sides: dict[str, np.ndarray] = {}
    if y0 > 0:
        row = arr[y0 - 1, x0:x1]
        if k > 1:
            row_f = arr[y0 - 1].astype(np.float32)
            row = np.array(
                [np.median(row_f[max(0, x - r) : min(w, x + r + 1)], axis=0) for x in range(x0, x1)],
                dtype=np.float32,
            ).astype(np.uint8)
            out[y0 - 1, x0:x1] = row
        sides["top"] = row
    if y1 < h:
        row = arr[y1, x0:x1]
        if k > 1:
            row_f = arr[y1].astype(np.float32)
            row = np.array(
                [np.median(row_f[max(0, x - r) : min(w, x + r + 1)], axis=0) for x in range(x0, x1)],
                dtype=np.float32,
            ).astype(np.uint8)
            out[y1, x0:x1] = row
        sides["bot"] = row
    if x0 > 0:
        col = arr[y0:y1, x0 - 1]
        if k > 1:
            col_f = arr[:, x0 - 1].astype(np.float32)
            col = np.array(
                [np.median(col_f[max(0, y - r) : min(h, y + r + 1)], axis=0) for y in range(y0, y1)],
                dtype=np.float32,
            ).astype(np.uint8)
            out[y0:y1, x0 - 1] = col
        sides["left"] = col
    if x1 < w:
        col = arr[y0:y1, x1]
        if k > 1:
            col_f = arr[:, x1].astype(np.float32)
            col = np.array(
                [np.median(col_f[max(0, y - r) : min(h, y + r + 1)], axis=0) for y in range(y0, y1)],
                dtype=np.float32,
            ).astype(np.uint8)
            out[y0:y1, x1] = col
        sides["right"] = col

    # Outlier-side rejection: prevent foreign frames, dividers, portraits, or horizon jumps bleeding into interior
    meds: dict[str, np.ndarray] = {}
    for name, sarr in sides.items():
        op = sarr[sarr[:, 3] >= 128]
        if len(op) >= 2:
            meds[name] = np.median(op.astype(np.float32), axis=0)
    if len(meds) >= 3:
        vals = list(meds.values())
        consensus = np.median(np.stack(vals, axis=0), axis=0)
        dists = {k_name: float(np.linalg.norm(v[:3] - consensus[:3])) for k_name, v in meds.items()}
        inliers = [v for k_name, v in meds.items() if dists[k_name] <= 42.0]
        if len(inliers) >= 2:
            target_col = np.clip(np.round(np.mean(inliers, axis=0)), 0, 255).astype(np.uint8)
            target_col[3] = 255
            for name, dval in dists.items():
                if dval > 42.0:
                    if name == "top":
                        out[y0 - 1, x0:x1] = target_col
                    elif name == "bot":
                        out[y1, x0:x1] = target_col
                    elif name == "left":
                        out[y0:y1, x0 - 1] = target_col
                    elif name == "right":
                        out[y0:y1, x1] = target_col
    return out


def inpaint_box(
    im: Image.Image,
    box: tuple[int, int, int, int],
    *,
    pad: int = 2,
    feather: int = 2,
    border_median: int = 3,
    iters: int = 80,
) -> None:
    """Erase existing content in `box` via 2D harmonic inpainting with outlier-guarded boundary & feathered blend."""
    x0, y0, x1, y1 = _clamp_box(im, box)
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w = arr.shape[:2]
    context = max(6, pad + 6)
    rx0, ry0 = max(0, x0 - context), max(0, y0 - context)
    rx1, ry1 = min(w, x1 + context), min(h, y1 + context)
    roi = arr[ry0:ry1, rx0:rx1].copy()
    bx0, by0, bx1, by1 = x0 - rx0, y0 - ry0, x1 - rx0, y1 - ry0

    roi_for_solve = _clean_box_boundary(roi, bx0, by0, bx1, by1, border_median)
    mask = np.zeros(roi.shape[:2], dtype=bool)
    mask[by0:by1, bx0:bx1] = True
    solved = inpaint_harmonic(roi_for_solve, mask, iters=iters, preserve_alpha=True)

    bw, bh = bx1 - bx0, by1 - by0
    if feather > 0 and bw >= 4 and bh >= 4:
        wx = np.ones(bw, dtype=np.float32)
        wy = np.ones(bh, dtype=np.float32)
        fx = min(feather, bw // 4)
        fy = min(feather, bh // 4)
        if fx > 0:
            t = np.linspace(0.35, 1.0, fx, dtype=np.float32)
            ramp = 0.5 - 0.5 * np.cos(t * np.pi)
            wx[:fx] = np.maximum(0.35, ramp)
            wx[-fx:] = wx[:fx][::-1]
        if fy > 0:
            t = np.linspace(0.35, 1.0, fy, dtype=np.float32)
            ramp = 0.5 - 0.5 * np.cos(t * np.pi)
            wy[:fy] = np.maximum(0.35, ramp)
            wy[-fy:] = wy[:fy][::-1]
        alpha = (wy[:, None] * wx[None, :])[:, :, None]
        orig_patch = arr[y0:y1, x0:x1].astype(np.float32)
        inpainted_patch = solved[by0:by1, bx0:bx1].astype(np.float32)
        blended = orig_patch * (1.0 - alpha) + inpainted_patch * alpha
        op_mask = arr[y0:y1, x0:x1, 3] >= 128
        res_patch = np.clip(np.round(blended), 0, 255).astype(np.uint8)
        arr[y0:y1, x0:x1][op_mask] = res_patch[op_mask]
    else:
        op_mask = arr[y0:y1, x0:x1, 3] >= 128
        arr[y0:y1, x0:x1][op_mask] = solved[by0:by1, bx0:bx1][op_mask]
    im.paste(Image.fromarray(arr, "RGBA"))


def inpaint_text_mask(
    im: Image.Image,
    box: tuple[int, int, int, int],
    mask_fn: Callable[[np.ndarray], np.ndarray] | None = None,
    *,
    thresh: float = 28.0,
    dilate: int = 2,
    feather: int = 1,
    iters: int = 90,
) -> None:
    """Selectively erase ONLY foreground text pixels inside `box`, leaving underlying artwork intact."""
    x0, y0, x1, y1 = _clamp_box(im, box)
    arr = np.asarray(im.convert("RGBA")).copy()
    h, w = arr.shape[:2]
    context = max(8, dilate + 6)
    rx0, ry0 = max(0, x0 - context), max(0, y0 - context)
    rx1, ry1 = min(w, x1 + context), min(h, y1 + context)
    roi = arr[ry0:ry1, rx0:rx1].copy()
    bx0, by0, bx1, by1 = x0 - rx0, y0 - ry0, x1 - rx0, y1 - ry0

    in_box = np.zeros(roi.shape[:2], dtype=bool)
    in_box[by0:by1, bx0:bx1] = True
    in_opaque_box = in_box & (roi[:, :, 3] >= 128)

    if mask_fn is not None:
        raw_mask = np.asarray(mask_fn(roi), dtype=bool) & in_opaque_box
    else:
        bg_roi = _clean_box_boundary(roi, bx0, by0, bx1, by1, 3)
        bg_est = inpaint_harmonic(bg_roi, in_opaque_box, iters=65, preserve_alpha=True)
        diff = np.sqrt(
            np.sum((roi[:, :, :3].astype(np.float32) - bg_est[:, :, :3].astype(np.float32)) ** 2, axis=2)
        )
        raw_mask = (diff > thresh) & in_opaque_box

    if not raw_mask.any():
        return

    if dilate > 0:
        dil_im = Image.fromarray((raw_mask.astype(np.uint8) * 255), "L").filter(
            ImageFilter.MaxFilter(2 * dilate + 1)
        )
        text_mask = (np.asarray(dil_im) > 128) & in_opaque_box
    else:
        text_mask = raw_mask

    roi_clean_edge = _clean_box_boundary(roi, bx0, by0, bx1, by1, 1)
    solved = inpaint_harmonic(roi_clean_edge, text_mask, iters=iters, preserve_alpha=True)
    if feather > 0:
        ring_im = Image.fromarray((text_mask.astype(np.uint8) * 255), "L").filter(
            ImageFilter.BoxBlur(feather)
        )
        blend = np.asarray(ring_im, dtype=np.float32) / 255.0
        blend = np.where(text_mask, 1.0, blend)[:, :, None]
        blend[~in_opaque_box] = 0.0
        comp = roi.astype(np.float32) * (1.0 - blend) + solved.astype(np.float32) * blend
        arr[y0:y1, x0:x1] = np.clip(np.round(comp[by0:by1, bx0:bx1]), 0, 255).astype(np.uint8)
    else:
        arr[y0:y1, x0:x1] = solved[by0:by1, bx0:bx1]
    im.paste(Image.fromarray(arr, "RGBA"))


def _fill_vertical_gradient(
    im: Image.Image,
    x0: int,
    y0: int,
    x1: int,
    y1: int,
    pad: int,
) -> None:
    """Fill `(x0, y0, x1, y1)` with a clean horizontal-median vertical gradient."""
    px = im.load()
    h = y1 - y0
    top_y = max(0, y0 - pad)
    bot_y = min(im.height - 1, y1 - 1 + pad)
    top_c = _median_rgba([px[x, top_y] for x in range(x0, x1)])
    bot_c = _median_rgba([px[x, bot_y] for x in range(x0, x1)])
    for y in range(y0, y1):
        t = (y - y0) / max(1, h - 1)
        c = tuple(int(round(top_c[k] * (1 - t) + bot_c[k] * t)) for k in range(4))
        for x in range(x0, x1):
            px[x, y] = c


def fill_sampled_bg(
    im: Image.Image,
    box: tuple[int, int, int, int],
    mode: str = "inpaint",
    color: tuple[int, int, int, int] | None = None,
    pad: int = 2,
    radius: int = 0,
    mask_fn: Callable[[np.ndarray], np.ndarray] | None = None,
    thresh: float = 28.0,
    dilate: int = 2,
) -> None:
    """Cleanly erase existing text in `box` while naturally blending into the native UI background."""
    x0, y0, x1, y1 = _clamp_box(im, box)
    w, h = x1 - x0, y1 - y0
    if mode == "clear":
        clear_patch = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        im.paste(clear_patch, (x0, y0))
        return
    if mode == "inpaint_text":
        inpaint_text_mask(im, (x0, y0, x1, y1), mask_fn=mask_fn, thresh=thresh, dilate=dilate)
        return
    if mode == "edge_v":
        _fill_vertical_gradient(im, x0, y0, x1, y1, pad)
        return
    if mode in ("inpaint", "row_lr", "edge_h", "col_tb"):
        feather = 2 if min(w, h) >= 8 else 1
        bmed = 5 if mode == "edge_h" else 3
        inpaint_box(im, (x0, y0, x1, y1), pad=pad, feather=feather, border_median=bmed)
        return
    if mode == "solid":
        if color is None:
            if min(w, h) <= 32:
                _fill_vertical_gradient(im, x0, y0, x1, y1, max(1, pad))
            else:
                inpaint_box(im, (x0, y0, x1, y1), pad=pad, feather=2, border_median=3)
            return
        if radius > 0:
            scale = 2
            layer = Image.new("RGBA", (w * scale, h * scale), (0, 0, 0, 0))
            ld = ImageDraw.Draw(layer)
            ld.rounded_rectangle([0, 0, w * scale - 1, h * scale - 1], radius=radius * scale, fill=color)
            im.alpha_composite(layer.resize((w, h), Image.Resampling.LANCZOS), (x0, y0))
        else:
            im.paste(Image.new("RGBA", (w, h), color), (x0, y0))
        return

    raise ValueError(f"unsupported fill mode: {mode}")


def _wrap_lines(
    draw: ImageDraw.ImageDraw,
    text: str,
    font: ImageFont.FreeTypeFont,
    max_w: int,
    stroke_width: int,
) -> list[str]:
    out: list[str] = []
    for para in text.split("\n"):
        if not para:
            out.append("")
            continue
        cur = ""
        for ch in para:
            cand = cur + ch
            bbox = draw.textbbox((0, 0), cand, font=font, stroke_width=stroke_width)
            if cur and (bbox[2] - bbox[0]) > max_w:
                out.append(cur)
                cur = ch
            else:
                cur = cand
        if cur:
            out.append(cur)
    return out


def draw_fitted_text(
    im: Image.Image,
    box: tuple[int, int, int, int],
    text: str,
    *,
    max_size: int = 16,
    min_size: int = 9,
    fill: tuple[int, int, int, int] = (255, 255, 255, 255),
    stroke_fill: tuple[int, int, int, int] | None = None,
    stroke_width: int = 0,
    shadow: tuple[int, int, tuple[int, int, int, int]] | None = None,
    soft_shadow: tuple[int, int, int, tuple[int, int, int, int]] | None = None,
    gradient_fill: tuple[tuple[int, int, int, int], tuple[int, int, int, int]] | None = None,
    font_style: str = "sans",
    supersample: bool | None = None,
    align: str = "center",
    valign: str = "center",
    bold: bool = True,
    line_spacing: int = 2,
    auto_wrap: bool = False,
) -> None:
    """Render Simplified Chinese text strictly inside `box` with automatic sizing and optional 2x supersampling."""
    x0, y0, x1, y1 = _clamp_box(im, box)
    avail_w = max(4, (x1 - x0) - 2)
    avail_h = max(4, (y1 - y0) - 2)
    draw = ImageDraw.Draw(im)

    if font_style != "sans" and not _font_supports_text(load_font(16, bold=bold, style=font_style), text):
        font_style = "sans"

    chosen_size = min_size
    chosen_font = load_font(min_size, bold=bold, style=font_style)
    chosen_lines = text.split("\n")
    chosen_metrics: list[tuple[int, int, int, int]] = []
    chosen_total_h = 0

    for size in range(max_size, min_size - 1, -1):
        font = load_font(size, bold=bold, style=font_style)
        lines = (
            _wrap_lines(draw, text, font, avail_w, stroke_width)
            if auto_wrap
            else text.split("\n")
        )
        metrics = []
        max_line_w = 0
        total_h = 0
        for idx, line in enumerate(lines):
            probe = line if line else "测"
            bb = draw.textbbox((0, 0), probe, font=font, stroke_width=stroke_width)
            lw = 0 if not line else (bb[2] - bb[0])
            lh = max(1, bb[3] - bb[1])
            metrics.append((bb[0], bb[1], lw, lh))
            max_line_w = max(max_line_w, lw)
            total_h += lh + (line_spacing if idx > 0 else 0)
        chosen_size = size
        chosen_font = font
        chosen_lines = lines
        chosen_metrics = metrics
        chosen_total_h = total_h
        if max_line_w <= avail_w and total_h <= avail_h:
            break

    use_ss = (
        supersample
        if supersample is not None
        else (
            chosen_size >= 16
            or gradient_fill is not None
            or soft_shadow is not None
        )
    )

    if valign == "top":
        cur_y = y0 + 1
    elif valign == "bottom":
        cur_y = y1 - 1 - chosen_total_h
    else:
        cur_y = y0 + (y1 - y0 - chosen_total_h) // 2

    if not use_ss:
        for line, (bx0, by0, lw, lh) in zip(chosen_lines, chosen_metrics):
            if align == "left":
                tx = x0 + 2 - bx0
            elif align == "right":
                tx = x1 - 2 - lw - bx0
            else:
                tx = x0 + (x1 - x0 - lw) // 2 - bx0
            ty = cur_y - by0
            if line:
                if shadow is not None:
                    dx, dy, sc = shadow
                    draw.text((tx + dx, ty + dy), line, font=chosen_font, fill=sc)
                draw.text(
                    (tx, ty),
                    line,
                    font=chosen_font,
                    fill=fill,
                    stroke_width=stroke_width if stroke_fill else 0,
                    stroke_fill=stroke_fill,
                )
            cur_y += lh + line_spacing
        return

    scale = 2
    pad = max(10, stroke_width + (soft_shadow[2] * 2 if soft_shadow else 0) + 4)
    rx0 = max(0, x0 - pad)
    ry0 = max(0, y0 - pad)
    rx1 = min(im.width, x1 + pad)
    ry1 = min(im.height, y1 + pad)
    rw, rh = rx1 - rx0, ry1 - ry0
    hi_font = load_font(chosen_size * scale, bold=bold, style=font_style)
    hi_sw = (stroke_width * scale) if stroke_fill else 0

    hi_positions: list[tuple[str, int, int]] = []
    hi_probe_draw = ImageDraw.Draw(Image.new("RGBA", (4, 4), (0, 0, 0, 0)))
    hi_metrics = []
    hi_total_h = 0
    hi_ls = line_spacing * scale
    for idx, line in enumerate(chosen_lines):
        probe = line if line else "测"
        bb = hi_probe_draw.textbbox((0, 0), probe, font=hi_font, stroke_width=hi_sw)
        lw = 0 if not line else (bb[2] - bb[0])
        lh = max(1, bb[3] - bb[1])
        hi_metrics.append((bb[0], bb[1], lw, lh))
        hi_total_h += lh + (hi_ls if idx > 0 else 0)

    bx0_hi, by0_hi = (x0 - rx0) * scale, (y0 - ry0) * scale
    bx1_hi, by1_hi = (x1 - rx0) * scale, (y1 - ry0) * scale
    if valign == "top":
        hi_y = by0_hi + scale
    elif valign == "bottom":
        hi_y = by1_hi - scale - hi_total_h
    else:
        hi_y = by0_hi + (by1_hi - by0_hi - hi_total_h) // 2

    for line, (lbx, lby, lw, lh) in zip(chosen_lines, hi_metrics):
        if align == "left":
            tx = bx0_hi + 2 * scale - lbx
        elif align == "right":
            tx = bx1_hi - 2 * scale - lw - lbx
        else:
            tx = bx0_hi + (bx1_hi - bx0_hi - lw) // 2 - lbx
        ty = hi_y - lby
        if line:
            hi_positions.append((line, tx, ty))
        hi_y += lh + hi_ls

    canvas_hi = Image.new("RGBA", (rw * scale, rh * scale), (0, 0, 0, 0))
    if soft_shadow is not None:
        sdx, sdy, sblur, scol = soft_shadow
        sh_layer = Image.new("RGBA", canvas_hi.size, (0, 0, 0, 0))
        sh_d = ImageDraw.Draw(sh_layer)
        for line, tx, ty in hi_positions:
            sh_d.text(
                (tx + sdx * scale, ty + sdy * scale),
                line,
                font=hi_font,
                fill=scol,
                stroke_width=hi_sw,
                stroke_fill=scol if hi_sw else None,
            )
        if sblur > 0:
            sh_layer = sh_layer.filter(ImageFilter.GaussianBlur(radius=sblur * scale))
        canvas_hi.alpha_composite(sh_layer)
    elif shadow is not None:
        dx, dy, sc = shadow
        sh_d = ImageDraw.Draw(canvas_hi)
        for line, tx, ty in hi_positions:
            sh_d.text((tx + dx * scale, ty + dy * scale), line, font=hi_font, fill=sc)

    if gradient_fill is None:
        main_d = ImageDraw.Draw(canvas_hi)
        for line, tx, ty in hi_positions:
            main_d.text(
                (tx, ty),
                line,
                font=hi_font,
                fill=fill,
                stroke_width=hi_sw,
                stroke_fill=stroke_fill,
            )
    else:
        if stroke_fill and hi_sw > 0:
            st_layer = Image.new("RGBA", canvas_hi.size, (0, 0, 0, 0))
            st_d = ImageDraw.Draw(st_layer)
            for line, tx, ty in hi_positions:
                st_d.text(
                    (tx, ty),
                    line,
                    font=hi_font,
                    fill=stroke_fill,
                    stroke_width=hi_sw,
                    stroke_fill=stroke_fill,
                )
            canvas_hi.alpha_composite(st_layer)
        fg_mask = Image.new("L", canvas_hi.size, 0)
        fg_d = ImageDraw.Draw(fg_mask)
        for line, tx, ty in hi_positions:
            fg_d.text((tx, ty), line, font=hi_font, fill=255)
        alpha_arr = np.asarray(fg_mask, dtype=np.float32) / 255.0
        ys = np.where(alpha_arr > 0.05)[0]
        top_c = np.array(gradient_fill[0], dtype=np.float32)
        bot_c = np.array(gradient_fill[1], dtype=np.float32)
        grad = np.zeros((canvas_hi.height, canvas_hi.width, 4), dtype=np.float32)
        if len(ys) > 0:
            gy0, gy1 = int(ys.min()), max(int(ys.min()) + 1, int(ys.max()))
            t = np.clip((np.arange(canvas_hi.height, dtype=np.float32) - gy0) / (gy1 - gy0), 0.0, 1.0)
            row_cols = top_c[None, :] * (1.0 - t[:, None]) + bot_c[None, :] * t[:, None]
            grad[:, :, :3] = row_cols[:, None, :3]
            grad[:, :, 3] = row_cols[:, None, 3] * alpha_arr
        canvas_hi.alpha_composite(Image.fromarray(np.clip(np.round(grad), 0, 255).astype(np.uint8), "RGBA"))

    down = canvas_hi.resize((rw, rh), Image.Resampling.LANCZOS)
    im.alpha_composite(down, (rx0, ry0))


def draw_rich_line(
    im: Image.Image,
    box: tuple[int, int, int, int],
    spans: list[tuple[str, tuple[int, int, int, int]]],
    *,
    size: int = 13,
    font_style: str = "sans",
    bold: bool = True,
    stroke_fill: tuple[int, int, int, int] | None = None,
    stroke_width: int = 0,
    soft_shadow: tuple[int, int, int, tuple[int, int, int, int]] | None = None,
    align: str = "center",
) -> None:
    """Render a single line composed of multiple colored text spans cleanly centered inside `box`."""
    x0, y0, x1, y1 = _clamp_box(im, box)
    scale = 2
    if font_style != "sans" and not _font_supports_text(
        load_font(size * scale, bold=bold, style=font_style),
        "".join(t for t, _ in spans),
    ):
        font_style = "sans"
    pad = max(8, stroke_width + (soft_shadow[2] * 2 if soft_shadow else 0) + 4)
    rx0, ry0 = max(0, x0 - pad), max(0, y0 - pad)
    rx1, ry1 = min(im.width, x1 + pad), min(im.height, y1 + pad)
    rw, rh = rx1 - rx0, ry1 - ry0

    hi_font = load_font(size * scale, bold=bold, style=font_style)
    hi_sw = (stroke_width * scale) if stroke_fill else 0
    probe = ImageDraw.Draw(Image.new("RGBA", (4, 4), (0, 0, 0, 0)))

    full_text = "".join(t for t, _ in spans)
    full_bb = probe.textbbox((0, 0), full_text, font=hi_font, stroke_width=hi_sw)
    full_w = full_bb[2] - full_bb[0]
    full_h = max(1, full_bb[3] - full_bb[1])

    prefix = ""
    advances = [0]
    for seg_text, _ in spans:
        prefix += seg_text
        pb = probe.textbbox((0, 0), prefix, font=hi_font, stroke_width=0)
        advances.append(pb[2] - pb[0])
    total_adv = advances[-1]

    bx0_hi, by0_hi = (x0 - rx0) * scale, (y0 - ry0) * scale
    bx1_hi, by1_hi = (x1 - rx0) * scale, (y1 - ry0) * scale
    if align == "left":
        start_x = bx0_hi + 2 * scale
    elif align == "right":
        start_x = bx1_hi - 2 * scale - total_adv
    else:
        start_x = bx0_hi + (bx1_hi - bx0_hi - max(full_w, total_adv)) // 2
    ty = by0_hi + (by1_hi - by0_hi - full_h) // 2 - full_bb[1]

    canvas_hi = Image.new("RGBA", (rw * scale, rh * scale), (0, 0, 0, 0))
    if soft_shadow is not None:
        sdx, sdy, sblur, scol = soft_shadow
        sh_layer = Image.new("RGBA", canvas_hi.size, (0, 0, 0, 0))
        sh_d = ImageDraw.Draw(sh_layer)
        sh_d.text(
            (start_x + sdx * scale, ty + sdy * scale),
            full_text,
            font=hi_font,
            fill=scol,
            stroke_width=hi_sw,
            stroke_fill=scol if hi_sw else None,
        )
        if sblur > 0:
            sh_layer = sh_layer.filter(ImageFilter.GaussianBlur(radius=sblur * scale))
        canvas_hi.alpha_composite(sh_layer)

    d = ImageDraw.Draw(canvas_hi)
    if stroke_fill and hi_sw > 0:
        d.text(
            (start_x, ty),
            full_text,
            font=hi_font,
            fill=stroke_fill,
            stroke_width=hi_sw,
            stroke_fill=stroke_fill,
        )
    for (seg_text, seg_fill), ax in zip(spans, advances[:-1]):
        if seg_text:
            d.text((start_x + ax, ty), seg_text, font=hi_font, fill=seg_fill)

    im.alpha_composite(canvas_hi.resize((rw, rh), Image.Resampling.LANCZOS), (rx0, ry0))


def patch_rect(
    im: Image.Image,
    box: tuple[int, int, int, int],
    text: str,
    *,
    bg_mode: str = "inpaint",
    bg_color: tuple[int, int, int, int] | None = None,
    bg_pad: int = 2,
    bg_radius: int = 0,
    mask_fn: Callable[[np.ndarray], np.ndarray] | None = None,
    thresh: float = 28.0,
    dilate: int = 2,
    max_size: int = 16,
    min_size: int = 9,
    fill: tuple[int, int, int, int] = (255, 255, 255, 255),
    stroke_fill: tuple[int, int, int, int] | None = None,
    stroke_width: int = 0,
    shadow: tuple[int, int, tuple[int, int, int, int]] | None = None,
    soft_shadow: tuple[int, int, int, tuple[int, int, int, int]] | None = None,
    gradient_fill: tuple[tuple[int, int, int, int], tuple[int, int, int, int]] | None = None,
    font_style: str = "sans",
    supersample: bool | None = None,
    align: str = "center",
    valign: str = "center",
    bold: bool = True,
    line_spacing: int = 2,
    auto_wrap: bool = False,
) -> Image.Image:
    fill_sampled_bg(
        im,
        box,
        mode=bg_mode,
        color=bg_color,
        pad=bg_pad,
        radius=bg_radius,
        mask_fn=mask_fn,
        thresh=thresh,
        dilate=dilate,
    )
    draw_fitted_text(
        im,
        box,
        text,
        max_size=max_size,
        min_size=min_size,
        fill=fill,
        stroke_fill=stroke_fill,
        stroke_width=stroke_width,
        shadow=shadow,
        soft_shadow=soft_shadow,
        gradient_fill=gradient_fill,
        font_style=font_style,
        supersample=supersample,
        align=align,
        valign=valign,
        bold=bold,
        line_spacing=line_spacing,
        auto_wrap=auto_wrap,
    )
    return im


def _is_desaturated(im: Image.Image) -> bool:
    """Detect disabled/grayed-out button frames automatically."""
    w, h = im.size
    cx0, cy0, cx1, cy1 = w // 4, h // 4, max(w // 4 + 1, 3 * w // 4), max(h // 4 + 1, 3 * h // 4)
    diffs = []
    for y in range(cy0, cy1, max(1, (cy1 - cy0) // 6)):
        for x in range(cx0, cx1, max(1, (cx1 - cx0) // 6)):
            r, g, b, a = im.getpixel((x, y))
            if a > 128:
                diffs.append(max(r, g, b) - min(r, g, b))
    return bool(diffs) and (sum(diffs) / len(diffs)) < 14


def make_button_patcher(
    text: str,
    *,
    fill: tuple[int, int, int, int] = (245, 245, 245, 255),
    disabled_fill: tuple[int, int, int, int] = (155, 155, 155, 255),
    stroke_fill: tuple[int, int, int, int] | None = (20, 20, 25, 230),
    stroke_width: int = 1,
    max_size: int = 14,
    keep_left: int = 4,
    keep_right: int = 4,
    keep_top: int = 4,
    keep_bottom: int = 4,
    bg_mode: str = "edge_v",
    bg_color: tuple[int, int, int, int] | None = None,
    bg_pad: int = 1,
    bold: bool = True,
) -> Callable[[Image.Image], Image.Image]:
    def _patch(im: Image.Image) -> Image.Image:
        w, h = im.size
        box = (keep_left, keep_top, max(keep_left + 4, w - keep_right), max(keep_top + 4, h - keep_bottom))
        text_color = disabled_fill if _is_desaturated(im) else fill
        return patch_rect(
            im,
            box,
            text,
            bg_mode=bg_mode,
            bg_color=bg_color,
            bg_pad=bg_pad,
            max_size=max_size,
            min_size=9,
            fill=text_color,
            stroke_fill=stroke_fill,
            stroke_width=stroke_width,
            bold=bold,
        )

    def _compact_fallback(im: Image.Image) -> list[Image.Image]:
        text_color = disabled_fill if _is_desaturated(im) else fill
        keep = (keep_left, keep_top, keep_right, keep_bottom)
        cands = []
        # Try flat solid interior + crisp 1-bit text, and clear-background variant for overlay labels
        for c_mode in ("solid", "clear"):
            if c_mode == "clear" and keep_left > 4:
                continue
            for sz in (min(max_size, 13), 12, 11, 10, 9):
                cands.append(
                    draw_compact_button(
                        im, text, text_color, bg_mode=c_mode, bg_color=bg_color, keep=keep, size=sz
                    )
                )
        return cands

    _patch.compact_fallback = _compact_fallback  # type: ignore[attr-defined]
    return _patch


def button_group(
    indices: tuple[int, ...] | range,
    text: str,
    **kwargs,
) -> dict[int, Callable[[Image.Image], Image.Image]]:
    fn = make_button_patcher(text, **kwargs)
    return {idx: fn for idx in indices}


# ---------------------------------------------------------------------------
# Per-event localization specs (all 16 US100 event/activity NPKs)
# ---------------------------------------------------------------------------

def _patch_520_reversehottime_0(im: Image.Image) -> Image.Image:
    # Event 520: EXP Boost Event (0401_reversehottime.img #0, 260x355)
    # Keep character portrait on right (x >= 198) intact!
    patch_rect(
        im, (10, 12, 198, 56), "经验加成狂欢",
        bg_mode="edge_v", bg_pad=2, max_size=26,
        fill=(255, 255, 255, 255), stroke_fill=(130, 18, 12, 255), stroke_width=2,
        shadow=(2, 2, (90, 10, 8, 220)),
    )
    patch_rect(
        im, (22, 65, 238, 82), "活动期间：长期开放",
        bg_mode="solid", bg_color=(48, 16, 12, 255), max_size=12,
        fill=(242, 198, 120, 255), bold=True,
    )
    patch_rect(
        im, (120, 96, 232, 114), "[累计任务]",
        bg_mode="solid", bg_color=(32, 14, 10, 255), max_size=13,
        fill=(240, 200, 136, 255), bold=True,
    )
    patch_rect(
        im, (124, 224, 174, 250), "已完成!",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(246, 196, 84, 255), stroke_fill=(35, 16, 8, 220), stroke_width=1,
    )
    patch_rect(
        im, (192, 224, 242, 250), "已完成!",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(246, 196, 84, 255), stroke_fill=(35, 16, 8, 220), stroke_width=1,
    )
    patch_rect(
        im, (72, 272, 188, 290), "[累计时间]",
        bg_mode="solid", bg_color=(36, 16, 12, 255), max_size=13,
        fill=(240, 200, 136, 255), bold=True,
    )
    # Keep envelope icon at x=44..61 untouched
    patch_rect(
        im, (64, 336, 238, 353), "奖励将通过邮件发放",
        bg_mode="solid", bg_color=(34, 15, 12, 255), max_size=12,
        fill=(206, 172, 148, 255), align="left", bold=False,
    )
    return im


def _patch_danji_cal_0(im: Image.Image) -> Image.Image:
    # 0712_danji_calendar.img #0 (288x359)
    patch_rect(
        im, (10, 10, 162, 48), "丹吉神秘罐",
        bg_mode="solid", bg_color=(30, 16, 10, 255), max_size=26,
        fill=(255, 218, 128, 255), stroke_fill=(85, 32, 8, 255), stroke_width=2,
    )
    patch_rect(
        im, (10, 48, 154, 65), "长期开放",
        bg_mode="solid", bg_color=(30, 16, 10, 255), max_size=12,
        fill=(230, 196, 140, 255), align="left",
    )
    patch_rect(
        im, (82, 74, 206, 91), "第 1 赛季",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(255, 236, 190, 255),
    )
    patch_rect(
        im, (86, 97, 278, 164),
        "丹吉神秘罐全新开启！\n每次开启丹吉罐可累计积分，\n达到指定进度即可领取珍稀奖励。",
        bg_mode="solid", bg_color=(26, 18, 14, 255), max_size=11,
        fill=(242, 224, 182, 255), align="left", bold=False, line_spacing=3,
    )
    patch_rect(
        im, (76, 169, 212, 191), "活动说明",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(220, 248, 255, 255),
    )
    patch_rect(
        im, (8, 192, 280, 328),
        "• 每次开启丹吉罐均可累计丹吉积分。\n"
        "• 累计积分在赛季结束前不会重置\n"
        "  （领取全部阶段奖励后将重置重新累计）。\n"
        "• 丹吉特别奖励领取次数不设上限。\n"
        "• 活动期间长期开放，欢迎参与！",
        bg_mode="solid", bg_color=(24, 16, 12, 255), max_size=11,
        fill=(235, 212, 168, 255), align="left", bold=False, line_spacing=4,
    )
    return im


def _patch_danji_cal_1(im: Image.Image) -> Image.Image:
    # 0712_danji_calendar.img #1 (278x367)
    patch_rect(
        im, (10, 10, 160, 48), "丹吉神秘罐",
        bg_mode="solid", bg_color=(28, 16, 12, 255), max_size=24,
        fill=(255, 218, 128, 255), stroke_fill=(85, 32, 8, 255), stroke_width=2,
    )
    patch_rect(
        im, (10, 48, 152, 68), "长期开放",
        bg_mode="solid", bg_color=(28, 16, 12, 255), max_size=12,
        fill=(230, 196, 140, 255), align="left",
    )
    patch_rect(
        im, (72, 74, 206, 98), "第 3 赛季",
        bg_mode="solid", bg_color=(72, 42, 70, 255), max_size=12,
        fill=(255, 236, 190, 255),
    )
    patch_rect(
        im, (82, 99, 270, 174),
        "丹吉神秘罐全新赛季开启！\n开启罐子累计进度即可兑换\n丰厚限定装扮与珍稀道具。",
        bg_mode="solid", bg_color=(24, 18, 14, 255), max_size=11,
        fill=(242, 224, 182, 255), align="left", bold=False, line_spacing=3,
    )
    patch_rect(
        im, (72, 175, 206, 198), "活动说明",
        bg_mode="solid", bg_color=(72, 42, 70, 255), max_size=12,
        fill=(220, 248, 255, 255),
    )
    patch_rect(
        im, (8, 198, 270, 338),
        "• 每次开启丹吉罐均可获得丹吉积分。\n"
        "• 集齐全部阶段奖励后进度重置，\n"
        "  可继续开启并重复领取奖励。\n"
        "• 奖励道具将直接发放或通过邮件发送。",
        bg_mode="solid", bg_color=(22, 16, 12, 255), max_size=11,
        fill=(235, 212, 168, 255), align="left", bold=False, line_spacing=4,
    )
    return im


def _patch_danji_month_cal_0(im: Image.Image) -> Image.Image:
    # danji_month_cal.img #0 (248x300)
    patch_rect(
        im, (52, 8, 196, 48), "丹吉",
        bg_mode="edge_v", bg_pad=2, max_size=30,
        fill=(255, 214, 118, 255), stroke_fill=(110, 30, 10, 255), stroke_width=2,
    )
    patch_rect(
        im, (18, 214, 230, 238), "丹吉本月精选",
        bg_mode="row_lr", bg_pad=2, max_size=15,
        fill=(246, 214, 148, 255), stroke_fill=(60, 22, 8, 230), stroke_width=1,
    )
    return im


def _patch_everyday_0(im: Image.Image) -> Image.Image:
    # everydayconnect.img #0 (519x400)
    patch_rect(
        im, (388, 72, 505, 112), "累计登录\n额外奖励！",
        bg_mode="solid", bg_color=(28, 32, 48, 255), max_size=14,
        fill=(250, 214, 130, 255), stroke_fill=(15, 16, 26, 240), stroke_width=1,
    )
    return im


def _patch_everyday_cal_0(im: Image.Image) -> Image.Image:
    # everydayconnect_calender.img #0 (261x364)
    patch_rect(
        im, (10, 92, 251, 142),
        "每日登录即可领取丰厚好礼！\n坚持每日签到，还可解锁\n累计登录额外奖励！",
        bg_mode="solid", bg_color=(28, 25, 24, 255), max_size=12,
        fill=(245, 236, 218, 255), bold=False, line_spacing=3,
    )
    patch_rect(
        im, (24, 184, 102, 236), "每日登录\n奖励",
        bg_mode="solid", bg_color=(22, 50, 28, 255), max_size=14,
        fill=(152, 246, 138, 255), stroke_fill=(10, 28, 12, 240), stroke_width=1,
    )
    patch_rect(
        im, (24, 258, 102, 316), "累计登录\n额外奖励",
        bg_mode="solid", bg_color=(32, 30, 56, 255), max_size=14,
        fill=(245, 198, 126, 255), stroke_fill=(16, 14, 30, 240), stroke_width=1,
    )
    return im


def _patch_everyday_mainbanner(title: str) -> Callable[[Image.Image], Image.Image]:
    def _fn(im: Image.Image) -> Image.Image:
        w, h = im.size
        patch_rect(
            im, (24, 4, w - 24, h - 22), title,
            bg_mode="edge_v", bg_pad=2, max_size=24,
            fill=(255, 236, 145, 255), stroke_fill=(24, 24, 32, 255), stroke_width=2,
        )
        patch_rect(
            im, (140, h - 22, w - 140, h - 4), "长期开放",
            bg_mode="edge_v", bg_pad=2, max_size=12,
            fill=(245, 242, 228, 255), stroke_fill=(20, 18, 16, 220), stroke_width=1,
        )
        return im
    return _fn


def _patch_everyday_calbanner(title: str) -> Callable[[Image.Image], Image.Image]:
    def _fn(im: Image.Image) -> Image.Image:
        w, h = im.size
        patch_rect(
            im, (10, 2, w - 10, h - 24), title,
            bg_mode="edge_v", bg_pad=1, max_size=24,
            fill=(255, 236, 145, 255), stroke_fill=(24, 24, 32, 255), stroke_width=2,
        )
        patch_rect(
            im, (38, h - 24, w - 38, h - 5), "活动期间：长期开放",
            bg_mode="edge_v", bg_pad=1, max_size=12,
            fill=(245, 242, 228, 255), stroke_fill=(20, 18, 16, 220), stroke_width=1,
        )
        return im
    return _fn


def _patch_619_dailycheck_ui_0(im: Image.Image) -> Image.Image:
    # 1202_dailycheck_ui.img #0 (358x460)
    patch_rect(
        im, (34, 10, 326, 48), "引导石大人的礼物！",
        bg_mode="solid", bg_color=(46, 32, 28, 255), max_size=26,
        fill=(255, 240, 165, 255), stroke_fill=(60, 24, 16, 255), stroke_width=2,
    )
    patch_rect(
        im, (62, 51, 298, 69), "活动期间：长期开放",
        bg_mode="solid", bg_color=(46, 32, 28, 255), max_size=12,
        fill=(248, 206, 98, 255),
    )
    patch_rect(
        im, (20, 70, 340, 120),
        "每天在线60分钟即可领取每日好礼！\n通关推荐地下城还可额外累计5分钟在线时间！",
        bg_mode="solid", bg_color=(46, 32, 28, 255), max_size=11,
        fill=(246, 238, 226, 255), bold=False, line_spacing=3,
    )
    # Keep small golden stone mascot at x=22..76 untouched
    patch_rect(
        im, (80, 140, 294, 168), "小引导石的每日礼物！",
        bg_mode="solid", bg_color=(96, 56, 32, 255), max_size=18,
        fill=(255, 244, 210, 255), stroke_fill=(56, 28, 12, 255), stroke_width=2,
    )
    patch_rect(
        im, (14, 184, 72, 204), "在线时间",
        bg_mode="solid", bg_color=(96, 56, 32, 255), max_size=12,
        fill=(255, 245, 225, 255),
    )
    patch_rect(
        im, (88, 326, 272, 354), "引导石大人的累计礼物！",
        bg_mode="solid", bg_color=(62, 34, 18, 255), max_size=17,
        fill=(255, 244, 210, 255), stroke_fill=(40, 18, 8, 255), stroke_width=2,
    )
    patch_rect(
        im, (12, 358, 352, 380), "多次领取每日礼物即可解锁累计豪华大奖！",
        bg_mode="solid", bg_color=(62, 34, 18, 255), max_size=11,
        fill=(242, 226, 200, 255), bold=False,
    )
    patch_rect(
        im, (118, 381, 216, 400), "已领取次数：",
        bg_mode="solid", bg_color=(62, 34, 18, 255), max_size=12,
        fill=(255, 232, 168, 255),
    )
    patch_rect(
        im, (32, 418, 76, 438), "5次",
        bg_mode="solid", bg_color=(62, 34, 18, 255), max_size=15,
        fill=(246, 170, 92, 255),
    )
    patch_rect(
        im, (176, 418, 228, 438), "10次",
        bg_mode="solid", bg_color=(62, 34, 18, 255), max_size=15,
        fill=(246, 170, 92, 255),
    )
    return im


def _patch_619_dailycheck_cal_0(im: Image.Image) -> Image.Image:
    # 1202_dailycheck_calendar.img #0 (282x426)
    patch_rect(
        im, (46, 4, 236, 43), "每天在线60分钟！\n畅玩地下城领取好礼！",
        bg_mode="solid", bg_color=(48, 34, 28, 255), max_size=11,
        fill=(246, 236, 218, 255),
    )
    patch_rect(
        im, (54, 42, 230, 98), "引导石大人的\n丰厚礼物！",
        bg_mode="solid", bg_color=(48, 34, 28, 255), max_size=22,
        fill=(255, 224, 130, 255), stroke_fill=(56, 20, 14, 255), stroke_width=2,
    )
    patch_rect(
        im, (26, 106, 256, 124), "活动期间：长期开放",
        bg_mode="solid", bg_color=(96, 56, 32, 255), max_size=12,
        fill=(255, 220, 112, 255),
    )
    patch_rect(
        im, (18, 128, 264, 194),
        "引导石大人为大家准备了每日好礼！\n每天在线满60分钟即可轻松领取，\n通关推荐地下城额外累计5分钟！",
        bg_mode="solid", bg_color=(96, 56, 32, 255), max_size=11,
        fill=(248, 238, 220, 255), bold=False, line_spacing=3,
    )
    patch_rect(
        im, (48, 202, 234, 222), "小引导石的礼物列表",
        bg_mode="solid", bg_color=(96, 56, 32, 255), max_size=14,
        fill=(255, 245, 220, 255),
    )
    patch_rect(
        im, (60, 338, 222, 358), "引导石大人的累计礼物",
        bg_mode="solid", bg_color=(62, 34, 18, 255), max_size=14,
        fill=(255, 245, 220, 255),
    )
    patch_rect(
        im, (52, 380, 92, 416), "签到\n5次",
        bg_mode="solid", bg_color=(62, 34, 18, 255), max_size=13,
        fill=(246, 174, 96, 255),
    )
    patch_rect(
        im, (140, 380, 180, 416), "签到\n10次",
        bg_mode="solid", bg_color=(62, 34, 18, 255), max_size=13,
        fill=(246, 174, 96, 255),
    )
    return im


def _patch_525_security_ev_0(im: Image.Image) -> Image.Image:
    # 0804_securityevent_eventui.img #0 (268x330)
    patch_rect(
        im, (110, 4, 260, 72), "守护安全！\n领取好礼！",
        bg_mode="solid", bg_color=(26, 52, 122, 255), max_size=24,
        fill=(255, 255, 255, 255), stroke_fill=(14, 34, 92, 255), stroke_width=2,
    )
    patch_rect(
        im, (108, 70, 260, 116), "守护您的珍贵账号！\n致敬坚持安全防护的冒险家",
        bg_mode="solid", bg_color=(36, 62, 134, 255), max_size=11,
        fill=(228, 242, 255, 255), bold=False, line_spacing=3,
    )
    patch_rect(
        im, (50, 130, 232, 168), "根据您的账号安全等级\n准备了【安全印章】好礼！",
        bg_mode="edge_v", bg_pad=2, max_size=12,
        fill=(24, 52, 110, 255), bold=True, line_spacing=3,
    )
    patch_rect(
        im, (76, 176, 206, 198), "当前我的安全等级",
        bg_mode="edge_v", bg_pad=2, max_size=14,
        fill=(255, 255, 255, 255), stroke_fill=(20, 72, 140, 255), stroke_width=2,
    )
    patch_rect(
        im, (14, 284, 254, 322), "领取的印章可在NPC赛丽亚【安全印章商店】\n查看并兑换丰厚奖励！",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(255, 255, 255, 255), stroke_fill=(18, 62, 120, 230), stroke_width=1,
        bold=False, line_spacing=3,
    )
    return im


def _patch_525_security_cal_0(im: Image.Image) -> Image.Image:
    # 0804_securityevent_calendarui.img #0 (268x330)
    patch_rect(
        im, (110, 4, 260, 72), "守护安全！\n领取好礼！",
        bg_mode="solid", bg_color=(26, 52, 122, 255), max_size=24,
        fill=(255, 255, 255, 255), stroke_fill=(14, 34, 92, 255), stroke_width=2,
    )
    patch_rect(
        im, (108, 70, 260, 116), "开启账号安全防护服务，\n让您的冒险之旅更加安心！",
        bg_mode="solid", bg_color=(36, 62, 134, 255), max_size=11,
        fill=(228, 242, 255, 255), bold=False, line_spacing=3,
    )
    fill_sampled_bg(im, (214, 128, 244, 178), mode="edge_v", pad=2)
    patch_rect(
        im, (28, 128, 218, 224),
        "开启安全防护提升安全等级，\n每日可领取15个【安全印章】！\n在NPC赛丽亚【安全印章商店】\n即可兑换各类珍稀奖励！",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(18, 46, 102, 255), bold=True, line_spacing=4,
    )
    patch_rect(
        im, (62, 236, 220, 256), "安全印章商店主要奖励",
        bg_mode="edge_v", bg_pad=2, max_size=13,
        fill=(255, 255, 255, 255), stroke_fill=(20, 72, 140, 255), stroke_width=2,
    )
    return im


def _patch_607_newbi_0(im: Image.Image) -> Image.Image:
    # 0317_newbi.img #0 (268x356)
    card_bg = (218, 220, 224, 255)
    patch_rect(
        im, (8, 16, 206, 46), "新手/回归冒险家福利",
        bg_mode="edge_v", bg_pad=2, max_size=19,
        fill=(255, 255, 255, 255), stroke_fill=(26, 78, 148, 255), stroke_width=2,
    )
    patch_rect(
        im, (8, 48, 206, 66), "活动期间：长期开放",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(24, 52, 92, 255), align="left",
    )
    # Card 1
    patch_rect(
        im, (14, 80, 206, 102), "全新冒险之路 · 长期开放",
        bg_mode="solid", bg_color=card_bg, max_size=13,
        fill=(30, 62, 118, 255), align="left",
    )
    patch_rect(
        im, (14, 104, 218, 144), "通关推荐地下城收集冒险图鉴，\n掉落概率大幅提升！",
        bg_mode="solid", bg_color=card_bg, max_size=11,
        fill=(55, 62, 74, 255), align="left", bold=False, line_spacing=3,
    )
    # Card 2 (keep characters on right x >= 186)
    patch_rect(
        im, (14, 158, 206, 180), "精锐队员租借 · 长期开放",
        bg_mode="solid", bg_color=card_bg, max_size=13,
        fill=(30, 62, 118, 255), align="left",
    )
    patch_rect(
        im, (14, 182, 186, 224), "小队模式人手不足？\n免费租借精锐队员助战！",
        bg_mode="solid", bg_color=card_bg, max_size=11,
        fill=(55, 62, 74, 255), align="left", bold=False, line_spacing=3,
    )
    # Card 3 (keep green check stamp on right x >= 198)
    patch_rect(
        im, (14, 246, 214, 268), "每日签到福利 · 长期开放",
        bg_mode="solid", bg_color=card_bg, max_size=13,
        fill=(30, 62, 118, 255), align="left",
    )
    patch_rect(
        im, (14, 270, 196, 312), "参与每日签到活动，\n指定天数获赠额外好礼！",
        bg_mode="solid", bg_color=card_bg, max_size=11,
        fill=(55, 62, 74, 255), align="left", bold=False, line_spacing=3,
    )
    return im


def _patch_602_lialab_cal_0(im: Image.Image) -> Image.Image:
    # 210902_lialab2_calendar.img #0 (324x440)
    patch_rect(
        im, (22, 10, 302, 74), "利亚的特别\n魔盒实验室 II",
        bg_mode="edge_v", bg_pad=2, max_size=24,
        fill=(235, 248, 255, 255), stroke_fill=(14, 48, 92, 255), stroke_width=2,
    )
    patch_rect(
        im, (84, 78, 240, 96), "长期开放",
        bg_mode="edge_v", bg_pad=2, max_size=12,
        fill=(140, 226, 255, 255),
    )
    patch_rect(
        im, (42, 128, 282, 148), "▪ 利亚的特别魔盒商店 ▪",
        bg_mode="solid", bg_color=(14, 40, 74, 255), max_size=14,
        fill=(140, 236, 255, 255),
    )
    patch_rect(
        im, (14, 150, 310, 248),
        "“成功实验的魔盒正在上架，快来看看吧！”\n"
        "将各类玩法的不可交易道具变为账号绑定！\n"
        "可在飞空艇左侧的利亚特别魔盒商店购买\n"
        "各类材料魔盒，助力角色快速毕业。",
        bg_mode="solid", bg_color=(14, 40, 74, 255), max_size=11,
        fill=(216, 240, 255, 255), bold=False, line_spacing=4,
    )
    patch_rect(
        im, (42, 266, 282, 286), "▪ 利亚的特别魔盒实验室 ▪",
        bg_mode="solid", bg_color=(14, 40, 74, 255), max_size=14,
        fill=(140, 236, 255, 255),
    )
    patch_rect(
        im, (14, 286, 310, 350),
        "“新魔盒研究正在进行中，急需探索数据！”\n"
        "通关指定地下城后可探索3次，\n"
        "每周可从已保存道具中领取1件心仪奖励。",
        bg_mode="solid", bg_color=(14, 40, 74, 255), max_size=11,
        fill=(216, 240, 255, 255), bold=False, line_spacing=4,
    )
    return im


def _patch_602_lialab_shop_0(im: Image.Image) -> Image.Image:
    # 210902_lialab2_shop.img #0 (348x78) — keep Ria's face on right x >= 264!
    patch_rect(
        im, (6, 8, 264, 42), "利亚的特别魔盒实验室 II",
        bg_mode="edge_v", bg_pad=2, max_size=19,
        fill=(240, 250, 255, 255), stroke_fill=(10, 42, 86, 255), stroke_width=2,
    )
    patch_rect(
        im, (6, 44, 258, 74), "将各类玩法的不可交易道具\n转换为账号绑定的特别机会！",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(165, 235, 255, 255), bold=False, line_spacing=2,
    )
    return im


def _patch_602_lialab_ev_0(im: Image.Image) -> Image.Image:
    # 210902_lialab2_event.img & resource.img #0 (726x480)
    patch_rect(
        im, (140, 101, 244, 118), "魔盒实验室",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(160, 240, 255, 255),
    )
    patch_rect(
        im, (476, 101, 610, 118), "魔盒研究记录",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(160, 240, 255, 255),
    )
    patch_rect(
        im, (406, 195, 496, 214), "已保存道具",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(150, 232, 255, 255),
    )
    patch_rect(
        im, (472, 274, 620, 292), "跨界装置说明",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(160, 240, 255, 255),
    )
    patch_rect(
        im, (472, 357, 514, 372), "1次",
        bg_mode="solid", bg_color=(28, 32, 38, 255), max_size=11,
        fill=(220, 236, 248, 255),
    )
    patch_rect(
        im, (562, 357, 604, 372), "2次",
        bg_mode="solid", bg_color=(28, 32, 38, 255), max_size=11,
        fill=(220, 236, 248, 255),
    )
    return im


def _patch_pickandkeep_cal_0(im: Image.Image) -> Image.Image:
    # pickandkeepevent/calendar.img #0 (324x440)
    patch_rect(
        im, (14, 8, 310, 44), "利亚的特别魔盒实验室",
        bg_mode="edge_v", bg_pad=2, max_size=22,
        fill=(235, 248, 255, 255), stroke_fill=(12, 46, 90, 255), stroke_width=2,
    )
    patch_rect(
        im, (42, 46, 282, 66), "活动期间：长期开放",
        bg_mode="edge_v", bg_pad=2, max_size=12,
        fill=(145, 230, 255, 255),
    )
    patch_rect(
        im, (16, 152, 308, 266),
        "每日在线15分钟即可为魔盒充能，\n最多可使用3次魔盒探索功能！\n"
        "探索到的道具可自由选择排除或保存，\n每周坚持研究还可获得特别回礼！",
        bg_mode="solid", bg_color=(14, 24, 38, 230), max_size=12,
        fill=(228, 242, 255, 255), align="left", bold=False, line_spacing=5,
    )
    patch_rect(
        im, (92, 274, 232, 294), "主要奖励",
        bg_mode="solid", bg_color=(24, 42, 58, 255), max_size=13,
        fill=(170, 244, 255, 255),
    )
    return im


def _patch_614_melody_main_0(im: Image.Image) -> Image.Image:
    # musicnote16t_main.img #0 (720x445)
    patch_rect(
        im, (30, 10, 276, 72), "冒险家之旋律",
        bg_mode="edge_v", bg_pad=2, max_size=28,
        fill=(255, 255, 255, 255), stroke_fill=(44, 72, 150, 255), stroke_width=2,
    )
    patch_rect(
        im, (106, 78, 204, 97), "长期开放",
        bg_mode="solid", bg_color=(32, 60, 92, 255), max_size=12,
        fill=(240, 246, 255, 255), bg_radius=6,
    )
    patch_rect(
        im, (16, 102, 290, 148),
        "庆贺全新冒险篇章开启！\n分享你的故事，为你谱写专属新曲！",
        bg_mode="edge_v", bg_pad=2, max_size=12,
        fill=(32, 50, 76, 255), stroke_fill=(255, 255, 255, 220), stroke_width=1,
        line_spacing=3,
    )
    patch_rect(
        im, (72, 152, 234, 174), "◆ 每周任务 ◆",
        bg_mode="edge_v", bg_pad=2, max_size=14,
        fill=(44, 118, 92, 255), stroke_fill=(255, 255, 255, 220), stroke_width=1,
    )
    for idx, (bx0, bx1) in enumerate([(18, 76), (194, 252), (372, 430), (548, 606)], start=1):
        patch_rect(
            im, (bx0, 386, bx1, 418), f"第{idx}行\n奖励",
            bg_mode="edge_v", bg_pad=2, max_size=13,
            fill=(255, 255, 255, 255), stroke_fill=(32, 72, 130, 220), stroke_width=1,
        )
    patch_rect(
        im, (272, 424, 448, 442), "奖励将通过邮件发放。",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(60, 72, 92, 255), bold=False,
    )
    return im


def _patch_614_melody_cal_0(im: Image.Image) -> Image.Image:
    # musicnote16t_calendar.img #0 (280x345)
    patch_rect(
        im, (18, 10, 262, 70), "冒险家之旋律",
        bg_mode="edge_v", bg_pad=2, max_size=26,
        fill=(255, 255, 255, 255), stroke_fill=(44, 68, 148, 255), stroke_width=2,
    )
    patch_rect(
        im, (88, 76, 192, 95), "长期开放",
        bg_mode="solid", bg_color=(32, 60, 92, 255), max_size=12,
        fill=(240, 246, 255, 255), bg_radius=6,
    )
    patch_rect(
        im, (24, 112, 256, 254),
        "冒险家，听说了吗？\n盛大的冒险庆典即将开启！\n分享你的冒险故事，\n我将为你谱写专属新曲，\n完成旋律即可领取丰厚好礼！",
        bg_mode="solid", bg_color=(24, 46, 56, 255), max_size=12,
        fill=(242, 248, 255, 255), bold=False, line_spacing=5,
    )
    patch_rect(
        im, (20, 288, 62, 326), "主要\n奖励",
        bg_mode="edge_v", bg_pad=2, max_size=13,
        fill=(255, 255, 255, 255), stroke_fill=(32, 68, 128, 220), stroke_width=1,
    )
    return im


def _patch_614_shop_cal_0(im: Image.Image) -> Image.Image:
    # 16th_shopcalender.img #0 (280x335)
    patch_rect(
        im, (8, 8, 272, 54), "周年纪念商店开启！",
        bg_mode="edge_v", bg_pad=2, max_size=24,
        fill=(255, 255, 255, 255), stroke_fill=(28, 88, 148, 255), stroke_width=2,
    )
    patch_rect(
        im, (36, 62, 244, 80), "活动期间：长期开放",
        bg_mode="solid", bg_color=(32, 66, 86, 255), max_size=11,
        fill=(232, 246, 255, 255), bg_radius=6,
    )
    patch_rect(
        im, (26, 102, 254, 214),
        "快来看看吧！\n赫顿玛尔开启周年纪念商店！\n携带周年纪念硬币即可兑换\n各类特别道具！参与活动\n即可轻松获得纪念硬币！",
        bg_mode="solid", bg_color=(20, 44, 54, 255), max_size=12,
        fill=(242, 248, 255, 255), bold=False, line_spacing=4,
    )
    patch_rect(
        im, (26, 246, 66, 284), "主要\n奖励",
        bg_mode="solid", bg_color=(42, 162, 206, 255), max_size=13,
        fill=(255, 255, 255, 255),
    )
    return im


def _patch_512_mining_1(im: Image.Image) -> Image.Image:
    # dungeonmining_evnet.img #1 (597x87)
    patch_rect(
        im, (8, 2, 590, 56), "地下城挖矿大作战！",
        bg_mode="clear", max_size=40,
        fill=(210, 246, 92, 255), stroke_fill=(40, 26, 10, 255), stroke_width=3,
        shadow=(2, 3, (20, 14, 6, 220)),
    )
    patch_rect(
        im, (228, 61, 382, 81), "长期开放",
        bg_mode="solid", bg_color=(230, 152, 74, 255), max_size=14,
        fill=(48, 26, 12, 255),
    )
    return im


def _patch_512_mining_2(im: Image.Image) -> Image.Image:
    # dungeonmining_evnet.img #2 (723x134) — keep pickaxe icons untouched!
    patch_rect(
        im, (254, 18, 386, 44), "当前持有",
        bg_mode="solid", bg_color=(26, 20, 14, 255), max_size=18,
        fill=(252, 186, 86, 255), align="right",
    )
    patch_rect(
        im, (104, 62, 242, 88), "登录 3 次",
        bg_mode="solid", bg_color=(26, 20, 14, 255), max_size=16,
        fill=(242, 198, 122, 255), align="left",
    )
    patch_rect(
        im, (104, 100, 242, 128), "在线 30 分钟",
        bg_mode="solid", bg_color=(26, 20, 14, 255), max_size=16,
        fill=(242, 198, 122, 255), align="left",
    )
    patch_rect(
        im, (366, 56, 518, 90), "推荐地下城 20 次",
        bg_mode="solid", bg_color=(26, 20, 14, 255), max_size=16,
        fill=(242, 198, 122, 255), align="left",
    )
    patch_rect(
        im, (366, 100, 518, 128), "通关团本 1 次",
        bg_mode="solid", bg_color=(26, 20, 14, 255), max_size=16,
        fill=(242, 198, 122, 255), align="left",
    )
    return im


def _patch_512_mining_20(im: Image.Image) -> Image.Image:
    # dungeonmining_evnet.img #20 (57x15): transparent green "Complete" badge on mined nodes
    return patch_rect(
        im,
        (0, 0, im.width, im.height),
        "已完成",
        bg_mode="clear",
        max_size=13,
        min_size=9,
        fill=(131, 244, 96, 255),
        stroke_fill=(14, 24, 10, 255),
        stroke_width=1,
        bold=True,
    )


def _patch_512_mining_21(im: Image.Image) -> Image.Image:
    # dungeonmining_evnet.img #21 (73x34): tilted white paper ribbon with orange right stripe
    # and drop shadow, overlaid on completed weekly missions to cover the pickaxe reward.
    out = im.copy().convert("RGBA")
    arr = np.asarray(out)
    white_mask = (
        (arr[:, :, 3] > 230)
        & (arr[:, :, 0] > 210)
        & (arr[:, :, 1] > 210)
        & (arr[:, :, 2] > 210)
    )
    if white_mask.any():
        med = np.median(arr[white_mask], axis=0).astype(int)
        paper_color = (int(med[0]), int(med[1]), int(med[2]), 255)
    else:
        paper_color = (235, 235, 235, 255)

    # Erase only the brown "Complete" text strictly inside the tilted white ribbon interior,
    # preserving 100% of the outer slanted edges, orange tab on the right, and drop shadow.
    px = out.load()
    w, h = out.size
    for x in range(2, min(w, 62)):
        y_top = 9.0 - 0.12 * (x - 5)
        y_bot = 27.0 - 0.12 * (x - 5)
        for y in range(max(0, int(round(y_top + 1.5))), min(h, int(round(y_bot - 1.0)))):
            if x >= 58.0 + 0.12 * y:
                continue
            r, g, b, a = px[x, y]
            # Keep any orange right-tab pixel untouched
            if a > 200 and not (r > 170 and (r - b) > 70):
                px[x, y] = paper_color

    # Render crisp dark-brown "已完成" rotated +6.8° CCW to match the native ribbon tilt
    text_layer = Image.new("RGBA", out.size, (0, 0, 0, 0))
    draw_fitted_text(
        text_layer,
        (6, 6, 56, 24),
        "已完成",
        max_size=14,
        min_size=10,
        fill=(82, 56, 45, 255),
        bold=True,
    )
    rotated = text_layer.rotate(6.8, resample=Image.Resampling.BICUBIC, center=(31, 15))
    out.alpha_composite(rotated)
    return out


def _patch_512_mining_cal_0(im: Image.Image) -> Image.Image:
    # dungeonmining_calendar.img #0 (278x389)
    patch_rect(
        im, (8, 4, 270, 74), "地下城挖矿\n大作战！",
        bg_mode="edge_v", bg_pad=2, max_size=26,
        fill=(216, 248, 96, 255), stroke_fill=(46, 28, 10, 255), stroke_width=3,
    )
    patch_rect(
        im, (66, 82, 212, 102), "长期开放",
        bg_mode="row_lr", bg_pad=2, max_size=13,
        fill=(48, 26, 12, 255),
    )
    # Keep character art on left (x <= 94)
    patch_rect(
        im, (94, 114, 272, 214),
        "冒险家，我们在地下城\n发现了神秘藏宝图！\n完成每周任务守护矿工，\n一起挖掘丰厚宝藏吧！",
        bg_mode="edge_v", bg_pad=2, max_size=12,
        fill=(48, 30, 16, 255), bold=True, line_spacing=4,
    )
    return im


def _patch_367_kitty_0(im: Image.Image) -> Image.Image:
    # 210422_kittykingdomattendance.img #0 (300x452)
    patch_rect(
        im, (30, 8, 270, 78), "猫咪王国\n签到与燃烧！",
        bg_mode="edge_v", bg_pad=2, max_size=25,
        fill=(255, 242, 118, 255), stroke_fill=(24, 92, 108, 255), stroke_width=3,
    )
    patch_rect(
        im, (24, 82, 276, 97), "活动期间：长期开放",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(255, 255, 255, 255), stroke_fill=(14, 78, 94, 230), stroke_width=1,
    )
    patch_rect(
        im, (12, 98, 288, 115), "周末及节假日在线10分钟即可领取好礼！",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(255, 248, 170, 255), stroke_fill=(14, 78, 94, 230), stroke_width=1,
    )
    patch_rect(
        im, (88, 121, 212, 141), "在线任务",
        bg_mode="solid", bg_color=(248, 198, 86, 255), max_size=14,
        fill=(96, 48, 18, 255),
    )
    patch_rect(
        im, (88, 329, 212, 349), "累计任务",
        bg_mode="solid", bg_color=(248, 198, 86, 255), max_size=14,
        fill=(96, 48, 18, 255),
    )
    for row_y0, row_y1 in [(360, 380), (396, 416)]:
        patch_rect(
            im, (52, row_y0, 144, row_y1), "领取在线奖励",
            bg_mode="solid", bg_color=(252, 244, 234, 255), max_size=12,
            fill=(108, 56, 24, 255), align="left",
        )
        patch_rect(
            im, (176, row_y0, 198, row_y1), "次",
            bg_mode="solid", bg_color=(252, 244, 234, 255), max_size=12,
            fill=(116, 86, 66, 255),
        )
        patch_rect(
            im, (212, row_y0, 234, row_y1), "次",
            bg_mode="solid", bg_color=(252, 244, 234, 255), max_size=12,
            fill=(116, 86, 66, 255),
        )
    # Keep envelope icon at x=78..92 untouched
    patch_rect(
        im, (94, 433, 242, 449), "奖励将通过邮件发放",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(255, 255, 255, 255), stroke_fill=(16, 84, 100, 220), stroke_width=1,
        align="left",
    )
    return im


def _patch_367_kitty_13(im: Image.Image) -> Image.Image:
    # 210422_kittykingdomattendance.img #13 (300x452)
    patch_rect(
        im, (30, 8, 270, 78), "猫咪王国\n签到与燃烧！",
        bg_mode="edge_v", bg_pad=2, max_size=25,
        fill=(255, 242, 118, 255), stroke_fill=(24, 92, 108, 255), stroke_width=3,
    )
    patch_rect(
        im, (20, 82, 280, 114), "活动期间：长期开放\n周末及节假日专属福利",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(255, 255, 255, 255), stroke_fill=(14, 78, 94, 230), stroke_width=1,
    )
    patch_rect(
        im, (10, 116, 290, 144), "猫咪王国准备了签到与燃烧双重好礼！\n在线满10分钟即可领取奖励与增益！",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(20, 62, 74, 255), bold=True, line_spacing=2,
    )
    patch_rect(
        im, (82, 150, 218, 170), "猫咪王国燃烧",
        bg_mode="solid", bg_color=(248, 198, 86, 255), max_size=14,
        fill=(96, 48, 18, 255),
    )
    patch_rect(
        im, (52, 176, 248, 234), "技能冷却 ：-20%\n1~85级技能：+1\n抗魔值 ：+100",
        bg_mode="solid", bg_color=(252, 244, 234, 255), max_size=13,
        fill=(186, 52, 34, 255), bold=True, line_spacing=3,
    )
    patch_rect(
        im, (82, 254, 218, 274), "猫咪王国签到",
        bg_mode="solid", bg_color=(248, 198, 86, 255), max_size=14,
        fill=(96, 48, 18, 255),
    )
    patch_rect(
        im, (142, 326, 254, 358), "周末及节假日\n最多领取10次喵！",
        bg_mode="solid", bg_color=(252, 244, 234, 255), max_size=11,
        fill=(96, 52, 24, 255),
    )
    for (rx0, rx1), label, col in [
        ((18, 76), "节日礼", (255, 255, 255, 255)),
        ((82, 154), "特别签到", (255, 255, 255, 255)),
        ((162, 218), "累计3次", (255, 255, 255, 255)),
        ((228, 286), "累计6次", (255, 255, 255, 255)),
    ]:
        patch_rect(
            im, (rx0, 413, rx1, 431), label,
            bg_mode="row_lr", bg_pad=2, max_size=11,
            fill=col, stroke_fill=(35, 35, 45, 220), stroke_width=1,
        )
    return im


def _patch_367_kitty_rental_0(im: Image.Image) -> Image.Image:
    # 210422_kittykingdomrental.img #0 (300x452)
    patch_rect(
        im, (30, 8, 270, 78), "猫咪王国\n装备租借与折扣！",
        bg_mode="edge_v", bg_pad=2, max_size=24,
        fill=(255, 246, 130, 255), stroke_fill=(44, 96, 24, 255), stroke_width=3,
    )
    patch_rect(
        im, (24, 82, 276, 98), "活动期间：长期开放",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(255, 255, 255, 255), stroke_fill=(34, 78, 18, 220), stroke_width=1,
    )
    patch_rect(
        im, (10, 102, 290, 134), "猫咪王国开启装备租借与团本门票折扣！\n每日免费租借装备，半价挑战各大团本！",
        bg_mode="edge_v", bg_pad=2, max_size=11,
        fill=(28, 66, 18, 255), bold=True, line_spacing=2,
    )
    patch_rect(
        im, (80, 140, 220, 160), "猫咪王国折扣",
        bg_mode="solid", bg_color=(248, 198, 86, 255), max_size=14,
        fill=(96, 48, 18, 255),
    )
    patch_rect(
        im, (28, 166, 272, 236), "超时空漩涡 | 普雷·伊希斯 | 希洛克\n团本门票 50% 折扣！\n（包含单人模式）",
        bg_mode="solid", bg_color=(252, 244, 234, 255), max_size=13,
        fill=(196, 48, 30, 255), bold=True, line_spacing=3,
    )
    patch_rect(
        im, (80, 246, 220, 266), "猫咪王国租借",
        bg_mode="solid", bg_color=(248, 198, 86, 255), max_size=14,
        fill=(96, 48, 18, 255),
    )
    patch_rect(
        im, (118, 278, 282, 338), "选择一名角色，即可免费\n租借100级传说全套装备\n以及Buff强化换装！",
        bg_mode="solid", bg_color=(246, 236, 222, 255), max_size=11,
        fill=(92, 52, 26, 255), align="left", line_spacing=3,
    )
    patch_rect(
        im, (14, 348, 286, 382), "前往赛丽亚房间的“露娜”处租借装备！",
        bg_mode="solid", bg_color=(252, 244, 234, 255), max_size=12,
        fill=(28, 112, 118, 255),
    )
    return im


def _patch_500_forge_cal_0(im: Image.Image) -> Image.Image:
    # 20200709_forgeofsouls_calendar.img #0 (332x473)
    patch_rect(
        im, (38, 12, 294, 56), "灵魂之铁砧",
        bg_mode="edge_v", bg_pad=2, max_size=30,
        fill=(255, 206, 68, 255), stroke_fill=(92, 24, 8, 255), stroke_width=3,
    )
    patch_rect(
        im, (96, 58, 236, 76), "长期开放",
        bg_mode="solid", bg_color=(42, 24, 18, 255), max_size=12,
        fill=(248, 226, 178, 255),
    )
    patch_rect(
        im, (144, 102, 314, 198),
        "听说从天而降的巨大\n灵魂之铁砧了吗？\n伴随铁砧降落的灵魂石\n能让武器变得更强！\n要不要来试试看？",
        bg_mode="solid", bg_color=(22, 16, 14, 255), max_size=12,
        fill=(236, 198, 168, 255), align="left", bold=False, line_spacing=3,
    )
    patch_rect(
        im, (162, 230, 296, 264), "凯丽的灵魂强化礼盒",
        bg_mode="solid", bg_color=(24, 18, 14, 255), max_size=13,
        fill=(236, 198, 116, 255),
    )
    patch_rect(
        im, (156, 322, 304, 342), "每日限领 1 次",
        bg_mode="solid", bg_color=(24, 18, 14, 255), max_size=12,
        fill=(226, 210, 188, 255),
    )
    patch_rect(
        im, (24, 432, 310, 464), "提取灵魂之石并应用于武器！",
        bg_mode="solid", bg_color=(20, 16, 14, 255), max_size=13,
        fill=(128, 232, 118, 255),
    )
    return im


def _patch_500_forge_cal_1(im: Image.Image) -> Image.Image:
    # 20200709_forgeofsouls_calendar.img #1 (333x380)
    patch_rect(
        im, (38, 12, 294, 56), "灵魂之铁砧",
        bg_mode="edge_v", bg_pad=2, max_size=30,
        fill=(255, 206, 68, 255), stroke_fill=(92, 24, 8, 255), stroke_width=3,
    )
    patch_rect(
        im, (96, 58, 236, 76), "长期开放",
        bg_mode="solid", bg_color=(42, 24, 18, 255), max_size=12,
        fill=(248, 226, 178, 255),
    )
    patch_rect(
        im, (86, 100, 316, 160),
        "通过不断锻造可提取变换之灵魂石，\n可自由选择强化或锻造作为提取方式。",
        bg_mode="solid", bg_color=(22, 16, 14, 255), max_size=12,
        fill=(236, 198, 168, 255), align="left", bold=False, line_spacing=4,
    )
    return im


def _patch_500_forge_main_0(im: Image.Image) -> Image.Image:
    # 20200709_forgeofsouls.img #0 (382x441) — keep Kiri portrait x <= 72!
    patch_rect(
        im, (76, 10, 336, 52), "灵魂之铁砧",
        bg_mode="edge_v", bg_pad=2, max_size=30,
        fill=(255, 206, 68, 255), stroke_fill=(92, 24, 8, 255), stroke_width=3,
    )
    patch_rect(
        im, (100, 356, 282, 374), "合成灵魂",
        bg_mode="solid", bg_color=(28, 24, 20, 255), max_size=13,
        fill=(232, 214, 184, 255),
    )
    return im


def _patch_500_forge_main_2(im: Image.Image) -> Image.Image:
    # 20200709_forgeofsouls.img #2 (382x530)
    patch_rect(
        im, (76, 10, 336, 52), "灵魂之铁砧",
        bg_mode="edge_v", bg_pad=2, max_size=30,
        fill=(255, 206, 68, 255), stroke_fill=(92, 24, 8, 255), stroke_width=3,
    )
    patch_rect(
        im, (100, 252, 282, 270), "所需材料",
        bg_mode="solid", bg_color=(28, 24, 20, 255), max_size=13,
        fill=(232, 214, 184, 255),
    )
    patch_rect(
        im, (100, 312, 282, 330), "活动任务",
        bg_mode="solid", bg_color=(28, 24, 20, 255), max_size=13,
        fill=(232, 214, 184, 255),
    )
    patch_rect(
        im, (62, 424, 320, 444), "重复任务（强化）",
        bg_mode="solid", bg_color=(28, 24, 20, 255), max_size=13,
        fill=(232, 214, 184, 255),
    )
    patch_rect(
        im, (20, 502, 362, 524), "完成重复任务后，奖励将通过邮件发放。",
        bg_mode="solid", bg_color=(22, 18, 16, 255), max_size=11,
        fill=(216, 198, 174, 255), bold=False,
    )
    return im


def _patch_392_onedayplan_0(im: Image.Image) -> Image.Image:
    # 0906_onedayplan.img #0 (352x490) — keep girl portrait x <= 60!
    patch_rect(
        im, (62, 6, 338, 40), "每日冒险计划",
        bg_mode="edge_v", bg_pad=2, max_size=24,
        fill=(255, 242, 132, 255), stroke_fill=(24, 62, 36, 255), stroke_width=2,
    )
    patch_rect(
        im, (108, 42, 256, 58), "长期开放",
        bg_mode="edge_v", bg_pad=2, max_size=12,
        fill=(152, 248, 148, 255),
    )
    patch_rect(
        im, (8, 62, 344, 80), "今日任务清单！ 选择今日目标领取每日奖励。",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(62, 34, 14, 255), align="left",
    )
    patch_rect(
        im, (10, 212, 336, 230), "未完成的任务可以重新选择并继续进行。",
        bg_mode="solid", bg_color=(36, 26, 20, 255), max_size=11,
        fill=(218, 200, 176, 255), align="left", bold=False,
    )
    patch_rect(
        im, (8, 240, 344, 258), "累计奖励任务！ 累计完成任务领取额外好礼。",
        bg_mode="row_lr", bg_pad=2, max_size=12,
        fill=(20, 56, 48, 255), align="left",
    )
    patch_rect(
        im, (10, 464, 342, 482), "活动期间每个账号最多可完成2次累计任务。",
        bg_mode="solid", bg_color=(34, 34, 38, 255), max_size=11,
        fill=(212, 216, 222, 255), bold=False,
    )
    return im


def _patch_367_prepare_cal_0(im: Image.Image) -> Image.Image:
    # 0628_prepare_cal.img #0 (288x334) — keep character portrait on right x >= 198!
    patch_rect(
        im, (14, 6, 194, 76), "110级\n备战计划",
        bg_mode="edge_v", bg_pad=2, max_size=26,
        fill=(196, 248, 255, 255), stroke_fill=(14, 48, 86, 255), stroke_width=2,
    )
    patch_rect(
        im, (76, 82, 212, 98), "长期开放",
        bg_mode="solid", bg_color=(18, 26, 52, 255), max_size=12,
        fill=(255, 196, 206, 255),
    )
    patch_rect(
        im, (14, 108, 138, 138), "维护前可用",
        bg_mode="solid", bg_color=(24, 134, 178, 255), max_size=13,
        fill=(236, 252, 255, 255),
    )
    patch_rect(
        im, (150, 108, 274, 138), "维护后可用",
        bg_mode="solid", bg_color=(64, 116, 184, 255), max_size=13,
        fill=(236, 248, 255, 255),
    )
    patch_rect(
        im, (100, 150, 188, 186), "今日\n奖励",
        bg_mode="solid", bg_color=(138, 62, 168, 255), max_size=14,
        fill=(255, 255, 255, 255), stroke_fill=(68, 22, 96, 230), stroke_width=1,
    )
    patch_rect(
        im, (100, 196, 188, 232), "明日\n奖励",
        bg_mode="solid", bg_color=(72, 46, 104, 255), max_size=14,
        fill=(224, 206, 242, 255),
    )
    patch_rect(
        im, (82, 314, 240, 330), "奖励将通过邮件发放。",
        bg_mode="solid", bg_color=(12, 22, 46, 255), max_size=11,
        fill=(186, 206, 232, 255), align="left", bold=False,
    )
    return im


def build_localization_plan() -> dict[str, dict[str, dict[int, Callable[[Image.Image], Image.Image]]]]:
    """Return nested mapping: npk_filename -> img_member_name -> {frame_idx: patch_fn}."""
    lialab_ev_patchers: dict[int, Callable[[Image.Image], Image.Image]] = {
        0: _patch_602_lialab_ev_0,
        1: make_button_patcher("探索范围", fill=(180, 242, 255, 255), max_size=12, keep_left=2, keep_right=2, keep_top=2, keep_bottom=2, bg_mode="solid", bg_color=(0, 0, 0, 255)),
        **button_group(range(2, 6), "探索", fill=(230, 250, 255, 255), max_size=14),
        **button_group(range(6, 10), "保存", fill=(230, 250, 255, 255), max_size=13),
        **button_group(range(10, 14), "排除", fill=(230, 250, 255, 255), max_size=13),
        **button_group(range(14, 18), "跨界", fill=(230, 250, 255, 255), max_size=13),
        **button_group(range(18, 22), "领取", fill=(230, 250, 255, 255), max_size=13),
        25: make_button_patcher("排除", fill=(255, 210, 210, 255), max_size=12, keep_left=1, keep_right=1, keep_top=3, keep_bottom=3),
        26: make_button_patcher("保存", fill=(210, 255, 220, 255), max_size=12, keep_left=1, keep_right=1, keep_top=3, keep_bottom=3),
    }

    return {
        "sprite_live_event_kor_2022_0401_reversehottime.NPK": {
            "sprite/live/event/kor/2022/0401_reversehottime/0401_reversehottime.img": {
                0: _patch_520_reversehottime_0,
                **button_group(range(3, 7), "领取", fill=(236, 246, 255, 255), max_size=13),
            },
        },
        "sprite_interface2_ui_eventcalender.NPK": {
            "sprite/interface2/ui/eventcalender/eventcalender.img": {
                13: make_button_patcher("新", fill=(255, 255, 255, 255), max_size=10, keep_left=2, keep_right=2, keep_top=1, keep_bottom=1, bg_mode="solid"),
                14: make_button_patcher("查看", fill=(255, 255, 255, 255), max_size=10, keep_left=2, keep_right=2, keep_top=1, keep_bottom=1, bg_mode="solid"),
                # Keep Seria portrait on left completely uncovered!
                22: lambda im: patch_rect(
                    im, (27, 5, 335, 29), "查看当前账号的活动材料！",
                    bg_mode="edge_v", bg_pad=2, max_size=13, fill=(248, 232, 184, 255),
                ),
                27: lambda im: patch_rect(
                    im, (36, 10, 335, 53), "查看当前账号的活动材料！",
                    bg_mode="edge_v", bg_pad=2, max_size=14, fill=(248, 232, 184, 255),
                ),
            },
        },
        "sprite_interface2_ui_eventlist.NPK": {
            "sprite/interface2/ui/eventlist/event_window.img": {
                8: make_button_patcher("点击", fill=(255, 255, 255, 255), max_size=10, keep_left=2, keep_right=2, keep_top=1, keep_bottom=1, bg_mode="solid"),
                10: make_button_patcher("点击", fill=(255, 255, 255, 255), max_size=10, keep_left=2, keep_right=2, keep_top=1, keep_bottom=1, bg_mode="solid"),
                # Keep CERA coin icon on left (x=0..28)!
                **button_group(range(11, 15), "购买", fill=(255, 236, 170, 255), max_size=13, keep_left=28, keep_right=6, keep_top=4, keep_bottom=4),
                **button_group(range(20, 24), "积分商城", fill=(255, 236, 180, 255), max_size=13, keep_left=6, keep_right=6, keep_top=4, keep_bottom=4),
            },
        },
        "sprite_live_else_univ_2022_0712_danji.NPK": {
            "sprite/live/else/univ/2022/0712_danji/0712_danji.img": {
                **button_group(range(13, 17), "开启(空格)", fill=(255, 242, 198, 255), stroke_fill=None, stroke_width=0, max_size=13, keep_left=6, keep_right=6, keep_top=4, keep_bottom=4),
            },
            "sprite/live/else/univ/2022/0712_danji/0712_danji_calendar.img": {
                0: _patch_danji_cal_0,
                1: _patch_danji_cal_1,
            },
            "sprite/live/else/univ/2022/0712_danji/danji_month_cal.img": {
                0: _patch_danji_month_cal_0,
            },
        },
        "sprite_interface2_event_everydayconnect.NPK": {
            "sprite/interface2/event/everydayconnect/everydayconnect.img": {
                0: _patch_everyday_0,
                7: make_button_patcher("已完成", fill=(255, 242, 148, 255), max_size=11, keep_left=2, keep_right=2, keep_top=2, keep_bottom=2, bg_mode="solid"),
            },
            "sprite/interface2/event/everydayconnect/everydayconnect_calender.img": {
                0: _patch_everyday_cal_0,
                **button_group(range(4, 8), "立即签到！", fill=(255, 248, 210, 255), max_size=13),
            },
            "sprite/interface2/event/everydayconnect/mainbanner.img": {
                0: _patch_everyday_mainbanner("每日签到盛典！"),
                1: _patch_everyday_mainbanner("金星签到盛典！"),
            },
            "sprite/interface2/event/everydayconnect/calendarbanner.img": {
                0: _patch_everyday_calbanner("每日签到盛典！"),
                1: _patch_everyday_calbanner("金星签到盛典！"),
            },
        },
        "sprite_live_event_kor_2021_1202_dailycheck.NPK": {
            "sprite/live/event/kor/2021/1202_dailycheck/1202_dailycheck_ui.img": {
                0: _patch_619_dailycheck_ui_0,
                **button_group(range(7, 11), "领取礼物", fill=(255, 248, 224, 255), max_size=13),
                **button_group(range(11, 15), "重置礼物", fill=(242, 246, 255, 255), max_size=13),
                **button_group(range(15, 19), "领取", fill=(255, 248, 224, 255), max_size=13),
            },
            "sprite/live/event/kor/2021/1202_dailycheck/1202_dailycheck_calendar.img": {
                0: _patch_619_dailycheck_cal_0,
            },
        },
        "sprite_live_event_kor_2022_0804_securityevent.NPK": {
            "sprite/live/event/kor/2022/0804_securityevent/0804_securityevent_eventui.img": {
                0: _patch_525_security_ev_0,
                **button_group(range(1, 5), "领取", fill=(255, 255, 255, 255), max_size=13),
            },
            "sprite/live/event/kor/2022/0804_securityevent/0804_securityevent_calendarui.img": {
                0: _patch_525_security_cal_0,
                **button_group(range(1, 5), "开通安全防护", fill=(255, 255, 255, 255), max_size=13),
            },
        },
        "sprite_live_event_kor_2022_0317_newbi.NPK": {
            "sprite/live/event/kor/2022/0317_newbi/0317_newbi.img": {
                0: _patch_607_newbi_0,
                1: lambda im: patch_rect(im, (14, 10, 238, 47), "活动已结束。", bg_mode="solid", bg_color=(36, 40, 48, 215), max_size=14, fill=(240, 244, 250, 255)),
                2: lambda im: patch_rect(im, (14, 14, 238, 56), "活动已结束。", bg_mode="solid", bg_color=(36, 40, 48, 215), max_size=14, fill=(240, 244, 250, 255)),
                **button_group(range(3, 7), "查看全部福利 >", fill=(255, 255, 255, 255), max_size=13),
            },
        },
        "sprite_live_event_kor_2021_0902_lialab2.NPK": {
            "sprite/live/event/kor/2021/0902_lialab2/210902_lialab2_calendar.img": {
                0: _patch_602_lialab_cal_0,
                **button_group(range(1, 5), "前往商店", fill=(235, 250, 255, 255), max_size=13),
                **button_group(range(5, 9), "前往魔盒实验", fill=(235, 250, 255, 255), max_size=13),
            },
            "sprite/live/event/kor/2021/0902_lialab2/210902_lialab2_shop.img": {
                0: _patch_602_lialab_shop_0,
            },
        },
        "sprite_interface2_event_20200903_pickandkeepevent.NPK": {
            "sprite/live/event/kor/2021/0902_lialab2/210902_lialab2_event.img": lialab_ev_patchers,
            "sprite/interface2/event/20200903_pickandkeepevent/resource.img": lialab_ev_patchers,
            "sprite/interface2/event/20200903_pickandkeepevent/calendar.img": {
                0: _patch_pickandkeep_cal_0,
                **button_group(range(1, 5), "前往实验室", fill=(240, 255, 245, 255), max_size=12),
            },
        },
        "sprite_live_event_kor_2021_0805_melodyforadventurers.NPK": {
            "sprite/live/event/kor/2021/0805_melodyforadventurers/musicnote16t_main.img": {
                0: _patch_614_melody_main_0,
                **button_group(range(1, 5), "领取", fill=(255, 255, 255, 255), max_size=13),
                5: make_button_patcher("已完成", fill=(255, 248, 175, 255), max_size=12, keep_left=3, keep_right=3, keep_top=3, keep_bottom=3),
                36: make_button_patcher("已完成", fill=(255, 248, 175, 255), max_size=15, keep_left=6, keep_right=6, keep_top=6, keep_bottom=6),
            },
            "sprite/live/event/kor/2021/0805_melodyforadventurers/musicnote16t_calendar.img": {
                0: _patch_614_melody_cal_0,
            },
            "sprite/live/event/kor/2021/0805_melodyforadventurers/16th_shopcalender.img": {
                0: _patch_614_shop_cal_0,
                **button_group(range(1, 5), "前往周年纪念商店！", fill=(42, 36, 16, 255), stroke_fill=None, stroke_width=0, max_size=14),
            },
        },
        "sprite_live_event_kor_2021_1014_dungeonmining.NPK": {
            "sprite/live/event/kor/2021/1014_dungeonmining/dungeonmining_evnet.img": {
                1: _patch_512_mining_1,
                2: _patch_512_mining_2,
                **button_group(range(12, 16), "挖矿", fill=(255, 244, 210, 255), max_size=12, keep_left=4, keep_right=4, keep_top=3, keep_bottom=5),
                **button_group(range(16, 20), "开采", fill=(255, 244, 210, 255), max_size=13, keep_left=4, keep_right=4, keep_top=3, keep_bottom=5),
                20: _patch_512_mining_20,
                21: _patch_512_mining_21,
            },
            "sprite/live/event/kor/2021/1014_dungeonmining/dungeonmining_calendar.img": {
                0: _patch_512_mining_cal_0,
            },
        },
        "sprite_interface2_event_20210422_kittykingdom.NPK": {
            "sprite/interface2/event/20210422_kittykingdom/210422_kittykingdomattendance.img": {
                0: _patch_367_kitty_0,
                **button_group(range(1, 5), "领取", fill=(255, 255, 255, 255), max_size=12, keep_left=3, keep_right=3, keep_top=2, keep_bottom=2),
                8: make_button_patcher("奖励", fill=(255, 248, 175, 255), max_size=11, keep_left=2, keep_right=2, keep_top=1, keep_bottom=1, bg_mode="solid"),
                12: lambda im: patch_rect(im, (14, 18, 260, 66), "今天不是活动参与日喵！", bg_mode="solid", max_size=15, fill=(255, 246, 224, 255)),
                13: _patch_367_kitty_13,
            },
            "sprite/interface2/event/20210422_kittykingdom/210422_kittykingdomrental.img": {
                0: _patch_367_kitty_rental_0,
                **button_group(range(1, 5), "前往露娜处", fill=(255, 255, 255, 255), max_size=14),
            },
        },
        "sprite_interface2_event_20200709_forgeofsouls.NPK": {
            "sprite/interface2/event/20200709_forgeofsouls/20200709_forgeofsouls_calendar.img": {
                0: _patch_500_forge_cal_0,
                1: _patch_500_forge_cal_1,
            },
            "sprite/interface2/event/20200709_forgeofsouls/20200709_forgeofsouls.img": {
                0: _patch_500_forge_main_0,
                2: _patch_500_forge_main_2,
            },
        },
        "sprite_live_event_univ_2022_0906_onedayplan.NPK": {
            "sprite/live/event/univ/2022/0906_onedayplan/0906_onedayplan.img": {
                0: _patch_392_onedayplan_0,
                4: lambda im: patch_rect(im, (4, 46, 76, 72), "已完成", bg_mode="edge_v", bg_pad=2, max_size=15, fill=(255, 255, 255, 255), stroke_fill=(130, 82, 16, 230), stroke_width=1),
                7: lambda im: patch_rect(im, (124, 6, 228, 36), "已完成", bg_mode="row_lr", bg_pad=2, max_size=16, fill=(255, 255, 255, 255), stroke_fill=(14, 118, 66, 230), stroke_width=1),
            },
        },
        "sprite_live_event_univ_2022_0628_prepare.NPK": {
            "sprite/live/event/univ/2022/0628_prepare/0628_prepare_cal.img": {
                0: _patch_367_prepare_cal_0,
                **button_group(range(1, 5), "每日签到", fill=(255, 255, 255, 255), max_size=14),
                5: lambda im: patch_rect(im, (10, 6, 262, 36), "新版本 · 全新征程即将开启！", bg_mode="row_lr", bg_pad=2, max_size=15, fill=(224, 210, 255, 255), stroke_fill=(44, 22, 82, 230), stroke_width=1),
            },
        },
    }


@dataclass(frozen=True)
class BuildReport:
    npk_name: str
    img_count: int
    frame_count: int
    out_path: Path
    sha256: str


def _save_preview_sheet(
    title: str,
    rendered_frames: list[tuple[str, int, Image.Image]],
    out_png: Path,
) -> None:
    if not rendered_frames:
        return
    max_w = max(920, max(im.width for _, _, im in rendered_frames) + 40)
    x, y, row_h = 12, 28, 0
    placed = []
    for img_name, idx, im in rendered_frames:
        if x + im.width + 12 > max_w and x > 12:
            x = 12
            y += row_h + 24
            row_h = 0
        placed.append((x, y, img_name, idx, im))
        x += im.width + 12
        row_h = max(row_h, im.height)
    canvas = Image.new("RGBA", (max_w, y + row_h + 28), (26, 28, 36, 255))
    d = ImageDraw.Draw(canvas)
    d.text((12, 6), title, fill=(255, 220, 120))
    for px, py, img_name, idx, im in placed:
        d.rectangle([px - 1, py - 1, px + im.width, py + im.height], outline=(90, 145, 210))
        canvas.alpha_composite(im, (px, py))
        short = Path(img_name).name
        d.text((px, py + im.height + 2), f"{short} #{idx} ({im.width}x{im.height})", fill=(215, 220, 230))
    out_png.parent.mkdir(parents=True, exist_ok=True)
    canvas.save(out_png)


def build_all(
    source_packs_dir: Path,
    build_dir: Path,
    preview_dir: Path | None = None,
    backup_dir: Path | None = None,
) -> list[BuildReport]:
    """Build localized copies of all planned NPKs using clean original sources (backup_dir preferred if present)."""
    plan = build_localization_plan()
    build_dir.mkdir(parents=True, exist_ok=True)
    reports: list[BuildReport] = []
    stats: dict[str, int] = {}
    for npk_name, img_specs in plan.items():
        # Always read from original backup if it already exists so repeated runs stay idempotent!
        src = (backup_dir / npk_name) if (backup_dir and (backup_dir / npk_name).is_file()) else (source_packs_dir / npk_name)
        if not src.is_file():
            raise FileNotFoundError(f"Missing source NPK: {src}")
        rebuilt_npk, preview_items = patch_npk_in_place(src, img_specs, stats=stats)
        frame_total = len(preview_items)
        out_path = build_dir / npk_name
        out_path.write_bytes(rebuilt_npk)
        # Verify rebuilt NPK matches original index layout 100% & every patched IMG decodes cleanly
        if atlas.index(out_path) != atlas.index(src):
            raise ValueError(f"NPK index table drifted for {npk_name}")
        for img_name in img_specs:
            atlas.split_img(atlas.member(out_path, img_name))
        if preview_dir is not None:
            _save_preview_sheet(npk_name, preview_items, preview_dir / f"{Path(npk_name).stem}.png")
        reports.append(
            BuildReport(
                npk_name=npk_name,
                img_count=len(img_specs),
                frame_count=frame_total,
                out_path=out_path,
                sha256=atlas.digest(out_path),
            )
        )
    return reports


def is_dfo_running() -> bool:
    if sys.platform != "win32":
        return False
    res = subprocess.run(
        ["tasklist", "/FI", "IMAGENAME eq DFO.exe", "/NH"],
        capture_output=True,
        text=True,
        check=False,
    )
    return "DFO.exe" in res.stdout


def install_all(
    packs_dir: Path,
    build_dir: Path,
    backup_dir: Path,
    allow_while_running: bool = False,
) -> list[BuildReport]:
    if not allow_while_running and is_dfo_running():
        raise RuntimeError("DFO.exe is currently running; close the client before installing localized NPKs.")
    backup_dir.mkdir(parents=True, exist_ok=True)
    manifest_path = backup_dir / "manifest.json"
    manifest: dict[str, dict[str, str]] = (
        json.loads(manifest_path.read_text(encoding="utf-8"))
        if manifest_path.is_file()
        else {}
    )
    # 1. Backup untouched originals first (never overwrite existing backup!)
    plan = build_localization_plan()
    for npk_name in plan:
        live = packs_dir / npk_name
        bak = backup_dir / npk_name
        if not live.is_file():
            raise FileNotFoundError(f"Live NPK missing: {live}")
        if not bak.is_file():
            shutil.copy2(live, bak)
            manifest[npk_name] = {
                "original_sha256": atlas.digest(bak),
                "installed_from": str(live),
            }
    manifest_path.write_text(json.dumps(manifest, indent=2, ensure_ascii=False), encoding="utf-8")

    # 2. Build fresh localized NPKs strictly from clean backups
    reports = build_all(packs_dir, build_dir, preview_dir=None, backup_dir=backup_dir)

    # 3. Install atomically and verify SHA-256
    for rep in reports:
        dest = packs_dir / rep.npk_name
        shutil.copy2(rep.out_path, dest)
        if atlas.digest(dest) != rep.sha256:
            raise IOError(f"SHA-256 verification failed after installing {dest}")
        manifest.setdefault(rep.npk_name, {})["localized_sha256"] = rep.sha256
    manifest_path.write_text(json.dumps(manifest, indent=2, ensure_ascii=False), encoding="utf-8")
    return reports


def apply_staged_if_pending(
    packs_dir: Path = DEFAULT_CLIENT_PACKS,
    build_dir: Path = DEFAULT_BUILD_DIR,
    backup_dir: Path = DEFAULT_BACKUP_DIR,
) -> str | None:
    """Install any staged localized NPKs from `build_dir` whose SHA-256 differs from live `packs_dir`."""
    if not build_dir.is_dir() or not packs_dir.is_dir():
        return None
    plan = build_localization_plan()
    staged_list = [npk for npk in plan if (build_dir / npk).is_file()]
    if not staged_list:
        return None
    pending: list[tuple[str, Path, Path, str]] = []
    for npk_name in staged_list:
        src = build_dir / npk_name
        dst = packs_dir / npk_name
        if not dst.is_file():
            continue
        src_sha = atlas.digest(src)
        if atlas.digest(dst) != src_sha:
            pending.append((npk_name, src, dst, src_sha))
    if not pending:
        return None
    if is_dfo_running():
        return None
    backup_dir.mkdir(parents=True, exist_ok=True)
    manifest_path = backup_dir / "manifest.json"
    manifest: dict[str, dict[str, str]] = (
        json.loads(manifest_path.read_text(encoding="utf-8"))
        if manifest_path.is_file()
        else {}
    )
    for npk_name, src, dst, src_sha in pending:
        bak = backup_dir / npk_name
        if not bak.is_file():
            shutil.copy2(dst, bak)
            manifest[npk_name] = {
                "original_sha256": atlas.digest(bak),
                "installed_from": str(dst),
            }
        shutil.copy2(src, dst)
        if atlas.digest(dst) != src_sha:
            raise IOError(f"SHA-256 verification failed applying staged {dst}")
        manifest.setdefault(npk_name, {})["localized_sha256"] = src_sha
    manifest_path.write_text(json.dumps(manifest, indent=2, ensure_ascii=False), encoding="utf-8")
    return f"applied {len(pending)} staged localized event UI NPK(s)"


def rollback_all(packs_dir: Path, backup_dir: Path, allow_while_running: bool = False) -> list[str]:
    if not allow_while_running and is_dfo_running():
        raise RuntimeError("DFO.exe is currently running; close the client before rolling back NPKs.")
    manifest_path = backup_dir / "manifest.json"
    if not manifest_path.is_file():
        raise FileNotFoundError(f"Backup manifest not found: {manifest_path}")
    manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
    restored = []
    for npk_name, meta in manifest.items():
        bak = backup_dir / npk_name
        dest = packs_dir / npk_name
        if not bak.is_file():
            raise FileNotFoundError(f"Backup NPK missing: {bak}")
        shutil.copy2(bak, dest)
        if atlas.digest(dest) != meta["original_sha256"]:
            raise IOError(f"SHA-256 mismatch restoring {dest}")
        restored.append(npk_name)
    return restored


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--packs-dir", type=Path, default=DEFAULT_CLIENT_PACKS)
    parser.add_argument("--build-dir", type=Path, default=DEFAULT_BUILD_DIR)
    parser.add_argument("--backup-dir", type=Path, default=DEFAULT_BACKUP_DIR)
    parser.add_argument("--preview-dir", type=Path, default=None)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--build", action="store_true", help="Build localized NPKs into --build-dir without modifying client.")
    mode.add_argument("--install", action="store_true", help="Backup originals and install localized NPKs into --packs-dir.")
    mode.add_argument("--rollback", action="store_true", help="Restore original NPKs from --backup-dir.")
    args = parser.parse_args(argv)

    if args.build:
        reports = build_all(args.packs_dir, args.build_dir, preview_dir=args.preview_dir, backup_dir=args.backup_dir)
        total_imgs = sum(r.img_count for r in reports)
        total_frames = sum(r.frame_count for r in reports)
        print(f"Built {len(reports)} NPKs ({total_imgs} IMGs, {total_frames} frames) into {args.build_dir}")
        for r in reports:
            print(f"  {r.npk_name}: {r.img_count} imgs, {r.frame_count} frames, sha256={r.sha256[:12]}")
        return 0
    if args.install:
        reports = install_all(args.packs_dir, args.build_dir, args.backup_dir)
        total_imgs = sum(r.img_count for r in reports)
        total_frames = sum(r.frame_count for r in reports)
        print(f"Installed {len(reports)} localized NPKs ({total_imgs} IMGs, {total_frames} frames) into {args.packs_dir}")
        print(f"Originals backed up in {args.backup_dir}")
        return 0
    restored = rollback_all(args.packs_dir, args.backup_dir)
    print(f"Restored {len(restored)} original NPKs from {args.backup_dir}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
