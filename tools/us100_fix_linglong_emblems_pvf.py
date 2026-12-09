# -*- coding: utf-8 -*-
r"""Add the missing 49 Exquisite (Linglong) and Blue Attack avatar emblems
(`490706338`..`490706386`) to US100 `Script.pvf` so `490708980`..`490708986` and
sibling emblem boxes can preview, select, open, display, and socket them cleanly.

Root cause verified from live capture (`events.jsonl`), `us100.db`, and `Script.pvf`:
  - `stackable/cash/chn_490708983.stk` (`玲珑徽章神秘礼盒`) and `chn_490708986.stk`
    (`玲珑徽章自选礼盒`) reference `490706338`..`490706360`, while sibling boxes
    (`490708980`..`490708985`, `490709076`..`490709079`, `490708922`, `490709054`,
    `490020114`, `490022693`, `490022724`) also reference `490706378`..`490706386`.
  - All 49 templates were absent from `list/stackable.lst` and had no `.stk` script
    entries in US100 `Script.pvf`, only commented Korean keys in `string/stackable.uv.str`
    and uncommented Korean keys in `string/stackable.translate.str`.

This tool creates all 49 `[avatar emblem]` scripts, registers them in `list/stackable.lst`,
adds Simplified Chinese localization in both `string/stackable.uv.str` and
`string/stackable.translate.str`, merges via `pvfmerge` with strict read-back
verification, backs up the previous `Script.pvf`, rewraps, and installs atomically.
"""
from __future__ import annotations

import argparse
from dataclasses import dataclass
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

STK_LST_ENTRY = 'list/stackable.lst'
STK_UV_ENTRY = 'string/stackable.uv.str'
STK_TR_ENTRY = 'string/stackable.translate.str'

STAGE_DIR = ROOT / 'runtime' / 'linglong-emblems-pvf-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'linglong-emblems-pvf-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'

KO_RE = re.compile(r'[\uac00-\ud7a3]')


@dataclass(frozen=True)
class EmblemSpec:
    template: int
    name_zh: str
    grade: int
    rarity: int
    icon_img: str
    icon_frame: int
    field_frame: int
    target_sockets: tuple[str, ...]
    enchant_lines: tuple[str, ...]
    fame_value: int
    icon_mark: tuple[str, int] | None = None

    @property
    def pvf_path(self) -> str:
        return f'stackable/cash/chn_{self.template}.stk'


