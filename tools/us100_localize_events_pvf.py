# -*- coding: utf-8 -*-
r"""Fill all blank/missing active-event item names, dialogs, and UI strings in US100 Script.pvf.

Root causes verified from live Script.pvf + DFO_unpacked.exe:
  1. Event 520 (ReverseHotTime / 经验加成狂欢) reward boxes (10333092, 10333113),
     their nested child items (10333089, 10333090, 10333091, 10333114, 10333117),
     and grandchild selection boxes (10333115, 10333116) have EMPTY `name_*` and
     `explain_*` entries in `string/stackable.uv.str`, causing blank tooltips in-game.
  2. Event 619 (TimeAttendanceRandomPick / 时间引导石每日打卡) reward items
     (10326700..10326709, including child material 10326708) also have EMPTY
     `name_*` and `explain_*` entries in `string/stackable.uv.str`.
  3. Event 520 Becky speech bubble keys (`event_520_becky_dialog_start`,
     `event_520_becky_dialog_00..09`, `event_520_becky_fake_text`) and mail keys,
     Event 619 mail keys, and Event 367 help text (`event_367_question_msg`) are
     EMPTY in `string/event.uv.str`, causing Becky's white speech bubble to render blank.
  4. Event 520 / 602 UI keys (`april_fools_day_hot_time_title`,
     `april_fools_day_hot_time_text_0`, `event_602_main_text_0`,
     `event_602_main_text_1`, `event_602_popup_11`) are EMPTY in `string/ui.uv.str`.

This tool overlays all 65 verified Chinese strings across `string/stackable.uv.str`,
`string/event.uv.str`, and `string/ui.uv.str` via `pvfmerge`, performs strict
post-merge read-back verification (checking every key and preserving all existing
keys), backs up live `Script.pvf` with SHA-256 manifest, rewraps to US100 format,
and installs atomically (or stages when DFO.exe is running).
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

STK_STR_ENTRY = 'string/stackable.uv.str'
EV_STR_ENTRY = 'string/event.uv.str'
UI_STR_ENTRY = 'string/ui.uv.str'
DNF_STR_ENTRY = 'string/dnf.uv.str'
TARGET_ENTRIES = (STK_STR_ENTRY, EV_STR_ENTRY, UI_STR_ENTRY, DNF_STR_ENTRY)

STAGE_DIR = ROOT / 'runtime' / 'event-pvf-localize-build'
STAGE_MANIFEST = STAGE_DIR / 'pending.json'
BACKUP_DIR = ROOT / 'runtime' / 'event-pvf-localize-backup'
BACKUP_MANIFEST = BACKUP_DIR / 'manifest.json'

# Verified blank item entries in string/stackable.uv.str for active Events 520 & 619
# (including all recursive booster children & grandchildren).
STACKABLE_STRING_PATCHES: dict[str, str] = {
    # Event 520 (经验加成狂欢) — 5M & 10M reward boxes + children + grandchildren
    'name_10333092': '贝奇的狂欢5分钟礼盒',
    'explain_10333092': '开启后，可获得Lv100史诗装备自选礼盒、Lv100满级飞跃胶囊与Lv100史诗武器自选礼盒。',
    'name_10333113': '卢克的狂欢10分钟礼盒',
    'explain_10333113': '开启后，可获得愚人节纪念装扮套装礼盒与愚人节纪念伤害字体。',
    'name_10333090': 'Lv100史诗装备自选礼盒',
    'explain_10333090': '开启后，可从各部位Lv100史诗装备中任选1件获得。',
    'name_10333117': 'Lv100满级飞跃胶囊',
    'explain_10333117': '仅限Lv1~99角色在赛丽亚旅馆内使用，使用后角色直接提升至Lv100。',
    'name_10333114': 'Lv100史诗武器自选礼盒',
    'explain_10333114': '开启后，可从Lv100史诗武器专属自选礼盒或Lv100史诗防具自选礼盒中任选1个获得。',
    'name_10333115': 'Lv100史诗武器专属自选礼盒',
    'explain_10333115': '开启后，可根据自身职业任选1把Lv100史诗武器。',
    'name_10333116': 'Lv100史诗防具自选礼盒',
    'explain_10333116': '开启后，可根据职业类型任选1件Lv100史诗防具。',
    'name_10333089': '愚人节纪念装扮套装礼盒',
    'explain_10333089': '开启后，可获得对应职业的活动纪念装扮套装。',
    'name_10333091': '愚人节纪念伤害字体',
    'explain_10333091': '使用后，可在皮肤仓库中解锁并穿戴活动限定伤害字体。',

    # Event 619 (时间引导石每日打卡) — 10 items (10326700..10326709)
    'name_10326700': '史诗祈愿灵药 (武器/防具)',
    'explain_10326700': '在赛丽亚旅馆或城镇中使用后，激活武器与防具史诗掉落祈愿增益效果。',
    'name_10326701': '史诗祈愿灵药 (首饰)',
    'explain_10326701': '在赛丽亚旅馆或城镇中使用后，激活首饰部位史诗掉落祈愿增益效果。',
    'name_10326702': '史诗祈愿灵药 (特殊装备)',
    'explain_10326702': '在赛丽亚旅馆或城镇中使用后，激活特殊装备史诗掉落祈愿增益效果。',
    'name_10326703': '史诗祈愿灵药 (全部位)',
    'explain_10326703': '在赛丽亚旅馆或城镇中使用后，激活全部位史诗掉落祈愿增益效果。',
    'name_10326704': '史诗祈愿灵药 (神话加成)',
    'explain_10326704': '在赛丽亚旅馆或城镇中使用后，激活神话与史诗掉落祈愿增益效果。',
    'name_10326705': '史诗祈愿灵药随机礼盒',
    'explain_10326705': '开启后，随机获得1个史诗祈愿灵药。',
    'name_10326706': '史诗祈愿灵药自选礼盒',
    'explain_10326706': '开启后，可从5种史诗祈愿灵药中任选1个获得。',
    'name_10326707': '时间引导石礼盒 (300个)',
    'explain_10326707': '开启后，可获得300个活动时间引导石。',
    'name_10326708': '活动时间引导石',
    'explain_10326708': '可用于挑战智慧的引导地下城的活动材料。',
    'name_10326709': '神话装备变换石',
    'explain_10326709': '使用后，可将已拥有的1件Lv100神话装备随机变换为其他神话装备。',

    # Extended Events (516, 518, 599, 620, 852, etc.) — 102 blank reward items
    'name_10326068': '华丽徽章礼盒 (随机)',
    'explain_10326068': '开启后，随机获得1个华丽徽章。',
    'name_10326069': '华丽徽章自选礼盒',
    'explain_10326069': '开启后，可自选获得1个华丽徽章。',
    'name_10326070': '装备品级调整箱礼盒 (3个)',
    'explain_10326070': '开启后，可获得3个装备品级调整箱。',
    'name_10326071': '光阴之石礼盒 (700个)',
    'explain_10326071': '开启后，可获得700个光阴之石或引导石材料。',
    'name_10326072': '红玉的诅咒冒险礼盒 A',
    'explain_10326072': '开启后，可获得红玉的诅咒活动探索补给。',
    'name_10326073': '红玉的诅咒冒险礼盒 B',
    'explain_10326073': '开启后，可获得红玉的诅咒活动探索补给。',
    'name_10326074': '史诗装备期限变更券',
    'explain_10326074': '可将指定的期限活动史诗装备变更为永久或对应期限装备。',
    'name_10326075': 'Lv100神话装备变换券',
    'explain_10326075': '可将指定的Lv100神话装备随机变换为其他同部位Lv100神话装备。',
    'name_10326076': '冒险成长礼盒自选箱',
    'explain_10326076': '开启后，可从成长支援补给礼盒中任选1种获得。',
    'name_10326077': '神话专属属性调整箱',
    'name_10326961': '达尔维的秘密衣橱礼盒 I',
    'explain_10326961': '开启后，可获得达尔维的高丝萝莉风格装扮部位礼盒。',
    'name_10326974': '达尔维的秘密衣橱礼盒 II',
    'explain_10326974': '开启后，可获得达尔维的高丝萝莉风格装扮部位礼盒。',
    'name_10326977': '达尔维的秘密衣橱礼盒 III',
    'explain_10326977': '开启后，可获得达尔维的高丝萝莉风格装扮部位礼盒。',
    'name_10326980': '达尔维的秘密衣橱礼盒 IV',
    'explain_10326980': '开启后，可获得达尔维的高丝萝莉风格装扮部位礼盒。',
    'name_10326983': '达尔维的秘密衣橱礼盒 V',
    'explain_10326983': '开启后，可获得达尔维的高丝萝莉风格装扮套装礼盒。',
    'name_10331880': '考勤大作战每日在线礼盒',
    'explain_10331880': '开启后，随机获得契约、调整箱或成长装扮券等奖励。',
    'name_10331881': '考勤大作战周四礼盒',
    'explain_10331881': '开启后，可从契约、复活币、金库升级工具等周四奖励中随机获得。',
    'name_10331882': '考勤大作战周五礼盒',
    'explain_10331882': '开启后，可从周五在线特典奖励中随机获得道具。',
    'name_10331883': '考勤大作战周六礼盒',
    'explain_10331883': '开启后，可从周六在线特典奖励中随机获得道具。',
    'name_10331884': '考勤大作战周日礼盒',
    'explain_10331884': '开启后，可从周日在线特典奖励中随机获得道具。',
    'name_10331885': '考勤大作战周一礼盒',
    'explain_10331885': '开启后，可随机获得1~20个装备品级调整箱或成长补给。',
    'name_10331886': '考勤大作战周二礼盒',
    'explain_10331886': '开启后，可从周二在线特典奖励中随机获得道具。',
    'name_10331887': '考勤大作战周三礼盒',
    'explain_10331887': '开启后，可从周三在线特典奖励中随机获得大量成长补给。',
    'name_10334959': '第三根世界树树枝',
    'name_10335301': '复活币礼盒 (15个)',
    'explain_10335301': '开启后，可获得15个复活币。',
    'name_10335302': '装备品级调整箱礼盒 (5个)',
    'explain_10335302': '开启后，可获得5个装备品级调整箱。',
    'name_10335303': '金绿柱石礼盒 (100个)',
    'name_10335304': '装备属性等级转移券',
    'name_10335305': '装备属性成长券',
    'explain_10335305': '使用后，可在不消耗材料与金币的情况下进行1次装备属性成长。',
    'name_10335306': '耀眼的黄金金库升级工具礼盒',
    'explain_10335306': '开启后，可获得1个耀眼的黄金金库升级工具。',
    'name_10335307': 'Lv105固定属性史诗武器自选礼盒',
    'explain_10335307': '开启后，可根据职业任选1把Lv105固定属性史诗武器。',
    'name_10335308': '希曼特制能量药水',
    'explain_10335308': '在地下城中使用，可立即恢复HP与MP。',
    'name_10335309': '随机护石礼盒',
    'explain_10335309': '开启后，随机获得1个对应职业的神器级护石。',
    'name_10335310': '玲珑之光守护珠礼盒',
    'explain_10335310': '开启后，随机获得1个玲珑之光公会守护珠。',
    'name_10335311': 'Lv105融合特殊装备自选礼盒',
    'explain_10335311': '开启后，可从Lv105融合辅助装备、魔法石、耳环中任选1件。',
    'name_10335312': '阿拉德契约礼盒 (3天)',
    'explain_10335312': '开启后，可获得达人、霸王、晶之与成长之契约各3天。',
    'name_10335313': '抗疲劳秘药 (20点)',
    'explain_10335313': '使用后，可恢复20点疲劳值。',
    'name_10335314': 'Lv105领域之主史诗自选礼盒',
    'explain_10335314': '开启后，可任选1件Lv105领域之主史诗装备。',
    'name_10335315': '自然音符',
    'explain_10335315': '【新绿之路】活动代币，可在希曼·斯特拉路线图活动中解锁奖励节点。',
    'name_10335316': '黄金装备品级调整箱',
    'explain_10335316': '使用后，可将装备品级直接调整为最上级（100%%）。',
    'name_10335318': '金绿柱石礼盒 (10个)',
    'name_10335319': 'Lv105固定属性史诗装备自选礼盒 (Lv.12)',
    'explain_10335319': '开启后，可任选1件词条等级12的Lv105固定属性史诗装备。',
    'name_10335320': '新绿之路特别契约礼盒',
    'explain_10335320': '开启后，可获得新绿之路活动专属契约道具。',
    'name_10335321': '+12强化+8锻造吞噬本源武器自选礼盒',
    'name_10335322': 'Lv105胜负之役史诗武器自选礼盒',
    'explain_10335322': '开启后，可任选1把Lv105胜负之役史诗武器。',
    'name_10335323': '黑暗之眼灵能碎片礼盒 (1000个)',
    'explain_10335323': '开启后，可获得1000个黑暗之眼灵能碎片。',
    'name_10335326': '冒险宝石礼盒 (50个)',
    'explain_10335326': '开启后，可获得50个冒险宝石。',
    'name_10335742': '角色栏扩展券礼盒',
    'explain_10335742': '开启后，可获得1个角色栏扩展券。',
    'name_10336563': '成长支持消耗品自选礼盒 A',
    'explain_10336563': '开启后，可自选成长支持活动消耗品或药水。',
    'name_10336564': '成长支持消耗品自选礼盒 B',
    'explain_10336564': '开启后，可自选成长支持活动消耗品或经验书。',
    'name_10336565': '成长支持特制灵药自选礼盒',
    'explain_10336565': '开启后，可自选成长支持活动特制灵药。',
    'name_10336566': '成长支持成长药水自选礼盒',
    'explain_10336566': '开启后，可自选成长支持活动成长药水或经验书。',
    'name_10336569': '+10强化胜负之役武器自选礼盒',
    'explain_10336569': '开启后，可任选1把强化+10的Lv105胜负之役史诗武器。',
    'name_10336570': '成长支持活动宠物礼盒',
    'explain_10336570': '开启后，可获得成长支持活动专属宠物。',
    'name_10336571': 'Lv105固定属性史诗首饰/装备自选礼盒',
    'explain_10336571': '开启后，可任选1件Lv105固定属性史诗装备。',
    'name_10336572': '成长阶段综合支援礼盒',
    'explain_10336572': '开启后，可获得转职成长支援阶段补给道具。',
    'name_10336573': '抗疲劳秘药 (17点)',
    'explain_10336573': '使用后，可恢复17点疲劳值。',
    'name_10336574': '转职成长支援专属礼盒',
    'explain_10336574': '开启后，可从转职成长支援限定道具中任选获得。',
    'name_10336578': '活动疲劳值恢复秘药 (17点)',
    'explain_10336578': '使用后，可恢复17点疲劳值。',
    'name_10336579': '装备成长套装礼盒 A',
    'explain_10336579': '开启后，可获得全套成长支援史诗装备。',
    'name_10336580': '装备成长套装礼盒 B',
    'explain_10336580': '开启后，可获得全套进阶成长史诗装备。',
    'name_10336588': 'Lv105史诗防具/装备自选礼盒',
    'explain_10336588': '开启后，可从Lv105史诗装备自选箱中任选1件。',
    'name_10338217': '复活币礼盒 (3个)',
    'explain_10338217': '开启后，可获得3个复活币。',
    'name_10338218': '复活币礼盒 (5个)',
    'explain_10338218': '开启后，可获得5个复活币。',
    'name_10338219': '金绿柱石礼盒 (25个)',
    'explain_10338219': '开启后，可获得25个金绿柱石。',
    'name_10338220': '金绿柱石礼盒 (50个)',
    'explain_10338220': '开启后，可获得50个金绿柱石。',
    'name_10338221': '金绿柱石礼盒 (100个)',
    'explain_10338221': '开启后，可获得100个金绿柱石。',
    'name_10338222': '金绿柱石礼盒 (200个)',
    'explain_10338222': '开启后，可获得200个金绿柱石。',
    'name_10338223': '阿拉德契约礼盒 (3天)',
    'explain_10338223': '开启后，可获得达人、霸王、晶之与成长之契约各3天。',
    'name_10338224': '阿拉德契约礼盒 (7天)',
    'explain_10338224': '开启后，可获得达人、霸王、晶之与成长之契约各7天。',
    'name_10338228': '闪亮的雷米援助礼盒 (50个)',
    'explain_10338228': '开启后，可获得50个闪亮的雷米援助。',
    'name_10338229': '+10装备强化券',
    'explain_10338229': '使用后，可将选择的装备强化等级提升至+10。',
    'name_10338230': '回声扩音器礼盒 (3个)',
    'explain_10338230': '开启后，可获得3个账号绑定回声扩音器。',
    'name_10338231': '通行证专属成长支援礼盒',
    'explain_10338231': '使用后，可获得阿拉德通行证专属成长契约与支援。',
    'name_10338233': '角色栏扩展券礼盒',
    'explain_10338233': '开启后，可获得1个角色栏扩展券。',
    'name_10338234': '装扮合成器礼盒 (2个)',
    'explain_10338234': '开启后，可获得2个装扮合成器。',
    'name_10338235': '阿拉德通行证徽章自选礼盒',
    'explain_10338235': '开启后，可从闪耀/华丽徽章礼盒中任选1个获得。',
    'name_10338238': '装备品级调整箱礼盒 (5个)',
    'explain_10338238': '开启后，可获得5个装备品级调整箱。',
    'name_10338239': '技能类型扩展券礼盒',
    'explain_10338239': '使用后，可解锁额外技能配置栏位与通行证便利支援。',
    'name_10338240': '黄金装备品级调整箱',
    'explain_10338240': '使用后，可将装备品级直接调整为最上级（100%%）。',
    'name_10338244': '宠物饲料礼盒 (100个)',
    'explain_10338244': '开启后，可获得100个宠物饲料。',
    'name_10338245': '+7装备增幅券',
    'explain_10338245': '使用后，可将蕴含异界气息的装备增幅至+7。',
    'name_10338246': '物品栏扩展券礼盒',
    'explain_10338246': '开启后，可获得1个物品栏扩展券。',
    'name_10338247': '装扮属性调整券 (单件)',
    'explain_10338247': '使用后，可重新选择1件装扮的附加属性。',
    'name_10338248': '装扮属性调整券 (套装)',
    'explain_10338248': '使用后，可重新选择装扮套装部位属性。',
    'name_10338249': '阿拉德通行证第11季装扮自选礼盒',
    'explain_10338249': '开启后，可任选1套阿拉德通行证第11季纪念装扮。',
    'name_10338250': '通行证成长材料自选礼盒',
    'explain_10338250': '开启后，可从炉岩核 (70个) 或协调结晶体 (35个) 中任选1项。',
    'name_10338251': '皇家通行证特别指定道具 A',
    'explain_10338251': '阿拉德通行证皇家轨道专用特权指定道具。',
    'name_10338252': '皇家通行证特别指定道具 B',
    'explain_10338252': '阿拉德通行证皇家轨道专用特权指定道具。',
    'name_10338253': '皇家通行证特别指定道具 C',
    'explain_10338253': '阿拉德通行证皇家轨道专用特权指定道具。',
    'name_10338320': '阿拉德通行证称号/光环自选礼盒',
    'explain_10338320': '开启后，可从通行证第11季特别光环与称号礼盒中任选获得。',
    'name_10338324': '阿拉德通行证武器装扮自选礼盒',
    'explain_10338324': '开启后，可任选1个阿拉德通行证第11季武器装扮。',
    'name_10338325': 'Lv105固定属性史诗装备自选礼盒 (高词条)',
    'explain_10338325': '开启后，可任选1件高词条等级的Lv105固定属性史诗装备。',
    'name_10338326': '阿拉德通行证觉醒插图自选礼盒',
    'explain_10338326': '开启后，可任选1个阿拉德通行证第11季限定觉醒插图。',
    'name_10338327': '阿拉德通行证迷你宠物礼盒',
    'explain_10338327': '开启后，可获得阿拉德通行证第11季限定迷你宠物。',
    'name_10338363': '共鸣的先兆水晶礼盒 (450个)',
    'explain_10338363': '开启后，可获得450个共鸣的先兆水晶。',
    'name_10338364': '共鸣的先兆水晶礼盒 (900个)',
    'explain_10338364': '开启后，可获得900个共鸣的先兆水晶。',
    'name_10338365': '共鸣的先兆水晶礼盒 (1800个)',
    'explain_10338365': '开启后，可获得1800个共鸣的先兆水晶。',
    'name_10338366': '晶莹的红色黄昏水晶礼盒 (125个)',
    'explain_10338366': '开启后，可获得125个晶莹的红色黄昏水晶。',
    'name_10338367': '晶莹的红色黄昏水晶礼盒 (250个)',
    'explain_10338367': '开启后，可获得250个晶莹的红色黄昏水晶。',
    'name_10338368': '晶莹的红色黄昏水晶礼盒 (500个)',
    'explain_10338368': '开启后，可获得500个晶莹的红色黄昏水晶。',
    'name_10338369': 'Lv105固定属性史诗防具/装备自选礼盒',
    'explain_10338369': '开启后，可任选1件Lv105固定属性史诗装备。',

    # Recursive active-event reward children & grandchildren (Events 852, 620, 599, 878, 516)
    # Event 852 children (10326078..10326088)
    'name_10326078': '史诗祈愿灵药 (特殊装备)',
    'explain_10326078': '使用后，激活特殊装备部位史诗掉落祈愿增益效果。',
    'name_10326079': '史诗祈愿灵药 (武器与防具)',
    'explain_10326079': '使用后，激活武器与防具部位史诗掉落祈愿增益效果。',
    'name_10326080': '史诗祈愿灵药 (全部位)',
    'explain_10326080': '使用后，激活全部位史诗掉落祈愿增益效果。',
    'name_10326081': '史诗祈愿灵药 (首饰)',
    'explain_10326081': '使用后，激活首饰部位史诗掉落祈愿增益效果。',
    'name_10326082': '史诗祈愿灵药 (神话加成)',
    'explain_10326082': '使用后，激活神话与史诗掉落祈愿增益效果。',
    'name_10326083': '活动精神刺激灵药',
    'explain_10326083': '使用后，所有技能冷却时间减少20%%，持续30分钟。',
    'name_10326084': '活动斗神之吼秘药',
    'explain_10326084': '使用后，提升伤害输出能力，持续60秒。',
    'name_10326085': '活动时间引导石 (成长支援)',
    'explain_10326085': '可用于挑战智慧的引导地下城的活动材料。',
    'name_10326086': 'Lv100史诗防具/装备自选礼盒',
    'explain_10326086': '开启后，可从Lv100史诗装备中任选1件获得。',
    'name_10326087': 'Lv100史诗首饰自选礼盒',
    'explain_10326087': '开启后，可从Lv100史诗首饰中任选1件获得。',
    'name_10326088': 'Lv100神话上衣/装备自选礼盒',
    'explain_10326088': '开启后，可从Lv100神话装备中任选1件获得。',

    # Event 620 children (10326962..10326985)
    'name_10326962': '皮肤装扮自选礼盒',
    'explain_10326962': '开启后，可任选1件活动皮肤装扮。',
    'name_10326963': '灿烂的徽章自选礼盒',
    'explain_10326963': '开启后，可从10种灿烂的徽章中任选1个获得。',
    'name_10326964': '灿烂的红色徽章 [力量 +25]',
    'explain_10326964': '可镶嵌在装扮/装备红色徽章镶嵌孔中，增加力量与物攻收益。',
    'name_10326965': '灿烂的红色徽章 [智力 +25]',
    'explain_10326965': '可镶嵌在装扮/装备红色徽章镶嵌孔中，增加智力与魔攻收益。',
    'name_10326966': '灿烂的红色徽章 [体力 +25]',
    'explain_10326966': '可镶嵌在装扮/装备红色徽章镶嵌孔中，增加体力属性。',
    'name_10326967': '灿烂的红色徽章 [精神 +25]',
    'explain_10326967': '可镶嵌在装扮/装备红色徽章镶嵌孔中，增加精神属性。',
    'name_10326968': '灿烂的黄色徽章 [施放速度 +2.2%]',
    'explain_10326968': '可镶嵌在黄色徽章镶嵌孔中，增加施放速度 +2.2%%。',
    'name_10326969': '灿烂的黄色徽章 [攻击速度 +1.5%]',
    'explain_10326969': '可镶嵌在黄色徽章镶嵌孔中，增加攻击速度 +1.5%%。',
    'name_10326970': '灿烂的绿色徽章 [物理暴击 +3%]',
    'explain_10326970': '可镶嵌在绿色徽章镶嵌孔中，增加物理暴击率 +3%%。',
    'name_10326971': '灿烂的绿色徽章 [魔法暴击 +3%]',
    'explain_10326971': '可镶嵌在绿色徽章镶嵌孔中，增加魔法暴击率 +3%%。',
    'name_10326972': '灿烂的蓝色徽章 [命中率 +1.5%]',
    'explain_10326972': '可镶嵌在蓝色徽章镶嵌孔中，增加命中率 +1.5%%。',
    'name_10326973': '灿烂的蓝色徽章 [移动速度 +1.5%]',
    'explain_10326973': '可镶嵌在蓝色徽章镶嵌孔中，增加移动速度 +1.5%%。',
    'name_10326975': '哥特式上衣装扮自选礼盒',
    'explain_10326975': '开启后，可任选1件哥特式上衣装扮。',
    'name_10326976': '哥特式下装装扮自选礼盒',
    'explain_10326976': '开启后，可任选1件哥特式下装装扮。',
    'name_10326978': '哥特式胸部装扮自选礼盒',
    'explain_10326978': '开启后，可任选1件哥特式胸部装扮。',
    'name_10326979': '哥特式脸部装扮自选礼盒',
    'explain_10326979': '开启后，可任选1件哥特式脸部装扮。',
    'name_10326981': '哥特式腰部装扮自选礼盒',
    'explain_10326981': '开启后，可任选1件哥特式腰部装扮。',
    'name_10326982': '哥特式鞋部装扮自选礼盒',
    'explain_10326982': '开启后，可任选1件哥特式鞋部装扮。',
    'name_10326984': '哥特式头发装扮自选礼盒',
    'explain_10326984': '开启后，可任选1件哥特式头发装扮。',
    'name_10326985': '哥特式帽子装扮自选礼盒',
    'explain_10326985': '开启后，可任选1件哥特式帽子装扮。',

    # Standalone & Event 599 children (10327594..10331937, 50010396)
    'name_10327594': '活动升级券 (Lv1~99)',
    'explain_10327594': '仅限Lv1~99角色使用，使用后角色等级提升1级。',
    'name_10327725': '活动成长契约',
    'explain_10327725': '使用后，可激活活动成长契约效果。',
    'name_10327726': '活动冒险契约',
    'explain_10327726': '使用后，可激活活动冒险支援契约效果。',
    'name_10327769': '考勤活动时间引导石',
    'explain_10327769': '可用于挑战智慧的引导地下城的活动时间引导石。',
    'name_10328264': '史诗祈愿灵药 (特殊装备)',
    'explain_10328264': '使用后，激活特殊装备部位史诗掉落祈愿增益效果。',
    'name_10328265': '史诗祈愿灵药 (武器与防具)',
    'explain_10328265': '使用后，激活武器与防具部位史诗掉落祈愿增益效果。',
    'name_10328266': '史诗祈愿灵药 (全部位)',
    'explain_10328266': '使用后，激活全部位史诗掉落祈愿增益效果。',
    'name_10328267': '史诗祈愿灵药 (首饰)',
    'explain_10328267': '使用后，激活首饰部位史诗掉落祈愿增益效果。',
    'name_10328268': '史诗祈愿灵药 (神话加成)',
    'explain_10328268': '使用后，激活神话与史诗掉落祈愿增益效果。',
    'name_10331888': '地下城材料自选礼盒 A',
    'explain_10331888': '开启后，可从诺斯匹斯的文书或魂灭结晶中任选获得。',
    'name_10331889': '地下城材料自选礼盒 B',
    'explain_10331889': '开启后，可从魂灭结晶或暗魂水晶中任选获得。',
    'name_10331890': '地下城材料自选礼盒 C',
    'explain_10331890': '开启后，可从紫英花瓣或黑夜残息中任选获得。',
    'name_10331891': '装备品级调整箱礼盒 (3个)',
    'explain_10331891': '开启后，可获得3个装备品级调整箱。',
    'name_10331892': '考勤时间引导石礼盒 (50个)',
    'explain_10331892': '开启后，可获得50个考勤活动时间引导石。',
    'name_10331893': '史诗祈愿灵药自选礼盒 (5选1)',
    'explain_10331893': '开启后，可从5种史诗祈愿灵药中任选1个获得。',
    'name_10331894': '纯净的黄金增幅书 (+3~+6)',
    'explain_10331894': '使用后，可为装备赋予异次元属性并随机增幅至+3~+6。',
    'name_10331895': '活动装备属性调整支援道具',
    'explain_10331895': '用于活动期间装备调整与强化的辅助消耗道具。',
    'name_10331896': '异界气息净化书 (考勤)',
    'explain_10331896': '使用后，可净化装备上封印的异界气息并赋予异次元属性。',
    'name_10331897': '变异的扭转书 (考勤)',
    'explain_10331897': '使用后，可将装备的异次元属性转换并净化。',
    'name_10331898': '装备品级调整箱 (Lv105)',
    'explain_10331898': '使用后，可重新调整Lv105装备的品级或属性。',
    'name_10331899': '经验值提升胶囊 (+10%)',
    'explain_10331899': '使用后，可提升角色当前等级10%%经验值。',
    'name_10331900': '升级券 (+1级)',
    'explain_10331900': '使用后，可使角色当前等级提升1级。',
    'name_10331901': '便携式装备锻造炉',
    'explain_10331901': '在城镇或赛丽亚旅馆中使用后，可对武器进行锻造。',
    'name_10331902': '+3装备锻造券 (51%)',
    'explain_10331902': '使用后，有51%%概率将武器锻造至+3。',
    'name_10331903': '+4装备锻造券 (51%)',
    'explain_10331903': '使用后，有51%%概率将武器锻造至+4。',
    'name_10331904': '+5装备锻造券 (51%)',
    'explain_10331904': '使用后，有51%%概率将武器锻造至+5。',
    'name_10331905': '+6装备锻造券 (51%)',
    'explain_10331905': '使用后，有51%%概率将武器锻造至+6。',
    'name_10331906': '+7装备锻造券 (51%)',
    'explain_10331906': '使用后，有51%%概率将武器锻造至+7。',
    'name_10331907': '+3装备锻造券 (100%)',
    'explain_10331907': '使用后，可将武器直接锻造至+3。',
    'name_10331908': '+4装备锻造券 (100%)',
    'explain_10331908': '使用后，可将武器直接锻造至+4。',
    'name_10331909': '+5装备锻造券 (100%)',
    'explain_10331909': '使用后，可将武器直接锻造至+5。',
    'name_10331910': '+6装备锻造券 (100%)',
    'explain_10331910': '使用后，可将武器直接锻造至+6。',
    'name_10331911': '便携式装备强化器',
    'explain_10331911': '在城镇或赛丽亚旅馆中使用后，可对装备进行强化。',
    'name_10331912': '+6装备强化券 (51%)',
    'explain_10331912': '使用后，有51%%概率将装备强化至+6。',
    'name_10331913': '+7装备强化券 (51%)',
    'explain_10331913': '使用后，有51%%概率将装备强化至+7。',
    'name_10331914': '+8装备强化券 (51%)',
    'explain_10331914': '使用后，有51%%概率将装备强化至+8。',
    'name_10331915': '+9装备强化券 (51%)',
    'explain_10331915': '使用后，有51%%概率将装备强化至+9。',
    'name_10331916': '+10装备强化券 (51%)',
    'explain_10331916': '使用后，有51%%概率将装备强化至+10。',
    'name_10331917': '+11装备强化券 (51%)',
    'explain_10331917': '使用后，有51%%概率将装备强化至+11。',
    'name_10331918': '+6装备强化券 (100%)',
    'explain_10331918': '使用后，可将装备直接强化至+6。',
    'name_10331919': '+7装备强化券 (100%)',
    'explain_10331919': '使用后，可将装备直接强化至+7。',
    'name_10331920': '+8装备强化券 (100%)',
    'explain_10331920': '使用后，可将装备直接强化至+8。',
    'name_10331921': '+9装备强化券 (100%)',
    'explain_10331921': '使用后，可将装备直接强化至+9。',
    'name_10331922': '+10装备强化券 (100%)',
    'explain_10331922': '使用后，可将装备直接强化至+10。',
    'name_10331923': '便携式装备增幅器',
    'explain_10331923': '在城镇或赛丽亚旅馆中使用后，可对蕴含异界气息的装备进行增幅。',
    'name_10331924': '+6装备增幅券 (51%)',
    'explain_10331924': '使用后，有51%%概率将蕴含异界气息的装备增幅至+6。',
    'name_10331925': '+7装备增幅券 (51%)',
    'explain_10331925': '使用后，有51%%概率将蕴含异界气息的装备增幅至+7。',
    'name_10331926': '+8装备增幅券 (51%)',
    'explain_10331926': '使用后，有51%%概率将蕴含异界气息的装备增幅至+8。',
    'name_10331927': '+9装备增幅券 (51%)',
    'explain_10331927': '使用后，有51%%概率将蕴含异界气息的装备增幅至+9。',
    'name_10331928': '+10装备增幅券 (51%)',
    'explain_10331928': '使用后，有51%%概率将蕴含异界气息的装备增幅至+10。',
    'name_10331929': '+11装备增幅券 (51%)',
    'explain_10331929': '使用后，有51%%概率将蕴含异界气息的装备增幅至+11。',
    'name_10331930': '+6装备增幅券 (100%)',
    'explain_10331930': '使用后，可将蕴含异界气息的装备直接增幅至+6。',
    'name_10331931': '+7装备增幅券 (100%)',
    'explain_10331931': '使用后，可将蕴含异界气息的装备直接增幅至+7。',
    'name_10331932': '+8装备增幅券 (100%)',
    'explain_10331932': '使用后，可将蕴含异界气息的装备直接增幅至+8。',
    'name_10331933': '+9装备增幅券 (100%)',
    'explain_10331933': '使用后，可将蕴含异界气息的装备直接增幅至+9。',
    'name_10331934': '+10装备增幅券 (100%)',
    'explain_10331934': '使用后，可将蕴含异界气息的装备直接增幅至+10。',
    'name_10331935': '装备修理优惠券',
    'explain_10331935': '使用后，可免费或优惠修理穿戴中的装备耐久度。',
    'name_10331936': '装备免费修理券',
    'explain_10331936': '使用后，可免费修理穿戴中的所有装备。',
    'name_10331937': '便携式勋章强化器',
    'explain_10331937': '在城镇或赛丽亚旅馆中使用后，可对公会勋章进行强化。',
    'name_50010396': '物品栏扩展券',
    'explain_50010396': '使用后，可扩展角色背包物品栏位。',

    # Event 878 children & grandchildren (10336562..10336692)
    'name_10336562': 'Lv110飞跃成长胶囊',
    'explain_10336562': '使用后，可将指定角色等级直接提升至Lv110。',
    'name_10336575': '成长支援活动材料 A',
    'explain_10336575': '17周年庆转职成长支援活动专用材料道具。',
    'name_10336576': '成长支援活动材料 B',
    'explain_10336576': '17周年庆转职成长支援活动专用进阶材料。',
    'name_10336577': '成长支援高名望材料',
    'explain_10336577': '冒险家名望达到26933以上时可使用的成长支援专属材料。',
    'name_10336582': '一次觉醒完成券',
    'explain_10336582': '使用后，可直接完成角色的一次觉醒任务。',
    'name_10336583': '二次觉醒完成券',
    'explain_10336583': '使用后，可直接完成角色的二次觉醒任务。',
    'name_10336584': '主线/外传任务完成券 A',
    'explain_10336584': '使用后，可直接完成指定章节的主线或外传任务。',
    'name_10336585': '主线/外传任务完成券 B',
    'explain_10336585': '使用后，可直接完成指定章节的主线或外传任务。',
    'name_10336586': '主线/外传任务完成券 C',
    'explain_10336586': '使用后，可直接完成指定章节的主线或外传任务。',
    'name_10336587': '主线/外传任务完成券 D',
    'explain_10336587': '使用后，可直接完成指定章节的主线或外传任务。',
    'name_10336589': '全部主线任务完成券',
    'explain_10336589': '使用后，可直接完成当前等级段的所有前置主线任务。',
    'name_10336591': '活动全属性强化宝珠 (+20)',
    'explain_10336591': '可用于装备附魔，所有属性强化 +20。',
    'name_10336593': '活动辅助全属强宝珠 (+20)',
    'explain_10336593': '可用于装备附魔（辅助职业专属加成），所有属性强化 +20。',
    'name_10336599': '活动辅助全属强宝珠 (+30)',
    'explain_10336599': '可用于装备附魔（辅助职业专属加成），所有属性强化 +30。',
    'name_10336600': '活动光属性强化宝珠 (+15)',
    'explain_10336600': '可用于装备附魔，光属性强化 +15。',
    'name_10336601': '活动火属性强化宝珠 (+15)',
    'explain_10336601': '可用于装备附魔，火属性强化 +15。',
    'name_10336602': '活动暗属性强化宝珠 (+15)',
    'explain_10336602': '可用于装备附魔，暗属性强化 +15。',
    'name_10336603': '活动冰属性强化宝珠 (+15)',
    'explain_10336603': '可用于装备附魔，冰属性强化 +15。',
    'name_10336605': '活动魔法暴击与智力宝珠',
    'explain_10336605': '可用于装备附魔（辅助职业专属加成），魔法暴击 +5%%、智力 +50。',
    'name_10336607': '活动独立攻击与智体精宝珠',
    'explain_10336607': '可用于装备附魔（辅助职业专属加成），独立攻击力 +50、智力/体力/精神 +20。',
    'name_10336608': '胜·深渊之鳞武器自选礼盒',
    'explain_10336608': '开启后，可根据职业任选1把胜·深渊之鳞换装武器。',
    'name_10336609': '深渊之鳞防具套装自选礼盒',
    'explain_10336609': '开启后，可根据职业任选1套深渊之鳞换装防具。',
    'name_10336611': '活动双暴与力智宝珠',
    'explain_10336611': '可用于装备附魔，物理/魔法暴击 +6%%、力量/智力 +25。',
    'name_10336612': '深渊之鳞首饰套装自选礼盒',
    'explain_10336612': '开启后，可根据职业任选1套深渊之鳞换装首饰。',
    'name_10336613': '深渊之鳞特殊装备套装自选礼盒',
    'explain_10336613': '开启后，可从腐蚀之渊、堕落之渊、时空之渊特殊装备礼盒中任选1套。',
    'name_10336615': '活动力智与双暴宝珠',
    'explain_10336615': '可用于装备附魔，力量/智力 +25、物理/魔法暴击 +3%%。',
    'name_10336616': '腐蚀之渊特殊装备自选礼盒',
    'explain_10336616': '开启后，可根据职业获取全套腐蚀之渊换装特殊装备。',
    'name_10336617': '堕落之渊特殊装备自选礼盒',
    'explain_10336617': '开启后，可根据职业获取全套堕落之渊换装特殊装备。',
    'name_10336619': '活动魔暴与智体精宝珠',
    'explain_10336619': '可用于装备附魔（辅助职业专属加成），魔法暴击 +6%%、智力/体力/精神 +80。',
    'name_10336620': '时空之渊特殊装备自选礼盒',
    'explain_10336620': '开启后，可根据职业获取全套时空之渊换装特殊装备。',
    'name_10336621': '稀有/神器符文随机礼盒',
    'explain_10336621': '开启后，随机获得符文道具。',
    'name_10336623': '活动独立与智力宝珠',
    'explain_10336623': '可用于装备附魔（辅助职业专属加成），独立攻击力 +60、智力 +30。',
    'name_10336625': '活动三攻与力智宝珠',
    'explain_10336625': '可用于装备附魔，物理/魔法/独立攻击力 +60、力量/智力 +30。',
    'name_10336626': '光芒圣痕护石自选礼盒',
    'explain_10336626': '开启后，可根据职业任选1个光芒圣痕护石。',
    'name_10336629': '活动四维强化宝珠 (+125)',
    'explain_10336629': '可用于装备附魔，力量/智力/体力/精神 +125。',
    'name_10336630': '活动全属性强化宝珠 (+13)',
    'explain_10336630': '可用于装备附魔，所有属性强化 +13。',
    'name_10336633': '活动全属性强化宝珠 (+28)',
    'explain_10336633': '可用于装备附魔，所有属性强化 +28。',
    'name_10336635': '活动三攻强化宝珠 (+55)',
    'explain_10336635': '可用于装备附魔，物理/魔法/独立攻击力 +55。',
    'name_10336637': '活动独立攻击宝珠 (+55)',
    'explain_10336637': '可用于装备附魔（辅助职业专属加成），独立攻击力 +55。',
    'name_10336640': 'Lv105固定属性史诗布甲上衣自选礼盒',
    'explain_10336640': '开启后，可任选1件Lv105固定属性史诗布甲上衣。',
    'name_10336641': 'Lv105固定属性史诗布甲下装自选礼盒',
    'explain_10336641': '开启后，可任选1件Lv105固定属性史诗布甲下装。',
    'name_10336642': 'Lv105固定属性史诗布甲头肩自选礼盒',
    'explain_10336642': '开启后，可任选1件Lv105固定属性史诗布甲头肩。',
    'name_10336643': 'Lv105固定属性史诗布甲腰带自选礼盒',
    'explain_10336643': '开启后，可任选1件Lv105固定属性史诗布甲腰带。',
    'name_10336644': 'Lv105固定属性史诗布甲鞋自选礼盒',
    'explain_10336644': '开启后，可任选1件Lv105固定属性史诗布甲鞋。',
    'name_10336645': 'Lv105固定属性史诗手镯自选礼盒',
    'explain_10336645': '开启后，可任选1件Lv105固定属性史诗手镯。',
    'name_10336646': 'Lv105固定属性史诗项链自选礼盒',
    'explain_10336646': '开启后，可任选1件Lv105固定属性史诗项链。',
    'name_10336647': 'Lv105固定属性史诗戒指自选礼盒',
    'explain_10336647': '开启后，可任选1件Lv105固定属性史诗戒指。',
    'name_10336648': 'Lv105固定属性史诗辅助装备自选礼盒',
    'explain_10336648': '开启后，可任选1件Lv105固定属性史诗辅助装备。',
    'name_10336649': 'Lv105固定属性史诗魔法石自选礼盒',
    'explain_10336649': '开启后，可任选1件Lv105固定属性史诗魔法石。',
    'name_10336650': 'Lv105固定属性史诗耳环自选礼盒',
    'explain_10336650': '开启后，可任选1件Lv105固定属性史诗耳环。',
    'name_10336660': 'Lv105固定属性史诗皮甲上衣自选礼盒',
    'explain_10336660': '开启后，可任选1件Lv105固定属性史诗皮甲上衣。',
    'name_10336661': 'Lv105固定属性史诗皮甲下装自选礼盒',
    'explain_10336661': '开启后，可任选1件Lv105固定属性史诗皮甲下装。',
    'name_10336662': 'Lv105固定属性史诗皮甲头肩自选礼盒',
    'explain_10336662': '开启后，可任选1件Lv105固定属性史诗皮甲头肩。',
    'name_10336663': 'Lv105固定属性史诗皮甲腰带自选礼盒',
    'explain_10336663': '开启后，可任选1件Lv105固定属性史诗皮甲腰带。',
    'name_10336664': 'Lv105固定属性史诗皮甲鞋自选礼盒',
    'explain_10336664': '开启后，可任选1件Lv105固定属性史诗皮甲鞋。',
    'name_10336665': 'Lv105固定属性史诗轻甲上衣自选礼盒',
    'explain_10336665': '开启后，可任选1件Lv105固定属性史诗轻甲上衣。',
    'name_10336666': 'Lv105固定属性史诗轻甲下装自选礼盒',
    'explain_10336666': '开启后，可任选1件Lv105固定属性史诗轻甲下装。',
    'name_10336667': 'Lv105固定属性史诗轻甲头肩自选礼盒',
    'explain_10336667': '开启后，可任选1件Lv105固定属性史诗轻甲头肩。',
    'name_10336668': 'Lv105固定属性史诗轻甲腰带自选礼盒',
    'explain_10336668': '开启后，可任选1件Lv105固定属性史诗轻甲腰带。',
    'name_10336669': 'Lv105固定属性史诗轻甲鞋自选礼盒',
    'explain_10336669': '开启后，可任选1件Lv105固定属性史诗轻甲鞋。',
    'name_10336670': 'Lv105固定属性史诗重甲上衣自选礼盒',
    'explain_10336670': '开启后，可任选1件Lv105固定属性史诗重甲上衣。',
    'name_10336671': 'Lv105固定属性史诗重甲下装自选礼盒',
    'explain_10336671': '开启后，可任选1件Lv105固定属性史诗重甲下装。',
    'name_10336672': 'Lv105固定属性史诗重甲头肩自选礼盒',
    'explain_10336672': '开启后，可任选1件Lv105固定属性史诗重甲头肩。',
    'name_10336673': 'Lv105固定属性史诗重甲腰带自选礼盒',
    'explain_10336673': '开启后，可任选1件Lv105固定属性史诗重甲腰带。',
    'name_10336674': 'Lv105固定属性史诗重甲鞋自选礼盒',
    'explain_10336674': '开启后，可任选1件Lv105固定属性史诗重甲鞋。',
    'name_10336675': 'Lv105固定属性史诗板甲上衣自选礼盒',
    'explain_10336675': '开启后，可任选1件Lv105固定属性史诗板甲上衣。',
    'name_10336676': 'Lv105固定属性史诗板甲下装自选礼盒',
    'explain_10336676': '开启后，可任选1件Lv105固定属性史诗板甲下装。',
    'name_10336677': 'Lv105固定属性史诗板甲头肩自选礼盒',
    'explain_10336677': '开启后，可任选1件Lv105固定属性史诗板甲头肩。',
    'name_10336678': 'Lv105固定属性史诗板甲腰带自选礼盒',
    'explain_10336678': '开启后，可任选1件Lv105固定属性史诗板甲腰带。',
    'name_10336679': 'Lv105固定属性史诗板甲鞋自选礼盒',
    'explain_10336679': '开启后，可任选1件Lv105固定属性史诗板甲鞋。',
    'name_10336680': 'Lv100神话布甲上衣自选礼盒',
    'explain_10336680': '开启后，可任选1件Lv100神话布甲上衣。',
    'name_10336681': 'Lv100神话皮甲上衣自选礼盒',
    'explain_10336681': '开启后，可任选1件Lv100神话皮甲上衣。',
    'name_10336682': 'Lv100神话轻甲上衣自选礼盒',
    'explain_10336682': '开启后，可任选1件Lv100神话轻甲上衣。',
    'name_10336683': 'Lv100神话重甲上衣自选礼盒',
    'explain_10336683': '开启后，可任选1件Lv100神话重甲上衣。',
    'name_10336684': 'Lv100神话板甲上衣自选礼盒',
    'explain_10336684': '开启后，可任选1件Lv100神话板甲上衣。',
    'name_10336685': 'Lv100神话手镯自选礼盒',
    'explain_10336685': '开启后，可任选1件Lv100神话手镯。',
    'name_10336686': 'Lv100神话耳环自选礼盒',
    'explain_10336686': '开启后，可任选1件Lv100神话耳环。',
    'name_10336687': 'Lv105固定属性史诗上衣自选礼盒',
    'explain_10336687': '开启后，可从各防具材质的Lv105固定属性史诗上衣礼盒中任选1种。',
    'name_10336688': 'Lv105固定属性史诗下装自选礼盒',
    'explain_10336688': '开启后，可从各防具材质的Lv105固定属性史诗下装礼盒中任选1种。',
    'name_10336689': 'Lv105固定属性史诗头肩自选礼盒',
    'explain_10336689': '开启后，可从各防具材质的Lv105固定属性史诗头肩礼盒中任选1种。',
    'name_10336690': 'Lv105固定属性史诗腰带自选礼盒',
    'explain_10336690': '开启后，可从各防具材质的Lv105固定属性史诗腰带礼盒中任选1种。',
    'name_10336691': 'Lv105固定属性史诗鞋自选礼盒',
    'explain_10336691': '开启后，可从各防具材质的Lv105固定属性史诗鞋礼盒中任选1种。',
    'name_10336692': 'Lv100神话上衣自选礼盒',
    'explain_10336692': '开启后，可从各防具材质的Lv100神话上衣礼盒中任选1种。',

    # Event 516 children (10338209..10338373)
    'name_10338209': '装备属性传送券',
    'explain_10338209': '可用于将Lv105史诗装备的词条属性进行成长或传送。',
    'name_10338236': '角色金库升级工具',
    'explain_10338236': '使用后，可升级角色个人金库容量。',
    'name_10338237': '账号金库升级工具',
    'explain_10338237': '使用后，可升级账号共享金库容量。',
    'name_10338312': '通行证物理攻击附魔宝珠',
    'explain_10338312': '可用于装备附魔，物理攻击力 +90、力量 +60。',
    'name_10338314': '通行证魔法攻击附魔宝珠',
    'explain_10338314': '可用于装备附魔，魔法攻击力 +90、智力 +60。',
    'name_10338316': '通行证独立攻击附魔宝珠',
    'explain_10338316': '可用于装备附魔，独立攻击力 +90、力量/智力 +60。',
    'name_10338318': '通行证辅助全属强附魔宝珠',
    'explain_10338318': '可用于装备附魔（辅助职业专属加成），所有属性强化 +35。',
    'name_10338321': '通行证全属性强化宝珠 (+30)',
    'explain_10338321': '可用于装备附魔，所有属性强化 +30。',
    'name_10338322': '通行证辅助全属强宝珠 (+30)',
    'explain_10338322': '可用于装备附魔（辅助职业专属加成），所有属性强化 +30。',
    'name_10338323': '阿拉德通行证迷你宠物变身道具',
    'explain_10338323': '使用后，可限时变身为通行证限定迷你宠物外观。',
    'name_10338371': '传统装扮套装自选礼盒 (中式)',
    'explain_10338371': '开启后，可任选1件传统中式系列纪念装扮。',
    'name_10338372': '传统装扮套装自选礼盒 (日式)',
    'explain_10338372': '开启后，可任选1件传统日式系列纪念装扮。',
    'name_10338373': '传统装扮套装自选礼盒 (蒙式)',
    'explain_10338373': '开启后，可任选1件传统蒙式系列纪念装扮。',
}

# Verified blank keys in string/event.uv.str for active Events 520, 619, and 367
EVENT_STRING_PATCHES: dict[str, str] = {
    'event_520_becky_dialog_start': '欢迎参加经验加成狂欢！累计在线满5分钟和10分钟即可领取丰厚好礼！',
    'event_520_becky_dialog_00': '嘿嘿，在线时长已经达标啦，快点击右侧【领取】按钮拿走奖励吧！',
    'event_520_becky_dialog_01': '今天也要元气满满地刷图升级哦，双倍经验正在火热生效中！',
    'event_520_becky_dialog_02': '5分钟礼盒里装满了Lv100成长好礼，千万别忘记领取啦！',
    'event_520_becky_dialog_03': '10分钟礼盒里还有纪念装扮和限定伤害字体等着你呢！',
    'event_520_becky_dialog_04': '贝奇为你加油打气！快去阿拉德大陆展开冒险吧！',
    'event_520_becky_dialog_05': '听说认真参加活动的冒险家，深渊一定会闪光哦！',
    'event_520_becky_dialog_06': '把鼠标移到礼盒图标上，就可以查看里面包含的全部奖励啦！',
    'event_520_becky_dialog_07': '奖励会直接发放到角色背包中，记得留出足够的消耗品栏位哦！',
    'event_520_becky_dialog_08': '贝奇和卢克一起为大家准备了超值狂欢礼盒！',
    'event_520_becky_dialog_09': '活动长期开放，随时上线都能轻松领取全部奖励！',
    'event_520_becky_fake_text': '经验加成狂欢活动火热进行中！',
    'event_520_fake_mail_title': '经验加成狂欢活动奖励',
    'event_520_fake_mail_msg': '感谢参与经验加成狂欢活动，奖励已发放。',
    'event_520_fake_reward_mail_title': '经验加成狂欢活动礼盒',
    'event_520_fake_reward_mail_msg': '您领取的经验加成狂欢礼盒已送达，请查收！',
    'event_520_reward_mail_title': '经验加成狂欢活动奖励',
    'event_520_reward_mail_msg': '恭喜达成累计在线任务，狂欢礼盒已发放！',
    'event_619_mail_title': '时间引导石每日打卡奖励',
    'event_619_mail_msg_00': '每日在线打卡奖励已发放，祝您深渊大爆！',
    'event_619_mail_msg_01': '累计打卡阶段大奖已发放，请查收！',
    'event_367_question_msg': '每日保持在线即可领取签到好礼，累计天数还可解锁额外奖励！',
    'event_519_mail_title': '给敏泰的礼物活动奖励',
    'event_519_mail_msg_01': '感谢帮助制作给敏泰的礼物，活动奖励已发放！',
    'event_599_mail_title': '考勤大作战活动奖励',
    'event_599_mail_msg_01': '每日30分钟在线奖励已发放，请查收！',
    'event_599_mail_msg_02': '周内60分钟特典奖励已发放，请查收！',
    'event_620_mail_title': '达尔维的秘密衣橱奖励',
    'event_620_mail_msg_0': '每周累计在线满2小时奖励（阶段 I）已发放！',
    'event_620_mail_msg_1': '每周累计在线满2小时奖励（阶段 II）已发放！',
    'event_620_mail_msg_2': '每周累计在线满2小时奖励（阶段 III）已发放！',
    'event_620_mail_msg_3': '每周累计在线满2小时奖励（阶段 IV）已发放！',
    'event_620_mail_msg_4': '每周累计在线满2小时奖励（阶段 V）已发放！',
}

# Verified blank keys in string/ui.uv.str for active Events 520 & 602
UI_STRING_PATCHES: dict[str, str] = {
    'april_fools_day_hot_time_title': '经验加成狂欢',
    'april_fools_day_hot_time_text_0': '累计在线达到指定时间，即可领取贝奇与卢克的狂欢礼盒！',
    'event_602_main_text_0': '通关推荐地下城为魔盒充能，每日最多搜索3次并保存心仪道具！',
    'event_602_main_text_1': '每周可将已保存的魔盒奖励提取至背包，累计提取还能领取阶段礼盒！',
    'event_602_popup_11': '确定要将当前保存的奖励提取至角色背包吗？',
    'NewCharPassVer2_Title': '%s 通行证',
    'NewCharPassVer2_PassBenefit': '<%s 通行证福利>\\n仅通过通行证可获得的奖励\\n免费冒险任务入口\\n城镇移动速度 +40%%\\n《智慧指南》额外折扣\\n以及专属成长特权',
    'NewCharPassVer2_MissionInfoDaily': '只有指定角色能进行合金战士通行证的任务。\\n每日任务将于每日凌晨6点重置。',
    'NewCharPassVer2_MissionInfoWeekly': '只有指定角色能进行合金战士通行证的任务。\\n* 每周任务在周二 09:00 UTC 时重置。',
    'NewCharPassVer2_PassCharSet02': '将其设置为 %s 通行证角色，',
    'NewCharPassVer2_Max_level_info': '恭喜！\\n您已达到 %s 通行证最高等级。',
    'NewCharPassVer2_mission_mileage_exp_info': '可用积分购买等同于之前未完成的每日/每周任务的通行证经验值。',
    'NewCharPass_PassBenefit': '<合金战士通行证福利>\\n仅通过通行证可获得的奖励\\n免费冒险任务入口\\n城镇移动速度 +40%%\\n《智慧指南》额外折扣',
    '21_MusicFestival_buff_02_name': '力/智/体/精 提升！',
    '21_MusicFestival_buff_02_lv1': '力量/智力/体力/精神 +100',
    '21_MusicFestival_buff_02_lv2': '力量/智力/体力/精神 +200',
    '21_MusicFestival_buff_02_cal': '力/智/体/精 提升！\\n\\n等级 1\\n力量/智力/体力/精神 +100\\n\\n等级 2\\n力量/智力/体力/精神 +200',
    '21_MusicFestival_buff_05_name': '暴击率提升！',
    '21_MusicFestival_buff_05_cal': '暴击率提升！\\n\\n等级 1\\n物理/魔法暴击 +50%%\\n\\n等级 2\\n物理/魔法暴击 +100%%',
    'present_for_mintai_tooltip01': '在推荐地下城中击杀怪物可获得圣诞礼物制作材料。\\n\\n- 工作日每日最多获得50个，周末每日最多获得100个。',
    'present_for_mintai_dialog_1_b': '敏泰是我们部落才华横溢的萨满，希望你能帮帮我们。',
    'present_for_mintai_dialog_3_a': '你不会忽视我的请求吧？我也想送一份礼物给敏泰。',
    '2202_ValentineDayEvent_00': '甜蜜惊喜',
    'arad_pass_season7_pass_charac_1': '限时称号/装扮/宠物与成长史诗全套！\\n账号内其他角色也可领取增益装备\\n（专属租用装备最多可重复获得1次）',
    'arad_pass_season7_pass_charac_3': '更多指定地下城额外材料奖励！\\n免费入场与城镇移速 +40%！\\n解锁皇家通行证专属赛季任务！',
    'arad_pass_season7_pass_charac_4': '皇家通行证每日好礼',
}

DNF_STRING_PATCHES: dict[str, str] = {
    '501031148': '合金战士',
}

ALL_PATCHES: dict[str, dict[str, str]] = {
    STK_STR_ENTRY: STACKABLE_STRING_PATCHES,
    EV_STR_ENTRY: EVENT_STRING_PATCHES,
    UI_STR_ENTRY: UI_STRING_PATCHES,
    DNF_STR_ENTRY: DNF_STRING_PATCHES,
}


def render_uv_str_overlay(patches: dict[str, str]) -> str:
    """Render CRLF-delimited key>value overlay lines for pvfmerge."""
    lines: list[str] = []
    for k, v in sorted(patches.items()):
        if '>' in k or '\n' in k or '\r' in k:
            raise ValueError(f'invalid key: {k!r}')
        if '\n' in v or '\r' in v:
            raise ValueError(f'invalid value with raw newline for {k}: {v!r}')
        lines.append(f'{k}>{v}')
    return '\r\n'.join(lines) + '\r\n'


def parse_uv_str_utf16(raw: bytes) -> dict[str, str]:
    txt = raw.decode('utf-16-le').lstrip('\ufeff')
    kv: dict[str, str] = {}
    for line in txt.splitlines():
        if '>' in line:
            k, v = line.split('>', 1)
            if k:
                kv[k] = v
    return kv


def compute_missing_patches(
    existing_tables: dict[str, dict[str, str]],
) -> dict[str, dict[str, str]]:
    """Return only entries whose current value differs from target patches."""
    diff: dict[str, dict[str, str]] = {}
    for entry_path, patches in ALL_PATCHES.items():
        cur = existing_tables.get(entry_path, {})
        need = {k: v for k, v in patches.items() if cur.get(k) != v}
        if need:
            diff[entry_path] = need
    return diff


def _extract_tables(inner_pvf: Path, out_dir: Path) -> tuple[dict[str, dict[str, str]], dict[str, bytes]]:
    go_bin = core.pre.GO_BIN
    env = dict(os.environ)
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    res = subprocess.run(
        [
            str(go_bin), 'run', './cmd/pvfinspect',
            '-source', str(inner_pvf),
            '-files', ','.join(TARGET_ENTRIES),
            '-output', str(out_dir),
        ],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=180,
    )
    if res.returncode != 0:
        raise RuntimeError('pvfinspect 提取失败：' + (res.stderr or res.stdout or '')[-600:])
    tables: dict[str, dict[str, str]] = {}
    raws: dict[str, bytes] = {}
    for idx, entry in enumerate(TARGET_ENTRIES):
        bf = out_dir / f'{idx:02d}-{Path(entry).name}.bin'
        if not bf.is_file():
            raise FileNotFoundError(f'PVF 缺少词条表：{entry}')
        raw = bf.read_bytes()
        raws[entry] = raw
        tables[entry] = parse_uv_str_utf16(raw)
    return tables, raws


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
    if inner_override is not None:
        inner_source = Path(inner_override).resolve()
    else:
        inner_source = live_pvf if is_inner else lr.ensure_inner_pvf(live_pvf, fp)
    merger = _ensure_merger_binary()

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix='.work-') as tmpdir:
        tmp = Path(tmpdir)
        ext_dir = tmp / 'extracted'
        ext_dir.mkdir()
        orig_tables, orig_raws = _extract_tables(inner_source, ext_dir)
        orig_counts = {k: len(v) for k, v in orig_tables.items()}

        needed = compute_missing_patches(orig_tables)
        bad_nul = [
            k for k, raw in orig_raws.items()
            if not raw.endswith(b'\x00\x00\x00\x00') or '\x00' in raw[:-4].decode('utf-16-le')
        ]
        if not needed and not bad_nul and inner_override is None:
            return {
                'status': 'already_localized',
                'sha256': before_sha,
                'table_key_counts': orig_counts,
            }

        layers = []
        for idx, (entry_path, patches) in enumerate(ALL_PATCHES.items()):
            ov = tmp / f'{idx:02d}-{Path(entry_path).name}'
            ov.write_text(render_uv_str_overlay(patches), encoding='utf-8')
            layers.append({
                'path': entry_path,
                'source': str(ov),
                'mod_id': 'event-strings-zh',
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

        # Strict post-merge read-back verification across all 3 .uv.str tables
        verify_dir = tmp / 'verify'
        verify_dir.mkdir()
        verified_tables, verified_raws = _extract_tables(merged_inner, verify_dir)
        verified_counts: dict[str, int] = {}
        for entry_path, patches in ALL_PATCHES.items():
            v_raw = verified_raws[entry_path]
            if not v_raw.endswith(b'\x00\x00\x00\x00') or '\x00' in v_raw[:-4].decode('utf-16-le'):
                raise RuntimeError(f'合并后 {entry_path} UTF-16LE NUL 终止符异常（缺少末尾 NUL 或存在内部 NUL）')
            v_kv = verified_tables[entry_path]
            verified_counts[entry_path] = len(v_kv)
            if len(v_kv) < orig_counts[entry_path]:
                raise RuntimeError(
                    f'合并后 {entry_path} 词条数异常减少：{len(v_kv)} < {orig_counts[entry_path]}'
                )
            for k, expected_v in patches.items():
                if v_kv.get(k) != expected_v:
                    raise RuntimeError(
                        f'合并后 {entry_path} 校验失败 {k}: got={v_kv.get(k)!r}, want={expected_v!r}'
                    )

        staged_pvf = STAGE_DIR / 'Script.pvf'
        if is_inner:
            core.file_copy(merged_inner, staged_pvf)
            after_sha = core.digest(staged_pvf)
        else:
            after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

    stats = {
        'patched_keys_total': sum(len(p) for p in ALL_PATCHES.values()),
        'newly_updated_keys': sum(len(p) for p in needed.values()),
        'orig_counts': orig_counts,
        'verified_counts': verified_counts,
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
        description='Fill all blank active-event item names, dialogs, and UI strings in US100 Script.pvf'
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
