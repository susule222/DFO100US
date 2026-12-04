"""Offline regression for the shared PVF identity and canonical gateway entry point."""
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

HERE = Path(__file__).resolve().parent
sys.path[:0] = [str(HERE), str(HERE.parent)]
import atelier_runtime as rt
import live_resources as lr


class CatalogStartupChecks(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix='us100-catalog-test-')
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.data = self.root / 'runtime' / 'atelier-data'
        self.cfg = self.root / 'server-us100' / 'configs' / 'us100'
        self.cache = self.root / 'runtime' / 'mod-pvf-cache'
        self.client = self.root / 'client'
        self.generation = self.data / 'catalog1'
        for folder in (self.generation, self.cfg, self.client, self.cache):
            folder.mkdir(parents=True, exist_ok=True)
        self.pvf = self.client / 'Script.pvf'
        self.pvf.write_bytes(b'current Script.pvf')
        for name in rt.INPUTS:
            (self.cfg / name).write_bytes(name.encode())
        for name in rt.OUTPUTS:
            (self.generation / name).write_bytes(name.encode())
        for module, key, value in ((rt, 'BASE', self.cfg), (rt, 'DATA', self.data),
                                   (rt, 'MOD_CACHE', self.cache),
                                   (lr, 'INDEX_PATH', self.data / 'pvf-index.json')):
            patcher = patch.object(module, key, value)
            patcher.start()
            self.addCleanup(patcher.stop)
        self.fp = lr.pvf_fingerprint(self.pvf)
        self.meta = {'generation': self.generation.name, 'inputs': rt.inputs(), 'pvf': self.fp}
        self.pointer = self.data / 'current.json'
        self.write(self.pointer, self.meta)

    def write(self, path, value):
        path.write_text(json.dumps(value), encoding='utf-8')

    def test_matching_catalog_and_legacy_path_size_mtime(self):
        self.assertEqual(rt.gateway_current(self.pvf), self.generation)
        self.assertTrue(lr.is_catalog_synced(self.fp))
        self.meta['pvf'] = {k: self.fp[k] for k in ('path', 'size', 'mtime_ns')}
        self.write(self.pointer, self.meta)
        self.assertEqual(rt.gateway_current(self.pvf), self.generation)

    def test_stale_or_manual_catalog_is_not_adopted(self):
        other = self.client / 'Preview.pvf'
        shutil.copy2(self.pvf, other)
        self.assertEqual(rt.gateway_current(self.pvf), self.generation)
        with self.assertRaisesRegex(ValueError, '不对应当前客户端'):
            rt.gateway_current(other)
        self.pvf.write_bytes(b'changed merged client PVF')
        self.assertFalse(lr.is_catalog_synced(lr.pvf_fingerprint(self.pvf)))
        with self.assertRaisesRegex(ValueError, '不对应当前客户端'):
            rt.gateway_current(self.pvf)

    def test_incomplete_catalog_and_cached_entry_do_not_activate(self):
        self.write(lr.INDEX_PATH, {self.fp['key']: self.meta})
        (self.generation / 'loot.json').unlink()
        self.assertEqual(rt.current(), self.generation)  # existing UI stays usable
        self.assertFalse(lr.is_catalog_synced(self.fp))
        self.assertIsNone(lr.try_fast_activate(self.fp))
        with self.assertRaisesRegex(ValueError, 'loot.json'):
            rt.gateway_current(self.pvf)
        (self.generation / 'loot.json').write_bytes(b'')
        with self.assertRaisesRegex(ValueError, 'loot.json'):
            rt.gateway_current(self.pvf)

    def test_cached_generation_matches_exact_pvf_before_publishing(self):
        self.write(lr.INDEX_PATH, {self.fp['key']: self.meta})
        self.pointer.unlink()
        self.assertEqual(lr.try_fast_activate(self.fp), self.meta)
        self.assertEqual(rt.gateway_current(self.pvf), self.generation)
        self.pointer.unlink()
        self.pvf.write_bytes(b'another PVF')
        self.assertIsNone(lr.try_fast_activate(self.fp))
        self.assertFalse(self.pointer.exists())

    def test_builtin_fallback_only_without_known_active_mod_pvf(self):
        self.pointer.unlink()
        self.assertIsNone(rt.gateway_current(self.pvf))
        self.write(self.cache / 'state.json', {'applied_pvf_sha256': 'present'})
        with self.assertRaisesRegex(ValueError, '缺少全量目录'):
            rt.gateway_current(self.pvf)
        (self.cache / 'state.json').unlink()
        (self.cache / 'baseline').mkdir()
        (self.cache / 'baseline' / 'Script.pvf').write_bytes(b'not the current PVF')
        with self.assertRaisesRegex(ValueError, '与 Mod 基线不一致'):
            rt.gateway_current(self.pvf)

    def test_matching_index_does_not_hide_unrecorded_or_changed_mod_pvf(self):
        baseline = self.cache / 'baseline'
        baseline.mkdir()
        (baseline / 'Script.pvf').write_bytes(b'original PVF')
        with self.assertRaisesRegex(ValueError, '无法确认此前操作完整提交'):
            rt.gateway_current(self.pvf)

        import hashlib
        digest = hashlib.sha256(self.pvf.read_bytes()).hexdigest()
        self.write(self.cache / 'state.json', {'applied_pvf_sha256': digest})
        self.assertEqual(rt.gateway_current(self.pvf), self.generation)

        # Even a new valid catalog cannot substitute for a mismatched recorded
        # Mod installation (e.g. the user put another Script.pvf back).
        self.pvf.write_bytes(b'other PVF but index was regenerated')
        self.meta['pvf'] = lr.pvf_fingerprint(self.pvf)
        self.write(self.pointer, self.meta)
        with self.assertRaisesRegex(ValueError, '与已应用的 Mod 状态不一致'):
            rt.gateway_current(self.pvf)

    def test_pending_transaction_and_broken_metadata_block_startup(self):
        pending = self.cache / rt.PENDING_MOD_TRANSACTION
        pending.mkdir()
        with self.assertRaisesRegex(ValueError, 'Mod 事务尚未完成'):
            rt.gateway_current(self.pvf)
        pending.rmdir()
        self.write(self.pointer, None)
        with self.assertRaisesRegex(ValueError, 'current.json'):
            rt.gateway_current(self.pvf)
        self.meta['generation'] = '../outside'
        self.write(self.pointer, self.meta)
        with self.assertRaisesRegex(ValueError, '有效的 generation'):
            rt.gateway_current(self.pvf)

    def test_force_flag_cannot_bypass_startup_guard(self):
        # Run the real launcher entry point in a minimal isolated tree. The
        # stub deliberately fails if a stale catalog reaches build/storage.
        tools = self.root / 'tools'
        tools.mkdir()
        for name in ('us100_interactive.py', 'atelier_runtime.py'):
            shutil.copyfile(HERE.parent / name, tools / name)
        (tools / 'us100_preflight.py').write_text(
            'from pathlib import Path\n'
            'ROOT = Path(__file__).resolve().parents[1]\n'
            'def client_exe(): return ROOT / "client" / "DFO.exe"\n'
            'def build_server(): raise AssertionError("UNEXPECTED BUILD")\n'
            'def start_storage(): raise AssertionError("UNEXPECTED STORAGE")\n',
            encoding='utf-8')
        self.pvf.write_bytes(b'changed before starting the server')
        result = subprocess.run(
            [sys.executable, str(tools / 'us100_interactive.py'), '--no-client', '--force'],
            cwd=self.root, capture_output=True, encoding='utf-8', timeout=10)
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertIn('PVF 目录预检失败，未启动网关', result.stdout)
        self.assertIn('不对应当前客户端', result.stdout)
        self.assertNotIn('UNEXPECTED', result.stdout + result.stderr)
        self.assertFalse((self.root / 'runtime' / 'interactive').exists())


if __name__ == '__main__':
    unittest.main()
