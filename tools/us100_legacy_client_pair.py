"""Assemble the audited V224 activity PVF/NPK/DSTR pair without installing it."""
import argparse
import hashlib
import json
from pathlib import Path

from fontTools.ttLib import TTFont

from us100_dstr_ui import EXE, key_pair, pack, unpack
from us100_full_dstr import ESCAPES, PRINTF
from us100_quest_strings import ROW


STOCK_PVF = "84b72ee42c27cb5cd20a9f576e1d4714eb4861affa830cda69ba5aa8a296f1de"
STOCK_DSTR = "39efa9db827a2901791f12d5369e0f33be5041214191b354160d5e1804230752"
HISTORIC_ZH = "873bfada9fef650327031079b9a5d95926ad735b6eceb3e6290b5a93f810efcd"
CANDIDATE_PVF = "3e9ee52325b065a1117e289b73ea22046effe9bd573209b411c03557a2a81550"
CANDIDATE_NPK = "53a9032f5fae3faedc00223818bb57d2d57b88fc0e78be2cc1b7ef8bcee52e78"
MISSION_IMG = "interface2/ui/aradpass/us100_legacy516_mission_row.img"
MISSION_NPK = "sprite_interface2_ui_aradpass_us100_legacy516_mission_row.NPK"
LABELS = ("44253", "46001", "100087311", "100087312")


def digest(data):
    return hashlib.sha256(data).hexdigest()


def verified(path, expected):
    data = path.read_bytes()
    if digest(data) != expected:
        raise ValueError(f"unexpected file identity: {path}")
    return data


def label_controls(s):
    return PRINTF.findall(s), ESCAPES.findall(s)


def visible_chars(rows):
    return {ord(c) for _, text in rows for c in text if c.isprintable() and ord(c) > 127}


def assemble(client, original, archive, audit, out):
    # Only write a fresh candidate directory in the existing workspace.
    staging = Path(__file__).resolve().parent.parent / "runtime" / "legacy-events-batch-20261130"
    if not out.is_relative_to(staging.resolve()) or out.exists() or out.is_relative_to(client):
        raise ValueError("choose a fresh workspace candidate directory")
    proof = json.loads(audit.read_text(encoding="utf-8"))
    images = proof["images"]
    donor = images[MISSION_IMG]
    if (proof["status"] != "static_only" or proof["client_sha256"] != CANDIDATE_PVF
            or sum(proof["xuis"].values()) != 115 or len(images) != 53 or proof["missing_in_readable_packs"]
            or proof["paired_candidate_npks"].get(MISSION_NPK) != CANDIDATE_NPK
            or donor["frames"] != [0, 1] or donor["new_frames"] != [0, 1]
            or len(donor["owners"]) != 1 or donor["owners"][0]["invalid"] or donor["owners"][0]["transparent"]):
        raise ValueError("XUI evidence does not match the approved atlas and pass fallbacks")
    keys = key_pair(client / "DFO.exe")
    verified(client / "Script.pvf", STOCK_PVF)
    stock = verified(client / "dstr.dat", STOCK_DSTR)
    localized = verified(archive, HISTORIC_ZH)
    pvf = verified(original / "Script.pvf", CANDIDATE_PVF)
    npk = verified(original / "ImagePacks2" / MISSION_NPK, CANDIDATE_NPK)
    raws = [unpack(d, keys) for d in (stock, localized)]
    baseline, chinese = [ROW.findall(d.decode("utf-8")) for d in raws]
    ids = [k for k, _ in baseline]
    if (len(ids) != 26296 or len(set(ids)) != len(ids) or ids != [k for k, _ in chinese]
            or raws[0].count(b"\r\n") != raws[1].count(b"\r\n")
            or raws[0].count(b"\n") != raws[1].count(b"\n")
            or any(label_controls(a) != label_controls(b) for (_, a), (_, b) in zip(baseline, chinese))
            or pack(raws[1], keys) != localized):
        raise ValueError("DSTR ID order, controls, records, or exact round-trip differ")
    source, translated = dict(baseline), dict(chinese)
    before, after = visible_chars(baseline), visible_chars(chinese)
    han = {c for c in after if 0x3400 <= c <= 0x9fff}
    native = {ord(c) for k in LABELS for c in translated[k] if c.isprintable()}
    fonts = {}
    for name in ("calibri.ttf", "tahoma.ttf"):
        f = client / "Fonts" / name
        font = TTFont(f, lazy=True)
        try:
            cmap = set(font.getBestCmap())
        finally:
            font.close()
        if han - cmap or native - cmap or (after - before) - cmap:
            raise ValueError(f"new missing candidate glyphs: {name}")
        fonts[name] = {"sha256": digest(f.read_bytes()), "missing_han": 0,
                       "missing_new_chars": 0, "unsupported_stock": len(before - cmap),
                       "unsupported_candidate": len(after - cmap)}
    if (verified(client / "dstr.dat", STOCK_DSTR) != stock
            or digest((client / "DFO.exe").read_bytes()) != EXE
            or digest((client / "Script.pvf").read_bytes()) != STOCK_PVF):
        raise ValueError("client identity drifted while auditing")

    out.mkdir()
    (out / "ImagePacks2").mkdir()
    files = {"Script.pvf": (pvf, CANDIDATE_PVF), "dstr.dat": (localized, HISTORIC_ZH),
             "ImagePacks2/" + MISSION_NPK: (npk, CANDIDATE_NPK)}
    for name, (data, sha) in files.items():
        with (out / name).open("xb") as file:
            file.write(data)
        verified(out / name, sha)
    manifest = {
        "status": "offline_candidate_only", "installed": False, "rendering_verified": False,
        "candidate_sha256_by_file": {name: sha for name, (_, sha) in files.items()},
        "required_live_exe_sha256": EXE, "observed_stock_pvf_sha256": STOCK_PVF,
        "observed_live_dstr_sha256": STOCK_DSTR, "historical_zh_dstr": str(archive),
        "historical_zh_text_rows_different_from_stock": sum(source[k] != translated[k] for k in ids),
        "same_ids": len(ids), "same_printf_and_escape_signatures": len(ids),
        "han_codepoints": len(han), "font_cmap_static_only": fonts,
        "native_label_sample": {k: {"live": source[k], "candidate": translated[k]} for k in LABELS},
        "pass_fallback_frames": {"44": 0, "45": 1}, "xui_audit": str(audit),
    }
    with (out / "receipt.json").open("x", encoding="utf-8") as file:
        json.dump(manifest, file, indent=2, ensure_ascii=False)
        file.write("\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for argument in ("client", "original", "archive", "audit", "out"):
        parser.add_argument("--" + argument, type=Path, required=True)
    args = parser.parse_args()
    assemble(*[getattr(args, a).resolve() for a in ("client", "original", "archive", "audit", "out")])