# All 49 missing avatar emblem templates referenced by 490708980..490708986 and siblings.
# Stats follow US100 PVF [enchant] conventions:
#   - Single-value attributes emit 1 token (e.g. `[physical attack] 35`, `[stuck] -2.0`).
#   - Equipment/attack-range attributes emit 2 ints (e.g. `[equipment physical attack] 20 20`).
EMBLEM_SPECS: tuple[EmblemSpec, ...] = (
    # --- Red Linglong (490706338..490706342) ---
    EmblemSpec(490706338, '玲珑的红色徽章 [力量]', 4, 6, 'Item/emblem/emblem_red.img', 11, 0, ('[A socket]',), ('[physical attack]\n35',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706339, '玲珑的红色徽章 [智力]', 4, 6, 'Item/emblem/emblem_red.img', 3, 0, ('[A socket]',), ('[magical attack]\n35',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706340, '玲珑的红色徽章 [体力]', 4, 6, 'Item/emblem/emblem_red.img', 15, 0, ('[A socket]',), ('[physical defense]\n35',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706341, '玲珑的红色徽章 [精神]', 4, 6, 'Item/emblem/emblem_red.img', 7, 0, ('[A socket]',), ('[magical defense]\n35',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706342, '玲珑的红色徽章 [所有属性]', 4, 6, 'Item/emblem/emblem_red.img', 19, 0, ('[A socket]',), ('[physical attack]\n15', '[physical defense]\n15', '[magical attack]\n15', '[magical defense]\n15'), 56, ('Item/IconMark.img', 182)),
    # --- Yellow Linglong (490706343..490706347) ---
    EmblemSpec(490706343, '玲珑的黄色徽章 [施放速度]', 4, 6, 'Item/emblem/emblem_yellow.img', 11, 1, ('[B socket]',), ('[cast speed]\n30',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706344, '玲珑的黄色徽章 [硬直]', 4, 6, 'Item/emblem/emblem_yellow.img', 3, 1, ('[B socket]',), ('[hit recovery]\n105',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706345, '玲珑的黄色徽章 [HP恢复]', 4, 6, 'Item/emblem/emblem_yellow.img', 15, 1, ('[B socket]',), ('[HP regen speed]\n84',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706346, '玲珑的黄色徽章 [攻击速度]', 4, 6, 'Item/emblem/emblem_yellow.img', 7, 1, ('[B socket]',), ('[attack speed]\n20',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706347, '玲珑的黄色徽章 [MP恢复]', 4, 6, 'Item/emblem/emblem_yellow.img', 19, 1, ('[B socket]',), ('[MP regen speed]\n18',), 56, ('Item/IconMark.img', 182)),
    # --- Green Linglong (490706348..490706352) ---
    EmblemSpec(490706348, '玲珑的绿色徽章 [物理暴击]', 4, 6, 'Item/emblem/emblem_green.img', 11, 2, ('[C socket]',), ('[physical critical hit]\n4',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706349, '玲珑的绿色徽章 [HP MAX]', 4, 6, 'Item/emblem/emblem_green.img', 3, 2, ('[C socket]',), ('[HP MAX]\n240',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706350, '玲珑的绿色徽章 [魔法暴击]', 4, 6, 'Item/emblem/emblem_green.img', 15, 2, ('[C socket]',), ('[magical critical hit]\n4',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706351, '玲珑的绿色徽章 [MP MAX]', 4, 6, 'Item/emblem/emblem_green.img', 7, 2, ('[C socket]',), ('[MP MAX]\n240',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706352, '玲珑的绿色徽章 [回避率]', 4, 6, 'Item/emblem/emblem_green.img', 19, 2, ('[C socket]',), ('[stuck resistance]\n20',), 56, ('Item/IconMark.img', 182)),
    # --- Blue Linglong (490706353..490706360) ---
    EmblemSpec(490706353, '玲珑的蓝色徽章 [命中率]', 4, 6, 'Item/emblem/emblem_blue.img', 11, 3, ('[D socket]',), ('[stuck]\n-2.0',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706354, '玲珑的蓝色徽章 [移动速度]', 4, 6, 'Item/emblem/emblem_blue.img', 3, 3, ('[D socket]',), ('[move speed]\n20',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706355, '玲珑的蓝色徽章 [物理防御]', 4, 6, 'Item/emblem/emblem_blue.img', 15, 3, ('[D socket]',), ('[equipment physical defense]\n880 880',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706356, '玲珑的蓝色徽章 [跳跃力]', 4, 6, 'Item/emblem/emblem_blue.img', 7, 3, ('[D socket]',), ('[jump power]\n20',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706357, '玲珑的蓝色徽章 [魔法防御]', 4, 6, 'Item/emblem/emblem_blue.img', 19, 3, ('[D socket]',), ('[equipment magical defense]\n880 880',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706358, '玲珑的蓝色徽章 [物理攻击力]', 4, 6, 'Item/emblem/emblem_blue.img', 11, 3, ('[D socket]',), ('[equipment physical attack]\n20 20',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706359, '玲珑的蓝色徽章 [魔法攻击力]', 4, 6, 'Item/emblem/emblem_blue.img', 3, 3, ('[D socket]',), ('[equipment magical attack]\n20 20',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706360, '玲珑的蓝色徽章 [独立攻击力]', 4, 6, 'Item/emblem/emblem_blue.img', 19, 3, ('[D socket]',), ('[separate attack]\n20 20',), 56, ('Item/IconMark.img', 182)),
    # --- Multi Linglong (490706361..490706363) ---
    EmblemSpec(490706361, '玲珑的彩色徽章 [所有状态抗性]', 4, 6, 'Item/emblem/emblem_multi.img', 3, 11, ('[A socket]', '[B socket]', '[C socket]', '[D socket]'), ('[all activestatus resistance]\n8',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706362, '玲珑的彩色徽章 [负重上限]', 4, 6, 'Item/emblem/emblem_multi.img', 7, 11, ('[A socket]', '[B socket]', '[C socket]', '[D socket]'), ('[inventory limit]\n5000',), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706363, '玲珑的彩色徽章 [所有属性抗性]', 4, 6, 'Item/emblem/emblem_multi.img', 11, 11, ('[A socket]', '[B socket]', '[C socket]', '[D socket]'), ('[all elemental resistance]\n8',), 56, ('Item/IconMark.img', 182)),
    # --- Dual Linglong (490706364..490706377) ---
    EmblemSpec(490706364, '玲珑的双重徽章 [力量 + HP MAX]', 4, 6, 'Item/emblem/emblem_multi.img', 26, 11, ('[A socket]', '[C socket]'), ('[physical attack]\n20', '[HP MAX]\n120'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706365, '玲珑的双重徽章 [力量 + MP MAX]', 4, 6, 'Item/emblem/emblem_multi.img', 27, 11, ('[A socket]', '[C socket]'), ('[physical attack]\n20', '[MP MAX]\n120'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706366, '玲珑的双重徽章 [智力 + HP MAX]', 4, 6, 'Item/emblem/emblem_multi.img', 28, 11, ('[A socket]', '[C socket]'), ('[magical attack]\n20', '[HP MAX]\n120'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706367, '玲珑的双重徽章 [智力 + MP MAX]', 4, 6, 'Item/emblem/emblem_multi.img', 29, 11, ('[A socket]', '[C socket]'), ('[magical attack]\n20', '[MP MAX]\n120'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706368, '玲珑的双重徽章 [力量 + 物理暴击]', 4, 6, 'Item/emblem/emblem_multi.img', 30, 11, ('[A socket]', '[C socket]'), ('[physical attack]\n20', '[physical critical hit]\n2.2'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706369, '玲珑的双重徽章 [智力 + 魔法暴击]', 4, 6, 'Item/emblem/emblem_multi.img', 31, 11, ('[A socket]', '[C socket]'), ('[magical attack]\n20', '[magical critical hit]\n2.2'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706370, '玲珑的双重徽章 [力量 + 回避率]', 4, 6, 'Item/emblem/emblem_multi.img', 32, 11, ('[A socket]', '[C socket]'), ('[physical attack]\n20', '[stuck resistance]\n11'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706371, '玲珑的双重徽章 [智力 + 回避率]', 4, 6, 'Item/emblem/emblem_multi.img', 33, 11, ('[A socket]', '[C socket]'), ('[magical attack]\n20', '[stuck resistance]\n11'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706372, '玲珑的双重徽章 [攻击速度 + 移动速度]', 4, 6, 'Item/emblem/emblem_multi.img', 34, 11, ('[B socket]', '[D socket]'), ('[attack speed]\n11', '[move speed]\n11'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706373, '玲珑的双重徽章 [攻击速度 + 命中率]', 4, 6, 'Item/emblem/emblem_multi.img', 35, 11, ('[B socket]', '[D socket]'), ('[attack speed]\n11', '[stuck]\n-1.1'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706374, '玲珑的双重徽章 [施放速度 + 移动速度]', 4, 6, 'Item/emblem/emblem_multi.img', 36, 11, ('[B socket]', '[D socket]'), ('[cast speed]\n15', '[move speed]\n11'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706375, '玲珑的双重徽章 [施放速度 + 命中率]', 4, 6, 'Item/emblem/emblem_multi.img', 37, 11, ('[B socket]', '[D socket]'), ('[cast speed]\n15', '[stuck]\n-1.1'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706376, '玲珑的双重徽章 [硬直 + 移动速度]', 4, 6, 'Item/emblem/emblem_multi.img', 38, 11, ('[B socket]', '[D socket]'), ('[hit recovery]\n55', '[move speed]\n11'), 56, ('Item/IconMark.img', 182)),
    EmblemSpec(490706377, '玲珑的双重徽章 [硬直 + 命中率]', 4, 6, 'Item/emblem/emblem_multi.img', 39, 11, ('[B socket]', '[D socket]'), ('[hit recovery]\n55', '[stuck]\n-1.1'), 56, ('Item/IconMark.img', 182)),
    # --- Bright / Splendid / Glittering Blue Phys/Mag/Indep Attack (490706378..490706386) ---
    EmblemSpec(490706378, '闪耀的蓝色徽章 [物理攻击力]', 1, 1, 'Item/emblem/emblem_blue.img', 9, 3, ('[D socket]',), ('[equipment physical attack]\n6 6',), 16, ('Item/IconMark.img', 23)),
    EmblemSpec(490706379, '闪耀的蓝色徽章 [魔法攻击力]', 1, 1, 'Item/emblem/emblem_blue.img', 1, 3, ('[D socket]',), ('[equipment magical attack]\n6 6',), 16, ('Item/IconMark.img', 23)),
    EmblemSpec(490706380, '闪耀的蓝色徽章 [独立攻击力]', 1, 1, 'Item/emblem/emblem_blue.img', 17, 3, ('[D socket]',), ('[separate attack]\n6 6',), 16, ('Item/IconMark.img', 23)),
    EmblemSpec(490706381, '华丽的蓝色徽章 [物理攻击力]', 2, 2, 'Item/emblem/emblem_blue.img', 10, 3, ('[D socket]',), ('[equipment physical attack]\n10 10',), 24, None),
    EmblemSpec(490706382, '华丽的蓝色徽章 [魔法攻击力]', 2, 2, 'Item/emblem/emblem_blue.img', 2, 3, ('[D socket]',), ('[equipment magical attack]\n10 10',), 24, None),
    EmblemSpec(490706383, '华丽的蓝色徽章 [独立攻击力]', 2, 2, 'Item/emblem/emblem_blue.img', 18, 3, ('[D socket]',), ('[separate attack]\n10 10',), 24, None),
    EmblemSpec(490706384, '灿烂的蓝色徽章 [物理攻击力]', 3, 3, 'Item/emblem/emblem_blue.img', 11, 3, ('[D socket]',), ('[equipment physical attack]\n15 15',), 35, ('Item/IconMark.img', 34)),
    EmblemSpec(490706385, '灿烂的蓝色徽章 [魔法攻击力]', 3, 3, 'Item/emblem/emblem_blue.img', 3, 3, ('[D socket]',), ('[equipment magical attack]\n15 15',), 35, ('Item/IconMark.img', 34)),
    EmblemSpec(490706386, '灿烂的蓝色徽章 [独立攻击力]', 3, 3, 'Item/emblem/emblem_blue.img', 19, 3, ('[D socket]',), ('[separate attack]\n15 15',), 35, ('Item/IconMark.img', 34)),
)


def render_emblem_script(spec: EmblemSpec) -> str:
    """Render one PVF `.stk` source script compatible with `pvfmerge` compileScriptText."""
    lines = [
        '[name]',
        f'<13::chn_name_{spec.template}>',
        '[grade]',
        str(spec.grade),
        '[rarity]',
        str(spec.rarity),
        '[usable job]',
        '`[all]`',
        '[/usable job]',
        '[attach type]',
        '`[account]`',
        '[minimum level]',
        '1',
        '[icon]',
        f'`{spec.icon_img}` {spec.icon_frame}',
    ]
    if spec.icon_mark is not None:
        mark_img, mark_frame = spec.icon_mark
        lines.extend(['[icon mark]', f'`{mark_img}` {mark_frame}'])
    lines.extend([
        '[field image]',
        f'`Item/field_emblem.img` {spec.field_frame}',
        '[stackable type]',
        '`[avatar emblem]` 0',
        '[move wav]',
        '`JEWEL_TOUCH`',
        '[enchant]',
        *spec.enchant_lines,
        '[fame value]',
        str(spec.fame_value),
        '[/enchant]',
        '[avatar emblem target type]',
        ' '.join(f'`{s}`' for s in spec.target_sockets),
        '[/avatar emblem target type]',
        '[stack limit]',
        '1000',
    ])
    return '\n'.join(lines) + '\n'


def render_lst_overlay() -> str:
    return '\n'.join(f'{s.template} `{s.pvf_path}`' for s in EMBLEM_SPECS) + '\n'


def render_str_overlay() -> str:
    lines: list[str] = []
    for s in EMBLEM_SPECS:
        lines.append(f'chn_name_{s.template}>{s.name_zh}')
        lines.append(f'name_{s.template}>{s.name_zh}')
    return '\n'.join(lines) + '\n'


def _verify_merged_entries(inner_pvf: Path) -> dict:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')

    check_files = [
        STK_LST_ENTRY,
        STK_UV_ENTRY,
        STK_TR_ENTRY,
        EMBLEM_SPECS[0].pvf_path,
        EMBLEM_SPECS[21].pvf_path,  # 490706359
        EMBLEM_SPECS[-1].pvf_path,  # 490706386
    ]
    with tempfile.TemporaryDirectory(prefix='.verify-linglong-') as td:
        out_dir = Path(td)
        res = subprocess.run(
            [
                str(go_bin), 'run', './cmd/pvfinspect',
                '-source', str(inner_pvf),
                '-files', ','.join(check_files),
                '-tokens',
                '-output', str(out_dir),
            ],
            cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
            creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
        )
        if res.returncode != 0:
            raise RuntimeError('pvfinspect 校验失败：' + (res.stderr or res.stdout or '')[-600:])

        lst_txt = (out_dir / '00-stackable.lst.txt').read_text(encoding='utf-8')
        ids_in_lst = {int(m.group(1)): m.group(2) for m in re.finditer(r'(\d+)\s+`([^`]+)`', lst_txt)}
        missing_lst = [s.template for s in EMBLEM_SPECS if ids_in_lst.get(s.template) != s.pvf_path]
        if missing_lst:
            raise RuntimeError(f'stackable.lst 校验失败，缺失或路径不匹配: {missing_lst}')

        for idx, str_name in ((1, 'stackable.uv.str'), (2, 'stackable.translate.str')):
            bin_bytes = (out_dir / f'{idx:02d}-{str_name}.bin').read_bytes()
            if not bin_bytes.endswith(b'\x00\x00\x00\x00') or '\x00' in bin_bytes[:-4].decode('utf-16-le'):
                raise RuntimeError(f'{str_name} UTF-16LE 双 NUL 终止符异常')
            txt = (out_dir / f'{idx:02d}-{str_name}.txt').read_text(encoding='utf-8')
            kv = {}
            for line in txt.splitlines():
                if '>' in line:
                    k, v = line.split('>', 1)
                    kv[k] = v
            for s in EMBLEM_SPECS:
                for key in (f'chn_name_{s.template}', f'name_{s.template}'):
                    got = kv.get(key)
                    if got != s.name_zh:
                        raise RuntimeError(f'{str_name} 缺少或值错误 {key}: got={got!r}, want={s.name_zh!r}')
                    if KO_RE.search(got):
                        raise RuntimeError(f'{str_name} {key} 含残留韩文: {got!r}')

        sample_359_toks = json.loads((out_dir / '04-chn_490706359.stk.tokens.json').read_text(encoding='utf-8'))
        tags = {t.get('text') for t in sample_359_toks if t.get('type') == 3}
        for req_tag in ('[name]', '[rarity]', '[enchant]', '[equipment magical attack]', '[fame value]', '[avatar emblem target type]'):
            if req_tag not in tags:
                raise RuntimeError(f'490706359 tokens 缺少关键标签 {req_tag}')

        return {
            'verified_lst_count': len(EMBLEM_SPECS),
            'verified_samples': [EMBLEM_SPECS[0].template, EMBLEM_SPECS[21].template, EMBLEM_SPECS[-1].template],
        }


def _backup_live_pvf(live_pvf: Path, before_sha: str) -> Path:
    BACKUP_DIR.mkdir(parents=True, exist_ok=True)
    backup_pvf = BACKUP_DIR / 'Script.pvf.bak'
    if not backup_pvf.is_file():
        core.file_copy(live_pvf, backup_pvf)
        core.atomic(BACKUP_MANIFEST, {
            'live_pvf': str(live_pvf),
            'backup_pvf': str(backup_pvf),
            'original_sha256': before_sha,
            'original_size': live_pvf.stat().st_size,
        })
    return backup_pvf


def rollback_live_pvf() -> dict:
    if core.client_up():
        raise RuntimeError('检测到 DFO.exe 正在运行，请先关闭游戏客户端再回滚 Script.pvf')
    if not BACKUP_MANIFEST.is_file():
        raise FileNotFoundError(f'未找到备份清单：{BACKUP_MANIFEST}')
    meta = core.read(BACKUP_MANIFEST)
    backup_pvf = Path(meta['backup_pvf'])
    live_pvf = Path(meta['live_pvf'])
    expected = meta['original_sha256']
    if not backup_pvf.is_file():
        raise FileNotFoundError(f'未找到备份文件：{backup_pvf}')
    if core.digest(backup_pvf) != expected:
        raise RuntimeError('备份 Script.pvf 校验和不匹配，中止回滚')
    core.file_copy(backup_pvf, live_pvf)
    if core.digest(live_pvf) != expected:
        raise RuntimeError('回滚写入后校验和不匹配')
    return {'status': 'rolled_back', 'live_pvf': str(live_pvf), 'sha256': expected}


def build_and_apply(stage_only: bool = False, verify_only: bool = False, inner_override: Path | None = None) -> dict:
    client_dir = core.pre.client_exe().parent
    live_pvf = client_dir / 'Script.pvf'
    if not live_pvf.is_file():
        raise FileNotFoundError(f'未找到客户端 Script.pvf：{live_pvf}')

    before_sha = core.digest(live_pvf)
    fp = lr.pvf_fingerprint(live_pvf)
    is_inner = bool(fp and fp.get('inner'))
    inner_source = (
        Path(inner_override).resolve()
        if inner_override is not None
        else (live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp))
    )

    if verify_only:
        verify_info = _verify_merged_entries(inner_source)
        return {'status': 'verified', 'sha256': before_sha, 'inner_pvf': str(inner_source), **verify_info}

    merger = _ensure_merger_binary()
    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        layers = []
        prio = 0
        for s in EMBLEM_SPECS:
            stk_file = tmp / f'chn_{s.template}.stk'
            stk_file.write_text(render_emblem_script(s), encoding='utf-8')
            layers.append({'path': s.pvf_path, 'source': str(stk_file), 'mod_id': 'linglong-emblems', 'priority': prio})
            prio += 1

        lst_file = tmp / 'stackable.lst'
        lst_file.write_text(render_lst_overlay(), encoding='utf-8')
        layers.append({'path': STK_LST_ENTRY, 'source': str(lst_file), 'mod_id': 'linglong-emblems', 'priority': prio})
        prio += 1

        str_text = render_str_overlay()
        for entry_path, fname in ((STK_UV_ENTRY, 'stackable.uv.str'), (STK_TR_ENTRY, 'stackable.translate.str')):
            sf = tmp / fname
            sf.write_text(str_text, encoding='utf-8')
            layers.append({'path': entry_path, 'source': str(sf), 'mod_id': 'linglong-emblems', 'priority': prio})
            prio += 1

        plan_file = tmp / 'plan.json'
        plan_file.write_text(json.dumps({'layers': layers}, ensure_ascii=False), encoding='utf-8')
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
        merge_report = json.loads((res.stdout or '{}').strip().splitlines()[-1])

        verify_info = _verify_merged_entries(merged_inner)

        # Keep an inner cache copy so server catalog tools (`cmd/boosterimport`) can read directly.
        cached_inner = STAGE_DIR / 'merged.inner.pvf'
        core.file_copy(merged_inner, cached_inner)

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    result_base = {
        'emblems_count': len(EMBLEM_SPECS),
        'before_sha256': before_sha,
        'after_sha256': after_sha,
        'cached_inner_pvf': str(cached_inner),
        'merge_report': merge_report,
        **verify_info,
    }

    if not stage_only and not core.client_up():
        backup_pvf = _backup_live_pvf(live_pvf, before_sha)
        core.file_copy(staged_pvf, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('写入 Script.pvf 校验失败')
        staged_pvf.unlink(missing_ok=True)
        STAGE_MANIFEST.unlink(missing_ok=True)
        return {
            'status': 'installed',
            'backup_pvf': str(backup_pvf),
            **result_base,
        }

    core.atomic(STAGE_MANIFEST, {
        'live_pvf': str(live_pvf),
        'staged_pvf': str(staged_pvf),
        **result_base,
    })
    return {
        'status': 'staged_pending_client_close',
        'staged_pvf': str(staged_pvf),
        **result_base,
    }


def main():
    p = argparse.ArgumentParser(description='Add missing 49 Linglong and Blue Attack avatar emblems to US100 Script.pvf')
    p.add_argument('--stage-only', action='store_true', help='Build and verify without replacing live Script.pvf')
    p.add_argument('--verify-only', action='store_true', help='Verify live Script.pvf already contains all 49 emblems')
    p.add_argument('--rollback', action='store_true', help='Restore original Script.pvf from backup')
    p.add_argument('--inner-source', type=Path, default=None, help='Optional baseline inner PVF path')
    args = p.parse_args()
    if args.rollback:
        result = rollback_live_pvf()
    else:
        result = build_and_apply(stage_only=args.stage_only, verify_only=args.verify_only, inner_override=args.inner_source)
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
