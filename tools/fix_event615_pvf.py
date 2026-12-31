# -*- coding: utf-8 -*-
r"""Fix Event 615 (丹锦的特别袖珍罐商店) client PVF strings and XUI files.

Targets (all verified against live US100 Script.pvf):
  1. `string/ui.uv.str`:
     - Shorten `danjin_jarshop_3` (`查看内置道具` -> `查看道具`) so it fits
       `slot.xui` `listText` (`Size="VECTOR:52, 15"`) without truncating to `查看内置...`.
     - Replace garbled MT on `danjin_jarshop_0/1/4/5/8` with accurate Simplified Chinese.
  2. `string/event.uv.str`:
     - Align `event_615_jar_title_1..4` with the NPK headers (`阿琳/曼锦/波金/前辈的袖珍罐`).
     - Fix `event_615_jar_tooltip_1..4` and `event_615_mail_*` copy.
  3. `string/stackable.uv.str`:
     - Fix garbled MT on `50061225`, `50061226`, `50061233`, `50061241..50061245`,
       `50061291..50061293`, and `shop.xui`/`calendar.xui` preview items `10337722`,
       `10337766..10337769`.
  4. `live/event/kor/2021/0916_aradwanderingwithdanjin/itemlistslot.xui` and
     `live/event/kor/2022/0929_aradwanderingwithdanjin/itemlistslot.xui`:
     - Fix broken single-colon `<20:summer_attendance_event_str_01>` ->
       `<20::summer_attendance_event_str_01>`.
  5. `live/event/kor/2022/0929_aradwanderingwithdanjin/shop.xui`:
     - Point `dummyItem` `ItemIndex` from `10337722` to real Danjin Coin `50061226`.
     - Hide dead external Nexon hyperlink `ID="STR:hyper"` (`IsVisible="BOOL:false"`
       and off-screen `Pos="VECTOR:-2000, -2000"`).
"""
from __future__ import annotations

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as ET

HERE = Path(__file__).resolve().parent
ROOT = HERE.parent
sys.path[:0] = [str(HERE / 'atelier'), str(HERE)]

import core  # noqa: E402
import live_resources as lr  # noqa: E402
from mod_workshop import _ensure_merger_binary, rewrap_inner_to_client_pvf  # noqa: E402

BACKUP_DIR = ROOT / 'runtime' / 'event615-pvf-backup'
MANIFEST_PATH = BACKUP_DIR / 'manifest.json'

UI_STR_ENTRY = 'string/ui.uv.str'
EVENT_STR_ENTRY = 'string/event.uv.str'
STACKABLE_STR_ENTRY = 'string/stackable.uv.str'
ITEMLISTSLOT_2021_ENTRY = 'live/event/kor/2021/0916_aradwanderingwithdanjin/itemlistslot.xui'
ITEMLISTSLOT_2022_ENTRY = 'live/event/kor/2022/0929_aradwanderingwithdanjin/itemlistslot.xui'
SHOP_2022_ENTRY = 'live/event/kor/2022/0929_aradwanderingwithdanjin/shop.xui'

UI_STR_OVERRIDES: dict[str, str] = {
    'danjin_jarshop_0': (
        '- 购买并开启心仪的袖珍罐！\\n'
        '- 每次开启会按概率随机获得1种内置道具。\\n'
        '- 限量销售袖珍罐的每种道具仅可获得1次，全部获得后即告售罄。\\n'
        '- 无限制销售袖珍罐可重复获得相同道具。\\n'
        '- 点击袖珍罐下方的“查看道具”可预览奖池内容。\\n'
        '- 奖励将自动发放至背包（累计开启5/15/30/45/60次自动发放阶段奖励）。'
    ),
    'danjin_jarshop_1': (
        '- 购买袖珍罐可累计开启次数。\\n'
        '- 达到指定次数（5/15/30/45/60次）自动发放额外阶段奖励。\\n'
        '- 每日免费1次开启阿琳的袖珍罐不计入累计次数。\\n'
        '- 所有奖励将直接发放至角色背包。'
    ),
    'danjin_jarshop_3': '查看道具',
    'danjin_jarshop_4': '袖珍罐内含道具',
    'danjin_jarshop_5': '可获得的道具列表',
    'danjin_jarshop_6': '袖珍罐已售罄，无法继续购买。',
    'danjin_jarshop_7': '查看奖励列表',
    'danjin_jarshop_8': '丹锦的特别袖珍罐商店',
}

