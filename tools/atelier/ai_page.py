"""Custom AI Control Center (自定义 AI 模块) for Auction AI and Town AI population."""
from __future__ import annotations

from PySide6.QtCore import Qt, QTimer
from PySide6.QtWidgets import (
    QCheckBox,
    QFrame,
    QGridLayout,
    QHBoxLayout,
    QLabel,
    QMessageBox,
    QPushButton,
    QScrollArea,
    QSpinBox,
    QVBoxLayout,
    QWidget,
)

import core


_AUCTION_CAT_NAMES = (
    (14000, '晶体/材料'),
    (13000, '消耗/药剂/人偶'),
    (15000, '卡片/宝珠'),
    (17000, '副职业材料'),
    (33000, '装扮徽章'),
    (31000, '封装称号'),
    (10000, '武器'),
    (11000, '防具'),
    (12000, '首饰'),
    (12500, '特殊装备'),
)


def _scroll_container(widget: QWidget) -> QScrollArea:
    sc = QScrollArea()
    sc.setWidgetResizable(True)
    sc.setFrameShape(QFrame.NoFrame)
    sc.viewport().setObjectName('AIScrollViewport')
    sc.setStyleSheet(
        'QScrollArea{background:transparent;border:none;}'
        'QWidget#AIScrollViewport{background:transparent;}'
    )
    widget.setObjectName('AIScrollBody')
    widget.setStyleSheet('QWidget#AIScrollBody{background:transparent;}')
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


