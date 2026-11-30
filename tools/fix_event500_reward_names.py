# -*- coding: utf-8 -*-
"""Make the six Event 500 reward previews show the existing server grants.

Build a client-only Script.pvf candidate, then install it only with DFO closed.
The activity script, item definitions, actual grants, and save are not edited.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as ET

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
STAGE = ROOT / 'runtime' / 'event500-reward-names-20261130'
SERVER_REWARDS = ROOT / 'server-us100' / 'cmd' / 'wireprobe' / 'event_interactive_flow.go'
XUI = 'ui/event/20200709_forgeofsouls/upgrade_and_spec.xui'
STACKABLE_NAMES = 'string/stackable.uv.str'
EVT = 'event/upgradablestoneeventscript.evt'
OLD_PREVIEW_IDS = (10335748, 10335747, 10334958, 10335750, 10335749, 10335012)
NPK_NAME = 'sprite_live_event_kor_2022_0707_elfamplify.NPK'


def server_rewards(source: str) -> list[tuple[int, int]]:
    block = re.search(r'\bev500MilestoneRewards\s*=\s*map\[uint32\]eventRewardItem\s*\{(.*?)^\s*}',
                      source, re.M | re.S)
    if not block:
        raise ValueError('Event 500 server reward map not found')
    found = {}
    for row in block[1].splitlines():
        if not row.strip():
            continue
        m = re.fullmatch(r'\s*(\d+):\s*\{(\d+),\s*(\d+)}\s*,\s*', row)
        if not m:
            raise ValueError(f'unrecognized Event 500 reward row: {row!r}')
        idx, item, count = map(int, m.groups())
        if idx in found or item <= 0 or count <= 0:
            raise ValueError(f'invalid Event 500 reward row: {row!r}')
        found[idx] = (item, count)
    if not all(i in found for i in range(len(OLD_PREVIEW_IDS))):
        raise ValueError('Event 500 server reward map is missing a visible slot')
    return [found[i] for i in range(len(OLD_PREVIEW_IDS))]


def item_names(raw: bytes, required: set[int]) -> dict[int, str]:
    names = {}
    for m in re.finditer(r'^name_(\d+)>([^\r\n\x00]*)', raw.decode('utf-16-le').lstrip('\ufeff'), re.M):
        item = int(m[1])
        if item in required:
            if item in names:
                raise ValueError(f'duplicate item name {item}')
            names[item] = m[2].strip()
    if missing := required - names.keys():
        raise ValueError(f'item name keys missing in Script.pvf: {sorted(missing)}')
    return names


def _preview(root: ET.Element, idx: int) -> ET.Element:
    matches = [n for n in root.iter('IControl') if n.get('ID') == f'STR:spec_{idx}']
    items = matches[0].findall('ItemControl') if len(matches) == 1 else []
    if len(items) != 1 or items[0].get('IsToolTipVisible') != 'BOOL:true':
        raise ValueError(f'Event 500 reward control {idx} is missing or ambiguous')
    return items[0]


def patch_xui(raw: bytes, rewards: list[tuple[int, int]]) -> bytes:
    if len(rewards) != len(OLD_PREVIEW_IDS):
        raise ValueError('expected exactly six server-backed slots')
    text = raw.decode('utf-16-le')
    if not text.endswith('\x00') or '\x00' in text.rstrip('\x00'):
        raise ValueError('unexpected Event 500 XUI text terminator')
    parse = lambda value: ET.fromstring(value.lstrip('\ufeff').rstrip('\x00'))
    root = parse(text)
    for idx, (old, (item, count)) in enumerate(zip(OLD_PREVIEW_IDS, rewards, strict=True)):
        before = _preview(root, idx)
        original = {'ItemIndex': f'NUM:{old}', 'StackNumber': before.get('StackNumber'),
                    'IsVisibleStackNumber': before.get('IsVisibleStackNumber')}
        expected = {'ItemIndex': f'NUM:{item}', 'StackNumber': f'NUM:{count}',
                    'IsVisibleStackNumber': f'BOOL:{str(count > 1).lower()}'}
        if all(before.get(k) == v for k, v in expected.items()):
            continue
        if before.get('ItemIndex') != original['ItemIndex'] or not all(original.values()):
            raise ValueError(f'Event 500 reward preview {idx} changed upstream: {before.attrib}')
        pattern = (rf'(<IControl\b[^>]*\bID="STR:spec_{idx}"[^>]*>'
                   r'(?:\s*<(?!/?(?:IControl|ItemControl)\b)[^>]+/>)*\s*)'
                   r'(<ItemControl\b[^>]*>)')

        def patch_tag(m: re.Match[str]) -> str:
            tag = m[2]
            for field, target in expected.items():
                pin = f'{field}="{original[field]}"'
                if tag.count(pin) != 1:
                    raise ValueError(f'Event 500 reward preview slot {idx} has ambiguous {field}')
                tag = tag.replace(pin, f'{field}="{target}"')
            return m[1] + tag

        text, count_matches = re.subn(pattern, patch_tag, text)
        if count_matches != 1:
            raise ValueError(f'Event 500 reward preview slot {idx} cannot be rewritten exactly')
    after = parse(text)
    for idx, (item, count) in enumerate(rewards):
        old_elem, new_elem = _preview(root, idx), _preview(after, idx)
        want = dict(old_elem.attrib, ItemIndex=f'NUM:{item}', StackNumber=f'NUM:{count}',
                    IsVisibleStackNumber=f'BOOL:{str(count > 1).lower()}')
        if new_elem.attrib != want:
            raise ValueError(f'Event 500 preview read-back drift in slot {idx}')
    return text.encode('utf-16-le')


def _local_tools():
    sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]
    import core
    import live_resources as lr
    import mod_workshop
    return core, lr, mod_workshop


def _run(core, args: list[str]) -> str:
    env = dict(os.environ, GOGC='15')
    cmd = subprocess.run(args, cwd=core.SERVER, env=env, capture_output=True,
                         text=True, encoding='utf-8', errors='replace', timeout=360)
    if cmd.returncode != 0:
        raise RuntimeError((cmd.stderr or cmd.stdout)[-2500:])
    return cmd.stdout


def _entries(core, inner: Path, output: Path, paths: list[str]) -> dict[str, dict]:
    _run(core, [str(core.pre.GO_BIN), 'run', './cmd/pvfinspect', '-source', str(inner),
                '-output', str(output), '-files', ','.join(paths), '-tokens'])
    rows = core.read(output / 'exports.json')
    entries = {r['entry']['archive_path']: r for r in rows if 'entry' in r}
    if set(entries) != set(paths):
        raise ValueError(f'PVF entries not found: {set(paths) - set(entries)}')
    return entries


def _item_path(item: int) -> str:
    # Current Event 500 server grants use this pinned US100 stackable group.
    return f'stackable/50060001/{item}.stk'


def _verify_name_references(core, output: Path, rows: dict[str, dict], items: set[int]) -> None:
    for item in items:
        row = rows[_item_path(item)]
        ts = core.read(output / Path(row['raw_file']).with_suffix('.tokens.json'))
        pos = [i for i, t in enumerate(ts) if t.get('text') == '[name]']
        if len(pos) != 1 or pos[0] + 1 >= len(ts) or ts[pos[0] + 1].get('reference') != f'<13::name_{item}>':
            raise ValueError(f'item {item} does not reference its verified name key')


def build(stage: Path) -> dict:
    core, lr, workshop = _local_tools()
    client = core.pre.client_exe().parent.resolve()
    live = client / 'Script.pvf'
    stage.mkdir(parents=True, exist_ok=True)
    candidate = stage / 'Script.pvf'
    manifest = stage / 'preview-repair.json'
    if candidate.exists() or manifest.exists():
        raise ValueError('stage already has a candidate; use install or a new stage')
    live_sha = core.digest(live)
    rewards = server_rewards(SERVER_REWARDS.read_text(encoding='utf-8'))
    ids = {item for item, _ in rewards}
    paths = [XUI, STACKABLE_NAMES, EVT, 'map/common/(r)gate_seria.map', *map(_item_path, sorted(ids))]
    fp = lr.pvf_fingerprint(live)
    if not fp:
        raise ValueError('cannot identify live Script.pvf')
    archive = lr.ensure_inner_pvf(live, fp)
    before = stage / 'build-before'
    old = _entries(core, archive, before, paths)
    names = item_names((before / old[STACKABLE_NAMES]['raw_file']).read_bytes(), ids | set(OLD_PREVIEW_IDS))
    if not all(names[i] for i in ids) or any(names[i] for i in OLD_PREVIEW_IDS):
        raise ValueError('expected nonempty server-reward names and blank legacy preview names')
    _verify_name_references(core, before, old, ids)
    raw = (before / old[XUI]['raw_file']).read_bytes()
    patched = patch_xui(raw, rewards)
    if patched == raw or patch_xui(patched, rewards) != patched:
        raise ValueError('candidate XUI has no change or is not idempotent')
    overlay = stage / 'upgrade_and_spec.xui'
    # pvfmerge adds one UTF-16 NUL for XUI; keep all preceding code units.
    overlay.write_bytes(patched[:-2].decode('utf-16-le').encode('utf-8'))
    plan = stage / 'preview-plan.json'
    core.atomic(plan, {'layers': [{'path': XUI, 'source': str(overlay),
                                   'mod_id': 'ev500-reward-preview', 'priority': 0}]})
    merged = stage / 'preview.inner.pvf'
    report = json.loads(_run(core, [str(workshop._ensure_merger_binary()), '-source', str(archive),
                                    '-plan', str(plan), '-output', str(merged)]))
    if (report['replaced_files'], report['added_files'], report['changed_groups']) != (1, 0, 1):
        raise ValueError(f'PVF merge scope changed: {report}')
    after = stage / 'build-after'
    new = _entries(core, merged, after, paths)
    if (after / new[XUI]['raw_file']).read_bytes() != patched:
        raise ValueError('read-back XUI differs from the exact replacement, including terminator')
    if any(old[p]['raw_sha256'] != new[p]['raw_sha256'] for p in paths if p != XUI):
        raise ValueError('unexpected change outside Event 500 reward preview XUI')
    if fp['inner']:
        core.file_copy(merged, candidate)
        wrapped_sha = core.digest(candidate)
    else:
        wrapped_sha = workshop.rewrap_inner_to_client_pvf(merged, candidate, client)
    if core.digest(live) != live_sha or core.digest(candidate) != wrapped_sha:
        raise ValueError('candidate / source hash changed during build')
    meta = {'target': str(live), 'base_sha256': live_sha, 'candidate_sha256': wrapped_sha,
            'replace_only': XUI, 'merge': report, 'source_ref_check': True,
            'preserved': {p: old[p]['raw_sha256'] for p in paths if p != XUI},
            'preview_slots': [{'index': i, 'old_item': OLD_PREVIEW_IDS[i], 'new_item': item,
                               'count': count, 'name': names[item]}
                              for i, (item, count) in enumerate(rewards)]}
    core.atomic(manifest, meta)
    return meta


def install(stage: Path) -> dict:
    core, _, _ = _local_tools()
    if core.client_up():
        raise ValueError('先正常退出 DFO；不关闭客户端或服务端。')
    meta = core.read(stage / 'preview-repair.json')
    if server_rewards(SERVER_REWARDS.read_text(encoding='utf-8')) != [
        (row['new_item'], row['count']) for row in meta['preview_slots']
    ]:
        raise ValueError('server reward map changed since staging')
    live = (core.pre.client_exe().parent / 'Script.pvf').resolve()
    candidate = stage / 'Script.pvf'
    if str(live) != meta['target'] or core.digest(candidate) != meta['candidate_sha256']:
        raise ValueError('candidate or target path changed since staging')
    if core.digest(live) != meta['base_sha256']:
        raise ValueError('live Script.pvf changed since staging; rebuild from the current baseline')
    before = stage / 'before-live' / 'Script.pvf'
    if not before.exists():
        core.file_copy(live, before)
    if core.digest(before) != meta['base_sha256']:
        raise ValueError('rollback backup hash mismatch')
    protected = (live.parent / 'dstr.dat', live.parent / 'ImagePacks2' / NPK_NAME)
    hashes = {str(p): core.digest(p) for p in protected}
    with tempfile.NamedTemporaryFile(dir=live.parent, suffix='.event500.part', delete=False) as dest:
        tmp = Path(dest.name)
    try:
        shutil.copyfile(candidate, tmp)
        if core.digest(tmp) != meta['candidate_sha256'] or core.digest(live) != meta['base_sha256'] or core.client_up():
            raise ValueError('client or baseline changed before the atomic swap')
        tmp.replace(live)
    finally:
        tmp.unlink(missing_ok=True)
    if core.digest(live) != meta['candidate_sha256'] or hashes != {str(p): core.digest(p) for p in protected}:
        raise ValueError('live read-back or protected assets do not match')
    receipt = {'status': 'applied', 'target': str(live), 'sha256': meta['candidate_sha256'],
               'rollback': str(before), 'rollback_sha256': meta['base_sha256'],
               'protected_sha256': hashes, 'in_game_verified': False}
    core.atomic(stage / 'deployment-receipt.json', receipt)
    return receipt


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('action', choices=['build', 'install'])
    ap.add_argument('--stage', type=Path, default=STAGE)
    args = ap.parse_args()
    print(json.dumps({'build': build, 'install': install}[args.action](args.stage.resolve()),
                     ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
