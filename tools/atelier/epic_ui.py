"""PySide6 visual layout adapted from the supplied 100US launcher."""
import math
import os
import random
import struct
import zlib
from dataclasses import dataclass, field
from typing import List, Optional

from PySide6.QtCore import QDir, QPointF, QRect, QRectF, QSize, Qt, QTimer
from PySide6.QtGui import (
    QBrush,
    QColor,
    QCursor,
    QImage,
    QLinearGradient,
    QPainter,
    QPainterPath,
    QPen,
    QPixmap,
    QPolygonF,
    QRadialGradient,
)
from PySide6.QtWidgets import (
    QComboBox,
    QDoubleSpinBox,
    QFrame,
    QGraphicsDropShadowEffect,
    QGridLayout,
    QHBoxLayout,
    QLabel,
    QLineEdit,
    QListWidget,
    QMainWindow,
    QPushButton,
    QScrollArea,
    QSizePolicy,
    QSlider,
    QSpinBox,
    QStackedWidget,
    QTextEdit,
    QVBoxLayout,
    QWidget,
    QCheckBox,
)

RARITY_COLORS = {
    "神话": "#ff8c00",
    "史诗": "#ffd700",
    "传说": "#ff7847",
    "勇者": "#ff4d6d",
    "神器": "#f472b6",
    "稀有": "#b366ff",
    "高级": "#68b5ff",
    "普通": "#d4d4d8",
}

from epic_data import JOBS
from item_icons import IconRef
import launcher_chrome
import launcher_editions
from source_library import display_cat
import theme_art
import ui_icons

_ASSETS_DIR = os.path.join(os.path.dirname(os.path.abspath(__file__)), "assets")
QDir.addSearchPath("atelier", _ASSETS_DIR)


@dataclass
class GameItem:
    item_id: int
    name: str
    rarity: str          # 神话 / 史诗 / 传说 / 稀有
    category: str        # 武器 / 上衣 / 下装 / 头肩 / 腰带 / 鞋子 / 手镯 / 项链 / 戒指 / 辅助装备 / 魔法石 / 耳环 / 消耗品
    jobs: List[str]      # ["全职业"] 或指定职业列表
    armor_type: Optional[str] = None  # 布甲 / 皮甲 / 轻甲 / 重甲 / 板甲 / None
    icon: Optional[IconRef] = None
    desc: str = ""
    search_key: str = field(default="", repr=False)
    grantmode: int = 1


def pix(im):
    im = im.convert('RGBA')
    image = QImage(im.tobytes(), im.width, im.height, im.width * 4, QImage.Format_RGBA8888)
    return QPixmap.fromImage(image.copy())


def _four_point_star(cx: float, cy: float, r_out: float, r_in: float, rot: float = 0.0) -> QPolygonF:
    pts = []
    for i in range(8):
        r = r_out if i % 2 == 0 else r_in
        ang = rot + i * (math.pi / 4.0)
        pts.append(QPointF(cx + r * math.cos(ang), cy + r * math.sin(ang)))
    return QPolygonF(pts)


