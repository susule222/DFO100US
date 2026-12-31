# -*- coding: utf-8 -*-
"""Patch Guild 2019 strings and guildpromotionwindow2019chn.xui layout in Script.pvf.

Fixes:
  1. string/ui.uv.str:
     - guild_info_join          : 应用 -> 申请
     - GuildPromotionWindow_05  : 应用 -> 申请
     - GuildJoinRequestWindow07 : 应用 -> 申请
     - GuildJoinRequestWindow15 : 应用 -> 申请加入
     - guild_info_nameoverlap   : 再次检查 -> 重复确认
  2. ui/guild2019/guildpromotionwindow2019chn.xui:
     - Moves guild_rank_text_0..5 and guild_rank_icon_0..5 off-screen
       (Pos="-2000, -2000", Size="0, 0") while keeping their control IDs intact
       for C++ GetControl() lookups, eliminating the left-column overlap between
       rank points (128500 / 94200 / 68400 / 41200) and the guild book icon.

Preserves all previous Script.pvf patches (ChannelSlot4.img channel select &
1,275 localized card names) by unwrapping directly from the CURRENT live PVF.
"""
from __future__ import annotations

import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as ET

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / "atelier"), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

STR_ENTRY = "string/ui.uv.str"
XUI_ENTRY = "ui/guild2019/guildpromotionwindow2019chn.xui"
TARGET_ENTRIES = (STR_ENTRY, XUI_ENTRY)

BACKUP_DIR = ROOT / "runtime" / "guild-l10n-backup"
STAGE_DIR = ROOT / "runtime" / "guild-pvf-fix"

STR_REPLACEMENTS = {
    "guild_info_join": "申请",
    "GuildPromotionWindow_05": "申请",
    "GuildJoinRequestWindow07": "申请",
    "GuildJoinRequestWindow15": "申请加入",
    "guild_info_nameoverlap": "重复确认",
}


def _extract_entries(inner_pvf: Path, entries: tuple[str, ...], out_dir: Path) -> dict[str, Path]:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env["GOPATH"] = str(ROOT / "tools" / "gopath")
    env["GOCACHE"] = str(ROOT / "tools" / "gocache")
    env["PATH"] = str(go_bin.parent) + os.pathsep + env.get("PATH", "")
    res = subprocess.run(
        [
            str(go_bin), "run", "./cmd/pvfinspect",
            "-source", str(inner_pvf),
            "-files", ",".join(entries),
            "-output", str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors="replace",
        creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0), timeout=120,
    )
    if res.returncode != 0:
        raise RuntimeError("pvfinspect failed: " + (res.stderr or res.stdout or "")[-600:])
    found: dict[str, Path] = {}
    for idx, entry in enumerate(entries):
        cand = out_dir / f"{idx:02d}-{Path(entry).name}.bin"
        if not cand.is_file():
            raise FileNotFoundError(f"missing {entry} in PVF")
        found[entry] = cand
    return found


def patch_ui_uv_str(raw: bytes) -> tuple[bytes, dict]:
    # Detect BOM / encoding (PVF .str files are typically UTF-16LE with or without BOM)
    if raw.startswith(b"\xff\xfe"):
        enc = "utf-16-le"
        bom = True
        text = raw[2:].decode(enc)
    elif raw[:2] == b"<\x00" or (len(raw) >= 4 and raw[1] == 0 and raw[3] == 0):
        enc = "utf-16-le"
        bom = False
        text = raw.decode(enc)
    else:
        enc = "utf-8"
        bom = raw.startswith(b"\xef\xbb\xbf")
        text = raw[3:].decode(enc) if bom else raw.decode(enc)

    newline = "\r\n" if "\r\n" in text else "\n"
    lines = text.split(newline)
    changed: dict[str, dict[str, str]] = {}
    out_lines = []
    for line in lines:
        if ">" in line and not line.lstrip().startswith("//"):
            k, v = line.split(">", 1)
            ks = k.strip()
            if ks in STR_REPLACEMENTS:
                new_v = STR_REPLACEMENTS[ks]
                if v.rstrip("\x00") != new_v:
                    changed[ks] = {"before": v, "after": new_v}
                tail = "\x00" if v.endswith("\x00") else ""
                out_lines.append(f"{k}>{new_v}{tail}")
                continue
        out_lines.append(line)

    new_text = newline.join(out_lines)
    if enc == "utf-16-le":
        out = (b"\xff\xfe" if bom else b"") + new_text.encode("utf-16-le")
    else:
        out = (b"\xef\xbb\xbf" if bom else b"") + new_text.encode("utf-8")
    return out, {"encoding": enc, "bom": bom, "changed": changed}


