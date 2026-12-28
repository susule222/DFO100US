import os
from pathlib import Path
import sqlite3
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE.parents[1] / 'runtime' / 'atelier-qt'), str(HERE), str(HERE.parent)]
os.environ.setdefault('QT_QPA_PLATFORM', 'offscreen')
os.environ.setdefault('ATELIER_NO_AUTO_SYNC', '1')

from PySide6.QtWidgets import QApplication, QMessageBox
import core
import epic
from source_library import SourceLibrary


class EquipSetChecks(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.app = QApplication.instance() or QApplication([])
        epic.apply_theme(cls.app)

    def test_source_library_queries_and_empty_fallback(self):
        src = SourceLibrary(epic.GameItem)
        self.addCleanup(src.close)
        self.assertTrue(src.has_equip_sets())
        kinds = src.equip_set_kinds()
        self.assertIn('防具套装', kinds)
        self.assertIn('首饰套装', kinds)
        self.assertIn('特殊装备套装', kinds)

        rows, pg, total = src.equip_sets(kw='大祭司', level_band='100级')
        self.assertGreaterEqual(total, 1)
        self.assertEqual(pg, 0)
        s = rows[0]
        self.assertEqual(s['piece_count'], 5)
        self.assertTrue(s['has_mythic'])
        self.assertEqual(set(s['materials']), {'布甲', '皮甲', '轻甲', '重甲', '板甲'})
        # No double spaces in normalized display names
        self.assertNotIn('  ', s['name'])

        # Graceful fallback when equip_set table is missing
        with tempfile.TemporaryDirectory() as tmp:
            db_path = Path(tmp) / 'items.sqlite'
            conn = sqlite3.connect(db_path)
            conn.executescript(
                "CREATE TABLE item(g TEXT,id INTEGER,name TEXT,alias TEXT,path TEXT,cat TEXT,rar TEXT,jobs TEXT,img TEXT,frame INTEGER,grantmode INTEGER,rank INTEGER,slot TEXT,visual TEXT,PRIMARY KEY(g,id));"
                "CREATE TABLE meta(k TEXT PRIMARY KEY,v TEXT);"
                "INSERT INTO meta VALUES('poses','{}');"
            )
            conn.commit()
            conn.close()
            empty_src = SourceLibrary(epic.GameItem, folder=tmp)
            try:
                self.assertFalse(empty_src.has_equip_sets())
                self.assertEqual(empty_src.equip_set_kinds(), [])
                self.assertEqual(empty_src.equip_set_rarities(), [])
                self.assertEqual(empty_src.equip_sets(), ([], 0, 0))
            finally:
                empty_src.close()

    def test_epic_window_set_mode_material_mythic_queue_and_grant(self):
        with tempfile.TemporaryDirectory() as tmp:
            data_dir = Path(tmp)
            with patch.object(core, 'DATA', data_dir), \
                 patch.object(epic, 'PRESET', data_dir / 'preset.json'), \
                 patch.object(core, 'roles', return_value=[(71, '角色甲')]), \
                 patch.object(core, 'gateway', return_value=None):
                w = epic.EpicWindow()
                self.addCleanup(w.close)
                self.assertEqual(w.item_view_stack.currentIndex(), 0)

                w.item_mode_set_btn.click()
                self.assertEqual(w.item_view_stack.currentIndex(), 1)
                panel = w.equip_set_panel
                panel.search_input.setText('大祭司')
                self.assertGreaterEqual(panel.total_count(), 1)

                # Switch armor material from default 板甲 -> 布甲
                panel._select_material('布甲')
                pieces_myth = panel.active_pieces()
                self.assertEqual(len(pieces_myth), 5)
                self.assertEqual(sum(1 for p in pieces_myth if p['is_mythic']), 1)
                coat_myth = next(p for p in pieces_myth if p['cat'] == '防具-上衣')
                self.assertEqual(coat_myth['rar'], '神话')

                # Toggle Mythic OFF -> coat swaps cleanly to Epic (still 5 distinct slots)
                panel.mythic_chk.setChecked(False)
                pieces_epic = panel.active_pieces()
                self.assertEqual(len(pieces_epic), 5)
                self.assertEqual(sum(1 for p in pieces_epic if p['is_mythic']), 0)
                coat_epic = next(p for p in pieces_epic if p['cat'] == '防具-上衣')
                self.assertEqual(coat_epic['rar'], '史诗')
                self.assertNotEqual(coat_epic['id'], coat_myth['id'])

                # Queue entire set into shared queue
                panel.queue_set_btn.click()
                self.assertEqual(len(w.added_queue), 5)
                self.assertEqual(w.queue_list.count(), 5)
                self.assertEqual([t for _r, t, _q in w.added_queue], [p['id'] for p in pieces_epic])

                # One-click grant submits 5 separate pending jobs (matching inbox.go 1-item contract)
                orig_submit = core.submit
                with patch.object(QMessageBox, 'question', return_value=QMessageBox.Yes), \
                     patch.object(core, 'submit', side_effect=lambda *args: orig_submit(*args, directory=data_dir)):
                    panel.grant_set_btn.click()
                jobs = [core.read(p) for p in (data_dir / 'pending').glob('*.json')]
                self.assertEqual(len(jobs), 5)
                self.assertTrue(all(j['character_id'] == 71 and len(j['items']) == 1 for j in jobs))
                self.assertEqual(sorted(j['items'][0]['template'] for j in jobs), sorted(p['id'] for p in pieces_epic))


if __name__ == '__main__':
    unittest.main()
