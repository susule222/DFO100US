# -*- coding: utf-8 -*-
r"""Pure-lossless in-place localization for Arena Practice Mode NPKs.

Targets:
  1. sprite_interface2_timetrainingroom.NPK
       - sprite/interface2/timetrainingroom/trainingdungeon_ver3.img
         Frame 60 (25x99): replace English vertical "Practice Settings" with
         upright Simplified Chinese "练 / 习 / 设 / 置" preserving exact US100
         border, gold left edge, and warm brown gradient.
  2. sprite_interface2_pvp_pvp_practice.NPK
       - sprite/interface2/pvp/pvp_practice/pvp_practice_new.img
         Transplant CN115 Chinese frames (125 exact w*h + 6 cropped 24x71->23x71
         vertical tabs 109,110,112,113,114,116; keep US100 frame 117 302x242).
         Pack strictly lossless in-place to 1196738B; encode large frames as
         k=14 (ARGB4444) only if needed to meet the exact byte budget.
"""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import shutil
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
    US100_PACKS,
    CN115_PACKS,
    parse_v2_raw,
    decode_v2_frame,
    make_v2_frame_from_image,
    pack_v2_in_place,
    _verify_any_img_blob,
    read_member,
    sha256_file,
)

BACKUP_DIR = ROOT / 'runtime' / 'pvp-practice-npk-backup'
PREVIEW_DIR = ROOT / 'runtime' / 'pvp-practice-preview'

TAB_NPK = 'sprite_interface2_timetrainingroom.NPK'
TAB_IMG = 'sprite/interface2/timetrainingroom/trainingdungeon_ver3.img'

PRAC_NPK = 'sprite_interface2_pvp_pvp_practice.NPK'
PRAC_IMG = 'sprite/interface2/pvp/pvp_practice/pvp_practice_new.img'

TAB_CROP_FRAMES = frozenset({109, 110, 112, 113, 114, 116})
PRAC_KEEP_US = frozenset({117})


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
    norm = {}
    for k, v in member_blobs.items():
        lk = k.casefold()
        exp_sz = bak_idx[lk][1]
        if len(v) != exp_sz:
            raise AssertionError(f'{npk_name} :: {k}: size {len(v)} != {exp_sz}')
        _verify_any_img_blob(v, f'{npk_name}::{k}')
        norm[lk] = v
    out = _replace_npk_members_in_place(bak_bytes, norm)
    assert len(out) == len(bak_bytes)
    assert verify_npk_header_sha256(out)
    live = US100_PACKS / npk_name
    tmp = US100_PACKS / f'.{npk_name}.tmp'
    tmp.write_bytes(out)
    assert atlas.index(tmp) == bak_idx
    tmp.replace(live)
    return sha256_file(live)


def load_cjk_font(size: int) -> ImageFont.FreeTypeFont:
    for cand in (
        Path(r'C:\Windows\Fonts\msyhbd.ttc'),
        Path(r'C:\Windows\Fonts\simhei.ttf'),
        Path(r'C:\Windows\Fonts\msyh.ttc'),
        Path(r'C:\Windows\Fonts\simsun.ttc'),
    ):
        if cand.is_file():
            return ImageFont.truetype(str(cand), size)
    raise RuntimeError('no CJK font found')


def render_vertical_tab_f60(us_img: Image.Image) -> Image.Image:
    assert us_img.size == (25, 99), f'unexpected f60 size: {us_img.size}'
    arr = np.array(us_img.convert('RGBA'), dtype=np.float32)

    # Interpolate interior x=4..20, y=8..90 smoothly from untouched rows y=5..7 and y=91..93
    top_mean = arr[5:8, 4:21, :].mean(axis=0)    # shape (17, 4)
    bot_mean = arr[91:94, 4:21, :].mean(axis=0)  # shape (17, 4)
    for y in range(8, 91):
        t = (y - 7.0) / (91.0 - 7.0)
        arr[y, 4:21, :] = top_mean * (1.0 - t) + bot_mean * t

    base = Image.fromarray(np.clip(np.round(arr), 0, 255).astype(np.uint8), 'RGBA')
    overlay = Image.new('RGBA', base.size, (0, 0, 0, 0))
    draw = ImageDraw.Draw(overlay)
    font = load_cjk_font(14)
    chars = ('练', '习', '设', '置')
    # Evenly space 4 upright characters across y=12..86, centered horizontally at x=12
    centers_y = (20, 40, 60, 80)
    fill = (218, 202, 160, 255)
    shadow = (22, 16, 8, 220)
    for ch, cy in zip(chars, centers_y):
        bbox = draw.textbbox((0, 0), ch, font=font)
        cw = bbox[2] - bbox[0]
        ch_h = bbox[3] - bbox[1]
        tx = int(round(12 - cw / 2.0 - bbox[0]))
        ty = int(round(cy - ch_h / 2.0 - bbox[1]))
        draw.text((tx + 1, ty + 1), ch, font=font, fill=shadow)
        draw.text((tx, ty), ch, font=font, fill=fill)

    base.alpha_composite(overlay)
    return base


