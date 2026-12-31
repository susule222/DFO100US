"""Global Monster HP Customization Page (全局血量设置) supporting arbitrary dungeon difficulties."""
from __future__ import annotations

from PySide6.QtCore import QSignalBlocker, Qt
from PySide6.QtWidgets import (
    QCheckBox,
    QComboBox,
    QDoubleSpinBox,
    QFrame,
    QGridLayout,
    QHBoxLayout,
    QLabel,
    QLineEdit,
    QListWidget,
    QListWidgetItem,
    QMessageBox,
    QPushButton,
    QScrollArea,
    QSpinBox,
    QVBoxLayout,
    QWidget,
)

import core

_STANDARD_IDS = {k for k, _ in core.HP_STANDARD_DIFFS}

_DIFF_ACCENTS = {
    'default': '#e6be63',
    '0': '#94a3b8',
    '1': '#38bdf8',
    '2': '#a78bfa',
    '3': '#f59e0b',
    '4': '#f43f5e',
    '5': '#fb923c',
}

_TIER_META = (
    ('normal', '普通小怪', '#93c5fd', '副本常规小怪与召唤怪'),
    ('elite', '精英 / 绿名 / 冠军', '#c4b5fd', '绿名、冠军及稀有精英怪'),
    ('boss', '领主 / Boss', '#fca5a5', '房间领主与剧情/AI 领主'),
)


def _format_hp_cn(val: float) -> str:
    n = int(round(val))
    if n >= 100_000_000:
        return f'{n / 100_000_000:.2f} 亿'.replace('.00 ', ' ')
    if n >= 10_000:
        return f'{n / 10_000:.2f} 万'.replace('.00 ', ' ')
    return f'{n:,} 血'


def _format_mult(val: float) -> str:
    v = float(val)
    txt = f'{v:.3f}'.rstrip('0').rstrip('.')
    return f'{txt}x'


def _rule_summary(rule: dict) -> str:
    if not rule.get('enabled', True):
        return '原版（未覆盖）'
    if rule.get('mode') == 'fixed':
        fn = int(rule.get('normal_fixed', 1))
        fe = int(rule.get('elite_fixed', fn))
        fb = int(rule.get('boss_fixed', fn))
        if fn == fe == fb:
            return f'固定 {_format_hp_cn(fn)}'
        return f'固定 {_format_hp_cn(fn)} / {_format_hp_cn(fe)} / {_format_hp_cn(fb)}'
    mn = float(rule.get('normal_mult', 1.0))
    me = float(rule.get('elite_mult', mn))
    mb = float(rule.get('boss_mult', mn))
    if abs(mn - me) < 1e-6 and abs(mn - mb) < 1e-6:
        return f'倍率 {_format_mult(mn)}'
    return f'{_format_mult(mn)} / {_format_mult(me)} / {_format_mult(mb)}'


def _make_card(title: str, subtitle: str = '') -> tuple[QFrame, QVBoxLayout]:
    card = QFrame()
    card.setObjectName('PanelCard')
    lay = QVBoxLayout(card)
    lay.setContentsMargins(15, 12, 15, 12)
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
    v.setStyleSheet(f'font-size:14px;font-weight:bold;color:{color};border:none;background:transparent;')
    lay.addWidget(t)
    lay.addWidget(v)
    return box, v


def _chip_button(text: str, action) -> QPushButton:
    b = QPushButton(text)
    b.setCursor(Qt.PointingHandCursor)
    b.setStyleSheet(
        'QPushButton{background:qlineargradient(x1:0,y1:0,x2:0,y2:1,'
        'stop:0 rgba(40,32,60,0.78),stop:1 rgba(20,17,34,0.84));color:#ede0c4;'
        'border:1px solid rgba(228,188,86,0.34);border-radius:7px;'
        'padding:4px 9px;font-size:11px;font-weight:bold;}'
        'QPushButton:hover{background:qlineargradient(x1:0,y1:0,x2:0,y2:1,'
        'stop:0 rgba(88,64,34,0.90),stop:1 rgba(48,34,20,0.92));border-color:#ffdc5e;color:#fff0ad;}'
    )
    b.clicked.connect(lambda checked=False: action())
    return b


