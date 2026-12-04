"""Close proven missing XUI frame references without rebuilding any NPK."""
import xml.etree.ElementTree as ET

import us100_halloween_ui_cn as cn

PASS_CAL = "live/event/kor/2022/1103_newaradpass/cal.xui"
PIXEL_BASE = "live/event/kor/2021/1021_legendofbits/"
PIXEL_IMG = PIXEL_BASE + "legendofbits.img"
PATHS = (PASS_CAL, PIXEL_BASE + "window/shop/shop.xui", PIXEL_BASE + "window/shop/sellshop.xui")
CHECKS = ("epic", "legendary", "unique", "rare", "uncommon", "common")


def prepare(client, assets):
    # Verify real referenced pixels, not just a successful atlas lookup.
    proof = cn.verify_images(client, {"interface/windowcommon.img": {217}})
    pack = "sprite_live_event_kor_2021_1021_legendofbits.NPK"
    frames = cn.split_img(cn.member(client / "ImagePacks2" / pack, "sprite/" + PIXEL_IMG))
    if len(frames) != 169 or frames[103].geometry != frames[102].geometry or not frames[103].image().getchannel("A").getbbox():
        raise ValueError("Pixel checkbox source atlas changed")
    proof.append({"img": PIXEL_IMG, "owners": [pack], "frames": [103]})
    desired = {}
    for path, raw in assets.items():
        _, root = cn.native_xml(raw)
        # Compare against exact original attributes and preserve all action,
        # item and control identifiers. Do not disable the shop itself.
        if path == PASS_CAL:
            bg = cn.one(root, "1000", "CNUIControlImage")
            if bg.get("ImagePack") != "STR:Interface2/cs_shop/cs_calendar.img" or bg.get("imageIndex") != "NUM:27" or bg.get("Size") != "VECTOR:278, 420":
                raise ValueError("Arad Pass calendar background changed")
            bg.set("ImagePack", "STR:" + cn.COMMON)
            bg.set("imageIndex", "NUM:217")
            for i, (line, x, y, w, color) in enumerate((
                ("阿拉德通行证", 18, 20, 242, "241, 214, 161"),
                ("完成任务，获得通行证经验。", 18, 73, 242, "229, 220, 199"),
                ("升级后领取对应奖励。", 18, 107, 242, "229, 220, 199"),
                ("主要奖励", 18, 199, 242, "241, 214, 161"),
                ("查看通行证道具", 51, 278, 196, "229, 220, 199"),
            )):
                if 16 * len(line) + 8 > w or x+w > 278 or y+20 > 420:
                    raise ValueError("Arad Pass static label would clip")
                ET.SubElement(bg, "CNUIControlText", {
                    "ID": "STR:us100_516_cal_" + str(i), "IsMouseEventIgnored": "BOOL:true",
                    "Pos": cn.vector(x,y), "Size": cn.vector(w,20), "TextColor": "COLOR:" + color,
                    "isOutLine": "BOOL:true", "outlineColor": "COLOR:0, 0, 0",
                    "string": "STR:" + line, "stringLenth": f"NUM:{w}",
                })
        else:
            for rarity in CHECKS:
                box = cn.one(root, "chk_sell_" + rarity, "CNCheckBox")
                if (box.get("ImagePack", "").removeprefix("STR:").lower() != PIXEL_IMG
                    or box.get("CheckImgIndex") != "NUM:103" or box.get("DisCheckImgIndex") != "NUM:261"):
                    raise ValueError("Pixel disabled checkbox source changed")
                # Retain the checked state while disabled, using the same
                # shipped tick sprite. Disabling the control remains native.
                box.set("DisCheckImgIndex", box.attrib["CheckImgIndex"])
        ET.indent(root, space="    ")
        desired[path] = '<?xml version="1.0" encoding="UTF-8" ?>\r\n' + ET.tostring(root, encoding="unicode").replace("\n","\r\n") + "\r\n"
    return desired, {"paths": sorted(desired), "pixel_checkbox_count": 12, "aradpass_calendar_labels": 5, "images": proof}
