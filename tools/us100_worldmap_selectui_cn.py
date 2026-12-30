# -*- coding: utf-8 -*-
"""Step 3: Losslessly restore degraded worldmap backgrounds & localize residual EN/KR selectdungeon/loading UI."""
from __future__ import annotations

from pathlib import Path
import struct
import sys

import numpy as np
from PIL import Image, ImageDraw

sys.path.insert(0, str(Path(__file__).resolve().parent))
import us100_ui_atlas as atlas  # noqa: E402
import us100_dungeon_l10n_common as C  # noqa: E402

# 7 worldmap backgrounds that were downgraded from ARGB8888 (kind=16) to ARGB1555 (kind=14)
# with 640KB-820KB of empty zero slack in 2026-11-28 batch script.
# All 7 are text-free backgrounds in 115US (1067x600), verified pixel-aligned at x_offset=133.
DEGRADED_WORLDMAP_BGS = [
    "granfloris.img",
    "behemoth.img",
    "charnak.img",
    "noirpera.img",
    "northmyre.img",
    "skycastle.img",
    "underfoot.img",
]


def _clean_horizontal_band_median(arr: np.ndarray, x0: int, x1: int, y0: int, y1: int, sx0: int, sx1: int) -> None:
    """Replace [y0:y1, x0:x1] per-row with median color sampled from clean strip [y0:y1, sx0:sx1]."""
    for y in range(y0, y1):
        med = np.median(arr[y, sx0:sx1], axis=0).astype(np.uint8)
        arr[y, x0:x1] = med


