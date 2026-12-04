# -*- coding: utf-8 -*-
"""Prepare the isolated Halloween NPC/date and optional zh-CN XUI PVF."""
from __future__ import annotations

import argparse
import json
import os
from datetime import datetime
from pathlib import Path
import subprocess
import tempfile

import fix_event_detail_ui as event_ui
import fix_seria_event_npcs as room_npcs
import us100_halloween_ui_cn as cn
import us100_legacy_activity_text as lotus_cn
import core
import live_resources as lr
from mod_workshop import rewrap_inner_to_client_pvf

ROOT = Path(__file__).resolve().parent.parent
MAP = room_npcs.MAP_ENTRY
EVT = 'live/event/kor/2022/1027_halloween/dokkeabihalloweenevent.evt'
NPC = 'npc/100001806_event_sau.npc'
EVENT_OBJECT = 'event/eventobject.evt'
NPC_RETURN_LEGACY = 'event/npcreturnitemeventscript.evt'
CALENDAR = 'event/eventlistwindow.evt'
CALENDAR_STR = 'string/event.uv.str'
SPACETIME_EVT = 'live/event/kor/2022/0113_spacetime/artifactofspacetime.evt'
ITEMS = (
    'stackable/10338001/10338108.stk',
    'stackable/10337001/10337987.stk',
    'stackable/10338001/10338210.stk',
    'stackable/10338001/10338211.stk',
)
PATHS = (MAP, EVT, NPC, *ITEMS)
SAU_ROW = (100001806, '[right]', 485, 281, 0)


def strict_season(start: str, stop: str) -> tuple[str, str]:
    fmt = '%Y-%m-%d %H:%M:%S'
    dates = datetime.strptime(start, fmt), datetime.strptime(stop, fmt)
    if not dates[0] < dates[1] or dates[1].year >= 2038:
        raise ValueError('invalid Halloween candidate dates')
    return dates[0].strftime(fmt), dates[1].strftime(fmt)


def add_sau(raw: bytes, tokens: list[dict]):
    starts = [i for i, t in enumerate(tokens) if t.get('text') == '[NPC]' and t['type'] == 3]
    ends = [i for i, t in enumerate(tokens) if t.get('text') == '[/NPC]' and t['type'] == 3]
    if len(starts) != 1 or len(ends) != 1 or (ends[0] - starts[0] - 1) % 5 != 0:
        raise ValueError('ambiguous Seria source roster')
    rows = []
    for i in range(starts[0] + 1, ends[0], 5):
        r = tokens[i:i+5]
        if [t['type'] for t in r] != [0, 6, 0, 0, 0]:
            raise ValueError('changed source NPC cell layout')
        rows.append((r[0]['value'], r[1]['text'], r[2]['value'], r[3]['value'], r[4]['value']))
    old = [r for r in rows if r[0] == SAU_ROW[0]]
    if old:
        if old != [SAU_ROW]:
            raise ValueError('Sau already has an unexpected placement')
        return raw
    for _, _, x, y, _ in rows:
        if abs(x - SAU_ROW[2]) < 76 and abs(y - SAU_ROW[3]) < 60:
            raise ValueError('candidate Sau overlaps an existing NPC')
    backup = room_npcs.SERIA_EVENT_NPCS
    try:
        room_npcs.SERIA_EVENT_NPCS = (SAU_ROW,)
        result, added = room_npcs.patch_gate_seria_map_bytes(raw, tokens)
    finally:
        room_npcs.SERIA_EVENT_NPCS = backup
    if added != [SAU_ROW[0]] or len(result) != len(raw) + 25:
        raise ValueError('Sau insertion not confined to a single row')
    return result


def patch_period(cells: list[dict], start: str, stop: str) -> list[dict]:
    idx = [i for i,c in enumerate(cells) if c.get('text') == '[event period]' and c['type'] == 3]
    if len(idx) != 1:
        raise ValueError('unknown Halloween period')
    n = idx[0]
    if [c['type'] for c in cells[n:n+4]] != [3,6,6,3] or cells[n+3]['text'] != '[/event period]':
        raise ValueError('changed Halloween period layout')
    return cells[:n+1] + [{'type':6,'text':start}, {'type':6,'text':stop}] + cells[n+3:]


def patch_spacetime_period(cells: list[dict], start: str, stop: str) -> list[dict]:
    positions = [i for i,c in enumerate(cells) if c.get('type') == 3 and c.get('text') == '[event period]']
    if positions != [0] or [c.get('type') for c in cells[:4]] != [3,6,6,3] or cells[3].get('text') != '[clear dungeon charge energy]':
        raise ValueError('unexpected native 513 period layout')
    return [cells[0], {'type':6,'text':start}, {'type':6,'text':stop}, *cells[3:]]


