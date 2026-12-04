"""Reconstruct the two absent Arad Pass mission-row sprites for an isolated package."""
from pathlib import Path
import hashlib
import os
import struct
import zlib

from PIL import Image, ImageDraw, ImageFont
from us100_ui_atlas import KEY, index, member, split_img
from us100_halloween_ui_cn import native_xml, one

XUI = "live/event/kor/2022/1103_newaradpass/aradpass.xui"
STOCK_IMG = "interface2/ui/aradpass/aradpass.img"
STOCK_PACK = "sprite_interface2_ui_aradpass.NPK"
NEW_IMG = "interface2/ui/aradpass/us100_legacy516_mission_row.img"
NEW_PACK = "sprite_interface2_ui_aradpass_us100_legacy516_mission_row.NPK"
SPECS = ((44, "MissionExpImage", (22, 11), "经验标记"),
         (45, "missionCover", (552, 34), "低透明度任务遮罩"))


def sha(data):
    return hashlib.sha256(data).hexdigest()


def art(font_path):
    # Interface text rasterized once, so the original 22×11 object needs
    # neither a wider rectangle nor a nested control that changes hit tests.
    font = ImageFont.truetype(str(font_path), 40)
    mask = Image.new("L", (128, 96))
    ImageDraw.Draw(mask).text((4, 0), "经验", font=font, fill=255)
    bbox = mask.getbbox()
    if not bbox:
        raise ValueError("the fixed Chinese label could not be rasterized")
    mask = mask.crop(bbox)
    mask.thumbnail((20, 10), Image.Resampling.LANCZOS)
    xp = Image.new("RGBA", (22, 11))
    xp.paste((241, 214, 161, 255), ((22-mask.width)//2, (11-mask.height)//2,
                                    (22-mask.width)//2+mask.width, (11-mask.height)//2+mask.height), mask)
    # Keep the existing native visibility toggle. A neutral translucent fill
    # communicates the covered state without replacing or hiding row text.
    cover = Image.new("RGBA", (552, 34), (22, 18, 13, 41))
    ImageDraw.Draw(cover).rectangle((0, 0, 551, 33), outline=(137, 112, 68, 90))
    return xp, cover


def make_img(images):
    chunks, metadata = [], []
    for im in images:
        w, h = im.size
        raw = zlib.compress(im.tobytes("raw", "BGRA"), level=9)
        metadata.append(struct.pack("<5I2i2I", 16, 6, w, h, len(raw), 0, 0, w, h))
        chunks.append(raw)
    table = b"".join(metadata)
    return b"Neople Img File\0" + struct.pack("<4I", len(table), 0, 2, len(images)) + table + b"".join(chunks)


def make_npk(img):
    path = ("sprite/" + NEW_IMG).encode("ascii")
    coded = bytes(a ^ b for a, b in zip(path.ljust(256, b"\0"), KEY, strict=True))
    return b"NeoplePack_Bill\0" + struct.pack("<3I", 1, 284, len(img)) + coded + img


def prepare(client, source, out):
    packs = client / "ImagePacks2"
    stock = split_img(member(packs / STOCK_PACK, "sprite/" + STOCK_IMG))
    if len(stock) != 41 or (packs / NEW_PACK).exists():
        raise ValueError("Arad Pass stock atlas changed or candidate pack already exists in live client")
    for f in packs.glob("*.NPK"):
        if "sprite/" + NEW_IMG in index(f):
            raise ValueError("candidate virtual IMG name is already owned by a stock NPK")
    _, root = native_xml(source)
    modified = []
    for ix, (old, prefix, wh, label) in enumerate(SPECS):
        for row in range(7):
            e = one(root, prefix + str(row), "CNUIControlImage")
            if (e.get("ImagePack","").removeprefix("STR:").lower() != STOCK_IMG
                or e.get("imageIndex") != f"NUM:{old}"
                or e.get("Size") != f"VECTOR:{wh[0]}, {wh[1]}"
                or e.get("imageAutoResize") != "BOOL:true"):
                raise ValueError(f"unexpected native mission control {prefix}{row}")
            e.set("ImagePack", "STR:" + NEW_IMG)
            e.set("imageIndex", f"NUM:{ix}")
            modified.append(e.get("ID"))
    font = Path(os.environ.get("WINDIR", r"C:\Windows")) / "Fonts" / "msyh.ttc"
    images = art(font)
    img = make_img(images)
    data = make_npk(img)
    folder = out / "ImagePacks2"
    folder.mkdir(exist_ok=False)
    pack = folder / NEW_PACK
    with pack.open("xb") as f:
        f.write(data)
    key = "sprite/" + NEW_IMG
    if set(index(pack)) != {key} or member(pack,key) != img:
        raise ValueError("new NPK failed index round trip")
    for entry, im in zip(split_img(img), images, strict=True):
        if entry.geometry != (*im.size, 0, 0, *im.size) or entry.image().tobytes() != im.tobytes():
            raise ValueError("mission sprite geometry or alpha changed in IMG")
    if not all(im.getchannel("A").getbbox() for im in images) or images[1].getchannel("A").getextrema()[1] > 90:
        raise ValueError("blank mission frame or overly opaque mission cover")
    return root, {
        "path": XUI, "changed_controls": modified, "stock_atlas_frames": len(stock),
        "fallback_frames": [{"old": old, "new": ix, "size": list(wh), "meaning": label}
                            for ix,(old,_,wh,label) in enumerate(SPECS)],
        "img": NEW_IMG, "pack": f"ImagePacks2/{NEW_PACK}", "pack_sha256": sha(data),
        "source_font_sha256": sha(font.read_bytes()), "art": "reconstructed", "stock_npks_unchanged": True,
    }


def verify_only_bindings_changed(before, after):
    old, new = [native_xml(raw)[1] for raw in (before, after)]
    for ix, (_, prefix, _, _) in enumerate(SPECS):
        for row in range(7):
            src = one(old, prefix + str(row), "CNUIControlImage")
            dst = one(new, prefix + str(row), "CNUIControlImage")
            if dst.get("ImagePack") != "STR:" + NEW_IMG or dst.get("imageIndex") != f"NUM:{ix}":
                raise ValueError("mission XUI did not retain its checked candidate binding")
            for k in ("ImagePack", "imageIndex"):
                dst.set(k, src.get(k))

    def node(e):
        return e.tag, e.attrib, (e.text or "").strip(), (e.tail or "").strip(), [node(x) for x in e]

    if node(old) != node(new):
        raise ValueError("mission XUI changed more than the two inspected frame bindings")
