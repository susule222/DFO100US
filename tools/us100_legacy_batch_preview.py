"""Prepare an unstarted historical 4165 profile for the one combined client.

Re-extract asset bytes before rebinding the old ticket record to a newer PVF.
Only writes inside a fresh workspace staging directory, never the client.
"""

import argparse
from datetime import datetime, timedelta, timezone
import json
from pathlib import Path
import subprocess
import tempfile

from us100_halloween_assets import lr
from us100_legacy_activity_ui_audit import sha

PIXEL = "live/event/kor/2021/1021_legendofbits/evt/"
PIXEL_TOWN = {
    "List": ("clientscriptlist.evt", "00bd5ecb3914c7a95faf685eb37710e4c4c9ae25f14456d4b8037b919075cef2"),
    "Environment": ("environment.evt", "a23c91c2b9298d34ea98d0b58232e8878f1aa709ee8f389228c1665d99c6db95"),
    "Characters": ("character.evt", "ec2ce9a5c0b89ea2ce66ddf90bdea09e86b13e8b35eeca1eae12a9701af107e5"),
    "Avatar": ("character/male_01.evt", "6354312567e1c6b87e245805bdef786b5df5d0f46d543be3910a12ab78fa3c57"),
    "Map": ("map.evt", "977eb5211ad2d06010dae5b06545b4dc64ada5f31aabe73f15e2d1ebc96baff5"),
    "Areas": ("area.evt", "de6f76d5e3856ba9b7624cafa43954930a170eaba6f75bcc6a58daa615a2a642"),
    "Town": ("area/1000.evt", "fa45bfa8c971db87dd623c6a44ced624652a02629fed2cbea5d3397dc6fe6447"),
}
PIXEL_START = {
    "Event": ("legendofbitsevent.evt", "7b1d3bf838270fe617791c8ba01f8b7936a4aaa631ee4a7a5cc956365326fdd6"),
    "Index": ("item.evt", "9b34189beeb7b1b939c965bbebadd4e920f311844f88478a09fe23f23684f067"),
    "Starter": ("item/equipment/weapon_01.evt", "0f0b7c53734809720fb349469213510b11a68ef96f69c615109896a29e6e8723"),
    "Medicine": ("item/consume/testconsume.evt", "6b82d6d5d9fe2bad3a5e74e17b7705d64dbdf57aa6dbe411c1c90989a2ad9499"),
}


def read(path):
    return json.loads(path.read_text(encoding="utf-8-sig"))


def put(path, data):
    with path.open("x", encoding="utf-8") as handle:
        json.dump(data, handle, ensure_ascii=False, indent=2)
        handle.write("\n")


