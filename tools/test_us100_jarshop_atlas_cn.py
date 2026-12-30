"""Unit tests for tools/us100_jarshop_atlas_cn.py."""

import shutil
import tempfile
import unittest
from pathlib import Path

import sys
sys.path.insert(0, str(Path(__file__).resolve().parent))

import us100_jarshop_atlas_cn as jar_cn
from us100_ui_atlas import digest, index, member, split_img


class JarShopAtlasCNTests(unittest.TestCase):
    def setUp(self):
        self.src_npk = jar_cn.DEFAULT_NPK
        if not self.src_npk.exists():
            self.skipTest(f"missing source NPK: {self.src_npk}")
        self.font_path = jar_cn.resolve_font_path(None)

    def test_dry_run_preserves_geometry_and_untouched_frames(self):
        with tempfile.TemporaryDirectory() as td:
            td_path = Path(td)
            copy_npk = td_path / self.src_npk.name
            shutil.copy2(self.src_npk, copy_npk)
            # If DEFAULT_NPK was already patched during a previous run, copy the clean .bak instead
            bak = jar_cn.DEFAULT_BACKUP_DIR / f"{self.src_npk.name}.bak"
            if bak.exists():
                shutil.copy2(bak, copy_npk)
            orig_sha = digest(copy_npk)
            preview_dir = td_path / "preview"
            backup_dir = td_path / "backup"

            res = jar_cn.apply_localization(copy_npk, backup_dir, self.font_path, preview_dir, dry_run=True)
            self.assertEqual(res["mode"], "dry_run")
            self.assertEqual(digest(copy_npk), orig_sha)
            self.assertTrue((preview_dir / "specialpotshop_00.png").exists())
            self.assertTrue((preview_dir / "specialpotshop_calendar_00.png").exists())

            # Apply and verify round-trip geometry + untouched frames + rollback
            jar_cn.apply_localization(copy_npk, backup_dir, self.font_path, preview_dir=None, dry_run=False)
            self.assertNotEqual(digest(copy_npk), orig_sha)
            self.assertEqual(set(index(copy_npk)), {jar_cn.MAIN_IMG, jar_cn.CAL_IMG})

            orig_main = split_img(member(backup_dir / f"{copy_npk.name}.bak", jar_cn.MAIN_IMG))
            new_main = split_img(member(copy_npk, jar_cn.MAIN_IMG))
            self.assertEqual(len(new_main), len(orig_main))
            for i in range(len(orig_main)):
                self.assertEqual(new_main[i].geometry, orig_main[i].geometry)
            for i in (5, 8, 9, 10, 11):
                self.assertEqual(new_main[i], orig_main[i])

            orig_cal = split_img(member(backup_dir / f"{copy_npk.name}.bak", jar_cn.CAL_IMG))
            new_cal = split_img(member(copy_npk, jar_cn.CAL_IMG))
            self.assertEqual(len(new_cal), len(orig_cal))
            for i in range(len(orig_cal)):
                self.assertEqual(new_cal[i].geometry, orig_cal[i].geometry)

            jar_cn.rollback_localization(copy_npk, backup_dir)
            self.assertEqual(digest(copy_npk), orig_sha)


if __name__ == "__main__":
    unittest.main()
