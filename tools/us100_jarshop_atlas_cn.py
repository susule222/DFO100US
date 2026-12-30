"""Build, inspect, apply, and roll back the Event 615 (Danjin's Wandering Jar Shop) Simplified Chinese NPK atlas.

Preserves all original Danjin mascots, jar illustrations, coin icons, frame
dimensions, offsets, canvas geometry, and compression formats (`kind=0x10`, `comp=6`)
in `sprite_live_event_kor_2022_0929_specialpotshop.NPK`, replacing only Korean text
with crisp Simplified Chinese typography.
"""

from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
from pathlib import Path
import shutil
import struct
import subprocess
import zlib

from PIL import Image, ImageDraw, ImageFont

from us100_ui_atlas import Frame, digest, index, member, rebuild_npk, split_img

DEFAULT_NPK = Path(r"D:\DNF\client\100US\DFO\ImagePacks2\sprite_live_event_kor_2022_0929_specialpotshop.NPK")
DEFAULT_BACKUP_DIR = Path(__file__).resolve().parent.parent / "runtime" / "jarshop-atlas-backup"
DEFAULT_FONT = Path(r"C:\Windows\Fonts\msyhbd.ttc")

MAIN_IMG = "sprite/live/event/kor/2022/0929_specialpotshop/specialpotshop.img"
CAL_IMG = "sprite/live/event/kor/2022/0929_specialpotshop/specialpotshop_calendar.img"

JAR_TITLES = {
    1: ("阿琳的袖珍罐", "无限制销售", "#d14d1a"),
    2: ("曼锦的袖珍罐", "限量销售", "#7d38c4"),
    3: ("波金的袖珍罐", "限量销售", "#7d38c4"),
    4: ("前辈的袖珍罐", "限量销售", "#7d38c4"),
}


def resolve_font_path(font_path: Path | None) -> Path:
    """Resolve an available Simplified Chinese TrueType/TTC font on Windows."""
    candidates = []
    if font_path is not None:
        candidates.append(font_path)
    candidates.extend([
        Path(r"C:\Windows\Fonts\msyhbd.ttc"),
        Path(r"C:\Windows\Fonts\msyh.ttc"),
        Path(r"C:\Windows\Fonts\simhei.ttf"),
        Path(r"C:\Windows\Fonts\simsun.ttc"),
    ])
    for cand in candidates:
        if cand.exists():
            return cand
    raise FileNotFoundError("no Simplified Chinese font found (checked msyhbd.ttc/msyh.ttc/simhei.ttf)")


def _check_glyphs(font_path: Path, texts: list[str]) -> None:
    try:
        from fontTools.ttLib import TTFont
    except ImportError:
        return
    with TTFont(font_path, fontNumber=0, lazy=True) as tt:
        cmap = tt.getBestCmap() or {}
    for s in texts:
        for ch in s:
            if ch in ("\n", "\r"):
                continue
            if ord(ch) not in cmap:
                raise ValueError(f"font {font_path} missing glyph {ch!r} (U+{ord(ch):04X})")


def _draw_centered_text(
    img: Image.Image,
    text: str,
    zone: tuple[int, int, int, int],
    font_path: Path,
    size: int,
    fill,
    stroke_fill=None,
    stroke_width: int = 0,
    align: str = "center",
    shadow_offset: tuple[int, int] | None = None,
    shadow_fill=(24, 12, 6, 200),
) -> None:
    x, y, w, h = zone
    ft = ImageFont.truetype(str(font_path), size)
    draw = ImageDraw.Draw(img)
    l, t, r, b = draw.textbbox((0, 0), text, font=ft, stroke_width=stroke_width)
    tw, th = r - l, b - t
    if tw > w + 2 or th > h + 2:
        raise ValueError(f"text {text!r} ({tw}x{th}) overflows zone {zone}")
    if align == "left":
        tx = x
    elif align == "right":
        tx = x + w - tw
    else:
        tx = x + (w - tw) // 2
    ty = y + (h - th) // 2
    if shadow_offset is not None:
        sx, sy = shadow_offset
        draw.text((tx - l + sx, ty - t + sy), text, font=ft, fill=shadow_fill, stroke_width=stroke_width, stroke_fill=shadow_fill)
    draw.text(
        (tx - l, ty - t),
        text,
        font=ft,
        fill=fill,
        stroke_width=stroke_width,
        stroke_fill=stroke_fill,
    )


