"""Build an isolated UV-only patch for blank Lotus and Arad Pass UI labels."""
from __future__ import annotations

import argparse
from collections import Counter
import hashlib
import json
import os
from pathlib import Path
import re
import struct
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / 'tools' / 'atelier'))
import core
import live_resources as lr
from mod_workshop import rewrap_inner_to_client_pvf
from us100_halloween_ui_cn import decode_uv, native_xml, verify_uv

LOTUS = 'live/event/kor/2021/1111_lotusgame/xui/scene/'
UI_PATHS = [LOTUS + n + '.xui' for n in ('menu', 'uilayer', 'ending_viewer', 'inpc')] + [
    'live/event/kor/2022/1103_newaradpass/aradpass.xui',
]
UI_UV = 'string/ui.uv.str'
EVENT_UV = 'string/event.uv.str'
SPACETIME_UV = 'string/live_quest.uv.str'
QUEST_INDEX = 'list/quest.lst'
SPACETIME_QUESTS = tuple(f'live/event/kor/2022/0113_spacetime/quest/20220113_spacetime_{i:02d}.qst' for i in (0, 1))
SPACETIME_QUEST_IDS = (12601, 12602)
SPACETIME_TRAVELER = 'live/event/kor/2022/0113_spacetime/npc/100001529_event_npc_aos_dungeon_hendon.npc'
SPACETIME_TRAVELER_ANI = 'live/event/kor/2022/0113_spacetime/npc/animation/traveler_idle.ani'
SPACETIME_TRAVELER_IMG = 'live/event/kor/2022/0113_spacetime/npc/traveler_idle.img'
SPACETIME_TOWN_MAP = 'map/cataclysm/town/hendonmyre/new_hendon_main.map'
SPACETIME_NPC_ROW = (100001529, '[right]', 2210, 246, 0)
SPACETIME_TIX = tuple(f'stackable/50081001/{i}.stk' for i in (50081861, 50081863))
SPACETIME_BOX = 'stackable/50081001/50081862.stk'
SPACETIME_AURA = 'equipment/character/swordman/avatar/aura/101590632.equ'
SPACETIME_AURA_ANI = tuple(f'live/event/kor/2022/0113_spacetime/effect/spacetime{x}_00.ani' for x in ('back', 'front'))
SPACETIME_REWARD_ASSETS = (*SPACETIME_TIX, SPACETIME_BOX, SPACETIME_AURA, *SPACETIME_AURA_ANI)
LOTUS_ICONS = {10325969: 115, 10325974: 85, 10325600: 343}
LOTUS_STK = tuple(f'stackable/10325001/{n}.stk' for n in LOTUS_ICONS)
LOTUS_ITEM_LABELS = {
    'name_10325969': '莲花小游戏代币',
    'explain_10325969': '在莲花小游戏普通模式中获得的账号活动材料。',
    'name_10325974': '莲花小游戏通关礼盒',
    'explain_10325974': '完成莲花小游戏普通模式时获得的活动礼盒。',
    'name_10325600': '像素勇士疲劳恢复药剂',
    'explain_10325600': '恢复像素勇士活动疲劳，不恢复角色地下城疲劳。',
}
TABLES = {
    UI_UV: {'aradpass_pass_mission_info_daily': '每日任务进度以任务页显示为准。'},
    EVENT_UV: {
        'event_618_ending_fail': '本轮挑战结束。',
        'event_618_ending_success': '挑战成功！',
        'event_618_ending_ranking': '可在排行榜查看成绩。',
    },
}
for name, seq in {
    'guide_01': ('欢迎来到莲花小游戏！', '请选择要挑战的模式。', '普通模式共有六轮选择。', '也可尝试无限模式。'),
    'guide_02': ('普通模式', '请留意本轮的提示。', '在倒计时结束前作出选择。', '每轮结束后会显示结果。', '完成本局后可查看结算。'),
    'guide_03': ('无限模式', '请留意本轮的提示。', '在倒计时结束前作出选择。', '结算后可查看成绩。'),
    'npc_speech_1': ('准备好了吗？', '仔细看看吧。', '轮到你选了。', '别急，想一想。', '时间不多了。',
                     '你决定了吗？', '就是这一个吗？', '看看结果吧。', '谜底快揭晓了。', '继续前进吧！'),
    'npc_speech_2': ('又见面了！', '接下来选哪边？', '加油！', '注意倒计时。', '这次怎么选？',
                     '现在由你决定。', '我们拭目以待。', '要公布结果了。', '下一轮见！', '辛苦啦！'),
}.items():
    for i, value in enumerate(seq):
        TABLES[EVENT_UV][f'event_618_{name}_{i}'] = value