def patch_guild_promotion_xui(raw: bytes) -> tuple[bytes, dict]:
    text = raw.decode("utf-16-le")
    target_ids = {f"guild_rank_text_{i}" for i in range(6)} | {f"guild_rank_icon_{i}" for i in range(6)}
    hidden: list[str] = []

    def repl(match: re.Match) -> str:
        full = match.group(0)
        tag = match.group(1)
        attrs = match.group(2)
        id_m = re.search(r'ID="(?:STR:)?([^"]+)"', attrs)
        if not id_m:
            return full
        cid = id_m.group(1)
        if cid not in target_ids:
            return full
        patched = attrs
        if "Pos=" in patched:
            patched = re.sub(r'Pos="VECTOR:[^"]+"', 'Pos="VECTOR:-2000, -2000"', patched)
        else:
            patched += ' Pos="VECTOR:-2000, -2000"'
        if "Size=" in patched:
            patched = re.sub(r'Size="VECTOR:[^"]+"', 'Size="VECTOR:0, 0"', patched)
        else:
            patched += ' Size="VECTOR:0, 0"'
        if "IsVisible=" in patched:
            patched = re.sub(r'IsVisible="BOOL:(?:true|false)"', 'IsVisible="BOOL:false"', patched)
        else:
            patched += ' IsVisible="BOOL:false"'
        if "IsEnable=" in patched:
            patched = re.sub(r'IsEnable="BOOL:(?:true|false)"', 'IsEnable="BOOL:false"', patched)
        else:
            patched += ' IsEnable="BOOL:false"'
        hidden.append(cid)
        suffix = " />" if full.endswith("/>") else ">"
        return f"<{tag} {patched.strip()}{suffix}"

    patched_text = re.sub(r"<(CNUIControlText|CNUIControlImage)\s+([^>]*?)(/?)>", repl, text)
    ET.fromstring(patched_text.rstrip("\x00").lstrip("\ufeff"))
    return patched_text.encode("utf-16-le"), {"hidden_ids": sorted(set(hidden))}


