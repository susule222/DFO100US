"""Stage only the Lotus stage-count branch in a disposable V224 client copy.

Does not install, launch, sign, or bypass client integrity verification.
"""

import argparse
import hashlib
import json
from pathlib import Path

from capstone import CS_ARCH_X86, CS_MODE_64, Cs
from inspect_pe import PE


ORIGINAL = "5d276d08faca85a19846ea7e595e999316440bec97e4476239b117740f662931"
CANDIDATE = "718389ee02441f45babe94f36332910235c8320ff7338af158c8986a9a8f5af9"
OLD = bytes.fromhex("0f84a5000000")
NEW = b"\x90" * len(OLD)
BRANCH = 0x140602859


def stage(original: Path, out: Path):
    root = Path(__file__).resolve().parent.parent / "runtime" / "legacy-events-batch-20261130"
    out = out.resolve()
    if not out.is_relative_to(root) or out.suffix.lower() != ".exe" or out.exists():
        raise ValueError("choose a new laboratory executable path under the activity workspace")
    buf = bytearray(original.read_bytes())
    if hashlib.sha256(buf).hexdigest() != ORIGINAL:
        raise ValueError("only the pinned original V224 client can be copied")
    pe = PE(original)
    try:
        m = Cs(CS_ARCH_X86, CS_MODE_64)
        for a, mn, operand in (
            (0x140602825, "inc", "dword ptr [rbx + 0x594]"),
            (BRANCH, "je", "0x140602904"),
            (0x14060285F, "mov", "eax, dword ptr [rbx + 0x59c]"),
            (0x140602865, "cmp", "dword ptr [rbx + 0x594], eax"),
            (0x14060286B, "jl", "0x140602904"),
            (0x14060288F, "mov", "dword ptr [rbx + 0x5a0], 6"),
            (0x1406028B8, "cmovne", "esi, eax"),
            (0x1406028BD, "call", "0x1406030b0"),
            (0x140603D04, "mov", "dword ptr [rdi + 0x59c], eax"),
            (0x1405FAB21, "cmp", "r9d, 1"),
        ):
            op = next(m.disasm(pe.read(a - pe.base, 15), a, count=1))
            if (op.mnemonic, op.op_str) != (mn, operand):
                raise ValueError(f"unexpected client branch or state at {a:#x}")
        rva = BRANCH - pe.base
        off, = (r + rva - v for n, v, _, r, nraw in pe.sections
                if n == ".text" and v <= rva and rva + len(OLD) <= v + nraw)
    finally:
        pe.close()
    if buf[off:off+len(OLD)] != OLD:
        raise ValueError("the instruction preimage does not match")
    buf[off:off+len(OLD)] = NEW
    if hashlib.sha256(buf).hexdigest() != CANDIDATE or hashlib.sha256(original.read_bytes()).hexdigest() != ORIGINAL:
        raise ValueError("copy fingerprint or source recheck failed")
    with out.open("xb") as f:
        f.write(buf)
    if hashlib.sha256(out.read_bytes()).hexdigest() != CANDIDATE:
        raise ValueError("laboratory client readback failed")
    rec = {
        "original_sha256": ORIGINAL, "candidate_sha256": CANDIDATE,
        "changed_range": {"va": hex(BRANCH), "file_offset": hex(off), "width": len(OLD),
                          "old": OLD.hex(), "new": NEW.hex()},
        "effect": "mode 2 now reaches the stock question-count comparison, without forging a wrong-answer callback",
        "normal_branch_unchanged": True, "installed": False, "launched": False,
        "integrity_or_runtime_accepted": False, "ui_verified": False,
    }
    with out.with_suffix(".json").open("x", encoding="utf-8") as f:
        json.dump(rec, f, indent=2)
        f.write("\n")
    print(out)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--original", type=Path, required=True)
    p.add_argument("--out", type=Path, required=True)
    a = p.parse_args()
    stage(a.original.resolve(strict=True), a.out)
