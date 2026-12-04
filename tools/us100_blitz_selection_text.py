"""Fix three visible lines in the isolated 2022 Blitz selection popup only."""
from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

from us100_blitz_pass_text import SCOPE, VIEWS
from us100_halloween_assets import ROOT, lr, rewrap_inner_to_client_pvf
from us100_halloween_ui_cn import decode_uv, native_xml, verify_uv, xy
from us100_legacy_activity_ui_audit import sha, xui_deps
from us100_wisdom_quest_display import read, write


UV = "string/ui.uv.str"
POPUP = SCOPE + "ui/selectpasscharconfirm.xui"
ALTERNATE = "live/event/kor/2021/0708_newcharacterpass/ui/setpasscharconfirmevent.xui"
STOCK = "325d87cb54d86b0a663a92d679df89b9c434062422c918ce93e02341ac70da82"
REVIEWED = {
    "NewCharPass_PassCharSel02": ("us100_blitz_select_limit", "每个账号限选一名通行证角色。"),
    "aradpass_sel_passchar_msg3": ("us100_blitz_select_prompt", "确定前往角色选择界面？"),
    "NewCharPassVer2_PassCharSel01": ("us100_blitz_select_heading", "%s通行证选角"),
}


def link(key):
    return f"STR:<20::{key}>"


def patch_popup(raw):
    if hashlib.sha256(raw).hexdigest() != STOCK:
        raise ValueError("different 2022 Blitz selection XUI")
    _, root = native_xml(raw)
    nodes = list(root.iter("CNUIControlText"))
    result = raw
    slots = []
    for old, (new, text) in REVIEWED.items():
        hits = [node for node in nodes if node.get("string") == link(old)]
        if len(hits) != 1:
            raise ValueError(f"missing or ambiguous native text slot: {old}")
        node = hits[0]
        x, y = xy(node.attrib["Pos"])
        width, height = xy(node.attrib["Size"])
        cap = int(node.attrib["stringLenth"].removeprefix("NUM:"))
        # Keep the authored controls and their dimensions unchanged. All
        # three replacements fit in one line, with 10 glyphs reserved for
        # the existing pass-name printf substitution.
        estimate = 16 * len(text.replace("%s", "合" * 10)) + 8
        if height < 12 or estimate > min(width, cap) or not re.fullmatch(r"(?:%s)?[\u3400-\u9fff。？]+", text):
            raise ValueError(f"one-line fit not established for {new}")
        before = f'string="STR:&lt;20::{old}&gt;"'.encode("utf-16-le")
        after = f'string="STR:&lt;20::{new}&gt;"'.encode("utf-16-le")
        if result.count(before) != 1 or after in result:
            raise ValueError(f"non-exact native XML replacement for {new}")
        result = result.replace(before, after, 1)
        slots.append({"key": new, "x": x, "y": y, "width_px": min(width, cap), "estimated_width_px": estimate})
    button_y = min(xy(node.attrib["Pos"])[1] for node in root.iter("CNButton"))
    ys = sorted(slot["y"] for slot in slots) + [button_y]
    if any(b - a < 12 for a, b in zip(ys, ys[1:])):
        raise ValueError("one-line confirmation slots overlap")
    native_xml(result)
    if xui_deps(POPUP, raw) != xui_deps(POPUP, result):
        raise ValueError("popup art references changed")
    return result, slots