def _fill_row_sampled_h(img: Image.Image, box: tuple[int, int, int, int], sample_x: int) -> None:
    """Fill each row in `box` (x0, y0, x1, y1) using the clean gradient sample at `sample_x`."""
    x0, y0, x1, y1 = box
    px = img.load()
    for y in range(y0, y1):
        col = px[sample_x, y]
        for x in range(x0, x1):
            px[x, y] = col


def _clean_sp00_banner(img: Image.Image) -> None:
    """Clear Korean banner text on specialpotshop[0] while preserving left/right Danjin mascots."""
    px = img.load()

    def col_bg(x: int, y: int) -> tuple[int, int, int, int]:
        # Sample clean purple directly above (y=21) and below (y=68) — y=21/68 are unobstructed across x=165..485
        sx = min(max(x, 165), 482)
        if y < 22:
            return px[190, y]
        top_c = px[sx, 21]
        bot_c = px[sx, 68]
        t = max(0.0, min(1.0, (y - 21) / 47.0))
        return (
            int(top_c[0] * (1 - t) + bot_c[0] * t),
            int(top_c[1] * (1 - t) + bot_c[1] * t),
            int(top_c[2] * (1 - t) + bot_c[2] * t),
            255,
        )

    # Clear top subtitle "단진의 돌아온" (x=245..375, y=2..22)
    for y in range(2, 23):
        c = px[190, y]
        for x in range(245, 375):
            px[x, y] = c

    # Clear main text interior where neither mascot reaches (x=166..466, y=22..67)
    for y in range(22, 68):
        for x in range(166, 466):
            px[x, y] = col_bg(x, y)

    # Erase Korean "스" / "!" fragments + outlines overlapping mascot margin strips using flood-expand from bright gold text
    def is_gold_text(rgb: tuple[int, int, int]) -> bool:
        r, g, b = rgb
        return r >= 180 and g >= 140 and b <= 165 and (r - b) >= 30

    def is_text_stroke_or_glow(rgb: tuple[int, int, int]) -> bool:
        r, g, b = rgb
        if is_gold_text(rgb):
            return True
        is_neutral_gray = (r > 130 and g > 130 and b > 130 and abs(r - b) < 25)
        if is_neutral_gray:
            return False
        return (r - b >= 14 and r >= 105) or (r < 95 and g < 75 and b < 95)

    # Clear pure purple + upper '!' zone right of text (x=464..496, y=22..44) where Right Danjin hasn't started yet
    for y in range(22, 45):
        for x in range(464, 496):
            px[x, y] = col_bg(x, y)

    margin_seeds = []
    for y in range(23, 66):
        for x in list(range(134, 168)) + list(range(464, 492)):
            if is_gold_text(px[x, y][:3]):
                margin_seeds.append((x, y))

    visited = set(margin_seeds)
    frontier = [(x, y, 0) for (x, y) in margin_seeds]
    while frontier:
        cx, cy, dist = frontier.pop(0)
        px[cx, cy] = col_bg(cx, cy)
        if dist >= 4:
            continue
        for dx, dy in ((-1, 0), (1, 0), (0, -1), (0, 1)):
            nx, ny = cx + dx, cy + dy
            if not (22 <= ny <= 67 and ((133 <= nx <= 166) or (465 <= nx <= 490))):
                continue
            if (nx, ny) in visited:
                continue
            if is_text_stroke_or_glow(px[nx, ny][:3]):
                visited.add((nx, ny))
                frontier.append((nx, ny, dist + 1))

    # Clear dark date pill interior (x=190..428, y=72..86)
    bg_pill = px[190, 72]
    for y in range(72, 87):
        for x in range(190, 428):
            px[x, y] = bg_pill


