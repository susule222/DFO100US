"""Build a read-only searchable UI catalog and reward-only server projections."""
import argparse
from collections import defaultdict
import gzip
import json
from pathlib import Path
import re
import sqlite3
import sys
import uuid

sys.path.insert(0,str(Path(__file__).resolve().parents[1]))
import atelier_runtime as rt
import core
from epic_data import TYPES,RARITIES

SLOTS={'[hat avatar]':'cap','[coat avatar]':'coat','[pants avatar]':'pants','[shoes avatar]':'shoes','[hair avatar]':'hair',
       '[breast avatar]':'neck','[face avatar]':'face','[waist avatar]':'belt','[skin avatar]':'skin',
       '[weapon avatar]':'weapon','[aurora avatar]':'aura'}
# Equipment and stackable kinds routed directly by US100 inventory.Awarder.Grant
# to dedicated spaces (Space 1 Avatar, Space 7 Creature, Space 0x25 Insignia/Gem,
# Space 0x2b Talisman/Rune, Space 0 Emblem 289..360).
SPECIAL_EQUIP_KINDS={'[creature]','[artifact red]','[artifact blue]','[artifact green]','[flag]','[talisman]'}
SPECIAL_STACKABLE_KINDS={'[creature]','[creature expitem]','[feed]','[flag gem]','[rune]','[avatar emblem]'}
SLOT_ZH=dict(zip('skin shoes pants coat belt neck face hair cap weapon aura'.split(),
                 '肤色 鞋子 下装 上衣 腰部 胸部 脸部 头发 帽子 武器装扮 光环'.split()))
_AUCTION_PLACEHOLDER_NAME_RE = re.compile(r'^(name_\d+|.*dummy.*|test[\s_\d]*|temp[\s_\d]*|\d+|_+|\.+|-+)$', re.IGNORECASE)


def _is_auction_nameless(vals, name: str, img: str) -> bool:
    if not any((v or '').strip() for v in vals):
        return True
    s = (name or '').strip()
    if not s or _AUCTION_PLACEHOLDER_NAME_RE.match(s):
        return True
    sl = s.lower()
    if 'dummy' in sl or '더미' in s or '테스트' in s:
        return True
    il = (img or '').strip().lower()
    if not il or 'emblem_test' in il:
        return True
    return False


def dump(obj):return json.dumps(obj,ensure_ascii=False,separators=(',',':'))


def translations(group):
    names={}
    for folder in ('localize-us100-audit/us-tables','localize-us100-candidate/replacement-tables'):
        p=rt.ROOT/'runtime'/folder/'string'/(group+'.uv.str')
        if not p.exists():continue
        with p.open(encoding='utf-16-le',errors='replace') as f:
            for line in f:
                k,_,v=line.rstrip().partition('>')
                if k and v and ('name' in k.lower()):names.setdefault(k,[]).append(v)
    return names


def valid_gear(r,wear):
    f=r.get('Fields',{});d=f.get('[durability]',[]);rar=f.get('[rarity]',[])
    return (r['Kind'] in wear and len(f.get('[attach type]',[]))==1 and len(rar)==1 and rar[0]['type']==0 and rar[0]['value']>=0
            and ((len(d)==1 and d[0]['type']==0 and 0<=d[0]['value']<=65535) or (not d and r['Kind'] in
              ('[amulet]','[wrist]','[ring]','[support]','[magic stone]','[earring]','[title name]'))))


PATH_CHAR_JOB = {
    'swordman': '[swordman]', 'fighter': '[fighter]', 'gunner': '[gunner]',
    'mage': '[mage]', 'priest': '[priest]', 'thief': '[thief]',
    'knight': '[knight]', 'demonic_lancer': '[demonic lancer]', 'gunblader': '[gun blader]',
}


def _infer_job_from_path(path):
    parts = path.lower().replace('\\', '/').split('/')
    if len(parts) >= 4 and parts[0] == 'equipment' and parts[1] == 'character':
        char_dir = parts[2]
        if char_dir in PATH_CHAR_JOB:
            is_at = any(p.startswith('at_') for p in parts[3:])
            if is_at and char_dir in ('swordman', 'fighter', 'gunner', 'mage', 'priest'):
                return {f'[at {char_dir}]'}
            base = PATH_CHAR_JOB[char_dir]
            if base == '[swordman]':
                return {'[swordman]', '[demonic swordman]'}
            if base == '[mage]':
                return {'[mage]', '[creator mage]'}
            return {base}
    return set()


