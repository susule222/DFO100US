"""Multi-edition DNF historical launcher themes powered by Nano Banana (banana3) artwork."""
from __future__ import annotations

from functools import lru_cache
from pathlib import Path
from PIL import Image

EDITIONS_DIR = Path(__file__).resolve().parent / "assets" / "editions"

# Four curated redesign editions inspired by iconic DNF launcher eras
EDITIONS: list[dict] = [
    {
        "key": "official_cinematic",
        "label": "V5 · 官方全屏 沉浸版",
        "short_label": "官方全屏",
        "era_badge": "DNF · OFFICIAL",
        "era_pill": "OFFICIAL",
        "layout_mode": "official_fullbleed",
        "play_btn_style": "official_capsule",
        "clear_backdrop": True,
        "brand_title": "地下城与勇士",
        "brand_sub": "智慧的引导 · 全屏沉浸",
        "hero_eyebrow": "DUNGEON & FIGHTER  ·  LEVEL 100  ·  GUIDE OF WISDOM",
        "hero_title": "地下城与勇士 · 智慧的引导",
        "hero_sub": "◆ 100级神话纪元 · 本地离线直连 · 实时热重载 ◆",
        "art_file": "official_cinematic.jpg",
        "fx_mode": "snowfall_prism",
        "palette": {
            "base_a": (14, 22, 34),
            "base_mid": (22, 36, 56),
            "base_b": (12, 18, 28),
            "vig_top": (12, 20, 34, 48),
            "vig_mid": (14, 22, 36, 12),
            "vig_bot": (8, 12, 20, 56),
            "aurora_a": (118, 212, 255),
            "aurora_b": (176, 132, 255),
            "particle": (244, 250, 255),
            "beam": (216, 240, 255),
            "frame_a": (255, 255, 255, 165),
            "frame_b": (120, 204, 255, 120),
            "scrim_rgb": (16, 18, 24),
            "accent_hex": "#ffffff",
            "accent_bright_hex": "#ffffff",
            "title_hex": "#ffffff",
            "eyebrow_hex": "#dff2ff",
            "sub_hex": "#eef6ff",
            "conn_bg": "rgba(18,20,26,0.86)",
            "conn_border": "rgba(255,255,255,0.16)",
            "top_line_edge": (255, 255, 255, 18),
            "top_line_mid": (224, 244, 255, 180),
            "titlebar_bg": "rgba(12, 18, 28, 0.0)",
            "outer_bezel_a": (220, 236, 255, 120),
            "outer_bezel_b": (255, 92, 82, 125),
        },
        "emblem_qss": "QFrame{background:transparent;border:none;}",
        "radius": 14,
        "banner_radius": 16,
        "btn_radius": 8,
        "panel_top": "rgba(22, 25, 34, 0.84)",
        "panel_mid": "rgba(16, 18, 25, 0.86)",
        "panel_bot": "rgba(12, 14, 20, 0.90)",
        "panel_border": "rgba(255, 255, 255, 0.16)",
        "panel_hover_border": "rgba(255, 108, 96, 0.68)",
        "sidebar_a": "rgba(22, 24, 30, 0.88)",
        "sidebar_b": "rgba(16, 18, 24, 0.92)",
        "sidebar_line": "rgba(255, 255, 255, 0.10)",
        "nav_active_a": "rgba(255, 69, 58, 0.96)",
        "nav_active_b": "rgba(255, 69, 58, 0.22)",
        "nav_active_c": "rgba(18, 20, 26, 0.92)",
        "nav_active_d": "rgba(18, 20, 26, 0.88)",
        "nav_active_border": "rgba(255, 82, 72, 0.92)",
        "gold_a": "#ffe08a",
        "gold_b": "#f59e0b",
        "gold_c": "#b45309",
        "gold_border": "#fff0b8",
        "gold_fg": "#1a1003",
        "hero_btn_a": "#262a34",
        "hero_btn_b": "#14171e",
        "hero_btn_c": "#0c0e13",
        "hero_btn_d": "#08090d",
        "hero_btn_border": "rgba(255,255,255,0.28)",
        "hero_btn_fg": "#ffffff",
        "glow_rgba": (0, 0, 0, 150),
        "dark_btn_a": "rgba(32, 36, 46, 0.84)",
        "dark_btn_b": "rgba(18, 20, 28, 0.88)",
        "dark_btn_border": "rgba(255, 255, 255, 0.22)",
        "input_bg": "rgba(12, 14, 20, 0.78)",
        "input_border": "rgba(255, 255, 255, 0.18)",
        "input_focus": "#ff5248",
        "chk_a": "#ff6a5f",
        "chk_b": "#d93228",
        "tab_sel_a": "rgba(255, 82, 72, 0.34)",
        "tab_sel_b": "rgba(42, 46, 58, 0.42)",
        "tab_sel_c": "rgba(16, 18, 24, 0.90)",
        "status_bg_mid": "rgba(16, 19, 26, 0.90)",
    },
    {
        "key": "wisdom_mythic",
        "label": "V3 · 100神话 星盘",
        "short_label": "100神话",
        "era_badge": "DNF · LEVEL 100",
        "era_pill": "MYTHIC 100",
        "layout_mode": "side_ornate",
        "play_btn_style": "mythic",
        "brand_title": "智慧的引导",
        "brand_sub": "神话纪元 · 阿拉德终端",
        "hero_eyebrow": "DUNGEON & FIGHTER  ·  LEVEL 100  ·  GUIDE OF WISDOM",
        "hero_title": "地下城与勇士 · 智慧的引导",
        "hero_sub": "100级神话纪元 · 先创建账号生成数据库 · 登录后直通选频道游玩",
        "art_file": "wisdom_mythic.jpg",
        "fx_mode": "mythic",
        "palette": {
            "base_a": (8, 7, 16),
            "base_mid": (15, 11, 28),
            "base_b": (9, 7, 17),
            "vig_top": (9, 8, 18, 112),
            "vig_mid": (12, 10, 24, 76),
            "vig_bot": (7, 6, 15, 176),
            "aurora_a": (255, 206, 92),
            "aurora_b": (146, 86, 255),
            "particle": (255, 232, 152),
            "beam": (255, 222, 130),
            "frame_a": (255, 232, 148, 225),
            "frame_b": (146, 86, 255, 145),
            "scrim_rgb": (10, 8, 19),
            "accent_hex": "#ffe285",
            "accent_bright_hex": "#fff1b8",
            "title_hex": "#ffe793",
            "eyebrow_hex": "#f0cb6e",
            "sub_hex": "#dfd4be",
            "conn_bg": "rgba(12,10,20,0.78)",
            "conn_border": "rgba(235,192,86,0.42)",
            "top_line_edge": (212, 175, 55, 32),
            "top_line_mid": (255, 245, 198, 225),
            "titlebar_bg": "rgba(10, 8, 18, 0.88)",
            "outer_bezel_a": (255, 224, 128, 210),
            "outer_bezel_b": (146, 86, 255, 145),
        },
        "emblem_qss": (
            "QFrame{background:qlineargradient(x1:0,y1:0,x2:1,y2:1,"
            "stop:0 rgba(248,200,78,0.28), stop:0.55 rgba(152,38,62,0.18), stop:1 rgba(76,42,130,0.24));"
            "border:1px solid rgba(255,214,106,0.60);border-radius:12px;}"
        ),
        "radius": 13,
        "banner_radius": 15,
        "btn_radius": 9,
        "panel_top": "rgba(26, 20, 44, 0.72)",
        "panel_mid": "rgba(16, 13, 28, 0.74)",
        "panel_bot": "rgba(11, 9, 20, 0.80)",
        "panel_border": "rgba(235, 195, 92, 0.38)",
        "panel_hover_border": "rgba(255, 220, 112, 0.64)",
        "sidebar_a": "rgba(12, 10, 22, 0.84)",
        "sidebar_b": "rgba(8, 7, 15, 0.88)",
        "sidebar_line": "rgba(238, 196, 92, 0.38)",
        "nav_active_a": "rgba(255, 222, 86, 0.96)",
        "nav_active_b": "rgba(242, 194, 72, 0.34)",
        "nav_active_c": "rgba(168, 52, 72, 0.24)",
        "nav_active_d": "rgba(38, 22, 58, 0.32)",
        "nav_active_border": "rgba(255, 214, 106, 0.88)",
        "gold_a": "#fff0a8",
        "gold_b": "#f4c13e",
        "gold_c": "#b97d14",
        "gold_border": "#fff3bd",
        "gold_fg": "#181004",
        "hero_btn_a": "#fff5bc",
        "hero_btn_b": "#ffd859",
        "hero_btn_c": "#e69d1e",
        "hero_btn_d": "#b4700c",
        "hero_btn_border": "#fff9d8",
        "hero_btn_fg": "#191003",
        "glow_rgba": (255, 205, 64, 145),
        "dark_btn_a": "rgba(36, 29, 54, 0.78)",
        "dark_btn_b": "rgba(18, 15, 30, 0.84)",
        "dark_btn_border": "rgba(230, 190, 88, 0.44)",
        "input_bg": "rgba(12, 10, 22, 0.78)",
        "input_border": "rgba(226, 186, 86, 0.38)",
        "input_focus": "#ffdc5e",
        "chk_a": "#ffe580",
        "chk_b": "#d4941a",
        "tab_sel_a": "rgba(248, 200, 80, 0.38)",
        "tab_sel_b": "rgba(120, 44, 86, 0.28)",
        "tab_sel_c": "rgba(34, 24, 52, 0.88)",
        "status_bg_mid": "rgba(18, 14, 32, 0.90)",
    },
    {
        "key": "seria_gate",
        "label": "V1 · 60经典 赛丽亚",
        "short_label": "60经典",
        "era_badge": "DNF · CLASSIC 60",
        "era_pill": "CLASSIC 60",
        "layout_mode": "side_ornate",
        "play_btn_style": "bronze_oct",
        "brand_title": "赛丽亚之门",
        "brand_sub": "格兰之森 · 经典铁艺终端",
        "hero_eyebrow": "DUNGEON & FIGHTER  ·  CLASSIC ERA  ·  SERIA'S GATE",
        "hero_title": "地下城与勇士 · 欢迎来到阿拉德",
        "hero_sub": "致敬 60 经典古木大门与重铁浮雕 · 萤火虫微光伴你重启冒险",
        "art_file": "seria_gate.jpg",
        "fx_mode": "fireflies",
        "palette": {
            "base_a": (7, 13, 10),
            "base_mid": (12, 20, 15),
            "base_b": (8, 12, 9),
            "vig_top": (8, 14, 10, 108),
            "vig_mid": (10, 16, 12, 74),
            "vig_bot": (6, 10, 8, 178),
            "aurora_a": (102, 224, 162),
            "aurora_b": (222, 182, 96),
            "particle": (176, 255, 198),
            "beam": (152, 232, 178),
            "frame_a": (214, 174, 96, 230),
            "frame_b": (88, 188, 136, 165),
            "scrim_rgb": (9, 14, 11),
            "accent_hex": "#e8c87a",
            "accent_bright_hex": "#d9ffe6",
            "title_hex": "#f2d68d",
            "eyebrow_hex": "#8ce0b3",
            "sub_hex": "#d2dfd3",
            "conn_bg": "rgba(10,16,13,0.82)",
            "conn_border": "rgba(196,158,84,0.48)",
            "top_line_edge": (132, 178, 112, 34),
            "top_line_mid": (212, 255, 218, 220),
            "titlebar_bg": "rgba(9, 14, 11, 0.90)",
            "outer_bezel_a": (214, 174, 96, 220),
            "outer_bezel_b": (88, 188, 136, 160),
        },
        "emblem_qss": (
            "QFrame{background:qlineargradient(x1:0,y1:0,x2:1,y2:1,"
            "stop:0 rgba(78,158,112,0.28), stop:0.55 rgba(128,96,42,0.24), stop:1 rgba(28,36,26,0.34));"
            "border:1px solid rgba(214,174,96,0.65);border-radius:8px;}"
        ),
        "radius": 8,
        "banner_radius": 8,
        "btn_radius": 6,
        "panel_top": "rgba(22, 30, 24, 0.78)",
        "panel_mid": "rgba(14, 20, 16, 0.80)",
        "panel_bot": "rgba(9, 14, 11, 0.86)",
        "panel_border": "rgba(198, 158, 86, 0.46)",
        "panel_hover_border": "rgba(116, 224, 164, 0.72)",
        "sidebar_a": "rgba(11, 16, 13, 0.88)",
        "sidebar_b": "rgba(8, 11, 9, 0.92)",
        "sidebar_line": "rgba(198, 158, 86, 0.48)",
        "nav_active_a": "rgba(114, 232, 168, 0.95)",
        "nav_active_b": "rgba(198, 156, 72, 0.34)",
        "nav_active_c": "rgba(56, 128, 86, 0.26)",
        "nav_active_d": "rgba(18, 26, 20, 0.34)",
        "nav_active_border": "rgba(224, 186, 102, 0.90)",
        "gold_a": "#f5de9a",
        "gold_b": "#c99838",
        "gold_c": "#7f5818",
        "gold_border": "#f8e8b8",
        "gold_fg": "#1a1204",
        "hero_btn_a": "#f8e5a6",
        "hero_btn_b": "#d4a442",
        "hero_btn_c": "#a6741e",
        "hero_btn_d": "#6d480d",
        "hero_btn_border": "#f9edc6",
        "hero_btn_fg": "#1a1103",
        "glow_rgba": (108, 224, 156, 135),
        "dark_btn_a": "rgba(32, 42, 34, 0.84)",
        "dark_btn_b": "rgba(16, 22, 18, 0.88)",
        "dark_btn_border": "rgba(198, 158, 86, 0.50)",
        "input_bg": "rgba(10, 16, 12, 0.82)",
        "input_border": "rgba(184, 150, 82, 0.44)",
        "input_focus": "#7be3a8",
        "chk_a": "#9ee8bd",
        "chk_b": "#c99838",
        "tab_sel_a": "rgba(88, 178, 126, 0.34)",
        "tab_sel_b": "rgba(168, 128, 52, 0.26)",
        "tab_sel_c": "rgba(18, 28, 21, 0.90)",
        "status_bg_mid": "rgba(14, 22, 17, 0.92)",
    },
    {
        "key": "anton_raid",
        "label": "V2 · 85重工 炽焰",
        "short_label": "85炽焰",
        "era_badge": "DNF · RAID 85",
        "era_pill": "RAID 85",
        "layout_mode": "icon_rail",
        "play_btn_style": "molten_chamfer",
        "brand_title": "使徒炽焰",
        "brand_sub": "创新世纪 · 熔岩重工终端",
        "hero_eyebrow": "DUNGEON & FIGHTER  ·  INNOVATION ERA  ·  APOSTLE RAID",
        "hero_title": "地下城与勇士 · 使徒降临",
        "hero_sub": "重钢黑曜石装甲与熔岩余烬 · 热血团本时代一键集结出击",
        "art_file": "anton_raid.jpg",
        "fx_mode": "embers",
        "palette": {
            "base_a": (15, 7, 7),
            "base_mid": (26, 10, 10),
            "base_b": (14, 6, 7),
            "vig_top": (18, 7, 7, 106),
            "vig_mid": (22, 9, 9, 72),
            "vig_bot": (12, 5, 6, 180),
            "aurora_a": (255, 118, 48),
            "aurora_b": (226, 46, 56),
            "particle": (255, 194, 102),
            "beam": (255, 132, 68),
            "frame_a": (255, 188, 92, 232),
            "frame_b": (228, 58, 52, 175),
            "scrim_rgb": (17, 8, 8),
            "accent_hex": "#ffb86c",
            "accent_bright_hex": "#ffe4be",
            "title_hex": "#ffc97d",
            "eyebrow_hex": "#ff875c",
            "sub_hex": "#e4cdc6",
            "conn_bg": "rgba(18,9,10,0.82)",
            "conn_border": "rgba(242,126,64,0.48)",
            "top_line_edge": (200, 62, 42, 38),
            "top_line_mid": (255, 224, 146, 235),
            "titlebar_bg": "rgba(16, 8, 9, 0.90)",
            "outer_bezel_a": (255, 168, 72, 225),
            "outer_bezel_b": (226, 52, 48, 175),
        },
        "emblem_qss": (
            "QFrame{background:qlineargradient(x1:0,y1:0,x2:1,y2:1,"
            "stop:0 rgba(255,112,42,0.30), stop:0.55 rgba(188,32,44,0.28), stop:1 rgba(48,16,18,0.34));"
            "border:1px solid rgba(255,168,78,0.68);border-radius:10px;}"
        ),
        "radius": 10,
        "banner_radius": 11,
        "btn_radius": 7,
        "panel_top": "rgba(38, 18, 18, 0.74)",
        "panel_mid": "rgba(24, 12, 13, 0.78)",
        "panel_bot": "rgba(14, 8, 9, 0.85)",
        "panel_border": "rgba(242, 128, 66, 0.42)",
        "panel_hover_border": "rgba(255, 192, 92, 0.74)",
        "sidebar_a": "rgba(18, 9, 10, 0.87)",
        "sidebar_b": "rgba(11, 6, 7, 0.91)",
        "sidebar_line": "rgba(242, 118, 58, 0.44)",
        "nav_active_a": "rgba(255, 124, 52, 0.96)",
        "nav_active_b": "rgba(242, 102, 48, 0.34)",
        "nav_active_c": "rgba(196, 36, 48, 0.28)",
        "nav_active_d": "rgba(36, 14, 16, 0.34)",
        "nav_active_border": "rgba(255, 178, 86, 0.90)",
        "gold_a": "#ffd48a",
        "gold_b": "#f28c28",
        "gold_c": "#b33a18",
        "gold_border": "#ffe5ba",
        "gold_fg": "#1e0903",
        "hero_btn_a": "#ffe09a",
        "hero_btn_b": "#ff9e36",
        "hero_btn_c": "#e0521e",
        "hero_btn_d": "#962214",
        "hero_btn_border": "#ffecd0",
        "hero_btn_fg": "#1e0703",
        "glow_rgba": (255, 104, 42, 165),
        "dark_btn_a": "rgba(48, 22, 22, 0.82)",
        "dark_btn_b": "rgba(24, 12, 13, 0.86)",
        "dark_btn_border": "rgba(242, 128, 66, 0.48)",
        "input_bg": "rgba(16, 8, 9, 0.82)",
        "input_border": "rgba(235, 124, 64, 0.40)",
        "input_focus": "#ff9c42",
        "chk_a": "#ffc266",
        "chk_b": "#d94e1f",
        "tab_sel_a": "rgba(255, 124, 48, 0.38)",
        "tab_sel_b": "rgba(176, 34, 44, 0.30)",
        "tab_sel_c": "rgba(36, 15, 16, 0.90)",
        "status_bg_mid": "rgba(26, 12, 13, 0.92)",
    },
    {
        "key": "celestial_rift",
        "label": "V4 · 极光 次元航路",
        "short_label": "次元极光",
        "era_badge": "DNF · NEXT GEN",
        "era_pill": "NEXT-GEN",
        "layout_mode": "top_ribbon",
        "play_btn_style": "aurora_pill",
        "brand_title": "次元航路",
        "brand_sub": "无界星穹 · 极光琉璃终端",
        "hero_eyebrow": "DUNGEON & FIGHTER  ·  CELESTIAL RIFT  ·  AURORA EDITION",
        "hero_title": "地下城与勇士 · 次元航路",
        "hero_sub": "深海蓝紫磨砂琉璃与流光极光幕布 · 现代次世代启动体验",
        "art_file": "celestial_rift.jpg",
        "fx_mode": "aurora_rift",
        "palette": {
            "base_a": (6, 9, 20),
            "base_mid": (11, 16, 38),
            "base_b": (8, 8, 24),
            "vig_top": (6, 10, 24, 104),
            "vig_mid": (9, 14, 32, 68),
            "vig_bot": (5, 7, 18, 174),
            "aurora_a": (78, 218, 255),
            "aurora_b": (162, 98, 255),
            "particle": (198, 242, 255),
            "beam": (118, 224, 255),
            "frame_a": (118, 232, 255, 225),
            "frame_b": (168, 108, 255, 175),
            "scrim_rgb": (7, 11, 24),
            "accent_hex": "#8ae8ff",
            "accent_bright_hex": "#e4faff",
            "title_hex": "#b6f0ff",
            "eyebrow_hex": "#7ad8ff",
            "sub_hex": "#cdd9ee",
            "conn_bg": "rgba(8,13,28,0.76)",
            "conn_border": "rgba(104,210,255,0.42)",
            "top_line_edge": (76, 168, 255, 36),
            "top_line_mid": (212, 248, 255, 235),
            "titlebar_bg": "rgba(7, 11, 24, 0.84)",
            "outer_bezel_a": (96, 226, 255, 210),
            "outer_bezel_b": (168, 108, 255, 175),
        },
        "emblem_qss": (
            "QFrame{background:qlineargradient(x1:0,y1:0,x2:1,y2:1,"
            "stop:0 rgba(72,208,255,0.26), stop:0.55 rgba(124,86,255,0.24), stop:1 rgba(24,36,78,0.30));"
            "border:1px solid rgba(118,224,255,0.62);border-radius:14px;}"
        ),
        "radius": 14,
        "banner_radius": 16,
        "btn_radius": 10,
        "panel_top": "rgba(18, 26, 54, 0.66)",
        "panel_mid": "rgba(11, 16, 36, 0.70)",
        "panel_bot": "rgba(8, 11, 26, 0.78)",
        "panel_border": "rgba(108, 212, 255, 0.38)",
        "panel_hover_border": "rgba(154, 234, 255, 0.72)",
        "sidebar_a": "rgba(8, 13, 28, 0.82)",
        "sidebar_b": "rgba(6, 9, 20, 0.86)",
        "sidebar_line": "rgba(104, 210, 255, 0.38)",
        "nav_active_a": "rgba(92, 224, 255, 0.96)",
        "nav_active_b": "rgba(86, 204, 255, 0.30)",
        "nav_active_c": "rgba(148, 92, 255, 0.28)",
        "nav_active_d": "rgba(18, 24, 54, 0.32)",
        "nav_active_border": "rgba(132, 232, 255, 0.88)",
        "gold_a": "#c8f6ff",
        "gold_b": "#58c8f5",
        "gold_c": "#4f62d8",
        "gold_border": "#e8fbff",
        "gold_fg": "#071424",
        "hero_btn_a": "#e0faff",
        "hero_btn_b": "#6ad8ff",
        "hero_btn_c": "#5f86f5",
        "hero_btn_d": "#6e42d4",
        "hero_btn_border": "#f0fcff",
        "hero_btn_fg": "#081226",
        "glow_rgba": (86, 218, 255, 165),
        "dark_btn_a": "rgba(22, 34, 66, 0.76)",
        "dark_btn_b": "rgba(12, 18, 38, 0.82)",
        "dark_btn_border": "rgba(108, 212, 255, 0.44)",
        "input_bg": "rgba(8, 13, 28, 0.78)",
        "input_border": "rgba(104, 206, 255, 0.38)",
        "input_focus": "#78e2ff",
        "chk_a": "#90ecff",
        "chk_b": "#5e7ef2",
        "tab_sel_a": "rgba(76, 206, 255, 0.34)",
        "tab_sel_b": "rgba(138, 86, 242, 0.28)",
        "tab_sel_c": "rgba(16, 24, 52, 0.88)",
        "status_bg_mid": "rgba(12, 18, 42, 0.90)",
    },
]

