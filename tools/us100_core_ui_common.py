# -*- coding: utf-8 -*-
"""Shared zero-blur pure-lossless helpers for US100 core UI NPK localization."""
from __future__ import annotations

import hashlib
from itertools import groupby
from pathlib import Path
import shutil
import struct
import sys
import zlib

import numpy as np
from PIL import Image, ImageDraw, ImageFont

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

import us100_ui_atlas as atlas  # noqa: E402
from us100_img5 import views as v5_views  # noqa: E402
from us100_fest511_ui_cn import _replace_npk_members_in_place  # noqa: E402
from us100_localize_events_ui import (  # noqa: E402
    _clean_transparent_pixels,
    _repack_slack_into_frames,
    encode_pixels_native,
    repack_img_member_in_place,
    verify_npk_header_sha256,
)

CLIENT_PACKS = Path(r"D:\DNF\client\100US\DFO\ImagePacks2")
BACKUP_DIR = ROOT / "runtime" / "core-ui-l10n-backup"
PREVIEW_DIR = ROOT / "runtime" / "core-ui-l10n-preview"

FONT_BOLD = Path(r"C:\Windows\Fonts\msyhbd.ttc")
FONT_REG = Path(r"C:\Windows\Fonts\msyh.ttc")


def sha256_file(p: Path) -> str:
    return hashlib.sha256(p.read_bytes()).hexdigest()


def ensure_backup(npk_name: str) -> Path:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak = BACKUP_DIR / npk_name
    live = CLIENT_PACKS / npk_name
    if not bak.exists():
        shutil.copy2(live, bak)
    return bak


def read_member(pack: Path, key: str) -> bytes:
    off, sz = atlas.index(pack)[key.casefold()]
    with pack.open("rb") as f:
        f.seek(off)
        return f.read(sz)


def save_compare(name: str, before: Image.Image, after: Image.Image) -> None:
    PREVIEW_DIR.mkdir(parents=True, exist_ok=True)
    w, h = before.size
    cmp = Image.new("RGBA", (w * 2 + 8, h), (22, 24, 30, 255))
    cmp.alpha_composite(before, (0, 0))
    cmp.alpha_composite(after, (w + 8, 0))
    cmp.save(PREVIEW_DIR / f"{name}.png")


def _encode_pixels(im: Image.Image, kind: int) -> bytes:
    arr = np.array(im.convert("RGBA"), dtype=np.uint8)
    if kind == 16:  # ARGB8888 (BGRA bytes)
        return arr[:, :, [2, 1, 0, 3]].tobytes()
    if kind == 15:  # ARGB1555 (B5 G5 R5 A1 u16 LE)
        b = (arr[:, :, 2].astype(np.uint16) >> 3)
        g = (arr[:, :, 1].astype(np.uint16) >> 3) << 5
        r = (arr[:, :, 0].astype(np.uint16) >> 3) << 10
        a = (arr[:, :, 3].astype(np.uint16) >> 7) << 15
        return (b | g | r | a).tobytes()
    if kind == 14:  # ARGB4444 (B4 G4 R4 A4 u16 LE)
        b = (arr[:, :, 2].astype(np.uint16) >> 4)
        g = (arr[:, :, 1].astype(np.uint16) >> 4) << 4
        r = (arr[:, :, 0].astype(np.uint16) >> 4) << 8
        a = (arr[:, :, 3].astype(np.uint16) >> 4) << 12
        return (b | g | r | a).tobytes()
    raise ValueError(f"Unsupported pixel kind: {kind}")


