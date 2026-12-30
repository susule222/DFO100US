# -*- coding: utf-8 -*-
r"""Fill all blank item names across catalog/booster popups and item string tables in US100 Script.pvf.

Root cause verified from DFO_unpacked.exe (0x14065773d / 0x14192c80d -> 0x143259970 GetItemName)
and live Script.pvf:
  - Catalog ("目录") popups render icon + item name fetched via GetItemName(item_id), reading
    `name_<id>` / `chn_name_<id>` / `uv_name_<id>` from `string/stackable.uv.str`,
    `string/equipment.uv.str`, and `string/creature.uv.str`.
  - Original US100 `Script.pvf` left thousands of item names blank (`name_<id>` with empty value),
    including Event 599 (`考勤大作战`), Event 620 (`达尔维`), Arad Pass (`阿拉德通行证`), 17th Anniversary,
    and 30,000+ booster/selection catalog items whose Korean names remain intact in `*.kor.str`.

Resolution pipeline (NEVER overwrites existing non-empty values; 0 Hangul output):
  1. Tier 1: Curated active-event Simplified Chinese names & explains + no-KR `[name]` alias fixes.
  2. Tier 2: Official clean item/skill/character `(*.kor.str -> *.uv.str)` exact, normalized, and tag-stripped lookup.
  3. Tier 3: Structured DNF regex templates (tickets, emblems + skill lookup, Lv105 boxes, SD/petits).
  4. Tier 4: Curated DNF multi-word + DP morpheme segmentation + Hangul phonetic safety fallback,
             plus booster parent-theme + job/part fallback for no-KR avatar entries.

Merges via `pvfmerge`, performs strict UTF-16LE + read-back + catalog zero-blank verification,
backs up live `Script.pvf` with SHA-256 manifest, rewraps to US100 format, and installs atomically.
"""
from __future__ import annotations

import argparse
import gzip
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

STK_UV_ENTRY = 'string/stackable.uv.str'
EQ_UV_ENTRY = 'string/equipment.uv.str'
CR_UV_ENTRY = 'string/creature.uv.str'
TARGET_UV_ENTRIES = (STK_UV_ENTRY, EQ_UV_ENTRY, CR_UV_ENTRY)

INSPECT_FILES = (
    'string/stackable.uv.str',
    'string/stackable.kor.str',
    'string/equipment.uv.str',
    'string/equipment.kor.str',
    'string/creature.uv.str',
    'string/creature.kor.str',
    'string/skill.uv.str',
    'string/skill.kor.str',
    'string/character.uv.str',
    'string/character.kor.str',
)

BOOSTERS_CATALOG = ROOT / 'server-us100' / 'configs' / 'us100' / 'boosters.generated.json.gz'
STAGE_DIR = ROOT / 'runtime' / 'catalog-pvf-localize-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'catalog-pvf-localize-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'

KO_RE = re.compile(r'[\uac00-\ud7a3]')
ZH_RE = re.compile(r'[\u4e00-\u9fff]')
NAME_KEY_PREFIXES = ('name_', 'chn_name_', 'uv_name_')
PLACEHOLDER_VALUES = frozenset({'测试', 'test', 'null', 'n/a', 'none', '미사용', '삭제', 'dummy'})
NOISY_MT_FRAGMENTS = ('哈利dom', '哈利多姆', '突飞猛进', '药酒', '计数箱', '时间指南石', '可获取。', '如下支付')

# Tier 1: Curated active-event Simplified Chinese names (applied only if currently blank)
CURATED_STK_NAMES: dict[str, str] = {
    # Event 599 (考勤大作战) children — covers any unpatched baseline cleanly
    'name_10327769': '璀璨的时间之砂',
    'name_10331888': '副本材料普通自选礼盒',
    'name_10331889': '副本材料高级自选礼盒',
    'name_10331890': '副本材料顶级自选礼盒',
    'name_10331891': '装备品级调整箱礼盒 (3个)',
    'name_10331892': '璀璨的时间之砂礼盒 (50个)',
    'name_10331893': '史诗增益药剂自选礼盒',
    'name_10331894': '纯净的黄金增幅书',
    'name_10331895': '变异的扭转书 [活动]',
    'name_10331896': '异界气息清除卷轴 [活动]',
    'name_10331897': '异界气息净化书 [活动]',
    'name_10331898': '神话专属属性调整箱 [活动]',
    'name_10331899': '成长胶囊 [10%%]',
    'name_10331900': '1级升级券 (Lv.1~99)',
    'name_10331901': '便携式锻造炉',
    'name_10331902': '+3 装备锻造券 (51%%) [活动]',
    'name_10331903': '+4 装备锻造券 (51%%) [活动]',
    'name_10331904': '+5 装备锻造券 (51%%) [活动]',
    'name_10331905': '+6 装备锻造券 (51%%) [活动]',
    'name_10331906': '+7 装备锻造券 (51%%) [活动]',
    'name_10331907': '+3 装备锻造券 (100%%) [活动]',
    'name_10331908': '+4 装备锻造券 (100%%) [活动]',
    'name_10331909': '+5 装备锻造券 (100%%) [活动]',
    'name_10331910': '+6 装备锻造券 (100%%) [活动]',
    'name_10331911': '一次性强化器',
    'name_10331912': '+6 装备强化券 (51%%) [活动]',
    'name_10331913': '+7 装备强化券 (51%%) [活动]',
    'name_10331914': '+8 装备强化券 (51%%) [活动]',
    'name_10331915': '+9 装备强化券 (51%%) [活动]',
    'name_10331916': '+10 装备强化券 (51%%) [活动]',
    'name_10331917': '+11 装备强化券 (51%%) [活动]',
    'name_10331918': '+6 装备强化券 (100%%) [活动]',
    'name_10331919': '+7 装备强化券 (100%%) [活动]',
    'name_10331920': '+8 装备强化券 (100%%) [活动]',
    'name_10331921': '+9 装备强化券 (100%%) [活动]',
    'name_10331922': '+10 装备强化券 (100%%) [活动]',
    'name_10331923': '一次性增幅器',
    'name_10331924': '+6 装备增幅券 (51%%) [活动]',
    'name_10331925': '+7 装备增幅券 (51%%) [活动]',
    'name_10331926': '+8 装备增幅券 (51%%) [活动]',
    'name_10331927': '+9 装备增幅券 (51%%) [活动]',
    'name_10331928': '+10 装备增幅券 (51%%) [活动]',
    'name_10331929': '+11 装备增幅券 (51%%) [活动]',
    'name_10331930': '+6 装备增幅券 (100%%) [活动]',
    'name_10331931': '+7 装备增幅券 (100%%) [活动]',
    'name_10331932': '+8 装备增幅券 (100%%) [活动]',
    'name_10331933': '+9 装备增幅券 (100%%) [活动]',
    'name_10331934': '+10 装备增幅券 (100%%) [活动]',
    'name_10331935': '德利拉的修理券 (单部位)',
    'name_10331936': '德利拉的修理券 (全部位)',
    'name_10331937': '一次性勋章强化器',
    # Event 620 / Arad Pass / 17th active stackables
    'name_10335371': '归来的海上列车夏日度假装扮全套礼盒',
    'name_10338375': '皇家通行证亚洲旅行[蒙古]装扮全套礼盒 [期限]',
    'name_10338376': '皇家通行证亚洲旅行[日本]装扮全套礼盒 [期限]',
    'name_10338377': '皇家通行证亚洲旅行[中国]装扮全套礼盒 [期限]',
    'name_10326078': '露娜的史诗增益药剂 [仅限当前武器!]',
    'name_10326079': '露娜的史诗增益药剂 [仅限防具!]',
    'name_10326080': '露娜的史诗增益药剂 [额外掉落史诗!]',
    'name_10326081': '露娜的史诗增益药剂 [仅限首饰/特殊装备!]',
    'name_10326082': '露娜的史诗增益药剂 [仅限指定套装!]',
    'name_10326083': '无限制精神刺激灵药 [期限]',
    'name_10326084': '无限制斗神之吼秘药 [期限]',
    'name_10326085': '[活动] 时间引导石',
    'name_10326962': '高丝萝莉皮肤装扮自选礼盒',
    'name_10326963': '灿烂的徽章自选礼盒',
    'name_10326975': '高丝萝莉装扮自选礼盒 (上衣)',
    'name_10326976': '高丝萝莉装扮自选礼盒 (下装)',
    'name_10326978': '高丝萝莉装扮自选礼盒 (胸部)',
    'name_10326979': '高丝萝莉装扮自选礼盒 (脸部)',
    'name_10326981': '高丝萝莉装扮自选礼盒 (腰部)',
    'name_10326982': '高丝萝莉装扮自选礼盒 (鞋子)',
    'name_10326984': '高丝萝莉装扮自选礼盒 (头发)',
    'name_10326985': '高丝萝莉装扮自选礼盒 (帽子)',
    'name_10327594': '强化10级升级券',
    'name_10327725': '成长之契约 (30天)',
    'name_10327726': '晶之契约 (30天)',
    'name_10336575': '毁坏的寂静城 (普通) 入场券',
    'name_10336576': '贵族机要 (普通) 入场券',
    'name_10336577': '机械七战神实验室 (普通) 入场券',
    'name_10338001': '[11月] +10 装备增幅券 (70%%)',
    'name_10338209': '一次性装备属性等级转移券',
    # Legacy stackables whose `name_<id>` is blank in both uv & kor (alt-key aliases or unlabelled boxes)
    'name_50001245': '自选徽章礼盒',
    'name_50001294': '自选徽章礼盒',
    'name_50001295': '一次性装备强化器',
    'name_50001296': '凯丽的锐眼药剂',
    'name_50001626': 'x3 成长药水 (30分钟)',
    'name_50001627': '成长胶囊 [10%%]',
    'name_50001630': '一次性装备强化器',
    'name_50001631': '一次性武器锻造器',
    'name_50001632': '西莫娜的规划书',
    'name_50001633': '西莫娜的推荐书',
    'name_50001860': '西莫娜的保证书',
    'name_50010391': '魔界抗疲劳秘药 (50点)',
    'name_50010392': '魔界抗疲劳秘药 (100点)',
    'name_50010394': '圣物 : 荣耀的天马守护神防具礼盒',
    'name_50010395': '银质金库升级工具',
    'name_50010396': '物品栏扩展券 [活动]',
    'name_50010400': '金库升级工具',
    'name_50010401': '异界气息清除卷轴',
    'name_50010402': '一次性增幅器',
    'name_50010524': '魔界抗疲劳秘药 (30点)',
    'name_50010525': '物品栏扩展券',
    'name_50010578': '黄金装备品级调整箱',
    'name_50010580': '凯丽的强化器礼盒',
    'name_50010581': '克伦特的增幅器礼盒',
    'name_50010704': '活动辅助消耗品礼盒',
    'name_50010786': '装备品级调整箱',
    'name_50010787': '异界气息清除卷轴',
    'name_50010788': '异界气息净化书',
    'name_50010840': '二次觉醒任务完成券',
    'name_50010841': '耳环任务完成券',
    'name_50010842': '异次元碎片礼盒',
    'name_50022047': '高强化阿尔高斯卡片',
    'name_50022049': '全金属机甲斗神卡纳普斯卡片',
    'name_50022051': '被污染的卡丽娜卡片',
    'name_50022053': '魔法攻击力 +30 卡片',
    'name_50022056': '物理攻击力 +30 卡片',
    'name_50022059': '净化之施内德卡片',
    'name_50023333': '银龙之球',
    'name_50030208': '白色圣诞节祝福药剂',
    'name_50031295': '斯芬克斯之眼礼盒',
    'name_50050916': '活动惊喜支援礼盒',
    'name_50050996': '活动纪念材料 I',
    'name_50050997': '活动纪念材料 II',
    'name_50080598': '活动限定怪物卡片',
    'name_590005419': '稀有克隆装扮礼盒 (无法交易)',
    'name_590005438': '黑色恐怖之阿斯特罗斯宝珠',
}

