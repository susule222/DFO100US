"""Live desktop services for the supplied PySide6 launcher layout."""
import json
import msvcrt
import os
from pathlib import Path
import sys
import threading
import time

from PIL import Image
from PySide6.QtCore import QEvent, QObject, QSignalBlocker, QSize, Qt, QTimer, Signal
from PySide6.QtGui import QColor, QIcon, QPalette
from PySide6.QtWidgets import (QApplication,QCheckBox,QComboBox,QDialog,QFileDialog,QFormLayout,QFrame,
    QHBoxLayout,QLabel,QLineEdit,QListWidget,QListWidgetItem,QMessageBox,QPushButton,
    QScrollArea,QSizePolicy,QSpinBox,QTabWidget,QVBoxLayout,QWidget)

import core
from activity_page import ActivityCenterPage
from ai_page import AICenterPage
from character_page import CharacterPage
from drop_page import DropConfigPage
from equip_set_panel import EquipSetPanel
from hp_page import GlobalHPPage
from epic_data import read_cards
from epic_ui import GameItem, LauncherMainWindow, STYLESHEET, pix
from item_icons import ItemIcons
from font_panel import FontPanel
import launcher_chrome
import launcher_editions
import live_resources as lr
from mod_panel import ModWorkshopPanel
from source_library import SourceLibrary
from sprites import Wardrobe, frame, index
import theme_art
import ui_icons
from wardrobe_page import FittingRoom

PRESET=core.DATA/'global_abyss_config.json'
EXTRA_STYLE="""
QLabel, QCheckBox {color:#f0e8d8}
QListWidget,QTextEdit,QComboBox QAbstractItemView {
    color:#f6f0e4;background:rgba(14,12,26,0.78);
    border:1px solid rgba(230,190,86,0.34);
    border-radius:8px;
    selection-background-color:rgba(235,192,76,0.36);
}
QTabWidget::pane {
    border:1px solid rgba(235,195,92,0.38);border-radius:12px;
    background:qlineargradient(x1:0,y1:0,x2:0,y2:1,stop:0 rgba(22,18,38,0.62),stop:1 rgba(12,10,22,0.72));
}
QTabBar::tab {
    background:rgba(22,18,36,0.72);color:#c7bba4;
    border:1px solid rgba(220,180,82,0.22);
    border-top-left-radius:9px;border-top-right-radius:9px;
    padding:8px 20px;margin-right:4px;font-weight:bold;
}
QTabBar::tab:hover {
    background:rgba(44,34,68,0.82);color:#ffe89c;
    border-color:rgba(245,204,96,0.52);
}
QTabBar::tab:selected {
    background:qlineargradient(x1:0,y1:0,x2:0,y2:1,
        stop:0 rgba(248,200,80,0.38),stop:0.55 rgba(120,44,86,0.28),stop:1 rgba(34,24,52,0.88));
    border-color:rgba(255,216,108,0.88);color:#fff0b2;
}
QStatusBar {
    background:qlineargradient(x1:0,y1:0,x2:1,y2:0,
        stop:0 rgba(10,8,18,0.92),stop:0.5 rgba(18,14,32,0.90),stop:1 rgba(10,8,18,0.92));
    color:#ebd4a2;
    border-top:1px solid rgba(232,190,86,0.36);font-size:12px;
}
QToolTip {color:#f6f0e4;background:rgba(18,14,30,0.96);border:1px solid #ffd54f;padding:6px;border-radius:7px}
"""


def _enable_dark_titlebar(window):
    """Enable native Windows 10/11 dark window titlebar so no white bar clashes with the dark-gold theme."""
    if sys.platform != 'win32':
        return
    try:
        import ctypes
        hwnd = int(window.winId())
        val = ctypes.c_int(1)
        dwmapi = ctypes.windll.dwmapi
        for attr in (20, 19):  # DWMWA_USE_IMMERSIVE_DARK_MODE (Win11 / Win10 1903+)
            dwmapi.DwmSetWindowAttribute(hwnd, attr, ctypes.byref(val), ctypes.sizeof(val))
    except Exception:
        pass


def btn(text, action, gold=False):
    b=QPushButton(text)
    b.setObjectName('GoldBtn' if gold else 'DarkBtn')
    b.clicked.connect(lambda checked=False: action())
    return b


def panel(title):
    p=QWidget(); layout=QVBoxLayout(p);layout.setContentsMargins(20,16,20,16)
    t=QLabel(title);t.setObjectName('TitleLabel');layout.addWidget(t)
    return p,layout


class ElidedLabel(QLabel):
    """Single-line QLabel that never forces its parent window to grow horizontally."""

    def __init__(self, text='', parent=None):
        super().__init__(parent)
        self._full_text = ''
        self.setSizePolicy(QSizePolicy.Ignored, QSizePolicy.Preferred)
        self.setMinimumWidth(0)
        self.setText(text)

    def text(self):
        return self._full_text

    def setText(self, text):
        self._full_text = str(text or '')
        self.setToolTip(self._full_text)
        self._update_elided()

    def _update_elided(self):
        avail = max(40, self.width() - 4)
        elided = self.fontMetrics().elidedText(self._full_text, Qt.ElideRight, avail)
        super().setText(elided)

    def resizeEvent(self, event):
        super().resizeEvent(event)
        self._update_elided()

    def minimumSizeHint(self):
        hint = super().minimumSizeHint()
        return QSize(0, hint.height())

    def sizeHint(self):
        hint = super().sizeHint()
        return QSize(min(hint.width(), 240), hint.height())


class WorkerSignals(QObject):
    done=Signal(bool,str)
    auto_stopped=Signal(str)


class ResourceSignals(QObject):
    progress=Signal(str)
    synced=Signal(bool,str)