def patch_daily_object_metadata(cells: list[dict]) -> list[dict]:
    """Set only two source-backed client metadata fields, preserving the donor event.

    Parser 0x14530F210 loads Event/EventObject.evt; its 0x145310057
    branch reads [reward kill count] into script+0x110. 0x14050E960
    reads that very field for the 0x293 gauge/claim. Do not substitute the
    historical NPC-return item row, spawn a second client-side wisp, or
    replace the separate Campfire object/GUI assets.
    """
    names = [c.get('text') for c in cells if c.get('type') == 3]
    if names.count('[event object]') != 1 or names.count('[/event object]') != 1:
        raise ValueError('unexpected shared EventObject EVT layout')
    if any(x in names for x in ('[reward kill count]', '[reward kill daily reset]', '[reward kill]')):
        raise ValueError('shared EventObject already owns a kill reward; refusing to override')
    # Insert outside the object record. Existing tokens retain their order.
    pos = next(i for i, t in enumerate(cells) if t.get('type') == 3 and t.get('text') == '[event object]')
    additions = [
        {'type':3,'text':'[reward kill count]'}, {'type':0,'value':20},
        {'type':3,'text':'[reward kill daily reset]'}, {'type':0,'value':1},
    ]
    return cells[:pos] + additions + cells[pos:]


HALLOWEEN_CAL_STR = {
    'us100_hw651_calendar_title': '鬼怪抓捕行动',
    'us100_hw651_calendar_sub': '万圣节活动',
}


def patch_calendar(cells: list[dict], start: str, stop: str) -> list[dict]:
    if not cells or cells[-1].get('text') != '[/entry]':
        raise ValueError('unexpected calendar table layout')
    for i, cell in enumerate(cells[:-1]):
        if cell.get('text') == '[event index]' and cells[i+1].get('value') in (157, 651):
            raise ValueError('calendar already owns a Halloween/shared event entry')
    def tag(text): return {'type': 3, 'text': text}
    def num(value): return {'type': 0, 'value': value}
    def string(text): return {'type': 6, 'text': text}
    def uv(key): return {'type': 8, 'reference': f'<23::{key}>'}
    to_date = lambda s: datetime.strptime(s, '%Y-%m-%d %H:%M:%S').strftime('%Y%m%d')
    return cells + [
        tag('[entry]'), tag('[event index]'), num(651),
        tag('[event info]'), num(1), num(4),
        uv('us100_hw651_calendar_sub'), uv('us100_hw651_calendar_title'),
        string(to_date(start)), string(to_date(stop)), tag('[/event info]'),
        # .xui is the proven 0x248 generic XUI route. Use shipped cal.xui
        # (not main.xui, which requires its dedicated 0x293 constructor).
        tag('[link popupwindow type]'), string('Live/Event/Kor/2022/1027_Halloween/cal.xui'),
        num(0), num(0), tag('[/entry]'),
    ]


LOTUS_RANK_PATH = 'etc/eventrankingsystem.etc'


def stage_lotus_rank(cells, bind):
    import re
    port = re.fullmatch(r'127\.0\.0\.1:([1-9][0-9]{3,4})', bind)
    if not port or not 1024 <= int(port[1]) <= 65535:
        raise ValueError('Lotus ranking uses an explicit IPv4 loopback port')
    if sum(x.get('text') == '[ranking window info]' and x.get('type') == 3 for x in cells) != 1:
        raise ValueError('unexpected Lotus rank configuration scope')
    def at(tag):
        i, = (i for i, x in enumerate(cells) if x.get('text') == '['+tag+']' and x.get('type') == 3)
        return i+1
    n = cells[at('target event id')]
    if n.get('type') != 0 or n.get('value') != 618:
        raise ValueError('unsafe rank event scope')
    columns = [cells[i+1].get('text') for i, x in enumerate(cells) if x.get('text') == '[column]' and x.get('type') == 3]
    if columns != ['rank','adventureName','stage']:
        raise ValueError('unexpected rank column order')
    top = f'http://{bind}/rank/luckyGame'
    search = top+'/search?adventureName=%s'
    new = [dict(x) for x in cells]
    for rule, old in (('dev', 'http://dnfapi.dev.neople.co.kr'), ('release', 'http://api.df.nexon.com')):
        for name, suffix, replacement in (('top','',top),('search','/search?adventureName=%s',search)):
            i = at(f'{rule} {name} url')
            if cells[i].get('type') != 6 or cells[i].get('text') != old+'/rank/luckyGame'+suffix:
                raise ValueError('unexpected source ranking URL format')
            new[i]['text'] = replacement
    return new, {'path':LOTUS_RANK_PATH,'top':top,'search':search,'columns':columns}