def build_from_jsonl(raw_path=None, pvf_meta=None, activate=True):
    generation=uuid.uuid4().hex;dest=rt.DATA/generation;dest.mkdir(parents=True)
    baseline=rt.inputs();cfg=core.CFG
    gear=core.read(cfg/'equipment.generated.json');loot=core.read(cfg/'loot.generated.json')
    bag=core.read(cfg/'rules.bag.json');wear=core.read(cfg/'rules.wear.json')['slots']
    groups=set(bag['slots'])|set(bag.get('slot_aliases',{}))
    old=core.catalog();basegear={r['ID'] for r in gear['rows']};baseitems={int(i) for i in loot['items']}
    raw=Path(raw_path) if raw_path else (rt.ROOT/'runtime'/'atelier-library.jsonl.gz')
    with gzip.open(raw,'rt',encoding='utf8') as f:
        header=json.loads(next(f))
        # Equipment and stackables have independent namespaces; never grant ambiguous new IDs.
        stackids={r['ID'] for line in f if (r:=json.loads(line))['Group']=='stackable'}
    db=sqlite3.connect(dest/'items.sqlite')
    db.executescript("""
    PRAGMA journal_mode=OFF;
    CREATE TABLE item(g TEXT,id INTEGER,name TEXT,alias TEXT,path TEXT,cat TEXT,rar TEXT,jobs TEXT,img TEXT,frame INTEGER,
                      grantmode INTEGER,rank INTEGER,slot TEXT,visual TEXT, PRIMARY KEY(g,id));
    CREATE TABLE wardrobe(job TEXT,mode TEXT,slot TEXT,g TEXT,id INTEGER);
    CREATE TABLE equip_set(
        id TEXT PRIMARY KEY,
        psi INTEGER,
        name TEXT,
        set_kind TEXT,
        rar TEXT,
        has_mythic INTEGER,
        min_lv INTEGER,
        piece_count INTEGER,
        materials TEXT,
        jobs TEXT,
        img TEXT,
        frame INTEGER,
        items_json TEXT,
        search_text TEXT,
        rank INTEGER
    );
    CREATE TABLE meta(k TEXT PRIMARY KEY,v TEXT);
    """)
    db.execute('insert into meta values (?,?)',('poses',dump(header['poses'])))
    db.execute('insert into meta values (?,?)',('source',header['source']))
    if pvf_meta:
        db.execute('insert into meta values (?,?)',('pvf_meta',dump(pvf_meta)))
    pkg_map={};pkg_meta={};avatars={};gear_equip={};extra=0;ns=0;counts={}
    partset_names=header.get('partsets') or {}
    with (dest/'equipment.json').open('w',encoding='utf8') as out,gzip.open(raw,'rt',encoding='utf8') as src:
        next(src);out.write('{"source":'+dump(gear['source'])+',"rows":[')
        for i,r in enumerate(gear.pop('rows')):out.write((',' if i else '')+dump(r))
        current=None;names={}
        for line in src:
            r=json.loads(line);g,i,k,path=r['Group'],r['ID'],r['Kind'],r['Path']
            if current!=g:names=translations(g);current=g
            ref=r['Name'];key=ref.split('::')[-1].removesuffix('>')
            vals=list(names.get(key,[]))
            live_name=(r.get('DisplayName') or '').strip()
            if live_name:
                if live_name not in vals:
                    vals.append(live_name)
                name=live_name
            else:
                name=vals[-1] if vals else (ref if ref and not ref.startswith('<') else Path(path).stem)
            nameless=_is_auction_nameless(vals, name, r.get('Img', ''))
            slot=SLOTS.get(k,'');jobs=list(dict.fromkeys(r.get('Jobs',[])))
            cat=('时装-'+SLOT_ZH[slot] if slot else TYPES.get(k.strip('[]').replace(' ','_'),k.strip('[]') or '未解析')) if g=='equipment' else {
                '[material]':'材料','[quest]':'任务道具','[throw]':'投掷物','[waste]':'消耗品'}.get(k,k.strip('[]') or '未解析')
            mode=int(i in old and old[i][1]==path)
            if not mode and i not in stackids and g=='equipment' and i not in basegear and valid_gear(r,wear):
                eq_row=dict(ID=i,Path=path,SHA256=r['SHA'],Fields=r['Fields'],reward_only=True)
                if name:
                    eq_row['name']=name
                if nameless:
                    eq_row['nameless']=True
                if _is_non_drop_equipment(r, vals, name, nameless):
                    eq_row['non_drop']=True
                out.write(','+dump(eq_row));extra+=1;mode=2
            if not mode and i not in stackids and g=='equipment' and (k in SPECIAL_EQUIP_KINDS or k in SLOTS) and not r.get('Error') and i>0:
                mode=2
            if not mode and g=='stackable' and k in groups and not r.get('Error') and i not in basegear and i>0 and r.get('Limit',0)>=0:
                if i not in baseitems:
                    loot['items'][str(i)]=dict(id=i,kind='stackable',stackable_type=k,stack_limit=r.get('Limit',0),
                        reward_only=True,Weight=0,Rarity=max(0,r['Rarity']),Script=dict(path=path,sha256=r['SHA'],cells=[]))
                    ns+=1
                mode=2
            if g=='stackable' and nameless and str(i) in loot['items']:
                loot['items'][str(i)]['nameless']=True
            if not mode and g=='stackable' and k in SPECIAL_STACKABLE_KINDS and not r.get('Error') and i not in basegear and i>0 and r.get('Limit',0)>=0:
                mode=2
            rarity_num=r['Rarity']
            rarity=RARITIES.get(rarity_num,'未标注')
            visual=None
            if slot:
                layers=r.get('Layers',[]);aura=r.get('Aura',[]);aura_anim=r.get('AuraAnim',[])
                has_vis=bool(layers or aura)
                visual=dump([layers,aura,aura_anim]) if aura_anim else dump([layers,aura])
                typed={l['Job'] for l in layers if l['Job'] in header['poses']}
                fits=set(jobs) or {'[all]'}
                if typed and '[all]' in fits:fits=typed
                if slot!='aura' and '[all]' in fits:
                    inferred=_infer_job_from_path(path)
                    if inferred:fits=inferred
                avatars[i]=dict(
                    slot=slot, fits=fits, has_vis=has_vis,
                    rarity_num=rarity_num, rarity=rarity, name=name,
                    img=r['Img'], frame=r['Frame'], path=path,
                    part_sets=r.get('Set') or [],
                    effect_set=int(r.get('EffectSet') or 0),
                    set_name=(r.get('SetName') or '').strip(),
                    color=int(r.get('Color', -1)),
                )
                db.executemany('insert into wardrobe values(?,?,?,?,?)',[(j,'single',slot,g,i) for j in fits])
            if g=='stackable' and (r.get('Display') or r.get('Booster') or r.get('Package')):
                pkg_map[i]=(r.get('Display') or [], r.get('Booster') or [], r.get('Package') or [], r.get('SuitableJobs') or [])
                pkg_meta[i]=(name, rarity_num)
            if g=='equipment' and not slot and mode>0:
                r_set=r.get('Set') or []
                r_master=int(r.get('SetMaster') or 0)
                r_set_items=r.get('SetItems') or []
                r_set_name=(r.get('SetName') or '').strip()
                if r_set or r_master or r_set_items or r_set_name:
                    fields=r.get('Fields') or {}
                    min_lv=int(r.get('MinLevel') or 0)
                    if not min_lv:
                        lv_toks=fields.get('[minimum level]') or []
                        if lv_toks and lv_toks[0].get('type')==0:
                            min_lv=int(lv_toks[0].get('value') or 0)
                    attach_toks=fields.get('[attach type]') or []
                    is_sealing=any(str(t.get('text','')).lower()=='[sealing]' for t in attach_toks)
                    non_drop=_is_non_drop_equipment(r, vals, name, nameless)
                    gear_equip[i]=dict(
                        id=i, name=name, cat=cat, kind=k, rar=rarity, rar_num=rarity_num,
                        min_lv=min_lv, jobs=jobs, img=r['Img'], frame=r['Frame'], path=path,
                        non_drop=non_drop, is_sealing=is_sealing,
                        part_sets=[int(x) for x in r_set if int(x)>0],
                        set_name=r_set_name, set_master=r_master,
                        set_items=[int(x) for x in r_set_items if int(x)>0],
                    )
            rank=(0 if mode==1 else 10 if mode==2 else 20)+{'神话':0,'史诗':1,'传说':2,'神器':3,'稀有':4,'高级':5}.get(rarity,6)
            db.execute('insert into item values (?,?,?,?,?,?,?,?,?,?,?,?,?,?)',(g,i,name,' '.join(dict.fromkeys(vals)),path,cat,rarity,
                      '|'.join(jobs),r['Img'],r['Frame'],mode,rank,slot,visual))
            counts[g]=counts.get(g,0)+1
        out.write(']}')

    def pick_visual_slots(member_ids):
        """Select at most one visual avatar per slot from member_ids, ignoring blank clone placeholders."""
        by_slot={}
        for mid in member_ids:
            info=avatars.get(mid)
            if not info or not info['has_vis']:continue
            sl=info['slot']
            if sl not in by_slot:
                by_slot[sl]=(mid,info['fits'])
        return by_slot

    def resolve_set(pid, depth=0):
        entry=pkg_map.get(pid)
        if not entry:return {},[]
        display,booster,package,suitable=entry
        by_slot=pick_visual_slots(display)
        if len(by_slot)>=2:
            return by_slot,suitable
        by_slot=pick_visual_slots(booster)
        if len(by_slot)>=2:
            return by_slot,suitable
        by_slot=pick_visual_slots(package)
        if depth<2:
            for mid in package:
                if mid in pkg_map and mid!=pid:
                    sub_slots,sub_suit=resolve_set(mid,depth+1)
                    for sl,val in sub_slots.items():
                        if sl not in by_slot:
                            by_slot[sl]=val
                    if not suitable and sub_suit:
                        suitable=sub_suit
        return by_slot,suitable

    BODY_SLOTS = ('cap','hair','face','neck','coat','belt','pants','shoes')
    COLOR_LABELS = {0: 'A型', 1: 'B型', 2: 'C型', 3: 'D型', 4: 'E型', 5: 'F型'}
    VARIANT_TAG_RE = re.compile(r'(?:[\[（(\s]([A-F])型(?:[\]）)]|$)|\[([A-F])\])')
    TAG_SUFFIX_RE = re.compile(r'(?:\s*[\[（(][^\]）)]*[\]）)]\s*|\s*[A-F]型|\s*GM\b)+$')
    GENERIC_PREFIXES = {
        '高级', '高级装扮', '稀有', '稀有装扮', '普通', '普通装扮',
        '装扮', '时装', '不可交换', '活动', '克隆', '透明', '测试',
    }
    SLOT_SUFFIX_RE = re.compile(
        r'(?:\s*[\[（(][^\]）)]*[\]）)]\s*|\s*[A-F]型|\s*GM\b|'
        r'(?:装扮|时装)?(?:'
        r'腰甲|胫甲|护腿|绑腿|腿甲|护膝|裤甲|长裤|短裤|热裤|裙甲|长裙|短裙|战裙|裤子|裙子|'
        r'护面|面罩|面具|面纱|眼妆|眼罩|眼镜|耳环|耳坠|耳饰|护颈|'
        r'护肩|披肩|披风|羽翼|翅膀|围巾|颈饰|锁链|胸部|'
        r'乱发|碎发|长发|短发|卷发|直发|束发|盘发|马尾|发型|头发|'
        r'头盔|头饰|头冠|皇冠|王冠|发冠|发饰|发卡|发带|帽子|耳机|'
        r'胸甲|战甲|铠甲|盔甲|战袍|长袍|礼服|外套|夹克|上衣|'
        r'腰带|束腰|腰饰|腰部|'
        r'战靴|短靴|长靴|皮靴|马靴|凉鞋|鞋子|靴子|'
        r'脸部|下装|皮肤|肤色'
        r'))$'
    )

    def resolve_variant_color(info: dict) -> int:
        m = VARIANT_TAG_RE.search(info['name'] or '')
        if m:
            letter = m.group(1) or m.group(2)
            if letter:
                return ord(letter) - ord('A')
        return info['color'] if info['color'] >= 0 else 0

    def is_placeholder_name(nm: str) -> bool:
        s = (nm or '').strip()
        return (not s) or s in ('测试', 'test', 'TEST', '未命名') or s.isdigit() or bool(re.fullmatch(r'[a-z]{2,8}_\d+', s.lower()))

    def outfit_fp(slot_to_id: dict):
        body = tuple(sorted((sl, aid) for sl, aid in slot_to_id.items() if sl in BODY_SLOTS))
        if len(body) >= 2:
            return body
        return tuple(sorted(slot_to_id.items()))

    def derive_set_rarity(aids, fallback_num=-1):
        nums = [avatars[a]['rarity_num'] for a in aids if a in avatars and avatars[a]['rarity_num'] >= 0]
        rnum = max(nums) if nums else fallback_num
        return rnum, RARITIES.get(rnum, '高级')

    def clean_piece_prefix(nm: str) -> str:
        s = TAG_SUFFIX_RE.sub('', (nm or '').strip()).strip(' -·_')
        if '·' in s:
            left = s.split('·', 1)[0].strip(' -·_')
            if len(left) >= 2 and left not in GENERIC_PREFIXES:
                return left
        for _ in range(4):
            ns = SLOT_SUFFIX_RE.sub('', s).strip(' -·_')
            if ns == s or len(ns) < 2:
                break
            s = ns
        return s

    def common_set_name(aids, fallback_label):
        real_names = [avatars[a]['name'] for a in aids if a in avatars and not is_placeholder_name(avatars[a]['name'])]
        if not real_names:
            return fallback_label
        # Try longest common prefix of cleaned names
        cleaned = [clean_piece_prefix(n) for n in real_names]
        cleaned = [c for c in cleaned if len(c) >= 2]
        if len(cleaned) >= 2:
            prefix = cleaned[0]
            for c in cleaned[1:]:
                k = 0
                while k < len(prefix) and k < len(c) and prefix[k] == c[k]:
                    k += 1
                prefix = prefix[:k]
            prefix = prefix.strip(' -·_[]()（）')
            if len(prefix) >= 2:
                return prefix + ' 套装'
        # Fallback: coat or cap cleaned name
        return cleaned[0] + ' 套装' if cleaned else fallback_label

    # 1. Resolve all Cash Packages (stackable sets) and deduplicate identical outfits per job
    # Keep per (job, fp) -> (score, group, item_id, ordered_ids, rarity_zh, slot_to_id)
    chosen_sets = {}
    pkg_ids_used = {}
    for pid in pkg_map:
        by_slot, suitable = resolve_set(pid, 0)
        if len(by_slot) < 2:
            continue
        compatible = set(header['poses'])
        suit_valid = {j for j in suitable if j in header['poses']}
        if suit_valid:
            compatible.intersection_update(suit_valid)
        for sl, (aid, jobs) in by_slot.items():
            if jobs and '[all]' not in jobs:
                compatible.intersection_update(jobs)
        if not compatible:
            continue
        slot_to_id = {sl: aid for sl, (aid, _) in by_slot.items()}
        ordered_ids = list(slot_to_id.values())
        pname, prar = pkg_meta.get(pid, ('', -1))
        rnum, rzh = derive_set_rarity(ordered_ids, prar)
        fp = outfit_fp(slot_to_id)
        score = (0 if is_placeholder_name(pname) else 1, len(slot_to_id), -pid)
        for j in compatible:
            key = (j, fp)
            prev = chosen_sets.get(key)
            if prev is None or score > prev[0]:
                chosen_sets[key] = (score, 'stackable', pid, ordered_ids, rzh, slot_to_id)
        pkg_ids_used[pid] = (ordered_ids, rzh)

    # 2. Compose single-piece avatar sets per job (PartSet / SetName / EffectSet / Rare Sky Sets)
    # Index visual avatars by job for fast grouping
    job_avatars = defaultdict(list)
    all_jobs = list(header['poses'].keys())
    for aid, info in avatars.items():
        if not info['has_vis'] or info['slot'] in ('weapon', 'aura'):
            continue
        targets = all_jobs if '[all]' in info['fits'] else [j for j in info['fits'] if j in header['poses']]
        for j in targets:
            job_avatars[j].append((aid, info))

    composed_rows = []
    next_comp_id = 900000001
    for j, entries in job_avatars.items():
        # Group into candidate sets and build lookup tables for missing-slot completion
        groups = defaultdict(list)
        ps_skins = defaultdict(list)
        by_slot_color = defaultdict(list)
        unplaced_rare = []
        base_slot_variants = defaultdict(lambda: defaultdict(list))
        for aid, info in entries:
            sl = info['slot']
            c = resolve_variant_color(info)
            if sl in BODY_SLOTS:
                by_slot_color[(sl, c)].append((aid, info))
            ps_list = [p for p in info['part_sets'] if p not in (0, 2, 3)]
            if sl == 'skin':
                for ps in ps_list:
                    ps_skins[ps].append(aid)
                continue
            placed = False
            # Priority 1: Specific [part set index]
            for ps in ps_list:
                gkey = ('ps', ps, c)
                groups[gkey].append((aid, info))
                base_slot_variants[(gkey[:-1], sl)][c].append((aid, info))
                placed = True
            if placed:
                continue
            # Priority 2: Explicit [set name]
            if info['set_name']:
                gkey = ('sn', info['set_name'], c)
                groups[gkey].append((aid, info))
                base_slot_variants[(gkey[:-1], sl)][c].append((aid, info))
                continue
            # Priority 3: Rare/Unique Sky Set with [effect part set index]
            if info['effect_set'] > 0:
                gkey = ('eps', info['effect_set'], c)
                groups[gkey].append((aid, info))
                base_slot_variants[(gkey[:-1], sl)][c].append((aid, info))
                continue
            # Priority 4: Classic Rare/Unique Sky Sets grouped by cleaned name prefix + color
            if info['rarity_num'] >= 2 and not is_placeholder_name(info['name']):
                unplaced_rare.append((aid, info, c))
                pref = clean_piece_prefix(info['name'])
                if len(pref) >= 2 and pref not in GENERIC_PREFIXES:
                    groups[('rn', info['rarity_num'], pref, c)].append((aid, info))

        for k in by_slot_color:
            by_slot_color[k].sort(key=lambda x: (is_placeholder_name(x[1]['name']), x[0]))

        # Track color counts per base key so we only add [A型/B型] suffix when a set has multiple colors
        base_colors = defaultdict(set)
        for gkey in groups:
            base_colors[gkey[:-1]].add(gkey[-1])

        def _match_prefix_piece(sl, color, pref, dot_mode, target_rar, strict_rar):
            cands = []
            for aid, info in by_slot_color.get((sl, color), ()):
                nm = (info['name'] or '').strip()
                if is_placeholder_name(nm):
                    continue
                if dot_mode:
                    if not nm.startswith(pref + '·'):
                        continue
                else:
                    base_nm = TAG_SUFFIX_RE.sub('', nm).strip(' -·_')
                    if not base_nm.startswith(pref):
                        continue
                    rem = base_nm[len(pref):].strip(' -·_')
                    if not (1 <= len(rem) <= 6) or rem[0].isdigit():
                        continue
                rnum = info['rarity_num']
                if strict_rar and target_rar >= 0 and rnum != target_rar:
                    continue
                if not strict_rar and rnum < 1 and target_rar >= 1:
                    continue
                cands.append((rnum != target_rar, is_placeholder_name(nm), aid))
            if cands:
                cands.sort()
                return cands[0][2]
            return None

        for gkey, members in groups.items():
            by_slot = {}
            # Sort members so real Chinese names & lower IDs win per slot
            members.sort(key=lambda x: (is_placeholder_name(x[1]['name']), x[0]))
            for aid, info in members:
                sl = info['slot']
                if sl not in by_slot:
                    by_slot[sl] = aid
            min_slots = 3 if gkey[0] in ('ps', 'sn', 'eps') else 4

            # Pass A: complete missing body slots on Priority 4 ('rn') sets via rare unplaced prefix match
            if gkey[0] == 'rn' and 2 <= len(by_slot) < 8:
                rar_num, pref, col = gkey[1], gkey[2], gkey[3]
                if len(pref) >= 3 and pref not in GENERIC_PREFIXES:
                    for aid, info, uc in sorted(unplaced_rare, key=lambda x: (is_placeholder_name(x[1]['name']), x[0])):
                        sl = info['slot']
                        if sl not in BODY_SLOTS or sl in by_slot:
                            continue
                        if uc != col or info['rarity_num'] != rar_num:
                            continue
                        base_nm = TAG_SUFFIX_RE.sub('', info['name'] or '').strip(' -·_')
                        if not base_nm.startswith(pref):
                            continue
                        rem = base_nm[len(pref):].strip(' -·_')
                        if 1 <= len(rem) <= 6 and not rem[0].isdigit():
                            by_slot[sl] = aid

            # Pass B: backfill missing body slots for ps / sn / eps groups
            if gkey[0] in ('ps', 'sn', 'eps') and 3 <= len(by_slot) < 8:
                # B1: Inherit shared single-color piece inside the exact same base set
                col = gkey[-1]
                for sl in BODY_SLOTS:
                    if sl in by_slot:
                        continue
                    slot_vars = base_slot_variants.get((gkey[:-1], sl))
                    if slot_vars and len(slot_vars) == 1:
                        only_members = next(iter(slot_vars.values()))
                        only_members.sort(key=lambda x: (is_placeholder_name(x[1]['name']), x[0]))
                        by_slot[sl] = only_members[0][0]

                # B2: Exact set-name prefix lookup within the same job & color
                if len(by_slot) < 8:
                    cur_names = [
                        avatars[a]['name'] for s, a in by_slot.items()
                        if s in BODY_SLOTS and not is_placeholder_name(avatars[a]['name'])
                    ]
                    dot_counts = defaultdict(int)
                    for nm in cur_names:
                        if '·' in nm:
                            left = nm.split('·', 1)[0].strip(' -·_')
                            if len(left) >= 2 and left not in GENERIC_PREFIXES:
                                dot_counts[left] += 1
                    pref = ''
                    dot_mode = False
                    if dot_counts:
                        top_p, top_cnt = max(dot_counts.items(), key=lambda kv: kv[1])
                        if top_cnt >= 2:
                            pref, dot_mode = top_p, True
                    if not pref:
                        cleaned = [clean_piece_prefix(n) for n in cur_names]
                        cleaned = [c for c in cleaned if len(c) >= 4 and c not in GENERIC_PREFIXES]
                        if len(cleaned) >= 3:
                            lcp = cleaned[0]
                            for c in cleaned[1:]:
                                k = 0
                                while k < len(lcp) and k < len(c) and lcp[k] == c[k]:
                                    k += 1
                                lcp = lcp[:k]
                            lcp = lcp.strip(' -·_[]()（）')
                            if len(lcp) >= 4 and lcp not in GENERIC_PREFIXES:
                                pref = lcp
                    if pref:
                        target_rar, _ = derive_set_rarity(list(by_slot.values()), -1)
                        strict_rar = (gkey[0] == 'eps')
                        for sl in BODY_SLOTS:
                            if sl in by_slot:
                                continue
                            match_aid = _match_prefix_piece(sl, col, pref, dot_mode, target_rar, strict_rar)
                            if match_aid is not None:
                                by_slot[sl] = match_aid

            if len(by_slot) < min_slots:
                continue
            # Attach matching skin for specific part_set if available
            if gkey[0] == 'ps' and gkey[1] in ps_skins and 'skin' not in by_slot:
                skins = ps_skins[gkey[1]]
                c_idx = gkey[2]
                by_slot['skin'] = skins[c_idx] if 0 <= c_idx < len(skins) else skins[0]

            fp = outfit_fp(by_slot)
            ordered_ids = [by_slot[s] for s in (*BODY_SLOTS, 'skin') if s in by_slot]
            rnum, rzh = derive_set_rarity(ordered_ids, 1)

            # Build readable set name
            color_tag = ''
            if len(base_colors[gkey[:-1]]) > 1 and gkey[-1] in COLOR_LABELS:
                color_tag = f' [{COLOR_LABELS[gkey[-1]]}]'
            if gkey[0] == 'ps':
                base_name = partset_names.get(str(gkey[1]), '').strip()
                if not base_name:
                    base_name = common_set_name(ordered_ids, f'组合套装 #{gkey[1]}')
            elif gkey[0] == 'sn':
                base_name = gkey[1]
            elif gkey[0] == 'eps':
                base_name = common_set_name(ordered_ids, f'稀有装扮套装 #{gkey[1]}')
            else:
                base_name = gkey[2] + ' 套装'
            full_name = base_name + color_tag

            # Deduplicate with Package Sets: if same outfit already exists, keep the better-named one
            key = (j, fp)
            prev = chosen_sets.get(key)
            if prev is not None:
                prev_score, prev_g, prev_id, _pids, _prar, _pslots = prev
                # Keep package set unless it had a placeholder name ("测试") and composed set has a real name
                if prev_score[0] == 1 or is_placeholder_name(full_name):
                    continue
                # Upgrade placeholder package entry with this cleanly named composed set
            comp_id = next_comp_id
            next_comp_id += 1
            icon_aid = by_slot.get('coat') or by_slot.get('cap') or ordered_ids[0]
            icon_info = avatars[icon_aid]
            score = (0 if is_placeholder_name(full_name) else 1, len(by_slot), -comp_id)
            chosen_sets[key] = (score, 'composed_set', comp_id, ordered_ids, rzh, by_slot)
            composed_rows.append((
                'composed_set', comp_id, full_name, full_name,
                f'composed_set/{gkey[0]}_{comp_id}', '组合套装', rzh,
                j, icon_info['img'], icon_info['frame'],
                0, 20 + {'神话':0,'史诗':1,'传说':2,'神器':3,'稀有':4,'高级':5}.get(rzh, 6),
                '', dump(ordered_ids),
            ))

    # 3. Persist deduplicated Package Sets + Composed Sets into sqlite
    active_comp_ids = {cid for _sc, grp, cid, *_ in chosen_sets.values() if grp == 'composed_set'}
    wardrobe_set_rows = []
    for (j, _fp), (_sc, grp, sid, ordered_ids, rzh, _slots) in chosen_sets.items():
        wardrobe_set_rows.append((j, 'set', '', grp, sid))

    # Populate visual + derived rarity on every resolved cash package so direct ID lookups still work,
    # while wardrobe only exposes the deduplicated set list.
    for pid, (ordered_ids, rzh) in pkg_ids_used.items():
        db.execute("update item set visual=?, rar=? where g='stackable' and id=?", (dump(ordered_ids), rzh, pid))
    if composed_rows:
        db.executemany(
            'insert into item values (?,?,?,?,?,?,?,?,?,?,?,?,?,?)',
            [row for row in composed_rows if row[1] in active_comp_ids],
        )
    db.executemany('insert into wardrobe values(?,?,?,?,?)', wardrobe_set_rows)
    sets = len({(grp, sid) for _j, _m, _sl, grp, sid in wardrobe_set_rows})

    # 4. Build deduplicated combat equipment sets (equip_set table) for batch granting
    ARMOR_MAT_MAP = {
        'cloth': '布甲', 'leather': '皮甲', 'larmor': '轻甲', 'light': '轻甲',
        'lightarmor': '轻甲', 'harmor': '重甲', 'heavy': '重甲', 'heavyarmor': '重甲', 'plate': '板甲',
    }
    MAT_ORDER = ('布甲', '皮甲', '轻甲', '重甲', '板甲')
    SLOT_ORDER = {
        '武器': 0, '防具-头肩': 1, '防具-上衣': 2, '防具-下装': 3, '防具-腰带': 4, '防具-鞋子': 5,
        '首饰-手镯': 6, '首饰-项链': 7, '首饰-戒指': 8,
        '特殊装备-辅助装备': 9, '特殊装备-魔法石': 10, '特殊装备-耳环': 11,
        '称号': 12, '护石': 13,
    }
    SET_RAR_RANK = {'神话': 0, '史诗': 1, '传说': 2, '勇者': 3, '神器': 4, '稀有': 5, '高级': 6, '普通': 7}

    def detect_armor_mat(item_info: dict) -> str:
        if not item_info['cat'].startswith('防具-'):
            return ''
        parts = item_info['path'].lower().replace('\\', '/').split('/')
        for p in parts:
            if p in ARMOR_MAT_MAP:
                return ARMOR_MAT_MAP[p]
        return ''

    def gear_is_old(item_info: dict) -> bool:
        nm = (item_info['name'] or '').strip()
        return nm.startswith('(旧)') or nm.startswith('[旧]') or nm.lower().startswith('(old)') or '/old/' in item_info['path'].lower()

    def build_set_row(set_id: str, psi_val: int, members: list[dict], source_name: str = ''):
        if len(members) < 2:
            return None
        dedup = {}
        # Pick the single cleanest canonical item per (material_bucket, slot_cat, is_mythic)
        ordered = sorted(
            members,
            key=lambda m: (
                bool(m['non_drop']),
                bool(m['is_sealing']),
                gear_is_old(m),
                is_placeholder_name(m['name']),
                m['id'],
            ),
        )
        for m in ordered:
            mat = detect_armor_mat(m)
            is_myth = 1 if m['rar_num'] == 7 else 0
            key = (mat, m['cat'], is_myth)
            if key not in dedup:
                dedup[key] = dict(
                    id=m['id'], name=m['name'], cat=m['cat'], rar=m['rar'],
                    img=m['img'], frame=m['frame'], is_mythic=bool(is_myth),
                    _min_lv=m['min_lv'], _jobs=m['jobs'], _rar_num=m['rar_num'],
                    _set_name=m['set_name'], _mat=mat,
                )
        mat_list = [mt for mt in MAT_ORDER if any(k[0] == mt for k in dedup)]
        shared_entries = [v for k, v in dedup.items() if k[0] == '']
        variants = {}
        if mat_list:
            default_mat = '板甲' if '板甲' in mat_list else mat_list[0]
            for mt in mat_list:
                mat_entries = [v for k, v in dedup.items() if k[0] == mt]
                combined = mat_entries + shared_entries
                combined.sort(key=lambda x: (SLOT_ORDER.get(x['cat'], 99), int(x['is_mythic']), x['id']))
                variants[mt] = combined
        else:
            default_mat = 'default'
            combined = sorted(shared_entries, key=lambda x: (SLOT_ORDER.get(x['cat'], 99), int(x['is_mythic']), x['id']))
            variants['default'] = combined

        def_list = variants[default_mat]
        def_slots = {x['cat'] for x in def_list}
        if len(def_slots) < 2:
            return None

        # Strip placeholder/nameless sets where no piece has a real name
        real_piece_names = [x['name'] for x in def_list if not is_placeholder_name(x['name'])]
        if not real_piece_names:
            return None

        # Resolve display name
        sname = (source_name or '').strip()
        if not sname and psi_val > 0:
            sname = partset_names.get(str(psi_val), '').strip()
        if not sname:
            for x in def_list:
                if x['_set_name'] and not is_placeholder_name(x['_set_name']):
                    sname = x['_set_name'].strip()
                    break
        if not sname:
            cleaned = [clean_piece_prefix(n) for n in real_piece_names]
            cleaned = [c for c in cleaned if len(c) >= 2]
            if len(cleaned) >= 2:
                pref = cleaned[0]
                for c in cleaned[1:]:
                    idx_k = 0
                    while idx_k < len(pref) and idx_k < len(c) and pref[idx_k] == c[idx_k]:
                        idx_k += 1
                    pref = pref[:idx_k]
                pref = pref.strip(' -·_[]()（）的之:')
                if len(pref) >= 2:
                    sname = pref + ' 套装'
        if not sname:
            sname = f'装备套装 #{psi_val}' if psi_val > 0 else f'装备套装 {set_id}'

        has_mythic = int(any(x['is_mythic'] for plist in variants.values() for x in plist))
        non_myth_rars = [x['_rar_num'] for x in def_list if not x['is_mythic'] and x['_rar_num'] >= 0]
        base_rar_num = max(non_myth_rars) if non_myth_rars else max(x['_rar_num'] for x in def_list)
        base_rar = RARITIES.get(base_rar_num, '普通')
        top_rar = '神话' if has_mythic else base_rar

        if base_rar == '勇者':
            set_kind = '异界套装'
        elif all(sl.startswith('防具-') for sl in def_slots):
            set_kind = '防具套装'
        elif all(sl.startswith('首饰-') for sl in def_slots):
            set_kind = '首饰套装'
        elif all(sl.startswith('特殊装备-') for sl in def_slots):
            set_kind = '特殊装备套装'
        elif all(sl == '武器' for sl in def_slots):
            set_kind = '武器套装'
        else:
            set_kind = '混搭/综合套装'

        lvs = [x['_min_lv'] for x in def_list if x['_min_lv'] > 0]
        if 100 in lvs:
            min_lv = 100
        elif lvs:
            min_lv = max(lvs)
        else:
            min_lv = 0

        # Jobs: if any piece allows [all] or has no job restriction, mark [all]
        job_set = set()
        all_ok = False
        for x in def_list:
            jlist = x['_jobs']
            if not jlist or '[all]' in jlist:
                all_ok = True
                break
            job_set.update(jlist)
        jobs_str = '[all]' if all_ok else '|'.join(sorted(job_set))

        # Representative icon (prefer coat -> shoulder -> weapon -> wrist -> first item)
        rep = None
        for prefer_cat in ('防具-上衣', '防具-头肩', '武器', '首饰-手镯', '特殊装备-辅助装备'):
            cands = [x for x in def_list if x['cat'] == prefer_cat]
            if cands:
                cands.sort(key=lambda x: (not x['is_mythic'], x['id']))
                rep = cands[0]
                break
        if rep is None:
            rep = def_list[0]

        search_tokens = [set_id.lower(), sname.lower()]
        if psi_val > 0:
            search_tokens.append(str(psi_val))
        clean_variants = {}
        for vk, vlist in variants.items():
            out_list = []
            for x in vlist:
                search_tokens.append(str(x['id']))
                search_tokens.append((x['name'] or '').lower())
                out_list.append(dict(
                    id=x['id'], name=x['name'], cat=x['cat'], rar=x['rar'],
                    img=x['img'], frame=x['frame'], is_mythic=x['is_mythic'],
                ))
            clean_variants[vk] = out_list

        rar_idx = SET_RAR_RANK.get(top_rar, 8)
        rank_val = (
            (0 if min_lv >= 100 else 10_000_000)
            + (0 if has_mythic else 2_000_000)
            + rar_idx * 200_000
            + max(0, 200 - min_lv) * 500
            + max(0, 50 - len(def_slots)) * 5
        )
        items_payload = dict(default_material=default_mat, variants=clean_variants)
        return (
            set_id, psi_val, sname, set_kind, top_rar, has_mythic, min_lv,
            len(def_slots), '|'.join(mat_list), jobs_str, rep['img'], rep['frame'],
            dump(items_payload), ' '.join(dict.fromkeys(t for t in search_tokens if t)), rank_val,
        )

    psi_groups = defaultdict(list)
    for info in gear_equip.values():
        for psi in info['part_sets']:
            psi_groups[psi].append(info)

    covered_ids = set()
    equip_set_rows = []
    for psi in sorted(psi_groups.keys()):
        members = psi_groups[psi]
        row_data = build_set_row(f'psi:{psi}', psi, members)
        if row_data is not None:
            equip_set_rows.append(row_data)
            for m in members:
                covered_ids.add(m['id'])

    # Source B: [set item master] / [set item] for any set not covered by multi-piece PSI
    master_groups = defaultdict(dict)
    for info in gear_equip.values():
        if info['id'] in covered_ids:
            continue
        if info['set_master'] > 0:
            master_groups[info['set_master']][info['id']] = info
            if info['set_master'] in gear_equip:
                master_groups[info['set_master']][info['set_master']] = gear_equip[info['set_master']]
        if info['set_items']:
            master_groups[info['id']][info['id']] = info
            for sid in info['set_items']:
                if sid in gear_equip:
                    master_groups[info['id']][sid] = gear_equip[sid]
    for mid in sorted(master_groups.keys()):
        members = list(master_groups[mid].values())
        row_data = build_set_row(f'master:{mid}', 0, members)
        if row_data is not None:
            equip_set_rows.append(row_data)

    if equip_set_rows:
        db.executemany(
            'insert into equip_set values (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)',
            equip_set_rows,
        )
    db.executescript(
        'CREATE INDEX page ON item(rank,id,g);'
        'CREATE INDEX byid ON item(id,grantmode);'
        'CREATE INDEX category ON item(cat,rank,id);'
        'CREATE INDEX outfit ON wardrobe(job,mode,slot,id);'
        'CREATE INDEX equip_set_rank ON equip_set(rank,id);'
        'CREATE INDEX equip_set_kind ON equip_set(set_kind,rank,id);'
        'ANALYZE;'
    )
    db.commit();db.close()
    (dest/'loot.json').write_text(dump(loot),encoding='utf8')
    if rt.inputs()!=baseline:raise RuntimeError('基础目录在导入期间发生变化，未切换')
    meta=dict(generation=generation,source=header['source'],inputs=baseline,counts=counts,sets=sets,equip_sets=len(equip_set_rows),extra_gear=extra,extra_stackable=ns)
    if pvf_meta:
        meta['pvf']=dict(pvf_meta)
    if activate:
        core.atomic(rt.DATA/'current.json',meta)
    return meta


