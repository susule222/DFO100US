# -*- coding: utf-8 -*-
r"""Full localization patch for remaining English / MT entries across US100 Script.pvf *.uv.str tables.

Follows the exact pvfmerge + read-back verification + rewrap pipeline from
tools/us100_localize_events_pvf.py in a single atomic merge pass.
"""
from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / "atelier"), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402
from us100_localize_events_pvf import parse_uv_str_utf16 as parse_uv_str, render_uv_str_overlay  # noqa: E402

BACKUP_DIR = ROOT / "runtime" / "pvf-full-l10n-backup"
BACKUP_MANIFEST = BACKUP_DIR / "manifest.json"
STAGE_DIR = ROOT / "runtime" / "pvf-full-l10n-build"

# ==============================================================================
# 1. Exact dictionaries for small tables
# ==============================================================================

NEWRANDOMOPTION_PATCHES: dict[str, str] = {
    "P_45_basic_explain": "HP低于90%%时，攻击强化 #+%d#\\n- HP每再降低10%%，攻击强化叠加1层",
    "P_45_detail_explain": "HP低于90%%时，攻击强化 #+%d#（最多叠加4层）\\n- HP每再降低10%%，攻击强化叠加1层",
    "P_46_basic_explain": "HP低于90%%时，技能攻击力 +1.5%%\\n- HP每再降低10%%，技能攻击力叠加1层",
    "P_46_detail_explain": "HP低于90%%时，技能攻击力 +1.5%%（最多叠加4层）\\n- HP每再降低10%%，技能攻击力叠加1层",
    "P_140_basic_explain": "施放消耗3个及以上无色小晶块的技能时，所有属性强化 +20，持续20秒。",
    "P_171_basic_explain": "HP低于90%%时，攻击强化 #+%d#\\n- HP每再降低10%%，攻击强化叠加1层\\n- 攻击强化叠加3层及以上时，技能攻击力 +13%%",
    "P_171_detail_explain": "HP低于90%%时，攻击强化 #+%d#（最多叠加5层）\\n- HP每再降低10%%，攻击强化叠加1层\\n- 攻击强化叠加3层及以上时，技能攻击力 +13%%",
    "P_182_basic_explain": "MP低于90%%时，攻击强化 #+%d#\\n- MP每再降低10%%，攻击强化叠加1层",
    "P_182_detail_explain": "MP低于90%%时，攻击强化 #+%d#（最多叠加5层）\\n- MP每再降低10%%，攻击强化叠加1层",
    "P_221_basic_explain": "MP低于95%%时，技能冷却时间恢复速度 +3%%\\n- MP每再降低5%%，额外增加3%%技能冷却时间恢复速度\\n技能MP消耗量 +100%%",
    "P_221_detail_explain": "MP低于95%%时，技能冷却时间恢复速度 +3%%（觉醒技能除外，最高 +30%%）\\n- MP每再降低5%%，额外增加3%%技能冷却时间恢复速度\\n技能MP消耗量 +100%%",
    "P_230_basic_explain": "自身处于出血、中毒、感电、灼伤中2种及以上异常状态时，每7秒使敌人进入1种自身未附带的异常状态，持续7秒。\\n自身每附带1种异常状态，技能攻击力 +4%%、所有属性强化 +5、所受伤害 -5%%。",
    "P_230_detail_explain": "自身处于出血、中毒、感电、灼伤中2种及以上异常状态时，每7秒使敌人进入1种自身未附带的异常状态，持续7秒。（此出血、中毒、感电、灼伤状态无法被技能或消耗品解除，且无视自身抗性。）\\n自身每附带1种异常状态，技能攻击力 +4%%、所有属性强化 +5、所受伤害 -5%%。（最多叠加4层）",
    "P_289_detail_explain": "背包与仓库内每持有1000万金币，攻击强化 #+%d#（最多叠加20层）\\n背包与仓库内每持有1亿金币，所有速度 +5%%（最多叠加3层）",
    "P_320_basic_explain": "施放技能时，有10%%的几率随机重置1个剩余冷却时间在20秒以内的技能。",
    "P_320_detail_explain": "施放技能时，有10%%的几率随机重置1个剩余冷却时间在20秒以内的技能。（冷却时间：20秒，觉醒技能除外）",
    "P_391_basic_explain": "普通攻击、跳跃攻击、前冲攻击时，Lv.15~35主动技能攻击力 +3%%，持续10秒。\\n施放Lv.45及以上技能时，技能攻击力加成层数 -1。",
    "P_408_detail_explain": "攻击时，Lv.35~100技能攻击力 +2%%、所有异常状态抗性 +4%%，持续20秒。（最多叠加4层）单次损失1%%及以上HP时层数 -1。（冷却时间：1秒）",
    "P_411_detail_explain": "技能每累计消耗100个无色小晶块，技能冷却时间恢复速度 +12%%（觉醒技能除外，最多叠加1层）且技能攻击力 +10%%（最多叠加1层），持续20秒。",
    "P_459_basic_explain": "领主怪物HP每减少最大HP的5%%，攻击强化 #+%d# 且技能攻击力 +1%%",
    "R_42054_detail_explain": "与敌人距离越远，技能攻击力越增加1%%（距离敌人300 px及以上时，最高 +5%%）",
    "R_50020_detail_explain": "与敌人距离越近，技能攻击力越增加1%%（距离敌人150 px以内时，最高 +5%%）",
    "R_50065_basic_explain": "最高异常状态抗性每达到10%%，感电伤害 +5%%",
    "R_50101_detail_explain": "攻击时获得1层强化叠加（冷却时间：0.1秒，最多叠加5层）\\n达到5层时再次攻击将消耗所有层数，使中毒伤害 +10%%，持续30秒。（最多叠加1层）",
    "R_50118_detail_explain": "攻击时获得1层强化叠加（冷却时间：0.1秒，最多叠加5层）\\n达到5层时再次攻击将消耗所有层数，使感电伤害 +10%%，持续30秒。（最多叠加1层）",
    "R_50237_detail_explain": "2秒内未受攻击时，所受伤害 -6%%（最多叠加5层）\\n单次损失1%%及以上HP时，减伤层数 -1（冷却时间：1秒）",
    "R_50241_detail_explain": "攻击时获得1层强化叠加（冷却时间：0.1秒，最多叠加5层）\\n达到5层时再次攻击将消耗所有层数，使火属性强化 +25，持续30秒。（最多叠加1层）",
    "R_50242_detail_explain": "攻击时获得1层强化叠加（冷却时间：0.1秒，最多叠加5层）\\n达到5层时再次攻击将消耗所有层数，使冰属性强化 +25，持续30秒。（最多叠加1层）",
    "R_50244_detail_explain": "攻击时获得1层强化叠加（冷却时间：0.1秒，最多叠加5层）\\n达到5层时再次攻击将消耗所有层数，使暗属性强化 +25，持续30秒。（最多叠加1层）",
    "R_50245_detail_explain": "攻击时获得1层强化叠加（冷却时间：0.1秒，最多叠加5层）\\n达到5层时再次攻击将消耗所有层数，使物理/魔法暴击率 +20%%，持续30秒。（最多叠加1层）",
}

SKILL_PATCHES: dict[str, str] = {
    "at_blade_explain": "提升太刀的物理攻击力，并赋予太刀特殊攻击效果。\\n\\n[附加效果]\\n驭剑术：提升太刀攻击力。\\n魔剑降临：提升攻击力。\\n剑影步：柔化取消时提升技能攻击力、减少冷却时间，使蓄力技能「半月」与「疾影斩」瞬间满蓄力。同时增加使用次数、缩短取消次数自动恢复时间，每10连击额外增加1次剑影步次数。\\n瞬影三绝斩：柔化剑影步时额外发射剑气。",
    "quick_parry_level_property": "持续时间：<decimal2>秒\\n回避率加成（按技能）\\n俯冲直拳：<decimal1>%%\\n俯冲腹拳：<decimal1>%%\\n俯冲翔拳：<decimal1>%%\\n精致组合：<decimal1>%%\\n神圣反击：<decimal1>%%\\n破碎之锤：<decimal1>%%\\n刺拳猛击：<decimal1>%%\\n瞬步连拳：<decimal1>%%\\n神圣粉碎：<decimal1>%%\\n螺旋重拳：<decimal1>%%\\n天谴飓风：<decimal1>%%\\n极速飓风拳：<decimal1>%%\\n大爆炸重拳：<decimal1>%%\\n机关枪拳：<decimal1>%%\\n湮灭重拳：<decimal1>%%\\n核能重拳：<decimal1>%%\\n原子重斩：<decimal1>\\n怒火审判：<decimal1>%%\\n\\n增益持续时间：<decimal1>秒\\n物理暴击率：+<quorum>%%\\n命中率：+<quorum>%%\\n增益叠加次数上限：<quorum>\\n",
    "InfighterJudgement_basic_explain": "提升武器攻击力，并根据连击维持期间使用的普通攻击与技能次数进一步提升攻击力。连击中断时，每5秒攻击力阶段下降1级并解除对应加成。\\n \\n每次普通攻击/技能可使本技能能量槽 +1，施放时间越长的技能充能越快。",
    "InfighterJudgement_explain": "提升武器攻击力，并根据连击维持期间使用的普通攻击与技能次数进一步提升攻击力。连击中断时，每5秒攻击力阶段下降1级并解除对应加成。\\n \\n每次普通攻击/技能可使本技能能量槽 +1，施放时间越长的技能充能越快。",
    "EclipseHive_explain": "提升技能攻击力，并在除「征服者卡西利亚斯」外的所有二觉前召唤兽召唤过程中附加月影，减少召唤技能冷却时间。\\n再次按下技能键，可在前方召唤对应精灵并使其施放技能。\\n附加控制指令不受「魔法秀」冷却缩减影响。\\n按住下方向键并输入附加控制指令，可将召唤兽瞬移至角色脚下。\\n[召唤兽附加技能]\\n埃切维里亚：发射高密度激光束。\\n阿奎利斯：发射七重冰导弹。\\n火焰赫瑞克：挥舞爆炎剑斩击前方区域。\\n格莱林：施放落雷。\\n暗影夜猫：召唤黑暗虫群。\\n战争女武神拉莫斯：施放月蚀轮回，化为月蚀攻击并聚拢敌人。",
    "spiral_emperor_slap_explain": "在手中凝聚雷电之剑刺入敌人并注入雷能，随后引爆雷能造成巨额伤害。\\n施放「风神螺旋之力」时立即获得霸体效果。长按技能键可蓄力最多2.5秒（每0.1秒消耗10点能量）。",
    "markofflame_explain": "提升忍者的普通攻击与技能攻击力。\\n为「烈焰印记」及一觉前的忍术技能附加灼伤伤害。\\n灼伤攻击力按原技能攻击力的一定比例计算，并受「忍法：残影术」攻击比率影响。\\n\\n火遁灼伤目标技能：火遁·豪火球、多重幻影手里剑、火焰旋风、螺旋苦无、天道爆炎、蛤蟆油炎弹、秘技·炎舞天璇、烈焰印记",
    "markofflame_basic_explain": "提升忍者的普通攻击与技能攻击力。\\n为「烈焰印记」及一觉前的忍术技能附加灼伤伤害。",
    "hc_ReflectGuard_278": "以4个印记为基准重新平衡为1.82。",
    "WingsOfTWL_level_property": "第1~4段斩击攻击力：<quorum>%%\\n第1段射击命中次数：<quorum>\\n第2段射击命中次数：<quorum>\\n第3段射击命中次数：<quorum>\\n射击攻击力：<quorum>%%\\n终结齐射命中次数：<quorum>\\n终结齐射攻击力：<quorum>%%\\n终结全屏爆炸攻击力：<quorum>%%",
    "HatefulGhost_explain": "召唤愤怒怨灵的聚合体。\\n怨灵会随你的动作攻击前方敌人，随后化作地面上的移动怨池跟随你。\\n\\n再次按下技能键可使怨池向前方敌人发动攻击，最多3次。\\n\\n「长久以来无法平息的怒意所具象化的实体。」",
    "BlackSeed_explain": "向上方抛出一枚大型特制核心动力装置，装置会分裂为多个小型单元悬浮于空中。\\n小型单元片刻后达到临界点并引发连锁爆炸；再次按下技能键可提前强制引爆。\\n\\n[意念模式]\\n使用方法：长按技能键片刻即可激活。（需至少充能1层意念）\\n\\n意念效果：增大攻击范围与攻击力，无需额外输入即可同时引爆所有动力单元。\\n\\n「XXX年XX月XX日。这些改良后的核心动力装置不仅能自行产生能量，还能吸收周围物质转化为能源。其持续反应只能维持片刻，我或许可以将它制成定时炸弹……（略）……甚至还能以过载模式启动，瞬间令其突破临界点。」",
}

UI_PATCHES: dict[str, str] = {
    "Neo_capsule_title": "真·觉醒扭蛋机",
    "fighter_second_skill_rank_01": "此处实时更新女格斗家二次觉醒技能伤害排名前10的记录。",
    "hc_DTT_EnterConfirm_16": "活动时间：12月24、25、31日与1月1日",
    "time_training_buff_MP_Max01": "MP上限 10%",
    "time_training_buff_MP_Max02": "MP上限 20%",
    "time_training_buff_MP_Max03": "MP上限 30%",
    "time_training_buff_MP_Max04": "MP上限 40%",
    "time_training_buff_MP_Max05": "MP上限 50%",
    "time_training_buff_MP_Max06": "MP上限 60%",
    "time_training_buff_MP_Max07": "MP上限 70%",
    "time_training_buff_MP_Max08": "MP上限 80%",
    "time_training_buff_MP_Max09": "MP上限 90%",
    "time_training_buff_MP_Max10": "MP上限 100%",
}

EVENT_PATCHES: dict[str, str] = {
    "gldf_event_quiz_b1_Q4009": "圣诞节是12月24日。",
    "gldf_event_quiz_b1_A4009": "圣诞节是12月25日。",
}

NPC_PATCHES: dict[str, str] = {
    "field_role_name_3092": "强化与升级！双倍登录签到！",
    "chn_event_sod_comp_x_08": "<npc::20483>你一定没有听到吧。",
    "dialog_500000002_All_2": "请从可选的7行中选择4行。",
}

