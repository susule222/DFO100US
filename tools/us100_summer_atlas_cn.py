"""Build, without installing, the source-native 612 Simplified Chinese atlas.

All new panels are drawn as native-size UI primitives; no original image is
used as an editing substrate. The NPK names, IMG paths, frame indices, format,
geometry, and all untouched packed bytes remain compatible with native code.
"""

import argparse
from collections import defaultdict
import json
from pathlib import Path
import struct
import zlib

from fontTools.ttLib import TTFont
from PIL import Image, ImageDraw, ImageFont

from us100_ui_atlas import Frame, digest, index, member, rebuild_npk, split_img

PACK = "sprite_interface2_event_210722_summer.NPK"
EXPECTED = "c1b6d1250e77dbd56f6aa6a8bdc87a6886df1909914a64129ab4a95ac13ae682"
PREFIX = "sprite/interface2/event/210722_summer/"
MAIN, CAL = [PREFIX + "210722_newattendance_" + tail for tail in ("eventui.img", "calenderui.img")]
MAIN_LABELS = {
    0: "主窗标题、日期说明和计数背景",
    **{i: "领取按钮" for i in (*range(3, 7), *range(8, 12))},
    12: "今日剩余在线时间", 17: "本周签到已完成", 18: "签到完成", 21: "活动签到已全部完成",
}
GOLD, WHITE, DIM = "#ffe4a5", "#f5f7fb", "#bdcbdc"


class Panel:
    def __init__(self, size, font_path, support, color=(0, 0, 0, 0)):
        self.image = Image.new("RGBA", size, color)
        self.draw = ImageDraw.Draw(self.image)
        self.font_path, self.support = str(font_path), support
        self.labels = []

    def rect(self, box, color, outline=None, radius=0):
        self.draw.rounded_rectangle(box, radius, fill=color, outline=outline)

    def label(self, content, zone, size=14, color=WHITE):
        if any(ord(c) not in self.support for c in content):
            raise ValueError(f"missing glyph in {content!r}")
        x, y, w, h = zone
        if not (0 <= x and 0 <= y and x + w <= self.image.width and y + h <= self.image.height):
            raise ValueError(f"text zone outside the panel: {zone}")
        ft = ImageFont.truetype(self.font_path, size)
        l, t, r, b = self.draw.textbbox((0, 0), content, font=ft)
        dw, dh = r - l, b - t
        if not 0 < dw <= w - 2 or not 0 < dh <= h - 2:
            raise ValueError(f"{content!r} clips in {zone}: {dw}x{dh}")
        xx, yy = x + (w - dw) // 2, y + (h - dh) // 2
        self.draw.text((xx - l, yy - t), content, font=ft, fill=color)
        self.labels.append({"text": content, "bounds": [xx, yy, xx + dw, yy + dh]})


def render(role, frame, size, font_path, support):
    w, h = size
    c = Panel(size, font_path, support)
    if frame == 0:
        c.rect((0, 0, w-1, h-1), "#19273b", "#628296")
        c.rect((1, 1, w-2, 73), "#214861", "#559aa0")
        c.rect((4, 74, w-5, 77), "#c2a16a")
        c.label("夏日签到", (8, 10, w-16, 34), 26, GOLD)
        c.label("活动时间以活动日历为准", (8, 44, w-16, 24), 13)
        if role == "main":
            c.rect((5, 83, 326, 107), "#2c4b61")
            c.label("每日签到", (9, 84, 90, 21), 15, GOLD)
            # Native daily_count_text starts at x=299; keep it clear.
            c.label("本周次数", (223, 84, 67, 21), 12)
            c.rect((7, 115, 324, 314), "#080f19", "#61787d")
            c.rect((5, 323, 326, 345), "#4a3927")
            c.label("累计签到", (8, 325, 90, 18), 15, GOLD)
            c.label("累计次数", (210, 325, 67, 18), 12)
            # Item and button controls keep their source positions/z-order.
            for i, cx in enumerate((41, 124, 208, 291)):
                c.rect((cx-32, 348, cx+32, 441), "#273747", "#74644a", 3)
                c.rect((cx-15, 389, cx+16, 419), "#101722", "#8da3ab", 2)
                c.label(f"累计{4*(i+1)}天", (cx-30, 350, 60, 19), 12, GOLD)
        else:
            c.label("在线30分钟即可签到", (8, 80, 230, 17), 13)
            c.label("通关适正副本抵扣1分钟", (8, 97, 230, 17), 13, DIM)
            c.rect((7, 117, 238, 184), "#294d61", "#456d7d", 5)
            c.label("每日签到奖励", (16, 117, 214, 17), 14, GOLD)
            c.rect((107, 134, 138, 165), "#101722", "#8da3ab", 2)
            c.label("达成后在签到窗口领取", (10, 166, 226, 15), 12)
            c.rect((7, 190, 238, 277), "#483b2d", "#957455", 5)
            c.label("累计签到奖励", (12, 194, 222, 20), 15, GOLD)
            for i, x in enumerate((40, 86, 132, 178)):
                c.rect((x-1, 220, x+29, 250), "#101722", "#9b7c53", 2)
                c.label(f"{4*(i+1)}天", (x-6, 252, 40, 18), 13, GOLD)
            c.label("每日1次，每周最多4次", (8, 280, 230, 19), 13)
            c.label("周四 06:00 重置周次数", (8, 300, 230, 19), 13, DIM)
    elif 3 <= frame <= 6 or 8 <= frame <= 11:
        state = frame-3 if frame <= 6 else frame-8
        pal = ("#308071", "#439b81", "#226456", "#4e535d") if frame <= 6 else (
            "#98642f", "#b5813e", "#7e5229", "#545158")
        c.rect((0, 0, w-1, h-1), pal[state], "#597780" if state == 3 else "#f0d597", 4)
        c.label("领取", (1, 0, w-2, h), 13, DIM if state == 3 else WHITE)
    elif frame == 12:
        c.rect((0, 0, w-1, h-1), "#1f3b50", None, 4)
        c.label("今日剩余在线时间", (1, 0, w-2, h), 12)
    elif frame in (17, 21):
        c.rect((0, 0, w-1, h-1), "#131c2b")
        c.rect((34, 52, w-35, 143), "#243448", "#978761", 7)
        c.label("本周签到已完成" if frame == 17 else "活动签到已全部完成", (40, 65, w-80, 29), 20, GOLD)
        c.label("周四 06:00 后可继续签到" if frame == 17 else "感谢参与夏日签到！",
                (40, 101, w-80, 24), 14)
    elif frame == 18:
        c.rect((0, 0, w-1, h-1), "#315773", "#bee7eb", 5)
        c.label("签到完成", (2, 0, w-4, h), 18, WHITE)
    else:
        raise ValueError(f"no artwork specified for frame {frame}")
    return c


