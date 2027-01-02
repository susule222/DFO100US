"""Custom AAA frameless chrome and handcrafted painted controls for the refactored DNF launcher."""
from __future__ import annotations

import math
from pathlib import Path
from typing import Callable

from PySide6.QtCore import QPointF, QRect, QRectF, QSize, Qt, Signal
from PySide6.QtGui import (
    QBrush,
    QColor,
    QFont,
    QFontMetrics,
    QLinearGradient,
    QPainter,
    QPainterPath,
    QPen,
    QPixmap,
    QPolygonF,
    QRadialGradient,
)
from PySide6.QtWidgets import (
    QCheckBox,
    QComboBox,
    QFrame,
    QHBoxLayout,
    QLabel,
    QMenu,
    QPushButton,
    QSizePolicy,
    QVBoxLayout,
    QWidget,
    QWidgetAction,
)

import launcher_editions
import ui_icons

CARDS_DIR = Path(__file__).resolve().parent / "assets" / "cards"


def _star_poly(cx: float, cy: float, r_out: float, r_in: float, rot: float = 0.0) -> QPolygonF:
    pts = []
    for i in range(8):
        r = r_out if i % 2 == 0 else r_in
        ang = rot + i * (math.pi / 4.0)
        pts.append(QPointF(cx + r * math.cos(ang), cy + r * math.sin(ang)))
    return QPolygonF(pts)


