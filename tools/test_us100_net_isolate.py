# -*- coding: utf-8 -*-
import ipaddress
import pathlib
import sys
import tempfile
import unittest

TOOLS_DIR = pathlib.Path(__file__).resolve().parent
if str(TOOLS_DIR) not in sys.path:
    sys.path.insert(0, str(TOOLS_DIR))

import us100_net_isolate as iso


def _in_ranges(addr_str: str, ranges: list[str]) -> bool:
    addr = ipaddress.ip_address(addr_str)
    for r in ranges:
        s, e = r.split('-', 1)
        if int(ipaddress.ip_address(s)) <= int(addr) <= int(ipaddress.ip_address(e)):
            return True
    return False


class NetIsolateTests(unittest.TestCase):
    def test_public_ranges_exclude_loopback_and_lan_and_block_public(self):
        v4, v6 = iso.compute_public_ranges()
        self.assertGreater(len(v4), 0)
        self.assertGreater(len(v6), 0)

        for allowed in ('127.0.0.1', '127.255.255.254', '10.0.0.1', '172.16.0.1', '172.31.255.254', '192.168.1.100', '169.254.10.20'):
            self.assertFalse(_in_ranges(allowed, v4), f'local IPv4 {allowed} must NOT be blocked')
        for blocked in ('1.1.1.1', '8.8.8.8', '11.0.0.1', '126.255.255.254', '128.0.0.1', '172.15.255.255', '172.32.0.1', '192.167.255.255', '192.169.0.1', '203.0.113.5'):
            self.assertTrue(_in_ranges(blocked, v4), f'public IPv4 {blocked} MUST be blocked')

        for allowed in ('::1', 'fc00::1', 'fd12:3456::1', 'fe80::1'):
            self.assertFalse(_in_ranges(allowed, v6), f'local IPv6 {allowed} must NOT be blocked')
        for blocked in ('2001:4860:4860::8888', '2606:4700:4700::1111', '2400:da00::1', 'ff02::1'):
            self.assertTrue(_in_ranges(blocked, v6), f'public IPv6 {blocked} MUST be blocked')

    def test_hosts_sinkhole_idempotent_and_reversible(self):
        with tempfile.TemporaryDirectory() as td:
            hosts = pathlib.Path(td) / 'hosts'
            original = '# User comment\n192.168.1.50 nas.local\n'
            hosts.write_text(original, encoding='utf-8')

            count = iso.apply_hosts_sinkhole(hosts)
            self.assertEqual(count, len(iso.SINKHOLE_DOMAINS))
            ok, matched = iso.hosts_sinkhole_active(hosts)
            self.assertTrue(ok)
            self.assertEqual(matched, len(iso.SINKHOLE_DOMAINS))

            # Re-applying is idempotent (no duplicate marker blocks).
            iso.apply_hosts_sinkhole(hosts)
            txt = hosts.read_text(encoding='utf-8')
            self.assertEqual(txt.count(iso.HOSTS_BEGIN), 1)
            self.assertEqual(txt.count(iso.HOSTS_END), 1)
            self.assertIn('192.168.1.50 nas.local', txt)

            # Removing restores original entries cleanly.
            self.assertTrue(iso.remove_hosts_sinkhole(hosts))
            ok_after, matched_after = iso.hosts_sinkhole_active(hosts)
            self.assertFalse(ok_after)
            self.assertEqual(matched_after, 0)
            self.assertEqual(hosts.read_text(encoding='utf-8').replace('\r\n', '\n'), original)

    def test_discover_client_targets_modes(self):
        with tempfile.TemporaryDirectory() as td:
            cdir = pathlib.Path(td)
            targets = dict((exe.name.lower(), mode) for _, exe, mode in iso.discover_client_targets(cdir))
            self.assertEqual(targets['dfo.exe'], 'public')
            self.assertEqual(targets['cef.exe'], 'all')
            self.assertEqual(targets['awesomium_process.exe'], 'all')
            self.assertEqual(targets['neoplelauncher.exe'], 'all')
            self.assertEqual(targets['launcherupdator.exe'], 'all')
            self.assertEqual(targets['7z.exe'], 'all')
            rules = iso.expected_rule_names(cdir)
            self.assertIn('US100-Isolate-dfo.exe-dns-udp', rules)
            self.assertIn('US100-Isolate-dfo.exe-dns-tcp', rules)
            self.assertIn('US100-Isolate-cef.exe-all', rules)
            self.assertIn('US100-Isolate-awesomium_process.exe-all', rules)

    def test_verify_status_does_not_require_hosts_sinkhole(self):
        orig_profiles = iso.firewall_profiles_enabled
        orig_rules = iso.list_existing_rules
        try:
            iso.firewall_profiles_enabled = lambda: {'Domain': True, 'Private': True, 'Public': True}
            with tempfile.TemporaryDirectory() as td:
                cdir = pathlib.Path(td)
                iso.list_existing_rules = lambda: iso.expected_rule_names(cdir)
                hosts = pathlib.Path(td) / 'hosts'
                hosts.write_text('# clean hosts\n', encoding='utf-8')
                st = iso.verify_status(cdir, hosts_path=hosts)
                self.assertTrue(st['ok'])
                self.assertFalse(st['hosts_ok'])
        finally:
            iso.firewall_profiles_enabled = orig_profiles
            iso.list_existing_rules = orig_rules

    def test_ngs_stub_blocks_public_and_allows_loopback(self):
        import os
        import subprocess
        import sys

        if sys.maxsize <= 2 ** 32:
            self.skipTest('x64 Windows only')
        aes_path = pathlib.Path(__file__).resolve().parent.parent / 'ngs_stub' / 'NGClient64.aes'
        if not aes_path.is_file():
            self.skipTest('NGClient64.aes not built')

        child_code = """
import ctypes, ctypes.wintypes as wt, socket, struct, sys

srv = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
srv.bind(('127.0.0.1', 0))
srv.listen(1)
port = srv.getsockname()[1]

# Preload urlmon/wininet/shell32; deliberately leave winhttp/dnsapi unloaded until AFTER NGClient64.aes
# so LdrRegisterDllNotification late-hooking is exercised too.
urlmon = ctypes.WinDLL('urlmon')
ctypes.WinDLL('wininet')
shell32 = ctypes.WinDLL('shell32')
ctypes.WinDLL(sys.argv[1])

winhttp = ctypes.WinDLL('winhttp')
dnsapi = ctypes.WinDLL('dnsapi')

cli = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
cli.settimeout(3.0)
cli.connect(('127.0.0.1', port))
conn, _ = srv.accept()
conn.sendall(b'OK')
assert cli.recv(16) == b'OK'
cli.close()
conn.close()
srv.close()

pub = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
pub.settimeout(2.0)
try:
    pub.connect(('8.8.8.8', 53))
    raise AssertionError('8.8.8.8 connect unexpectedly succeeded')
except OSError as exc:
    assert exc.winerror == 10013, f'expected 10013, got {exc!r}'
finally:
    pub.close()

for blocked_port in (53, 18999):
    lp = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    lp.settimeout(1.0)
    try:
        lp.connect(('127.0.0.1', blocked_port))
        raise AssertionError(f'127.0.0.1:{blocked_port} unexpectedly allowed')
    except OSError as exc:
        assert exc.winerror == 10013, f'expected 10013 on port {blocked_port}, got {exc!r}'
    finally:
        lp.close()

try:
    socket.getaddrinfo('www.google.com', 80)
    raise AssertionError('public DNS lookup unexpectedly succeeded')
except socket.gaierror as exc:
    assert exc.errno in (11001, 11004), f'unexpected gaierror: {exc!r}'

assert socket.getaddrinfo('127.0.0.1', 80)
assert socket.getaddrinfo('localhost', 80)
assert socket.getaddrinfo('192.168.1.5', 80)

ws2 = ctypes.WinDLL('ws2_32')
ws2.GetAddrInfoExW.argtypes = [
    ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_uint32, ctypes.c_void_p,
    ctypes.c_void_p, ctypes.POINTER(ctypes.c_void_p), ctypes.c_void_p,
    ctypes.c_void_p, ctypes.c_void_p, ctypes.c_void_p,
]
ws2.GetAddrInfoExW.restype = ctypes.c_int
ws2.FreeAddrInfoExW.argtypes = [ctypes.c_void_p]
res_ex = ctypes.c_void_p()
rc_pub = ws2.GetAddrInfoExW('www.dfoneople.com', None, 12, None, None, ctypes.byref(res_ex), None, None, None, None)
assert rc_pub == 11001, f'expected 11001 from GetAddrInfoExW, got {rc_pub}'
rc_loc = ws2.GetAddrInfoExW('127.0.0.1', None, 12, None, None, ctypes.byref(res_ex), None, None, None, None)
assert rc_loc == 0 and res_ex.value, f'expected loopback GetAddrInfoExW ok, got rc={rc_loc}'
ws2.FreeAddrInfoExW(res_ex)

ws2.WSAIoctl.argtypes = [
    ctypes.c_size_t, ctypes.c_uint32, ctypes.c_void_p, ctypes.c_uint32,
    ctypes.c_void_p, ctypes.c_uint32, ctypes.POINTER(ctypes.c_uint32),
    ctypes.c_void_p, ctypes.c_void_p,
]
ws2.WSAIoctl.restype = ctypes.c_int
ws2.WSAGetLastError.argtypes = []
ws2.WSAGetLastError.restype = ctypes.c_int
s_tmp = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
try:
    wsaid_connectex = bytes.fromhex('b907a225f3dd60468ee976e58c74063e')
    guid_buf = ctypes.create_string_buffer(wsaid_connectex, 16)
    p_connectex = ctypes.c_void_p()
    cb_ret = ctypes.c_uint32()
    rc_ctl = ws2.WSAIoctl(
        s_tmp.fileno(), 0xC8000006, guid_buf, 16,
        ctypes.byref(p_connectex), ctypes.sizeof(p_connectex),
        ctypes.byref(cb_ret), None, None,
    )
    assert rc_ctl == 0 and p_connectex.value, f'WSAIoctl ConnectEx failed: {rc_ctl}'
    fn_cex = ctypes.WINFUNCTYPE(
        ctypes.c_int, ctypes.c_size_t, ctypes.c_void_p, ctypes.c_int,
        ctypes.c_void_p, ctypes.c_uint32, ctypes.POINTER(ctypes.c_uint32), ctypes.c_void_p,
    )(p_connectex.value)
    sa_pub = struct.pack('!HH4s8x', socket.htons(socket.AF_INET), 443, socket.inet_aton('8.8.8.8'))
    sa_buf = ctypes.create_string_buffer(sa_pub, 16)
    sent = ctypes.c_uint32()
    ok_cex = fn_cex(s_tmp.fileno(), sa_buf, 16, None, 0, ctypes.byref(sent), None)
    assert ok_cex == 0 and ws2.WSAGetLastError() == 10013, f'expected ConnectEx 10013, got ok={ok_cex} err={ws2.WSAGetLastError()}'
finally:
    s_tmp.close()

dnsapi.DnsQuery_W.argtypes = [
    ctypes.c_wchar_p, ctypes.c_ushort, ctypes.c_uint32, ctypes.c_void_p,
    ctypes.POINTER(ctypes.c_void_p), ctypes.c_void_p,
]
dnsapi.DnsQuery_W.restype = ctypes.c_long
dns_res = ctypes.c_void_p()
rc_dns = dnsapi.DnsQuery_W('www.dfoneople.com', 1, 0, None, ctypes.byref(dns_res), None)
assert rc_dns == 9003, f'expected DnsQuery_W 9003, got {rc_dns}'

urlmon.URLDownloadToFileW.argtypes = [
    ctypes.c_void_p, ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_uint32, ctypes.c_void_p
]
urlmon.URLDownloadToFileW.restype = ctypes.c_uint32
hr = urlmon.URLDownloadToFileW(None, 'https://www.dfoneople.com/test', 'nul', 0, None)
assert hr == 0x80070005, f'expected E_ACCESSDENIED, got {hr:#x}'

winhttp.WinHttpOpen.argtypes = [
    ctypes.c_wchar_p, ctypes.c_uint32, ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_uint32
]
winhttp.WinHttpOpen.restype = ctypes.c_void_p
winhttp.WinHttpConnect.argtypes = [
    ctypes.c_void_p, ctypes.c_wchar_p, ctypes.c_ushort, ctypes.c_uint32
]
winhttp.WinHttpConnect.restype = ctypes.c_void_p
winhttp.WinHttpCloseHandle.argtypes = [ctypes.c_void_p]
winhttp.WinHttpCloseHandle.restype = ctypes.c_int

h_ses = winhttp.WinHttpOpen('TestAgent/1.0', 0, None, None, 0)
assert h_ses
try:
    h_pub = winhttp.WinHttpConnect(h_ses, 'patch.dfoneople.com', 443, 0)
    assert h_pub is None, f'expected WinHttpConnect public host blocked, got {h_pub!r}'
    h_proxy = winhttp.WinHttpConnect(h_ses, '127.0.0.1', 18999, 0)
    assert h_proxy is None, f'expected WinHttpConnect proxy port blocked, got {h_proxy!r}'
    h_loc = winhttp.WinHttpConnect(h_ses, '127.0.0.1', 8080, 0)
    assert h_loc, 'expected WinHttpConnect loopback allowed'
    winhttp.WinHttpCloseHandle(h_loc)
finally:
    winhttp.WinHttpCloseHandle(h_ses)

shell32.ShellExecuteW.argtypes = [
    wt.HWND, ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_wchar_p, ctypes.c_int
]
shell32.ShellExecuteW.restype = ctypes.c_size_t
sh_rc = shell32.ShellExecuteW(None, 'open', 'https://www.dfoneople.com/test', None, None, 1)
assert sh_rc == 5, f'expected ShellExecuteW blocked (5), got {sh_rc}'
"""
        with tempfile.TemporaryDirectory() as td:
            td_path = pathlib.Path(td)
            ini_path = td_path / 'ngs_stub.ini'
            log_path = td_path / 'stub.log'
            ini_path.write_text('net_isolate=1\nplugins_enabled=0\n', encoding='utf-8')
            env = os.environ.copy()
            env['US100_STUB_INI_PATH'] = str(ini_path)
            env['US100_LOG_PATH'] = str(log_path)
            env['HTTP_PROXY'] = 'http://127.0.0.1:18999'
            proc = subprocess.run(
                [sys.executable, '-c', child_code, str(aes_path)],
                env=env,
                capture_output=True,
                text=True,
                timeout=20,
            )
            self.assertEqual(
                proc.returncode,
                0,
                f'child failed ({proc.returncode}): stdout={proc.stdout!r} stderr={proc.stderr!r}',
            )
            log_text = log_path.read_text(encoding='utf-8', errors='replace')
            self.assertIn('client-level network hooks', log_text)
            self.assertIn('late-hooked winhttp.dll', log_text)
            self.assertIn('late-hooked dnsapi.dll', log_text)
            self.assertIn('blocked ShellExecuteW', log_text)
            self.assertIn('blocked ConnectEx', log_text)


if __name__ == '__main__':
    unittest.main()
