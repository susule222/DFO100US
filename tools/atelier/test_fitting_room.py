import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

from test_epic import core, epic, QApplication
from PySide6.QtCore import Qt
from PySide6.QtWidgets import QMessageBox


class FittingChecks(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.app=QApplication.instance() or QApplication([])
        epic.apply_theme(cls.app)
        cls.w=epic.EpicWindow()

    @classmethod
    def tearDownClass(cls):cls.w.close()

    def test_all_professions_use_their_stand(self):
        w=self.w;w.switch_page(3);v=w.fitting
        self.assertEqual(v.job.count(),16)
        for i in range(v.job.count()):
            job=v.job.itemData(i)
            pose=v.source.poses[job]
            self.assertGreater(pose['Frame'],0)
            img,err=v.stage.render(job,{})
            self.assertFalse(err,(job,err));self.assertTrue(img.getbbox())

    def test_search_set_weapon_aura_and_job_reset(self):
        w=self.w;w.switch_page(3);v=w.fitting
        v.job.setCurrentIndex(v.job.findData('[swordman]'));v.reset()
        def select(mode,slot,ident):
            v.mode.setCurrentIndex(v.mode.findData(mode));v.slot.setCurrentIndex(v.slot.findData(slot))
            v.search.setText(str(ident));v.delay.stop();v.reload()
            for i in range(v.rows.count()):
                if v.rows.item(i).data(Qt.UserRole)[0]==ident:
                    v.rows.setCurrentRow(i);v.try_btn.click();break
            else:self.fail(f'item not found: {ident}')
            self.assertTrue(v.figure.pixmap() and not v.figure.pixmap().isNull())
            self.assertEqual(v.figure.toolTip(),'')

        select('set','',74)
        pack=v.source.visual('stackable',74)
        self.assertEqual({r['id'] for r in v.choice.values()},set(json.loads(pack['visual'])))
        set_pixels=v.figure.pixmap().toImage()
        select('single','weapon',501600816)
        sword_pixels=v.figure.pixmap().toImage();self.assertNotEqual(set_pixels,sword_pixels)
        select('single','aura',501590377)
        self.assertNotEqual(sword_pixels,v.figure.pixmap().toImage())
        self.assertTrue({'weapon','aura'}<=set(v.choice))
        v.remove();self.assertNotIn('aura',v.choice);self.assertIn('weapon',v.choice)
        v.job.setCurrentIndex(v.job.findData('[at mage]'))
        self.assertFalse(v.choice)
        v.search.setText('天外无此装扮xyz');v.reload()
        self.assertFalse(v.rows.count());self.assertFalse(v.try_btn.isEnabled())

    def test_full_catalog_and_earrings(self):
        source=self.w.source
        total=source.db.execute('select count(*) from item').fetchone()[0]
        self.assertGreater(total,390000)
        rings=source.match('','特殊装备-耳环','全部稀有度','全部职业')
        self.assertGreater(len(rings),1000)
        self.assertEqual(source.grantmode(100390336),2)
        row=source.match('军神的心之所念','特殊装备-耳环','全部稀有度','全部职业')[0]
        self.assertIsNotNone(self.w.item_icons.read(row.icon).getbbox())

    def test_realtime_avatar_grant_outfit_and_single(self):
        w=self.w;w.switch_page(3);v=w.fitting
        with tempfile.TemporaryDirectory() as tmp:
            data=Path(tmp)
            orig_grant=core.grant_avatars
            with patch.object(core,'DATA',data), \
                 patch.object(core,'gateway',return_value={'address':'127.0.0.2:64604','avatar_gm':True}), \
                 patch.object(core,'roles',return_value=[(71,'鬼剑一号')]), \
                 patch.object(core,'grant_avatars',side_effect=lambda r,ids,reason='':orig_grant(r,ids,reason=reason,directory=data)), \
                 patch.object(QMessageBox,'question',return_value=QMessageBox.Yes):
                v.refresh_roles()
                v.job.setCurrentIndex(v.job.findData('[swordman]'));v.reset()
                v._on_pill_clicked('set:')
                v.search.setText('74');v.delay.stop();v.reload()
                v._wear_index(0)
                self.assertGreater(len(v.choice),0)
                # 1. Grant full currently worn outfit
                v.grant_current_outfit()
                # 2. Grant selected set directly
                v.grant_selected_item()
            jobs=[core.read(p) for p in (data/'pending').glob('*.json')]
            self.assertEqual(len(jobs),2)
            for j in jobs:
                self.assertEqual(j['action'],'avatar')
                self.assertEqual(j['character_id'],71)
                self.assertGreater(len(j['avatar_ids']),0)

    def test_composed_sets_dedup_and_rarity_filter(self):
        w=self.w;w.switch_page(3);v=w.fitting
        v.job.setCurrentIndex(v.job.findData('[swordman]'));v.reset()
        # 1. Rarity filter contains real DNF rarities (no '未标注')
        rar_items=[v.rarity.itemText(i) for i in range(v.rarity.count())]
        self.assertEqual(rar_items[0],'全部稀有度')
        self.assertNotIn('未标注',rar_items)
        self.assertTrue({'普通','高级','稀有'}<=set(rar_items))

        # 2. mode='set' contains both stackable packages and composed single-piece sets
        groups={r[0] for r in v.source.db.execute(
            "select distinct g from wardrobe where job='[swordman]' and mode='set'"
        )}
        self.assertEqual(groups,{'stackable','composed_set'})

        # 3. Zero duplicate body-slot fingerprints within the same job
        body={'cap','hair','face','neck','coat','belt','pants','shoes'}
        slot_map={r[0]:r[1] for r in v.source.db.execute(
            "select id, slot from item where g='equipment' and slot!=''"
        )}
        seen=set()
        for vis, in v.source.db.execute(
            "select i.visual from wardrobe w join item i on i.g=w.g and i.id=w.id "
            "where w.job='[swordman]' and w.mode='set'"
        ):
            aids=json.loads(vis)
            b=tuple(sorted((slot_map.get(a,''),a) for a in aids if slot_map.get(a,'') in body))
            fp=b if len(b)>=2 else tuple(sorted((slot_map.get(a,''),a) for a in aids))
            self.assertNotIn(fp,seen,'Duplicate outfit fingerprint found in swordman sets')
            seen.add(fp)

        # 4. Filtering by rarity='稀有' updates counts and lists only 稀有 sets/pieces
        v._on_pill_clicked('set:')
        all_counts=v.source.slot_counts('[swordman]','全部稀有度')
        rare_counts=v.source.slot_counts('[swordman]','稀有')
        self.assertGreater(rare_counts.get('set',0),0)
        self.assertLess(rare_counts.get('set',0),all_counts.get('set',0))
        v.rarity.setCurrentIndex(v.rarity.findText('稀有'))
        self.assertGreater(v.rows.count(),0)
        # All returned rows on page 1 must be '稀有'
        rows,_,total=v.source.costume_cards('[swordman]','set','','',0,24,rarity='稀有')
        self.assertEqual(total,rare_counts['set'])
        self.assertTrue(all(r['rar']=='稀有' for r in rows))
        self.assertTrue(any(r['g']=='composed_set' for r in rows))

        # 5. Try on & grant a composed_set (Rare Sky Set)
        comp_idx=next(i for i in range(v.rows.count()) if v.rows.item(i).data(Qt.UserRole)[2]=='composed_set')
        v._wear_index(comp_idx)
        self.assertGreaterEqual(len(v.choice),4)
        self.assertTrue(v.figure.pixmap() and not v.figure.pixmap().isNull())
        with tempfile.TemporaryDirectory() as tmp:
            data=Path(tmp)
            orig_grant=core.grant_avatars
            with patch.object(core,'DATA',data), \
                 patch.object(core,'gateway',return_value={'address':'127.0.0.2:64604','avatar_gm':True}), \
                 patch.object(core,'roles',return_value=[(71,'鬼剑一号')]), \
                 patch.object(core,'grant_avatars',side_effect=lambda r,ids,reason='':orig_grant(r,ids,reason=reason,directory=data)), \
                 patch.object(QMessageBox,'question',return_value=QMessageBox.Yes):
                v.refresh_roles()
                v.rows.setCurrentRow(comp_idx)
                v.grant_selected_item()
            jobs=[core.read(p) for p in (data/'pending').glob('*.json')]
            self.assertEqual(len(jobs),1)
            self.assertEqual(jobs[0]['action'],'avatar')
            self.assertGreaterEqual(len(jobs[0]['avatar_ids']),4)
        # Reset rarity filter back to all
        v.rarity.setCurrentIndex(0)

    def test_additive_f_layers_and_stray_offset_trimming(self):
        from appearance import _is_additive_suffix, _is_opaque_black_glow
        self.assertTrue(_is_additive_suffix('f'))
        self.assertTrue(_is_additive_suffix('af'))
        self.assertTrue(_is_additive_suffix('df'))
        self.assertFalse(_is_additive_suffix('a'))
        self.assertFalse(_is_additive_suffix('face'))

        w=self.w;w.switch_page(3);v=w.fitting
        v.job.setCurrentIndex(v.job.findData('[swordman]'));v.reset()

        # 1. Verify '暗影御龙猎刃' (stackable id=921 稀有礼包 [鬼剑士] or composed set) has no opaque dark glow orbs from f-layers
        sd_rows,_,_=v.source.costume_cards('[swordman]','set','','921',0,page_size=5)
        if not sd_rows:
            sd_rows,_,_=v.source.costume_cards('[swordman]','set','','流光御龙猎刃',0,page_size=5)
        self.assertTrue(sd_rows)
        sd_pack=v.source.visual(sd_rows[0]['g'],sd_rows[0]['id'])
        sd_chosen={}
        for pid in json.loads(sd_pack['visual']):
            pr=v.source.visual('equipment',pid)
            if pr: sd_chosen[pr['slot']]=pr
        # Render cap-only (contains sm_cap6600f.img orb) with no defaults: orb edge must be additive/transparent, not (7,7,7,255)
        cap_only,errs=v.stage.render('[swordman]',{'cap':sd_chosen['cap']},show_defaults=False)
        self.assertFalse(errs)
        dark_opaque=[px for px in cap_only.get_flattened_data() if px==(7,7,7,255)]
        self.assertEqual(len(dark_opaque),0,'cap_f additive glow must not render opaque (7,7,7,255) orb')
        full_sd,errs=v.stage.render('[swordman]',sd_chosen)
        self.assertFalse(errs)
        self.assertFalse(_is_opaque_black_glow(full_sd))

        # 2. Verify '神秘 套装 [B型]' trims stray sm_belt12701c pixel and anchors skin near center
        mys_rows,_,_=v.source.costume_cards('[swordman]','set','','神秘 套装 [B型]',0,page_size=5)
        self.assertTrue(mys_rows)
        mys_pack=v.source.visual(mys_rows[0]['g'],mys_rows[0]['id'])
        mys_chosen={}
        for pid in json.loads(mys_pack['visual']):
            pr=v.source.visual('equipment',pid)
            if pr: mys_chosen[pr['slot']]=pr
        mys_im,errs=v.stage.render('[swordman]',mys_chosen)
        self.assertFalse(errs)
        self.assertLess(mys_im.width,150,'Stray pixel in belt must be trimmed so sprite width stays compact')
        self.assertLess(mys_im.height,160,'Stray pixel in belt must be trimmed so sprite height stays compact')
        self.assertIsNotNone(v.stage.last_anchor)
        self.assertLess(abs(v.stage.last_anchor[0]-mys_im.width/2.0),40)

        # 3. Verify dark-outlined sets like '维度大师' render pants/shoes/sleeves/face normally (no false-positive additive)
        skin_only,_=v.stage.render('[swordman]',{},show_defaults=False)
        dim_rows,_,_=v.source.costume_cards('[swordman]','set','','维度大师',0,page_size=5)
        self.assertTrue(dim_rows)
        dim_pack=v.source.visual(dim_rows[0]['g'],dim_rows[0]['id'])
        dim_chosen={}
        for pid in json.loads(dim_pack['visual']):
            pr=v.source.visual('equipment',pid)
            if pr: dim_chosen[pr['slot']]=pr
        dim_im,errs=v.stage.render('[swordman]',dim_chosen)
        self.assertFalse(errs)
        self.assertIsNotNone(v.stage.last_outfit_rect)
        sx0,sy0,sx1,sy1=v.stage.last_skin_rect
        mid_y=(sy0+sy1)//2
        lower=dim_im.crop((sx0,mid_y,sx1,sy1))
        skin_tones=[px for px in lower.get_flattened_data() if px[3]>200 and px[0]>200 and px[1]>140 and px[2]>100]
        bare_tones=[px for px in skin_only.crop((0,skin_only.height//2,skin_only.width,skin_only.height)).get_flattened_data() if px[3]>200 and px[0]>200 and px[1]>140 and px[2]>100]
        self.assertLess(len(skin_tones),max(20,len(bare_tones)//4),'Dimension Master pants/boots must cover bare legs')
        v.choice=dim_chosen
        v.render()
        self.assertTrue(v.figure.pixmap() and not v.figure.pixmap().isNull())

    def test_composed_and_rare_sets_have_complete_8_slots(self):
        expected_body={'cap','hair','face','neck','coat','belt','pants','shoes'}
        src=self.w.source
        for kw in (
            '混沌鬼影噬魂 套装',
            '光明鬼影噬魂 套装',
            '深渊骑士 套装',
            '暗黑骑士戾芒 套装',
            '流光御龙猎刃 套装',
            '白银至尊魅影 套装',
            '重返校园 套装 [A型]',
            '稀有礼包 [鬼剑士]',
        ):
            rows,_,_=src.costume_cards('[swordman]','set','',kw,0,page_size=5)
            self.assertTrue(rows,f'Missing set {kw}')
            pack=src.visual(rows[0]['g'],rows[0]['id'])
            slots={src.visual('equipment',pid)['slot'] for pid in json.loads(pack['visual'])}
            self.assertTrue(expected_body<=slots,f'{kw} missing slots: {sorted(expected_body-slots)}')


if __name__=='__main__':unittest.main()