class HeroPlayButton(QPushButton):
    """Handcrafted era-specific hero launch button with animated specular sheen sweep."""

    def __init__(self, text: str = " 立即进入 100 级世界", parent=None):
        super().__init__(text, parent)
        self.setObjectName("HeroLaunchBtn")
        self._edition_key = "official_cinematic"
        self._phase = 0.0
        self._hovered = False
        self._pressed = False
        self._online = False
        self._subtitle = "本地服就绪 · 点击启动并登录"
        self.setCursor(Qt.PointingHandCursor)
        self.setMinimumHeight(46)
        self.setMinimumWidth(232)
        self.setSizePolicy(QSizePolicy.Preferred, QSizePolicy.Fixed)

    def set_online(self, online: bool, subtitle: str = ""):
        self._online = bool(online)
        if subtitle:
            self._subtitle = subtitle
        else:
            self._subtitle = "100级本地服在线 · 直通选频道" if self._online else "本地服就绪 · 点击启动并登录"
        self.update()

    def set_edition(self, key: str):
        self._edition_key = launcher_editions.get_edition(key)["key"]
        if launcher_editions.get_edition(key).get("play_btn_style") == "official_capsule":
            self.setMinimumHeight(58)
            self.setMinimumWidth(284)
        else:
            self.setMinimumHeight(46)
            self.setMinimumWidth(232)
        self.updateGeometry()
        self.update()

    def set_phase(self, phase: float):
        self._phase = float(phase)
        if self.isVisible():
            self.update()

    def sizeHint(self) -> QSize:
        fm = QFontMetrics(self.font())
        w = max(238, fm.horizontalAdvance(self.text().strip()) + 88)
        return QSize(w, 48)

    def enterEvent(self, event):
        self._hovered = True
        self.update()
        super().enterEvent(event)

    def leaveEvent(self, event):
        self._hovered = False
        self.update()
        super().leaveEvent(event)

    def mousePressEvent(self, event):
        if event.button() == Qt.LeftButton:
            self._pressed = True
            self.update()
        super().mousePressEvent(event)

    def mouseReleaseEvent(self, event):
        self._pressed = False
        self.update()
        super().mouseReleaseEvent(event)

    def _shape_path(self, r: QRectF, style: str) -> QPainterPath:
        path = QPainterPath()
        x, y, w, h = r.x(), r.y(), r.width(), r.height()
        if style == "bronze_oct":
            # Classic 60 octagonal antique bronze nameplate
            c = min(13.0, h * 0.28)
            path.moveTo(x + c, y)
            path.lineTo(x + w - c, y)
            path.lineTo(x + w, y + h * 0.5)
            path.lineTo(x + w - c, y + h)
            path.lineTo(x + c, y + h)
            path.lineTo(x, y + h * 0.5)
            path.closeSubpath()
        elif style == "molten_chamfer":
            # Heavy 85 industrial chamfered armor plate
            c = min(12.0, h * 0.26)
            path.moveTo(x + c, y)
            path.lineTo(x + w - c, y)
            path.lineTo(x + w, y + c)
            path.lineTo(x + w, y + h - c)
            path.lineTo(x + w - c, y + h)
            path.lineTo(x + c, y + h)
            path.lineTo(x, y + h - c)
            path.lineTo(x, y + c)
            path.closeSubpath()
        elif style == "aurora_pill":
            # Sleek modern glowing capsule
            rad = h * 0.5
            path.addRoundedRect(r, rad, rad)
        elif style == "official_capsule":
            # Sleek glossy black official launch capsule
            rad = h * 0.5
            path.addRoundedRect(r, rad, rad)
        else:
            # Mythic 100 ornate beveled rounded plaque
            path.addRoundedRect(r, 10.0, 10.0)
        return path

    def _paint_official_capsule(self, p: QPainter, w: int, h: int):
        dy = 1.0 if self._pressed else 0.0
        r = QRectF(2.0, 2.0 + dy, w - 4.0, h - 4.0)
        shape = self._shape_path(r, "official_capsule")

        halo = QColor(0, 0, 0, 125 if not self._hovered else 165)
        p.setPen(QPen(halo, 3.0))
        p.setBrush(Qt.NoBrush)
        p.drawPath(shape)

        bg = QLinearGradient(0, r.top(), 0, r.bottom())
        if self._hovered:
            bg.setColorAt(0.0, QColor(40, 44, 54, 248))
            bg.setColorAt(0.55, QColor(20, 22, 29, 250))
            bg.setColorAt(1.0, QColor(10, 12, 16, 252))
        else:
            bg.setColorAt(0.0, QColor(26, 29, 36, 242))
            bg.setColorAt(0.55, QColor(12, 14, 19, 248))
            bg.setColorAt(1.0, QColor(6, 8, 11, 252))
        p.setPen(Qt.NoPen)
        p.setBrush(bg)
        p.drawPath(shape)

        p.save()
        p.setClipPath(shape)
        gloss = QLinearGradient(0, r.top(), 0, r.center().y())
        gloss.setColorAt(0.0, QColor(255, 255, 255, 44 if self._hovered else 28))
        gloss.setColorAt(1.0, QColor(255, 255, 255, 0))
        p.fillRect(QRectF(r.left(), r.top(), r.width(), r.height() * 0.45), gloss)
        sheen_u = ((self._phase * 0.36) % 2.1) - 0.55
        sx = r.left() + sheen_u * r.width()
        sheen = QLinearGradient(sx - 42, r.top(), sx + 42, r.bottom())
        sheen.setColorAt(0.0, QColor(255, 255, 255, 0))
        sheen.setColorAt(0.5, QColor(255, 255, 255, 48 if self._hovered else 24))
        sheen.setColorAt(1.0, QColor(255, 255, 255, 0))
        p.fillRect(r, sheen)
        p.restore()

        p.setBrush(Qt.NoBrush)
        p.setPen(QPen(QColor(255, 255, 255, 118 if self._hovered else 58), 1.3))
        p.drawPath(shape)

        cx, cy = r.left() + 30.0, r.center().y()
        rr = 16.5
        p.setPen(QPen(QColor(255, 255, 255, 36), 2.0))
        p.setBrush(QColor(18, 20, 26, 205))
        p.drawEllipse(QPointF(cx, cy), rr, rr)
        ring_col = QColor(74, 222, 128, 235) if self._online else QColor(255, 96, 86, 225)
        p.setPen(QPen(ring_col, 2.2, Qt.SolidLine, Qt.RoundCap))
        span = int((0.72 + 0.16 * math.sin(self._phase * 1.4)) * 360 * 16)
        p.drawArc(QRectF(cx - rr, cy - rr, rr * 2, rr * 2), 90 * 16, -span)
        nf = QFont(self.font())
        nf.setPointSize(8)
        nf.setBold(True)
        p.setFont(nf)
        p.setPen(QColor(240, 244, 252))
        p.drawText(QRectF(cx - rr, cy - rr, rr * 2, rr * 2), Qt.AlignCenter, "100")

        main_f = QFont(self.font())
        main_f.setPointSize(11)
        main_f.setBold(True)
        p.setFont(main_f)
        p.setPen(QColor("#ffffff"))
        p.drawText(QRectF(r.left() + 56, r.top() + 8, r.width() - 96, 22), Qt.AlignVCenter | Qt.AlignLeft, self.text().strip())

        sub_f = QFont(self.font())
        sub_f.setPointSize(8)
        sub_f.setBold(False)
        p.setFont(sub_f)
        p.setPen(QColor(198, 206, 220, 215))
        p.drawText(QRectF(r.left() + 56, r.top() + 29, r.width() - 96, 17), Qt.AlignVCenter | Qt.AlignLeft, self._subtitle)

        rx = r.right() - 28.0
        p.setPen(QPen(QColor(235, 240, 250, 210), 1.8, Qt.SolidLine, Qt.RoundCap))
        for off in (-5.0, 0.0, 5.0):
            p.drawLine(QPointF(rx, cy + off), QPointF(rx + 12.0, cy + off))

    def paintEvent(self, event):
        w, h = self.width(), self.height()
        if w <= 4 or h <= 4:
            return
        ed = launcher_editions.get_edition(self._edition_key)
        style = ed.get("play_btn_style", "mythic")
        if style == "official_capsule":
            p = QPainter(self)
            try:
                p.setRenderHint(QPainter.Antialiasing, True)
                p.setRenderHint(QPainter.SmoothPixmapTransform, True)
                self._paint_official_capsule(p, w, h)
            finally:
                p.end()
            return
        pal = ed["palette"]
        p = QPainter(self)
        try:
            p.setRenderHint(QPainter.Antialiasing, True)
            p.setRenderHint(QPainter.SmoothPixmapTransform, True)

            dy = 1.0 if self._pressed else 0.0
            r = QRectF(2.0, 2.0 + dy, w - 4.0, h - 4.0)
            shape = self._shape_path(r, style)

            # Outer luminous halo on hover or mythic idle
            if self._hovered or style in ("aurora_pill", "mythic"):
                glow_col = QColor(*ed["glow_rgba"])
                glow_col.setAlpha(110 if self._hovered else 48)
                p.setPen(QPen(glow_col, 4.0 if self._hovered else 2.2))
                p.setBrush(Qt.NoBrush)
                p.drawPath(shape)

            # Primary metallic/aurora fill gradient
            grad = QLinearGradient(r.left(), r.top(), r.right(), r.bottom())
            if self._hovered:
                grad.setColorAt(0.0, QColor("#ffffff"))
                grad.setColorAt(0.28, QColor(ed["hero_btn_a"]))
                grad.setColorAt(0.70, QColor(ed["hero_btn_b"]))
                grad.setColorAt(1.0, QColor(ed["hero_btn_c"]))
            elif self._pressed:
                grad.setColorAt(0.0, QColor(ed["hero_btn_b"]))
                grad.setColorAt(0.55, QColor(ed["hero_btn_c"]))
                grad.setColorAt(1.0, QColor(ed["hero_btn_d"]))
            else:
                grad.setColorAt(0.0, QColor(ed["hero_btn_a"]))
                grad.setColorAt(0.32, QColor(ed["hero_btn_b"]))
                grad.setColorAt(0.70, QColor(ed["hero_btn_c"]))
                grad.setColorAt(1.0, QColor(ed["hero_btn_d"]))

            p.setPen(Qt.NoPen)
            p.setBrush(QBrush(grad))
            p.drawPath(shape)

            # Top bevel specular reflection + animated sheen sweep inside clip
            p.save()
            p.setClipPath(shape)
            top_gloss = QLinearGradient(0, r.top(), 0, r.top() + r.height() * 0.48)
            top_gloss.setColorAt(0.0, QColor(255, 255, 255, 118 if not self._pressed else 48))
            top_gloss.setColorAt(1.0, QColor(255, 255, 255, 0))
            p.fillRect(QRectF(r.left(), r.top(), r.width(), r.height() * 0.48), top_gloss)

            sheen_u = ((self._phase * 0.42) % 1.9) - 0.45
            sx = r.left() + sheen_u * r.width()
            sheen = QLinearGradient(sx - 44, r.top(), sx + 44, r.bottom())
            sheen.setColorAt(0.0, QColor(255, 255, 255, 0))
            sheen.setColorAt(0.5, QColor(255, 252, 232, 108 if self._hovered else 72))
            sheen.setColorAt(1.0, QColor(255, 255, 255, 0))
            p.fillRect(r, sheen)

            # Subtle lower bevel shadow for 3D embossed feel
            bot_sh = QLinearGradient(0, r.bottom() - 10, 0, r.bottom())
            bot_sh.setColorAt(0.0, QColor(0, 0, 0, 0))
            bot_sh.setColorAt(1.0, QColor(0, 0, 0, 82))
            p.fillRect(QRectF(r.left(), r.bottom() - 10, r.width(), 10), bot_sh)
            p.restore()

            # Inner carved trim border
            inner = r.adjusted(3.2, 3.2, -3.2, -3.2)
            inner_path = self._shape_path(inner, style)
            p.setBrush(Qt.NoBrush)
            if style == "molten_chamfer":
                p.setPen(QPen(QColor(255, 224, 152, 130), 1.0))
                p.drawPath(inner_path)
            elif style == "bronze_oct":
                p.setPen(QPen(QColor(92, 240, 168, 135), 1.1))
                p.drawPath(inner_path)
            elif style == "mythic":
                p.setPen(QPen(QColor(255, 250, 220, 145), 1.0))
                p.drawPath(inner_path)

            # Outer crisp metallic rim
            p.setBrush(Qt.NoBrush)
            p.setPen(QPen(QColor(ed["hero_btn_border"]), 1.7 if self._hovered else 1.4))
            p.drawPath(shape)

            # Era-specific side gems / rivets / mythic stars
            cy = r.center().y()
            if style == "bronze_oct":
                for gx in (r.left() + 14.0, r.right() - 14.0):
                    p.setPen(QPen(QColor(26, 20, 10, 200), 1.0))
                    p.setBrush(QColor(110, 245, 178, 240))
                    p.drawPolygon(QPolygonF([
                        QPointF(gx, cy - 5.5), QPointF(gx + 5.0, cy),
                        QPointF(gx, cy + 5.5), QPointF(gx - 5.0, cy),
                    ]))
            elif style == "molten_chamfer":
                for gx in (r.left() + 12.0, r.right() - 12.0):
                    p.setPen(Qt.NoPen)
                    p.setBrush(QColor(255, 232, 170, 215))
                    p.drawEllipse(QPointF(gx, cy), 2.3, 2.3)
            elif style == "mythic":
                for gx in (r.left() + 14.0, r.right() - 14.0):
                    p.setPen(Qt.NoPen)
                    p.setBrush(QColor(255, 250, 215, 230))
                    p.drawPolygon(_star_poly(gx, cy, 5.2, 1.8, rot=self._phase * 0.4))

            # Crisp centered icon + bold label
            font = QFont(self.font())
            font.setPointSize(11)
            font.setBold(True)
            p.setFont(font)
            label = self.text().strip()
            fm = QFontMetrics(font)
            icon_sz = 18
            gap = 7
            tw = fm.horizontalAdvance(label)
            start_x = (w - (icon_sz + gap + tw)) / 2.0
            ico_pm = ui_icons.render_pixmap("launch", icon_sz, active=True, dark_fg=True)
            p.drawPixmap(int(start_x), int(cy - icon_sz / 2), ico_pm)
            p.setPen(QColor(ed["hero_btn_fg"]))
            p.drawText(
                QRectF(start_x + icon_sz + gap, r.top(), tw + 6, r.height()),
                Qt.AlignVCenter | Qt.AlignLeft,
                label,
            )
        finally:
            p.end()


