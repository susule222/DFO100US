# -*- coding: utf-8 -*-
"""Source-native localization of the three US100 Halloween 651 XUIs.

No NPK, IMG, animation, packet ID or external URL is invented. Text uses
the stock UV string loader; regular buttons use a shipped CNButton pattern.
"""
from __future__ import annotations

from collections import Counter, defaultdict
from pathlib import Path
import re
import struct
import xml.etree.ElementTree as ET

from us100_ui_atlas import Frame, _pixels, index, member, split_img

PREFIX = "live/event/kor/2022/1027_halloween/"
SCREENS = tuple(PREFIX + n + ".xui" for n in ("main", "cal", "enterdungeonwindow"))
UI_STR = "string/ui.uv.str"
STK_STR = "string/stackable.uv.str"
NPC_STR = "string/npc.uv.str"
SHOP_STR = "string/itemshop.uv.str"
SHOP = "itemshop/100000710.shp"
SAU_ANI = "npc/animation/22_halloween/2022_halloween_sau.ani"
SAU_IMG = "map/npc/event/22_halloween/2022_halloween_sau.img"
CHECK_ANI = "ui/event/commonani/green/check_00.ani"
COMMON = "Interface/windowcommon.img"
VISIBLE_ITEMS = (10338108, 10338092, 10338094, 10338096, 10338095, 10338093, 10338097)
VISIBLE_STK = tuple(f"stackable/10338001/{n}.stk" for n in VISIBLE_ITEMS)
SHOP_STK = tuple(f"stackable/10338001/{n}.stk" for n in range(10338088,10338098))

UI = {
    "title": "鬼怪抓捕行动",
    "daily": "每日任务：收集20个鬼火",
    "main_hunt": "在适正等级地下城中击败鬼火。",
    "main_claim": "达成目标后领取1个神秘酒壶。",
    "main_forest": "去赛丽亚房间找沙由进入森林。",
    "date": "活动时间以游戏内日历为准。",
    "reward": "每日任务奖励",
    "claim": "领取",
    "claimed": "已领取",
    "move": "前往赛丽亚房间",
    "cal_1": "每日在适正等级地下城收集20个鬼火。",
    "cal_2": "用神秘酒壶进入红色或蓝色森林。",
    "cal_3": "击败森林鬼怪，拾取沙由的包裹。",
    "cal_4": "在赛丽亚房间的活动商店兑换奖励。",
    "cal_main": "主要奖励",
    "cal_special": "特别奖励",
    "cal_open": "查看活动任务",
    "enter_title": "鬼怪森林入场",
    "enter_rule": "仅限单人；每次消耗1个神秘酒壶。",
    "red": "进入红色森林",
    "blue": "进入蓝色森林",
    "red_reward": "10个包裹＋1个金绿柱石20个礼盒",
    "blue_reward": "10个包裹＋1个问号箱",
    "ticket_count": "剩余神秘酒壶：",
    "red_confirm": "确定消耗1个神秘酒壶进入红色森林吗？",
    "blue_confirm": "确定消耗1个神秘酒壶进入蓝色森林吗？",
    "no_ticket": "神秘酒壶不足，无法进入鬼怪森林。",
    "help": "【鬼怪森林】\\n仅限单人，每次消耗1个神秘酒壶。\\n"
            "红色森林：沙由的包裹×10、金绿柱石20个礼盒×1。\\n"
            "蓝色森林：沙由的包裹×10、问号箱×1。",
}

