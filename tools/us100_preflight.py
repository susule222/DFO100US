# -*- coding: utf-8 -*-
"""Preflight, build and storage lifecycle for the US100 development server.

Every check here exists because its absence cost a debugging round:

* the client directory was renamed once and 90 files kept the old literal, so
  the next launch died inside Popen and left the server orphaned;
* `bin\\wireprobe-us100.exe` was twice found older than the source it was
  supposed to contain, so a whole test round measured the previous build —
  `build_server()` now rebuilds it with the project's own Go toolchain
  whenever any source is newer;
* port 7001 was occupied by an orphaned server while a new client pointed at it;
* the database used to live in another project's tree — it is now db100, a
  single file inside this project that the server opens itself (no
  PostgreSQL, no Redis, no storage processes to start or stop).

Read-only by default: `report()` only looks. `build_server()`,
`start_storage()` and `stop_storage()` are the functions that change
anything, and they refuse to touch paths outside this project.
"""
from __future__ import annotations

import hashlib
import json
import pathlib
import socket
import subprocess
import sys
import time

ROOT = pathlib.Path(__file__).resolve().parent.parent
SERVER = ROOT / 'server-us100'
STORAGE = SERVER / 'runtime' / 'storage'
CONFIG = STORAGE / 'local.json'

SERVER_BIN = SERVER / 'bin' / 'wireprobe-us100.exe'
RELEASE_DIR = ROOT / 'runtime' / 'server-release'
RELEASE_POINTER = RELEASE_DIR / 'active.json'
RELEASE_PENDING = RELEASE_DIR / 'switch.pending'
SOURCE_DIRS = [SERVER / 'cmd', SERVER / 'internal']

# Client candidates, in order. The directory was renamed from the first to the
# second; both are accepted so a rename in either direction keeps working.
CLIENT_CANDIDATES = [
    pathlib.Path(r'D:\DNF\client\100US\DFO'),
    pathlib.Path(r'D:\DNF\client\US100'),
    pathlib.Path(r'D:\DNF\客户端\US100'),
]

# Files this project's launchers pass that are NOT derived from the US100 PVF:
# they carry the 90-level reference model's numbers (see each file's own note,
# e.g. configs\us100\rules.bag.json "us100_note"). They are listed here so a
# run never implies these values were recovered from this client.
REFERENCE_MODEL_FILES = [
    'server-us100/configs/us100/rules.bag.json',
    'server-us100/configs/us100/rules.cards.json',
    'server-us100/configs/us100/rules.drop.json',
    'server-us100/configs/us100/rules.experience.json',
    'server-us100/configs/us100/rules.wear.json',
    'server-us100/configs/character-probe.json',
    'server-us100/configs/select-world-probe.json',
    'server-us100/configs/town-entry-probe.json',
    'server-us100/configs/world-probe.json',
    'server-us100/configs/fatigue-probe.json',
    'server-us100/configs/vault.generated.json',
    'server-us100/configs/channel.local34.json',
    'server-us100/configs/account-options.current35.json',
]

OK, WARN, FAIL = 'ok', 'warn', 'fail'


def client_dir() -> pathlib.Path | None:
    override = None
    try:
        import os
        override = os.environ.get('DFO_CLIENT_DIR')
    except Exception:
        override = None
    if override:
        candidate = pathlib.Path(override)
        if candidate.is_dir():
            return candidate
    for candidate in CLIENT_CANDIDATES:
        if candidate.is_dir():
            return candidate
    return None


def client_exe() -> pathlib.Path:
    directory = client_dir()
    return (directory / 'DFO.exe') if directory else CLIENT_CANDIDATES[0] / 'DFO.exe'


def storage_config() -> dict:
    return json.loads(CONFIG.read_text(encoding='utf-8-sig'))


def _listening(host: str, port: int, timeout: float = 0.4) -> bool:
    with socket.socket() as probe:
        probe.settimeout(timeout)
        return probe.connect_ex((host, port)) == 0


def _port_free(host: str, port: int) -> bool:
    with socket.socket() as probe:
        try:
            probe.bind((host, port))
        except OSError:
            return False
    return True


def newest_source_mtime() -> tuple[float, str]:
    newest, where = 0.0, ''
    for base in SOURCE_DIRS:
        for path in base.rglob('*.go'):
            mtime = path.stat().st_mtime
            if mtime > newest:
                newest, where = mtime, str(path.relative_to(ROOT))
    return newest, where


