import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE=Path(__file__).resolve().parent
sys.path[:0]=[str(HERE.parents[1]/'runtime'/'atelier-qt'),str(HERE),str(HERE.parent)]
os.environ.setdefault('QT_QPA_PLATFORM','offscreen')
import core
import epic
from epic_data import JOBS
from PySide6.QtWidgets import QApplication,QLabel,QMessageBox,QPushButton


class EpicChecks(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.app=QApplication.instance() or QApplication([])
        epic.apply_theme(cls.app)

    def setUp(self):
        tmp=tempfile.TemporaryDirectory();self.addCleanup(tmp.cleanup)
        self.data=Path(tmp.name)
        for p in (patch.object(core,'DATA',self.data),patch.object(epic,'PRESET',self.data/'preset.json'),
                  patch.object(core,'roles',return_value=[(71,'角色甲'),(82,'角色乙')]),
                  patch.object(core,'gateway',return_value=None)):
            p.start();self.addCleanup(p.stop)
        self.w=epic.EpicWindow()
        self.addCleanup(self.w.close)

    def test_original_cards_pagination_and_real_filter(self):
        w=self.w
        self.assertEqual(w.stack.count(),9)
        self.assertEqual(w.grid_layout.count(),12)
        w.next_btn.click();self.assertEqual(w.current_page,2)
        item=next(i for i in w.items if i.category=='武器' and '鬼剑士(男)' in i.jobs)
        w.search_input.setText(str(item.item_id))
        w.category_combo.setCurrentText('武器');w.rarity_combo.setCurrentText(item.rarity)
        w.job_combo.setCurrentText('鬼剑士(男)')
        self.assertIn(item,w.filtered_items)
        wrong=next(j for j in JOBS[1:] if j not in item.jobs)
        w.job_combo.setCurrentText(wrong);self.assertNotIn(item,w.filtered_items)

    def test_item_rarity_clean_and_group_classification(self):
        w=self.w
        # Rarity dropdown must only contain real DNF rarities in tier order (never 未标注)
        rars=[w.rarity_combo.itemText(i) for i in range(w.rarity_combo.count())]
        self.assertEqual(rars[0],'全部稀有度')
        self.assertNotIn('未标注',rars)
        self.assertEqual(rars[1:],['普通','高级','稀有','神器','勇者','传说','史诗','神话'])
        # Item classification group narrows category dropdown and filters results
        w._select_item_group('防具')
        self.assertEqual(w.group_combo.currentText(),'防具')
        sub_cats=[w.category_combo.itemText(i) for i in range(1,w.category_combo.count())]
        self.assertTrue(sub_cats and all(c.startswith('防具-') for c in sub_cats))
        self.assertTrue(len(w.filtered_items)>0)
        self.assertTrue(w.filtered_items[0].category.startswith('防具-'))
        # Grantable-only toggle filters strictly to grantmode > 0
        w._select_item_group('礼盒与宝珠')
        w.only_grantable_chk.setChecked(True)
        self.assertTrue(len(w.filtered_items)>0)
        self.assertTrue(all(it.grantmode>0 for it in w.filtered_items[:12]))

    def test_cards_submit_to_locked_recipients(self):
        w=self.w
        submit=core.submit
        w.qty_spin.setValue(2)
        first=w.grid_layout.itemAt(0).widget()
        first.findChild(QPushButton).click()
        w.recipient.setCurrentIndex(1)
        first.findChild(QPushButton).click()
        with patch.object(QMessageBox,'question',return_value=QMessageBox.Yes), \
             patch.object(core,'submit',side_effect=lambda *args:submit(*args,directory=self.data)):
            w._confirm_add_items()
        jobs=[core.read(p) for p in (self.data/'pending').glob('*.json')]
        self.assertEqual(sorted(d['character_id'] for d in jobs),[71,82])
        self.assertTrue(all(d['items']==[{'amount':2,'template':first.item.item_id}] for d in jobs))
        self.assertEqual(w.queue_list.count(),0)

    def test_item_icon_widget_uses_source_frame(self):
        w=self.w
        refs={w.by_id[n].icon for n in range(10300000,10300012)}
        self.assertEqual(len(refs),1)
        ref=refs.pop()
        self.assertEqual((ref.img,ref.frame),('sprite/item/stackable/material.img',574))
        w.search_input.setText('10300000')
        icon=w.grid_layout.itemAt(0).widget().findChild(QLabel,'ItemIcon')
        actual=icon.pixmap()
        self.assertFalse(actual.isNull())
        expected=epic.pix(w.item_icons.read(ref)).scaled(actual.size(),epic.Qt.KeepAspectRatio,epic.Qt.FastTransformation)
        self.assertEqual(actual.toImage().constBits().tobytes(),expected.toImage().constBits().tobytes())
        self.assertNotEqual(w.item_icons.read(ref).tobytes(),w.item_icons.read(w.by_id[27000].icon).tobytes())

    def test_failure_keeps_only_unsent_rows(self):
        w=self.w
        for item in w.items[:3]:w._on_add_item_to_queue(item)
        with patch.object(QMessageBox,'question',return_value=QMessageBox.Yes), \
             patch.object(core,'submit',side_effect=['job-1',OSError('disk unavailable')]):
            with self.assertRaises(OSError):w._confirm_add_items()
        self.assertEqual([r[1] for r in w.added_queue],[i.item_id for i in w.items[1:3]])
        self.assertEqual(w.queue_list.count(),2)

    def test_delivery_waits_for_receipt_and_displays_quest_slot(self):
        w=self.w;ident='d'*32;name=ident+'.json';w.last_grant=ident
        state={'launcher_gm':True}
        core.atomic(self.data/'pending'/name,{'character_id':39,'items':[{'template':10165055,'amount':1}]})
        w.refresh_delivery(state)
        self.assertIn('尚未入包',w.delivery.text());self.assertIn('正常退出',w.delivery.text())
        w.refresh_delivery({'launcher_gm':True,'online_item_grants':True})
        self.assertIn('无需退出',w.delivery.text());self.assertIn('尚未入包',w.delivery.text())
        core.atomic(self.data/'receipts'/name,{'receipt':{'items':[{'Template':10165055,'Amount':1,'Slots':[177]}]}})
        w.refresh_delivery(state)
        self.assertIn('已入包：少女的手镯（任务道具） ×1',w.delivery.text())
        self.assertIn('177',w.delivery.text());self.assertNotIn('尚未入包',w.delivery.text())
        core.atomic(self.data/'receipts'/name,{'error':'bag full'})
        w.refresh_delivery(state)
        self.assertIn('发放失败：bag full',w.delivery.text())

    def test_wardrobe_and_preset_isolation(self):
        w=self.w
        self.assertFalse(any(self.data.iterdir()))
        w.switch_page(3)
        self.assertFalse(w.figure.pixmap().isNull())
        w.drop_rate_spin.setValue(4)
        with patch.object(QMessageBox,'information',return_value=QMessageBox.Ok):w.save_preset()
        self.assertEqual(core.read(epic.PRESET)['drop_rate_multiplier'],4)
        self.assertFalse((self.data/'abyss.json').exists())
        w.rooms.item(0).setSelected(True);w.gear.setCurrentIndex(0);w.chance.setValue(25)
        save=core.save_rule
        with patch.object(QMessageBox,'question',return_value=QMessageBox.Yes), \
             patch.object(core,'save_rule',side_effect=lambda *args:save(*args,directory=self.data)):w.save_live()
        self.assertEqual(core.read(self.data/'abyss.json')['percent'],25)

    def test_launch_button_uses_real_backend(self):
        w=self.w
        with patch.object(w,'start_work') as start:
            b=next(b for b in w.findChildren(QPushButton) if '立即进入' in b.text());b.click()
            self.assertIs(start.call_args.args[1],core.login)
        self.assertEqual(Path(w.exe_path_input.text()).name,'DFO.exe')

    def test_home_server_start_stop_and_restart_controls(self):
        w=self.w
        # Initially gateway() is mocked to None -> start enabled, stop/restart disabled
        self.assertTrue(w.srv_start_btn.isEnabled())
        self.assertFalse(w.srv_stop_btn.isEnabled())
        self.assertFalse(w.srv_restart_btn.isEnabled())
        with patch.object(w,'start_work') as start:
            w.srv_start_btn.click()
            self.assertTrue(start.called)
        # Simulate online gateway with refactored US100 v2.24 network stack -> start disabled, stop/restart enabled
        with patch.object(core,'gateway',return_value={
            'address':'127.0.0.2:55555','pid':4321,'account':'tester',
            'dynamic_keys':True,'channel_refresh_address':'0.0.0.0:7001',
            'channels':[{'id':1},{'id':10}],'nudp_address':'0.0.0.0:55556',
            'webauth_address':'0.0.0.0:55557',
            'launcher_gm':True,'online_item_grants':True,'character_gm':True,'avatar_gm':True,
        }):
            w.refresh_status()
        self.assertFalse(w.srv_start_btn.isEnabled())
        self.assertTrue(w.srv_stop_btn.isEnabled())
        self.assertTrue(w.srv_restart_btn.isEnabled())
        self.assertIn('运行中',w.home_srv_badge.text())
        self.assertIn('55555',w.home_srv_detail.text())
        self.assertIn('动态密钥',w.home_srv_detail.text())
        self.assertIn('NUDP',w.home_srv_detail.text())
        self.assertIn('WebAuth',w.home_srv_detail.text())
        self.assertIn('2线',w.home_srv_detail.text())
        with patch.object(core,'client_up',return_value=False), patch.object(w,'start_work') as start:
            w.srv_stop_btn.click()
            self.assertIs(start.call_args.args[1],core.stop_server)
            w.srv_restart_btn.click()
            self.assertIs(start.call_args.args[1],core.restart_server)

    def test_window_size_never_changes_when_server_or_game_starts(self):
        from PySide6.QtCore import QRect, QSize
        w=self.w
        w.resize(1180,760)
        w.show()
        self.app.processEvents()
        before=w.size()
        # Simulate starting the new US100 v2.24 server with long status/network-stack strings
        long_state={
            'address':'0.0.0.0:58231','pid':28412,'account':'probe_long_account_name',
            'dynamic_keys':True,'channel_refresh_address':'0.0.0.0:7001',
            'channels':[{'id':i} for i in range(8)],'nudp_address':'0.0.0.0:58232',
            'webauth_address':'0.0.0.0:58233','server_plugins':['a.dll','b.dll'],
            'launcher_gm':True,'online_item_grants':True,'character_gm':True,'avatar_gm':True,
        }
        with patch.object(core,'gateway',return_value=long_state):
            w.refresh_status()
            w.finished(True,'客户端已启动（账号：probe_long_account_name）[动态密钥 · 频道 0.0.0.0:7001 (8线) · NUDP · WebAuth]，请在游戏窗口选择频道并进入游戏。')
            self.app.processEvents()
        self.assertEqual(w.size(),before,'Window size must not grow when gateway/game starts')
        self.assertEqual(before,QSize(1180,760),'Window must honor requested 1180x760 size without hidden-page inflation')
        self.assertLessEqual(w.minimumSizeHint().width(),before.width())
        # Switching across every page must never expand the window
        for idx in range(w.stack.count()):
            w.switch_page(idx)
            self.app.processEvents()
            self.assertEqual(w.size(),before,f'Page {idx} must not change window size')
        w.switch_page(0)
        # Simulate DFO.exe temporarily shrinking desktop resolution (even if resizeEvent arrives first)
        w._preferred_size=QSize(1180,760)
        w._display_clamped=False
        small_screen=type('_S',(),{'availableGeometry':lambda _self:QRect(0,0,800,600)})()
        big_screen=type('_S',(),{'availableGeometry':lambda _self:QRect(0,0,1920,1040)})()
        with patch.object(w,'screen',return_value=small_screen):
            w.resize(800,600)
            self.app.processEvents()
        self.assertEqual(w._preferred_size,QSize(1180,760),'Fullscreen clamp must not overwrite preferred size')
        with patch.object(w,'screen',return_value=big_screen):
            w._on_screen_geometry_changed()
            self.app.processEvents()
        self.assertEqual(w.size(),QSize(1180,760),'Window must restore preferred size after fullscreen game resolution change')

    def test_character_page_all_modules(self):
        w=self.w
        snap={
            'id':71,'account_id':41,'name':'角色甲','profession':0,'level':5,'experience':4000,
            'advancement':0,'skill_points':[90,90],'technique_points':[0,0],
            'attributes':{'[hp max]':640,'[mp max]':630,'[physical attack]':117.3},
            'cera':12000,'gold':50000,
            'items':[{'slot':177,'Template':10165055,'Amount':3}],
            'equipment':[{'slot':9,'template':10018,'durability':20}],
            'worn':[{'slot':12,'template':10018,'durability':35}],
            'quests':[
                {'id':3145,'status':'completed','progress':0,'progress_model':'single-clear-map-remaining-v1','accepted_at':'','completed_at':'2026-11-24'},
                {'id':3146,'status':'accepted','progress':1,'progress_model':'completed-quest-v1','accepted_at':'2026-11-24','completed_at':''},
            ],
        }
        orig_submit=core.submit_op
        with patch.object(core,'character_snapshot',return_value=snap), \
             patch.object(core,'submit_op',side_effect=lambda a,p,reason='':orig_submit(a,p,reason=reason,directory=self.data)), \
             patch.object(QMessageBox,'question',return_value=QMessageBox.Yes):
            w.switch_page(5)
            cp=w.character_page
            self.assertIn('鬼剑士(男)',cp.badge_job.text())
            self.assertIn('Lv.5',cp.badge_level.text())
            self.assertEqual(cp.badge_cera.text(),'12,000')
            self.assertEqual(cp.badge_gold.text(),'50,000')
            self.assertEqual(cp.bag_table.rowCount(),3)
            # 1. Level + SP/TP
            cp.level_spin.setValue(100);cp._preset_sp(20000);cp._preset_tp(40);cp._apply_level()
            # 2. Advancement -> 3 狂战士
            cp.adv_combo.setCurrentIndex(cp.adv_combo.findData(3));cp._apply_advancement()
            # 3. Currency (cera + gold)
            cp.cera_input.setText('50000');cp._apply_cera()
            cp.gold_input.setText('1000000');cp._apply_gold()
            # 4. Bag (set amount + sort)
            item_row=next(i for i,r in enumerate(cp._bag_rows) if r['list_kind']=='items')
            cp.bag_table.selectRow(item_row);cp.bag_qty_spin.setValue(9);cp._bag_set_amount()
            cp._bag_sort()
            # 5. Quests (view + complete objective + skip epic)
            cp.tabs.setCurrentIndex(3)
            self.assertEqual(cp.quest_table.rowCount(),1)
            cp.quest_table.selectRow(0);cp._quest_complete_obj(False)
            cp.epic_level_spin.setValue(50);cp._quest_skip_epic()

        jobs=[core.read(p) for p in (self.data/'pending').glob('*.json')]
        actions=sorted(d['action'] for d in jobs)
        self.assertEqual(actions,['advancement','bag','bag','currency','currency','level','quest','quest'])
        lv_job=next(d for d in jobs if d['action']=='level')
        self.assertEqual((lv_job['level'],lv_job['sp'],lv_job['tp']),(100,20000,40))
        adv_job=next(d for d in jobs if d['action']=='advancement')
        self.assertEqual((adv_job['advancement'],adv_job['reset_skills']),(3,True))
        # Verify receipt formatting for op_receipt
        self.assertIn('角色属性已生效：Lv.100',w.grant_text({'op_receipt':{'action':'level','summary':'Lv.100'}}))

    def test_activity_center_page_toggles_and_ops(self):
        w=self.w
        orig_submit=core.submit_op
        # Seed pre-existing seasonal schedules so we verify save_events_policy preserves them
        core.atomic(self.data/'events.json',{
            'version':1,
            'extra':{'extended_events_enabled':True},
            'halloween_forest':{'enabled':True,'starts_at':'2026-12-01T08:00:00+08:00','ends_at':'2026-12-22T08:00:00+08:00'},
            'spacetime':{'enabled':True,'starts_at':'2026-12-01T08:00:00+08:00','ends_at':'2026-12-22T08:00:00+08:00'},
            'lotus':{'enabled':True,'starts_at':'2026-12-01T08:00:00+08:00','ends_at':'2026-12-22T08:00:00+08:00'},
        })
        w.activity_page._load_policy_into_ui()
        with patch.object(core,'submit_op',side_effect=lambda a,p,reason='':orig_submit(a,p,reason=reason,directory=self.data)), \
             patch.object(core,'account_id',return_value=1), \
             patch.object(core,'account_mileage',return_value=500), \
             patch.object(core,'account_contracts',return_value={118:86400*7}), \
             patch.object(QMessageBox,'question',return_value=QMessageBox.Yes):
            w.switch_page(6)
            ap=w.activity_page
            self.assertEqual(ap.badge_mileage.text(),'500')
            # Apply recommended preset -> saves events.json + enqueues refresh_sync
            ap.apply_recommended_preset()
            saved=core.read(self.data/'events.json')
            self.assertTrue(saved['exp_event_enabled'])
            self.assertEqual(saved['exp_multiplier'],2.0)
            self.assertTrue(saved['hell_party']['enabled'])
            self.assertTrue(saved['daily_challenge']['enabled'])
            self.assertTrue(saved['weekly_dungeon']['enabled'])
            self.assertTrue(saved['mileage']['enabled'])
            # Activate all contracts, redeem first mileage item, claim daily check-in
            ap.apply_contract(255,30)
            ap.mileage_table.selectRow(0)
            ap.redeem_selected_mileage_item()
            ap.claim_extra_activity(ap.tabs.widget(3) and __import__('activity_page').EXTRA_ACTIVITY_CARDS[0])
            # Toggle global drop shortcut
            ap._toggle_global_drop(True)
            self.assertTrue((self.data/'global_drop.json').is_file())
            # Verify scroll container styles are scoped (never leak background:transparent to GoldBtn children)
            for idx in range(ap.tabs.count()):
                sc=ap.tabs.widget(idx)
                body=sc.widget()
                self.assertEqual(body.objectName(),'ActivityScrollBody')
                self.assertIn('QWidget#ActivityScrollBody',body.styleSheet())
            # Reset to vanilla truly disables all 4 extra operational activities
            ap.reset_to_vanilla()
            van=core.read(self.data/'events.json')
            self.assertFalse(van['extra']['daily_checkin_enabled'])
            self.assertFalse(van['extra']['seria_welcome_enabled'])
            self.assertFalse(van['extra']['returnee_care_enabled'])
            self.assertFalse(van['extra']['otp_security_enabled'])
            self.assertIn('原版默认',ap.badge_events_state.text())
            self.assertIn('离线',ap.result_lbl.text())
            # 5th card (wisdom_sprint_pack) remains claimable even when daily_checkin is disabled
            cards=__import__('activity_page').EXTRA_ACTIVITY_CARDS
            self.assertIsNone(cards[4]['policy_field'])
            ap.claim_extra_activity(cards[4])
            # Weekly KPI resets to 0 when stored progress is from a previous week
            with patch.object(core,'activity_progress',return_value={
                'day':'2020-01-01','daily_kills':99,'daily_clears':9,
                'daily_kill_claimed':True,'daily_clear_claimed':True,
                'week':'week-2020-01-07','weekly_clears':6,
                'total_kills':99,'total_clears':9,'total_hell_clears':3,'claims':{},
            }):
                ap.refresh_state()
                self.assertTrue(ap.badge_weekly.text().startswith('0/6 周常'))

            # Verify Battle Pass tab (tab 4): custom duration/date schedule + pass unlock/level ops + preservation of extended_events_enabled
            self.assertEqual(ap.tabs.count(),5)
            ap.tabs.setCurrentIndex(4)
            ap.blitz_sched_chk.setChecked(True)
            ap.blitz_days_spin.setValue(60)
            ap.arad_sched_chk.setChecked(True)
            ap.arad_sched_mode.setCurrentIndex(1)
            from PySide6.QtCore import QDate
            ap.arad_start_edit.setDate(QDate(2026,12,1))
            ap.arad_end_edit.setDate(QDate(2027,2,1))
            ap.save_policy()
            saved_bp=core.read(self.data/'events.json')
            self.assertTrue(saved_bp['extra']['extended_events_enabled'])
            self.assertEqual(saved_bp['halloween_forest']['enabled'],True)
            self.assertEqual(saved_bp['spacetime']['enabled'],True)
            self.assertEqual(saved_bp['lotus']['enabled'],True)
            self.assertEqual(saved_bp['battle_pass']['blitz_pass']['enabled'],True)
            self.assertEqual(saved_bp['battle_pass']['blitz_pass']['duration_days'],60)
            self.assertEqual(saved_bp['battle_pass']['arad_pass']['starts_at'],'2026-12-01')
            self.assertEqual(saved_bp['battle_pass']['arad_pass']['ends_at'],'2027-02-01')

            ap._apply_battle_pass_op('all',unlocked=True,tier=2,desc='解锁全部通行证')
            ap._apply_battle_pass_op('blitz',level=40,desc='802满级')
            ap._apply_battle_pass_op('arad',tier=1,level=30,desc='516 Plus Lv30')
            with patch.object(core,'battle_pass_state',return_value={
                'has_account':True,'blitz_unlocked':False,'blitz_xp':1600,'blitz_level':6,
                'blitz_role_selected':True,'arad_tier':1,'arad_xp':23400,'arad_level':30,
            }):
                ap.refresh_state()
                self.assertIn('未解锁',ap.blitz_status_lbl.text())
                self.assertIn('Lv.6 / 40',ap.blitz_level_lbl.text())
                self.assertIn('已指定',ap.blitz_role_lbl.text())
                self.assertIn('Plus',ap.arad_status_lbl.text())
                self.assertIn('Lv.30 / 50',ap.arad_level_lbl.text())

        jobs=[core.read(p) for p in (self.data/'pending').glob('*.json')]
        actions=sorted(d['action'] for d in jobs)
        self.assertEqual(actions,[
            'activity_claim','activity_claim','battle_pass','battle_pass','battle_pass',
            'contract','mileage_redeem','refresh_sync','refresh_sync','refresh_sync',
        ])
        bp_all=next(d for d in jobs if d['action']=='battle_pass' and d['pass_target']=='all')
        self.assertEqual((bp_all['pass_unlocked'],bp_all['pass_tier']),(True,2))

    def test_new_server_multispace_grant_awakening_mileage_and_expand(self):
        w=self.w
        # 1. Verify newly supported US100 multi-space item categories are grantable in SQLite
        for cat in ('creature','flag','flag gem','护石','rune','avatar emblem','时装-上衣'):
            cnt=w.source.db.execute(
                "select count(*) from item where g!='composed_set' and cat=? and grantmode>0",
                (cat,),
            ).fetchone()[0]
            self.assertGreater(cnt,0,f'Expected grantable items for category {cat}')

        # 2. Verify CharacterPage awakening, mileage, multi-space bag rows, and expand op
        snap={
            'id':71,'account_id':41,'name':'角色甲','profession':0,'level':100,'experience':999999,
            'advancement':3,'awakening':2,'skill_points':[1000,1000],'technique_points':[50,50],
            'attributes':{'[hp max]':8000},'cera':50000,'mileage':1200,'gold':100000,'expanded_slots':8,
            'items':[{'slot':177,'Template':10165055,'Amount':1}],
            'equipment':[],'worn':[],
            'avatars':[{'slot':0,'template':40921,'durability':0}],
            'creatures':[{'slot':0,'template':63000,'durability':0}],
            'insignias':[{'slot':0,'template':100380017,'durability':0}],
            'talismans':[{'slot':0,'template':100400000,'durability':0}],
            'runes':[{'slot':80,'Template':10321814,'Amount':2}],
            'quests':[],
        }
        orig_submit=core.submit_op
        with patch.object(core,'character_snapshot',return_value=snap), \
             patch.object(core,'submit_op',side_effect=lambda a,p,reason='':orig_submit(a,p,reason=reason,directory=self.data)), \
             patch.object(QMessageBox,'question',return_value=QMessageBox.Yes):
            w.switch_page(5)
            cp=w.character_page
            self.assertIn('二次觉醒',cp.badge_job.text())
            self.assertIn('48格',cp.badge_bag.text())
            self.assertIn('1,200',cp.mileage_now_lbl.text())
            self.assertEqual(cp.bag_table.rowCount(),6)
            cp.awakening_combo.setCurrentIndex(cp.awakening_combo.findData(3))
            cp._apply_advancement()
            cp.mileage_input.setText('500')
            cp._apply_mileage()
            cp._bag_expand()
        jobs=[core.read(p) for p in (self.data/'pending').glob('*.json')]
        adv_job=next(d for d in jobs if d['action']=='advancement')
        self.assertEqual(adv_job['awakening'],3)
        mile_job=next(d for d in jobs if d['action']=='currency')
        self.assertEqual((mile_job['mileage_mode'],mile_job['mileage']),('add',500))
        exp_job=next(d for d in jobs if d['action']=='bag')
        self.assertEqual((exp_job['op'],exp_job['expanded_slots']),('expand',16))

    def test_custom_ai_page_config_and_sync(self):
        w=self.w
        orig_submit=core.submit_op
        with patch.object(core,'submit_op',side_effect=lambda a,p,reason='':orig_submit(a,p,reason=reason,directory=self.data)), \
             patch.object(core,'gateway',return_value={'pid':1,'address':'127.0.0.1:7001'}), \
             patch.object(core,'auction_market_stats',return_value={'total':1510,'bot':1500,'player':10,'categories':{14000:220,13000:210}}):
            w.switch_page(7)
            aip=w.ai_page
            self.assertIn('1,500',aip.badge_auction_ai.text())
            self.assertIn('1,510',aip.badge_auction_total.text())
            aip.apply_max_preset()
            saved_max=core.read(self.data/'ai_policy.json')
            self.assertEqual((saved_max['auction']['target_listings'],saved_max['auction']['max_per_template']),(20000,10))
            aip.apply_lively_preset()
            saved=core.read(self.data/'ai_policy.json')
            self.assertEqual(saved['auction']['target_listings'],2000)
            self.assertEqual(saved['town']['area_population'],15)
            aip.auc_target_spin.setValue(20000)
            aip.auc_per_tmpl_spin.setValue(50)
            aip.auc_buy_pct_spin.setValue(140)
            aip.town_pop_spin.setValue(22)
            aip.town_move_spin.setValue(5)
            aip.town_min_lv_spin.setValue(60)
            aip.town_max_lv_spin.setValue(100)
            aip.save_policy()
            saved2,exists=core.load_ai_policy(self.data)
            self.assertTrue(exists)
            self.assertEqual((saved2['auction']['target_listings'],saved2['auction']['max_per_template'],saved2['auction']['buy_max_price_pct']),(20000,50,140))
            self.assertEqual((saved2['town']['area_population'],saved2['town']['max_moving_per_tick'],saved2['town']['min_level'],saved2['town']['max_level']),(22,5,60,100))
            self.assertEqual(aip.badge_town_ai.text(),'22 名/区')
            # Invalid level bounds raise clear validation error
            aip.town_min_lv_spin.setValue(90)
            aip.town_max_lv_spin.setValue(50)
            with self.assertRaises(ValueError):
                core.save_ai_policy(aip.collect_policy(),directory=self.data)
            # Reset restores defaults cleanly
            aip.reset_to_default()
            reset_pol=core.read(self.data/'ai_policy.json')
            self.assertEqual((reset_pol['auction']['target_listings'],reset_pol['town']['area_population']),(520,5))
        jobs=[core.read(p) for p in (self.data/'pending').glob('*.json')]
        self.assertGreaterEqual(len(jobs),3)
        self.assertTrue(all(j['action']=='refresh_sync' for j in jobs))

    def test_auto_stop_server_toggle_persistence_and_poll(self):
        import time as _time
        w=self.w
        # Default enabled
        self.assertTrue(w.auto_stop_srv_chk.isChecked())
        self.assertTrue(core.auto_stop_server_on_exit(self.data))

        # Toggle off -> persisted cleanly
        w.auto_stop_srv_chk.setChecked(False)
        self.assertFalse(core.auto_stop_server_on_exit(self.data))
        self.assertFalse(core.read(self.data/'resource_sources.json')['auto_stop_server_on_exit'])

        # With toggle off, game exit must NOT stop the server
        with patch.object(core,'client_up',return_value=True):
            w._poll_game_exit()
        self.assertTrue(w._game_was_running)
        with patch.object(core,'client_up',return_value=False), \
             patch.object(core,'gateway',return_value={'pid':100,'address':'127.0.0.1:7001'}), \
             patch.object(core,'stop_server') as stop_mock:
            w._poll_game_exit()
            self.app.processEvents()
            stop_mock.assert_not_called()

        # Server started alone without game ever running must NOT be stopped
        w.auto_stop_srv_chk.setChecked(True)
        self.assertTrue(core.auto_stop_server_on_exit(self.data))
        w._game_was_running=False
        with patch.object(core,'client_up',return_value=False), \
             patch.object(core,'gateway',return_value={'pid':100,'address':'127.0.0.1:7001'}), \
             patch.object(core,'stop_server') as stop_mock:
            w._poll_game_exit()
            self.app.processEvents()
            stop_mock.assert_not_called()

        # With toggle on, game transition True -> False stops gateway and updates UI to 未启动
        stopped_flag={'done':False}
        def fake_gateway():
            return None if stopped_flag['done'] else {'pid':100,'address':'127.0.0.1:7001'}
        def fake_stop():
            stopped_flag['done']=True
            return '已关闭本地 100 级服务端（已停止 1 个进程）。'
        with patch.object(core,'client_up',return_value=True):
            w._poll_game_exit()
        with patch.object(core,'client_up',return_value=False), \
             patch.object(core,'gateway',side_effect=fake_gateway), \
             patch.object(core,'stop_server',side_effect=fake_stop) as stop_mock, \
             patch.object(epic.time,'sleep',return_value=None):
            w._poll_game_exit()
            deadline=_time.monotonic()+2.0
            while w._auto_stopping_server and _time.monotonic()<deadline:
                self.app.processEvents()
                _time.sleep(0.01)
            self.app.processEvents()
            stop_mock.assert_called_once()
        self.assertIn('未启动',w.home_srv_badge.text())

    def test_us100_client_maybe_stop_server_after_exit(self):
        import us100_client
        # 1. --launcher-managed with config enabled stops server
        core.set_auto_stop_server_on_exit(True,self.data)
        with patch.object(core,'client_up',return_value=False), \
             patch.object(core,'gateway',return_value={'pid':99,'address':'127.0.0.1:7001'}), \
             patch.object(core,'stop_server',return_value='stopped') as stop_mock:
            res=us100_client._maybe_stop_server_after_exit(False,True,grace_seconds=0)
            self.assertEqual(res,'stopped')
            stop_mock.assert_called_once()

        # 2. --launcher-managed with config disabled leaves server running
        core.set_auto_stop_server_on_exit(False,self.data)
        with patch.object(core,'client_up',return_value=False), \
             patch.object(core,'gateway',return_value={'pid':99,'address':'127.0.0.1:7001'}), \
             patch.object(core,'stop_server',return_value='stopped') as stop_mock:
            res=us100_client._maybe_stop_server_after_exit(False,True,grace_seconds=0)
            self.assertIsNone(res)
            stop_mock.assert_not_called()

        # 3. --stop-server-on-exit forces stop even if config is disabled
        with patch.object(core,'client_up',return_value=False), \
             patch.object(core,'gateway',return_value={'pid':99,'address':'127.0.0.1:7001'}), \
             patch.object(core,'stop_server',return_value='forced') as stop_mock:
            res=us100_client._maybe_stop_server_after_exit(True,False,grace_seconds=0)
            self.assertEqual(res,'forced')
            stop_mock.assert_called_once()

        # 4. If a new DFO.exe started before grace elapsed, skip stopping
        core.set_auto_stop_server_on_exit(True,self.data)
        with patch.object(core,'client_up',return_value=True), \
             patch.object(core,'gateway',return_value={'pid':99,'address':'127.0.0.1:7001'}), \
             patch.object(core,'stop_server',return_value='stopped') as stop_mock:
            res=us100_client._maybe_stop_server_after_exit(True,True,grace_seconds=0)
            self.assertIsNone(res)
            stop_mock.assert_not_called()

    def test_animated_background_toggle_and_all_themes_render(self):
        import theme_art
        w=self.w
        w.resize(1180,760)
        w.show()
        self.app.processEvents()
        # Default enabled
        self.assertTrue(w.anim_bg_chk.isChecked())
        self.assertTrue(w.root_widget._animated)
        # Toggle off -> persisted to resource_sources.json and synced to root_widget
        w.anim_bg_chk.setChecked(False)
        self.assertFalse(w.root_widget._animated)
        self.assertFalse(core.read(self.data/'resource_sources.json')['animated_bg'])
        # Toggle back on
        w.anim_bg_chk.setChecked(True)
        self.assertTrue(w.root_widget._animated)
        self.assertTrue(core.read(self.data/'resource_sources.json')['animated_bg'])
        # Advance animation across all 7 wallpaper themes and verify valid non-empty renders
        for key,*_ in theme_art.WALLPAPERS:
            pal=theme_art.wallpaper_theme(key)
            self.assertIn('aurora_a',pal)
            w.root_widget.set_theme_key(key)
            w.hero_banner.set_theme_key(key)
            w.root_widget.advance_animation(0.25)
            pm=w.grab()
            self.assertFalse(pm.isNull(),f'grab() failed for theme {key}')
            self.assertGreater(pm.width(),500)
            self.assertGreater(pm.height(),400)
        # Verify HeroBannerFrame scrim stays dark and right side never blacks out across phases
        w.apply_edition('wisdom_mythic', save=False)
        w.switch_page(0)
        w.root_widget.set_theme_key('wisdom')
        w.hero_banner.set_theme_key('wisdom')
        self.app.processEvents()
        from PySide6.QtGui import QColor, QImage
        for t in (0.0, 0.3, 1.8, 3.2):
            w.hero_banner.set_phase(t)
            img=QImage(w.hero_banner.size(), QImage.Format_ARGB32_Premultiplied)
            img.fill(QColor(0,0,0,0))
            w.hero_banner.render(img)
            left=img.pixelColor(60, 150)
            right=img.pixelColor(max(100, img.width()-160), 150)
            self.assertLess(max(left.red(), left.green(), left.blue()), 95,
                            f'HeroBanner left scrim washed out at t={t}: {left.getRgb()}')
            self.assertGreater(max(right.red(), right.green(), right.blue()), 15,
                               f'HeroBanner right side blacked out at t={t}: {right.getRgb()}')

    def test_launcher_editions_switch_persist_and_render(self):
        import launcher_editions
        w=self.w
        w.resize(1180,760)
        w.show()
        self.app.processEvents()
        from PySide6.QtGui import QColor, QImage
        from PySide6.QtWidgets import QWidget
        flags=QWidget.RenderFlag.DrawWindowBackground
        for ed in launcher_editions.EDITIONS:
            ek=ed['key']
            w.apply_edition(ek, save=True)
            self.app.processEvents()
            self.assertEqual(core.read(self.data/'resource_sources.json')['launcher_edition'], ek)
            self.assertIsNotNone(w.root_widget._raw_bg, f'Missing backdrop for {ek}')
            self.assertGreaterEqual(w.root_widget._raw_bg.width, 1000)
            self.assertEqual(w.size().width(), 1180)
            # Verify true structural layout morphing per edition
            mode=ed['layout_mode']
            if mode=='icon_rail':
                self.assertFalse(w.sidebar.isHidden())
                self.assertLessEqual(w.sidebar.width(), 80)
                self.assertTrue(w.top_nav_bar.isHidden())
            elif mode=='top_ribbon':
                self.assertTrue(w.sidebar.isHidden())
                self.assertFalse(w.top_nav_bar.isHidden())
            elif mode=='official_fullbleed':
                self.assertFalse(w.sidebar.isHidden())
                self.assertLessEqual(w.sidebar.width(), 60)
                self.assertTrue(w.top_nav_bar.isHidden())
                self.assertFalse(w.official_home_wrap.isHidden())
                self.assertTrue(w.classic_home_wrap.isHidden())
                for ti in range(4):
                    w._switch_official_tab(ti)
                    self.app.processEvents()
                    self.assertEqual(w.official_tab_stack.currentIndex(), ti)
                w._switch_official_tab(0)
            else:
                self.assertFalse(w.sidebar.isHidden())
                self.assertGreaterEqual(w.sidebar.width(), 180)
                self.assertTrue(w.top_nav_bar.isHidden())
            if mode!='official_fullbleed':
                for t in (0.0, 0.3, 1.8, 3.2):
                    w.hero_banner.set_phase(t)
                    w.root_widget.advance_animation(0.1)
                    img=QImage(w.hero_banner.size(), QImage.Format_ARGB32_Premultiplied)
                    img.fill(QColor(0,0,0,0))
                    w.hero_banner.render(img, renderFlags=flags)
                    left=img.pixelColor(60, 150)
                    right=img.pixelColor(max(100, img.width()-160), 150)
                    self.assertLess(max(left.red(), left.green(), left.blue()), 95,
                                    f'{ek} left scrim washed out at t={t}: {left.getRgb()}')
                    self.assertGreater(max(right.red(), right.green(), right.blue()), 15,
                                       f'{ek} right side blacked out at t={t}: {right.getRgb()}')
            pm=w.grab()
            self.assertFalse(pm.isNull(), f'grab() failed for edition {ek}')
        # Verify collapsible resource drawer defaults collapsed in classic edition and toggles without resizing window
        w.apply_edition('wisdom_mythic', save=False)
        self.app.processEvents()
        self.assertTrue(w.res_drawer.isHidden())
        w.res_toggle_btn.click()
        self.app.processEvents()
        self.assertFalse(w.res_drawer.isHidden())
        self.assertEqual(w.size().width(), 1180)
        w.res_toggle_btn.click()
        self.app.processEvents()
        self.assertTrue(w.res_drawer.isHidden())
        # Restore default official_cinematic edition cleanly
        w.apply_edition('official_cinematic', save=True)


if __name__=='__main__':unittest.main()