def _patch_sd02_tab(im: Image.Image, text: str, fill, stroke_fill=(24, 10, 4, 240)) -> Image.Image:
    """Clean English label from a 133x19 / 133x17 brown tab preserving its horizontal gradient & border."""
    arr = np.array(im.convert("RGBA"), dtype=np.uint8).copy()
    w, h = im.size
    # Sample clean left & right vertical strips (x=2..7 and x=w-8..w-2) per row for seamless bevel!
    for y in range(2, h - 2):
        # Skip the bottom/top outer dark border if transparent
        sample = np.concatenate([arr[y, 2:8], arr[y, w - 8:w - 2]], axis=0)
        med = np.median(sample, axis=0).astype(np.uint8)
        arr[y, 7:w - 7] = med
    out = Image.fromarray(arr, "RGBA")
    txt = C.render_text_ss(text, C.FONT_BOLD, 12, fill, stroke_fill=stroke_fill, stroke_w=1, ss=3)
    if txt.width > w - 10:
        sc = (w - 10) / txt.width
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    if txt.height > h - 2:
        sc = (h - 2) / txt.height
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    C.composite_centered(out, txt, w // 2, h // 2 + (1 if h == 19 else 0))
    return out


def _patch_sd02_hell_banner(im: Image.Image, count_text: str) -> Image.Image:
    """Clean Korean text next to the key icon on frames 281/282/283 and render crisp Chinese."""
    arr = np.array(im.convert("RGBA"), dtype=np.uint8).copy()
    # Clean orange banner strip strictly to the right of the key icon (x=54..196, y=114..132)
    # Sample clean wood texture strip right below text (y=131..134) and left/right (x=185..198)
    for y in range(114, 132):
        # Blend from clean column immediately left (x=54) and right (x=188..198)
        left_px = arr[y, 53].astype(np.float32)
        right_px = np.median(arr[y, 188:198], axis=0).astype(np.float32)
        width = 188 - 54
        t = np.linspace(0.0, 1.0, width, dtype=np.float32)[:, None]
        arr[y, 54:188] = np.clip(left_px * (1.0 - t) + right_px * t, 0, 255).astype(np.uint8)
    out = Image.fromarray(arr, "RGBA")
    txt = C.render_text_ss(
        f"消耗{count_text}张深渊派对邀请函",
        C.FONT_BOLD,
        11,
        (255, 238, 175, 255),
        stroke_fill=(55, 16, 4, 240),
        stroke_w=1,
        ss=3,
    )
    if txt.width > 132:
        sc = 132 / txt.width
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    C.composite_centered(out, txt, 121, 123)
    return out


def _patch_transparent_label(w: int, h: int, text: str, size: int, fill, stroke_fill=(0, 0, 0, 240), stroke_w: int = 1) -> Image.Image:
    out = Image.new("RGBA", (w, h), (0, 0, 0, 0))
    txt = C.render_text_ss(text, C.FONT_BOLD, size, fill, stroke_fill=stroke_fill, stroke_w=stroke_w, ss=3)
    if txt.width > w - 1:
        sc = (w - 1) / txt.width
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    if txt.height > h:
        sc = h / txt.height
        txt = txt.resize((max(1, int(txt.width * sc)), max(1, int(txt.height * sc))), Image.Resampling.LANCZOS)
    C.composite_centered(out, txt, w // 2, h // 2)
    return out


def _patch_hero_bar(im: Image.Image, text: str) -> Image.Image:
    """Frame 390 (123x22): dark ornate 'Hero' badge."""
    arr = np.array(im.convert("RGBA"), dtype=np.uint8).copy()
    # Replace interior text band x=34..89, y=4..18 using flanking clean background columns
    for y in range(4, 18):
        left_px = arr[y, 33].astype(np.float32)
        right_px = arr[y, 90].astype(np.float32)
        w = 90 - 34
        t = np.linspace(0.0, 1.0, w, dtype=np.float32)[:, None]
        arr[y, 34:90] = np.clip(left_px * (1.0 - t) + right_px * t, 0, 255).astype(np.uint8)
    out = Image.fromarray(arr, "RGBA")
    txt = C.render_text_ss(text, C.FONT_BOLD, 12, (255, 224, 165, 255), stroke_fill=(28, 12, 4, 240), stroke_w=1, ss=3)
    C.composite_centered(out, txt, 62, 11)
    return out


def fix_sprite_worldmap() -> dict:
    npk = "sprite_worldmap.NPK"
    p0 = C.US100_PACKS / npk
    pu = C.US115_PACKS / npk
    i0, iu = atlas.index(p0), atlas.index(pu)
    b0, bu = p0.read_bytes(), pu.read_bytes()

    repl: dict[str, bytes] = {}
    stats = {"bg_upgraded": [], "sd02_mode": None, "sd02_patched": [], "failed": []}

    # 1. Restore 7 degraded worldmap backgrounds from 115US 1067x600 -> crop [133:933, 0:600] as lossless kind=16!
    for name in DEGRADED_WORLDMAP_BGS:
        k = f"sprite/worldmap/{name}"
        o0, s0 = i0[k]
        d0 = b0[o0:o0 + s0]
        du = bu[iu[k][0]:iu[k][0] + iu[k][1]]
        h0, f0 = C.parse_v2_raw(d0)
        hu, fu = C.parse_v2_raw(du)
        im_u = C.decode_v2_frame(fu[0], fu)
        assert im_u.size == (1067, 600), f"{name}: unexpected 115US size {im_u.size}"
        crop_u = im_u.crop((133, 0, 933, 600))
        # Sanity check pixel alignment against existing 100US frame
        im_0 = C.decode_v2_frame(f0[0], f0)
        mae = np.abs(
            np.array(im_0, dtype=np.int16)[100:500:8, ::8, :3]
            - np.array(crop_u, dtype=np.int16)[100:500:8, ::8, :3]
        ).mean()
        if mae > 8.0:
            stats["failed"].append((name, f"alignment mae={mae:.2f}"))
            continue
        new_f = [C.make_v2_frame_from_image(crop_u, kind=16, ox=0, oy=0, cw=800, ch=600, level=9)]
        try:
            blob, mode = C.pack_v2_in_place(h0, new_f, s0, allow_lsb_quant=True, max_quant=4, zopfli_iters=15)
            repl[k] = blob
            stats["bg_upgraded"].append((name, mode, f"mae={mae:.2f}"))
            if name == "granfloris.img":
                C.save_grid_compare("wm_granfloris", [im_0], [crop_u], cols=1, cell_w=400, cell_h=300, limit=1)
        except Exception as e:
            stats["failed"].append((name, str(e)))

    # 2. Localize residual EN/KR frames inside selectdungeon02.img
    k_sd = "sprite/worldmap/selectdungeon02.img"
    o0, s0 = i0[k_sd]
    d0 = b0[o0:o0 + s0]
    h0, f0 = C.parse_v2_raw(d0)
    new_fs = list(f0)
    patched: dict[int, Image.Image] = {}
    before_sheet = []
    after_sheet = []

    def apply_patch(fi: int, new_im: Image.Image) -> None:
        orig = f0[fi]
        assert orig[0] == "F"
        old_im = C.decode_v2_frame(orig, f0)
        assert new_im.size == old_im.size, f"sd02[{fi}] size drift {new_im.size} != {old_im.size}"
        # Always encode patched UI text frames as crisp ARGB8888 (kind=16)
        new_fs[fi] = C.make_v2_frame_from_image(new_im, kind=16, ox=orig[5], oy=orig[6], cw=orig[7], ch=orig[8], level=9)
        patched[fi] = new_im
        before_sheet.append(old_im)
        after_sheet.append(new_im)

    # Frame 110: Token Free (43x11)
    apply_patch(110, _patch_transparent_label(43, 11, "免复活币", 10, (255, 228, 120, 255), stroke_w=1))
    # Frame 163: EXP UP (30x20)
    apply_patch(163, _patch_transparent_label(30, 20, "经验\nUP", 9, (130, 255, 95, 255), stroke_fill=(10, 45, 8, 245), stroke_w=1))
    # Frames 281-283: Korean hell invite banners
    for fi, cnt in ((281, "30"), (282, "45"), (283, "60")):
        old_im = C.decode_v2_frame(f0[fi], f0)
        apply_patch(fi, _patch_sd02_hell_banner(old_im, cnt))
    # Frames 300-307: Fast Leveling Dungeon / Scenario Dungeon brown tabs
    # Normal (cream text) vs selected/hover (gold text)
    tab_specs = {
        300: ("成长加速地下城", (245, 222, 168, 255)),
        301: ("成长加速地下城", (255, 244, 195, 255)),
        302: ("剧情地下城", (245, 222, 168, 255)),
        303: ("剧情地下城", (255, 244, 195, 255)),
        304: ("成长加速地下城", (230, 200, 130, 255)),
        305: ("成长加速地下城", (255, 232, 155, 255)),
        306: ("剧情地下城", (230, 200, 130, 255)),
        307: ("剧情地下城", (255, 232, 155, 255)),
    }
    for fi, (label, fill) in tab_specs.items():
        old_im = C.decode_v2_frame(f0[fi], f0)
        apply_patch(fi, _patch_sd02_tab(old_im, label, fill))
    # Frame 364: The beast (51x17)
    apply_patch(364, _patch_transparent_label(51, 17, "魔兽", 12, (255, 205, 110, 255), stroke_fill=(45, 16, 4, 245), stroke_w=1))
    # Frame 390: Hero (123x22)
    apply_patch(390, _patch_hero_bar(C.decode_v2_frame(f0[390], f0), "英雄"))
    # Frame 403: EXP UP (43x13) - visible directly in Luke Raid screenshot!
    apply_patch(403, _patch_transparent_label(43, 13, "经验UP", 10, (140, 255, 85, 255), stroke_fill=(12, 48, 8, 245), stroke_w=1))

    untouched = set(range(len(f0))) - set(patched.keys())
    try:
        blob_sd, mode_sd = C.pack_v2_in_place(
            h0, new_fs, s0, allow_lsb_quant=True, max_quant=4, zopfli_iters=15, untouched_indices=untouched
        )
        repl[k_sd] = blob_sd
        stats["sd02_mode"] = mode_sd
        stats["sd02_patched"] = sorted(patched.keys())
        # Save visual preview grid (scaled cleanly to readable cells)
        C.save_grid_compare("sd02_patched", before_sheet, after_sheet, cols=4, cell_w=200, cell_h=60, limit=16)
    except Exception as e:
        stats["failed"].append(("selectdungeon02.img", str(e)))

    if repl:
        stats["sha256"] = C.install_npk_strict(npk, repl)

    print(f"[{npk}] bg_upgraded={len(stats['bg_upgraded'])} sd02_mode={stats['sd02_mode']} sd02_n={len(stats['sd02_patched'])} failed={stats['failed']}")
    for row in stats["bg_upgraded"]:
        print(f"  BG: {row}")
    return stats


def fix_dungeonloading() -> dict:
    npk = "sprite_interface2_dungeonloading.NPK"
    p0 = C.US100_PACKS / npk
    i0 = atlas.index(p0)
    k = sorted(i0)[0]
    raw = C.read_member(p0, k)
    v5f = C.parse_v5_full(raw)

    patches: dict[int, Image.Image] = {}
    before, after = [], []
    texts = {
        6: "与回归玩家组队中。  通关经验值+20% / 免费黄金翻牌",
        7: "与回归玩家组队中。  通关经验值+20% / 黄金翻牌 1+1",
    }
    for fi, txt_str in texts.items():
        im = v5f[fi][8].copy()
        arr = np.array(im, dtype=np.uint8).copy()
        # Sample clean background strip at x=450..465 per row (outside text x=44..438)
        for y in range(4, 26):
            med = np.median(arr[y, 448:468], axis=0).astype(np.uint8)
            arr[y, 32:452] = med
        out = Image.fromarray(arr, "RGBA")
        # Render main white sentence + warm gold bonus suffix for faithful look
        parts = txt_str.split("  ")
        t1 = C.render_text_ss(parts[0], C.FONT_BOLD, 13, (255, 255, 255, 255), stroke_fill=(12, 8, 8, 245), stroke_w=1, ss=3)
        t2 = C.render_text_ss(parts[1], C.FONT_BOLD, 12, (255, 224, 150, 255), stroke_fill=(16, 10, 6, 245), stroke_w=1, ss=3)
        gap = 12
        total_w = t1.width + gap + t2.width
        x0 = (out.width - total_w) // 2
        out.alpha_composite(t1, (x0, (out.height - t1.height) // 2))
        out.alpha_composite(t2, (x0 + t1.width + gap, (out.height - t2.height) // 2 + 1))
        patches[fi] = out
        before.append(v5f[fi][8])
        after.append(out)

    blob, st = C.repack_v5_in_place(raw, patches, img_name=k)
    sha = C.install_npk_strict(npk, {k: blob})
    C.save_grid_compare("dungeonloading_banners", before, after, cols=1, cell_w=491, cell_h=30, limit=2)
    print(f"[{npk}] updated frames {sorted(patches.keys())} stats={st} sha256={sha[:16]}")
    return {"npk": npk, "stats": st, "sha256": sha}


def main() -> None:
    fix_sprite_worldmap()
    fix_dungeonloading()


if __name__ == "__main__":
    main()
