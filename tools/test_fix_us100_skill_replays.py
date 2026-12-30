# -*- coding: utf-8 -*-
"""Unit tests for tools/fix_us100_skill_replays.py."""
from __future__ import annotations

import binascii
from pathlib import Path
import struct
import sys
import tempfile
import unittest
import zlib

TOOLS_DIR = Path(__file__).resolve().parent
sys.path[:0] = [str(TOOLS_DIR), str(TOOLS_DIR / 'atelier')]

import fix_us100_skill_replays as fx  # noqa: E402
from sprites import index as npk_index  # noqa: E402


def _build_synthetic_v15_rep() -> bytes:
    """Construct a minimal valid v1.5 .rep with valid tag sequence, sparse IDs, op 30..33, sparse strings."""
    # Sequential tags: 0x02 (1+16), 0x0c (1+128), 0x0d (1+1) -> 148 bytes total
    hdr = b'\x02' + (b'\x00' * 16) + b'\x0c' + (b'\x00' * 128) + b'\x0d\x00'

    # Commands: sparse indices 10 (op=0), 25 (op=30, droppable), 40 (op=3), 99 (op=33, droppable)
    cmd0 = bytes([0]) + b'\x01\x02\x03' + b'\x00' * 12  # 16 bytes
    cmd1 = bytes([30]) + b'\x00' * 7  # 8 bytes
    cmd2 = bytes([3]) + b'\xaa\xbb\xcc' + b'\x11' * 43  # 47 bytes
    cmd3 = bytes([33]) + b'\x22' * 11  # 12 bytes
    cmds = [(10, cmd0), (25, cmd1), (40, cmd2), (99, cmd3)]

    dec1 = (
        struct.pack('<II', 0, 16)
        + struct.pack('<4I', 10, 25, 40, 99)
        + struct.pack('<I', 4)
        + b'\x78\x56\x34\x12'
        + struct.pack('<II', 33, 8)
        + struct.pack('<2I', 40, 99)
        + struct.pack('<I', 4)
        + b'\xef\xcd\xab\x89'
    )

    dec2_parts = [struct.pack('<I', len(cmds))]
    for idx, c in cmds:
        dec2_parts.append(struct.pack('<IH', idx, len(c)) + c)
    # Sparse string table: [None, 'Sprite/foo.img', None, 'Interface/WindowCommon.img']
    dec2_parts.append(struct.pack('<I', 4))
    dec2_parts.append(b'\x00')
    s1 = b'Sprite/foo.img'
    dec2_parts.append(b'\x01' + struct.pack('<H', len(s1)) + s1 + b'\x00')
    dec2_parts.append(b'\x00')
    s3 = b'Interface/WindowCommon.img'
    dec2_parts.append(b'\x01' + struct.pack('<H', len(s3)) + s3 + b'\x00')

    z1 = zlib.compress(dec1)
    z2 = zlib.compress(b''.join(dec2_parts))
    payload = struct.pack('<BfBI', 1, 1.5, 0, len(hdr)) + bytes(hdr) + struct.pack('<I', len(z1)) + z1 + struct.pack('<I', len(z2)) + z2
    crc = binascii.crc32(payload) & 0xFFFFFFFF
    return struct.pack('<II', crc, len(payload)) + payload


def _make_fake_img(frame_count: int) -> bytes:
    return b'Neople Img File\0' + struct.pack('<4I', 36, 0, 2, frame_count) + (b'\x00' * 36)