_NON_DROP_PATH_TOKENS = (
    'jumping', 'pvp', 'dummy', 'temp', 'trial', 'event',
    'pcbang', 'pc_bang', 'pcroom', 'pc_room', 'rental',
    'growing', 'growth', 'chn_', 'jpn_', 'twn_', 'apc_',
    'tower_of_despair',
)
_NON_DROP_NAME_TAGS = (
    '[活动]', '(活动)', '[event]', '(event)',
    '[网吧]', '网吧', '[pcbang]', '[pc방]',
    '[期限]', '（限时）', '(限时)', '[限时]',
    '[租赁]', '租借', '[rental]',
    '[成长型]', '成长型', '[成长]',
    '[决斗场]', '[pvp]', '[任务]', '[quest]',
    '[试]', '[试炼]', '[trial]', '先行体验',
    '测试用', '[dummy]', 'dummy', '[大赛用]', '[e] ',
)
_NON_DROP_PRESENCE_FIELDS = (
    '[Rental Service]', '[equipment grow]', '[usable period]',
    '[expiration date]', '[item growtype]',
)
_NON_DROP_IMPOSSIBLE_TAGS = frozenset({'disjoint', 'event'})
_NON_DROP_CATEGORY_TOKENS = ('event', 'pcbang', 'rental', 'pvp', 'dummy', 'growing', 'growth', 'quest')


