# -*- coding: utf-8 -*-
"""Localize the US100 Mythic Conversion UI (`神话变换凭证`) into Simplified Chinese.

Patches `sprite/interface2/itemtoolwindow/mythconverter/mythconverter.img` inside
`sprite_interface2_itemtoolwindow_mythconverter.NPK` in-place:
  - Keeps frames 0, 2, 3, 5, 6 bit-for-bit untouched.
  - Restores frame 1 background cleanly from frame 3 (top banner verbatim, bottom box
    via 2D-quadratic per-channel calibration strictly inside the English text+outline mask)
    and renders crisp 12px SimSun mode-"1" bitmap Chinese text with 1px 8-connected black outline.
  - Replaces frame 4 completion banner with crisp 12px SimSun mode-"1" bitmap Chinese text
    (`191x14` at offset `(17, 7)`, canvas `226x32`).
  - Packs both patched frames 100% losslessly into their exact original zlib byte slots
    (`24845` and `414` bytes), preserving NPK size (58250), 316-byte header + SHA-256,
    and IMG member length (57934).

Usage:
  python tools/us100_mythconverter_ui_cn.py --dry-run --preview-dir runtime/mythconverter-ui-preview
  python tools/us100_mythconverter_ui_cn.py --apply --preview-dir runtime/mythconverter-ui-preview
  python tools/us100_mythconverter_ui_cn.py --rollback
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import shutil
import struct
import subprocess
import sys

import numpy as np
from PIL import Image, ImageDraw, ImageFont

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
from us100_quest_act import inflate_exact  # noqa: E402
from us100_localize_events_ui import (  # noqa: E402
    _try_compress_exact_any_hdr,
    encode_pixels_native,
    verify_npk_header_sha256,
)

DEFAULT_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_interface2_itemtoolwindow_mythconverter.NPK")
DEFAULT_ANI_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_interface2_itemtoolwindow_mythconverter_ani.NPK")
DEFAULT_BACKUP_DIR = Path(__file__).resolve().parent.parent / "runtime" / "mythconverter-ui-backup"
DEFAULT_FONT = Path(r"C:\Windows\Fonts\simsun.ttc")

IMG_NAME = "sprite/interface2/itemtoolwindow/mythconverter/mythconverter.img"

TOP_TEXT = "请选择要变换的神话装备。"
BOT_LINES = (
    "进行神话变换时，",
    "装备的强化/增幅数值、附魔",
    "及神话专属属性将会重置。",
)
COMPLETE_TEXT = "神话变换已完成。"

GOLD_MAIN = (208, 170, 89, 255)
GOLD_COMPLETE = (246, 197, 32, 255)
OUTLINE_BLACK = (0, 0, 0, 255)


def _ensure_dfo_closed() -> None:
    out = subprocess.run(
        ["tasklist", "/FI", "IMAGENAME eq DFO.exe", "/NH"],
        capture_output=True,
        text=True,
        check=False,
    )
    if "DFO.exe" in (out.stdout or ""):
        raise RuntimeError("DFO.exe is currently running; close the client before modifying NPK files")


def dilate_8conn(mask: np.ndarray) -> np.ndarray:
    """1px 8-connected binary dilation using pure numpy."""
    h, w = mask.shape
    out = np.zeros_like(mask, dtype=bool)
    for dy in (-1, 0, 1):
        for dx in (-1, 0, 1):
            y0, y1 = max(0, dy), h + min(0, dy)
            x0, x1 = max(0, dx), w + min(0, dx)
            out[y0:y1, x0:x1] |= mask[y0 - dy : y1 - dy, x0 - dx : x1 - dx]
    return out


def render_bitmap_line(text: str, font: ImageFont.FreeTypeFont) -> np.ndarray:
    """Render a single line with SimSun 12px mode-'1' bitmap strike, tightly cropped to glyph bbox."""
    canvas_w = max(256, len(text) * 16 + 32)
    tmp = Image.new("1", (canvas_w, 30), 0)
    draw = ImageDraw.Draw(tmp)
    draw.text((4, 4), text, font=font, fill=1)
    bbox = tmp.getbbox()
    if bbox is None:
        raise ValueError(f"rendered empty bitmap for text: {text!r}")
    x0, y0, x1, y1 = bbox
    arr = np.asarray(tmp, dtype=bool)
    return arr[y0:y1, x0:x1]


def check_font_glyphs(font: ImageFont.FreeTypeFont, texts: list[str]) -> None:
    notdef = bytes(font.getmask("\ufffe"))
    notdef_size = font.getmask("\ufffe").size
    for text in texts:
        for ch in set(text):
            if ch.isspace():
                continue
            bm = font.getmask(ch)
            if bm.size == notdef_size and bytes(bm) == notdef:
                raise ValueError(f"font missing glyph {ch!r} (U+{ord(ch):04X})")


def paste_outlined_glyph(
    canvas: np.ndarray,
    glyph: np.ndarray,
    ox: int,
    oy: int,
    fill_rgba: tuple[int, int, int, int],
    outline_rgba: tuple[int, int, int, int] = OUTLINE_BLACK,
    bounds: tuple[int, int, int, int] | None = None,
) -> tuple[int, int, int, int]:
    """Composite glyph mask with 1px 8-connected outline onto RGBA uint8 canvas."""
    h, w, _ = canvas.shape
    gh, gw = glyph.shape
    # Full bounding box including 1px outline
    bx0, by0, bx1, by1 = ox - 1, oy - 1, ox + gw + 1, oy + gh + 1
    if bx0 < 0 or by0 < 0 or bx1 > w or by1 > h:
        raise ValueError(
            f"outlined glyph box {(bx0, by0, bx1, by1)} overflows canvas {(w, h)}"
        )
    if bounds is not None:
        lx, ly, rx, ry = bounds
        if bx0 < lx or by0 < ly or bx1 > rx or by1 > ry:
            raise ValueError(
                f"outlined glyph box {(bx0, by0, bx1, by1)} violates safe bounds {bounds}"
            )
    full_mask = np.zeros((h, w), dtype=bool)
    full_mask[oy : oy + gh, ox : ox + gw] = glyph
    outline_mask = dilate_8conn(full_mask) & ~full_mask
    canvas[outline_mask] = outline_rgba
    canvas[full_mask] = fill_rgba
    return (bx0, by0, bx1, by1)


def restore_frame1_background(orig_f1: np.ndarray, orig_f3: np.ndarray) -> np.ndarray:
    """Restore clean textless frame_1 background from frame_3 with zero blur/ghosting."""
    clean = orig_f1.copy()
    # Top banner (y=0..34): exact copy from textless frame_3
    clean[0:35, :, :] = orig_f3[0:35, :, :]
    # Middle zone (y=35..152): untouched from orig_f1 (preserves subtle glow alpha=1..4)

    # Bottom box interior (y=153..221, x=6..219)
    sy0, sy1, sx0, sx1 = 153, 222, 6, 220
    sub1 = orig_f1[sy0:sy1, sx0:sx1].copy()
    sub3 = orig_f3[sy0:sy1, sx0:sx1].astype(np.float64)

    is_gold = (
        (sub1[:, :, 0] == 208)
        & (sub1[:, :, 1] == 170)
        & (sub1[:, :, 2] == 89)
    )
    gold_count = int(is_gold.sum())
    if gold_count != 1284:
        raise ValueError(f"unexpected bottom gold pixel count: {gold_count} (expected 1284)")

    text_mask = is_gold | dilate_8conn(is_gold)
    fit_mask = ~text_mask

    h_sub, w_sub = sub1.shape[:2]
    yy, xx = np.mgrid[0:h_sub, 0:w_sub]
    yn = yy / 70.0
    xn = xx / 220.0

    def build_basis(v: np.ndarray, y_arr: np.ndarray, x_arr: np.ndarray) -> np.ndarray:
        return np.column_stack([
            v,
            v * y_arr,
            v * x_arr,
            v * (y_arr ** 2),
            v * (x_arr ** 2),
            np.ones_like(v),
            y_arr,
            x_arr,
            y_arr ** 2,
            x_arr ** 2,
        ])

    for ch in range(3):
        a_fit = build_basis(sub3[fit_mask, ch], yn[fit_mask], xn[fit_mask])
        y_fit = sub1[fit_mask, ch].astype(np.float64)
        coef, *_ = np.linalg.lstsq(a_fit, y_fit, rcond=None)
        a_rep = build_basis(sub3[text_mask, ch], yn[text_mask], xn[text_mask])
        pred = np.clip(np.round(a_rep @ coef), 0, 255).astype(np.uint8)
        sub1[text_mask, ch] = pred

    sub1[text_mask, 3] = 255
    clean[sy0:sy1, sx0:sx1] = sub1
    return clean


def patch_frame1(
    orig_frame: atlas.Frame,
    frame3: atlas.Frame,
    font: ImageFont.FreeTypeFont,
) -> tuple[atlas.Frame, Image.Image, dict]:
    kind, comp, w, h, orig_sz, x, y, cw, ch = struct.unpack("<IIIIIiiII", orig_frame.meta)
    if (kind, comp, w, h) != (16, 6, 226, 226):
        raise ValueError(f"unexpected frame_1 spec: {(kind, comp, w, h, orig_sz)}")

    orig_f1 = np.asarray(orig_frame.image().convert("RGBA"), dtype=np.uint8)
    orig_f3 = np.asarray(frame3.image().convert("RGBA"), dtype=np.uint8)
    clean_arr = restore_frame1_background(orig_f1, orig_f3)
    clean_im = Image.fromarray(clean_arr, "RGBA")

    out_arr = clean_arr.copy()

    # Top banner: centered in x=0..226, y=0..30
    top_glyph = render_bitmap_line(TOP_TEXT, font)
    tgh, tgw = top_glyph.shape
    tox = (w - tgw) // 2
    toy = (30 - tgh) // 2
    top_box = paste_outlined_glyph(
        out_arr,
        top_glyph,
        tox,
        toy,
        fill_rgba=GOLD_MAIN,
        bounds=(10, 4, 216, 27),
    )

    # Bottom box: 3 centered lines in x=6..220, y=153..221, pitch 18px
    bot_glyphs = [render_bitmap_line(line, font) for line in BOT_LINES]
    pitch = 18
    last_gh = bot_glyphs[-1].shape[0]
    total_h = pitch * (len(bot_glyphs) - 1) + last_gh
    # Center the 3-line block vertically inside [153, 222)
    start_y = 153 + (69 - total_h) // 2
    bot_boxes = []
    for i, glyph in enumerate(bot_glyphs):
        gh, gw = glyph.shape
        ox = 6 + (214 - gw) // 2
        oy = start_y + i * pitch
        box = paste_outlined_glyph(
            out_arr,
            glyph,
            ox,
            oy,
            fill_rgba=GOLD_MAIN,
            bounds=(10, 155, 216, 220),
        )
        bot_boxes.append(box)

    out_im = Image.fromarray(out_arr, "RGBA")
    raw_px = encode_pixels_native(out_im, kind)
    blob = _try_compress_exact_any_hdr(raw_px, orig_sz, orig_frame.raw[:2])
    if blob is None:
        import zlib
        best = len(zlib.compress(raw_px, 9))
        raise ValueError(
            f"frame_1 failed lossless exact-slot pack: min_z9={best} > orig_sz={orig_sz}"
        )
    expected_len = w * h * 4
    if len(blob) != orig_sz or inflate_exact(blob, expected_len) != raw_px:
        raise AssertionError("frame_1 lossless round-trip verification failed")

    info = {
        "frame": 1,
        "size": [w, h],
        "orig_slot": orig_sz,
        "packed_size": len(blob),
        "top_box": list(top_box),
        "bot_boxes": [list(b) for b in bot_boxes],
    }
    return atlas.Frame(orig_frame.meta, blob), clean_im, info


def patch_frame4(
    orig_frame: atlas.Frame,
    font: ImageFont.FreeTypeFont,
) -> tuple[atlas.Frame, dict]:
    kind, comp, w, h, orig_sz, ox_orig, oy_orig, cw, ch = struct.unpack("<IIIIIiiII", orig_frame.meta)
    if (kind, comp, w, h) != (14, 6, 191, 13):
        raise ValueError(f"unexpected frame_4 spec: {(kind, comp, w, h, orig_sz)}")

    new_w, new_h = 191, 14
    new_ox, new_oy = 17, 7
    out_arr = np.zeros((new_h, new_w, 4), dtype=np.uint8)

    glyph = render_bitmap_line(COMPLETE_TEXT, font)
    gh, gw = glyph.shape
    gx = (new_w - gw) // 2
    gy = 1
    comp_box = paste_outlined_glyph(
        out_arr,
        glyph,
        gx,
        gy,
        fill_rgba=GOLD_COMPLETE,
        bounds=(0, 0, new_w, new_h),
    )

    out_im = Image.fromarray(out_arr, "RGBA")
    raw_px = encode_pixels_native(out_im, kind)
    blob = _try_compress_exact_any_hdr(raw_px, orig_sz, orig_frame.raw[:2])
    if blob is None:
        import zlib
        best = len(zlib.compress(raw_px, 9))
        raise ValueError(
            f"frame_4 failed lossless exact-slot pack: min_z9={best} > orig_sz={orig_sz}"
        )
    expected_len = new_w * new_h * 2
    if len(blob) != orig_sz or inflate_exact(blob, expected_len) != raw_px:
        raise AssertionError("frame_4 lossless round-trip verification failed")

    new_meta = struct.pack("<IIIIIiiII", kind, comp, new_w, new_h, orig_sz, new_ox, new_oy, cw, ch)
    info = {
        "frame": 4,
        "old_size": [w, h],
        "new_size": [new_w, new_h],
        "old_off": [ox_orig, oy_orig],
        "new_off": [new_ox, new_oy],
        "orig_slot": orig_sz,
        "packed_size": len(blob),
        "glyph_box": list(comp_box),
    }
    return atlas.Frame(new_meta, blob), info


def build_localized_npk(
    source_npk: Path,
    font_path: Path,
    preview_dir: Path | None = None,
    ani_npk: Path = DEFAULT_ANI_NPK,
) -> tuple[bytes, dict]:
    font = ImageFont.truetype(str(font_path), size=12)
    check_font_glyphs(font, [TOP_TEXT, *BOT_LINES, COMPLETE_TEXT])

    orig_npk = source_npk.read_bytes()
    entries = atlas.index(source_npk)
    if IMG_NAME.casefold() not in entries:
        raise KeyError(f"{IMG_NAME} not found in {source_npk}")
    member_off, member_sz = entries[IMG_NAME.casefold()]
    orig_img = orig_npk[member_off : member_off + member_sz]
    orig_frames = atlas.split_img(orig_img)
    if len(orig_frames) != 7:
        raise ValueError(f"expected 7 frames in {IMG_NAME}, got {len(orig_frames)}")

    new_f1, clean_f1_im, info_f1 = patch_frame1(orig_frames[1], orig_frames[3], font)
    new_f4, info_f4 = patch_frame4(orig_frames[4], font)

    new_frames = list(orig_frames)
    new_frames[1] = new_f1
    new_frames[4] = new_f4

    table = b"".join(
        f.meta if isinstance(f, atlas.Frame) else struct.pack("<II", 17, f)
        for f in new_frames
    )
    body = b"".join(f.raw for f in new_frames if isinstance(f, atlas.Frame))
    rebuilt_img = orig_img[:16] + struct.pack("<I", len(table)) + orig_img[20:32] + table + body

    if len(rebuilt_img) != len(orig_img):
        raise AssertionError(f"IMG size mismatch: {len(rebuilt_img)} != {len(orig_img)}")

    verified_frames = atlas.split_img(rebuilt_img)
    for idx in (0, 2, 3, 5, 6):
        if verified_frames[idx] != orig_frames[idx]:
            raise AssertionError(f"untouched frame {idx} mutated")

    new_npk_buf = bytearray(orig_npk)
    new_npk_buf[member_off : member_off + member_sz] = rebuilt_img
    new_npk = bytes(new_npk_buf)

    if len(new_npk) != len(orig_npk):
        raise AssertionError(f"NPK size mismatch: {len(new_npk)} != {len(orig_npk)}")
    if new_npk[:member_off] != orig_npk[:member_off]:
        raise AssertionError("NPK header bytes mutated")
    if not verify_npk_header_sha256(new_npk):
        raise AssertionError("NPK header SHA-256 check failed")

    if preview_dir is not None:
        preview_dir.mkdir(parents=True, exist_ok=True)
        clean_f1_im.save(preview_dir / "frame_1_clean_bg.png")

        dec_f0 = verified_frames[0].image().convert("RGBA")
        dec_f1 = verified_frames[1].image().convert("RGBA")
        dec_f3 = verified_frames[3].image().convert("RGBA")
        dec_f4 = verified_frames[4].image().convert("RGBA")
        dec_f5 = verified_frames[5].image().convert("RGBA")

        dec_f1.save(preview_dir / "frame_1_localized.png")

        # frame_4 composited at (17, 7) on top banner of frame_3
        banner = dec_f3.crop((0, 0, 226, 36)).copy()
        _, _, _, _, _, ox4, oy4, _, _ = struct.unpack("<IIIIIiiII", verified_frames[4].meta)
        banner.alpha_composite(dec_f4, (ox4, oy4))
        banner.save(preview_dir / "frame_4_on_banner.png")

        # in-game composite: frame_0 + optional ssrfront_80[29] + frame_5 + frame_1
        comp_im = Image.new("RGBA", (226, 226), (18, 18, 24, 255))
        comp_im.alpha_composite(dec_f0, (0, 0))
        if ani_npk.is_file():
            ani_name = "sprite/interface2/itemtoolwindow/mythconverter/ani/ssrfront_80.img"
            try:
                ani_raw = atlas.member(ani_npk, ani_name)
                ani_frames = atlas.split_img(ani_raw)
                if len(ani_frames) > 29 and isinstance(ani_frames[29], atlas.Frame):
                    aura = ani_frames[29].image().convert("RGBA")
                    # Additive-style blend approximation matching game glow
                    a_base = np.asarray(comp_im, dtype=np.int16)
                    a_glow = np.asarray(aura, dtype=np.int16)
                    alpha_g = a_glow[:, :, 3:4] / 255.0
                    a_base[:, :, :3] = np.clip(a_base[:, :, :3] + a_glow[:, :, :3] * alpha_g, 0, 255)
                    comp_im = Image.fromarray(a_base.astype(np.uint8), "RGBA")
            except Exception:
                pass
        comp_im.alpha_composite(dec_f1, (0, 0))
        comp_im.alpha_composite(dec_f5, ((226 - dec_f5.width) // 2, 61))
        comp_im.save(preview_dir / "composite_in_game.png")

    report = {
        "source_npk": str(source_npk),
        "npk_len": len(new_npk),
        "img_len": len(rebuilt_img),
        "header_end": member_off,
        "header_sha256_valid": True,
        "untouched_frames_verified": [0, 2, 3, 5, 6],
        "patched": [info_f1, info_f4],
    }
    return new_npk, report


def apply_localization(
    npk_path: Path,
    backup_dir: Path,
    font_path: Path,
    preview_dir: Path | None,
    dry_run: bool,
) -> dict:
    bak_path = backup_dir / f"{npk_path.name}.bak"
    manifest_path = backup_dir / "manifest.json"
    source_npk = bak_path if bak_path.exists() else npk_path
    source_sha = atlas.digest(source_npk)

    out_bytes, report = build_localized_npk(source_npk, font_path, preview_dir=preview_dir)
    if dry_run:
        return {
            "mode": "dry_run",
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

    # Read back and verify installed file
    installed = npk_path.read_bytes()
    if len(installed) != report["npk_len"]:
        raise AssertionError("installed NPK size mismatch")
    if not verify_npk_header_sha256(installed):
        raise AssertionError("installed NPK header SHA-256 invalid")
    atlas.split_img(atlas.member(npk_path, IMG_NAME))

    patched_sha = atlas.digest(npk_path)
    manifest = {
        "mode": "apply",
        "target_npk": str(npk_path),
        "backup_npk": str(bak_path),
        "original_sha256": source_sha,
        "patched_sha256": patched_sha,
        "font": str(font_path),
        "updated_at": datetime.now(timezone.utc).isoformat(),
        **report,
    }
    manifest_path.write_text(json.dumps(manifest, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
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
    parser.add_argument("--font", type=Path, default=DEFAULT_FONT)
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
            args.font,
            args.preview_dir,
            dry_run=args.dry_run,
        )
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