def build_tab_img(bak_npk: Path) -> tuple[bytes, str]:
    ub = read_member(bak_npk, TAB_IMG)
    target_sz = len(ub)
    uhdr, ufr = parse_v2_raw(ub)
    uf60 = ufr[60]
    us_im = decode_v2_frame(uf60)
    zh_im = render_vertical_tab_f60(us_im)

    PREVIEW_DIR.mkdir(parents=True, exist_ok=True)
    cmp_im = Image.new('RGBA', (us_im.width * 2 + 24, us_im.height + 16), (25, 25, 35, 255))
    cmp_im.alpha_composite(us_im, (8, 8))
    cmp_im.alpha_composite(zh_im, (8 + us_im.width + 8, 8))
    cmp_im.save(PREVIEW_DIR / 'tab_f60_compare.png')

    new_frames = list(ufr)
    new_frames[60] = make_v2_frame_from_image(zh_im, kind=uf60[1], ox=uf60[5], oy=uf60[6], cw=uf60[7], ch=uf60[8])
    try:
        blob, mode = pack_v2_in_place(uhdr, new_frames, target_sz, allow_lsb_quant=False, zopfli_iters=15)
        return blob, mode
    except Exception:
        new_frames[60] = make_v2_frame_from_image(zh_im, kind=14, ox=uf60[5], oy=uf60[6], cw=uf60[7], ch=uf60[8])
        blob, mode = pack_v2_in_place(uhdr, new_frames, target_sz, allow_lsb_quant=False, zopfli_iters=15)
        return blob, f'f60-k14/{mode}'


def build_practice_new_img(bak_npk: Path) -> tuple[bytes, str, int]:
    ub = read_member(bak_npk, PRAC_IMG)
    cb = read_member(CN115_PACKS / PRAC_NPK, PRAC_IMG)
    target_sz = len(ub)
    uhdr, ufr = parse_v2_raw(ub)
    _, cfr = parse_v2_raw(cb)

    # Build native frames first, then greedily downgrade only the largest
    # delta frames to k=14 (ARGB4444) so the fast zlib stream fits target_sz
    # while keeping crisp ARGB8888 on as many frames as possible.
    orig_payload = sum(len(f[-1]) for f in ufr if f[0] == 'F')
    diff_items: list[tuple[int, Image.Image, tuple, tuple, tuple]] = []
    out_frames = list(ufr)
    for i, uf in enumerate(ufr):
        if i in PRAC_KEEP_US or i >= len(cfr):
            continue
        cf = cfr[i]
        if uf[0] == 'A' or cf[0] == 'A':
            continue
        uw, uh = uf[3], uf[4]
        cw, ch = cf[3], cf[4]
        cim = None
        if i in TAB_CROP_FRAMES and (cw, ch) == (24, 71) and (uw, uh) == (23, 71):
            cim = decode_v2_frame(cf).crop((0, 0, 23, 71))
        elif (uw, uh) == (cw, ch):
            uim = decode_v2_frame(uf)
            cand = decode_v2_frame(cf)
            if uim.tobytes() != cand.tobytes():
                cim = cand
        if cim is None:
            continue
        f_nat = make_v2_frame_from_image(cim, kind=uf[1], ox=uf[5], oy=uf[6], cw=uf[7], ch=uf[8], level=9)
        f_k14 = f_nat if uf[1] == 14 else make_v2_frame_from_image(cim, kind=14, ox=uf[5], oy=uf[6], cw=uf[7], ch=uf[8], level=9)
        out_frames[i] = f_nat
        diff_items.append((i, cim, uf, f_nat, f_k14))

    cur_delta = sum(len(f[-1]) for f in out_frames if f[0] == 'F') - orig_payload
    k14_count = 0
    if cur_delta > 0:
        # Sort by largest zlib byte savings (k16 -> k14)
        for i, _cim, _uf, f_nat, f_k14 in sorted(diff_items, key=lambda t: len(t[3][-1]) - len(t[4][-1]), reverse=True):
            saving = len(f_nat[-1]) - len(f_k14[-1])
            if saving <= 0:
                continue
            out_frames[i] = f_k14
            cur_delta -= saving
            k14_count += 1
            if cur_delta <= 0:
                break

    blob, mode = pack_v2_in_place(uhdr, out_frames, target_sz, allow_lsb_quant=False, zopfli_iters=15)
    return blob, f'greedy-k14({k14_count}/{len(diff_items)})/{mode}', len(diff_items)


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--apply', action='store_true')
    args = parser.parse_args()

    tab_bak = ensure_backup(TAB_NPK)
    prac_bak = ensure_backup(PRAC_NPK)

    tab_blob, tab_mode = build_tab_img(tab_bak)
    prac_blob, prac_mode, prac_replaced = build_practice_new_img(prac_bak)

    report = {
        'tab_img': {'mode': tab_mode, 'size': len(tab_blob)},
        'prac_img': {'mode': prac_mode, 'size': len(prac_blob), 'replaced_frames': prac_replaced},
    }
    if args.apply:
        report['tab_npk_sha256'] = install_npk(TAB_NPK, {TAB_IMG: tab_blob})
        report['prac_npk_sha256'] = install_npk(PRAC_NPK, {PRAC_IMG: prac_blob})
        report['status'] = 'applied'
    else:
        report['status'] = 'preview_only'
    print(json.dumps(report, ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
