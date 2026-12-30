# -*- coding: utf-8 -*-
"""Shared pure-lossless / zopfli strict in-place helpers for US100 dungeon, worldmap & raid UI localization."""
from __future__ import annotations

import hashlib
from pathlib import Path
import shutil
import struct
import sys
import zlib

import numpy as np
from PIL import Image, ImageDraw, ImageFont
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
from us100_core_ui_common import (  # noqa: E402
    FONT_BOLD,
    FONT_REG,
    repack_v5_in_place,
    render_text_ss,
    composite_centered,
    clean_bar_horizontal,
    clean_bar_lerp_h,
    clean_box_solid,
    clean_bar_vertical_edges,
)

US100_PACKS = Path(r"D:\DNF\client\100US\DFO\ImagePacks2")
US115_PACKS = Path(r"D:\DNF\client\115US\DFO115US\ImagePacks2")
CN115_PACKS = Path(r"D:\DNF\client\115CN\地下城与勇士：创新世纪\ImagePacks2")
BACKUP_DIR = ROOT / "runtime" / "dungeon-l10n-backup"
PREVIEW_DIR = ROOT / "runtime" / "dungeon-l10n-preview"


def sha256_file(p: Path) -> str:
    return hashlib.sha256(p.read_bytes()).hexdigest()


def ensure_backup(npk_name: str) -> Path:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak = BACKUP_DIR / npk_name
    live = US100_PACKS / npk_name
    if not bak.exists():
        shutil.copy2(live, bak)
    return bak


def read_member(pack: Path, key: str) -> bytes:
    idx = atlas.index(pack)
    off, sz = idx[key.casefold()]
    with pack.open("rb") as f:
        f.seek(off)
        return f.read(sz)


def parse_v2_raw(raw: bytes) -> tuple[bytes, list[tuple]]:
    """Parse a v2 IMG tolerantly (ignoring trailing zero slack padding).

    Returns (hdr32, frames) where each frame is:
      - ("A", alias_index)
      - ("F", kind, comp, w, h, ox, oy, cw, ch, payload_bytes)
    """
    if raw[:16] != b"Neople Img File\0" or len(raw) < 32:
        raise ValueError("not a Neople IMG file")
    tlen, unk1, ver, count = struct.unpack_from("<4I", raw, 16)
    if ver != 2:
        raise ValueError(f"expected v2 IMG, got v{ver}")
    a = 32
    metas = []
    for i in range(count):
        if a + 8 > 32 + tlen:
            raise ValueError(f"truncated v2 frame header {i}")
        kind, comp = struct.unpack_from("<2I", raw, a)
        if kind == 17:
            metas.append(("A", comp))
            a += 8
        else:
            if a + 36 > 32 + tlen:
                raise ValueError(f"truncated v2 frame meta {i}")
            w, h, sz, ox, oy, cw, ch = struct.unpack_from("<3I2i2I", raw, a + 8)
            metas.append(("F", kind, comp, w, h, sz, ox, oy, cw, ch))
            a += 36
    if a != 32 + tlen:
        raise ValueError(f"v2 table length mismatch: {a} != {32 + tlen}")
    pos = 32 + tlen
    frames = []
    for m in metas:
        if m[0] == "A":
            frames.append(m)
        else:
            _, kind, comp, w, h, sz, ox, oy, cw, ch = m
            if pos + sz > len(raw):
                raise ValueError("v2 frame payload outside member bounds")
            frames.append(("F", kind, comp, w, h, ox, oy, cw, ch, raw[pos:pos + sz]))
            pos += sz
    return raw[:32], frames


def decode_v2_frame(frame: tuple, frames: list[tuple] | None = None) -> Image.Image | None:
    """Decode one parsed v2 frame tuple into PIL RGBA Image."""
    if frame[0] == "A":
        if frames is None:
            return None
        ref = frames[frame[1]]
        if ref[0] == "A":
            return None
        frame = ref
    _, kind, comp, w, h, ox, oy, cw, ch, payload = frame
    return atlas._pixels(kind, comp, w, h, payload)


def decode_v2_all(raw: bytes) -> list[Image.Image | None]:
    """Decode all frames of a v2 IMG (resolving aliases)."""
    _, frames = parse_v2_raw(raw)
    return [decode_v2_frame(f, frames) for f in frames]


def make_v2_frame_from_image(
    im: Image.Image,
    kind: int = 16,
    ox: int = 0,
    oy: int = 0,
    cw: int | None = None,
    ch: int | None = None,
    level: int = 9,
) -> tuple:
    rgba = _clean_transparent_pixels(im.convert("RGBA"))
    w, h = rgba.size
    if cw is None:
        cw = w
    if ch is None:
        ch = h
    px = encode_pixels_native(rgba, kind)
    payload = zlib.compress(px, level=level)
    return ("F", kind, 6, w, h, ox, oy, cw, ch, payload)