class ScenicRootWidget(QWidget):
    """Full-window Lv.100 animated scenic backdrop with Ken Burns pan, aurora, astrolabe, beams, and mythic particles."""

    _OVERSCAN = 48

    def __init__(self, parent=None):
        super().__init__(parent)
        self.setObjectName("RootWidget")
        self._raw_bg = None
        self._theme_key = "wisdom"
        self._edition_key = "official_cinematic"
        self._page_index = 0
        self._cached_size = None
        self._cached_clear = None
        self._cached_pm = None
        self._phase = 0.0
        self._animated = True
        self._hero_frame = None
        self._play_btn = None

        rng = random.Random(100224)
        self._particles = []
        # Layer 0: soft far bokeh orbs (14)
        for _ in range(14):
            self._particles.append((
                rng.random(), rng.random(),
                0.004 + rng.random() * 0.006,
                0.012 + rng.random() * 0.020,
                0.35 + rng.random() * 0.45,
                8.0 + rng.random() * 14.0,
                0,
                rng.random() * math.tau,
            ))
        # Layer 1: rising golden dust embers (18)
        for _ in range(18):
            self._particles.append((
                rng.random(), rng.random(),
                0.014 + rng.random() * 0.022,
                0.010 + rng.random() * 0.018,
                0.70 + rng.random() * 0.90,
                1.8 + rng.random() * 2.6,
                1,
                rng.random() * math.tau,
            ))
        # Layer 2: twinkling 4-point mythic stars (10)
        for _ in range(10):
            self._particles.append((
                rng.random(), rng.random(),
                0.007 + rng.random() * 0.012,
                0.006 + rng.random() * 0.012,
                0.55 + rng.random() * 0.75,
                5.2 + rng.random() * 5.0,
                2,
                rng.random() * math.tau,
            ))

        self._anim_timer = QTimer(self)
        self._anim_timer.setInterval(33)
        self._anim_timer.timeout.connect(self._on_tick)

    def bind_hero_banner(self, hero):
        self._hero_frame = hero
        if hero is not None:
            hero.set_edition(self._edition_key)
            hero.set_theme_key(self._theme_key)
            hero.set_phase(self._phase)

    def bind_play_button(self, play_btn):
        self._play_btn = play_btn
        if play_btn is not None:
            play_btn.set_edition(self._edition_key)
            play_btn.set_phase(self._phase)

    def set_page_index(self, idx: int):
        self._page_index = int(idx)
        self.update()

    def set_edition(self, key: str):
        new_key = launcher_editions.get_edition(key)["key"]
        if new_key != self._edition_key:
            self._edition_key = new_key
            self._cached_pm = None
        if self._hero_frame is not None:
            self._hero_frame.set_edition(self._edition_key)
        if self._play_btn is not None:
            self._play_btn.set_edition(self._edition_key)
        self.update()

    def set_theme_key(self, key: str):
        self._theme_key = key or "wisdom"
        if self._hero_frame is not None:
            self._hero_frame.set_theme_key(self._theme_key)
        self.update()

    def set_background_image(self, pil_image):
        self._raw_bg = pil_image
        self._cached_size = None
        self._cached_pm = None
        self.update()

    def set_animated(self, enabled: bool):
        self._animated = bool(enabled)
        self._sync_timer_state()
        self.update()

    def stop_animation(self):
        self._anim_timer.stop()

    def _can_animate(self) -> bool:
        if not self._animated:
            return False
        if os.environ.get("QT_QPA_PLATFORM", "").lower() == "offscreen":
            return False
        if not self.isVisible():
            return False
        win = self.window()
        if win is not None and win.isMinimized():
            return False
        return True

    def _sync_timer_state(self):
        if self._can_animate():
            if not self._anim_timer.isActive():
                self._anim_timer.start()
        else:
            if self._anim_timer.isActive():
                self._anim_timer.stop()

    def _on_tick(self):
        if not self._can_animate():
            self._anim_timer.stop()
            return
        self.advance_animation(0.033)

    def advance_animation(self, dt: float = 0.033):
        self._phase += max(0.0, float(dt))
        if self._hero_frame is not None:
            self._hero_frame.set_phase(self._phase)
        if self._play_btn is not None:
            self._play_btn.set_phase(self._phase)
        self.update()

    def showEvent(self, event):
        super().showEvent(event)
        self._sync_timer_state()

    def hideEvent(self, event):
        self._anim_timer.stop()
        super().hideEvent(event)

    def changeEvent(self, event):
        super().changeEvent(event)
        if event.type() in (event.Type.WindowStateChange, event.Type.ActivationChange):
            self._sync_timer_state()

    def paintEvent(self, event):
        w, h = self.width(), self.height()
        if w <= 0 or h <= 0:
            return
        p = QPainter(self)
        try:
            p.setRenderHint(QPainter.Antialiasing, True)
            p.setRenderHint(QPainter.SmoothPixmapTransform, True)
            t = self._phase
            ed = launcher_editions.get_edition(self._edition_key)
            ed_pal = ed["palette"]
            fx_mode = ed["fx_mode"]
            use_clear = bool(ed.get("clear_backdrop", False))
            if self._theme_key and self._theme_key != "edition_art" and self._theme_key in theme_art.WALLPAPER_THEMES:
                wp_pal = theme_art.wallpaper_theme(self._theme_key)
                ar1, ag1, ab1 = wp_pal["aurora_a"]
                ar2, ag2, ab2 = wp_pal["aurora_b"]
                pr, pg, pb = wp_pal["particle"]
                br, bg_c, bb = wp_pal["beam"]
            else:
                ar1, ag1, ab1 = ed_pal["aurora_a"]
                ar2, ag2, ab2 = ed_pal["aurora_b"]
                pr, pg, pb = ed_pal["particle"]
                br, bg_c, bb = ed_pal["beam"]

            # 1. Base era-tuned gradient
            base = QLinearGradient(0, 0, w, h)
            base.setColorAt(0.0, QColor(*ed_pal["base_a"]))
            base.setColorAt(0.5, QColor(*ed_pal["base_mid"]))
            base.setColorAt(1.0, QColor(*ed_pal["base_b"]))
            p.fillRect(self.rect(), base)

            # 2. Ken Burns slow cinematic panning scenic backdrop (zero per-frame PIL resample)
            if self._raw_bg is not None:
                pad = self._OVERSCAN if not use_clear else 24
                if self._cached_size != (w, h) or self._cached_clear != use_clear or self._cached_pm is None:
                    self._cached_pm = pix(theme_art.make_scenic_backdrop(self._raw_bg, w, h, overscan=pad, clear=use_clear))
                    self._cached_size = (w, h)
                    self._cached_clear = use_clear
                pan_x = pad + math.sin(t * 0.11) * (pad * 0.55)
                pan_y = pad + math.cos(t * 0.08) * (pad * 0.45)
                p.drawPixmap(QPointF(0, 0), self._cached_pm, QRectF(pan_x, pan_y, w, h))

                # Subtle edge vignette on V5 home; richer atmospheric veil on classic editions
                vig = QLinearGradient(0, 0, 0, h)
                vig.setColorAt(0.0, QColor(*ed_pal["vig_top"]))
                vig.setColorAt(0.38, QColor(*ed_pal["vig_mid"]))
                vig.setColorAt(1.0, QColor(*ed_pal["vig_bot"]))
                p.fillRect(self.rect(), vig)

            # Dedicated crystal-clear snowfall + prism sky shimmer mode for V5 Official edition
            if fx_mode == "snowfall_prism":
                if self._page_index != 0:
                    # Soft frosted dark veil on sub-pages so tables/cards remain razor-sharp
                    p.fillRect(self.rect(), QColor(12, 16, 24, 186))
                else:
                    # Delicate diagonal sunlight prism sheen drifting near the upper citadel sky
                    sh_u = math.sin(t * 0.25) * 0.14 + 0.54
                    prism = QLinearGradient(w * (sh_u - 0.16), 0, w * (sh_u + 0.16), h * 0.62)
                    prism.setColorAt(0.0, QColor(168, 224, 255, 0))
                    prism.setColorAt(0.5, QColor(232, 246, 255, 22))
                    prism.setColorAt(1.0, QColor(196, 164, 255, 0))
                    p.fillRect(self.rect(), prism)

                # Gently drifting multi-depth arctic snowflakes across full viewport
                p.save()
                p.setPen(Qt.NoPen)
                for x0, y0, spd, damp, dfreq, sz, layer, ph in self._particles:
                    yy = (y0 + t * spd * 1.45) % 1.08 - 0.04
                    xx = (x0 + t * spd * 0.55 + math.sin(t * dfreq + ph) * damp) % 1.0
                    px_pos, py_pos = xx * w, yy * h
                    tw = max(0.0, min(1.0, 0.55 + 0.45 * math.sin(t * 1.5 + ph)))
                    alpha = max(0, min(255, int((95 if layer == 0 else (185 if layer == 1 else 235)) * tw)))
                    r_fl = max(1.3, sz * (0.22 if layer == 0 else (0.72 if layer == 1 else 0.42)))
                    if layer == 0:
                        sg = QRadialGradient(QPointF(px_pos, py_pos), r_fl * 2.4)
                        sg.setColorAt(0.0, QColor(245, 252, 255, alpha))
                        sg.setColorAt(1.0, QColor(245, 252, 255, 0))
                        p.setBrush(sg)
                        p.drawEllipse(QPointF(px_pos, py_pos), r_fl * 2.4, r_fl * 2.4)
                    else:
                        p.setBrush(QColor(248, 252, 255, alpha))
                        p.drawEllipse(QPointF(px_pos, py_pos), r_fl, r_fl)
                p.restore()

                # Clean subtle outer border (no heavy gold bezel)
                p.setBrush(Qt.NoBrush)
                p.setPen(QPen(QColor(255, 255, 255, 42), 1.0))
                p.drawRect(QRectF(0.5, 0.5, w - 1.0, h - 1.0))
                return

            # 3. Dual orbital aurora / magma / gate-light blooms
            if fx_mode == "embers":
                ax1 = w * (0.72 + 0.08 * math.sin(t * 0.25))
                ay1 = h * (0.86 + 0.05 * math.cos(t * 0.29))
                ax2 = w * (0.30 + 0.10 * math.cos(t * 0.19))
                ay2 = h * (0.94 + 0.04 * math.sin(t * 0.22))
            elif fx_mode == "fireflies":
                ax1 = w * (0.76 + 0.06 * math.sin(t * 0.17))
                ay1 = h * (0.48 + 0.07 * math.cos(t * 0.14))
                ax2 = w * (0.28 + 0.07 * math.cos(t * 0.15))
                ay2 = h * (0.70 + 0.06 * math.sin(t * 0.13))
            else:
                ax1 = w * (0.76 + 0.09 * math.sin(t * 0.21))
                ay1 = h * (0.18 + 0.08 * math.cos(t * 0.17))
                ax2 = w * (0.24 + 0.10 * math.cos(t * 0.18))
                ay2 = h * (0.78 + 0.07 * math.sin(t * 0.15))
            r1 = max(w, h) * (0.48 + 0.04 * math.sin(t * 0.33))
            glow1 = QRadialGradient(QPointF(ax1, ay1), r1)
            glow1.setColorAt(0.0, QColor(ar1, ag1, ab1, 62 if fx_mode == "embers" else 56))
            glow1.setColorAt(0.45, QColor(ar1, ag1, ab1, 22))
            glow1.setColorAt(1.0, QColor(0, 0, 0, 0))
            p.fillRect(self.rect(), glow1)

            r2 = max(w, h) * (0.46 + 0.05 * math.cos(t * 0.27))
            glow2 = QRadialGradient(QPointF(ax2, ay2), r2)
            glow2.setColorAt(0.0, QColor(ar2, ag2, ab2, 52 if fx_mode == "embers" else 46))
            glow2.setColorAt(0.45, QColor(ar2, ag2, ab2, 18))
            glow2.setColorAt(1.0, QColor(0, 0, 0, 0))
            p.fillRect(self.rect(), glow2)

            # 4. Mode-specific animated atmospheric centerpiece
            if fx_mode == "aurora_rift":
                # Flowing translucent aurora borealis ribbons across the upper sky
                p.save()
                p.setPen(Qt.NoPen)
                for band in range(3):
                    base_y = h * (0.14 + band * 0.09)
                    amp = 18.0 + band * 7.0
                    band_h = 56.0 + band * 16.0
                    path = QPainterPath()
                    path.moveTo(0, base_y + band_h)
                    steps = 18
                    for s_i in range(steps + 1):
                        sx = (w * s_i) / steps
                        sy = base_y + math.sin(sx * 0.0055 + t * (0.55 + band * 0.18) + band * 1.6) * amp
                        path.lineTo(sx, sy)
                    for s_i in range(steps, -1, -1):
                        sx = (w * s_i) / steps
                        sy = base_y + band_h + math.cos(sx * 0.0045 - t * (0.42 + band * 0.12) + band) * (amp * 0.65)
                        path.lineTo(sx, sy)
                    path.closeSubpath()
                    ag = QLinearGradient(0, base_y - amp, w, base_y + band_h + amp)
                    c1 = (ar1, ag1, ab1) if band % 2 == 0 else (ar2, ag2, ab2)
                    c2 = (ar2, ag2, ab2) if band % 2 == 0 else (ar1, ag1, ab1)
                    ag.setColorAt(0.0, QColor(*c1, 0))
                    ag.setColorAt(0.32, QColor(*c1, max(0, min(255, 26 - band * 5))))
                    ag.setColorAt(0.68, QColor(*c2, max(0, min(255, 30 - band * 6))))
                    ag.setColorAt(1.0, QColor(*c2, 0))
                    p.setBrush(ag)
                    p.drawPath(path)
                p.restore()
            else:
                # Diagonal cathedral / forest / forge volumetric light beams
                p.save()
                for idx_b, (base_pos, width_b, speed_b, alpha_b) in enumerate(((0.18, 170.0, 0.08, 18), (0.62, 230.0, 0.055, 14))):
                    cx_b = w * ((base_pos + math.sin(t * speed_b + idx_b * 1.9) * 0.08))
                    beam_grad = QLinearGradient(cx_b - width_b, 0, cx_b + width_b * 0.4, h)
                    beam_grad.setColorAt(0.0, QColor(br, bg_c, bb, 0))
                    beam_grad.setColorAt(0.35, QColor(br, bg_c, bb, max(0, min(255, int(alpha_b)))))
                    beam_grad.setColorAt(0.65, QColor(br, bg_c, bb, max(0, min(255, int(alpha_b * 0.55)))))
                    beam_grad.setColorAt(1.0, QColor(br, bg_c, bb, 0))
                    beam_poly = QPolygonF([
                        QPointF(cx_b - width_b * 0.65, -20),
                        QPointF(cx_b + width_b * 0.28, -20),
                        QPointF(cx_b - width_b * 0.95, h + 20),
                        QPointF(cx_b - width_b * 1.85, h + 20),
                    ])
                    p.setPen(Qt.NoPen)
                    p.setBrush(beam_grad)
                    p.drawPolygon(beam_poly)
                p.restore()

            # 5. Era-specific rotating sacred geometry / gear / portal ring
            p.save()
            acx, acy = w * 0.84, h * (0.28 if fx_mode != "fireflies" else 0.46)
            base_r = min(w, h) * 0.30
            p.translate(acx, acy)
            p.rotate(t * (2.4 if fx_mode != "embers" else -3.8))
            p.setBrush(Qt.NoBrush)
            if fx_mode == "embers":
                # Heavy forged industrial gear ticks
                p.setPen(QPen(QColor(ar1, ag1, ab1, 24), 1.4))
                p.drawEllipse(QPointF(0, 0), base_r, base_r)
                p.setPen(QPen(QColor(ar2, ag2, ab2, 22), 2.2))
                for k in range(16):
                    ang = k * (math.tau / 16.0)
                    p.drawLine(
                        QPointF(math.cos(ang) * base_r * 0.89, math.sin(ang) * base_r * 0.89),
                        QPointF(math.cos(ang) * base_r * 1.04, math.sin(ang) * base_r * 1.04),
                    )
            elif fx_mode == "fireflies":
                # Soft ancient elven gate arch rings
                p.setPen(QPen(QColor(ar1, ag1, ab1, 22), 1.1, Qt.DotLine))
                p.drawEllipse(QPointF(0, 0), base_r * 0.96, base_r * 0.96)
                p.setPen(QPen(QColor(ar2, ag2, ab2, 20), 1.0))
                p.drawEllipse(QPointF(0, 0), base_r * 0.72, base_r * 0.72)
            elif fx_mode == "aurora_rift":
                # Minimalist concentric orbital rings
                p.setPen(QPen(QColor(ar1, ag1, ab1, 24), 1.0))
                p.drawEllipse(QPointF(0, 0), base_r, base_r * 0.52)
                p.rotate(24.0 + t * 1.5)
                p.setPen(QPen(QColor(ar2, ag2, ab2, 20), 1.0))
                p.drawEllipse(QPointF(0, 0), base_r * 0.86, base_r * 0.44)
            else:
                # Rotating Wisdom's Guide astrolabe crest
                p.setPen(QPen(QColor(ar1, ag1, ab1, 22), 1.0))
                p.drawEllipse(QPointF(0, 0), base_r, base_r)
                p.setPen(QPen(QColor(pr, pg, pb, 16), 1.0, Qt.DashLine))
                p.drawEllipse(QPointF(0, 0), base_r * 0.84, base_r * 0.84)
                p.setPen(QPen(QColor(ar2, ag2, ab2, 20), 0.9))
                p.drawEllipse(QPointF(0, 0), base_r * 0.62, base_r * 0.62)
                p.setPen(QPen(QColor(ar1, ag1, ab1, 26), 1.1))
                for k in range(24):
                    ang = k * (math.tau / 24.0)
                    r_in = base_r * (0.90 if k % 3 == 0 else 0.95)
                    p.drawLine(
                        QPointF(math.cos(ang) * r_in, math.sin(ang) * r_in),
                        QPointF(math.cos(ang) * base_r, math.sin(ang) * base_r),
                    )
            p.restore()

            # 6. Era-specific animated particle system (all alpha clamped 0..255)
            p.save()
            p.setPen(Qt.NoPen)
            for x0, y0, spd, damp, dfreq, sz, layer, ph in self._particles:
                if fx_mode == "embers":
                    # Fast soaring diagonal fire sparks & streaking trails
                    yy = (y0 - t * spd * 2.4) % 1.10 - 0.05
                    xx = (x0 + t * spd * 0.65 + math.sin(t * dfreq + ph) * damp * 0.5) % 1.0
                    px_pos, py_pos = xx * w, yy * h
                    twinkle = max(0.0, min(1.0, 0.45 + 0.55 * math.sin(t * 2.8 + ph)))
                    alpha = max(0, min(255, int((185 if layer > 0 else 95) * twinkle)))
                    p.setPen(QPen(QColor(ar1, ag1, ab1, max(0, min(255, int(alpha * 0.7)))), max(1.0, sz * 0.45), Qt.SolidLine, Qt.RoundCap))
                    p.drawLine(QPointF(px_pos, py_pos), QPointF(px_pos - 6.0 - sz * 1.4, py_pos + 10.0 + sz * 2.2))
                    p.setPen(Qt.NoPen)
                    p.setBrush(QColor(255, 224, 152, alpha))
                    p.drawEllipse(QPointF(px_pos, py_pos), max(1.4, sz * 0.5), max(1.4, sz * 0.5))
                elif fx_mode == "fireflies":
                    # Soft gently wandering forest fireflies with pulsing emerald-gold glow
                    yy = (y0 - t * spd * 0.55 + math.sin(t * dfreq * 0.8 + ph) * 0.025) % 1.08 - 0.04
                    xx = (x0 + math.sin(t * dfreq * 0.7 + ph) * damp * 1.6) % 1.0
                    px_pos, py_pos = xx * w, yy * h
                    twinkle = max(0.0, min(1.0, 0.32 + 0.68 * (0.5 + 0.5 * math.sin(t * 1.65 + ph))))
                    glow_r = max(4.5, sz * (1.2 if layer == 0 else 2.6))
                    halo = QRadialGradient(QPointF(px_pos, py_pos), glow_r)
                    fc = (ar1, ag1, ab1) if ph < 3.4 else (ar2, ag2, ab2)
                    halo.setColorAt(0.0, QColor(*fc, max(0, min(255, int(115 * twinkle)))))
                    halo.setColorAt(1.0, QColor(0, 0, 0, 0))
                    p.setBrush(halo)
                    p.drawEllipse(QPointF(px_pos, py_pos), glow_r, glow_r)
                    if layer > 0:
                        p.setBrush(QColor(242, 255, 222, max(0, min(255, int(210 * twinkle)))))
                        p.drawEllipse(QPointF(px_pos, py_pos), 2.1, 2.1)
                elif fx_mode == "aurora_rift":
                    # Crisp drifting starlight + subtle diagonal shooting-star glints
                    yy = (y0 - t * spd * 0.9) % 1.08 - 0.04
                    xx = (x0 + math.sin(t * dfreq + ph) * damp) % 1.0
                    px_pos, py_pos = xx * w, yy * h
                    twinkle = max(0.0, min(1.0, 0.50 + 0.50 * math.sin(t * (1.35 + layer * 0.8) + ph)))
                    if layer == 0:
                        alpha = max(0, min(255, int(24 * twinkle)))
                        orb = QRadialGradient(QPointF(px_pos, py_pos), sz)
                        orb.setColorAt(0.0, QColor(ar1 if ph < 3.1 else ar2, ag1 if ph < 3.1 else ag2, ab1 if ph < 3.1 else ab2, alpha))
                        orb.setColorAt(1.0, QColor(0, 0, 0, 0))
                        p.setBrush(orb)
                        p.drawEllipse(QPointF(px_pos, py_pos), sz, sz)
                    else:
                        alpha = max(0, min(255, int(165 * twinkle)))
                        sr = max(2.2, sz * (0.78 + 0.32 * twinkle))
                        p.setBrush(QColor(228, 250, 255, alpha))
                        if layer == 2:
                            p.drawPolygon(_four_point_star(px_pos, py_pos, sr, sr * 0.22, rot=t * 0.25 + ph))
                        else:
                            p.drawEllipse(QPointF(px_pos, py_pos), sr * 0.55, sr * 0.55)
                else:
                    # Mythic 3-layer bokeh, golden embers & twinkling 4-point stars
                    yy = (y0 - t * spd) % 1.08 - 0.04
                    xx = (x0 + math.sin(t * dfreq + ph) * damp) % 1.0
                    px_pos = xx * w
                    py_pos = yy * h
                    twinkle = max(0.0, min(1.0, 0.52 + 0.48 * math.sin(t * (1.2 + layer * 0.85) + ph)))
                    if layer == 0:
                        alpha = max(0, min(255, int(20 * twinkle)))
                        orb = QRadialGradient(QPointF(px_pos, py_pos), sz)
                        orb.setColorAt(0.0, QColor(ar1 if ph < 3.1 else ar2, ag1 if ph < 3.1 else ag2, ab1 if ph < 3.1 else ab2, alpha))
                        orb.setColorAt(1.0, QColor(0, 0, 0, 0))
                        p.setBrush(orb)
                        p.drawEllipse(QPointF(px_pos, py_pos), sz, sz)
                    elif layer == 1:
                        alpha = max(0, min(255, int(125 * twinkle)))
                        p.setBrush(QColor(pr, pg, pb, alpha))
                        p.drawEllipse(QPointF(px_pos, py_pos), sz, sz)
                    else:
                        alpha = max(0, min(255, int(155 * twinkle)))
                        sr = sz * (0.72 + 0.35 * twinkle)
                        sg = QRadialGradient(QPointF(px_pos, py_pos), sr * 1.4)
                        sg.setColorAt(0.0, QColor(pr, pg, pb, max(0, min(255, int(alpha * 0.45)))))
                        sg.setColorAt(1.0, QColor(0, 0, 0, 0))
                        p.setBrush(sg)
                        p.drawEllipse(QPointF(px_pos, py_pos), sr * 1.4, sr * 1.4)
                        p.setBrush(QColor(255, 250, 224, alpha))
                        p.drawPolygon(_four_point_star(px_pos, py_pos, sr, sr * 0.24, rot=t * 0.35 + ph))
            p.restore()

            # 7. Flowing shimmer top hairline harmonized to active edition
            shimmer_pos = max(0.06, min(0.94, math.sin(t * 0.42) * 0.44 + 0.5))
            left_stop = max(0.02, shimmer_pos - 0.22)
            right_stop = min(0.98, shimmer_pos + 0.22)
            line_grad = QLinearGradient(0, 0, w, 0)
            line_grad.setColorAt(0.0, QColor(*ed_pal["top_line_edge"]))
            line_grad.setColorAt(left_stop, QColor(ar1, ag1, ab1, 68))
            line_grad.setColorAt(shimmer_pos, QColor(*ed_pal["top_line_mid"]))
            line_grad.setColorAt(right_stop, QColor(ar2, ag2, ab2, 68))
            line_grad.setColorAt(1.0, QColor(*ed_pal["top_line_edge"]))
            p.setPen(QPen(QBrush(line_grad), 1.9))
            p.drawLine(0, 1, w, 1)

            # 8. Frameless outer decorative bezel & corner studs harmonized to active edition
            p.setBrush(Qt.NoBrush)
            bz = QLinearGradient(0, 0, w, h)
            bz.setColorAt(0.0, QColor(*ed_pal["outer_bezel_a"]))
            bz.setColorAt(0.5, QColor(*ed_pal["outer_bezel_b"]))
            bz.setColorAt(1.0, QColor(*ed_pal["outer_bezel_a"]))
            p.setPen(QPen(QBrush(bz), 2.0))
            p.drawRect(QRectF(1.0, 1.0, w - 2.0, h - 2.0))
        finally:
            p.end()