ETC_PATCHES: dict[str, str] = {
    "game_server_msg_237": "这是赛丽亚为初来阿拉德的新手冒险家准备的特别礼物。达到Lv.6即可领取100万金币！",
    "guide_link_text_1": "想让角色变得更强，你需要提升<link>[技能]<index>12</index></link>，以及Lv.50后的<link>[觉醒技能]<index>13</index></link>。\\n \\n达到Lv.15可进行<link>[转职]<index>14</index></link>，达到Lv.50可进行<link>[觉醒]<index>15</index></link>。\\n \\n穿戴与职业相符的<link>[护甲精通]<index>4</index></link>装备可获得多种加成。详情请查看问答中的<link>[我想要好装备]<index>64</index></link>。\\n \\n其他变强途径包括：QP技能、装备强化、增幅、<link>[装扮]<index>23</index></link>以及<link>[武器锻造]<index>61</index></link>。",
    "time_training_buff_anitievil_02": "Lv.2：+10%",
    "time_training_buff_anitievil_03": "Lv.3：+15%",
    "time_training_buff_anitievil_04": "Lv.4：+20%",
    "time_training_buff_speed_02": "Lv.2：+10%",
    "time_training_buff_element_02": "Lv.2：+44",
    "individual_custom_09": "攻击时，有5%%的几率对500 px范围内随机敌人施放最多5道爆炎烈焰。（冷却时间：5秒）",
    "individual_custom_12": "攻击时，有5%%的几率对500 px范围内随机敌人施放最多5根冰凌柱。（冷却时间：5秒）",
    "individual_custom_15": "攻击时，有5%%的几率对500 px范围内随机敌人施放最多5道雷光冲击。（冷却时间：5秒）",
    "individual_custom_18": "攻击时，有5%%的几率对500 px范围内随机敌人施放最多5道暗影风暴。（冷却时间：5秒）",
    "darkRevelation_custom_detail_explain_32": "受身蹲伏时触发。\\n\\n施放黑色守护。\\n\\n黑色守护在10秒内缓慢恢复50%%HP。\\n\\n冷却时间：60秒",
    "EquipOptionDictionary_explain_1_15": "出血\\n将一定伤害在3秒内平均分配，每0.5秒造成一次出血伤害的异常状态。\\n每叠加1层出血伤害加成，出血伤害提升1%，最高10%。\\n受出血持续时间与出血伤害（+/-）属性影响。\\n\\n灼伤\\n将一定伤害在5秒内平均分配，每0.5秒造成一次灼伤伤害的异常状态。\\n处于灼伤状态的目标会将10%的灼伤伤害溅射给周围150 px内的其他敌人。\\n若灼伤被冰冻触发破冰，会立即结算剩余伤害并额外造成5%伤害。\\n受灼伤持续时间与灼伤伤害（+/-）属性影响。\\n\\n（示例）\\n若总计10,000点灼伤伤害在3秒后被冰冻结算：\\n- 立即解除灼伤与冰冻，并瞬间造成4,200点灼伤伤害（剩余2秒的4,000点 + 其5%的200点）。\\n\\n中毒\\n将一定伤害在5秒内平均分配，每0.5秒造成一次中毒伤害的异常状态。\\n受中毒持续时间与中毒伤害（+/-）属性影响。\\n\\n感电\\n将一定伤害在10秒内平均分配，每秒造成一次感电伤害的异常状态。\\n其中20%每秒平均触发，其余80%在感电期间每次受击平均触发（每秒最多触发1次）。\\n受感电持续时间与感电伤害（+/-）属性影响。\\n\\n（示例）\\n若总计10,000点感电伤害持续10秒：\\n- 2,000点平均为每秒200点感电伤害；\\n- 8,000点平均为每次受击800点，需在10秒内命中10次才能打满全部8,000点伤害。",
}

CREATURE_PATCHES: dict[str, str] = {
    "name_613": "SD 莫勒克 [坚韧]",
    "name_2165": "SD 温蒂塔 [技能级]",
    "name_2166": "SD 阿玛达 [熟练]",
    "name_2175": "SD 旅行者露娜 [输出]",
    "name_2176": "SD 旅行者露娜 [辅助]",
    "name_50140": "战斗机器人 A-10 [属性]",
    "name_50141": "战斗机器人 A-10 [属强]",
    "name_50142": "战斗机器人 A-10 [暴击]",
    "name_50143": "战斗机器人 B-612 [属性]",
    "name_50144": "战斗机器人 B-612 [属强]",
    "name_50145": "战斗机器人 B-612 [暴击]",
    "name_50229": "SD 埃隆斯 [勇敢]",
    "name_50230": "SD 埃隆斯 [坚韧]",
    "name_50241": "SD 埃隆斯与阿隆斯",
    "name_50644": "SD 扬乌尔 [华丽]",
    "name_50646": "SD 扬乌尔 [神圣]",
}

DNF_PATCHES: dict[str, str] = {
    "1525": "师徒系统指南\\n \\nA. 添加师父或徒弟\\n  1. 在师徒窗口点击“添加”。\\n  2. 输入角色名称并点击“确定”。\\n  3. 若对方等级低5级及以上，则成为你的徒弟。\\n  4. 若对方等级高5级及以上，则成为你的师父。\\n \\nB. 师徒限制\\n  1. 师父等级需达到Lv.20及以上。\\n  2. 同时只能拥有1名师父。\\n  3. 每名师父最多拥有2名徒弟。\\n \\nC. 师徒加成\\n仅在师父与徒弟组队时生效；若默契等级达到10级，则双方同时在线即可生效。\\n \\n  1. 金币加成：徒弟获得金币时，师父按比例获得额外金币。\\n \\n  2. 经验加成：徒弟同时获得击杀经验、通关经验与额外经验加成。\\n \\n  3. 疲劳加成：根据默契等级，徒弟每消耗一定疲劳值，师父可恢复1点疲劳值。",
    "3101": "你可以使用多个新角色购买挑战者礼包。若同一角色购买超过1个，仅限退还1个。",
    "11143": "1. 数字竞猜活动可在12月20日、29日及1月5日、12日20:00~22:00参与。",
    "11147": "可在12月22日20:00~22:00参与。",
    "11148": "可在12月29日20:00~22:00参与。",
    "11150": "可在1月12日20:00~22:00参与。",
    "11374": "精神 (%d)",
    "11375": "体力 (%d)/精神 (%d)",
    "15145": "通过「觉醒之秘」技能强化你的二次觉醒技能。\\n                  （默认选择：二次觉醒技能）",
    "21010": "无决斗和平服务器\\n提供大量经验值与复活币\\n每周三13:00~16:00开启燃烧时间。",
    "29042": "使用G-1、G-2、G-3期间变身为G-0战争领主，以加特林、导弹与激光攻击造成强大魔法伤害。",
    "75594": "<npc::0>这里似乎没有什么有用的信息。",
    "38158": "满级字典活动进行中。活动期间在Lv.70最高可积累99.99%%经验值。",
    "49067": "装备辞典 (%s)",
    "60099": "搜索“全部”分类时必须输入关键词。",
    "75474": "达到Lv.90后可在赛丽亚处接取「超时空漩涡：宇宙恶魔的入侵 (1/2)」任务。",
    "100022211": "每个品阶的2项特性中仅可选择1项。",
    "100060006": "此回忆任务仅可在2022年11月8日例行维护前于专属城镇内完成。",
    "300000143": "每5秒获得的金币从7提升至15。",
    "300000182": "挑战！连击狂潮\\n每日06:00后仅可领取1次小游戏乐园奖励。\\n今日奖励已领取，本次小游戏结算奖励将不会通过邮件发放。",
    "300000151": "从NPC商人特丽丝处接取“商人的试炼”任务后即可进入此地下城。",
    "300000561": "（冷却时间：25秒）\\n哥布林军团在12.5秒内恢复15%%HP。",
    "300000591": "（冷却时间：30秒）\\n为所有友军随机施加以下4种增益之一：\\n1. 攻击力提升20%%，持续20秒。\\n2. 5秒内恢复20%%HP。\\n3. 移动速度与攻击速度提升25%%，持续20秒。\\n4. 所受伤害降低20%%，持续10秒。",
    "300000609": "强化主动技能并提升技能效果。\\n\\n[启示]\\n1. 攻击力提升30%%，持续20秒。\\n2. 1秒内恢复30%%HP。\\n3. 移动速度提升23%%、攻击速度提升30%%，持续20秒。\\n4. 所受伤害降低30%%，持续10秒。\\n\\n[预言]\\n1. 火柱附加灼伤效果，造成150%%伤害。\\n2. 被闪电命中的敌人受到150%%伤害并眩晕2秒。\\n3. 冰柱生成冰冻领域并施加减速。\\n4. 暗影之球嘲讽敌人并迫使其攻击。",
    "300000726": "（冷却时间：30秒）\\n牛头怪军团在15秒内恢复20%%HP。",
    "300001983": "HP低于30%%时，5秒内恢复30%%HP（仅触发1次）。",
    "300002145": "对HP低于30%%的敌人额外造成20%%伤害。",
    "300002448": "（冷却时间：10秒）投掷追踪敌人的旋转铁钳，往返3次共造成435%%伤害后返回。",
    "300002496": "增加普通攻击花朵数量。\\n白昼：花朵对目标造成171%%伤害，对周围2名敌人造成38%%伤害，并使2名友军攻击力 +10%%，持续5秒。\\n黑夜：花朵对目标造成245%%伤害，对周围2名敌人造成55%%伤害。",
}