STK = {
    "name_10338108": "神秘酒壶",
    "explain_10338108": "鬼怪森林的入场材料，每次入场消耗1个。",
    "name_10337987": "沙由的包裹",
    "explain_10337987": "在赛丽亚房间的沙由处兑换活动奖励。",
    "name_10338210": "金绿柱石20个礼盒",
    "explain_10338210": "开启后获得20个金绿柱石。",
    "name_10338211": "问号箱",
    "explain_10338211": "开启后获得一项随机活动奖励。",
    "name_10338092": "金绿柱石50个礼盒",
    "explain_10338092": "开启后获得50个金绿柱石。",
    "name_10338096": "灵魂之源5个礼盒",
    "explain_10338096": "开启后获得5个灵魂之源。",
    "name_10338094": "装备属性成长券（活动）",
    "name_10338093": "装备属性成长辅助券（活动）",
    "name_10338095": "沙由的特别道具",
    "name_10338097": "自定义史诗装备自选礼盒",
}
SHOP_ITEMS = {
    "name_10338088":"活动恢复药剂",
    "explain_10338088":"使用后恢复30%的生命值和魔法值，并解除异常状态。",
    "name_10338089":"刷图点数20点",
    "name_10338090":"沙由的补给礼盒",
    "name_10338091":"沙由的特别礼盒",
}
NPC_NAMES = {
    "field_role_name_100001806":"鬼怪抓捕行动",
    "dialog_100001806_All_1":"鬼怪抢走了我的包裹，能帮我找回来吗？",
    "dialog_100001806_All_2":"带回包裹，就能在我这里兑换奖励。",
    "dialog_100001806_1":"<npc::100001806>每天在适正等级地下城收集20个鬼火后，可从活动页面领取神秘酒壶。\\n用酒壶进入森林，击败鬼怪后就能找回包裹。",
    "dialog_100001806_2":"<npc::100001806>冒险者，帮我找回散落的包裹吧！\\n带回的包裹可以兑换活动奖励。",
}
SHOP_NAMES = {
    "tab_name_100000710":"沙由的包裹商店",
    "us100_hw651_shop_tab":"活动兑换",
}

PACKS = {
    COMMON.lower(): "sprite_interface.NPK",
    "interface2/ui/eventlist/event_window.img": "sprite_interface2_ui_eventlist.NPK",
    # The exact virtual path ships in two consolidated US100 packs, not in
    # the seemingly named common event pack. Both are checked for parity.
    "interface2/event/common/check_green.img": ("sprite_contents_2022_dungeonandlife_ui.NPK",
                                              "sprite_interface2_cs_shop_cs_battlpass.NPK"),
    "item/iconstackable.img": "sprite_item.NPK",
    "item/iconmark.img": "sprite_item.NPK",
    "map/npc/npcface04.img": "sprite_map_npc.NPK",
    "interface2/popup_menu/popup_icon_npc.img": "sprite_interface2_popup_menu.NPK",
    SAU_IMG: "sprite_map_npc_event_22_halloween.NPK",
}
for _name in ("main", "calendar", "dungeonselect"):
    PACKS[f"{PREFIX}halloween_{_name}.img"] = "sprite_live_event_kor_2022_1027_halloween.NPK"

PATTERN = dict(zip(
    ("Pattern" + side + "ImgIndex_" + state for state in ("Up", "Over", "Down", "Disable")
     for side in ("Left", "Middle", "Right")),
    ("NUM:" + str(n) for n in range(172, 184)),
))

def ref(name: str) -> str:
    if name not in UI:
        raise ValueError(f"no Halloween key {name}")
    return f"STR:<20::us100_hw651_{name}>"

def vector(x: int, y: int) -> str:
    return f"VECTOR:{x}, {y}"

def xy(value: str) -> tuple[int, int]:
    m = re.fullmatch(r"VECTOR:(-?\d+),\s*(-?\d+)", value)
    if not m:
        raise ValueError(f"bad position {value}")
    return int(m[1]), int(m[2])

def native_xml(raw: bytes) -> tuple[str, ET.Element]:
    s = raw.decode("utf-16-le")
    if not s.endswith("\x00") or "\x00" in s.rstrip("\x00"):
        raise ValueError("unexpected native XUI terminator")
    text = s.rstrip("\x00").lstrip("\ufeff")
    root = ET.fromstring(text)
    if root.tag != "ROOT" or root.find("TOOL") is None:
        raise ValueError("not a stock XUI")
    return text, root

def one(root: ET.Element, ident: str, tag: str | None = None) -> ET.Element:
    hits = [e for e in root.iter() if e.get("ID") == "STR:" + ident]
    if len(hits) != 1 or (tag and hits[0].tag != tag):
        raise ValueError(f"ambiguous or changed control: {ident}")
    return hits[0]