class HeroBannerFrame(QFrame):
    """Luxury AAA Lv.100 Hero Showcase card with animated halo, rotating star ring, filigree corners, and Neo illustration."""
    def __init__(self, parent=None):
        super().__init__(parent)
        self.setObjectName("HeroBanner")
        self._bg_raw = None
        self._hero_raw = None
        self._theme_key = "wisdom"
        self._edition_key = "wisdom_mythic"
        self._phase = 0.0
        self._cached_key = None
        self._cached_bg = None
        self._cached_hero = None

    def set_edition(self, key: str):
        self._edition_key = launcher_editions.get_edition(key)["key"]
        self.update()

    def set_theme_key(self, key: str):
        self._theme_key = key or "wisdom"
        self.update()

    def set_phase(self, phase: float):
        self._phase = float(phase)
        if self.isVisible():
            self.update()

    def set_art(self, bg_im, hero_im):
        self._bg_raw = bg_im
        self._hero_raw = hero_im
        self._cached_key = None
        self.update()

    def paintEvent(self, event):
        super().paintEvent(event)
        r = self.rect().adjusted(1, 1, -1, -1)
        w, h = r.width(), r.height()
        if w <= 2 or h <= 2:
            return
        p = QPainter(self)
        try:
            p.setRenderHint(QPainter.Antialiasing, True)
            p.setRenderHint(QPainter.SmoothPixmapTransform, True)
            t = self._phase
            ed = launcher_editions.get_edition(self._edition_key)
            ed_pal = ed["palette"]
            fx_mode = ed["fx_mode"]
            br = int(ed["banner_radius"])
            sr, sg_c, sb = ed_pal["scrim_rgb"]
            if self._theme_key and self._theme_key != "edition_art" and self._theme_key in theme_art.WALLPAPER_THEMES:
                wp_pal = theme_art.wallpaper_theme(self._theme_key)
                ar1, ag1, ab1 = wp_pal["aurora_a"]
                ar2, ag2, ab2 = wp_pal["aurora_b"]
                pr, pg, pb = wp_pal["particle"]
            else:
                ar1, ag1, ab1 = ed_pal["aurora_a"]
                ar2, ag2, ab2 = ed_pal["aurora_b"]
                pr, pg, pb = ed_pal["particle"]

            clip = QPainterPath()
            clip.addRoundedRect(r.x(), r.y(), w, h, br, br)
            p.setClipPath(clip)

            # Paint crisp scenic art inside banner
            if self._bg_raw is not None:
                if self._cached_key != (w, h):
                    iw, ih = self._bg_raw.size
                    sc = max(w / iw, h / ih)
                    nw, nh = max(w, int(round(iw * sc))), max(h, int(round(ih * sc)))
                    scaled = self._bg_raw.resize((nw, nh), theme_art.Image.Resampling.LANCZOS)
                    x0 = (nw - w) // 2
                    y0 = max(0, int((nh - h) * 0.22))
                    self._cached_bg = pix(scaled.crop((x0, y0, x0 + w, y0 + h)))
                    if self._hero_raw is not None:
                        hh = max(140, int(h * 1.18))
                        hw = max(140, int(self._hero_raw.width * (hh / self._hero_raw.height)))
                        self._cached_hero = pix(self._hero_raw.resize((hw, hh), theme_art.Image.Resampling.LANCZOS))
                    else:
                        self._cached_hero = None
                    self._cached_key = (w, h)
                p.drawPixmap(r.topLeft(), self._cached_bg)

            # Left-to-right era-tinted scrim so controls on left are razor-sharp
            scrim = QLinearGradient(r.left(), r.top(), r.right(), r.top())
            scrim.setColorAt(0.0, QColor(sr, sg_c, sb, 232))
            scrim.setColorAt(0.50, QColor(sr, sg_c, sb, 194))
            scrim.setColorAt(0.76, QColor(sr, sg_c, sb, 102))
            scrim.setColorAt(1.0, QColor(sr, sg_c, sb, 140))
            p.fillRect(r, scrim)

            # Animated breathing rim light halo + rotating magic ring behind the character illustration
            hcx = r.right() - w * 0.165
            hcy = r.center().y() + 6
            pulse = max(0.0, min(1.0, 0.88 + 0.12 * math.sin(t * 1.3)))
            halo = QRadialGradient(QPointF(hcx, hcy), h * 0.72 * pulse)
            halo.setColorAt(0.0, QColor(ar1, ag1, ab1, max(0, min(255, int(92 * pulse)))))
            halo.setColorAt(0.42, QColor(ar2, ag2, ab2, max(0, min(255, int(36 * pulse)))))
            halo.setColorAt(1.0, QColor(0, 0, 0, 0))
            p.fillRect(r, halo)

            p.save()
            p.translate(hcx, hcy)
            p.rotate(t * (9.0 if fx_mode != "embers" else -11.0))
            p.setBrush(Qt.NoBrush)
            ring_r = h * 0.42
            p.setPen(QPen(QColor(ar1, ag1, ab1, 72), 1.4, Qt.DashLine if fx_mode != "aurora_rift" else Qt.SolidLine))
            p.drawEllipse(QPointF(0, 0), ring_r, ring_r)
            p.rotate(-t * 15.0)
            p.setPen(QPen(QColor(pr, pg, pb, 50), 1.0))
            p.drawEllipse(QPointF(0, 0), ring_r * 0.78, ring_r * 0.78)
            p.restore()

            # Subtle floating sheen sweeping gently across the banner
            sheen_x = r.left() + ((t * 0.085) % 1.6 - 0.3) * w
            sheen = QLinearGradient(sheen_x - 140, r.top(), sheen_x + 140, r.bottom())
            sheen.setColorAt(0.0, QColor(ar1, ag1, ab1, 0))
            sheen.setColorAt(0.5, QColor(255, 248, 224, 22))
            sheen.setColorAt(1.0, QColor(ar1, ag1, ab1, 0))
            p.fillRect(r, sheen)

            # Draw Lv.100 high-res character illustration on the right
            if self._cached_hero is not None:
                float_dy = math.sin(t * 1.1) * 3.0
                hx = r.right() - self._cached_hero.width() + 26
                hy = r.top() - 8 + float_dy
                p.drawPixmap(QPointF(hx, hy), self._cached_hero)

            # Sparkles / fireflies / embers orbiting character edge
            p.setPen(Qt.NoPen)
            for i in range(6):
                ang = t * (0.55 if fx_mode != "embers" else 0.95) + i * (math.tau / 6.0)
                sx = hcx + math.cos(ang) * (h * 0.38)
                sy = hcy + math.sin(ang * 1.2) * (h * 0.32)
                tw = max(0.0, min(1.0, 0.5 + 0.5 * math.sin(t * 2.2 + i * 1.4)))
                alpha = max(0, min(255, int(190 * tw)))
                p.setBrush(QColor(pr, pg, pb, alpha))
                if fx_mode in ("fireflies", "embers"):
                    p.drawEllipse(QPointF(sx, sy), 2.5 + 2.2 * tw, 2.5 + 2.2 * tw)
                else:
                    p.drawPolygon(_four_point_star(sx, sy, 4.5 + 3.0 * tw, 1.3, rot=ang))

            # Subtle bottom gradient fade
            bot = QLinearGradient(0, r.bottom() - 52, 0, r.bottom())
            bot.setColorAt(0.0, QColor(sr, sg_c, sb, 0))
            bot.setColorAt(1.0, QColor(sr, sg_c, sb, 178))
            p.fillRect(QRect(r.left(), r.bottom() - 52, w, 52), bot)

            p.setClipping(False)
            p.setBrush(Qt.NoBrush)
            frame_grad = QLinearGradient(r.left(), r.top(), r.right(), r.bottom())
            frame_grad.setColorAt(0.0, QColor(*ed_pal["frame_a"]))
            frame_grad.setColorAt(0.45, QColor(ar1, ag1, ab1, 138))
            frame_grad.setColorAt(0.75, QColor(*ed_pal["frame_b"]))
            frame_grad.setColorAt(1.0, QColor(*ed_pal["frame_a"]))
            p.setPen(QPen(QBrush(frame_grad), 1.9))
            p.drawRoundedRect(r, br, br)

            # Edition-specific corner filigree / iron rivets / armor brackets / aurora lines
            fa = QColor(*ed_pal["frame_a"])
            blen = 18
            for cx_c, cy_c, sx, sy in (
                (r.left() + 6, r.top() + 6, 1, 1),
                (r.right() - 6, r.top() + 6, -1, 1),
                (r.left() + 6, r.bottom() - 6, 1, -1),
                (r.right() - 6, r.bottom() - 6, -1, -1),
            ):
                p.setPen(QPen(fa, 2.2 if fx_mode == "embers" else 1.8, Qt.SolidLine, Qt.RoundCap))
                p.drawLine(cx_c, cy_c + sy * 4, cx_c, cy_c + sy * blen)
                p.drawLine(cx_c + sx * 4, cy_c, cx_c + sx * blen, cy_c)
                if fx_mode == "fireflies":
                    # Hammered bronze corner rivet
                    p.setBrush(fa)
                    p.setPen(QPen(QColor(22, 18, 12, 200), 1.0))
                    p.drawEllipse(QPointF(cx_c, cy_c), 3.3, 3.3)
                elif fx_mode == "embers":
                    # Heavy diagonal armor plate gusset
                    p.setPen(QPen(QColor(ar1, ag1, ab1, 210), 2.0))
                    p.drawLine(cx_c + sx * 2, cy_c + sy * 12, cx_c + sx * 12, cy_c + sy * 2)
                elif fx_mode == "aurora_rift":
                    # Minimalist cyan luminous dot
                    p.setBrush(QColor(pr, pg, pb, 235))
                    p.setPen(Qt.NoPen)
                    p.drawEllipse(QPointF(cx_c, cy_c), 2.5, 2.5)
                else:
                    # Mythic gold diamond stud
                    p.setBrush(QColor(255, 238, 175, 235))
                    p.setPen(Qt.NoPen)
                    p.drawPolygon(_four_point_star(cx_c, cy_c, 3.6, 1.5))
        finally:
            p.end()