def check_slots(xuis):
    table_ids = {20: UI_UV, 23: EVENT_UV}
    remaining = {(p, k) for p, table in TABLES.items() for k in table}
    slots = []
    for path, raw in xuis.items():
        _, root = native_xml(raw)
        for node in root.iter('CNUIControlText'):
            m = re.fullmatch(r'STR:<(20|23)::(\w+)>', node.get('string', ''))
            if not m:
                continue
            table, key = table_ids[int(m[1])], m[2]
            value = TABLES[table].get(key)
            if value is None:
                continue
            size = re.fullmatch(r'VECTOR:(\d+),\s*(\d+)', node.get('Size', ''))
            length = re.fullmatch(r'NUM:(\d+)', node.get('stringLenth', ''))
            if not size or not length:
                raise ValueError(f'unmeasurable display slot {path}:{key}')
            # At most one line. Allow 16 pixels per glyph, including margin
            # for outlined CJK text even where the source says 12px.
            if 16 * len(value) + 8 > min(int(length[1]), int(size[1])) or not re.fullmatch(r'[\u3400-\u9fff。！？、，]+', value):
                raise ValueError(f'text does not fit or changes syntax: {path}:{key}')
            remaining.discard((table, key))
            slots.append({'path': path, 'id': node.get('ID'), 'table': table, 'key': key, 'width': int(size[1])})
    if remaining:
        raise ValueError(f'missing display references: {sorted(remaining)}')
    return slots


def require_blank_targets(path, source, values):
    existing = [(k, v) for k, v in decode_uv(source) if k in values]
    if any(v.strip() for _, v in existing) or max(Counter(k for k, _ in existing).values(), default=0) > 1:
        raise ValueError(f'nonblank or ambiguous target in {path}')


def checked_lotus_icon_refs(items):
    images = {'item/stackable/consumption_event.img': set(LOTUS_ICONS.values()), 'item/iconmark.img': {34}}
    for path in LOTUS_STK:
        icon = LOTUS_ICONS[int(Path(path).stem)]
        cells = items[path]
        for tag, name, index in (('[icon]', 'item/stackable/consumption_event.img', icon),
                                 ('[icon mark]', 'item/iconmark.img', 34)):
            rows = [i for i, cell in enumerate(cells) if cell.get('type') == 3 and cell.get('text') == tag]
            if len(rows) != 1 or rows[0] + 2 >= len(cells):
                raise ValueError(f'Lotus item missing or duplicate icon dependency {path}:{tag}')
            a, b = cells[rows[0]+1:rows[0]+3]
            if a.get('type') != 6 or (a.get('text') or '').lower() != name or b.get('type') != 0 or b.get('value') != index:
                raise ValueError(f'Lotus item icon link changed {path}:{tag}')
    return images