QUEST_PATCHES: dict[str, str] = {
    "condition_message_15311": "在比尔马克帝国试验场击败5次超级机械牛后，返回阿法利亚营地找布肯。",
    "sneak_condition_4": "使用迷你扫描机器人扫描马萨卡梅！（在马萨卡梅HP低于20%时对其使用扫描机器人SC-13。）",
    "NewConTest_41Lv_condition_6": "在暗精灵墓地（普通及以上难度）中，同时对4名及以上目标发动3次及以上连击。",
    "condition_new_seatraintaking_11": "使用迷你扫描机器人扫描马萨乔！（在马萨乔HP低于20%时对其使用扫描机器人SC-13。）",
    "condition_message_5513": "1把暗夜使者凤凰神器匕首\\n（需通过暗夜使者二次觉醒活动达到Lv.65，并携带已使用凤凰武器永久化券的武器。）",
    "condition_message_5514": "1把暗夜使者凤凰神器双剑\\n（需通过暗夜使者二次觉醒活动达到Lv.65，并携带已使用凤凰武器永久化券的武器。）",
    "condition_message_5515": "1把暗夜使者凤凰神器权杖\\n（需通过暗夜使者二次觉醒活动达到Lv.65，并携带已使用凤凰武器永久化券的武器。）",
    "condition_message_5516": "1把暗夜使者凤凰神器苦无\\n（需通过暗夜使者二次觉醒活动达到Lv.65，并携带已使用凤凰武器永久化券的武器。）",
    "depend_Siroco_Act_03_DL_Neo": "希洛克停止了移动。\\n似乎是被刚才的撞击震慑住了。\\n<npc::100000321>大魔法阵阻止了她。\\n<npc::100000342>也许这是悲鸣洞穴以来，我们第二次击败希洛克的机会。\\n<npc::100000370>但愿如此。当年的剑圣们差不多都到齐了——\\n西岚呢？\\n<npc::100000369>我一直在找他，但大家有一阵子没见到他了。他应该有自己的理由。\\n<npc::100000370>真是的，偏偏在这种最需要他的时候又独自行动。\\n<npc::100000374>快看，被大魔法阵打散的希洛克气息正在重新聚集。\\n<nar>众人的目光再次投向天空之塔。\\n塔身周围的黑紫色气息\\br不祥地翻涌着，\\br逐渐凝聚成某种轮廓。\\n<npc::100000319>看起来简直像一根管道。\\n<npc::100000323>依我看，更像一头缩在角落里、随时准备反扑的受伤野兽。\\n<npc::100000320>啧，那股邪恶的气息让人起鸡皮疙瘩……而且还在不断变强。\\n<npc::0>（那股气息中的意念……似乎在呼唤着我……）\\n<npc::100000375>唔……\\n<npc::100000370>阿甘左，你脸色很差，没事吧？\\n<npc::100000375>只是……刚才有点头晕，我没事。话说回来，如果希洛克真的在恢复力量，我们就不能坐以待毙了。\\n<npc::100000369>阿甘左说得对。现在是与时间赛跑。\\n我们必须在她完全恢复力量前登上天空之塔顶层。\\n<npc::100000321>在座各位都是联盟军的精锐。我们必须仰仗诸位尽快攻克天空之塔。\\n士兵们对使徒心怀畏惧，但只要看到你们英勇入塔，他们定会重拾勇气紧随其后。\\n<nar>众人纷纷点头赞同斯卡迪女王的话。\\br无需多言，彼此眼中都闪烁着坚定的决心。\\n<npc::100000321>希洛克不只是我们的问题，也关乎天界。\\n但与我们不同，天界曾有对抗另一位使徒安徒恩的经验，因此早有准备。\\n希洛克威胁着整片大陆，诸位都看到了，她仅是踏足天空之塔就将其摧毁至此。\\n无论我们多努力，或许都无法独自彻底阻止她。\\n那样的话，我们就需要天界的援助。\\n我提议大家携手天界共同作战。\\n如果各位同意，我将派圣托里尼——\\n<npc::100000315>陛下果然洞若观火。呵呵。\\n帝国完全赞同您的提议。那艘悬停在风暴附近的飞船……是艾尔罗斯号吧？\\n拥有那样的战力，无疑能助我们赢得这场战役。\\n幸好德洛斯帝国是天界的正式盟友，沃尔什泰德阁下也曾亲自前往天界缔结盟约。\\n向天界正式求援之事，就交由德洛斯帝国来办吧。\\n<npc::100000316>是，殿下。我这就起草请求书。\\n<npc::100000321>多谢相助，不胜感激。\\n<npc::100000315>身为联盟一员，这是分内之事。呵呵。\\n<npc::0>（她不想让公国直接与天界接触。）\\n\\n<npc::0>我打算独自行动。\\n<nar>众人惊讶地看向冒险家。\\br冒险家只是仰望着天空之塔，没有过多解释。\\n<npc::100000322>可是冒险家，如果你不和我们同行，我们——\\n<npc::100000321>罗巴托，请稍等。\\n<nar>斯卡迪女王温和的声音制止了骑士罗巴托。\\br众人纷纷转头望向女王。\\br斯卡迪心中的忧虑比在场任何人都重，\\br但她并未表露，只是微笑着继续说道。\\n<npc::100000321>我理解你的想法，冒险家。\\n面对如此强敌却做出这个决定，你必定有自己的理由，\\br而且我相信这一定是为了大家着想。\\n因此，我们不该阻拦你。\\n我——\\n不，贝尔玛尔公国支持你的决定。\\n正好，我此前请了几位朋友协助探索天空之塔，他们刚刚抵达。\\n冒险家，你若不想同行，不妨带上几位同伴如何？\\n<nar>两道熟悉的身影走进中央帐篷。\\n一名手持长枪的金发战士，\\br以及一位紫肤铂金发的暗精灵法师。\\n<npc::444>又见面了。你的事迹我听说了很多。\\n你为了世界的和平，善用了在角斗场中逝去伙伴们的力量。\\n你的英勇让那些未能获得应有赞誉的战士们重获荣耀。\\n身为另一名魔枪士、也是他们的朋友，我想向你道谢。\\n<npc::0>雷诺。\\n<npc::444>我听说要组建一支与联盟军先遣队分开行动的特别行动队，去开辟另一条道路。\\n既然追求速度，自然只由少数精锐组成。\\n受邀加入时，因为帝国的缘故我本想拒绝，但我无法忽视天空之塔彼端那股呼唤我的气息。\\n我相信你也感受到了“她”\\br正在远方呼唤我们。\\n刚才进来时，我听到你打算独自前往。如果你和我感应到了同样的东西，不如一起以特别行动队的身份行动吧？\\n别人我不知道，但你我的目标是一致的。\\n<npc::12>冒险家，我们也希望你能加入特别行动队。\\n虽然队里有雷诺和其他能手，但同样需要你这样兼备卓越领导力与强大实力的人。毕竟，我们面对的可是使徒。\\n<npc::0>……好吧，我答应你们。\\n<npc::100000321>谢谢你接受提议，冒险家。关于特别行动队与任务详情，雷诺和莎兰会向你说明。\\n为联盟军开辟道路的重任，就托付给你们了。\\n<npc::100000315>陛下真是英明，竟将先遣队失去的战力稳稳收入特别行动队。我又学到了一课。呵呵。\\n作为联盟的支柱之一，我也该有所回报。\\n沃尔什泰德阁下。\\n<npc::100000369>在，殿下。\\n<npc::100000315>请你带几名精锐骑士加入特别行动队吧。克鲁格阁下可以代你加入先遣队。\\n<npc::100000369>谨遵殿下之命。\\n<nar>片刻前离开帐篷的奥贝里斯，\\br捧着用黑布包裹的物品走了回来。\\n<npc::100000374>奥贝里斯，那是教团的圣物。\\n<npc::100000319>主教大人已经批准了。\\n这是教团的光之镜。虽不足以祝福全军，但至少能庇佑先遣队的各位。\\n冒险家，先从你开始吧……\\n<nar>奥贝里斯小心地揭开覆在镜上的黑布，\\br将镜面转向冒险家。\\n<npc::0>（这是……）\\n<nar>镜子并未映出人影，而是释放出一道耀眼的光芒，\\br没入了冒险家的体内。\\n片刻后光芒消散，镜面映出冒险家略显惊讶的脸庞。\\n<npc::0>（感觉身体轻快了许多……但仅此而已吗？）\\n<npc::100000319>教团圣物光之镜，能祝福注视它的人并唤醒其潜能。\\n但你似乎只获得了祝福——大概是因为你早已靠自己觉醒了潜能吧。呵呵。\\n<nar>奥贝里斯笑着走过冒险家身旁，\\br开始将镜子依次转向其他人。\\n当众人都接受完毕后，镜面浮现出裂纹，\\br随后化作碎片，仿佛融进了照入帐篷的阳光里。\\n<npc::100000369>这股力量……！\\n<npc::100000375>唔……\\n<npc::100000370>哇，感觉自己年轻了十岁！就像悲鸣洞穴事件时那样精力充沛！好了伙计们，准备好的话就出发吧！\\n<npc::100000321>感谢雷米迪亚大圣堂慷慨献出如此珍贵的圣物，也感谢海伊莉娅公主派出帝国精锐。\\n现在，出发吧。愿诸位为了世界的和平穿越深渊时，常伴祝福。",
    "slve_SanctusBellum_Act_36": "你来了。希望你还记得我的话——若你们处理不了局势，帝国就会插手。\\n沃尔什泰德阁下，你的任务进展如何？\\n<npc::100000369>……抱歉，殿下。米歇尔逃走了。\\n<npc::100000670>你可是对抗使徒的专家，连你都没能留住他。看来我们只能静观其变了。\\n<npc::100000369>我也这么认为，殿下。那么我先回去执行原本的任务了。\\n<npc::100000601>雷米迪亚大圣堂会将此地的情况禀报主教大人，并留在这里继续监视。\\n虽然还不清楚圣者究竟有何意图，但显然与净化混沌有关。\\n<npc::100000805>雷米迪亚教廷也会留在这里。总得有人见证即将到来的灾厄——这也算是雷米迪亚大圣堂做出错误决定所需付出的代价。\\n<npc::100000665>…… ……\\n<npc::100000369>看来这里的局势……暂时告一段落了。不过这气氛真是渗人。\\n我可不想多待，何况还要替殿下完成另一个任务。后会有期，冒险家。\\n<npc::126>看来教团内部的事暂时安顿好了。冒险家，能借一步私聊吗？\\n嗯，这里很合适。告诉我，冒险家，里面到底发生了什么？我拦住了巴恩，因为他想背后偷袭你们，但他为什么要这么做？\\n他一直很可疑。\\n这样背叛你们，绝不可能安着好心……对了，米歇尔有没有提到关于希洛克残余气息的事？\\n“循着希洛克的精神残影穿越时空，去寻找最了解赫尔德计划的人。”\\n这正是我和艾丽丝的想法。\\n自从希洛克的精神残影消失在次元风暴中，我们便一直追踪着它，最终闯进了与现实紧密相连的裂缝，来到了这里。\\n既然她的精神残影跟随着米歇尔，那么在过去肯定也曾跟随着其他使徒。\\n呃，我还是先把这些思绪理清楚再告诉你吧。不久后我还需要你的帮助，到时候再联系你。你会帮我的，对吧？\\n很好。",
    "depend_Siroco_Act_03_DL": "希洛克停止了移动。\\n似乎是被刚才的撞击震慑住了。\\n<npc::100000321>大魔法阵阻止了她。\\n<npc::100000342>也许这是悲鸣洞穴以来，我们第二次击败希洛克的机会。\\n<npc::100000341>但愿如此。当年的剑圣们差不多都到齐了——\\n西岚呢？\\n<npc::100000316>我一直在找他，但大家有一阵子没见到他了。他应该有自己的理由。\\n<npc::100000341>真是的，偏偏在这种最需要他的时候又独自行动。\\n<npc::100000374>快看，被大魔法阵打散的希洛克气息正在重新聚集。\\n<nar>众人的目光再次投向天空之塔。\\n塔身周围的黑紫色气息\\br不祥地翻涌着，\\br逐渐凝聚成某种轮廓。\\n<npc::100000319>看起来简直像一根管道。\\n<npc::100000373>管道吗？依我看，更像一头缩在角落里、随时准备反扑的受伤野兽。\\n<npc::100000320>啧，那股邪恶的气息让人起鸡皮疙瘩……而且还在不断变强。\\n<npc::100000446>唔……\\n<npc::100000341>阿甘左，你脸色很差，没事吧？\\n<npc::100000446>只是……刚才有点头晕，我没事。\\n<npc::100000340>话说回来，如果希洛克真的在恢复力量，我们就不能再给她任何时间了。\\n<npc::100000316>阿甘左说得对。现在是与时间赛跑。\\n我们必须在她完全恢复力量前登上天空之塔顶层。\\n<npc::100000321>在座各位都是联盟军的精锐。我们必须仰仗诸位尽快攻克天空之塔。\\n士兵们对使徒心怀畏惧，但只要看到你们英勇入塔，他们定会重拾勇气紧随其后。\\n<nar>众人纷纷点头赞同斯卡迪女王的话。\\br无需多言，彼此眼中都闪烁着坚定的决心。\\n<npc::100000321>希洛克不只是我们的问题，也关乎天界。\\n但与我们不同，天界曾有对抗另一位使徒安徒恩的经验，因此早有准备。\\n希洛克威胁着整片大陆，诸位都看到了，她仅是踏足天空之塔就将其摧毁至此。\\n无论我们多努力，或许都无法独自彻底阻止她。\\n那样的话，我们就需要天界的援助。\\n我提议大家携手天界共同作战。\\n如果各位同意，我将派圣托里尼——\\n<npc::100000315>陛下果然洞若观火。呵呵。\\n帝国完全赞同您的提议。那艘悬停在风暴附近的飞船……是艾尔罗斯号吧？\\n拥有那样的战力，无疑能助我们赢得这场战役。\\n幸好德洛斯帝国是天界的正式盟友，沃尔什泰德阁下也曾亲自前往天界缔结盟约。\\n向天界正式求援之事，就交由德洛斯帝国来办吧。\\n<npc::100000316>是，殿下。我这就起草请求书。\\n<npc::100000321>多谢相助，不胜感激。\\n<npc::100000315>身为联盟一员，这是分内之事。呵呵。\\n<npc::0>（她不想让公国直接与天界接触。）\\n\\n<npc::0>我打算独自行动。\\n<nar>众人惊讶地看向冒险家。\\br冒险家只是仰望着天空之塔，没有过多解释。\\n<npc::100000322>可是冒险家，如果你不和我们同行，我们——\\n<npc::100000321>罗巴托，请稍等。\\n<nar>斯卡迪女王温和的声音制止了骑士罗巴托。\\br众人纷纷转头望向女王。\\br斯卡迪心中的忧虑比在场任何人都重，\\br但她并未表露，只是微笑着继续说道。\\n<npc::100000321>我理解你的想法，冒险家。\\n面对如此强敌却做出这个决定，你必定有自己的理由，\\br而且我相信这一定是为了大家着想。\\n因此，我们不该阻拦你。\\n我——\\n不，贝尔玛尔公国支持你的决定。\\n正好，我此前请了几位朋友协助探索天空之塔，他们刚刚抵达。\\n冒险家，你若不想同行，不妨带上几位同伴如何？\\n<nar>两道熟悉的身影走进中央帐篷。\\n一名手持长枪的金发战士，\\br以及一位紫肤铂金发的暗精灵法师。\\n<npc::444>又见面了。你的事迹我听说了很多。\\n你为了世界的和平，善用了在角斗场中逝去伙伴们的力量。\\n你的英勇让那些未能获得应有赞誉的战士们重获荣耀。\\n身为另一名魔枪士、也是他们的朋友，我想向你道谢。\\n<npc::0>雷诺。\\n<npc::444>我听说要组建一支与联盟军先遣队分开行动的特别行动队，去开辟另一条道路。\\n既然追求速度，自然只由少数精锐组成。\\n受邀加入时，因为帝国的缘故我本想拒绝，但我无法忽视天空之塔彼端那股呼唤我的气息。\\n我相信你也感受到了“她”\\br正在远方呼唤我们。\\n刚才进来时，我听到你打算独自前往。如果你和我感应到了同样的东西，不如一起以特别行动队的身份行动吧？\\n别人我不知道，但你我的目标是一致的。\\n<npc::12>冒险家，我们也希望你能加入特别行动队。\\n虽然队里有雷诺和其他能手，但同样需要你这样兼备卓越领导力与强大实力的人。毕竟，我们面对的可是使徒。\\n<npc::0>……好吧，我答应你们。\\n<npc::100000321>谢谢你接受提议，冒险家。关于特别行动队与任务详情，雷诺和莎兰会向你说明。\\n为联盟军开辟道路的重任，就托付给你们了。\\n<npc::100000315>陛下真是英明，竟将先遣队失去的战力稳稳收入特别行动队。我又学到了一课。呵呵。\\n作为联盟的支柱之一，我也该有所回报。\\n沃尔什泰德阁下。\\n<npc::100000369>在，殿下。\\n<npc::100000315>请你带几名精锐骑士加入特别行动队吧。克鲁格阁下可以代你加入先遣队。\\n<npc::100000369>谨遵殿下之命。\\n<nar>奥贝里斯趁安静沉默的机会，\\br提醒我们收集所有沉默的道具\\n<npc::100000374>转，奥贝里斯，那，是教团的圣物。\\n<npc::100000319>主教大人已经批准了。\\n这是教团的光之镜。虽不足以祝福全军，但至少能庇佑先遣队的各位。\\n冒险家，先从你开始吧……\\n<nar>奥贝里斯小心地揭开覆在镜上的黑布，\\br将镜面转向冒险家。\\n<npc::0>（这是……）\\n<nar>镜子并未映出人影，而是释放出一道耀眼的光芒，\\br没入了冒险家的体内。\\n片刻后光芒消散，镜面映出冒险家略显惊讶的脸庞。\\n<npc::0>（感觉身体轻快了许多……但仅此而已吗？）\\n<npc::100000319>教团圣物光之镜，能祝福注视它的人并唤醒其潜能。\\n但你似乎只获得了祝福——大概是因为你早已靠自己觉醒了潜能吧。呵呵。\\n<nar>奥贝里斯笑着走过冒险家身旁，\\br开始将镜子依次转向其他人。\\n当众人都接受完毕后，镜面浮现出裂纹，\\br随后化作碎片，仿佛融进了照入帐篷的阳光里。\\n<npc::100000316>这股力量……！\\n<npc::100000340>唔……\\n<npc::100000341>哇，感觉自己年轻了十岁！就像悲鸣洞穴事件时那样精力充沛！好了伙计们，准备好的话就出发吧！\\n<npc::100000321>感谢雷米迪亚大圣堂慷慨献出如此珍贵的圣物，也感谢海伊莉娅公主派出帝国精锐。\\n现在，出发吧。愿诸位为了世界的和平穿越深渊时，常伴祝福。",
}
# Fix the typo in depend_Siroco_Act_03_DL above cleanly
QUEST_PATCHES["depend_Siroco_Act_03_DL"] = QUEST_PATCHES["depend_Siroco_Act_03_DL"].replace(
    "奥贝里斯趁安静沉默的机会，\\br提醒我们收集所有沉默的道具\\n<npc::100000374>转，奥贝里斯，那，是教团的圣物。",
    "片刻前离开帐篷的奥贝里斯，\\br捧着用黑布包裹的物品走了回来。\\n<npc::100000374>奥贝里斯，那是教团的圣物。"
)

# ==============================================================================
# 2. Deterministic phrase-level translator for equipment.uv.str & stackable.uv.str
#    (preserves all %% / %d / \n / <...> tags intact, zero invented facts)
# ==============================================================================

EQ_NAME_EXACT: dict[str, str] = {
    "Bright Grace [活动]": "光明恩典 [活动]",
    "Bright Grace [租赁活动]": "光明恩典 [租赁活动]",
    "Aqua Sideros [租赁活动]": "水之星铁 [租赁活动]",
    "Grim Energy B [女性神枪手]": "暗黑能量 B [女枪手]",
    "Grim Energy B [男性格斗家]": "暗黑能量 B [男格斗]",
    "End of Days coat [活动]": "终焉之日上衣 [活动]",
    "End of Days Pants [活动]": "终焉之日下装 [活动]",
    "Boost Asran Top [活动]": "增幅阿斯兰上衣 [活动]",
    "Boost Asran Bottom [活动]": "增幅阿斯兰下装 [活动]",
    "Boost Asran Shoulder [活动]": "增幅阿斯兰护肩 [活动]",
    "Boost Asran Rod [活动]": "增幅阿斯兰法杖 [活动]",
    "Money Shot Coat [活动]": "黄金一击上衣 [活动]",
    "Money Shot Pants [活动]": "黄金一击下装 [活动]",
    "Money Shot Shoulder [活动]": "黄金一击护肩 [活动]",
    "Money Shot Shoes [活动]": "黄金一击鞋 [活动]",
    "Money Shot Armlet [活动]": "黄金一击手镯 [活动]",
    "Money Shot Revolver [活动]": "黄金一击左轮 [活动]",
    "Terror Firma Pants [活动]": "震颤大地护腿 [活动]",
    "Terror Firma Shoes [活动]": "震颤大地长靴 [活动]",
    "Terror Firma Armlet [活动]": "震颤大地手镯 [活动]",
    "Terror Firma Ring [活动]": "震颤大地戒指 [活动]",
    "Mighty Impact Coat [活动]": "强力冲击上衣 [活动]",
    "Mighty Impact Shoulder [活动]": "强力冲击护肩 [活动]",
    "Mighty Impact Shoes [活动]": "强力冲击长靴 [活动]",
    "Mighty Impact Armlet [活动]": "强力冲击手镯 [活动]",
    "Mighty Impact Ring [活动]": "强力冲击戒指 [活动]",
    "Mighty Impact Scythe [活动]": "强力冲击镰刀 [活动]",
    "Combo Breaker Coat [活动]": "连击破坏者上衣 [活动]",
    "Chained Fury Pants [活动]": "锁链之怒下装 [活动]",
    "Chained Fury Armlet [活动]": "锁链之怒手镯 [活动]",
    "Chained Fury Rosary [活动]": "锁链之怒念珠 [活动]",
    "Soul Savior Shoes [活动]": "灵魂救赎者长靴 [活动]",
    "fencing Master Top [活动]": "剑术大师上衣 [活动]",
    "Helkarium Agitto [活动]": "赫尔卡里姆·阿吉托 [活动]",
    "Hellkarium Harowyn [活动]": "赫尔卡里姆·哈罗温 [活动]",
    "Hellkarium Evloire [活动]": "赫尔卡里姆·艾洛瓦 [活动]",
    "Sword Pride - Wedge Shoes [活动]": "剑之骄傲 - 楔形鞋 [活动]",
    "Trigger Fury [活动]": "扳机狂怒 [活动]",
    "Holy Horrible [活动]": "神圣噩梦 [活动]",
    "Soul Gathering [活动]": "灵魂汇聚 [活动]",
    "Boom & Boom [90 天]": "轰隆隆 [90天]",
    "Flare Devil [90 天]": "炎魔之魂 [90天]",
    "Type : P.J. [网吧]": "P.J.型号 [网吧]",
    "Type : P.J. [决斗场]": "P.J.型号 [决斗场]",
    "CTF - BB": "CTF-BB",
    "CTF - B. B [决斗场]": "CTF-BB [决斗场]",
    "Special E.S [决斗场]": "特别型 E.S [决斗场]",
    "Bomb - Saw [决斗场]": "锯刃炸弹 [决斗场]",
    "SD Soul Keeper Mondegreen [坚韧]": "SD 灵魂守护者蒙德格林 [坚韧]",
    "SD Molech [坚韧]": "SD 莫勒克 [坚韧]",
    "SD Vendetta [技能级]": "SD 温蒂塔 [技能级]",
    "SD Armada [熟练]": "SD 阿玛达 [熟练]",
    "SD Traveler Runa [经销商]": "SD 旅行者露娜 [输出]",
    "SD Traveler Runa [缓冲]": "SD 旅行者露娜 [辅助]",
    "SD Elonse [勇敢]": "SD 埃隆斯 [勇敢]",
    "SD Elonse [坚韧]": "SD 埃隆斯 [坚韧]",
    "SD Alonse Egg [闪耀]": "SD 阿隆斯蛋 [闪耀]",
    "SD Viking [男孩]": "SD 维京 [男]",
    "SD Viking [女角色]": "SD 维京 [女]",
    "SD Yang Ull [华丽]": "SD 扬乌尔 [华丽]",
    "SD Yang Ull [神圣]": "SD 扬乌尔 [神圣]",
    "Dread Phantom [活动]": "恐惧幻影 [活动]",
    "Hyperdimension Neon Hammer [特殊]": "超次元霓虹战锤 [特殊]",
    "Hyperdimension Blade [特殊]": "超次元利刃 [特殊]",
    "Battleroid A-10 [属性]": "战斗机器人 A-10 [属性]",
    "Battleroid A-10 [元素属性]": "战斗机器人 A-10 [属强]",
    "Battleroid A-10 [暴击]": "战斗机器人 A-10 [暴击]",
    "Battleroid B-612 [属性]": "战斗机器人 B-612 [属性]",
    "Battleroid B-612 [元素属性]": "战斗机器人 B-612 [属强]",
    "Battleroid B-612 [暴击]": "战斗机器人 B-612 [暴击]",
}