EVENT_STR_OVERRIDES: dict[str, str] = {
    'event_615_jar_title_1': '阿琳的袖珍罐',
    'event_615_jar_title_2': '曼锦的袖珍罐',
    'event_615_jar_title_3': '波金的袖珍罐',
    'event_615_jar_title_4': '前辈的袖珍罐',
    'event_615_jar_tooltip_1': (
        '阿琳准备的特别袖珍罐。\\n'
        '每日可免费开启1次，也可使用5枚丹锦硬币开启。\\n'
        '无限制销售，每次按既定概率随机获得1种道具，不受已获得道具影响。'
    ),
    'event_615_jar_tooltip_2': (
        '曼锦的袖珍罐\\n'
        '内含增幅/净化/转化卷轴、时间引导石、疲劳恢复药与史诗武器自选礼盒等实用道具。\\n'
        '限量销售，每次开启后已获得的道具不会再次出现。'
    ),
    'event_615_jar_tooltip_3': (
        '波金的袖珍罐\\n'
        '内含符文随机箱、高级地下城材料、护石相关道具与史诗增益药剂。\\n'
        '限量销售，每次开启后已获得的道具不会再次出现。'
    ),
    'event_615_jar_tooltip_4': (
        '前辈的袖珍罐\\n'
        '内含智慧的引导材料、神话转换凭证与史诗装备相关珍稀道具。\\n'
        '限量销售，每次开启后已获得的道具不会再次出现。'
    ),
    'event_615_mail_title': '丹锦的特别袖珍罐商店',
    'event_615_mail_msg_1': '袖珍罐开启奖励已送达！',
    'event_615_mail_msg_2': '丹锦的特别袖珍罐商店累计开启阶段奖励已送达。',
}

STACKABLE_STR_OVERRIDES: dict[str, str] = {
    'name_50061225': '[活动]时间引导石',
    'flavor_text_50061225': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061225': (
        '蕴含时空主宰气息的石头，可用于寻找隐藏在时间裂缝中的敌人。\\n\\n'
        '- 可与其他时间引导石叠加使用；进入智慧的引导、裂缝注视者时将优先消耗本活动道具。'
    ),
    'name_50061226': '丹锦硬币',
    'flavor_text_50061226': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061226': (
        '印有丹锦头像的活动硬币（账号绑定，存于活动材料栏）。\\n\\n'
        '用于开启【丹锦的特别袖珍罐商店】中的各款袖珍罐。'
    ),
    'name_50061233': '神话变换凭证',
    'flavor_text_50061233': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061233': (
        '将背包内的1件Lv.100神话装备随机变换为另一件不同的神话装备。\\n'
        '不会变换为原本的装备；变换时保留原装备的强化/增幅/附魔等属性。'
    ),
    'name_50061241': '丹锦的史诗增益药剂 [我的武器]',
    'flavor_text_50061241': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061241': (
        '使用后为账号增加1次【我的武器】史诗掉落增益次数。\\n'
        '可在艾尔罗斯-风暴航路副本选择界面启用，仅在智慧的引导/裂缝注视者生效。'
    ),
    'name_50061242': '丹锦的史诗增益药剂 [仅限防具]',
    'flavor_text_50061242': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061242': (
        '使用后为账号增加1次【仅限防具】史诗掉落增益次数。\\n'
        '可在艾尔罗斯-风暴航路副本选择界面启用，仅在智慧的引导/裂缝注视者生效。'
    ),
    'name_50061243': '丹锦的史诗增益药剂 [再来一件史诗]',
    'flavor_text_50061243': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061243': (
        '使用后为账号增加1次【再来一件史诗】史诗掉落增益次数。\\n'
        '启用后通关智慧的引导/裂缝注视者将额外获得奖励。'
    ),
    'name_50061244': '丹锦的史诗增益药剂 [首饰/特殊装备]',
    'flavor_text_50061244': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061244': (
        '使用后为账号增加1次【仅限首饰/特殊装备】史诗掉落增益次数。\\n'
        '可在艾尔罗斯-风暴航路副本选择界面启用，仅在智慧的引导/裂缝注视者生效。'
    ),
    'name_50061245': '丹锦的史诗增益药剂 [指定套装]',
    'flavor_text_50061245': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061245': (
        '使用后为账号增加1次【指定套装】史诗掉落增益次数。\\n'
        '可在艾尔罗斯-风暴航路副本选择界面启用并选择目标套装，仅在智慧的引导/裂缝注视者生效。'
    ),
    'name_50061291': '异界气息扭转书 [活动]',
    'flavor_text_50061291': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061291': (
        '可用于已净化的异界气息装备，变更其红字异次元属性（力量/智力/体力/精神）。\\n'
        '变更时保留原有增幅等级；仅适用于Lv.55及以上稀有或更高等级装备。'
    ),
    'name_50061292': '异界气息净化书 [活动]',
    'flavor_text_50061292': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061292': (
        '用于净化附带异界气息的装备，随机赋予一项异次元属性（力量/智力/体力/精神）。\\n'
        '净化后装备可穿戴并可进行增幅；仅适用于Lv.55及以上稀有或更高等级装备。'
    ),
    'name_50061293': '变异的扭转书 / 异界气息清除卷轴 [活动]',
    'flavor_text_50061293': '[活动]\\n丹锦的特别袖珍罐商店',
    'explain_50061293': (
        '用于清除装备上的异界气息（红字属性），清除后装备恢复普通状态并可进行强化。\\n'
        '仅适用于Lv.55及以上稀有或更高等级装备。'
    ),
    'name_10337722': '丹锦的袖珍罐（预览）',
    'explain_10337722': '丹锦的特别袖珍罐商店活动展示道具。',
    'name_10337766': '曼锦的袖珍罐',
    'explain_10337766': '限量销售袖珍罐，内含增幅/净化/转化卷轴与时间引导石等道具。',
    'name_10337767': '波金的袖珍罐',
    'explain_10337767': '限量销售袖珍罐，内含符文随机箱与史诗增益药剂等道具。',
    'name_10337768': '前辈的袖珍罐',
    'explain_10337768': '限量销售袖珍罐，内含神话变换凭证与史诗相关珍稀道具。',
    'name_10337769': '阿琳的袖珍罐',
    'explain_10337769': '每日可免费开启1次，无限制销售。',
}