CURATED_STK_EXPLAINS: dict[str, str] = {
    'explain_10327769': '可用于挑战黑夜魔境/智慧的引导等地下城或兑换活动奖励的闪烁时间之砂。',
    'explain_10331888': '开启后，可从基础副本材料中任选1种获得。',
    'explain_10331889': '开启后，可从高阶副本材料中任选1种获得。',
    'explain_10331890': '开启后，可从顶级副本材料中任选1种获得。',
    'explain_10331891': '开启后，可获得3个装备品级调整箱。',
    'explain_10331892': '开启后，可获得50个璀璨的时间之砂。',
    'explain_10331893': '开启后，可从史诗掉落祈愿灵药中任选1种获得。',
    'explain_10331894': '使用后，可为装备赋予异界气息并定向随机增幅至指定数值。',
    'explain_10331895': '使用后，可将蕴含已净化异界气息的装备属性扭转为其他异次元属性。',
    'explain_10331896': '使用后，可清除装备上的异界气息（同时移除增幅等级）。',
    'explain_10331897': '使用后，可净化装备上被污染的异界气息，使其可穿戴并赋予异次元属性。',
    'explain_10331898': '仅限神话装备使用，可保留其他属性并仅对选中的1条神话专属属性进行品级调整。',
    'explain_10331899': '使用后，可获得当前等级升级所需经验值的10%%。',
    'explain_10331900': 'Lv.1~99角色使用后，可直接提升1级。',
    'explain_10331901': '使用后，可在不消耗强烈气息的情况下尝试锻造1次武器。',
    'explain_10331911': '使用后，可在不消耗金币与无色小晶块的情况下尝试强化1次装备。',
    'explain_10331923': '使用后，可在不消耗金币与矛盾结晶体等材料的情况下尝试增幅1次装备。',
    'explain_10331935': '使用后，可免费修理1件穿戴中或背包内的装备耐久度。',
    'explain_10331936': '使用后，可免费修理当前穿戴中的所有装备耐久度。',
    'explain_10331937': '使用后，可在不消耗材料的情况下尝试强化1次公会勋章。',
}

CURATED_CR_NAMES: dict[str, str] = {
    'name_821': 'SD 绯红玫瑰 [老练]',
    'name_2000_skill_0001': '死亡之羽',
    'name_2000_skill_0002': '向前方瞬移后将羽毛落于地面生成魔法阵，随后引爆魔法阵对区域内的怪物造成伤害。',
    'name_2001_skill_0001': '死亡之羽',
    'name_2001_skill_0002': '向前方瞬移后将羽毛落于地面生成魔法阵，随后引爆魔法阵对区域内的怪物造成伤害。',
    'name_2002': '雷光射手维多利亚',
    'name_2002_skill_0001': '终极五连雷霆射击',
    'name_2002_skill_0002': '在前方生成五芒星魔法阵，使区域内怪物陷入100Lv束缚控制状态3秒，随后向魔法阵上方发射五支箭矢造成伤害。',
    'name_2003': '呼风圣女格洛丽亚',
    'name_2003_skill_0001': '远古风暴之环',
}

CURATED_EQ_NAMES: dict[str, str] = {
    'name_63182': '迷你贝贝 [活动]',
    'name_100990787': 'SD 虎年赛丽亚',
    'name_100990809': 'SD 羊年赛丽亚',
}

AVATAR_JOB_CODE_ZH: dict[int, str] = {
    101: '男鬼剑士',
    102: '女格斗家',
    103: '男格斗家',
    104: '男神枪手',
    105: '女神枪手',
    106: '女魔法师',
    107: '男魔法师',
    108: '男圣职者',
    109: '暗夜使者',
    112: '女鬼剑士',
    113: '守护者',
    114: '魔枪士',
    115: '女圣职者',
    116: '枪剑士',
}

AVATAR_PART_CODE_ZH: dict[int, str] = {
    50: '上衣',
    51: '下装',
    52: '胸部',
    53: '腰部',
    54: '鞋子',
    55: '帽子',
    56: '头发',
    57: '脸部',
    58: '皮肤',
    59: '光环',
    60: '武器装扮',
}

TAG_MAP: dict[str, str] = {
    '이벤트': '活动',
    '기간제': '期限',
    '거래불가': '无法交易',
    '교환불가': '无法交易',
    '교환 가능': '可交易',
    '계정귀속': '账号绑定',
    '계정 귀속': '账号绑定',
    '대회용': '大赛用',
    'pc방': '网吧',
    '세라': '点券',
    '마일리지': '积分',
    '증정용': '赠品',
    '테스트': '测试',
    '테스트용': '测试用',
    '대여': '租借',
    '대여이벤트': '租借活动',
    '평범한': '普通',
    '단련된': '熟练',
    '노련한': '老练',
    '고결한': '高洁',
    '딜러형': '输出型',
    '버퍼형': '辅助型',
    '몽골': '蒙古',
    '일본': '日本',
    '중국': '中国',
    '한국': '韩国',
    '가죽': '皮甲',
    '경갑': '轻甲',
    '중갑': '重甲',
    '천': '布甲',
    '판금': '板甲',
    'event': '活动',
}

ARMOR_MAT_ZH = {'천': '布甲', '가죽': '皮甲', '경갑': '轻甲', '중갑': '重甲', '판금': '板甲'}
EQUIP_SLOT_ZH = {
    '머리어깨': '头肩',
    '어깨': '护肩',
    '상의': '上衣',
    '하의': '下装',
    '벨트': '腰带',
    '허리': '腰部',
    '신발': '鞋',
    '팔찌': '手镯',
    '목걸이': '项链',
    '반지': '戒指',
    '보조장비': '辅助装备',
    '마법석': '魔法石',
    '귀걸이': '耳环',
    '무기': '武器',
    '방어구': '防具',
    '악세서리': '首饰',
    '특수장비': '特殊装备',
    '장비': '装备',
}

EMBLEM_TIER_ZH = {
    '빛나는': '闪耀的',
    '화려한': '华丽的',
    '찬란한': '灿烂的',
    '영롱한': '玲珑的',
    '플래티넘': '白金',
}
EMBLEM_COLOR_ZH = {
    '붉은빛': '红色',
    '푸른빛': '蓝色',
    '노란빛': '黄色',
    '녹색빛': '绿色',
    '듀얼': '双重',
    '레드': '红',
    '블루': '蓝',
    '옐로우': '黄',
    '그린': '绿',
}
EMBLEM_STAT_ZH: dict[str, str] = {
    '힘': '力量',
    '지능': '智力',
    '체력': '体力',
    '정신력': '精神',
    '모든스탯': '所有属性',
    '물리크리티컬': '物理暴击',
    '마법크리티컬': '魔法暴击',
    '공격속도': '攻击速度',
    '이동속도': '移动速度',
    '캐스트속도': '施放速度',
    '적중률': '命中率',
    '회피율': '回避率',
    '마법방어': '魔法防御',
    '물리방어': '物理防御',
    'HP MAX': 'HP MAX',
    'MP MAX': 'MP MAX',
    'HP회복': 'HP恢复',
    'MP회복': 'MP恢复',
    '힛리커버리': '硬直',
    '경직도': '硬直',
    '점프력': '跳跃力',
    '모든 속성 저항': '所有属性抗性',
    '화속성 저항': '火属性抗性',
    '수속성 저항': '冰属性抗性',
    '명속성 저항': '光属性抗性',
    '암속성 저항': '暗属性抗性',
}