def button(e: ET.Element, caption: str, x: int, y: int, width: int) -> None:
    if e.tag != "CNButton" or e.get("ButtonDrawType") != "STR:NORMALIMAGE" or width < 72:
        raise ValueError("unexpected native Halloween button")
    e.attrib.update({
        "ButtonDrawType": "STR:PATTERN", "ButtonName": ref(caption),
        "ImagePack": "STR:"+COMMON, "patternImgPack": "STR:"+COMMON,
        "UpImg": "NUM:12", "OverImg": "NUM:13", "DownImg": "NUM:14",
        "DisableImg": "NUM:15", "highlightImg": "NUM:15",
        "PatternImgWidth": f"NUM:{width}", "Pos": vector(x,y), "Size": vector(width,24),
        "addImageScale": "VECTOR2F:1.000000, 1.000000",
        "gradationColor": "COLOR:255, 255, 255", "outlineColor": "COLOR:0, 0, 0",
        **PATTERN,
    })

def place(e: ET.Element, x: int, y: int, size: tuple[int, int] | None = None) -> None:
    e.set("Pos", vector(x,y))
    if size:
        e.set("Size", vector(*size))

def label(parent: ET.Element, key: str, x: int, y: int, w: int, *, h: int = 19,
          style: str = "plain", centered: bool = False) -> ET.Element:
    # Conservative 14px CJK glyph budget and left/right interior margin.
    max_width = sum(7 if ord(c)<128 else 14 for c in UI[key])
    if len(UI[key]) > 36 or max_width > w-6:
        raise ValueError(f"Halloween one-line label would clip: {key} {max_width}/{w}")
    colors = {"plain":"228, 227, 219", "gold":"251, 215, 116", "cyan":"146, 212, 249"}
    return ET.SubElement(parent, "CNUIControlText", {
        "ID": "STR:hw651_label_"+key, "Pos": vector(x,y), "Size": vector(w,h),
        "IsMouseEventIgnored": "BOOL:true", "TextColor":"COLOR:"+colors[style],
        "TextSortVerticalType":"NUM:1", "isBold":"BOOL:"+("false" if style=="plain" else "true"),
        "isOutLine":"BOOL:true", "outlineColor":"COLOR:0, 0, 0",
        "sortType":"NUM:1" if centered else "NUM:0", "lineNum":"NUM:0",
        "string":ref(key), "stringLenth":f"NUM:{w}",
    })

def native_links_off(root: ET.Element) -> None:
    # Preserve lookup target/class and valid icon for native code that still
    # touches it. The original external event is retired; no substitute URL.
    e = one(root, "hyper", "CNLabelHyperLink")
    place(e, -2000, -2000)
    e.attrib.update({"IsEnable":"BOOL:false","IsVisible":"BOOL:false","IsShow":"BOOL:false",
                     "IsMouseEventIgnored":"BOOL:true","urlLinkPath":"STR:","urlLinkViewText":"STR:"})

