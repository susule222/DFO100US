"""Fix orphan-punctuation line wraps in US100 chat system notices inside dstr.dat."""
import argparse
import hashlib
import os
from pathlib import Path
import re
import shutil
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parent))
from us100_dstr_ui import CLIENT, key_pair, pack, unpack  # noqa: E402

ROOT = Path(__file__).resolve().parent.parent
BACKUP_PATH = ROOT / "runtime" / "dstr-notice-wrap-backup" / "before-dstr.dat"
PRINTF_RE = re.compile(
    r"%(?:\d+\$)?[-+#0 ]*(?:\d+|\*)?(?:\.(?:\d+|\*))?(?:I32|I64|hh|ll|[hlLzjt])?[diuoxXfFeEgGaAcCsSpPn]"
)

REPLACEMENTS = {
    "100007193": "角色与地下城等级相差过大，经验与资源获取减少。",
    "100088092": "地下城次元等级低于推荐等级，无法完成任务。",
    "44513": "队员等级差超过赛季服上限（%d级），无法组队。",
    "61011": "所有角色均须满足冒险家名望要求，方可进入。",
    "3096": "已用完所有燃烧疲劳阶段，燃烧疲劳活动已结束。",
    "48032": "队伍中有成员入场金币不足，无法再次进入。",
    "60181": "已录制 %d 分钟视频，请点击主菜单上方停止按钮。",
    "69072": "恭喜 %s 达到 %d 级并获得 %s！",
}


def sha256_bytes(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def cjk_width(text: str) -> float:
    return sum(1.0 if ord(ch) > 0x7F else 0.5 for ch in text)


def validate_replacements() -> None:
    for key, text in REPLACEMENTS.items():
        width = cjk_width(text)
        if width > 24.0:
            raise ValueError(f"replacement for {key} exceeds 24.0 CJK width: {width:.1f} ({text})")


def apply_updates(text: str) -> tuple[str, list[tuple[str, str, str]]]:
    newline = "\r\n" if "\r\n" in text else "\n"
    trailing_nl = text.endswith(("\r\n", "\n"))
    lines = text.splitlines()
    found: dict[str, str] = {}
    changed: list[tuple[str, str, str]] = []
    out_lines: list[str] = []

    for line in lines:
        if ">" in line:
            key, val = line.split(">", 1)
            if key in REPLACEMENTS:
                if key in found:
                    raise ValueError(f"duplicate key {key} in dstr.dat")
                found[key] = val
                new_val = REPLACEMENTS[key]
                if PRINTF_RE.findall(val) != PRINTF_RE.findall(new_val):
                    raise ValueError(
                        f"printf specifier mismatch for {key}: {PRINTF_RE.findall(val)} != {PRINTF_RE.findall(new_val)}"
                    )
                if val != new_val:
                    changed.append((key, val, new_val))
                    line = f"{key}>{new_val}"
        out_lines.append(line)

    missing = sorted(set(REPLACEMENTS) - set(found))
    if missing:
        raise ValueError(f"missing keys in dstr.dat: {missing}")

    joined = newline.join(out_lines) + (newline if trailing_nl else "")
    if joined.count("\r\n") != text.count("\r\n") or len(joined.splitlines()) != len(lines):
        raise ValueError("line structure changed while updating dstr.dat")
    return joined, changed


def verify_live(dstr_path: Path, exe_path: Path) -> int:
    validate_replacements()
    keys = key_pair(exe_path)
    raw = dstr_path.read_bytes()
    decoded = unpack(raw, keys)
    if pack(decoded, keys) != raw:
        raise ValueError(f"{dstr_path} failed native round-trip verification")
    text = decoded.decode("utf-8")
    current: dict[str, str] = {}
    for line in text.splitlines():
        if ">" in line:
            key, val = line.split(">", 1)
            if key in REPLACEMENTS:
                current[key] = val
    mismatches = [
        (key, current.get(key), expected)
        for key, expected in REPLACEMENTS.items()
        if current.get(key) != expected
    ]
    if mismatches:
        for key, got, expected in mismatches:
            print(f"[FAIL] {key}: got={got!r}, want={expected!r}")
        return 1
    print(f"[OK] Verified {dstr_path} (sha256={sha256_bytes(raw)}, lines={len(text.splitlines())}, all {len(REPLACEMENTS)} chat notices updated)")
    return 0


def apply_live(dstr_path: Path, exe_path: Path) -> int:
    validate_replacements()
    keys = key_pair(exe_path)
    before_bytes = dstr_path.read_bytes()
    before_sha = sha256_bytes(before_bytes)
    decoded = unpack(before_bytes, keys)
    if pack(decoded, keys) != before_bytes:
        raise ValueError(f"{dstr_path} failed pre-update native round-trip check")

    text = decoded.decode("utf-8")
    updated_text, changed = apply_updates(text)
    updated_bytes = updated_text.encode("utf-8")
    candidate = pack(updated_bytes, keys)
    if unpack(candidate, keys) != updated_bytes or pack(unpack(candidate, keys), keys) != candidate:
        raise ValueError("updated dstr.dat failed exact native round-trip verification")

    if not BACKUP_PATH.exists():
        BACKUP_PATH.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(dstr_path, BACKUP_PATH)
        print(f"Backed up {dstr_path} -> {BACKUP_PATH} (sha256={before_sha})")

    if candidate != before_bytes:
        fd, tmp_name = tempfile.mkstemp(prefix=".dstr.", suffix=".tmp", dir=str(dstr_path.parent))
        try:
            with os.fdopen(fd, "wb") as handle:
                handle.write(candidate)
            os.replace(tmp_name, dstr_path)
        finally:
            if os.path.exists(tmp_name):
                os.unlink(tmp_name)

    after_sha = sha256_bytes(dstr_path.read_bytes())
    print(f"before sha256: {before_sha}")
    print(f"after  sha256: {after_sha}")
    print(f"changed rows ({len(changed)}):")
    for key, old_val, new_val in changed:
        print(f"  {key}: {old_val!r} -> {new_val!r} (width={cjk_width(new_val):.1f})")
    return 0


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument("--apply", action="store_true", help="Patch live dstr.dat")
    group.add_argument("--verify", action="store_true", help="Verify live dstr.dat")
    parser.add_argument("--client-dir", type=Path, default=CLIENT, help="US100 client directory")
    args = parser.parse_args()

    dstr_path = args.client_dir / "dstr.dat"
    exe_path = args.client_dir / "DFO.exe"
    if args.apply:
        return apply_live(dstr_path, exe_path)
    return verify_live(dstr_path, exe_path)


if __name__ == "__main__":
    raise SystemExit(main())
