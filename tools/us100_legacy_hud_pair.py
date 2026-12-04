"""Restore 617's missing native HUD row in a new combined client candidate."""

import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

from fix_event_detail_ui import render_evt_script
from us100_halloween_assets import ROOT, lr, rewrap_inner_to_client_pvf
from us100_halloween_ui_cn import decode_uv
from us100_legacy_activity_ui_audit import frame_summary, sha
from us100_legacy_batch_preview import read, put
from us100_ui_atlas import index, member

EVN = "ui/event/informationbuttoninfo.evn"
UV = "string/event.uv.str"
TIP = "lob_reward_mail_title_00"
PACK = "sprite_interface2_hud_information_button.NPK"
IMG = "sprite/interface2/hud/information_button/information_button.img"
CLIENT = Path("D:/DNF/client/100US/DFO")


def one_cell(block, tag):
    values = [block[i+1] for i, row in enumerate(block[:-1]) if row.get("text") == tag and row["type"] == 3]
    if len(values) != 1:
        raise ValueError(f"unknown HUD field: {tag}")
    return values[0]


def rows(cells):
    blocks = []
    start = None
    for i, c in enumerate(cells):
        if c["type"] != 3:
            continue
        if c.get("text") == "[info]":
            if start is not None:
                raise ValueError("nested HUD entry")
            start = i
        elif c.get("text") == "[/info]":
            if start is None:
                raise ValueError("orphan HUD closing tag")
            blocks.append((start, i+1, cells[start:i+1]))
            start = None
    if start is not None:
        raise ValueError("unclosed HUD block")
    return blocks


def prepare(cells):
    donor = None
    for i, _, b in rows(cells):
        id = one_cell(b, "[id]")["value"]
        if id == 251 or any(c.get("text") == "[event]" and b[j+1].get("value") == 617 for j,c in enumerate(b[:-1])):
            raise ValueError("original 617 row already exists; don't duplicate it")
        for j,c in enumerate(b[:-1]):
            if c.get("text") == "[imageStartIndex]" and 824 <= b[j+1]["value"] <= 828:
                raise ValueError("617 candidate frames are already used by another HUD button")
        if id == 253:
            if donor is not None or one_cell(b, "[event]")["value"] != 618 or one_cell(b, "[imageStartIndex]")["value"] != 829 or (
                    one_cell(b, "[link popupwindow type]").get("text") != "lucky game event window"):
                raise ValueError("source Lotus HUD row differs")
            donor = (i, b)
    if donor is None:
        raise ValueError("missing source 618 HUD row")
    i, original = donor
    add = [dict(x) for x in original]
    for tag, v in (("[id]", 251), ("[event]", 617), ("[imageStartIndex]", 826)):
        one_cell(add, tag)["value"] = v
    one_cell(add, "[link popupwindow type]")["text"] = "legend of bits window"
    # V224's native HUD already accepts the usual 'enable' tooltip and UV keys.
    n = 1 + next(j for j,c in enumerate(add) if c.get("text") == "[group]")
    add[n-1:n-1] = [dict(type=3,text="[tooltip]"), dict(type=6,text="enable"), dict(type=8,reference=f"<23::{TIP}>")]
    return i, add


def semantic(cells):
    return [(c["type"], c.get("text") if c["type"] in (3,6) else c.get("reference") if c["type"] == 8
             else c.get("number") if c["type"] == 1 else c["value"]) for c in cells]


