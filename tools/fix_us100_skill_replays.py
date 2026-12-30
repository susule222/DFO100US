# -*- coding: utf-8 -*-
"""Fix US100 SkillReplay & Replay playback errors without modifying live gameplay sprites.

Root causes addressed:
1. Renewed character sprite frame-index mismatch (Swordman 179f vs 242f, Fighter
   136f vs 161f, ATPriest 304f vs 181f): restore pre-renewal DNF_JP_90 replays
   where available and isolate differing/post-JP90 sprites into non-colliding
   compat NPKs under `sprite/replay_compat/...`.
2. Unsupported v1.5/v1.6 replay versions and header tag >= 0x0d (DFO.exe rejects
   anything > v1.4 with exception 0x14): cleanly downgrade v1.5/v1.6 -> v1.4.
3. Zero-byte corrupted SkillReplay/ATGunner/VeiledCut.rep -> restore from DNF_JP_90.
4. Register compat NPK shards atomically in ImagePacks2/NpkIndex.etc (because DFO.exe
   skips directory scanning whenever NpkIndex.etc is present).
"""
from __future__ import annotations

import argparse
import binascii
from dataclasses import dataclass
import hashlib
import os
from pathlib import Path
import re
import shutil
import struct
import sys
import zlib

TOOLS_DIR = Path(__file__).resolve().parent
ROOT = TOOLS_DIR.parent
sys.path.insert(0, str(TOOLS_DIR / 'atelier'))
from sprites import KEY as NPK_NAME_KEY  # noqa: E402

DEFAULT_CLIENT_DIR = Path(r'D:\DNF\client\100US\DFO')
DEFAULT_JP90_DIR = Path(r'D:\DNF\client\DNF_JP_90')
DEFAULT_R115_DIRS = [
    Path(r'D:\DNF\client\115US\DFO261006.zip'),
    Path(r'D:\DNF\client\115CN\地下城与勇士：创新世纪'),
]
DEFAULT_BACKUP_DIR = ROOT / 'runtime' / 'skill-replay-backup'

COMPAT_NPK_PREFIX = 'sprite_replay_compat_us100_'
MAX_NPK_SHARD_BYTES = 256 * 1024 * 1024
RENEWED_CLASSES = frozenset({'swordman', 'dsswordman', 'fighter', 'atpriest'})
EXTRA_REPLAY_DIRS = frozenset({'talismans', 'talisman', 'cerashop', 'intro', 'jobquest', 'jobtutorial', 'equipmentskill'})
DROPPABLE_V15_OPS = frozenset({23, 24, 26, 27, 28, 29, 30, 31, 32, 33, 41})

# (sprite_prefix, renewal_year, pre_fc, body_post_fcs, weapon_post_fcs)
RENEWAL_DOMAINS: tuple[tuple[str, int, int, tuple[int, ...], tuple[int, ...]], ...] = (
    ('sprite/character/swordman/equipment/', 2023, 242, (179,), (179,)),
    ('sprite/character/fighter/equipment/', 2024, 161, (136,), (136,)),
    ('sprite/character/priest/atequipment/', 2025, 181, (304,), (304, 305)),
)

# Verified pre-v1.7 counterparts for ATGunner v1.7 SkillReplays present in US100/JP90.
V17_FALLBACK_RELS: dict[str, str] = {
    'SkillReplay/ATGunner/CounterShoot.rep': 'SkillReplay/Gunner/CounterShoot.rep',
    'SkillReplay/ATGunner/RX78ofCrisis.rep': 'SkillReplay/Gunner/RX78ofCrisis.rep',
    'SkillReplay/ATGunner/PlasmaBoost.rep': 'SkillReplay/Gunner/PlasmaBoost.rep',
    'SkillReplay/ATGunner/SolarModuleSystem.rep': 'SkillReplay/Gunner/SolarModuleSystem.rep',
    'SkillReplay/ATGunner/MagneticField.rep': 'SkillReplay/ATGunner/GMagnetic.rep',
}

_EQUIP_SPRITE_MARKERS = (
    '/equipment/weapon/',
    '/equipment/avatar/',
    '/atequipment/weapon/',
    '/atequipment/avatar/',
)
_LAYER_SUFFIX_RE = re.compile(r'([a-z]\d?)\.img$', re.IGNORECASE)


@dataclass
class RepFile:
    b8: int
    ver_raw: float
    ver: float
    b13: int
    hdr: bytes
    frames: list[tuple[int, list[int], bytes]]
    entries: list[tuple[int, bytes]]
    strings: list[str | None]


def npk_index_crypt(buf: bytes, *, encrypt: bool) -> bytes:
    """Apply or reverse Neople's NpkIndex.etc byte cipher."""
    out = bytearray(buf)
    if encrypt:
        for i in range(len(out)):
            out[i] = (((out[i] ^ 0xAA) + 7 * i) & 0xFF) ^ 0xAA
    else:
        for i in range(len(out)):
            out[i] = (((out[i] ^ 0xAA) - 7 * i) & 0xFF) ^ 0xAA
    return bytes(out)


def read_npk_index_etc(path: Path) -> list[tuple[str, list[tuple[str, int, int]]]]:
    """Decode `NpkIndex.etc` into `[(npk_rel_name, [(img_path, off, size), ...]), ...]`."""
    raw = path.read_bytes()
    if len(raw) < 8:
        raise ValueError(f'Truncated NpkIndex.etc: {path}')
    unpacked_sz, packed_sz = struct.unpack_from('<II', raw, 0)
    if 8 + packed_sz > len(raw):
        raise ValueError(f'Invalid NpkIndex.etc packed length {packed_sz}')
    dec = zlib.decompress(npk_index_crypt(raw[8:8 + packed_sz], encrypt=False))
    if len(dec) != unpacked_sz:
        raise ValueError(f'NpkIndex.etc unpacked length mismatch: {len(dec)} != {unpacked_sz}')
    pos = 0
    records: list[tuple[str, list[tuple[str, int, int]]]] = []
    while pos < len(dec):
        img_cnt, npk_len = struct.unpack_from('<II', dec, pos)
        pos += 8
        npk_name = dec[pos:pos + npk_len].decode('latin1')
        pos += npk_len
        imgs: list[tuple[str, int, int]] = []
        for _ in range(img_cnt):
            plen = struct.unpack_from('<I', dec, pos)[0]
            pos += 4
            ipath = dec[pos:pos + plen].decode('latin1').replace('\\', '/')
            pos += plen
            off, sz = struct.unpack_from('<II', dec, pos)
            pos += 8
            imgs.append((ipath, off, sz))
        records.append((npk_name, imgs))
    if pos != len(dec):
        raise ValueError(f'Trailing bytes in NpkIndex.etc: {len(dec) - pos}')
    return records