def checked_spacetime_dialogue(source, quests):
    """Remove one verified pasted foreign row from the already Chinese end dialogue."""
    prefixes = ('', 'Condition_', 'Message_', 'Solve_')
    keys = set()
    for i, path in enumerate(SPACETIME_QUESTS):
        refs = {c.get('reference') for c in quests[path] if c.get('type') == 8}
        want = {f'20220113_Spacetime_{prefix}{i*2:02d}' for prefix in prefixes}
        if not {f'<28::{k}>' for k in want} <= refs:
            raise ValueError('unexpected Spacetime quest UV dependency')
        keys.update(want)
    target = '20220113_Spacetime_Solve_02'
    foreign = '21_purify_00_Solve'
    rows = [(k, v) for k, v in decode_uv(source) if k in keys or k == foreign]
    if Counter(k for k, _ in rows) != Counter(keys | {foreign}) or any(not v.strip() for _, v in rows):
        raise ValueError('missing/duplicated Spacetime or neighbouring dialogue row')
    value = dict(rows)[target]
    if hashlib.sha256(value.encode('utf-8')).hexdigest() != 'cbca34fc9f6aa38b42c7d40b65882f4890b3c70359e4ec17aacd31ab1140b268':
        raise ValueError('Spacetime dialogue no longer matches the audited corruption')
    prefix, marker, _ = value.partition(foreign + '>')
    if not marker or not prefix.endswith('。') or re.findall(r'<npc::\d+>', prefix) != ['<npc::0>'] * 2 + ['<npc::100001529>'] * 4:
        raise ValueError('unexpected Spacetime dialogue markers')
    return {target: prefix}


def quest_index_rows(cells):
    # Refuse a coercing merge if this archive's native index is not a plain
    # pair list. No unrelated path, key, order or numeric cell may change.
    if not cells or len(cells) % 2:
        raise ValueError('unknown native quest index layout')
    rows = []
    for a, b in zip(cells[::2], cells[1::2], strict=True):
        if a.get('type') != 0 or b.get('type') != 6 or not b.get('text'):
            raise ValueError('non-pair row in native quest index')
        rows.append((a['value'], b['text']))
    if len({key for key, _ in rows}) != len(rows):
        raise ValueError('duplicate native quest index ID')
    return rows


def checked_traveler_assets(client, npc, ani, npc_uv):
    import us100_halloween_ui_cn as cn
    refs = {c['reference'][4:-1] for c in npc if c.get('type') == 8 and c.get('reference', '').startswith('<8::')}
    rows = [(k, v) for k, v in decode_uv(npc_uv) if k in refs]
    if len(refs) != 12 or Counter(k for k, _ in rows) != Counter(refs) or not all(v.strip() for _, v in rows):
        raise ValueError('missing, blank or duplicated native Traveler strings')
    images = {}
    for tag, name, frame in (('[small face]', 'map/npc/npcface04.img', 73),
                             ('[big face]', 'map/npc/npcface03.img', 30),
                             ('[popup face]', 'map/npc/npcface04.img', 73),
                             ('[img]', 'interface2/popup_menu/popup_icon_npc.img', 39)):
        found = [i for i, c in enumerate(npc) if c.get('type') == 3 and c.get('text') == tag]
        if len(found) != 1:
            raise ValueError(f'ambiguous Traveler display tag {tag}')
        a, b = npc[found[0]+1:found[0]+3]
        if a.get('type') != 6 or a.get('text', '').lower() != name or b.get('type') != 0 or b.get('value') != frame:
            raise ValueError(f'changed Traveler display dependency {tag}')
        images.setdefault(name, set()).add(frame)
    fn = [i for i, c in enumerate(npc) if c.get('type') == 3 and c.get('text') == '[field animation]']
    if len(fn) != 1 or (npc[fn[0]+1].get('text') or '').lower() != 'animation/traveler_idle.ani':
        raise ValueError('changed Traveler animation link')
    imgs = [c.get('text', '').lower() for c in ani if c.get('type') == 6 and c.get('text', '').lower().endswith('.img')]
    indices = [(ani[i+1].get('value'), ani[i+2].get('value')) for i,c in enumerate(ani) if c.get('text') == '[IMAGE EX]']
    if imgs != [SPACETIME_TRAVELER_IMG] or len(indices) != 40 or any(a != 0 for a,_ in indices) or {b for _,b in indices} != set(range(20)):
        raise ValueError('unexpected Traveler animation frame set')
    alias = 'map/npc/npcface03.img'
    old_owner = cn.PACKS.get(alias)
    cn.PACKS[alias] = 'sprite_map_npc.NPK'
    try:
        proof = cn.verify_images(client, images)
    finally:
        if old_owner is None:
            del cn.PACKS[alias]
        else:
            cn.PACKS[alias] = old_owner
    pkg = 'sprite_live_event_kor_2022_0113_spacetime_npc.NPK'
    path = client/'ImagePacks2'/pkg
    raw = cn.member(path, 'sprite/'+SPACETIME_TRAVELER_IMG)
    native_frames = cn.palette4_frames(raw, 20)
    if not all(f.getbbox() for f in native_frames):
        raise ValueError('empty Traveler animation sprite')
    proof.append({'img': SPACETIME_TRAVELER_IMG, 'owners': [pkg], 'frames': list(range(20))})
    return proof