def build(previous, out, evidence):
    staging = (ROOT / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists():
        raise ValueError("can only write a new workspace candidate")
    rc = read(previous)
    old_pvf = previous.parent / "Script.pvf"
    if rc["installed"] or sha(old_pvf) != rc["candidate_sha256"] or rc["candidate_sha256"] != "90b6e5a033ef40901ce29fbefb7389d63d8b4d264a58ae5d5db1b10d62bfba39":
        raise ValueError("incorrect r63 client baseline")
    hud = CLIENT / "ImagePacks2" / PACK
    owners = [p.name for p in hud.parent.glob("*.NPK") if IMG in index(p)]
    probe = frame_summary(member(hud, IMG), set(range(826, 832)))
    if owners != [PACK] or any(probe[k] for k in ("out_of_range", "transparent", "invalid")):
        raise ValueError("original HUD states are not uniquely available")
    assets = [EVN, UV, "list/event.lst"]
    assets += [a["entry"]["archive_path"] for a in read(evidence / "raw/exports.json")]
    if len(assets) != 118 or len(set(assets)) != len(assets):
        raise ValueError("incomplete regression asset inventory")
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".hud-pair-", dir=out) as tmp:
        t = Path(tmp)
        lr.PVF_CACHE = t / "cache"
        env = dict(os.environ, GOCACHE=str(ROOT / "tools/gocache"), GOPATH=str(ROOT / "tools/gopath"))

        def extract(path, dest):
            inner = lr.ensure_inner_pvf(path, lr.pvf_fingerprint(path))
            subprocess.run([str(evidence/"pvfinspect.exe"), "-source", str(inner), "-files", ",".join(assets),
                            "-output", str(dest), "-tokens"], check=True, timeout=180, capture_output=True)
            rs = {x["entry"]["archive_path"]: x for x in read(dest/"exports.json")}
            if set(rs) != set(assets) or any(sha(dest/x["raw_file"]) != x["raw_sha256"] for x in rs.values()):
                raise ValueError("wrong source readback")
            return inner, rs

        before, after = t / "before", t / "after"
        inner, a = extract(old_pvf, before)
        evn = before / a[EVN]["raw_file"]
        old = read(evn.with_suffix(".tokens.json"))
        if [s for k,s in decode_uv((before/a[UV]["raw_file"]).read_bytes()) if k == TIP] != ["像素勇士传说"]:
            raise ValueError("existing Chinese tooltip missing")
        i, add = prepare(old)
        layer = t / "informationbuttoninfo.evn"
        layer.write_text(render_evt_script(old[:i] + add + old[i:]), encoding="utf-8")
        plan, merger, packed = t/"plan.json", t/"pvfmerge.exe", t/"merged.inner.pvf"
        put(plan, {"layers": [{"path": EVN, "source": str(layer), "mod_id": "native-617-hud", "priority": 0}]})
        for cmd in ([ROOT/"tools/go/bin/go.exe", "build", "-o", merger, "./cmd/pvfmerge"],
                    [merger, "-source", inner, "-plan", plan, "-output", packed]):
            subprocess.run([str(s) for s in cmd], cwd=ROOT/"server-us100", env=env, check=True, timeout=240)
        pvf = out / "Script.pvf"
        if lr.pvf_fingerprint(old_pvf)["inner"]:
            packed.rename(pvf)
        else:
            rewrap_inner_to_client_pvf(packed, pvf, CLIENT)
        _, b = extract(pvf, after)
        final = read((after/b[EVN]["raw_file"]).with_suffix(".tokens.json"))
        if [p for p in assets if a[p]["raw_sha256"] != b[p]["raw_sha256"]] != [EVN] or semantic(final) != semantic(old[:i]+add+old[i:]):
            raise ValueError("new HUD changes other UI rows or static assets")
        (out/"native-hud.evn").write_bytes((after/b[EVN]["raw_file"]).read_bytes())
    for relative in ("dstr.dat", "ImagePacks2", "atlas-receipt.json"):
        if (previous.parent/relative).is_dir():
            shutil.copytree(previous.parent/relative, out/relative)
        else:
            shutil.copyfile(previous.parent/relative, out/relative)
    rc.update(candidate=str(pvf), candidate_sha256=sha(pvf), paired_pvf_predecessor=sha(old_pvf))
    rc["paths_changed"] = sorted(set(rc["paths_changed"]) | {EVN})
    rc["pixel_native_hud"] = {"entry": EVN, "sha256": sha(out/"native-hud.evn"), "button": 251, "event": 617,
        "popup": "legend of bits window", "icon_frames": [826,827,828], "stock_icon_pack_sha256": sha(hud),
        "tooltip": TIP, "existing_hud_rows_preserved": True, "lotus_button": 253, "lotus_icon_frames": [829,830,831]}
    put(out/"receipt.json", rc)


if __name__ == "__main__":
    arg = argparse.ArgumentParser(description=__doc__)
    for key in ("previous", "out", "evidence"):
        arg.add_argument("--"+key, type=Path, required=True)
    a = arg.parse_args()
    build(a.previous.resolve(), a.out.resolve(), a.evidence.resolve())