def main() -> None:
    if core.client_up():
        raise RuntimeError("DFO.exe is running; please close it before patching Script.pvf.")

    client_dir = core.pre.client_exe().parent
    live_pvf = client_dir / "Script.pvf"
    if not live_pvf.is_file():
        raise FileNotFoundError(f"missing {live_pvf}")

    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    bak_pvf = BACKUP_DIR / "Script.pvf.bak"
    if not bak_pvf.exists():
        shutil.copy2(live_pvf, bak_pvf)

    before_sha = core.digest(live_pvf)
    fp = lr.pvf_fingerprint(live_pvf)
    is_inner = bool(fp and fp.get("inner"))
    inner_source = live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp)
    merger = _ensure_merger_binary()

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix=".work-") as tmpdir:
        tmp = Path(tmpdir)
        ext = tmp / "ext"
        ext.mkdir()
        check_entries = TARGET_ENTRIES + ("ui/channel/selectchannelver3.xui", "string/stackable.uv.str")
        extracted = _extract_entries(inner_source, check_entries, ext)

        raw_str = extracted[STR_ENTRY].read_bytes()
        raw_xui = extracted[XUI_ENTRY].read_bytes()
        patched_str, str_stats = patch_ui_uv_str(raw_str)
        patched_xui, xui_stats = patch_guild_promotion_xui(raw_xui)

        print("STR patch stats:", json.dumps(str_stats, ensure_ascii=False))
        print("XUI patch stats:", json.dumps(xui_stats, ensure_ascii=False))

        str_out = tmp / "ui.uv.str"
        xui_out = tmp / "guildpromotionwindow2019chn.xui"
        # Write UTF-8 so pvfmerge encodes single-pass UTF-16LE cleanly (matching fix_channel_select_ui.py)
        if str_stats["encoding"] == "utf-16-le":
            s_bytes = patched_str[2:] if str_stats["bom"] else patched_str
            str_out.write_bytes(s_bytes.decode("utf-16-le").encode("utf-8"))
        else:
            str_out.write_bytes(patched_str)
        xui_out.write_bytes(patched_xui.decode("utf-16-le").encode("utf-8"))

        layers = [
            {"path": STR_ENTRY, "source": str(str_out), "mod_id": "guild-ui-fix", "priority": 0},
            {"path": XUI_ENTRY, "source": str(xui_out), "mod_id": "guild-ui-fix", "priority": 1},
        ]
        plan = tmp / "plan.json"
        plan.write_text(json.dumps({"layers": layers}, ensure_ascii=False), encoding="utf-8")
        merged_inner = tmp / "merged.inner.pvf"

        env = dict(os.environ)
        env["GOGC"] = "10"
        res = subprocess.run(
            [str(merger), "-source", str(inner_source), "-plan", str(plan), "-output", str(merged_inner)],
            cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors="replace",
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0), timeout=600,
        )
        if res.returncode != 0:
            raise RuntimeError("pvfmerge failed: " + (res.stderr or res.stdout or "")[-800:])
        print("pvfmerge:", (res.stdout or "").strip().splitlines()[-1])

        # Read-back verification (targets + non-regression checks)
        ver = tmp / "verify"
        ver.mkdir()
        verified = _extract_entries(merged_inner, check_entries, ver)

        v_str_raw = verified[STR_ENTRY].read_bytes()
        if v_str_raw[:2] == b"\xff\xfe":
            v_str_txt = v_str_raw[2:].decode("utf-16-le")
        elif len(v_str_raw) >= 4 and v_str_raw[1] == 0 and v_str_raw[3] == 0:
            v_str_txt = v_str_raw.decode("utf-16-le")
        else:
            v_str_txt = v_str_raw.decode("utf-8", "replace")
        kv = {}
        for line in v_str_txt.splitlines():
            if ">" in line and not line.lstrip().startswith("//"):
                k, v = line.split(">", 1)
                kv[k.strip()] = v.rstrip("\x00")
        for k, want in STR_REPLACEMENTS.items():
            got = kv.get(k)
            assert got == want, f"STR verify mismatch {k}: got={got!r} want={want!r}"
        print("STR read-back VERIFIED PASS:", {k: kv[k] for k in STR_REPLACEMENTS})

        v_xui_raw = verified[XUI_ENTRY].read_bytes()
        assert v_xui_raw.startswith(b"<\x00?\x00x\x00m\x00l\x00"), f"XUI encoding bad: {v_xui_raw[:16].hex()}"
        v_xui_txt = v_xui_raw.decode("utf-16-le").rstrip("\x00").lstrip("\ufeff")
        ET.fromstring(v_xui_txt)
        for i in range(6):
            for pref in ("guild_rank_text_", "guild_rank_icon_"):
                cid = f"{pref}{i}"
                m = re.search(rf'ID="STR:{cid}"[^>]*Pos="VECTOR:([^"]+)"', v_xui_txt)
                assert m and m.group(1) == "-2000, -2000", f"{cid} not off-screen: {m.group(0) if m else None}"
        print("XUI read-back VERIFIED PASS: all 12 rank_text/rank_icon controls off-screen & valid XML")

        # Regression checks: ChannelSlot4.img & card name_10336289
        v_ch = verified["ui/channel/selectchannelver3.xui"].read_bytes().decode("utf-16-le", "replace")
        cs4_cnt = len(re.findall(r"ChannelSlot4\.img", v_ch, re.I))
        assert cs4_cnt >= 50, f"ChannelSlot4 regression: count={cs4_cnt}"
        v_eq = verified["string/stackable.uv.str"].read_bytes()
        v_eq_txt = v_eq.decode("utf-16-le", "replace") if (len(v_eq) >= 4 and v_eq[1] == 0) else v_eq.decode("utf-8", "replace")
        assert "name_10336289>破坏之狂龙赫斯卡片" in v_eq_txt, "Card name_10336289 regression!"
        print(f"Regression checks PASS: ChannelSlot4={cs4_cnt}, name_10336289=破坏之狂龙赫斯卡片")

        staged_pvf = STAGE_DIR / "Script.pvf"
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    core.file_copy(staged_pvf, live_pvf)
    assert core.digest(live_pvf) == after_sha, "installed Script.pvf SHA mismatch"
    staged_pvf.unlink(missing_ok=True)
    print(f"INSTALLED Script.pvf: {before_sha[:16]} -> {after_sha[:16]}")


if __name__ == "__main__":
    main()
