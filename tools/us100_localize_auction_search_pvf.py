# -*- coding: utf-8 -*-
r"""Localize `etc/(r)iteminfo.dat` and `etc/weaponskiniteminfo.dat` inside US100 `Script.pvf`.

Root cause verified from `runtime/dump/DFO_unpacked.exe`:
  - `0x143a89e20 -> 0x14387af80 -> 0x14593b9f0` loads `etc/(R)itemInfo.dat`.
  - `0x143a89ea6 -> 0x14387b390` loads `etc/weaponskiniteminfo.dat`.
  - `0x1448354d0` matches auction keyword queries via `wcsstr` against those two
    in-memory tables (`0x14387b800`), NOT `string/*.uv.str`.
  - In stock US100 `Script.pvf`, those two tables contain 0 Simplified Chinese
    names (e.g. `3037` is `Clear Cube Fragment`), so Chinese searches find 0
    templates locally and show DSTR 60102 ("未找到搜索结果。") without sending CMD 186.

Usage:
  python tools/us100_localize_auction_search_pvf.py [--stage-only | --apply | --rollback]
"""
from __future__ import annotations

import argparse
import json
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

STK_UV_ENTRY = 'string/stackable.uv.str'
EQ_UV_ENTRY = 'string/equipment.uv.str'
CR_UV_ENTRY = 'string/creature.uv.str'
R_ITEMINFO_ENTRY = 'etc/(r)iteminfo.dat'
WEAPONSKIN_ENTRY = 'etc/weaponskiniteminfo.dat'

INSPECT_FILES = (
    STK_UV_ENTRY,
    EQ_UV_ENTRY,
    CR_UV_ENTRY,
    R_ITEMINFO_ENTRY,
    WEAPONSKIN_ENTRY,
)

STAGE_DIR = ROOT / 'runtime' / 'auction-search-pvf-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'auction-search-pvf-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'

ZH_RE = re.compile(r'[\u4e00-\u9fff]')
NAME_KEY_PREFIXES = ('name_', 'chn_name_', 'uv_name_')


def parse_uv_item_names(raw: bytes) -> dict[int, str]:
    """Parse `string/*.uv.str` UTF-16LE key>value entries into {item_id: name}.

    Strictly prefers `name_<id>` over `chn_name_<id>` and `uv_name_<id>`, ignoring
    blanks. Keeping per-table maps prevents low-ID cross-table collisions
    (e.g., Red Emblem `2050` in stackables vs Creature `2050`).
    """
    text = raw[2:].decode('utf-16-le', errors='ignore') if raw.startswith(b'\xff\xfe') else raw.decode('utf-16-le', errors='ignore')
    by_prio: dict[int, tuple[int, str]] = {}
    prio_map = {'name_': 0, 'chn_name_': 1, 'uv_name_': 2}
    for line in text.splitlines():
        if '>' not in line:
            continue
        k, v = line.split('>', 1)
        k = k.strip()
        v = v.strip()
        if not v:
            continue
        for prefix, prio in prio_map.items():
            if k.startswith(prefix):
                tail = k[len(prefix):]
                if tail.isdigit():
                    tid = int(tail)
                    cur = by_prio.get(tid)
                    if cur is None or prio < cur[0]:
                        by_prio[tid] = (prio, v)
                break
    return {tid: pair[1] for tid, pair in by_prio.items()}


def sanitize_backtick_text(value: str) -> str:
    """Make a string safe inside PVF backtick literals."""
    return value.replace('`', "'").replace('\r', '').replace('\n', '').replace('\x00', '')


def tokenize_dat_script(text: str) -> list[tuple[str, str]]:
    """Tokenize decoded PVF dat script into ('str'|'num', value) pairs."""
    tokens: list[tuple[str, str]] = []
    i = 0
    n = len(text)
    while i < n:
        ch = text[i]
        if ch in ' \t\r\n':
            i += 1
            continue
        if ch == '`':
            end = text.find('`', i + 1)
            if end < 0:
                raise ValueError(f'unterminated backtick string at offset {i}')
            tokens.append(('str', text[i + 1:end]))
            i = end + 1
            continue
        j = i
        while j < n and text[j] not in ' \t\r\n':
            j += 1
        tokens.append(('num', text[i:j]))
        i = j
    return tokens


def _in_range(val: int, lo: int, hi: int) -> bool:
    return lo <= val <= hi