# Exact standalone tokens (may be 1-char Hangul words like 알/용/개/구/방/빅 without causing false splits inside longer words)
WHOLE_WORD_LEX: dict[str, str] = {
    '의': '之', '를': '', '을': '', '과': '与', '와': '与', '및': '与',
    '알': '蛋', '용': '龙', '개': '个', '월': '月', '일': '天', '방': '房', '서': '书', '구': '球',
    '옥': '玉', '탈': '面具', '검': '剑', '칼': '刃', '도': '刀', '별': '星', '달': '月', '눈': '眼瞳',
    '귀': '耳', '뿔': '角', '털': '毛绒', '끈': '系带', '띠': '腰带', '핀': '发卡', '징': '铆钉',
    '술': '流苏', '심': '芯', '독': '剧毒', '금': '金', '청': '青', '적': '红', '흑': '黑', '백': '白',
    '여': '女', '남': '男', '새': '新', '큰': '大', '빅': '大', '롱': '长', '숏': '短', '긴': '长',
    '컷': '剪', '탑': '露脐上衣', '넥': '领', '캡': '鸭舌帽', '햇': '礼帽', '퍼': '毛绒', '룩': '造型',
    '티': 'T恤', '힐': '高跟鞋', '링': '环', '윙': '羽翼', '캣': '猫', '쥐': '鼠', '양': '羊',
    '소': '牛', '뱀': '蛇', '닭': '鸡', '곰': '熊', '꽃': '花', '신': '神', '빛': '光', '봄': '春',
    '천': '布甲', '진': '真', '연': '浅', '흰': '白', '분': '粉', '두': '头', '차': '茶', '본': '骨',
    '건': '枪', '컬': '卷', '펌': '烫发', '힘': '力量', '색': '色', '형': '型', '제': '制',
}