def prepare(r63, old_profile, asset_evidence, inspect, out):
    staging = (Path(__file__).resolve().parent.parent / "runtime/legacy-events-batch-20261130").resolve()
    if not out.is_relative_to(staging) or out.exists():
        raise ValueError("choose a fresh staging folder")
    profile = read(old_profile)
    archive_receipt = read(r63)
    art = read(r63.parent / "atlas-receipt.json")
    audit = read(r63.parent / "xui-audit.json")
    obs = read(asset_evidence)
    pvf = r63.parent / "Script.pvf"
    expected = archive_receipt["candidate_sha256"]
    old_rcp = (old_profile.parent / profile["client_receipt"]).resolve()
    ticket = read(old_profile.parent / profile["ticket_evidence"])
    ticket_path = "stackable/50051001/50051694.stk"
    if (profile["kind"] != "us100-wisdom-isolated-v1" or not profile.get("historical_entry_evidence")
            or archive_receipt["installed"] or archive_receipt["all_eight_native_complete"]
            or obs["paired_pvf_sha256"] != read(old_rcp)["candidate_sha256"]
            or obs["paired_pvf_sha256"] != ticket["client_sha256"] or ticket["script"]["path"] != ticket_path
            or sha(pvf) != expected or expected != audit["client_sha256"]
            or audit["status"] != "static_only" or audit["missing_in_readable_packs"]):
        raise ValueError("invalid uninstalled combined client setup")
    pack = archive_receipt["pass_mission_repairs"]["pack"]
    summer = "ImagePacks2/sprite_interface2_event_210722_summer.NPK"
    files = {"Script.pvf": expected, "dstr.dat": "873bfada9fef650327031079b9a5d95926ad735b6eceb3e6290b5a93f810efcd",
             pack: archive_receipt["pass_mission_repairs"]["pack_sha256"], summer: art["candidate_sha256"]}
    for rel, digest in files.items():
        if sha(r63.parent / rel) != digest:
            raise ValueError(f"combined client artifact mismatch: {rel}")
    paths = dict(obs["source_entry_raw_sha256"])
    paths[ticket_path] = ticket["script"]["sha256"]
    paths.update({PIXEL+rel: digest for rel, digest in (*PIXEL_TOWN.values(), *PIXEL_START.values())})
    out.mkdir()
    with tempfile.TemporaryDirectory(prefix=".legacy-preview-", dir=out) as temp:
        lr.PVF_CACHE = Path(temp) / "cache"
        inner = lr.ensure_inner_pvf(pvf, lr.pvf_fingerprint(pvf))
        export = out / "pvf-readback"
        subprocess.run([str(inspect), "-source", str(inner), "-files", ",".join(paths), "-output", str(export), "-tokens"],
                       check=True, timeout=180, capture_output=True)
        rows = {x["entry"]["archive_path"]: x for x in read(export / "exports.json")}
        if set(paths) != set(rows):
            raise ValueError("incomplete combined source readback")
        for path, want in paths.items():
            if sha(export / rows[path]["raw_file"]) != want or rows[path]["raw_sha256"] != want:
                raise ValueError(f"different game asset, cannot rebind old receipt: {path}")
        actual_ticket = read((export / rows[ticket_path]["raw_file"]).with_suffix(".tokens.json"))
        if actual_ticket != ticket["script"]["cells"]:
            raise ValueError("4165 ticket semantics changed")
        def pixel_record(entry):
            rel, digest = entry
            path = PIXEL + rel
            row = rows[path]
            tokens = read((export / row["raw_file"]).with_suffix(".tokens.json"))
            return dict(path=path, sha256=digest, cells=tokens)

        rules = read((old_profile.parent / profile["source_bundle"]) / "source-rules.json")
        put(out / "pixel-open-proof.json", dict(Client=expected, Source=rules["source"]["checksum"],
            Town={key: pixel_record(entry) for key, entry in PIXEL_TOWN.items()},
            **{key: pixel_record(entry) for key, entry in PIXEL_START.items()}))
    ticket["client_sha256"] = expected
    put(out / "wisdom-tickets-source-combined.json", ticket)
    for key in ("source_bundle", "exchange_evidence", "historical_entry_evidence"):
        profile[key] = str((old_profile.parent / profile[key]).resolve(strict=True))
    zone = timezone(timedelta(hours=8))
    start, end = (datetime.fromisoformat(archive_receipt[k]).replace(tzinfo=zone) for k in ("starts", "ends"))
    period = archive_receipt["spacetime_dialogue"]["period"]
    if period["starts"] != archive_receipt["starts"] or period["ends"] != archive_receipt["ends"]:
        raise ValueError("513 and 651 are not packaged for the same window")

    def window(a, b):
        return {"enabled": True, "starts_at": a.isoformat(), "ends_at": b.isoformat()}

    summer_window = window(start, start+timedelta(days=35))
    if summer_period := archive_receipt.get("summer_attendance_period"):
        a, b = (datetime.fromisoformat(summer_period[k]) for k in ("starts_at", "ends_at"))
        if (summer_period["client_sha256"] != expected or a.utcoffset() is None or a.utcoffset() != b.utcoffset() or
                a.strftime("%Y-%m-%d %H:%M:%S") != summer_period["native_starts"] or
                b.strftime("%Y-%m-%d %H:%M:%S") != summer_period["native_ends"] or not timedelta(0) < b-a <= timedelta(days=120)):
            raise ValueError("612 timetable is not paired to the staged PVF and its native dates")
        summer_window = window(a, b)
    profile.update(client_receipt=str(r63), combined_client_files=files, ticket_evidence="wisdom-tickets-source-combined.json",
                   pixel_open_proof="pixel-open-proof.json", window=window(start, end))
    put(out / "wisdom-combined-profile.json", profile)
    put(out / "batch-schedule.json", dict(kind="us100-legacy-batch-schedule-v1", halloween_forest=window(start, end),
        spacetime=window(start, end), lotus=window(start, end), summer_attendance=summer_window,
        welcome_mining=True))
    put(out / "pair-readback.json", dict(old_pvf_sha256=obs["paired_pvf_sha256"], combined_pvf_sha256=expected,
        source_raw_entries=paths, ticket_tokens_identical=True, profiles_generated=True, installed=False, started=False))


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    params = ("combined-receipt", "old-wisdom-profile", "asset-evidence", "inspect", "out")
    for arg in params:
        p.add_argument("--" + arg, type=Path, required=True)
    a = p.parse_args()
    prepare(*(getattr(a, name.replace("-", "_")).resolve() for name in params))