STK_NAME_EXACT: dict[str, str] = {
    "Commodore Cannonhand Bead [物理攻击力]": "炮手长宝珠 [物理攻击力]",
    "Kaleido Box [活动]": "装备品级调整箱 [活动]",
    "Kaleido Box[活动]": "装备品级调整箱 [活动]",
    "Kaleido Box[26 九月]": "装备品级调整箱 [9月26日]",
    "Kaleido Box[3 十月]": "装备品级调整箱 [10月3日]",
    "Kaleido Box[10 十月]": "装备品级调整箱 [10月10日]",
    "Kaleido Box[17 十月]": "装备品级调整箱 [10月17日]",
    "Challenge Smasher": "挑战粉碎者",
    "[九月] Roxy Bead": "[9月] 洛克希宝珠",
    "Attendance Gift11st July]": "签到礼物 [7月11日]",
    "Neo Premium Plus [7 天]": "魔王契约高级版 [7天]",
    "Neo Premium Plus [1天]": "魔王契约高级版 [1天]",
    "Soul Keeper Mondegreen Bead [活动]": "灵魂守护者蒙德格林宝珠 [活动]",
    "Cloud Wing Alis Bead [活动]": "云翼艾莉丝宝珠 [活动]",
    "Barrier McCrory Bead [活动]": "结界麦克拉里宝珠 [活动]",
    "Pugnator Dorke Bead [活动]": "格斗家多尔克宝珠 [活动]",
    "Emoticon Set Box [活动]": "表情套装礼盒 [活动]",
    "Tog Bead [活动]": "吞噬魔宝珠 [活动]",
    "Number 28[活动]": "28号 [活动]",
    "[奖励]  Cerra & Gift": "[奖励] 塞拉礼盒",
    "Battleroid A-10 [属性]": "战斗机器人 A-10 [属性]",
    "Battleroid A-10 [元素属性]": "战斗机器人 A-10 [属强]",
    "Battleroid A-10 [暴击]": "战斗机器人 A-10 [暴击]",
    "Battleroid B-612 [属性]": "战斗机器人 B-612 [属性]",
    "Battleroid B-612 [元素属性]": "战斗机器人 B-612 [属强]",
    "Battleroid B-612 [暴击]": "战斗机器人 B-612 [暴击]",
}

MONTH_MAP = {"June": "6月", "July": "7月", "Sep": "9月", "Oct": "10月", "Nov": "11月", "Dec": "12月"}

JOB_MAP = {
    "女性神枪手": "女枪手",
    "男性神枪手": "男枪手",
    "女性格斗家": "女格斗",
    "男性格斗家": "男格斗",
    "女性鬼剑士": "女鬼剑",
    "男性鬼剑士": "男鬼剑",
    "女性法师": "女魔法师",
    "Male Slayer": "男鬼剑",
    "Female Slayer": "女鬼剑",
    "Male Fighter": "男格斗",
    "Female Fighter": "女格斗",
    "Male Gunner": "男枪手",
    "Female Gunner": "女枪手",
    "Male Mage": "男魔法师",
    "Female Mage": "女魔法师",
    "Priest": "圣职者",
    "Thief": "暗夜使者",
    "Knight": "守护者",
    "Demonic Lancer": "魔枪士",
    "Dark Knight": "黑暗武士",
}

def translate_hyperdimension_name(v: str) -> str | None:
    if not v.startswith("Hyperdimension "):
        return None
    repl = [
        ("Hyperdimension Mate ", "超次元伴侣 "),
        ("Hyperdimension Portal ", "超次元传送门 "),
        ("Hyperdimension Jacket", "超次元夹克"),
        ("Hyperdimension Strap Cargo Pants", "超次元绑带工装裤"),
        ("Hyperdimension Shoes", "超次元短靴"),
        ("Hyperdimension Body Pierce", "超次元体环"),
        ("[类型A]", "[A型]"), ("[类型 A]", "[A型]"),
        ("[类型B]", "[B型]"), ("[类型 B]", "[B型]"),
        ("[类型C]", "[C型]"), ("[类型 C]", "[C型]"),
        ("[类型D]", "[D型]"), ("[类型 D]", "[D型]"),
        ("[类型E]", "[E型]"), ("[类型 E]", "[E型]"),
    ]
    out = v
    for a, b in repl:
        out = out.replace(a, b)
    return out


def translate_avatar_set_name(v: str) -> str | None:
    set_map = {
        "Wild Safari": "狂野荒原",
        "NINJA": "忍者",
        "Victorian": "维多利亚",
        "Noblesse Oblige": "贵族义务",
        "Dragon Force": "龙之力",
    }
    for en, zh in set_map.items():
        if v.startswith(en + " "):
            rest = v[len(en) + 1:]
            for k, jz in JOB_MAP.items():
                rest = rest.replace(k, jz)
            return f"{zh} {rest}"
    m = re.fullmatch(r"1st ([A-D]) \[(.+)\]", v)
    if m:
        return f"第一期 {m.group(1)}型 [{JOB_MAP.get(m.group(2), m.group(2))}]"
    m = re.fullmatch(r"(\d+)(?:st|nd|rd|th) of June", v)
    if m:
        return f"6月{m.group(1)}日"
    return None


def translate_monster_fragment(v: str) -> str | None:
    m = re.fullmatch(
        r"A (condensed )?(\d+)-[Ss]tar (?:Fragment|piece) obtained from (?:the )?(.+?)s? in (?:the )?(.+?) dungeon\.\\n\\nIncreases the corresponding Piece count \+1 in the Monster Collection\.",
        v,
    )
    if not m:
        return None
    cond = "浓缩的" if m.group(1) else ""
    star = m.group(2)
    mob = m.group(3)
    dgn_map = {
        "Canyon Hills": "科涅恩山",
        "King's Cradle": "王之摇篮",
        "Heblon's Altar": "海伯伦的预言所",
        "Noblesse Code": "贵族机要",
        "Destroyed Castle of the Dead": "寂静城",
        "The Meister's Laboratory": "机械七战神实验室",
    }
    dgn = dgn_map.get(m.group(4), m.group(4))
    return f"在「{dgn}」地下城击败「{mob}」获得的{cond}{star}星碎片。\\n\\n使用后，怪物图鉴中对应碎片数量 +1。"


# Ordered regex/substring glossary for legacy equipment & stackable descriptions.
PHRASE_RULES: list[tuple[str, str]] = [
    # Exact common sentences/blocks first
    ("Cannot be reinforced, amplified, refined, disassembled, gifted, or stored in the Storage.", "无法强化、增幅、锻造、分解、赠送或存入仓库。"),
    ("Cannot be Upgraded, Amplified, Refined, Disassembled, gifted, or stored in the storage.", "无法强化、增幅、锻造、分解、赠送或存入仓库。"),
    ("Cannot be Disassembled or Crafted.", "无法分解或合成。"),
    ("(All these options are canceled when the item is unequipped.)", "（解除装备后效果消失。）"),
    ("(All options canceled when unequipped.)", "（解除装备后效果消失。）"),
    ("(Option canceled when unequipped.)", "（解除装备后效果消失。）"),
    ("(This option is canceled when the item is unequipped.)", "（解除装备后效果消失。）"),
    ("(Max Stacks: 1. Canceled when unequipped.)", "（最多叠加1层，解除装备后效果消失。）"),
    ("Disabled in Fight mode.", "决斗场内无效。"),
    ("Physical/Magical/Independent Atk.", "物理/魔法/独立攻击力"),
    ("Physical/Magical Critical Chances", "物理/魔法暴击率"),
    ("Physical/Magical Critical Chance", "物理/魔法暴击率"),
    ("Physical/Magical Critical", "物理/魔法暴击率"),
    ("Physical/Magical Def.", "物理/魔法防御力"),
    ("Physical/Independent Atk.", "物理/独立攻击力"),
    ("Magical/Independent Atk.s", "魔法/独立攻击力"),
    ("Magical/Independent Atk.", "魔法/独立攻击力"),
    ("Movement/Attack Speeds", "移动/攻击速度"),
    ("Movement/Attack Speed", "移动/攻击速度"),
    ("Attack/Movement Speeds", "攻击/移动速度"),
    ("Attack/Movement Speed", "攻击/移动速度"),
    ("All Abnormal Status Tolerances", "所有异常状态抗性"),
    ("Abnormal Status Tolerances", "异常状态抗性"),
    ("Abnormal Status Tolerance", "异常状态抗性"),
    ("Abnormal status effects", "异常状态效果"),
    ("Abnormal Status effect", "异常状态效果"),
    ("all Elemental Resistances", "所有属性抗性"),
    ("all elemental resistances", "所有属性抗性"),
    ("All Elemental Damage", "所有属性强化"),
    ("Additional Critical Damage", "暴击伤害增加"),
    ("Additional Attack Damage", "攻击伤害增加"),
    ("Additional attack damage", "攻击伤害增加"),
    ("additional Critical attack damage", "额外暴击伤害"),
    ("Equipment Option Control key", "装备属性指令键"),
    ("Equipment Option Control Key", "装备属性指令键"),
    ("Equipment Control key", "装备属性指令键"),
    ("Clear Cube Fragments", "无色小晶块"),
    ("Clear Cube Fragment", "无色小晶块"),
    ("White Cube Fragments", "白色小晶块"),
    ("STR/INT/VIT/SPI", "力量/智力/体力/精神"),
    ("STR/INT/VIT/SPR", "力量/智力/体力/精神"),
    ("Strength/Vitality/Intelligence/Spirit", "力量/体力/智力/精神"),
    ("STR/INT", "力量/智力"),
    ("Physical Def.", "物理防御力"),
    ("Magical Def.", "魔法防御力"),
    ("Casting Speed", "施放速度"),
    ("Movement Speed", "移动速度"),
    ("Attack Speed", "攻击速度"),
    ("Critical Damage", "暴击伤害"),
    ("Critical damage", "暴击伤害"),
    ("Bonus Damage", "附加伤害"),
    ("Skill Atk.", "技能攻击力"),
    ("Skill Damage", "技能攻击力"),
    ("All Atk.", "最终伤害"),
    ("Damage Value", "攻击强化"),
    ("Shadow Resistance", "暗属性抗性"),
    ("Shadow resistance", "暗属性抗性"),
    ("Shadow Damage", "暗属性强化"),
    ("Shadow Elemental Damage", "暗属性附加伤害"),
    ("Fire Resistance", "火属性抗性"),
    ("Fire Damage", "火属性强化"),
    ("Fire Elemental Damage", "火属性附加伤害"),
    ("Water Resistance", "冰属性抗性"),
    ("Water Damage", "冰属性强化"),
    ("Water Elemental Damage", "冰属性附加伤害"),
    ("Light Resistance", "光属性抗性"),
    ("Light Damage", "光属性强化"),
    ("Light Elemental Damage", "光属性附加伤害"),
    ("Physical Critical", "物理暴击率"),
    ("Magical Critical", "魔法暴击率"),
    ("Independent Atk.", "独立攻击力"),
    ("Physical Atk.", "物理攻击力"),
    ("Magical Atk.", "魔法攻击力"),
    ("Super Armor", "霸体状态"),
    ("Hit Rate", "命中率"),
    ("Evasion", "回避率"),
    ("Adventurer Fame", "冒险家名望"),
    ("Max Stacks:", "最多叠加:"),
    ("Cooldown:", "冷却时间:"),
    ("Cooldown ", "冷却时间 "),
    ("Champion/Named monsters", "领主/绿名怪物"),
    ("Boss/Hell monsters", "领主/深渊怪物"),
    ("Named/Boss monster", "绿名/领主怪物"),
    ("Boss monsters", "领主怪物"),
    ("Champion monsters", "绿名怪物"),
    ("party members", "队员"),
    ("party member", "队员"),
    ("incoming damage", "所受伤害"),
    ("Incoming damage", "所受伤害"),
    ("Incoming Damage", "所受伤害"),
    ("upon entering dungeons", "进入地下城时"),
    ("While in dungeons,", "在地下城中，"),
    ("When attacked,", "被攻击时，"),
    ("when attacked", "被攻击时"),
    ("Damage from enemy attacks", "被攻击时"),
    ("random enemies", "随机敌人"),
    ("random enemy", "随机敌人"),
    ("all enemies", "所有敌人"),
    ("nearest enemy", "最近敌人"),
    ("enemies", "敌人"),
    ("enemy", "敌人"),
    ("Attacking", "攻击时"),
    ("Attacks", "攻击时"),
    ("Attack", "攻击"),
    ("Casting", "施放时"),
    ("Skills", "技能"),
    ("skill levels", "技能等级"),
    ("skill level", "技能等级"),
    ("special skills excluded", "特性技能除外"),
    ("Special skills excluded", "特性技能除外"),
    ("Special Skills excluded", "特性技能除外"),
    ("second", "秒"),
    ("seconds", "秒"),
    ("sec.", "秒"),
    ("Strength", "力量"),
    ("Intelligence", "智力"),
    ("Vitality", "体力"),
    ("Spirit", "精神"),
    ("Reinforcement/Amplification/Modification levels", "强化/增幅/改造等级"),
    ("Reinforcement/amplification level", "强化/增幅等级"),
    ("Reinforcement/amplification levels", "强化/增幅等级"),
    ("Reinforcement/Refining/Amplification", "强化/锻造/增幅"),
    ("Bleeding", "出血"),
    ("Burned", "灼伤"),
    ("Burning", "灼伤"),
    ("Burn", "灼伤"),
    ("Poisoning", "中毒"),
    ("Poisons", "中毒"),
    ("Poison", "中毒"),
    ("Cursed", "诅咒"),
    ("Curses", "诅咒"),
    ("Curse", "诅咒"),
    ("Slowed", "减速"),
    ("Slows down", "减速"),
    ("Slowing", "减速"),
    ("Slow", "减速"),
    ("Stunned", "眩晕"),
    ("Stuns", "眩晕"),
    ("Blinded", "失明"),
    ("Blind", "失明"),
    ("Confused", "混乱"),
    ("Confusing", "混乱"),
    ("Petrifies", "石化"),
    ("Petrifying", "石化"),
    ("Freezing", "冰冻"),
    ("Shocks", "感电"),
    ("Shocking", "感电"),
    ("Shock", "感电"),
    ("Electrocute", "感电"),
    ("Abnormal", "异常状态"),
    ("Insignias included", "含勋章"),
    ("Changes your character position to Synergy when equipped.", "装备时将角色定位切换为协同(辅助)职业。"),
    ("Negates dungeons'", "无视地下城的"),
    ("requirement (in Lv. 100 or lower dungeons only).", "要求（仅限Lv.100及以下地下城）。"),
    ("Creates the following effects if you enter a dungeon without party members.", "单人进入地下城时适用以下效果："),
    ("Adds the following effects if you enter a dungeon with 2 or more party members.", "2人及以上组队进入地下城时适用以下效果："),
    ("Creates the following effects if you enter a dungeon with 2 or more party members.", "2人及以上组队进入地下城时适用以下效果："),
    ("Adds the following effects if you enter a dungeon without party members.", "单人进入地下城时适用以下效果："),
    ("Increases ", "提升"),
    ("increases ", "提升"),
    ("Decreases ", "降低"),
    ("decreases ", "降低"),
    ("Reduces ", "降低"),
    ("reduced by ", "降低"),
    ("chance of ", "几率触发 "),
    ("chance to ", "几率触发 "),
    ("creating ", "生成"),
    ("casting ", "施放"),
    ("summoning ", "召唤"),
    ("restores ", "恢复"),
    ("restoring ", "恢复"),
    ("inflicts ", "造成"),
    ("inflicting ", "造成"),
    ("every ", "每"),
    ("within a ", "在"),
    ("within ", "在"),
    (" range", "范围内"),
    (" for ", "，持续"),
    (" if ", "，若"),
    (" and ", "且"),
    (" with ", "并附带"),
    (" or higher ", "及以上"),
    (" or lower ", "及以下"),
    (" or more ", "及以上"),
    (" less than ", "低于"),
    (" of ", ""),
    (" on ", "对"),
    (" up to ", "最多"),
    ("Up to ", "最多"),
    (" per ", "每"),
    (" by ", ""),
    (" at the cost of ", "，消耗"),
    (" at ", "，"),
    ("in a ", "在"),
    ("from ", "来自"),
    ("into ", "变为"),
    ("to ", "至"),
    ("your ", "自身"),
    ("you ", "你"),
    ("its ", "其"),
    ("the ", ""),
    ("The ", ""),
    ("this item ", "此装备"),
    ("This item ", "此装备"),
    ("Option only applied", "仅适用"),
    ("Activates ", "触发"),
    ("Activated ", "触发"),
    ("Endows weapons with ", "赋予武器"),
    ("Endows your weapon with ", "赋予武器"),
    ("when equipped", "装备时"),
    ("When equipped", "装备时"),
    ("Dragon's Authority is activated when you enter a dungeon, applying the following effects.", "进入地下城时发动龙之威严，适用以下效果："),
    ("For parties of 1,", "单人时，"),
    ("thunderbolts", "道落雷"),
    ("thunderbolt-struck", "被落雷命中的"),
    ("Tesseract Boom", "次元爆破"),
    ("randomly selected", "随机选中的"),
    ("regardless of", "无视"),
    ("total", "总"),
    ("Focus:", "集中："),
    ("if HP is below", "HP低于"),
    ("if HP falls below", "HP低于"),
    ("STR/INT", "力量/智力"),
    ("HP", "HP"),
    ("MP", "MP"),
    ("VIT", "体力"),
    ("SPR", "精神"),
    ("INT", "智力"),
    ("STR", "力量"),
]