# Safe multi-char (and particle/suffix) morpheme lexicon for intra-word DP segmentation
MORPHEME_LEX: dict[str, str] = {
    # Particles / suffixes / modifiers
    '의': '之', '를': '', '을': '', '과': '与', '와': '与', '및': '与', '에서': '', '으로': '',
    '용': '用', '형': '型', '제': '制', '식': '式', '풍': '风', '색': '色', '빛': '光', '들': '',
    # Multi-word phrases
    '죽은 자의 성': '寂静城', '노블레스 코드': '贵族机要', '마이스터의 실험실': '机械七战神实验室',
    '근원을 삼킨': '吞噬本源', '심연의 편린': '深渊之鳞', '영광의 오로바스': '荣耀的天马守护神',
    '아라드를 걷는': '漫步阿拉德', '아라드 패스': '阿拉德通行证', '왕립 아라드 고교': '皇家阿拉德高中',
    '천상의 기사': '天界骑士', '원탁의 기사': '圆桌骑士', '사막의 수호자': '沙漠守护者',
    '수인족 영웅': '兽人族英雄', '아시아 여행': '亚洲旅行', '서부 보안관': '西部警长', '해상 열차': '海上列车',
    '뇌광의 사수': '雷光射手', '폭풍을 부르는 성녀': '呼风圣女', '죽음의 깃털': '死亡之羽',
    '파이널 파이브 썬더볼트 샷': '终极五连雷霆射击', '에이션트 써클 스톰': '远古风暴之环',
    '진 각성': '三次觉醒', '빅토리아': '维多利亚', '글로리아': '格洛丽亚',
    # Rarity & system words
    '커먼': '普通', '언커먼': '高级', '레어': '稀有', '유니크': '神器', '크로니클': '异界',
    '레전더리': '传说', '에픽': '史诗', '신화': '神话', '유물': '传承', '성물': '圣物',
    '성장형': '成长型', '대여이벤트': '租借活动', '대여': '租借', '이벤트': '活动', '기간제': '期限',
    '거래불가': '无法交易', '교환불가': '无法交易', '교환가능': '可交易', '계정귀속': '账号绑定',
    '대회용': '大赛用', '테스트용': '测试用', '테스트': '测试', '더미': '测试', '스페셜': '特别', '특별': '特别',
    '프리미엄': '豪华', '노멀': '普通', '익스퍼트': '冒险', '마스터': '大师', '히든': '隐藏',
    '패키지': '礼包', '풀세트': '全套', '세트': '套装', '선택': '自选', '랜덤': '随机', '지정': '指定',
    '상자': '礼盒', '항아리': '袖珍罐', '보주': '宝珠', '카드': '卡片', '칭호': '称号', '엠블렘': '徽章',
    '오라': '光环', '크리쳐': '宠物', '아바타': '装扮', '코스튬': '装扮', '무기': '武器', '장비': '装备',
    '방어구': '防具', '악세서리': '首饰', '특수장비': '特殊装备', '타입': '型', '프로': '%', '퍼센트': '%',
    '단계': '阶段', '등급': '品级', '레벨': '级', '초월': '跨界', '업그레이드': '升级', '성능': '性能',
    '전용': '专用', '공용': '通用', '고정': '固定', '옵션': '属性', '커스텀': '自定义', '고증': '高词条',
    '성장': '成长', '이관권': '转移券', '변경권': '变更券', '초기화권': '重置券', '확장권': '扩展券',
    '상승권': '升级券', '입장권': '入场券', '초대장': '邀请函', '프리패스': '免票券', '미션': '任务',
    '증폭서': '增幅书', '왜곡서': '扭转书', '소멸서': '清除卷轴', '정화서': '净化书', '칼레이도': '品级调整',
    '박스': '箱', '계약': '契约', '달인': '达人', '패왕': '霸王', '큐브': '晶之', '수리': '修理',
    '쿠폰': '券', '강화기': '强化器', '증폭기': '增幅器', '용화덕': '锻造炉', '휴대용': '便携式',
    '1회용': '一次性', '일회용': '一次性', '강화권': '强化券', '증폭권': '增幅券', '재련권': '锻造券',
    '강화': '强化', '증폭': '增幅', '재련': '锻造', '휘장': '勋章', '탈리스만': '护石', '플래티넘': '白金',
    '듀얼': '双重', '피로도': '疲劳值', '회복': '恢复', '비약': '秘药', '포션': '药水', '물약': '药剂',
    '버프': '增益', '캡슐': '胶囊', '구슬': '宝珠', '코인': '复活币', '리턴즈': '归来', '각성': '觉醒',
    '패스': '通行证', '로얄': '皇家', '인도석': '引导石', '파밍': '副本', '재화': '材料',
    '일반': '普通', '고급': '高级', '최고급': '顶级', '상급': '上级', '하급': '下级',
    # Equipment / garment / body parts
    '모자': '帽子', '머리': '头发', '헤어': '发型', '얼굴': '脸部', '목가슴': '胸部', '상의': '上衣',
    '하의': '下装', '허리': '腰部', '벨트': '腰带', '신발': '鞋子', '슈즈': '鞋', '부츠': '长靴',
    '구두': '皮鞋', '피부': '皮肤', '귀걸이': '耳环', '이어링': '耳环', '목걸이': '项链', '팔찌': '手镯',
    '반지': '戒指', '보조장비': '辅助装备', '마법석': '魔法石', '가죽': '皮甲', '경갑': '轻甲',
    '중갑': '重甲', '판금': '板甲', '머리어깨': '头肩', '어깨': '护肩', '숄더': '护肩',
    '팬츠': '长裤', '바지': '裤子', '스커트': '短裙', '치마': '裙子', '코트': '大衣', '자켓': '夹克',
    '재킷': '夹克', '셔츠': '衬衫', '블라우스': '女式衬衫', '원피스': '连衣裙', '드레스': '礼服',
    '수트': '套装', '슈트': '套装', '배틀슈트': '战斗服', '제복': '制服', '도복': '道袍', '전통복': '传统服饰',
    '한복': '韩服', '의복': '服饰', '의상': '服饰', '망토': '披风', '갑옷': '铠甲', '갑주': '铠甲', '아머': '铠甲',
    '투구': '头盔', '헬름': '头盔', '헤드기어': '头饰', '두건': '头巾', '미니햇': '迷你礼帽',
    '베레모': '贝雷帽', '페도라': '爵士帽', '왕관': '皇冠', '티아라': '头冠', '머리띠': '发箍',
    '헤어밴드': '发带', '헤어핀': '发卡', '밴드': '发带', '장갑': '手套', '건틀릿': '拳套',
    '글러브': '手套', '스타킹': '丝袜', '양말': '袜子', '니삭스': '长筒袜', '레깅스': '打底裤',
    '비키니': '比基尼', '수영복': '泳衣', '티셔츠': 'T恤', '베스트': '马甲', '조끼': '马甲',
    '케이프': '斗篷', '가운': '长袍', '로브': '法袍', '안경': '眼镜', '선글라스': '太阳镜', '고글': '护目镜',
    '모노클': '单片眼镜', '렌즈': '美瞳', '눈동자': '瞳孔', '가면': '面具', '마스크': '面罩',
    '귀고리': '耳坠', '피어싱': '耳钉', '초커': '颈圈', '머플러': '围巾', '목도리': '围巾',
    '넥타이': '领带', '스카프': '丝巾', '리본': '蝴蝶结', '브로치': '胸针', '장식': '饰品', '태슬': '流苏',
    '스트랩': '绑带', '벨티드': '系带', '날개': '翅膀', '깃털': '羽毛', '꼬리': '尾巴', '수염': '胡须',
    '문신': '纹身', '타투': '纹身', '페이스페인팅': '面部彩绘', '메이크업': '妆容', '화장': '妆容',
    '체크': '格子', '스트라이프': '条纹', '레이스': '蕾丝', '프릴': '荷叶边', '체인': '链条',
    '버클': '搭扣', '보석': '宝石', '구슬': '珠饰', '진주': '珍珠', '자수': '刺绣', '포인트': '点缀',
    '라인': '线条', '매듭': '结饰', '코르셋': '束腰', '로코코': '洛可可', '에나멜': '漆皮',
    '메쉬': '网纱', '메탈': '金属', '금속': '金属', '레더': '皮革', '발토시': '护踝', '손목': '护腕',
    # Styles & modifiers
    '짧은': '短', '미디엄': '中长', '미드': '中长', '하이': '高', '로우': '低', '미니': '迷你',
    '슬림': '修身', '와이드': '宽松', '루즈': '宽松', '웨이브': '波浪', '스트레이트': '直',
    '포니테일': '马尾', '트윈테일': '双马尾', '양갈래': '双马尾', '보브컷': '波波头', '샤기컷': '碎发',
    '샤기': '碎发', '업헤어': '盘发', '올림머리': '盘发', '반묶음': '半扎发', '묶음': '扎发', '땋은': '编发',
    '생머리': '直发', '파마': '卷发', '풍성한': '蓬松', '볼륨': '蓬松', '더블': '双层', '투톤': '双色',
    '그라데이션': '渐变', '배색': '拼色', '타이트': '紧身', '스키니': '紧身', '심플': '简约',
    '클래식': '经典', '모던': '时尚', '엘레강스': '优雅', '우아한': '优雅', '단아한': '端庄',
    '로맨틱': '浪漫', '캐주얼': '休闲', '젠틀한': '绅士', '섹시한': '性感', '귀여운': '可爱', '앙증맞은': '娇俏',
    '스모키': '烟熏', '프린트': '印花', '탱크탑': '背心', '후드': '连帽', '카라': '翻领', '브이넥': 'V领',
    '오픈': '露肩', '메리제인': '玛丽珍', '샌들': '凉鞋', '스니커즈': '运动鞋', '하이힐': '高跟鞋',
    '워커': '马丁靴', '찢어진': '破洞', '찢어': '破洞', '돌아온': '归来的',
    # Colors
    '블랙': '黑', '화이트': '白', '레드': '红', '블루': '蓝', '그린': '绿', '옐로우': '黄',
    '퍼플': '紫', '핑크': '粉', '오렌지': '橙', '브라운': '棕', '그레이': '灰', '실버': '银', '골드': '金',
    '네이비': '藏青', '베이지': '米', '블론드': '金发', '브론즈': '古铜', '민트': '薄荷绿', '스카이': '天蓝',
    '와인': '酒红', '카키': '卡其', '아이보리': '象牙白', '에메랄드': '翡翠绿', '코발트': '钴蓝',
    '바이올렛': '紫罗兰', '라벤더': '薰衣草紫', '마젠타': '洋红', '크림슨': '绯红', '스칼렛': '猩红',
    '다크': '暗', '라이트': '浅', '파스텔': '柔和', '네온': '霓虹',
    '검은색': '黑色', '검정': '黑', '검은': '黑', '흰색': '白色', '하얀': '白', '붉은색': '红色',
    '붉은': '红', '빨간': '红', '빨강': '红', '푸른색': '蓝色', '푸른': '蓝', '파란': '蓝',
    '노란': '黄', '노랑': '黄', '금빛': '金', '은빛': '银', '초록': '绿', '녹색': '绿色',
    '연두': '嫩绿', '보라색': '紫色', '보라': '紫', '자색': '紫色', '분홍색': '粉色', '분홍': '粉',
    '갈색': '棕色', '회색': '灰色', '은색': '银色', '금색': '金色', '우윳빛': '乳白', '연한': '浅',
    '진한': '深', '진분홍': '深粉', '화려한': '华丽', '찬란한': '灿烂', '빛나는': '闪耀',
    '순수한': '纯净', '영롱한': '玲珑', '성스러운': '神圣', '영광의': '荣耀',
    # Themes & lore
    '아라드': '阿拉德', '아라드를': '阿拉德', '걷는': '漫步', '선비': '书生', '여행자': '旅行者', '여행': '旅行',
    '아시아': '亚洲', '중국': '中国', '일본': '日本', '몽골': '蒙古', '유럽': '欧洲', '아라비아': '阿拉伯',
    '서부': '西部', '웨스턴': '西部', '보안관': '警长', '해상': '海上', '열차': '列车', '해변': '海滩',
    '해군': '海军', '선원': '水手', '해적': '海盗', '썸머': '夏日', '여름': '夏', '바캉스': '度假', '비치': '海滩',
    '고딕': '哥特', '로리타': '萝莉', '도플갱어': '异界魔影', '천상의': '天界', '천상': '天界',
    '기사단': '骑士团', '기사': '骑士', '왕립': '皇家', '고교': '高中', '스쿨': '学园', '캠퍼스': '校园', '새내기': '新生',
    '던파스쿨': 'DNF学园', '던파아이돌': 'DNF偶像', '던파': 'DNF', '아이돌': '偶像',
    '초원': '草原', '사막': '沙漠', '포레스트': '森林', '바다': '大海', '하늘': '天空', '구름': '云朵',
    '엘프': '精灵', '수인족': '兽人族', '영웅': '英雄', '수호자': '守护者', '다방': '咖啡屋',
    '스팀펑크': '蒸汽朋克', '와일드': '狂野', '코스프레': 'Cosplay', '힙합': '嘻哈',
    '크리스마스': '圣诞', '트리스마스': '圣诞', '메리': '欢乐', '크스': '圣诞', '산타': '圣诞老人', '루돌프': '驯鹿',
    '할로윈': '万圣节', '발렌타인': '情人节', '화이트데이': '白色情人节', '명절': '佳节', '새해': '新年',
    '십이지신': '十二生肖', '꼬마강시': '小僵尸', '강시': '僵尸', '웨딩': '婚礼', '신부': '新娘', '신랑': '新郎',
    '삼바': '桑巴', '페스티벌': '庆典', '카니발': '狂欢', '축제': '庆典', '정열': '热情',
    '킹덤': '王国', '발키리': '女武神', '원탁': '圆桌', '에테르나': '永恒大陆', '할렘': '哈林',
    '마계': '魔界', '선계': '仙界', '천계': '天界', '제국': '帝国', '공국': '公国', '벨마이어': '贝尔玛尔',
    '영혼': '灵魂', '마법': '魔法', '마력': '魔力', '강력한': '强力', '차원': '次元', '고대': '古代', '태고': '太古',
    '모험가': '冒险家', '전사': '战士', '무사': '武士', '검객': '剑客', '사냥꾼': '猎手',
    '여경찰': '女警', '경찰': '警察', '괴도': '怪盗', '신사': '绅士', '숙녀': '淑女', '소녀': '少女', '소년': '少年',
    '여신': '女神', '악마': '恶魔', '천사': '天使', '어쌔신': '刺客', '메이드': '女仆', '집사': '管家', '간호사': '护士',
    '나비': '蝴蝶', '파랑새': '青鸟', '고양이': '猫咪', '토끼': '兔子', '여우': '狐狸', '늑대': '狼',
    '호랑이': '老虎', '사자': '狮子', '4대룡': '四龙', '쁘띠': '迷你', '플라워': '花朵', '스타': '星', '태양': '太阳',
    '어둠': '暗', '불꽃': '火焰', '화염': '火焰', '얼음': '寒冰', '번개': '雷电', '바람': '疾风',
    '이시스': '伊西斯', '프레이': '普雷', '오즈마': '奥兹玛', '베히모스': '贝希摩斯', '시로코': '希洛克',
    '안톤': '安徒恩', '루크': '卢克', '카인': '卡恩', '바칼': '巴卡尔', '로터스': '罗特斯', '디레지에': '狄瑞吉',
    '아르고스': '阿尔高斯', '이리가레': '伊丽伽尔', '사야': '萨亚', '아펩': '阿佩普', '겔드라허': '格尔德拉赫',
    '쿠르크라': '库尔克拉', '아그나트': '阿格纳特', '벤데타': '复仇者', '엑스마키나': '机械战神', '퀸비': '蜂后', '고메': '高美',
    '평범한': '普通', '단련된': '熟练', '노련한': '老练', '고결한': '高洁', '강인한': '强韧', '기민한': '灵敏',
    '잔악한': '残暴', '숭고한': '崇高', '미스틱': '神秘', '셀레스티얼': '天界',
    '의지': '意志', '증오': '憎恶', '가호': '庇护', '축복': '祝福', '심문': '审问', '격퇴': '击退', '신벌': '神罚',
    '계시록': '启示录', '월계': '月桂', '주작': '朱雀', '백호': '白虎', '청룡': '青龙', '현무': '玄武', '문장': '纹章',
    '버퍼형': '辅助型', '딜러형': '输出型', '금룡': '金龙', '흑룡': '黑龙', '화룡': '火龙', '진룡': '真龙',
    '느마우그': '奈玛乌格', '네이저': '奈泽', '애쉬코어': '艾什科尔', '이트레녹': '伊特雷诺克',
    '파괴된': '毁坏的', '시간의': '时间', '모래': '之砂', '오브': '宝珠', '소울': '灵魂', '전통': '传统', '대회': '大赛',
    '버닝': '燃烧', '스킬': '技能', '공격력': '攻击力', '증가': '增加', '물리': '物理', '마법': '魔法', '독립': '独立',
    '모험': '冒险', '수집': '收集', '기념': '纪念', '한정': '限定', '전설': '传说', '신비한': '神秘',
    '황금': '黄金', '다이아': '钻石', '루비': '红宝石', '사파이어': '蓝宝石', '토파즈': '黄玉', '오닉스': '玛瑙',
    # Jobs & awakenings
    '남귀검사': '男鬼剑士', '여귀검사': '女鬼剑士', '귀검사': '鬼剑士',
    '남격투가': '男格斗家', '여격투가': '女格斗家', '격투가': '格斗家',
    '남거너': '男神枪手', '여거너': '女神枪手', '거너': '神枪手',
    '남마법사': '男魔法师', '여마법사': '女魔法师', '마법사': '魔法师',
    '남프리스트': '男圣职者', '여프리스트': '女圣职者', '프리스트': '圣职者',
    '도적': '暗夜使者', '나이트': '守护者', '마창사': '魔枪士', '총검사': '枪剑士',
    '다크나이트': '黑暗武士', '크리에이터': '缔造者', '외전': '外传', '공통': '通用', '전체': '全部',
    '넨마': '气功师', '달비': '达尔维', '세리아': '赛丽亚', '루나': '露娜', '베베': '贝贝',
    '크림슨 로제': '绯红玫瑰', '리벤져': '复仇者', '세라핌': '炽天使', '검신': '剑神', '검제': '剑帝',
    '다크로드': '黑暗君主', '갓파더': '教父', '듀란달': '决战者', '드레드노트': '龙骑士', '네메시스': '暗帝',
    '그림리퍼': '死灵术士', '그랜드 마스터': '宗师', '꼬까옷': '新衣', '누렁이': '小黄',
}