def localize_xui(path: str, raw: bytes) -> tuple[str, ET.Element]:
    _, root = native_xml(raw)
    if path not in SCREENS:
        raise ValueError(f"unknown Halloween XUI {path}")
    control = root.find("CONTROL")
    popup = root.find("POPUPWINDOW")
    if control is None or popup is None or (board:=next((c for c in control if c.tag=="CNBoardImage"),None)) is None:
        raise ValueError("missing Halloween board or popup")
    before = controls(root)
    bg = one(root, "bg", "CNUIControlImage")
    bx, by = xy(bg.attrib["Pos"])
    target = board if path == SCREENS[0] else control
    if bg not in list(target):
        raise ValueError("unexpected Halloween background container")
    for e in list(bg):
        bg.remove(e)
        x, y = xy(e.attrib["Pos"])
        place(e, x+bx, y+by)
        target.append(e)
    # Keep valid original path and frame, rather than a null IMG/frame -1.
    # The static lettering baked into frame 0 is never painted.
    place(bg, -2000, -2000)
    bg.attrib.update({"IsVisible":"BOOL:false","IsShow":"BOOL:false","IsEnable":"BOOL:false",
                      "IsMouseEventIgnored":"BOOL:true"})
    native_links_off(root)
    if path == SCREENS[0]:
        popup.set("TitleString",ref("title"))
        label(board,"daily",18,24,235,style="gold")
        label(board,"main_hunt",18,64,235)
        label(board,"main_claim",18,94,235)
        label(board,"main_forest",18,124,235)
        label(board,"date",18,154,235)
        label(board,"reward",18,185,235,style="cyan")
        button(one(root,"requestBtn"),"claim",135,223,80)
        button(one(root,"move_to_npc"),"move",27,306,218)
        one(root,"gaugeTxt").set("string","STR:0 / 20")
        complete = one(root,"completeImg","CNUIControlImage")
        place(complete,135,223,(80,24))
        complete.attrib.update({"ImagePack":"STR:"+COMMON,"imageIndex":"NUM:217",
                                "IsVisible":"BOOL:false","IsMouseEventIgnored":"BOOL:true"})
        label(complete,"claimed",0,1,80,style="cyan",centered=True)
    elif path == SCREENS[1]:
        popup.set("TitleString",ref("title"))
        label(control,"title",17,16,232,h=21,style="gold")
        for y, key in zip((52,85,118,151),("cal_1","cal_2","cal_3","cal_4")):
            label(control,key,16,y,245)
        label(control,"date",16,182,244)
        label(control,"cal_main",17,231,110,style="cyan")
        label(control,"cal_special",146,231,110,style="cyan")
        button(one(root,"link_popup"),"cal_open",44,305,180)
    else:
        popup.set("TitleString",ref("enter_title"))
        label(control,"enter_title",18,20,221,h=21,style="gold")
        label(control,"enter_rule",18,51,246)
        for i,key in enumerate(("red","blue")):
            b = one(root,"enter_dungeon_"+str(i))
            button(b,key,15,(87,151)[i],240)
            b.attrib.update({"popupExplain":ref(key+"_confirm"),"errorExplain":ref("no_ticket")})
            label(control,key+"_reward",18,(117,181)[i],246,style="cyan")
        q = one(root,"question").find("CNToolTips")
        if q is None:
            raise ValueError("missing original dungeon help")
        q.set("DefaultText",ref("help"))
        label(control,"ticket_count",69,263,125)
    after = controls(root)
    if not before.keys() <= after.keys() or any(after[k] != v for k,v in before.items()):
        raise ValueError(f"native control type/action changed: {path}")
    validate_layout(root)
    ET.indent(root, space="    ")
    return '<?xml version="1.0" encoding="UTF-8" ?>\r\n' + ET.tostring(root,encoding="unicode").replace("\n","\r\n") + "\r\n",root

def controls(root: ET.Element) -> dict:
    out = {}
    native_attrs = ("targetEventID","dungeonIndex","difficulty","materialIndex",
                    "partyBlock","npcIndex","popupString","isConfirm","AnimationPath","CheckTooltipID")
    for e in root.iter():
        if (ident:=e.get("ID")) is None:
            continue
        if ident in out:
            raise ValueError(f"duplicate native ID {ident}")
        out[ident] = (e.tag, tuple((k,e.attrib[k]) for k in native_attrs if k in e.attrib))
    return out

def validate_layout(root: ET.Element) -> None:
    popup = root.find("POPUPWINDOW")
    pw, ph = xy(popup.attrib["Size"])
    for e in root.iter():
        if not e.get("ID","").startswith("STR:hw651_label_"):
            continue
        x,y = xy(e.attrib["Pos"])
        w,h = xy(e.attrib["Size"])
        if x < 0 or y < 0 or w <= 0 or h < 18 or x+w > pw or y+h > ph:
            raise ValueError("Halloween label outside popup")
        if e.get("IsMouseEventIgnored") != "BOOL:true":
            raise ValueError("Halloween text could intercept click")

def ui_overlay() -> dict[str,str]:
    return {"us100_hw651_"+k:v for k,v in UI.items()}