# Full exact patches for specific remaining equipment & stackable blocks
EQ_FULL_EXACT: dict[str, str] = {
    "remodelText_100051051_0": "[各改造等级属性]\\n力量/智力 +4%%%%",
    "basic_explain_100332212": "通关奥兹玛攻坚战混沌难度2阶段及以上5次获得的荣誉称号。",
    "19_BakalsRaidWeapon_basic": "所有属性抗性每达到24点，所有属性强化 +6",
    "17_BakalsRaidWeapon_detail": "最高属性抗性每达到15%%，技能攻击力 +1%%（最多叠加6层）",
    "19_BakalsRaidWeapon_detail": "所有属性抗性每达到24点，所有属性强化 +6（最多叠加5层）",
    "chn_basic_explain_400300490": "每2,000点最大HP，物理/魔法/独立攻击力 +10\\n\\n施放闪避技能时，物理/魔法/独立攻击力 +200，持续3秒。",
    "chn_basic_explain_400300496": "每2,000点最大HP，物理/魔法/独立攻击力 +14\\n\\n施放闪避技能时，物理/魔法/独立攻击力 +300，持续3秒。",
    "basic_explain_500330294": "最终伤害 +15%%（Lv.100及以上角色减少为 +10%%）",
    "basic_explain_32040": "施放交叉射击时，有50%%几率以高5级的效果发动。",
    "basic_explain_100401126": "[TX-80次元奔跑者]\\n缩短次元奔跑者召唤延迟，并改为发射飞艇导弹。\\n- 召唤持续时间 -30%%\\n- 向正前方550 px内最高阶敌人发射9枚导弹。\\n- 导弹发射速度 +20%%\\n- 导弹攻击力 +127%%",
    "detail_explain_100401126": "[TX-80次元奔跑者]\\n缩短次元奔跑者召唤延迟，并改为发射飞艇导弹。\\n- 召唤持续时间 -30%%\\n- 向正前方550 px内最高阶敌人发射9枚导弹。\\n- 导弹发射速度 +20%%\\n- 导弹攻击力 +127%%",
    "flavor_text_500990535": "[活动]\\n街机传说 Online",
    "flavor_text_500990536": "[活动]\\n街机传说 Online",
    "flavor_text_500990537": "[活动]\\n街机传说 Online",
    "flavor_text_500990538": "[活动]\\n街机传说 Online",
    "flavor_text_500990539": "[活动]\\n街机传说 Online",
    "flavor_text_500990540": "[活动]\\n街机传说 Online",
    "flavor_text_500990541": "[活动]\\n街机传说 Online",
    "basic_explain_100322227": "攻击时，有5%%几率在500 px范围内随机5名敌人处生成冰晶棱镜。",
    "detail_explain_100322227": "攻击时，有5%%几率在500 px范围内随机5名敌人处生成冰晶棱镜。（冷却时间：5秒）",
    "basic_explain_100344431": "攻击时，有5%%几率在500 px范围内随机敌人身上埋下最多5枚持续伤害炸弹。",
    "detail_explain_100344431": "攻击时，有5%%几率在500 px范围内随机敌人身上埋下最多5枚持续伤害炸弹。（冷却时间：5秒）",
    "basic_explain_100300734": "攻击时，有5%%几率在500 px范围内随机敌人处生成最多2道疾风旋涡。",
    "detail_explain_100300734": "攻击时，有5%%几率在500 px范围内随机敌人处生成最多2道疾风旋涡。（冷却时间：5秒）",
    "basic_explain_100312426": "攻击时，有5%%几率在500 px范围内随机敌人处生成最多2枚感电炸弹。",
    "detail_explain_100312426": "攻击时，有5%%几率在500 px范围内随机敌人处生成最多2枚感电炸弹。（冷却时间：5秒）",
    "basic_explain_100322295": "攻击时，有5%%几率在500 px范围内随机敌人周围生成最多2道冰霜之墙。",
    "detail_explain_100322295": "攻击时，有5%%几率在500 px范围内随机敌人周围生成最多2道冰霜之墙。（冷却时间：5秒）",
    "basic_explain_114010117": "攻击时，有5%%几率在500 px范围内随机敌人处生成最多6条罗特斯触须。",
    "basic_explain_114010054": "每5秒使400 px范围内所有敌人中毒4秒。",
    "fullset_detail_explain_100300665": "攻击时，有3%%几率在500 px范围内随机敌人处生成3道火柱。（冷却时间：25秒）",
    "basic_explain_100352841": "4人组队时，对领主怪物伤害 +6%%\\n\\n无法强化、增幅、锻造、分解、赠送或存入仓库。",
    "basic_explain_100344529": "4人组队时，对绿名/领主怪物伤害 +6%%\\n\\n无法强化、增幅、锻造、分解、赠送或存入仓库。",
    "basic_explain_114020087": "装备时，300 px范围内队员火属性抗性 +15。",
    "basic_explain_114020100": "装备时，300 px范围内队员火属性抗性 +15。",
    "basic_explain_100331323": "地下城中每40秒提升物理/魔法暴击率 +3%%，持续20秒。（装备1秒后生效。）",
    "basic_explain_100130004": "降低300 px范围内所有敌人的所有异常状态抗性 -11。",
    "basic_explain_32018": "HP低于30%%时被攻击，力量 +100，持续30秒。",
    "basic_explain_104020162": "HP低于30%%时被攻击，力量 +100，持续30秒。",
    "fullset_basic_explain_10870": "被攻击时，有2%%几率力量 +60，持续20秒。",
    "fullset_basic_explain_10956": "被攻击时，有1%%几率力量 +45，持续20秒。",
    "detail_explain_10914": "攻击时，有5%%几率生成光环，使400 px范围内队员力量 +30，持续20秒。",
    "basic_explain_100320754": "被攻击时，有20%%几率降低500 px范围内所有敌人物理防御力 -10%%，持续10秒。",
    "basic_explain_100320755": "被攻击时，有20%%几率降低500 px范围内所有敌人魔法防御力 -10%%，持续10秒。",
    "detail_explain_100320754": "被攻击时，有20%%几率降低500 px范围内所有敌人物理防御力 -10%%，持续10秒。（冷却时间：10秒）",
    "detail_explain_100320755": "被攻击时，有20%%几率降低500 px范围内所有敌人魔法防御力 -10%%，持续10秒。（冷却时间：10秒）",
    "basic_explain_100322789": "被攻击时，有20%%几率降低500 px范围内所有敌人物理防御力 -10%%，持续10秒。",
    "basic_explain_100322790": "被攻击时，有20%%几率降低500 px范围内所有敌人魔法防御力 -10%%，持续10秒。",
    "detail_explain_100322790": "被攻击时，有20%%几率降低500 px范围内所有敌人魔法防御力 -10%%，持续10秒。（冷却时间：10秒）",
    "basic_explain_100260113": "每5秒标记450 px范围内随机3名敌人。（冷却时间：10秒）\\n被标记的目标物理防御力降低8,000。",
    "basic_explain_100110120": "生成使300 px范围内队员魔法暴击率 +10%%的光环。\\n生成使300 px范围内队员物理暴击率 +10%%的光环。",
    "basic_explain_116010121": "暴击伤害 +38%%\\n\\n提升自身及500 px范围内队员的物理/魔法暴击率 +5%%。",
    "detail_explain_116010121": "暴击伤害 +38%%（多个同类加成仅取最高值。）\\n\\n提升自身及500 px范围内队员的物理/魔法暴击率 +5%%。（最多叠加1层，解除装备后效果消失。）",
    "basic_explain_100320697": "对HP 70%%以上的敌人，暴击伤害 +10%%。\\n\\n对HP 20~70%%的敌人，暴击伤害 +20%%。\\n\\n对HP 20%%以下的敌人，暴击伤害 +30%%。",
    "detail_explain_100320697": "对HP 70%%以上的敌人，暴击伤害 +10%%。\\n\\n对HP 20~70%%的敌人，暴击伤害 +20%%。\\n\\n对HP 20%%以下的敌人，暴击伤害 +30%%。（多个同类暴击伤害加成仅取最高值。）",
    "basic_explain_100290063": "攻击时为500 px范围内队员恢复2%%HP。（冷却时间：5秒）\\n攻击时为自身及500 px范围内队员加速，移动/攻击速度 +10%%，持续10秒。（冷却时间：20秒）\\n（解除装备后效果消失。）",
    "basic_explain_100170009": "攻击时，有3%%几率在300 px范围内随机敌人处生成最多2道火柱。",
    "basic_explain_100270009": "攻击时，有3%%几率在300 px范围内随机敌人处生成最多2道火柱。",
    "detail_explain_100170009": "攻击时，有3%%几率在300 px范围内随机敌人处生成最多2道火柱。（冷却时间：5秒）",
    "detail_explain_100270009": "攻击时，有3%%几率在300 px范围内随机敌人处生成最多2道火柱。（冷却时间：5秒）",
    "basic_explain_100070009": "火属性强化达到100及以上时，物理/魔法/独立攻击力 +8%%\\n\\n攻击时，有3%%几率在300 px范围内随机敌人处生成最多3道火柱。",
    "basic_explain_100120009": "火属性强化达到100及以上时，物理/魔法/独立攻击力 +8%%\\n\\n攻击时，有3%%几率在300 px范围内随机敌人处生成最多3道火柱。",
    "detail_explain_100070009": "火属性强化达到100及以上时，物理/魔法/独立攻击力 +8%%\\n\\n攻击时，有3%%几率在300 px范围内随机敌人处生成最多3道火柱。（冷却时间：5秒）",
    "detail_explain_100120009": "火属性强化达到100及以上时，物理/魔法/独立攻击力 +8%%\\n\\n攻击时，有3%%几率在300 px范围内随机敌人处生成最多3道火柱。（冷却时间：5秒）",
    "basic_explain_100220009": "装备时赋予武器火属性。\\n\\n攻击时，有3%%几率在300 px范围内随机敌人处生成最多2道火柱。",
    "detail_explain_100220009": "装备时赋予武器火属性。\\n\\n攻击时，有3%%几率在300 px范围内随机敌人处生成最多2道火柱。（冷却时间：5秒）",
    "basic_explain_116010116": "攻击时附加8%%冰属性伤害。\\n\\n攻击时，有5%%几率对500 px范围内随机最多5名敌人施放水柱。",
    "basic_explain_116010189": "攻击时附加8%%冰属性伤害。\\n\\n攻击时，有5%%几率对500 px范围内随机最多5名敌人施放水柱。",
    "basic_explain_108000457": "施放时，有20%%几率对500 px范围内随机敌人施放最多5道朱雀火焰。\\n\\n「启示：圣歌」技能攻击力 +10%%",
    "detail_explain_108000457": "施放时，有20%%几率对500 px范围内随机敌人施放最多5道朱雀火焰。（冷却时间：5秒）\\n\\n「启示：圣歌」技能攻击力 +10%%",
    "basic_explain_108000609": "施放技能时，有20%%几率对500 px范围内随机敌人施放最多5道朱雀火焰。\\n\\n「启示：圣歌」技能攻击力额外 +10%%",
    "detail_explain_108000609": "施放技能时，有20%%几率对500 px范围内随机敌人施放最多5道朱雀火焰。（冷却时间：5秒）\\n\\n「启示：圣歌」技能攻击力额外 +10%%",
    "basic_explain_116020151": "最终伤害 +38%%\\n物理/魔法/独立攻击力 +23%%\\n\\n攻击时，有5%%几率对500 px范围内随机敌人施放最多5道天界之路。",
    "detail_explain_116020151": "最终伤害 +38%%\\n物理/魔法/独立攻击力 +23%%\\n\\n攻击时，有5%%几率对500 px范围内随机敌人施放最多5道天界之路。（冷却时间：5秒）",
    "basic_explain_101000574": "攻击伤害增加 +4%%\\n攻击时，有5%%几率对500 px范围内随机3名敌人施放血色风暴。\\n\\n对出血敌人暴击伤害 +20%%",
    "basic_explain_101000873": "攻击伤害增加 +4%%\\n\\n攻击时，有5%%几率对500 px范围内随机3名敌人施放血色风暴。\\n\\n对出血敌人暴击伤害 +20%%",
    "basic_explain_100344526": "攻击时，有5%%几率对500 px范围内随机敌人生成最多5枚砖块炸弹。\\n\\n对异次元裂缝敌人附加伤害 +5%%\\n\\n在异次元裂缝内攻击/移动速度 +5%%",
    "detail_explain_100344526": "攻击时，有5%%几率对500 px范围内随机敌人生成最多5枚砖块炸弹。（冷却时间：5秒）\\n\\n对异次元裂缝敌人附加伤害 +5%%\\n\\n在异次元裂缝内攻击/移动速度 +5%%",
    "basic_explain_100350050": "施放「拔刀斩·流星」时，有50%%几率以高4级的效果发动。\\n施放「破军升龙击」/「雷光拔刀」时，有50%%几率以高4级的效果发动。",
    "basic_explain_100350084": "施放「寒冰珠」时，有50%%几率以高4级的效果发动。\\n施放「冰霜领域」时，有50%%几率以高4级的效果发动。",
    "basic_explain_109010024": "施放「末日风暴」时，有50%%几率以高5级的效果发动。\\n施放「飓风」时，有50%%几率以高5级的效果发动。\\n \\n无法分解或合成。",
    "detail_explain_100341610": "强化「末日风暴」：有50%%几率以高3级或5级的效果发动。\\n强化「暗影囚杀」：有50%%几率以高3级或5级的效果发动。",
    "basic_explain_100060029": "攻击时消耗3个无色小晶块，使300 px范围内所有敌人HP减少2%%。",
    "detail_explain_100060029": "攻击时消耗3个无色小晶块，使300 px范围内所有敌人HP减少2%%。（目标Lv.91及以上几率降低，Lv.90及以下几率提高；对绿名怪物效果为1/3，对领主/深渊怪物为1/6；冷却时间：4秒）",
    "basic_explain_100060809": "攻击时消耗3个无色小晶块，使300 px范围内所有敌人HP减少5%%。",
    "basic_explain_106010123": "\\n瞬移后获得霸体状态，持续1.5秒\\n移动施法速度 +20%%\\n \\n每60秒所有异常状态抗性 +30（持续30秒）、获得霸体状态、攻击伤害 +20%%",
    "detail_explain_106010123": "\\n瞬移后获得霸体状态，持续1.5秒。\\n移动施法速度 +20%%\\n \\n每60秒所有异常状态抗性 +30（持续30秒）、获得霸体状态、攻击伤害 +20%%。（冷却时间：10秒）\\n \\n*多个伤害增加词条不叠加，仅取最高值（暴击伤害除外）。",
    "basic_explain_108030462": "攻击时附加25%%暗属性伤害。\\n\\n暗属性强化达到120及以上时，魔法攻击力 +16%%\\n\\n攻击时减少1%%MP；MP低于50%%时攻击减少1%%HP。",
    "basic_explain_100300333": "每2,000点物理防御力，体力 +10。\\n每2,000点魔法防御力，精神 +10。\\n\\nHP在10%%及以上时，对攻击者反弹1,000%%伤害。\\n\\n每多1名队员，圣愈之风/不动如山/圣歌/爱的急救范围 +10%%。",
    "basic_explain_100301222": "每2,000点物理防御力，体力 +10。\\n每2,000点魔法防御力，精神 +10。\\n\\nHP在10%%及以上时，反弹1,000%%所受伤害。\\n\\n每多1名队员，圣愈之风/不动如山/圣歌/爱的急救范围 +10%%。",
    "basic_explain_100390343": "技能攻击力 +27%%\\n\\n对HP 30%%及以上的敌人附加伤害 +5%%\\n对HP低于30%%的敌人附加伤害 +6%%\\n\\n攻击HP低于70%%的敌人时，攻击速度 +3%%、施放速度 +4.5%%，持续10秒。\\n\\n血管破裂触发所需攻击次数 -80%%\\n[堕落世界之悲伤/疯狂宿主之终焉装备效果] 对HP 70%%及以上敌人攻击伤害增加 +2%%",
    "detail_explain_100390343": "技能攻击力 +27%%\\n\\n对HP 30%%及以上的敌人附加伤害 +5%%\\n对HP低于30%%的敌人附加伤害 +6%%\\n\\n攻击HP低于70%%的敌人时，攻击速度 +3%%、施放速度 +4.5%%，持续10秒。（最多叠加1层）\\n\\n血管破裂触发所需攻击次数 -80%%\\n[堕落世界之悲伤/疯狂宿主之终焉装备效果] 对HP 70%%及以上敌人攻击伤害增加 +2%%",
    "basic_explain_114010079": "附加伤害 +12%%\\n \\n裂地重击终结攻击力 +20%%，无色小晶块消耗 +2\\n冲击猛击增益持续时间 +10秒\\n \\n装备后每10秒消耗2个无色小晶块。",
    "basic_explain_114010083": "被攻击时有50%%几率失明20秒。\\n\\n额外失明视野缩减 -50%%、命中率 -10%%\\n\\n失明状态下技能攻击力 +20%%\\n\\n装备时降低500 px范围内所有敌人25点暗属性抗性。",
    "detail_explain_114010083": "被攻击时有50%%几率失明20秒。\\n失明时视野降低80%%、命中率降低10%%。（目标Lv.92及以上几率降低，Lv.91及以下提高。）\\n\\n额外失明视野缩减 -50%%、命中率 -10%%（适用至Lv.91）\\n\\n失明状态下技能攻击力 +20%%\\n\\n装备时降低500 px范围内所有敌人25点暗属性抗性。",
    "basic_explain_101000199": "Lv.20~50技能等级 +2（特性技能除外）\\n\\n附加伤害 +27%%\\n\\n施放头脑风暴时生成光环，在其增益持续期间使150 px范围内队员智力 +120、独立攻击力 +75。（最多叠加1层，解除装备后效果消失。）",
    "basic_explain_31433": "施放RX-78追击者、EZ-8自爆者、空战机械：风暴时，有50%%几率技能等级 +5（不超过技能上限）\\nRX-78追击者爆炸范围 +20%%",
    "basic_explain_33056": "施放时有3%%几率物理防御力 +600，持续60秒。\\n使用魔法护盾时有10%%几率智力 +75，持续60秒。",
    "detail_explain_33079": "攻击时有5%%几率消耗50点MP召唤1只Lv.50亚德炎攻击敌人，持续100秒。（同时最多存在1只召唤兽，受重伤会提前消失。）",
    "detail_explain_35101": "施放时有5%%几率生成光环，7秒内每秒对300 px范围内敌人造成3,000点伤害。\\n施放时有5%%几率给予队员攻击速度 +8%%、移动速度 +8%%增益，持续30秒。\\n引雷阵冷却时间 -2秒。",
    "detail_explain_35354": "魔法攻击时有2%%几率附加444点伤害。\\n魔法攻击时有2%%几率使敌人出血，10秒内每0.5秒造成45点攻击力伤害。",
    "fullset_detail_explain_11345": "每隔10秒使500 px范围内所有敌人减速5秒。（目标Lv.66及以上几率降低，Lv.65及以下提高，装备10秒后激活。）\\n对减速敌人伤害 +40%%",
    "basic_explain_540046": "光剑与太刀精通达到Lv.7及以上时，幻影剑舞基础斩击次数 +2、总斩击次数 +4，攻击力 -2%%。",
    "basic_explain_120077": "光剑与太刀精通达到Lv.7及以上时，幻影剑舞基础斩击次数 +1、总斩击次数 +2。",
    "basic_explain_120220": "光剑与太刀精通达到Lv.7及以上时，幻影剑舞基础斩击次数 +1、总斩击次数 +2。",
    "basic_explain_33707": "降低300 px范围内野兽类敌人物理/魔法防御力 -1,200。\\n施放时有5%%几率召唤黑塔克/吞噬者/卢克库。",
    "detail_explain_33707": "降低300 px范围内野兽类敌人物理/魔法防御力 -1,200。\\n施放时有5%%几率召唤黑塔克/吞噬者/卢克库，持续60秒。（同时最多存在1只召唤兽，受重伤会提前消失。）",
    "detail_explain_29760": "攻击时有1%%几率使敌人出血5秒，每0.5秒造成150点攻击力伤害。（目标Lv.73及以上几率降低，Lv.72及以下提高。）",
    "detail_explain_30055": "攻击时有2%%几率使敌人出血4秒，每0.5秒造成150点攻击力伤害。（目标Lv.73及以上几率降低，Lv.72及以下提高。）",
    "detail_explain_106000021": "流星落冷却时间 -2秒、最大蓄力时间 -50%%。\\n寸拳命中时灼伤敌人，4秒内每0.5秒造成1,000点攻击力伤害，不向周围扩散。（目标Lv.76及以上几率降低，Lv.75及以下提高。）\\n攻击速度 +4%%",
    "fullset_detail_explain_100060006": "暴击伤害 +30%%\\n攻击时有20%%几率对敌人施放6,000攻击力的赤色雷霆。（冷却时间：3秒）\\n赤色雷霆命中时使敌人出血，1秒内每0.5秒造成4,000攻击力的额外伤害。（目标Lv.76及以上几率降低，Lv.75及以下提高。）",
    "detail_explain_108030071": "热情查克拉会消耗1个无色小晶块施放追忆之幕。\\n追忆之幕灼伤敌人，5秒内每0.5秒造成15点攻击力额外伤害。\\n对灼伤敌人伤害 +10%%。\\n无法强化、增幅、锻造、分解、赠送或存入仓库。",
    "detail_explain_10142": "单次损失10%%及以上最大HP时石化500 px范围内所有敌人。（目标Lv.66及以上几率降低，Lv.65及以下提高。决斗场内无效。）",
    "detail_explain_100050278": "单次损失10%%及以上最大HP时石化500 px范围内所有敌人。（目标Lv.79及以上几率降低，Lv.78及以下提高。决斗场内无效。）",
    "detail_explain_100310818": "每隔50秒召唤蚁群，持续20秒。（同时最多存在1只召唤兽，受重伤会提前消失。装备10秒后激活。）",
    "detail_explain_100310536": "每隔20秒赋予武器光属性，持续15秒。光属性攻击使300 px范围内所有敌人感电，造成350攻击力额外伤害并在每次触发时降低光属性抗性 -10。（装备10秒后激活。）",
    "detail_explain_100350698": "500 px范围内每有1名异常状态敌人，力量/智力 +8、物理/魔法暴击率 +1%%、移动/攻击速度 +1%%、施放速度 +1.5%%、物理/魔法攻击力 +4（最多叠加10层）",
    "basic_explain_100350698": "500 px范围内每有1名异常状态敌人，力量/智力 +8、物理/魔法暴击率 +1%%、移动/攻击速度 +1%%、施放速度 +1.5%%、物理/魔法攻击力 +4（最多叠加10层）",
    "basic_explain_100350111": "HP在20%%及以下时，受到攻击恢复15%%HP，且攻击时有2%%几率提升1%%治疗效果，持续20秒。\\n \\n降低300 px范围内敌人力量/智力 -50，并提升自身力量/智力 +50。",
    "detail_explain_100350111": "HP在20%%及以下时，受到攻击恢复15%%HP，且攻击时有2%%几率提升1%%治疗效果，持续20秒。（冷却时间：20秒）\\n \\n降低300 px范围内敌人力量/智力 -50，并提升自身力量/智力 +50。",
    "detail_explain_100340350": "攻击时有2%%几率减速目标，移动/攻击速度 -15%%，持续7秒。（目标Lv.91及以上几率降低，Lv.90及以下提高。）\\n每30秒强化自身：力量/智力/体力/精神 +20、移动/攻击速度 +1.5%%、施放速度 +2%%、物理/魔法暴击率 +1%%，持续90秒。（装备0.5秒后激活，卸下取消，最多叠加3层。）",
    "detail_explain_106030137": "施放时有15%%几率获得1秒霸体状态。（冷却时间：10秒）\\n施放时有5%%几率灼伤500 px范围内所有敌人，5秒内每0.5秒造成950攻击力额外伤害。（目标Lv.91及以上几率降低，Lv.90及以下提高；冷却时间：15秒）\\n300 px范围内每有1名灼伤敌人，施放速度 +2%%（最高 +16%%）。",
    "detail_explain_100310541": "攻击时有3%%几率在周围生成剧毒迷雾。\\n剧毒迷雾使敌人中毒，4秒内每0.5秒造成4,000攻击力伤害。（目标Lv.84及以上几率降低，Lv.83及以下提高；冷却时间：10秒）",
    "detail_explain_100341602": "所受暴击伤害 -20%%\\nHP低于50%%时，攻击/移动速度 +5%%、施放速度 +7%%。（最多叠加1层）\\nHP低于20%%时触发心之守护，30秒内恢复10%%HP并在5秒内物理/魔法防御力 +2,000。（冷却时间：200秒）",
    "detail_explain_100100138": "HP低于80%%时，施放速度 +3%%、移动速度 +1%%、魔法暴击率 +4%%。\\n之后HP每再减少5%%，上述加成额外 +2%%（最高施放速度 +30%%、移动速度 +15%%、魔法暴击率 +15%%）。\\nHP低于30%%时，每3秒对300 px范围内所有敌人引发火焰爆炸。（装备3秒后激活。）",
    "detail_explain_100312584": "每强化/增幅1级，物理/魔法暴击率 +1%%（最高 +10%%）\\n强化/增幅达到11级时力量/智力 +30，此后每级额外 +30（最高 +150）。\\n攻击时有3%%几率使敌人出血，4秒内每0.5秒造成1,200攻击力额外伤害。（目标Lv.91及以上几率降低，Lv.90及以下提高。）",
    "detail_explain_100300890": "每强化/增幅1级，施放速度 +1.5%%（最高 +15%%）\\n强化/增幅达到11级时力量/智力 +30，此后每级额外 +30（最高 +150）。\\n攻击时有3%%几率使敌人中毒，5秒内每0.5秒造成1,200攻击力额外伤害。（目标Lv.91及以上几率降低，Lv.90及以下提高。）",
    "detail_explain_106020367": "施放技能时有30%%几率智力 +180，持续30秒。（最多叠加1层，冷却时间：15秒）\\n施放技能时有20%%几率魔法暴击率 +10%%，持续30秒。（最多叠加1层，冷却时间：15秒）\\n施放技能时有10%%几率魔法攻击力 +12%%，持续30秒。（冷却时间：30秒）\\n（解除装备后效果消失。）\\n\\n狂热宠物额外技能攻击力 +6%%",
    "detail_explain_106010325": "每10秒诅咒500 px范围内最近敌人，使其力量/智力/体力/精神 -50。（目标Lv.85及以上几率降低，Lv.84及以下提高。装备1秒后激活。）\\n攻击受诅咒敌人时有20%%几率使力量/智力 +20，持续10秒。（最多叠加5层）\\n受诅咒敌人所受伤害 +7%%",
    "detail_explain_100170449": "受到暗属性伤害时暗属性抗性 +5，持续30秒。（最多叠加5层）\\n每5点暗属性抗性使暗属性强化 +3（最高 +30）\\n被攻击时有30%%几率无效化本次伤害。（冷却时间：20秒）",
    "basic_explain_100312202": "对300 px范围内敌人施加冰冻光环。\\n生成使300 px范围内所有敌人冰属性抗性 -20的光环。",
    "detail_explain_100312202": "对300 px范围内敌人施加冰冻光环。（光环持续超过5秒时，100%%几率冰冻敌人3秒；目标Lv.91及以上效果增强，Lv.90及以下减弱。）\\n \\n生成使300 px范围内所有敌人冰属性抗性 -20的光环。",
    "basic_explain_100312931": "攻击时有5%%几率使敌人混乱3秒。\\n \\n施放时有20%%几率使500 px范围内所有敌人混乱3秒。\\n\\n500 px范围内每有1名混乱敌人，攻击速度 +1%%、施放速度 +2%%（最多叠加10层）。",
    "basic_explain_101040146": "攻击时附加10%%光属性伤害。",
    "detail_explain_101040146": "攻击时附加10%%光属性伤害。\\n\\n按下装备属性指令键消耗2个白色小晶块发动雷电效果，持续60秒。（最多叠加1层）\\n- 攻击时有5%%几率对500 px范围内随机敌人降下最多5道雷电。（冷却时间：5秒）\\n- 施放技能时有10%%几率对400 px范围内所有敌人降下雷电。（冷却时间：15秒）\\n- 被攻击时在周围触发雷暴。（冷却时间：30秒）",
    "basic_explain_106010134": "降低200 px范围内所有敌人物理/魔法防御力 -3,000。\\n攻击时有3%%几率使敌人出血3秒。\\n \\n对出血敌人伤害 +10%%。",
    "basic_explain_102020368": "生成使500 px范围内所有敌人异常状态抗性 -25的光环。\\n \\n攻击时有2%%几率使敌人出血、中毒、减速或石化。\\n \\n对异常状态敌人伤害 +15%%。",
    "basic_explain_102020594": "生成使500 px范围内所有敌人异常状态抗性 -25的光环。\\n\\n攻击时有2%%几率使敌人出血、中毒、减速或石化。\\n\\n对异常状态敌人伤害 +15%%。",
    "basic_explain_100320620": "攻击异常状态敌人时有50%%几率对450 px范围内随机敌人施加异常状态，持续3秒。\\n \\n生成使250 px范围内所有敌人异常状态抗性 -20的光环。",
    "basic_explain_100322810": "攻击异常状态敌人时有50%%几率对450 px范围内随机敌人施加异常状态，持续3秒。\\n\\n生成使250 px范围内所有敌人异常状态抗性 -20的光环。",
    "basic_explain_116020111": "生成使500 px范围内所有敌人所有属性抗性 -10、异常状态抗性 -10的光环。\\n\\n攻击时有50%%几率使敌人中毒5秒。\\n\\n附加伤害 +10%%",
    "basic_explain_116020193": "生成使500 px范围内所有敌人所有属性抗性 -10、异常状态抗性 -10的光环。\\n\\n攻击时有50%%几率使敌人中毒5秒。\\n\\n附加伤害 +10%%",
    "detail_explain_108010353": "施放时有20%%几率触发警卫队长库尔吉夫的EMP。\\nEMP命中时使敌人眩晕2秒并感电3秒（每次命中附加2点攻击力伤害）。\\n400 px范围内每有1名眩晕敌人，魔法暴击率 +3%%、智力 +40（最多叠加5层）。",
    "detail_explain_108010600": "施放时有20%%几率触发警卫队长库尔吉夫的EMP。\\nEMP命中时使敌人眩晕2秒并感电3秒（每次命中附加2点攻击力伤害）。\\n400 px范围内每有1名眩晕敌人，魔法暴击率 +3%%、智力 +40（最多叠加5层）。",
    "detail_explain_104010578": "攻击伤害增加 +41%%\\n技能攻击力 +12%%\\n\\n攻击时有3%%几率生成RX-78追击者。（冷却时间：30秒）\\n\\n被攻击时有3%%几率生成RX-78追击者。（冷却时间：30秒）\\n500 px范围内存在RX-78追击者时，施放速度 +8%%，持续30秒。（最多叠加1层）",
    "basic_explain_108000104": "攻击时有5%%几率诅咒目标10秒。\\n\\n按下装备属性指令键消耗10%%HP，每秒诅咒500 px范围内所有敌人10秒。\\n\\n生成使500 px范围内所有敌人诅咒抗性 -30的光环。\\n\\n附加伤害 +35%%\\n\\n「启示：圣歌」技能攻击力 +10%%",
    "detail_explain_108000104": "攻击时有5%%几率诅咒目标10秒。\\n\\n按下装备属性指令键消耗10%%HP，每秒诅咒500 px范围内所有敌人10秒。（冷却时间：5秒）\\n\\n生成使500 px范围内所有敌人诅咒抗性 -30的光环。\\n\\n附加伤害 +35%%\\n\\n「启示：圣歌」技能攻击力 +10%%\\n\\n（诅咒降低力量/体力/智力/精神 -100；目标Lv.92及以上几率降低，Lv.91及以下提高。）",
    "detail_explain_102010568": "施放「压制抓投」期间获得卡尔巴里的铁血意志增益。（解除装备后效果消失。）\\n- 物理/独立攻击力 +10%%\\n- 攻击时有3%%几率对500 px范围内随机敌人发射最多3道核能重拳冲击波。（冷却时间：3秒）\\n\\n附加伤害 +10%%",
    "detail_explain_102010691": "施放「压制抓投」期间获得卡尔巴里的铁血意志增益。（解除装备后效果消失。）\\n- 物理/独立攻击力 +10%%\\n- 攻击时有3%%几率对500 px范围内随机敌人发射最多3道核能重拳冲击波。（冷却时间：3秒）\\n\\n附加伤害 +10%%",
    "detail_explain_109010446": "\\n按下装备属性指令键对随机敌人施放3道利刃风暴，并获得音速爆发增益100秒。（最多叠加1层，冷却时间：20秒）\\n- 攻击时有5%%几率对500 px范围内随机敌人生成最多5道利刃风暴。（冷却时间：5秒）\\n- 暴击伤害增加 +32%%\\n- 攻击伤害增加 +26%%\\n\\n飓风移动速度 +30%%\\n\\n（解除装备后效果消失。）",
    "detail_explain_109010452": "\\n按下装备属性指令键对随机敌人施放3道利刃风暴，并获得音速爆发增益100秒。（最多叠加1层，冷却时间：20秒）\\n- 攻击时有5%%几率对500 px范围内随机敌人生成最多5道利刃风暴。（冷却时间：5秒）\\n- 暴击伤害增加 +32%%\\n- 攻击伤害增加 +26%%\\n\\n飓风移动速度 +30%%\\n\\n（解除装备后效果消失。）",
    "detail_explain_509010025": "攻击速度 +5%%\\n\\n按下装备属性指令键对随机敌人施放3道利刃风暴，并获得音速爆发增益100秒。（最多叠加1层，冷却时间：20秒）\\n- 攻击时有5%%几率对500 px范围内随机敌人生成最多5道利刃风暴。（冷却时间：5秒）\\n- 暴击伤害增加 +32%%\\n- 攻击伤害增加 +26%%\\n\\n飓风移动速度 +30%%\\n\\n（解除装备后效果消失。）",
    "detail_explain_509010026": "攻击速度 +5%%\\n\\n按下装备属性指令键对随机敌人施放3道利刃风暴，并获得音速爆发增益100秒。（最多叠加1层，冷却时间：20秒）\\n- 攻击时有5%%几率对500 px范围内随机敌人生成最多5道利刃风暴。（冷却时间：5秒）\\n- 暴击伤害增加 +32%%\\n- 攻击伤害增加 +26%%\\n\\n飓风移动速度 +30%%\\n\\n（解除装备后效果消失。）",
    "detail_explain_509010027": "攻击速度 +5%%\\n\\n按下装备属性指令键对随机敌人施放3道利刃风暴，并获得音速爆发增益100秒。（最多叠加1层，冷却时间：20秒）\\n- 攻击时有5%%几率对500 px范围内随机敌人生成最多5道利刃风暴。（冷却时间：5秒）\\n- 暴击伤害增加 +32%%\\n- 攻击伤害增加 +26%%\\n\\n飓风移动速度 +30%%\\n\\n（解除装备后效果消失。）",
    "basic_explain_114020110": "生成使500 px范围内队员攻击/移动速度 +5%%、施放速度 +8%%的光环。\\n生成使500 px范围内队员物理/魔法/独立攻击力 +110的光环。\\n攻击时有2%%几率对随机队员施放Lv.10圣光守护。",
    "detail_explain_114020110": "生成使500 px范围内队员攻击/移动速度 +5%%、施放速度 +8%%的光环。\\n生成使500 px范围内队员物理/魔法/独立攻击力 +110的光环。\\n攻击时有2%%几率对随机队员施放Lv.10圣光守护。（冷却时间：30秒）",
    "basic_explain_114020197": "生成使500 px范围内队员攻击/移动速度 +5%%、施放速度 +8%%的光环。\\n生成使500 px范围内队员物理/魔法/独立攻击力 +110的光环。\\n攻击时有2%%几率对随机队员施放Lv.10圣光守护。",
    "detail_explain_114020197": "生成使500 px范围内队员攻击/移动速度 +5%%、施放速度 +8%%的光环。\\n生成使500 px范围内队员物理/魔法/独立攻击力 +110的光环。\\n攻击时有2%%几率对随机队员施放Lv.10圣光守护。（冷却时间：30秒）",
    "fullset_basic_explain_100310811": "被攻击时有20%%几率消耗1个污浊之血，降低全屏所有敌人防御力 -10%%，持续10秒。（冷却时间：60秒）\\n生成使500 px范围内所有敌人异常状态抗性 -10的光环。",
    "fullset_basic_explain_100341616": "攻击时有3%%几率降低目标周围150 px范围内所有敌人防御力 -10%%，持续5秒。（冷却时间：20秒）\\nHP低于50%%时，每20秒使350 px范围内所有敌人减少10%%HP。（对绿名效果为1/3，对领主/深渊效果为1/6。）\\n每10秒HP -2%%。",
    "fullset_detail_explain_100341616": "攻击时有3%%几率降低目标周围150 px范围内所有敌人防御力 -10%%，持续5秒。（冷却时间：20秒）\\nHP低于50%%时，每20秒使350 px范围内所有敌人减少10%%HP。（对绿名效果为1/3，对领主/深渊效果为1/6。）\\n每10秒HP -2%%。（装备10秒后激活。）",
    "fullset_basic_explain_100050202": "攻击时有20%%几率附加10,000点伤害。\\n攻击时有30%%几率附加50%%伤害。\\n攻击时有3%%几率降低敌人防御力 -20%%。\\n每3,000点魔法防御力，魔法/独立攻击力 +2%%（最高 +20%%）。",
    "fullset_basic_explain_100050204": "500 px范围内存在敌人时，所有属性强化 +50。\\n400 px范围内存在敌人时，智力 +400。\\n300 px范围内存在敌人时，技能攻击力 +18%%。\\n300 px范围内存在敌人时，施放技能获得2秒霸体状态。（冷却时间：2秒）\\n生成降低300 px范围内敌人魔法防御力 -20%%的光环。",
    "fullset_detail_explain_100090074": "技能MP消耗 +15%%\\n\\n附加伤害 +35%%\\n\\nLv.50~75技能等级 +2（特性技能除外）\\nLv.85技能等级 +1（特性技能除外）\\n\\n每10秒随机重置1个剩余冷却时间在30秒以内的技能。\\n\\n施放技能时有50%%几率攻击/移动速度 +10%%、施放速度 +15%%，持续100秒。（最多叠加3层）\\n\\n基础精通技能攻击力 +20%%\\n\\n100连击时获得15秒霸体状态。（冷却时间：20秒）\\n\\n（解除装备后效果消失。）\\n（怪物与本装备等级差超过35级时，冷却重置效果无效。）",
    "detail_explain_100320614": "攻击时有3%%几率召唤3只幽灵。（冷却时间：20秒）\\n幽灵攻击敌人并施加出血/减速/中毒/诅咒/失明，持续5秒。\\n- 出血/中毒：5秒内每0.5秒造成800攻击力伤害。\\n- 减速：移动/攻击速度 -20%%，持续5秒。\\n- 诅咒：力量/体力/智力/精神 -22，持续5秒。\\n- 失明：视野 -90%%、命中率 -20%%，持续5秒。\\n（目标Lv.84及以上几率降低，Lv.83及以下提高。）\\n \\n被攻击时，使敌人所有属性抗性 -10，持续10秒。",
}

