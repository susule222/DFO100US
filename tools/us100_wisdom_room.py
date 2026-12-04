"""Stage the original 4165 NPC in the isolated batch, not the installed client."""
import argparse
from collections import defaultdict
import os
from pathlib import Path
import shutil
import struct
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr, rewrap_inner_to_client_pvf
from us100_halloween_ui_cn import decode_uv, verify_uv
from us100_legacy_activity_ui_audit import sha
from us100_wisdom_icon_audit import check_frames
from us100_wisdom_quest_display import read, write

ROOM = "map/common/(r)gate_seria.map"
NPC = "npc/500000076_univ_2020609_simulator_3.npc"
ANI = "npc/animation/dfo/2020/0609/npc_nessman_holo.ani"
INDEX = "list/npc.lst"
SHOP = "itemshop/500000027_univ_event_20200609_simulator_3.shp"
NPC_UV, ITEM_UV, UI_UV = "string/npc.uv.str", "string/stackable.uv.str", "string/ui.uv.str"
X, Y = 632, 330  # candidate server coordinates, not historical placement
NPC_ID, EVENT, SHOP_ID = 500000076, 4165, 500000027
STRINGS = {
    NPC_UV: {
        "balloon_message_500000074_03": (
            "从模拟器里把Mini Time的指南石拿给我，我会用一些好礼来换它们。",
            "把模拟器产出的迷你时间引导石交给我，就能兑换奖励。",
        ),
    },
    ITEM_UV: {"name_50051693": ("Mini Time的指南石", "迷你时间引导石")},
}


def inner_rows(tokens, tag, width, kinds):
    a, = (i for i, t in enumerate(tokens) if t["type"] == 3 and t.get("text") == "[" + tag + "]")
    b, = (i for i, t in enumerate(tokens) if t["type"] == 3 and t.get("text") == "[/" + tag + "]")
    if a >= b or (b - a - 1) % width:
        raise ValueError("unexpected " + tag + " row width")
    rows = [tokens[i:i+width] for i in range(a+1, b, width)]
    if any([t["type"] for t in row] != kinds for row in rows):
        raise ValueError("unexpected " + tag + " token type")
    return b, rows


def npc_insert(raw, tokens):
    tail, rosters = inner_rows(tokens, "NPC", 5, [0, 6, 0, 0, 0])
    _, bounds = inner_rows(tokens, "virtual movable area", 4, [0, 0, 0, 0])
    if len(raw) != len(tokens)*5 or not any(
        a["value"]+8 <= X <= a["value"]+w["value"]-8 and b["value"]+8 <= Y <= b["value"]+h["value"]-8
        for a, b, w, h in bounds
    ):
        raise ValueError("candidate NPC is not safely inside the room walk area")
    if any(n["value"] == NPC_ID or (abs(x["value"]-X) < 76 and abs(y["value"]-Y) < 60)
           for n, _, x, y, _ in rosters):
        raise ValueError("candidate NPC exists or overlaps an existing route")
    faces = {face["value"] for _, face, _, _, _ in rosters if face.get("text") == "[right]"}
    face, = faces
    new = b"".join(struct.pack("<Bi", kind, value) for kind, value in ((0, NPC_ID), (6, face), (0, X), (0, Y), (0, 0)))
    return tail, raw[:tail*5] + new + raw[tail*5:], len(rosters)


def room_art(npc, ani):
    refs = defaultdict(set)
    for i,t in enumerate(npc):
        if t["type"] == 3 and t.get("text") in ("[small face]", "[big face]", "[popup face]", "[img]"):
            path, index = npc[i+1:i+3]
            if (path["type"], index["type"]) != (6, 0):
                raise ValueError("invalid 4165 portrait frame fields")
            refs[path["text"].lower()].add(index["value"])
    if refs != {"map/npc/npcface04.img": {38}, "interface2/popup_menu/popup_icon_npc.img": {67}}:
        raise ValueError("unexpected 4165 portrait identity")
    path, = (t["text"].lower() for t in ani if t["type"] == 6 and t.get("text", "").lower().endswith(".img"))
    indices = [(ani[i+1]["value"], ani[i+2]["value"]) for i,t in enumerate(ani) if t.get("text") == "[IMAGE EX]"]
    if path != "map/event/dfo/2020/200609_simulator/npc_nessman_holo.img" or len(indices) != 12 or any(a != 0 for a,b in indices):
        raise ValueError("unexpected 4165 NPC animation layout")
    refs[path].update(b for _,b in indices)
    return refs, len(indices)