def rebuild_v2_img_lossless(raw_img: bytes, patched_frames: dict[int, Image.Image], *, img_name: str = "") -> tuple[bytes, dict]:
    """Rebuild a v2 IMG keeping every untouched frame byte-identical and patched frames pure lossless ARGB8888."""
    frames = atlas.split_img(raw_img)
    new_frames = list(frames)
    for fi, im in patched_frames.items():
        orig = frames[fi]
        if isinstance(orig, int):
            raise ValueError(f"{img_name}[{fi}] is an alias frame -> {orig}")
        kind, comp, w, h, sz, ox, oy, cw, ch = struct.unpack_from("<5I2i2I", orig.meta)
        if im.size != (w, h):
            raise ValueError(f"{img_name}[{fi}] size mismatch: {im.size} != {(w, h)}")
        # Always encode patched frame as pure lossless ARGB8888 (kind=16, comp=6 zlib)
        # ZERO palette quantization, ZERO blur, ZERO artifacts!
        raw_px = _encode_pixels(im, 16)
        payload = zlib.compress(raw_px, level=6)
        new_meta = struct.pack("<5I2i2I", 16, 6, w, h, len(payload), ox, oy, cw, ch)
        new_frames[fi] = atlas.Frame(new_meta, payload)

    table = b"".join(f.meta if isinstance(f, atlas.Frame) else struct.pack("<II", 17, f) for f in new_frames)
    body = b"".join(f.raw for f in new_frames if isinstance(f, atlas.Frame))
    blob = raw_img[:16] + struct.pack("<I", len(table)) + raw_img[20:32] + table + body
    # Round-trip decode verify every frame
    verify = atlas.split_img(blob)
    assert len(verify) == len(frames)
    for fi in patched_frames:
        assert verify[fi].image().size == patched_frames[fi].size
    # Verify untouched frames are 100% byte-identical
    for fi, orig in enumerate(frames):
        if fi not in patched_frames:
            if isinstance(orig, int):
                assert verify[fi] == orig
            else:
                assert verify[fi].meta == orig.meta and verify[fi].raw == orig.raw
    return blob, {"lossless_argb8888": len(patched_frames), "untouched_byte_exact": len(frames) - len(patched_frames)}


def patch_v5_img(raw: bytes, frame_patches: dict[int, Image.Image]) -> bytes:
    """Rebuild a v5 IMG losslessly (supports both INLINE comp=6 and ATLAS comp=7 frames)."""
    table, unk1, version, count, n_surf, total, palette = struct.unpack_from("<7I", raw, 16)
    if version != 5 or palette != 0:
        raise ValueError("Unsupported v5 IMG header")
    desc_off = 44
    meta_off = desc_off + n_surf * 28
    payload_off = meta_off + table

    surf_descs = []
    surf_raws = []
    pos = payload_off
    for i in range(n_surf):
        flags, kind, ident, sz, exp_sz, w, h = struct.unpack_from("<7I", raw, desc_off + 28 * i)
        surf_descs.append([flags, kind, ident, sz, exp_sz, w, h])
        surf_raws.append(raw[pos:pos + sz])
        pos += sz

    frame_meta_list = []
    frame_payload_pos = []
    a = meta_off
    for i in range(count):
        kind, c = struct.unpack_from("<2I", raw, a)
        if kind == 17:
            frame_meta_list.append(("alias", a, 8, kind, c))
            frame_payload_pos.append(None)
            a += 8
            continue
        w, h, sz = struct.unpack_from("<3I", raw, a + 8)
        if c == 7:
            extra = struct.unpack_from("<7I", raw, a + 36)
            frame_meta_list.append(("atlas", a, 64, kind, c, w, h, sz, extra))
            frame_payload_pos.append(None)
            a += 64
        else:
            frame_meta_list.append(("inline", a, 36, kind, c, w, h, sz))
            frame_payload_pos.append((pos, sz))
            pos += sz
            a += 36

    surf_images: dict[int, Image.Image] = {}
    vs = v5_views(raw)
    new_meta = bytearray(raw[meta_off:payload_off])
    new_inline_payloads = [raw[pp[0]:pp[0] + pp[1]] if pp is not None else b"" for pp in frame_payload_pos]
    new_surf_raws = list(surf_raws)

    for fi, new_im in frame_patches.items():
        info = frame_meta_list[fi]
        if info[0] == "inline":
            _, fa, _, kind, c, w, h, _ = info
            if new_im.size != (w, h):
                raise ValueError(f"Frame {fi} size mismatch: {new_im.size} != {(w, h)}")
            # Upgrade inline ARGB4444/1555 -> ARGB8888 (kind=16) for pure zero-artifact crisp Chinese text!
            px = _encode_pixels(new_im, 16)
            comp = zlib.compress(px, level=6)
            new_inline_payloads[fi] = comp
            struct.pack_into("<I", new_meta, (fa - meta_off) + 0, 16)
            struct.pack_into("<I", new_meta, (fa - meta_off) + 16, len(comp))
        elif info[0] == "atlas":
            _, fa, _, kind, c, w, h, _, extra = info
            _, sid, x1, y1, x2, y2, rot = extra
            if sid not in surf_images:
                surf_images[sid] = vs[fi].pixels.image().copy()
            patch_im = new_im.transpose(Image.Transpose.ROTATE_270) if rot else new_im
            if patch_im.size != (x2 - x1, y2 - y1):
                raise ValueError(f"Atlas crop mismatch f{fi}: {patch_im.size} != {(x2 - x1, y2 - y1)}")
            surf_images[sid].paste(patch_im, (x1, y1))
        else:
            raise ValueError(f"Cannot patch alias frame {fi}")

    new_desc = bytearray(raw[desc_off:meta_off])
    for sid, sim in surf_images.items():
        d = surf_descs[sid]
        px = _encode_pixels(sim, 16)
        comp = zlib.compress(px, level=6)
        new_surf_raws[sid] = comp
        struct.pack_into("<I", new_desc, sid * 28 + 4, 16)
        struct.pack_into("<I", new_desc, sid * 28 + 12, len(comp))
        struct.pack_into("<I", new_desc, sid * 28 + 16, len(px))

    body = b"".join(new_surf_raws) + b"".join(new_inline_payloads)
    total_len = 44 + len(new_desc) + len(new_meta) + len(body)
    hdr = struct.pack("<16s7I", raw[:16], table, unk1, version, count, n_surf, total_len, palette)
    out = hdr + bytes(new_desc) + bytes(new_meta) + body
    v5_views(out)
    return out