class VisualFeatureCard(QFrame):
    """Illustrated AAA launcher feature card backed by Banana3 artwork with hover glow."""

    def __init__(
        self,
        art_file: str,
        icon_name: str,
        title: str,
        desc: str,
        cta_text: str,
        on_click: Callable[[], None],
        parent=None,
    ):
        super().__init__(parent)
        self.setObjectName("VisualFeatureCard")
        self._art_file = art_file
        self._icon_name = icon_name
        self._on_click = on_click
        self._edition_key = "wisdom_mythic"
        self._hovered = False
        self._raw_pm: QPixmap | None = None
        self._scaled_key = None
        self._scaled_pm: QPixmap | None = None
        self._load_art()

        self.setCursor(Qt.PointingHandCursor)
        self.setMinimumHeight(118)
        self.setSizePolicy(QSizePolicy.Expanding, QSizePolicy.Preferred)

        lay = QVBoxLayout(self)
        lay.setContentsMargins(16, 12, 16, 12)
        lay.setSpacing(4)

        top = QHBoxLayout()
        top.setSpacing(6)
        self.ico_lbl = QLabel()
        self.ico_lbl.setPixmap(ui_icons.render_pixmap(icon_name, 19, active=True))
        self.ico_lbl.setStyleSheet("border:none;background:transparent;")
        top.addWidget(self.ico_lbl)
        top.addStretch()
        self.cta_lbl = QLabel(f"{cta_text}  →")
        self.cta_lbl.setStyleSheet(
            "font-size:11px;font-weight:bold;color:#ffe58a;"
            "background:rgba(10,10,18,0.68);border:1px solid rgba(255,216,108,0.52);"
            "border-radius:9px;padding:2px 9px;"
        )
        top.addWidget(self.cta_lbl)
        lay.addLayout(top)
        lay.addStretch()

        self.title_lbl = QLabel(title)
        self.title_lbl.setStyleSheet(
            "font-size:15px;font-weight:bold;color:#fff2cc;border:none;background:transparent;"
        )
        self.desc_lbl = QLabel(desc)
        self.desc_lbl.setWordWrap(True)
        self.desc_lbl.setStyleSheet(
            "font-size:11px;color:#d6cbb7;border:none;background:transparent;"
        )
        lay.addWidget(self.title_lbl)
        lay.addWidget(self.desc_lbl)

    def _load_art(self):
        p = CARDS_DIR / self._art_file
        if p.is_file():
            pm = QPixmap(str(p))
            if not pm.isNull():
                self._raw_pm = pm

    def set_edition(self, key: str):
        ed = launcher_editions.get_edition(key)
        self._edition_key = ed["key"]
        pal = ed["palette"]
        self.title_lbl.setStyleSheet(
            f"font-size:15px;font-weight:bold;color:{pal['title_hex']};border:none;background:transparent;"
        )
        self.cta_lbl.setStyleSheet(
            f"font-size:11px;font-weight:bold;color:{pal['accent_bright_hex']};"
            f"background:rgba(10,10,18,0.72);border:1px solid {ed['panel_border']};"
            f"border-radius:9px;padding:2px 9px;"
        )
        self.update()

    def enterEvent(self, event):
        self._hovered = True
        self.update()
        super().enterEvent(event)

    def leaveEvent(self, event):
        self._hovered = False
        self.update()
        super().leaveEvent(event)

    def mouseReleaseEvent(self, event):
        if event.button() == Qt.LeftButton and self.rect().contains(event.position().toPoint()):
            if callable(self._on_click):
                self._on_click()
        super().mouseReleaseEvent(event)

    def paintEvent(self, event):
        w, h = self.width(), self.height()
        if w <= 4 or h <= 4:
            return
        ed = launcher_editions.get_edition(self._edition_key)
        pal = ed["palette"]
        rad = float(ed["radius"])
        sr, sg, sb = pal["scrim_rgb"]
        ar1, ag1, ab1 = pal["aurora_a"]
        ar2, ag2, ab2 = pal["aurora_b"]

        p = QPainter(self)
        try:
            p.setRenderHint(QPainter.Antialiasing, True)
            p.setRenderHint(QPainter.SmoothPixmapTransform, True)
            r = QRectF(1.0, 1.0, w - 2.0, h - 2.0)
            clip = QPainterPath()
            clip.addRoundedRect(r, rad, rad)
            p.setClipPath(clip)

            # Base dark fill
            p.fillRect(r, QColor(sr, sg, sb, 232))

            # Cover-scaled Banana3 feature card art
            if self._raw_pm is not None:
                if self._scaled_key != (w, h):
                    sc = max(w / self._raw_pm.width(), h / self._raw_pm.height())
                    nw = max(w, int(round(self._raw_pm.width() * sc)))
                    nh = max(h, int(round(self._raw_pm.height() * sc)))
                    scaled = self._raw_pm.scaled(nw, nh, Qt.IgnoreAspectRatio, Qt.SmoothTransformation)
                    x0 = (nw - w) // 2
                    y0 = (nh - h) // 2
                    self._scaled_pm = scaled.copy(x0, y0, w, h)
                    self._scaled_key = (w, h)
                p.setOpacity(0.95 if self._hovered else 0.78)
                p.drawPixmap(0, 0, self._scaled_pm)
                p.setOpacity(1.0)

            # Readable bottom/left atmospheric scrim
            scrim = QLinearGradient(0, 0, 0, h)
            scrim.setColorAt(0.0, QColor(sr, sg, sb, 58 if self._hovered else 92))
            scrim.setColorAt(0.45, QColor(sr, sg, sb, 132 if self._hovered else 156))
            scrim.setColorAt(1.0, QColor(sr, sg, sb, 224))
            p.fillRect(r, scrim)

            # Subtle corner accent glow on hover
            if self._hovered:
                hg = QRadialGradient(QPointF(w * 0.85, h * 0.18), max(w, h) * 0.65)
                hg.setColorAt(0.0, QColor(ar1, ag1, ab1, 68))
                hg.setColorAt(1.0, QColor(0, 0, 0, 0))
                p.fillRect(r, hg)

            p.setClipping(False)
            p.setBrush(Qt.NoBrush)
            if self._hovered:
                bgrad = QLinearGradient(r.left(), r.top(), r.right(), r.bottom())
                bgrad.setColorAt(0.0, QColor(*ed["palette"]["frame_a"]))
                bgrad.setColorAt(0.55, QColor(ar1, ag1, ab1, 220))
                bgrad.setColorAt(1.0, QColor(ar2, ag2, ab2, 200))
                p.setPen(QPen(QBrush(bgrad), 1.8))
            else:
                p.setPen(QPen(QColor(*ed["palette"]["frame_a"][:3], 112), 1.2))
            p.drawRoundedRect(r, rad, rad)
        finally:
            p.end()