def build(previous, out):
    previous, out = previous.resolve(strict=True), out.resolve()
    root = (ROOT / "runtime").resolve(strict=True)
    if not previous.is_relative_to(root) or not out.is_relative_to(root) or out.exists():
        raise ValueError("the prior and new build must be separate isolated paths")
    rec = read(previous)
    live, base = Path(rec["client_source"]).resolve(strict=True), (previous.parent / "Script.pvf").resolve(strict=True)
    if rec["installed"] or sha(live) != rec["source_sha256"] or sha(base) != rec["candidate_sha256"]:
        raise ValueError("base or installed PVF identity changed")
    art = rec["pass_mission_repairs"]
    rel = Path(art["pack"])
    if rel.is_absolute() or len(rel.parts) != 2 or rel.parts[0] != "ImagePacks2" or sha(previous.parent / rel) != art["pack_sha256"] or (live.parent / rel).exists():
        raise ValueError("paired pass NPK is absent, changed, or already installed")
    out.mkdir()
    env = dict(os.environ, GOCACHE=str(ROOT / "tools/gocache"), GOPATH=str(ROOT / "tools/gopath"))
    def run(exe, *args):
        subprocess.run([str(exe), *map(str,args)], cwd=ROOT / "server-us100", env=env, check=True, timeout=180)
    paths = list(dict.fromkeys([ROOM, NPC, ANI, INDEX, SHOP, NPC_UV, ITEM_UV, UI_UV, *rec["paths_changed"]]))
    with tempfile.TemporaryDirectory(prefix=".wisdom-room-", dir=out) as scratch:
        t = Path(scratch)
        lr.PVF_CACHE = t / "cache"
        fp = lr.pvf_fingerprint(base)
        source = lr.ensure_inner_pvf(base, fp)
        go = ROOT / "tools/go/bin/go.exe"
        inspect, merge = t / "pvfinspect.exe", t / "pvfmerge.exe"
        for exe in (inspect, merge):
            run(go, "build", "-o", exe, "./cmd/" + exe.stem)
        def export(src, where):
            run(inspect, "-source", src, "-files", ",".join(paths), "-tokens", "-output", where)
            rows = {x["entry"]["archive_path"]: x for x in read(where/"exports.json")}
            if set(rows) != set(paths):
                raise ValueError("incomplete whole batch readback")
            def raw(path):
                p = where / rows[path]["raw_file"]
                if sha(p) != rows[path]["raw_sha256"]:
                    raise ValueError("export changed " + path)
                return p.read_bytes()
            def tokens(path):
                return read((where / rows[path]["raw_file"]).with_suffix(".tokens.json"))
            return rows, raw, tokens
        before, raw, tok = export(source, t/"before")
        npc = tok(NPC)
        def fields(tag, n):
            i, = (i for i,t in enumerate(npc) if t["type"] == 3 and t.get("text") == tag)
            return npc[i+1:i+1+n]
        if [x.get("value") for x in fields("[int data]",2)] != [EVENT,67] or fields("[open visible event]",1)[0].get("value") != EVENT:
            raise ValueError("different original 4165 NPC activation")
        if not any(a.get("text") == "[item shop]" and b.get("value") == SHOP_ID for a,b in zip(npc,npc[1:])):
            raise ValueError("different original NPC shop binding")
        index = tok(INDEX)
        binding, = (index[i+1].get("text","").lower() for i,x in enumerate(index) if x["type"] == 0 and x["value"] == NPC_ID)
        if binding not in (NPC, NPC.removeprefix("npc/")):
            raise ValueError("missing NPC in the paired index")
        portraits, steps = room_art(npc,tok(ANI))
        images, missing, invalid, unreadable = check_frames(portraits, live.parent/"ImagePacks2")
        if missing or invalid or unreadable:
            raise ValueError(f"4165 NPC failed visual asset checks: {missing} {invalid} {unreadable}")
        old = raw(ROOM)
        tail, new, count = npc_insert(old,tok(ROOM))
        map_layer = t/"gate_seria.map"
        map_layer.write_bytes(new)
        layers = [{"path": ROOM, "source": str(map_layer), "priority": 0, "mod_id": "wisdom-native-room"}]
        for target, changes in STRINGS.items():
            parsed = decode_uv(raw(target))
            for key,(orig,rewrite) in changes.items():
                if [v for k,v in parsed if k == key] != [orig] or any(c in rewrite for c in "\r\n"):
                    raise ValueError("NPC target text source changed: " + key)
            path = t/Path(target).name
            path.write_bytes("".join(f"{k}>{v}\r\n" for k,(_,v) in changes.items()).encode("utf-8"))
            layers.append({"path": target, "source": str(path), "priority":len(layers), "mod_id":"wisdom-room-zh"})
        if ("event_GOW_simulator","智慧指南模拟器") not in decode_uv(raw(UI_UV)):
            raise ValueError("the original NPC tooltip string is missing")
        plan, inner, packed = t/"plan.json", t/"merged.inner.pvf", out/"Script.pvf"
        write(plan,{"layers":layers})
        run(merge,"-source",source,"-plan",plan,"-output",inner)
        if fp["inner"]:
            inner.rename(packed)
        else:
            rewrap_inner_to_client_pvf(inner,packed,live.parent)
        after, rr, tt = export(lr.ensure_inner_pvf(packed,lr.pvf_fingerprint(packed)),t/"after")
        delta = {p for p in paths if before[p]["raw_sha256"] != after[p]["raw_sha256"]}
        if delta != {ROOM,*STRINGS} or rr(ROOM) != new or rr(ROOM)[:tail*5]+rr(ROOM)[(tail+5)*5:] != old:
            raise ValueError("changes not confined to one inserted map row and reviewed text")
        _, new_roster = inner_rows(tt(ROOM),"NPC",5,[0,6,0,0,0])
        n, direction,x,y,flags = new_roster[-1]
        if len(new_roster) != count+1 or (n["value"],direction.get("text"),x["value"],y["value"],flags["value"]) != (NPC_ID,"[right]",X,Y,0):
            raise ValueError("new row failed semantic readback")
        for target,changes in STRINGS.items():
            verify_uv(raw(target),rr(target),{k:v for k,(_,v) in changes.items()})
    (out/rel.parent).mkdir()
    shutil.copyfile(previous.parent/rel,out/rel)
    if sha(out/rel) != art["pack_sha256"] or sha(live) != rec["source_sha256"]:
        raise ValueError("live fingerprint or paired NPK changed")
    previous_digest = rec["candidate_sha256"]
    rec.update(candidate=str(packed), candidate_sha256=sha(packed), paths_changed=list(dict.fromkeys([*rec["paths_changed"],ROOM,*STRINGS])))
    rec["wisdom_room"] = {
        "event":EVENT,"npc":NPC_ID,"shop":SHOP_ID,"room":ROOM,"position":[X,Y],
        "npc_script":NPC,"animation":ANI,"index":INDEX,"shop_script":SHOP,
        "old_npc_rows":count,"predecessor_sha256":previous_digest,"original_npc_preserved":True,
        "changed_entries":sorted(delta),"verified_entry_count":len(paths),
        "display_keys":[k for changes in STRINGS.values() for k in changes],
        "images":images,"animation_steps":steps,
        "native_visual_verified":False,
    }
    write(out/"receipt.json",rec)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--previous",type=Path,required=True)
    p.add_argument("--out",type=Path,required=True)
    a = p.parse_args()
    build(a.previous,a.out)