def decode_uv(raw: bytes) -> list[tuple[str,str]]:
    text = raw.decode("utf-16-le").lstrip("\ufeff")
    if not text.endswith("\x00") or "\x00" in text.rstrip("\x00"):
        raise ValueError("bad UV NUL terminator")
    return [tuple(s.split(">", 1)) for s in text.rstrip("\x00").splitlines() if ">" in s and not s.startswith("//")]

def verify_uv(before: bytes, after: bytes, overlay: dict[str,str]) -> None:
    a,b = decode_uv(before),decode_uv(after)
    if [row for row in a if row[0] not in overlay] != [row for row in b if row[0] not in overlay]:
        raise ValueError("unrelated player/engine UV keys changed")
    selected = [(k,v) for k,v in b if k in overlay]
    if Counter(selected) != Counter(overlay.items()):
        raise ValueError("missing, duplicate or corrupt Chinese UV key")

def collect_images(roots: list[ET.Element], items: dict[str,list[dict]], ani: list[dict]) -> dict[str,set[int]]:
    result = defaultdict(set)
    for root in roots:
        for e in root.iter():
            key = e.get("ImagePack",e.get("UserImagePackName"))
            if not key:
                continue
            p = key.removeprefix("STR:").lower()
            for k,v in e.attrib.items():
                if not v.startswith("NUM:"):
                    continue
                if k == "TileStartingFrame":
                    result[p].update(range(int(v[4:]),int(v[4:])+9))
                elif k.startswith("Pattern") and "ImgIndex_" in k:
                    if e.attrib.get("patternImgPack","").removeprefix("STR:").lower() != p:
                        raise ValueError("unexpected pattern atlas alias")
                    result[p].add(int(v[4:]))
                elif k.endswith(("Img","ImgIndex","Index")) and k not in ("ItemIndex","npcIndex","targetEventID","dungeonIndex","materialIndex","GuideLinkIndex"):
                    result[p].add(int(v[4:]))
    for cells in items.values():
        for i,t in enumerate(cells):
            if t.get("type")==3 and t.get("text") in ("[icon]","[icon mark]"):
                if [c["type"] for c in cells[i+1:i+3]] != [6,0]:
                    raise ValueError("unexpected Halloween item icon entry")
                result[cells[i+1]["text"].lower()].add(cells[i+2]["value"])
    paths = [t["text"].lower() for t in ani if t.get("type")==6 and t.get("text","").lower().endswith(".img")]
    indices = [(ani[i+1]["value"],ani[i+2]["value"]) for i,t in enumerate(ani) if t.get("text")=="[IMAGE EX]"]
    if paths != ["interface2/event/common/check_green.img"] or sorted(indices) != [(0,n) for n in range(10)]:
        raise ValueError("unexpected Halloween check animation dependency")
    result[paths[0]].update(n for _, n in indices)
    return dict(result)

def collect_npc_images(images: dict[str,set[int]], npc: list[dict], ani: list[dict]) -> None:
    faces = defaultdict(set)
    for i,t in enumerate(npc):
        if t.get("type")==3 and t.get("text") in ("[small face]","[popup face]","[img]"):
            if [c["type"] for c in npc[i+1:i+3]] != [6,0]:
                raise ValueError("unexpected Sau portrait layout")
            faces[npc[i+1]["text"].lower()].add(npc[i+2]["value"])
    if dict(faces) != {"map/npc/npcface04.img":{73},"interface2/popup_menu/popup_icon_npc.img":{3}}:
        raise ValueError("unexpected Sau portrait path")
    paths = [t["text"].lower() for t in ani if t.get("type")==6 and t.get("text","").lower().endswith(".img")]
    indices = [(ani[i+1]["value"],ani[i+2]["value"]) for i,t in enumerate(ani) if t.get("text")=="[IMAGE EX]"]
    if paths != [SAU_IMG] or indices != [(0,n) for n in range(40)]:
        raise ValueError("unexpected Sau animation frame path")
    faces[SAU_IMG].update(n for _,n in indices)
    for p,frames in faces.items():
        images.setdefault(p,set()).update(frames)