def rebuild_npk_with_hash(source: Path, replacements: dict[str, bytes]) -> bytes:
    """Rebuild NPK updating offsets/sizes AND recomputing the 32-byte header SHA-256."""
    old = source.read_bytes()
    rows = atlas.index(source)
    norm_repl = {k.casefold(): v for k, v in replacements.items()}
    if not norm_repl or not norm_repl.keys() <= rows.keys():
        missing = sorted(norm_repl.keys() - rows.keys())
        raise ValueError(f"Missing members in {source.name}: {missing}")
    count, = struct.unpack_from("<I", old, 16)
    table_end = 20 + 264 * count
    first_off = min(struct.unpack_from("<I", old, 20 + 264 * i)[0] for i in range(count))
    has_hash = (first_off - table_end) >= 32

    header = bytearray(old[:table_end])
    gap = bytearray(old[table_end:table_end + 32]) if has_hash else b""
    base_data_off = table_end + len(gap)

    records = []
    for i in range(count):
        p = 20 + 264 * i
        start, size = struct.unpack_from("<II", header, p)
        encoded = header[p + 8:p + 264]
        name = bytes(a ^ b for a, b in zip(encoded, atlas.KEY)).split(b"\0")[0].decode("cp949", "replace").lower()
        records.append((start, size, p, name))

    body = bytearray()
    cursor = base_data_off
    for (start, size), group in groupby(sorted(records), key=lambda r: r[:2]):
        if start < cursor or start + size > len(old):
            raise ValueError(f"Overlapping/invalid member bounds in {source.name}")
        original = old[start:start + size]
        slots = {}
        for _, _, p, name in group:
            raw = norm_repl.get(name, original)
            if raw not in slots:
                slots[raw] = base_data_off + len(body)
                body.extend(raw)
            struct.pack_into("<II", header, p, slots[raw], len(raw))
        cursor = start + size

    if has_hash:
        hashed_len = (table_end // 17) * 17
        gap[:] = hashlib.sha256(bytes(header[:hashed_len])).digest()
        result = bytes(header) + bytes(gap) + bytes(body)
    else:
        result = bytes(header) + bytes(body)

    assert verify_npk_header_sha256(result), f"NPK header SHA-256 verification failed for {source.name}"
    return result


def strip_low_alpha(im: Image.Image, cutoff: int = 20) -> Image.Image:
    """Zero out nearly-invisible anti-aliasing noise pixels (a < cutoff) to improve lossless zlib fit."""
    arr = np.array(im.convert("RGBA"), dtype=np.uint8)
    arr[arr[:, :, 3] < cutoff] = 0
    return Image.fromarray(arr, "RGBA")


def repack_v2_in_place(
    raw_img: bytes,
    patched_frames: dict[int, Image.Image],
    *,
    img_name: str = "",
) -> tuple[bytes, dict]:
    """Repack a v2 IMG strictly to its exact original byte length for NpkIndex.etc compatibility."""
    patchers = {fi: (lambda _im, _t=im: _t) for fi, im in patched_frames.items()}
    stats: dict[str, int] = {}
    out, _ = repack_img_member_in_place(raw_img, patchers, img_name=img_name, stats=stats)
    if len(out) != len(raw_img):
        raise AssertionError(f"{img_name} length drift: {len(out)} != {len(raw_img)}")
    # Round-trip decode check
    check = atlas.split_img(out)
    assert len(check) == len(atlas.split_img(raw_img))
    return out, stats


def repack_v5_in_place(
    raw: bytes,
    frame_patches: dict[int, Image.Image],
    *,
    img_name: str = "",
) -> tuple[bytes, dict]:
    """Repack a v5 IMG strictly to its exact original byte length for NpkIndex.etc compatibility."""
    table, unk1, version, count, n_surf, total, palette = struct.unpack_from("<7I", raw, 16)
    if version != 5 or palette != 0:
        raise ValueError(f"{img_name}: unsupported v5 IMG header")
    desc_off = 44
    meta_off = desc_off + n_surf * 28
    payload_off = meta_off + table
    orig_body_len = len(raw) - payload_off

    surf_descs = []
    surf_raws = []
    pos = payload_off
    for i in range(n_surf):
        flags, kind, ident, sz, exp_sz, w, h = struct.unpack_from("<7I", raw, desc_off + 28 * i)
        surf_descs.append([flags, kind, ident, sz, exp_sz, w, h])
        surf_raws.append(raw[pos:pos + sz])
        pos += sz

    frame_meta_list = []
    frame_payload_pos = []
    a = meta_off
    for i in range(count):
        kind, c = struct.unpack_from("<2I", raw, a)
        if kind == 17:
            frame_meta_list.append(("alias", a, 8, kind, c))
            frame_payload_pos.append(None)
            a += 8
            continue
        w, h, sz = struct.unpack_from("<3I", raw, a + 8)
        if c == 7:
            extra = struct.unpack_from("<7I", raw, a + 36)
            frame_meta_list.append(("atlas", a, 64, kind, c, w, h, sz, extra))
            frame_payload_pos.append(None)
            a += 64
        else:
            frame_meta_list.append(("inline", a, 36, kind, c, w, h, sz))
            frame_payload_pos.append((pos, sz))
            pos += sz
            a += 36

    vs = v5_views(raw)
    surf_images: dict[int, Image.Image] = {}

    # Build unified entry list for pooling & slack absorption
    surf_entries = []
    for sid in range(n_surf):
        surf_entries.append({
            "is_link": False,
            "is_surf": True,
            "sid": sid,
            "comp": 6,
            "kind": surf_descs[sid][1],
            "blob": surf_raws[sid],
            "patched": False,
        })
    inline_entries = []
    for fi, info in enumerate(frame_meta_list):
        if info[0] == "inline":
            pp = frame_payload_pos[fi]
            inline_entries.append({
                "is_link": False,
                "is_surf": False,
                "fi": fi,
                "comp": info[4],
                "kind": info[3],
                "blob": raw[pp[0]:pp[0] + pp[1]],
                "patched": False,
                "meta_off_rel": info[1] - meta_off,
            })

    inline_by_fi = {e["fi"]: e for e in inline_entries}

    for fi, new_im in frame_patches.items():
        info = frame_meta_list[fi]
        if info[0] == "inline":
            _, _, _, kind, comp, w, h, _ = info
            if comp != 6:
                raise ValueError(f"{img_name} f[{fi}] unsupported compression {comp}")
            if new_im.size != (w, h):
                raise ValueError(f"{img_name} f[{fi}] size mismatch: {new_im.size} != {(w, h)}")
            clean_im = _clean_transparent_pixels(new_im)
            raw_px = encode_pixels_native(clean_im, kind)
            c9 = zlib.compress(raw_px, 9)
            ent = inline_by_fi[fi]
            ent["blob"] = c9
            ent["raw_px"] = raw_px
            ent["patched"] = True
        elif info[0] == "atlas":
            _, _, _, _, _, _, _, _, extra = info
            _, sid, x1, y1, x2, y2, rot = extra
            if sid not in surf_images:
                surf_images[sid] = vs[fi].pixels.image().copy()
            patch_im = new_im.transpose(Image.Transpose.ROTATE_270) if rot else new_im
            if patch_im.size != (x2 - x1, y2 - y1):
                raise ValueError(f"{img_name} atlas crop mismatch f[{fi}]")
            surf_images[sid].paste(patch_im, (x1, y1))
        else:
            raise ValueError(f"{img_name} cannot patch alias frame {fi}")

    for sid, sim in surf_images.items():
        ent = surf_entries[sid]
        clean_im = _clean_transparent_pixels(sim)
        raw_px = encode_pixels_native(clean_im, ent["kind"])
        c9 = zlib.compress(raw_px, 9)
        ent["blob"] = c9
        ent["raw_px"] = raw_px
        ent["patched"] = True

    all_entries = surf_entries + inline_entries
    body_len = sum(len(e["blob"]) for e in all_entries)

    # Pool untouched comp==6 zlib streams with level 9 if over budget
    if body_len > orig_body_len:
        untouched = [e for e in all_entries if not e["patched"] and e["comp"] == 6]
        untouched.sort(key=lambda e: len(e["blob"]), reverse=True)
        for e in untouched:
            raw_px = zlib.decompress(e["blob"])
            c9 = zlib.compress(raw_px, 9)
            if len(c9) < len(e["blob"]):
                body_len -= len(e["blob"]) - len(c9)
                e["blob"] = c9
                e["raw_px"] = raw_px
                if body_len <= orig_body_len:
                    break

    if body_len > orig_body_len:
        # Step 1b: visually lossless zeroing RGB where alpha==0 on untouched streams
        untouched = [e for e in all_entries if not e["patched"] and e["comp"] == 6]
        untouched.sort(key=lambda e: len(e["blob"]), reverse=True)
        for e in untouched:
            if e["is_surf"]:
                # Decode exact surface dimensions from descriptor
                _, kind, _, _, _, sw, sh = surf_descs[e["sid"]]
                im_u = atlas._pixels(kind, 6, sw, sh, e["blob"])
            else:
                info = frame_meta_list[e["fi"]]
                im_u = atlas._pixels(info[3], 6, info[5], info[6], e["blob"])
            clean_u = _clean_transparent_pixels(im_u)
            raw_clean = encode_pixels_native(clean_u, e["kind"])
            c9 = zlib.compress(raw_clean, 9)
            if len(c9) < len(e["blob"]):
                body_len -= len(e["blob"]) - len(c9)
                e["blob"] = c9
                e["raw_px"] = raw_clean
                if body_len <= orig_body_len:
                    break

    if body_len > orig_body_len:
        raise ValueError(f"{img_name} still exceeds v5 IMG byte budget ({body_len} > {orig_body_len}, delta={body_len - orig_body_len:+d})")

    slack = orig_body_len - body_len
    extra_tail = _repack_slack_into_frames(all_entries, slack, allow_tail_pad=False)
    assert extra_tail == b""

    new_desc = bytearray(raw[desc_off:meta_off])
    for e in surf_entries:
        struct.pack_into("<I", new_desc, e["sid"] * 28 + 12, len(e["blob"]))

    new_meta = bytearray(raw[meta_off:payload_off])
    for e in inline_entries:
        struct.pack_into("<I", new_meta, e["meta_off_rel"] + 16, len(e["blob"]))

    body = b"".join(e["blob"] for e in surf_entries) + b"".join(e["blob"] for e in inline_entries)
    out = raw[:44] + bytes(new_desc) + bytes(new_meta) + body
    if len(out) != len(raw):
        raise AssertionError(f"{img_name} v5 length drift: {len(out)} != {len(raw)}")
    # Round-trip decode verify
    v5_views(out)
    return out, {"v5_in_place_lossless": len(frame_patches), "slack_absorbed": slack, "delta_before_pad": -slack}


def install_npk_in_place(npk_name: str, bak_path: Path, replacements: dict[str, bytes]) -> str:
    """Replace members strictly in-place preserving exact NPK length & all member offsets for NpkIndex.etc."""
    src_bytes = bak_path.read_bytes()
    norm_repl = {k.casefold(): v for k, v in replacements.items()}
    out = _replace_npk_members_in_place(src_bytes, norm_repl)
    assert len(out) == len(src_bytes), f"{npk_name}: length mismatch"
    tmp = CLIENT_PACKS / f".{npk_name}.tmp"
    dst = CLIENT_PACKS / npk_name
    tmp.write_bytes(out)
    assert atlas.index(tmp) == atlas.index(bak_path), f"{npk_name}: member offset/size drifted from NpkIndex.etc!"
    assert verify_npk_header_sha256(tmp.read_bytes()), f"{npk_name}: header SHA-256 invalid"
    tmp.replace(dst)
    return sha256_file(dst)


def render_text_ss(
    text: str,
    font_path: Path,
    size: int,
    fill: tuple[int, int, int, int],
    stroke_fill: tuple[int, int, int, int] = (0, 0, 0, 230),
    stroke_w: int = 1,
    ss: int = 3,
) -> Image.Image:
    font = ImageFont.truetype(str(font_path), size * ss)
    tmp = Image.new("RGBA", (16, 16), (0, 0, 0, 0))
    td = ImageDraw.Draw(tmp)
    lines = text.split("\n")
    line_h = int(size * ss * 1.28)
    max_w = 0
    boxes = []
    for ln in lines:
        bb = td.textbbox((0, 0), ln, font=font, stroke_width=stroke_w * ss)
        boxes.append((ln, bb))
        max_w = max(max_w, bb[2] - bb[0])
    pad = (stroke_w + 2) * ss
    cw = max(1, max_w + pad * 2)
    ch = max(1, line_h * len(lines) + pad * 2)
    canvas = Image.new("RGBA", (cw, ch), (0, 0, 0, 0))
    d = ImageDraw.Draw(canvas)
    for idx, (ln, bb) in enumerate(boxes):
        lw = bb[2] - bb[0]
        x = (cw - lw) // 2 - bb[0]
        y = pad + idx * line_h - bb[1]
        if stroke_w > 0:
            d.text((x, y), ln, font=font, fill=fill, stroke_width=stroke_w * ss, stroke_fill=stroke_fill)
        else:
            d.text((x + ss, y + ss), ln, font=font, fill=(0, 0, 0, 200))
            d.text((x, y), ln, font=font, fill=fill)
    return canvas.resize((max(1, cw // ss), max(1, ch // ss)), Image.Resampling.LANCZOS)


def composite_centered(dst: Image.Image, overlay: Image.Image, cx: int, cy: int) -> None:
    x = cx - overlay.width // 2
    y = cy - overlay.height // 2
    dst.alpha_composite(overlay, (x, y))


def clean_bar_horizontal(arr: np.ndarray, x0: int, x1: int, y0: int, y1: int, sample_x0: int, sample_x1: int) -> None:
    for y in range(y0, y1):
        med = np.median(arr[y, sample_x0:sample_x1], axis=0).astype(np.uint8)
        arr[y, x0:x1] = med


def clean_bar_lerp_h(arr: np.ndarray, x0: int, x1: int, y0: int, y1: int) -> None:
    """Linearly interpolate each row across [x0:x1] between boundary pixels x0-1 and x1 (zero seam)."""
    left = arr[y0:y1, x0 - 1].astype(np.float32)[:, None, :]
    right = arr[y0:y1, x1].astype(np.float32)[:, None, :]
    w = max(1, x1 - x0)
    t = np.linspace(0.0, 1.0, w, dtype=np.float32)[None, :, None]
    arr[y0:y1, x0:x1] = np.clip(left * (1.0 - t) + right * t, 0, 255).astype(np.uint8)


def clean_box_solid(arr: np.ndarray, x0: int, x1: int, y0: int, y1: int, sample_box: tuple[int, int, int, int]) -> None:
    sx0, sy0, sx1, sy1 = sample_box
    med = np.median(arr[sy0:sy1, sx0:sx1].reshape(-1, 4), axis=0).astype(np.uint8)
    arr[y0:y1, x0:x1] = med


def clean_bar_vertical_edges(arr: np.ndarray, x0: int, x1: int, y0: int, y1: int) -> None:
    top = arr[y0 - 1, x0:x1].astype(np.float32)
    bot = arr[y1, x0:x1].astype(np.float32)
    h = max(1, y1 - y0)
    for i in range(h):
        t = (i + 0.5) / h
        arr[y0 + i, x0:x1] = np.clip(top * (1.0 - t) + bot * t, 0, 255).astype(np.uint8)


def make_transparent_text(
    w: int, h: int, text: str, font_path: Path, size: int, fill,
    stroke_fill=(0, 0, 0, 235), stroke_w=1, align="left",
) -> Image.Image:
    im = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    txt = render_text_ss(text, font_path, size, fill, stroke_fill, stroke_w)
    if txt.width > w - 2:
        sc = (w - 2) / txt.width
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    if txt.height > h:
        sc = h / txt.height
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    x = 2 if align == "left" else (w - txt.width) // 2
    y = (h - txt.height) // 2
    im.alpha_composite(txt, (x, y))
    return im