def _scroll_container(widget: QWidget) -> QScrollArea:
    sc = QScrollArea()
    sc.setWidgetResizable(True)
    sc.setFrameShape(QFrame.NoFrame)
    sc.viewport().setObjectName('HPScrollViewport')
    sc.setStyleSheet(
        'QScrollArea{background:transparent;border:none;}'
        'QWidget#HPScrollViewport{background:transparent;}'
    )
    widget.setObjectName('HPScrollBody')
    widget.setStyleSheet('QWidget#HPScrollBody{background:transparent;}')
    sc.setWidget(widget)
    return sc


class GlobalHPPage(QWidget):
    """Launcher page for configuring global monster HP multipliers or fixed HP across any difficulty."""

    def __init__(self, host):
        super().__init__(host)
        self.host = host
        self._policy: dict = core.default_global_hp('vanilla')
        self._policy_exists: bool = False
        self._selected_key: str = 'default'
        self._dirty: bool = False
        self._updating_ui: bool = False
        self._last_ini_path: str = ''

        self._build_ui()
        self.activate()

    def _build_ui(self):
        root = QVBoxLayout(self)
        root.setContentsMargins(20, 16, 20, 14)
        root.setSpacing(10)

        # Header
        top = QHBoxLayout()
        title_box = QVBoxLayout()
        title_box.setSpacing(2)
        t = QLabel('全局血量自定义')
        t.setObjectName('TitleLabel')
        sub = QLabel('支持任意地下城难度（普通/冒险/勇士/王者/噩梦/特殊及自定义难度 ID 0..255）的怪物血量倍率与固定血量，保存后游戏内进图/切房实时热生效')
        sub.setObjectName('SubLabel')
        sub.setWordWrap(True)
        title_box.addWidget(t)
        title_box.addWidget(sub)
        top.addLayout(title_box, 1)

        refresh_btn = QPushButton('刷新配置')
        refresh_btn.setObjectName('DarkBtn')
        refresh_btn.clicked.connect(self.activate)
        top.addWidget(refresh_btn)

        self.save_btn = QPushButton('保存并热生效')
        self.save_btn.setObjectName('GoldBtn')
        self.save_btn.clicked.connect(self.save_policy)
        top.addWidget(self.save_btn)
        root.addLayout(top)

        # Status badges
        badge_row = QHBoxLayout()
        badge_row.setSpacing(10)
        b1, self.badge_enabled = _make_badge('全局开关', '未启用（原版）', '#94a3b8')
        b2, self.badge_scope = _make_badge('生效模式', '按难度独立配置', '#ffe285')
        b3, self.badge_count = _make_badge('已配置难度', '6 个标准 + 兜底', '#93c5fd')
        b4, self.badge_sync = _make_badge('客户端热同步', '未写入', '#cbd5e1')
        for b in (b1, b2, b3, b4):
            badge_row.addWidget(b, 1)
        root.addLayout(badge_row)

        # Scrollable main body
        body = QWidget()
        body_lay = QVBoxLayout(body)
        body_lay.setContentsMargins(0, 0, 4, 4)
        body_lay.setSpacing(10)

        # Global controls & presets card
        gcard, glay = _make_card('全局控制与快捷预设', '开启后按下方规则即时作用于游戏内新生成的敌方单位（不会影响玩家自身、友方 NPC 与组队 AI 队友）。')
        row1 = QHBoxLayout()
        row1.setSpacing(14)
        self.master_chk = QCheckBox('启用全局血量自定义')
        self.master_chk.setStyleSheet('font-size:13px;font-weight:bold;color:#ffe285;')
        self.master_chk.toggled.connect(self._on_global_changed)
        row1.addWidget(self.master_chk)

        row1.addWidget(QLabel('生效范围:'))
        self.scope_combo = QComboBox()
        self.scope_combo.addItem('按难度分别自定义（未列难度走兜底规则）', 'per_difficulty')
        self.scope_combo.addItem('全难度统一覆盖（所有难度共用兜底规则）', 'unified')
        self.scope_combo.setMinimumWidth(250)
        self.scope_combo.currentIndexChanged.connect(self._on_global_changed)
        row1.addWidget(self.scope_combo)

        row1.addWidget(QLabel('最低血量保护:'))
        self.min_hp_spin = QSpinBox()
        self.min_hp_spin.setRange(1, 999_999_999)
        self.min_hp_spin.setValue(1)
        self.min_hp_spin.setSuffix(' 血')
        self.min_hp_spin.setMinimumWidth(110)
        self.min_hp_spin.valueChanged.connect(self._on_global_changed)
        row1.addWidget(self.min_hp_spin)
        row1.addStretch(1)
        glay.addLayout(row1)

        row2 = QHBoxLayout()
        row2.setSpacing(12)
        self.summons_chk = QCheckBox('同时生效于召唤怪/增援怪')
        self.summons_chk.toggled.connect(self._on_global_changed)
        row2.addWidget(self.summons_chk)

        self.ai_enemy_chk = QCheckBox('同时生效于敌方 AI 冒险家/领主')
        self.ai_enemy_chk.toggled.connect(self._on_global_changed)
        row2.addWidget(self.ai_enemy_chk)

        row2.addStretch(1)
        preset_lbl = QLabel('快捷预设:')
        preset_lbl.setStyleSheet('color:#d8cbb2;font-size:12px;border:none;background:transparent;')
        row2.addWidget(preset_lbl)
        for label, key in (
            ('原版 1.0x', 'vanilla'),
            ('爽快割草', 'easy'),
            ('一刀秒杀 (1血)', 'oneshot'),
            ('高难挑战', 'hardcore'),
            ('地狱团本', 'hell_raid'),
        ):
            row2.addWidget(_chip_button(label, lambda k=key: self.apply_preset(k)))
        glay.addLayout(row2)
        body_lay.addWidget(gcard)

        # Two-column split: left difficulty list, right rule editor
        split = QHBoxLayout()
        split.setSpacing(12)

        # Left panel
        lcard, llay = _make_card('难度列表（支持任意 ID 0..255）', '选中左侧难度即可单独修改其普通 / 精英 / 领主血量规则；未列出的难度自动采用「通用兜底」。')
        lcard.setFixedWidth(345)
        self.diff_list = QListWidget()
        self.diff_list.setMinimumHeight(290)
        self.diff_list.setStyleSheet(
            'QListWidget{background:rgba(12,10,20,0.88);border:1px solid rgba(212,175,55,0.30);'
            'border-radius:8px;padding:4px;font-size:12px;}'
            'QListWidget::item{padding:7px 9px;border-radius:6px;margin-bottom:2px;}'
            'QListWidget::item:selected{background:rgba(212,175,55,0.28);color:#fff2b2;'
            'border:1px solid rgba(245,204,96,0.65);}'
        )
        self.diff_list.currentItemChanged.connect(self._on_diff_selected)
        llay.addWidget(self.diff_list, 1)

        add_box = QGridLayout()
        add_box.setHorizontalSpacing(6)
        add_box.setVerticalSpacing(6)
        self.add_id_spin = QSpinBox()
        self.add_id_spin.setRange(0, 255)
        self.add_id_spin.setValue(6)
        self.add_id_spin.setPrefix('ID ')
        self.add_name_edit = QLineEdit()
        self.add_name_edit.setPlaceholderText('自定义难度名称（可选）')
        self.add_diff_btn = QPushButton('+ 添加难度')
        self.add_diff_btn.setObjectName('DarkBtn')
        self.add_diff_btn.clicked.connect(self._on_add_custom_diff)
        add_box.addWidget(self.add_id_spin, 0, 0)
        add_box.addWidget(self.add_name_edit, 0, 1)
        add_box.addWidget(self.add_diff_btn, 0, 2)
        llay.addLayout(add_box)

        self.del_diff_btn = QPushButton('删除所选自定义难度')
        self.del_diff_btn.setObjectName('DarkBtn')
        self.del_diff_btn.clicked.connect(self._on_delete_custom_diff)
        self.del_diff_btn.setEnabled(False)
        llay.addWidget(self.del_diff_btn)
        split.addWidget(lcard)

        # Right panel
        rcard, rlay = _make_card('当前所选难度血量配置')
        hdr_row = QHBoxLayout()
        hdr_row.setSpacing(10)
        self.sel_badge = QLabel('通用兜底 · 全部其他难度')
        self.sel_badge.setStyleSheet(
            'font-size:13px;font-weight:bold;color:#ffe48a;'
            'background:rgba(230,190,99,0.16);border:1px solid rgba(230,190,99,0.48);'
            'border-radius:7px;padding:4px 10px;'
        )
        hdr_row.addWidget(self.sel_badge)

        self.rule_enable_chk = QCheckBox('启用此难度覆盖')
        self.rule_enable_chk.setStyleSheet('font-size:12px;font-weight:bold;color:#f5efe3;')
        self.rule_enable_chk.toggled.connect(self._on_rule_changed)
        hdr_row.addWidget(self.rule_enable_chk)
        hdr_row.addStretch(1)

        hdr_row.addWidget(QLabel('计算模式:'))
        self.mode_combo = QComboBox()
        self.mode_combo.addItem('倍率模式（原版血量 × 倍率）', 'multiplier')
        self.mode_combo.addItem('固定血量模式（强制设为指定值）', 'fixed')
        self.mode_combo.setMinimumWidth(220)
        self.mode_combo.currentIndexChanged.connect(self._on_mode_changed)
        hdr_row.addWidget(self.mode_combo)
        rlay.addLayout(hdr_row)

        # Tier rows
        self._tier_widgets: dict[str, dict] = {}
        tiers_wrap = QVBoxLayout()
        tiers_wrap.setSpacing(8)
        for tkey, ttitle, tcolor, tdesc in _TIER_META:
            tbox = QFrame()
            tbox.setStyleSheet(
                'QFrame{background:rgba(16,13,26,0.78);border:1px solid rgba(212,175,55,0.24);border-radius:9px;}'
            )
            tlay = QVBoxLayout(tbox)
            tlay.setContentsMargins(14, 10, 14, 10)
            tlay.setSpacing(6)

            thdr = QHBoxLayout()
            name_lbl = QLabel(ttitle)
            name_lbl.setStyleSheet(f'font-size:13px;font-weight:bold;color:{tcolor};border:none;background:transparent;')
            desc_lbl = QLabel(tdesc)
            desc_lbl.setStyleSheet('font-size:11px;color:#9f9686;border:none;background:transparent;')
            hint_lbl = QLabel('= 100.0%')
            hint_lbl.setStyleSheet('font-size:12px;font-weight:bold;color:#ffe285;border:none;background:transparent;')
            thdr.addWidget(name_lbl)
            thdr.addWidget(desc_lbl)
            thdr.addStretch(1)
            thdr.addWidget(hint_lbl)
            tlay.addLayout(thdr)

            # Multiplier controls
            m_row = QWidget()
            m_lay = QHBoxLayout(m_row)
            m_lay.setContentsMargins(0, 0, 0, 0)
            m_lay.setSpacing(6)
            m_spin = QDoubleSpinBox()
            m_spin.setRange(core.HP_MIN_MULT, core.HP_MAX_MULT)
            m_spin.setDecimals(3)
            m_spin.setSingleStep(0.1)
            m_spin.setValue(1.0)
            m_spin.setSuffix(' 倍')
            m_spin.setMinimumWidth(135)
            m_spin.valueChanged.connect(self._on_rule_changed)
            m_lay.addWidget(m_spin)
            for mv in (0.1, 0.5, 1.0, 2.0, 5.0, 10.0, 50.0):
                lbl = f'{mv:g}x'
                m_lay.addWidget(_chip_button(lbl, lambda k=tkey, v=mv: self._set_tier_mult(k, v)))
            m_lay.addStretch(1)
            tlay.addWidget(m_row)

            # Fixed HP controls
            f_row = QWidget()
            f_lay = QHBoxLayout(f_row)
            f_lay.setContentsMargins(0, 0, 0, 0)
            f_lay.setSpacing(6)
            f_spin = QDoubleSpinBox()
            f_spin.setRange(1, core.HP_MAX_FIXED)
            f_spin.setDecimals(0)
            f_spin.setSingleStep(10000)
            f_spin.setValue(100000)
            f_spin.setSuffix(' 血')
            f_spin.setMinimumWidth(165)
            f_spin.valueChanged.connect(self._on_rule_changed)
            f_lay.addWidget(f_spin)
            for flbl, fv in (
                ('1 血', 1),
                ('10万', 100_000),
                ('100万', 1_000_000),
                ('1000万', 10_000_000),
                ('1亿', 100_000_000),
                ('10亿', 1_000_000_000),
            ):
                f_lay.addWidget(_chip_button(flbl, lambda k=tkey, v=fv: self._set_tier_fixed(k, v)))
            f_lay.addStretch(1)
            f_row.setVisible(False)
            tlay.addWidget(f_row)

            tiers_wrap.addWidget(tbox)
            self._tier_widgets[tkey] = {
                'mult_row': m_row,
                'mult_spin': m_spin,
                'fixed_row': f_row,
                'fixed_spin': f_spin,
                'hint': hint_lbl,
            }
        rlay.addLayout(tiers_wrap)

        # Bottom convenience actions inside rule card
        act_row = QHBoxLayout()
        act_row.setSpacing(8)
        sync_tiers_btn = QPushButton('三档统一（按普通小怪）')
        sync_tiers_btn.setObjectName('DarkBtn')
        sync_tiers_btn.clicked.connect(self._on_sync_tiers)
        copy_all_btn = QPushButton('复制到全部已列难度')
        copy_all_btn.setObjectName('DarkBtn')
        copy_all_btn.clicked.connect(self._on_copy_to_all)
        act_row.addWidget(sync_tiers_btn)
        act_row.addWidget(copy_all_btn)
        act_row.addStretch(1)
        rlay.addLayout(act_row)

        self.preview_lbl = QLabel('')
        self.preview_lbl.setWordWrap(True)
        self.preview_lbl.setStyleSheet(
            'font-size:11px;color:#cfc2a8;background:rgba(12,10,20,0.65);'
            'border:1px solid rgba(212,175,55,0.22);border-radius:7px;padding:7px 10px;'
        )
        rlay.addWidget(self.preview_lbl)
        rlay.addStretch(1)

        split.addWidget(rcard, 1)
        body_lay.addLayout(split)
        body_lay.addStretch(1)
        root.addWidget(_scroll_container(body), 1)

    def _current_rule(self) -> dict:
        if self._selected_key == 'default':
            return self._policy['default_rule']
        return self._policy['difficulties'].setdefault(
            self._selected_key,
            core.default_hp_rule(label=f'难度 {self._selected_key}'),
        )

    def activate(self):
        cfg, exists = core.load_global_hp()
        self._policy = cfg
        self._policy_exists = exists
        self._dirty = False
        cdir = core.pre.client_dir()
        ini_p = (cdir / 'global_hp.ini') if (cdir and cdir.is_dir()) else None
        self._last_ini_path = str(ini_p) if (ini_p and ini_p.is_file()) else ''
        if self._selected_key != 'default' and self._selected_key not in self._policy['difficulties']:
            self._selected_key = 'default'
        self._sync_ui_from_policy()

    def _sync_ui_from_policy(self):
        self._updating_ui = True
        try:
            with QSignalBlocker(self.master_chk):
                self.master_chk.setChecked(bool(self._policy['enabled']))
            with QSignalBlocker(self.scope_combo):
                idx = self.scope_combo.findData(self._policy['scope_mode'])
                self.scope_combo.setCurrentIndex(max(0, idx))
            with QSignalBlocker(self.min_hp_spin):
                self.min_hp_spin.setValue(int(min(999_999_999, self._policy['min_hp'])))
            with QSignalBlocker(self.summons_chk):
                self.summons_chk.setChecked(bool(self._policy['affect_summons']))
            with QSignalBlocker(self.ai_enemy_chk):
                self.ai_enemy_chk.setChecked(bool(self._policy['affect_ai_enemies']))
            self._rebuild_diff_list()
            self._sync_rule_editor()
            self._update_badges()
        finally:
            self._updating_ui = False

    def _rebuild_diff_list(self):
        with QSignalBlocker(self.diff_list):
            self.diff_list.clear()
            def_item = QListWidgetItem(f'★ 通用兜底（全部其他难度）   [{_rule_summary(self._policy["default_rule"])}]')
            def_item.setData(Qt.UserRole, 'default')
            self.diff_list.addItem(def_item)

            target_row = 0
            keys = sorted(self._policy['difficulties'].keys(), key=lambda k: int(k))
            for idx, key in enumerate(keys, start=1):
                rule = self._policy['difficulties'][key]
                lbl = rule.get('label') or f'难度 {key}'
                prefix = '' if key in _STANDARD_IDS else '[自定义] '
                item = QListWidgetItem(f'{key} · {prefix}{lbl}   [{_rule_summary(rule)}]')
                item.setData(Qt.UserRole, key)
                self.diff_list.addItem(item)
                if key == self._selected_key:
                    target_row = idx
            self.diff_list.setCurrentRow(target_row)

    def _refresh_list_texts(self):
        for row in range(self.diff_list.count()):
            item = self.diff_list.item(row)
            key = item.data(Qt.UserRole)
            if key == 'default':
                item.setText(f'★ 通用兜底（全部其他难度）   [{_rule_summary(self._policy["default_rule"])}]')
            elif key in self._policy['difficulties']:
                rule = self._policy['difficulties'][key]
                lbl = rule.get('label') or f'难度 {key}'
                prefix = '' if key in _STANDARD_IDS else '[自定义] '
                item.setText(f'{key} · {prefix}{lbl}   [{_rule_summary(rule)}]')

    def _sync_rule_editor(self):
        rule = self._current_rule()
        is_def = self._selected_key == 'default'
        is_custom = (not is_def) and (self._selected_key not in _STANDARD_IDS)
        self.del_diff_btn.setEnabled(is_custom)

        accent = _DIFF_ACCENTS.get(self._selected_key, '#67e8f9')
        title = '★ 通用兜底 · 全部其他难度' if is_def else f'难度 ID {self._selected_key} · {rule.get("label") or f"难度 {self._selected_key}"}'
        self.sel_badge.setText(title)
        self.sel_badge.setStyleSheet(
            f'font-size:13px;font-weight:bold;color:{accent};'
            'background:rgba(20,17,30,0.82);'
            f'border:1px solid {accent};border-radius:7px;padding:4px 10px;'
        )

        with QSignalBlocker(self.rule_enable_chk):
            self.rule_enable_chk.setChecked(bool(rule.get('enabled', True)))
        mode = 'fixed' if rule.get('mode') == 'fixed' else 'multiplier'
        with QSignalBlocker(self.mode_combo):
            self.mode_combo.setCurrentIndex(1 if mode == 'fixed' else 0)

        for tkey, *_ in _TIER_META:
            w = self._tier_widgets[tkey]
            mv = float(rule.get(f'{tkey}_mult', 1.0))
            fv = int(rule.get(f'{tkey}_fixed', 100000))
            with QSignalBlocker(w['mult_spin']):
                w['mult_spin'].setValue(mv)
            with QSignalBlocker(w['fixed_spin']):
                w['fixed_spin'].setValue(fv)
            w['mult_row'].setVisible(mode == 'multiplier')
            w['fixed_row'].setVisible(mode == 'fixed')
            w['hint'].setText(f'= {mv * 100.0:.1f}%' if mode == 'multiplier' else f'= {_format_hp_cn(fv)}')

        self._update_preview_text()

    def _update_preview_text(self):
        rule = self._current_rule()
        if not self._policy['enabled']:
            self.preview_lbl.setText('当前全局开关处于「未启用」状态：所有难度均保持客户端原版血量。勾选上方「启用全局血量自定义」并保存后即可热生效。')
            return
        if self._policy['scope_mode'] == 'unified' and self._selected_key != 'default':
            def_sum = _rule_summary(self._policy['default_rule'])
            self.preview_lbl.setText(f'提示：当前为「全难度统一覆盖」模式，游戏内实际生效的是「通用兜底」规则（{def_sum}）。如需按难度独立设置，请将生效范围切换为「按难度分别自定义」。')
            return
        if not rule.get('enabled', True):
            self.preview_lbl.setText('当前难度已关闭覆盖，进入该难度时怪物保持原版血量。')
            return
        if rule.get('mode') == 'fixed':
            self.preview_lbl.setText(
                f'游戏内生效预览：普通小怪强制设为 {_format_hp_cn(rule["normal_fixed"])}，'
                f'精英/绿名/冠军设为 {_format_hp_cn(rule["elite_fixed"])}，'
                f'领主/Boss 设为 {_format_hp_cn(rule["boss_fixed"])}（最低保护 {self._policy["min_hp"]:,} 血）。'
            )
        else:
            self.preview_lbl.setText(
                f'游戏内生效预览：普通小怪原版血量 × {_format_mult(rule["normal_mult"])}（{rule["normal_mult"]*100:.1f}%），'
                f'精英/绿名/冠军 × {_format_mult(rule["elite_mult"])}（{rule["elite_mult"]*100:.1f}%），'
                f'领主/Boss × {_format_mult(rule["boss_mult"])}（{rule["boss_mult"]*100:.1f}%）。'
            )

    def _update_badges(self):
        if self._policy['enabled']:
            self.badge_enabled.setText('已启用')
            self.badge_enabled.setStyleSheet('font-size:14px;font-weight:bold;color:#4ade80;border:none;background:transparent;')
        else:
            self.badge_enabled.setText('未启用（原版）')
            self.badge_enabled.setStyleSheet('font-size:14px;font-weight:bold;color:#94a3b8;border:none;background:transparent;')

        if self._policy['scope_mode'] == 'unified':
            self.badge_scope.setText('全难度统一覆盖')
            self.badge_scope.setStyleSheet('font-size:14px;font-weight:bold;color:#fbbf24;border:none;background:transparent;')
        else:
            self.badge_scope.setText('按难度独立配置')
            self.badge_scope.setStyleSheet('font-size:14px;font-weight:bold;color:#ffe285;border:none;background:transparent;')

        total_diffs = len(self._policy['difficulties'])
        custom_diffs = sum(1 for k in self._policy['difficulties'] if k not in _STANDARD_IDS)
        self.badge_count.setText(f'{total_diffs} 个（含 {custom_diffs} 自定义）')

        if self._dirty:
            self.badge_sync.setText('有未保存修改')
            self.badge_sync.setStyleSheet('font-size:14px;font-weight:bold;color:#fbbf24;border:none;background:transparent;')
        elif self._last_ini_path:
            self.badge_sync.setText('已同步 global_hp.ini')
            self.badge_sync.setStyleSheet('font-size:14px;font-weight:bold;color:#4ade80;border:none;background:transparent;')
        else:
            self.badge_sync.setText('尚未保存')
            self.badge_sync.setStyleSheet('font-size:14px;font-weight:bold;color:#cbd5e1;border:none;background:transparent;')

    def _mark_dirty(self):
        self._dirty = True
        self._refresh_list_texts()
        self._update_preview_text()
        self._update_badges()

    def _on_global_changed(self, *_):
        if self._updating_ui:
            return
        self._policy['enabled'] = bool(self.master_chk.isChecked())
        self._policy['scope_mode'] = self.scope_combo.currentData() or 'per_difficulty'
        self._policy['min_hp'] = int(self.min_hp_spin.value())
        self._policy['affect_summons'] = bool(self.summons_chk.isChecked())
        self._policy['affect_ai_enemies'] = bool(self.ai_enemy_chk.isChecked())
        self._mark_dirty()

    def _on_diff_selected(self, current, _previous):
        if self._updating_ui or current is None:
            return
        key = current.data(Qt.UserRole)
        if not key:
            return
        self._selected_key = key
        self._updating_ui = True
        try:
            self._sync_rule_editor()
        finally:
            self._updating_ui = False

    def _on_mode_changed(self, *_):
        if self._updating_ui:
            return
        rule = self._current_rule()
        rule['mode'] = self.mode_combo.currentData() or 'multiplier'
        self._updating_ui = True
        try:
            self._sync_rule_editor()
        finally:
            self._updating_ui = False
        self._mark_dirty()

    def _on_rule_changed(self, *_):
        if self._updating_ui:
            return
        rule = self._current_rule()
        rule['enabled'] = bool(self.rule_enable_chk.isChecked())
        rule['mode'] = self.mode_combo.currentData() or 'multiplier'
        for tkey, *_ in _TIER_META:
            w = self._tier_widgets[tkey]
            mv = float(w['mult_spin'].value())
            fv = int(round(w['fixed_spin'].value()))
            rule[f'{tkey}_mult'] = round(mv, 4)
            rule[f'{tkey}_fixed'] = max(1, fv)
            w['hint'].setText(f'= {mv * 100.0:.1f}%' if rule['mode'] == 'multiplier' else f'= {_format_hp_cn(fv)}')
        self._mark_dirty()

    def _set_tier_mult(self, tier_key: str, val: float):
        w = self._tier_widgets[tier_key]
        w['mult_spin'].setValue(float(val))

    def _set_tier_fixed(self, tier_key: str, val: int):
        w = self._tier_widgets[tier_key]
        w['fixed_spin'].setValue(float(val))

    def _on_sync_tiers(self):
        rule = self._current_rule()
        if rule.get('mode') == 'fixed':
            base = int(rule['normal_fixed'])
            rule['elite_fixed'] = base
            rule['boss_fixed'] = base
        else:
            base = float(rule['normal_mult'])
            rule['elite_mult'] = base
            rule['boss_mult'] = base
        self._updating_ui = True
        try:
            self._sync_rule_editor()
        finally:
            self._updating_ui = False
        self._mark_dirty()

    def _on_copy_to_all(self):
        src = dict(self._current_rule())
        for key, dst in self._policy['difficulties'].items():
            label = dst.get('label') or f'难度 {key}'
            copied = dict(src)
            copied['label'] = label
            self._policy['difficulties'][key] = copied
        if self._selected_key != 'default':
            copied_def = dict(src)
            copied_def['label'] = '全部其他难度'
            self._policy['default_rule'] = copied_def
        self._mark_dirty()
        if hasattr(self.host, 'statusBar'):
            self.host.statusBar().showMessage('已将当前血量规则复制到全部已列难度（点击「保存并热生效」写入）。')

    def _on_add_custom_diff(self):
        did = int(self.add_id_spin.value())
        key = str(did)
        custom_name = self.add_name_edit.text().strip()
        if key in self._policy['difficulties']:
            self._selected_key = key
            self._sync_ui_from_policy()
            return
        label = custom_name or f'难度 {did}'
        src = dict(self._current_rule())
        src['label'] = label
        self._policy['difficulties'][key] = src
        self._selected_key = key
        self.add_name_edit.clear()
        self._updating_ui = True
        try:
            self._rebuild_diff_list()
            self._sync_rule_editor()
        finally:
            self._updating_ui = False
        self._mark_dirty()

    def _on_delete_custom_diff(self):
        if self._selected_key == 'default' or self._selected_key in _STANDARD_IDS:
            return
        self._policy['difficulties'].pop(self._selected_key, None)
        self._selected_key = 'default'
        self._updating_ui = True
        try:
            self._rebuild_diff_list()
            self._sync_rule_editor()
        finally:
            self._updating_ui = False
        self._mark_dirty()

    def apply_preset(self, preset_key: str):
        custom = {
            k: v for k, v in self._policy['difficulties'].items() if k not in _STANDARD_IDS
        }
        self._policy = core.default_global_hp(preset_key)
        for k, v in custom.items():
            self._policy['difficulties'][k] = v
        if self._selected_key != 'default' and self._selected_key not in self._policy['difficulties']:
            self._selected_key = 'default'
        self._dirty = True
        self._sync_ui_from_policy()
        if hasattr(self.host, 'statusBar'):
            self.host.statusBar().showMessage('已应用血量预设，请点击「保存并热生效」使其在游戏中生效。')

    def save_policy(self):
        try:
            json_path, ini_path = core.save_global_hp(self._policy)
        except Exception as exc:
            QMessageBox.warning(self, '保存失败', str(exc))
            return
        self._policy_exists = True
        self._dirty = False
        self._last_ini_path = str(ini_path) if ini_path else ''
        self._update_badges()
        msg = f'全局血量配置已保存：{json_path.name}'
        if ini_path:
            msg += f'，已同步客户端热重载文件 {ini_path.name}（进图/切房即刻生效）'
        else:
            msg += '（未找到客户端目录，仅保存了本地 JSON）'
        if hasattr(self.host, 'statusBar'):
            self.host.statusBar().showMessage(msg)