def build(pvf: Path, expected: str, out: Path, start: str, stop: str,
          zh_cn: bool = False, daily_client_meta: bool = False, calendar: bool = False,
          legacy_lotus_labels: bool = False, spacetime_dialogue: bool = False, spacetime_quest_index: bool = False,
          spacetime_traveler: bool = False, spacetime_window: bool = False, spacetime_rewards: bool = False,
          missing_frames: bool = False, pass_mission_frames: bool = False,
          lotus_rank_bind: str = '') -> dict:
    import us100_activity_missing_frames as missing
    import us100_arad_pass_mission_frames as mission
    import xml.etree.ElementTree as ET
    pvf = pvf.resolve(strict=True)
    out = out.resolve()
    workspace_runtime = (ROOT / 'runtime').resolve()
    if not out.is_relative_to(workspace_runtime) or out.exists():
        raise ValueError('output must be a new folder under the workspace runtime')
    start, stop = strict_season(start, stop)
    baseline = core.digest(pvf)
    if baseline != expected.lower():
        raise ValueError('client PVF differs from explicit expected SHA-256')
    client = core.pre.client_exe().parent.resolve()
    if pvf != (client / 'Script.pvf').resolve(strict=True):
        raise ValueError('input is not the selected 100US client PVF')
    env = dict(os.environ, GOCACHE=str(ROOT/'tools/gocache'), GOPATH=str(ROOT/'tools/gopath'))
    deps = tuple(dict.fromkeys((*ITEMS, *cn.VISIBLE_STK, cn.CHECK_ANI))) if zh_cn else ITEMS
    if calendar:
        deps = tuple(dict.fromkeys((*deps, *cn.SHOP_STK, cn.SAU_ANI)))
    paths = tuple(dict.fromkeys((*PATHS, *deps, *cn.SCREENS, cn.UI_STR, cn.STK_STR))) if zh_cn else PATHS
    if daily_client_meta:
        if not zh_cn:
            raise ValueError('daily client metadata must be paired with the checked zh-CN pages')
        paths += (EVENT_OBJECT, NPC_RETURN_LEGACY)
    if calendar:
        if not daily_client_meta:
            raise ValueError('Halloween calendar must be paired with native daily metadata')
        paths += (CALENDAR, CALENDAR_STR, cn.NPC_STR, cn.SHOP_STR, cn.SHOP)
    if legacy_lotus_labels:
        if not (calendar and zh_cn):
            raise ValueError('combined Lotus labels require the checked zh-CN Halloween calendar candidate')
        paths += (*lotus_cn.UI_PATHS, *lotus_cn.LOTUS_STK)
    if spacetime_dialogue:
        if not legacy_lotus_labels:
            raise ValueError('Spacetime dialogue cleanup is limited to the combined client candidate')
        paths += (lotus_cn.SPACETIME_UV, *lotus_cn.SPACETIME_QUESTS)
    if spacetime_quest_index:
        if not spacetime_dialogue:
            raise ValueError('Spacetime quest index requires its audited dialogue and script dependencies')
        paths += (lotus_cn.QUEST_INDEX,)
    if spacetime_traveler:
        if not spacetime_quest_index:
            raise ValueError('Traveler NPC requires its verified candidate quest index')
        paths += (lotus_cn.SPACETIME_TOWN_MAP, lotus_cn.SPACETIME_TRAVELER, lotus_cn.SPACETIME_TRAVELER_ANI)
    if spacetime_window:
        if not spacetime_traveler:
            raise ValueError('Spacetime window requires the checked Traveler NPC candidate')
        paths += (SPACETIME_EVT,)
    if spacetime_rewards:
        if not spacetime_window:
            raise ValueError('Spacetime reward proof requires the matching activity window')
        paths += lotus_cn.SPACETIME_REWARD_ASSETS
    if missing_frames:
        if not spacetime_rewards:
            raise ValueError('missing-frame layer requires the combined candidate')
        paths += missing.PATHS
    if pass_mission_frames and (not missing_frames or mission.XUI not in paths):
        raise ValueError('pass mission sprites require the combined XUI candidate')
    if lotus_rank_bind:
        if not pass_mission_frames:
            raise ValueError('Lotus rank loopback requires the combined candidate')
        paths += (LOTUS_RANK_PATH,)
    out.mkdir(parents=True, exist_ok=False)

    def run(exe, *args, timeout=180):
        r = subprocess.run([str(exe), *map(str,args)], cwd=ROOT/'server-us100', env=env,
                           capture_output=True, text=True, encoding='utf-8', errors='replace',timeout=timeout)
        if r.returncode:
            raise RuntimeError((r.stderr or r.stdout)[-3000:])
        return r.stdout

    with tempfile.TemporaryDirectory(dir=out, prefix='.build-') as work:
        tmp = Path(work)
        fp = lr.pvf_fingerprint(pvf)
        saved_cache = lr.PVF_CACHE
        try:
            cached = saved_cache / (fp['key'] + '.inner.pvf')
            if not (cached.is_file() and cached.stat().st_size == fp['size'] and lr.is_inner_pvf(cached)):
                lr.PVF_CACHE = tmp / 'cache'
            source = lr.ensure_inner_pvf(pvf, fp)
        finally:
            lr.PVF_CACHE = saved_cache
        inspect, merge = tmp/'pvfinspect.exe', tmp/'pvfmerge.exe'
        for exe, command in ((inspect,'pvfinspect'),(merge,'pvfmerge')):
            run(core.pre.GO_BIN, 'build', '-o', exe, './cmd/'+command)

        def extract(p, dest):
            run(inspect, '-source', p, '-output', dest, '-tokens', '-files', ','.join(paths))
            entries = {}
            for name in paths:
                i = paths.index(name)
                stem = f'{i:02d}-{Path(name).name}'
                tokens = dest / (stem + '.tokens.json')
                entries[name] = ((dest / (stem + '.bin')).read_bytes(),
                                 json.loads(tokens.read_text('utf-8')) if tokens.is_file() else [])
            return entries

        initial = extract(source, tmp/'initial')
        nv = initial[NPC][1]
        if not all(any(t.get('text') == key and i+1<len(nv) and nv[i+1]['type']==0 and nv[i+1]['value']==651
                       for i,t in enumerate(nv)) for key in ('[event id]','[open visible event]')):
            raise ValueError('wrong native Sau event gate')
        for path in ITEMS:
            if any(c.get('text') == '[expiration date]' for c in initial[path][1]):
                raise ValueError(f'candidate expects the already repaired current item source: {path}')
        map_bytes = add_sau(*initial[MAP])
        evt_cells = patch_period(initial[EVT][1],start,stop)
        map_layer=tmp/'gate_seria.map'
        evt_layer=tmp/'halloween.evt'
        map_layer.write_bytes(map_bytes)
        evt_layer.write_text(event_ui.render_evt_script(evt_cells), encoding='utf-8')
        layers = [
            {'path':MAP,'source':str(map_layer),'mod_id':'halloween-native-room','priority':0},
            {'path':EVT,'source':str(evt_layer),'mod_id':'halloween-native-room','priority':1},
        ]
        ui_wanted = {}
        image_proof = []
        lotus_proof = None
        pack_hashes = {}
        daily_proof = None
        spacetime_proof = None
        strings = {cn.UI_STR:cn.ui_overlay(), cn.STK_STR:cn.STK} if zh_cn else {}
        if calendar:
            strings[CALENDAR_STR] = HALLOWEEN_CAL_STR
            strings[cn.STK_STR] = {**strings[cn.STK_STR],**cn.SHOP_ITEMS}
            strings[cn.NPC_STR],strings[cn.SHOP_STR] = cn.NPC_NAMES,cn.SHOP_NAMES
        if legacy_lotus_labels:
            layers_to_add = {**lotus_cn.TABLES, cn.STK_STR: lotus_cn.LOTUS_ITEM_LABELS}
            for path, table in layers_to_add.items():
                lotus_cn.require_blank_targets(path, initial[path][0], table)
                if set(strings.get(path, {})) & set(table):
                    raise ValueError(f'overlapping Halloween/Lotus locale keys in {path}')
                strings[path] = {**strings.get(path, {}), **table}
            checked = lotus_cn.check_slots({p: initial[p][0] for p in lotus_cn.UI_PATHS})
            for p in lotus_cn.LOTUS_STK:
                cells = initial[p][1]
                if any(c.get('text') == '[expiration date]' for c in cells):
                    raise ValueError(f'Lotus display-only layer will not alter expiry: {p}')
                n = Path(p).stem
                refs = {c.get('reference') for c in cells if c.get('type') == 8}
                if not {f'<13::name_{n}>', f'<13::explain_{n}>'} <= refs:
                    raise ValueError(f'Lotus item text links differ: {p}')
            lotus_images = lotus_cn.checked_lotus_icon_refs({p: initial[p][1] for p in lotus_cn.LOTUS_STK})
            lotus_proof = {'xui_text_keys': sum(map(len, lotus_cn.TABLES.values())),
                           'item_text_keys': len(lotus_cn.LOTUS_ITEM_LABELS),
                           'audited_display_slots': len(checked), 'target_xui_count': len(lotus_cn.UI_PATHS),
                           'reward_icons': cn.verify_images(client, lotus_images),
                           'event_enabled': False}
        if spacetime_dialogue:
            cleaned = lotus_cn.checked_spacetime_dialogue(initial[lotus_cn.SPACETIME_UV][0],
                                                          {p: initial[p][1] for p in lotus_cn.SPACETIME_QUESTS})
            strings[lotus_cn.SPACETIME_UV] = cleaned
            spacetime_proof = {'changed_key': next(iter(cleaned)), 'untouched_foreign_key': '21_purify_00_Solve',
                               'quest_scripts_unchanged': True, 'event_enabled': False}
        if spacetime_rewards:
            reward_str, spacetime_images = lotus_cn.checked_spacetime_rewards(client, initial[cn.STK_STR][0],
                {p: initial[p][1] for p in lotus_cn.SPACETIME_REWARD_ASSETS})
            if reward_str.keys() & strings[cn.STK_STR].keys():
                raise ValueError('conflicting Spacetime reward locale key')
            strings[cn.STK_STR].update(reward_str)
        if zh_cn:
            for path in cn.SCREENS:
                text, _ = cn.localize_xui(path, initial[path][0])
                ui_wanted[path] = text
                dst = tmp / Path(path).name
                dst.write_bytes(text.encode('utf-8'))
                layers.append({'path':path,'source':str(dst),'mod_id':'halloween-ui-zh-cn','priority':len(layers)})
            for path, table in strings.items():
                dst = tmp / Path(path).name
                dst.write_bytes(''.join(f'{k}>{v}\r\n' for k,v in table.items()).encode('utf-8'))
                layers.append({'path':path,'source':str(dst),'mod_id':'halloween-ui-zh-cn','priority':len(layers)})
            roots = [cn.native_xml(text.encode('utf-16-le')+b'\x00\x00')[1] for text in ui_wanted.values()]
            images = cn.collect_images(
                roots, {path:initial[path][1] for path in deps if path.endswith('.stk')}, initial[cn.CHECK_ANI][1])
            if calendar:
                cn.collect_npc_images(images, initial[NPC][1], initial[cn.SAU_ANI][1])
            image_proof = cn.verify_images(client, images)
            pack_hashes = {p:core.digest(client/'ImagePacks2'/p) for p in sorted({n for row in image_proof for n in row['owners']})}
            if lotus_proof:
                for row in lotus_proof['reward_icons']:
                    for name in row['owners']:
                        if name not in pack_hashes:
                            pack_hashes[name] = core.digest(client/'ImagePacks2'/name)
            if spacetime_rewards:
                for row in spacetime_images:
                    for name in row['owners']:
                        pack_hashes[name] = core.digest(client/'ImagePacks2'/name)
        if daily_client_meta:
            daily = patch_daily_object_metadata(initial[EVENT_OBJECT][1])
            dst = tmp/'eventobject-kill-count.evt'
            dst.write_text(event_ui.render_evt_script(daily), encoding='utf-8')
            layers.append({'path':EVENT_OBJECT,'source':str(dst),'mod_id':'halloween-eventobject-meta','priority':len(layers)})
        if calendar:
            new_calendar = patch_calendar(initial[CALENDAR][1], start, stop)
            dst = tmp/'eventlistwindow-halloween.evt'
            dst.write_text(event_ui.render_evt_script(new_calendar), encoding='utf-8')
            layers.append({'path':CALENDAR,'source':str(dst),'mod_id':'halloween-calendar-651','priority':len(layers)})
            shop_cells = cn.localized_shop_cells(initial[cn.SHOP][1])
            dst = tmp/'100000710.shp'
            dst.write_text(event_ui.render_evt_script(shop_cells), encoding='utf-8')
            layers.append({'path':cn.SHOP,'source':str(dst),'mod_id':'halloween-shop-651','priority':len(layers)})
        if spacetime_quest_index:
            base_quest_rows = lotus_cn.quest_index_rows(initial[lotus_cn.QUEST_INDEX][1])
            added_quests = list(zip(lotus_cn.SPACETIME_QUEST_IDS, lotus_cn.SPACETIME_QUESTS, strict=True))
            if set(lotus_cn.SPACETIME_QUEST_IDS) & {k for k, _ in base_quest_rows}:
                raise ValueError('native quest index already owns a Spacetime ID')
            dst = tmp/'spacetime-quest-index.lst'
            dst.write_text(''.join(f'{k}\t`{p}`\n' for k,p in added_quests), encoding='utf-8')
            layers.append({'path':lotus_cn.QUEST_INDEX,'source':str(dst),'mod_id':'spacetime-quest-index','priority':len(layers)})
        if spacetime_traveler:
            town, npc, ani = lotus_cn.SPACETIME_TOWN_MAP, lotus_cn.SPACETIME_TRAVELER, lotus_cn.SPACETIME_TRAVELER_ANI
            traveler_packs = lotus_cn.checked_traveler_assets(client, initial[npc][1], initial[ani][1], initial[cn.NPC_STR][0])
            for ev in traveler_packs:
                for name in ev['owners']:
                    pack_hashes[name] = core.digest(client/'ImagePacks2'/name)
            traveler_changes = {town: lotus_cn.stage_traveler_map(*initial[town]),
                                npc: lotus_cn.stage_traveler_gate(*initial[npc], initial[NPC][1])}
            for path, raw in traveler_changes.items():
                dst = tmp/Path(path).name
                dst.write_bytes(raw)
                layers.append({'path':path,'source':str(dst),'mod_id':'spacetime-traveler-candidate','priority':len(layers)})
        if spacetime_window:
            space_evt = patch_spacetime_period(initial[SPACETIME_EVT][1], start, stop)
            dst = tmp/'spacetime-window.evt'
            dst.write_text(event_ui.render_evt_script(space_evt), encoding='utf-8')
            layers.append({'path':SPACETIME_EVT,'source':str(dst),'mod_id':'spacetime-candidate-window','priority':len(layers)})
        if missing_frames:
            fixes, frame_proof = missing.prepare(client, {p: initial[p][0] for p in missing.PATHS})
            for i, (path, text) in enumerate(fixes.items()):
                dst = tmp / (f'missing-frame-{i}-' + Path(path).name)
                dst.write_bytes(text.encode('utf-8'))
                ui_wanted[path] = text
                layers.append({'path':path,'source':str(dst),'mod_id':'legacy-checked-missing-frames','priority':len(layers)})
            for row in frame_proof['images']:
                for name in row['owners']:
                    pack_hashes[name] = core.digest(client/'ImagePacks2'/name)
        if pass_mission_frames:
            pass_root, pass_proof = mission.prepare(client, initial[mission.XUI][0], out)
            pack_hashes[mission.STOCK_PACK] = core.digest(client/'ImagePacks2'/mission.STOCK_PACK)
            ET.indent(pass_root, space="    ")
            new_text = '<?xml version="1.0" encoding="UTF-8" ?>\r\n' + ET.tostring(pass_root, encoding='unicode').replace('\n','\r\n') + '\r\n'
            dst = tmp/'mission-frame-aradpass.xui'
            dst.write_bytes(new_text.encode('utf-8'))
            ui_wanted[mission.XUI] = new_text
            layers.append({'path':mission.XUI,'source':str(dst),'mod_id':'legacy-516-mission-frame-fallback','priority':len(layers)})
        if lotus_rank_bind:
            lotus_rank_cells, lotus_rank_proof = stage_lotus_rank(initial[LOTUS_RANK_PATH][1], lotus_rank_bind)
            dst = tmp/'eventrankingsystem-loopback.etc'
            dst.write_text(event_ui.render_evt_script(lotus_rank_cells), encoding='utf-8')
            layers.append({'path':LOTUS_RANK_PATH,'source':str(dst),'mod_id':'legacy-618-loopback-rank-only','priority':len(layers)})
        plan=tmp/'plan.json'
        plan.write_text(json.dumps({'layers':layers}),encoding='utf-8')
        merged=tmp/'candidate.inner.pvf'
        run(merge,'-source',source,'-plan',plan,'-output',merged,timeout=600)
        actual=extract(merged,tmp/'checked')
        tok=event_ui._token_key
        if actual[MAP][0]!=map_bytes or list(map(tok,actual[EVT][1]))!=list(map(tok,evt_cells)):
            raise RuntimeError('unexpected roundtrip changes to event or NPC cells')
        if any(actual[path][0]!=initial[path][0] for path in (NPC,*deps)):
            raise RuntimeError('candidate touched the native NPC, item, or check animation definitions')
        if lotus_proof and any(actual[p][0] != initial[p][0] for p in (*lotus_cn.UI_PATHS, *lotus_cn.LOTUS_STK)
                               if not (pass_mission_frames and p == mission.XUI)):
            raise RuntimeError('candidate touched a Lotus/Arad Pass XUI or reward definition')
        if pass_mission_frames:
            mission.verify_only_bindings_changed(initial[mission.XUI][0], actual[mission.XUI][0])
        if lotus_rank_bind and list(map(tok,actual[LOTUS_RANK_PATH][1])) != list(map(tok,lotus_rank_cells)):
            raise RuntimeError('Lotus ranking token round-trip changed')
        if spacetime_proof and any(actual[p][0] != initial[p][0] for p in lotus_cn.SPACETIME_QUESTS):
            raise RuntimeError('candidate touched Spacetime quest scripts')
        if spacetime_quest_index:
            if lotus_cn.quest_index_rows(actual[lotus_cn.QUEST_INDEX][1]) != base_quest_rows + added_quests:
                raise RuntimeError('native quest index did not round-trip with exactly two new rows')
            spacetime_proof['indexed_quests'] = [k for k, _ in added_quests]
            spacetime_proof['existing_quest_rows_preserved'] = len(base_quest_rows)
        if spacetime_traveler:
            if any(actual[p][0] != raw for p, raw in traveler_changes.items()) or actual[ani][0] != initial[ani][0]:
                raise RuntimeError('Traveler candidate NPC/map/animation failed byte round-trip')
            spacetime_proof['traveler'] = {'npc': 100001529, 'town_area': [39,0], 'candidate_xy': [2210,246],
                                           'historical_xy_verified': False, 'visibility_event': 513,
                                           'animation_steps': 40, 'images': traveler_packs}
        if spacetime_window:
            if list(map(tok,actual[SPACETIME_EVT][1])) != list(map(tok,space_evt)):
                raise RuntimeError('Spacetime window or unchanged EVT fields failed read-back')
            spacetime_proof['period'] = {'event_id': 513, 'starts': start, 'ends': stop, 'unchanged_other_tokens': True}
        if spacetime_rewards:
            if any(actual[p][0] != initial[p][0] for p in lotus_cn.SPACETIME_REWARD_ASSETS):
                raise RuntimeError('candidate touched a Spacetime ticket/item/effect script')
            spacetime_proof['rewards'] = {'tickets':[50081861,50081863],'box':50081862,'aura':101590632,
                                          'scripts_unchanged':True,'images':spacetime_images}
        for path,text in ui_wanted.items():
            raw = actual[path][0]
            if raw != text.encode('utf-16-le')+b'\x00\x00':
                raise RuntimeError(f'merged XUI differs from expected UTF-16LE/null form: {path}')
            cn.native_xml(raw)
        for path, table in strings.items():
            cn.verify_uv(initial[path][0],actual[path][0],table)
        if daily_client_meta:
            if list(map(tok,actual[EVENT_OBJECT][1])) != list(map(tok,daily)):
                raise RuntimeError('native progress metadata failed token round-trip')
            if actual[NPC_RETURN_LEGACY][0] != initial[NPC_RETURN_LEGACY][0]:
                raise RuntimeError('unrelated return-item event was touched')
            daily_proof = {'path':EVENT_OBJECT,'kill_goal':20,'daily_reset':True,
                           'preserved_existing_records':True,'legacy_return_script_unchanged':True,
                           'spawn_rules_changed':False,'calendar_advertised':False,
                           'parser':'0x14530F210 / 0x145310057','consumer':'0x14050E960 / 0x140646600'}
        if calendar and list(map(tok,actual[CALENDAR][1])) != list(map(tok,new_calendar)):
            raise RuntimeError('native localized calendar row failed token round-trip')
        if calendar and list(map(tok,actual[cn.SHOP][1])) != list(map(tok,shop_cells)):
            raise RuntimeError('native Sau shop locale failed token round-trip')
        if core.digest(pvf)!=baseline:
            raise RuntimeError('live PVF changed during the read-only build')
        candidate=out/'Script.pvf'
        if fp['inner']:
            merged.rename(candidate)
            digest=core.digest(candidate)
        else:
            digest=rewrap_inner_to_client_pvf(merged,candidate,client)
        if core.digest(pvf)!=baseline:
            raise RuntimeError('live PVF changed before final receipt')
        for name,want in pack_hashes.items():
            if core.digest(client/'ImagePacks2'/name) != want:
                raise RuntimeError(f'live NPK drift during read-only build: {name}')
        if zh_cn:
            stage = out/'xui-source'
            stage.mkdir()
            for path,text in ui_wanted.items():
                dst = stage/Path(path).name if path in cn.SCREENS else stage/path
                dst.parent.mkdir(parents=True, exist_ok=True)
                dst.write_bytes(text.encode('utf-8'))
            for path, table in strings.items():
                (stage/Path(path).name).write_bytes(''.join(f'{k}>{v}\r\n' for k,v in table.items()).encode('utf-8'))
        if daily_client_meta:
            (out/'eventobject-kill-count.evt').write_text(event_ui.render_evt_script(daily), encoding='utf-8')
        if calendar:
            (out/'eventlistwindow-halloween.evt').write_text(event_ui.render_evt_script(new_calendar), encoding='utf-8')
    receipt = {'status':'isolated_assets_only','npc_id':SAU_ROW[0],'position':[SAU_ROW[2],SAU_ROW[3]],
               'starts':start,'ends':stop,'paths_changed':[row['path'] for row in layers],'client_source':str(pvf),
               'source_sha256':baseline,'candidate_sha256':digest,'candidate':str(candidate),
               'installed':False,'visual_verified':False}
    if zh_cn:
        receipt['zh_cn'] = {
            'xui_count':len(cn.SCREENS),'localized_ui_keys':len(strings[cn.UI_STR]),
            'localized_item_keys':len(strings[cn.STK_STR]),
            'frame_count':sum(len(row['frames']) for row in image_proof),
            'resolved_images':image_proof,'unchanged_pack_hashes':pack_hashes,
            'native_actions_preserved':True,'inactive_client_event_157_config_untouched':True,
        }
    if daily_proof:
        receipt['client_daily_metadata'] = daily_proof
        receipt['zh_cn'].pop('inactive_client_event_157_config_untouched', None)
    if calendar:
        receipt['client_calendar'] = {'event_id':651,'popup':'live/event/kor/2022/1027_halloween/cal.xui',
                                      'calendar_text_keys':len(HALLOWEEN_CAL_STR),'previous_entries_preserved':True}
        receipt['npc_shop'] = {'npc':SAU_ROW[0], 'shop':100000710,'body_frames':40,'portraits_checked':True,
                               'stock_items':10,'native_banner_removed':True}
    if lotus_proof:
        receipt['legacy_lotus_aradpass'] = lotus_proof
    if spacetime_proof:
        receipt['spacetime_dialogue'] = spacetime_proof
    if missing_frames:
        receipt['missing_frame_repairs'] = frame_proof
    if pass_mission_frames:
        receipt['pass_mission_repairs'] = pass_proof
    if lotus_rank_bind:
        receipt['lotus_rank_loopback'] = lotus_rank_proof
    (out/'receipt.json').write_text(json.dumps(receipt,ensure_ascii=False,indent=2)+'\n',encoding='utf-8')
    return receipt