def write_npk_index_etc(path: Path, records: list[tuple[str, list[tuple[str, int, int]]]]) -> None:
    """Serialize and atomically write `NpkIndex.etc`."""
    chunks: list[bytes] = []
    for npk_name, imgs in records:
        nb = npk_name.encode('latin1')
        chunks.append(struct.pack('<II', len(imgs), len(nb)) + nb)
        for ipath, off, sz in imgs:
            pb = ipath.encode('latin1')
            chunks.append(struct.pack('<I', len(pb)) + pb + struct.pack('<II', off, sz))
    plain = b''.join(chunks)
    comp = zlib.compress(plain, level=6)
    enc = npk_index_crypt(comp, encrypt=True)
    blob = struct.pack('<II', len(plain), len(enc)) + enc
    tmp = path.with_suffix('.etc.tmp')
    tmp.write_bytes(blob)
    os.replace(tmp, path)


def index_npk_directory(npk_dir: Path) -> dict[str, tuple[Path, int, int]]:
    """Build `{lower_img_path: (npk_path, off, size)}` via `NpkIndex.etc` or `*.NPK` scan."""
    etc = npk_dir / 'NpkIndex.etc'
    if etc.is_file():
        mapping: dict[str, tuple[Path, int, int]] = {}
        for npk_rel, imgs in read_npk_index_etc(etc):
            npk_path = npk_dir / Path(npk_rel).name
            if not npk_path.is_file():
                continue
            for ipath, off, sz in imgs:
                mapping[ipath.lower()] = (npk_path, off, sz)
        return mapping

    mapping = {}
    if not npk_dir.is_dir():
        return mapping
    for npk_path in sorted(npk_dir.iterdir()):
        if npk_path.suffix.lower() != '.npk' or not npk_path.is_file():
            continue
        with npk_path.open('rb') as fh:
            if fh.read(16) != b'NeoplePack_Bill\0':
                continue
            cnt = struct.unpack('<I', fh.read(4))[0]
            tbl = fh.read(cnt * 264)
            if len(tbl) != cnt * 264:
                continue
            for i in range(cnt):
                base = i * 264
                off, sz = struct.unpack_from('<II', tbl, base)
                enc = tbl[base + 8:base + 264]
                name = bytes(enc[j] ^ NPK_NAME_KEY[j] for j in range(256)).split(b'\0', 1)[0]
                mapping[name.decode('latin1', errors='replace').replace('\\', '/').lower()] = (npk_path, off, sz)
    return mapping


def read_img_frame_count(loc: tuple[Path, int, int]) -> int | None:
    """Read frame count at offset 28 of a `Neople Img File` without reading full pixel data."""
    npk_path, off, sz = loc
    if sz < 32:
        return None
    with npk_path.open('rb') as fh:
        fh.seek(off)
        head = fh.read(32)
    if len(head) < 32 or head[:16] != b'Neople Img File\0':
        return None
    return struct.unpack_from('<I', head, 28)[0]


def read_img_blob(loc: tuple[Path, int, int]) -> bytes:
    npk_path, off, sz = loc
    with npk_path.open('rb') as fh:
        fh.seek(off)
        blob = fh.read(sz)
    if len(blob) != sz:
        raise ValueError(f'Short read from {npk_path} @ {off}: {len(blob)} != {sz}')
    return blob


