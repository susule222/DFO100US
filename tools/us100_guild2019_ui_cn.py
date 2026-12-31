# -*- coding: utf-8 -*-
"""Lossless in-place Chinese localization for US100 Guild 2019 UI sprites.

Covers 6 Guild 2019 NPKs (strict in-place: exact byte length, exact NpkIndex.etc
offsets/sizes, valid 32-byte header SHA-256, pure lossless zopfli, zero k=16->14/15
downgrades, zero GaussianBlur / lerp_rect_v on textured backgrounds):
  1. sprite_interface2_ui_community_guild_2019_guildpr.NPK
  2. sprite_interface2_ui_community_guild_2019.NPK
  3. sprite_interface2_ui_community_guild_2019_guildsetting.NPK
  4. sprite_interface2_ui_community_guild_2019_guildranking.NPK
  5. sprite_interface2_ui_community_guild_2019_guildsetup.NPK
  6. sprite_interface2_ui_community_guild_2019_guildmember.NPK
"""
from __future__ import annotations

from pathlib import Path
import shutil
import subprocess
import sys

import numpy as np
from PIL import Image, ImageDraw, ImageFont

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path.insert(0, str(HERE))

import us100_ui_atlas as atlas  # noqa: E402
from us100_fest511_ui_cn import _replace_npk_members_in_place  # noqa: E402
from us100_localize_events_ui import verify_npk_header_sha256  # noqa: E402
from us100_dungeon_l10n_common import (  # noqa: E402
    CN115_PACKS,
    FONT_BOLD,
    FONT_REG,
    US100_PACKS,
    decode_v2_frame,
    make_v2_frame_from_image,
    pack_v2_in_place,
    parse_v2_raw,
    read_member,
    sha256_file,
    _verify_any_img_blob,
)
from us100_cerashop_ui_cn import harmonic_inpaint, render_text_layer, save_compare  # noqa: E402

BACKUP_DIR = ROOT / "runtime" / "guild-l10n-backup"
PREVIEW_DIR = ROOT / "runtime" / "guild-l10n-preview"

SIMSUN_CAND = Path(r"C:\Windows\Fonts\simsun.ttc")
FONT_CRISP = SIMSUN_CAND if SIMSUN_CAND.exists() else FONT_REG


def ensure_dfo_closed() -> None:
    r = subprocess.run(
        ["tasklist", "/FI", "IMAGENAME eq DFO.exe", "/NH"],
        capture_output=True,
        text=True,
    )
    if "DFO.exe" in r.stdout:
        raise RuntimeError("DFO.exe is running; please close it before patching NPKs.")


def ensure_backup(npk_name: str) -> Path:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak = BACKUP_DIR / npk_name
    live = US100_PACKS / npk_name
    if not bak.exists():
        shutil.copy2(live, bak)
    return bak


def install_npk(npk_name: str, member_blobs: dict[str, bytes]) -> str:
    bak = ensure_backup(npk_name)
    bak_bytes = bak.read_bytes()
    bak_idx = atlas.index(bak)
    norm: dict[str, bytes] = {}
    for k, v in member_blobs.items():
        lk = k.casefold()
        if lk not in bak_idx:
            raise KeyError(f"{npk_name}: missing member {k}")
        exp_sz = bak_idx[lk][1]
        if len(v) != exp_sz:
            raise AssertionError(f"{npk_name} :: {k}: size {len(v)} != {exp_sz}")
        _verify_any_img_blob(v, f"{npk_name}::{k}")
        norm[lk] = v

    live = US100_PACKS / npk_name
    live_bytes = live.read_bytes()
    assert len(live_bytes) == len(bak_bytes), f"{npk_name}: live len != bak len"
    assert atlas.index(live) == bak_idx, f"{npk_name}: live index != bak index"

    out = _replace_npk_members_in_place(live_bytes, norm)
    assert len(out) == len(bak_bytes), f"{npk_name}: out len != bak len"
    assert verify_npk_header_sha256(out), f"{npk_name}: invalid header SHA-256"

    tmp = US100_PACKS / f".{npk_name}.tmp"
    tmp.write_bytes(out)
    try:
        assert atlas.index(tmp) == bak_idx, f"{npk_name}: tmp index != bak index"
        tmp.replace(live)
    except PermissionError:
        if tmp.exists():
            tmp.unlink()
        raise
    return sha256_file(live)