def render_specialpotshop(index_id: int, src_img: Image.Image, font_path: Path) -> Image.Image:
    im = src_img.copy().convert("RGBA")
    if index_id == 0:
        _clean_sp00_banner(im)
        _draw_centered_text(
            im,
            "丹锦归来",
            (200, 3, 218, 21),
            font_path,
            16,
            fill="#d9f255",
            stroke_fill="#261428",
            stroke_width=2,
            shadow_offset=(1, 1),
        )
        _draw_centered_text(
            im,
            "特别袖珍罐商店!",
            (158, 21, 302, 46),
            font_path,
            34,
            fill="#ffe77a",
            stroke_fill="#3b1d0c",
            stroke_width=3,
            shadow_offset=(2, 2),
        )
        _draw_centered_text(
            im,
            "活动期间：以游戏内活动日历为准",
            (190, 71, 238, 17),
            font_path,
            12,
            fill="#c9bcd6",
        )
        # Clear '보유재화 :' (x=248..304, y=97..114), keep x>=305 & coin icon completely clear!
        _fill_row_sampled_h(im, (248, 97, 304, 114), sample_x=250)
        _draw_centered_text(
            im,
            "持有代币 :",
            (245, 97, 58, 17),
            font_path,
            11,
            fill="#ffe6b0",
            stroke_fill="#061d07",
            stroke_width=1,
            align="right",
        )
        return im

    if index_id in JAR_TITLES:
        title, subtitle, sub_color = JAR_TITLES[index_id]
        _fill_row_sampled_h(im, (14, 9, 132, 43), sample_x=12)
        _draw_centered_text(im, title, (10, 9, 126, 19), font_path, 15, fill="#733912")
        _draw_centered_text(im, subtitle, (12, 26, 122, 17), font_path, 12, fill=sub_color)
        return im

    if index_id == 6:
        w, h = im.size
        bg = im.getpixel((5, 5))
        out = Image.new("RGBA", (w, h), bg)
        # Render crisp rotated crimson stamp '已售罄' at 2x supersampling
        stamp = Image.new("RGBA", (w * 2, h * 2), (0, 0, 0, 0))
        sd = ImageDraw.Draw(stamp)
        cx, cy = w, h
        sd.rounded_rectangle((cx - 102, cy - 34, cx + 102, cy + 34), radius=10, outline="#b81d2c", width=7, fill=(245, 232, 224, 210))
        ft = ImageFont.truetype(str(font_path), 40)
        l, t, r, b = sd.textbbox((0, 0), "已售罄", font=ft)
        sd.text((cx - (r - l) // 2 - l, cy - (b - t) // 2 - t), "已售罄", font=ft, fill="#b81d2c")
        stamp = stamp.rotate(10, resample=Image.Resampling.BICUBIC)
        stamp = stamp.resize((w, h), resample=Image.Resampling.LANCZOS)
        out.alpha_composite(stamp)
        return out

    if index_id == 7:
        # Preserve rounded red pill alpha silhouette, repaint interior gradient Cleanly
        px = im.load()
        w, h = im.size
        for y in range(2, h - 2):
            r = min(145, 118 + (y * 2))
            g = 24
            b = 8
            for x in range(8, w - 8):
                if px[x, y][3] > 200:
                    px[x, y] = (r, g, b, px[x, y][3])
        _draw_centered_text(
            im,
            "每日免费1次",
            (4, 1, w - 8, h - 2),
            font_path,
            12,
            fill="#fff5b8",
            stroke_fill="#4d0d00",
            stroke_width=1,
        )
        return im

    if index_id == 12:
        # Title bar at y=3..16, keep close button x>=610 & window frame intact
        _fill_row_sampled_h(im, (140, 3, 500, 17), sample_x=60)
        _draw_centered_text(
            im,
            "丹锦的特别袖珍罐商店",
            (150, 2, 340, 16),
            font_path,
            12,
            fill="#edd99e",
            stroke_fill="#081224",
            stroke_width=1,
        )
        return im

    raise ValueError(f"unsupported specialpotshop frame {index_id}")


def render_calendar(index_id: int, src_img: Image.Image, font_path: Path) -> Image.Image:
    im = src_img.copy().convert("RGBA")
    if index_id == 0:
        # 1. Top purple banner y=2..53: smooth vertical purple gradient (avoiding gold border sparkles at x=2/266)
        px = im.load()
        top_ban, bot_ban = px[14, 10], px[14, 52]
        for y in range(2, 53):
            t = max(0.0, min(1.0, (y - 2) / 50.0))
            c = (
                int(top_ban[0] * (1 - t) + bot_ban[0] * t),
                int(top_ban[1] * (1 - t) + bot_ban[1] * t),
                int(top_ban[2] * (1 - t) + bot_ban[2] * t),
                255,
            )
            for x in range(10, 258):
                px[x, y] = c
        # Clean stray outer edge gold pixels at x=2..10 & x=258..266
        for y in range(22, 53):
            c = px[14, y]
            for x in list(range(2, 10)) + list(range(258, 266)):
                if px[x, y][0] > 170 and px[x, y][1] > 130 and px[x, y][2] < 160:
                    px[x, y] = c
        # Re-paint dark date pill cleanly y=54..70, x=24..244
        draw = ImageDraw.Draw(im)
        draw.rounded_rectangle((22, 54, 246, 70), radius=8, fill=(56, 38, 62, 255))
        _draw_centered_text(
            im,
            "丹锦归来",
            (20, 2, 228, 22),
            font_path,
            15,
            fill="#d9f255",
            stroke_fill="#261428",
            stroke_width=2,
        )
        _draw_centered_text(
            im,
            "特别袖珍罐商店!",
            (10, 22, 248, 32),
            font_path,
            23,
            fill="#ffe77a",
            stroke_fill="#3b1d0c",
            stroke_width=2,
            shadow_offset=(1, 1),
        )
        _draw_centered_text(
            im,
            "活动期间：以游戏内活动日历为准",
            (24, 54, 220, 16),
            font_path,
            11,
            fill="#e6dcf0",
        )

        # 2. Subtitle above the 4 jars (y=79..95)
        _fill_row_sampled_h(im, (22, 79, 246, 95), sample_x=14)
        _draw_centered_text(
            im,
            "快来看看各款袖珍罐的核心奖励吧!",
            (14, 78, 240, 18),
            font_path,
            13,
            fill="#9b4316",
        )

        # 3. Callout bubble above Jar 0 (x=14..78, y=96..113)
        _fill_row_sampled_h(im, (14, 96, 78, 113), sample_x=250)
        _draw_centered_text(
            im,
            "每日免费1次!",
            (10, 97, 68, 16),
            font_path,
            10,
            fill="#692e14",
        )

        # 4. Coin label right of coin icon (coin icon is at x=64..86, y=226..248)
        for y in range(228, 246):
            for x in range(88, 200):
                px[x, y] = (42, 33, 31, 255)
        draw.rounded_rectangle((87, 227, 202, 246), radius=6, fill=(42, 33, 31, 255))
        _draw_centered_text(
            im,
            "<< 丹锦袖珍罐硬币",
            (87, 228, 113, 18),
            font_path,
            11,
            fill="#f7e3a8",
            align="left",
        )

        # 5. Footer 3 lines (x=2..266, y=249..325) - covers all 3 original Korean lines cleanly across full width
        _fill_row_sampled_h(im, (2, 249, 266, 325), sample_x=1)
        footer_lines = [
            "· 每日登录及通关地下城可得硬币",
            "· 限量袖珍罐抽取后道具不再重复",
            "· 累计开启次数可领额外阶段奖励",
        ]
        for idx, line in enumerate(footer_lines):
            _draw_centered_text(
                im,
                line,
                (14, 255 + idx * 20, 240, 18),
                font_path,
                12,
                fill="#dfd3ec" if idx != 1 else "#ffcf73",
            )
        return im

    if index_id in (1, 2, 3, 4):
        w, h = im.size
        # Keep top/bottom beveled borders (y<3 and y>=h-3) and repaint entire button face
        _fill_row_sampled_h(im, (14, 3, w - 14, h - 4), sample_x=10)
        text_color = "#a0a0a0" if index_id == 4 else "#fff6cf"
        stroke_col = "#363636" if index_id == 4 else "#3f4f06"
        _draw_centered_text(
            im,
            "前往商店 >",
            (8, 2, w - 16, h - 4),
            font_path,
            14,
            fill=text_color,
            stroke_fill=stroke_col,
            stroke_width=1,
        )
        return im

    raise ValueError(f"unsupported calendar frame {index_id}")


def encode_frame(source: Frame, artwork: Image.Image) -> Frame:
    """Encode an RGBA image back to Neople v2 frame format preserving exact metadata."""
    kind, compression = struct.unpack_from("<II", source.meta)
    if artwork.size != source.geometry[:2] or compression != 6:
        raise ValueError(f"incompatible frame format kind={kind} comp={compression} size={artwork.size} vs {source.geometry[:2]}")
    if kind != 16:
        raise ValueError(f"expected ARGB8888 kind=16, got {kind}")
    pixels = artwork.convert("RGBA").tobytes("raw", "BGRA")
    raw = zlib.compress(pixels, 6)
    result = Frame(source.meta[:16] + struct.pack("<I", len(raw)) + source.meta[20:], raw)
    if result.geometry != source.geometry:
        raise ValueError("frame geometry mismatch after encode")
    if result.image().tobytes() != artwork.convert("RGBA").tobytes():
        raise ValueError("RGBA roundtrip verification failed")
    return result


def patch_img(
    blob: bytes,
    frame_ids: tuple[int, ...],
    renderer,
    font_path: Path,
    preview_dir: Path | None,
    preview_prefix: str,
) -> bytes:
    old = split_img(blob)
    frames = list(old)
    for fid in frame_ids:
        src = old[fid]
        if not isinstance(src, Frame):
            raise ValueError(f"frame {fid} is link {src}, cannot patch")
        localized = renderer(fid, src.image(), font_path)
        frames[fid] = encode_frame(src, localized)
        if preview_dir is not None:
            preview_dir.mkdir(parents=True, exist_ok=True)
            frames[fid].image().save(preview_dir / f"{preview_prefix}_{fid:02}.png")
    table = b"".join(f.meta if isinstance(f, Frame) else struct.pack("<II", 17, f) for f in frames)
    rebuilt = blob[:16] + struct.pack("<I", len(table)) + blob[20:32] + table + b"".join(f.raw for f in frames if isinstance(f, Frame))
    verified = split_img(rebuilt)
    if verified != frames:
        raise ValueError("img round-trip failed")
    for i, f in enumerate(verified):
        if i not in frame_ids and f != old[i]:
            raise ValueError(f"untouched frame {i} mutated")
    return rebuilt


def _ensure_dfo_closed() -> None:
    out = subprocess.run(["tasklist", "/FI", "IMAGENAME eq DFO.exe", "/NH"], capture_output=True, text=True, check=False)
    if "DFO.exe" in (out.stdout or ""):
        raise RuntimeError("DFO.exe is currently running; close the client before modifying NPK files")


def build_localized_npk(
    source_npk: Path,
    font_path: Path,
    preview_dir: Path | None = None,
) -> bytes:
    texts = [
        "丹锦归来", "特别袖珍罐商店!", "活动期间：以游戏内活动日历为准",
        "持有代币 :", "阿琳的袖珍罐", "曼锦的袖珍罐", "波金的袖珍罐", "前辈的袖珍罐",
        "无限制销售", "限量销售", "已售罄", "每日免费1次", "丹锦的特别袖珍罐商店",
        "快来看看各款袖珍罐的核心奖励吧!", "每日免费1次!", "<< 丹锦袖珍罐硬币",
        "· 每日登录及通关地下城可得硬币", "· 限量袖珍罐抽取后道具不再重复",
        "· 累计开启次数可领额外阶段奖励", "前往商店 >",
    ]
    _check_glyphs(font_path, texts)

    main_blob = member(source_npk, MAIN_IMG)
    cal_blob = member(source_npk, CAL_IMG)
    replacements = {
        MAIN_IMG: patch_img(main_blob, (0, 1, 2, 3, 4, 6, 7, 12), render_specialpotshop, font_path, preview_dir, "specialpotshop"),
        CAL_IMG: patch_img(cal_blob, (0, 1, 2, 3, 4), render_calendar, font_path, preview_dir, "specialpotshop_calendar"),
    }
    return rebuild_npk(source_npk, replacements)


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
    source_sha = digest(source_npk)

    out_bytes = build_localized_npk(source_npk, font_path, preview_dir=preview_dir)
    if dry_run:
        return {
            "mode": "dry_run",
            "source_npk": str(source_npk),
            "source_sha256": source_sha,
            "built_bytes": len(out_bytes),
        }

    _ensure_dfo_closed()
    backup_dir.mkdir(parents=True, exist_ok=True)
    if not bak_path.exists():
        shutil.copy2(npk_path, bak_path)

    tmp_path = npk_path.with_suffix(".NPK.tmp")
    tmp_path.write_bytes(out_bytes)
    tmp_path.replace(npk_path)

    # Read back & validate every IMG/frame in the installed NPK
    roster = set(index(npk_path))
    if roster != {MAIN_IMG, CAL_IMG}:
        raise ValueError(f"unexpected NPK roster after install: {roster}")
    for name in sorted(roster):
        split_img(member(npk_path, name))

    patched_sha = digest(npk_path)
    manifest = {
        "target_npk": str(npk_path),
        "backup_npk": str(bak_path),
        "original_sha256": source_sha,
        "patched_sha256": patched_sha,
        "font": str(font_path),
        "updated_at": datetime.now(timezone.utc).isoformat(),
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
        "sha256": digest(npk_path),
        "backup_sha256": digest(bak_path),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--npk", type=Path, default=DEFAULT_NPK)
    parser.add_argument("--backup-dir", type=Path, default=DEFAULT_BACKUP_DIR)
    parser.add_argument("--font", type=Path, default=None)
    parser.add_argument("--preview-dir", type=Path, default=None)
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--dry-run", action="store_true")
    group.add_argument("--apply", action="store_true")
    group.add_argument("--rollback", action="store_true")
    args = parser.parse_args()

    if args.rollback:
        res = rollback_localization(args.npk, args.backup_dir)
    else:
        font_path = resolve_font_path(args.font)
        res = apply_localization(args.npk, args.backup_dir, font_path, args.preview_dir, dry_run=args.dry_run)
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