def _is_non_drop_equipment(r: dict, vals, name: str, nameless: bool) -> bool:
    if nameless:
        return True
    path_lower = str(r.get('Path', '')).lower()
    if any(tok in path_lower for tok in _NON_DROP_PATH_TOKENS):
        return True
    raw_names = ' '.join([name or '', *(vals or ())]).lower()
    if any(tag in raw_names for tag in _NON_DROP_NAME_TAGS) or raw_names.strip().startswith('[e]'):
        return True
    fields = r.get('Fields') or {}
    for k in _NON_DROP_PRESENCE_FIELDS:
        if fields.get(k):
            return True
    for tok in fields.get('[attach type]') or ():
        if str(tok.get('text', '')).lower() == '[trade delete]':
            return True
    for tok in fields.get('[impossible contents]') or ():
        if str(tok.get('text', '')).lower() in _NON_DROP_IMPOSSIBLE_TAGS:
            return True
    for tok in fields.get('[item category]') or ():
        txt = str(tok.get('text', '')).lower()
        if any(c in txt for c in _NON_DROP_CATEGORY_TOKENS):
            return True
    return False


def main():
    ap=argparse.ArgumentParser()
    ap.add_argument('--raw',default='')
    ap.add_argument('--pvf-path',default='')
    ap.add_argument('--pvf-fingerprint',default='')
    args=ap.parse_args()
    pvf_meta=None
    if args.pvf_path:
        p=Path(args.pvf_path)
        st=p.stat() if p.is_file() else None
        pvf_meta=dict(path=str(p),size=st.st_size if st else 0,mtime_ns=st.st_mtime_ns if st else 0,
                      fingerprint=args.pvf_fingerprint or '')
    meta=build_from_jsonl(args.raw or None, pvf_meta=pvf_meta, activate=True)
    print(meta)


if __name__=='__main__':main()