def render_str_overlay(mapping: dict[str, str]) -> str:
    return '\r\n'.join(f'{k}>{v}' for k, v in sorted(mapping.items())) + '\r\n'


def _parse_str_table_utf16(raw: bytes) -> dict[str, str]:
    text = raw.decode('utf-16-le').rstrip('\x00')
    out: dict[str, str] = {}
    for line in text.splitlines():
        if '>' in line:
            k, v = line.split('>', 1)
            out[k] = v
    return out


def patch_itemlistslot_xui_text(text: str) -> tuple[str, bool]:
    old = '20:summer_attendance_event_str_01'
    new = '20::summer_attendance_event_str_01'
    # Match only the single-colon form (not already double-colon)
    patched, n = re.subn(r'20:(?!:)summer_attendance_event_str_01', new, text)
    return patched, n > 0


def patch_shop_xui_text(text: str) -> tuple[str, dict]:
    stats = {'dummy_item_patched': 0, 'hyper_hidden': 0}
    out = text

    def _fix_dummy(m: re.Match[str]) -> str:
        tag = m.group(0)
        if 'ItemIndex="NUM:10337722"' in tag:
            stats['dummy_item_patched'] += 1
            return tag.replace('ItemIndex="NUM:10337722"', 'ItemIndex="NUM:50061226"')
        return tag

    out = re.sub(r'<ItemControl[^>]*ID="STR:dummyItem"[^>]*>', _fix_dummy, out)

    def _hide_hyper(m: re.Match[str]) -> str:
        tag = m.group(0)
        changed = False
        if 'Pos="VECTOR:-2000, -2000"' not in tag:
            new_tag = re.sub(r'Pos="VECTOR:[^"]*"', 'Pos="VECTOR:-2000, -2000"', tag)
            if new_tag != tag:
                tag = new_tag
                changed = True
        if 'IsVisible="BOOL:false"' not in tag:
            if 'IsVisible="' in tag:
                tag = re.sub(r'IsVisible="[^"]*"', 'IsVisible="BOOL:false"', tag)
            else:
                tag = tag.replace('ID="STR:hyper"', 'ID="STR:hyper" IsVisible="BOOL:false"', 1)
            changed = True
        if changed:
            stats['hyper_hidden'] += 1
        return tag

    out = re.sub(r'<CNLabelHyperLink[^>]*ID="STR:hyper"[^>]*>', _hide_hyper, out)
    return out, stats