class TestSkillReplayFix(unittest.TestCase):
    def test_npk_index_etc_round_trip(self):
        records = [
            ('imagepacks2/sprite_a.NPK', [('sprite/a/1.img', 316, 100), ('sprite/a/2.img', 416, 200)]),
            ('imagepacks2/sprite_compat.NPK', [('sprite/replay_compat/jp90/test.img', 316, 512)]),
        ]
        with tempfile.TemporaryDirectory() as td:
            p = Path(td) / 'NpkIndex.etc'
            fx.write_npk_index_etc(p, records)
            rt = fx.read_npk_index_etc(p)
            self.assertEqual(rt, records)

    def test_v15_to_v14_downgrade_and_string_preserve(self):
        raw = _build_synthetic_v15_rep()
        rep = fx.parse_rep(raw)
        self.assertEqual(rep.ver, 1.5)
        self.assertEqual(rep.strings, [None, 'Sprite/foo.img', None, 'Interface/WindowCommon.img'])

        rep.strings[1] = 'sprite/replay_compat/r115/foo.img'
        out = fx.serialize_rep(rep, force_v14=True)
        rt = fx.parse_rep(out)
        self.assertEqual(rt.ver, 1.4)
        self.assertEqual(len(rt.hdr), 146)
        self.assertEqual([t for t, _ in fx.walk_header_tags(rt.hdr, rt.ver)], [2, 12])
        # Only op <= 20 kept and renumbered 0, 1
        self.assertEqual(rt.entries[0][0], 0)
        self.assertEqual(rt.entries[0][1][0], 0)
        self.assertEqual(rt.entries[1][0], 1)
        self.assertEqual(rt.entries[1][1][0], 3)
        self.assertEqual(len(rt.entries), 2)
        # Frame command IDs remapped cleanly while pos_data preserved untouched
        self.assertEqual(rt.frames[0], (0, [0, 1], b'\x78\x56\x34\x12'))
        self.assertEqual(rt.frames[1], (33, [1], b'\xef\xcd\xab\x89'))
        # String slot indices preserved!
        self.assertEqual(rt.strings, ['', 'sprite/replay_compat/r115/foo.img', '', 'Interface/WindowCommon.img'])

    def test_v14_xor_delta_and_string_rewrite_roundtrip(self):
        raw_v15 = _build_synthetic_v15_rep()
        v14_bytes = fx.serialize_rep(fx.parse_rep(raw_v15), force_v14=True)
        rep = fx.parse_rep(v14_bytes)
        # Duplicate an opcode of equal length to exercise XOR delta serialization
        same_len_cmd = bytes([3]) + b'\x55' * 46
        rep.entries.append((2, same_len_cmd))
        rep.strings[1] = 'sprite/replay_compat/jp90/bar.img'
        out = fx.serialize_rep(rep, force_v14=False)
        rt = fx.parse_rep(out)
        self.assertEqual(rt.entries[2], (2, same_len_cmd))
        self.assertEqual(rt.strings[1], 'sprite/replay_compat/jp90/bar.img')

    def test_build_compat_npk_and_sprites_index_compat(self):
        blobs = {
            'sprite/replay_compat/jp90/test_a.img': _make_fake_img(210),
            'sprite/replay_compat/r115/test_b.img': _make_fake_img(179),
        }
        with tempfile.TemporaryDirectory() as td:
            ip2 = Path(td)
            recs, npk_paths = fx.build_compat_npks(blobs, ip2, max_shard_bytes=1024 * 1024)
            self.assertEqual(len(npk_paths), 1)
            npk_map = npk_index(npk_paths[0])
            self.assertEqual(set(npk_map.keys()), set(blobs.keys()))
            for k, orig in blobs.items():
                self.assertEqual(fx.read_img_blob((npk_paths[0], *npk_map[k])), orig)
                self.assertEqual(fx.read_img_frame_count((npk_paths[0], *npk_map[k])), 210 if 'jp90' in k else 179)
            etc = ip2 / 'NpkIndex.etc'
            fx.write_npk_index_etc(etc, recs)
            idx_map = fx.index_npk_directory(ip2)
            self.assertEqual(set(idx_map.keys()), set(blobs.keys()))

    def test_real_replay_samples_roundtrip(self):
        samples = [
            Path(r'D:\DNF\client\100US\DFO\Replay\SkillReplay\Swordman\JumpAttackMulti.rep'),
            Path(r'D:\DNF\client\100US\DFO\Replay\SkillReplay\Swordman\JumpPowerUp.rep'),
            Path(r'D:\DNF\client\DNF_JP_90\Replay\SkillReplay\Swordman\JumpAttackMulti.rep'),
            Path(r'D:\DNF\client\DNF_JP_90\Replay\SkillReplay\ATGunner\VeiledCut.rep'),
        ]
        for p in samples:
            if not p.is_file():
                continue
            rep = fx.parse_rep(p.read_bytes())
            out = fx.serialize_rep(rep, force_v14=(rep.ver > 1.45))
            rt = fx.parse_rep(out)
            self.assertLessEqual(rt.ver, 1.45)
            self.assertEqual(len(rt.frames), len(rep.frames))

    def test_extract_img_frame_usage_masks_flags(self):
        cmd63 = bytearray(63)
        cmd63[0] = 0
        struct.pack_into('<II', cmd63, 20, 1, 0x00010007)  # sid=1, fid=7 with high-word flag
        cmd79 = bytearray(79)
        cmd79[0] = 0
        struct.pack_into('<II', cmd79, 32, 1, 154)         # sid=1, fid=154
        cmd47 = bytearray(47)
        cmd47[0] = 3
        struct.pack_into('<II', cmd47, 8, 2, 0x00020003)   # sid=2, fid=3 with high-word flag
        rep = fx.RepFile(
            b8=1,
            ver_raw=1.4,
            ver=1.4,
            b13=0,
            hdr=b'\x02' + struct.pack('<H', 2024) + (b'\x00' * 14),
            frames=[],
            entries=[(0, bytes(cmd63)), (1, bytes(cmd79)), (2, bytes(cmd47))],
            strings=['unused', 'sprite/a.img', 'sprite/b.img'],
        )
        self.assertEqual(fx.extract_img_frame_usage(rep), {1: (7, 154), 2: (3, 3)})
        self.assertEqual(fx.extract_recording_year(rep), 2024)

    def test_pre_renewal_fighter_not_classified_as_post_renewal(self):
        cmd79 = bytearray(79)
        cmd79[0] = 0
        struct.pack_into('<II', cmd79, 32, 0, 154)
        skin = 'sprite/character/fighter/equipment/avatar/skin/ft_body0004.img'
        rep = fx.RepFile(
            b8=1,
            ver_raw=1.4,
            ver=1.4,
            b13=0,
            hdr=b'\x02' + struct.pack('<H', 2024) + (b'\x00' * 14),
            frames=[],
            entries=[(0, bytes(cmd79))],
            strings=[skin],
        )
        usage = fx.extract_img_frame_usage(rep)
        year = fx.extract_recording_year(rep)
        is_post, fcs, pre_fc = fx.is_post_renewal_sprite_domain(rep, usage, skin, year)
        self.assertFalse(is_post)
        self.assertEqual(fcs, (161,))
        self.assertEqual(pre_fc, 161)

    def test_layer_fallback_matches_suffix_and_frame_count(self):
        with tempfile.TemporaryDirectory() as td:
            ip2 = Path(td)
            blobs = {
                'sprite/character/swordman/equipment/weapon/sswd/sswd0000b.img': _make_fake_img(179),
                'sprite/character/swordman/equipment/weapon/sswd/sswd9999b.img': _make_fake_img(242),
                'sprite/character/swordman/equipment/weapon/sswd/sswd0000c.img': _make_fake_img(179),
                'sprite/character/swordman/equipment/weapon/beamswd/beamswd0000b2.img': _make_fake_img(242),
                'sprite/character/swordman/equipment/weapon/beamswd/beamswd0100b2.img': _make_fake_img(179),
            }
            _, npk_paths = fx.build_compat_npks(blobs, ip2, prefix='test_', max_shard_bytes=1024 * 1024)
            npk_map = {k: (npk_paths[0], off, sz) for k, (off, sz) in npk_index(npk_paths[0]).items()}
            fb_sswd = fx.find_layer_fallback(
                'sprite/character/swordman/equipment/weapon/sswd/sswd5905b.img',
                npk_map,
                want_fcs=(179,),
            )
            self.assertIsNotNone(fb_sswd)
            self.assertEqual(fb_sswd[0], 'sprite/character/swordman/equipment/weapon/sswd/sswd0000b.img')
            fb_beam = fx.find_layer_fallback(
                'sprite/character/swordman/equipment/weapon/beamswd/beamswd0303b2.img',
                npk_map,
                want_fcs=(242,),
            )
            self.assertIsNotNone(fb_beam)
            self.assertEqual(fb_beam[0], 'sprite/character/swordman/equipment/weapon/beamswd/beamswd0000b2.img')

    def test_live_diabolic_slash_and_chain_awakening_consistency(self):
        client_dir = fx.DEFAULT_CLIENT_DIR
        ip2 = client_dir / 'ImagePacks2'
        replay_dir = client_dir / 'Replay'
        if not (ip2 / 'NpkIndex.etc').is_file():
            self.skipTest('live client not present')
        npk_map = fx.index_npk_directory(ip2)
        for rel, want_body, want_wpn in (
            ('SkillReplay/DSSwordman/DiabolicSlash.rep', {179}, {179}),
            ('SkillReplay/Fighter/ChainAwakeningSkill.rep', {161}, {161}),
        ):
            rep = fx.parse_rep((replay_dir / rel).read_bytes())
            self.assertLessEqual(rep.ver, 1.45)
            usage = fx.extract_img_frame_usage(rep)
            body_fcs: set[int] = set()
            wpn_fcs: set[int] = set()
            for sid, (_, max_fid) in usage.items():
                norm = fx.normalize_img_ref(rep.strings[sid], npk_map)
                if not norm:
                    continue
                fc = fx.read_img_frame_count(npk_map[norm]) if norm in npk_map else None
                self.assertIsNotNone(fc, f'{rel}: missing {norm}')
                self.assertLess(max_fid, fc, f'{rel}: OOB {max_fid} >= {fc} on {norm}')
                if '/avatar/skin/' in norm:
                    body_fcs.add(fc)
                elif '/weapon/' in norm:
                    wpn_fcs.add(fc)
            self.assertEqual(body_fcs, want_body, f'{rel} body_fcs mismatch')
            self.assertEqual(wpn_fcs, want_wpn, f'{rel} weapon_fcs mismatch')


if __name__ == '__main__':
    unittest.main()