class EpicWindow(LauncherMainWindow):
    def load_items(self):
        self.res_cfg=lr.load_config()
        self.pvf_path,self.pvf_mode=lr.resolve_pvf_path(self.res_cfg)
        self.pvf_fp=lr.pvf_fingerprint(self.pvf_path)
        if self.pvf_fp and not lr.is_catalog_synced(self.pvf_fp):
            lr.try_fast_activate(self.pvf_fp)
        self.source=SourceLibrary(GameItem)
        self.client_exe=core.pre.client_exe()
        self.npk_dir,self.extra_npk_dirs,self.npk_mode=lr.resolve_npk_dirs(self.res_cfg)
        self.npk_snap=lr.npk_snapshot(self.npk_dir,self.extra_npk_dirs)
        self.ward=Wardrobe(self.npk_dir,self.extra_npk_dirs)
        self.item_icons=ItemIcons(self.npk_dir,self.extra_npk_dirs)
        self.library=core.Library(self.npk_dir)
        self.maps={int(k):v['path'] for k,v in core.read(core.CFG/'dungeons.generated.json')['maps'].items()}
        self.allowed,cards=read_cards(GameItem)
        self.by_id={it.item_id:it for it in cards}
        self.busy=False
        self._syncing_pvf=False
        self._sync_status_msg=''
        return cards

    def __init__(self):
        super().__init__()
        self.signals=WorkerSignals(self);self.signals.done.connect(self.finished)
        self.signals.auto_stopped.connect(self._on_auto_server_stopped)
        self._game_was_running=bool(core.client_up())
        self._auto_stopping_server=False
        self.res_signals=ResourceSignals(self)
        self.res_signals.progress.connect(self._on_pvf_progress)
        self.res_signals.synced.connect(self._on_pvf_synced)
        self.create_acc_btn.clicked.connect(self._on_create_account_clicked)
        self.login_acc_btn.clicked.connect(self._on_login_account_clicked)
        self.logout_acc_btn.clicked.connect(self._on_logout_account_clicked)
        self.delete_db_btn.clicked.connect(self._on_delete_db_clicked)
        self.acc_pick_combo.currentIndexChanged.connect(self._on_account_picked)
        self.pwd_input.returnPressed.connect(self._on_login_account_clicked)
        self.pwd_confirm_input.returnPressed.connect(self._on_create_account_clicked)
        self._refresh_account_ui()
        self.timer=QTimer(self);self.timer.setInterval(5000);self.timer.timeout.connect(self.refresh_status)
        self.timer.start();self.refresh_status()
        self.game_watch_timer=QTimer(self);self.game_watch_timer.setInterval(1500)
        self.game_watch_timer.timeout.connect(self._poll_game_exit)
        self.game_watch_timer.start()
        self.resource_timer=QTimer(self);self.resource_timer.setInterval(3000)
        self.resource_timer.timeout.connect(self._poll_live_resources)
        self.resource_timer.start()
        QTimer.singleShot(350,self._poll_live_resources)
        acct=core.active_account()
        self.statusBar().showMessage(f'就绪 · 已登录账号 {acct}' if acct else '就绪 · 请先在主页创建账号及密码并登录')
        icon=self.client_exe.parent/'DFO.ico'
        if icon.is_file():self.setWindowIcon(QIcon(str(icon)))
        saved_ed=self.res_cfg.get('launcher_edition','official_cinematic')
        ed_idx=self.edition_combo.findData(saved_ed)
        if ed_idx>=0:
            with QSignalBlocker(self.edition_combo):
                self.edition_combo.setCurrentIndex(ed_idx)
        self.edition_combo.currentIndexChanged.connect(self._on_edition_changed)
        if hasattr(self,'title_bar'):
            self.title_bar.editionSelected.connect(lambda k: self.apply_edition(k, save=True))
        if hasattr(self,'official_srv_btn'):
            self.official_srv_btn.clicked.connect(self._show_official_server_menu)
        saved_wp=self.res_cfg.get('wallpaper','edition_art')
        idx=self.wallpaper_combo.findData(saved_wp)
        if idx>=0:
            with QSignalBlocker(self.wallpaper_combo):
                self.wallpaper_combo.setCurrentIndex(idx)
        self.wallpaper_combo.currentIndexChanged.connect(self._on_wallpaper_changed)
        anim_on=bool(self.res_cfg.get('animated_bg',True))
        if hasattr(self,'anim_bg_chk'):
            with QSignalBlocker(self.anim_bg_chk):
                self.anim_bg_chk.setChecked(anim_on)
            self.anim_bg_chk.toggled.connect(self._on_animated_bg_toggled)
        self.root_widget.set_animated(anim_on)
        self.apply_edition(saved_ed, save=False)
        _enable_dark_titlebar(self)
        self._refresh_resource_ui()
        # Keep status bar and dynamic labels from ever forcing QMainWindow wider.
        sb = self.statusBar()
        sb.setSizePolicy(QSizePolicy.Ignored, QSizePolicy.Fixed)
        sb.setMinimumWidth(0)
        self._preferred_size = None
        self._screen_baseline = None
        self._display_clamped = False
        self._restoring_geometry = False
        self._user_resizing = False
        self._display_guard_until = 0.0
        self._hook_screen_geometry_guard()

    def _hook_screen_geometry_guard(self):
        """Restore the launcher's normal size if DFO.exe temporarily changes desktop resolution or DPI."""
        screen = self.screen() or QApplication.primaryScreen()
        if screen is None:
            return
        self._screen_baseline = screen.availableGeometry().size()
        try:
            screen.geometryChanged.connect(self._on_screen_geometry_changed)
            screen.availableGeometryChanged.connect(self._on_screen_geometry_changed)
            if hasattr(screen, 'logicalDotsPerInchChanged'):
                screen.logicalDotsPerInchChanged.connect(self._on_screen_geometry_changed)
        except Exception:
            pass

    def _on_screen_geometry_changed(self, *_):
        screen = self.screen() or QApplication.primaryScreen()
        if screen is None or self._preferred_size is None:
            return
        avail = screen.availableGeometry().size()
        if self._screen_baseline is None:
            self._screen_baseline = avail
            return
        # If DFO.exe switched the desktop to a smaller fullscreen resolution, mark as clamped.
        if avail.width() < self._preferred_size.width() or avail.height() < self._preferred_size.height():
            self._display_clamped = True
            return
        # Desktop resolution returned to normal -> restore the user's preferred launcher size.
        if self._display_clamped and not self.isMaximized() and not self.isMinimized():
            self._display_clamped = False
            self._restore_preferred_size(avail)
            QTimer.singleShot(250, self._restore_preferred_size)
        elif not self.isMaximized() and not self.isMinimized() and self.size() != self._preferred_size:
            self._restore_preferred_size(avail)
            QTimer.singleShot(250, self._restore_preferred_size)

    def _restore_preferred_size(self, avail=None):
        if self._preferred_size is None or self.isMaximized() or self.isMinimized():
            return
        screen = self.screen() or QApplication.primaryScreen()
        avail_rect = screen.availableGeometry() if screen else None
        if avail is None:
            avail = avail_rect.size() if avail_rect is not None else self._preferred_size
        target_w = min(self._preferred_size.width(), max(640, avail.width() - 16))
        target_h = min(self._preferred_size.height(), max(480, avail.height() - 32))
        need_resize = (self.width() != target_w or self.height() != target_h)
        self._restoring_geometry = True
        try:
            if need_resize:
                self.resize(target_w, target_h)
            if avail_rect is not None and self.isVisible():
                g = self.frameGeometry()
                nx = max(avail_rect.left(), min(g.left(), avail_rect.right() - max(100, g.width())))
                ny = max(avail_rect.top(), min(g.top(), avail_rect.bottom() - max(100, g.height())))
                if nx != g.left() or ny != g.top():
                    self.move(nx, ny)
        finally:
            self._restoring_geometry = False

    def nativeEvent(self, eventType, message):
        if sys.platform == 'win32' and eventType in (b'windows_generic_MSG', 'windows_generic_MSG'):
            try:
                import ctypes
                from ctypes import wintypes
                msg = wintypes.MSG.from_address(int(message))
                wm = msg.message
                if wm == 0x0231:  # WM_ENTERSIZEMOVE
                    self._user_resizing = True
                elif wm == 0x0232:  # WM_EXITSIZEMOVE
                    self._user_resizing = False
                    if (
                        self.isVisible()
                        and not self.isMaximized()
                        and not self.isMinimized()
                        and not self._display_clamped
                        and time.monotonic() >= self._display_guard_until
                    ):
                        self._preferred_size = QSize(self.size())
                elif wm in (0x007E, 0x02E0):  # WM_DISPLAYCHANGE, WM_DPICHANGED
                    self._display_guard_until = time.monotonic() + 2.5
                    self._display_clamped = True
                    QTimer.singleShot(0, self._on_screen_geometry_changed)
                    QTimer.singleShot(300, self._on_screen_geometry_changed)
                    QTimer.singleShot(900, self._on_screen_geometry_changed)
            except Exception:
                pass
        return super().nativeEvent(eventType, message)

    def changeEvent(self, event):
        super().changeEvent(event)
        if event.type() == QEvent.ActivationChange and self.isActiveWindow():
            if self._display_clamped or time.monotonic() < self._display_guard_until:
                QTimer.singleShot(50, self._on_screen_geometry_changed)

    def showEvent(self, event):
        super().showEvent(event)
        if self._preferred_size is None and not self.isMaximized():
            self._preferred_size = QSize(self.size())

    def resizeEvent(self, event):
        super().resizeEvent(event)
        if self._restoring_geometry or self.isMaximized() or self.isMinimized():
            return
        # Only record user-driven resizes when the desktop wasn't temporarily shrunk or shifted by DFO.exe.
        screen = self.screen() or QApplication.primaryScreen()
        avail = screen.availableGeometry().size() if screen else None
        if avail is not None and self._preferred_size is not None:
            if avail.width() < self._preferred_size.width() or avail.height() < self._preferred_size.height():
                self._display_clamped = True
                return
        if self._preferred_size is not None and time.monotonic() < self._display_guard_until:
            self._display_clamped = True
            QTimer.singleShot(150, self._on_screen_geometry_changed)
            return
        if (
            self._preferred_size is not None
            and QApplication.platformName() == 'windows'
            and not self._user_resizing
            and not self.isActiveWindow()
        ):
            self._display_clamped = True
            QTimer.singleShot(200, self._on_screen_geometry_changed)
            return
        if self.isVisible():
            self._preferred_size = QSize(self.size())

    def _on_edition_changed(self,*_):
        key=self.edition_combo.currentData() or 'wisdom_mythic'
        self.apply_edition(key, save=True)
        ed=launcher_editions.get_edition(key)
        self.statusBar().showMessage(f'已切换重构外观：{ed["label"]}')

    def apply_edition(self, key: str, save: bool = False):
        ed=launcher_editions.get_edition(key)
        ek=ed['key']
        self.res_cfg['launcher_edition']=ek
        if save:
            lr.save_config(self.res_cfg)
        if hasattr(self,'edition_combo'):
            eidx=self.edition_combo.findData(ek)
            if eidx>=0 and self.edition_combo.currentIndex()!=eidx:
                with QSignalBlocker(self.edition_combo):
                    self.edition_combo.setCurrentIndex(eidx)
        app=QApplication.instance()
        if app is not None:
            app.setStyleSheet(launcher_editions.build_stylesheet(ek)+launcher_editions.build_extra_stylesheet(ek))
        pal=ed['palette']
        if hasattr(self,'emblem_box'):
            self.emblem_box.setStyleSheet(ed['emblem_qss'])
        if hasattr(self,'emblem_eyebrow_lbl'):
            self.emblem_eyebrow_lbl.setText(ed['era_badge'])
            self.emblem_eyebrow_lbl.setStyleSheet(
                f"font-size:10px;font-weight:bold;color:{pal['eyebrow_hex']};letter-spacing:1.4px;border:none;background:transparent;"
            )
        if hasattr(self,'brand_lbl'):
            self.brand_lbl.setText(ed['brand_title'])
            self.brand_lbl.setStyleSheet(
                f"font-size:19px;font-weight:bold;color:{pal['accent_hex']};border:none;background:transparent;"
            )
        if hasattr(self,'sub_brand_lbl'):
            self.sub_brand_lbl.setText(ed['brand_sub'])
        if hasattr(self,'hero_eyebrow_lbl'):
            self.hero_eyebrow_lbl.setText(ed['hero_eyebrow'])
        if hasattr(self,'hero_title_lbl'):
            self.hero_title_lbl.setText(ed['hero_title'])
            self.hero_title_lbl.setStyleSheet(
                f"font-size:26px;font-weight:bold;color:{pal['title_hex']};background:transparent;border:none;"
            )
        if hasattr(self,'hero_sub_lbl'):
            self.hero_sub_lbl.setText(ed['hero_sub'])
            self.hero_sub_lbl.setStyleSheet(
                f"font-size:12px;color:{pal['sub_hex']};background:transparent;border:none;"
            )
        if hasattr(self,'home_conn_box'):
            self.home_conn_box.setObjectName('ClassicConnBox')
            self.home_conn_box.setStyleSheet(
                f"QFrame#ClassicConnBox{{background:{pal['conn_bg']};border:1px solid {pal['conn_border']};border-radius:10px;}}"
            )
        if hasattr(self,'home_launch_glow'):
            self.home_launch_glow.setColor(QColor(*ed['glow_rgba']))
        if hasattr(self,'title_bar'):
            self.title_bar.set_edition(ek)
        if hasattr(self,'hero_launch_btn'):
            self.hero_launch_btn.set_edition(ek)
        if hasattr(self,'feature_cards'):
            for fc in self.feature_cards:
                fc.set_edition(ek)
        if hasattr(self,'apply_layout_mode'):
            self.apply_layout_mode(ed.get('layout_mode','side_ornate'))
        if hasattr(self,'root_widget'):
            self.root_widget.set_edition(ek)
        if hasattr(self,'hero_banner'):
            self.hero_banner.set_edition(ek)
        self._apply_lv100_artwork()

    def _on_wallpaper_changed(self,*_):
        key=self.wallpaper_combo.currentData() or 'edition_art'
        self.res_cfg['wallpaper']=key
        lr.save_config(self.res_cfg)
        self._apply_lv100_artwork()
        self.statusBar().showMessage(f'已切换场景背景：{self.wallpaper_combo.currentText()}')

    def _on_animated_bg_toggled(self, checked: bool):
        self.res_cfg['animated_bg']=bool(checked)
        lr.save_config(self.res_cfg)
        if hasattr(self,'root_widget'):
            self.root_widget.set_animated(bool(checked))
        self.statusBar().showMessage('已开启动态星穹背景。' if checked else '已切换为静态高清背景。')

    def _apply_lv100_artwork(self):
        ed_key=self.res_cfg.get('launcher_edition','wisdom_mythic')
        key=self.wallpaper_combo.currentData() or self.res_cfg.get('wallpaper','edition_art')
        wp=None
        if key=='edition_art':
            wp=launcher_editions.load_edition_backdrop(ed_key)
        if wp is None:
            wp_key='wisdom' if key=='edition_art' else key
            wp=theme_art.load_wallpaper(self.npk_dir, wp_key, tuple(self.extra_npk_dirs))
        hero=theme_art.load_hero_illust(self.npk_dir, tuple(self.extra_npk_dirs))
        if hasattr(self,'root_widget'):
            self.root_widget.set_edition(ed_key)
            self.root_widget.set_theme_key(key)
            self.root_widget.set_background_image(wp)
        if hasattr(self,'hero_banner'):
            self.hero_banner.set_edition(ed_key)
            self.hero_banner.set_theme_key(key)
            self.hero_banner.set_art(wp, hero)

    def resource_badge_text(self):
        pvf_name=self.pvf_fp['name'] if self.pvf_fp else '未选PVF'
        pvf_st='同步中…' if self._syncing_pvf else ('实时最新' if lr.is_catalog_synced(self.pvf_fp) else '待同步')
        return f'PVF: {pvf_name} ({pvf_st}) · NPK: {self.npk_dir.name} ({self.npk_snap["count"]:,})'

    def _refresh_resource_ui(self):
        if hasattr(self,'pvf_status_lbl'):
            synced=lr.is_catalog_synced(self.pvf_fp)
            txt=self._sync_status_msg or lr.format_pvf_summary(self.pvf_fp,self.pvf_mode,synced)
            self.pvf_status_lbl.setText(txt)
            self.pvf_status_lbl.setToolTip(str(self.pvf_path or ''))
            self.pvf_status_lbl.setStyleSheet(
                f'color:{"#4ade80" if synced and not self._syncing_pvf else "#ffd700"};font-size:12px;border:none;'
            )
        if hasattr(self,'npk_status_lbl'):
            mode_zh='自动实时' if self.npk_mode=='auto' else '手动指定'
            self.npk_status_lbl.setText(f'{self.npk_dir}  ({self.npk_snap["count"]:,} 个 NPK · {mode_zh})')
            self.npk_status_lbl.setToolTip(str(self.npk_dir))
        if hasattr(self,'fitting'):
            self.fitting._refresh_resource_badge()

    def _poll_live_resources(self):
        if not self.isVisible() or lr.rt.mod_transaction_pending():
            return
        self.check_live_resources(auto_sync=os.environ.get('ATELIER_NO_AUTO_SYNC')!='1')

    def check_live_resources(self, auto_sync=True):
        """Detect live PVF & NPK changes on disk and hot-reload without restarting."""
        cfg=lr.load_config()
        self.res_cfg=cfg
        # 1. Check PVF
        new_pvf,pvf_mode=lr.resolve_pvf_path(cfg)
        new_fp=lr.pvf_fingerprint(new_pvf)
        pvf_changed=(new_fp != self.pvf_fp) or (pvf_mode != self.pvf_mode)
        self.pvf_path,self.pvf_mode,self.pvf_fp=new_pvf,pvf_mode,new_fp
        if new_fp and not self._syncing_pvf:
            if not lr.is_catalog_synced(new_fp):
                fast=lr.try_fast_activate(new_fp)
                if fast is not None:
                    self._reload_catalog(f'已实时切换 PVF：{new_fp["name"]}')
                elif auto_sync:
                    self._start_pvf_sync(new_pvf, force=False)
            elif pvf_changed:
                self._reload_catalog(f'已切换到实时 PVF：{new_fp["name"]}')
        # 2. Check NPK
        new_npk,new_extras,npk_mode=lr.resolve_npk_dirs(cfg)
        snap=lr.npk_snapshot(new_npk,new_extras)
        if snap['token'] != self.npk_snap['token'] or new_npk != self.npk_dir or npk_mode != self.npk_mode:
            self.npk_dir,self.extra_npk_dirs,self.npk_mode,self.npk_snap=new_npk,new_extras,npk_mode,snap
            self._apply_npk_change(silent=False)
        else:
            self._refresh_resource_ui()

    def _apply_npk_change(self, silent=False):
        self.ward.set_packs(self.npk_dir,self.extra_npk_dirs)
        self.item_icons.set_packs(self.npk_dir,self.extra_npk_dirs)
        self.library=core.Library(self.npk_dir)
        if hasattr(self,'fitting'):
            self.fitting.sync_sources()
        if hasattr(self,'drop_page'):
            self.drop_page.sync_sources()
        if hasattr(self,'equip_set_panel'):
            self.equip_set_panel.refresh(reset_page=False)
        if self.stack.currentIndex()==1:
            self._render_page()
        self._apply_lv100_artwork()
        self._refresh_resource_ui()
        if not silent:
            self.statusBar().showMessage(f'已实时加载 NPK 目录：{self.npk_dir}（{self.npk_snap["count"]:,} 个包）')

    def _reload_catalog(self, message=''):
        old=self.source
        self.source=SourceLibrary(GameItem)
        old.close()
        # Refresh rarity & linked category dropdowns without losing current selection if valid
        cur_rar=self.rarity_combo.currentText()
        with QSignalBlocker(self.rarity_combo):
            self.rarity_combo.clear()
            self.rarity_combo.addItems(['全部稀有度']+self.source.rarities())
            idx=self.rarity_combo.findText(cur_rar)
            self.rarity_combo.setCurrentIndex(idx if idx>=0 else 0)
        cur_group=self.group_combo.currentText() if hasattr(self,'group_combo') else '全部分类'
        cur_cat=self.category_combo.currentData() or self.category_combo.currentText()
        self._populate_category_combo(cur_group, keep_raw=cur_cat)
        self.apply_filters(reset_page=False)
        if hasattr(self,'fitting'):
            self.fitting.sync_sources()
        if hasattr(self,'drop_page'):
            self.drop_page.sync_sources()
        if hasattr(self,'equip_set_panel'):
            self.equip_set_panel.refresh(reset_page=False)
        self._refresh_resource_ui()
        if message:
            self.statusBar().showMessage(message)

    def _start_pvf_sync(self, pvf_path, force=False):
        if self._syncing_pvf or not pvf_path or lr.rt.mod_transaction_pending():
            return
        self._syncing_pvf=True
        self._sync_status_msg=f'正在同步最新 PVF：{Path(pvf_path).name}…'
        self._refresh_resource_ui()
        self.statusBar().showMessage(self._sync_status_msg)
        def worker():
            try:
                meta=lr.sync_pvf(Path(pvf_path), progress=lambda m:self.res_signals.progress.emit(m), force=force)
                cnt=sum((meta.get('counts') or {}).values())
                self.res_signals.synced.emit(True, f'已实时同步 PVF：{Path(pvf_path).name}（{cnt:,} 条目，{meta.get("sets",0):,} 套时装）')
            except Exception as exc:
                self.res_signals.synced.emit(False, f'PVF 同步失败：{exc}')
        threading.Thread(target=worker, daemon=True).start()

    def _on_pvf_progress(self, msg):
        self._sync_status_msg=msg
        self.statusBar().showMessage(msg)
        self._refresh_resource_ui()

    def _on_pvf_synced(self, ok, msg):
        self._syncing_pvf=False
        self._sync_status_msg=''
        if ok:
            self.pvf_fp=lr.pvf_fingerprint(self.pvf_path)
            self._reload_catalog(msg)
        else:
            self._refresh_resource_ui()
            self.statusBar().showMessage(msg)
            QMessageBox.warning(self,'PVF 实时同步未完成',msg)

    def _choose_pvf(self):
        start_dir=str(self.pvf_path.parent) if self.pvf_path else str(self.client_exe.parent)
        path,_=QFileDialog.getOpenFileName(self,'选择实时 PVF 文件',start_dir,'PVF 脚本包 (*.pvf *.PVF)')
        if not path:
            return
        p=Path(path)
        self.res_cfg['pvf_mode']='manual'
        self.res_cfg['pvf_path']=str(p)
        lr.save_config(self.res_cfg)
        self.pvf_path,self.pvf_mode=p,'manual'
        self.pvf_fp=lr.pvf_fingerprint(p)
        fast=lr.try_fast_activate(self.pvf_fp)
        if fast is not None:
            self._reload_catalog(f'已实时切换到 PVF：{p.name}')
        else:
            self._start_pvf_sync(p, force=False)

    def _use_auto_pvf(self):
        self.res_cfg['pvf_mode']='auto'
        self.res_cfg['pvf_path']=''
        lr.save_config(self.res_cfg)
        self.check_live_resources(auto_sync=True)
        self.statusBar().showMessage('PVF 已切换为自动跟随最新客户端 Script.pvf')

    def _force_sync_pvf(self):
        self.pvf_path,self.pvf_mode=lr.resolve_pvf_path(self.res_cfg)
        self.pvf_fp=lr.pvf_fingerprint(self.pvf_path)
        if not self.pvf_path:
            QMessageBox.warning(self,'未找到 PVF','未检测到可用的 PVF 文件，请点击「选择 PVF…」手动指定。')
            return
        self._start_pvf_sync(self.pvf_path, force=True)

    def _choose_npk_dir(self):
        folder=QFileDialog.getExistingDirectory(self,'选择 NPK 资源目录（ImagePacks2）',str(self.npk_dir))
        if not folder:
            return
        p=Path(folder)
        self.res_cfg['npk_mode']='manual'
        self.res_cfg['npk_dir']=str(p)
        lr.save_config(self.res_cfg)
        self.npk_dir,self.npk_mode=p,'manual'
        self.npk_snap=lr.npk_snapshot(self.npk_dir,self.extra_npk_dirs)
        self._apply_npk_change(silent=False)

    def _use_auto_npk(self):
        self.res_cfg['npk_mode']='auto'
        self.res_cfg['npk_dir']=''
        lr.save_config(self.res_cfg)
        self.npk_dir,self.extra_npk_dirs,self.npk_mode=lr.resolve_npk_dirs(self.res_cfg)
        self.npk_snap=lr.npk_snapshot(self.npk_dir,self.extra_npk_dirs)
        self._apply_npk_change(silent=False)

    def _refresh_npk_now(self, silent=False):
        self.npk_dir,self.extra_npk_dirs,self.npk_mode=lr.resolve_npk_dirs(self.res_cfg)
        self.npk_snap=lr.npk_snapshot(self.npk_dir,self.extra_npk_dirs)
        self._apply_npk_change(silent=silent)

    def refresh_status(self):
        state=core.gateway()
        summary=core.server_status_summary(state) if state else {'online':False}
        if state:
            if state.get('avatar_gm'):
                gm_txt='支持在线物品、属性、多空间背包与时装'
            elif state.get('character_gm'):
                gm_txt='在线物品与属性（重启服务端启用实时时装）'
            elif state.get('online_item_grants'):
                gm_txt='在线物品（重启网关启用角色属性）'
            elif state.get('launcher_gm'):
                gm_txt='仅离线'
            else:
                gm_txt='旧版不支持'
            stack_line=f'\n网络栈：{summary["stack_summary"]}' if summary.get('stack_summary') else ''
            full_gw='网关在线  /  '+state['address']+stack_line+'\nGM 发放：'+gm_txt
            self.gateway_label.setText('网关在线  /  '+state['address']+'\nGM：'+gm_txt)
            self.gateway_label.setToolTip(full_gw)
        else:
            self.gateway_label.setText('网关离线\n可一键启动或仅启动网关')
            self.gateway_label.setToolTip('')
        if hasattr(self,'title_bar'):
            self.title_bar.set_gateway_online(bool(state), (state['address'] if state else ''))
        if hasattr(self,'hero_launch_btn') and hasattr(self.hero_launch_btn,'set_online'):
            self.hero_launch_btn.set_online(
                bool(state),
                f'网关 {state["address"]} 在线' if state else '本地服就绪 · 点击启动并登录',
            )
        if hasattr(self,'home_srv_badge'):
            if state:
                pid=state.get('pid','-')
                acct_tag=f' · 账号 {state["account"]}' if state.get('account') else ''
                stack_tag=f' · {summary["stack_summary"]}' if summary.get('stack_summary') else ''
                self.home_srv_badge.setText('● 运行中')
                self.home_srv_badge.setStyleSheet(
                    'color:#4ade80;font-size:12px;font-weight:bold;background:rgba(34,197,94,0.16);'
                    'border:1px solid rgba(74,222,128,0.45);border-radius:8px;padding:3px 10px;'
                )
                self.home_srv_detail.setText(f'网关 {state["address"]}{acct_tag} · PID {pid}{stack_tag} · GM：{gm_txt}')
                self.srv_start_btn.setEnabled(False)
                self.srv_restart_btn.setEnabled(True)
                self.srv_stop_btn.setEnabled(True)
            else:
                self.home_srv_badge.setText('● 未启动')
                self.home_srv_badge.setStyleSheet(
                    'color:#fca5a5;font-size:12px;font-weight:bold;background:rgba(239,68,68,0.16);'
                    'border:1px solid rgba(248,113,113,0.45);border-radius:8px;padding:3px 10px;'
                )
                self.home_srv_detail.setText('100 级本地服务端未运行 · 可点击「启动服务端」一键拉起新版 US100 v2.24 网关')
                self.srv_start_btn.setEnabled(True)
                self.srv_restart_btn.setEnabled(False)
                self.srv_stop_btn.setEnabled(False)
        self.refresh_delivery(state)
        if getattr(self, '_display_clamped', False):
            self._on_screen_geometry_changed()

    def _on_auto_stop_server_toggled(self, checked: bool):
        self.res_cfg['auto_stop_server_on_exit'] = bool(checked)
        lr.save_config(self.res_cfg)
        self.statusBar().showMessage(
            '已开启：退出游戏后将自动结束本地 100 级服务端。' if checked
            else '已关闭：退出游戏后将保留本地 100 级服务端运行。'
        )

    def _poll_game_exit(self):
        running = bool(core.client_up())
        if running:
            self._game_was_running = True
            return
        if not self._game_was_running:
            return
        self._game_was_running = False
        if not (hasattr(self, 'auto_stop_srv_chk') and self.auto_stop_srv_chk.isChecked()):
            return
        if self.busy or self._auto_stopping_server:
            return
        if core.gateway() is None:
            self.refresh_status()
            self.statusBar().showMessage('检测到游戏已退出，本地 100 级服务端已自动结束。')
            return
        self._auto_stopping_server = True
        self.statusBar().showMessage('检测到游戏已退出，正在自动结束本地 100 级服务端…')
        def emit_auto(text: str):
            try:
                self.signals.auto_stopped.emit(text)
            except RuntimeError:
                pass

        def worker():
            try:
                # Briefly defer to us100_client.py --launcher-managed if it is already stopping the server.
                for _ in range(6):
                    time.sleep(0.2)
                    if core.client_up():
                        emit_auto('检测到游戏已重新启动，已取消自动关服。')
                        return
                    if core.gateway() is None:
                        emit_auto('检测到游戏已退出，本地 100 级服务端已自动结束。')
                        return
                if not core.auto_stop_server_on_exit():
                    emit_auto('已关闭自动关服，本地 100 级服务端保持运行。')
                    return
                if core.client_up():
                    emit_auto('检测到游戏已重新启动，已取消自动关服。')
                    return
                if core.gateway() is None:
                    emit_auto('检测到游戏已退出，本地 100 级服务端已自动结束。')
                    return
                msg = core.stop_server()
                emit_auto(f'游戏已退出，已自动关闭本地服务端：{msg}')
            except Exception as exc:
                emit_auto(f'游戏已退出，但自动关闭服务端失败：{exc}')
        threading.Thread(target=worker, daemon=True).start()

    def _on_auto_server_stopped(self, msg: str):
        self._auto_stopping_server = False
        self.refresh_status()
        self.refresh_roles()
        self.statusBar().showMessage(msg)

    def _on_start_server_clicked(self):
        self.start_work('正在启动本地 100 级服务端网关…', lambda: core.login(True))

    def _on_restart_server_clicked(self):
        if core.client_up():
            if QMessageBox.question(
                self, '确认重启服务端',
                '检测到游戏客户端正在运行，重启服务端会导致当前连接断开。\n确定要重启 100 级服务端吗？'
            ) != QMessageBox.Yes:
                return
        self.start_work('正在重启本地 100 级服务端网关…', core.restart_server)

    def _on_stop_server_clicked(self):
        if core.client_up():
            if QMessageBox.question(
                self, '确认关闭服务端',
                '检测到游戏客户端正在运行，关闭服务端会断开当前游戏连接。\n确定要关闭 100 级服务端吗？'
            ) != QMessageBox.Yes:
                return
        self.start_work('正在关闭本地 100 级服务端网关…', core.stop_server)

    def start_work(self,description,work):
        if self.busy:
            self.statusBar().showMessage('上一项操作尚未完成。');return
        self.busy=True;self.statusBar().showMessage(description)
        def run():
            try:self.signals.done.emit(True,work() or '操作完成')
            except Exception as exc:self.signals.done.emit(False,str(exc))
        threading.Thread(target=run,daemon=True).start()

    def _set_confirm_password_visible(self, visible: bool):
        if hasattr(self,'pwd_confirm_lbl'):
            self.pwd_confirm_lbl.setVisible(visible)
        if hasattr(self,'pwd_confirm_input'):
            self.pwd_confirm_input.setVisible(visible)
        if hasattr(self,'auth_row_spacer'):
            self.auth_row_spacer.setVisible(not visible)

    def _refresh_account_ui(self):
        if not hasattr(self,'acc_status_lbl'):
            return
        db_ok=core.db_exists()
        accts=core.list_accounts(include_dev=False) if db_ok else []
        active=core.active_account()
        if active and (not db_ok or core.account_id(active) is None):
            core.logout_account()
            active=None
        with QSignalBlocker(self.acc_pick_combo):
            self.acc_pick_combo.clear()
            if accts:
                self.acc_pick_combo.addItem(f'已有账号 ({len(accts)})…','')
                for row in accts:
                    self.acc_pick_combo.addItem(row['username'],row['username'])
                if active:
                    idx=self.acc_pick_combo.findData(active)
                    if idx>=0:
                        self.acc_pick_combo.setCurrentIndex(idx)
            else:
                self.acc_pick_combo.addItem('暂无已建账号','')
        self.logout_acc_btn.setEnabled(bool(active))
        if hasattr(self,'delete_db_btn'):
            self.delete_db_btn.setEnabled(bool(db_ok))
        self._set_confirm_password_visible(not bool(active))
        if hasattr(self,'title_bar') and hasattr(self.title_bar,'set_account_badge'):
            self.title_bar.set_account_badge(active)
        if active:
            role_cnt=len(core.roles(active))
            self.acc_status_lbl.setText(
                f'● 已登录账号：{active}  ·  数据库已就绪  ·  已建角色 {role_cnt}  ·  可点击「立即进入 100 级世界」选频道游玩'
            )
            self.acc_status_lbl.setStyleSheet(
                'color:#4ade80;font-size:12px;font-weight:bold;border:none;background:transparent;'
            )
        elif db_ok and accts:
            self.acc_status_lbl.setText(
                f'● 数据库已就绪（共 {len(accts)} 个已注册账号）· 请输入账号和密码点击「登录账号」，或创建新账号'
            )
            self.acc_status_lbl.setStyleSheet(
                'color:#fde047;font-size:12px;font-weight:bold;border:none;background:transparent;'
            )
        elif db_ok:
            self.acc_status_lbl.setText(
                '● 数据库中尚未创建带密码的玩家账号 · 请输入账号、密码与确认密码点击「创建账号」'
            )
            self.acc_status_lbl.setStyleSheet(
                'color:#fbbf24;font-size:12px;font-weight:bold;border:none;background:transparent;'
            )
        else:
            self.acc_status_lbl.setText(
                '● 数据库尚未生成 · 只有创建账号及密码才会形成数据库，之后方可进入游戏选频道游玩'
            )
            self.acc_status_lbl.setStyleSheet(
                'color:#f87171;font-size:12px;font-weight:bold;border:none;background:transparent;'
            )

    def _on_account_picked(self,*_):
        picked=self.acc_pick_combo.currentData() or ''
        if picked:
            self.acc_input.setText(picked)
            self.pwd_input.setFocus()

    def _on_create_account_clicked(self):
        if hasattr(self,'pwd_confirm_input') and self.pwd_confirm_input.isHidden():
            self._set_confirm_password_visible(True)
            self.pwd_confirm_input.clear()
            self.pwd_confirm_input.setFocus()
            self.statusBar().showMessage('请输入新账号、密码与确认密码后再次点击「创建账号」')
            return
        username=self.acc_input.text().strip()
        pwd=self.pwd_input.text()
        pwd2=self.pwd_confirm_input.text()
        try:
            res=core.create_account(username,pwd,confirm_password=pwd2)
        except Exception as exc:
            QMessageBox.warning(self,'创建账号失败',str(exc))
            return
        self.acc_input.setText(res['username'])
        self.pwd_input.clear()
        self.pwd_confirm_input.clear()
        self._refresh_account_ui()
        self.refresh_roles()
        self.refresh_status()
        db_hint='已自动生成本地数据库 (us100.db)' if res['db_created'] else '已写入本地数据库 (us100.db)'
        msg=f'账号「{res["username"]}」创建并登录成功，{db_hint}。现在可点击「立即进入 100 级世界」选频道游玩！'
        self.statusBar().showMessage(msg)
        QMessageBox.information(self,'创建账号成功',msg)

    def _on_login_account_clicked(self):
        username=self.acc_input.text().strip()
        pwd=self.pwd_input.text()
        try:
            res=core.authenticate_account(username,pwd)
        except Exception as exc:
            QMessageBox.warning(self,'账号登录失败',str(exc))
            return
        self.acc_input.setText(res['username'])
        self.pwd_input.clear()
        self.pwd_confirm_input.clear()
        self._refresh_account_ui()
        self.refresh_roles()
        self.refresh_status()
        msg=f'账号「{res["username"]}」验证通过，可点击「立即进入 100 级世界」选频道游玩。'
        self.statusBar().showMessage(msg)

    def _on_logout_account_clicked(self):
        old=core.active_account()
        core.logout_account()
        self.pwd_input.clear()
        self.pwd_confirm_input.clear()
        self._refresh_account_ui()
        self.refresh_roles()
        self.refresh_status()
        if old:
            self.statusBar().showMessage(f'已退出账号「{old}」，请重新登录或创建账号。')

    def _on_delete_db_clicked(self):
        if self.busy:
            self.statusBar().showMessage('上一项操作尚未完成，请稍后再删除数据库。')
            return
        if not core.db_exists():
            self._refresh_account_ui()
            QMessageBox.information(self,'暂无数据库','当前本地数据库尚未生成，无需删除。')
            return
        if core.client_up():
            QMessageBox.warning(self,'无法删除数据库','游戏客户端正在运行，请先退出游戏后再删除数据库。')
            return
        info=core.database_summary()
        gw_hint='\n检测到本地服务端正在运行，确认后将自动停止服务端再删除。' if core.gateway() is not None else ''
        if info['corrupted']:
            detail='当前数据库文件内容异常或已损坏，删除后可重新创建全新数据库。'
        else:
            size_kb=info['size_bytes']/1024.0
            detail=f'当前包含：{info["account_count"]} 个账号、{info["character_count"]} 个角色（约 {size_kb:.1f} KB）。'
        prompt=(
            f'即将永久删除本地数据库文件：\n{info["db_path"]}\n\n'
            f'{detail}\n'
            '删除后所有账号、密码、角色、装备与存档数据将无法恢复，'
            '忘记账号密码时可借此重置，随后输入新账号密码即可重新生成数据库。'
            f'{gw_hint}\n\n确定要删除本地数据库吗？'
        )
        ans=QMessageBox.warning(
            self,'确认删除本地数据库',prompt,
            QMessageBox.Yes | QMessageBox.No,QMessageBox.No,
        )
        if ans != QMessageBox.Yes:
            return
        try:
            res=core.delete_database()
        except Exception as exc:
            QMessageBox.warning(self,'删除数据库失败',str(exc))
            return
        self.acc_input.clear()
        self.pwd_input.clear()
        self.pwd_confirm_input.clear()
        if res.get('pending_cleared'):
            self.last_grant=''
        self._refresh_account_ui()
        self.refresh_roles()
        self.refresh_status()
        stop_note='（已自动停止运行中的本地服务端）' if res.get('server_stopped') else ''
        msg=f'已删除本地数据库 ({res["db_path"]}){stop_note}。现在可直接输入新账号及密码点击「创建账号」重新生成数据库。'
        self.statusBar().showMessage(msg)
        QMessageBox.information(self,'数据库已删除',msg)

    def finished(self,ok,message):
        self.busy=False;self.statusBar().showMessage(message)
        self._refresh_account_ui();self.refresh_roles()
        self.refresh_status();self.refresh_mods();self.font_panel.refresh()
        self._refresh_npk_now(silent=True)
        if ok and hasattr(self,'mod_panel') and ('PVF' in message or '原版' in message):
            self.check_live_resources(auto_sync=os.environ.get('ATELIER_NO_AUTO_SYNC')!='1')
        if not ok:QMessageBox.warning(self,'操作未完成',message)

    def closeEvent(self,event):
        if self.busy:
            self.statusBar().showMessage('操作进行中，请在完成后关闭窗口。');event.ignore()
        else:
            self.timer.stop()
            self.game_watch_timer.stop()
            self.resource_timer.stop()
            if hasattr(self,'root_widget') and hasattr(self.root_widget,'stop_animation'):
                self.root_widget.stop_animation()
            if hasattr(self,'_carousel_timer'):
                self._carousel_timer.stop()
            super().closeEvent(event)

    def _on_launch_clicked(self):
        self.start_work('正在检查网关并启动 100US 客户端…',core.login)

    def _show_official_server_menu(self):
        from PySide6.QtWidgets import QMenu, QWidgetAction
        menu=QMenu(self.official_srv_btn)
        box=QWidget()
        bl=QVBoxLayout(box);bl.setContentsMargins(12,10,12,10);bl.setSpacing(6)
        t1=QLabel('区服线路');t1.setStyleSheet('font-size:11px;font-weight:bold;color:#ffffff;border:none;')
        v1=QLabel(self.srv_combo.currentText());v1.setStyleSheet('font-size:12px;color:#86efac;border:none;')
        t2=QLabel('客户端路径');t2.setStyleSheet('font-size:11px;font-weight:bold;color:#cbd5e1;border:none;')
        v2=QLabel(self.exe_path_input.text());v2.setStyleSheet('font-size:11px;color:#94a3b8;border:none;')
        v2.setWordWrap(True);v2.setMaximumWidth(320)
        bl.addWidget(t1);bl.addWidget(v1);bl.addWidget(t2);bl.addWidget(v2)
        wa=QWidgetAction(menu);wa.setDefaultWidget(box);menu.addAction(wa)
        pos=self.official_srv_btn.mapToGlobal(self.official_srv_btn.rect().topLeft())
        pos.setY(pos.y()-115)
        menu.exec(pos)

    def _mount_official_aux_tabs(self, is_official: bool):
        if not hasattr(self,'_classic_srv_card') or not hasattr(self,'res_drawer'):
            return
        if is_official:
            self.home_conn_box.setObjectName('OfficialConnBox')
            self.home_conn_box.setStyleSheet('QFrame#OfficialConnBox{background:transparent;border:none;}')
            self.home_conn_box.setMaximumWidth(424)
            # Move 4 auth action buttons to their own dedicated spacious row inside V5 card
            for b in (self.create_acc_btn, self.login_acc_btn, self.logout_acc_btn, self.delete_db_btn):
                self._off_acc_btns_row.addWidget(b, 1)
            # Compact sleek server status row inside Tab 1 (no vertical stretching!)
            self.home_srv_badge.setSizePolicy(QSizePolicy.Maximum, QSizePolicy.Fixed)
            self._off_srv_hdr_row.insertWidget(1, self.home_srv_badge)
            self._off_srv_host.insertWidget(1, self.home_srv_detail)
            srv_btns_row=self._off_srv_btns_row
            for b in (self.srv_start_btn, self.srv_restart_btn, self.srv_stop_btn):
                srv_btns_row.addWidget(b, 1)
            self._off_res_host.addWidget(self.res_drawer)
            self.res_drawer.setVisible(True)
            self.res_drawer.setStyleSheet('QFrame#PanelCard{background:transparent;border:none;}')
            self.srv_combo.setVisible(False)
            self.exe_path_input.setVisible(False)
            self.acc_pick_combo.setMinimumWidth(86)
            for lbl in self._classic_exe_labels:
                lbl.setVisible(False)
            self._classic_conn_host.setContentsMargins(2, 2, 2, 0)
            self._classic_conn_host.setSpacing(5)
        else:
            ed=launcher_editions.get_edition(self.res_cfg.get('launcher_edition','wisdom_mythic'))
            pal=ed['palette']
            self.home_conn_box.setObjectName('ClassicConnBox')
            self.home_conn_box.setStyleSheet(
                f"QFrame#ClassicConnBox{{background:{pal['conn_bg']};border:1px solid {pal['conn_border']};border-radius:10px;}}"
            )
            self.home_conn_box.setMaximumWidth(640)
            # Restore 4 auth buttons into classic auth_row right before auth_row_spacer
            ar=self._classic_auth_row
            for idx_b, b in enumerate((self.create_acc_btn, self.login_acc_btn, self.logout_acc_btn, self.delete_db_btn)):
                ar.insertWidget(2 + idx_b, b)
            self.home_srv_badge.setSizePolicy(QSizePolicy.Preferred, QSizePolicy.Preferred)
            sl=self._classic_srv_lay
            sl.insertWidget(2, self.home_srv_badge)
            sl.insertWidget(3, self.home_srv_detail, 1)
            sl.insertWidget(4, self.auto_stop_srv_chk)
            sl.insertWidget(5, self.srv_start_btn)
            sl.insertWidget(6, self.srv_restart_btn)
            sl.insertWidget(7, self.srv_stop_btn)
            self._classic_home_lay.insertWidget(2, self.res_drawer)
            self.res_drawer.setVisible(False)
            self.res_drawer.setStyleSheet('')
            self.srv_combo.setVisible(True)
            self.exe_path_input.setVisible(True)
            self.acc_pick_combo.setMinimumWidth(135)
            for lbl in self._classic_exe_labels:
                lbl.setVisible(True)
            self._classic_conn_host.setContentsMargins(14, 10, 14, 10)
            self._classic_conn_host.setSpacing(7)

    def _toggle_res_drawer(self):
        if not hasattr(self,'res_drawer'):
            return
        vis = not self.res_drawer.isVisible()
        self.res_drawer.setVisible(vis)
        if hasattr(self,'res_toggle_btn'):
            self.res_toggle_btn.setText('收起资源' if vis else '资源源 ▼')

    def decorate_home(self,layout):
        # 一体化 52px 服务端与资源快捷控制条（PVF/NPK 详情折叠入下方抽屉，让首页通透优雅）
        self._classic_home_lay = layout
        srv_card=self._classic_srv_card=QFrame();srv_card.setObjectName('PanelCard')
        sl=self._classic_srv_lay=QHBoxLayout(srv_card);sl.setContentsMargins(16,9,16,9);sl.setSpacing(8)
        self._classic_exe_labels = [lbl for lbl in self.home_conn_box.findChildren(QLabel) if lbl.text() in ('线路:','客户端:')]
        self._off_srv_hdr_row = QHBoxLayout(); self._off_srv_hdr_row.setSpacing(8)
        off_slbl = QLabel('100 级本地服务端'); off_slbl.setStyleSheet('font-size:13px;font-weight:bold;color:#f1f5f9;border:none;background:transparent;')
        self._off_srv_hdr_row.addWidget(off_slbl)
        self._off_srv_hdr_row.addStretch(1)
        self._off_srv_host.addLayout(self._off_srv_hdr_row)
        self._off_srv_btns_row = QHBoxLayout(); self._off_srv_btns_row.setSpacing(6)
        self._off_srv_host.addLayout(self._off_srv_btns_row)
        self._off_srv_host.addStretch(1)
        s_ico=QLabel();s_ico.setPixmap(ui_icons.render_pixmap('server',17,active=True))
        s_ico.setStyleSheet('border:none;background:transparent;')
        sl.addWidget(s_ico)
        s_title=QLabel('100 级服务端')
        s_title.setStyleSheet('font-size:13px;font-weight:bold;color:#ffe285;border:none;background:transparent;')
        sl.addWidget(s_title)
        self.home_srv_badge=QLabel('● 检测中')
        sl.addWidget(self.home_srv_badge)
        self.home_srv_detail=ElidedLabel('正在检测本地网关状态…')
        self.home_srv_detail.setStyleSheet('font-size:11px;color:#d6cbb7;border:none;background:transparent;')
        sl.addWidget(self.home_srv_detail,1)

        self.auto_stop_srv_chk=QCheckBox('退游自动关服')
        self.auto_stop_srv_chk.setChecked(bool(self.res_cfg.get('auto_stop_server_on_exit',True)))
        self.auto_stop_srv_chk.setToolTip('退出游戏客户端（DFO.exe）后自动结束本地 100 级服务端；即使提前关闭登录器窗口也会在退出游戏后自动结束。')
        self.auto_stop_srv_chk.setStyleSheet('color:#d6cbb7;font-size:11px;border:none;background:transparent;padding-right:2px;')
        self.auto_stop_srv_chk.toggled.connect(self._on_auto_stop_server_toggled)
        sl.addWidget(self.auto_stop_srv_chk)

        self.srv_start_btn=btn('启动',self._on_start_server_clicked,True)
        self.srv_start_btn.setIcon(ui_icons.vector_icon('server_start',14,active=True,dark_fg=True))
        self.srv_start_btn.setIconSize(QSize(14,14))
        self.srv_start_btn.setCursor(Qt.PointingHandCursor)

        self.srv_restart_btn=btn('重启',self._on_restart_server_clicked)
        self.srv_restart_btn.setIcon(ui_icons.vector_icon('refresh',14,active=True))
        self.srv_restart_btn.setIconSize(QSize(14,14))
        self.srv_restart_btn.setCursor(Qt.PointingHandCursor)

        self.srv_stop_btn=btn('关闭',self._on_stop_server_clicked)
        self.srv_stop_btn.setIcon(ui_icons.vector_icon('server_stop',14,active=True))
        self.srv_stop_btn.setIconSize(QSize(14,14))
        self.srv_stop_btn.setCursor(Qt.PointingHandCursor)
        self.srv_stop_btn.setStyleSheet(
            "QPushButton{background:rgba(76,20,30,0.82);color:#fecaca;"
            "border:1px solid rgba(248,113,113,0.52);border-radius:8px;padding:6px 11px;font-size:12px;font-weight:bold;}"
            "QPushButton:hover{background:rgba(153,27,27,0.92);border-color:#fca5a5;color:#ffffff;}"
            "QPushButton:disabled{background:rgba(28,22,34,0.45);color:#756b7d;border-color:rgba(160,145,170,0.22);}"
        )

        self.res_toggle_btn=btn('资源源 ▼',self._toggle_res_drawer)
        self.res_toggle_btn.setCursor(Qt.PointingHandCursor)
        self.res_toggle_btn.setToolTip('展开/收起实时 PVF 脚本源与 NPK 资源包管理面板')

        sl.addWidget(self.srv_start_btn)
        sl.addWidget(self.srv_restart_btn)
        sl.addWidget(self.srv_stop_btn)
        sl.addWidget(self.res_toggle_btn)
        layout.addWidget(srv_card)

        # 可折叠 PVF/NPK 实时资源抽屉（默认收起，保持大厅级通透构图）
        res_card=self.res_drawer=QFrame();res_card.setObjectName('PanelCard')
        rl=QVBoxLayout(res_card);rl.setContentsMargins(14,8,14,8);rl.setSpacing(4)
        r_hdr=QHBoxLayout();r_hdr.setSpacing(7)
        r_ico=QLabel();r_ico.setPixmap(ui_icons.render_pixmap('refresh',15,active=True))
        r_ico.setStyleSheet('border:none;background:transparent;')
        r_hdr.addWidget(r_ico)
        r_title=QLabel('实时资源源 · PVF 与 NPK 自动检测与切换')
        r_title.setStyleSheet('font-size:13px;font-weight:bold;color:#ffe285;border:none;background:transparent;')
        r_hdr.addWidget(r_title)
        r_sub=QLabel('实时追踪客户端文件变动 · 自动热重载')
        r_sub.setStyleSheet('font-size:11px;color:#92d6c8;border:none;background:transparent;')
        r_hdr.addStretch();r_hdr.addWidget(r_sub)
        rl.addLayout(r_hdr)

        pvf_row=QHBoxLayout();pvf_row.setSpacing(8)
        lp=QLabel('PVF 脚本源:');lp.setStyleSheet('color:#d4c6a8;border:none;background:transparent;')
        pvf_row.addWidget(lp)
        self.pvf_status_lbl=ElidedLabel('检测中…')
        pvf_row.addWidget(self.pvf_status_lbl,1)
        pvf_row.addWidget(btn('自动最新',self._use_auto_pvf))
        pvf_row.addWidget(btn('选择 PVF…',self._choose_pvf))
        sync_b=btn(' 立即同步',self._force_sync_pvf,True)
        sync_b.setIcon(ui_icons.vector_icon('refresh',14,active=True,dark_fg=True));sync_b.setIconSize(QSize(14,14))
        pvf_row.addWidget(sync_b)
        rl.addLayout(pvf_row)

        npk_row=QHBoxLayout();npk_row.setSpacing(8)
        ln=QLabel('NPK 资源包:');ln.setStyleSheet('color:#d4c6a8;border:none;background:transparent;')
        npk_row.addWidget(ln)
        self.npk_status_lbl=ElidedLabel('检测中…')
        self.npk_status_lbl.setStyleSheet('color:#82cabc;font-size:12px;border:none;background:transparent;')
        npk_row.addWidget(self.npk_status_lbl,1)
        npk_row.addWidget(btn('自动客户端',self._use_auto_npk))
        npk_row.addWidget(btn('选择 NPK 目录…',self._choose_npk_dir))
        npk_row.addWidget(btn('刷新 NPK',lambda:self._refresh_npk_now(False)))
        rl.addLayout(npk_row)
        res_card.setVisible(False)
        layout.addWidget(res_card)

        # 三栏 Banana3 图文殿堂卡片（整卡可点击跳转，底部渐变文字清晰可读）
        tiles_row=QHBoxLayout();tiles_row.setSpacing(12)
        self.feature_cards=[]
        feature_specs=[
            ('card_wardrobe.jpg','wardrobe','可视化时装试衣间','11 部位人偶 · 武器装扮 · 动态光环 · 万套礼包',3,'进入试衣间'),
            ('card_character.jpg','character','角色属性与背包','等级 / SP / TP / 转职 / 点券金币 / 任务一键管理',5,'管理角色'),
            ('card_mods.jpg','mods','Mod 工坊与字体','90JP 规范合并入 PVF · 字体定制 · 原版一键还原',4,'打开工坊'),
        ]
        for art_file,icon_name,heading,desc,page_idx,cta in feature_specs:
            fc=launcher_chrome.VisualFeatureCard(
                art_file,icon_name,heading,desc,cta,
                on_click=(lambda idx=page_idx:self.switch_page(idx)),
            )
            tiles_row.addWidget(fc,1)
            self.feature_cards.append(fc)
        layout.addLayout(tiles_row,2)

    def configure_recipient(self,layout):
        self.recipient=QComboBox();layout.addWidget(QLabel('接收角色  /  入队时锁定'));layout.addWidget(self.recipient)
        self.refresh_roles();layout.addWidget(btn('刷新角色',self.refresh_roles))
        self.reason=QLineEdit('GM 发放');self.reason.setMaxLength(160);self.reason.setPlaceholderText('发放原因')
        layout.addWidget(self.reason)

    def refresh_roles(self):
        old=self.recipient.currentData();self.recipient.clear()
        for ident,name in core.roles():self.recipient.addItem(f'{name}  /  {ident}',ident)
        n=self.recipient.findData(old)
        if n>=0:self.recipient.setCurrentIndex(n)

    def configure_receipts(self,layout):
        latest=(0,'')
        for folder in ('pending','receipts'):
            for p in (core.DATA/folder).glob('*.json'):
                try:latest=max(latest,(p.stat().st_mtime_ns,p.stem))
                except FileNotFoundError:pass
        self.last_grant=latest[1]
        self.delivery=QLabel();self.delivery.setWordWrap(True);layout.addWidget(self.delivery)
        layout.addWidget(btn('查询网关回执',self.receipts))
        layout.addWidget(btn('仅启动网关',lambda:self.start_work('正在检查网关…',lambda:core.login(True))))

    def grant_text(self,d):
        if 'error' in d:return '发放失败：'+str(d['error'])
        if 'op_receipt' in d:
            rec=d['op_receipt']
            return '角色属性已生效：'+str(rec.get('summary') or rec.get('action') or '完成')
        if d.get('action'):
            return f'角色属性排队中：[{d["action"]}] 角色 {d.get("character_id","-")} · {d.get("reason","")}'
        confirmed='receipt' in d
        items=d.get('receipt',d).get('items',[])
        if not items:return '回执无物品明细，请核对网关记录'
        it=items[0];ident=it['Template' if confirmed else 'template'];n=it['Amount' if confirmed else 'amount']
        info=self.source.db.execute('select name,cat from item where id=? order by grantmode desc limit 1',(ident,)).fetchone()
        name=f'{info[0]}（{info[1]}）' if info else str(ident)
        if confirmed:return f'已入包：{name} ×{n} · 槽位 '+', '.join(map(str,it.get('Slots',[])))
        return f'已排队，尚未入包：角色 {d["character_id"]} · {name} ×{n}'

    def refresh_delivery(self,state):
        if not self.last_grant:
            self.delivery.setText('确认提交后，在这里查看到账状态。');return
        # The gateway may publish the receipt and remove pending between reads.
        for folder in ('receipts','pending','receipts'):
            try:d=core.read(core.DATA/folder/(self.last_grant+'.json'))
            except FileNotFoundError:continue
            msg=self.grant_text(d)
            if folder=='pending':
                msg+='\n'+('网关处理中，在线角色无需退出。请勿重复提交。' if state and state.get('online_item_grants') else
                            '所有游戏客户端正常退出后，网关才会处理。请勿重复提交。' if state and state.get('launcher_gm')
                            else '请启动支持 GM 的网关处理原单，无需重发。')
            self.delivery.setText('最近一笔 · '+msg);return
        self.delivery.setText('未找到原单或回执，请先查询记录，不要重复提交。')

    def build_equip_set_panel(self):
        return EquipSetPanel(
            self,
            on_queue_pieces=self._on_add_set_to_queue,
            on_grant_pieces=self._on_grant_set_now,
            get_qty=lambda: self.qty_spin.value() if hasattr(self,'qty_spin') else 1,
        )

    def _on_add_set_to_queue(self, set_name, pieces):
        role=self.recipient.currentData()
        if role is None:
            raise ValueError('请先创建并选择接收角色。')
        for item_id, name, _qty in pieces:
            if not self.source.grantmode(item_id):
                raise ValueError(f'套装部件「{name}」({item_id}) 不支持普通背包发放。')
        target=self.recipient.currentText()
        added=0
        for item_id, name, qty in pieces:
            self.added_queue.append((role, item_id, qty))
            self.queue_list.addItem(f'{name} × {qty} → {target}')
            added+=1
        self.statusBar().showMessage(f'已将套装「{set_name}」共 {added} 件加入待发送队列。')

    def _on_grant_set_now(self, set_name, pieces):
        role=self.recipient.currentData()
        if role is None:
            raise ValueError('请先创建并选择接收角色。')
        reason=self.reason.text().strip()
        if not reason:
            raise ValueError('请填写发放原因。')
        for item_id, name, _qty in pieces:
            if not self.source.grantmode(item_id):
                raise ValueError(f'套装部件「{name}」({item_id}) 不支持普通背包发放。')
        target=self.recipient.currentText()
        if QMessageBox.question(
            self, '确认整套发放',
            f'将套装「{set_name}」共 {len(pieces)} 件装备直接发放给 {target}？\n每件独立提交入账（在线角色无需退出）。',
        )!=QMessageBox.Yes:
            return
        submitted=0
        for item_id, _name, qty in pieces:
            self.last_grant=core.submit(role, item_id, qty, reason, self.source)
            submitted+=1
        self.refresh_delivery(core.gateway())
        self.statusBar().showMessage(f'已提交套装「{set_name}」共 {submitted} 件发放请求；以网关入包回执为准。')

    def _on_add_item_to_queue(self,item):
        if not item.grantmode:raise ValueError('该源物品不支持普通背包发放。')
        role=self.recipient.currentData()
        if role is None:raise ValueError('请先创建并选择接收角色。')
        qty=self.qty_spin.value();target=self.recipient.currentText()
        self.added_queue.append((role,item.item_id,qty))
        self.queue_list.addItem(f'{item.name} × {qty} → {target}')

    def _confirm_add_items(self):
        if not self.added_queue:raise ValueError('请先将物品加入待发送队列。')
        reason=self.reason.text().strip()
        if not reason:raise ValueError('请填写发放原因。')
        if QMessageBox.question(self,'确认发放',f'将列表中的 {len(self.added_queue)} 笔物品提交给所示角色？每笔独立入账。')!=QMessageBox.Yes:return
        submitted=0
        while self.added_queue:
            role,ident,amount=self.added_queue[0]
            self.last_grant=core.submit(role,ident,amount,reason,self.source)
            self.added_queue.pop(0);self.queue_list.takeItem(0);submitted+=1
        self.refresh_delivery(core.gateway())
        self.statusBar().showMessage(f'已提交 {submitted} 笔；以网关入包回执为准。')

    def receipts(self):
        dialog=QDialog(self);dialog.setWindowTitle('网关发放回执');dialog.resize(720,400)
        v=QVBoxLayout(dialog);rows=QListWidget();v.addWidget(rows)
        def refresh():
            rows.clear()
            files=[]
            for folder in ('pending','receipts'):
                for p in (core.DATA/folder).glob('*.json'):
                    try:files.append((p.stat().st_mtime,p))
                    except FileNotFoundError:pass
            for _,p in sorted(files,reverse=True)[:150]:
                try:d=core.read(p)
                except FileNotFoundError:continue
                s=self.grant_text(d)
                rows.addItem(f'{p.stem[:10]}    {s}')
            if not rows.count():rows.addItem('暂无发放记录')
        v.addWidget(btn('刷新',refresh));refresh();dialog.exec()

    def _build_abyss_page(self):
        self.drop_page=DropConfigPage(self)
        return self.drop_page

    def save_live(self,disable=False):
        pct=0 if disable else self.chance.value()
        text=self.gear.currentText().strip()
        idx=self.gear.findText(text,Qt.MatchExactly)
        ident=self.gear.itemData(idx) if idx>=0 else int(text) if text.isdecimal() else 0
        maps=[v.data(Qt.UserRole) for v in self.rooms.selectedItems()]
        if pct and (not maps or self.allowed.get(ident,[None])[0]!='装备'):
            raise ValueError('请选中至少一个房间，并选取有效的装备。')
        if QMessageBox.question(self,'确认房间规则',f'保存 {pct}% 额外掉率到本机网关？')!=QMessageBox.Yes:return
        core.save_rule(maps,ident or 0,pct,self.allowed,self.maps)
        self.chance.setValue(pct);self.statusBar().showMessage('已保存。新副本首杀时读取；原掉落表不变。')

    def preset_value(self):
        raw=self.custom_ids_edit.text().replace('，',',').strip()
        ids=[]
        for token in raw.split(',') if raw else []:
            if not token.strip().isdecimal():raise ValueError('物品池只能填写以逗号分隔的装备 ID。')
            ident=int(token)
            if self.allowed.get(ident,[None])[0]!='装备':raise ValueError(f'模板 {ident} 不在可发装备目录中。')
            if ident not in ids:ids.append(ident)
        if self.pool_mode_combo.currentIndex()==2 and not ids:raise ValueError('自定义池不能为空。')
        return dict(scope='GLOBAL_ABYSS',enabled=self.abyss_enable_chk.isChecked(),drop_rate_multiplier=self.drop_rate_spin.value(),
                    mythic_weight_percent=self.mythic_slider.value(),epic_weight_percent=self.epic_slider.value(),
                    pool_mode=self.pool_mode_combo.currentText(),custom_item_ids=ids)

    def restore_preset(self):
        if PRESET.is_file():
            d=core.read(PRESET)
            self.abyss_enable_chk.setChecked(bool(d.get('enabled')))
            self.drop_rate_spin.setValue(d.get('drop_rate_multiplier',3))
            self.mythic_slider.setValue(d.get('mythic_weight_percent',12));self.epic_slider.setValue(d.get('epic_weight_percent',45))
            self.pool_mode_combo.setCurrentText(d.get('pool_mode',''))
            self.custom_ids_edit.setText(','.join(map(str,d.get('custom_item_ids',[]))))
            self.config_preview.setPlainText(json.dumps(d,ensure_ascii=False,indent=2))
        else:self.config_preview.setPlainText('尚未导出预设；打开此页不会写入任何掉落配置。')

    def save_preset(self):
        d=self.preset_value();core.atomic(PRESET,d)
        self.config_preview.setPlainText(json.dumps(d,ensure_ascii=False,indent=2))
        self.statusBar().showMessage(f'仅导出预设，未修改网关规则：{PRESET}')
        QMessageBox.information(self,'预设已导出',f'{PRESET}\n此文件不会改变游戏内掉率。')

    def build_wardrobe(self):
        self.fitting=FittingRoom(self);self.figure=self.fitting.figure
        return self.fitting

    def build_character(self):
        self.character_page=CharacterPage(self)
        return self.character_page

    def build_activities(self):
        self.activity_page=ActivityCenterPage(self)
        return self.activity_page

    def build_ai(self):
        self.ai_page=AICenterPage(self)
        return self.ai_page

    def build_hp(self):
        self.hp_page=GlobalHPPage(self)
        return self.hp_page

    def switch_page(self,index):
        super().switch_page(index)
        if index==1:
            self._render_page()
            if hasattr(self,'equip_set_panel'):
                self.equip_set_panel.refresh(reset_page=False)
        if index==3:self.fitting.activate()
        if index==4:self.refresh_mods();self.font_panel.refresh()
        if index==5:self.character_page.activate()
        if index==6:self.activity_page.activate()
        if index==7:self.ai_page.activate()
        if index==8:self.hp_page.activate()

    def build_mods(self):
        page,lay=panel('Mod 工坊')
        self.font_panel=FontPanel(self);lay.addWidget(self.font_panel)
        self.mod_panel=ModWorkshopPanel(self);lay.addWidget(self.mod_panel,1)
        self.mods=self.mod_panel.list
        return page

    def refresh_mods(self):
        if hasattr(self,'mod_panel'):
            self.mod_panel.refresh()