class OfficialCarouselWidget(QFrame):
    """Upper rounded image carousel banner inside the V5 official bottom-left floating card."""

    def __init__(self, slides: list[tuple[str, str, str, int]], on_open_page: Callable[[int], None], parent=None):
        super().__init__(parent)
        self._slides = slides
        self._on_open = on_open_page
        self._idx = 0
        self._cache: dict[str, QPixmap] = {}
        self.setFixedHeight(142)
        self.setCursor(Qt.PointingHandCursor)
        for art_file, *_ in slides:
            fp = CARDS_DIR / art_file
            if fp.is_file():
                pm = QPixmap(str(fp))
                if not pm.isNull():
                    self._cache[art_file] = pm

    def next_slide(self):
        if self._slides:
            self._idx = (self._idx + 1) % len(self._slides)
            self.update()

    def set_slide(self, idx: int):
        if self._slides:
            self._idx = idx % len(self._slides)
            self.update()

    def _dot_rects(self) -> list[QRectF]:
        n = len(self._slides)
        spacing = 14.0
        right_edge = self.width() - 18.0
        start_x = right_edge - (n - 1) * spacing
        y = self.height() - 13.0
        return [QRectF(start_x + i * spacing - 5, y - 5, 10, 10) for i in range(n)]

    def mouseReleaseEvent(self, event):
        if event.button() == Qt.LeftButton:
            pt = event.position()
            for i, dr in enumerate(self._dot_rects()):
                if dr.adjusted(-3, -3, 3, 3).contains(pt):
                    self.set_slide(i)
                    return
            if self._slides and callable(self._on_open):
                self._on_open(self._slides[self._idx][3])
        super().mouseReleaseEvent(event)

    def paintEvent(self, event):
        w, h = self.width(), self.height()
        if w <= 4 or h <= 4 or not self._slides:
            return
        art_file, badge, title, _ = self._slides[self._idx]
        p = QPainter(self)
        try:
            p.setRenderHint(QPainter.Antialiasing, True)
            p.setRenderHint(QPainter.SmoothPixmapTransform, True)
            clip = QPainterPath()
            clip.addRoundedRect(QRectF(0, 0, w, h + 18), 16, 16)
            p.setClipPath(clip)

            pm = self._cache.get(art_file)
            if pm is not None:
                sc = max(w / pm.width(), h / pm.height())
                nw, nh = max(w, int(round(pm.width() * sc))), max(h, int(round(pm.height() * sc)))
                scaled = pm.scaled(nw, nh, Qt.IgnoreAspectRatio, Qt.SmoothTransformation)
                p.drawPixmap(0, 0, scaled.copy((nw - w) // 2, (nh - h) // 2, w, h))
            else:
                p.fillRect(self.rect(), QColor(24, 28, 38))

            scrim = QLinearGradient(0, 0, 0, h)
            scrim.setColorAt(0.0, QColor(12, 16, 26, 18))
            scrim.setColorAt(0.55, QColor(10, 14, 24, 108))
            scrim.setColorAt(1.0, QColor(14, 16, 22, 228))
            p.fillRect(self.rect(), scrim)

            bf = QFont(self.font())
            bf.setPointSize(8)
            bf.setBold(True)
            p.setFont(bf)
            p.setPen(Qt.NoPen)
            p.setBrush(QColor(255, 69, 58, 228))
            p.drawRoundedRect(QRectF(14, h - 56, 62, 18), 9, 9)
            p.setPen(QColor("#ffffff"))
            p.drawText(QRectF(14, h - 56, 62, 18), Qt.AlignCenter, badge)

            tf = QFont(self.font())
            tf.setPointSize(13)
            tf.setBold(True)
            p.setFont(tf)
            p.setPen(QColor("#ffffff"))
            p.drawText(QRectF(14, h - 36, w - 28, 22), Qt.AlignVCenter | Qt.AlignLeft, title)

            for i, dr in enumerate(self._dot_rects()):
                p.setPen(Qt.NoPen)
                if i == self._idx:
                    p.setBrush(QColor(255, 255, 255, 245))
                    p.drawRoundedRect(QRectF(dr.center().x() - 7, dr.center().y() - 3, 14, 6), 3, 3)
                else:
                    p.setBrush(QColor(255, 255, 255, 118))
                    p.drawEllipse(dr.center(), 3.0, 3.0)
        finally:
            p.end()


class MascotBadgeButton(QPushButton):
    """Cute right-edge floating circular chibi mascot shortcut badge inspired by the official DNF launcher."""

    def __init__(self, caption: str = "时装试衣间", parent=None):
        super().__init__("", parent)
        self._caption = caption
        self._hovered = False
        self._pm: QPixmap | None = None
        mp = CARDS_DIR / "mascot_mage.png"
        if mp.is_file():
            raw = QPixmap(str(mp))
            if not raw.isNull():
                self._pm = raw
        self.setCursor(Qt.PointingHandCursor)
        self.setFixedSize(78, 88)
        self.setToolTip("快速进入可视化时装试衣间")

    def enterEvent(self, event):
        self._hovered = True
        self.update()
        super().enterEvent(event)

    def leaveEvent(self, event):
        self._hovered = False
        self.update()
        super().leaveEvent(event)

    def paintEvent(self, event):
        w, h = self.width(), self.height()
        p = QPainter(self)
        try:
            p.setRenderHint(QPainter.Antialiasing, True)
            p.setRenderHint(QPainter.SmoothPixmapTransform, True)
            cx, cy, rr = w * 0.5, 34.0, 29.0
            p.setPen(QPen(QColor(255, 86, 76, 235) if self._hovered else QColor(255, 255, 255, 240), 2.6))
            p.setBrush(QColor(20, 22, 28, 235))
            p.drawEllipse(QPointF(cx, cy), rr, rr)
            if self._pm is not None:
                clip = QPainterPath()
                clip.addEllipse(QPointF(cx, cy), rr - 1.5, rr - 1.5)
                p.save()
                p.setClipPath(clip)
                sc = self._pm.scaled(int(rr * 2), int(rr * 2), Qt.KeepAspectRatioByExpanding, Qt.SmoothTransformation)
                p.drawPixmap(int(cx - rr), int(cy - rr), sc)
                p.restore()
            tag = QRectF(4, 58, w - 8, 22)
            p.setPen(QPen(QColor(255, 255, 255, 225), 1.2))
            p.setBrush(QColor(14, 16, 22, 232))
            p.drawRoundedRect(tag, 7, 7)
            f = QFont(self.font())
            f.setPointSize(8)
            f.setBold(True)
            p.setFont(f)
            p.setPen(QColor("#ffffff"))
            p.drawText(tag, Qt.AlignCenter, self._caption)
        finally:
            p.end()


class LauncherTitleBar(QFrame):
    """46px custom frameless draggable command bar with live 4-edition architecture switcher."""

    editionSelected = Signal(str)

    def __init__(self, parent_window, edition_combo: QComboBox, wallpaper_combo: QComboBox, anim_bg_chk: QCheckBox):
        super().__init__(parent_window)
        self.setObjectName("TitleBar")
        self._win = parent_window
        self._drag_pos = None
        self.setFixedHeight(46)

        lay = QHBoxLayout(self)
        lay.setContentsMargins(14, 0, 10, 0)
        lay.setSpacing(8)

        # Left: compact emblem + brand title + era pill
        self.icon_lbl = QLabel()
        self.icon_lbl.setPixmap(ui_icons.render_pixmap("brand_emblem", 24, active=True))
        self.icon_lbl.setStyleSheet("border:none;background:transparent;")
        lay.addWidget(self.icon_lbl)

        self.title_lbl = QLabel("智慧的引导")
        self.title_lbl.setStyleSheet("font-size:14px;font-weight:bold;color:#ffe285;border:none;background:transparent;")
        lay.addWidget(self.title_lbl)

        self.era_pill = QLabel("MYTHIC 100")
        self.era_pill.setStyleSheet(
            "font-size:10px;font-weight:bold;color:#f4d482;letter-spacing:0.8px;"
            "background:rgba(255,214,106,0.12);border:1px solid rgba(255,214,106,0.42);"
            "border-radius:8px;padding:2px 7px;"
        )
        lay.addWidget(self.era_pill)

        lay.addStretch(1)

        # Center: 4 live launcher architecture switcher pills
        pill_box = QFrame()
        pill_box.setStyleSheet(
            "QFrame{background:rgba(0,0,0,0.28);border:1px solid rgba(255,255,255,0.10);border-radius:13px;}"
        )
        pl = QHBoxLayout(pill_box)
        pl.setContentsMargins(3, 3, 3, 3)
        pl.setSpacing(3)
        self.edition_pills: dict[str, QPushButton] = {}
        ordered_keys = ["official_cinematic", "seria_gate", "anton_raid", "wisdom_mythic", "celestial_rift"]
        for ek in ordered_keys:
            ed = launcher_editions.get_edition(ek)
            pb = QPushButton(ed["short_label"])
            pb.setObjectName("EditionPill")
            pb.setCursor(Qt.PointingHandCursor)
            pb.setToolTip(f"{ed['label']} — 切换完整窗口布局、按钮造型、配色与动态背景")
            pb.setProperty("active", ek == "official_cinematic")
            pb.clicked.connect(lambda checked=False, k=ek: self.editionSelected.emit(k))
            pl.addWidget(pb)
            self.edition_pills[ek] = pb
        lay.addWidget(pill_box)

        lay.addStretch(1)

        self.acc_pill = QLabel("")
        self.acc_pill.setStyleSheet(
            "font-size:11px;font-weight:bold;color:#ffffff;"
            "background:rgba(16,18,24,0.52);border:1px solid rgba(255,255,255,0.24);"
            "border-radius:10px;padding:2px 9px;"
        )
        self.acc_pill.setVisible(False)
        lay.addWidget(self.acc_pill)

        # Right: gateway indicator pill + dynamic toggle + wallpaper popover + window buttons
        self.gw_pill = QLabel("● 离线")
        self.gw_pill.setStyleSheet(
            "font-size:11px;font-weight:bold;color:#fca5a5;"
            "background:rgba(127,29,29,0.42);border:1px solid rgba(248,113,113,0.42);"
            "border-radius:9px;padding:2px 8px;"
        )
        lay.addWidget(self.gw_pill)

        anim_bg_chk.setStyleSheet("color:#e2d8c5;font-size:11px;font-weight:bold;border:none;background:transparent;")
        lay.addWidget(anim_bg_chk)

        # Theme & Wallpaper popover menu (houses real edition_combo & wallpaper_combo!)
        self.settings_btn = QPushButton("画卷 ▼")
        self.settings_btn.setObjectName("EditionPill")
        self.settings_btn.setCursor(Qt.PointingHandCursor)
        self.settings_btn.setToolTip("打开外观版本与场景壁纸设置")
        self._menu = QMenu(self.settings_btn)
        holder = QWidget()
        hl = QVBoxLayout(holder)
        hl.setContentsMargins(10, 10, 10, 10)
        hl.setSpacing(6)
        lbl1 = QLabel("重构版本皮肤")
        lbl1.setStyleSheet("font-size:11px;font-weight:bold;color:#ffe285;border:none;")
        lbl2 = QLabel("背景原画源（Banana3 / 官方 NPK）")
        lbl2.setStyleSheet("font-size:11px;font-weight:bold;color:#cbd5e1;border:none;")
        edition_combo.setMinimumWidth(196)
        wallpaper_combo.setMinimumWidth(196)
        hl.addWidget(lbl1)
        hl.addWidget(edition_combo)
        hl.addWidget(lbl2)
        hl.addWidget(wallpaper_combo)
        wa = QWidgetAction(self._menu)
        wa.setDefaultWidget(holder)
        self._menu.addAction(wa)
        self.settings_btn.clicked.connect(self._show_settings_menu)
        lay.addWidget(self.settings_btn)

        # Window control buttons (minimize, maximize/restore, close)
        self.min_btn = QPushButton("─")
        self.min_btn.setObjectName("WinCtrlBtn")
        self.min_btn.setFixedSize(28, 26)
        self.min_btn.setCursor(Qt.PointingHandCursor)
        self.min_btn.setToolTip("最小化")
        self.min_btn.clicked.connect(self._win.showMinimized)

        self.max_btn = QPushButton("□")
        self.max_btn.setObjectName("WinCtrlBtn")
        self.max_btn.setFixedSize(28, 26)
        self.max_btn.setCursor(Qt.PointingHandCursor)
        self.max_btn.setToolTip("最大化 / 还原")
        self.max_btn.clicked.connect(self._toggle_maximize)

        self.close_btn = QPushButton("×")
        self.close_btn.setObjectName("WinCloseBtn")
        self.close_btn.setFixedSize(30, 26)
        self.close_btn.setCursor(Qt.PointingHandCursor)
        self.close_btn.setToolTip("关闭登录器")
        self.close_btn.clicked.connect(self._win.close)

        lay.addWidget(self.min_btn)
        lay.addWidget(self.max_btn)
        lay.addWidget(self.close_btn)

    def _show_settings_menu(self):
        pos = self.settings_btn.mapToGlobal(self.settings_btn.rect().bottomRight())
        pos.setX(pos.x() - 220)
        self._menu.exec(pos)

    def _toggle_maximize(self):
        if self._win.isMaximized():
            self._win.showNormal()
            self.max_btn.setText("□")
        else:
            self._win.showMaximized()
            self.max_btn.setText("❐")

    def set_edition(self, key: str):
        ed = launcher_editions.get_edition(key)
        ek = ed["key"]
        pal = ed["palette"]
        self.title_lbl.setText(ed["brand_title"])
        self.title_lbl.setStyleSheet(
            f"font-size:14px;font-weight:bold;color:{pal['accent_hex']};border:none;background:transparent;"
        )
        self.era_pill.setText(ed["era_pill"])
        self.era_pill.setStyleSheet(
            f"font-size:10px;font-weight:bold;color:{pal['eyebrow_hex']};letter-spacing:0.8px;"
            f"background:rgba(255,255,255,0.06);border:1px solid {ed['panel_border']};"
            f"border-radius:8px;padding:2px 7px;"
        )
        for pk, btn in self.edition_pills.items():
            btn.setProperty("active", pk == ek)
            btn.style().unpolish(btn)
            btn.style().polish(btn)

    def set_transparent_overlay(self, enabled: bool):
        self.setProperty("transparent", bool(enabled))
        self.icon_lbl.setVisible(not enabled)
        self.title_lbl.setVisible(not enabled)
        self.era_pill.setVisible(not enabled)
        if enabled:
            self.settings_btn.setStyleSheet(
                "QPushButton{background:rgba(14,18,28,0.62);color:#ffffff;"
                "border:1px solid rgba(255,255,255,0.28);border-radius:11px;padding:4px 11px;font-size:11px;font-weight:bold;}"
                "QPushButton:hover{background:rgba(28,34,48,0.82);border-color:#ffffff;}"
            )
            self.min_btn.setStyleSheet("QPushButton{background:rgba(14,18,28,0.34);color:#ffffff;border:none;border-radius:6px;font-weight:bold;}QPushButton:hover{background:rgba(255,255,255,0.22);}")
            self.max_btn.setStyleSheet("QPushButton{background:rgba(14,18,28,0.34);color:#ffffff;border:none;border-radius:6px;font-weight:bold;}QPushButton:hover{background:rgba(255,255,255,0.22);}")
            self.close_btn.setStyleSheet("QPushButton{background:rgba(14,18,28,0.34);color:#ffffff;border:none;border-radius:6px;font-weight:bold;}QPushButton:hover{background:rgba(220,38,38,0.90);}")
        else:
            self.settings_btn.setStyleSheet("")
            self.min_btn.setStyleSheet("")
            self.max_btn.setStyleSheet("")
            self.close_btn.setStyleSheet("")
        self.style().unpolish(self)
        self.style().polish(self)

    def set_account_badge(self, name: str | None):
        if name:
            self.acc_pill.setText(f"● {name}")
            self.acc_pill.setVisible(True)
        else:
            self.acc_pill.setText("")
            self.acc_pill.setVisible(False)

    def set_gateway_online(self, online: bool, detail: str = ""):
        if online:
            self.gw_pill.setText("● 网关在线")
            self.gw_pill.setToolTip(detail or "本地 100 级网关运行中")
            self.gw_pill.setStyleSheet(
                "font-size:11px;font-weight:bold;color:#86efac;"
                "background:rgba(20,83,45,0.48);border:1px solid rgba(74,222,128,0.52);"
                "border-radius:9px;padding:2px 8px;"
            )
        else:
            self.gw_pill.setText("● 离线")
            self.gw_pill.setToolTip("本地 100 级网关未启动")
            self.gw_pill.setStyleSheet(
                "font-size:11px;font-weight:bold;color:#fca5a5;"
                "background:rgba(127,29,29,0.42);border:1px solid rgba(248,113,113,0.42);"
                "border-radius:9px;padding:2px 8px;"
            )

    def mousePressEvent(self, event):
        if event.button() == Qt.LeftButton and not self._win.isMaximized():
            child = self.childAt(event.position().toPoint())
            if child is None or isinstance(child, QLabel):
                self._drag_pos = event.globalPosition().toPoint() - self._win.frameGeometry().topLeft()
                event.accept()
                return
        super().mousePressEvent(event)

    def mouseMoveEvent(self, event):
        if self._drag_pos is not None and event.buttons() & Qt.LeftButton:
            self._win.move(event.globalPosition().toPoint() - self._drag_pos)
            event.accept()
            return
        super().mouseMoveEvent(event)

    def mouseReleaseEvent(self, event):
        self._drag_pos = None
        super().mouseReleaseEvent(event)

    def mouseDoubleClickEvent(self, event):
        if event.button() == Qt.LeftButton:
            child = self.childAt(event.position().toPoint())
            if child is None or isinstance(child, QLabel):
                self._toggle_maximize()
                event.accept()
                return
        super().mouseDoubleClickEvent(event)


def hit_test_edges(rect: QRect, pos, margin: int = 6) -> Qt.Edges:
    """Return Qt.Edges bitmask when pos is within margin px of window edge."""
    edges = Qt.Edges()
    x, y = pos.x(), pos.y()
    if x <= margin:
        edges |= Qt.LeftEdge
    elif x >= rect.width() - margin:
        edges |= Qt.RightEdge
    if y <= margin:
        edges |= Qt.TopEdge
    elif y >= rect.height() - margin:
        edges |= Qt.BottomEdge
    return edges