def lookup_localized_iteminfo_name(
    tid: int,
    cat: int,
    orig_name: str,
    stk_names: dict[int, str],
    eq_names: dict[int, str],
    cr_names: dict[int, str],
) -> str:
    """Resolve localized Simplified Chinese name for one `etc/(r)iteminfo.dat` row."""
    if not orig_name.strip():
        return orig_name

    if tid < 0:
        key = -tid
        zh = eq_names.get(key) or stk_names.get(key)
        if not zh:
            return orig_name
        return zh if zh.startswith('魔法封印') else f'魔法封印 {zh}'

    if (
        _in_range(cat, 10000, 12999)
        or _in_range(cat, 15000, 18999)
        or _in_range(cat, 32000, 32999)
        or _in_range(cat, 35000, 35999)
    ):
        zh = eq_names.get(tid) or stk_names.get(tid)
    elif _in_range(cat, 14000, 14999):
        zh = stk_names.get(tid) or cr_names.get(tid) or eq_names.get(tid)
    else:
        zh = stk_names.get(tid) or eq_names.get(tid)

    return zh if zh else orig_name


def rewrite_r_iteminfo_script(
    text: str,
    stk_names: dict[int, str],
    eq_names: dict[int, str],
    cr_names: dict[int, str],
    expected_bin_tokens: int | None = None,
) -> tuple[str, dict]:
    """Rewrite `etc/(r)iteminfo.dat` decoded text with localized Chinese names."""
    tokens = tokenize_dat_script(text)
    if expected_bin_tokens is not None and len(tokens) != expected_bin_tokens:
        raise ValueError(f'(r)iteminfo.dat token mismatch: txt={len(tokens)}, bin={expected_bin_tokens}')
    if len(tokens) % 9 != 0:
        raise ValueError(f'(r)iteminfo.dat token count {len(tokens)} is not divisible by 9')

    lines: list[str] = []
    localized = 0
    kept_empty = 0
    unchanged = 0
    for off in range(0, len(tokens), 9):
        t_tid, t_rar, t_lvl, t_name, t_alias, t_cat, t_f6, t_f7, t_f8 = tokens[off:off + 9]
        if t_name[0] != 'str' or t_alias[0] != 'str':
            raise ValueError(f'(r)iteminfo.dat unexpected token kinds at row {off // 9}: {tokens[off:off + 9]}')
        tid = int(t_tid[1])
        cat = int(t_cat[1])
        orig_name = t_name[1]
        if not orig_name.strip():
            new_name = orig_name
            kept_empty += 1
        else:
            new_name = lookup_localized_iteminfo_name(tid, cat, orig_name, stk_names, eq_names, cr_names)
            if new_name != orig_name:
                localized += 1
            else:
                unchanged += 1
        safe_name = sanitize_backtick_text(new_name)
        safe_alias = sanitize_backtick_text(t_alias[1])
        lines.append(
            f'{t_tid[1]} {t_rar[1]} {t_lvl[1]} `{safe_name}` `{safe_alias}` '
            f'{t_cat[1]} {t_f6[1]} {t_f7[1]} {t_f8[1]}'
        )

    out_text = '\n'.join(lines) + '\n'
    return out_text, {
        'rows': len(lines),
        'tokens': len(tokens),
        'localized': localized,
        'kept_empty': kept_empty,
        'unchanged': unchanged,
    }


def rewrite_weaponskin_script(
    text: str,
    stk_names: dict[int, str],
    eq_names: dict[int, str],
    expected_bin_tokens: int | None = None,
) -> tuple[str, dict]:
    """Rewrite `etc/weaponskiniteminfo.dat` decoded text with localized Chinese names."""
    tokens = tokenize_dat_script(text)
    if expected_bin_tokens is not None and len(tokens) != expected_bin_tokens:
        raise ValueError(f'weaponskiniteminfo.dat token mismatch: txt={len(tokens)}, bin={expected_bin_tokens}')
    if len(tokens) % 5 != 0:
        raise ValueError(f'weaponskiniteminfo.dat token count {len(tokens)} is not divisible by 5')

    lines: list[str] = []
    localized = 0
    kept_empty = 0
    unchanged = 0
    for off in range(0, len(tokens), 5):
        t_tid, t_lvl, t_name, t_cat, t_f4 = tokens[off:off + 5]
        if t_name[0] != 'str':
            raise ValueError(f'weaponskiniteminfo.dat unexpected token kind at row {off // 5}: {tokens[off:off + 5]}')
        tid = int(t_tid[1])
        lvl = t_lvl[1]
        orig_name = t_name[1]
        if not orig_name.strip():
            new_name = orig_name
            kept_empty += 1
        else:
            zh = eq_names.get(tid) or stk_names.get(tid)
            if zh:
                new_name = f'Lv.{lvl} {zh}'
                localized += 1
            else:
                new_name = orig_name
                unchanged += 1
        safe_name = sanitize_backtick_text(new_name)
        lines.append(f'{t_tid[1]} {lvl} `{safe_name}` {t_cat[1]} {t_f4[1]}')

    out_text = '\n'.join(lines) + '\n'
    return out_text, {
        'rows': len(lines),
        'tokens': len(tokens),
        'localized': localized,
        'kept_empty': kept_empty,
        'unchanged': unchanged,
    }