def pinned_release() -> dict | None:
    """Verify the selected official build. Never rebuild through a broken pin."""
    if RELEASE_PENDING.exists():
        raise RuntimeError(f'正式服务端正在切换，禁止启动：{RELEASE_PENDING}')
    try:
        release = json.loads(RELEASE_POINTER.read_bytes())
    except FileNotFoundError:
        if RELEASE_PENDING.exists():
            raise RuntimeError('正式服务端正在切换，禁止启动。')
        return None
    except ValueError as exc:
        raise RuntimeError(f'无法读取正式版本指针：{RELEASE_POINTER}') from exc
    if not isinstance(release, dict) or release.get('version') != 1:
        raise RuntimeError(f'正式版本指针格式无效：{RELEASE_POINTER}')
    target = release.get('target')
    want = release.get('sha256')
    if (not isinstance(target, str) or pathlib.Path(target).resolve() != SERVER_BIN.resolve()
            or not isinstance(want, str) or len(want) != 64
            or any(c not in '0123456789abcdefABCDEF' for c in want)):
        raise RuntimeError(f'正式版本目标或哈希无效：{RELEASE_POINTER}')
    with SERVER_BIN.open('rb') as stream:
        actual = hashlib.file_digest(stream, 'sha256').hexdigest()
    if actual != want.lower():
        raise RuntimeError(f'正式服务端 SHA-256 与发布记录不符：{SERVER_BIN}')
    if RELEASE_PENDING.exists():
        raise RuntimeError('正式服务端正在切换，禁止启动。')
    return release