if __name__ == '__main__':
    cli=argparse.ArgumentParser(description=__doc__)
    cli.add_argument('--client-pvf',type=Path,required=True)
    cli.add_argument('--expected-sha256',required=True)
    cli.add_argument('--out',type=Path,required=True)
    cli.add_argument('--start',required=True)
    cli.add_argument('--end',required=True)
    cli.add_argument('--zh-cn',action='store_true',help='localize 3 Halloween native pages in the isolated candidate')
    cli.add_argument('--daily-client-meta',action='store_true',help='add the separately audited 20-kill daily client metadata')
    cli.add_argument('--calendar',action='store_true',help='stage the verified Chinese Halloween calendar row')
    cli.add_argument('--legacy-lotus-labels',action='store_true',help='also include the audited Lotus and 516 UV display keys')
    cli.add_argument('--spacetime-dialogue',action='store_true',help='repair the audited pasted row in the existing Chinese finale dialogue')
    cli.add_argument('--spacetime-quest-index',action='store_true',help='restore only the two verified native index rows in the isolated PVF')
    cli.add_argument('--spacetime-traveler',action='store_true',help='stage the conditional Traveler in an audited Hendon position')
    cli.add_argument('--spacetime-window',action='store_true',help='stage the independent native Spacetime EVT window')
    cli.add_argument('--spacetime-rewards',action='store_true',help='verify Spacetime tickets, aura sprites and fix its mixed-language tooltip')
    cli.add_argument('--missing-frames',action='store_true',help='repair audited Arad Pass calendar and Pixel checkbox frame references')
    cli.add_argument('--pass-mission-frames',action='store_true',help='add a paired isolated NPK for the Arad Pass mission row')
    cli.add_argument('--lotus-rank-bind',default='',help='rewrite only the original Lotus HTTP URL host to the paired loopback listener')
    args=cli.parse_args()
    print(json.dumps(build(args.client_pvf,args.expected_sha256,args.out,args.start,args.end,args.zh_cn,
                           args.daily_client_meta,args.calendar,args.legacy_lotus_labels,args.spacetime_dialogue,
                           args.spacetime_quest_index,args.spacetime_traveler,args.spacetime_window,args.spacetime_rewards,args.missing_frames,
                           args.pass_mission_frames,args.lotus_rank_bind),ensure_ascii=False,indent=2))