def _extract_files(inner_pvf: Path, out_dir: Path, files: tuple[str, ...]) -> dict[str, dict]:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', ','.join(files),
            '-output', str(out_dir.resolve()),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=240,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 提取失败：' + (res.stderr or res.stdout or '')[-800:])

    out: dict[str, dict] = {}
    for idx, entry in enumerate(files):
        base = f'{idx:02d}-{Path(entry).name}'
        bf = out_dir / f'{base}.bin'
        tf = out_dir / f'{base}.txt'
        if not bf.is_file():
            raise FileNotFoundError(f'PVF 缺少条目：{entry}')
        item = {'bin': bf.read_bytes()}
        if tf.is_file():
            item['txt'] = tf.read_text(encoding='utf-8')
        out[entry] = item
    return out


def _index_r_iteminfo_rows(text: str) -> tuple[dict[int, str], int]:
    tokens = tokenize_dat_script(text)
    if len(tokens) % 9 != 0:
        raise ValueError(f'verified (r)iteminfo.dat token count invalid: {len(tokens)}')
    by_id: dict[int, str] = {}
    cjk_rows = 0
    for off in range(0, len(tokens), 9):
        tid = int(tokens[off][1])
        name = tokens[off + 3][1]
        by_id[tid] = name
        if ZH_RE.search(name):
            cjk_rows += 1
    return by_id, cjk_rows


def _index_weaponskin_rows(text: str) -> tuple[dict[int, str], int]:
    tokens = tokenize_dat_script(text)
    if len(tokens) % 5 != 0:
        raise ValueError(f'verified weaponskiniteminfo.dat token count invalid: {len(tokens)}')
    by_id: dict[int, str] = {}
    cjk_rows = 0
    for off in range(0, len(tokens), 5):
        tid = int(tokens[off][1])
        name = tokens[off + 2][1]
        by_id[tid] = name
        if ZH_RE.search(name):
            cjk_rows += 1
    return by_id, cjk_rows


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


def verify_merged_iteminfo(extracted: dict[str, dict], expected_r_bytes: int, expected_ws_bytes: int) -> dict:
    r_bin = extracted[R_ITEMINFO_ENTRY]['bin']
    ws_bin = extracted[WEAPONSKIN_ENTRY]['bin']
    if len(r_bin) != expected_r_bytes:
        raise RuntimeError(f'{R_ITEMINFO_ENTRY} 字节长度变化：{len(r_bin)} != {expected_r_bytes}')
    if len(ws_bin) != expected_ws_bytes:
        raise RuntimeError(f'{WEAPONSKIN_ENTRY} 字节长度变化：{len(ws_bin)} != {expected_ws_bytes}')

    r_map, r_cjk = _index_r_iteminfo_rows(extracted[R_ITEMINFO_ENTRY]['txt'])
    ws_map, ws_cjk = _index_weaponskin_rows(extracted[WEAPONSKIN_ENTRY]['txt'])

    if r_cjk < 75000:
        raise RuntimeError(f'{R_ITEMINFO_ENTRY} 中文词条数不足：{r_cjk} < 75000')
    if ws_cjk < 21000:
        raise RuntimeError(f'{WEAPONSKIN_ENTRY} 中文词条数不足：{ws_cjk} < 21000')

    spot_r = {
        3037: '无色小晶块',
        3600: '光之城主赛格哈特  卡片',
        101040221: '加持的密制追光剑',
        -116030312: '魔法封印 魔法铸灵武器 : 源力剑',
    }
    for tid, want in spot_r.items():
        got = r_map.get(tid)
        if got != want:
            raise RuntimeError(f'{R_ITEMINFO_ENTRY} 抽检失败 id={tid}: got={got!r}, want={want!r}')

    if r_map.get(2050) and ('SD' in r_map[2050] or '男魔法师' in r_map[2050]):
        raise RuntimeError(f'{R_ITEMINFO_ENTRY} ID 2050 发生跨表碰撞：{r_map[2050]!r}')

    if ws_map.get(27000) != 'Lv.1 破损的铁剑':
        raise RuntimeError(f'{WEAPONSKIN_ENTRY} 抽检失败 id=27000: got={ws_map.get(27000)!r}')

    return {'r_iteminfo_cjk': r_cjk, 'weaponskin_cjk': ws_cjk}