def _findings() -> list[tuple[str, str]]:
    out: list[tuple[str, str]] = []

    # --- client ---------------------------------------------------------
    directory = client_dir()
    if directory is None:
        out.append((FAIL, 'client directory not found; tried: %s' % ', '.join(str(c) for c in CLIENT_CANDIDATES)))
    else:
        out.append((OK, 'client directory: %s' % directory))
        for name, minimum in (('DFO.exe', 100 * 1024 * 1024), ('Script.pvf', 10 * 1024 * 1024), ('sk.dat', 1024)):
            path = directory / name
            if not path.is_file():
                out.append((FAIL, 'client file missing: %s' % path))
            elif path.stat().st_size < minimum:
                out.append((FAIL, 'client file too small (%d bytes): %s' % (path.stat().st_size, path)))
            else:
                out.append((OK, '%s %.1f MB' % (name, path.stat().st_size / 1024 / 1024)))
        stub = directory / 'NGClient64.aes'
        ours = ROOT / 'ngs_stub' / 'NGClient64.aes'
        if not stub.is_file():
            out.append((FAIL, 'patched NGClient64.aes missing from the client: %s' % stub))
        elif ours.is_file():
            import hashlib
            stub_sha = hashlib.sha256(stub.read_bytes()).hexdigest()
            ours_sha = hashlib.sha256(ours.read_bytes()).hexdigest()
            if stub_sha != ours_sha:
                out.append((WARN, 'client NGClient64.aes (sha256 %s) differs from this project\'s stub (sha256 %s) — run tools/deploy_stub.py --apply'
                            % (stub_sha[:12], ours_sha[:12])))
            else:
                out.append((OK, 'NGClient64.aes matches project build (%d bytes, sha256 %s)' % (stub.stat().st_size, stub_sha[:12])))
        else:
            out.append((OK, 'NGClient64.aes present (%d bytes)' % stub.stat().st_size))
        ini = directory / 'ngs_stub.ini'
        plugins_enabled = '1'
        plugins_dir_cfg = 'plugins'
        net_isolate = '1'
        if ini.is_file():
            text = ini.read_text(encoding='utf-8', errors='replace')
            setting = [ln for ln in text.splitlines() if ln.strip().startswith('5=')]
            if setting and setting[0].split('=')[1].strip() != '0':
                # ord5=1 makes the client allocate an image every frame: the
                # memory went to 22.7 GB before this was found.
                out.append((FAIL, 'ngs_stub.ini has %s — ord5 must be 0 or the client leaks memory' % setting[0].strip()))
            for ln in text.splitlines():
                s = ln.strip()
                if s.startswith('plugins_enabled='):
                    plugins_enabled = s.split('=', 1)[1].strip()
                elif s.startswith('plugins_dir='):
                    plugins_dir_cfg = s.split('=', 1)[1].strip() or 'plugins'
                elif s.startswith('net_isolate='):
                    net_isolate = s.split('=', 1)[1].strip() or '1'
        c_pdir = pathlib.Path(plugins_dir_cfg)
        if not c_pdir.is_absolute():
            c_pdir = directory / c_pdir
        c_dlls = [p.name for p in c_pdir.glob('*.dll') if not p.name.startswith('_')] if c_pdir.is_dir() else []
        s_pdir = ROOT / 'plugins' / 'server'
        s_dlls = [p.name for p in s_pdir.glob('*.dll') if not p.name.startswith('_')] if s_pdir.is_dir() else []
        out.append((OK, 'external DLL plugins: client=%d (enabled=%s), server=%d' % (len(c_dlls), plugins_enabled, len(s_dlls))))
        try:
            import us100_net_isolate as net_iso
            expected_rules = net_iso.expected_rule_names(directory)
            installed_rules = net_iso.list_existing_rules()
            missing_rules = [r for r in expected_rules if r not in installed_rules]
            hosts_ok, _ = net_iso.hosts_sinkhole_active()
            if not missing_rules:
                out.append((OK, 'client-level network isolation active (%d firewall rules, stub net_isolate=%s, browsers unaffected)' % (len(installed_rules), net_isolate)))
            else:
                out.append((WARN, 'client firewall isolation incomplete (missing_rules=%d, stub net_isolate=%s) — run tools/us100_net_isolate.py --apply' % (len(missing_rules), net_isolate)))
            if net_isolate == '0':
                out.append((WARN, 'ngs_stub.ini has net_isolate=0 — in-process client network hooks disabled'))
            if hosts_ok:
                out.append((WARN, 'legacy system hosts sinkhole still blocks DFO/Nexon websites — run as admin: python tools/us100_net_isolate.py --remove-hosts'))
            reg_points, reg_path = net_iso.registry_points_to_client(directory)
            if reg_points:
                out.append((WARN, 'HKCU\\Software\\Neople_DFO\\Path points to %s — redirect it away from US100 so external launchers cannot overwrite this client' % (reg_path,)))
        except Exception:
            pass

    # --- server binary and freshness ------------------------------------
    try:
        release = pinned_release()
    except (OSError, ValueError, RuntimeError) as exc:
        out.append((FAIL, str(exc)))
    else:
        if release is not None:
            out.append((OK, 'server binary matches pinned release: %s' % release.get('revision', release['sha256'][:12])))
        else:
            if not SERVER_BIN.is_file():
                out.append((FAIL, 'server binary missing: %s' % SERVER_BIN))
            else:
                binary_mtime = SERVER_BIN.stat().st_mtime
                source_mtime, where = newest_source_mtime()
                binary_age = SERVER_BIN.stat().st_size
                if source_mtime > binary_mtime:
                    out.append((FAIL, 'server binary is OLDER than the source: %s (newest %s). Rebuild before running.'
                                % (time.strftime('%H:%M:%S', time.localtime(binary_mtime)), where)))
                else:
                    out.append((OK, 'server binary is newer than every source file (%d bytes)' % binary_age))

    # --- ports ----------------------------------------------------------
    ch_host, ch_port = '0.0.0.0', 7001
    ch_cfg = SERVER / 'configs' / 'us100' / 'channel.json'
    if ch_cfg.is_file():
        try:
            listen_val = json.loads(ch_cfg.read_text(encoding='utf-8')).get('Listen', '')
            if ':' in listen_val:
                h, p = listen_val.rsplit(':', 1)
                ch_host, ch_port = h, int(p)
        except Exception:
            pass
    if not _port_free(ch_host, ch_port):
        out.append((FAIL, '%s:%d is already in use (orphaned server?) — stop it first' % (ch_host, ch_port)))
    else:
        out.append((OK, '%s:%d is free' % (ch_host, ch_port)))

    # --- storage (db100 single file) ------------------------------------
    try:
        config = storage_config()
    except Exception as exc:
        out.append((FAIL, 'storage config unreadable: %r' % (exc,)))
        return out
    db_path = pathlib.Path(config.get('db_path', '') or (SERVER / 'runtime' / 'us100.db'))
    if not str(db_path).lower().startswith(str(ROOT).lower()):
        out.append((FAIL, 'database file lives outside this project: %s' % db_path))
    elif db_path.is_file():
        out.append((OK, 'db100 database: %s (%.1f KB)' % (db_path, db_path.stat().st_size / 1024)))
    else:
        out.append((OK, 'db100 database will be created on first open: %s' % db_path))
    seed_path = pathlib.Path(config.get('seed_path', '') or (SERVER / 'runtime' / 'us100_seed.json'))
    if seed_path.is_file():
        out.append((OK, 'db100 seed present: %s' % seed_path.name))
    else:
        out.append((WARN, 'db100 seed missing (fresh empty database): %s' % seed_path))

    # --- running instances ----------------------------------------------
    for image in ('wireprobe-us100.exe', 'DFO.exe'):
        listing = subprocess.run(['tasklist', '/FI', 'IMAGENAME eq %s' % image, '/NH'],
                                 capture_output=True, text=True, errors='replace')
        if image.lower() in (listing.stdout or '').lower():
            out.append((WARN, '%s is already running' % image))

    # --- versions -------------------------------------------------------
    if sys.version_info < (3, 10):
        out.append((FAIL, 'python %d.%d is too old (3.10+)' % sys.version_info[:2]))
    else:
        out.append((OK, 'python %d.%d.%d' % sys.version_info[:3]))

    # --- provenance -----------------------------------------------------
    reference = [rel for rel in REFERENCE_MODEL_FILES if (ROOT / rel).is_file()]
    if reference:
        out.append((WARN, '%d config files carry the 90-level reference model, not US100-recovered values: %s'
                    % (len(reference), ', '.join(reference[:4]) + ('...' if len(reference) > 4 else ''))))
    return out


