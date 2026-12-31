# -*- coding: utf-8 -*-
"""Start only the game client, against the server that is already running.

The launcher normally starts both, but a client can only run one instance at a
time and the game protects its own process: when an old window is still open the
full launcher cannot bring up a new one, and nothing here can close it. So the
server is started on its own (us100_interactive.py --no-client) and this script
brings up the client against it, reading the address the running server actually
bound from runtime/interactive/ready.json.

Usage: python tools/us100_client.py
"""
import json
import os
import pathlib
import socket
import subprocess
import sys
import time
from datetime import datetime

sys.stdout.reconfigure(encoding='utf-8', errors='replace')
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
import us100_preflight as preflight  # noqa: E402

ROOT = preflight.ROOT
READY = ROOT / 'runtime' / 'interactive' / 'ready.json'


def running_clients():
    out = subprocess.run(['tasklist', '/FI', 'IMAGENAME eq DFO.exe', '/NH'],
                         capture_output=True, text=True, errors='replace')
    return [l for l in out.stdout.splitlines() if 'DFO.exe' in l]


def _listening(host, port, timeout=0.6):
    with socket.socket() as sock:
        sock.settimeout(timeout)
        return sock.connect_ex((host, int(port))) == 0


def _maybe_stop_server_after_exit(force_stop: bool, launcher_managed: bool, grace_seconds: float = 1.0):
    """Gracefully stop the local gateway after DFO.exe exits when managed by the launcher."""
    if not (force_stop or launcher_managed):
        return None
    atelier_dir = str(ROOT / 'tools' / 'atelier')
    if atelier_dir not in sys.path:
        sys.path.insert(0, atelier_dir)
    import core as _core
    if not force_stop and not _core.auto_stop_server_on_exit():
        print('auto-stop server on game exit is disabled; leaving local server running.', flush=True)
        return None
    if grace_seconds > 0:
        time.sleep(grace_seconds)
    if _core.client_up():
        print('a new DFO.exe process is running; skipping automatic server shutdown.', flush=True)
        return None
    if _core.gateway() is None:
        return None
    try:
        msg = _core.stop_server()
        print('auto-stopped local server after game exit: %s' % msg, flush=True)
        return msg
    except Exception as exc:
        print('warning: failed to auto-stop local server after game exit: %s' % exc, flush=True)
        return None