EDITION_MAP = {ed["key"]: ed for ed in EDITIONS}


def get_edition(key: str | None) -> dict:
    return EDITION_MAP.get(key or "", EDITIONS[0])


def edition_art_path(key: str | None) -> Path:
    ed = get_edition(key)
    return EDITIONS_DIR / ed["art_file"]


@lru_cache(maxsize=8)
def _load_image_cached(path_str: str, mtime_ns: int, size: int) -> Image.Image:
    with Image.open(path_str) as im:
        return im.convert("RGBA").copy()


def load_edition_backdrop(key: str | None) -> Image.Image | None:
    """Load the Banana3 high-res scenic backdrop for the given edition, or None if missing."""
    p = edition_art_path(key)
    if not p.is_file():
        return None
    try:
        st = p.stat()
        return _load_image_cached(str(p), st.st_mtime_ns, st.st_size)
    except OSError:
        return None


def build_stylesheet(edition_key: str | None = "wisdom_mythic") -> str:
    """Build complete high-contrast frosted-glass Qt stylesheet for the active launcher edition."""
    e = get_edition(edition_key)
    p = e["palette"]
    r = e["radius"]
    br = e["banner_radius"]
    btr = e["btn_radius"]
    return f"""
QMainWindow {{
    background-color: rgb({p['base_a'][0]}, {p['base_a'][1]}, {p['base_a'][2]});
    color: #f6f0e4;
    font-family: "Microsoft YaHei UI", "Microsoft YaHei", "Segoe UI", sans-serif;
}}
QWidget#RootWidget {{
    background-color: transparent;
    color: #f6f0e4;
}}
QFrame#PanelCard {{
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 {e['panel_top']}, stop:0.55 {e['panel_mid']}, stop:1 {e['panel_bot']});
    border: 1px solid {e['panel_border']};
    border-radius: {r}px;
}}
QFrame#PanelCard:hover {{
    border: 1px solid {e['panel_hover_border']};
}}
QFrame#HeroBanner {{
    background-color: rgba({p['scrim_rgb'][0]}, {p['scrim_rgb'][1]}, {p['scrim_rgb'][2]}, 0.80);
    border: none;
    border-radius: {br}px;
}}
QFrame#FeatureTile {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 {e['panel_top']}, stop:1 {e['panel_bot']});
    border: 1px solid {e['panel_border']};
    border-radius: {r}px;
}}
QFrame#FeatureTile:hover {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 {e['dark_btn_a']}, stop:1 {e['panel_mid']});
    border: 1px solid {e['panel_hover_border']};
}}
QFrame#Sidebar {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 {e['sidebar_a']}, stop:1 {e['sidebar_b']});
    border: 1px solid {e['sidebar_line']};
    border-radius: {r}px;
}}
QFrame#Sidebar[capsule="true"] {{
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 rgba(28, 31, 38, 0.88), stop:1 rgba(18, 20, 26, 0.92));
    border: 1px solid rgba(255, 255, 255, 0.12);
    border-radius: 18px;
}}
QFrame#TitleBar {{
    background: {p['titlebar_bg']};
    border-bottom: 1px solid {e['sidebar_line']};
}}
QFrame#TitleBar[transparent="true"] {{
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 rgba(10, 16, 28, 0.36), stop:1 rgba(10, 16, 28, 0.0));
    border-bottom: none;
}}
QPushButton#OfficialTabBtn {{
    background: transparent;
    color: rgba(232, 236, 244, 0.65);
    border: none;
    border-bottom: 2px solid transparent;
    padding: 6px 10px;
    font-size: 12px;
    font-weight: bold;
}}
QPushButton#OfficialTabBtn:hover {{
    color: #ffffff;
}}
QPushButton#OfficialTabBtn[active="true"] {{
    color: #ffffff;
    border-bottom: 2px solid #ff453a;
}}
QFrame#TopNavBar {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0,
        stop:0 {e['panel_top']}, stop:0.5 {e['panel_mid']}, stop:1 {e['panel_top']});
    border: 1px solid {e['panel_border']};
    border-radius: {r}px;
}}
QPushButton#EditionPill {{
    background: rgba(255, 255, 255, 0.04);
    color: #b8af9e;
    border: 1px solid rgba(255, 255, 255, 0.10);
    border-radius: 11px;
    padding: 4px 11px;
    font-size: 11px;
    font-weight: bold;
}}
QPushButton#EditionPill:hover {{
    background: {e['nav_active_b']};
    border-color: {e['panel_hover_border']};
    color: {p['accent_bright_hex']};
}}
QPushButton#EditionPill[active="true"] {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0,
        stop:0 {e['nav_active_b']}, stop:1 {e['nav_active_c']});
    border: 1px solid {e['nav_active_border']};
    color: {p['accent_bright_hex']};
}}
QPushButton#WinCtrlBtn {{
    background: transparent;
    color: #d6cbb7;
    border: none;
    border-radius: 6px;
    padding: 0px;
    font-size: 13px;
    font-weight: bold;
}}
QPushButton#WinCtrlBtn:hover {{
    background: rgba(255, 255, 255, 0.12);
    color: #ffffff;
}}
QPushButton#WinCloseBtn {{
    background: transparent;
    color: #d6cbb7;
    border: none;
    border-radius: 6px;
    padding: 0px;
    font-size: 13px;
    font-weight: bold;
}}
QPushButton#WinCloseBtn:hover {{
    background: rgba(220, 38, 38, 0.88);
    color: #ffffff;
}}
QPushButton#TopNavBtn {{
    background: transparent;
    color: #c8bfae;
    border: 1px solid transparent;
    border-radius: 10px;
    padding: 6px 11px;
    font-size: 12px;
    font-weight: bold;
}}
QPushButton#TopNavBtn:hover {{
    background: {e['nav_active_b']};
    border-color: {e['panel_border']};
    color: {p['accent_bright_hex']};
}}
QPushButton#TopNavBtn[active="true"] {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0,
        stop:0 {e['nav_active_b']}, stop:1 {e['nav_active_c']});
    border: 1px solid {e['nav_active_border']};
    color: {p['accent_bright_hex']};
}}
QPushButton#NavBtn {{
    background-color: transparent;
    color: #c9bfac;
    border: 1px solid transparent;
    border-radius: {btr + 1}px;
    padding: 7px 11px;
    text-align: left;
    font-size: 12px;
    font-weight: bold;
}}
QPushButton#NavBtn[rail="true"] {{
    padding: 10px 0px;
    text-align: center;
}}
QPushButton#NavBtn[active="true"][rail="true"] {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0,
        stop:0 {e['nav_active_a']}, stop:0.08 {e['nav_active_a']},
        stop:0.09 {e['nav_active_b']}, stop:1 {e['nav_active_c']});
    border: 1px solid {e['nav_active_border']};
}}
QPushButton#NavBtn[capsule="true"] {{
    padding: 0px;
    border-radius: 19px;
    border: 1px solid transparent;
    background: transparent;
    text-align: center;
}}
QPushButton#NavBtn[capsule="true"]:hover {{
    background: rgba(255, 255, 255, 0.10);
    border: 1px solid rgba(255, 255, 255, 0.22);
}}
QPushButton#NavBtn[active="true"][capsule="true"] {{
    background: rgba(12, 14, 18, 0.94);
    border: 2px solid #ff453a;
}}
QPushButton#NavBtn:hover {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0,
        stop:0 {e['nav_active_b']}, stop:1 transparent);
    border: 1px solid {e['panel_border']};
    color: {p['accent_bright_hex']};
}}
QPushButton#NavBtn[active="true"] {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0,
        stop:0 {e['nav_active_a']}, stop:0.025 {e['nav_active_a']},
        stop:0.028 {e['nav_active_b']}, stop:0.62 {e['nav_active_c']},
        stop:1 {e['nav_active_d']});
    border: 1px solid {e['nav_active_border']};
    color: {p['accent_bright_hex']};
}}
QPushButton#GoldBtn {{
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 {e['gold_a']}, stop:0.40 {e['gold_b']}, stop:1 {e['gold_c']});
    color: {e['gold_fg']};
    border: 1px solid {e['gold_border']};
    border-radius: {btr}px;
    padding: 8px 16px;
    font-size: 13px;
    font-weight: bold;
}}
QPushButton#GoldBtn:hover {{
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 #ffffff, stop:0.35 {e['gold_a']}, stop:1 {e['gold_b']});
    border: 1px solid #ffffff;
}}
QPushButton#GoldBtn:pressed {{
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 {e['gold_b']}, stop:1 {e['gold_c']});
}}
QPushButton#GoldBtn:disabled {{
    background: rgba(58, 52, 46, 0.48);
    color: #8c8276;
    border: 1px solid rgba(180, 165, 140, 0.22);
}}
QPushButton#HeroLaunchBtn {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 {e['hero_btn_a']}, stop:0.30 {e['hero_btn_b']}, stop:0.68 {e['hero_btn_c']}, stop:1 {e['hero_btn_d']});
    color: {e['hero_btn_fg']};
    border: 1px solid {e['hero_btn_border']};
    border-radius: {btr + 1}px;
    padding: 12px 28px;
    font-size: 15px;
    font-weight: bold;
    letter-spacing: 1px;
}}
QPushButton#HeroLaunchBtn:hover {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1,
        stop:0 #ffffff, stop:0.36 {e['hero_btn_a']}, stop:1 {e['hero_btn_b']});
    border: 1px solid #ffffff;
}}
QPushButton#DarkBtn {{
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 {e['dark_btn_a']}, stop:1 {e['dark_btn_b']});
    color: #f4eddf;
    border: 1px solid {e['dark_btn_border']};
    border-radius: {max(5, btr - 1)}px;
    padding: 7px 14px;
    font-size: 12px;
    font-weight: bold;
}}
QPushButton#DarkBtn:hover {{
    background: qlineargradient(x1:0, y1:0, x2:0, y2:1,
        stop:0 {e['nav_active_b']}, stop:1 {e['dark_btn_a']});
    border-color: {p['accent_hex']};
    color: {p['accent_bright_hex']};
}}
QPushButton#DarkBtn:disabled {{
    background: rgba(24, 20, 34, 0.40);
    color: #6d6575;
    border: 1px solid rgba(160, 145, 170, 0.18);
}}
QLineEdit, QComboBox, QSpinBox, QDoubleSpinBox {{
    background-color: {e['input_bg']};
    color: #f6f0e4;
    border: 1px solid {e['input_border']};
    border-radius: {max(4, btr - 2)}px;
    padding: 5px 10px;
    font-size: 12px;
}}
QLineEdit:focus, QComboBox:focus, QSpinBox:focus, QDoubleSpinBox:focus {{
    border: 1px solid {e['input_focus']};
    background-color: {e['panel_mid']};
}}
QComboBox::drop-down {{
    border: none;
    width: 22px;
}}
QCheckBox {{
    spacing: 6px;
}}
QCheckBox::indicator {{
    width: 15px;
    height: 15px;
    border-radius: 4px;
    border: 1px solid {e['dark_btn_border']};
    background: {e['input_bg']};
}}
QCheckBox::indicator:hover {{
    border-color: {p['accent_hex']};
}}
QCheckBox::indicator:checked {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:1, stop:0 {e['chk_a']}, stop:1 {e['chk_b']});
    border-color: {e['gold_border']};
    image: url(atelier:check_dark.png);
}}
QSlider::groove:horizontal {{
    height: 6px;
    background: rgba(255, 255, 255, 0.10);
    border: 1px solid {e['input_border']};
    border-radius: 3px;
}}
QSlider::sub-page:horizontal {{
    background: qlineargradient(x1:0, y1:0, x2:1, y2:0, stop:0 {e['gold_c']}, stop:1 {p['accent_hex']});
    border-radius: 3px;
}}
QSlider::handle:horizontal {{
    background: {p['accent_bright_hex']};
    border: 2px solid {e['gold_c']};
    width: 14px;
    margin: -5px 0;
    border-radius: 8px;
}}
QLabel#TitleLabel {{
    font-size: 21px;
    font-weight: bold;
    color: {p['title_hex']};
}}
QLabel#SubLabel {{
    font-size: 12px;
    color: {p['sub_hex']};
}}
QLabel#EyebrowLabel {{
    font-size: 11px;
    font-weight: bold;
    color: {p['eyebrow_hex']};
    letter-spacing: 2px;
    background: transparent;
    border: none;
}}
QScrollBar:vertical {{
    background: rgba(12, 10, 20, 0.42);
    width: 8px;
    margin: 2px;
    border-radius: 4px;
}}
QScrollBar::handle:vertical {{
    background: {e['panel_border']};
    min-height: 28px;
    border-radius: 4px;
}}
QScrollBar::handle:vertical:hover {{
    background: {p['accent_hex']};
}}
QScrollBar::add-line:vertical, QScrollBar::sub-line:vertical {{
    height: 0px;
}}
QScrollBar:horizontal {{
    background: rgba(12, 10, 20, 0.42);
    height: 8px;
    margin: 2px;
    border-radius: 4px;
}}
QScrollBar::handle:horizontal {{
    background: {e['panel_border']};
    min-width: 28px;
    border-radius: 4px;
}}
QScrollBar::handle:horizontal:hover {{
    background: {p['accent_hex']};
}}
QScrollBar::add-line:horizontal, QScrollBar::sub-line:horizontal {{
    width: 0px;
}}
"""