_CHOSEONG = ['g', 'kk', 'n', 'd', 'tt', 'r', 'm', 'b', 'pp', 's', 'ss', '', 'j', 'jj', 'ch', 'k', 't', 'p', 'h']
_JUNGSEONG = ['a', 'ae', 'ya', 'yae', 'eo', 'e', 'yeo', 'ye', 'o', 'wa', 'wae', 'oe', 'yo', 'u', 'wo', 'we', 'wi', 'yu', 'eu', 'ui', 'i']
_JONGSEONG = ['', 'k', 'k', 'k', 'n', 'n', 'n', 't', 'l', 'k', 'm', 'l', 'l', 'l', 'l', 'l', 'm', 'p', 'p', 't', 't', 'ng', 't', 't', 'k', 't', 'p', 't']

_ONSET_VOWEL_ZH = {
    ('g', 'a'): '加', ('g', 'eo'): '格', ('g', 'e'): '格', ('g', 'o'): '戈', ('g', 'u'): '古', ('g', 'eu'): '格', ('g', 'i'): '基', ('g', 'ae'): '盖', ('g', 'ya'): '伽', ('g', 'yo'): '乔', ('g', 'yu'): '圭', ('g', 'ye'): '戒',
    ('kk', 'a'): '卡', ('kk', 'o'): '科', ('kk', 'u'): '库', ('kk', 'i'): '奇', ('kk', 'ae'): '凯',
    ('n', 'a'): '纳', ('n', 'eo'): '诺', ('n', 'e'): '内', ('n', 'o'): '诺', ('n', 'u'): '努', ('n', 'eu'): '尼', ('n', 'i'): '尼', ('n', 'ae'): '奈', ('n', 'ya'): '妮', ('n', 'yo'): '纽', ('n', 'yu'): '纽',
    ('d', 'a'): '达', ('d', 'eo'): '德', ('d', 'e'): '德', ('d', 'o'): '多', ('d', 'u'): '杜', ('d', 'eu'): '德', ('d', 'i'): '迪', ('d', 'ae'): '戴', ('d', 'ya'): '迪亚', ('d', 'yo'): '迪奥', ('d', 'ye'): '迪耶',
    ('tt', 'a'): '塔', ('tt', 'o'): '托', ('tt', 'u'): '图', ('tt', 'i'): '蒂', ('tt', 'ae'): '泰',
    ('r', 'a'): '拉', ('r', 'eo'): '勒', ('r', 'e'): '雷', ('r', 'o'): '罗', ('r', 'u'): '鲁', ('r', 'eu'): '勒', ('r', 'i'): '莉', ('r', 'ae'): '莱', ('r', 'ya'): '莉亚', ('r', 'yo'): '里奥', ('r', 'yu'): '流', ('r', 'ye'): '蕾', ('r', 'yeo'): '丽',
    ('m', 'a'): '玛', ('m', 'eo'): '默', ('m', 'e'): '梅', ('m', 'o'): '莫', ('m', 'u'): '穆', ('m', 'eu'): '姆', ('m', 'i'): '米', ('m', 'ae'): '麦', ('m', 'ya'): '米亚', ('m', 'yo'): '妙', ('m', 'yu'): '缪',
    ('b', 'a'): '巴', ('b', 'eo'): '伯', ('b', 'e'): '贝', ('b', 'o'): '波', ('b', 'u'): '布', ('b', 'eu'): '布', ('b', 'i'): '比', ('b', 'ae'): '拜', ('b', 'ya'): '比亚', ('b', 'yo'): '比奥', ('b', 'yu'): '比尤',
    ('pp', 'a'): '帕', ('pp', 'o'): '波', ('pp', 'u'): '普', ('pp', 'i'): '皮', ('pp', 'ae'): '佩',
    ('s', 'a'): '萨', ('s', 'eo'): '瑟', ('s', 'e'): '塞', ('s', 'o'): '索', ('s', 'u'): '苏', ('s', 'eu'): '斯', ('s', 'i'): '西', ('s', 'ae'): '赛', ('s', 'ya'): '夏', ('s', 'yo'): '肖', ('s', 'yu'): '修', ('s', 'ye'): '谢',
    ('ss', 'a'): '萨', ('ss', 'e'): '赛', ('ss', 'o'): '索', ('ss', 'u'): '苏', ('ss', 'eu'): '丝', ('ss', 'i'): '西', ('ss', 'ae'): '赛',
    ('', 'a'): '阿', ('', 'eo'): '奥', ('', 'e'): '艾', ('', 'o'): '奥', ('', 'u'): '乌', ('', 'eu'): '厄', ('', 'i'): '伊', ('', 'ae'): '艾', ('', 'ya'): '亚', ('', 'yo'): '约', ('', 'yu'): '尤', ('', 'ye'): '耶', ('', 'yeo'): '余', ('', 'wa'): '瓦', ('', 'wo'): '沃', ('', 'wi'): '维', ('', 'we'): '韦', ('', 'wae'): '威', ('', 'oe'): '外', ('', 'ui'): '依',
    ('j', 'a'): '扎', ('j', 'eo'): '泽', ('j', 'e'): '泽', ('j', 'o'): '佐', ('j', 'u'): '朱', ('j', 'eu'): '兹', ('j', 'i'): '吉', ('j', 'ae'): '杰', ('j', 'ya'): '贾', ('j', 'yo'): '乔', ('j', 'yu'): '茱', ('j', 'ye'): '捷',
    ('jj', 'a'): '扎', ('jj', 'o'): '佐', ('jj', 'u'): '朱', ('jj', 'i'): '吉', ('jj', 'ae'): '杰',
    ('ch', 'a'): '查', ('ch', 'eo'): '切', ('ch', 'e'): '切', ('ch', 'o'): '乔', ('ch', 'u'): '楚', ('ch', 'eu'): '奇', ('ch', 'i'): '奇', ('ch', 'ae'): '采', ('ch', 'yo'): '乔', ('ch', 'yu'): '丘',
    ('k', 'a'): '卡', ('k', 'eo'): '科', ('k', 'e'): '凯', ('k', 'o'): '科', ('k', 'u'): '库', ('k', 'eu'): '克', ('k', 'i'): '基', ('k', 'ae'): '凯', ('k', 'ye'): '凯',
    ('t', 'a'): '塔', ('t', 'eo'): '特', ('t', 'e'): '特', ('t', 'o'): '托', ('t', 'u'): '图', ('t', 'eu'): '特', ('t', 'i'): '蒂', ('t', 'ae'): '泰', ('t', 'ya'): '蒂亚',
    ('p', 'a'): '帕', ('p', 'eo'): '珀', ('p', 'e'): '佩', ('p', 'o'): '波', ('p', 'u'): '普', ('p', 'eu'): '普', ('p', 'i'): '皮', ('p', 'ae'): '佩', ('p', 'yo'): '皮奥', ('p', 'yu'): '皮尤',
    ('h', 'a'): '哈', ('h', 'eo'): '赫', ('h', 'e'): '赫', ('h', 'o'): '霍', ('h', 'u'): '胡', ('h', 'eu'): '赫', ('h', 'i'): '希', ('h', 'ae'): '海', ('h', 'ya'): '夏', ('h', 'yo'): '晓', ('h', 'yu'): '休', ('h', 'ye'): '慧', ('h', 'wa'): '华', ('h', 'wi'): '辉', ('h', 'yeo'): '贤',
}
_ONSET_FALLBACK = {'g': '格', 'kk': '克', 'n': '纳', 'd': '德', 'tt': '特', 'r': '拉', 'm': '玛', 'b': '巴', 'pp': '帕', 's': '斯', 'ss': '斯', '': '阿', 'j': '吉', 'jj': '吉', 'ch': '奇', 'k': '卡', 't': '特', 'p': '帕', 'h': '哈'}
_CODA_ZH = {'k': '克', 'n': '恩', 't': '特', 'l': '尔', 'm': '姆', 'p': '普', 'ng': ''}