def build(prior, output):
    prior, output = prior.resolve(strict=True), output.resolve()
    workspace = (ROOT / "runtime").resolve()
    if not prior.is_relative_to(workspace) or not output.is_relative_to(workspace) or output.exists():
        raise ValueError("source and new destination must be isolated runtime artifacts")
    r = read(prior)
    live = Path(r["client_source"]).resolve(strict=True)
    candidate = prior.parent / "Script.pvf"
    if r["installed"] or sha(live) != r["source_sha256"] or sha(candidate) != r["candidate_sha256"]:
        raise ValueError("live or candidate identity changed")
    paired = Path(r["pass_mission_repairs"]["pack"])
    if paired.is_absolute() or len(paired.parts) != 2 or paired.parts[0] != "ImagePacks2" or paired.name == "..":
        raise ValueError("invalid companion NPK path")
    paired_sha = r["pass_mission_repairs"]["pack_sha256"]
    if sha(prior.parent / paired) != paired_sha or (live.parent / paired).exists():
        raise ValueError("companion NPK identity/install state changed")
    output.mkdir()
    env = dict(os.environ, GOCACHE=str(ROOT / "tools/gocache"), GOPATH=str(ROOT / "tools/gopath"))

    def run(exe, *args):
        subprocess.run([str(exe), *map(str, args)], cwd=ROOT / "server-us100", env=env, check=True, timeout=180)

    with tempfile.TemporaryDirectory(prefix=".blitz-confirm-", dir=output) as tmp:
        w = Path(tmp)
        lr.PVF_CACHE = w / "cache"
        source = lr.ensure_inner_pvf(candidate, lr.pvf_fingerprint(candidate))
        go = ROOT / "tools/go/bin/go.exe"
        inspect, merge = w / "pvfinspect.exe", w / "pvfmerge.exe"
        for exe in (inspect, merge):
            run(go, "build", "-o", exe, "./cmd/" + exe.stem)
        paths = [UV, POPUP, *sorted((set(r["paths_changed"]) | set(VIEWS) | {ALTERNATE}) - {UV, POPUP})]

        def extract(inner, key):
            d = w / key
            run(inspect, "-source", inner, "-output", d, "-files", ",".join(paths))
            meta = {e["entry"]["archive_path"]: e for e in read(d / "exports.json")}
            if set(meta) != set(paths):
                raise ValueError("incomplete Blitz popup readback")
            return {name: (d / e["raw_file"]).read_bytes() for name, e in meta.items()}

        before = extract(source, "before")
        translations = {new: text for new, text in REVIEWED.values()}
        rows = decode_uv(before[UV])
        counts = Counter(k for k, _ in rows)
        if any(counts[old] != 1 for old in REVIEWED) or any(counts[k] for k in translations):
            raise ValueError("changed shared source key or collision with scoped key")
        old = dict(rows)
        for key, (_, line) in REVIEWED.items():
            if re.findall(r"%[a-zA-Z]", old[key]) != re.findall(r"%[a-zA-Z]", line):
                raise ValueError(f"substitution mismatch for {key}")
        patched, slots = patch_popup(before[POPUP])
        table, xui, plan, inner = w / "labels.uv.str", w / "popup.xui", w / "plan.json", w / "merged.inner.pvf"
        table.write_bytes("".join(f"{k}>{v}\r\n" for k, v in translations.items()).encode("utf-8"))
        xui.write_bytes(patched)
        write(plan, {"layers": [{"path": path, "source": str(file), "mod_id": "blitz-select-cn", "priority": i}
                                for i, (path, file) in enumerate(((UV, table), (POPUP, xui)))]})
        run(merge, "-source", source, "-plan", plan, "-output", inner)
        final, staged = output / "Script.pvf", w / "Script.pvf"
        if lr.pvf_fingerprint(candidate)["inner"]:
            inner.rename(staged)
        else:
            rewrap_inner_to_client_pvf(inner, staged, live.parent)
        after = extract(lr.ensure_inner_pvf(staged, lr.pvf_fingerprint(staged)), "after")
        verify_uv(before[UV], after[UV], translations)
        # Archive storage uses DWORD padding. Only extra terminal NUL bytes
        # introduced by this alignment may differ from the patched XUI.
        if after[POPUP] != patched + bytes((-len(patched)) % 4) or {k for k in before if before[k] != after[k]} != {UV, POPUP}:
            raise ValueError("an unrelated archived entry changed")
        native_xml(after[POPUP])
        staged.rename(final)
    (output / paired.parent).mkdir()
    shutil.copyfile(prior.parent / paired, output / paired)
    if sha(output / paired) != paired_sha or sha(live) != r["source_sha256"] or (live.parent / paired).exists():
        raise ValueError("live or 44/45 companion identity changed during build")
    evidence = {
        "xui": POPUP, "stock_sha256": STOCK, "candidate_sha256": hashlib.sha256(after[POPUP]).hexdigest(),
        "old_shared_uv_unchanged": sorted(REVIEWED), "new_uv": translations,
        "one_line_budget": slots, "images_unchanged": True, "preserved_other_entries": len(before) - 2,
        "alternate_2021_popup_unchanged": True, "visual_verified": False,
    }
    r.update(candidate=str(final), candidate_sha256=sha(final), blitz_selection_display=evidence,
             paths_changed=list(dict.fromkeys([*r["paths_changed"], UV, POPUP])))
    write(output / "receipt.json", r)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--previous", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    args = p.parse_args()
    build(args.previous, args.out)