def draw_crisp_text(
    im: Image.Image,
    text: str,
    xy: tuple[float, float],
    font_size: int,
    fill: tuple[int, int, int, int],
    *,
    anchor: str = "mm",
    font_path: Path | None = None,
    shadow: tuple[int, int, tuple[int, int, int, int]] | None = None,
    bold: bool = False,
    ss: int = 1,
) -> Image.Image:
    """Draw razor-sharp CJK UI label (native 1x SimSun/YaHei or supersampled)."""
    if ss > 1:
        layer = render_text_layer(
            im.size,
            text,
            xy,
            font_size,
            fill,
            bold=bold,
            anchor=anchor,
            shadow=shadow,
            ss=ss,
        )
        return Image.alpha_composite(im, layer)
    fp = font_path or (FONT_BOLD if bold else FONT_CRISP)
    f = ImageFont.truetype(str(fp), font_size)
    out = im.copy()
    d = ImageDraw.Draw(out)
    if shadow is not None:
        dx, dy, scol = shadow
        d.text((xy[0] + dx, xy[1] + dy), text, font=f, fill=scol, anchor=anchor)
    d.text(xy, text, font=f, fill=fill, anchor=anchor)
    return out


def copy_col_strip(arr: np.ndarray, src_x: int, x0: int, x1: int, y0: int, y1: int) -> None:
    """Replace header cell [y0:y1, x0:x1] with exact vertical gradient from clean column src_x."""
    strip = arr[y0:y1, src_x:src_x + 1, :].copy()
    arr[y0:y1, x0:x1, :] = strip


def clear_button_interior_by_col(arr: np.ndarray, src_x: int, x0: int, x1: int, y0: int, y1: int) -> None:
    """Restore flat/vertical-gradient button face from a clean column inside the border."""
    strip = arr[y0:y1, src_x:src_x + 1, :].copy()
    arr[y0:y1, x0:x1, :] = strip


def wipe_text_harmonic(arr: np.ndarray, x0: int, y0: int, x1: int, y1: int, mask_fn, dilate: int = 1) -> None:
    """Tight stroke-only mask + red-black SOR discrete Laplace harmonic inpainting (zero blur)."""
    roi = arr[y0:y1, x0:x1, :]
    m = mask_fn(roi)
    if dilate > 0:
        cur = m.copy()
        for _ in range(dilate):
            pad = np.pad(cur, 1, mode="constant", constant_values=False)
            cur = (
                pad[:-2, 1:-1] | pad[2:, 1:-1] | pad[1:-1, :-2] | pad[1:-1, 2:]
                | pad[:-2, :-2] | pad[:-2, 2:] | pad[2:, :-2] | pad[2:, 2:] | cur
            )
        m = cur
    full_mask = np.zeros(arr.shape[:2], dtype=bool)
    full_mask[y0:y1, x0:x1] = m
    if np.any(full_mask):
        harmonic_inpaint(arr, full_mask, iters=200, omega=1.65)


def transplant_cn_frame(cn_frame: tuple, us_frame: tuple, *, keep_cn_size: bool = True) -> tuple:
    """Pure-lossless transplant of CN115 v2 frame keeping exact US100 canvas alignment."""
    if keep_cn_size:
        return cn_frame
    im = decode_v2_frame(cn_frame)
    uw, uh, uox, uoy, ucw, uch = us_frame[3], us_frame[4], us_frame[5], us_frame[6], us_frame[7], us_frame[8]
    canvas = Image.new("RGBA", (uw, uh), (0, 0, 0, 0))
    canvas.alpha_composite(im, (0, 0))
    return make_v2_frame_from_image(canvas, kind=16, ox=uox, oy=uoy, cw=ucw, ch=uch)


