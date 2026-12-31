"""Equipment Set Batch-Adding Panel (套装添加) embedded inside Page 1."""
from __future__ import annotations

import math
import struct
import zlib

from PySide6.QtCore import QSignalBlocker, QSize, Qt
from PySide6.QtGui import QIcon
from PySide6.QtWidgets import (
    QCheckBox,
    QComboBox,
    QFrame,
    QGridLayout,
    QHBoxLayout,
    QLabel,
    QLineEdit,
    QListWidget,
    QListWidgetItem,
    QPushButton,
    QScrollArea,
    QVBoxLayout,
    QWidget,
)

from epic_data import JOBS
from epic_ui import RARITY_COLORS, pix

_SET_KIND_TABS = (
    '全部套装',
    '防具套装',
    '首饰套装',
    '特殊装备套装',
    '混搭/综合套装',
    '异界套装',
)

_LEVEL_BANDS = (
    '全部等级',
    '100级',
    '95级',
    '90级',
    '85级',
    '80级及以下',
)


def _load_icon_pixmap(icons, ref, edge: int):
    if ref is None or icons is None:
        return None
    try:
        pm = pix(icons.read(ref))
        return pm.scaled(edge, edge, Qt.KeepAspectRatio, Qt.FastTransformation)
    except (OSError, ValueError, KeyError, struct.error, zlib.error):
        return None


def _pill_style() -> str:
    return (
        'QPushButton{background:rgba(20,16,32,0.82);color:#cfc4ae;'
        'border:1px solid rgba(212,175,55,0.24);border-radius:11px;'
        'padding:3px 9px;font-size:11px;font-weight:bold;}'
        'QPushButton:hover{border-color:#ffd700;color:#ffe28a;}'
        'QPushButton:checked{background:qlineargradient(x1:0,y1:0,x2:0,y2:1,'
        'stop:0 rgba(242,196,76,0.92),stop:1 rgba(182,126,22,0.92));'
        'color:#181105;border-color:#fff0b3;}'
    )