def report() -> bool:
    findings = _findings()
    for level, message in findings:
        print('[%s] %s' % ({OK: ' ok ', WARN: 'warn', FAIL: 'FAIL'}[level], message), flush=True)
    failures = [m for level, m in findings if level == FAIL]
    print('\n%d check(s), %d failure(s)' % (len(findings), len(failures)), flush=True)
    return not failures


GO_BIN = ROOT / 'tools' / 'go' / 'bin' / 'go.exe'


def build_server() -> None:
    """Rebuild bin\\wireprobe-us100.exe with the project's own Go toolchain.

    Skipped when the binary is already newer than every source file, so the
    usual start pays no compile time. For a pinned official release, only
    the chosen SHA-256 is accepted and development source mtimes are ignored.
    """
    release = pinned_release()
    if release is not None:
        print('using pinned official release %s (development sources do not trigger rebuild)' %
              release.get('revision', release['sha256'][:12]), flush=True)
        return
    if SERVER_BIN.is_file():
        source_mtime, _ = newest_source_mtime()
        if source_mtime <= SERVER_BIN.stat().st_mtime:
            print('server binary is up to date', flush=True)
            return
    if not GO_BIN.is_file():
        raise RuntimeError('project Go toolchain missing: %s' % GO_BIN)
    env = dict(__import__('os').environ)
    env['PATH'] = str(GO_BIN.parent) + __import__('os').pathsep + env.get('PATH', '')
    env['GOPATH'] = str(ROOT / 'tools' / 'gopath')
    env['GOCACHE'] = str(ROOT / 'tools' / 'gocache')
    print('building server binary...', flush=True)
    SERVER_BIN.parent.mkdir(parents=True, exist_ok=True)
    result = subprocess.run([str(GO_BIN), 'build', '-o', str(SERVER_BIN), './cmd/wireprobe'],
                            cwd=str(SERVER), env=env, capture_output=True, text=True,
                            errors='replace', timeout=600)
    if result.returncode != 0:
        raise RuntimeError('server build failed: %s' % ((result.stderr or '').strip()[-800:]))
    print('server binary built: %s' % SERVER_BIN, flush=True)


def start_storage() -> None:
    """db100 storage: a single file the server opens itself.

    PostgreSQL and Redis are gone from this project; what is left to "start"
    is a sanity check that the database path is usable and inside the project.
    """
    config = storage_config()
    db_path = pathlib.Path(config.get('db_path', '') or (SERVER / 'runtime' / 'us100.db'))
    if not str(db_path).lower().startswith(str(ROOT).lower()):
        raise RuntimeError('database file is outside this project: %s' % db_path)
    db_path.parent.mkdir(parents=True, exist_ok=True)
    if db_path.is_file():
        print('db100 database ready: %s (%.1f KB)' % (db_path, db_path.stat().st_size / 1024), flush=True)
    else:
        print('db100 database will be created on first open: %s' % db_path, flush=True)


def stop_storage() -> None:
    """db100 storage has no processes; the database is a file."""
    print('db100 storage: nothing to stop (single-file database)', flush=True)


if __name__ == '__main__':
    if '--start-storage' in sys.argv:
        start_storage()
    elif '--stop-storage' in sys.argv:
        stop_storage()
    else:
        raise SystemExit(0 if report() else 1)