def build_and_apply(stage_only: bool = False, inner_override: Path | None = None) -> dict:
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
    merger = _ensure_merger_binary()

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        ext_dir = tmp / 'extracted'
        ext_dir.mkdir()
        extracted = _extract_files(inner_source, ext_dir, INSPECT_FILES)

        stk_names = parse_uv_item_names(extracted[STK_UV_ENTRY]['bin'])
        eq_names = parse_uv_item_names(extracted[EQ_UV_ENTRY]['bin'])
        cr_names = parse_uv_item_names(extracted[CR_UV_ENTRY]['bin'])

        r_bin_len = len(extracted[R_ITEMINFO_ENTRY]['bin'])
        ws_bin_len = len(extracted[WEAPONSKIN_ENTRY]['bin'])
        r_text, r_stats = rewrite_r_iteminfo_script(
            extracted[R_ITEMINFO_ENTRY]['txt'],
            stk_names, eq_names, cr_names,
            expected_bin_tokens=r_bin_len // 5,
        )
        ws_text, ws_stats = rewrite_weaponskin_script(
            extracted[WEAPONSKIN_ENTRY]['txt'],
            stk_names, eq_names,
            expected_bin_tokens=ws_bin_len // 5,
        )

        if r_stats['localized'] == 0 and ws_stats['localized'] == 0 and inner_override is None:
            verify_summary = verify_merged_iteminfo(extracted, r_bin_len, ws_bin_len)
            return {
                'status': 'already_localized',
                'sha256': before_sha,
                'stats': {'r_iteminfo': r_stats, 'weaponskin': ws_stats, 'verify': verify_summary},
            }

        r_out = tmp / 'r_iteminfo.dat'
        ws_out = tmp / 'weaponskiniteminfo.dat'
        r_out.write_text(r_text, encoding='utf-8')
        ws_out.write_text(ws_text, encoding='utf-8')

        layers = [
            {'path': R_ITEMINFO_ENTRY, 'source': str(r_out), 'mod_id': 'auction-search-zh', 'priority': 0},
            {'path': WEAPONSKIN_ENTRY, 'source': str(ws_out), 'mod_id': 'auction-search-zh', 'priority': 1},
        ]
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

        verify_dir = tmp / 'verify'
        verify_dir.mkdir()
        verified = _extract_files(merged_inner, verify_dir, (R_ITEMINFO_ENTRY, WEAPONSKIN_ENTRY))
        verify_summary = verify_merged_iteminfo(verified, r_bin_len, ws_bin_len)

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    stats = {
        'r_iteminfo': r_stats,
        'weaponskin': ws_stats,
        'verify': verify_summary,
    }

    if not stage_only and not core.client_up():
        backup_pvf = _backup_live_pvf(live_pvf, before_sha)
        core.file_copy(staged_pvf, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('写入 Script.pvf 校验失败')
        staged_pvf.unlink(missing_ok=True)
        STAGE_MANIFEST.unlink(missing_ok=True)
        new_fp = lr.pvf_fingerprint(live_pvf)
        refreshed_inner = live_pvf if (new_fp and new_fp.get('inner')) else lr.ensure_inner_pvf(live_pvf, new_fp)
        return {
            'status': 'installed',
            'backup_pvf': str(backup_pvf),
            'before_sha256': before_sha,
            'after_sha256': after_sha,
            'refreshed_inner_pvf': str(refreshed_inner),
            'merge_report': merge_report,
            'stats': stats,
        }

    core.atomic(STAGE_MANIFEST, {
        'live_pvf': str(live_pvf),
        'staged_pvf': str(staged_pvf),
        'before_sha256': before_sha,
        'after_sha256': after_sha,
        'stats': stats,
    })
    return {
        'status': 'staged_pending_client_close',
        'staged_pvf': str(staged_pvf),
        'before_sha256': before_sha,
        'after_sha256': after_sha,
        'merge_report': merge_report,
        'stats': stats,
    }


def main():
    ap = argparse.ArgumentParser(description='Localize auction iteminfo search tables in US100 Script.pvf')
    ap.add_argument('--stage-only', action='store_true', help='仅构建并校验证件，不覆盖运行中的 Script.pvf')
    ap.add_argument('--apply', action='store_true', help='构建并安装至 DFO Script.pvf（客户端未运行时生效）')
    ap.add_argument('--rollback', action='store_true', help='回滚至修复前备份的 Script.pvf')
    args = ap.parse_args()

    if args.rollback:
        result = rollback_live_pvf()
    else:
        result = build_and_apply(stage_only=args.stage_only and not args.apply)
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
