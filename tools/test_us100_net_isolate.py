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
            self.assertEqual(targets['cef.exe'], 'public')
            self.assertEqual(targets['awesomium_process.exe'], 'public')
            self.assertEqual(targets['neoplelauncher.exe'], 'all')
            self.assertEqual(targets['launcherupdator.exe'], 'all')
            self.assertEqual(targets['7z.exe'], 'all')


if __name__ == '__main__':
    unittest.main()