def stage_traveler_map(raw, cells):
    if len(cells)*5 != len(raw) or hashlib.sha256(raw).hexdigest() != '5ec1200894fdecfe9a200bf09fc0ce4c14a443f992d0ba50046a790b0cfd5ec5':
        raise ValueError('Hendon source position/obstruction audit is stale')
    start, = (i for i,c in enumerate(cells) if c.get('type') == 3 and c.get('text') == '[NPC]')
    end, = (i for i,c in enumerate(cells) if c.get('type') == 3 and c.get('text') == '[/NPC]')
    if not start < end or (end-start-1)%5:
        raise ValueError('unknown Hendon NPC row format')
    npc, direction, x, y, options = SPACETIME_NPC_ROW
    strings = set()
    for p in range(start+1,end,5):
        a,b,c,d,e = cells[p:p+5]
        if [v.get('type') for v in (a,b,c,d,e)] != [0,6,0,0,0] or a['value']==npc or abs(c['value']-x)<140 and abs(d['value']-y)<130:
            raise ValueError('Traveler insertion would conflict with a Hendon NPC')
        if b['text'] == direction:
            strings.add(b['value'])
    offset, = strings
    row = b''.join(struct.pack('<Bi', t,v) for t,v in zip((0,6,0,0,0), (npc,offset,x,y,options), strict=True))
    # Candidate position inside the main 39/0 walk rectangle, clear of town
    # portal and NPC rows. There is no source evidence for a historical x/y.
    return raw[:end*5]+row+raw[end*5:]


def stage_traveler_gate(raw, cells, event_npc):
    name = '[open visible event]'
    tags = [i for i, c in enumerate(event_npc) if c.get('type') == 3 and c.get('text') == name]
    if len(tags) != 1 or event_npc[tags[0]+1].get('value') != 651:
        raise ValueError('missing calibrated event-visible NPC field')
    if len(raw) != 5*len(cells) or any(c.get('type') == 3 and c.get('text') == name for c in cells):
        raise ValueError('unknown Traveler NPC visibility layout')
    if hashlib.sha256(raw).hexdigest() != 'e29d8501b6e967b8c8d6c79f1da3e3a9b5278f910808a734c7f0c18aa30d63c0':
        raise ValueError('Traveler NPC source does not match the visible asset proof')
    off, = (i*5 for i,c in enumerate(cells) if c.get('type') == 3 and c.get('text') == '[role]')
    return raw[:off]+struct.pack('<BiBi', 3, event_npc[tags[0]]['value'], 0, 513)+raw[off:]


