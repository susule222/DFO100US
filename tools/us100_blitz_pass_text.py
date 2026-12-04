"""Carry the isolated batch forward; correct three mislabeled Blitz Pass strings."""
import argparse
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

from us100_halloween_assets import ROOT, lr, rewrap_inner_to_client_pvf
from us100_halloween_ui_cn import decode_uv, verify_uv
from us100_legacy_activity_ui_audit import sha
from us100_wisdom_quest_display import read, write

UV = "string/event.uv.str"
SCOPE = "live/event/kor/2022/0113_newcharacterpass/"
VIEWS = (SCOPE + "newcharacterpassevent.evt", *(SCOPE + "ui/" + name for name in
         ("main.xui", "passcharreward.xui", "setpasscharconfirm.xui", "selectpasscharconfirm.xui")))
LABELS = {
    "NewChrPass_lettertitle_000": ("刃影通行券奖励", "合金战士通行证奖励"),
    "NewChrPass_lettermsg_000": ("刃影通行券奖励已送达， 请注意查收！！", "合金战士通行证奖励已送达，请查收。"),
    "NewChrPass_MissionTitle_S001": (r"选择\nBlitz Pass角色", r"选择\n合金战士通行证角色"),
}


def build(prior, dst):
    prior, dst = prior.resolve(strict=True), dst.resolve()
    r = read(prior)
    runtime = (ROOT / "runtime").resolve()
    if not prior.is_relative_to(runtime) or not dst.is_relative_to(runtime) or dst.exists():
        raise ValueError("source and destination must be isolated; destination must be new")
    candidate, live = prior.parent / "Script.pvf", Path(r["client_source"]).resolve(strict=True)
    if r["installed"] or sha(live) != r["source_sha256"] or sha(candidate) != r["candidate_sha256"]:
        raise ValueError("batch or live fingerprints changed")
    art = r["pass_mission_repairs"]
    pack = Path(art["pack"])
    if pack.is_absolute() or len(pack.parts) != 2 or pack.parts[0] != "ImagePacks2" or pack.name == "..":
        raise ValueError("invalid pass NPK relative path")
    if sha(prior.parent / pack) != art["pack_sha256"] or (live.parent / pack).exists():
        raise ValueError("516 NPK fingerprint or installation state changed")
    dst.mkdir()
    env = dict(os.environ, GOCACHE=str(ROOT / "tools/gocache"), GOPATH=str(ROOT / "tools/gopath"))

    def run(exe, *args):
        subprocess.run([str(exe), *map(str, args)], cwd=ROOT / "server-us100", env=env, check=True, timeout=180)

    with tempfile.TemporaryDirectory(prefix=".blitz-", dir=dst) as work:
        p = Path(work)
        lr.PVF_CACHE = p / "cache"
        original = lr.ensure_inner_pvf(candidate, lr.pvf_fingerprint(candidate))
        go = ROOT / "tools/go/bin/go.exe"
        inspect, merge = p / "pvfinspect.exe", p / "pvfmerge.exe"
        for tool in (inspect, merge):
            run(go, "build", "-o", tool, "./cmd/" + tool.stem)
        paths = [UV, *sorted((set(r["paths_changed"]) | set(VIEWS)) - {UV})]

        def extract(inner, label):
            where = p / label
            run(inspect, "-source", inner, "-output", where, "-files", ",".join(paths))
            rows = read(where / "exports.json")
            result = {x["entry"]["archive_path"]: x["raw_sha256"] for x in rows}
            if set(result) != set(paths):
                raise ValueError("pass batch readback is incomplete")
            return (where / "00-event.uv.str.bin").read_bytes(), result

        old, a = extract(original, "before")
        parsed = decode_uv(old)
        patch = {}
        for k, (source, text) in LABELS.items():
            if [v for key, v in parsed if key == k] != [source] or text.count(r"\n") != source.count(r"\n"):
                raise ValueError(f"changed source label or format for {k}")
            patch[k] = text
        script, plan, inner = p / "reviewed.uv.str", p / "plan.json", p / "merged.inner.pvf"
        script.write_bytes("".join(f"{k}>{v}\r\n" for k, v in patch.items()).encode("utf-8"))
        write(plan, {"layers": [{"path": UV, "source": str(script), "mod_id": "legacy-802-reviewed-zh", "priority": 0}]})
        run(merge, "-source", original, "-plan", plan, "-output", inner)
        output = dst / "Script.pvf"
        if lr.pvf_fingerprint(candidate)["inner"]:
            inner.rename(output)
        else:
            rewrap_inner_to_client_pvf(inner, output, live.parent)
        new, b = extract(lr.ensure_inner_pvf(output, lr.pvf_fingerprint(output)), "after")
        verify_uv(old, new, patch)
        if {k for k in a if a[k] != b[k]} != {UV}:
            raise ValueError("unrelated batch resources changed after UV replacement")
    (dst / pack.parent).mkdir()
    shutil.copyfile(prior.parent / pack, dst / pack)
    if sha(dst / pack) != art["pack_sha256"] or sha(live) != r["source_sha256"] or (live.parent / pack).exists():
        raise ValueError("live client identity or 516 NPK changed")
    r.update(candidate=str(output), candidate_sha256=sha(output),
             paths_changed=list(dict.fromkeys([*r["paths_changed"], UV])))
    r["blitz_pass_display"] = {
        "localized": list(patch), "preserved_native_views": list(VIEWS),
        "non_target_uv_keys_preserved": len(parsed) - len(patch),
        "verified_unchanged_entries": len(a) - 1, "visual_verified": False,
    }
    write(dst / "receipt.json", r)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--previous", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    a = p.parse_args()
    build(a.previous, a.out)
