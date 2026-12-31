"""Visual Server Activity Center (活动中心) for the Lv.100 Wisdom's Guide launcher."""
from __future__ import annotations

import datetime
from typing import Dict, List

from PySide6.QtCore import QDate, Qt, QTimer
from PySide6.QtWidgets import (
    QCheckBox,
    QComboBox,
    QDateEdit,
    QDoubleSpinBox,
    QFrame,
    QGridLayout,
    QHBoxLayout,
    QHeaderView,
    QLabel,
    QLineEdit,
    QMessageBox,
    QPushButton,
    QScrollArea,
    QSpinBox,
    QTableWidget,
    QTableWidgetItem,
    QTabWidget,
    QVBoxLayout,
    QWidget,
)

import core


EXTRA_ACTIVITY_CARDS = (
    {
        'key': 'daily_checkin',
        'policy_field': 'daily_checkin_enabled',
        'title': '每日签到 / 蜜蜂在线福利',
        'desc': '按日防重复领取：金币 +100,000 · 商城积分 +15 · 炉岩核 ×20',
        'per_day': True,
        'reward_gold': 100000,
        'reward_mileage': 15,
        'reward_items': [{'template': 10327281, 'amount': 20}],
        'reward_contracts': [],
        'reward_contract_days': 0,
    },
    {
        'key': 'seria_welcome',
        'policy_field': 'seria_welcome_enabled',
        'title': '赛丽亚的欢迎活动 (seriawelcome.etc)',
        'desc': '欢迎药剂 (10301306) + 欢迎装备礼盒 (10313708) + 成长/霸王/达人契约 7 天',
        'per_day': False,
        'reward_gold': 200000,
        'reward_mileage': 20,
        'reward_items': [{'template': 10301306, 'amount': 5}, {'template': 10313708, 'amount': 1}],
        'reward_contracts': [22, 27, 79],
        'reward_contract_days': 7,
    },
    {
        'key': 'returnee_care',
        'policy_field': 'returnee_care_enabled',
        'title': '回归勇士关怀活动 (returneecare.etc)',
        'desc': '金币 +500,000 · 协调结晶体 ×30 · 积分 +30 · Neo 尊享 Plus 15 天',
        'per_day': False,
        'reward_gold': 500000,
        'reward_mileage': 30,
        'reward_items': [{'template': 10327282, 'amount': 30}],
        'reward_contracts': [118],
        'reward_contract_days': 15,
    },
    {
        'key': 'otp_security',
        'policy_field': 'otp_security_enabled',
        'title': '安全认证 (OTP) 奖励 (securityreward.etc)',
        'desc': 'OTP 专属奖励道具 (50080959) + 商城积分 +20',
        'per_day': False,
        'reward_gold': 0,
        'reward_mileage': 20,
        'reward_items': [{'template': 50080959, 'amount': 1}],
        'reward_contracts': [],
        'reward_contract_days': 0,
    },
    {
        'key': 'wisdom_sprint_pack',
        'policy_field': None,
        'title': '100级智慧的引导冲刺补给（按日）',
        'desc': '炉岩核 ×60 · 协调结晶体 ×40 · 金币 +300,000 · 积分 +10（每日一次）',
        'per_day': True,
        'reward_gold': 300000,
        'reward_mileage': 10,
        'reward_items': [{'template': 10327281, 'amount': 60}, {'template': 10327282, 'amount': 40}],
        'reward_contracts': [],
        'reward_contract_days': 0,
    },
)

TABLE_STYLE = """
QTableWidget {
    background-color: rgba(14, 12, 26, 0.64);
    color: #f4efe6;
    gridline-color: rgba(228, 188, 86, 0.16);
    border: 1px solid rgba(228, 188, 86, 0.30);
    border-radius: 10px;
    selection-background-color: rgba(235, 192, 76, 0.30);
    selection-color: #ffffff;
}
QHeaderView::section {
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 rgba(40, 32, 62, 0.88), stop:1 rgba(22, 18, 36, 0.90));
    color: #ffe285;
    border: none;
    border-bottom: 1px solid rgba(235, 192, 86, 0.42);
    padding: 7px 8px;
    font-weight: bold;
    font-size: 12px;
}
"""


def _current_weekly_cycle_key(reset_weekday: int = 2, today: datetime.date | None = None) -> str:
    """Return reset-day-anchored week key matching Go events.Policy.WeeklyCycleKey (0=Sun..2=Tue..6=Sat)."""
    d = today or datetime.date.today()
    go_wd = (d.weekday() + 1) % 7  # Python Mon=0..Sun=6 -> Go Sun=0..Sat=6
    rw = max(0, min(6, int(reset_weekday)))
    diff = (go_wd - rw + 7) % 7
    anchor = d - datetime.timedelta(days=diff)
    return f'week-{anchor.isoformat()}'


def _scroll_container(widget: QWidget) -> QScrollArea:
    sc = QScrollArea()
    sc.setWidgetResizable(True)
    sc.setFrameShape(QFrame.NoFrame)
    sc.viewport().setObjectName('ActivityScrollViewport')
    sc.setStyleSheet(
        'QScrollArea{background:transparent;border:none;}'
        'QWidget#ActivityScrollViewport{background:transparent;}'
    )
    widget.setObjectName('ActivityScrollBody')
    widget.setStyleSheet('QWidget#ActivityScrollBody{background:transparent;}')
    sc.setWidget(widget)
    return sc


def _make_card(title: str, subtitle: str = '') -> tuple[QFrame, QVBoxLayout]:
    card = QFrame()
    card.setObjectName('PanelCard')
    lay = QVBoxLayout(card)
    lay.setContentsMargins(16, 13, 16, 13)
    lay.setSpacing(8)
    hdr = QLabel(title)
    hdr.setStyleSheet('font-size:14px;font-weight:bold;color:#ffe285;border:none;background:transparent;')
    lay.addWidget(hdr)
    if subtitle:
        sub = QLabel(subtitle)
        sub.setWordWrap(True)
        sub.setStyleSheet('font-size:11px;color:#b8ad99;border:none;background:transparent;')
        lay.addWidget(sub)
    return card, lay


def _make_badge(title: str, value: str, color: str = '#ffe285') -> tuple[QFrame, QLabel]:
    box = QFrame()
    box.setObjectName('PanelCard')
    lay = QVBoxLayout(box)
    lay.setContentsMargins(12, 8, 12, 8)
    lay.setSpacing(2)
    t = QLabel(title)
    t.setStyleSheet('font-size:11px;color:#b8ad99;border:none;background:transparent;')
    v = QLabel(value)
    v.setStyleSheet(f'font-size:15px;font-weight:bold;color:{color};border:none;background:transparent;')
    lay.addWidget(t)
    lay.addWidget(v)
    return box, v