def main():
    mode = '3'
    override_host = ''
    override_port = ''
    force_stop_on_exit = '--stop-server-on-exit' in sys.argv
    launcher_managed = '--launcher-managed' in sys.argv
    if '--mode' in sys.argv:
        idx = sys.argv.index('--mode')
        if idx + 1 < len(sys.argv) and sys.argv[idx + 1] in ('3', '13'):
            mode = sys.argv[idx + 1]
    if '--host' in sys.argv:
        idx = sys.argv.index('--host')
        if idx + 1 < len(sys.argv):
            override_host = sys.argv[idx + 1].strip()
    if '--port' in sys.argv:
        idx = sys.argv.index('--port')
        if idx + 1 < len(sys.argv):
            override_port = sys.argv[idx + 1].strip()
    if override_host:
        state = {'account': ''}
        host = override_host
        port = override_port or '7001'
        ch_host = override_host
        ch_port = override_port or '7001'
        ch_addr = '%s:%s' % (ch_host, ch_port)
        state['address'] = '%s:%s' % (host, port)
    else:
        if not READY.exists():
            print('no running server: %s is missing' % READY)
            print('start the server first (启动服务端.cmd, or us100_interactive.py 3 <style> --no-client)')
            return 1
        state = json.loads(READY.read_text(encoding='utf-8'))
        adv = str(state.get('advertise_host') or '').strip()
        host, port = state['address'].rsplit(':', 1)
        if host == '0.0.0.0':
            host = adv or '127.0.0.1'
        ch_addr = state.get('channel_refresh_address') or '127.0.0.1:7001'
        ch_host, ch_port = ch_addr.rsplit(':', 1)
        if ch_host == '0.0.0.0':
            ch_host = adv or '127.0.0.1'
            ch_addr = '%s:%s' % (ch_host, ch_port)
    old = running_clients()
    if old:
        # Not an error of this script's own making: the game refuses to run two
        # instances, and its process cannot be terminated from outside.
        print('a game client is already running — close that window first:')
        for line in old:
            print('  ' + line.strip())
        return 1
    try:
        import fix_channel_select_ui as _fcu
        applied_msg = _fcu.apply_staged_if_pending()
        if applied_msg:
            print(applied_msg, flush=True)
    except Exception as exc:
        print('warning: staged channel UI fix skipped: %s' % exc, flush=True)
    try:
        import deploy_stub as _dstub
        stub_msg = _dstub.apply_staged_if_pending()
        if stub_msg:
            print(stub_msg, flush=True)
    except Exception as exc:
        print('warning: staged NGClient64 stub skipped: %s' % exc, flush=True)
    try:
        import localize_event_tooltips as _let
        applied_msg = _let.apply_staged_if_pending()
        if applied_msg:
            print(applied_msg, flush=True)
    except Exception as exc:
        print('warning: staged event tooltip localization skipped: %s' % exc, flush=True)
    try:
        import fix_event_detail_ui as _fed
        applied_msg = _fed.apply_staged_if_pending()
        if applied_msg:
            print(applied_msg, flush=True)
    except Exception as exc:
        print('warning: staged event detail UI fix skipped: %s' % exc, flush=True)
    try:
        import us100_localize_events_ui as _leu
        applied_msg = _leu.apply_staged_if_pending()
        if applied_msg:
            print(applied_msg, flush=True)
    except Exception as exc:
        print('warning: staged event UI localization skipped: %s' % exc, flush=True)
    try:
        import fix_seria_event_npcs as _fsn
        applied_msg = _fsn.apply_staged_if_pending()
        if applied_msg:
            print(applied_msg, flush=True)
    except Exception as exc:
        print('warning: staged Seria event NPCs fix skipped: %s' % exc, flush=True)
    try:
        import fix_event612_summer_pvf as _fe612
        applied_msg = _fe612.apply_staged_if_pending()
        if applied_msg:
            print(applied_msg, flush=True)
    except Exception as exc:
        print('warning: staged Event 612 Summer Attendance fix skipped: %s' % exc, flush=True)
    exe = preflight.client_exe()
    child_env = os.environ.copy()
    try:
        atelier_dir = str(ROOT / 'tools' / 'atelier')
        if atelier_dir not in sys.path:
            sys.path.insert(0, atelier_dir)
        import core as _core
        hp_cfg, hp_exists = _core.load_global_hp()
        if hp_exists:
            ini_path = _core.sync_global_hp_ini(hp_cfg, client_dir=exe.parent)
            if ini_path is not None:
                child_env['US100_GLOBAL_HP_INI'] = str(ini_path)
        else:
            default_ini = exe.parent / 'global_hp.ini'
            if default_ini.is_file():
                child_env['US100_GLOBAL_HP_INI'] = str(default_ini)
    except Exception as exc:
        print('warning: global HP INI sync skipped: %s' % exc, flush=True)
    if mode == '3':
        if not _listening(ch_host, ch_port):
            print('channel directory server is not listening at %s:%s' % (ch_host, ch_port))
            return 1
        payload = '3?%s?%s?probe?00000000000000000000000000000000?0?0?30?0?0?0' % (ch_host, ch_port)
    else:
        payload = '13?%s?%s?probe?00000000000000000000000000000000?0?0?30?0?0?0' % (host, port)
    print('client %s' % exe)
    print('payload %s' % payload)
    log_path = READY.parent / 'client-launch.jsonl'
    with log_path.open('a', encoding='utf-8') as log:
        started = time.monotonic()
        client = subprocess.Popen([str(exe), payload], cwd=str(exe.parent), env=child_env)
        print(json.dumps({'time': datetime.now().astimezone().isoformat(), 'event': 'start',
                          'pid': client.pid, 'exe': str(exe), 'mode': mode,
                          'account': state.get('account', ''),
                          'address': state['address'], 'channel_refresh_address': ch_addr}),
              file=log, flush=True)
        code = client.wait()
        status = '0x%08X' % (code & 0xffffffff)
        print(json.dumps({'time': datetime.now().astimezone().isoformat(), 'event': 'exit',
                          'pid': client.pid, 'code': status,
                          'seconds': round(time.monotonic() - started, 1)}), file=log)
    print('DFO.exe exited with %s. Log: %s' % (status, log_path))
    if not override_host:
        _maybe_stop_server_after_exit(force_stop_on_exit, launcher_managed)
    return 1 if code else 0


if __name__ == '__main__':
    sys.exit(main())