def _ensure_pvfinspect_binary(build_dir: Path) -> Path:
    exe = build_dir / 'pvfinspect.exe'
    if exe.is_file():
        return exe
    go_bin = core.pre.GO_BIN
    if not go_bin.is_file():
        raise FileNotFoundError(f'missing bundled Go toolchain: {go_bin}')
    env = dict(os.environ)
    env['PATH'] = str(go_bin.parent) + os.pathsep + env.get('PATH', '')
    env['GOPATH'] = str(core.ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(core.ROOT / 'tools' / 'gocache')
    res = subprocess.run(
        [str(go_bin), 'build', '-o', str(exe), './cmd/pvfinspect'],
        cwd=str(core.SERVER), env=env, capture_output=True, text=True, errors='replace',
        creationflags=getattr(subprocess, 'CREATE_NO_WINDOW', 0), timeout=300,
    )
    if res.returncode != 0:
        raise RuntimeError('build pvfinspect failed: ' + (res.stderr or res.stdout or '')[-600:])
    return exe


def _extract_entries(inner_pvf: Path, out_dir: Path, pvfinspect: Path | None = None) -> dict[str, Path]:
    if pvfinspect is None:
        pvfinspect = _ensure_pvfinspect_binary(out_dir.parent)
    files = [
        UI_STR_ENTRY,
        EVENT_STR_ENTRY,
        STACKABLE_STR_ENTRY,
        ITEMLISTSLOT_2021_ENTRY,
        ITEMLISTSLOT_2022_ENTRY,
        SHOP_2022_ENTRY,
    ]
    res = subprocess.run(
        [str(pvfinspect), '-source', str(inner_pvf), '-files', ','.join(files), '-output', str(out_dir)],
        capture_output=True, text=True, errors='replace', check=False,
    )
    if res.returncode != 0:
        raise RuntimeError(f'pvfinspect failed: {res.stderr or res.stdout}')
    return {
        'ui_str': out_dir / '00-ui.uv.str.bin',
        'event_str': out_dir / '01-event.uv.str.bin',
        'stackable_str': out_dir / '02-stackable.uv.str.bin',
        'slot_2021': out_dir / '03-itemlistslot.xui.bin',
        'slot_2022': out_dir / '04-itemlistslot.xui.bin',
        'shop_2022': out_dir / '05-shop.xui.bin',
    }


def _needs_str_update(raw: bytes, overrides: dict[str, str]) -> bool:
    kv = _parse_str_table_utf16(raw)
    return any(kv.get(k) != v for k, v in overrides.items())


def run(apply: bool) -> dict:
    client_dir = Path(r'D:\DNF\client\100US\DFO')
    live_pvf = client_dir / 'Script.pvf'
    if apply and core.client_up():
        raise RuntimeError('DFO.exe is currently running; close the client before patching Script.pvf')

    fp = lr.pvf_fingerprint(live_pvf)
    inner_source = live_pvf if lr.is_inner_pvf(live_pvf) else lr.ensure_inner_pvf(live_pvf, fp)
    merger = _ensure_merger_binary()

    with tempfile.TemporaryDirectory() as td:
        tmp = Path(td)
        ext_dir = tmp / 'extract'
        ext_dir.mkdir()
        extracted = _extract_entries(inner_source, ext_dir)

        ui_needs = _needs_str_update(extracted['ui_str'].read_bytes(), UI_STR_OVERRIDES)
        ev_needs = _needs_str_update(extracted['event_str'].read_bytes(), EVENT_STR_OVERRIDES)
        stk_needs = _needs_str_update(extracted['stackable_str'].read_bytes(), STACKABLE_STR_OVERRIDES)

        slot21_raw = extracted['slot_2021'].read_bytes().decode('utf-16-le').rstrip('\x00')
        slot21_new, slot21_changed = patch_itemlistslot_xui_text(slot21_raw)

        slot22_raw = extracted['slot_2022'].read_bytes().decode('utf-16-le').rstrip('\x00')
        slot22_new, slot22_changed = patch_itemlistslot_xui_text(slot22_raw)

        shop22_raw = extracted['shop_2022'].read_bytes().decode('utf-16-le').rstrip('\x00')
        shop22_new, shop22_stats = patch_shop_xui_text(shop22_raw)
        shop22_changed = shop22_stats['dummy_item_patched'] > 0 or shop22_stats['hyper_hidden'] > 0

        summary = {
            'mode': 'apply' if apply else 'dry_run',
            'inner_source': str(inner_source),
            'ui_str_needs_update': ui_needs,
            'event_str_needs_update': ev_needs,
            'stackable_str_needs_update': stk_needs,
            'slot_2021_changed': slot21_changed,
            'slot_2022_changed': slot22_changed,
            'shop_2022_stats': shop22_stats,
        }

        if not any((ui_needs, ev_needs, stk_needs, slot21_changed, slot22_changed, shop22_changed)):
            summary['status'] = 'already_up_to_date'
            return summary

        if not apply:
            summary['status'] = 'changes_pending'
            return summary

        layers = []
        if ui_needs:
            p = tmp / 'ui.uv.str'
            p.write_text(render_str_overlay(UI_STR_OVERRIDES), encoding='utf-8')
            layers.append({'path': UI_STR_ENTRY, 'source': str(p), 'mod_id': 'event615-fix', 'priority': 0})
        if ev_needs:
            p = tmp / 'event.uv.str'
            p.write_text(render_str_overlay(EVENT_STR_OVERRIDES), encoding='utf-8')
            layers.append({'path': EVENT_STR_ENTRY, 'source': str(p), 'mod_id': 'event615-fix', 'priority': 1})
        if stk_needs:
            p = tmp / 'stackable.uv.str'
            p.write_text(render_str_overlay(STACKABLE_STR_OVERRIDES), encoding='utf-8')
            layers.append({'path': STACKABLE_STR_ENTRY, 'source': str(p), 'mod_id': 'event615-fix', 'priority': 2})
        if slot21_changed:
            p = tmp / 'slot21.xui'
            p.write_text(slot21_new, encoding='utf-8', newline='')
            layers.append({'path': ITEMLISTSLOT_2021_ENTRY, 'source': str(p), 'mod_id': 'event615-fix', 'priority': 3})
        if slot22_changed:
            p = tmp / 'slot22.xui'
            p.write_text(slot22_new, encoding='utf-8', newline='')
            layers.append({'path': ITEMLISTSLOT_2022_ENTRY, 'source': str(p), 'mod_id': 'event615-fix', 'priority': 4})
        if shop22_changed:
            p = tmp / 'shop22.xui'
            p.write_text(shop22_new, encoding='utf-8', newline='')
            layers.append({'path': SHOP_2022_ENTRY, 'source': str(p), 'mod_id': 'event615-fix', 'priority': 5})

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
            raise RuntimeError('pvfmerge failed: ' + (res.stderr or res.stdout or '')[-800:])

        # Read-back verification across all 6 patched entries
        verify_dir = tmp / 'verify'
        verify_dir.mkdir()
        verified = _extract_entries(merged_inner, verify_dir)
        for key, overrides in (
            ('ui_str', UI_STR_OVERRIDES),
            ('event_str', EVENT_STR_OVERRIDES),
            ('stackable_str', STACKABLE_STR_OVERRIDES),
        ):
            vraw = verified[key].read_bytes()
            vkv = _parse_str_table_utf16(vraw)
            for k, v in overrides.items():
                if vkv.get(k) != v:
                    raise RuntimeError(f'post-merge verify failed on {key}:{k}: got {vkv.get(k)!r}, want {v!r}')
        for xkey in ('slot_2021', 'slot_2022'):
            vt = verified[xkey].read_bytes().decode('utf-16-le').rstrip('\x00')
            ET.fromstring(vt.lstrip('\ufeff'))
            if '20:summer_attendance_event_str_01' in vt:
                raise RuntimeError(f'post-merge verify failed on {xkey}: single colon remains')
        vs = verified['shop_2022'].read_bytes().decode('utf-16-le').rstrip('\x00')
        ET.fromstring(vs.lstrip('\ufeff'))
        if 'ItemIndex="NUM:10337722"' in vs or 'IsVisible="BOOL:false"' not in vs:
            raise RuntimeError('post-merge verify failed on shop_2022')

        BACKUP_DIR.mkdir(parents=True, exist_ok=True)
        bak_path = BACKUP_DIR / 'Script.pvf.bak'
        before_sha = core.digest(live_pvf)
        if not bak_path.exists():
            core.file_copy(live_pvf, bak_path)

        staged = tmp / 'Script.pvf.staged'
        after_sha = rewrap_inner_to_client_pvf(merged_inner, staged, client_dir)
        core.file_copy(staged, live_pvf)
        if core.digest(live_pvf) != after_sha:
            raise RuntimeError('live Script.pvf SHA mismatch after write')

        summary['status'] = 'applied'
        summary['before_sha256'] = before_sha
        summary['after_sha256'] = after_sha
        summary['updated_at'] = datetime.now(timezone.utc).isoformat()
        MANIFEST_PATH.write_text(json.dumps(summary, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')
        return summary


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument('--dry-run', action='store_true')
    group.add_argument('--apply', action='store_true')
    args = parser.parse_args()
    print(json.dumps(run(apply=args.apply), ensure_ascii=False, indent=2))
    return 0


if __name__ == '__main__':
    raise SystemExit(main())