def apply_theme(app, edition_key='official_cinematic'):
    app.setStyle('Fusion')
    palette=app.palette()
    for role,value in [(QPalette.Window,'#100e15'),(QPalette.WindowText,'#efe7d8'),(QPalette.Base,'#191620'),
                       (QPalette.Text,'#efe7d8'),(QPalette.Button,'#292330'),(QPalette.ButtonText,'#efe7d8'),
                       (QPalette.Highlight,'#856b39'),(QPalette.HighlightedText,'#ffffff')]:
        palette.setColor(role,QColor(value))
    app.setPalette(palette)
    app.setStyleSheet(launcher_editions.build_stylesheet(edition_key)+launcher_editions.build_extra_stylesheet(edition_key))


def main():
    saved_ed=lr.load_config().get('launcher_edition','official_cinematic')
    app=QApplication(sys.argv);apply_theme(app, saved_ed)
    core.DATA.mkdir(parents=True,exist_ok=True);lock=(core.DATA/'window.lock').open('a+b')
    try:msvcrt.locking(lock.fileno(),msvcrt.LK_NBLCK,1)
    except OSError:
        lock.close();QMessageBox.information(None,'地下城与勇士 · 智慧的引导','登录器已经运行。若打开的是旧版，请先关闭旧窗口再启动。');return
    def report(typ,err,tb):
        import traceback
        trace=''.join(traceback.format_exception(typ,err,tb))
        (core.ROOT/'runtime'/'launcher-error.log').write_text(trace,encoding='utf-8')
        QMessageBox.warning(app.activeWindow(),'操作未完成',str(err))
    sys.excepthook=report
    try:
        win=EpicWindow()
        size=app.primaryScreen().availableGeometry()
        win.resize(min(1340,size.width()-24),min(780,size.height()-48))
        win.show();app.exec()
    finally:lock.close()