STK_FULL_EXACT: dict[str, str] = {
    "explain_901": "使用后，10天内可在拍卖行同时上架最多30件物品，期间也可寄售可交易商城道具（装扮、宠物、消耗品）。\\n（购买后立即生效。）",
    "explain_10087933": "开启后获得副职业改版新增道具。\\n \\n将于2013年7月5日00:00删除。",
    "explain_10093452": "使用后，24小时内可额外进入遗忘之地1次。",
    "explain_10155197": "开启后，可从异界2期套装项链、戒指、鞋中任选3件。",
    "explain_10155382": "暗精灵遗迹产出的异界2期礼盒。开启后可任选1件异界2期套装项链或戒指。",
    "explain_10155383": "暗精灵遗迹产出的异界3期礼盒。开启后可任选1件异界3期套装项链或戒指。",
    "explain_10158858": "无视当前等级，将所选装备直接强化至+12。\\n可用于成长圣物武器及11周年商店出售的Lv.80圣物武器。",
    "explain_10158859": "无视当前等级，将所选装备直接锻造至+6。\\n可用于成长圣物武器及11周年商店出售的Lv.80圣物武器。",
    "explain_10158963": "蕴含加工乌友果的胶囊。\\n\\n使用后大幅提升角色等级。\\n\\n最高可升至Lv.86（0%%经验）。\\n\\n仅限在赛丽亚旅馆内使用。",
    "explain_10164648": "内含守护者凤凰神器武器。\\n开启后获得60天期限武器。\\n可通过二次觉醒活动获得1张凤凰武器永久化券，请谨慎使用。",
    "flavor_text_10163133": "每使用20次效力降低10%%，最高降低50%%。",
    "explain_10302280": "内含魔枪士凤凰神器武器。\\n开启后获得60天期限武器。\\n可通过二次觉醒活动获得1张凤凰武器永久化券，请谨慎使用。",
    "explain_10302663": "可从5种黄色华丽徽章（施放速度、硬直、HP恢复、攻击速度、MP恢复）中任选4个同类徽章。",
    "explain_10302664": "可从5种蓝色华丽徽章（命中率、移动速度、物理防御力、跳跃力、魔法防御力）中任选4个同类徽章。",
    "explain_10302665": "可从5种绿色华丽徽章（物理暴击、最大HP、魔法暴击、最大MP、回避率）中任选4个同类徽章。",
    "explain_10302666": "可从5种红色华丽徽章（力量、智力、体力、精神或全属性）中任选4个同类徽章。",
    "explain_10304853": "开启后获得透明稀有装扮套装礼盒。\\n\\n（礼盒为账号绑定，开出的装扮无法交易，将于2018年5月17日06:00删除。）",
    "explain_10305335": "可从2种2013盛夏光环装扮中任选1个。（不可分解或交易。）",
    "explain_10305354": "可从4种2016夏日庆典光环装扮中任选1个。（不可分解或交易。）",
    "explain_10307600": "可从2种2013盛夏光环装扮中任选1个。（不可分解或交易。）",
    "explain_10307618": "可从4种2016夏日庆典光环装扮中任选1个。（不可分解或交易。）",
    "explain_10306811": "变身为超时空漩涡怪物“魔界无人机”，5分钟内城镇移动速度 +10%%并略微提升强化成功率。仅限城镇使用。",
    "explain_10306815": "变身为超时空漩涡怪物“薛定谔（黑）”，5分钟内城镇移动速度 +10%%并略微提升强化成功率。仅限城镇使用。",
    "explain_2600020": "使用后20分钟内阵亡时以1/3最大HP复活。\\n返回城镇后效果取消，冷却时间继续计算。\\n\\n在永恒大陆频道中冷却重置效果无效。",
    "explain_10312396": "开启后获得达人/霸王契约礼包（7天）×1、冒险家信物×1、世界祝福宝珠礼盒×5及称号变更券×1。",
    "explain_10316374": "开启后随机获得1张+10~+12增幅券（成功率30%%~90%%）。",
    "explain_10316698": "可自选职业获得赛丽亚的礼物Lv.+1称号宝珠（账号绑定，可为对应称号随机附加Lv.15~70技能+1级）。",
    "explain_10316822": "开启后获得使徒金色徽章礼盒（红/黄/绿/蓝），账号绑定且仅限镶嵌于不可交易装扮。",
    "explain_10318040": "可按职业自选1套「阿拉德皇家学园回归礼包」。",
    "explain_10318050": "使用后，「流放者山脉」活动每周通关1次任务进度 +1。",
    "explain_10320420": "开启后随机获得2件商城道具、2021辛丑牛年相册礼盒、强化券或不可交易透明稀有装扮（确认购买后获赠250积分）。",
    "explain_10320421": "开启后随机获得2件商城道具、2021辛丑牛年相册礼盒、强化券或不可交易透明稀有装扮（确认购买后获赠250积分）。",
    "explain_10321047": "使用后，「我的漫游学园：达到Lv.17」任务完成进度 +1。",
    "explain_10321048": "使用后，「我的漫游学园：一次觉醒」任务完成进度 +1。",
    "explain_10322778": "开启后获得「奇幻木偶剧团 Ver.P」永久不可交易称号（可通过阿拉德通行证第3季Lv.40奖励升级）。",
    "explain_10323305": "开启后获得「奇幻木偶剧团 Ver.P」永久不可交易称号（可通过阿拉德通行证第3季Lv.40奖励升级）。",
    "explain_10323993": "可从3种16周年蛋糕变身装扮中任选1个（使用不消耗，不可交易）。",
    "explain_10325196": "开启后获得阿拉德通行证第5季纪念称号与特别表情“够了！”。",
    "explain_10331996": "可自选类型获得3颗首饰宝珠：\\n- [M] 输出首饰宝珠：所有属性强化 +23\\n- [M] 辅助首饰宝珠：所有属性 +45",
    "explain_50001563": "可从Neople赠送的6种礼物中任选1件。",
    "explain_50021177": "每天可生成1块深渊派对邀请石用于进入深渊模式。",
    "explain_50022569": "女圣职者专属特别礼包。",
    "explain_50003023": "内含6种特别首饰的礼盒。",
    "dfo101": "[活动]\\nDFO 101 百科",
    "flavor_text_SmashPumpkin": "[活动]\\n粉碎南瓜",
    "flavor_text_Whac": "[活动]\\n敲地鼠？",
    "explain_50031280": "可获得15本活动故事书中的1本。",
    "explain_50005977": "内含升级券（Lv.75~79）与二次觉醒完成券。",
    "explain_50006029": "签订成长契约后，任务道具掉率、任务经验、击杀经验与通关经验均提升20%%，攻击时有4%%几率附加500点伤害。右键点击应用于本服全部角色。",
    "explain_50004139": "签订成长契约后，任务道具掉率、任务经验、击杀经验与通关经验均提升20%%，攻击时有4%%几率附加500点伤害。（购买后直接应用于本服全部角色。）",
    "explain_50009076": "签订成长契约后，任务道具掉率、任务经验、击杀经验与通关经验均提升20%%，攻击时有4%%几率附加500点伤害。（购买后直接应用于本服全部角色。）",
    "explain_50006035": "在「丹锦大富翁」中踏入丹锦领地时自动抵消1次惩罚。（需放在背包中生效。）",
    "explain_gldf_xmas_titlechange": "将称号随机变更为2018圣诞3款称号之一（需10个无色小晶块）。",
    "explain_50070130": "内含宠物更名卡。使用后可为宠物更名1次（输入“Nameless”可恢复默认名称）。",
    "explain_50051612": "内含宠物更名卡。使用后可为宠物更名1次（输入“Nameless”可恢复默认名称）。",
    "explain_590700582": "可自选获得1把不可交易的二次觉醒武器装扮。",
    "explain_50070437": "收集羊拐骨参与活动，每4个可获得1次游玩机会（推荐地下城掉落）。",
    "explain_50070565": "收集羊拐骨参与活动，每4个可获得1次游玩机会（推荐地下城掉落）。",
    "explain_50070686": "随机变身为SD二次觉醒宠物5分钟，期间城镇移动速度 +10%%（仅限城镇使用）。",
    "explain_590701716": "内含高级装扮克隆礼盒与第6期黄金装扮合成器（可将8件普通装扮合成为不可交易的第6期稀有装扮）。",
    "explain_gldf_hofs1_look": "内含时尚殿堂第1季优胜装扮8件套。",
    "explain_590006022": "内含Lv.100~109可用的110级黄金经验胶囊、110级超级任务完成券与复活币礼盒（5个）。",
    "explain_10321158": "可选择日/月款获得9件不可交易天界骑士隐藏装扮与1把隐藏武器装扮。",
    "explain_10321159": "可选择日/月款获得9件不可交易天界骑士隐藏装扮与1把隐藏武器装扮。",
    "explain_10321718": "按职业自选获得5颗武器/防具附魔宝珠（账号绑定）：物理/魔法/独立攻击力、智力、体力/精神。",
    "explain_10315403": "按职业自选获得1颗海盗大冒险称号宝珠（可随机附加Lv.15~70技能+1~2级）。",
    "explain_10315404": "按职业自选获得1颗海盗大冒险称号宝珠（可随机附加Lv.15~70技能+1~2级）。",
    "explain_10315405": "按职业自选获得10颗海盗大冒险称号宝珠（可随机附加Lv.15~70技能+1~2级）。",
    "explain_10315406": "按职业自选获得10颗海盗大冒险称号宝珠（可随机附加Lv.15~70技能+1~2级）。",
    "explain_10315407": "按职业自选获得30颗海盗大冒险称号宝珠（可随机附加Lv.15~70技能+1~2级）。",
    "explain_10315408": "按职业自选获得30颗海盗大冒险称号宝珠（可随机附加Lv.15~70技能+1~2级）。",
    "explain_50052679": "按转职自选获得10颗神之启示特别称号宝珠（可随机附加Lv.15~70技能+1~2级）。",
    "explain_50052680": "按转职自选获得10颗神之启示特别称号宝珠（可随机附加Lv.15~70技能+1~2级）。",
    "explain_50052790": "按职业自选获得1颗神之启示白金称号宝珠（Lv.+2）。",
}