def checked_spacetime_rewards(client, raw_uv, assets):
    import us100_halloween_ui_cn as cn
    from us100_img5 import views
    stack, eq = 'item/stackable/consumption_event.img', 'item/avatar/swordman/sm_aura.img'
    for p, img, idx in zip((*SPACETIME_TIX, SPACETIME_BOX, SPACETIME_AURA), (stack, stack, eq, eq), (372,373,262,262), strict=True):
        c = assets[p]
        j, = (i for i,t in enumerate(c) if t.get('type')==3 and t.get('text')=='[icon]')
        a,b = c[j+1:j+3]
        if a.get('type')!=6 or a.get('text','').lower()!=img or b.get('type')!=0 or b.get('value')!=idx:
            raise ValueError(f'changed Spacetime icon link: {p}')
        if any(t.get('text')=='[expiration date]' for t in c):
            raise ValueError(f'Spacetime reward still has a fixed item expiry: {p}')
    root = client/'ImagePacks2'
    proof = cn.verify_images(client, {stack:{372,373}, 'item/iconmark.img':{34}})
    avatar_pack = 'sprite_item_avatar_swordman.NPK'
    ic = cn.split_img(cn.member(root/avatar_pack, 'sprite/'+eq))[262]
    if not isinstance(ic,cn.Frame) or not ic.image().getbbox():
        raise ValueError('empty Spacetime aura icon')
    proof.append({'img':eq,'owners':[avatar_pack],'frames':[262]})
    hud_tag, = (i for i,t in enumerate(assets[SPACETIME_AURA])
                if t.get('type') == 3 and t.get('text') == '[aura hud icon]')
    hud_link = assets[SPACETIME_AURA][hud_tag+1]
    hud, hud_pack = 'interface2/aura/aura_icon.img', 'sprite_interface2_aura.NPK'
    if hud_link.get('type') != 0 or hud_link.get('value') != 343:
        raise ValueError('changed Spacetime aura HUD icon link')
    hud_icon = cn.split_img(cn.member(root/hud_pack, 'sprite/'+hud))[343]
    if not isinstance(hud_icon, cn.Frame) or not hud_icon.image().getbbox():
        raise ValueError('empty Spacetime aura HUD icon')
    proof.append({'img':hud,'owners':[hud_pack],'frames':[343]})
    effect_pack = 'sprite_live_event_kor_2022_0113_spacetime_effect.NPK'
    prefix = 'live/event/kor/2022/0113_spacetime/effect/'
    for p, icon, indices, steps in zip(SPACETIME_AURA_ANI,
        ('spacetime_cogwheel_bottom_n.img','spacetime_clock.img'), (set(range(25)),{5}), (100,1), strict=True):
        c = assets[p]
        img = prefix+icon
        px = [t.get('text','').lower() for t in c if t.get('type')==6 and t.get('text','').lower().endswith('.img')]
        fr = [(c[i+1].get('value'),c[i+2].get('value')) for i,t in enumerate(c) if t.get('text')=='[IMAGE EX]']
        if px!=[img] or len(fr)!=steps or any(a!=0 for a,_ in fr) or {b for _,b in fr}!=indices:
            raise ValueError(f'changed Spacetime aura effect references: {p}')
        f = views(cn.member(root/effect_pack, 'sprite/'+img))
        if not all(0 <= i < len(f) and not isinstance(f[i],int) and f[i].image().getbbox() for i in indices):
            raise ValueError(f'empty/missing Spacetime aura effect: {p}')
        proof.append({'img':img,'owners':[effect_pack],'frames':sorted(indices)})
    key = 'explain_50081862'
    old = r'包含时空旅行者氛围装扮。\nAura被设定为无法交易、永久性的，且没有徽章插口，无法被拆分。'
    if [v for k,v in decode_uv(raw_uv) if k==key] != [old]:
        raise ValueError('unexpected Spacetime aura box display label')
    return {key:r'内含时空旅行者光环装扮。\n光环为永久道具，不可交易、不可分解，且没有徽章镶嵌孔。'}, proof