class ActivityCenterPage(QWidget):
    """Unified launcher console for live server events, Mileage shop, contracts, and operational activities."""

    def __init__(self, host):
        super().__init__(host)
        self.host = host
        self._roles: List[tuple[int, str]] = []
        self._policy: dict = core.default_events_policy(active=False)
        self._policy_exists: bool = False
        self._last_job_id: str = ''
        self._poll_attempts: int = 0
        self._poll_timer = QTimer(self)
        self._poll_timer.setInterval(500)
        self._poll_timer.timeout.connect(self._poll_receipt)
        self._contract_labels: Dict[int, QLabel] = {}
        self._extra_chks: Dict[str, QCheckBox] = {}
        self._claim_status_lbls: Dict[str, QLabel] = {}

        self._build_ui()
        self._load_policy_into_ui()
        self.refresh_state()

    def _build_ui(self):
        root = QVBoxLayout(self)
        root.setContentsMargins(20, 16, 20, 14)
        root.setSpacing(10)

        # Header row
        top = QHBoxLayout()
        title_box = QVBoxLayout()
        title_box.setSpacing(2)
        t = QLabel('服务器活动中心')
        t.setObjectName('TitleLabel')
        sub = QLabel('全服倍率、疲劳、原生深渊派对、每日/周常挑战、商城积分与运营福利均可随时热开关，无需重启服务端')
        sub.setObjectName('SubLabel')
        title_box.addWidget(t)
        title_box.addWidget(sub)
        top.addLayout(title_box, 1)

        role_lbl = QLabel('当前角色:')
        role_lbl.setStyleSheet('color:#d8caa8;font-size:12px;')
        self.role_combo = QComboBox()
        self.role_combo.setMinimumWidth(180)
        self.role_combo.currentIndexChanged.connect(lambda *_: self.refresh_state())
        refresh_btn = QPushButton('🔄 刷新状态')
        refresh_btn.setObjectName('DarkBtn')
        refresh_btn.clicked.connect(self.activate)
        top.addWidget(role_lbl)
        top.addWidget(self.role_combo)
        top.addWidget(refresh_btn)
        root.addLayout(top)

        # Summary KPI badges
        kpi_row = QHBoxLayout()
        kpi_row.setSpacing(10)
        b1, self.badge_events_state = _make_badge('活动配置状态', '原版默认（未开启）', '#cbd5e1')
        b2, self.badge_mileage = _make_badge('账号商城积分 (Mileage)', '0', '#60a5fa')
        b3, self.badge_daily = _make_badge('今日挑战 (击杀 / 通关)', '0 / 0', '#4ade80')
        b4, self.badge_weekly = _make_badge('本周周常 / 累计深渊', '0/6 · 0次', '#f59e0b')
        for b in (b1, b2, b3, b4):
            kpi_row.addWidget(b, 1)
        root.addLayout(kpi_row)

        # Tabs
        self.tabs = QTabWidget()
        self.tabs.addTab(self._build_rates_fatigue_tab(), '🔥 倍率与疲劳活动')
        self.tabs.addTab(self._build_protocol_events_tab(), '⚔️ 深渊 / 挑战 / 周常')
        self.tabs.addTab(self._build_mileage_tab(), '💎 积分商城 (Mileage)')
        self.tabs.addTab(self._build_extra_activities_tab(), '🎁 运营福利 & 契约特权')
        self.tabs.addTab(self._build_battle_pass_tab(), '🎫 通行证管理')
        root.addWidget(self.tabs, 1)

        # Bottom action bar
        bar = QHBoxLayout()
        bar.setSpacing(8)
        self.save_btn = QPushButton('💾 保存并热生效到服务端')
        self.save_btn.setObjectName('GoldBtn')
        self.save_btn.clicked.connect(self.save_policy)

        self.preset_all_btn = QPushButton('⚡ 一键推荐全开 (2x+燃烧+深渊+周常)')
        self.preset_all_btn.setObjectName('DarkBtn')
        self.preset_all_btn.clicked.connect(self.apply_recommended_preset)

        self.reset_off_btn = QPushButton('⏹ 全部关闭恢复原版')
        self.reset_off_btn.setObjectName('DarkBtn')
        self.reset_off_btn.clicked.connect(self.reset_to_vanilla)

        self.result_lbl = QLabel('提示：修改活动开关后点击「保存并热生效」立即写入 events.json 并通知在线网关。')
        self.result_lbl.setStyleSheet('color:#d4c7ac;font-size:12px;')
        self.result_lbl.setWordWrap(True)

        bar.addWidget(self.save_btn)
        bar.addWidget(self.preset_all_btn)
        bar.addWidget(self.reset_off_btn)
        bar.addWidget(self.result_lbl, 1)
        root.addLayout(bar)

    # ---------------- Tab 1: Rates, Fatigue & Quick Global Drop ----------------
    def _build_rates_fatigue_tab(self) -> QWidget:
        inner = QWidget()
        lay = QVBoxLayout(inner)
        lay.setContentsMargins(12, 12, 12, 12)
        lay.setSpacing(12)

        # Card 1: EXP / Drop / Gold / Card multipliers
        c1, l1 = _make_card('全服经验 / 掉落 / 翻牌倍率活动', '杀怪与通关经验、怪物基础掉率、金币与通关翻牌金币实时生效')
        g1 = QGridLayout()
        g1.setHorizontalSpacing(14)
        g1.setVerticalSpacing(8)

        self.exp_chk = QCheckBox('开启全服经验倍率活动')
        self.exp_spin = QDoubleSpinBox()
        self.exp_spin.setRange(1.0, 10.0)
        self.exp_spin.setSingleStep(0.5)
        self.exp_spin.setSuffix(' 倍')

        self.drop_chk = QCheckBox('开启全服掉落与金币倍率活动')
        self.drop_spin = QDoubleSpinBox()
        self.drop_spin.setRange(1.0, 10.0)
        self.drop_spin.setSingleStep(0.5)
        self.drop_spin.setSuffix(' 倍掉率')
        self.gold_spin = QDoubleSpinBox()
        self.gold_spin.setRange(1.0, 10.0)
        self.gold_spin.setSingleStep(0.5)
        self.gold_spin.setSuffix(' 倍金币')

        self.card_chk = QCheckBox('开启通关黄金翻牌福利倍率')
        self.card_spin = QDoubleSpinBox()
        self.card_spin.setRange(1.0, 5.0)
        self.card_spin.setSingleStep(0.5)
        self.card_spin.setSuffix(' 倍翻牌金币')

        g1.addWidget(self.exp_chk, 0, 0)
        g1.addWidget(QLabel('经验倍率:'), 0, 1)
        g1.addWidget(self.exp_spin, 0, 2)
        g1.addWidget(self.drop_chk, 1, 0)
        g1.addWidget(QLabel('基础掉率 / 金币:'), 1, 1)
        dg_row = QHBoxLayout()
        dg_row.addWidget(self.drop_spin)
        dg_row.addWidget(self.gold_spin)
        g1.addLayout(dg_row, 1, 2)
        g1.addWidget(self.card_chk, 2, 0)
        g1.addWidget(QLabel('翻牌金币倍率:'), 2, 1)
        g1.addWidget(self.card_spin, 2, 2)
        l1.addLayout(g1)
        lay.addWidget(c1)

        # Card 2: Fatigue events + PC Bang
        c2, l2 = _make_card('疲劳值与燃烧活动', '周末双倍疲劳、燃烧疲劳阶段经验（30/60/100/156 → +20%/+50%/+75%/+100%）、无限疲劳及网吧特权')
        g2 = QGridLayout()
        g2.setHorizontalSpacing(14)
        g2.setVerticalSpacing(8)

        self.weekend_fp_chk = QCheckBox('周末双倍疲劳活动（周六/周日基础疲劳翻倍 156 → 312）')
        self.burning_fp_chk = QCheckBox('燃烧疲劳阶段经验加成（随当日消耗疲劳自动叠加最高 +100% EXP）')
        self.zero_fp_chk = QCheckBox('无限疲劳活动（进图零消耗，0 疲劳也可正常刷图）')
        self.pcbang_chk = QCheckBox('PC Bang 网吧特权活动（全服额外 +20% 经验 & 每日 +30 疲劳上限）')

        self.bonus_fp_spin = QSpinBox()
        self.bonus_fp_spin.setRange(0, 500)
        self.bonus_fp_spin.setSingleStep(20)
        self.bonus_fp_spin.setSuffix(' 点每日额外疲劳')

        g2.addWidget(self.weekend_fp_chk, 0, 0, 1, 2)
        g2.addWidget(self.burning_fp_chk, 1, 0, 1, 2)
        g2.addWidget(self.zero_fp_chk, 2, 0, 1, 2)
        g2.addWidget(self.pcbang_chk, 3, 0, 1, 2)
        g2.addWidget(QLabel('每日额外疲劳上限:'), 4, 0)
        g2.addWidget(self.bonus_fp_spin, 4, 1)
        l2.addLayout(g2)
        lay.addWidget(c2)

        # Card 3: Quick global_drop.json master switch
        c3, l3 = _make_card('全局装备掉落 & 100级智慧的引导（史诗/神话深渊）快捷开关', '直接联动「全局掉落设置」页的 runtime/launcher-gm/global_drop.json')
        gd_row = QHBoxLayout()
        self.gd_status_lbl = QLabel('当前状态：未启用')
        self.gd_status_lbl.setStyleSheet('color:#ffd700;font-weight:bold;border:none;background:transparent;')
        btn_gd_on = QPushButton('⚡ 一键开启默认全局掉落 + 智慧的引导')
        btn_gd_on.setObjectName('GoldBtn')
        btn_gd_on.clicked.connect(lambda: self._toggle_global_drop(True))
        btn_gd_off = QPushButton('关闭全局掉落加成')
        btn_gd_off.setObjectName('DarkBtn')
        btn_gd_off.clicked.connect(lambda: self._toggle_global_drop(False))
        btn_gd_jump = QPushButton('前往详细配置 →')
        btn_gd_jump.setObjectName('DarkBtn')
        btn_gd_jump.clicked.connect(lambda: self.host.switch_page(2))
        gd_row.addWidget(self.gd_status_lbl, 1)
        gd_row.addWidget(btn_gd_on)
        gd_row.addWidget(btn_gd_off)
        gd_row.addWidget(btn_gd_jump)
        l3.addLayout(gd_row)
        lay.addWidget(c3)
        lay.addStretch()
        return _scroll_container(inner)

    # ---------------- Tab 2: Medium Protocol Events ----------------
    def _build_protocol_events_tab(self) -> QWidget:
        inner = QWidget()
        lay = QVBoxLayout(inner)
        lay.setContentsMargins(12, 12, 12, 12)
        lay.setSpacing(12)

        # 1. Native Hell Party (NOTI 28 RandomHell)
        c1, l1 = _make_card('原生深渊派对触发（NOTI 28 随机深渊房间）', '进图时按概率在非起点/非Boss房写入 NOTI 28 随机深渊坐标，清完该房间爆发史诗/神话深渊掉落')
        g1 = QGridLayout()
        self.hell_chk = QCheckBox('开启原生深渊派对活动')
        self.hell_chance_spin = QSpinBox()
        self.hell_chance_spin.setRange(0, 100)
        self.hell_chance_spin.setSuffix(' %')
        self.hell_minlv_spin = QSpinBox()
        self.hell_minlv_spin.setRange(1, 100)
        self.hell_minlv_spin.setPrefix('Lv.')
        self.hell_count_spin = QSpinBox()
        self.hell_count_spin.setRange(1, 5)
        self.hell_count_spin.setSuffix(' 件')
        self.hell_epic_spin = QSpinBox()
        self.hell_epic_spin.setRange(0, 100)
        self.hell_epic_spin.setSuffix(' 史诗权重')
        self.hell_mythic_spin = QSpinBox()
        self.hell_mythic_spin.setRange(0, 100)
        self.hell_mythic_spin.setSuffix(' 神话权重')

        g1.addWidget(self.hell_chk, 0, 0, 1, 4)
        g1.addWidget(QLabel('触发概率:'), 1, 0)
        g1.addWidget(self.hell_chance_spin, 1, 1)
        g1.addWidget(QLabel('最低副本等级:'), 1, 2)
        g1.addWidget(self.hell_minlv_spin, 1, 3)
        g1.addWidget(QLabel('清房爆率件数:'), 2, 0)
        g1.addWidget(self.hell_count_spin, 2, 1)
        g1.addWidget(QLabel('史诗 / 神话权重:'), 2, 2)
        hw = QHBoxLayout()
        hw.addWidget(self.hell_epic_spin)
        hw.addWidget(self.hell_mythic_spin)
        g1.addLayout(hw, 2, 3)
        l1.addLayout(g1)
        lay.addWidget(c1)

        # 2. Daily Challenge (PVF etc/dailychallengetable.etc)
        c2, l2 = _make_card('每日挑战自动发奖（dailychallengetable.etc）', '当日击杀与通关达标后自动直发背包（NOTI 14）并累加商城积分（NOTI 524）')
        g2 = QGridLayout()
        self.daily_chk = QCheckBox('开启每日挑战系统')
        self.daily_kill_spin = QSpinBox()
        self.daily_kill_spin.setRange(1, 500)
        self.daily_kill_spin.setSuffix(' 只怪物')
        self.daily_clear_spin = QSpinBox()
        self.daily_clear_spin.setRange(1, 50)
        self.daily_clear_spin.setSuffix(' 次通关')
        self.daily_gold_spin = QSpinBox()
        self.daily_gold_spin.setRange(0, 10000000)
        self.daily_gold_spin.setSingleStep(50000)
        self.daily_gold_spin.setSuffix(' 金币')
        self.daily_mileage_spin = QSpinBox()
        self.daily_mileage_spin.setRange(0, 500)
        self.daily_mileage_spin.setSuffix(' 积分')

        g2.addWidget(self.daily_chk, 0, 0, 1, 4)
        g2.addWidget(QLabel('每日击杀目标:'), 1, 0)
        g2.addWidget(self.daily_kill_spin, 1, 1)
        g2.addWidget(QLabel('每日通关目标:'), 1, 2)
        g2.addWidget(self.daily_clear_spin, 1, 3)
        g2.addWidget(QLabel('达标金币奖励:'), 2, 0)
        g2.addWidget(self.daily_gold_spin, 2, 1)
        g2.addWidget(QLabel('达标积分奖励:'), 2, 2)
        g2.addWidget(self.daily_mileage_spin, 2, 3)
        l2.addLayout(g2)
        lay.addWidget(c2)

        # 3. Weekly Dungeon (PVF etc/weeklydungeon.etc)
        c3, l3 = _make_card('周常地下城奖励（weeklydungeon.etc · 每周二重置）', '每周前 N 次通关额外发放协调结晶体、金币与商城积分')
        g3 = QGridLayout()
        self.weekly_chk = QCheckBox('开启周常地下城奖励')
        self.weekly_limit_spin = QSpinBox()
        self.weekly_limit_spin.setRange(1, 30)
        self.weekly_limit_spin.setSuffix(' 次/周')
        self.weekly_gold_spin = QSpinBox()
        self.weekly_gold_spin.setRange(0, 50000000)
        self.weekly_gold_spin.setSingleStep(100000)
        self.weekly_gold_spin.setSuffix(' 金币')
        self.weekly_mileage_spin = QSpinBox()
        self.weekly_mileage_spin.setRange(0, 500)
        self.weekly_mileage_spin.setSuffix(' 积分')

        g3.addWidget(self.weekly_chk, 0, 0, 1, 4)
        g3.addWidget(QLabel('每周奖励次数:'), 1, 0)
        g3.addWidget(self.weekly_limit_spin, 1, 1)
        g3.addWidget(QLabel('单次金币 / 积分:'), 1, 2)
        wr = QHBoxLayout()
        wr.addWidget(self.weekly_gold_spin)
        wr.addWidget(self.weekly_mileage_spin)
        g3.addLayout(wr, 1, 3)
        l3.addLayout(g3)
        lay.addWidget(c3)

        # 4. Extended Contract Effects
        c4, l4 = _make_card('契约进阶效果实装开关', '为已购买或登录器激活的成长/加百利/不稳定裂缝契约启用服务端实际增益')
        self.contract_growth_chk = QCheckBox('成长之契约 (Kind 79) 生效 +20% 怪物基础掉落率加成')
        self.contract_gabriel_chk = QCheckBox('加百利之契约 (Kind 73) 通关 35% 概率触发加百利材料/金币补给')
        self.contract_rift_chk = QCheckBox('不稳定裂缝契约 (Kind 125) 深渊派对房间额外增加 +1 件掉落判定')
        l4.addWidget(self.contract_growth_chk)
        l4.addWidget(self.contract_gabriel_chk)
        l4.addWidget(self.contract_rift_chk)
        lay.addWidget(c4)

        c5, l5 = _make_card('夏日签到（活动 612）', '账号共享进度：在线满 30 分钟领奖，每周最多 4 天。')
        g5 = QGridLayout()
        self.summer_chk = QCheckBox('启用夏日签到（仅在下列时段内开启）')
        self.summer_starts = QLineEdit()
        self.summer_starts.setPlaceholderText('2026-12-01T08:00:00+08:00')
        self.summer_ends = QLineEdit()
        self.summer_ends.setPlaceholderText('2027-01-26T08:00:00+08:00')
        g5.addWidget(self.summer_chk, 0, 0, 1, 2)
        g5.addWidget(QLabel('开始时间（含时区）'), 1, 0)
        g5.addWidget(self.summer_starts, 1, 1)
        g5.addWidget(QLabel('结束时间（含时区）'), 2, 0)
        g5.addWidget(self.summer_ends, 2, 1)
        l5.addLayout(g5)
        lay.addWidget(c5)
        lay.addStretch()
        return _scroll_container(inner)

    # ---------------- Tab 3: Mileage Shop & Points ----------------
    def _build_mileage_tab(self) -> QWidget:
        inner = QWidget()
        lay = QVBoxLayout(inner)
        lay.setContentsMargins(12, 12, 12, 12)
        lay.setSpacing(12)

        c1, l1 = _make_card('商城积分（Mileage）获取规则（NOTI 413 / 524 实时同步）', '通关地下城自动累计积分、商城消费 CERA 按比例返还积分')
        g1 = QGridLayout()
        self.mileage_chk = QCheckBox('开启商城积分活动')
        self.mileage_clear_spin = QSpinBox()
        self.mileage_clear_spin.setRange(0, 100)
        self.mileage_clear_spin.setSuffix(' 积分/次通关')
        self.mileage_cap_spin = QSpinBox()
        self.mileage_cap_spin.setRange(0, 9999)
        self.mileage_cap_spin.setSuffix(' 每日上限 (0=无限)')
        self.mileage_rebate_spin = QSpinBox()
        self.mileage_rebate_spin.setRange(0, 50)
        self.mileage_rebate_spin.setSuffix(' % 消费返利')

        g1.addWidget(self.mileage_chk, 0, 0, 1, 4)
        g1.addWidget(QLabel('通关赠送:'), 1, 0)
        g1.addWidget(self.mileage_clear_spin, 1, 1)
        g1.addWidget(QLabel('每日刷图上限:'), 1, 2)
        g1.addWidget(self.mileage_cap_spin, 1, 3)
        g1.addWidget(QLabel('商城消费返利:'), 2, 0)
        g1.addWidget(self.mileage_rebate_spin, 2, 1)

        adj_row = QHBoxLayout()
        self.mileage_adj_spin = QSpinBox()
        self.mileage_adj_spin.setRange(1, 100000)
        self.mileage_adj_spin.setValue(500)
        btn_add_m = QPushButton('➕ 发放积分')
        btn_add_m.setObjectName('DarkBtn')
        btn_add_m.clicked.connect(lambda: self._adjust_mileage('add'))
        btn_set_m = QPushButton('设为该值')
        btn_set_m.setObjectName('DarkBtn')
        btn_set_m.clicked.connect(lambda: self._adjust_mileage('set'))
        adj_row.addWidget(self.mileage_adj_spin)
        adj_row.addWidget(btn_add_m)
        adj_row.addWidget(btn_set_m)
        g1.addWidget(QLabel('GM 积分调整:'), 2, 2)
        g1.addLayout(adj_row, 2, 3)
        l1.addLayout(g1)
        lay.addWidget(c1)

        c2, l2 = _make_card('US100 积分商城兑换（etc/mileageshop.etc）', '扣除账号积分并直接发入当前角色背包，游戏在线时实时同步 NOTI 14 与 NOTI 413')
        self.mileage_table = QTableWidget(len(core.MILEAGE_SHOP_ITEMS), 5)
        self.mileage_table.setStyleSheet(TABLE_STYLE)
        self.mileage_table.setHorizontalHeaderLabels(['模板 ID', '商品名称', '数量', '所需积分', '来源说明'])
        self.mileage_table.setSelectionBehavior(QTableWidget.SelectRows)
        self.mileage_table.setSelectionMode(QTableWidget.SingleSelection)
        self.mileage_table.setEditTriggers(QTableWidget.NoEditTriggers)
        self.mileage_table.verticalHeader().setVisible(False)
        hdr = self.mileage_table.horizontalHeader()
        hdr.setSectionResizeMode(0, QHeaderView.ResizeToContents)
        hdr.setSectionResizeMode(1, QHeaderView.Stretch)
        hdr.setSectionResizeMode(2, QHeaderView.ResizeToContents)
        hdr.setSectionResizeMode(3, QHeaderView.ResizeToContents)
        hdr.setSectionResizeMode(4, QHeaderView.Stretch)
        for row_idx, (tid, name, cost, qty, note) in enumerate(core.MILEAGE_SHOP_ITEMS):
            self.mileage_table.setItem(row_idx, 0, QTableWidgetItem(str(tid)))
            self.mileage_table.setItem(row_idx, 1, QTableWidgetItem(name))
            self.mileage_table.setItem(row_idx, 2, QTableWidgetItem(str(qty)))
            self.mileage_table.setItem(row_idx, 3, QTableWidgetItem(f'{cost} 积分'))
            self.mileage_table.setItem(row_idx, 4, QTableWidgetItem(note))
        self.mileage_table.selectRow(0)
        self.mileage_table.setMinimumHeight(230)
        l2.addWidget(self.mileage_table)

        redeem_row = QHBoxLayout()
        btn_redeem = QPushButton('🛒 消耗积分兑换所选商品')
        btn_redeem.setObjectName('GoldBtn')
        btn_redeem.clicked.connect(self.redeem_selected_mileage_item)
        redeem_row.addWidget(btn_redeem)
        redeem_row.addStretch()
        l2.addLayout(redeem_row)
        lay.addWidget(c2)
        return _scroll_container(inner)

    # ---------------- Tab 4: Extra Operational Activities & Contracts ----------------
    def _build_extra_activities_tab(self) -> QWidget:
        inner = QWidget()
        lay = QVBoxLayout(inner)
        lay.setContentsMargins(12, 12, 12, 12)
        lay.setSpacing(12)

        # Section A: All 8 Contracts live toggle
        c1, l1 = _make_card('全套 8 项契约特权（在线实时生效 NOTI 66 + NOTI 36）', '无需进游戏商城购买，可随时为账号激活/续期或关闭任意契约')
        top_c = QHBoxLayout()
        btn_all_30 = QPushButton('👑 一键全开 8 项契约 (+30天)')
        btn_all_30.setObjectName('GoldBtn')
        btn_all_30.clicked.connect(lambda: self.apply_contract(255, 30))
        btn_all_7 = QPushButton('全部体验 +7天')
        btn_all_7.setObjectName('DarkBtn')
        btn_all_7.clicked.connect(lambda: self.apply_contract(255, 7))
        btn_all_clear = QPushButton('清除全部契约')
        btn_all_clear.setObjectName('DarkBtn')
        btn_all_clear.clicked.connect(lambda: self.apply_contract(255, 0))
        top_c.addWidget(btn_all_30)
        top_c.addWidget(btn_all_7)
        top_c.addWidget(btn_all_clear)
        top_c.addStretch()
        l1.addLayout(top_c)

        cg = QGridLayout()
        cg.setHorizontalSpacing(10)
        cg.setVerticalSpacing(6)
        for idx, (kind, cname, cdesc) in enumerate(core.CONTRACT_SPECS):
            name_lbl = QLabel(f'{cname} (#{kind})')
            name_lbl.setStyleSheet('font-weight:bold;color:#f5ebd4;')
            desc_lbl = QLabel(cdesc)
            desc_lbl.setStyleSheet('font-size:11px;color:#b2a792;')
            st_lbl = QLabel('未激活')
            st_lbl.setStyleSheet('color:#94a3b8;font-size:11px;')
            self._contract_labels[kind] = st_lbl

            b7 = QPushButton('+7天')
            b7.setObjectName('DarkBtn')
            b7.clicked.connect(lambda checked=False, k=kind: self.apply_contract(k, 7))
            b30 = QPushButton('+30天')
            b30.setObjectName('DarkBtn')
            b30.clicked.connect(lambda checked=False, k=kind: self.apply_contract(k, 30))
            b0 = QPushButton('关')
            b0.setObjectName('DarkBtn')
            b0.clicked.connect(lambda checked=False, k=kind: self.apply_contract(k, 0))

            cg.addWidget(name_lbl, idx, 0)
            cg.addWidget(desc_lbl, idx, 1)
            cg.addWidget(st_lbl, idx, 2)
            cg.addWidget(b7, idx, 3)
            cg.addWidget(b30, idx, 4)
            cg.addWidget(b0, idx, 5)
        l1.addLayout(cg)
        lay.addWidget(c1)

        # Section B: Operational activity toggles + direct claim
        c2, l2 = _make_card(
            '其他官方运营活动（登录器随时开关 & 额外补给一键领取）',
            '勾选「启用」并保存后：游戏内自动推送对应活动图标与登录自动奖励；右侧按钮可为当前角色额外一键领取登录器专属补给并实时同步',
        )
        for spec in EXTRA_ACTIVITY_CARDS:
            row_frame = QFrame()
            row_frame.setObjectName('ActivityExtraRow')
            row_frame.setStyleSheet(
                'QFrame#ActivityExtraRow{background:rgba(24,20,36,0.65);border:1px solid rgba(212,175,55,0.22);border-radius:8px;}'
            )
            rl = QHBoxLayout(row_frame)
            rl.setContentsMargins(12, 8, 12, 8)
            rl.setSpacing(10)

            pf = spec.get('policy_field')
            if pf and pf not in self._extra_chks:
                chk = QCheckBox('启用')
                chk.setMinimumWidth(56)
                self._extra_chks[pf] = chk
                rl.addWidget(chk)
            else:
                tag = QLabel('常驻')
                tag.setAlignment(Qt.AlignCenter)
                tag.setMinimumWidth(56)
                tag.setStyleSheet(
                    'font-size:11px;font-weight:bold;color:#ffe285;'
                    'background:rgba(212,175,55,0.16);border:1px solid rgba(212,175,55,0.38);'
                    'border-radius:5px;padding:2px 6px;'
                )
                rl.addWidget(tag)

            info = QVBoxLayout()
            info.setSpacing(2)
            lt = QLabel(spec['title'])
            lt.setStyleSheet('font-weight:bold;color:#ffe285;border:none;background:transparent;')
            ld = QLabel(spec['desc'])
            ld.setStyleSheet('font-size:11px;color:#cfc4ae;border:none;background:transparent;')
            info.addWidget(lt)
            info.addWidget(ld)
            rl.addLayout(info, 1)

            st = QLabel('可领取')
            st.setStyleSheet('font-size:11px;color:#4ade80;border:none;background:transparent;')
            self._claim_status_lbls[spec['key']] = st
            rl.addWidget(st)

            btn_claim = QPushButton('🎁 立即领取')
            btn_claim.setObjectName('GoldBtn')
            btn_claim.setMinimumWidth(116)
            btn_claim.clicked.connect(lambda checked=False, s=spec: self.claim_extra_activity(s))
            rl.addWidget(btn_claim)
            l2.addWidget(row_frame)
        lay.addWidget(c2)
        lay.addStretch()
        return _scroll_container(inner)

    # ---------------- Tab 5: Battle Pass Schedule & Unlock ----------------
    def _build_pass_schedule_controls(self, grid: QGridLayout, start_row: int, prefix: str, preset_days=(14, 30, 90, 365)):
        chk = QCheckBox('启用自定义通行证时间（保存并热生效后立即改变游戏内「距结束还有 XXD」）')
        mode = QComboBox()
        mode.addItem('按剩余天数（自动续期）', 'days')
        mode.addItem('指定开始与结束日期', 'dates')

        days_spin = QSpinBox()
        days_spin.setRange(1, 3650)
        days_spin.setValue(30)
        days_spin.setSuffix(' 天')

        today_qd = QDate.currentDate()
        start_edit = QDateEdit(today_qd)
        start_edit.setDisplayFormat('yyyy-MM-dd')
        start_edit.setCalendarPopup(True)
        end_edit = QDateEdit(today_qd.addDays(30))
        end_edit.setDisplayFormat('yyyy-MM-dd')
        end_edit.setCalendarPopup(True)

        preview_lbl = QLabel('当前使用服务端默认窗口（距结束约 13D）')
        preview_lbl.setStyleSheet('font-size:12px;font-weight:bold;color:#4ade80;border:none;background:transparent;')

        preset_row = QHBoxLayout()
        preset_row.setSpacing(6)
        preset_row.addWidget(days_spin)
        for d in preset_days:
            btn = QPushButton(f'{d}天')
            btn.setObjectName('DarkBtn')
            btn.clicked.connect(lambda checked=False, val=d, sp=days_spin, md=mode, ck=chk: (
                ck.setChecked(True), md.setCurrentIndex(0), sp.setValue(val)
            ))
            preset_row.addWidget(btn)
        preset_row.addStretch()

        date_row = QHBoxLayout()
        date_row.setSpacing(8)
        date_row.addWidget(QLabel('开始:'))
        date_row.addWidget(start_edit)
        date_row.addWidget(QLabel('结束:'))
        date_row.addWidget(end_edit)
        date_row.addStretch()

        def _sync_mode_widgets(*_):
            is_dates = mode.currentData() == 'dates'
            days_spin.setEnabled(not is_dates)
            start_edit.setEnabled(is_dates)
            end_edit.setEnabled(is_dates)
            self._update_pass_preview(prefix)

        chk.stateChanged.connect(_sync_mode_widgets)
        mode.currentIndexChanged.connect(_sync_mode_widgets)
        days_spin.valueChanged.connect(lambda *_: self._update_pass_preview(prefix))
        start_edit.dateChanged.connect(lambda *_: self._update_pass_preview(prefix))
        end_edit.dateChanged.connect(lambda *_: self._update_pass_preview(prefix))

        grid.addWidget(chk, start_row, 0, 1, 2)
        grid.addWidget(QLabel('时间模式:'), start_row + 1, 0)
        grid.addWidget(mode, start_row + 1, 1)
        grid.addWidget(QLabel('持续天数:'), start_row + 2, 0)
        grid.addLayout(preset_row, start_row + 2, 1)
        grid.addWidget(QLabel('起止日期:'), start_row + 3, 0)
        grid.addLayout(date_row, start_row + 3, 1)
        grid.addWidget(QLabel('效果预览:'), start_row + 4, 0)
        grid.addWidget(preview_lbl, start_row + 4, 1)

        setattr(self, f'{prefix}_sched_chk', chk)
        setattr(self, f'{prefix}_sched_mode', mode)
        setattr(self, f'{prefix}_days_spin', days_spin)
        setattr(self, f'{prefix}_start_edit', start_edit)
        setattr(self, f'{prefix}_end_edit', end_edit)
        setattr(self, f'{prefix}_preview_lbl', preview_lbl)
        _sync_mode_widgets()

    def _build_battle_pass_tab(self) -> QWidget:
        inner = QWidget()
        lay = QVBoxLayout(inner)
        lay.setContentsMargins(12, 12, 12, 12)
        lay.setSpacing(12)

        # Quick Combined Bar
        top_card, top_lay = _make_card(
            '通行证快捷控制（支持在线实时生效 NOTI 108 / 2104 / 2216）',
            '无需重启服务端：解锁/调级即时推送给在线玩家；修改时间后点击「保存并热生效」即可同步刷新游戏内倒计时',
        )
        quick_row = QHBoxLayout()
        quick_row.setSpacing(8)
        btn_unlock_all = QPushButton('✨ 一键全部解锁通行证（802 付费 + 516 皇家）')
        btn_unlock_all.setObjectName('GoldBtn')
        btn_unlock_all.clicked.connect(lambda: self._apply_battle_pass_op('all', unlocked=True, tier=2, desc='一键解锁全部通行证'))
        btn_save_pass = QPushButton('💾 保存通行证时间并实时生效')
        btn_save_pass.setObjectName('DarkBtn')
        btn_save_pass.clicked.connect(self.save_policy)
        quick_row.addWidget(btn_unlock_all)
        quick_row.addWidget(btn_save_pass)
        quick_row.addStretch()
        top_lay.addLayout(quick_row)
        lay.addWidget(top_card)

        # Card 1: Event 802 Blitz Pass (奔雷逐浪通行证)
        c802, l802 = _make_card(
            '奔雷逐浪 通行证（活动 802 · 合金通行证）',
            '对应游戏内「奔雷逐浪 通行证」奖励列与右上角倒计时（NOTI 2104 + NOTI 108 EventInitParam）',
        )
        st802_row = QHBoxLayout()
        st802_row.setSpacing(14)
        self.blitz_status_lbl = QLabel('付费通行证：已解锁')
        self.blitz_status_lbl.setStyleSheet('font-weight:bold;color:#4ade80;border:none;background:transparent;')
        self.blitz_level_lbl = QLabel('通行等级：Lv.1 / 40')
        self.blitz_level_lbl.setStyleSheet('color:#ffe285;font-weight:bold;border:none;background:transparent;')
        self.blitz_role_lbl = QLabel('指定角色：未指定（请在游戏内点击「指定角色」）')
        self.blitz_role_lbl.setStyleSheet('color:#cfc4ae;font-size:12px;border:none;background:transparent;')
        st802_row.addWidget(self.blitz_status_lbl)
        st802_row.addWidget(self.blitz_level_lbl)
        st802_row.addWidget(self.blitz_role_lbl, 1)
        l802.addLayout(st802_row)

        act802_row = QHBoxLayout()
        act802_row.setSpacing(8)
        btn_blitz_unlock = QPushButton('🔓 解锁奔雷逐浪通行证')
        btn_blitz_unlock.setObjectName('GoldBtn')
        btn_blitz_unlock.clicked.connect(lambda: self._apply_battle_pass_op('blitz', unlocked=True, desc='解锁奔雷逐浪付费通行证'))
        btn_blitz_lock = QPushButton('🔒 切回免费档')
        btn_blitz_lock.setObjectName('DarkBtn')
        btn_blitz_lock.clicked.connect(lambda: self._apply_battle_pass_op('blitz', unlocked=False, desc='切回奔雷逐浪免费档'))
        self.blitz_lv_spin = QSpinBox()
        self.blitz_lv_spin.setRange(1, 40)
        self.blitz_lv_spin.setPrefix('Lv.')
        btn_blitz_lv = QPushButton('设置等级')
        btn_blitz_lv.setObjectName('DarkBtn')
        btn_blitz_lv.clicked.connect(lambda: self._apply_battle_pass_op('blitz', level=self.blitz_lv_spin.value(), desc=f'设置奔雷逐浪等级 Lv.{self.blitz_lv_spin.value()}'))
        btn_blitz_max = QPushButton('⚡ 一键满级 (Lv.40)')
        btn_blitz_max.setObjectName('DarkBtn')
        btn_blitz_max.clicked.connect(lambda: self._apply_battle_pass_op('blitz', level=40, desc='奔雷逐浪通行证升至满级 Lv.40'))
        act802_row.addWidget(btn_blitz_unlock)
        act802_row.addWidget(btn_blitz_lock)
        act802_row.addSpacing(8)
        act802_row.addWidget(self.blitz_lv_spin)
        act802_row.addWidget(btn_blitz_lv)
        act802_row.addWidget(btn_blitz_max)
        act802_row.addStretch()
        l802.addLayout(act802_row)

        g802 = QGridLayout()
        g802.setHorizontalSpacing(12)
        g802.setVerticalSpacing(6)
        self._build_pass_schedule_controls(g802, 0, 'blitz')
        l802.addLayout(g802)
        lay.addWidget(c802)

        # Card 2: Event 516 Arad Pass (阿拉德通行证)
        c516, l516 = _make_card(
            '阿拉德通行证（活动 516 · Season 11）',
            '对应游戏内阿拉德通行证免费 / 高级 (Plus) / 皇家 (Royal) 档位与剩余时间（NOTI 2216 + NOTI 108）',
        )
        st516_row = QHBoxLayout()
        st516_row.setSpacing(14)
        self.arad_status_lbl = QLabel('当前档位：皇家通行证 (Royal)')
        self.arad_status_lbl.setStyleSheet('font-weight:bold;color:#4ade80;border:none;background:transparent;')
        self.arad_level_lbl = QLabel('通行等级：Lv.1 / 50')
        self.arad_level_lbl.setStyleSheet('color:#ffe285;font-weight:bold;border:none;background:transparent;')
        st516_row.addWidget(self.arad_status_lbl)
        st516_row.addWidget(self.arad_level_lbl)
        st516_row.addStretch()
        l516.addLayout(st516_row)

        act516_row = QHBoxLayout()
        act516_row.setSpacing(8)
        btn_arad_royal = QPushButton('👑 解锁皇家通行证 (Royal)')
        btn_arad_royal.setObjectName('GoldBtn')
        btn_arad_royal.clicked.connect(lambda: self._apply_battle_pass_op('arad', tier=2, desc='解锁阿拉德皇家通行证 (Royal)'))
        btn_arad_plus = QPushButton('🔓 解锁高级通行证 (Plus)')
        btn_arad_plus.setObjectName('DarkBtn')
        btn_arad_plus.clicked.connect(lambda: self._apply_battle_pass_op('arad', tier=1, desc='解锁阿拉德高级通行证 (Plus)'))
        btn_arad_free = QPushButton('🔒 切回免费档')
        btn_arad_free.setObjectName('DarkBtn')
        btn_arad_free.clicked.connect(lambda: self._apply_battle_pass_op('arad', tier=0, desc='切回阿拉德免费档'))
        self.arad_lv_spin = QSpinBox()
        self.arad_lv_spin.setRange(1, 50)
        self.arad_lv_spin.setPrefix('Lv.')
        btn_arad_lv = QPushButton('设置等级')
        btn_arad_lv.setObjectName('DarkBtn')
        btn_arad_lv.clicked.connect(lambda: self._apply_battle_pass_op('arad', level=self.arad_lv_spin.value(), desc=f'设置阿拉德通行证等级 Lv.{self.arad_lv_spin.value()}'))
        btn_arad_max = QPushButton('⚡ 一键满级 (Lv.50)')
        btn_arad_max.setObjectName('DarkBtn')
        btn_arad_max.clicked.connect(lambda: self._apply_battle_pass_op('arad', level=50, desc='阿拉德通行证升至满级 Lv.50'))
        act516_row.addWidget(btn_arad_royal)
        act516_row.addWidget(btn_arad_plus)
        act516_row.addWidget(btn_arad_free)
        act516_row.addSpacing(8)
        act516_row.addWidget(self.arad_lv_spin)
        act516_row.addWidget(btn_arad_lv)
        act516_row.addWidget(btn_arad_max)
        act516_row.addStretch()
        l516.addLayout(act516_row)

        g516 = QGridLayout()
        g516.setHorizontalSpacing(12)
        g516.setVerticalSpacing(6)
        self._build_pass_schedule_controls(g516, 0, 'arad')
        l516.addLayout(g516)
        lay.addWidget(c516)

        lay.addStretch()
        return _scroll_container(inner)

    # ---------------- Data Sync & Actions ----------------
    def activate(self):
        self._load_policy_into_ui()
        self.refresh_roles()
        self.refresh_state()

    def refresh_roles(self):
        cur_id = self.selected_role_id()
        self._roles = core.roles()
        self.role_combo.blockSignals(True)
        self.role_combo.clear()
        for rid, name in self._roles:
            self.role_combo.addItem(f'{name}  (#{rid})', rid)
        if cur_id:
            idx = self.role_combo.findData(cur_id)
            if idx >= 0:
                self.role_combo.setCurrentIndex(idx)
        self.role_combo.blockSignals(False)

    def selected_role_id(self) -> int:
        data = self.role_combo.currentData()
        return int(data) if data else (self._roles[0][0] if self._roles else 0)

    def _load_policy_into_ui(self):
        self._policy, self._policy_exists = core.load_events_policy()
        p = self._policy
        self.exp_chk.setChecked(bool(p.get('exp_event_enabled')))
        self.exp_spin.setValue(float(p.get('exp_multiplier', 1.0)))
        self.drop_chk.setChecked(bool(p.get('drop_event_enabled')))
        self.drop_spin.setValue(float(p.get('drop_rate_multiplier', 1.0)))
        self.gold_spin.setValue(float(p.get('gold_multiplier', 1.0)))
        self.card_chk.setChecked(bool(p.get('card_event_enabled')))
        self.card_spin.setValue(float(p.get('card_gold_multiplier', 1.0)))

        fp = p.get('fatigue') or {}
        self.weekend_fp_chk.setChecked(bool(fp.get('weekend_double')))
        self.burning_fp_chk.setChecked(bool(fp.get('burning_enabled')))
        self.zero_fp_chk.setChecked(bool(fp.get('zero_cost')))
        self.bonus_fp_spin.setValue(int(fp.get('bonus_limit', 0)))

        ml = p.get('mileage') or {}
        self.mileage_chk.setChecked(bool(ml.get('enabled')))
        self.mileage_clear_spin.setValue(int(ml.get('dungeon_clear_points', 2)))
        self.mileage_cap_spin.setValue(int(ml.get('daily_cap', 50)))
        self.mileage_rebate_spin.setValue(int(ml.get('shop_rebate_percent', 5)))

        hp = p.get('hell_party') or {}
        self.hell_chk.setChecked(bool(hp.get('enabled')))
        self.hell_chance_spin.setValue(int(hp.get('trigger_chance', 0)))
        self.hell_minlv_spin.setValue(int(hp.get('min_dungeon_level', 1)))
        self.hell_count_spin.setValue(int(hp.get('drop_count', 2)))
        self.hell_epic_spin.setValue(int(hp.get('epic_weight', 85)))
        self.hell_mythic_spin.setValue(int(hp.get('mythic_weight', 15)))

        dc = p.get('daily_challenge') or {}
        self.daily_chk.setChecked(bool(dc.get('enabled')))
        self.daily_kill_spin.setValue(int(dc.get('kill_target', 15)))
        self.daily_clear_spin.setValue(int(dc.get('clear_target', 3)))
        self.daily_gold_spin.setValue(int(dc.get('reward_gold', 200000)))
        self.daily_mileage_spin.setValue(int(dc.get('reward_mileage', 10)))

        wd = p.get('weekly_dungeon') or {}
        self.weekly_chk.setChecked(bool(wd.get('enabled')))
        self.weekly_limit_spin.setValue(int(wd.get('weekly_limit', 6)))
        self.weekly_gold_spin.setValue(int(wd.get('reward_gold', 500000)))
        self.weekly_mileage_spin.setValue(int(wd.get('reward_mileage', 15)))

        ct = p.get('contracts') or {}
        self.contract_growth_chk.setChecked(bool(ct.get('growth_drop_bonus')))
        self.contract_gabriel_chk.setChecked(bool(ct.get('gabriel_bonus')))
        self.contract_rift_chk.setChecked(bool(ct.get('unstable_rift_bonus')))

        ex = p.get('extra') or {}
        self.pcbang_chk.setChecked(bool(ex.get('pcbang_bonus_enabled')))
        for field, chk in self._extra_chks.items():
            chk.setChecked(bool(ex.get(field, False)))
        summer = p.get('summer_attendance') or {}
        self.summer_chk.setChecked(bool(summer.get('enabled')))
        self.summer_starts.setText(summer.get('starts_at', ''))
        self.summer_ends.setText(summer.get('ends_at', ''))

        bp = p.get('battle_pass') or {}
        self._load_pass_schedule('blitz', bp.get('blitz_pass') or {})
        self._load_pass_schedule('arad', bp.get('arad_pass') or {})

    def _load_pass_schedule(self, prefix: str, sched: dict):
        chk: QCheckBox = getattr(self, f'{prefix}_sched_chk')
        mode: QComboBox = getattr(self, f'{prefix}_sched_mode')
        days_spin: QSpinBox = getattr(self, f'{prefix}_days_spin')
        start_edit: QDateEdit = getattr(self, f'{prefix}_start_edit')
        end_edit: QDateEdit = getattr(self, f'{prefix}_end_edit')

        chk.setChecked(bool(sched.get('enabled')))
        days = int(sched.get('duration_days', 30) or 30)
        days_spin.setValue(max(1, min(3650, days)))
        sa = str(sched.get('starts_at') or '').strip()
        ea = str(sched.get('ends_at') or '').strip()
        if sa and ea:
            mode.setCurrentIndex(1)
            qd_s = QDate.fromString(sa[:10], 'yyyy-MM-dd')
            qd_e = QDate.fromString(ea[:10], 'yyyy-MM-dd')
            if qd_s.isValid():
                start_edit.setDate(qd_s)
            if qd_e.isValid():
                end_edit.setDate(qd_e)
        else:
            mode.setCurrentIndex(0)
        self._update_pass_preview(prefix)

    def _collect_pass_schedule(self, prefix: str) -> dict:
        chk: QCheckBox = getattr(self, f'{prefix}_sched_chk')
        mode: QComboBox = getattr(self, f'{prefix}_sched_mode')
        days_spin: QSpinBox = getattr(self, f'{prefix}_days_spin')
        start_edit: QDateEdit = getattr(self, f'{prefix}_start_edit')
        end_edit: QDateEdit = getattr(self, f'{prefix}_end_edit')
        if mode.currentData() == 'dates':
            return {
                'enabled': chk.isChecked(),
                'duration_days': int(days_spin.value()),
                'starts_at': start_edit.date().toString('yyyy-MM-dd'),
                'ends_at': end_edit.date().toString('yyyy-MM-dd'),
            }
        return {
            'enabled': chk.isChecked(),
            'duration_days': int(days_spin.value()),
            'starts_at': '',
            'ends_at': '',
        }

    def _update_pass_preview(self, prefix: str):
        chk: QCheckBox = getattr(self, f'{prefix}_sched_chk')
        mode: QComboBox = getattr(self, f'{prefix}_sched_mode')
        days_spin: QSpinBox = getattr(self, f'{prefix}_days_spin')
        start_edit: QDateEdit = getattr(self, f'{prefix}_start_edit')
        end_edit: QDateEdit = getattr(self, f'{prefix}_end_edit')
        lbl: QLabel = getattr(self, f'{prefix}_preview_lbl')

        if not chk.isChecked():
            lbl.setText('未启用自定义（沿用服务端默认：距结束约 13D）')
            lbl.setStyleSheet('font-size:12px;color:#94a3b8;border:none;background:transparent;')
            return
        if mode.currentData() == 'dates':
            d_s = start_edit.date()
            d_e = end_edit.date()
            if d_e <= d_s:
                lbl.setText('结束日期必须晚于开始日期')
                lbl.setStyleSheet('font-size:12px;font-weight:bold;color:#f87171;border:none;background:transparent;')
                return
            today = QDate.currentDate()
            rem = today.daysTo(d_e)
            if rem <= 0:
                lbl.setText(f"{d_s.toString('yyyy-MM-dd')} ~ {d_e.toString('yyyy-MM-dd')}（已到期 / 今日结束）")
            else:
                lbl.setText(f"{d_s.toString('yyyy-MM-dd')} ~ {d_e.toString('yyyy-MM-dd')} · 游戏内预计显示：距结束还有 {rem}D")
            lbl.setStyleSheet('font-size:12px;font-weight:bold;color:#4ade80;border:none;background:transparent;')
            return
        d = int(days_spin.value())
        end_dt = QDate.currentDate().addDays(d).toString('yyyy-MM-dd')
        lbl.setText(f'持续 {d} 天（至 {end_dt}）· 游戏内预计显示：距结束还有 {d}D')
        lbl.setStyleSheet('font-size:12px;font-weight:bold;color:#4ade80;border:none;background:transparent;')

    def collect_policy(self) -> dict:
        extra = {field: chk.isChecked() for field, chk in self._extra_chks.items()}
        extra['pcbang_bonus_enabled'] = self.pcbang_chk.isChecked()
        prior_extra = (self._policy.get('extra') or {}) if isinstance(self._policy, dict) else {}
        extra['extended_events_enabled'] = bool(prior_extra.get('extended_events_enabled', True))
        out = {
            'version': 1,
            'exp_event_enabled': self.exp_chk.isChecked(),
            'exp_multiplier': round(self.exp_spin.value(), 2),
            'drop_event_enabled': self.drop_chk.isChecked(),
            'drop_rate_multiplier': round(self.drop_spin.value(), 2),
            'gold_multiplier': round(self.gold_spin.value(), 2),
            'card_event_enabled': self.card_chk.isChecked(),
            'card_gold_multiplier': round(self.card_spin.value(), 2),
            'fatigue': {
                'weekend_double': self.weekend_fp_chk.isChecked(),
                'bonus_limit': int(self.bonus_fp_spin.value()),
                'zero_cost': self.zero_fp_chk.isChecked(),
                'burning_enabled': self.burning_fp_chk.isChecked(),
            },
            'mileage': {
                'enabled': self.mileage_chk.isChecked(),
                'dungeon_clear_points': int(self.mileage_clear_spin.value()),
                'daily_cap': int(self.mileage_cap_spin.value()),
                'shop_rebate_percent': int(self.mileage_rebate_spin.value()),
            },
            'hell_party': {
                'enabled': self.hell_chk.isChecked(),
                'trigger_chance': int(self.hell_chance_spin.value()),
                'min_dungeon_level': int(self.hell_minlv_spin.value()),
                'drop_count': int(self.hell_count_spin.value()),
                'epic_weight': int(self.hell_epic_spin.value()),
                'mythic_weight': int(self.hell_mythic_spin.value()),
            },
            'daily_challenge': {
                'enabled': self.daily_chk.isChecked(),
                'kill_target': int(self.daily_kill_spin.value()),
                'clear_target': int(self.daily_clear_spin.value()),
                'reward_gold': int(self.daily_gold_spin.value()),
                'reward_mileage': int(self.daily_mileage_spin.value()),
                'reward_template': 10327281,
                'reward_amount': 30,
            },
            'weekly_dungeon': {
                'enabled': self.weekly_chk.isChecked(),
                'weekly_limit': int(self.weekly_limit_spin.value()),
                'reset_weekday': 2,
                'reward_gold': int(self.weekly_gold_spin.value()),
                'reward_mileage': int(self.weekly_mileage_spin.value()),
                'reward_template': 10327282,
                'reward_amount': 20,
            },
            'contracts': {
                'growth_drop_bonus': self.contract_growth_chk.isChecked(),
                'gabriel_bonus': self.contract_gabriel_chk.isChecked(),
                'unstable_rift_bonus': self.contract_rift_chk.isChecked(),
            },
            'extra': extra,
            'battle_pass': {
                'blitz_pass': self._collect_pass_schedule('blitz'),
                'arad_pass': self._collect_pass_schedule('arad'),
            },
            'summer_attendance': {
                'enabled': self.summer_chk.isChecked(),
                'starts_at': self.summer_starts.text().strip(),
                'ends_at': self.summer_ends.text().strip(),
            },
        }
        for extra_sched in ('halloween_forest', 'spacetime', 'lotus'):
            if isinstance(self._policy, dict) and isinstance(self._policy.get(extra_sched), dict):
                out[extra_sched] = dict(self._policy[extra_sched])
        return out

    def _count_active_toggles(self, p: dict) -> int:
        fp = p.get('fatigue') or {}
        ct = p.get('contracts') or {}
        ex = p.get('extra') or {}
        return sum(1 for v in (
            p.get('exp_event_enabled'), p.get('drop_event_enabled'), p.get('card_event_enabled'),
            fp.get('weekend_double'), fp.get('burning_enabled'), fp.get('zero_cost'), int(fp.get('bonus_limit', 0)) > 0,
            (p.get('mileage') or {}).get('enabled'), (p.get('hell_party') or {}).get('enabled'),
            (p.get('daily_challenge') or {}).get('enabled'), (p.get('weekly_dungeon') or {}).get('enabled'),
            ct.get('growth_drop_bonus'), ct.get('gabriel_bonus'), ct.get('unstable_rift_bonus'),
            ex.get('daily_checkin_enabled'), ex.get('seria_welcome_enabled'),
            ex.get('returnee_care_enabled'), ex.get('otp_security_enabled'), ex.get('pcbang_bonus_enabled'),
        ) if v)

    def refresh_state(self):
        if not self._roles:
            self.refresh_roles()
        ui_policy = self.collect_policy()
        saved_policy = self._policy if self._policy_exists else ui_policy
        active_count = self._count_active_toggles(saved_policy)
        dirty = self._policy_exists and (ui_policy != self._policy)
        if self._policy_exists:
            if active_count == 0:
                txt = '原版默认（全部关闭）'
                col = '#cbd5e1'
            else:
                txt = f'已启用 {active_count} 项热活动'
                col = '#4ade80'
            if dirty:
                txt += ' · 有未保存修改'
                col = '#fbbf24'
            self.badge_events_state.setText(txt)
            self.badge_events_state.setStyleSheet(f'font-size:15px;font-weight:bold;color:{col};border:none;background:transparent;')
        else:
            self.badge_events_state.setText('未保存（原版默认）')
            self.badge_events_state.setStyleSheet('font-size:15px;font-weight:bold;color:#cbd5e1;border:none;background:transparent;')

        mileage = core.account_mileage()
        self.badge_mileage.setText(f'{mileage:,}')

        rid = self.selected_role_id()
        prog = core.activity_progress(rid) if rid else core.activity_progress(0)
        today = datetime.date.today().isoformat()
        dk = prog['daily_kills'] if prog['day'] == today else 0
        dc = prog['daily_clears'] if prog['day'] == today else 0
        self.badge_daily.setText(f'{dk} 杀 / {dc} 通关')
        wd_cfg = ui_policy.get('weekly_dungeon') or {}
        wl = int(wd_cfg.get('weekly_limit', 6))
        cur_week = _current_weekly_cycle_key(int(wd_cfg.get('reset_weekday', 2)))
        wc = prog['weekly_clears'] if prog.get('week') == cur_week else 0
        self.badge_weekly.setText(f"{wc}/{wl} 周常 · {prog['total_hell_clears']} 深渊")

        contracts = core.account_contracts()
        for kind, lbl in self._contract_labels.items():
            rem = contracts.get(kind, 0)
            if rem > 0:
                days = max(1, (rem + 86399) // 86400)
                lbl.setText(f'生效中 · 约 {days} 天')
                lbl.setStyleSheet('color:#4ade80;font-weight:bold;font-size:11px;')
            else:
                lbl.setText('未激活')
                lbl.setStyleSheet('color:#94a3b8;font-size:11px;')

        claims = prog.get('claims') or {}
        for spec in EXTRA_ACTIVITY_CARDS:
            ck = f"{spec['key']}:{today}" if spec['per_day'] else spec['key']
            lbl = self._claim_status_lbls.get(spec['key'])
            if lbl:
                if ck in claims:
                    lbl.setText('已领取 ✓')
                    lbl.setStyleSheet('font-size:11px;color:#94a3b8;border:none;background:transparent;')
                else:
                    lbl.setText('可领取')
                    lbl.setStyleSheet('font-size:11px;color:#4ade80;font-weight:bold;border:none;background:transparent;')

        gd, gd_exists = core.load_global_drop(core.DATA)
        gd_on = gd_exists and (gd['global']['enabled'] or gd['normal_abyss']['enabled'] or gd['lv100_abyss']['enabled'])
        self.gd_status_lbl.setText('当前状态：全局掉落 / 100级智慧的引导 已开启 ✓' if gd_on else '当前状态：未开启（仅原版掉落）')

        bp = core.battle_pass_state()
        if not bp.get('has_account'):
            self.blitz_status_lbl.setText('付费通行证：请先在首页登录账号')
            self.blitz_status_lbl.setStyleSheet('font-weight:bold;color:#94a3b8;border:none;background:transparent;')
            self.blitz_level_lbl.setText('通行等级：Lv.- / 40')
            self.blitz_role_lbl.setText('指定角色：-')
            self.arad_status_lbl.setText('当前档位：请先在首页登录账号')
            self.arad_status_lbl.setStyleSheet('font-weight:bold;color:#94a3b8;border:none;background:transparent;')
            self.arad_level_lbl.setText('通行等级：Lv.- / 50')
        else:
            if bp['blitz_unlocked']:
                self.blitz_status_lbl.setText('付费通行证：已解锁 ✓')
                self.blitz_status_lbl.setStyleSheet('font-weight:bold;color:#4ade80;border:none;background:transparent;')
            else:
                self.blitz_status_lbl.setText('付费通行证：未解锁（仅免费档）')
                self.blitz_status_lbl.setStyleSheet('font-weight:bold;color:#fbbf24;border:none;background:transparent;')
            self.blitz_level_lbl.setText(f"通行等级：Lv.{bp['blitz_level']} / 40")
            if bp['blitz_role_selected']:
                self.blitz_role_lbl.setText('指定角色：已指定 ✓')
                self.blitz_role_lbl.setStyleSheet('color:#4ade80;font-size:12px;border:none;background:transparent;')
            else:
                self.blitz_role_lbl.setText('指定角色：未指定（请在游戏内点击「指定角色」）')
                self.blitz_role_lbl.setStyleSheet('color:#fbbf24;font-size:12px;border:none;background:transparent;')

            tier_map = {
                0: ('当前档位：仅免费档（未解锁）', '#fbbf24'),
                1: ('当前档位：高级通行证 (Plus) ✓', '#60a5fa'),
                2: ('当前档位：皇家通行证 (Royal) ✓', '#4ade80'),
            }
            t_txt, t_col = tier_map.get(bp['arad_tier'], tier_map[2])
            self.arad_status_lbl.setText(t_txt)
            self.arad_status_lbl.setStyleSheet(f'font-weight:bold;color:{t_col};border:none;background:transparent;')
            self.arad_level_lbl.setText(f"通行等级：Lv.{bp['arad_level']} / 50")

    def _enqueue_and_track(self, action: str, payload: dict, reason: str):
        job_id = core.submit_op(action, payload, reason=reason)
        self._last_job_id = job_id
        self._poll_attempts = 0
        gw = core.gateway()
        if gw is not None:
            self.result_lbl.setText(f'已提交在线操作（{job_id[:8]}），等待网关执行…')
            self.host.statusBar().showMessage(f'已提交：{reason}')
            self._poll_timer.start()
        else:
            self._poll_timer.stop()
            self.result_lbl.setText(
                f'已排队（{job_id[:8]}），当前网关离线；请先在主页启动网关或进入游戏后自动生效。'
            )
            self.host.statusBar().showMessage(f'已排队（网关离线）：{reason}')
        return job_id

    def _poll_receipt(self, job_id: str | None = None):
        target = job_id or self._last_job_id
        if not target:
            self._poll_timer.stop()
            return
        status, data = core.read_job(target)
        if status == 'receipts' and isinstance(data, dict):
            self._poll_timer.stop()
            if data.get('error'):
                err_msg = str(data['error'])
                self.result_lbl.setText(f'操作失败：{err_msg}')
                self.host.statusBar().showMessage(f'活动中心操作失败：{err_msg}')
                QMessageBox.warning(self, '活动中心操作未完成', err_msg)
            elif isinstance(data.get('op_receipt'), dict):
                summary = data['op_receipt'].get('summary') or '操作已完成。'
                self.result_lbl.setText(f'✔ {summary}')
                self.host.statusBar().showMessage(summary)
            else:
                self.result_lbl.setText('✔ 操作已完成。')
            self.refresh_state()
            return
        self._poll_attempts += 1
        if self._poll_attempts >= 24:  # ~12s online wait cap
            self._poll_timer.stop()
            if core.gateway() is None:
                self.result_lbl.setText(f'操作已排队（{target[:8]}），网关当前离线，启动网关后将自动执行。')
            else:
                self.result_lbl.setText(f'操作仍在队列中（{target[:8]}），可稍后点击「刷新状态」确认。')

    def _save_and_sync_policy(self, pol: dict, sync_reason: str, saved_prefix: str):
        try:
            path = core.save_events_policy(pol)
        except ValueError as exc:
            self.result_lbl.setText(str(exc))
            return
        self._policy = pol
        self._policy_exists = True
        gw = core.gateway()
        rid = self.selected_role_id()
        if rid:
            self._enqueue_and_track('refresh_sync', {'character_id': rid}, sync_reason)
        if gw is not None and rid:
            self.result_lbl.setText(f'{saved_prefix}（{path.name}），正在同步在线网关…')
        elif gw is not None:
            self.result_lbl.setText(f'{saved_prefix}（{path.name}），网关已热加载生效！')
        else:
            self.result_lbl.setText(f'{saved_prefix}（{path.name}）；当前网关离线，下次启动网关时自动生效。')
        self.host.statusBar().showMessage(f'{saved_prefix}（{path.name}）。')
        self.refresh_state()

    def save_policy(self):
        pol = self.collect_policy()
        self._save_and_sync_policy(pol, '活动配置保存并实时同步', '活动配置已保存')

    def apply_recommended_preset(self):
        pol = core.default_events_policy(active=True)
        # The generic preset should not reschedule a manually configured season.
        cur = self.collect_policy()
        pol['summer_attendance'] = cur['summer_attendance']
        pol['battle_pass'] = cur['battle_pass']
        for extra_sched in ('halloween_forest', 'spacetime', 'lotus'):
            if extra_sched in cur:
                pol[extra_sched] = cur[extra_sched]
        self._save_and_sync_policy(pol, '一键开启推荐活动并实时同步', '已应用推荐全开预设')
        self._load_policy_into_ui()
        self.refresh_state()

    def _apply_battle_pass_op(self, target: str, unlocked: bool | None = None, tier: int | None = None, level: int | None = None, desc: str = ''):
        if core.account_id() is None:
            raise ValueError('请先在登录页登录账号。')
        payload: dict = {'pass_target': target}
        rid = self.selected_role_id()
        if rid:
            payload['character_id'] = rid
        if unlocked is not None:
            payload['pass_unlocked'] = bool(unlocked)
        if tier is not None:
            payload['pass_tier'] = int(tier)
        if level is not None:
            payload['pass_level'] = int(level)
        self._enqueue_and_track('battle_pass', payload, desc or '通行证管理操作')

    def reset_to_vanilla(self):
        pol = core.default_events_policy(active=False)
        self._save_and_sync_policy(pol, '恢复原版默认活动并实时同步', '已关闭全部活动并恢复原版默认')
        self._load_policy_into_ui()
        self.refresh_state()

    def _toggle_global_drop(self, enable: bool):
        gd, _ = core.load_global_drop(core.DATA)
        gd['global']['enabled'] = bool(enable)
        gd['normal_abyss']['enabled'] = bool(enable)
        gd['lv100_abyss']['enabled'] = bool(enable)
        core.save_global_drop(gd, core.DATA)
        self.result_lbl.setText('已开启全局装备掉落 + 普通/100级智慧的引导深渊掉落！' if enable else '已关闭全局掉落与深渊加成。')
        self.refresh_state()

    def _adjust_mileage(self, mode: str):
        rid = self.selected_role_id()
        if not rid:
            raise ValueError('请先在游戏内创建角色。')
        val = int(self.mileage_adj_spin.value())
        self._enqueue_and_track(
            'currency',
            {'character_id': rid, 'mileage_mode': mode, 'mileage': val},
            f'GM 积分调整 ({mode} {val})',
        )

    def redeem_selected_mileage_item(self):
        rid = self.selected_role_id()
        if not rid:
            raise ValueError('请先在游戏内创建角色。')
        row = self.mileage_table.currentRow()
        if row < 0 or row >= len(core.MILEAGE_SHOP_ITEMS):
            raise ValueError('请先选择一件积分商品。')
        tid, name, cost, qty, _note = core.MILEAGE_SHOP_ITEMS[row]
        if QMessageBox.question(self, '确认积分兑换', f'消耗 {cost} 积分兑换 {name}（×{qty}）？') != QMessageBox.Yes:
            return
        self._enqueue_and_track(
            'mileage_redeem',
            {
                'character_id': rid,
                'mileage_cost': int(cost),
                'reward_items': [{'template': int(tid), 'amount': int(qty)}],
            },
            f'积分商城兑换 {name}',
        )

    def apply_contract(self, kind: int, days: int):
        rid = self.selected_role_id()
        if not rid:
            raise ValueError('请先在游戏内创建角色。')
        label = '全部 8 项契约' if kind == 255 else f'契约 #{kind}'
        action_txt = '关闭' if days == 0 else f'激活/延长 +{days} 天'
        self._enqueue_and_track(
            'contract',
            {'character_id': rid, 'contract_kind': int(kind), 'contract_days': int(days)},
            f'活动中心：{label}{action_txt}',
        )

    def claim_extra_activity(self, spec: dict):
        rid = self.selected_role_id()
        if not rid:
            raise ValueError('请先在游戏内创建角色。')
        pf = spec.get('policy_field')
        chk = self._extra_chks.get(pf) if pf else None
        if chk is not None and not chk.isChecked():
            raise ValueError(f"活动「{spec['title']}」当前处于关闭状态，请先勾选启用。")
        payload = {
            'character_id': rid,
            'activity_key': spec['key'],
            'claim_date': datetime.date.today().isoformat() if spec['per_day'] else '',
            'reward_gold': int(spec['reward_gold']),
            'reward_mileage': int(spec['reward_mileage']),
            'reward_items': list(spec['reward_items']),
            'reward_contracts': list(spec['reward_contracts']),
            'reward_contract_days': int(spec['reward_contract_days']),
        }
        self._enqueue_and_track('activity_claim', payload, f"领取活动：{spec['title']}")
