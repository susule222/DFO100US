# -*- coding: utf-8 -*-
"""Fix Arad Pass Season 11 Mission Tab Red X by embedding missing frames into
`sprite_interface2_ui_aradpass.NPK` in-place (preserving NpkIndex.etc offsets/sizes
and all 41 existing localized frames) and rebinding the 14 controls in
`Script.pvf` (`live/event/kor/2022/1103_newaradpass/aradpass.xui`).
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import struct
import subprocess
import sys
import tempfile
import zlib
from pathlib import Path

TOOLS_DIR = Path(__file__).resolve().parent
ROOT = TOOLS_DIR.parent
sys.path[:0] = [str(TOOLS_DIR / 'atelier'), str(TOOLS_DIR)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402
from sprites import KEY, _pixels, index as npk_index  # noqa: E402
import us100_arad_pass_mission_frames as mission_art  # noqa: E402

STOCK_NPK_NAME = 'sprite_interface2_ui_aradpass.NPK'
STOCK_IMG_KEY = 'sprite/interface2/ui/aradpass/aradpass.img'
STOCK_IMG_XUI_PATH = 'interface2/ui/aradpass/aradpass.img'
SUPPLEMENT_NPK_NAME = mission_art.NEW_PACK
SUPPLEMENT_IMG_KEY = 'sprite/' + mission_art.NEW_IMG
ARADPASS_XUI_ENTRY = 'live/event/kor/2022/1103_newaradpass/aradpass.xui'

BACKUP_DIR = ROOT / 'runtime' / 'aradpass-redx-backup'
STAGE_DIR = ROOT / 'runtime' / 'aradpass-redx-stage'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'

TARGET_FRAME_COUNT = 46  # 0..40 existing localized + 41..43 stubs + 44 exp + 45 cover
EXP_FRAME_INDEX = 44
COVER_FRAME_INDEX = 45


def parse_img_v2_lenient(data: bytes) -> list[dict]:
    """Parse IMG v2 frames and tolerate trailing NUL padding after pixel payloads."""
    if len(data) < 32 or data[:16] != b'Neople Img File\0':
        raise ValueError('not a Neople Img File')
    table_size, res1, version, count = struct.unpack_from('<4I', data, 16)
    if version != 2 or count > 4096 or table_size > 36 * count or 32 + table_size > len(data):
        raise ValueError(f'unsupported IMG header: ver={version} count={count} table={table_size}')
    pos = 32
    pixels = 32 + table_size
    frames: list[dict] = []
    for i in range(count):
        if pos + 8 > 32 + table_size:
            raise ValueError(f'frame {i} header truncated')
        kind, comp = struct.unpack_from('<II', data, pos)
        if kind == 17:
            frames.append({'kind': 17, 'link': comp, 'meta': data[pos:pos + 8], 'raw': b''})
            pos += 8
            continue
        if kind not in (14, 15, 16) or pos + 36 > 32 + table_size:
            raise ValueError(f'frame {i} unsupported kind={kind}')
        _, _, w, h, size, x, y, cw, ch = struct.unpack_from('<IIIIIiiII', data, pos)
        if size > len(data) - pixels:
            raise ValueError(f'frame {i} payload truncated ({size} > {len(data) - pixels})')
        frames.append({
            'kind': kind,
            'comp': comp,
            'w': w,
            'h': h,
            'x': x,
            'y': y,
            'cw': cw,
            'ch': ch,
            'meta': data[pos:pos + 36],
            'raw': data[pixels:pixels + size],
        })
        pos += 36
        pixels += size
    if pos != 32 + table_size:
        raise ValueError(f'unexpected metadata end {pos} != {32 + table_size}')
    if any(b != 0 for b in data[pixels:]):
        raise ValueError('non-zero trailing bytes after IMG payload')
    return frames


def encode_rgba_frame(rgba_bytes: bytes, w: int, h: int, x: int = 0, y: int = 0, cw: int | None = None, ch: int | None = None) -> dict:
    """Encode RGBA pixels into an IMG v2 fmt=16 comp=6 (ARGB8888 + zlib-9) frame."""
    if cw is None:
        cw = w
    if ch is None:
        ch = h
    if len(rgba_bytes) != w * h * 4:
        raise ValueError(f'RGBA byte count mismatch: {len(rgba_bytes)} != {w * h * 4}')
    # Convert RGBA -> BGRA for IMG v2 fmt=16 (8888 ARGB little-endian)
    bgra = bytearray(len(rgba_bytes))
    bgra[0::4] = rgba_bytes[2::4]
    bgra[1::4] = rgba_bytes[1::4]
    bgra[2::4] = rgba_bytes[0::4]
    bgra[3::4] = rgba_bytes[3::4]
    comp = zlib.compress(bytes(bgra), level=9)
    meta = struct.pack('<IIIIIiiII', 16, 6, w, h, len(comp), x, y, cw, ch)
    return {
        'kind': 16,
        'comp': 6,
        'w': w,
        'h': h,
        'x': x,
        'y': y,
        'cw': cw,
        'ch': ch,
        'meta': meta,
        'raw': comp,
    }


def decode_frame_rgba(fr: dict) -> tuple[int, int, bytes]:
    if fr['kind'] == 17:
        raise ValueError('cannot decode link frame pixels')
    img = _pixels(fr['kind'], fr['comp'], fr['w'], fr['h'], fr['raw']).convert('RGBA')
    return img.width, img.height, img.tobytes()


def load_mission_row_frames(packs_dir: Path) -> tuple[dict, dict]:
    """Load 22x11 exp label (frame 0) and 552x34 cover (frame 1) from supplement NPK or font fallback."""
    sup_path = packs_dir / SUPPLEMENT_NPK_NAME
    if sup_path.is_file():
        members = npk_index(sup_path)
        key = SUPPLEMENT_IMG_KEY.casefold()
        if key in members:
            off, sz = members[key]
            with sup_path.open('rb') as fp:
                fp.seek(off)
                raw = fp.read(sz)
            frs = parse_img_v2_lenient(raw)
            if len(frs) >= 2 and frs[0]['kind'] != 17 and frs[1]['kind'] != 17:
                return frs[0], frs[1]
    font = Path(os.environ.get('WINDIR', r'C:\Windows')) / 'Fonts' / 'msyh.ttc'
    exp_im, cover_im = mission_art.art(font)
    return (
        encode_rgba_frame(exp_im.convert('RGBA').tobytes(), exp_im.width, exp_im.height),
        encode_rgba_frame(cover_im.convert('RGBA').tobytes(), cover_im.width, cover_im.height),
    )


def _repack_img_v2(frames: list[dict], target_size: int) -> bytes:
    """Losslessly serialize frames into IMG v2 within `target_size`, zero-padding trailing slack."""
    work = []
    for fr in frames:
        if fr['kind'] == 17:
            work.append({'meta': struct.pack('<II', 17, fr['link']), 'raw': b''})
        else:
            work.append(dict(fr))

    def build_blob(items: list[dict]) -> bytes:
        table = b''.join(it['meta'] for it in items)
        body = b''.join(it['raw'] for it in items)
        return b'Neople Img File\0' + struct.pack('<4I', len(table), 0, 2, len(items)) + table + body

    blob = build_blob(work)
    if len(blob) > target_size:
        # Losslessly recompress comp==6 frames at zlib level 9 (largest first).
        indices = sorted(
            (i for i, it in enumerate(work) if 'comp' in it and it['comp'] == 6),
            key=lambda i: len(work[i]['raw']),
            reverse=True,
        )
        for i in indices:
            fr = work[i]
            raw_px = zlib.decompress(fr['raw'])
            best = zlib.compress(raw_px, level=9)
            if len(best) < len(fr['raw']):
                fr['raw'] = best
                fr['meta'] = struct.pack(
                    '<IIIIIiiII', fr['kind'], fr['comp'], fr['w'], fr['h'], len(best), fr['x'], fr['y'], fr['cw'], fr['ch']
                )
        blob = build_blob(work)

    if len(blob) > target_size:
        raise RuntimeError(f'repacked aradpass.img ({len(blob)} bytes) exceeds exact slot ({target_size} bytes)')
    if len(blob) < target_size:
        blob += b'\x00' * (target_size - len(blob))
    return blob


def patch_aradpass_npk_bytes(orig_npk: bytes, exp_frame: dict, cover_frame: dict) -> tuple[bytes, bool]:
    """Patch `aradpass.img` in-place inside `sprite_interface2_ui_aradpass.NPK`.

    Preserves 100% of NPK size, directory table, 32-byte header SHA-256,
    and all NpkIndex.etc member offsets/sizes.
    """
    if len(orig_npk) < 20 or orig_npk[:16] != b'NeoplePack_Bill\0':
        raise ValueError('invalid NPK header')
    count = struct.unpack_from('<I', orig_npk, 16)[0]
    target_off = None
    target_sz = None
    for i in range(count):
        pos = 20 + i * 264
        off, sz = struct.unpack_from('<II', orig_npk, pos)
        enc = orig_npk[pos + 8:pos + 264]
        name = bytes(enc[j] ^ KEY[j] for j in range(256)).split(b'\x00', 1)[0].decode('latin1')
        if name.casefold() == STOCK_IMG_KEY.casefold():
            target_off, target_sz = off, sz
            break
    if target_off is None or target_sz is None:
        raise ValueError(f'{STOCK_IMG_KEY} missing from {STOCK_NPK_NAME}')

    orig_img = orig_npk[target_off:target_off + target_sz]
    frames = parse_img_v2_lenient(orig_img)

    want_exp = decode_frame_rgba(exp_frame)
    want_cover = decode_frame_rgba(cover_frame)
    if len(frames) >= TARGET_FRAME_COUNT and frames[EXP_FRAME_INDEX]['kind'] != 17 and frames[COVER_FRAME_INDEX]['kind'] != 17:
        if decode_frame_rgba(frames[EXP_FRAME_INDEX]) == want_exp and decode_frame_rgba(frames[COVER_FRAME_INDEX]) == want_cover:
            return orig_npk, False

    if len(frames) < 41:
        raise ValueError(f'unexpected aradpass.img frame count {len(frames)} (< 41)')

    # Preserve frames 0..40 losslessly, set/pad 41..43 as 1x1 transparent stubs, 44=exp, 45=cover, plus any trailing frames (>=46).
    base_frames = list(frames[:41])
    stub = encode_rgba_frame(b'\x00\x00\x00\x00', 1, 1)
    while len(base_frames) < EXP_FRAME_INDEX:
        base_frames.append(stub)
    base_frames.append(encode_rgba_frame(want_exp[2], want_exp[0], want_exp[1], exp_frame.get('x', 0), exp_frame.get('y', 0), exp_frame.get('cw', want_exp[0]), exp_frame.get('ch', want_exp[1])))
    base_frames.append(encode_rgba_frame(want_cover[2], want_cover[0], want_cover[1], cover_frame.get('x', 0), cover_frame.get('y', 0), cover_frame.get('cw', want_cover[0]), cover_frame.get('ch', want_cover[1])))
    if len(frames) > TARGET_FRAME_COUNT:
        base_frames.extend(frames[TARGET_FRAME_COUNT:])

    repacked = _repack_img_v2(base_frames, target_sz)
    out = bytearray(orig_npk)
    out[target_off:target_off + target_sz] = repacked
    # Sanity readback on repacked slice
    rt = parse_img_v2_lenient(bytes(out[target_off:target_off + target_sz]))
    if len(rt) != len(base_frames):
        raise RuntimeError(f'round-trip frame count mismatch: {len(rt)}')
    if decode_frame_rgba(rt[EXP_FRAME_INDEX]) != want_exp or decode_frame_rgba(rt[COVER_FRAME_INDEX]) != want_cover:
        raise RuntimeError('round-trip frame pixel mismatch on 44/45')
    return bytes(out), True


_CONTROL_TAG_RE = re.compile(r'<CNUIControlImage\b[^>]*?>')
_ID_ATTR_RE = re.compile(r'\bID="STR:((?:MissionExpImage|missionCover)([0-6]))"')
_IMAGEPACK_ATTR_RE = re.compile(r'(\bImagePack=")[^"]*(")')
_IMAGEINDEX_ATTR_RE = re.compile(r'(\bimageIndex=")[^"]*(")')


def patch_aradpass_xui_bytes(raw_xui: bytes) -> tuple[bytes, int]:
    """Rebind MissionExpImage0..6 -> frame 44 and missionCover0..6 -> frame 45 in aradpass.img."""
    if raw_xui.startswith(b'\xff\xfe') or raw_xui.startswith(b'\xfe\xff'):
        raise ValueError('unexpected BOM in aradpass.xui')
    text = raw_xui.decode('utf-16-le')
    seen_ids: set[str] = set()
    changed_count = 0

    def repl(match: re.Match[str]) -> str:
        nonlocal changed_count
        tag = match.group(0)
        id_m = _ID_ATTR_RE.search(tag)
        if not id_m:
            return tag
        ctrl_id = id_m.group(1)
        seen_ids.add(ctrl_id)
        want_idx = str(EXP_FRAME_INDEX if ctrl_id.startswith('MissionExpImage') else COVER_FRAME_INDEX)
        new_tag = _IMAGEPACK_ATTR_RE.sub(rf'\g<1>STR:{STOCK_IMG_XUI_PATH}\g<2>', tag, count=1)
        new_tag = _IMAGEINDEX_ATTR_RE.sub(rf'\g<1>NUM:{want_idx}\g<2>', new_tag, count=1)
        if new_tag != tag:
            changed_count += 1
        return new_tag

    patched_text = _CONTROL_TAG_RE.sub(repl, text)
    expected_ids = {f'MissionExpImage{i}' for i in range(7)} | {f'missionCover{i}' for i in range(7)}
    if seen_ids != expected_ids:
        missing = sorted(expected_ids - seen_ids)
        raise ValueError(f'aradpass.xui missing mission image controls: {missing}')
    if 'us100_legacy516_mission_row' in patched_text:
        raise ValueError('aradpass.xui still contains us100_legacy516_mission_row reference')
    has_nul_term = raw_xui.endswith(b'\x00\x00') and '\x00' not in text.rstrip('\x00')
    if changed_count == 0 and has_nul_term:
        return raw_xui, 0
    if changed_count == 0 and not has_nul_term:
        changed_count = 14
    body = patched_text.rstrip('\x00') + '\x00'
    return body.encode('utf-16-le'), changed_count


def _extract_xui(inner_pvf: Path, out_dir: Path) -> bytes:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', ARADPASS_XUI_ENTRY,
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 提取失败：' + (res.stderr or res.stdout or '')[-600:])
    return (out_dir / '00-aradpass.xui.bin').read_bytes()


def _backup_file(path: Path, digest_hex: str) -> None:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    target = BACKUP_DIR / f'{path.name}.{digest_hex[:16]}.bak'
    if not target.exists():
        core.file_copy(path, target)


def run_fix(*, apply: bool = False, stage_only: bool = False) -> dict:
    client_dir = core.pre.client_dir()
    if client_dir is None:
        raise FileNotFoundError('未找到 US100 客户端目录')
    packs_dir = client_dir / 'ImagePacks2'
    stock_npk = packs_dir / STOCK_NPK_NAME
    live_pvf = client_dir / 'Script.pvf'
    if not stock_npk.is_file():
        raise FileNotFoundError(f'缺少 NPK：{stock_npk}')
    if not live_pvf.is_file():
        raise FileNotFoundError(f'缺少 Script.pvf：{live_pvf}')

    # 1. Inspect NPK
    orig_npk = stock_npk.read_bytes()
    npk_before_sha = hashlib.sha256(orig_npk).hexdigest()
    exp_frame, cover_frame = load_mission_row_frames(packs_dir)
    new_npk, npk_changed = patch_aradpass_npk_bytes(orig_npk, exp_frame, cover_frame)

    # 2. Inspect Script.pvf
    pvf_before_sha = core.digest(live_pvf)
    fp = lr.pvf_fingerprint(live_pvf)
    is_inner = bool(fp and fp.get('inner'))
    inner_source = live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp)

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        ext = tmp / 'ext'
        ext.mkdir()
        raw_xui = _extract_xui(inner_source, ext)
        new_xui, xui_changed = patch_aradpass_xui_bytes(raw_xui)

        if not npk_changed and xui_changed == 0:
            return {
                'status': 'already_patched',
                'npk_sha256': npk_before_sha,
                'pvf_sha256': pvf_before_sha,
            }
        if not apply and not stage_only:
            return {
                'status': 'needs_patch',
                'npk_changed': npk_changed,
                'xui_controls_changed': xui_changed,
                'npk_sha256': npk_before_sha,
                'pvf_sha256': pvf_before_sha,
            }

        pvf_after_sha = pvf_before_sha
        staged_pvf = STAGE_DIR / 'Script.pvf'
        if xui_changed > 0:
            merger = _ensure_merger_binary()
            xui_ov = tmp / '00-aradpass.xui'
            # pvfmerge compiles .xui overlays from UTF-8 text into UTF-16LE + trailing NUL.
            xui_ov.write_bytes(new_xui.decode('utf-16-le').rstrip('\x00').encode('utf-8'))
            plan_file = tmp / 'plan.json'
            plan_file.write_text(json.dumps({
                'layers': [{'path': ARADPASS_XUI_ENTRY, 'source': str(xui_ov), 'mod_id': 'aradpass-redx', 'priority': 0}]
            }), encoding='utf-8')
            merged_inner = tmp / 'merged.inner.pvf'
            env = dict(os.environ)
            env['GOGC'] = '10'
            res = subprocess.run(
                [str(merger), '-source', str(inner_source), '-plan', str(plan_file), '-output', str(merged_inner)],
                cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
                creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=600,
            )
            if res.returncode != 0:
                raise RuntimeError('pvfmerge 失败：' + (res.stderr or res.stdout or '')[-800:])
            vdir = tmp / 'verify'
            vdir.mkdir()
            v_xui = _extract_xui(merged_inner, vdir)
            if not v_xui.endswith(b'\x00\x00') or '\x00' in v_xui[:-2].decode('utf-16-le'):
                raise RuntimeError('合并后 aradpass.xui UTF-16LE NUL 终止符异常')
            _, v_rem = patch_aradpass_xui_bytes(v_xui)
            if v_rem != 0 or v_xui.decode('utf-16-le').rstrip('\x00') != new_xui.decode('utf-16-le').rstrip('\x00'):
                raise RuntimeError('合并后 aradpass.xui 校验不匹配')
            if is_inner:
                core.file_copy(merged_inner, staged_pvf)
                pvf_after_sha = core.digest(staged_pvf)
            else:
                pvf_after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

        if npk_changed:
            _backup_file(stock_npk, npk_before_sha)
        if xui_changed > 0:
            _backup_file(live_pvf, pvf_before_sha)

        if stage_only or core.client_up():
            staged_npk = STAGE_DIR / STOCK_NPK_NAME
            if npk_changed:
                staged_npk.write_bytes(new_npk)
            core.atomic(STAGE_MANIFEST, {
                'target_npk': str(stock_npk),
                'staged_npk': str(staged_npk) if npk_changed else None,
                'target_pvf': str(live_pvf),
                'staged_pvf': str(staged_pvf) if xui_changed > 0 else None,
                'pvf_sha256': pvf_after_sha if xui_changed > 0 else None,
            })
            return {
                'status': 'staged',
                'reason': 'DFO.exe is running' if core.client_up() else 'stage_only',
                'npk_changed': npk_changed,
                'xui_controls_changed': xui_changed,
            }

        npk_after_sha = npk_before_sha
        if npk_changed:
            tmp_npk = stock_npk.with_suffix('.NPK.tmp')
            tmp_npk.write_bytes(new_npk)
            os.replace(tmp_npk, stock_npk)
            npk_after_sha = core.digest(stock_npk)
        if xui_changed > 0:
            core.file_copy(staged_pvf, live_pvf)
            if core.digest(live_pvf) != pvf_after_sha:
                raise RuntimeError('写入 Script.pvf 校验和不匹配')
            staged_pvf.unlink(missing_ok=True)
        STAGE_MANIFEST.unlink(missing_ok=True)
        return {
            'status': 'applied',
            'npk_before_sha256': npk_before_sha,
            'npk_after_sha256': npk_after_sha,
            'pvf_before_sha256': pvf_before_sha,
            'pvf_after_sha256': pvf_after_sha,
            'xui_controls_changed': xui_changed,
        }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description='Fix Arad Pass Season 11 Mission Tab Red X sprites')
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument('--apply', action='store_true', help='Apply patch to live NPK and Script.pvf')
    mode.add_argument('--check', action='store_true', help='Check patch status without writing')
    mode.add_argument('--stage-only', action='store_true', help='Build and stage patched files without overwriting live')
    args = parser.parse_args(argv)
    res = run_fix(apply=args.apply, stage_only=args.stage_only)
    print(json.dumps(res, ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