def hangul_phonetic_zh(word: str) -> str:
    """Deterministically transliterate unknown Hangul proper nouns/loanwords into Chinese characters."""
    out: list[str] = []
    for ch in word:
        code = ord(ch)
        if not (0xAC00 <= code <= 0xD7A3):
            out.append(ch)
            continue
        idx = code - 0xAC00
        cho = _CHOSEONG[idx // (21 * 28)]
        jung = _JUNGSEONG[(idx // 28) % 21]
        jong = _JONGSEONG[idx % 28]
        syll = _ONSET_VOWEL_ZH.get((cho, jung)) or _ONSET_FALLBACK.get(cho, '特')
        out.append(syll)
        if jong and jong in _CODA_ZH:
            coda = _CODA_ZH[jong]
            if coda:
                out.append(coda)
    return ''.join(out)


def parse_uv_str_utf16(raw: bytes) -> dict[str, str]:
    txt = raw.decode('utf-16-le').lstrip('\ufeff')
    kv: dict[str, str] = {}
    for line in txt.splitlines():
        if '>' in line:
            k, v = line.split('>', 1)
            if k:
                kv[k] = v.rstrip('\x00')
    return kv


def render_uv_str_overlay(patches: dict[str, str]) -> str:
    lines: list[str] = []
    for k, v in sorted(patches.items()):
        if '>' in k or '\n' in k or '\r' in k:
            raise ValueError(f'invalid key: {k!r}')
        if '\n' in v or '\r' in v:
            raise ValueError(f'invalid value for {k}: {v!r}')
        lines.append(f'{k}>{v}')
    return '\r\n'.join(lines) + '\r\n'


def _is_clean_target(val: str) -> bool:
    s = val.strip()
    if not s or KO_RE.search(s):
        return False
    low = s.lower()
    if low in PLACEHOLDER_VALUES:
        return False
    return not any(frag in low for frag in NOISY_MT_FRAGMENTS)


def _norm_key(s: str) -> str:
    return re.sub(r'\s+', '', s.strip()).lower()


def _clean_box_theme(box_name: str) -> str:
    s = box_name.strip()
    for suffix in (
        '装扮全套礼盒', '装扮套装自选礼盒', '装扮套装礼盒', '装扮自选礼盒', '装扮礼盒',
        '装扮套装箱', '装扮箱', '套装自选礼盒', '套装礼盒', '全套礼盒', '礼盒',
    ):
        if s.endswith(suffix) and len(s) > len(suffix):
            s = s[: -len(suffix)].strip()
            break
    return s or box_name.strip()


class CatalogTranslator:
    """Deterministic multi-tier Korean -> Simplified Chinese item name translator."""

    def __init__(self, tables: dict[str, tuple[dict[str, str], dict[str, str]]]):
        self.exact_item: dict[str, str] = {}
        self.norm_item: dict[str, str] = {}
        self.skill_map: dict[str, str] = {}
        self.phrase_map: dict[str, str] = {}

        # Build official dictionaries exclusively from clean item/skill/character tables
        for tbl_name, (uv, kr) in tables.items():
            is_item = tbl_name in ('stackable', 'equipment', 'creature')
            for k, v in uv.items():
                if not _is_clean_target(v):
                    continue
                kv = kr.get(k, '').strip()
                if not kv or not KO_RE.search(kv) or len(kv) > 64:
                    continue
                if is_item and not k.startswith(NAME_KEY_PREFIXES):
                    continue
                vs = v.strip()
                if '\\n' in vs or '>' in vs:
                    continue
                if tbl_name == 'skill':
                    self.skill_map.setdefault(kv, vs)
                    self.skill_map.setdefault(_norm_key(kv), vs)
                if is_item:
                    if kv not in self.exact_item or (ZH_RE.search(vs) and not ZH_RE.search(self.exact_item[kv])):
                        self.exact_item[kv] = vs
                    nk = _norm_key(kv)
                    if nk not in self.norm_item or (ZH_RE.search(vs) and not ZH_RE.search(self.norm_item[nk])):
                        self.norm_item[nk] = vs
                if ZH_RE.search(vs) and len(vs) <= 28 and not any(c in vs for c in '[]()<>'):
                    if len(kv) >= 2:
                        self.phrase_map.setdefault(kv, vs)

        self.morphemes_by_first: dict[str, list[tuple[str, str]]] = {}
        for k, v in MORPHEME_LEX.items():
            if KO_RE.search(k):
                self.morphemes_by_first.setdefault(k[0], []).append((k, v))
        for first in self.morphemes_by_first:
            self.morphemes_by_first[first].sort(key=lambda x: -len(x[0]))

    def _translate_tag(self, raw_inner: str) -> str:
        s = raw_inner.strip()
        low = s.lower()
        if m := re.fullmatch(r'([A-Ha-h0-9]+)\s*타입', s):
            return f'{m.group(1).upper()}型'
        if m := re.fullmatch(r'(\d+)\s*일', s):
            return f'{m.group(1)}天'
        if m := re.fullmatch(r'(\d+)\s*월', s):
            return f'{m.group(1)}月'
        if m := re.fullmatch(r'(\d+)\s*개', s):
            return f'{m.group(1)}个'
        if m := re.fullmatch(r'(\d+)\s*퍼센트', s):
            return f'{m.group(1)}%%'
        if low in TAG_MAP:
            return TAG_MAP[low]
        if s in self.skill_map:
            return self.skill_map[s]
        if _norm_key(s) in self.skill_map:
            return self.skill_map[_norm_key(s)]
        return self._translate_free_text(s)

    def _translate_structured_template(self, kr: str) -> str | None:
        # 1. Enhancement / Amplification / Refine tickets
        m = re.fullmatch(
            r'(?:\[(\d+월)\]\s*)?(\d+)프로\s*\+(\d+)\s*장비\s*(강화|증폭|재련)권(?:\s*\[([^\]]+)\])?',
            kr,
        )
        if m:
            mon, pct, lv, kind_kr, tag = m.groups()
            kind_zh = {'강화': '强化券', '증폭': '增幅券', '재련': '锻造券'}[kind_kr]
            out = f'+{lv} 装备{kind_zh} ({pct}%%)'
            if mon:
                out = f'[{mon.replace("월", "月")}] {out}'
            if tag:
                out += f' [{self._translate_tag(tag)}]'
            return out

        # 2. Emblem patterns: 빛나는/화려한/찬란한/듀얼/플래티넘 ... 엠블렘[stat or skill]
        m = re.fullmatch(
            r'(빛나는|화려한|찬란한|영롱한)\s+(붉은빛|푸른빛|노란빛|녹색빛|듀얼)\s+엠블렘\s*\[([^\]]+)\]',
            kr,
        )
        if m:
            tier, color, inner = m.groups()
            tier_zh = EMBLEM_TIER_ZH[tier]
            color_zh = EMBLEM_COLOR_ZH[color]
            stat_zh = EMBLEM_STAT_ZH.get(inner.strip()) or self._translate_free_text(inner.strip())
            return f'{tier_zh}{color_zh}徽章 [{stat_zh}]'

        m = re.fullmatch(r'플래티넘\s+엠블렘\s*\[([^\]]+)\]', kr)
        if m:
            skill_kr = m.group(1).strip()
            skill_zh = self.skill_map.get(skill_kr) or self.skill_map.get(_norm_key(skill_kr)) or self._translate_free_text(skill_kr)
            return f'白金徽章 [{skill_zh}]'

        # 3. Lv105 epic/myth boxes
        m = re.fullmatch(
            r'105Lv\s+(?:(고정)\s+옵션\s+)?([가-힣\s]+?)\s+(에픽|신화)\s+장비\s+(선택|랜덤)\s+상자(?:\((천|가죽|경갑|중갑|판금)\))?',
            kr,
        )
        if m:
            fixed, slot_kr, rar_kr, mode_kr, mat_kr = m.groups()
            slot_zh = EQUIP_SLOT_ZH.get(slot_kr.strip()) or self._translate_free_text(slot_kr.strip())
            rar_zh = '史诗' if rar_kr == '에픽' else '神话'
            mode_zh = '自选' if mode_kr == '선택' else '随机'
            mat_zh = f' ({ARMOR_MAT_ZH[mat_kr]})' if mat_kr else ''
            prefix = 'Lv105 固定属性' if fixed else 'Lv105 '
            return f'{prefix}{slot_zh}{rar_zh}装备{mode_zh}礼盒{mat_zh}'

        # 4. Growth adventurer equipment
        m = re.fullmatch(
            r'성장형\s+모험가의\s+(천|가죽|경갑|중갑|판금)?\s*(상의|하의|어깨|머리어깨|허리|벨트|신발|팔찌|목걸이|반지|보조장비|마법석|귀걸이|[\w\s가-힣]+?)(?:\[([^\]]+)\])?',
            kr,
        )
        if m:
            mat, slot, tag = m.groups()
            mat_zh = ARMOR_MAT_ZH[mat] if mat else ''
            slot_zh = EQUIP_SLOT_ZH.get(slot.strip()) or self._translate_free_text(slot.strip())
            out = f'成长型冒险家{mat_zh}{slot_zh}'
            if tag:
                out += f' [{self._translate_tag(tag)}]'
            return out

        # 5. Four Dragons / SD Creatures
        m = re.fullmatch(r'4대룡\s+쁘띠\s+([가-힣]+)(?:\[([^\]]+)\])?', kr)
        if m:
            name_kr, tag = m.groups()
            name_zh = MORPHEME_LEX.get(name_kr) or self._translate_free_text(name_kr)
            out = f'四龙迷你{name_zh}'
            if tag:
                out += f' [{self._translate_tag(tag)}]'
            return out

        m = re.fullmatch(r'SD\s+(.+?)(?:\[([^\]]+)\])?', kr)
        if m:
            body_kr, tag = m.groups()
            body_zh = self._translate_free_text(body_kr.strip())
            out = f'SD {body_zh}'
            if tag:
                out += f' [{self._translate_tag(tag)}]'
            return out

        return None

    def _segment_hangul_word(self, word: str) -> str:
        """Segment a single contiguous Hangul token using WHOLE_WORD_LEX + MORPHEME_LEX DP + phonetic fallback."""
        if word in WHOLE_WORD_LEX:
            return WHOLE_WORD_LEX[word]
        if word in MORPHEME_LEX:
            return MORPHEME_LEX[word]
        if word in self.skill_map and ZH_RE.search(self.skill_map[word]):
            return self.skill_map[word]
        if word in self.phrase_map and ZH_RE.search(self.phrase_map[word]):
            return self.phrase_map[word]

        n = len(word)
        best: list[tuple[int, int, str] | None] = [None] * (n + 1)
        best[n] = (0, 0, '')
        for i in range(n - 1, -1, -1):
            candidates: list[tuple[int, int, str]] = []
            for k, v in self.morphemes_by_first.get(word[i], ()):
                kl = len(k)
                if i + kl <= n and word.startswith(k, i):
                    nxt = best[i + kl]
                    if nxt is not None:
                        candidates.append((nxt[0], nxt[1] + 1, v + nxt[2]))
            nxt1 = best[i + 1]
            assert nxt1 is not None
            candidates.append((nxt1[0] + 1, nxt1[1] + 1, word[i] + nxt1[2]))
            best[i] = min(candidates, key=lambda x: (x[0], x[1]))

        res = best[0][2] if best[0] is not None else word
        if KO_RE.search(res):
            res = re.sub(r'[\uac00-\ud7a3]+', lambda m: hangul_phonetic_zh(m.group(0)), res)
        return res

    def _translate_free_text(self, text: str) -> str:
        s = text.strip()
        if not s:
            return ''
        parts: list[str] = []
        pos = 0
        for m in re.finditer(r'\[([^\[\]]+)\]|\(([^()]+)\)', s):
            if m.start() > pos:
                parts.append(self._translate_plain_span(s[pos:m.start()]))
            if m.group(1) is not None:
                parts.append(f' [{self._translate_tag(m.group(1))}]')
            else:
                inner = m.group(2).strip()
                if KO_RE.search(inner):
                    parts.append(f' ({self._translate_tag(inner)})')
                else:
                    parts.append(f' ({inner})')
            pos = m.end()
        if pos < len(s):
            parts.append(self._translate_plain_span(s[pos:]))
        joined = ''.join(parts)
        joined = re.sub(r'\s+', ' ', joined).strip()
        joined = re.sub(r'\s+([\]\)])', r'\1', joined)
        joined = re.sub(r'([\[\(])\s+', r'\1', joined)
        # Collapse spaces between CJK characters (keeps spaces around ASCII/brackets natural)
        joined = re.sub(r'(?<=[\u4e00-\u9fff])\s+(?=[\u4e00-\u9fff])', '', joined)
        return joined

    def _translate_plain_span(self, span: str) -> str:
        s = span.strip()
        if not s:
            return ''
        if s in self.exact_item and ZH_RE.search(self.exact_item[s]):
            return self.exact_item[s]
        if s in self.phrase_map and ZH_RE.search(self.phrase_map[s]):
            return self.phrase_map[s]

        tokens = s.split()
        out_tokens: list[str] = []
        i = 0
        while i < len(tokens):
            matched_span = False
            for win in (4, 3, 2):
                if i + win <= len(tokens):
                    cand = ' '.join(tokens[i:i + win])
                    if cand in MORPHEME_LEX:
                        out_tokens.append(MORPHEME_LEX[cand])
                        i += win
                        matched_span = True
                        break
                    if cand in self.phrase_map:
                        out_tokens.append(self.phrase_map[cand])
                        i += win
                        matched_span = True
                        break
            if matched_span:
                continue

            tok = tokens[i]
            if not KO_RE.search(tok):
                out_tokens.append(tok)
            else:
                tr = re.sub(r'[\uac00-\ud7a3]+', lambda m: self._segment_hangul_word(m.group(0)), tok)
                out_tokens.append(tr)
            i += 1
        return ' '.join(t for t in out_tokens if t)

    def translate(self, key: str, kor_val: str, tbl_name: str) -> str:
        if tbl_name == 'stackable' and key in CURATED_STK_NAMES:
            return CURATED_STK_NAMES[key]
        if tbl_name == 'equipment' and key in CURATED_EQ_NAMES:
            return CURATED_EQ_NAMES[key]
        if tbl_name == 'creature' and key in CURATED_CR_NAMES:
            return CURATED_CR_NAMES[key]

        kr = (kor_val or '').strip()
        if not kr:
            return ''
        if not KO_RE.search(kr):
            return kr

        if kr in self.exact_item:
            return self.exact_item[kr]
        nk = _norm_key(kr)
        if nk in self.norm_item:
            return self.norm_item[nk]

        tag_m = re.match(r'^(\[[^\]]+\]\s*)?(.+?)((?:\s*[\[\(][^\]\)]+[\]\)])+)$', kr)
        if tag_m:
            lead, core_kr, trail = tag_m.groups()
            core_kr_s = core_kr.strip()
            base_zh = self.exact_item.get(core_kr_s) or self.norm_item.get(_norm_key(core_kr_s))
            if base_zh:
                lead_zh = f'[{self._translate_tag(lead.strip()[1:-1])}] ' if lead else ''
                trail_tags = re.findall(r'\[([^\]]+)\]|\(([^)]+)\)', trail)
                trail_zh = ''.join(
                    f' [{self._translate_tag(a)}]' if a else f' ({self._translate_tag(b)})'
                    for a, b in trail_tags
                )
                return f'{lead_zh}{base_zh}{trail_zh}'.strip()

        if tmpl := self._translate_structured_template(kr):
            res = tmpl
        else:
            res = self._translate_free_text(kr)

        res = re.sub(r'(?<!%)%(?!%)', '%%', res)
        if KO_RE.search(res):
            raise RuntimeError(f'Residual Hangul after translation for {tbl_name}:{key}: {kr!r} -> {res!r}')
        return res.strip()


def _extract_tables(inner_pvf: Path, out_dir: Path) -> tuple[dict[str, tuple[dict[str, str], dict[str, str]]], dict[str, bytes]]:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', ','.join(INSPECT_FILES),
            '-output', str(out_dir.resolve()),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=240,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 提取失败：' + (res.stderr or res.stdout or '')[-800:])

    raws: dict[str, bytes] = {}
    parsed: dict[str, dict[str, str]] = {}
    for idx, entry in enumerate(INSPECT_FILES):
        bf = out_dir / f'{idx:02d}-{Path(entry).name}.bin'
        if not bf.is_file():
            raise FileNotFoundError(f'PVF 缺少词条表：{entry}')
        raw = bf.read_bytes()
        raws[entry] = raw
        parsed[entry] = parse_uv_str_utf16(raw)

    tables: dict[str, tuple[dict[str, str], dict[str, str]]] = {}
    for i in range(0, len(INSPECT_FILES), 2):
        uv_entry = INSPECT_FILES[i]
        kr_entry = INSPECT_FILES[i + 1]
        tbl_name = Path(uv_entry).name.split('.')[0]
        tables[tbl_name] = (parsed[uv_entry], parsed[kr_entry])
    return tables, raws


def _iter_box_item_ids(bx: dict) -> list[int]:
    out: list[int] = []

    def walk(obj):
        if isinstance(obj, dict):
            if isinstance(obj.get('t'), int):
                out.append(obj['t'])
            for sv in obj.values():
                walk(sv)
        elif isinstance(obj, list):
            for el in obj:
                walk(el)

    for k, v in bx.items():
        if k not in ('m', 'n'):
            walk(v)
    return out


def _resolve_no_kr_booster_avatars(
    eq_uv: dict[str, str],
    eq_kr: dict[str, str],
    stk_resolved: dict[str, str],
) -> dict[str, str]:
    """Fill blank `equipment` items missing from `equipment.kor.str` that are referenced by booster boxes."""
    if not BOOSTERS_CATALOG.is_file():
        return {}
    with gzip.open(BOOSTERS_CATALOG, 'rt', encoding='utf-8') as f:
        boxes = json.load(f).get('boxes') or {}

    tid_to_box: dict[int, str] = {}
    for bid, bx in boxes.items():
        bname = stk_resolved.get(f'name_{bid}', '').strip()
        if not bname or bname in PLACEHOLDER_VALUES or not ZH_RE.search(bname):
            continue
        for tid in _iter_box_item_ids(bx):
            tid_to_box.setdefault(tid, bname)

    patches: dict[str, str] = {}
    for k, v in eq_uv.items():
        if not k.startswith('name_') or v.strip() or eq_kr.get(k, '').strip():
            continue
        sid = k[5:]
        if not sid.isdigit():
            continue
        tid = int(sid)
        if tid not in tid_to_box:
            continue
        theme = _clean_box_theme(tid_to_box[tid])
        job_code = tid // 1000000
        part_code = (tid // 10000) % 100
        part_zh = AVATAR_PART_CODE_ZH.get(part_code, '装扮')
        job_zh = AVATAR_JOB_CODE_ZH.get(job_code, '')
        if job_zh:
            patches[k] = f'{theme}{part_zh} ({job_zh})'
        else:
            patches[k] = f'{theme}{part_zh}'
    return patches


def compute_catalog_patches(
    tables: dict[str, tuple[dict[str, str], dict[str, str]]],
) -> dict[str, dict[str, str]]:
    """Compute patches ONLY for currently blank `name_*`/`chn_name_*`/`uv_name_*` (+ Event 599 blank explains)."""
    translator = CatalogTranslator(tables)
    entry_map = {
        'stackable': STK_UV_ENTRY,
        'equipment': EQ_UV_ENTRY,
        'creature': CR_UV_ENTRY,
    }
    patches: dict[str, dict[str, str]] = {}
    for tbl_name, entry_path in entry_map.items():
        uv, kr = tables[tbl_name]
        tbl_patches: dict[str, str] = {}
        for k, v in uv.items():
            if v.strip():
                continue  # NEVER overwrite existing non-empty values
            if k.startswith(NAME_KEY_PREFIXES):
                kr_val = kr.get(k, '').strip()
                tr = translator.translate(k, kr_val, tbl_name)
                if tr:
                    tbl_patches[k] = tr
            elif tbl_name == 'stackable' and k in CURATED_STK_EXPLAINS:
                tbl_patches[k] = CURATED_STK_EXPLAINS[k]

        if tbl_name == 'stackable':
            for ck, cv in list(CURATED_STK_NAMES.items()) + list(CURATED_STK_EXPLAINS.items()):
                if not uv.get(ck, '').strip():
                    tbl_patches.setdefault(ck, cv)
        elif tbl_name == 'equipment':
            for ck, cv in CURATED_EQ_NAMES.items():
                if not uv.get(ck, '').strip():
                    tbl_patches.setdefault(ck, cv)
        elif tbl_name == 'creature':
            for ck, cv in CURATED_CR_NAMES.items():
                if not uv.get(ck, '').strip():
                    tbl_patches.setdefault(ck, cv)

        if tbl_patches:
            patches[entry_path] = tbl_patches

    # Also fill blank booster-referenced equipment items missing from equipment.kor.str (e.g. box 10335371)
    stk_resolved = dict(tables['stackable'][0])
    stk_resolved.update(patches.get(STK_UV_ENTRY, {}))
    eq_uv, eq_kr = tables['equipment']
    eq_nokr_patches = _resolve_no_kr_booster_avatars(eq_uv, eq_kr, stk_resolved)
    if eq_nokr_patches:
        patches.setdefault(EQ_UV_ENTRY, {}).update(eq_nokr_patches)

    return patches


def verify_booster_catalog_zero_blanks(tables: dict[str, tuple[dict[str, str], dict[str, str]]]) -> dict:
    if not BOOSTERS_CATALOG.is_file():
        return {'checked': False}
    with gzip.open(BOOSTERS_CATALOG, 'rt', encoding='utf-8') as f:
        boxes = json.load(f).get('boxes') or {}
    ids: set[int] = set()
    for bid, bx in boxes.items():
        if bid.isdigit():
            ids.add(int(bid))
        ids.update(_iter_box_item_ids(bx))
    stk_uv = tables['stackable'][0]
    eq_uv = tables['equipment'][0]
    cr_uv = tables['creature'][0]
    remaining: dict[str, int] = {'stackable': 0, 'equipment': 0, 'creature': 0}
    for iid in ids:
        nk = f'name_{iid}'
        if nk in stk_uv and not stk_uv[nk].strip():
            remaining['stackable'] += 1
        if nk in eq_uv and not eq_uv[nk].strip():
            remaining['equipment'] += 1
        if nk in cr_uv and not cr_uv[nk].strip():
            remaining['creature'] += 1
    return {
        'checked': True,
        'total_boxes': len(boxes),
        'unique_item_ids': len(ids),
        'remaining_blanks': remaining,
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
        orig_tables, orig_raws = _extract_tables(inner_source, ext_dir)
        orig_counts = {
            STK_UV_ENTRY: len(orig_tables['stackable'][0]),
            EQ_UV_ENTRY: len(orig_tables['equipment'][0]),
            CR_UV_ENTRY: len(orig_tables['creature'][0]),
        }

        patches = compute_catalog_patches(orig_tables)
        bad_nul = [
            e for e in TARGET_UV_ENTRIES
            if not orig_raws[e].endswith(b'\x00\x00\x00\x00') or '\x00' in orig_raws[e][:-4].decode('utf-16-le')
        ]
        if not patches and not bad_nul and inner_override is None:
            return {
                'status': 'already_localized',
                'sha256': before_sha,
                'orig_counts': orig_counts,
                'booster_check': verify_booster_catalog_zero_blanks(orig_tables),
            }

        layers = []
        for idx, entry_path in enumerate(TARGET_UV_ENTRIES):
            p_kv = patches.get(entry_path)
            if not p_kv:
                continue
            ov = tmp / f'{idx:02d}-{Path(entry_path).name}'
            ov.write_text(render_uv_str_overlay(p_kv), encoding='utf-8')
            layers.append({
                'path': entry_path,
                'source': str(ov),
                'mod_id': 'catalog-items-zh',
                'priority': idx,
            })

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
        verified_tables, verified_raws = _extract_tables(merged_inner, verify_dir)
        verified_counts: dict[str, int] = {}
        entry_to_tbl = {
            STK_UV_ENTRY: 'stackable',
            EQ_UV_ENTRY: 'equipment',
            CR_UV_ENTRY: 'creature',
        }
        for entry_path, p_kv in patches.items():
            v_raw = verified_raws[entry_path]
            if not v_raw.endswith(b'\x00\x00\x00\x00') or '\x00' in v_raw[:-4].decode('utf-16-le'):
                raise RuntimeError(f'合并后 {entry_path} UTF-16LE NUL 终止符异常')
            v_uv, v_kr = verified_tables[entry_to_tbl[entry_path]]
            verified_counts[entry_path] = len(v_uv)
            if len(v_uv) < orig_counts[entry_path]:
                raise RuntimeError(f'合并后 {entry_path} 词条数减少：{len(v_uv)} < {orig_counts[entry_path]}')
            for k, want in p_kv.items():
                got = v_uv.get(k)
                if got != want:
                    raise RuntimeError(f'回读校验失败 {entry_path}:{k}: got={got!r}, want={want!r}')
                if KO_RE.search(got or ''):
                    raise RuntimeError(f'回读发现残留韩文 {entry_path}:{k}: {got!r}')
            rem_with_kr = sum(
                1 for k, v in v_uv.items()
                if k.startswith(NAME_KEY_PREFIXES) and not v.strip() and v_kr.get(k, '').strip()
            )
            if rem_with_kr != 0:
                raise RuntimeError(f'回读仍有 {rem_with_kr} 个含韩文原名的空白词条：{entry_path}')

        booster_check = verify_booster_catalog_zero_blanks(verified_tables)
        if any(booster_check.get('remaining_blanks', {}).values()):
            raise RuntimeError(f'礼盒目录仍有空白物品：{booster_check}')

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    stats = {
        'patched_per_table': {k: len(v) for k, v in patches.items()},
        'patched_total': sum(len(v) for v in patches.values()),
        'orig_counts': orig_counts,
        'verified_counts': verified_counts,
        'booster_check': booster_check,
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
            'before_sha256': before_sha,
            'after_sha256': after_sha,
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
    p = argparse.ArgumentParser(
        description='Fill all blank item names across catalog popups and item tables in US100 Script.pvf'
    )
    p.add_argument('--stage-only', action='store_true', help='Build and verify without replacing live Script.pvf')
    p.add_argument('--rollback', action='store_true', help='Restore original Script.pvf from backup')
    p.add_argument('--inner-source', type=Path, default=None, help='Optional baseline inner PVF path')
    args = p.parse_args()
    if args.rollback:
        result = rollback_live_pvf()
    else:
        result = build_and_apply(stage_only=args.stage_only, inner_override=args.inner_source)
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == '__main__':
    main()
