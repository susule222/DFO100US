"""Build a DSTR candidate that repairs only the character collection count label."""

import argparse
import hashlib
from pathlib import Path
import re

from us100_dstr_ui import CLIENT, key_pair, pack, unpack


ROW = re.compile(rb"(?m)^(100002097>)([^\r\n]*)")
OLD = "该账户中 %d 级角色总数。".encode()
NEW = "当前职业共有 %d 个可选角色。".encode()


def patch_text(raw: bytes) -> bytes:
    hits = list(ROW.finditer(raw))
    if len(hits) != 1 or hits[0][2] not in (OLD, NEW):
        raise ValueError("unexpected or duplicate DSTR 100002097; do not apply")
    hit = hits[0]
    return raw[:hit.start(2)] + NEW + raw[hit.end(2):]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--exe", type=Path, default=CLIENT / "DFO.exe")
    parser.add_argument("--source", type=Path, default=CLIENT / "dstr.dat")
    parser.add_argument("--output", type=Path, required=True)
    opt = parser.parse_args()
    original = opt.source.read_bytes()
    keys = key_pair(opt.exe)
    text = unpack(original, keys)
    revised = patch_text(text)
    if revised == text:
        print("DSTR 100002097 is already correct; no file written.")
        return
    candidate = pack(revised, keys)
    if unpack(candidate, keys) != revised:
        raise ValueError("DSTR candidate failed unpack verification")
    with opt.output.open("xb") as file:
        file.write(candidate)
    print("DSTR 100002097 only")
    print("source SHA256:", hashlib.sha256(original).hexdigest())
    print("output SHA256:", hashlib.sha256(candidate).hexdigest())


if __name__ == "__main__":
    main()