class EquipSetPanel(QWidget):
    """Browse, filter, customize, queue, and one-click grant complete DNF equipment sets."""

    def __init__(self, host, on_queue_pieces, on_grant_pieces, get_qty, parent=None):
        super().__init__(parent)
        self.host = host
        self.on_queue_pieces = on_queue_pieces
        self.on_grant_pieces = on_grant_pieces
        self.get_qty = get_qty

        self._page = 0
        self._page_size = 14
        self._total = 0
        self._rows: list[dict] = []
        self._active_kind = '全部套装'
        self._current_set: dict | None = None
        self._active_material = 'default'
        self._piece_checks: list[tuple[QCheckBox, dict]] = []
        self._mat_btns: dict[str, QPushButton] = {}

        self._build_ui()
        self.refresh(reset_page=True)

    @property
    def source(self):
        return self.host.source

    @property
    def item_icons(self):
        return self.host.item_icons

    def _build_ui(self):
        root = QVBoxLayout(self)
        root.setContentsMargins(0, 0, 0, 0)
        root.setSpacing(10)

        # Compact filter card
        fcard = QFrame()
        fcard.setObjectName('PanelCard')
        flay = QVBoxLayout(fcard)
        flay.setContentsMargins(12, 10, 12, 10)
        flay.setSpacing(8)

        # Row 1: Set kind pills
        kind_row = QHBoxLayout()
        kind_row.setSpacing(5)
        self._kind_pills: dict[str, QPushButton] = {}
        for kname in _SET_KIND_TABS:
            pb = QPushButton(kname)
            pb.setCursor(Qt.PointingHandCursor)
            pb.setCheckable(True)
            pb.setChecked(kname == '全部套装')
            pb.setStyleSheet(_pill_style())
            pb.clicked.connect(lambda checked=False, k=kname: self._select_kind(k))
            kind_row.addWidget(pb)
            self._kind_pills[kname] = pb
        kind_row.addStretch(1)
        flay.addLayout(kind_row)

        # Row 2: Search + Rarity + Level + Job + Reset
        grid = QGridLayout()
        grid.setHorizontalSpacing(8)
        grid.setVerticalSpacing(6)

        self.search_input = QLineEdit()
        self.search_input.setPlaceholderText('搜索套装名、散件名或 ID（如：大祭司、军神、破晓）…')
        self.search_input.textChanged.connect(lambda: self.refresh(reset_page=True))

        self.rar_combo = QComboBox()
        self.rar_combo.addItem('全部稀有度')
        self.rar_combo.currentTextChanged.connect(lambda: self.refresh(reset_page=True))

        self.level_combo = QComboBox()
        self.level_combo.addItems(list(_LEVEL_BANDS))
        self.level_combo.currentTextChanged.connect(lambda: self.refresh(reset_page=True))

        self.job_combo = QComboBox()
        self.job_combo.addItems(JOBS)
        self.job_combo.currentTextChanged.connect(lambda: self.refresh(reset_page=True))

        reset_btn = QPushButton('重置')
        reset_btn.setObjectName('DarkBtn')
        reset_btn.clicked.connect(self._reset_filters)

        grid.addWidget(self.search_input, 0, 0)
        grid.addWidget(self.rar_combo, 0, 1)
        grid.addWidget(self.level_combo, 0, 2)
        grid.addWidget(self.job_combo, 0, 3)
        grid.addWidget(reset_btn, 0, 4)
        grid.setColumnStretch(0, 2)
        flay.addLayout(grid)
        root.addWidget(fcard)

        # Two-column body: left set list, right detail & piece checklist
        body = QHBoxLayout()
        body.setSpacing(10)

        # Left column: paginated set list
        lcard = QFrame()
        lcard.setObjectName('PanelCard')
        lcard.setFixedWidth(315)
        llay = QVBoxLayout(lcard)
        llay.setContentsMargins(10, 10, 10, 10)
        llay.setSpacing(8)

        self.set_list = QListWidget()
        self.set_list.setIconSize(QSize(30, 30))
        self.set_list.setStyleSheet(
            'QListWidget{background:rgba(14,12,26,0.68);border:1px solid rgba(226,186,86,0.28);'
            'border-radius:9px;padding:4px;font-size:12px;}'
            'QListWidget::item{padding:6px 8px;border-radius:7px;margin-bottom:2px;color:#f3ece0;}'
            'QListWidget::item:hover{background:rgba(232,192,82,0.14);color:#fff2b8;}'
            'QListWidget::item:selected{background:qlineargradient(x1:0,y1:0,x2:1,y2:0,'
            'stop:0 rgba(242,198,82,0.34),stop:1 rgba(132,74,190,0.24));color:#fff5c4;'
            'border:1px solid rgba(255,214,106,0.72);}'
        )
        self.set_list.currentRowChanged.connect(self._on_set_selected)
        llay.addWidget(self.set_list, 1)

        pbar = QHBoxLayout()
        pbar.setSpacing(6)
        self.prev_btn = QPushButton('‹')
        self.prev_btn.setObjectName('DarkBtn')
        self.prev_btn.setFixedWidth(36)
        self.prev_btn.clicked.connect(self._prev_page)
        self.page_lbl = QLabel('第 1 / 1 页')
        self.page_lbl.setStyleSheet('color:#ffd700;font-weight:bold;font-size:11px;border:none;background:transparent;')
        self.count_lbl = QLabel('共 0 套')
        self.count_lbl.setStyleSheet('color:#b8ad99;font-size:11px;border:none;background:transparent;')
        self.next_btn = QPushButton('›')
        self.next_btn.setObjectName('DarkBtn')
        self.next_btn.setFixedWidth(36)
        self.next_btn.clicked.connect(self._next_page)
        pbar.addWidget(self.prev_btn)
        pbar.addWidget(self.page_lbl)
        pbar.addStretch(1)
        pbar.addWidget(self.count_lbl)
        pbar.addWidget(self.next_btn)
        llay.addLayout(pbar)
        body.addWidget(lcard)

        # Right column: selected set detail + material selector + piece checklist + actions
        rcard = QFrame()
        rcard.setObjectName('PanelCard')
        rlay = QVBoxLayout(rcard)
        rlay.setContentsMargins(12, 12, 12, 12)
        rlay.setSpacing(8)

        # Header
        shdr = QHBoxLayout()
        shdr.setSpacing(10)
        self.detail_icon = QLabel('?')
        self.detail_icon.setAlignment(Qt.AlignCenter)
        self.detail_icon.setFixedSize(42, 42)
        self.detail_icon.setStyleSheet(
            'background:#15121a;color:#a59b8b;border:1px solid #d4af37;border-radius:7px;'
        )
        shdr.addWidget(self.detail_icon)
        scol = QVBoxLayout()
        scol.setSpacing(2)
        self.detail_title = QLabel('请在左侧选择套装')
        self.detail_title.setWordWrap(True)
        self.detail_title.setStyleSheet('font-size:15px;font-weight:bold;color:#ffe285;border:none;background:transparent;')
        self.detail_meta = QLabel('')
        self.detail_meta.setStyleSheet('font-size:11px;color:#c7bca6;border:none;background:transparent;')
        scol.addWidget(self.detail_title)
        scol.addWidget(self.detail_meta)
        shdr.addLayout(scol, 1)
        rlay.addLayout(shdr)

        # Material pills row (only shown when len(materials) > 1)
        self.mat_bar = QWidget()
        self.mat_bar.setStyleSheet('background:transparent;border:none;')
        self.mat_bar.setMinimumHeight(26)
        mat_lay = QHBoxLayout(self.mat_bar)
        mat_lay.setContentsMargins(0, 0, 0, 0)
        mat_lay.setSpacing(6)
        mat_lbl = QLabel('护甲材质:')
        mat_lbl.setStyleSheet('color:#d8cbb2;font-size:12px;font-weight:bold;border:none;background:transparent;')
        mat_lay.addWidget(mat_lbl)
        self._mat_btn_container = QHBoxLayout()
        self._mat_btn_container.setSpacing(5)
        mat_lay.addLayout(self._mat_btn_container)
        mat_lay.addStretch(1)
        self.mat_bar.setVisible(False)
        rlay.addWidget(self.mat_bar)

        # Mythic toggle & piece selection buttons
        opt_row = QHBoxLayout()
        opt_row.setSpacing(8)
        self.mythic_chk = QCheckBox('含神话装备（替换同部位史诗）')
        self.mythic_chk.setChecked(True)
        self.mythic_chk.setStyleSheet('font-size:12px;font-weight:bold;color:#ff9ec4;')
        self.mythic_chk.toggled.connect(self._render_pieces)
        self.mythic_chk.setVisible(False)
        opt_row.addWidget(self.mythic_chk)
        opt_row.addStretch(1)

        sel_all_btn = QPushButton('全选')
        sel_all_btn.setObjectName('DarkBtn')
        sel_all_btn.setStyleSheet('padding:3px 9px;font-size:11px;')
        sel_all_btn.clicked.connect(lambda: self._set_all_checked(True))
        inv_btn = QPushButton('反选')
        inv_btn.setObjectName('DarkBtn')
        inv_btn.setStyleSheet('padding:3px 9px;font-size:11px;')
        inv_btn.clicked.connect(self._invert_checked)
        self.sel_count_lbl = QLabel('已选 0 / 0 件')
        self.sel_count_lbl.setStyleSheet('color:#ffe285;font-size:11px;font-weight:bold;border:none;background:transparent;')
        opt_row.addWidget(sel_all_btn)
        opt_row.addWidget(inv_btn)
        opt_row.addWidget(self.sel_count_lbl)
        rlay.addLayout(opt_row)

        # Scrollable piece checklist
        pscroll = QScrollArea()
        pscroll.setWidgetResizable(True)
        pscroll.setFrameShape(QFrame.NoFrame)
        pscroll.viewport().setObjectName('SetPieceViewport')
        pscroll.setStyleSheet(
            'QScrollArea{background:rgba(14,12,26,0.52);border:1px solid rgba(226,186,86,0.24);border-radius:9px;}'
            'QWidget#SetPieceViewport{background:transparent;}'
        )
        self.pieces_container = QWidget()
        self.pieces_container.setObjectName('SetPieceBody')
        self.pieces_container.setStyleSheet('QWidget#SetPieceBody{background:transparent;}')
        self.pieces_layout = QVBoxLayout(self.pieces_container)
        self.pieces_layout.setContentsMargins(8, 8, 8, 8)
        self.pieces_layout.setSpacing(6)
        pscroll.setWidget(self.pieces_container)
        rlay.addWidget(pscroll, 1)

        # Empty-index notice
        self.empty_lbl = QLabel('当前目录尚未生成套装索引，请在首页点击「立即同步」更新 PVF 索引。')
        self.empty_lbl.setWordWrap(True)
        self.empty_lbl.setStyleSheet('color:#fbbf24;font-size:12px;border:none;background:transparent;')
        self.empty_lbl.setVisible(False)
        rlay.addWidget(self.empty_lbl)

        # Bottom action buttons
        act_row = QHBoxLayout()
        act_row.setSpacing(10)
        self.queue_set_btn = QPushButton('+ 整套加入队列')
        self.queue_set_btn.setObjectName('DarkBtn')
        self.queue_set_btn.clicked.connect(self._on_queue_clicked)
        self.grant_set_btn = QPushButton('一键整套发放')
        self.grant_set_btn.setObjectName('GoldBtn')
        self.grant_set_btn.clicked.connect(self._on_grant_clicked)
        act_row.addWidget(self.queue_set_btn, 1)
        act_row.addWidget(self.grant_set_btn, 1)
        rlay.addLayout(act_row)

        body.addWidget(rcard, 1)
        root.addLayout(body, 1)

    def _sync_rarity_options(self):
        cur = self.rar_combo.currentText()
        rars = self.source.equip_set_rarities() if self.source else []
        with QSignalBlocker(self.rar_combo):
            self.rar_combo.clear()
            self.rar_combo.addItems(['全部稀有度', *rars])
            idx = self.rar_combo.findText(cur)
            self.rar_combo.setCurrentIndex(idx if idx >= 0 else 0)

    def _select_kind(self, kind: str):
        self._active_kind = kind
        for k, pb in self._kind_pills.items():
            pb.setChecked(k == kind)
        self.refresh(reset_page=True)

    def _reset_filters(self):
        self.search_input.clear()
        self._active_kind = '全部套装'
        for k, pb in self._kind_pills.items():
            pb.setChecked(k == '全部套装')
        with QSignalBlocker(self.rar_combo):
            self.rar_combo.setCurrentIndex(0)
        with QSignalBlocker(self.level_combo):
            self.level_combo.setCurrentIndex(0)
        with QSignalBlocker(self.job_combo):
            self.job_combo.setCurrentIndex(0)
        self.refresh(reset_page=True)

    def refresh(self, reset_page: bool = False):
        if reset_page:
            self._page = 0
        self._sync_rarity_options()
        has_tbl = self.source.has_equip_sets() if self.source else False
        self.empty_lbl.setVisible(not has_tbl)
        if not has_tbl:
            self._rows = []
            self._total = 0
            self.set_list.clear()
            self._current_set = None
            self._render_detail()
            self.page_lbl.setText('第 1 / 1 页')
            self.count_lbl.setText('共 0 套')
            self.prev_btn.setEnabled(False)
            self.next_btn.setEnabled(False)
            return

        rows, pg, total = self.source.equip_sets(
            kw=self.search_input.text().strip(),
            set_kind=self._active_kind,
            rar=self.rar_combo.currentText(),
            level_band=self.level_combo.currentText(),
            job=self.job_combo.currentText(),
            page=self._page,
            page_size=self._page_size,
        )
        self._rows = rows
        self._page = pg
        self._total = total
        total_pages = max(1, math.ceil(total / self._page_size))

        prev_id = self._current_set['id'] if self._current_set else None
        sel_row = 0
        with QSignalBlocker(self.set_list):
            self.set_list.clear()
            for idx, r in enumerate(rows):
                rar_tag = '神话/史诗' if r['has_mythic'] else r['rar']
                lv_tag = f'Lv.{r["min_lv"]}' if r['min_lv'] > 0 else '全等级'
                label = f'{r["name"]}\n{rar_tag} · {lv_tag} · {r["piece_count"]}件套'
                item = QListWidgetItem(label)
                pm = _load_icon_pixmap(self.item_icons, r.get('icon'), 28)
                if pm is not None:
                    item.setIcon(QIcon(pm))
                self.set_list.addItem(item)
                if r['id'] == prev_id:
                    sel_row = idx
            if rows:
                self.set_list.setCurrentRow(sel_row)

        self._current_set = rows[sel_row] if rows else None
        if self._current_set is not None:
            self._active_material = self._current_set['default_material']
        self._render_detail()

        self.page_lbl.setText(f'第 {pg + 1} / {total_pages} 页')
        self.count_lbl.setText(f'共 {total} 套')
        self.prev_btn.setEnabled(pg > 0)
        self.next_btn.setEnabled(pg + 1 < total_pages)
        if hasattr(self.host, 'update_item_mode_count'):
            self.host.update_item_mode_count()

    def total_count(self) -> int:
        return self._total

    def _prev_page(self):
        if self._page > 0:
            self._page -= 1
            self.refresh(reset_page=False)

    def _next_page(self):
        total_pages = max(1, math.ceil(self._total / self._page_size))
        if self._page + 1 < total_pages:
            self._page += 1
            self.refresh(reset_page=False)

    def _on_set_selected(self, row: int):
        if 0 <= row < len(self._rows):
            self._current_set = self._rows[row]
            self._active_material = self._current_set['default_material']
            self._render_detail()

    def _clear_mat_buttons(self):
        while self._mat_btn_container.count():
            child = self._mat_btn_container.takeAt(0)
            w = child.widget()
            if w is not None:
                w.hide()
                w.setParent(None)
                w.deleteLater()
        self._mat_btns.clear()

    def _render_detail(self):
        s = self._current_set
        self._clear_mat_buttons()
        if s is None:
            self.detail_title.setText('未匹配到套装')
            self.detail_meta.setText('请调整筛选条件')
            self.detail_icon.setPixmap(QIcon().pixmap(1, 1))
            self.detail_icon.setText('?')
            self.mat_bar.setVisible(False)
            self.mythic_chk.setVisible(False)
            self.queue_set_btn.setEnabled(False)
            self.grant_set_btn.setEnabled(False)
            self._render_pieces()
            return

        color = RARITY_COLORS.get('神话' if s['has_mythic'] else s['rar'], '#d4af37')
        self.detail_title.setText(s['name'])
        self.detail_title.setStyleSheet(
            f'font-size:15px;font-weight:bold;color:{color};border:none;background:transparent;'
        )
        rar_tag = '神话 / 史诗' if s['has_mythic'] else s['rar']
        lv_tag = f'Lv.{s["min_lv"]}' if s['min_lv'] > 0 else '通用等级'
        job_tag = '全职业' if '全职业' in s['jobs'] else ', '.join(s['jobs'][:3])
        self.detail_meta.setText(f'{rar_tag} · {lv_tag} · {s["set_kind"]} · {s["piece_count"]}件套 · {job_tag}')

        pm = _load_icon_pixmap(self.item_icons, s.get('icon'), 38)
        if pm is not None:
            self.detail_icon.setPixmap(pm)
            self.detail_icon.setText('')
        else:
            self.detail_icon.setText('?')
        self.detail_icon.setStyleSheet(
            f'background:#15121a;color:#a59b8b;border:1px solid {color};border-radius:7px;'
        )

        mats = s.get('materials') or []
        if len(mats) > 1:
            self.mat_bar.setVisible(True)
            for m in mats:
                pb = QPushButton(m)
                pb.setCursor(Qt.PointingHandCursor)
                pb.setCheckable(True)
                pb.setChecked(m == self._active_material)
                pb.setFixedHeight(24)
                pb.setStyleSheet(_pill_style())
                pb.clicked.connect(lambda checked=False, mat=m: self._select_material(mat))
                self._mat_btn_container.addWidget(pb)
                self._mat_btns[m] = pb
        else:
            self.mat_bar.setVisible(False)

        self.mythic_chk.setVisible(bool(s['has_mythic']))
        self.queue_set_btn.setEnabled(True)
        self.grant_set_btn.setEnabled(True)
        self._render_pieces()

    def _select_material(self, mat: str):
        self._active_material = mat
        for m, pb in self._mat_btns.items():
            pb.setChecked(m == mat)
        self._render_pieces()

    def active_pieces(self) -> list[dict]:
        """Resolve canonical 1-per-slot pieces for current set, material, and Mythic toggle."""
        s = self._current_set
        if s is None:
            return []
        raw_list = s['variants'].get(self._active_material) or s['variants'].get(s['default_material']) or []
        use_mythic = bool(s['has_mythic'] and self.mythic_chk.isChecked())
        by_slot: dict[str, dict] = {}
        slot_order: list[str] = []
        for p in raw_list:
            cat = p['cat']
            if cat not in by_slot:
                slot_order.append(cat)
                by_slot[cat] = p
                continue
            prev = by_slot[cat]
            if use_mythic:
                if p.get('is_mythic') and not prev.get('is_mythic'):
                    by_slot[cat] = p
            else:
                if prev.get('is_mythic') and not p.get('is_mythic'):
                    by_slot[cat] = p
        return [by_slot[c] for c in slot_order]

    def _render_pieces(self):
        while self.pieces_layout.count():
            child = self.pieces_layout.takeAt(0)
            if child.widget():
                child.widget().hide()
                child.widget().deleteLater()
        self._piece_checks.clear()

        pieces = self.active_pieces()
        from item_icons import reference
        for p in pieces:
            rar = p.get('rar', '普通')
            color = RARITY_COLORS.get(rar, '#d4af37')
            row_w = QFrame()
            row_w.setStyleSheet(
                f'QFrame{{background:rgba(20,17,30,0.88);border:1px solid {color};border-radius:7px;}}'
            )
            rlay = QHBoxLayout(row_w)
            rlay.setContentsMargins(8, 5, 8, 5)
            rlay.setSpacing(8)

            chk = QCheckBox()
            chk.setChecked(True)
            chk.toggled.connect(self._update_selected_count)
            rlay.addWidget(chk)

            ico = QLabel('?')
            ico.setFixedSize(28, 28)
            ico.setAlignment(Qt.AlignCenter)
            ico.setStyleSheet(
                f'background:#12101a;border:1px solid {color};border-radius:5px;color:#8c8272;'
            )
            ref = reference(p.get('img'), p.get('frame'))
            pm = _load_icon_pixmap(self.item_icons, ref, 24)
            if pm is not None:
                ico.setPixmap(pm)
                ico.setText('')
            rlay.addWidget(ico)

            txt_col = QVBoxLayout()
            txt_col.setSpacing(1)
            nm_tag = f'★ {p["name"]}' if p.get('is_mythic') else p['name']
            nm_lbl = QLabel(nm_tag)
            nm_lbl.setStyleSheet(
                f'color:{color};font-size:12px;font-weight:bold;border:none;background:transparent;'
            )
            sub_lbl = QLabel(f'{p["cat"]} · {rar} · ID:{p["id"]}')
            sub_lbl.setStyleSheet('color:#a99f8d;font-size:10px;border:none;background:transparent;')
            txt_col.addWidget(nm_lbl)
            txt_col.addWidget(sub_lbl)
            rlay.addLayout(txt_col, 1)

            self.pieces_layout.addWidget(row_w)
            self._piece_checks.append((chk, p))

        self.pieces_layout.addStretch(1)
        self._update_selected_count()

    def _set_all_checked(self, checked: bool):
        for chk, _p in self._piece_checks:
            chk.setChecked(checked)
        self._update_selected_count()

    def _invert_checked(self):
        for chk, _p in self._piece_checks:
            chk.setChecked(not chk.isChecked())
        self._update_selected_count()

    def _update_selected_count(self):
        total = len(self._piece_checks)
        sel = sum(1 for chk, _p in self._piece_checks if chk.isChecked())
        self.sel_count_lbl.setText(f'已选 {sel} / {total} 件')
        self.queue_set_btn.setEnabled(sel > 0)
        self.grant_set_btn.setEnabled(sel > 0)

    def selected_pieces(self) -> list[tuple[int, str, int]]:
        qty = max(1, int(self.get_qty()))
        return [
            (int(p['id']), str(p['name']), qty)
            for chk, p in self._piece_checks
            if chk.isChecked()
        ]

    def _on_queue_clicked(self):
        if not self._current_set:
            return
        pieces = self.selected_pieces()
        if pieces:
            self.on_queue_pieces(self._current_set['name'], pieces)

    def _on_grant_clicked(self):
        if not self._current_set:
            return
        pieces = self.selected_pieces()
        if pieces:
            self.on_grant_pieces(self._current_set['name'], pieces)