STYLESHEET = """
QMainWindow {
    background-color: #080710;
    color: #f6f0e4;
    font-family: "Microsoft YaHei UI", "Microsoft YaHei", "Segoe UI", sans-serif;
}
QWidget#RootWidget {
    background-color: transparent;
    color: #f6f0e4;
}
QFrame#PanelCard {
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 rgba(26, 20, 44, 0.72), stop:0.55 rgba(16, 13, 28, 0.74), stop:1 rgba(11, 9, 20, 0.80));
    border: 1px solid rgba(235, 195, 92, 0.36);
    border-radius: 13px;
}
QFrame#PanelCard:hover {
    border: 1px solid rgba(255, 220, 112, 0.58);
}
QFrame#HeroBanner {
    background-color: rgba(16, 13, 26, 0.80);
    border: none;
    border-radius: 15px;
}
QFrame#FeatureTile {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 rgba(30, 22, 50, 0.74), stop:1 rgba(13, 11, 24, 0.82));
    border: 1px solid rgba(232, 188, 84, 0.36);
    border-radius: 13px;
}
QFrame#FeatureTile:hover {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 rgba(52, 36, 74, 0.84), stop:1 rgba(24, 18, 38, 0.90));
    border: 1px solid rgba(255, 222, 118, 0.84);
}
QFrame#Sidebar {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 rgba(12, 10, 22, 0.84), stop:1 rgba(8, 7, 15, 0.88));
    border-right: 1px solid rgba(238, 196, 92, 0.38);
}
QPushButton#NavBtn {
    background-color: transparent;
    color: #c6bba6;
    border: 1px solid transparent;
    border-radius: 10px;
    padding: 10px 14px;
    text-align: left;
    font-size: 13px;
    font-weight: bold;
}
QPushButton#NavBtn:hover {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0,
        stop:0 rgba(242, 200, 96, 0.16), stop:1 rgba(120, 72, 180, 0.08));
    border: 1px solid rgba(242, 202, 100, 0.36);
    color: #ffe89e;
}
QPushButton#NavBtn[active="true"] {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0,
        stop:0 rgba(255, 222, 86, 0.96), stop:0.025 rgba(255, 222, 86, 0.96),
        stop:0.028 rgba(242, 194, 72, 0.34), stop:0.62 rgba(168, 52, 72, 0.24),
        stop:1 rgba(38, 22, 58, 0.32));
    border: 1px solid rgba(255, 214, 106, 0.88);
    color: #fff1b8;
}
QPushButton#GoldBtn {
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 #ffec9c, stop:0.38 #f4c13e, stop:1 #b97d14);
    color: #181004;
    border: 1px solid #fff3bd;
    border-radius: 9px;
    padding: 9px 18px;
    font-size: 13px;
    font-weight: bold;
}
QPushButton#GoldBtn:hover {
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 #fff4c2, stop:0.42 #ffd75c, stop:1 #d4961c);
    border: 1px solid #ffffff;
}
QPushButton#GoldBtn:pressed {
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 #c8911d, stop:1 #96640b);
}
QPushButton#GoldBtn:disabled {
    background: rgba(58, 48, 30, 0.50);
    color: #8c7f66;
    border: 1px solid rgba(180, 150, 82, 0.22);
}
QPushButton#HeroLaunchBtn {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 #fff5bc, stop:0.30 #ffd859, stop:0.68 #e69d1e, stop:1 #b4700c);
    color: #191003;
    border: 1px solid #fff9d8;
    border-radius: 10px;
    padding: 12px 28px;
    font-size: 15px;
    font-weight: bold;
    letter-spacing: 1px;
}
QPushButton#HeroLaunchBtn:hover {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 #fffbe0, stop:0.38 #ffe578, stop:1 #dd9718);
    border: 1px solid #ffffff;
}
QPushButton#DarkBtn {
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 rgba(36, 29, 54, 0.78), stop:1 rgba(18, 15, 30, 0.84));
    color: #f4eddf;
    border: 1px solid rgba(230, 190, 88, 0.44);
    border-radius: 8px;
    padding: 7px 14px;
    font-size: 12px;
    font-weight: bold;
}
QPushButton#DarkBtn:hover {
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 rgba(62, 48, 86, 0.88), stop:1 rgba(32, 24, 48, 0.92));
    border-color: #ffe066;
    color: #fff0ad;
}
QPushButton#DarkBtn:disabled {
    background: rgba(24, 20, 34, 0.40);
    color: #6d6575;
    border: 1px solid rgba(160, 145, 170, 0.18);
}
QLineEdit, QComboBox, QSpinBox, QDoubleSpinBox {
    background-color: rgba(12, 10, 22, 0.78);
    color: #f6f0e4;
    border: 1px solid rgba(226, 186, 86, 0.36);
    border-radius: 7px;
    padding: 6px 10px;
    font-size: 12px;
}
QLineEdit:focus, QComboBox:focus, QSpinBox:focus, QDoubleSpinBox:focus {
    border: 1px solid #ffdc5e;
    background-color: rgba(22, 18, 36, 0.92);
}
QComboBox::drop-down {
    border: none;
    width: 22px;
}
QCheckBox {
    spacing: 6px;
}
QCheckBox::indicator {
    width: 15px;
    height: 15px;
    border-radius: 4px;
    border: 1px solid rgba(230, 190, 88, 0.55);
    background: rgba(12, 10, 22, 0.80);
}
QCheckBox::indicator:hover {
    border-color: #ffe066;
}
QCheckBox::indicator:checked {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1, stop:0 #ffe580, stop:1 #d4941a);
    border-color: #fff3bd;
    image: url(atelier:check_dark.png);
}
QSlider::groove:horizontal {
    height: 6px;
    background: rgba(255, 255, 255, 0.10);
    border: 1px solid rgba(220, 180, 82, 0.25);
    border-radius: 3px;
}
QSlider::sub-page:horizontal {
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0, stop:0 #b97d14, stop:1 #ffe066);
    border-radius: 3px;
}
QSlider::handle:horizontal {
    background: #ffe89e;
    border: 2px solid #b97d14;
    width: 14px;
    margin: -5px 0;
    border-radius: 8px;
}
QLabel#TitleLabel {
    font-size: 21px;
    font-weight: bold;
    color: #ffe588;
}
QLabel#SubLabel {
    font-size: 12px;
    color: #c5baa4;
}
QLabel#EyebrowLabel {
    font-size: 11px;
    font-weight: bold;
    color: #f0cb6e;
    letter-spacing: 2px;
    background: transparent;
    border: none;
}
QScrollBar:vertical {
    background: rgba(12, 10, 20, 0.42);
    width: 8px;
    margin: 2px;
    border-radius: 4px;
}
QScrollBar::handle:vertical {
    background: rgba(232, 192, 82, 0.48);
    min-height: 28px;
    border-radius: 4px;
}
QScrollBar::handle:vertical:hover {
    background: rgba(255, 220, 96, 0.85);
}
QScrollBar::add-line:vertical, QScrollBar::sub-line:vertical {
    height: 0px;
}
QScrollBar:horizontal {
    background: rgba(12, 10, 20, 0.42);
    height: 8px;
    margin: 2px;
    border-radius: 4px;
}
QScrollBar::handle:horizontal {
    background: rgba(232, 192, 82, 0.48);
    min-width: 28px;
    border-radius: 4px;
}
QScrollBar::handle:horizontal:hover {
    background: rgba(255, 220, 96, 0.85);
}
QScrollBar::add-line:horizontal, QScrollBar::sub-line:horizontal {
    width: 0px;
}
"""


class ItemCardWidget(QFrame):
    def __init__(self, item: GameItem, on_add_clicked, icons, parent=None):
        super().__init__(parent)
        self.item = item
        self.on_add_clicked = on_add_clicked
        color = RARITY_COLORS.get(item.rarity, "#d4af37")

        qc = QColor(color)
        self.setStyleSheet(
            f"""
            QFrame {{
                background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
                    stop:0 rgba({qc.red()}, {qc.green()}, {qc.blue()}, 0.16),
                    stop:0.35 rgba(22, 18, 36, 0.76),
                    stop:1 rgba(13, 11, 24, 0.84));
                border: 1px solid rgba({qc.red()}, {qc.green()}, {qc.blue()}, 0.72);
                border-radius: 11px;
            }}
            QFrame:hover {{
                background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
                    stop:0 rgba({qc.red()}, {qc.green()}, {qc.blue()}, 0.28),
                    stop:0.45 rgba(32, 26, 52, 0.86),
                    stop:1 rgba(18, 15, 32, 0.90));
                border: 1px solid {color};
            }}
            """
        )
        self.setToolTip(
            f"ID: {item.item_id}\n名称: {item.name}\n稀有度: {item.rarity}\n"
            f"部位: {item.category}\n职业: {', '.join(item.jobs)}\n"
            f"护甲精通: {item.armor_type or '无'}\n说明: {item.desc}"
        )

        layout = QVBoxLayout(self)
        layout.setContentsMargins(10, 10, 10, 10)
        layout.setSpacing(6)

        top = QHBoxLayout()
        icon_lbl = QLabel("?")
        icon_lbl.setObjectName('ItemIcon')
        icon_lbl.setAlignment(Qt.AlignCenter)
        icon_lbl.setStyleSheet(f"background:#15121a;color:#a59b8b;border:1px solid {color};border-radius:6px")
        icon_lbl.setFixedSize(44, 44)
        if item.icon is None:
            icon_lbl.setToolTip("物品脚本没有可用的 [icon] 引用")
        else:
            source=f"{item.icon.img} · 第 {item.icon.frame} 帧"
            try:
                pm=pix(icons.read(item.icon))
                ratio=icon_lbl.devicePixelRatioF()
                edge=round(40*ratio)
                pm=pm.scaled(edge,edge,Qt.KeepAspectRatio,Qt.FastTransformation)
                pm.setDevicePixelRatio(ratio)
                icon_lbl.setPixmap(pm)
                icon_lbl.setToolTip(source)
            except (OSError, ValueError, KeyError, struct.error, zlib.error) as exc:
                icon_lbl.setToolTip(f"{source}\n图标不可用：{exc}")
        top.addWidget(icon_lbl)

        info_col = QVBoxLayout()
        info_col.setSpacing(2)
        name_lbl = QLabel(item.name)
        name_lbl.setStyleSheet(f"color: {color}; font-weight: bold; font-size: 13px; border:none;")
        name_lbl.setWordWrap(True)

        cat_zh = display_cat(item.category)
        if item.rarity and item.rarity != "未标注":
            meta_txt = f"ID:{item.item_id} | {item.rarity} · {cat_zh}"
        else:
            meta_txt = f"ID:{item.item_id} | {cat_zh}"
        if item.armor_type:
            meta_txt += f" · {item.armor_type}"
        meta_lbl = QLabel(meta_txt)
        meta_lbl.setStyleSheet("color: #a99f8d; font-size: 11px; border:none;")

        info_col.addWidget(name_lbl)
        info_col.addWidget(meta_lbl)
        top.addLayout(info_col, 1)
        layout.addLayout(top)

        job_txt = "职业: " + (", ".join(item.jobs[:2]) + ("..." if len(item.jobs) > 2 else ""))
        job_lbl = QLabel(job_txt)
        job_lbl.setStyleSheet("color: #cfc5b4; font-size: 11px; border:none;")
        layout.addWidget(job_lbl)

        btn = QPushButton("+ 添加物品")
        if not item.grantmode:
            btn.setText("仅浏览 · 当前背包不支持")
            btn.setEnabled(False)
        btn.setStyleSheet(
            """
            QPushButton {
                background-color: rgba(212, 175, 55, 0.18);
                color: #ffd700;
                border: 1px solid rgba(212, 175, 55, 0.55);
                border-radius: 6px;
                padding: 5px;
                font-size: 12px;
                font-weight: bold;
            }
            QPushButton:hover {
                background-color: #ffd700;
                color: #141008;
            }
            """
        )
        btn.clicked.connect(lambda: self.on_add_clicked(self.item))
        layout.addWidget(btn)


class CompactStackedWidget(QStackedWidget):
    """QStackedWidget whose hidden pages never inflate QMainWindow.minimumSizeHint()."""

    def __init__(self, parent=None):
        super().__init__(parent)
        self.setSizePolicy(QSizePolicy.Expanding, QSizePolicy.Expanding)

    def minimumSizeHint(self) -> QSize:
        return QSize(560, 500)

    def sizeHint(self) -> QSize:
        return QSize(954, 720)