def palette4_frames(raw: bytes, expected_frames: int = 40) -> list:
    # The shipped Sau and Traveler members use this version. Verify the
    # exact expected directory size for each, then decode the real images.
    if raw[:16] != b"Neople Img File\0" or len(raw) < 36:
        raise ValueError("invalid palette IMG header")
    table, _, version, count, n = struct.unpack_from("<5I",raw,16)
    pos = 36+4*n
    if version != 4 or count != expected_frames or not 1 <= count <= 256 or not 1 <= n <= 256 or not count*8 <= table <= count*36 or pos+table > len(raw):
        raise ValueError("invalid palette IMG format or frame count")
    palette, data = raw[36:pos],pos+table
    frames=[]
    for _ in range(count):
        if pos+8 > 36+4*n+table:
            raise ValueError("truncated palette IMG frame table")
        kind,comp = struct.unpack_from("<II",raw,pos)
        if kind==17:
            frames.append(comp)
            pos+=8
            continue
        if kind not in (14,15,16) or pos+36>36+4*n+table:
            raise ValueError("unexpected palette IMG frame type")
        w,h,size = struct.unpack_from("<III",raw,pos+8)
        if not (0<w<=512 and 0<h<=512 and data+size<=len(raw)):
            raise ValueError("invalid palette IMG frame dimensions/data")
        frames.append(_pixels(kind,comp,w,h,raw[data:data+size],palette))
        data+=size
        pos+=36
    if data != len(raw) or pos != 36+4*n+table:
        raise ValueError("invalid palette IMG tail")
    for i,v in enumerate(frames):
        seen={i}
        while isinstance(v,int):
            if not 0<=v<count or v in seen:
                raise ValueError("invalid palette IMG linked frame")
            seen.add(v)
            v=frames[v]
        frames[i]=v
    return frames

def localized_shop_cells(cells: list[dict]) -> list[dict]:
    banner = [i for i,x in enumerate(cells) if x.get("text")=="[banner img]" and x.get("type")==3]
    if len(banner)!=1:
        raise ValueError("missing or duplicate Sau shop banner")
    i=banner[0]
    if [x["type"] for x in cells[i:i+3]] != [3,6,0] or cells[i+1]["text"].lower() != PREFIX+"halloween_main.img" or cells[i+2]["value"] != 11:
        raise ValueError("unexpected Sau banner contents")
    old="<5::tab_name_22_butterflydance_01>"
    new="<5::us100_hw651_shop_tab>"
    if sum(x.get("reference")==old for x in cells)!=1:
        raise ValueError("missing or duplicate original shop tab")
    return [dict(x,reference=new) if x.get("reference")==old else x for x in cells[:i]+cells[i+3:]]

def verify_images(client: Path, images: dict[str,set[int]]) -> list[dict]:
    out=[]
    for rel, indices in sorted(images.items()):
        owners = PACKS.get(rel)
        if owners is None and rel.startswith("item/stackable/"):
            owners="sprite_item_stackable.NPK"
        if not owners:
            raise ValueError(f"unverified IMG owner: {rel}")
        owners = (owners,) if isinstance(owners,str) else owners
        key="sprite/"+rel
        blobs = []
        for fname in owners:
            p=client/"ImagePacks2"/fname
            if key not in index(p):
                raise ValueError(f"missing IMG member {key} in {fname}")
            blobs.append(member(p,key))
        if any(b != blobs[0] for b in blobs[1:]):
            raise ValueError(f"ambiguous virtual IMG owners disagree: {key}")
        frames=palette4_frames(blobs[0]) if rel==SAU_IMG else split_img(blobs[0])
        checked=[]
        for i in sorted(indices):
            if not 0 <= i < len(frames) or (rel!=SAU_IMG and not isinstance(frames[i],Frame)):
                raise ValueError(f"missing or aliased native frame {rel}[{i}]")
            frame=frames[i] if rel==SAU_IMG else frames[i].image()
            if frame.getbbox() is None and not rel.endswith("/check_green.img"):
                raise ValueError(f"fully transparent native frame {rel}[{i}]")
            checked.append(i)
        out.append({"img":rel,"owners":list(owners),"frames":checked})
    return out
