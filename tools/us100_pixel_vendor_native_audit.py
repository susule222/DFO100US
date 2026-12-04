"""Read-only V224 proof of the Pixel material-shop dialogue/purchase path."""

import argparse
import hashlib
import json
import struct
from pathlib import Path

from capstone import CS_ARCH_X86, CS_MODE_64, Cs
from capstone.x86 import X86_OP_IMM, X86_OP_MEM, X86_REG_RIP

from inspect_pe import PE


V224_SHA256 = "5d276d08faca85a19846ea7e595e999316440bec97e4476239b117740f662931"
NPC_TABLE, SHOP_TABLE = 0x146584BC0, 0x14657FAC8
BASE = 0x140000000


def sha(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()


def audit(exe):
    if sha(exe) != V224_SHA256:
        raise ValueError("only the fingerprinted 2.24.0.124 client is supported")
    image = PE(exe)
    md = Cs(CS_ARCH_X86, CS_MODE_64)
    md.detail = True
    evidence = {}

    def check(addr, mnemonic, operand):
        ins = next(md.disasm(image.read(addr - BASE, 15), addr, count=1), None)
        if ins is None or ins.mnemonic != mnemonic:
            raise ValueError(f"{addr:#x}: expected {mnemonic}")
        if isinstance(operand, int):
            operands = [x for x in ins.operands if x.type == X86_OP_IMM]
            observed = operands[0].imm if len(operands) == 1 else None
            if not operands:
                rip = [x for x in ins.operands if x.type == X86_OP_MEM and x.mem.base == X86_REG_RIP]
                if len(rip) == 1:
                    observed = addr + ins.size + rip[0].mem.disp
        else:
            observed = ins.op_str
        if observed != operand:
            raise ValueError(f"{addr:#x}: expected {operand!r}, decoded {ins.op_str}")
        evidence[f"{addr:#x}"] = f"{mnemonic} {ins.op_str}"

    def slot(table, offset, expected):
        addr = table + offset
        if struct.unpack("<Q", image.read(addr - BASE, 8))[0] != expected:
            raise ValueError(f"{addr:#x}: expected vtable slot {expected:#x}")
        evidence[f"{addr:#x}"] = f"vtable -> {expected:#x}"

    try:
        if image.base != BASE:
            raise ValueError("unexpected V224 image base")
        # Placement id -> dialogue NPC object -> its authored NPC-data lookup.
        check(0x1404628F0, "mov", "edi, dword ptr [rbx + 0x38]")
        check(0x140462906, "mov", "edx, edi")
        check(0x14046290B, "call", 0x1404820E0)
        check(0x1404820F8, "mov", "edi, edx")
        check(0x140482103, "lea", NPC_TABLE)
        check(0x14048210A, "mov", "qword ptr [rbx], rax")
        check(0x14048212D, "mov", "dword ptr [rbx + 0x68], edi")
        slot(NPC_TABLE, 0x08, 0x140482A80)
        check(0x140482AF3, "mov", "edx, dword ptr [rbx + 0x68]")
        check(0x140482AF6, "call", 0x1455BC630)
        # Dialogue NPC is the object passed into both panel context branches.
        slot(NPC_TABLE, 0xD0, 0x140482EA0)
        check(0x140482EE2, "mov", "rdi, rcx")
        check(0x140483092, "mov", "r13d, dword ptr [rsi + 0x28]")
        check(0x140483096, "movsxd", "rbx, dword ptr [rsi + 0x2c]")
        check(0x1404830A0, "call", 0x140471D40)
        check(0x1404830D1, "mov", "r9, rbx")
        check(0x1404830E2, "call", 0x140475320)
        check(0x140483245, "mov", "r8, rdi")
        check(0x14048324F, "call", "qword ptr [rax + 0x48]")
        check(0x140483967, "mov", "r8, rdi")
        check(0x14048396D, "call", "qword ptr [r9 + 0x48]")
        # Panel 4 registration, shop key setter, and context setter.
        check(0x14047307A, "call", 0x14044EE70)
        check(0x1404730FA, "mov", "dword ptr [rax + 0x20], 4")
        check(0x140473101, "mov", "qword ptr [rax + 0x28], r15")
        check(0x14044EED1, "lea", SHOP_TABLE)
        check(0x14044EED8, "mov", "qword ptr [rdi], rax")
        check(0x14047556B, "call", "qword ptr [rax + 0x10]")
        slot(SHOP_TABLE, 0x10, 0x1404528B0)
        check(0x1404528B0, "mov", "dword ptr [rcx + 0x434], r8d")
        slot(SHOP_TABLE, 0x48, 0x140487FD0)
        check(0x140487FF8, "mov", "rsi, r8")
        check(0x1404880BD, "mov", "qword ptr [rbx + 0x20], rsi")
        check(0x1404880C7, "call", "qword ptr [rax + 0x50]")
        slot(SHOP_TABLE, 0x50, 0x140452F30)
        check(0x140452F61, "mov", "rcx, qword ptr [rcx + 0x20]")
        check(0x140452F6F, "call", 0x1401F43D0)
        check(0x1401F43D0, "mov", "eax, dword ptr [rcx + 0x68]")
        check(0x140452F74, "mov", "dword ptr [rdi + 0x438], eax")
        check(0x140452F93, "call", 0x1455BC760)
        check(0x1404528EB, "mov", "r9d, dword ptr [rcx + 0x438]")
        check(0x140424444, "mov", "r14d, 0x2a9")
        check(0x140424463, "lea", "edx, [r14 - 0x40]")
        check(0x140424474, "mov", "edx, 7")
        check(0x1404244B3, "mov", "edx, ebp")
        check(0x1404244B5, "call", 0x144E6CDF0)
    finally:
        image.close()
    if sha(exe) != V224_SHA256:
        raise ValueError("client changed during audit")
    return {"client_sha256": V224_SHA256, "method": "static PE disassembly and vtables",
            "panel_type": 4, "purchase": {"command": 681, "action": 7, "last_word": "authored source NPC ID"},
            "evidence": evidence, "live_packet_captured": False}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--exe", required=True, type=Path)
    parser.add_argument("--out", required=True, type=Path)
    a = parser.parse_args()
    result = audit(a.exe.resolve(strict=True))
    with a.out.open("x", encoding="utf-8") as f:
        json.dump(result, f, indent=2)
        f.write("\n")
    print(f"{len(result['evidence'])} pinned instructions/slots, panel 4, CMD681 action 7")