def apply_phrase_rules(text: str) -> str:
    out = text
    for src, dst in PHRASE_RULES:
        out = out.replace(src, dst)
    return out


def build_dynamic_patches(orig_tables: dict[str, dict[str, str]]) -> dict[str, dict[str, str]]:
    patches: dict[str, dict[str, str]] = {
        "string/newrandomoption.uv.str": dict(NEWRANDOMOPTION_PATCHES),
        "string/skill.uv.str": dict(SKILL_PATCHES),
        "string/quest.uv.str": dict(QUEST_PATCHES),
        "string/npc.uv.str": dict(NPC_PATCHES),
        "string/ui.uv.str": dict(UI_PATCHES),
        "string/etc.uv.str": dict(ETC_PATCHES),
        "string/event.uv.str": dict(EVENT_PATCHES),
        "string/creature.uv.str": dict(CREATURE_PATCHES),
        "string/dnf.uv.str": dict(DNF_PATCHES),
        "string/equipment.uv.str": {},
        "string/stackable.uv.str": {},
    }

    # Equipment
    eq_tbl = orig_tables["string/equipment.uv.str"]
    eq_p = patches["string/equipment.uv.str"]
    for k, v in eq_tbl.items():
        if k in EQ_FULL_EXACT:
            eq_p[k] = EQ_FULL_EXACT[k]
            continue
        if k.startswith("remodelText_") and "[每个修改级别的选项]" in v:
            eq_p[k] = v.replace("[每个修改级别的选项]", "[各改造等级属性]").replace("STR/INT", "力量/智力")
            continue
        if v in EQ_NAME_EXACT:
            eq_p[k] = EQ_NAME_EXACT[v]
            continue
        hd = translate_hyperdimension_name(v)
        if hd:
            eq_p[k] = hd
            continue
        if v == "[活动]\\nArcade Legend Online":
            eq_p[k] = "[活动]\\n街机传说 Online"
            continue
        if k.startswith(("parameter_basic_explain_", "parameter_detail_explain_")) and not re.search(r"[\u4e00-\u9fff]", v):
            eq_p[k] = apply_phrase_rules(v)
            continue
        if k.startswith(("MachineRevolution_Eclair_", "ispins_Nagor_", "ispins_Nemaug_")) and not re.search(r"[\u4e00-\u9fff]", v):
            eq_p[k] = apply_phrase_rules(v)
            continue

    # Stackable
    stk_tbl = orig_tables["string/stackable.uv.str"]
    stk_p = patches["string/stackable.uv.str"]
    for k, v in stk_tbl.items():
        if k in STK_FULL_EXACT:
            stk_p[k] = STK_FULL_EXACT[k]
            continue
        if v in STK_NAME_EXACT:
            stk_p[k] = STK_NAME_EXACT[v]
            continue
        av = translate_avatar_set_name(v)
        if av:
            stk_p[k] = av
            continue
        mf = translate_monster_fragment(v)
        if mf:
            stk_p[k] = mf
            continue
        if v == "[活动]\\nAltimate Power Leveling 2.0！":
            stk_p[k] = "[活动]\\n极限升级 2.0！"
            continue
        if v == "[活动]\\nArcade Legend Online":
            stk_p[k] = "[活动]\\n街机传说 Online"
            continue
        if k.startswith("explain_103155") and "The Apostles VR Online" in v:
            m = re.search(r"ranked ([\d\w]+ to [\d\w]+) for The Apostles VR Online in Week (\d)", v)
            if m:
                color = "彩虹" if "Rainbow" in v else ("金色" if "Golden" in v else "紫色")
                stk_p[k] = f"「使徒VR在线」第{m.group(2)}周第{m.group(1)}名奖励礼盒。\\n可自选{color}齿轮装扮礼盒或延长券。"
            continue
        if k.startswith("explain_500025") and "The Awakened Ones titles" in v:
            for en_j, zh_j in JOB_MAP.items():
                if f"[{en_j}]" in v:
                    stk_p[k] = f"为「觉醒之人」称号随机附魔[{zh_j}]Lv.1~70技能 +1~2级。"
                    break
            continue
        if k.startswith("explain_500213") or k.startswith("explain_500214"):
            for en_j, zh_j in JOB_MAP.items():
                if f"[{en_j}]" in v:
                    cnt = "10颗" if v.startswith("Contains 10 ") else "1颗"
                    stk_p[k] = f"内含{cnt}沉睡仙境称号宝珠[{zh_j}]，可为对应称号随机附魔Lv.1~70技能 +1~2级。"
                    break
            continue

    # Filter only keys that actually exist in original table and differ
    final: dict[str, dict[str, str]] = {}
    for entry, mp in patches.items():
        tbl = orig_tables[entry]
        cleaned = {k: nv for k, nv in mp.items() if k in tbl and tbl[k] != nv}
        if cleaned:
            final[entry] = cleaned
    return final


