"""Undo journal for Mod Workshop file and state updates."""
from pathlib import Path
import os
import shutil
import tempfile

from atelier_runtime import PENDING_MOD_TRANSACTION
import core


class ModTransaction:
    def __init__(self, cache_root):
        self.folder = cache_root / PENDING_MOD_TRANSACTION
        self.journal = self.folder / 'undo.json'
        self.entries = {}

    def __enter__(self):
        try:
            self.folder.mkdir()
        except FileExistsError as exc:
            raise RuntimeError(f'有未完成的 Mod 事务，请先检查恢复记录：{self.journal}') from exc
        return self

    def track(self, dst):
        dst = dst.absolute()
        key = os.path.normcase(str(dst))
        if key in self.entries:
            return
        if dst.is_symlink() or (dst.exists() and not dst.is_file()):
            raise ValueError(f'Mod 目标不是普通文件：{dst}')
        entry = {'target': str(dst)}
        if dst.is_file():
            backup = self.folder / f'{len(self.entries):06d}.bak'
            initial = dst.stat()
            shutil.copy2(dst, backup)
            entry.update(backup=backup.name, sha256=core.digest(backup),
                         mtime_ns=initial.st_mtime_ns)
            if backup.stat().st_mtime_ns != initial.st_mtime_ns or core.digest(dst) != entry['sha256']:
                raise RuntimeError(f'Mod 操作前的备份校验失败：{dst}')
        # Persist the previous file identity before exposing any changes.
        core.atomic(self.journal, {'files': [*self.entries.values(), entry]})
        self.entries[key] = entry

    def copy(self, src, dst, expected_sha=None):
        self.track(dst)
        want = expected_sha or core.digest(src)
        core.file_copy(src, dst)
        if core.digest(dst) != want:
            raise RuntimeError(f'Mod 文件写入后校验失败：{dst}')

    def unlink(self, dst):
        self.track(dst)
        dst.unlink(missing_ok=True)

    def json(self, dst, value):
        self.track(dst)
        core.atomic(dst, value)

    def _restore(self, entry):
        dst = Path(entry['target'])
        sha = entry.get('sha256')
        if sha is None:
            if dst.exists():
                dst.unlink()
            return
        if dst.is_file() and dst.stat().st_mtime_ns == entry['mtime_ns'] and core.digest(dst) == sha:
            return
        backup = self.folder / entry['backup']
        if core.digest(backup) != sha:
            raise RuntimeError(f'回滚副本校验失败：{backup}')
        # Preserve the previous mtime as well as its bytes, so the previous
        # PVF generation is still valid after rolling back a failed apply.
        dst.parent.mkdir(parents=True, exist_ok=True)
        with tempfile.NamedTemporaryFile(dir=dst.parent, delete=False, suffix='.part') as f:
            tmp = Path(f.name)
        try:
            shutil.copy2(backup, tmp)
            tmp.replace(dst)
        finally:
            tmp.unlink(missing_ok=True)
        if dst.stat().st_mtime_ns != entry['mtime_ns'] or core.digest(dst) != sha:
            raise RuntimeError(f'Mod 文件回滚后校验失败：{dst}')

    def __exit__(self, exc_type, exc, tb):
        if exc_type is not None:
            failures = []
            for entry in reversed(list(self.entries.values())):
                try:
                    self._restore(entry)
                except Exception as rollback_error:
                    failures.append(f"{entry['target']}：{rollback_error}")
            if failures:
                raise RuntimeError(f'Mod 操作失败：{exc}；部分回滚未完成：'
                                   + '；'.join(failures)
                                   + f'。已保留恢复副本与记录：{self.journal}') from exc
        # Delete only this operation's staging files, not live resources or
        # the long-lived original backups. On interruption the pending marker
        # remains, so the gateway cannot start on a partial install.
        try:
            shutil.rmtree(self.folder)
        except OSError as cleanup_error:
            status = '已提交' if exc_type is None else '已回滚'
            raise RuntimeError(f'Mod 操作{status}，但事务目录未清理：{self.folder}：{cleanup_error}') from (exc or cleanup_error)
        return False