def patch_guildpr_f00(src: Image.Image) -> Image.Image:
    """Replace 4 English headers in US100 guildpr.img f00 (630x446), preserving exact gradient & dividers."""
    arr = np.array(src.convert("RGBA")).copy()
    # Exact dividers at y=177..195: [0..5], [214..216], [300..302], [340..342], [544..546], [624..629]
    # Header vertical gradient interior: y=177..195 (top gold border y=176, bottom gold border y=195)
    # Clean source col: x=20 (empty inside col 1)
    y0, y1 = 177, 195
    cells = [
        (7, 213, "公会名称", True),
        # Leave col 2 (218..299) untouched: XUI label_name renders "公会会长名称" here!
        (304, 339, "人数", True),
        (344, 543, "公会介绍", True),
        (548, 623, "加入", True),
    ]
    for x0, x1, _, _ in cells:
        copy_col_strip(arr, 20, x0, x1, y0, y1)
    im = Image.fromarray(arr, "RGBA")
    gold = (174, 145, 64, 255)
    shadow = (12, 8, 4, 220)
    for x0, x1, label, _ in cells:
        cx = (x0 + x1) / 2.0
        # Baseline matches XUI label_name (y=180..191 -> center y=185.5)
        im = draw_crisp_text(im, label, (cx, 186), 12, gold, anchor="mm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    return im


def patch_guildpr_f18(src: Image.Image) -> Image.Image:
    """Replace 5 English headers in US100 guildpr.img f18 (630x386), preserving exact gradient & dividers."""
    arr = np.array(src.convert("RGBA")).copy()
    # Exact dividers at y=118..136: [0..5], [214..216], [366..368], [426..428], [544..546], [624..629]
    y0, y1 = 118, 136
    cells = [
        (7, 213, "公会名称"),
        (218, 365, "公会会长名称"),
        (370, 425, "人数"),
        (430, 543, "排名点数"),
        (548, 623, "加入"),
    ]
    for x0, x1, _ in cells:
        copy_col_strip(arr, 20, x0, x1, y0, y1)
    im = Image.fromarray(arr, "RGBA")
    gold = (174, 145, 64, 255)
    shadow = (12, 8, 4, 220)
    for x0, x1, label in cells:
        cx = (x0 + x1) / 2.0
        im = draw_crisp_text(im, label, (cx, 127), 12, gold, anchor="mm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    return im


def patch_guildsetting_f00(src: Image.Image) -> Image.Image:
    """Replace 5 English left-column labels in guildsetting.img f00 (480x300) cleanly."""
    arr = np.array(src.convert("RGBA")).copy()
    # Label bands measured:
    #   Channel:        y=17..25  x=40..78
    #   Notice:         y=51..59  x=49..78
    #   Joining Method: y=146..167 x=23..57 (wait: check full width up to x=84)
    #   Tendency:       y=179..189 x=11..58
    #   Introduction:   y=215..223 x=23..78
    # Wipe bright text pixels with harmonic inpainting (zero blur!)
    boxes = [
        (36, 14, 83, 29),
        (44, 48, 83, 63),
        (16, 142, 65, 171),
        (6, 175, 65, 193),
        (18, 211, 83, 227),
    ]
    for bx0, by0, bx1, by1 in boxes:
        wipe_text_harmonic(
            arr, bx0, by0, bx1, by1,
            lambda roi: (roi[:, :, 0] > 75) & (roi[:, :, 0].astype(int) - roi[:, :, 2].astype(int) > 15),
            dilate=1,
        )
    im = Image.fromarray(arr, "RGBA")
    gold = (206, 156, 82, 255)
    shadow = (8, 6, 4, 210)
    # Right-align labels matching US100 x=78 / x=58 clean margins
    labels = [
        ("推荐频道", (78, 21), "rm"),
        ("公告", (78, 55), "rm"),
        ("加入方式", (59, 156), "rm"),
        ("公会倾向", (59, 184), "rm"),
        ("公会介绍", (78, 219), "rm"),
    ]
    for txt, xy, anc in labels:
        im = draw_crisp_text(im, txt, xy, 12, gold, anchor=anc, font_path=FONT_CRISP, shadow=(1, 1, shadow))
    return im


def patch_guildranking_f18(src: Image.Image) -> Image.Image:
    """Replace 'Objective' and 'Earned Pts.' in US100 guildranking.img f18 (317x229)."""
    arr = np.array(src.convert("RGBA")).copy()
    # Header row text y=91..99, segs=[(89, 133), (243, 297)], divider at x=222
    # Check clean column strip inside header band y=86..104
    y0, y1 = 87, 103
    copy_col_strip(arr, 30, 82, 145, y0, y1)
    copy_col_strip(arr, 30, 232, 305, y0, y1)
    im = Image.fromarray(arr, "RGBA")
    col = (225, 197, 147, 255)
    shadow = (10, 8, 6, 210)
    im = draw_crisp_text(im, "条件", (111, 95), 12, col, anchor="mm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    im = draw_crisp_text(im, "获得点数", (269, 95), 12, col, anchor="mm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    return im


def patch_guildmember_title(src: Image.Image, label: str, text_end_x: int, *, shift_flourish: int = 0) -> Image.Image:
    """Keep flourish art (x >= text_end_x) untouched, replace English title on left."""
    arr = np.array(src.convert("RGBA")).copy()
    w, h = src.size
    if shift_flourish > 0:
        flourish = arr[:, text_end_x:w - shift_flourish, :].copy()
        arr[:, :, :] = 0
        arr[:, text_end_x + shift_flourish:w, :] = flourish
        draw_end = text_end_x + shift_flourish
    else:
        arr[:, :text_end_x, :] = 0
        draw_end = text_end_x
    im = Image.fromarray(arr, "RGBA")
    gold = (206, 156, 82, 255)
    shadow = (10, 8, 4, 220)
    im = draw_crisp_text(im, label, (draw_end - 6, 9), 13, gold, anchor="rm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    return im


def patch_guildmember_f47(src: Image.Image) -> Image.Image:
    """Localize US100 guildmember.img f47 (270x330)."""
    arr = np.array(src.convert("RGBA")).copy()
    # 1. "Rank within Guild" right of medal icon (medal ends x=94; text x=96..186, y=18..36)
    wipe_text_harmonic(
        arr, 95, 18, 188, 37,
        lambda roi: (roi[:, :, :3].max(axis=2) > 55) & (np.abs(roi[:, :, 0].astype(int) - roi[:, :, 2].astype(int)) < 25),
        dilate=1,
    )
    # 2. "This week, total" (x=6..85, y=86..102) & "Guild Contribution gained!" (x=139..266, y=86..102)
    #    WAIT: keep coin icon around x=86..96 intact! Actually inspect coin: earlier coin was x=90..93 -> keep 86..100? Wait in image coin is AFTER "total"
    wipe_text_harmonic(
        arr, 6, 86, 86, 102,
        lambda roi: (roi[:, :, :3].max(axis=2) > 55) & (np.abs(roi[:, :, 0].astype(int) - roi[:, :, 2].astype(int)) < 25),
        dilate=1,
    )
    wipe_text_harmonic(
        arr, 139, 86, 267, 102,
        lambda roi: (roi[:, :, :3].max(axis=2) > 55) & (np.abs(roi[:, :, 0].astype(int) - roi[:, :, 2].astype(int)) < 25),
        dilate=1,
    )
    # 3. "Objective" header row (y=132..150, divider at x=156..158)
    copy_col_strip(arr, 15, 45, 115, 132, 150)

    im = Image.fromarray(arr, "RGBA")
    silver = (165, 165, 165, 255)
    gold = (174, 145, 64, 255)
    shadow = (10, 8, 6, 200)
    im = draw_crisp_text(im, "公会内排名", (102, 27), 12, silver, anchor="lm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    im = draw_crisp_text(im, "本周累计", (82, 94), 12, silver, anchor="rm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    im = draw_crisp_text(im, "公会贡献度", (143, 94), 12, silver, anchor="lm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    im = draw_crisp_text(im, "条件", (80, 141), 12, gold, anchor="mm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    return im


def patch_guildmember_f49(src: Image.Image) -> Image.Image:
    """Replace 'Enter a message for your guildsmen.' in guildmember.img f49 (286x170)."""
    arr = np.array(src.convert("RGBA")).copy()
    # Preserve gold emblem + pink quill on left (x <= 45); wipe only text x=46..265
    wipe_text_harmonic(
        arr, 46, 40, 265, 60,
        lambda roi: (roi[:, :, 0] > 85) & (roi[:, :, 1] > 70),
        dilate=1,
    )
    im = Image.fromarray(arr, "RGBA")
    cream = (238, 224, 184, 255)
    shadow = (12, 8, 4, 220)
    im = draw_crisp_text(im, "请输入给公会成员的留言。", (158, 49), 13, cream, anchor="mm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    return im


def patch_guildmember_f53(src: Image.Image) -> Image.Image:
    """Replace 4 English headers in guildmember.img f53 (489x290), exact gradient & dividers."""
    arr = np.array(src.convert("RGBA")).copy()
    # Dividers at y=44..62: [0..6], [117..119], [196..198], [379..381], [483..488]
    y0, y1 = 44, 62
    cells = [
        (8, 116, "角色名"),
        (121, 195, "职业"),
        (200, 378, "申请信息"),
        (383, 482, "申请状态"),
    ]
    for x0, x1, _ in cells:
        copy_col_strip(arr, 15, x0, x1, y0, y1)
    im = Image.fromarray(arr, "RGBA")
    gold = (174, 145, 64, 255)
    shadow = (12, 8, 4, 220)
    for x0, x1, label in cells:
        im = draw_crisp_text(im, label, ((x0 + x1) / 2.0, 53), 12, gold, anchor="mm", font_path=FONT_CRISP, shadow=(1, 1, shadow))
    return im


def patch_guildmember_small_btn(src: Image.Image, label: str, *, text_x0: int = 3, keep_icon_left: bool = False) -> Image.Image:
    """Replace button text using harmonic inpainting so hover/pressed glow gradients stay 100% intact."""
    arr = np.array(src.convert("RGBA")).copy()
    w, h = src.size
    tx0 = max(3, text_x0)
    tx1 = w - 3
    ty0, ty1 = 4, h - 4
    tbox = arr[ty0:ty1, tx0:tx1, :3]
    lum = tbox.max(axis=2)
    bright = tbox[lum >= np.percentile(lum, 92)]
    fg_rgb = tuple(int(v) for v in np.median(bright, axis=0)) if len(bright) else (240, 225, 180)
    # Detect warm text strokes (R > G >= B, or bright neutral gray on disabled state) against cool/dark/orange button face
    r = tbox[:, :, 0].astype(int)
    g = tbox[:, :, 1].astype(int)
    b = tbox[:, :, 2].astype(int)
    if np.median(r) - np.median(b) > 25:
        # Orange Deny button: text is pale yellow/cream (high G & B) or disabled bright gray
        text_mask = (g > 110) & (b > 75) & (r > 130)
    else:
        # Blue/dark Approve & Refresh buttons: text is warm cream/gold (R > B + 20) or bright neutral gray on disabled
        bg_b = np.median(b)
        text_mask = ((r - b > 20) & (r > 100)) | ((lum > max(95, np.median(lum) + 45)) & (np.abs(r - b) < 35))
    # Dilate stroke mask by 1px and harmonically inpaint ONLY the text strokes (preserving 100% of button gradient/glow)
    full_m = np.zeros(arr.shape[:2], dtype=bool)
    cur = text_mask.copy()
    pad = np.pad(cur, 1, mode="constant", constant_values=False)
    cur = (
        pad[:-2, 1:-1] | pad[2:, 1:-1] | pad[1:-1, :-2] | pad[1:-1, 2:]
        | pad[:-2, :-2] | pad[:-2, 2:] | pad[2:, :-2] | pad[2:, 2:] | cur
    )
    # Restrict strictly inside button border (y: 3..h-3, x: tx0..tx1)
    y_start = max(3, ty0)
    y_end = min(h - 3, ty1)
    full_m[y_start:y_end, tx0:tx1] = cur[:y_end - y_start, :tx1 - tx0]
    if np.any(full_m):
        harmonic_inpaint(arr, full_m, iters=200, omega=1.65)
    im = Image.fromarray(arr, "RGBA")
    cx = (tx0 + tx1) / 2.0
    cy = h / 2.0
    fg = (*fg_rgb, 255)
    shadow = (8, 6, 4, 210)
    return draw_crisp_text(im, label, (cx, cy), 12, fg, anchor="mm", font_path=FONT_CRISP, shadow=(1, 1, shadow))


def fix_guild_f14_disabled(cn_f11: Image.Image, us_f14: Image.Image) -> Image.Image:
    """Fix corrupted double-glyph in CN115 guild.img f14 (disabled 月度公会排名) by matching US100 f14 grayscale tone."""
    src = np.array(cn_f11.convert("RGBA")).astype(np.float32)
    ref = np.array(us_f14.convert("RGBA")).astype(np.float32)
    # Desaturate CN115 f11 (normal) to clean crisp grayscale matching US100 f14 luminance
    lum = 0.299 * src[:, :, 0] + 0.587 * src[:, :, 1] + 0.114 * src[:, :, 2]
    # Scale text/border luminance subtly to match disabled US100 f14 range (~0.62 of normal)
    scale = float(ref[:, :, :3].mean() / max(1.0, lum.mean()))
    gray = np.clip(lum * min(scale, 0.72), 0, 255)
    out = np.zeros_like(src, dtype=np.uint8)
    out[:, :, 0] = gray.astype(np.uint8)
    out[:, :, 1] = gray.astype(np.uint8)
    out[:, :, 2] = gray.astype(np.uint8)
    out[:, :, 3] = src[:, :, 3].astype(np.uint8)
    return Image.fromarray(out, "RGBA")


def build_npk_guildpr() -> tuple[str, dict[str, bytes], list[tuple[str, Image.Image, Image.Image]]]:
    npk = "sprite_interface2_ui_community_guild_2019_guildpr.NPK"
    mem = "sprite/interface2/ui/community/guild_2019/guildpr/guildpr.img"
    bak = ensure_backup(npk)
    hdr, uf = parse_v2_raw(read_member(bak, mem))
    _, cf = parse_v2_raw(read_member(CN115_PACKS / npk, mem))
    nf = list(uf)
    pairs = []
    # Official CN115 pure-lossless transplants
    for i in [3, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14]:
        pairs.append((f"guildpr_f{i:02d}", decode_v2_frame(uf[i]), decode_v2_frame(cf[i])))
        nf[i] = cf[i]
    # Header-only crisp Chinese redraws (preserve US100 columns & dividers!)
    b0 = decode_v2_frame(uf[0])
    a0 = patch_guildpr_f00(b0)
    nf[0] = make_v2_frame_from_image(a0, kind=16, ox=uf[0][5], oy=uf[0][6], cw=uf[0][7], ch=uf[0][8])
    pairs.append(("guildpr_f00", b0, a0))

    b18 = decode_v2_frame(uf[18])
    a18 = patch_guildpr_f18(b18)
    nf[18] = make_v2_frame_from_image(a18, kind=16, ox=uf[18][5], oy=uf[18][6], cw=uf[18][7], ch=uf[18][8])
    pairs.append(("guildpr_f18", b18, a18))

    target = atlas.index(bak)[mem.casefold()][1]
    blob, mode = pack_v2_in_place(hdr, nf, target, allow_lsb_quant=False, zopfli_iters=20)
    print(f"  [OK] {npk} :: {mem} ({mode}, {len(blob)}/{target}B)")
    return npk, {mem: blob}, pairs


def build_npk_guild2019() -> tuple[str, dict[str, bytes], list[tuple[str, Image.Image, Image.Image]]]:
    npk = "sprite_interface2_ui_community_guild_2019.NPK"
    mem = "sprite/interface2/ui/community/guild_2019/guild.img"
    bak = ensure_backup(npk)
    hdr, uf = parse_v2_raw(read_member(bak, mem))
    _, cf = parse_v2_raw(read_member(CN115_PACKS / npk, mem))
    nf = list(uf)
    pairs = []
    for i in [1, 2, 3, 4, 7, 8, 9, 10, 11, 12, 13, 14]:
        if i == 14:
            # CN115 f14 has corrupted double-glyph; build crisp disabled button from CN115 f11 + US100 f14 tone
            fixed14 = fix_guild_f14_disabled(decode_v2_frame(cf[11]), decode_v2_frame(uf[14]))
            nf[14] = make_v2_frame_from_image(fixed14, kind=16, ox=uf[14][5], oy=uf[14][6], cw=uf[14][7], ch=uf[14][8])
            pairs.append((f"guild_f{i:02d}", decode_v2_frame(uf[i]), fixed14))
        else:
            pairs.append((f"guild_f{i:02d}", decode_v2_frame(uf[i]), decode_v2_frame(cf[i])))
            nf[i] = cf[i]
    target = atlas.index(bak)[mem.casefold()][1]
    blob, mode = pack_v2_in_place(hdr, nf, target, allow_lsb_quant=False, zopfli_iters=20)
    print(f"  [OK] {npk} :: {mem} ({mode}, {len(blob)}/{target}B)")
    return npk, {mem: blob}, pairs


def build_npk_guildsetting() -> tuple[str, dict[str, bytes], list[tuple[str, Image.Image, Image.Image]]]:
    npk = "sprite_interface2_ui_community_guild_2019_guildsetting.NPK"
    mem = "sprite/interface2/ui/community/guild_2019/guildsetting/guildsetting.img"
    bak = ensure_backup(npk)
    hdr, uf = parse_v2_raw(read_member(bak, mem))
    _, cf = parse_v2_raw(read_member(CN115_PACKS / npk, mem))
    nf = list(uf)
    pairs = []
    # f01..f21 (7 tags x 3 states), f38, f39, f40, f41..f48, f49
    for i in list(range(1, 22)) + [38, 39, 40, 41, 42, 43, 44, 45, 46, 47, 48, 49]:
        pairs.append((f"gs_f{i:02d}", decode_v2_frame(uf[i]), decode_v2_frame(cf[i])))
        nf[i] = cf[i]
    b0 = decode_v2_frame(uf[0])
    a0 = patch_guildsetting_f00(b0)
    nf[0] = make_v2_frame_from_image(a0, kind=16, ox=uf[0][5], oy=uf[0][6], cw=uf[0][7], ch=uf[0][8])
    pairs.append(("gs_f00", b0, a0))
    target = atlas.index(bak)[mem.casefold()][1]
    blob, mode = pack_v2_in_place(hdr, nf, target, allow_lsb_quant=False, zopfli_iters=20)
    print(f"  [OK] {npk} :: {mem} ({mode}, {len(blob)}/{target}B)")
    return npk, {mem: blob}, pairs


def build_npk_guildranking() -> tuple[str, dict[str, bytes], list[tuple[str, Image.Image, Image.Image]]]:
    npk = "sprite_interface2_ui_community_guild_2019_guildranking.NPK"
    mem = "sprite/interface2/ui/community/guild_2019/guildranking/guildranking.img"
    bak = ensure_backup(npk)
    hdr, uf = parse_v2_raw(read_member(bak, mem))
    _, cf = parse_v2_raw(read_member(CN115_PACKS / npk, mem))
    nf = list(uf)
    pairs = []
    for i in [6, 13, 14, 15, 16, 22, 24, 25, 26, 27, 28, 29, 30, 31, 32]:
        pairs.append((f"gr_f{i:02d}", decode_v2_frame(uf[i]), decode_v2_frame(cf[i])))
        nf[i] = cf[i]
    b18 = decode_v2_frame(uf[18])
    a18 = patch_guildranking_f18(b18)
    nf[18] = make_v2_frame_from_image(a18, kind=16, ox=uf[18][5], oy=uf[18][6], cw=uf[18][7], ch=uf[18][8])
    pairs.append(("gr_f18", b18, a18))
    target = atlas.index(bak)[mem.casefold()][1]
    blob, mode = pack_v2_in_place(hdr, nf, target, allow_lsb_quant=False, zopfli_iters=20)
    print(f"  [OK] {npk} :: {mem} ({mode}, {len(blob)}/{target}B)")
    return npk, {mem: blob}, pairs


def build_npk_guildsetup() -> tuple[str, dict[str, bytes], list[tuple[str, Image.Image, Image.Image]]]:
    npk = "sprite_interface2_ui_community_guild_2019_guildsetup.NPK"
    mem = "sprite/interface2/ui/community/guild_2019/guildsetup/guildsetup.img"
    bak = ensure_backup(npk)
    hdr, uf = parse_v2_raw(read_member(bak, mem))
    _, cf = parse_v2_raw(read_member(CN115_PACKS / npk, mem))
    nf = list(uf)
    pairs = []
    for i in [2, 3, 4, 5]:
        pairs.append((f"gsetup_f{i:02d}", decode_v2_frame(uf[i]), decode_v2_frame(cf[i])))
        nf[i] = cf[i]
    target = atlas.index(bak)[mem.casefold()][1]
    blob, mode = pack_v2_in_place(hdr, nf, target, allow_lsb_quant=False, zopfli_iters=20)
    print(f"  [OK] {npk} :: {mem} ({mode}, {len(blob)}/{target}B)")
    return npk, {mem: blob}, pairs


def build_npk_guildmember() -> tuple[str, dict[str, bytes], list[tuple[str, Image.Image, Image.Image]]]:
    npk = "sprite_interface2_ui_community_guild_2019_guildmember.NPK"
    mem = "sprite/interface2/ui/community/guild_2019/guildmember/guildmember.img"
    bak = ensure_backup(npk)
    hdr, uf = parse_v2_raw(read_member(bak, mem))
    nf = list(uf)
    pairs = []

    def rep(fi: int, fn, tag: str) -> None:
        b = decode_v2_frame(uf[fi])
        a = fn(b)
        nf[fi] = make_v2_frame_from_image(a, kind=16, ox=uf[fi][5], oy=uf[fi][6], cw=uf[fi][7], ch=uf[fi][8])
        pairs.append((tag, b, a))

    rep(0, lambda im: patch_guildmember_title(im, "排名", 38), "gm_f00")
    rep(1, lambda im: patch_guildmember_title(im, "列表", 26, shift_flourish=12), "gm_f01")
    rep(47, patch_guildmember_f47, "gm_f47")
    rep(49, patch_guildmember_f49, "gm_f49")
    rep(53, patch_guildmember_f53, "gm_f53")
    for fi in (54, 55, 56, 57):
        rep(fi, lambda im: patch_guildmember_small_btn(im, "同意", text_x0=3), f"gm_f{fi:02d}")
    for fi in (58, 59, 60, 61):
        rep(fi, lambda im: patch_guildmember_small_btn(im, "拒绝", text_x0=3), f"gm_f{fi:02d}")
    for fi in (63, 64, 65, 66):
        rep(fi, lambda im: patch_guildmember_small_btn(im, "刷新", text_x0=25, keep_icon_left=True), f"gm_f{fi:02d}")

    target = atlas.index(bak)[mem.casefold()][1]
    blob, mode = pack_v2_in_place(hdr, nf, target, allow_lsb_quant=False, zopfli_iters=20)
    print(f"  [OK] {npk} :: {mem} ({mode}, {len(blob)}/{target}B)")
    return npk, {mem: blob}, pairs


def main() -> None:
    ensure_dfo_closed()
    PREVIEW_DIR.mkdir(parents=True, exist_ok=True)
    builders = [
        ("guildpr", build_npk_guildpr),
        ("guild2019", build_npk_guild2019),
        ("guildsetting", build_npk_guildsetting),
        ("guildranking", build_npk_guildranking),
        ("guildsetup", build_npk_guildsetup),
        ("guildmember", build_npk_guildmember),
    ]
    for tag, fn in builders:
        print(f"=== Building {tag} ===")
        npk, blobs, pairs = fn()
        sha = install_npk(npk, blobs)
        print(f"  [INSTALLED] {npk} sha256={sha[:16]}...")
        # Save compact visual comparisons
        if tag == "guildpr":
            save_compare("preview_guildpr_headers", [p for p in pairs if p[0] in ("guildpr_f00", "guildpr_f18")], scale=1)
            save_compare("preview_guildpr_btns", [p for p in pairs if p[0] not in ("guildpr_f00", "guildpr_f18")], scale=2)
        elif tag == "guildsetting":
            save_compare("preview_guildsetting_f00", [p for p in pairs if p[0] == "gs_f00"], scale=2)
            save_compare("preview_guildsetting_tags", [p for p in pairs if p[0] in ("gs_f01", "gs_f04", "gs_f07", "gs_f10", "gs_f13", "gs_f16", "gs_f19", "gs_f40", "gs_f41", "gs_f45")], scale=2)
            save_compare("preview_guildsetting_panels", [p for p in pairs if p[0] in ("gs_f38", "gs_f39", "gs_f49")], scale=1)
        elif tag == "guildranking":
            save_compare("preview_guildranking_f18", [p for p in pairs if p[0] == "gr_f18"], scale=2)
            save_compare("preview_guildranking_labels", [p for p in pairs if p[0] in ("gr_f06", "gr_f13", "gr_f22", "gr_f24", "gr_f25", "gr_f26", "gr_f27", "gr_f28", "gr_f29", "gr_f30", "gr_f31", "gr_f32")], scale=1)
        elif tag == "guildmember":
            save_compare("preview_guildmember_panels", [p for p in pairs if p[0] in ("gm_f00", "gm_f01", "gm_f47", "gm_f49", "gm_f53")], scale=1)
            save_compare("preview_guildmember_btns", [p for p in pairs if p[0] in ("gm_f54", "gm_f55", "gm_f58", "gm_f59", "gm_f63", "gm_f64")], scale=2)
        else:
            save_compare(f"preview_{tag}", pairs[:12], scale=2)
    print("ALL 6 GUILD 2019 NPKS LOCALIZED & VERIFIED PASS!")


if __name__ == "__main__":
    main()