def _clean_px_from_frame(frame: tuple) -> tuple[bytes, int, int, int]:
    """Return (clean_raw_px, kind, w, h) for a v2 frame tuple."""
    _, kind, comp, w, h, ox, oy, cw, ch, payload = frame
    px = zlib.decompress(payload) if comp == 6 else payload
    if kind == 16:
        arr = np.frombuffer(px, dtype=np.uint8).reshape((h, w, 4)).copy()
        arr[arr[:, :, 3] == 0] = 0
        return arr.tobytes(), kind, w, h
    return px, kind, w, h


def _quantize_argb8888_lsb(px: bytes, w: int, h: int, step: int) -> bytes:
    """Gentle LSB rounding on RGB channels only (alpha untouched). step=2 -> max err 1/255, step=4 -> max err 2/255."""
    arr = np.frombuffer(px, dtype=np.uint8).reshape((h, w, 4)).copy()
    mask = arr[:, :, 3] > 0
    rgb = arr[:, :, :3].astype(np.int16)
    half = step // 2
    rounded = np.clip(((rgb + half) // step) * step, 0, 255).astype(np.uint8)
    arr[:, :, :3] = np.where(mask[:, :, None], rounded, 0)
    arr[~mask] = 0
    return arr.tobytes()


def _serialize_v2(hdr32: bytes, frames: list[tuple], target_size: int | None = None) -> bytes:
    metas = []
    body = bytearray()
    for f in frames:
        if f[0] == "A":
            metas.append(struct.pack("<2I", 17, f[1]))
        else:
            _, kind, comp, w, h, ox, oy, cw, ch, payload = f
            metas.append(struct.pack("<5I2i2I", kind, comp, w, h, len(payload), ox, oy, cw, ch))
            body.extend(payload)
    table = b"".join(metas)
    hdr = hdr32[:16] + struct.pack("<I", len(table)) + hdr32[20:28] + struct.pack("<I", len(frames))
    blob = hdr + table + bytes(body)
    if target_size is not None:
        if len(blob) > target_size:
            raise ValueError(f"v2 blob exceeds target_size ({len(blob)} > {target_size}, delta={len(blob) - target_size:+d})")
        if len(blob) < target_size:
            blob += b"\x00" * (target_size - len(blob))
    return blob


def _verify_v2_blob(blob: bytes, expected_count: int) -> None:
    _, frames = parse_v2_raw(blob)
    if len(frames) != expected_count:
        raise AssertionError(f"v2 frame count mismatch: {len(frames)} != {expected_count}")
    for i, f in enumerate(frames):
        if f[0] == "A":
            if not (0 <= f[1] < expected_count):
                raise AssertionError(f"v2 bad alias index at {i}: {f[1]}")
            continue
        im = decode_v2_frame(f)
        if im is None or im.size != (f[3], f[4]):
            raise AssertionError(f"v2 decode failed at frame {i}")


def pack_v2_in_place(
    hdr32: bytes,
    frames: list[tuple],
    target_size: int,
    *,
    allow_lsb_quant: bool = True,
    max_quant: int = 4,
    zopfli_iters: int = 15,
    untouched_indices: set[int] | None = None,
) -> tuple[bytes, str]:
    """Pack v2 frames to EXACT target_size bytes using pure-lossless-first pipeline.

    Pipeline:
      1. Keep exact bytes (untouched) or zlib level 9 (picking smaller per frame)
      2. Visually lossless alpha==0 RGB zeroing + zlib level 9
      3. zopfli(iters=zopfli_iters)
      4. zopfli(iters=60)
      5. Optional LSB rounding (step=2, then step=4 if max_quant>=4) + zopfli(15), RGB only, alpha untouched.
    Never downgrades kind=16 -> kind=14/15!
    """
    cur = list(frames)
    if untouched_indices is None:
        untouched_indices = set()

    def try_fit() -> bytes | None:
        b = _serialize_v2(hdr32, cur, target_size=None)
        if len(b) <= target_size:
            return b + b"\x00" * (target_size - len(b))
        return None

    # Stage 0: as-is
    out = try_fit()
    if out is not None:
        _verify_v2_blob(out, len(cur))
        return out, "lossless_asis"

    # Stage 1: clean alpha==0 + zlib 9 (prefer non-untouched first, then untouched)
    order = sorted(
        [i for i, f in enumerate(cur) if f[0] == "F" and f[2] in (5, 6)],
        key=lambda i: (i in untouched_indices, -len(cur[i][9])),
    )
    for i in order:
        f = cur[i]
        px_clean, kind, w, h = _clean_px_from_frame(f)
        c9 = zlib.compress(px_clean, level=9)
        if len(c9) < len(f[9]):
            cur[i] = ("F", kind, 6, w, h, f[5], f[6], f[7], f[8], c9)
            out = try_fit()
            if out is not None:
                _verify_v2_blob(out, len(cur))
                return out, "lossless_z9"

    # Stage 2: zopfli(zopfli_iters) on frames sorted by payload size desc (non-untouched first)
    for i in order:
        f = cur[i]
        px_clean, kind, w, h = _clean_px_from_frame(f)
        # Skip tiny payloads where zopfli saves little
        if len(f[9]) < 64:
            continue
        zp = zz.compress(px_clean, numiterations=zopfli_iters)
        if len(zp) < len(f[9]):
            cur[i] = ("F", kind, 6, w, h, f[5], f[6], f[7], f[8], zp)
            out = try_fit()
            if out is not None:
                _verify_v2_blob(out, len(cur))
                return out, f"lossless_zopfli{zopfli_iters}"

    # Stage 3: zopfli(60) on largest frames
    for i in order:
        f = cur[i]
        if len(f[9]) < 256:
            continue
        px_clean, kind, w, h = _clean_px_from_frame(f)
        zp = zz.compress(px_clean, numiterations=60)
        if len(zp) < len(f[9]):
            cur[i] = ("F", kind, 6, w, h, f[5], f[6], f[7], f[8], zp)
            out = try_fit()
            if out is not None:
                _verify_v2_blob(out, len(cur))
                return out, "lossless_zopfli60"

    # Stage 4: optional gentle LSB rounding on kind==16 frames only (alpha 100% untouched)
    if allow_lsb_quant:
        steps = [s for s in (2, 4) if s <= max_quant]
        for step in steps:
            for i in order:
                f = cur[i]
                if f[1] != 16 or len(f[9]) < 256:
                    continue
                px_clean, kind, w, h = _clean_px_from_frame(f)
                px_q = _quantize_argb8888_lsb(px_clean, w, h, step)
                zp = zz.compress(px_q, numiterations=15)
                if len(zp) < len(f[9]):
                    cur[i] = ("F", kind, 6, w, h, f[5], f[6], f[7], f[8], zp)
                    out = try_fit()
                    if out is not None:
                        _verify_v2_blob(out, len(cur))
                        return out, f"lsb_q{step}_zopfli"

    b_final = _serialize_v2(hdr32, cur, target_size=None)
    raise ValueError(f"cannot fit v2 IMG in {target_size}B (best={len(b_final)}B, delta={len(b_final) - target_size:+d}B)")


def parse_v5_full(raw: bytes) -> list[tuple]:
    """Read v5 IMG returning per-frame tuples:
      - ("A", alias_index)
      - ("F", kind, w, h, ox, oy, cw, ch, pil_image)
    """
    if raw[:16] != b"Neople Img File\0" or len(raw) < 44:
        raise ValueError("not a Neople v5 IMG")
    table, unk1, ver, count, n_surf, total, palette = struct.unpack_from("<7I", raw, 16)
    if ver != 5:
        raise ValueError(f"expected v5 IMG, got v{ver}")
    vs = v5_views(raw)
    desc_off = 44 + palette * 4
    meta_off = desc_off + n_surf * 28
    a = meta_off
    out = []
    for i in range(count):
        kind, comp = struct.unpack_from("<2I", raw, a)
        if kind == 17:
            out.append(("A", comp))
            a += 8
            continue
        w, h, sz, ox, oy, cw, ch = struct.unpack_from("<3I2i2I", raw, a + 8)
        im = vs[i].image()
        # Keep true pixel kind if 14/15/16, else upgrade DDS/other to 16
        out_kind = kind if kind in (14, 15, 16) else 16
        out.append(("F", out_kind, w, h, ox, oy, cw, ch, im))
        a += 64 if comp == 7 else 36
    return out


def convert_v5_to_v2_in_place(
    raw_v5: bytes,
    n0: int,
    target_size: int,
    *,
    allow_lsb_quant: bool = True,
    max_quant: int = 4,
    fallback_v2_frames: list[tuple] | None = None,
) -> tuple[bytes, str]:
    """Convert a v5 IMG losslessly to v2, adapting frame count to n0 and packing to exact target_size."""
    v5_frames = parse_v5_full(raw_v5)
    v2_frames = []
    for i in range(n0):
        if i < len(v5_frames):
            f = v5_frames[i]
            if f[0] == "A":
                # Keep alias only if target < n0
                if f[1] < n0:
                    v2_frames.append(("A", f[1]))
                else:
                    v2_frames.append(make_v2_frame_from_image(Image.new("RGBA", (1, 1), (0, 0, 0, 0)), kind=16))
            else:
                _, kind, w, h, ox, oy, cw, ch, im = f
                # Upgrade v5 DDS/14/15 -> native (keep 16 for crispness, keep 14/15 if original v2 fallback wanted it? no, keep kind=16 or native)
                v2_frames.append(make_v2_frame_from_image(im, kind=16, ox=ox, oy=oy, cw=cw, ch=ch, level=9))
        elif fallback_v2_frames is not None and i < len(fallback_v2_frames):
            v2_frames.append(fallback_v2_frames[i])
        else:
            v2_frames.append(make_v2_frame_from_image(Image.new("RGBA", (1, 1), (0, 0, 0, 0)), kind=16))
    hdr32 = b"Neople Img File\0" + struct.pack("<4I", 0, 0, 2, n0)
    return pack_v2_in_place(hdr32, v2_frames, target_size, allow_lsb_quant=allow_lsb_quant, max_quant=max_quant)


def _verify_any_img_blob(blob: bytes, key: str) -> None:
    if blob[:16] != b"Neople Img File\0":
        return
    ver, = struct.unpack_from("<I", blob, 24)
    if ver == 2:
        hdr, frames = parse_v2_raw(blob)
        _verify_v2_blob(blob, len(frames))
    elif ver == 5:
        v5_views(blob)
    else:
        raise ValueError(f"{key}: unexpected IMG version {ver}")


def install_npk_strict(npk_name: str, member_blobs: dict[str, bytes]) -> str:
    """Strictly replace NPK members in-place preserving exact length, NpkIndex.etc offsets, and SHA-256."""
    if not member_blobs:
        raise ValueError(f"{npk_name}: empty member_blobs")
    bak = ensure_backup(npk_name)
    src_bytes = bak.read_bytes()
    bak_idx = atlas.index(bak)
    norm = {}
    for k, v in member_blobs.items():
        lk = k.casefold()
        if lk not in bak_idx:
            raise KeyError(f"{npk_name}: missing member {k}")
        exp_sz = bak_idx[lk][1]
        if len(v) != exp_sz:
            raise AssertionError(f"{npk_name} :: {k}: size {len(v)} != expected {exp_sz}")
        _verify_any_img_blob(v, f"{npk_name}::{k}")
        norm[lk] = v

    # Note: apply replacements on top of LIVE bytes (so untouched members stay as live, while modified ones come from norm)
    # Wait: if we re-run script after partial changes, applying norm onto backup ensures idempotency!
    # Wait: what if a previous tool modified OTHER members in the same NPK? Using live bytes preserves them!
    live = US100_PACKS / npk_name
    live_bytes = live.read_bytes()
    assert len(live_bytes) == len(src_bytes), f"{npk_name}: live len != backup len"
    assert atlas.index(live) == bak_idx, f"{npk_name}: live index != backup index"

    out = _replace_npk_members_in_place(live_bytes, norm)
    assert len(out) == len(src_bytes), f"{npk_name}: output len drifted ({len(out)} != {len(src_bytes)})"
    assert verify_npk_header_sha256(out), f"{npk_name}: invalid header SHA-256"

    tmp = US100_PACKS / f".{npk_name}.tmp"
    tmp.write_bytes(out)
    try:
        assert atlas.index(tmp) == bak_idx, f"{npk_name}: tmp index != backup index"
        tmp.replace(live)
    except PermissionError:
        if tmp.exists():
            tmp.unlink()
        raise
    return sha256_file(live)


def save_grid_compare(name: str, before_ims: list[Image.Image | None], after_ims: list[Image.Image | None], *, cols: int = 4, cell_w: int = 168, cell_h: int = 73, limit: int = 16) -> None:
    PREVIEW_DIR.mkdir(parents=True, exist_ok=True)
    n = min(limit, max(len(before_ims), len(after_ims)))
    if n == 0:
        return
    rows = (n + cols - 1) // cols
    gap = 12
    gw = cols * cell_w
    gh = rows * cell_h
    canvas = Image.new("RGBA", (gw * 2 + gap, gh + 20), (18, 20, 26, 255))
    d = ImageDraw.Draw(canvas)
    d.text((6, 3), f"BEFORE: {name}", fill=(255, 190, 120, 255))
    d.text((gw + gap + 6, 3), f"AFTER: {name}", fill=(120, 255, 160, 255))
    for i in range(n):
        cx = (i % cols) * cell_w
        cy = 20 + (i // cols) * cell_h
        b = before_ims[i] if i < len(before_ims) else None
        a = after_ims[i] if i < len(after_ims) else None
        if b is not None:
            im = b if b.size == (cell_w, cell_h) else b.resize((cell_w, cell_h), Image.Resampling.LANCZOS)
            canvas.alpha_composite(im, (cx, cy))
        if a is not None:
            im = a if a.size == (cell_w, cell_h) else a.resize((cell_w, cell_h), Image.Resampling.LANCZOS)
            canvas.alpha_composite(im, (gw + gap + cx, cy))
    canvas.save(PREVIEW_DIR / f"{name}.png")