def extract_tables(inner_pvf: Path, entries: list[str], out_dir: Path) -> tuple[dict[str, dict[str, str]], dict[str, bytes]]:
    env = dict(os.environ)
    env["GOPATH"] = str(ROOT / "tools" / "gopath")
    env["GOCACHE"] = str(ROOT / "tools" / "gocache")
    go = str(ROOT / "tools" / "go" / "bin" / "go.exe")
    res = subprocess.run(
        [go, "run", "./cmd/pvfinspect", "-source", str(inner_pvf), "-files", ",".join(entries), "-output", str(out_dir)],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors="replace", timeout=300,
    )
    if res.returncode != 0:
        raise RuntimeError("pvfinspect failed: " + (res.stderr or res.stdout)[-600:])
    exports = json.loads((out_dir / "exports.json").read_text(encoding="utf-8-sig"))
    tables: dict[str, dict[str, str]] = {}
    raws: dict[str, bytes] = {}
    for row in exports:
        ap = row["entry"]["archive_path"]
        raw = (out_dir / row["raw_file"]).read_bytes()
        raws[ap] = raw
        tables[ap] = parse_uv_str(raw)
    return tables, raws


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--dry-run", action="store_true")
    args = parser.parse_args()

    client_dir = core.pre.client_exe().parent
    live_pvf = client_dir / "Script.pvf"
    if not args.dry_run and core.client_up():
        raise RuntimeError("DFO.exe is running; close it before patching Script.pvf")

    before_sha = core.digest(live_pvf)
    inner_source = lr.ensure_inner_pvf(live_pvf, lr.pvf_fingerprint(live_pvf))

    target_entries = [
        "string/newrandomoption.uv.str",
        "string/skill.uv.str",
        "string/quest.uv.str",
        "string/npc.uv.str",
        "string/ui.uv.str",
        "string/etc.uv.str",
        "string/event.uv.str",
        "string/creature.uv.str",
        "string/dnf.uv.str",
        "string/equipment.uv.str",
        "string/stackable.uv.str",
    ]

    STAGE_DIR.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=STAGE_DIR, prefix=".l10n-") as tmpdir:
        tmp = Path(tmpdir)
        ext_dir = tmp / "orig"
        ext_dir.mkdir()
        orig_tables, _ = extract_tables(inner_source, target_entries, ext_dir)
        orig_counts = {k: len(v) for k, v in orig_tables.items()}

        patches = build_dynamic_patches(orig_tables)
        summary = {k: len(v) for k, v in patches.items()}
        total = sum(summary.values())

        if args.dry_run or total == 0:
            print(json.dumps({
                "status": "dry_run" if args.dry_run else "already_localized",
                "before_sha256": before_sha,
                "total_keys_to_patch": total,
                "per_table": summary,
            }, ensure_ascii=False, indent=2))
            return

        # Sanity check placeholders haven't been dropped for critical tables
        ph_re = re.compile(r"(#\+%d#|%%|%d|<decimal\d>|<quorum>|<npc::\d+>)")
        for tbl_name in ("string/newrandomoption.uv.str", "string/skill.uv.str", "string/quest.uv.str"):
            for k, nv in patches.get(tbl_name, {}).items():
                ov = orig_tables[tbl_name][k]
                o_ph = sorted(ph_re.findall(ov))
                n_ph = sorted(ph_re.findall(nv))
                if o_ph != n_ph:
                    raise ValueError(f"Placeholder mismatch in {tbl_name}::{k}: orig={o_ph} vs new={n_ph}")

        layers = []
        for idx, (entry_path, mp) in enumerate(patches.items()):
            ov = tmp / f"{idx:02d}-{Path(entry_path).name}"
            ov.write_text(render_uv_str_overlay(mp), encoding="utf-8")
            layers.append({
                "path": entry_path,
                "source": str(ov),
                "mod_id": "us100-full-l10n",
                "priority": idx,
            })

        plan_file = tmp / "plan.json"
        plan_file.write_text(json.dumps({"layers": layers}, ensure_ascii=False), encoding="utf-8")
        merged_inner = tmp / "merged.inner.pvf"

        merger = _ensure_merger_binary()
        env = dict(os.environ)
        env["GOGC"] = "10"
        res = subprocess.run(
            [str(merger), "-source", str(inner_source), "-plan", str(plan_file), "-output", str(merged_inner)],
            cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors="replace",
            creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0), timeout=600,
        )
        if res.returncode != 0:
            raise RuntimeError("pvfmerge failed: " + (res.stderr or res.stdout)[-800:])
        merge_report = json.loads((res.stdout or "{}").strip().splitlines()[-1])

        # Strict post-merge read-back verification
        ver_dir = tmp / "verify"
        ver_dir.mkdir()
        ver_tables, ver_raws = extract_tables(merged_inner, list(patches.keys()), ver_dir)
        for entry_path, mp in patches.items():
            raw = ver_raws[entry_path]
            if not raw.endswith(b"\x00\x00\x00\x00") or "\x00" in raw[:-4].decode("utf-16-le"):
                raise RuntimeError(f"Bad UTF-16LE NUL terminator in {entry_path}")
            v_kv = ver_tables[entry_path]
            if len(v_kv) < orig_counts[entry_path]:
                raise RuntimeError(f"Key count shrunk in {entry_path}: {len(v_kv)} < {orig_counts[entry_path]}")
            for k, expected in mp.items():
                if v_kv.get(k) != expected:
                    raise RuntimeError(f"Verify mismatch {entry_path}::{k}: got={v_kv.get(k)!r}, want={expected!r}")

        staged_pvf = STAGE_DIR / "Script.pvf"
        after_sha = rewrap_inner_to_client_pvf(merged_inner, staged_pvf, client_dir)

        # Backup live Script.pvf once
        BACKUP_DIR.mkdir(parents=True, exist_ok=True)
        bak_pvf = BACKUP_DIR / "Script.pvf"
        if not bak_pvf.exists():
            core.file_copy(live_pvf, bak_pvf)
            BACKUP_MANIFEST.write_text(json.dumps({
                "source": str(live_pvf),
                "backup": str(bak_pvf),
                "original_sha256": before_sha,
            }, ensure_ascii=False, indent=2), encoding="utf-8")

        core.file_copy(staged_pvf, live_pvf)
        assert core.digest(live_pvf) == after_sha, "Script.pvf SHA-256 mismatch after install"
        staged_pvf.unlink(missing_ok=True)

        print(json.dumps({
            "status": "installed",
            "before_sha256": before_sha,
            "after_sha256": after_sha,
            "total_keys_patched": total,
            "per_table": summary,
            "merge_report": merge_report,
            "backup": str(bak_pvf),
        }, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
