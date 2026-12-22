import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE.parents[1] / 'runtime' / 'atelier-qt'), str(HERE), str(HERE.parent)]
os.environ.setdefault('QT_QPA_PLATFORM', 'offscreen')
os.environ.setdefault('ATELIER_NO_AUTO_SYNC', '1')

from PySide6.QtWidgets import QApplication
import core
import epic
from hp_page import GlobalHPPage


class GlobalHPChecks(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.app = QApplication.instance() or QApplication([])
        epic.apply_theme(cls.app)

    def test_presets_and_round_trip_with_custom_diffs(self):
        with tempfile.TemporaryDirectory() as tmp:
            data_dir = Path(tmp) / 'gm'
            client_dir = Path(tmp) / 'client'
            data_dir.mkdir()
            client_dir.mkdir()

            for preset in ('vanilla', 'easy', 'oneshot', 'hardcore', 'hell_raid'):
                cfg = core.default_global_hp(preset)
                self.assertIn('default_rule', cfg)
                for k, _ in core.HP_STANDARD_DIFFS:
                    self.assertIn(k, cfg['difficulties'])

            oneshot = core.default_global_hp('oneshot')
            self.assertTrue(oneshot['enabled'])
            self.assertEqual(oneshot['scope_mode'], 'unified')
            self.assertEqual(oneshot['default_rule']['mode'], 'fixed')
            self.assertEqual(oneshot['default_rule']['normal_fixed'], 1)

            cfg = core.default_global_hp('hardcore')
            cfg['affect_summons'] = False
            cfg['affect_ai_enemies'] = True
            cfg['min_hp'] = 50
            cfg['difficulties']['7'] = core.default_hp_rule(
                mode='fixed', fixed=123456, elite_fixed=234567, boss_fixed=999999, label='团本一阶段'
            )
            cfg['difficulties']['15'] = core.default_hp_rule(
                mode='multiplier', mult=12.5, elite_mult=18.0, boss_mult=25.0, label='异次元挑战'
            )
            cfg['difficulties']['99'] = core.default_hp_rule(
                mode='multiplier', mult=0.25, label='活动特图'
            )

            json_path, ini_path = core.save_global_hp(cfg, directory=data_dir, client_dir=client_dir)
            self.assertTrue(json_path.is_file())
            self.assertIsNotNone(ini_path)
            self.assertTrue(ini_path.is_file())

            loaded, exists = core.load_global_hp(directory=data_dir)
            self.assertTrue(exists)
            self.assertTrue(loaded['enabled'])
            self.assertFalse(loaded['affect_summons'])
            self.assertTrue(loaded['affect_ai_enemies'])
            self.assertEqual(loaded['min_hp'], 50)
            self.assertEqual(loaded['difficulties']['7']['label'], '团本一阶段')
            self.assertEqual(loaded['difficulties']['7']['mode'], 'fixed')
            self.assertEqual(loaded['difficulties']['7']['boss_fixed'], 999999)
            self.assertAlmostEqual(loaded['difficulties']['15']['normal_mult'], 12.5)
            self.assertAlmostEqual(loaded['difficulties']['99']['boss_mult'], 0.25)

            ini_text = ini_path.read_text(encoding='utf-8')
            self.assertIn('enabled=1\n', ini_text)
            self.assertIn('scope_mode=per_difficulty\n', ini_text)
            self.assertIn('affect_summons=0\n', ini_text)
            self.assertIn('min_hp=50\n', ini_text)
            self.assertIn('diff_7_mode=fixed\n', ini_text)
            self.assertIn('diff_7_boss_fixed=999999\n', ini_text)
            self.assertIn('diff_15_normal_mult=12.5000\n', ini_text)
            self.assertIn('diff_99_normal_mult=0.2500\n', ini_text)

    def test_ui_interactions_custom_difficulty_and_save(self):
        with tempfile.TemporaryDirectory() as tmp:
            data_dir = Path(tmp) / 'gm'
            client_dir = Path(tmp) / 'client'
            data_dir.mkdir()
            client_dir.mkdir()

            with patch.object(core, 'DATA', data_dir), patch.object(core.pre, 'client_dir', return_value=client_dir):
                host = type('Host', (), {'statusBar': lambda self: type('SB', (), {'showMessage': lambda s, m: None})()})()
                page = GlobalHPPage(None)
                page.host = host
                self.addCleanup(page.close)

                self.assertEqual(page.diff_list.count(), 7)  # default + 0..5

                page.apply_preset('easy')
                self.assertTrue(page.master_chk.isChecked())
                self.assertEqual(page.badge_enabled.text(), '已启用')

                # Add custom difficulty ID 12
                page.add_id_spin.setValue(12)
                page.add_name_edit.setText('奥兹玛3牛')
                page.add_diff_btn.click()
                self.assertEqual(page._selected_key, '12')
                self.assertEqual(page.diff_list.count(), 8)
                self.assertTrue(page.del_diff_btn.isEnabled())

                # Switch custom difficulty to fixed mode & set boss HP
                page.mode_combo.setCurrentIndex(1)
                page._set_tier_fixed('boss', 5_000_000)
                page._on_copy_to_all()
                self.assertEqual(page._policy['difficulties']['0']['mode'], 'fixed')
                self.assertEqual(page._policy['difficulties']['0']['boss_fixed'], 5_000_000)

                page.save_policy()
                self.assertTrue((data_dir / 'global_hp.json').is_file())
                self.assertTrue((client_dir / 'global_hp.ini').is_file())
                self.assertEqual(page.badge_sync.text(), '已同步 global_hp.ini')

                # Delete custom difficulty
                page.del_diff_btn.click()
                self.assertEqual(page.diff_list.count(), 7)
                self.assertNotIn('12', page._policy['difficulties'])


if __name__ == '__main__':
    unittest.main()