def parse_rep(data: bytes) -> RepFile:
    """Parse a `.rep` file, verifying CRC32, dec1 frame table, and dec2 commands/strings."""
    if len(data) < 26:
        raise ValueError('Empty or truncated .rep')
    crc, plen = struct.unpack_from('<II', data, 0)
    if plen != len(data) - 8:
        raise ValueError(f'Payload length mismatch: {plen} != {len(data) - 8}')
    calc_crc = binascii.crc32(data[8:]) & 0xFFFFFFFF
    if crc != calc_crc:
        raise ValueError(f'CRC32 mismatch: {crc:#x} != {calc_crc:#x}')
    b8 = data[8]
    ver_raw = struct.unpack_from('<f', data, 9)[0]
    ver = round(ver_raw, 2)
    b13 = data[13]
    hdr_len = struct.unpack_from('<I', data, 14)[0]
    hdr = data[18:18 + hdr_len]
    pos = 18 + hdr_len
    sz1 = struct.unpack_from('<I', data, pos)[0]
    pos += 4
    dec1 = zlib.decompress(data[pos:pos + sz1])
    pos += sz1
    sz2 = struct.unpack_from('<I', data, pos)[0]
    pos += 4
    dec2 = zlib.decompress(data[pos:pos + sz2])
    pos += sz2
    if pos != len(data):
        raise ValueError(f'Trailing bytes after dec2: {len(data) - pos}')

    frames: list[tuple[int, list[int], bytes]] = []
    fp = 0
    while fp < len(dec1):
        ts, cb = struct.unpack_from('<II', dec1, fp)
        fp += 8
        cids = list(struct.unpack_from('<' + 'I' * (cb // 4), dec1, fp))
        fp += cb
        pb = struct.unpack_from('<I', dec1, fp)[0]
        fp += 4
        pdata = dec1[fp:fp + pb]
        fp += pb
        frames.append((ts, cids, pdata))
    if fp != len(dec1):
        raise ValueError(f'dec1 frame parse overrun: {fp} != {len(dec1)}')

    q = 0
    cnt = struct.unpack_from('<I', dec2, q)[0]
    q += 4
    entries: list[tuple[int, bytes]] = []
    prev_int = 0
    prev_len = -1
    is_v14 = ver <= 1.45
    for _ in range(cnt):
        if is_v14:
            idx, elen = struct.unpack_from('<II', dec2, q)
            q += 8
        else:
            idx, elen = struct.unpack_from('<IH', dec2, q)
            q += 6
        raw = dec2[q:q + elen]
        q += elen
        if elen == prev_len and elen > 0:
            cur_int = int.from_bytes(raw, 'little') ^ prev_int
            cur = cur_int.to_bytes(elen, 'little')
        else:
            cur = raw
            cur_int = int.from_bytes(raw, 'little') if elen > 0 else 0
        entries.append((idx, cur))
        prev_int, prev_len = cur_int, elen

    scnt = struct.unpack_from('<I', dec2, q)[0]
    q += 4
    strings: list[str | None] = []
    if is_v14:
        for _ in range(scnt):
            slen = struct.unpack_from('<I', dec2, q)[0]
            q += 4
            strings.append(dec2[q:q + slen].decode('latin1'))
            q += slen + 1
    else:
        for _ in range(scnt):
            flag = dec2[q]
            q += 1
            if flag == 0:
                strings.append(None)
            elif flag == 1:
                slen = struct.unpack_from('<H', dec2, q)[0]
                q += 2
                strings.append(dec2[q:q + slen].decode('latin1'))
                q += slen + 1
            else:
                raise ValueError(f'Invalid sparse string flag {flag} at {q - 1}')
    if q != len(dec2):
        raise ValueError(f'dec2 parse mismatch: {q} != {len(dec2)}')

    return RepFile(b8=b8, ver_raw=ver_raw, ver=ver, b13=b13, hdr=hdr, frames=frames, entries=entries, strings=strings)


def walk_header_tags(hdr: bytes, ver: float) -> list[tuple[int, bytes]]:
    """Parse sequential header tags matching `DFO_unpacked.exe` (`0x144ffdfd0`)."""
    p = 0
    tags: list[tuple[int, bytes]] = []
    while p < len(hdr):
        start = p
        tag = hdr[p]
        p += 1
        if tag == 2:
            p += 16
        elif tag == 3:
            p += 1
        elif tag in (4, 6, 7, 8, 10):
            p += 4
        elif tag == 5:
            pass
        elif tag == 9:
            cnt = struct.unpack_from('<I', hdr, p)[0]
            p += 4 + cnt * (88 if ver < 1.099 else 176)
        elif tag == 11:
            p += 17
        elif tag == 12:
            p += 128
        elif tag == 13:
            p += 1
        else:
            raise ValueError(f'Unknown header tag {tag:#x} at {start}/{len(hdr)} (ver={ver})')
        if p > len(hdr):
            raise ValueError(f'Header tag {tag:#x} truncated ({p} > {len(hdr)})')
        tags.append((tag, hdr[start:p]))
    return tags


def _strip_v15_header_tag_0d(hdr: bytes, ver: float) -> bytes:
    """Remove tag `>= 0x0d` from v1.5/v1.6 headers without altering other tag payloads."""
    tags = walk_header_tags(hdr, ver)
    kept = [chunk for tag, chunk in tags if tag < 0x0D]
    if len(kept) == len(tags):
        raise ValueError(f'Expected tag 0x0d in v{ver} header')
    return b''.join(kept)


def serialize_rep(rep: RepFile, *, force_v14: bool = False) -> bytes:
    """Serialize `RepFile` back to `.rep` bytes, optionally downgrading v1.5/v1.6 -> v1.4."""
    ver_raw = rep.ver_raw
    hdr = rep.hdr
    entries = rep.entries
    frames = rep.frames

    if force_v14 and rep.ver > 1.45:
        if rep.ver > 1.65:
            raise ValueError(f'Cannot losslessly downgrade v{rep.ver} with DX11 commands to v1.4')
        ver_raw = 1.4
        hdr = _strip_v15_header_tag_0d(hdr, rep.ver)

        filtered: list[tuple[int, bytes]] = []
        id_map: dict[int, int] = {}
        for old_idx, cmd_bytes in entries:
            if not cmd_bytes:
                continue
            op = cmd_bytes[0]
            if op <= 20:
                new_idx = len(filtered)
                id_map[old_idx] = new_idx
                filtered.append((new_idx, cmd_bytes))
            elif op in DROPPABLE_V15_OPS:
                continue
            else:
                raise ValueError(f'Unsupported opcode {op} during v{rep.ver} -> v1.4 downgrade')
        entries = filtered
        frames = [
            (ts, [id_map[cid] for cid in cids if cid in id_map], pdata)
            for ts, cids, pdata in frames
        ]

    # Encode dec1
    dec1_parts: list[bytes] = []
    for ts, cids, pdata in frames:
        cb = len(cids) * 4
        dec1_parts.append(struct.pack('<II', ts, cb))
        if cids:
            dec1_parts.append(struct.pack('<' + 'I' * len(cids), *cids))
        dec1_parts.append(struct.pack('<I', len(pdata)))
        if pdata:
            dec1_parts.append(pdata)
    dec1 = b''.join(dec1_parts)

    # Encode dec2 (always dense v1.4 string table if force_v14 or original <= 1.45)
    dec2_parts: list[bytes] = [struct.pack('<I', len(entries))]
    prev_int = 0
    prev_len = -1
    for idx, cur in entries:
        elen = len(cur)
        if elen == prev_len and elen > 0:
            cur_int = int.from_bytes(cur, 'little')
            raw = (cur_int ^ prev_int).to_bytes(elen, 'little')
        else:
            raw = cur
            cur_int = int.from_bytes(cur, 'little') if elen > 0 else 0
        dec2_parts.append(struct.pack('<II', idx, elen))
        dec2_parts.append(raw)
        prev_int, prev_len = cur_int, elen

    dec2_parts.append(struct.pack('<I', len(rep.strings)))
    for s in rep.strings:
        sb = (s or '').encode('latin1')
        dec2_parts.append(struct.pack('<I', len(sb)) + sb + b'\x00')
    dec2 = b''.join(dec2_parts)

    z1 = zlib.compress(dec1, level=6)
    z2 = zlib.compress(dec2, level=6)
    payload = (
        struct.pack('<BfBI', rep.b8, ver_raw, rep.b13, len(hdr))
        + hdr
        + struct.pack('<I', len(z1)) + z1
        + struct.pack('<I', len(z2)) + z2
    )
    crc = binascii.crc32(payload) & 0xFFFFFFFF
    return struct.pack('<II', crc, len(payload)) + payload


def normalize_img_ref(raw_str: str | None, us100_lookup: dict[str, tuple[Path, int, int]]) -> str | None:
    """Normalize a string entry to its `.img` archive key if it references an `.img`."""
    if not raw_str:
        return None
    low = raw_str.replace('\\', '/').lower()
    if not low.endswith('.img'):
        return None
    if '/sprite/' in low and not low.startswith('sprite/'):
        return 'sprite/' + low.split('/sprite/', 1)[1]
    if not low.startswith('sprite/') and '/' in low and not low.startswith('/') and ':' not in low:
        if ('sprite/' + low) in us100_lookup:
            return 'sprite/' + low
    return low


def extract_img_frame_usage(rep: RepFile) -> dict[int, tuple[int, int]]:
    """Return `{string_idx: (min_fid16, max_fid16)}` for all drawn sprite commands."""
    usage: dict[int, tuple[int, int]] = {}
    str_cnt = len(rep.strings)
    for _, cb in rep.entries:
        if not cb:
            continue
        op = cb[0]
        sid: int | None = None
        fid: int | None = None
        if op == 0 and len(cb) == 63:
            sid, fid = struct.unpack_from('<II', cb, 20)
        elif op == 0 and len(cb) == 79:
            sid, fid = struct.unpack_from('<II', cb, 32)
        elif op == 3 and len(cb) == 47:
            sid, fid = struct.unpack_from('<II', cb, 8)
        if sid is None or fid is None or sid >= str_cnt:
            continue
        fid16 = fid & 0xFFFF
        prev = usage.get(sid)
        if prev is None:
            usage[sid] = (fid16, fid16)
        else:
            usage[sid] = (min(prev[0], fid16), max(prev[1], fid16))
    return usage


def extract_recording_year(rep: RepFile) -> int | None:
    """Extract SYSTEMTIME year from header tag 2 if present and valid."""
    try:
        tags = walk_header_tags(rep.hdr, rep.ver)
    except ValueError:
        return None
    for tag, chunk in tags:
        if tag == 2 and len(chunk) >= 3:
            return struct.unpack_from('<H', chunk, 1)[0]
    return None


def _is_equip_sprite(norm: str) -> bool:
    low = norm.lower()
    return any(marker in low for marker in _EQUIP_SPRITE_MARKERS)


def is_post_renewal_sprite_domain(
    rep: RepFile,
    usage: dict[int, tuple[int, int]],
    norm: str,
    year: int | None,
    us100_lookup: dict[str, tuple[Path, int, int]] | None = None,
) -> tuple[bool, tuple[int, ...] | None, int | None]:
    """Classify whether `norm` belongs to a post-renewal recording for a renewed class domain.

    Returns `(is_post, target_fcs, pre_fc)`. When `norm` is outside all renewed domains,
    returns `(False, None, None)`.
    """
    low = norm.lower()
    lookup = us100_lookup or {}
    for prefix, renewal_year, pre_fc, body_post_fcs, weapon_post_fcs in RENEWAL_DOMAINS:
        if not low.startswith(prefix):
            continue
        is_weapon = '/weapon/' in low
        target_fcs = weapon_post_fcs if is_weapon else body_post_fcs
        max_body_post = max(body_post_fcs)
        max_target_post = max(target_fcs)
        era_post = (rep.ver > 1.45) or (year is not None and year >= renewal_year)
        if not era_post:
            return False, (pre_fc,), pre_fc
        # If any drawn skin/domain sprite exceeds the post-renewal frame count, treat as pre-renewal.
        for sid, (_, max_fid) in usage.items():
            raw_s = rep.strings[sid]
            norm_s = normalize_img_ref(raw_s, lookup)
            if not norm_s or not norm_s.startswith(prefix):
                continue
            if '/avatar/skin/' in norm_s and max_fid >= max_body_post:
                return False, (pre_fc,), pre_fc
            if norm_s == low and max_fid >= max_target_post:
                return False, (pre_fc,), pre_fc
        return True, target_fcs, pre_fc
    return False, None, None


def _build_dir_layer_index(target_map: dict[str, tuple[Path, int, int]]) -> dict[tuple[str, str], list[str]]:
    by_dir_layer: dict[tuple[str, str], list[str]] = {}
    for k in target_map:
        low = k.lower()
        if '/' not in low or low.startswith('sprite/replay_compat/'):
            continue
        parent, fname = low.rsplit('/', 1)
        m = _LAYER_SUFFIX_RE.search(fname)
        if not m:
            continue
        by_dir_layer.setdefault((parent + '/', m.group(1).lower()), []).append(k)
    for bucket in by_dir_layer.values():
        bucket.sort(key=lambda key: (
            1 if key.rsplit('/', 1)[-1].lower().startswith('(tn)') else 0,
            0 if '0000' in key.rsplit('/', 1)[-1] else 1,
            key.lower(),
        ))
    return by_dir_layer


def find_layer_fallback(
    norm: str,
    target_map: dict[str, tuple[Path, int, int]],
    *,
    want_fcs: tuple[int, ...] | None = None,
    min_frames: int = 1,
    fc_reader=read_img_frame_count,
    dir_index: dict[tuple[str, str], list[str]] | None = None,
) -> tuple[str, tuple[Path, int, int]] | None:
    """Find a deterministic same-directory, same-layer-suffix replacement sprite."""
    low = norm.lower()
    if '/' not in low:
        return None
    parent, fname = low.rsplit('/', 1)
    m = _LAYER_SUFFIX_RE.search(fname)
    if not m:
        return None
    suf = m.group(1).lower()
    if dir_index is not None:
        cands = dir_index.get((parent + '/', suf), [])
    else:
        cands = _build_dir_layer_index(target_map).get((parent + '/', suf), [])
    for cand in cands:
        loc = target_map[cand]
        fc = fc_reader(loc)
        if fc is None or fc < min_frames:
            continue
        if want_fcs is not None and fc not in want_fcs:
            continue
        return cand, loc
    return None


def make_compat_path(tag: str, norm_path: str) -> str:
    """Map an `.img` key to an isolated `sprite/replay_compat/<tag>/...` path <= 240 bytes."""
    sub = norm_path[len('sprite/'):] if norm_path.startswith('sprite/') else norm_path
    sub = sub.lstrip('/')
    cand = f'sprite/replay_compat/{tag}/{sub}'
    if len(cand.encode('latin1')) <= 240:
        return cand
    digest = hashlib.sha1(norm_path.encode('latin1')).hexdigest()[:12]
    base = Path(sub).name[-96:]
    return f'sprite/replay_compat/{tag}/_{digest}_{base}'


def build_compat_npks(
    img_blobs: dict[str, bytes],
    imagepacks_dir: Path,
    *,
    prefix: str = COMPAT_NPK_PREFIX,
    max_shard_bytes: int = MAX_NPK_SHARD_BYTES,
) -> tuple[list[tuple[str, list[tuple[str, int, int]]]], list[Path]]:
    """Pack compat `.img` blobs into sharded `NeoplePack_Bill` NPK files."""
    shards: list[list[tuple[str, bytes]]] = []
    cur: list[tuple[str, bytes]] = []
    cur_sz = 0
    for key in sorted(img_blobs):
        blob = img_blobs[key]
        if cur and (cur_sz + len(blob) + 300 > max_shard_bytes or len(cur) >= 40000):
            shards.append(cur)
            cur = []
            cur_sz = 0
        cur.append((key, blob))
        cur_sz += len(blob) + 264
    if cur:
        shards.append(cur)

    expected_names = {f'{prefix}{i:02d}.NPK' for i in range(len(shards))}
    for stale in imagepacks_dir.glob(f'{prefix}*.NPK'):
        if stale.name not in expected_names:
            stale.unlink()

    records: list[tuple[str, list[tuple[str, int, int]]]] = []
    written_paths: list[Path] = []
    for i, items in enumerate(shards):
        fname = f'{prefix}{i:02d}.NPK'
        out_path = imagepacks_dir / fname
        cnt = len(items)
        table_end = 20 + 264 * cnt
        first_off = table_end + 32
        cursor = first_off

        header = bytearray(struct.pack('<16sI', b'NeoplePack_Bill\0', cnt))
        npk_imgs: list[tuple[str, int, int]] = []
        body_parts: list[bytes] = []
        for ipath, blob in items:
            sz = len(blob)
            pb = ipath.encode('latin1')
            if len(pb) >= 256:
                raise ValueError(f'Compat IMG path >= 256 bytes: {ipath}')
            padded = pb.ljust(256, b'\0')
            coded = bytes(a ^ b for a, b in zip(padded, NPK_NAME_KEY))
            header.extend(struct.pack('<II', cursor, sz))
            header.extend(coded)
            npk_imgs.append((ipath, cursor, sz))
            body_parts.append(blob)
            cursor += sz

        digest32 = hashlib.sha256(bytes(header[:(len(header) // 17) * 17])).digest()
        npk_bytes = bytes(header) + digest32 + b''.join(body_parts)
        if not (out_path.is_file() and out_path.read_bytes() == npk_bytes):
            tmp = out_path.with_suffix('.NPK.tmp')
            tmp.write_bytes(npk_bytes)
            os.replace(tmp, out_path)
        records.append((f'imagepacks2/{fname}', npk_imgs))
        written_paths.append(out_path)
    return records, written_paths


def _backup_file_once(live_path: Path, backup_path: Path) -> Path:
    """Preserve original file in backup directory if not already backed up; return backup path."""
    if not backup_path.is_file() and live_path.is_file():
        backup_path.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(live_path, backup_path)
    return backup_path if backup_path.is_file() else live_path


def _collect_target_relpaths(replay_root: Path) -> list[str]:
    """Enumerate all `.rep` relative paths in scope (excluding Archer and `_VP*`)."""
    rels: list[str] = []
    for dp, _, fn in os.walk(replay_root):
        for f in fn:
            if not f.lower().endswith('.rep'):
                continue
            full = Path(dp) / f
            rel = full.relative_to(replay_root).as_posix()
            low = rel.lower()
            if low.startswith('skillreplay/'):
                if low.startswith('skillreplay/archer/') or '_vp' in low:
                    continue
                rels.append(rel)
            elif low.split('/', 1)[0] in EXTRA_REPLAY_DIRS:
                rels.append(rel)
    return sorted(rels)


def _baseline_npk_index(client_ip2: Path, backup_dir: Path) -> tuple[list[tuple[str, list[tuple[str, int, int]]]], dict[str, tuple[Path, int, int]]]:
    etc_live = client_ip2 / 'NpkIndex.etc'
    etc_bak = _backup_file_once(etc_live, backup_dir / 'ImagePacks2' / 'NpkIndex.etc')
    raw_records = read_npk_index_etc(etc_bak)
    base_records = [
        (npk_name, imgs)
        for npk_name, imgs in raw_records
        if not Path(npk_name).name.lower().startswith(COMPAT_NPK_PREFIX)
    ]
    us100_map: dict[str, tuple[Path, int, int]] = {}
    for npk_name, imgs in base_records:
        npk_path = client_ip2 / Path(npk_name).name
        if not npk_path.is_file():
            continue
        for ipath, off, sz in imgs:
            us100_map[ipath.lower()] = (npk_path, off, sz)
    return base_records, us100_map


def apply_fixes(
    client_dir: Path = DEFAULT_CLIENT_DIR,
    jp90_dir: Path = DEFAULT_JP90_DIR,
    r115_dirs: list[Path] = DEFAULT_R115_DIRS,
    backup_dir: Path = DEFAULT_BACKUP_DIR,
) -> dict:
    """Repair US100 replays + build isolated compat NPKs idempotently."""
    client_replay = client_dir / 'Replay'
    client_ip2 = client_dir / 'ImagePacks2'
    jp90_replay = jp90_dir / 'Replay'
    jp90_ip2 = jp90_dir / 'ImagePacks2'

    base_records, us100_map = _baseline_npk_index(client_ip2, backup_dir)
    jp90_map = index_npk_directory(jp90_ip2)
    # Index 115US (fast via NpkIndex.etc); only scan additional fallback dirs like 115CN lazily on miss
    eager_r115: list[dict[str, tuple[Path, int, int]]] = []
    lazy_r115_dirs: list[Path] = []
    for d in r115_dirs:
        ip2 = d / 'ImagePacks2'
        if not ip2.is_dir():
            continue
        if (ip2 / 'NpkIndex.etc').is_file() or not eager_r115:
            eager_r115.append(index_npk_directory(ip2))
        else:
            lazy_r115_dirs.append(ip2)

    def find_r115(key: str) -> tuple[Path, int, int] | None:
        cands = [key] if key.startswith('sprite/') else [key, 'sprite/' + key]
        for m in eager_r115:
            for c in cands:
                if c in m:
                    return m[c]
        while lazy_r115_dirs:
            eager_r115.append(index_npk_directory(lazy_r115_dirs.pop(0)))
            for c in cands:
                if c in eager_r115[-1]:
                    return eager_r115[-1][c]
        return None

    def find_jp90(key: str) -> tuple[Path, int, int] | None:
        cands = [key] if key.startswith('sprite/') else [key, 'sprite/' + key]
        for c in cands:
            if c in jp90_map:
                return jp90_map[c]
        return None

    us100_fc_cache: dict[str, int | None] = {}
    ext_fc_cache: dict[tuple[Path, int, int], int | None] = {}
    dir_index_cache: dict[int, dict[tuple[str, str], list[str]]] = {}

    def us100_fc(key: str) -> int | None:
        uk = key if key in us100_map else ('sprite/' + key if ('sprite/' + key) in us100_map else '')
        if not uk:
            return None
        if uk not in us100_fc_cache:
            us100_fc_cache[uk] = read_img_frame_count(us100_map[uk])
        return us100_fc_cache[uk]

    def cached_fc(loc: tuple[Path, int, int]) -> int | None:
        if loc not in ext_fc_cache:
            ext_fc_cache[loc] = read_img_frame_count(loc)
        return ext_fc_cache[loc]

    def get_dir_index(m: dict[str, tuple[Path, int, int]]) -> dict[tuple[str, str], list[str]]:
        mid = id(m)
        if mid not in dir_index_cache:
            dir_index_cache[mid] = _build_dir_layer_index(m)
        return dir_index_cache[mid]

    def fallback_in_map(
        norm: str,
        m: dict[str, tuple[Path, int, int]],
        *,
        want_fcs: tuple[int, ...] | None,
        min_frames: int,
    ) -> tuple[str, tuple[Path, int, int]] | None:
        return find_layer_fallback(
            norm,
            m,
            want_fcs=want_fcs,
            min_frames=min_frames,
            fc_reader=cached_fc,
            dir_index=get_dir_index(m),
        )

    compat_blobs: dict[str, bytes] = {}
    stats = {
        'total_checked': 0,
        'restored_empty_jp90': 0,
        'restored_renewed_jp90': 0,
        'restored_v15plus_jp90': 0,
        'restored_v17_counterpart': 0,
        'downgraded_v15_v16': 0,
        'rewritten_paths_only': 0,
        'fallback_layer_swaps': 0,
        'skipped_unsupported_v17_v18': 0,
        'files_written': 0,
    }
    compat_src_counts = {'jp90': 0, 'r115': 0}

    for rel in _collect_target_relpaths(client_replay):
        stats['total_checked'] += 1
        live_path = client_replay / rel
        bak_path = backup_dir / 'Replay' / rel
        src_path = bak_path if bak_path.is_file() else live_path
        src_bytes = src_path.read_bytes()

        low = rel.lower()
        is_skill = low.startswith('skillreplay/')
        cls = low.split('/')[1] if is_skill and len(low.split('/')) >= 3 else ''
        jp_path = jp90_replay / rel

        src_ver = round(struct.unpack_from('<f', src_bytes, 9)[0], 2) if len(src_bytes) >= 16 else None
        chosen_tag = 'r115'
        chosen_bytes = src_bytes
        used_jp90 = False
        used_counterpart = False

        if src_ver is None and jp_path.is_file():
            chosen_bytes = jp_path.read_bytes()
            chosen_tag = 'jp90'
            used_jp90 = True
            stats['restored_empty_jp90'] += 1
        elif is_skill and jp_path.is_file() and (cls in RENEWED_CLASSES or (src_ver is not None and src_ver > 1.45)):
            chosen_bytes = jp_path.read_bytes()
            chosen_tag = 'jp90'
            used_jp90 = True
            if cls in RENEWED_CLASSES:
                stats['restored_renewed_jp90'] += 1
            else:
                stats['restored_v15plus_jp90'] += 1
        elif not is_skill and jp_path.is_file() and src_ver is not None and src_ver > 1.45:
            chosen_bytes = jp_path.read_bytes()
            chosen_tag = 'jp90'
            used_jp90 = True
            stats['restored_v15plus_jp90'] += 1
        elif src_ver is not None and src_ver > 1.65:
            alt_rel = V17_FALLBACK_RELS.get(rel)
            if alt_rel is not None:
                alt_jp = jp90_replay / alt_rel
                alt_bak = backup_dir / 'Replay' / alt_rel
                alt_live = client_replay / alt_rel
                if alt_jp.is_file():
                    chosen_bytes = alt_jp.read_bytes()
                    chosen_tag = 'jp90'
                    used_jp90 = True
                elif alt_bak.is_file():
                    chosen_bytes = alt_bak.read_bytes()
                    chosen_tag = 'r115'
                elif alt_live.is_file():
                    chosen_bytes = alt_live.read_bytes()
                    chosen_tag = 'r115'
                else:
                    stats['skipped_unsupported_v17_v18'] += 1
                    continue
                used_counterpart = True
                stats['restored_v17_counterpart'] += 1
            else:
                stats['skipped_unsupported_v17_v18'] += 1
                continue

        rep = parse_rep(chosen_bytes)
        need_downgrade = rep.ver > 1.45
        if need_downgrade:
            stats['downgraded_v15_v16'] += 1

        usage = extract_img_frame_usage(rep)
        rec_year = extract_recording_year(rep)

        # Rewrite missing / frame-count-mismatched IMG strings
        new_strings = list(rep.strings)
        strings_changed = False
        for i, s in enumerate(new_strings):
            norm = normalize_img_ref(s, us100_map)
            if not norm:
                continue
            max_fid = usage[i][1] if i in usage else None
            min_frames = (max_fid + 1) if max_fid is not None else 1
            fc_u = us100_fc(norm)
            need_compat = False
            compat_tag = chosen_tag
            loc = None
            swapped_path: str | None = None

            if used_jp90:
                loc = find_jp90(norm)
                if loc is not None:
                    fc_j = cached_fc(loc)
                    if fc_u is None:
                        need_compat = True
                    elif fc_j is not None and fc_u < fc_j:
                        need_compat = True
                    elif max_fid is not None and fc_u is not None and max_fid >= fc_u and fc_j is not None and max_fid < fc_j:
                        need_compat = True
                if fc_u is None and loc is None:
                    r_loc = find_r115(norm)
                    if r_loc is not None:
                        fc_r = cached_fc(r_loc)
                        if fc_r is not None and (max_fid is None or max_fid < fc_r):
                            loc = r_loc
                            compat_tag = 'r115'
                            need_compat = True
                if fc_u is None and loc is None and _is_equip_sprite(norm):
                    fb = fallback_in_map(norm, us100_map, want_fcs=None, min_frames=min_frames)
                    if fb is not None:
                        swapped_path = fb[0]
                        stats['fallback_layer_swaps'] += 1
                    else:
                        fb_j = fallback_in_map(norm, jp90_map, want_fcs=None, min_frames=min_frames)
                        if fb_j is not None:
                            norm = fb_j[0]
                            loc = fb_j[1]
                            compat_tag = 'jp90'
                            need_compat = True
                            stats['fallback_layer_swaps'] += 1
            else:
                is_post, domain_fcs, _ = is_post_renewal_sprite_domain(rep, usage, norm, rec_year, us100_map)
                loc_r = find_r115(norm)
                fc_r = cached_fc(loc_r) if loc_r is not None else None
                fits_r = fc_r is not None and (max_fid is None or max_fid < fc_r)

                if fc_u is None:
                    if loc_r is not None and fits_r:
                        loc = loc_r
                        compat_tag = 'r115'
                        need_compat = True
                    else:
                        loc_j = find_jp90(norm)
                        fc_j = cached_fc(loc_j) if loc_j is not None else None
                        if loc_j is not None and fc_j is not None and (max_fid is None or max_fid < fc_j):
                            loc = loc_j
                            compat_tag = 'jp90'
                            need_compat = True
                elif max_fid is not None and max_fid >= fc_u and loc_r is not None and fits_r:
                    loc = loc_r
                    compat_tag = 'r115'
                    need_compat = True
                elif is_post and loc_r is not None and fits_r and fc_r != fc_u:
                    loc = loc_r
                    compat_tag = 'r115'
                    need_compat = True

                # Weapon/avatar same-directory layer fallback
                if _is_equip_sprite(norm):
                    need_fb = (fc_u is None and loc is None) or (
                        is_post and loc is None and domain_fcs is not None and fc_u is not None and fc_u not in domain_fcs
                    )
                    if need_fb:
                        if is_post and domain_fcs is not None:
                            for m in eager_r115:
                                fb = fallback_in_map(norm, m, want_fcs=domain_fcs, min_frames=min_frames)
                                if fb is not None:
                                    norm = fb[0]
                                    loc = fb[1]
                                    compat_tag = 'r115'
                                    need_compat = True
                                    stats['fallback_layer_swaps'] += 1
                                    break
                            if loc is None:
                                while lazy_r115_dirs:
                                    m = index_npk_directory(lazy_r115_dirs.pop(0))
                                    eager_r115.append(m)
                                    fb = fallback_in_map(norm, m, want_fcs=domain_fcs, min_frames=min_frames)
                                    if fb is not None:
                                        norm = fb[0]
                                        loc = fb[1]
                                        compat_tag = 'r115'
                                        need_compat = True
                                        stats['fallback_layer_swaps'] += 1
                                        break
                        else:
                            fb = fallback_in_map(norm, us100_map, want_fcs=domain_fcs, min_frames=min_frames)
                            if fb is None and domain_fcs is not None:
                                fb = fallback_in_map(norm, us100_map, want_fcs=None, min_frames=min_frames)
                            if fb is not None:
                                swapped_path = fb[0]
                                stats['fallback_layer_swaps'] += 1
                            else:
                                fb_j = fallback_in_map(norm, jp90_map, want_fcs=None, min_frames=min_frames)
                                if fb_j is not None:
                                    norm = fb_j[0]
                                    loc = fb_j[1]
                                    compat_tag = 'jp90'
                                    need_compat = True
                                    stats['fallback_layer_swaps'] += 1

            if swapped_path is not None:
                if new_strings[i] != swapped_path:
                    new_strings[i] = swapped_path
                    strings_changed = True
            elif need_compat and loc is not None:
                cpath = make_compat_path(compat_tag, norm)
                if cpath not in compat_blobs:
                    compat_blobs[cpath] = read_img_blob(loc)
                    compat_src_counts[compat_tag] += 1
                if new_strings[i] != cpath:
                    new_strings[i] = cpath
                    strings_changed = True
            elif s != norm and ('sprite/' + s.replace('\\', '/').lower()) in us100_map:
                new_strings[i] = norm
                strings_changed = True

        if not need_downgrade and not strings_changed and not used_jp90 and not used_counterpart:
            out_bytes = src_bytes
        elif (used_jp90 or used_counterpart) and not need_downgrade and not strings_changed:
            out_bytes = chosen_bytes
        else:
            rep.strings = new_strings
            if strings_changed and not need_downgrade:
                stats['rewritten_paths_only'] += 1
            out_bytes = serialize_rep(rep, force_v14=need_downgrade)
            # Round-trip sanity check before writing
            rt = parse_rep(out_bytes)
            if rt.ver > 1.45:
                raise RuntimeError(f'{rel} round-trip still has v{rt.ver}')

        cur_live = live_path.read_bytes() if live_path.is_file() else b''
        if out_bytes != cur_live:
            _backup_file_once(live_path, bak_path)
            live_path.write_bytes(out_bytes)
            stats['files_written'] += 1

    compat_records, compat_npk_paths = build_compat_npks(compat_blobs, client_ip2)
    merged_records = base_records + compat_records
    etc_live = client_ip2 / 'NpkIndex.etc'
    cur_records = read_npk_index_etc(etc_live)
    etc_updated = False
    if cur_records != merged_records:
        write_npk_index_etc(etc_live, merged_records)
        etc_updated = True

    stats['compat_imgs_total'] = len(compat_blobs)
    stats['compat_imgs_by_source'] = compat_src_counts
    stats['compat_npks'] = [p.name for p in compat_npk_paths]
    stats['compat_bytes_mb'] = round(sum(len(b) for b in compat_blobs.values()) / 1048576, 2)
    stats['npk_index_updated'] = etc_updated
    return stats


def audit_client(
    client_dir: Path = DEFAULT_CLIENT_DIR,
    jp90_dir: Path = DEFAULT_JP90_DIR,
    r115_dirs: list[Path] = DEFAULT_R115_DIRS,
) -> dict:
    """Audit live US100 replays and `NpkIndex.etc` compat integrity."""
    client_replay = client_dir / 'Replay'
    client_ip2 = client_dir / 'ImagePacks2'
    npk_map = index_npk_directory(client_ip2)

    fc_cache: dict[str, int | None] = {}
    def live_fc(key: str) -> int | None:
        if key not in fc_cache:
            fc_cache[key] = read_img_frame_count(npk_map[key]) if key in npk_map else None
        return fc_cache[key]

    failures: list[str] = []
    skipped_v17_plus: list[str] = []
    skill_checked = 0
    extra_checked = 0
    compat_refs_broken = 0
    oob_count = 0
    missing_img_count = 0

    for rel in _collect_target_relpaths(client_replay):
        low = rel.lower()
        is_skill = low.startswith('skillreplay/')
        if is_skill:
            skill_checked += 1
        else:
            extra_checked += 1
        data = (client_replay / rel).read_bytes()
        if not data:
            failures.append(f'{rel}: 0-byte file')
            continue
        try:
            rep = parse_rep(data)
        except Exception as exc:
            failures.append(f'{rel}: parse error ({exc})')
            continue
        if rep.ver > 1.65:
            skipped_v17_plus.append(f'{rel} (v{rep.ver})')
            continue
        if rep.ver > 1.45:
            failures.append(f'{rel}: unsupported v{rep.ver}')
            continue
        try:
            tags = walk_header_tags(rep.hdr, rep.ver)
        except Exception as exc:
            failures.append(f'{rel}: invalid header ({exc})')
            continue
        bad_tags = [t for t, _ in tags if t >= 0x0D]
        if bad_tags:
            failures.append(f'{rel}: invalid header tag >= 0x0d ({bad_tags})')
        bad_ops = sorted({c[0] for _, c in rep.entries if c and c[0] > 20})
        if bad_ops:
            failures.append(f'{rel}: unsupported opcodes {bad_ops}')
        eids = {idx for idx, _ in rep.entries}
        for _, cids, _ in rep.frames:
            if not set(cids).issubset(eids):
                failures.append(f'{rel}: dangling dec1 entry ref')
                break
        for s in rep.strings:
            if s and s.lower().startswith('sprite/replay_compat/'):
                if s.lower() not in npk_map or live_fc(s.lower()) is None:
                    compat_refs_broken += 1
                    failures.append(f'{rel}: unresolved compat img {s}')
                    break
        if is_skill:
            usage = extract_img_frame_usage(rep)
            for sid, (_, max_fid) in usage.items():
                raw_s = rep.strings[sid]
                norm = normalize_img_ref(raw_s, npk_map)
                if not norm:
                    continue
                fc = live_fc(norm)
                if fc is None:
                    missing_img_count += 1
                elif max_fid >= fc:
                    oob_count += 1
                    failures.append(f'{rel}: OOB frame {max_fid} >= {fc} on {norm}')

    samples = {}
    for sample_rel in (
        'SkillReplay/Swordman/JumpAttackMulti.rep',
        'SkillReplay/Swordman/JumpPowerUp.rep',
        'SkillReplay/ATGunner/VeiledCut.rep',
        'SkillReplay/DSSwordman/DiabolicSlash.rep',
        'SkillReplay/Fighter/ChainAwakeningSkill.rep',
    ):
        rep = parse_rep((client_replay / sample_rel).read_bytes())
        compat_imgs = [s for s in rep.strings if s and s.lower().startswith('sprite/replay_compat/')]
        compat_missing = [s for s in compat_imgs if s.lower() not in npk_map or live_fc(s.lower()) is None]
        if compat_missing:
            failures.append(f'{sample_rel}: missing compat imgs {compat_missing[:3]}')
        usage = extract_img_frame_usage(rep)
        body_fcs: list[int | None] = []
        wpn_fcs: list[int | None] = []
        for sid in usage:
            norm = normalize_img_ref(rep.strings[sid], npk_map)
            if not norm:
                continue
            if '/avatar/skin/' in norm:
                body_fcs.append(live_fc(norm))
            elif '/weapon/' in norm:
                wpn_fcs.append(live_fc(norm))
        samples[sample_rel] = {
            'ver': rep.ver,
            'frames': len(rep.frames),
            'entries': len(rep.entries),
            'compat_imgs': len(compat_imgs),
            'compat_ok': len(compat_missing) == 0,
            'body_fcs': sorted({x for x in body_fcs if x is not None}),
            'weapon_fcs': sorted({x for x in wpn_fcs if x is not None}),
        }

    return {
        'skill_checked': skill_checked,
        'extra_checked': extra_checked,
        'failures': failures,
        'failure_count': len(failures),
        'oob_count': oob_count,
        'missing_img_count': missing_img_count,
        'skipped_v17_plus_count': len(skipped_v17_plus),
        'compat_refs_broken': compat_refs_broken,
        'samples': samples,
    }


def restore_backups(client_dir: Path = DEFAULT_CLIENT_DIR, backup_dir: Path = DEFAULT_BACKUP_DIR) -> dict:
    """Restore backed-up `NpkIndex.etc` and `.rep` files and remove compat NPKs."""
    client_ip2 = client_dir / 'ImagePacks2'
    restored_reps = 0
    bak_replay = backup_dir / 'Replay'
    if bak_replay.is_dir():
        for dp, _, fn in os.walk(bak_replay):
            for f in fn:
                src = Path(dp) / f
                rel = src.relative_to(bak_replay)
                dst = client_dir / 'Replay' / rel
                dst.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy2(src, dst)
                restored_reps += 1
    etc_bak = backup_dir / 'ImagePacks2' / 'NpkIndex.etc'
    if etc_bak.is_file():
        shutil.copy2(etc_bak, client_ip2 / 'NpkIndex.etc')
    removed = []
    for p in client_ip2.glob(f'{COMPAT_NPK_PREFIX}*.NPK'):
        p.unlink()
        removed.append(p.name)
    return {'restored_reps': restored_reps, 'removed_npks': removed}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--client-dir', type=Path, default=DEFAULT_CLIENT_DIR)
    parser.add_argument('--jp90-dir', type=Path, default=DEFAULT_JP90_DIR)
    parser.add_argument('--backup-dir', type=Path, default=DEFAULT_BACKUP_DIR)
    parser.add_argument('--apply', action='store_true')
    parser.add_argument('--audit', action='store_true')
    parser.add_argument('--restore', action='store_true')
    args = parser.parse_args(argv)

    if args.restore:
        res = restore_backups(args.client_dir, args.backup_dir)
        print('RESTORE:', res)
    if args.apply:
        res = apply_fixes(args.client_dir, args.jp90_dir, DEFAULT_R115_DIRS, args.backup_dir)
        print('APPLY:', res)
    if args.audit or (not args.apply and not args.restore):
        res = audit_client(args.client_dir, args.jp90_dir, DEFAULT_R115_DIRS)
        print('AUDIT:', res)
        return 1 if res['failure_count'] else 0
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