class LauncherMainWindow(QMainWindow):
    def __init__(self):
        super().__init__()
        self.setWindowFlags(Qt.Window | Qt.FramelessWindowHint)
        self.setWindowTitle("地下城与勇士 · 智慧的引导 (Lv.100 神话纪元)")
        self.setMinimumSize(800, 560)
        self.resize(1340, 780)
        self._resize_edges = Qt.Edges()
        self._resize_start_pos = None
        self._resize_start_geom = None
        self._layout_mode = "side_ornate"
        self.setMouseTracking(True)
        self.items: List[GameItem] = self.load_items()
        self.filtered_items: List[GameItem] = list(self.items)
        self.current_page: int = 1
        self.page_size: int = 12
        self.added_queue: List[dict] = []

        self._init_ui()
        self.apply_filters(reset_page=True)

    def mousePressEvent(self, event):
        if event.button() == Qt.LeftButton and not self.isMaximized():
            edges = launcher_chrome.hit_test_edges(self.rect(), event.position().toPoint(), margin=6)
            if edges:
                self._resize_edges = edges
                self._resize_start_pos = event.globalPosition().toPoint()
                self._resize_start_geom = self.geometry()
                event.accept()
                return
        super().mousePressEvent(event)

    def mouseMoveEvent(self, event):
        if self._resize_edges and self._resize_start_pos is not None and self._resize_start_geom is not None:
            delta = event.globalPosition().toPoint() - self._resize_start_pos
            g = QRect(self._resize_start_geom)
            min_w, min_h = self.minimumWidth(), self.minimumHeight()
            if self._resize_edges & Qt.LeftEdge:
                g.setLeft(min(g.right() - min_w + 1, g.left() + delta.x()))
            if self._resize_edges & Qt.RightEdge:
                g.setRight(max(g.left() + min_w - 1, g.right() + delta.x()))
            if self._resize_edges & Qt.TopEdge:
                g.setTop(min(g.bottom() - min_h + 1, g.top() + delta.y()))
            if self._resize_edges & Qt.BottomEdge:
                g.setBottom(max(g.top() + min_h - 1, g.bottom() + delta.y()))
            self.setGeometry(g)
            event.accept()
            return
        if not self.isMaximized():
            edges = launcher_chrome.hit_test_edges(self.rect(), event.position().toPoint(), margin=6)
            if (edges & Qt.LeftEdge and edges & Qt.TopEdge) or (edges & Qt.RightEdge and edges & Qt.BottomEdge):
                self.setCursor(Qt.SizeFDiagCursor)
            elif (edges & Qt.RightEdge and edges & Qt.TopEdge) or (edges & Qt.LeftEdge and edges & Qt.BottomEdge):
                self.setCursor(Qt.SizeBDiagCursor)
            elif edges & (Qt.LeftEdge | Qt.RightEdge):
                self.setCursor(Qt.SizeHorCursor)
            elif edges & (Qt.TopEdge | Qt.BottomEdge):
                self.setCursor(Qt.SizeVerCursor)
            else:
                self.unsetCursor()
        super().mouseMoveEvent(event)

    def mouseReleaseEvent(self, event):
        self._resize_edges = Qt.Edges()
        self._resize_start_pos = None
        self._resize_start_geom = None
        super().mouseReleaseEvent(event)

    def _init_ui(self):
        self.root_widget = ScenicRootWidget()
        self.root_widget.setMouseTracking(True)
        self.setCentralWidget(self.root_widget)

        outer_layout = QVBoxLayout(self.root_widget)
        outer_layout.setContentsMargins(2, 2, 2, 2)
        outer_layout.setSpacing(0)

        # Shared theme & wallpaper controls housed inside TitleBar popover
        self.anim_bg_chk = QCheckBox("动态")
        self.anim_bg_chk.setChecked(True)
        self.anim_bg_chk.setCursor(Qt.PointingHandCursor)
        self.anim_bg_chk.setToolTip("开启/关闭实时动态背景（漫游原画、极光光束、萤火虫/余烬/星尘粒子）")
        self.edition_combo = QComboBox()
        for ed in launcher_editions.EDITIONS:
            self.edition_combo.addItem(ed["label"], ed["key"])
        self.edition_combo.setToolTip("切换基于 DNF 历代登录器美学的完整重构外观、导航布局与专属动态特效")
        self.wallpaper_combo = QComboBox()
        self.wallpaper_combo.addItem("当前风格 · Banana3", "edition_art")
        for key, label, *_ in theme_art.WALLPAPERS:
            self.wallpaper_combo.addItem(label, key)

        # 顶栏自定义无边框指挥台
        self.title_bar = launcher_chrome.LauncherTitleBar(
            self, self.edition_combo, self.wallpaper_combo, self.anim_bg_chk
        )
        outer_layout.addWidget(self.title_bar)

        # 模块定义（同时服务于左侧悬浮栏 / 72px 战术图标轨 / V4 顶部全宽悬浮导航栏）
        self._nav_icon_names = ["login", "items", "abyss", "wardrobe", "mods", "character", "events", "ai", "hp"]
        self._nav_titles = [
            " 登录与启动",
            " 物品可视化添加",
            " 全局掉落设置",
            " 时装试衣间",
            " Mod 工坊",
            " 角色属性",
            " 活动中心",
            " 自定义 AI",
            " 全局血量设置",
        ]
        self._nav_short_titles = [
            "首页", "物品", "掉落", "试衣间", "Mod", "角色", "活动", "AI", "血量"
        ]

        # V4 专用：全宽悬浮磨砂顶部水平导航条
        self.top_nav_bar = QFrame()
        self.top_nav_bar.setObjectName("TopNavBar")
        top_nav_wrap = QVBoxLayout()
        top_nav_wrap.setContentsMargins(14, 8, 14, 0)
        top_nav_lay = QHBoxLayout(self.top_nav_bar)
        top_nav_lay.setContentsMargins(10, 5, 10, 5)
        top_nav_lay.setSpacing(6)
        top_nav_lay.addStretch(1)
        self.top_nav_btns: List[QPushButton] = []
        for idx, (short_t, full_t, iname) in enumerate(zip(self._nav_short_titles, self._nav_titles, self._nav_icon_names)):
            tbtn = QPushButton(f" {short_t}")
            tbtn.setObjectName("TopNavBtn")
            tbtn.setCursor(Qt.PointingHandCursor)
            tbtn.setIcon(ui_icons.vector_icon(iname, 16, active=(idx == 0)))
            tbtn.setIconSize(QSize(16, 16))
            tbtn.setToolTip(full_t.strip())
            tbtn.setProperty("active", idx == 0)
            tbtn.clicked.connect(lambda checked=False, i=idx: self.switch_page(i))
            top_nav_lay.addWidget(tbtn)
            self.top_nav_btns.append(tbtn)
        top_nav_lay.addStretch(1)
        top_nav_wrap.addWidget(self.top_nav_bar)
        self.top_nav_bar.setVisible(False)
        outer_layout.addLayout(top_nav_wrap)

        # 主体容器：悬浮侧栏 + 主内容堆栈
        main_layout = QHBoxLayout()
        main_layout.setContentsMargins(12, 10, 12, 8)
        main_layout.setSpacing(10)

        sidebar = self.sidebar = QFrame()
        sidebar.setObjectName("Sidebar")
        sidebar.setFixedWidth(196)
        side_layout = self._side_layout = QVBoxLayout(sidebar)
        side_layout.setContentsMargins(11, 13, 11, 12)
        side_layout.setSpacing(5)

        emblem_box = self.emblem_box = QFrame()
        emblem_box.setStyleSheet(launcher_editions.get_edition("wisdom_mythic")["emblem_qss"])
        em_row = self._emblem_row_lay = QHBoxLayout(emblem_box)
        em_row.setContentsMargins(9, 8, 9, 8)
        em_row.setSpacing(8)
        em_ico = self._emblem_ico_lbl = QLabel()
        em_ico.setPixmap(ui_icons.render_pixmap('brand_emblem', 30, active=True))
        em_ico.setStyleSheet("border:none;background:transparent;")
        em_ico.setAlignment(Qt.AlignCenter)
        em_row.addWidget(em_ico)
        self._capsule_logo_lbl = QLabel("DNF")
        self._capsule_logo_lbl.setAlignment(Qt.AlignCenter)
        self._capsule_logo_lbl.setMinimumWidth(40)
        self._capsule_logo_lbl.setStyleSheet(
            "font-size:12px;font-weight:bold;color:#ffffff;"
            "letter-spacing:0px;border:none;background:transparent;"
        )
        self._capsule_logo_lbl.setVisible(False)
        em_row.addWidget(self._capsule_logo_lbl)
        em_text_wrap = self._emblem_text_wrap = QWidget()
        em_text_wrap.setStyleSheet("background:transparent;border:none;")
        em_lay = QVBoxLayout(em_text_wrap)
        em_lay.setContentsMargins(0, 0, 0, 0)
        em_lay.setSpacing(1)
        eyebrow = self.emblem_eyebrow_lbl = QLabel("DNF · LEVEL 100")
        eyebrow.setStyleSheet("font-size:9px;font-weight:bold;color:#e6c267;letter-spacing:1.2px;border:none;background:transparent;")
        brand = self.brand_lbl = QLabel("智慧的引导")
        brand.setStyleSheet("font-size:17px;font-weight:bold;color:#ffe285;border:none;background:transparent;")
        sub_brand = self.sub_brand_lbl = QLabel("神话纪元 · 阿拉德终端")
        sub_brand.setStyleSheet("font-size:10px;color:#c7bca6;border:none;background:transparent;")
        em_lay.addWidget(eyebrow)
        em_lay.addWidget(brand)
        em_lay.addWidget(sub_brand)
        em_row.addWidget(em_text_wrap, 1)
        side_layout.addWidget(emblem_box)
        side_layout.addSpacing(4)

        self._side_group_labels: List[QLabel] = []
        group_headers = {0: "核心大厅", 1: "装备与外观", 5: "角色与系统"}
        self.nav_btns: List[QPushButton] = []
        for idx, (text, iname) in enumerate(zip(self._nav_titles, self._nav_icon_names)):
            if idx in group_headers:
                gl = QLabel(group_headers[idx])
                gl.setStyleSheet(
                    "font-size:10px;font-weight:bold;color:rgba(210,196,170,0.58);"
                    "padding:5px 6px 2px 6px;letter-spacing:1px;border:none;background:transparent;"
                )
                side_layout.addWidget(gl)
                self._side_group_labels.append(gl)
            btn = QPushButton(text)
            btn.setObjectName("NavBtn")
            btn.setCursor(Qt.PointingHandCursor)
            btn.setToolTip(text.strip())
            btn.setIcon(ui_icons.vector_icon(iname, 19, active=(idx == 0)))
            btn.setIconSize(QSize(19, 19))
            btn.setProperty("active", idx == 0)
            btn.setProperty("rail", False)
            btn.clicked.connect(lambda checked=False, i=idx: self.switch_page(i))
            side_layout.addWidget(btn)
            self.nav_btns.append(btn)

        side_layout.addStretch()

        # 精简版侧栏网关状态卡（V2 图标轨模式下隐藏）
        status_card = self._side_status_card = QFrame()
        status_card.setObjectName("PanelCard")
        st_lay = QVBoxLayout(status_card)
        st_lay.setContentsMargins(10, 8, 10, 8)
        st_lay.setSpacing(3)
        st_title = QLabel("● 100级服务端")
        st_title.setStyleSheet("color: #4ade80; font-weight: bold; font-size: 11px; border:none;background:transparent;")
        self.gateway_label = st_info = QLabel("正在查询本地网关…")
        st_info.setWordWrap(True)
        st_info.setSizePolicy(QSizePolicy.Ignored, QSizePolicy.Preferred)
        st_info.setMinimumWidth(0)
        st_info.setStyleSheet("color: #cbc0ab; font-size: 10px; border:none;background:transparent;")
        st_lay.addWidget(st_title)
        st_lay.addWidget(st_info)
        side_layout.addWidget(status_card)

        main_layout.addWidget(sidebar)

        # 右侧主内容区（透明以便透出动态背景画卷）
        self.stack = CompactStackedWidget()
        self.stack.setStyleSheet("QStackedWidget{background:transparent;}")
        self.stack.addWidget(self._build_home_page())
        self.stack.addWidget(self._build_item_page())
        self.stack.addWidget(self._build_abyss_page())
        self.stack.addWidget(self.build_wardrobe())
        self.stack.addWidget(self.build_mods())
        self.stack.addWidget(self.build_character())
        self.stack.addWidget(self.build_activities())
        self.stack.addWidget(self.build_ai())
        self.stack.addWidget(self.build_hp())
        main_layout.addWidget(self.stack, 1)
        outer_layout.addLayout(main_layout, 1)

    def apply_layout_mode(self, mode: str):
        """Dynamically morph launcher shell between side_ornate (196px), icon_rail (72px), top_ribbon, and official_fullbleed (56px capsule)."""
        valid = ("side_ornate", "icon_rail", "top_ribbon", "official_fullbleed")
        self._layout_mode = mode if mode in valid else "side_ornate"
        is_top = self._layout_mode == "top_ribbon"
        is_rail = self._layout_mode == "icon_rail"
        is_official = self._layout_mode == "official_fullbleed"
        self.top_nav_bar.setVisible(is_top)
        self.sidebar.setVisible(not is_top)
        self.sidebar.setProperty("capsule", is_official)
        self.sidebar.style().unpolish(self.sidebar)
        self.sidebar.style().polish(self.sidebar)
        if not is_top:
            self.sidebar.setFixedWidth(56 if is_official else (72 if is_rail else 196))
            self._side_layout.setContentsMargins(
                6 if is_official else (8 if is_rail else 11),
                12,
                6 if is_official else (8 if is_rail else 11),
                11,
            )
            self._emblem_row_lay.setContentsMargins(0 if is_official else 9, 6 if is_official else 8, 0 if is_official else 9, 6 if is_official else 8)
            self._emblem_row_lay.setSpacing(0 if is_official else 8)
            self._emblem_text_wrap.setVisible(not (is_rail or is_official))
            self._emblem_ico_lbl.setVisible(not is_official)
            self._capsule_logo_lbl.setVisible(is_official)
            self._side_status_card.setVisible(not (is_rail or is_official))
            for gl in self._side_group_labels:
                gl.setVisible(not (is_rail or is_official))
            for i, btn in enumerate(self.nav_btns):
                btn.setText("" if (is_rail or is_official) else self._nav_titles[i])
                btn.setFixedSize(QSize(40, 40)) if is_official else btn.setMinimumSize(0, 0)
                if not is_official:
                    btn.setMaximumSize(16777215, 16777215)
                btn.setIconSize(QSize(19, 19) if is_official else (QSize(22, 22) if is_rail else QSize(19, 19)))
                btn.setProperty("rail", is_rail)
                btn.setProperty("capsule", is_official)
                btn.style().unpolish(btn)
                btn.style().polish(btn)
        if hasattr(self, "title_bar"):
            self.title_bar.set_transparent_overlay(is_official and self.stack.currentIndex() == 0)
        if hasattr(self, "_sync_home_mode"):
            self._sync_home_mode(is_official)
        self.switch_page(self.stack.currentIndex())

    def switch_page(self, index: int):
        self.stack.setCurrentIndex(index)
        if hasattr(self, "root_widget") and hasattr(self.root_widget, "set_page_index"):
            self.root_widget.set_page_index(index)
        is_rail = self._layout_mode == "icon_rail"
        is_official = self._layout_mode == "official_fullbleed"
        if hasattr(self, "title_bar"):
            self.title_bar.set_transparent_overlay(is_official and index == 0)
        for i, btn in enumerate(self.nav_btns):
            is_act = (i == index)
            btn.setProperty("active", is_act)
            if hasattr(self, "_nav_icon_names") and i < len(self._nav_icon_names):
                ico_sz = 19 if is_official else (22 if is_rail else 19)
                btn.setIcon(ui_icons.vector_icon(self._nav_icon_names[i], ico_sz, active=is_act))
            btn.style().unpolish(btn)
            btn.style().polish(btn)
        if hasattr(self, "top_nav_btns"):
            for i, tbtn in enumerate(self.top_nav_btns):
                is_act = (i == index)
                tbtn.setProperty("active", is_act)
                if hasattr(self, "_nav_icon_names") and i < len(self._nav_icon_names):
                    tbtn.setIcon(ui_icons.vector_icon(self._nav_icon_names[i], 16, active=is_act))
                tbtn.style().unpolish(tbtn)
                tbtn.style().polish(tbtn)

    # ---------------- 页面 0：登录与启动（支持经典 V1–V4 与 V5 官方全屏沉浸双布局） ----------------
    def _build_home_page(self) -> QWidget:
        page = QWidget()
        page.setObjectName("HomePage")
        page.setStyleSheet("QWidget#HomePage{background:transparent;}")
        outer = QVBoxLayout(page)
        outer.setContentsMargins(0, 0, 0, 0)
        outer.setSpacing(0)

        # ---- 经典布局容器 (V1 - V4) ----
        self.classic_home_wrap = QWidget()
        self.classic_home_wrap.setStyleSheet("background:transparent;")
        layout = QVBoxLayout(self.classic_home_wrap)
        layout.setContentsMargins(10, 4, 10, 8)
        layout.setSpacing(12)

        self.hero_banner = HeroBannerFrame()
        self.hero_banner.setMinimumHeight(296)
        h_lay = QVBoxLayout(self.hero_banner)
        h_lay.setContentsMargins(28, 22, 28, 20)
        h_lay.setSpacing(10)

        eyebrow = self.hero_eyebrow_lbl = QLabel("DUNGEON & FIGHTER  ·  LEVEL 100  ·  GUIDE OF WISDOM")
        eyebrow.setObjectName("EyebrowLabel")
        h_lay.addWidget(eyebrow)

        title = self.hero_title_lbl = QLabel("地下城与勇士 · 智慧的引导")
        title.setStyleSheet(
            "font-size: 28px; font-weight: bold; color: #ffe793; "
            "background: transparent; border: none;"
        )
        h_lay.addWidget(title)

        sub = self.hero_sub_lbl = QLabel("100级神话纪元 · 先创建账号生成数据库 · 登录后直通选频道游玩")
        sub.setStyleSheet("font-size: 12px; color: #dfd4be; background: transparent; border: none;")
        h_lay.addWidget(sub)

        # 精炼悬浮账号通行证面板
        conn_box = self.home_conn_box = QFrame()
        conn_box.setMaximumWidth(640)
        conn_box.setStyleSheet(
            "QFrame{background:rgba(12,10,20,0.78);border:1px solid rgba(235,192,86,0.40);border-radius:10px;}"
        )
        c_lay = QVBoxLayout(conn_box)
        c_lay.setContentsMargins(14, 10, 14, 10)
        c_lay.setSpacing(7)

        # 第 1 行：账号 + 已有账号快捷选择 + 密码
        form_row = QHBoxLayout()
        form_row.setSpacing(8)
        self.acc_input = QLineEdit()
        self.acc_input.setPlaceholderText("输入账号 (3~32位字母/数字/_/-)")
        self.acc_input.setMaxLength(32)

        self.acc_pick_combo = QComboBox()
        self.acc_pick_combo.setMinimumWidth(135)
        self.acc_pick_combo.addItem("已有账号…", "")

        self.pwd_input = QLineEdit()
        self.pwd_input.setPlaceholderText("输入密码 (4~64位)")
        self.pwd_input.setEchoMode(QLineEdit.Password)
        self.pwd_input.setMaxLength(64)

        lbl_acc = QLabel("游戏账号:")
        lbl_acc.setStyleSheet("color:#e6d3a8;font-weight:bold;border:none;background:transparent;")
        lbl_pwd = QLabel("密码:")
        lbl_pwd.setStyleSheet("color:#e6d3a8;font-weight:bold;border:none;background:transparent;")
        form_row.addWidget(lbl_acc)
        form_row.addWidget(self.acc_input, 2)
        form_row.addWidget(self.acc_pick_combo, 1)
        form_row.addWidget(lbl_pwd)
        form_row.addWidget(self.pwd_input, 2)
        c_lay.addLayout(form_row)

        # 第 2 行：确认密码（创建账号时使用）+ 创建账号 / 登录账号 / 退出登录 按钮
        auth_row = QHBoxLayout()
        auth_row.setSpacing(8)
        self.pwd_confirm_lbl = QLabel("确认密码:")
        self.pwd_confirm_lbl.setStyleSheet("color:#d6c7a8;border:none;background:transparent;")
        self.pwd_confirm_input = QLineEdit()
        self.pwd_confirm_input.setPlaceholderText("创建账号时再次输入密码")
        self.pwd_confirm_input.setEchoMode(QLineEdit.Password)
        self.pwd_confirm_input.setMaxLength(64)

        self.create_acc_btn = QPushButton("创建账号")
        self.create_acc_btn.setObjectName("GoldBtn")
        self.create_acc_btn.setCursor(Qt.PointingHandCursor)
        self.create_acc_btn.setToolTip("创建新账号及密码并初始化本地数据库 (us100.db)")

        self.login_acc_btn = QPushButton("登录账号")
        self.login_acc_btn.setObjectName("DarkBtn")
        self.login_acc_btn.setCursor(Qt.PointingHandCursor)
        self.login_acc_btn.setToolTip("验证已有账号和密码后解锁进入游戏")

        self.logout_acc_btn = QPushButton("退出账号")
        self.logout_acc_btn.setObjectName("DarkBtn")
        self.logout_acc_btn.setCursor(Qt.PointingHandCursor)
        self.logout_acc_btn.setEnabled(False)

        self.delete_db_btn = QPushButton("删除数据库")
        self.delete_db_btn.setCursor(Qt.PointingHandCursor)
        self.delete_db_btn.setEnabled(False)
        self.delete_db_btn.setToolTip("忘记账号密码时可删除本地数据库 (us100.db)，清空后重新创建新账号")
        self.delete_db_btn.setStyleSheet(
            "QPushButton{background:rgba(76,20,30,0.82);color:#fecaca;"
            "border:1px solid rgba(248,113,113,0.52);border-radius:8px;padding:7px 12px;font-size:12px;font-weight:bold;}"
            "QPushButton:hover{background:rgba(153,27,27,0.92);border-color:#fca5a5;color:#ffffff;}"
            "QPushButton:disabled{background:rgba(28,22,34,0.45);color:#756b7d;border-color:rgba(160,145,170,0.22);}"
        )

        auth_row.addWidget(self.pwd_confirm_lbl)
        auth_row.addWidget(self.pwd_confirm_input, 2)
        auth_row.addWidget(self.create_acc_btn)
        auth_row.addWidget(self.login_acc_btn)
        auth_row.addWidget(self.logout_acc_btn)
        auth_row.addWidget(self.delete_db_btn)
        self.auth_row_spacer = QWidget()
        self.auth_row_spacer.setSizePolicy(QSizePolicy.Expanding, QSizePolicy.Preferred)
        self.auth_row_spacer.setVisible(False)
        auth_row.addWidget(self.auth_row_spacer, 1)
        c_lay.addLayout(auth_row)

        # 第 3 行：数据库与账号状态提示
        self.acc_status_lbl = QLabel("● 未登录账号 · 请先创建账号及密码以生成数据库，方可进游戏选频道")
        self.acc_status_lbl.setWordWrap(True)
        self.acc_status_lbl.setSizePolicy(QSizePolicy.Ignored, QSizePolicy.Preferred)
        self.acc_status_lbl.setMinimumWidth(0)
        self.acc_status_lbl.setStyleSheet(
            "color:#fbbf24;font-size:12px;font-weight:bold;border:none;background:transparent;"
        )
        c_lay.addWidget(self.acc_status_lbl)

        # 第 4 行：线路与客户端路径
        exe_row = QHBoxLayout()
        exe_row.setSpacing(8)
        self.srv_combo = QComboBox()
        self.srv_combo.addItem("智慧的引导 · 本地服 (Lv.100)")
        self.exe_path_input = QLineEdit()
        self.exe_path_input.setText(str(self.client_exe))
        self.exe_path_input.setReadOnly(True)

        lbl_srv = QLabel("线路:")
        lbl_srv.setStyleSheet("color:#d6c7a8;border:none;background:transparent;")
        lbl_exe = QLabel("客户端:")
        lbl_exe.setStyleSheet("color:#d6c7a8;border:none;background:transparent;")
        exe_row.addWidget(lbl_srv)
        exe_row.addWidget(self.srv_combo, 1)
        exe_row.addWidget(lbl_exe)
        exe_row.addWidget(self.exe_path_input, 2)
        c_lay.addLayout(exe_row)
        h_lay.addWidget(conn_box)

        btn_row = QHBoxLayout()
        btn_row.setSpacing(10)
        launch_btn = self.hero_launch_btn = launcher_chrome.HeroPlayButton(" 立即进入 100 级世界")
        glow_fx = self.home_launch_glow = QGraphicsDropShadowEffect(launch_btn)
        glow_fx.setBlurRadius(24)
        glow_fx.setOffset(0, 3)
        glow_fx.setColor(QColor(255, 205, 64, 150))
        launch_btn.setGraphicsEffect(glow_fx)
        launch_btn.clicked.connect(self._on_launch_clicked)

        go_item_btn = QPushButton(" 物品添加")
        go_item_btn.setObjectName("DarkBtn")
        go_item_btn.setIcon(ui_icons.vector_icon("items", 15, active=True))
        go_item_btn.setIconSize(QSize(15, 15))
        go_item_btn.setCursor(Qt.PointingHandCursor)
        go_item_btn.clicked.connect(lambda: self.switch_page(1))

        go_abyss_btn = QPushButton(" 掉落设置")
        go_abyss_btn.setObjectName("DarkBtn")
        go_abyss_btn.setIcon(ui_icons.vector_icon("abyss", 15, active=True))
        go_abyss_btn.setIconSize(QSize(15, 15))
        go_abyss_btn.setCursor(Qt.PointingHandCursor)
        go_abyss_btn.clicked.connect(lambda: self.switch_page(2))

        btn_row.addWidget(launch_btn)
        btn_row.addWidget(go_item_btn)
        btn_row.addWidget(go_abyss_btn)
        btn_row.addStretch()
        h_lay.addStretch(1)
        h_lay.addLayout(btn_row)

        self._classic_conn_host = c_lay
        self._classic_auth_row = auth_row
        self._classic_conn_parent_lay = h_lay
        self._classic_exe_parent_lay = c_lay
        self._classic_launch_host = btn_row
        layout.addWidget(self.hero_banner, 3)
        self.root_widget.bind_hero_banner(self.hero_banner)
        self.root_widget.bind_play_button(self.hero_launch_btn)
        # ---- 官方全屏沉浸布局容器 (V5: 精准复刻参考图) ----
        self.official_home_wrap = self._build_official_home()
        self.decorate_home(layout)
        outer.addWidget(self.classic_home_wrap)
        outer.addWidget(self.official_home_wrap)
        self.official_home_wrap.setVisible(False)
        return page

    def _build_official_home(self) -> QWidget:
        wrap = QWidget()
        wrap.setObjectName("OfficialWrap")
        wrap.setStyleSheet("QWidget#OfficialWrap{background:transparent;}")
        root = QVBoxLayout(wrap)
        root.setContentsMargins(20, 4, 14, 12)
        root.setSpacing(0)

        # Top row: floating bold display title on left + floating chibi mascot badge on right
        top_row = QHBoxLayout()
        top_row.setSpacing(12)
        title_col = QVBoxLayout()
        title_col.setSpacing(4)

        def _shadowed(lbl, blur=16, dy=2, alpha=185):
            fx = QGraphicsDropShadowEffect(lbl)
            fx.setBlurRadius(blur)
            fx.setOffset(0, dy)
            fx.setColor(QColor(8, 16, 30, alpha))
            lbl.setGraphicsEffect(fx)
            return lbl

        off_brand = QLabel("地下城与勇士 · 创新世纪")
        off_brand.setStyleSheet(
            "font-size:15px;font-weight:bold;color:#ffffff;letter-spacing:2px;background:transparent;border:none;"
        )
        _shadowed(off_brand, 14, 2, 200)
        title_col.addWidget(off_brand)

        off_hero = QLabel("智慧的引导")
        off_hero.setStyleSheet(
            "font-size:46px;font-weight:bold;color:#ffffff;letter-spacing:4px;background:transparent;border:none;"
        )
        _shadowed(off_hero, 24, 3, 210)
        title_col.addWidget(off_hero)

        off_sub = QLabel("◆  Lv.100 神话纪元 · 本地离线直连 · 实时热重载  ◆")
        off_sub.setStyleSheet(
            "font-size:12px;font-weight:bold;color:#f5fbff;"
            "background:rgba(14,22,36,0.52);border:1px solid rgba(255,255,255,0.34);"
            "border-radius:11px;padding:4px 12px;"
        )
        title_col.addWidget(off_sub, 0, Qt.AlignLeft)
        top_row.addLayout(title_col)
        top_row.addStretch(1)

        self.official_mascot_btn = launcher_chrome.MascotBadgeButton("时装试衣间")
        self.official_mascot_btn.clicked.connect(lambda: self.switch_page(3))
        top_row.addWidget(self.official_mascot_btn, 0, Qt.AlignTop)
        root.addLayout(top_row)

        # Vast unobstructed sky citadel & mirror-lake hero vista
        root.addStretch(1)

        # Bottom row: Left floating carousel + 4-tab dark card | Right launch pill cluster
        bot_row = QHBoxLayout()
        bot_row.setSpacing(14)

        # Left floating frosted card (scoped selector so GoldBtn/DarkBtn child styles never get wiped!)
        self.official_card = QFrame()
        self.official_card.setObjectName("OfficialCard")
        self.official_card.setFixedWidth(442)
        self.official_card.setFixedHeight(360)
        self.official_card.setStyleSheet(
            "QFrame#OfficialCard{background:rgba(18,20,27,0.88);border:1px solid rgba(255,255,255,0.16);border-radius:16px;}"
        )
        card_lay = QVBoxLayout(self.official_card)
        card_lay.setContentsMargins(0, 0, 0, 10)
        card_lay.setSpacing(0)

        self.official_carousel = launcher_chrome.OfficialCarouselWidget(
            [
                ("card_wardrobe.jpg", "时装工坊", "11 部位人偶 · 万套礼包一键试穿直发", 3),
                ("card_character.jpg", "角色觉醒", "满级 / SP / TP / 觉醒转职与任务管理", 5),
                ("card_mods.jpg", "Mod 工坊", "90JP 规范合并 PVF · 字体定制还原", 4),
            ],
            on_open_page=self.switch_page,
        )
        card_lay.addWidget(self.official_carousel)

        # 4 minimalist text tab strip
        tab_bar = QFrame()
        tab_bar.setStyleSheet("QFrame{background:rgba(12,14,19,0.72);border:none;border-bottom:1px solid rgba(255,255,255,0.08);}")
        tb_lay = QHBoxLayout(tab_bar)
        tb_lay.setContentsMargins(12, 2, 12, 0)
        tb_lay.setSpacing(8)
        self._official_tab_btns: List[QPushButton] = []
        for ti, tname in enumerate(("账号", "服务端", "资源", "快捷")):
            tb = QPushButton(tname)
            tb.setObjectName("OfficialTabBtn")
            tb.setCursor(Qt.PointingHandCursor)
            tb.setProperty("active", ti == 0)
            tb.clicked.connect(lambda checked=False, i=ti: self._switch_official_tab(i))
            tb_lay.addWidget(tb)
            self._official_tab_btns.append(tb)
        tb_lay.addStretch(1)
        card_lay.addWidget(tab_bar)

        self.official_tab_stack = CompactStackedWidget()
        self.official_tab_stack.setFixedHeight(176)
        self.official_tab_stack.setStyleSheet("QStackedWidget{background:transparent;border:none;}")
        # Tab 0: Account mount slot (buttons get their own spacious row!)
        t0 = QWidget(); t0.setObjectName("OfficialTab"); t0.setStyleSheet("QWidget#OfficialTab{background:transparent;}")
        self._off_acc_host = QVBoxLayout(t0); self._off_acc_host.setContentsMargins(10, 6, 10, 2); self._off_acc_host.setSpacing(4)
        self._off_acc_btns_row = QHBoxLayout(); self._off_acc_btns_row.setSpacing(6)
        self._off_acc_host.addLayout(self._off_acc_btns_row)
        self.official_tab_stack.addWidget(t0)
        # Tab 1: Server mount slot
        t1 = QWidget(); t1.setObjectName("OfficialTab"); t1.setStyleSheet("QWidget#OfficialTab{background:transparent;}")
        self._off_srv_host = QVBoxLayout(t1); self._off_srv_host.setContentsMargins(14, 12, 14, 6); self._off_srv_host.setSpacing(10)
        self.official_tab_stack.addWidget(t1)
        # Tab 2: Resources mount slot
        t2 = QWidget(); t2.setObjectName("OfficialTab"); t2.setStyleSheet("QWidget#OfficialTab{background:transparent;}")
        self._off_res_host = QVBoxLayout(t2); self._off_res_host.setContentsMargins(10, 6, 10, 4); self._off_res_host.setSpacing(4)
        self.official_tab_stack.addWidget(t2)
        # Tab 3: Quick links grid
        t3 = QWidget(); t3.setObjectName("OfficialTab"); t3.setStyleSheet("QWidget#OfficialTab{background:transparent;}")
        gl = QGridLayout(t3); gl.setContentsMargins(12, 10, 12, 4); gl.setSpacing(7)
        quick_items = [
            ("物品添加", 1), ("全局掉落", 2), ("时装试衣间", 3),
            ("角色属性", 5), ("活动中心", 6), ("自定义 AI", 7),
            ("Mod 工坊", 4), ("全局血量", 8),
        ]
        for qi, (qlbl, qpage) in enumerate(quick_items):
            qb = QPushButton(qlbl)
            qb.setObjectName("DarkBtn")
            qb.setCursor(Qt.PointingHandCursor)
            qb.clicked.connect(lambda checked=False, idx=qpage: self.switch_page(idx))
            gl.addWidget(qb, qi // 4, qi % 4)
        self.official_tab_stack.addWidget(t3)

        card_lay.addWidget(self.official_tab_stack)
        bot_row.addWidget(self.official_card, 0, Qt.AlignBottom | Qt.AlignLeft)
        bot_row.addStretch(1)

        # Right floating official launch cluster
        right_col = QVBoxLayout()
        right_col.setSpacing(6)
        right_col.addStretch(1)
        launch_cluster = QHBoxLayout()
        launch_cluster.setSpacing(10)

        self.official_srv_btn = QPushButton("区服选择")
        self.official_srv_btn.setCursor(Qt.PointingHandCursor)
        self.official_srv_btn.setFixedHeight(42)
        self.official_srv_btn.setStyleSheet(
            "QPushButton{background:rgba(24,27,35,0.86);color:#f4f7fc;"
            "border:1px solid rgba(255,255,255,0.28);border-radius:21px;padding:0 18px;font-size:12px;font-weight:bold;}"
            "QPushButton:hover{background:rgba(40,45,58,0.92);border-color:#ffffff;}"
        )
        launch_cluster.addWidget(self.official_srv_btn, 0, Qt.AlignVCenter)

        self._off_launch_host = QHBoxLayout()
        self._off_launch_host.setContentsMargins(0, 0, 0, 0)
        launch_cluster.addLayout(self._off_launch_host)

        self.official_toolbox_btn = QPushButton("工具箱")
        self.official_toolbox_btn.setCursor(Qt.PointingHandCursor)
        self.official_toolbox_btn.setFixedSize(56, 56)
        self.official_toolbox_btn.setToolTip("打开物品可视化添加与常用工具")
        self.official_toolbox_btn.setStyleSheet(
            "QPushButton{background:rgba(24,27,35,0.86);color:#ffffff;"
            "border:1px solid rgba(255,255,255,0.32);border-radius:28px;font-size:11px;font-weight:bold;}"
            "QPushButton:hover{background:rgba(255,69,58,0.82);border-color:#ffffff;}"
        )
        self.official_toolbox_btn.clicked.connect(lambda: self.switch_page(1))
        launch_cluster.addWidget(self.official_toolbox_btn, 0, Qt.AlignVCenter)
        right_col.addLayout(launch_cluster)

        self._off_autostop_host = QHBoxLayout()
        self._off_autostop_host.setContentsMargins(0, 0, 12, 0)
        self._off_autostop_host.addStretch(1)
        right_col.addLayout(self._off_autostop_host)

        bot_row.addLayout(right_col)
        root.addLayout(bot_row)

        # Gentle auto-advance carousel timer (stopped cleanly in closeEvent)
        self._carousel_timer = QTimer(wrap)
        self._carousel_timer.setInterval(5500)
        self._carousel_timer.timeout.connect(self.official_carousel.next_slide)
        if os.environ.get("QT_QPA_PLATFORM", "").lower() != "offscreen":
            self._carousel_timer.start()
        return wrap

    def _switch_official_tab(self, index: int):
        if hasattr(self, "official_tab_stack"):
            self.official_tab_stack.setCurrentIndex(index)
        if hasattr(self, "_official_tab_btns"):
            for i, tb in enumerate(self._official_tab_btns):
                tb.setProperty("active", i == index)
                tb.style().unpolish(tb)
                tb.style().polish(tb)

    def _sync_home_mode(self, is_official: bool):
        if not hasattr(self, "official_home_wrap") or not hasattr(self, "classic_home_wrap"):
            return
        self.classic_home_wrap.setVisible(not is_official)
        self.official_home_wrap.setVisible(is_official)
        if is_official:
            self._off_acc_host.insertWidget(0, self.home_conn_box)
            self._off_launch_host.addWidget(self.hero_launch_btn)
            if hasattr(self, "auto_stop_srv_chk"):
                self._off_autostop_host.addWidget(self.auto_stop_srv_chk)
            if hasattr(self, "_mount_official_aux_tabs"):
                self._mount_official_aux_tabs(True)
        else:
            self._classic_conn_parent_lay.insertWidget(3, self.home_conn_box)
            self._classic_launch_host.insertWidget(0, self.hero_launch_btn)
            if hasattr(self, "_mount_official_aux_tabs"):
                self._mount_official_aux_tabs(False)

    # ---------------- 页面 1：物品可视化添加 ----------------
    def _build_item_page(self) -> QWidget:
        page = QWidget()
        layout = QVBoxLayout(page)
        layout.setContentsMargins(20, 18, 20, 18)
        layout.setSpacing(12)

        header = QHBoxLayout()
        header.setSpacing(10)
        title = QLabel("物品可视化添加")
        title.setObjectName("TitleLabel")
        header.addWidget(title)

        mode_style = (
            "QPushButton{background:rgba(20,16,32,0.86);color:#cfc4ae;"
            "border:1px solid rgba(212,175,55,0.28);border-radius:8px;"
            "padding:5px 14px;font-size:12px;font-weight:bold;}"
            "QPushButton:hover{border-color:#ffd700;color:#ffe28a;}"
            "QPushButton:checked{background:qlineargradient(x1:0,y1:0,x2:0,y2:1,"
            "stop:0 rgba(242,196,76,0.94),stop:1 rgba(182,126,22,0.94));"
            "color:#181105;border-color:#fff0b3;}"
        )
        self.item_mode_single_btn = QPushButton("单件物品")
        self.item_mode_single_btn.setCheckable(True)
        self.item_mode_single_btn.setChecked(True)
        self.item_mode_single_btn.setCursor(Qt.PointingHandCursor)
        self.item_mode_single_btn.setStyleSheet(mode_style)
        self.item_mode_single_btn.clicked.connect(lambda: self._switch_item_mode(0))

        self.item_mode_set_btn = QPushButton("套装添加")
        self.item_mode_set_btn.setCheckable(True)
        self.item_mode_set_btn.setChecked(False)
        self.item_mode_set_btn.setCursor(Qt.PointingHandCursor)
        self.item_mode_set_btn.setStyleSheet(mode_style)
        self.item_mode_set_btn.clicked.connect(lambda: self._switch_item_mode(1))

        header.addWidget(self.item_mode_single_btn)
        header.addWidget(self.item_mode_set_btn)

        self.result_count_lbl = QLabel("共 0 件物品")
        self.result_count_lbl.setObjectName("SubLabel")
        header.addStretch()
        header.addWidget(self.result_count_lbl)
        layout.addLayout(header)

        # 中部：左侧（单件物品 / 套装添加 双模式堆栈）+ 右侧共享待发送队列
        body = QHBoxLayout()
        body.setSpacing(12)

        self.item_view_stack = CompactStackedWidget()
        self.item_view_stack.setStyleSheet("QStackedWidget{background:transparent;}")

        # 视图 0：原有单件物品浏览与筛选
        single_page = QWidget()
        single_lay = QVBoxLayout(single_page)
        single_lay.setContentsMargins(0, 0, 0, 0)
        single_lay.setSpacing(10)

        # 物品分类快捷切换条
        self._group_pills = {}
        pill_row = QHBoxLayout()
        pill_row.setSpacing(6)
        group_names = ["全部分类"] + self.source.item_groups()
        for gname in group_names:
            pb = QPushButton(gname)
            pb.setCursor(Qt.PointingHandCursor)
            pb.setCheckable(True)
            pb.setChecked(gname == "全部分类")
            pb.setStyleSheet(
                "QPushButton{background:rgba(20,16,32,0.82);color:#cfc4ae;"
                "border:1px solid rgba(212,175,55,0.24);border-radius:13px;padding:4px 10px;font-size:11px;font-weight:bold;}"
                "QPushButton:hover{border-color:#ffd700;color:#ffe28a;}"
                "QPushButton:checked{background:qlineargradient(x1:0,y1:0,x2:0,y2:1,"
                "stop:0 rgba(242,196,76,0.92),stop:1 rgba(182,126,22,0.92));"
                "color:#181105;border-color:#fff0b3;}"
            )
            pb.clicked.connect(lambda checked=False, g=gname: self._select_item_group(g))
            pill_row.addWidget(pb)
            self._group_pills[gname] = pb
        pill_row.addStretch()
        single_lay.addLayout(pill_row)

        # 筛选栏：关键词、物品分类、部位/细分、稀有度（仅真实稀有度）、目标职业、仅匹配职业、仅可发放、单次数量
        filter_card = QFrame()
        filter_card.setObjectName("PanelCard")
        f_lay = QGridLayout(filter_card)
        f_lay.setContentsMargins(12, 10, 12, 10)
        f_lay.setHorizontalSpacing(10)
        f_lay.setVerticalSpacing(8)

        self.search_input = QLineEdit()
        self.search_input.setPlaceholderText("搜索物品名称或 ID...")
        self.search_input.textChanged.connect(lambda: self.apply_filters(reset_page=True))

        self.group_combo = QComboBox()
        self.group_combo.addItems(group_names)
        self.group_combo.currentTextChanged.connect(self._on_group_combo_changed)

        self.category_combo = QComboBox()
        self._populate_category_combo("全部分类")
        self.category_combo.currentIndexChanged.connect(lambda: self.apply_filters(reset_page=True))

        self.rarity_combo = QComboBox()
        self.rarity_combo.addItems(["全部稀有度"] + self.source.rarities())
        self.rarity_combo.currentTextChanged.connect(lambda: self.apply_filters(reset_page=True))

        self.job_combo = QComboBox()
        self.job_combo.addItems(JOBS)
        self.job_combo.currentTextChanged.connect(lambda: self.apply_filters(reset_page=True))

        self.only_job_chk = QCheckBox("仅显示当前职业匹配")
        self.only_job_chk.setChecked(True)
        self.only_job_chk.stateChanged.connect(lambda: self.apply_filters(reset_page=True))

        self.only_grantable_chk = QCheckBox("仅显示可发放")
        self.only_grantable_chk.setChecked(False)
        self.only_grantable_chk.stateChanged.connect(lambda: self.apply_filters(reset_page=True))

        self.qty_spin = QSpinBox()
        self.qty_spin.setRange(1, 999)
        self.qty_spin.setValue(1)
        self.qty_spin.setPrefix("数量: ")

        reset_btn = QPushButton("重置")
        reset_btn.setObjectName("DarkBtn")
        reset_btn.clicked.connect(self._reset_filters)

        f_lay.addWidget(QLabel("关键词:"), 0, 0)
        f_lay.addWidget(self.search_input, 0, 1)
        f_lay.addWidget(QLabel("物品分类:"), 0, 2)
        f_lay.addWidget(self.group_combo, 0, 3)
        f_lay.addWidget(QLabel("部位/细分:"), 0, 4)
        f_lay.addWidget(self.category_combo, 0, 5)

        f_lay.addWidget(QLabel("稀有度:"), 1, 0)
        f_lay.addWidget(self.rarity_combo, 1, 1)
        f_lay.addWidget(QLabel("目标职业:"), 1, 2)
        f_lay.addWidget(self.job_combo, 1, 3)
        chk_box = QHBoxLayout()
        chk_box.setSpacing(10)
        chk_box.addWidget(self.only_job_chk)
        chk_box.addWidget(self.only_grantable_chk)
        f_lay.addLayout(chk_box, 1, 4, 1, 2)

        f_lay.addWidget(self.qty_spin, 0, 6)
        f_lay.addWidget(reset_btn, 1, 6)

        single_lay.addWidget(filter_card)

        left_box = QVBoxLayout()
        scroll = QScrollArea()
        scroll.setWidgetResizable(True)
        scroll.viewport().setObjectName("ItemGridViewport")
        scroll.setStyleSheet(
            "QScrollArea { border: none; background: transparent; }"
            "QWidget#ItemGridViewport { background: transparent; }"
        )
        self.grid_container = QWidget()
        self.grid_container.setObjectName("ItemGridBody")
        self.grid_container.setStyleSheet("QWidget#ItemGridBody { background: transparent; }")
        self.grid_layout = QGridLayout(self.grid_container)
        self.grid_layout.setSpacing(10)
        scroll.setWidget(self.grid_container)
        left_box.addWidget(scroll, 1)

        # 分页控制栏
        page_bar = QHBoxLayout()
        self.prev_btn = QPushButton("◀ 上一页")
        self.prev_btn.setObjectName("DarkBtn")
        self.prev_btn.clicked.connect(self._prev_page)

        self.page_info_lbl = QLabel("第 1 / 1 页")
        self.page_info_lbl.setStyleSheet("color: #ffd700; font-weight: bold;")

        self.page_jump_spin = QSpinBox()
        self.page_jump_spin.setMinimum(1)
        self.page_jump_spin.setPrefix("跳至第 ")
        self.page_jump_spin.setSuffix(" 页")

        jump_btn = QPushButton("跳转")
        jump_btn.setObjectName("DarkBtn")
        jump_btn.clicked.connect(self._jump_page)

        self.next_btn = QPushButton("下一页 ▶")
        self.next_btn.setObjectName("DarkBtn")
        self.next_btn.clicked.connect(self._next_page)

        page_bar.addWidget(self.prev_btn)
        page_bar.addWidget(self.page_info_lbl)
        page_bar.addStretch()
        page_bar.addWidget(self.page_jump_spin)
        page_bar.addWidget(jump_btn)
        page_bar.addWidget(self.next_btn)
        left_box.addLayout(page_bar)

        single_lay.addLayout(left_box, 1)
        self.item_view_stack.addWidget(single_page)

        # 视图 1：装备套装批量添加面板
        self.equip_set_panel = self.build_equip_set_panel()
        self.item_view_stack.addWidget(self.equip_set_panel)

        body.addWidget(self.item_view_stack, 3)

        # 右侧添加队列
        right_card = QFrame()
        right_card.setObjectName("PanelCard")
        right_card.setFixedWidth(270)
        r_lay = QVBoxLayout(right_card)
        r_lay.setContentsMargins(12, 12, 12, 12)
        r_lay.setSpacing(8)

        r_title = QLabel("待发送物品队列")
        r_title.setStyleSheet("font-size: 14px; font-weight: bold; color: #ffd700; border:none;")
        r_lay.addWidget(r_title)
        self.configure_recipient(r_lay)

        self.queue_list = QListWidget()
        self.queue_list.setStyleSheet(
            "background-color: rgba(12, 10, 22, 0.72); border: 1px solid rgba(226, 186, 86, 0.30); border-radius: 8px;"
        )
        r_lay.addWidget(self.queue_list, 1)

        send_btn = QPushButton("✔ 确认添加至角色/背包")
        send_btn.setObjectName("GoldBtn")
        send_btn.clicked.connect(self._confirm_add_items)

        clear_btn = QPushButton("清空队列")
        clear_btn.setObjectName("DarkBtn")
        clear_btn.clicked.connect(self._clear_queue)

        r_lay.addWidget(send_btn)
        r_lay.addWidget(clear_btn)
        self.configure_receipts(r_lay)
        body.addWidget(right_card)

        layout.addLayout(body, 1)
        return page

    def _switch_item_mode(self, mode_idx: int):
        self.item_view_stack.setCurrentIndex(mode_idx)
        self.item_mode_single_btn.setChecked(mode_idx == 0)
        self.item_mode_set_btn.setChecked(mode_idx == 1)
        if mode_idx == 1 and hasattr(self, "equip_set_panel"):
            self.equip_set_panel.refresh(reset_page=False)
        self.update_item_mode_count()

    def update_item_mode_count(self):
        if hasattr(self, "item_view_stack") and self.item_view_stack.currentIndex() == 1:
            n = self.equip_set_panel.total_count() if hasattr(self, "equip_set_panel") else 0
            self.result_count_lbl.setText(f"共 {n} 套匹配装备")
        else:
            self.result_count_lbl.setText(f"共 {len(self.filtered_items)} 件匹配物品")

    def _is_job_matched(self, item: GameItem, selected_job: str) -> bool:
        if selected_job == "全部职业":
            return True
        if "全职业" in item.jobs or selected_job in item.jobs:
            return True
        return False

    def _populate_category_combo(self, group: str, keep_raw: str = ""):
        prev = self.category_combo.blockSignals(True)
        try:
            self.category_combo.clear()
            self.category_combo.addItem("全部部位", "全部部位")
            for raw_cat, label in self.source.categories_for_group(group):
                self.category_combo.addItem(label, raw_cat)
            if keep_raw:
                idx = self.category_combo.findData(keep_raw)
                if idx >= 0:
                    self.category_combo.setCurrentIndex(idx)
        finally:
            self.category_combo.blockSignals(prev)

    def _select_item_group(self, group: str):
        for gname, pb in self._group_pills.items():
            pb.setChecked(gname == group)
        if self.group_combo.currentText() != group:
            self.group_combo.setCurrentText(group)
        else:
            self._populate_category_combo(group)
            self.apply_filters(reset_page=True)

    def _on_group_combo_changed(self, group: str):
        for gname, pb in self._group_pills.items():
            pb.setChecked(gname == group)
        self._populate_category_combo(group)
        self.apply_filters(reset_page=True)

    def _reset_filters(self):
        self.search_input.clear()
        self.group_combo.setCurrentIndex(0)
        self.rarity_combo.setCurrentIndex(0)
        self.category_combo.setCurrentIndex(0)
        self.job_combo.setCurrentIndex(0)
        self.only_job_chk.setChecked(False)
        self.only_grantable_chk.setChecked(False)
        self.apply_filters(reset_page=True)

    def apply_filters(self, reset_page: bool = False):
        kw = self.search_input.text().strip().lower()
        group = self.group_combo.currentText() if hasattr(self, "group_combo") else "全部分类"
        rar = self.rarity_combo.currentText()
        cat = self.category_combo.currentData() or self.category_combo.currentText()
        job = self.job_combo.currentText()
        only_job = self.only_job_chk.isChecked()
        only_grantable = self.only_grantable_chk.isChecked() if hasattr(self, "only_grantable_chk") else False

        self.filtered_items = self.source.match(
            kw, cat, rar, job if only_job else "全部职业",
            group=group, only_grantable=only_grantable,
        )
        if reset_page:
            self.current_page = 1
        self._render_page()

    def _render_page(self):
        total = len(self.filtered_items)
        total_pages = max(1, math.ceil(total / self.page_size))
        self.current_page = max(1, min(self.current_page, total_pages))

        start = (self.current_page - 1) * self.page_size
        end = start + self.page_size
        page_items = self.filtered_items[start:end]

        # 清空旧卡片
        while self.grid_layout.count():
            child = self.grid_layout.takeAt(0)
            if child.widget():
                child.widget().hide()
                child.widget().deleteLater()

        cols = 3
        for idx, item in enumerate(page_items):
            r, c = divmod(idx, cols)
            card = ItemCardWidget(item, self._on_add_item_to_queue, self.item_icons)
            self.grid_layout.addWidget(card, r, c)

        self.result_count_lbl.setText(f"共 {total} 件匹配物品")
        self.page_info_lbl.setText(f"第 {self.current_page} / {total_pages} 页")
        self.page_jump_spin.setMaximum(total_pages)
        self.page_jump_spin.setValue(self.current_page)

        self.prev_btn.setEnabled(self.current_page > 1)
        self.next_btn.setEnabled(self.current_page < total_pages)

    def _prev_page(self):
        self.current_page -= 1
        self._render_page()

    def _next_page(self):
        self.current_page += 1
        self._render_page()

    def _jump_page(self):
        self.current_page = self.page_jump_spin.value()
        self._render_page()

    def _clear_queue(self):
        self.added_queue.clear()
        self.queue_list.clear()

    # ---------------- 页面 2：全局深渊掉落 ----------------
    def build_preset_page(self) -> QWidget:
        page = QWidget()
        layout = QVBoxLayout(page)
        layout.setContentsMargins(24, 24, 24, 24)
        layout.setSpacing(16)

        title = QLabel("全局深渊预设")
        title.setObjectName("TitleLabel")
        sub = QLabel("保留原稿的倍率、权重与自定义池 JSON 格式，仅导出预设，不修改网关。生效规则在「网关规则」设置。")
        sub.setObjectName("SubLabel")
        layout.addWidget(title)
        layout.addWidget(sub)

        card = QFrame()
        card.setObjectName("PanelCard")
        c_lay = QGridLayout(card)
        c_lay.setContentsMargins(20, 20, 20, 20)
        c_lay.setHorizontalSpacing(16)
        c_lay.setVerticalSpacing(14)

        self.abyss_enable_chk = QCheckBox("在导出预设中启用深渊掉落")
        self.abyss_enable_chk.setChecked(False)
        self.abyss_enable_chk.setStyleSheet("font-size: 14px; font-weight: bold; color: #ffd700;")

        self.drop_rate_spin = QDoubleSpinBox()
        self.drop_rate_spin.setRange(0.1, 50.0)
        self.drop_rate_spin.setSingleStep(0.5)
        self.drop_rate_spin.setValue(3.0)
        self.drop_rate_spin.setSuffix(" 倍")

        self.mythic_slider = QSlider(Qt.Horizontal)
        self.mythic_slider.setRange(1, 50)
        self.mythic_slider.setValue(12)
        self.mythic_lbl = QLabel("12%")
        self.mythic_slider.valueChanged.connect(lambda v: self.mythic_lbl.setText(f"{v}%"))

        self.epic_slider = QSlider(Qt.Horizontal)
        self.epic_slider.setRange(1, 100)
        self.epic_slider.setValue(45)
        self.epic_lbl = QLabel("45%")
        self.epic_slider.valueChanged.connect(lambda v: self.epic_lbl.setText(f"{v}%"))

        self.pool_mode_combo = QComboBox()
        self.pool_mode_combo.addItems(["100级全史诗+神话全局池", "仅当前职业适配装备池", "自定义指定物品ID池"])

        self.custom_ids_edit = QLineEdit()
        self.custom_ids_edit.setPlaceholderText("可选：输入指定掉落物品ID，用逗号分隔，如 100101,100201")

        c_lay.addWidget(self.abyss_enable_chk, 0, 0, 1, 3)
        c_lay.addWidget(QLabel("全局爆率倍率:"), 1, 0)
        c_lay.addWidget(self.drop_rate_spin, 1, 1)

        c_lay.addWidget(QLabel("神话出货权重:"), 2, 0)
        c_lay.addWidget(self.mythic_slider, 2, 1)
        c_lay.addWidget(self.mythic_lbl, 2, 2)

        c_lay.addWidget(QLabel("史诗出货权重:"), 3, 0)
        c_lay.addWidget(self.epic_slider, 3, 1)
        c_lay.addWidget(self.epic_lbl, 3, 2)

        c_lay.addWidget(QLabel("全局掉落池模式:"), 4, 0)
        c_lay.addWidget(self.pool_mode_combo, 4, 1, 1, 2)

        c_lay.addWidget(QLabel("指定物品池(ID):"), 5, 0)
        c_lay.addWidget(self.custom_ids_edit, 5, 1, 1, 2)

        layout.addWidget(card)

        btn_row = QHBoxLayout()
        save_btn = QPushButton("💾 保存并生成全局深渊配置 (JSON)")
        save_btn.setObjectName("GoldBtn")
        save_btn.clicked.connect(lambda: self.save_preset())
        btn_row.addWidget(save_btn)
        btn_row.addStretch()
        layout.addLayout(btn_row)

        self.config_preview = QTextEdit()
        self.config_preview.setReadOnly(True)
        self.config_preview.setMaximumHeight(170)
        self.config_preview.setStyleSheet(
            "background-color: rgba(12, 10, 22, 0.72); border: 1px solid rgba(226, 186, 86, 0.34); border-radius: 8px;"
        )
        layout.addWidget(self.config_preview)

        self.restore_preset()
        return page