def build(pvf: Path, expected: str, out: Path):
    pvf, out = pvf.resolve(strict=True), out.resolve()
    client = core.pre.client_exe().parent.resolve()
    if pvf != (client / 'Script.pvf').resolve(strict=True) or core.digest(pvf) != expected:
        raise ValueError('input must be the exact current US100 PVF')
    if not out.is_relative_to((ROOT / 'runtime').resolve()) or out.exists():
        raise ValueError('output must be a new isolated runtime directory')
    out.mkdir(parents=True)
    src_fp = lr.pvf_fingerprint(pvf)
    paths = UI_PATHS + list(TABLES)
    env = dict(os.environ, GOCACHE=str(ROOT / 'tools/gocache'), GOPATH=str(ROOT / 'tools/gopath'))

    def run(*argv):
        subprocess.run(list(map(str, argv)), cwd=ROOT / 'server-us100', env=env, check=True, timeout=600)

    with tempfile.TemporaryDirectory(prefix='.uv-build-', dir=out) as temp:
        tmp = Path(temp)
        source = lr.ensure_inner_pvf(pvf, src_fp)
        inspect, merge = tmp / 'pvfinspect.exe', tmp / 'pvfmerge.exe'
        for tool, name in ((inspect, 'pvfinspect'), (merge, 'pvfmerge')):
            run(core.pre.GO_BIN, 'build', '-trimpath', '-o', tool, f'./cmd/{name}')

        def extract(p, label):
            dest = tmp / label
            run(inspect, '-source', p, '-output', dest, '-files', ','.join(paths))
            return {n: (dest / f'{i:02}-{Path(n).name}.bin').read_bytes() for i, n in enumerate(paths)}

        before = extract(source, 'before')
        slots = check_slots({p: before[p] for p in UI_PATHS})
        layers = []
        for p, data in TABLES.items():
            require_blank_targets(p, before[p], data)
            patch = tmp / Path(p).name
            patch.write_bytes(''.join(f'{k}>{v}\r\n' for k, v in data.items()).encode('utf-8'))
            layers.append({'path': p, 'source': str(patch), 'priority': len(layers), 'mod_id': 'legacy-activity-uv-zh-CN'})
        plan, merged = tmp / 'plan.json', tmp / 'merged.inner.pvf'
        plan.write_text(json.dumps({'layers': layers}), encoding='utf-8')
        run(merge, '-source', source, '-plan', plan, '-output', merged)
        after = extract(merged, 'after')
        for p in UI_PATHS:
            if before[p] != after[p]:
                raise ValueError(f'native XUI or image references changed: {p}')
        for p, patch in TABLES.items():
            verify_uv(before[p], after[p], patch)
        if core.digest(pvf) != expected:
            raise RuntimeError('installed client changed during candidate build')
        candidate = out / 'Script.pvf'
        if src_fp['inner']:
            merged.rename(candidate)
            sha = core.digest(candidate)
        else:
            sha = rewrap_inner_to_client_pvf(merged, candidate, client)
        if core.digest(pvf) != expected:
            raise RuntimeError('installed client changed before receipt')
        meta = {
            'state': 'isolated_text_only_not_installed', 'source': str(pvf), 'source_sha256': expected,
            'candidate_sha256': sha, 'keys': {p: len(v) for p, v in TABLES.items()}, 'slots': slots,
            'untouched_xui_sha256': {p: hashlib.sha256(after[p]).hexdigest() for p in UI_PATHS},
            'evt_or_npk_writes': False, 'visual_accepted': False, 'compatible_with_halloween_receipt': False,
        }
        for table, data in TABLES.items():
            (out / Path(table).name).write_bytes(''.join(f'{k}>{v}\r\n' for k, v in data.items()).encode('utf-8'))
        (out / 'receipt.json').write_text(json.dumps(meta, ensure_ascii=False, indent=2), encoding='utf-8')
    return meta


if __name__ == '__main__':
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument('--client-pvf', type=Path, required=True)
    cli.add_argument('--expected-sha256', required=True)
    cli.add_argument('--out', type=Path, required=True)
    a = cli.parse_args()
    data = build(a.client_pvf, a.expected_sha256.lower(), a.out)
    print(data['candidate_sha256'])
