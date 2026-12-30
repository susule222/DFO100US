# -*- coding: utf-8 -*-
"""Zero-blur pure-lossless Simplified Chinese UI localization for the Card System (4 NPKs).

Targets in `D:\\DNF\\client\\100US\\DFO\\ImagePacks2\\`:
  1. sprite_interface2_itemtoolwindow_cardsystem.NPK         (cardsystem.img, f1..f4)
  2. sprite_interface2_itemtoolwindow_cardsystem_tab.NPK     (tab.img,        f0..f7)
  3. sprite_interface2_itemtoolwindow_cardsystem_compose.NPK (compose.img,    f6..f12)
  4. sprite_interface2_itemtoolwindow_cardsystem_upgrade.NPK (upgrade.img,    f15, f17..f23)

Enforces:
  - Always reads pristine original NPKs from `runtime/cardsystem-ui-backup/` (creating it once on first run).
  - Strictly asserts `stats == {"lossless": N}` per patched IMG (ZERO `step_*`, ZERO `quantized`).
  - Exact NPK byte length unchanged, exact member offsets/sizes preserved, `verify_npk_header_sha256 == True`.
  - Pixel-exact donor splicing (ZERO blur!) for `compose/f07`, `upgrade/f15`, `compose/f12`, and `upgrade/f22`.
  - Never force-kills `DFO.exe` or overwrites live NPKs while `DFO.exe` is running.

Usage:
  python tools/us100_cardsystem_ui_cn.py --dry-run --preview-dir runtime/cardsystem-ui-preview
  python tools/us100_cardsystem_ui_cn.py --apply --preview-dir runtime/cardsystem-ui-preview
  python tools/us100_cardsystem_ui_cn.py --rollback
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
    render_bitmap_line,
)
from us100_dalbi_ui_cn import (  # noqa: E402
    _composite_centered,
    _draw_bitmap_text,
    _render_ss_text,
)
from us100_fest511_ui_cn import _replace_npk_members_in_place  # noqa: E402
from us100_localize_events_ui import (  # noqa: E402
    repack_img_member_in_place,
    verify_npk_header_sha256,
)
from us100_neomachine_ui_cn import _apply_affine_color, _fit_affine_color  # noqa: E402

REPO_ROOT = Path(__file__).resolve().parent.parent
CLIENT_PACKS = Path(r"D:\DNF\client\100US\DFO\ImagePacks2")
DEFAULT_BACKUP_DIR = REPO_ROOT / "runtime" / "cardsystem-ui-backup"
DEFAULT_PREVIEW_DIR = REPO_ROOT / "runtime" / "cardsystem-ui-preview"

FONT_BOLD_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Bold (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyhbd.ttc"),
)
FONT_MED_CANDIDATES = (
    Path(r"C:\Windows\Fonts\Noto Sans SC Medium (TrueType).otf"),
    Path(r"C:\Windows\Fonts\msyh.ttc"),
)
FONT_BITMAP = Path(r"C:\Windows\Fonts\simsun.ttc")

NPK_CARD = "sprite_interface2_itemtoolwindow_cardsystem.NPK"
NPK_TAB = "sprite_interface2_itemtoolwindow_cardsystem_tab.NPK"
NPK_COMP = "sprite_interface2_itemtoolwindow_cardsystem_compose.NPK"
NPK_UPG = "sprite_interface2_itemtoolwindow_cardsystem_upgrade.NPK"

IMG_CARD = "sprite/interface2/itemtoolwindow/cardsystem/cardsystem.img"
IMG_TAB = "sprite/interface2/itemtoolwindow/cardsystem/tab/tab.img"
IMG_COMP = "sprite/interface2/itemtoolwindow/cardsystem/compose/compose.img"
IMG_UPG = "sprite/interface2/itemtoolwindow/cardsystem/upgrade/upgrade.img"

ALL_NPKS = (NPK_CARD, NPK_TAB, NPK_COMP, NPK_UPG)


def _resolve_font(candidates: tuple[Path, ...]) -> Path:
    for p in candidates:
        if p.is_file():
            return p
    raise FileNotFoundError(f"Font not found in {candidates}")


def _ensure_backups(backup_dir: Path) -> dict[str, Path]:
    """Snapshot pristine originals once; always return paths to backup NPKs."""
    backup_dir.mkdir(parents=True, exist_ok=True)
    manifest_path = backup_dir / "manifest.json"
    manifest: dict[str, dict] = {}
    if manifest_path.is_file():
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))

    paths: dict[str, Path] = {}
    updated = False
    for name in ALL_NPKS:
        bak = backup_dir / name
        if not bak.is_file():
            live = CLIENT_PACKS / name
            if not live.is_file():
                raise FileNotFoundError(f"Missing live NPK: {live}")
            raw = live.read_bytes()
            bak.write_bytes(raw)
            manifest[name] = {
                "live": str(live),
                "orig_sha256": hashlib.sha256(raw).hexdigest(),
                "bytes": len(raw),
                "ts": datetime.now(timezone.utc).isoformat(),
            }
            updated = True
        paths[name] = bak
    if updated or not manifest_path.is_file():
        manifest_path.write_text(json.dumps(manifest, ensure_ascii=False, indent=2), encoding="utf-8")
    return paths


def _render_glow_layer(alpha_mask: Image.Image, glow_rgb: tuple[int, int, int], blur_r: float, gain: float = 1.0) -> Image.Image:
    """Create a soft colored outer glow RGBA image from an L alpha mask."""
    blurred = alpha_mask.filter(ImageFilter.GaussianBlur(blur_r))
    ba = np.clip(np.asarray(blurred, dtype=np.float32) * gain, 0.0, 255.0).astype(np.uint8)
    out = Image.new("RGBA", alpha_mask.size, (glow_rgb[0], glow_rgb[1], glow_rgb[2], 0))
    out.putalpha(Image.fromarray(ba, "L"))
    return out


def _render_bmp_glow_sprite(
    size: tuple[int, int],
    text: str,
    bmp_font: ImageFont.FreeTypeFont,
    fill_rgb: tuple[int, int, int],
    *,
    glow_rgb: tuple[int, int, int] | None = None,
    glow_blur: float = 1.6,
    glow_gain: float = 1.0,
    shadow_rgb: tuple[int, int, int] | None = None,
    outline_rgb: tuple[int, int, int] | None = None,
    alpha_scale: float = 1.0,
    pos: tuple[int, int] | None = None,
    center_x: int | None = None,
    top_y: int | None = None,
) -> Image.Image:
    """Render crisp 12px SimSun mode-'1' text on transparent canvas with optional outline/shadow/glow."""
    w, h = size
    canvas = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    _check_font_glyphs(bmp_font, [text])
    bm = render_bitmap_line(text, bmp_font)
    bh, bw = bm.shape
    if pos is not None:
        px, py = pos
    elif center_x is not None and top_y is not None:
        px = int(round(center_x - bw / 2.0))
        py = int(top_y)
    else:
        px = int(round((w - bw) / 2.0))
        py = int(round((h - bh) / 2.0))

    # Build text alpha mask
    tm = Image.new("L", (w, h), 0)
    tm_np = np.asarray(tm).copy()
    sy0, sx0 = max(0, -py), max(0, -px)
    sy1, sx1 = min(bh, h - py), min(bw, w - px)
    if sy1 > sy0 and sx1 > sx0:
        tm_np[py + sy0 : py + sy1, px + sx0 : px + sx1] = bm[sy0:sy1, sx0:sx1].astype(np.uint8) * 255
    tm = Image.fromarray(tm_np, "L")

    if glow_rgb is not None:
        canvas.alpha_composite(_render_glow_layer(tm, glow_rgb, glow_blur, gain=glow_gain))

    if outline_rgb is not None or shadow_rgb is not None:
        ov = Image.new("RGBA", (w, h), (0, 0, 0, 0))
        if outline_rgb is not None:
            for dy in (-1, 0, 1):
                for dx in (-1, 0, 1):
                    if dx or dy:
                        ov.paste(Image.new("RGBA", (w, h), (*outline_rgb, 255)), (dx, dy), tm)
        if shadow_rgb is not None:
            ov.paste(Image.new("RGBA", (w, h), (*shadow_rgb, 255)), (1, 1), tm)
        canvas.alpha_composite(ov)

    fg = Image.new("RGBA", (w, h), (*fill_rgb, 0))
    fg.putalpha(tm)
    canvas.alpha_composite(fg)

    if alpha_scale < 1.0:
        arr = np.asarray(canvas).copy()
        arr[:, :, 3] = np.clip(np.round(arr[:, :, 3].astype(np.float32) * alpha_scale), 0, 255).astype(np.uint8)
        canvas = Image.fromarray(arr, "RGBA")
    return canvas


def _patch_cardsystem(src_npk: Path, bmp_font: ImageFont.FreeTypeFont, previews: dict[str, Image.Image]) -> tuple[bytes, dict]:
    """Patch cardsystem.img f1..f4 (`较低` / `中等` / `较高` / `必成`)."""
    raw = atlas.member(src_npk, IMG_CARD)
    patches = {
        1: lambda im: _render_bmp_glow_sprite(im.size, "较低", bmp_font, (187, 187, 187)),
        2: lambda im: _render_bmp_glow_sprite(im.size, "中等", bmp_font, (187, 187, 187)),
        3: lambda im: _render_bmp_glow_sprite(im.size, "较高", bmp_font, (0, 184, 248), glow_rgb=(0, 128, 224), glow_blur=1.6, glow_gain=1.15),
        4: lambda im: _render_bmp_glow_sprite(im.size, "必成", bmp_font, (68, 218, 22), glow_rgb=(32, 164, 12), glow_blur=1.6, glow_gain=1.15),
    }
    stats: dict[str, int] = {}
    new_img, items = repack_img_member_in_place(raw, patches, stats=stats)
    if stats != {"lossless": len(patches)}:
        raise AssertionError(f"cardsystem.img not pure lossless: {stats}")
    for fi, im in items:
        previews[f"card_f{fi:02d}"] = im
    patched = _replace_npk_members_in_place(src_npk.read_bytes(), {IMG_CARD.lower(): new_img})
    return patched, {"npk": NPK_CARD, "bytes": len(patched), "sha256": hashlib.sha256(patched).hexdigest(), "stats": stats}


def _patch_tab_frame(
    im: Image.Image,
    keep_x_end: int,
    label: str,
    bmp_font: ImageFont.FreeTypeFont,
    fill_rgb: tuple[int, int, int],
    pos: tuple[int, int],
    *,
    alpha_scale: float = 1.0,
    glow_rgb: tuple[int, int, int] | None = None,
) -> Image.Image:
    """Keep icon region x=0..keep_x_end-1 untouched; clear text area and stamp crisp Chinese label."""
    arr = np.asarray(im.convert("RGBA")).copy()
    arr[:, keep_x_end:, :] = 0
    out = Image.fromarray(arr, "RGBA")
    txt = _render_bmp_glow_sprite(
        out.size, label, bmp_font, fill_rgb,
        glow_rgb=glow_rgb, glow_blur=1.8, glow_gain=1.2,
        alpha_scale=alpha_scale, pos=pos,
    )
    out.alpha_composite(txt)
    return out


def _patch_tab(src_npk: Path, bmp_font: ImageFont.FreeTypeFont, previews: dict[str, Image.Image]) -> tuple[bytes, dict]:
    """Patch tab.img f0..f7 (`卡片合成` & `卡片升级` tabs)."""
    raw = atlas.member(src_npk, IMG_TAB)
    # Keep canvas-aligned positions so switching states causes 0px jump:
    #   Tab 1: f00/01/03 have off=(50,0) -> x=36 -> canvas_x=86; f02 has off=(37,0) -> x=49 -> canvas_x=86!
    #   Tab 2: f04/05/07 have off=(40,12)-> x=35,y=12 -> canvas=(75,24); f06 has off=(30,2) -> x=45,y=22 -> canvas=(75,24)!
    def _patch_tab_f02(im: Image.Image) -> Image.Image:
        arr = np.asarray(im.convert("RGBA")).copy()
        arr[:, 49:, :] = 0
        # Softly fade trailing pure-green glow at x=47..48 (keep card border R>=180 intact!)
        for cx, mult in ((47, 0.72), (48, 0.35)):
            pure_glow = arr[:, cx, 0] < 180
            arr[pure_glow, cx, 3] = np.round(arr[pure_glow, cx, 3].astype(np.float32) * mult).astype(np.uint8)
        out = Image.fromarray(arr, "RGBA")
        txt = _render_bmp_glow_sprite(
            out.size, "卡片合成", bmp_font, (144, 214, 58),
            glow_rgb=(68, 210, 32), glow_blur=1.8, glow_gain=1.2,
            alpha_scale=1.0, pos=(49, 24),
        )
        out.alpha_composite(txt)
        return out

    patches = {
        0: lambda im: _patch_tab_frame(im, 35, "卡片合成", bmp_font, (116, 183, 45), (36, 24), alpha_scale=135 / 255.0),
        1: lambda im: _patch_tab_frame(im, 35, "卡片合成", bmp_font, (132, 198, 52), (36, 24), alpha_scale=1.0),
        2: _patch_tab_f02,
        3: lambda im: _patch_tab_frame(im, 35, "卡片合成", bmp_font, (128, 128, 128), (36, 24), alpha_scale=72 / 255.0),
        4: lambda im: _patch_tab_frame(im, 33, "卡片升级", bmp_font, (227, 174, 76), (35, 12), alpha_scale=135 / 255.0),
        5: lambda im: _patch_tab_frame(im, 33, "卡片升级", bmp_font, (235, 186, 84), (35, 12), alpha_scale=1.0),
        6: lambda im: _patch_tab_frame(im, 43, "卡片升级", bmp_font, (244, 198, 92), (45, 22), alpha_scale=1.0, glow_rgb=(230, 148, 24)),
        7: lambda im: _patch_tab_frame(im, 33, "卡片升级", bmp_font, (128, 128, 128), (35, 12), alpha_scale=72 / 255.0),
    }
    stats: dict[str, int] = {}
    new_img, items = repack_img_member_in_place(raw, patches, stats=stats)
    if stats != {"lossless": len(patches)}:
        raise AssertionError(f"tab.img not pure lossless: {stats}")
    for fi, im in items:
        previews[f"tab_f{fi:02d}"] = im
    patched = _replace_npk_members_in_place(src_npk.read_bytes(), {IMG_TAB.lower(): new_img})
    return patched, {"npk": NPK_TAB, "bytes": len(patched), "sha256": hashlib.sha256(patched).hexdigest(), "stats": stats}


def _patch_choose_btn_normal(im: Image.Image, label: str, bmp_font: ImageFont.FreeTypeFont, fg_rgb: tuple[int, int, int]) -> Image.Image:
    """Keep left book/card icon x=0..14 untouched; clear text area and render crisp 1px-outlined Chinese."""
    arr = np.asarray(im.convert("RGBA")).copy()
    arr[:, 15:, :] = 0
    out = Image.fromarray(arr, "RGBA")
    txt = _render_bmp_glow_sprite(
        out.size, label, bmp_font, fg_rgb,
        outline_rgb=(0, 0, 0), pos=(20, 4),
    )
    out.alpha_composite(txt)
    return out


def _patch_choose_btn_hover(icon_src: Image.Image, out_size: tuple[int, int], label: str, bmp_font: ImageFont.FreeTypeFont) -> Image.Image:
    """Rebuild hover-glow button cleanly with unified cyan outer glow around both pristine icon & Chinese text."""
    w, h = out_size
    fg_layer = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    icon = icon_src.convert("RGBA").crop((0, 0, 15, icon_src.height))
    fg_layer.alpha_composite(icon, (3, 2))
    txt = _render_bmp_glow_sprite(
        (w, h), label, bmp_font, (242, 232, 178),
        outline_rgb=(0, 0, 0), pos=(23, 6),
    )
    fg_layer.alpha_composite(txt)
    glow = _render_glow_layer(fg_layer.split()[3], (96, 240, 255), blur_r=1.8, gain=1.25)
    out = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    out.alpha_composite(glow)
    out.alpha_composite(fg_layer)
    return out


def _splice_stone_donor(
    target_im: Image.Image,
    donor_bg: Image.Image,
    dx: int,
    dy: int,
    rect: tuple[int, int, int, int],
) -> Image.Image:
    """Zero-blur stone texture donor splice with per-channel affine color match & 2px feather."""
    dst = np.asarray(target_im.convert("RGBA")).copy()
    h, w, _ = dst.shape
    bg = np.asarray(donor_bg.convert("RGBA"))
    patch = bg[dy : dy + h, dx : dx + w, :3]

    # Fit affine color on clean surrounding rows below the old text (y=64..86, x=14..209)
    ref_mask = np.zeros((h, w), dtype=bool)
    ref_mask[64:86, 14:209] = True
    gain, bias = _fit_affine_color(patch, dst[:, :, :3], ref_mask, gain_bounds=(0.75, 1.25))
    matched = _apply_affine_color(patch, gain, bias)

    x0, y0, x1, y1 = rect
    yy, xx = np.mgrid[y0:y1, x0:x1]
    fx = np.clip(np.minimum((xx - x0 + 1.0) / 3.0, (x1 - xx) / 3.0), 0.0, 1.0)
    fy = np.clip(np.minimum((yy - y0 + 1.0) / 3.0, (y1 - yy) / 3.0), 0.0, 1.0)
    alpha = (fx * fy)[:, :, None].astype(np.float32)

    cur = dst[y0:y1, x0:x1, :3].astype(np.float32)
    rep = matched[y0:y1, x0:x1, :3].astype(np.float32)
    dst[y0:y1, x0:x1, :3] = np.clip(np.round(cur * (1.0 - alpha) + rep * alpha), 0, 255).astype(np.uint8)
    return Image.fromarray(dst, "RGBA")


def _patch_compose(
    src_comp: Path,
    upg_f15_donor: Image.Image,
    bold_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
    previews: dict[str, Image.Image],
) -> tuple[bytes, dict]:
    """Patch compose.img f6..f12."""
    raw = atlas.member(src_comp, IMG_COMP)
    frames = atlas.split_img(raw)
    comp_f00 = frames[0].image()
    comp_f08 = frames[8].image()
    upg_ring = np.asarray(upg_f15_donor.convert("RGBA"))

    def _p_f06(im: Image.Image) -> Image.Image:
        arr = np.asarray(im.convert("RGBA")).copy()
        arr[:20, :, :] = 0
        out = Image.fromarray(arr, "RGBA")
        txt = _render_bmp_glow_sprite(out.size, "当前品级", bmp_font, (192, 132, 34), shadow_rgb=(18, 10, 2), center_x=38, top_y=5)
        out.alpha_composite(txt)
        return out

    def _p_f07(im: Image.Image) -> Image.Image:
        arr = np.asarray(im.convert("RGBA")).copy()
        # Copy pristine clean gold ring + black circle from upgrade/f15[0:52] (zero blur!)
        arr[:52, :, :] = upg_ring[:52, :, :]
        out = Image.fromarray(arr, "RGBA")
        txt = _render_bmp_glow_sprite(out.size, "下一品级", bmp_font, (192, 132, 34), shadow_rgb=(10, 6, 0), center_x=38, top_y=27)
        out.alpha_composite(txt)
        return out

    def _p_f12(im: Image.Image) -> Image.Image:
        out = _splice_stone_donor(im, comp_f00, 45, 59, (18, 40, 206, 65))
        title = _render_ss_text(
            "卡片合成完成！", bold_font, 15,
            fill=(146, 255, 68, 255),
            shadow_rgba=(42, 200, 20, 210), shadow_off=(0, 0), shadow_blur=2.2,
            scale=2, tracking=0.5,
        )
        _composite_centered(out, title, 112, 41)
        return out

    patches = {
        6: _p_f06,
        7: _p_f07,
        8: lambda im: _patch_choose_btn_normal(im, "选择合成卡片", bmp_font, (200, 185, 126)),
        9: lambda im: _patch_choose_btn_hover(comp_f08, im.size, "选择合成卡片", bmp_font),
        10: lambda im: _patch_choose_btn_normal(im, "选择合成卡片", bmp_font, (166, 149, 80)),
        11: lambda im: _patch_choose_btn_normal(im, "选择合成卡片", bmp_font, (126, 126, 126)),
        12: _p_f12,
    }
    stats: dict[str, int] = {}
    new_img, items = repack_img_member_in_place(raw, patches, stats=stats)
    if stats != {"lossless": len(patches)}:
        raise AssertionError(f"compose.img not pure lossless: {stats}")
    for fi, im in items:
        previews[f"comp_f{fi:02d}"] = im
    patched = _replace_npk_members_in_place(src_comp.read_bytes(), {IMG_COMP.lower(): new_img})
    return patched, {"npk": NPK_COMP, "bytes": len(patched), "sha256": hashlib.sha256(patched).hexdigest(), "stats": stats}


def _patch_upgrade(
    src_upg: Path,
    comp_f07_donor: Image.Image,
    bold_font: Path,
    med_font: Path,
    bmp_font: ImageFont.FreeTypeFont,
    previews: dict[str, Image.Image],
) -> tuple[bytes, dict]:
    """Patch upgrade.img f15, f17..f23."""
    raw = atlas.member(src_upg, IMG_UPG)
    frames = atlas.split_img(raw)
    upg_f01 = frames[1].image()
    upg_f17 = frames[17].image()
    comp_rib = np.asarray(comp_f07_donor.convert("RGBA"))

    def _p_f15(im: Image.Image) -> Image.Image:
        arr = np.asarray(im.convert("RGBA")).copy()
        # Exact MAE=0.000 clean blue ribbon splice from compose/f07[46:105] -> upgrade/f15[52:111]!
        arr[52:111, :, :] = comp_rib[46:105, :, :]
        out = Image.fromarray(arr, "RGBA")
        txt = _render_bmp_glow_sprite(
            out.size, "成功率", bmp_font, (192, 166, 112),
            shadow_rgb=(6, 18, 28), center_x=38, top_y=63,
        )
        out.alpha_composite(txt)
        return out

    def _p_f21(im: Image.Image) -> Image.Image:
        out = Image.new("RGBA", im.size, (0, 0, 0, 0))
        hdr = _render_ss_text(
            "当前属性与升级详情", med_font, 13,
            fill=(198, 138, 34, 255),
            shadow_rgba=(16, 10, 2, 230), shadow_off=(1, 1),
            scale=2, tracking=0.5,
        )
        _composite_centered(out, hdr, im.width // 2, (im.height - hdr.height) // 2)
        return out

    def _p_f22(im: Image.Image) -> Image.Image:
        out = _splice_stone_donor(im, upg_f01, 45, 79, (18, 40, 206, 65))
        # kind=14 ARGB1555: use crisp alpha_threshold=96 + tight dark outline so pure lossless passes cleanly!
        title = _render_ss_text(
            "卡片升级结果", bold_font, 15,
            gradient=((255, 224, 96), (232, 162, 32)),
            stroke_fill=(38, 22, 4, 255), stroke_width=1.2,
            scale=4, tracking=0.6, alpha_threshold=96,
        )
        _composite_centered(out, title, 112, 41)
        return out

    def _p_f23(im: Image.Image) -> Image.Image:
        out = Image.new("RGBA", im.size, (0, 0, 0, 0))
        big = _render_ss_text(
            "卡片升级", bold_font, 26,
            gradient=((255, 206, 68), (224, 128, 16)),
            stroke_fill=(38, 18, 4, 255), stroke_width=1.4,
            shadow_rgba=(12, 6, 0, 200), shadow_off=(0, 2),
            scale=4, tracking=1.0,
        )
        _composite_centered(out, big, im.width // 2, (im.height - big.height) // 2)
        return out

    patches = {
        15: _p_f15,
        17: lambda im: _patch_choose_btn_normal(im, "选择升级卡片", bmp_font, (200, 185, 126)),
        18: lambda im: _patch_choose_btn_hover(upg_f17, im.size, "选择升级卡片", bmp_font),
        19: lambda im: _patch_choose_btn_normal(im, "选择升级卡片", bmp_font, (166, 149, 80)),
        20: lambda im: _patch_choose_btn_normal(im, "选择升级卡片", bmp_font, (126, 126, 126)),
        21: _p_f21,
        22: _p_f22,
        23: _p_f23,
    }
    stats: dict[str, int] = {}
    new_img, items = repack_img_member_in_place(raw, patches, stats=stats)
    if stats != {"lossless": len(patches)}:
        raise AssertionError(f"upgrade.img not pure lossless: {stats}")
    for fi, im in items:
        previews[f"upg_f{fi:02d}"] = im
    patched = _replace_npk_members_in_place(src_upg.read_bytes(), {IMG_UPG.lower(): new_img})
    return patched, {"npk": NPK_UPG, "bytes": len(patched), "sha256": hashlib.sha256(patched).hexdigest(), "stats": stats}


def _save_preview_sheets(previews: dict[str, Image.Image], preview_dir: Path, src_paths: dict[str, Path]) -> None:
    preview_dir.mkdir(parents=True, exist_ok=True)
    bg = (22, 24, 30, 255)

    # 1. cardsystem 3x strip
    s1 = Image.new("RGBA", (44 * 4 * 3 + 40, 20 * 3 + 24), bg)
    d1 = ImageDraw.Draw(s1)
    for idx, fi in enumerate((1, 2, 3, 4)):
        im = previews[f"card_f{fi:02d}"]
        im3 = im.resize((im.width * 3, im.height * 3), Image.Resampling.NEAREST)
        x0 = idx * 140 + 8
        d1.rectangle([x0 - 1, 17, x0 + im3.width, 18 + im3.height], outline=(80, 90, 110, 255))
        s1.alpha_composite(im3, (x0, 18))
        d1.text((x0, 2), f"card f{fi:02d}", fill=(255, 224, 120, 255))
    s1.save(preview_dir / "sheet_cardsystem_3x.png")

    # 2. tab 2x strip (2 rows of 4)
    s2 = Image.new("RGBA", (220 * 4, 120 * 2), bg)
    d2 = ImageDraw.Draw(s2)
    for idx in range(8):
        r, c = divmod(idx, 4)
        im = previews[f"tab_f{idx:02d}"]
        im2 = im.resize((im.width * 2, im.height * 2), Image.Resampling.NEAREST)
        x0, y0 = c * 220 + 6, r * 120 + 18
        s2.alpha_composite(im2, (x0, y0))
        d2.text((x0, r * 120 + 2), f"tab f{idx:02d}", fill=(255, 224, 120, 255))
    s2.save(preview_dir / "sheet_tab_2x.png")

    # 3. compose & upgrade small frames sheet
    s3 = Image.new("RGBA", (800, 340), bg)
    d3 = ImageDraw.Draw(s3)
    items = [
        ("comp_f06", 10, 18, 1), ("comp_f07", 100, 18, 1), ("upg_f15", 200, 18, 1),
        ("upg_f23", 300, 18, 1), ("upg_f21", 460, 18, 1),
        ("comp_f08", 10, 150, 1), ("comp_f09", 10, 178, 1), ("comp_f10", 10, 208, 1), ("comp_f11", 10, 236, 1),
        ("upg_f17", 200, 150, 1), ("upg_f18", 200, 178, 1), ("upg_f19", 200, 208, 1), ("upg_f20", 200, 236, 1),
        # 2x zoomed ribbon badges at bottom right
        ("comp_f06", 390, 140, 2), ("comp_f07", 550, 140, 2), ("upg_f15", 660, 140, 2),
    ]
    for k, x, y, sc in items:
        im = previews[k]
        if sc > 1:
            im = im.resize((im.width * sc, im.height * sc), Image.Resampling.NEAREST)
        s3.alpha_composite(im, (x, y))
        d3.text((x, y - 13), f"{k} ({sc}x)", fill=(255, 224, 120, 255))
    s3.save(preview_dir / "sheet_badges_and_btns.png")

    # 4. Result panels side by side (compose f12 & upgrade f22)
    previews["comp_f12"].save(preview_dir / "comp_f12.png")
    previews["upg_f22"].save(preview_dir / "upg_f22.png")

    # 5. Simulated Card Upgrade window composite matching user screenshot!
    upg_frames = atlas.split_img(atlas.member(src_paths[NPK_UPG], IMG_UPG))
    win = Image.new("RGBA", (364, 490), (8, 8, 10, 255))
    win.alpha_composite(upg_frames[0].image(), (0, 0))
    win.alpha_composite(upg_frames[1].image(), (0, 30))
    win.alpha_composite(previews["tab_f00"], (50, 0))
    win.alpha_composite(previews["tab_f06"], (210, 2))
    win.alpha_composite(previews["upg_f15"], (144, 152))
    win.alpha_composite(previews["card_f03"], (164, 232))
    win.alpha_composite(previews["upg_f21"], (87, 290))
    win.alpha_composite(previews["upg_f17"], (218, 468))
    win.save(preview_dir / "composite_upgrade_window.png")


def main() -> None:
    ap = argparse.ArgumentParser(description="Zero-blur pure-lossless Card System UI localizer (4 NPKs)")
    ap.add_argument("--dry-run", action="store_true")
    ap.add_argument("--apply", action="store_true")
    ap.add_argument("--rollback", action="store_true")
    ap.add_argument("--backup-dir", type=Path, default=DEFAULT_BACKUP_DIR)
    ap.add_argument("--preview-dir", type=Path, default=DEFAULT_PREVIEW_DIR)
    args = ap.parse_args()

    if args.rollback:
        _ensure_dfo_closed()
        manifest = args.backup_dir / "manifest.json"
        if not manifest.is_file():
            raise FileNotFoundError(f"No rollback manifest: {manifest}")
        info = json.loads(manifest.read_text(encoding="utf-8"))
        restored = []
        for name, meta in info.items():
            bak = args.backup_dir / name
            live = Path(meta["live"])
            shutil.copy2(bak, live)
            restored.append(name)
        print(json.dumps({"status": "rolled_back", "packs": restored}, ensure_ascii=False, indent=2))
        return

    if args.apply:
        _ensure_dfo_closed()

    bold_font = _resolve_font(FONT_BOLD_CANDIDATES)
    med_font = _resolve_font(FONT_MED_CANDIDATES)
    bmp_font = ImageFont.truetype(str(FONT_BITMAP), size=12)

    src_paths = _ensure_backups(args.backup_dir)
    # Cross-NPK pristine donors (NEVER touch mutated images!)
    comp_f07_donor = atlas.split_img(atlas.member(src_paths[NPK_COMP], IMG_COMP))[7].image()
    upg_f15_donor = atlas.split_img(atlas.member(src_paths[NPK_UPG], IMG_UPG))[15].image()

    previews: dict[str, Image.Image] = {}
    built = [
        _patch_cardsystem(src_paths[NPK_CARD], bmp_font, previews),
        _patch_tab(src_paths[NPK_TAB], bmp_font, previews),
        _patch_compose(src_paths[NPK_COMP], upg_f15_donor, bold_font, bmp_font, previews),
        _patch_upgrade(src_paths[NPK_UPG], comp_f07_donor, bold_font, med_font, bmp_font, previews),
    ]

    _save_preview_sheets(previews, args.preview_dir, src_paths)

    if args.apply:
        for data, info in built:
            live = CLIENT_PACKS / info["npk"]
            tmp = live.with_suffix(".NPK.tmp")
            tmp.write_bytes(data)
            shutil.move(str(tmp), str(live))
            if not verify_npk_header_sha256(live.read_bytes()):
                raise AssertionError(f"Post-apply header SHA-256 invalid: {live}")

    print(json.dumps({
        "status": "applied" if args.apply else "dry_run",
        "dfo_running": _is_dfo_running(),
        "preview_dir": str(args.preview_dir),
        "packs": [info for _, info in built],
    }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