def encode(source, artwork):
    kind, compression = struct.unpack_from("<II", source.meta)
    if artwork.size != source.geometry[:2] or compression != 6:
        raise ValueError("the native frame format or dimensions changed")
    if kind == 14:
        rgba = artwork.tobytes()
        words = [(a >> 7) << 15 | (r >> 3) << 10 | (g >> 3) << 5 | b >> 3
                 for r, g, b, a in struct.iter_unpack("4B", rgba)]
        pixels = struct.pack(f"<{len(words)}H", *words)
    elif kind == 16:
        pixels = artwork.tobytes("raw", "BGRA")
    else:
        raise ValueError(f"unexpected source pixel format: {kind}")
    raw = zlib.compress(pixels, 9)
    result = Frame(source.meta[:16] + struct.pack("<I", len(raw)) + source.meta[20:], raw)
    if result.image().getchannel("A").getbbox() is None or result.geometry != source.geometry:
        raise ValueError("candidate frame is blank or has incompatible geometry")
    if kind == 16 and result.image().tobytes() != artwork.tobytes():
        raise ValueError("candidate RGBA readback differs")
    return result


def localize(blob, frame_ids, role, font_path, support, preview):
    old = split_img(blob)
    frames, report = old.copy(), {}
    for i in frame_ids:
        source = old[i]
        if not isinstance(source, Frame):
            raise ValueError(f"candidate cannot replace native alias {i}")
        c = render(role, i, source.geometry[:2], font_path, support)
        frames[i] = encode(source, c.image)
        frames[i].image().save(preview / f"{role}-{i:02}.png")
        report[i] = {"geometry": source.geometry, "labels": c.labels}
    table = b"".join(x.meta if isinstance(x, Frame) else struct.pack("<II", 17, x) for x in frames)
    raw = blob[:16] + struct.pack("<I", len(table)) + blob[20:32] + table
    raw += b"".join(x.raw for x in frames if isinstance(x, Frame))
    if split_img(raw) != frames or any(old[i] != f for i, f in enumerate(frames) if i not in frame_ids):
        raise ValueError("failed byte-preserving atlas round trip")
    return raw, report


def build(client, font_path, out):
    staging = (Path(__file__).resolve().parent.parent / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists() or out.is_relative_to(client):
        raise ValueError("choose a new isolated candidate directory")
    root = client / "ImagePacks2"
    src = root / PACK
    if digest(src) != EXPECTED:
        raise ValueError("wrong source summer NPK")
    roster = set(index(src))
    owners = defaultdict(list)
    for f in sorted(root.glob("*.NPK")):
        for path in roster.intersection(index(f)):
            owners[path].append(f.name)
    if len(roster) != 4 or dict(owners) != {path: [PACK] for path in roster}:
        raise ValueError("source atlas has competing or missing virtual paths")
    with TTFont(font_path, fontNumber=0, lazy=True) as font:
        support = font.getBestCmap()
    preview, destdir = out / "frame-preview", out / "ImagePacks2"
    for d in (preview, destdir):
        d.mkdir(parents=True)
    replacements, changes = {}, {}
    for path, ids, role in ((MAIN, MAIN_LABELS, "main"), (CAL, {0}, "calendar")):
        replacements[path], changes[path] = localize(member(src, path), ids, role, font_path, support, preview)
    dest = destdir / PACK
    with dest.open("xb") as f:
        f.write(rebuild_npk(src, replacements))
    if set(index(dest)) != roster or digest(src) != EXPECTED:
        raise ValueError("candidate roster or source hash changed")
    for p in sorted(roster):
        got = member(dest, p)
        if got != (replacements[p] if p in replacements else member(src, p)):
            raise ValueError(f"NPK readback mismatch for {p}")
    report = {"source_path": str(src), "source_sha256": EXPECTED, "candidate_path": str(dest),
              "candidate_sha256": digest(dest), "font_sha256": digest(font_path), "changed_frames": changes,
              "unchanged_members": sorted(roster-replacements.keys()), "roster_and_geometry_preserved": True,
              "installation_rule": "replace this exact basename atomically, do not install a second NPK owner",
              "installed": False, "gameplay_verified": False}
    with (out / "atlas-receipt.json").open("x", encoding="utf-8") as f:
        json.dump(report, f, ensure_ascii=False, indent=2)
        f.write("\n")


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    for flag in ("client", "font", "out"):
        p.add_argument("--"+flag, type=Path, required=True)
    a = p.parse_args()
    build(a.client.resolve(), a.font.resolve(), a.out.resolve())