def build_extra_stylesheet(edition_key: str | None = "wisdom_mythic") -> str:
    """Build companion extra Qt stylesheet (tabs, lists, status bar, tooltips) for the active edition."""
    e = get_edition(edition_key)
    p = e["palette"]
    r = max(6, e["radius"] - 1)
    return f"""
QLabel, QCheckBox {{color:#f0e8d8}}
QListWidget,QTextEdit,QComboBox QAbstractItemView {{
    color:#f6f0e4;background:{e['input_bg']};
    border:1px solid {e['panel_border']};
    border-radius:8px;
    selection-background-color:{e['nav_active_b']};
}}
QTabWidget::pane {{
    border:1px solid {e['panel_border']};border-radius:{r}px;
    background:qlineargradient(x1:0,y1:0,x2:0,y2:1,stop:0 {e['panel_top']},stop:1 {e['panel_bot']});
}}
QTabBar::tab {{
    background:{e['panel_mid']};color:#c7bba4;
    border:1px solid {e['input_border']};
    border-top-left-radius:8px;border-top-right-radius:8px;
    padding:8px 20px;margin-right:4px;font-weight:bold;
}}
QTabBar::tab:hover {{
    background:{e['dark_btn_a']};color:{p['accent_bright_hex']};
    border-color:{e['panel_hover_border']};
}}
QTabBar::tab:selected {{
    background:qlineargradient(x1:0,y1:0,x2:0,y2:1,
        stop:0 {e['tab_sel_a']},stop:0.55 {e['tab_sel_b']},stop:1 {e['tab_sel_c']});
    border-color:{e['nav_active_border']};color:{p['accent_bright_hex']};
}}
QStatusBar {{
    background:qlineargradient(x1:0,y1:0,x2:1,y2:0,
        stop:0 {e['sidebar_b']},stop:0.5 {e['status_bg_mid']},stop:1 {e['sidebar_b']});
    color:{p['accent_hex']};
    border-top:1px solid {e['panel_border']};font-size:12px;
}}
QToolTip {{color:#f6f0e4;background:{e['panel_bot']};border:1px solid {p['accent_hex']};padding:6px;border-radius:7px}}
"""