class AICenterPage(QWidget):
    """Unified launcher module for configuring Auction AI market supply and Town AI population."""

    def __init__(self, host):
        super().__init__(host)
        self.host = host
        self._policy: dict = core.default_ai_policy('default')
        self._policy_exists: bool = False
        self._last_job_id: str = ''
        self._poll_attempts: int = 0
        self._poll_timer = QTimer(self)
        self._poll_timer.setInterval(500)
        self._poll_timer.timeout.connect(self._poll_receipt)

        self._build_ui()
        self._load_policy_into_ui()
        self.refresh_state()

    def _build_ui(self):
        root = QVBoxLayout(self)
        root.setContentsMargins(20, 16, 20, 14)
        root.setSpacing(10)

        # Header
        top = QHBoxLayout()
        title_box = QVBoxLayout()
        title_box.setSpacing(2)
        t = QLabel('自定义 AI 模块')
        t.setObjectName('TitleLabel')
        sub = QLabel('自定义拍卖行 AI 出售物品目标数量、自动扫货规则，以及城镇同图 AI 冒险家数量、移动与等级分布，保存后在线热生效')
        sub.setObjectName('SubLabel')
        title_box.addWidget(t)
        title_box.addWidget(sub)
        top.addLayout(title_box, 1)

        refresh_btn = QPushButton('刷新状态')
        refresh_btn.setObjectName('DarkBtn')
        refresh_btn.clicked.connect(self.activate)
        top.addWidget(refresh_btn)
        root.addLayout(top)

        # KPI Row
        kpi_row = QHBoxLayout()
        kpi_row.setSpacing(10)
        b1, self.badge_state = _make_badge('AI 配置状态', '默认配置（未自定义）', '#cbd5e1')
        b2, self.badge_auction_ai = _make_badge('拍卖行 AI 在售', '0 件（目标 520）', '#ffe285')
        b3, self.badge_auction_total = _make_badge('拍卖行总挂单 (玩家 / AI)', '0（0 / 0）', '#60a5fa')
        b4, self.badge_town_ai = _make_badge('城镇单区 AI 数量', '5 名/区', '#4ade80')
        for b in (b1, b2, b3, b4):
            kpi_row.addWidget(b, 1)
        root.addLayout(kpi_row)

        # Scrollable cards
        inner = QWidget()
        body = QVBoxLayout(inner)
        body.setContentsMargins(4, 4, 4, 4)
        body.setSpacing(12)

        # Card 1: Auction AI
        c1, l1 = _make_card(
            '拍卖行 AI 出售与市场维护（全品类按目录规模配额铺货）',
            '最高支持 20,000 件在售 AI 挂单，按真实可交易词条（全武器/防具/首饰/特殊/称号/卡片/徽章/消耗品/材料）比例自动铺货，同时保留玩家 1,200 个独立挂单位',
        )
        g1 = QGridLayout()
        g1.setHorizontalSpacing(14)
        g1.setVerticalSpacing(8)

        self.auc_enable_chk = QCheckBox('开启拍卖行 AI 自动铺货与市场巡检')
        self.auc_target_spin = QSpinBox()
        self.auc_target_spin.setRange(0, 20000)
        self.auc_target_spin.setSingleStep(500)
        self.auc_target_spin.setSuffix(' 件在售')

        auc_preset_row = QHBoxLayout()
        auc_preset_row.setSpacing(6)
        auc_preset_row.addWidget(self.auc_target_spin)
        for val, label in (
            (520, '默认 520'),
            (2000, '丰富 2000'),
            (6000, '海量 6000'),
            (12000, '超大 12000'),
            (20000, '最大满载 20000'),
        ):
            b = QPushButton(label)
            b.setObjectName('DarkBtn')
            b.clicked.connect(lambda checked=False, v=val: (self.auc_enable_chk.setChecked(True), self.auc_target_spin.setValue(v)))
            auc_preset_row.addWidget(b)
        auc_preset_row.addStretch()

        self.auc_per_tmpl_spin = QSpinBox()
        self.auc_per_tmpl_spin.setRange(1, 50)
        self.auc_per_tmpl_spin.setSuffix(' 件/同模板')

        self.auc_buy_chk = QCheckBox('开启 AI 自动购买玩家合理价上架物品')
        self.auc_buy_pct_spin = QSpinBox()
        self.auc_buy_pct_spin.setRange(80, 200)
        self.auc_buy_pct_spin.setSingleStep(5)
        self.auc_buy_pct_spin.setSuffix(' % 基准价以内')

        self.auc_turnover_chk = QCheckBox('开启 AI 商人间周期流转成交（动态维持成交历史与参考价）')

        g1.addWidget(self.auc_enable_chk, 0, 0, 1, 3)
        g1.addWidget(QLabel('AI 出售物品目标数量:'), 1, 0)
        g1.addLayout(auc_preset_row, 1, 1, 1, 2)
        g1.addWidget(QLabel('同种物品最大 AI 挂单数:'), 2, 0)
        g1.addWidget(self.auc_per_tmpl_spin, 2, 1)
        g1.addWidget(QLabel('（高总量时自动放宽以达到目标总量）'), 2, 2)
        g1.addWidget(self.auc_buy_chk, 3, 0, 1, 1)
        g1.addWidget(QLabel('AI 收购最高溢价:'), 3, 1)
        g1.addWidget(self.auc_buy_pct_spin, 3, 2)
        g1.addWidget(self.auc_turnover_chk, 4, 0, 1, 3)
        l1.addLayout(g1)

        self.auc_dist_lbl = QLabel('当前拍卖行分布：暂无数据')
        self.auc_dist_lbl.setWordWrap(True)
        self.auc_dist_lbl.setStyleSheet('font-size:11px;color:#b8ad99;border:none;background:transparent;')
        l1.addWidget(self.auc_dist_lbl)
        body.addWidget(c1)

        # Card 2: Town AI
        c2, l2 = _make_card(
            '城镇 AI 玩家数量与行为设置（切图 / 热同步即时刷新）',
            '控制非赛丽亚房间内的城镇 AI 冒险家人数、自动走动频率及随机生成等级区间；已加入队伍的 AI 队友不受人数裁剪影响',
        )
        g2 = QGridLayout()
        g2.setHorizontalSpacing(14)
        g2.setVerticalSpacing(8)

        self.town_enable_chk = QCheckBox('开启城镇路人 AI 玩家生成（仅非赛丽亚房间生效）')
        self.town_pop_spin = QSpinBox()
        self.town_pop_spin.setRange(0, 30)
        self.town_pop_spin.setSuffix(' 名/区')

        town_preset_row = QHBoxLayout()
        town_preset_row.setSpacing(6)
        town_preset_row.addWidget(self.town_pop_spin)
        for val, label in ((0, '关闭 0'), (5, '标准 5'), (12, '热闹 12'), (20, '繁华 20'), (30, '爆满 30')):
            b = QPushButton(label)
            b.setObjectName('DarkBtn')
            b.clicked.connect(lambda checked=False, v=val: (
                self.town_enable_chk.setChecked(v > 0),
                self.town_pop_spin.setValue(v),
            ))
            town_preset_row.addWidget(b)
        town_preset_row.addStretch()

        self.town_move_chk = QCheckBox('允许城镇 AI 在可行走区域内自动走动')
        self.town_move_spin = QSpinBox()
        self.town_move_spin.setRange(1, 8)
        self.town_move_spin.setSuffix(' 名/次移动')

        self.town_min_lv_spin = QSpinBox()
        self.town_min_lv_spin.setRange(1, 100)
        self.town_min_lv_spin.setPrefix('Lv.')
        self.town_max_lv_spin = QSpinBox()
        self.town_max_lv_spin.setRange(1, 100)
        self.town_max_lv_spin.setPrefix('Lv.')

        lv_row = QHBoxLayout()
        lv_row.setSpacing(8)
        lv_row.addWidget(self.town_min_lv_spin)
        lv_row.addWidget(QLabel('~'))
        lv_row.addWidget(self.town_max_lv_spin)
        lv_row.addStretch()

        g2.addWidget(self.town_enable_chk, 0, 0, 1, 3)
        g2.addWidget(QLabel('单个城镇区域 AI 数量:'), 1, 0)
        g2.addLayout(town_preset_row, 1, 1, 1, 2)
        g2.addWidget(self.town_move_chk, 2, 0, 1, 1)
        g2.addWidget(QLabel('单轮走动人数上限:'), 2, 1)
        g2.addWidget(self.town_move_spin, 2, 2)
        g2.addWidget(QLabel('新生成 AI 等级范围:'), 3, 0)
        g2.addLayout(lv_row, 3, 1, 1, 2)
        l2.addLayout(g2)
        body.addWidget(c2)

        body.addStretch()
        root.addWidget(_scroll_container(inner), 1)

        # Bottom Action Bar
        bar = QHBoxLayout()
        bar.setSpacing(8)
        self.save_btn = QPushButton('保存 AI 配置并热生效')
        self.save_btn.setObjectName('GoldBtn')
        self.save_btn.clicked.connect(self.save_policy)

        self.preset_max_btn = QPushButton('最大满载预设 (20000在售)')
        self.preset_max_btn.setObjectName('DarkBtn')
        self.preset_max_btn.clicked.connect(self.apply_max_preset)

        self.preset_lively_btn = QPushButton('热闹预设 (2000+15AI)')
        self.preset_lively_btn.setObjectName('DarkBtn')
        self.preset_lively_btn.clicked.connect(self.apply_lively_preset)

        self.reset_default_btn = QPushButton('恢复默认 (520+5)')
        self.reset_default_btn.setObjectName('DarkBtn')
        self.reset_default_btn.clicked.connect(self.reset_to_default)

        self.result_lbl = QLabel('提示：修改后点击「保存 AI 配置并热生效」立即写入 ai_policy.json 并同步在线网关。')
        self.result_lbl.setStyleSheet('color:#d4c7ac;font-size:12px;')
        self.result_lbl.setWordWrap(True)

        bar.addWidget(self.save_btn)
        bar.addWidget(self.preset_max_btn)
        bar.addWidget(self.preset_lively_btn)
        bar.addWidget(self.reset_default_btn)
        bar.addWidget(self.result_lbl, 1)
        root.addLayout(bar)

    def activate(self):
        self._load_policy_into_ui()
        self.refresh_state()

    def _load_policy_into_ui(self):
        self._policy, self._policy_exists = core.load_ai_policy()
        auc = self._policy.get('auction') or {}
        self.auc_enable_chk.setChecked(bool(auc.get('enabled', True)))
        self.auc_target_spin.setValue(int(auc.get('target_listings', 520)))
        self.auc_per_tmpl_spin.setValue(int(auc.get('max_per_template', 2)))
        self.auc_buy_chk.setChecked(bool(auc.get('buy_player_offers', True)))
        self.auc_buy_pct_spin.setValue(int(auc.get('buy_max_price_pct', 120)))
        self.auc_turnover_chk.setChecked(bool(auc.get('bot_turnover_enabled', True)))

        town = self._policy.get('town') or {}
        self.town_enable_chk.setChecked(bool(town.get('enabled', True)))
        self.town_pop_spin.setValue(int(town.get('area_population', 5)))
        self.town_move_chk.setChecked(bool(town.get('movement_enabled', True)))
        self.town_move_spin.setValue(int(town.get('max_moving_per_tick', 2)))
        self.town_min_lv_spin.setValue(int(town.get('min_level', 20)))
        self.town_max_lv_spin.setValue(int(town.get('max_level', 100)))

    def collect_policy(self) -> dict:
        return {
            'version': 1,
            'auction': {
                'enabled': self.auc_enable_chk.isChecked(),
                'target_listings': int(self.auc_target_spin.value()),
                'max_per_template': int(self.auc_per_tmpl_spin.value()),
                'buy_player_offers': self.auc_buy_chk.isChecked(),
                'buy_max_price_pct': int(self.auc_buy_pct_spin.value()),
                'bot_turnover_enabled': self.auc_turnover_chk.isChecked(),
            },
            'town': {
                'enabled': self.town_enable_chk.isChecked(),
                'area_population': int(self.town_pop_spin.value()),
                'movement_enabled': self.town_move_chk.isChecked(),
                'max_moving_per_tick': int(self.town_move_spin.value()),
                'min_level': int(self.town_min_lv_spin.value()),
                'max_level': int(self.town_max_lv_spin.value()),
            },
        }

    def refresh_state(self):
        ui_pol = self.collect_policy()
        dirty = self._policy_exists and (ui_pol != self._policy)
        if self._policy_exists:
            txt = '已启用自定义 AI' + (' · 有未保存修改' if dirty else '')
            col = '#fbbf24' if dirty else '#4ade80'
        else:
            txt = '默认配置（未自定义）'
            col = '#cbd5e1'
        self.badge_state.setText(txt)
        self.badge_state.setStyleSheet(f'font-size:15px;font-weight:bold;color:{col};border:none;background:transparent;')

        stats = core.auction_market_stats()
        auc = ui_pol['auction']
        target = auc['target_listings'] if auc['enabled'] else 0
        self.badge_auction_ai.setText(f"{stats['bot']:,} 件（目标 {target:,}）")
        self.badge_auction_total.setText(f"{stats['total']:,}（{stats['player']:,} / {stats['bot']:,}）")

        town = ui_pol['town']
        pop = town['area_population'] if town['enabled'] else 0
        self.badge_town_ai.setText(f'{pop} 名/区' if pop > 0 else '已关闭 (0 名/区)')

        cats = stats.get('categories') or {}
        if stats['bot'] > 0 and cats:
            parts = [f'{label} {cats.get(cid, 0)}' for cid, label in _AUCTION_CAT_NAMES if cats.get(cid, 0) > 0]
            self.auc_dist_lbl.setText('当前数据库在售 AI 品类分布：' + ' · '.join(parts))
        else:
            self.auc_dist_lbl.setText('当前数据库在售 AI 品类分布：暂无在售 AI 挂单（启动网关并开启拍卖行 AI 后自动铺货）')

    def _enqueue_refresh_sync(self, reason: str):
        roles = core.roles()
        if not roles or core.gateway() is None:
            return ''
        rid = int(roles[0][0])
        job_id = core.submit_op('refresh_sync', {'character_id': rid}, reason=reason)
        self._last_job_id = job_id
        self._poll_attempts = 0
        self._poll_timer.start()
        return job_id

    def _poll_receipt(self):
        target = self._last_job_id
        if not target:
            self._poll_timer.stop()
            return
        status, data = core.read_job(target)
        if status == 'receipts' and isinstance(data, dict):
            self._poll_timer.stop()
            if data.get('error'):
                err = str(data['error'])
                self.result_lbl.setText(f'在线同步失败：{err}')
                QMessageBox.warning(self, 'AI 同步未完成', err)
            else:
                self.result_lbl.setText('✔ AI 配置已同步到在线网关（城镇与拍卖行已刷新）')
                self.host.statusBar().showMessage('自定义 AI 配置已热生效。')
            self.refresh_state()
            return
        self._poll_attempts += 1
        if self._poll_attempts >= 24:
            self._poll_timer.stop()
            self.result_lbl.setText('AI 配置已保存（网关仍在处理或已排队刷新）。')

    def _save_and_sync(self, pol: dict, saved_prefix: str):
        try:
            path = core.save_ai_policy(pol)
        except ValueError as exc:
            self.result_lbl.setText(str(exc))
            QMessageBox.warning(self, 'AI 配置无效', str(exc))
            return
        self._policy = pol
        self._policy_exists = True
        job_id = self._enqueue_refresh_sync('自定义 AI 配置保存并实时同步')
        if job_id:
            self.result_lbl.setText(f'{saved_prefix}（{path.name}），正在同步在线网关…')
        elif core.gateway() is not None:
            self.result_lbl.setText(f'{saved_prefix}（{path.name}），将在下一轮巡检或切图时生效。')
        else:
            self.result_lbl.setText(f'{saved_prefix}（{path.name}）；当前网关离线，下次启动网关时自动生效。')
        self.host.statusBar().showMessage(f'{saved_prefix}（{path.name}）。')
        self.refresh_state()

    def save_policy(self):
        pol = self.collect_policy()
        self._save_and_sync(pol, 'AI 配置已保存')

    def apply_lively_preset(self):
        pol = core.default_ai_policy('lively')
        self._save_and_sync(pol, '已应用热闹大服预设')
        self._load_policy_into_ui()
        self.refresh_state()

    def apply_max_preset(self):
        pol = core.default_ai_policy('max')
        self._save_and_sync(pol, '已应用最大满载预设')
        self._load_policy_into_ui()
        self.refresh_state()

    def reset_to_default(self):
        pol = core.default_ai_policy('default')
        self._save_and_sync(pol, '已恢复默认 AI 设置')
        self._load_policy_into_ui()
        self.refresh_state()
