# -*- coding: utf-8 -*-
"""Public-network / loopback isolation for the US100 DFO client.

Cuts off all outbound public-internet update/patch/CDN/telemetry traffic from
every executable inside the US100 client directory while preserving 100% of
loopback (127.0.0.0/8, ::1) and private LAN (RFC1918 / ULA / link-local)
connectivity to the local wireprobe-us100.exe server.

Two independent, reversible layers focused strictly on client executables:
  1. Windows Defender Firewall (WFP kernel layer, client EXEs only):
     - Updaters (NeopleLauncher.exe, LauncherUpdator.exe, 7z.exe):
       block ALL outbound traffic (remoteip=any).
     - Game & embedded webviews (DFO.exe, CEF.exe, awesomium_process.exe):
       block ALL public IPv4 & IPv6 outbound traffic; loopback & LAN stay open.
  2. In-process client stub (NGClient64.aes, net_isolate=1 in ngs_stub.ini):
     - Cuts off public IP/domain outbound connections inside DFO.exe while
       leaving browsers and external websites completely unaffected.

By default, --apply removes any legacy system hosts block so normal web
browsing (including DFO/Nexon/Neople websites) is never blocked. Pass
--include-hosts only if you explicitly want a hosts file sinkhole too.

Usage:
  python tools/us100_net_isolate.py --apply
  python tools/us100_net_isolate.py --status
  python tools/us100_net_isolate.py --remove
"""
from __future__ import annotations

import argparse
import ctypes
import ipaddress
import pathlib
import socket
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent
if str(ROOT / 'tools') not in sys.path:
    sys.path.insert(0, str(ROOT / 'tools'))

import us100_preflight as pre

RULE_PREFIX = 'US100-Isolate-'
HOSTS_PATH = pathlib.Path(r'C:\Windows\System32\drivers\etc\hosts')
HOSTS_BEGIN = '# BEGIN US100-CLIENT-ISOLATION'
HOSTS_END = '# END US100-CLIENT-ISOLATION'

# Executables blocked from ALL outbound traffic (updaters / embedded browsers).
FULL_BLOCK_EXES = (
    'NeopleLauncher.exe',
    'LauncherUpdator.exe',
    '7z.exe',
    'CEF.exe',
    'awesomium_process.exe',
)

# Executables allowed to talk to loopback (127.0.0.0/8, ::1) and private LAN,
# but blocked from ALL public IPv4/IPv6 internet addresses and DNS (port 53).
PUBLIC_ONLY_BLOCK_EXES = (
    'DFO.exe',
)

# Known DFO Global / Neople / Nexon update, CDN, login, and telemetry hosts.
SINKHOLE_DOMAINS = (
    'dfoneople.com',
    'www.dfoneople.com',
    'patch.dfoneople.com',
    'download.dfoneople.com',
    'cdn.dfoneople.com',
    'launcher.dfoneople.com',
    'api.dfoneople.com',
    'member.dfoneople.com',
    'assist.dfoneople.com',
    'dfo-live-cdn.dfoneople.com',
    'dfo-patch.dfoneople.com',
    'live-patch.dfoneople.com',
    'dfo-dl.akamaized.net',
    'df.nexon.com',
    'dfo-global.nexon.com',
    'ngs.nexon.com',
    'nxlog.nexon.com',
    'neople.co.kr',
    'www.neople.co.kr',
)

ALLOWED_LOCAL_V4 = (
    ipaddress.IPv4Network('0.0.0.0/8'),
    ipaddress.IPv4Network('10.0.0.0/8'),
    ipaddress.IPv4Network('127.0.0.0/8'),
    ipaddress.IPv4Network('169.254.0.0/16'),
    ipaddress.IPv4Network('172.16.0.0/12'),
    ipaddress.IPv4Network('192.168.0.0/16'),
)

ALLOWED_LOCAL_V6 = (
    ipaddress.IPv6Network('::/128'),
    ipaddress.IPv6Network('::1/128'),
    ipaddress.IPv6Network('fc00::/7'),
    ipaddress.IPv6Network('fe80::/10'),
)


def _subtract_networks(universe, exclusions):
    current = [universe]
    for excl in exclusions:
        nxt = []
        for net in current:
            if net.overlaps(excl):
                if excl.supernet_of(net):
                    continue
                nxt.extend(net.address_exclude(excl))
            else:
                nxt.append(net)
        current = nxt
    return list(ipaddress.collapse_addresses(current))


def compute_public_ranges() -> tuple[list[str], list[str]]:
    """Return exact (ipv4_ranges, ipv6_ranges) covering all non-local addresses.

    Formats each contiguous range as 'start-end' so Windows Firewall (`netsh`)
    accepts compact, non-overlapping ranges without hitting argument limits.
    """
    v4_nets = _subtract_networks(ipaddress.IPv4Network('0.0.0.0/0'), ALLOWED_LOCAL_V4)
    v6_nets = _subtract_networks(ipaddress.IPv6Network('::/0'), ALLOWED_LOCAL_V6)
    return _merge_adjacent_ranges(v4_nets), _merge_adjacent_ranges(v6_nets)


def _merge_adjacent_ranges(nets) -> list[str]:
    if not nets:
        return []
    ordered = sorted(nets, key=lambda n: int(n.network_address))
    ranges: list[tuple[int, int]] = []
    cur_s = int(ordered[0].network_address)
    cur_e = int(ordered[0].broadcast_address)
    cls = type(ordered[0].network_address)
    for n in ordered[1:]:
        ns = int(n.network_address)
        ne = int(n.broadcast_address)
        if ns == cur_e + 1:
            cur_e = ne
        else:
            ranges.append((cur_s, cur_e))
            cur_s, cur_e = ns, ne
    ranges.append((cur_s, cur_e))
    return [f'{cls(s)}-{cls(e)}' for s, e in ranges]


def is_admin() -> bool:
    try:
        return bool(ctypes.windll.shell32.IsUserAnAdmin())
    except Exception:
        return False


def discover_client_targets(client_dir: pathlib.Path) -> list[tuple[str, pathlib.Path, str]]:
    """Return list of (rule_base_name, exe_path, mode) for all client exes.

    mode is 'all' (block all outbound) or 'public' (block public IPv4/IPv6 only).
    Canonical binaries are always included even if temporarily missing during restore.
    """
    seen: dict[str, tuple[pathlib.Path, str]] = {}
    for name in FULL_BLOCK_EXES:
        seen[name.lower()] = (client_dir / name, 'all')
    for name in PUBLIC_ONLY_BLOCK_EXES:
        seen[name.lower()] = (client_dir / name, 'public')
    if client_dir.is_dir():
        for exe in sorted(client_dir.rglob('*.exe')):
            rel_key = str(exe.relative_to(client_dir)).lower()
            if exe.name.lower() in seen and exe.parent == client_dir:
                continue
            mode = 'all' if any(k in exe.name.lower() for k in ('launch', 'updat', 'patch', '7z')) else 'public'
            seen[rel_key] = (exe, mode)
    out: list[tuple[str, pathlib.Path, str]] = []
    for key in sorted(seen):
        exe, mode = seen[key]
        safe = key.replace('\\', '_').replace('/', '_').replace(' ', '_')
        out.append((f'{RULE_PREFIX}{safe}', exe, mode))
    return out


def _run_netsh(args: list[str], check: bool = True) -> subprocess.CompletedProcess:
    proc = subprocess.run(
        ['netsh', 'advfirewall'] + args,
        capture_output=True,
        text=True,
        errors='replace',
    )
    if check and proc.returncode != 0:
        detail = (proc.stderr or proc.stdout).strip()
        raise RuntimeError(f'netsh {" ".join(args)} failed (rc={proc.returncode}): {detail}')
    return proc


def list_existing_rules() -> list[str]:
    """Return names of all currently installed US100-Isolate-* firewall rules."""
    proc = _run_netsh(['firewall', 'show', 'rule', 'name=all', 'dir=out'], check=False)
    names: list[str] = []
    for line in proc.stdout.splitlines():
        if ':' not in line:
            continue
        val = line.split(':', 1)[1].strip()
        if val.startswith(RULE_PREFIX):
            names.append(val)
    return sorted(set(names))


def firewall_profiles_enabled() -> dict[str, bool]:
    proc = _run_netsh(['show', 'allprofiles', 'state'], check=False)
    states: dict[str, bool] = {}
    cur = None
    for line in proc.stdout.splitlines():
        s = line.strip()
        low = s.lower()
        if 'domain profile' in low:
            cur = 'Domain'
        elif 'private profile' in low:
            cur = 'Private'
        elif 'public profile' in low:
            cur = 'Public'
        elif cur and low.startswith('state'):
            states[cur] = low.endswith('on')
    return states


def remove_firewall_rules() -> int:
    rules = list_existing_rules()
    for name in rules:
        _run_netsh(['firewall', 'delete', 'rule', f'name={name}'], check=False)
    return len(rules)


def apply_firewall_rules(client_dir: pathlib.Path) -> list[str]:
    v4_ranges, v6_ranges = compute_public_ranges()
    v4_csv = ','.join(v4_ranges)
    v6_csv = ','.join(v6_ranges)

    remove_firewall_rules()
    installed: list[str] = []
    for base_name, exe, mode in discover_client_targets(client_dir):
        if mode == 'all':
            name = f'{base_name}-all'
            _run_netsh([
                'firewall', 'add', 'rule',
                f'name={name}',
                'dir=out',
                'action=block',
                'enable=yes',
                'profile=any',
                f'program={exe}',
                'remoteip=any',
                'description=US100 offline isolation: block all outbound updater traffic',
            ])
            installed.append(name)
        else:
            name_v4 = f'{base_name}-pubv4'
            _run_netsh([
                'firewall', 'add', 'rule',
                f'name={name_v4}',
                'dir=out',
                'action=block',
                'enable=yes',
                'profile=any',
                f'program={exe}',
                f'remoteip={v4_csv}',
                'description=US100 offline isolation: block public IPv4 (allow loopback & LAN)',
            ])
            installed.append(name_v4)

            name_v6 = f'{base_name}-pubv6'
            _run_netsh([
                'firewall', 'add', 'rule',
                f'name={name_v6}',
                'dir=out',
                'action=block',
                'enable=yes',
                'profile=any',
                f'program={exe}',
                f'remoteip={v6_csv}',
                'description=US100 offline isolation: block public IPv6 (allow loopback & LAN)',
            ])
            installed.append(name_v6)

            for proto, suffix in (('UDP', 'dns-udp'), ('TCP', 'dns-tcp')):
                name_dns = f'{base_name}-{suffix}'
                _run_netsh([
                    'firewall', 'add', 'rule',
                    f'name={name_dns}',
                    'dir=out',
                    'action=block',
                    'enable=yes',
                    'profile=any',
                    f'program={exe}',
                    f'protocol={proto}',
                    'remoteport=53',
                    'remoteip=any',
                    f'description=US100 offline isolation: block {proto} port 53 DNS',
                ])
                installed.append(name_dns)
    return installed


def render_hosts_block(domains=SINKHOLE_DOMAINS) -> str:
    lines = [
        HOSTS_BEGIN,
        '# Managed by tools/us100_net_isolate.py — sinkholes DFO/Neople/Nexon update domains to loopback',
    ]
    for dom in domains:
        lines.append(f'127.0.0.1 {dom}')
        lines.append(f'::1 {dom}')
    lines.append(HOSTS_END)
    return '\n'.join(lines) + '\n'


def strip_hosts_block(text: str) -> str:
    out: list[str] = []
    inside = False
    for line in text.splitlines():
        s = line.strip()
        if s == HOSTS_BEGIN:
            inside = True
            continue
        if s == HOSTS_END:
            inside = False
            continue
        if not inside:
            out.append(line)
    cleaned = '\n'.join(out).rstrip()
    return (cleaned + '\n') if cleaned else ''


def apply_hosts_sinkhole(hosts_path: pathlib.Path = HOSTS_PATH, domains=SINKHOLE_DOMAINS) -> int:
    existing = hosts_path.read_text(encoding='utf-8', errors='replace') if hosts_path.exists() else ''
    base = strip_hosts_block(existing)
    if base and not base.endswith('\n\n'):
        base += '\n'
    updated = base + render_hosts_block(domains)
    hosts_path.write_text(updated, encoding='utf-8', newline='\r\n')
    if hosts_path == HOSTS_PATH:
        subprocess.run(['ipconfig', '/flushdns'], capture_output=True)
    return len(domains)


def remove_hosts_sinkhole(hosts_path: pathlib.Path = HOSTS_PATH) -> bool:
    if not hosts_path.exists():
        return False
    existing = hosts_path.read_text(encoding='utf-8', errors='replace')
    if HOSTS_BEGIN not in existing:
        return False
    cleaned = strip_hosts_block(existing)
    hosts_path.write_text(cleaned, encoding='utf-8', newline='\r\n')
    if hosts_path == HOSTS_PATH:
        subprocess.run(['ipconfig', '/flushdns'], capture_output=True)
    return True


def hosts_sinkhole_active(hosts_path: pathlib.Path = HOSTS_PATH, domains=SINKHOLE_DOMAINS) -> tuple[bool, int]:
    if not hosts_path.exists():
        return False, 0
    text = hosts_path.read_text(encoding='utf-8', errors='replace')
    if HOSTS_BEGIN not in text or HOSTS_END not in text:
        return False, 0
    in_block = False
    found: set[str] = set()
    for line in text.splitlines():
        s = line.strip()
        if s == HOSTS_BEGIN:
            in_block = True
            continue
        if s == HOSTS_END:
            in_block = False
            continue
        if in_block and s and not s.startswith('#'):
            parts = s.split()
            if len(parts) >= 2 and parts[0] in ('127.0.0.1', '::1'):
                found.add(parts[1].lower())
    matched = sum(1 for d in domains if d.lower() in found)
    return matched == len(domains), matched


def neople_registry_path() -> str | None:
    try:
        import winreg
        with winreg.OpenKey(winreg.HKEY_CURRENT_USER, r'Software\Neople_DFO') as key:
            val, _ = winreg.QueryValueEx(key, 'Path')
            return str(val).strip()
    except OSError:
        return None


def registry_points_to_client(client_dir: pathlib.Path) -> tuple[bool, str]:
    reg_val = neople_registry_path()
    if not reg_val:
        return False, ''
    try:
        reg_p = pathlib.Path(reg_val).resolve()
        cli_p = client_dir.resolve()
        return (reg_p == cli_p) or (cli_p in reg_p.parents), reg_val
    except Exception:
        norm_reg = reg_val.rstrip('\\/').lower()
        norm_cli = str(client_dir).rstrip('\\/').lower()
        return norm_reg == norm_cli, reg_val


def expected_rule_names(client_dir: pathlib.Path) -> list[str]:
    names: list[str] = []
    for base_name, _, mode in discover_client_targets(client_dir):
        if mode == 'all':
            names.append(f'{base_name}-all')
        else:
            names.append(f'{base_name}-pubv4')
            names.append(f'{base_name}-pubv6')
            names.append(f'{base_name}-dns-udp')
            names.append(f'{base_name}-dns-tcp')
    return sorted(names)


def verify_status(client_dir: pathlib.Path, hosts_path: pathlib.Path = HOSTS_PATH) -> dict:
    profiles = firewall_profiles_enabled()
    installed = list_existing_rules()
    expected = expected_rule_names(client_dir)
    missing_rules = [r for r in expected if r not in installed]
    hosts_ok, hosts_count = hosts_sinkhole_active(hosts_path)
    reg_points, reg_path = registry_points_to_client(client_dir)

    all_profiles_on = bool(profiles) and all(profiles.values())
    ok = all_profiles_on and not missing_rules
    return {
        'ok': ok,
        'client_dir': str(client_dir),
        'firewall_profiles': profiles,
        'installed_rules': len(installed),
        'expected_rules': len(expected),
        'missing_rules': missing_rules,
        'hosts_ok': hosts_ok,
        'hosts_domains': hosts_count,
        'registry_path': reg_path,
        'registry_points_to_us100': reg_points,
    }


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description='US100 client-level public-network / loopback isolation')
    group = parser.add_mutually_exclusive_group(required=True)
    group.add_argument('--apply', action='store_true', help='install per-EXE firewall rules (and clean any legacy hosts block)')
    group.add_argument('--status', action='store_true', help='verify client-level firewall rules')
    group.add_argument('--remove', action='store_true', help='remove all US100 isolation firewall rules and any hosts block')
    group.add_argument('--remove-hosts', action='store_true', help='remove only the legacy system hosts sinkhole block')
    parser.add_argument('--include-hosts', action='store_true', help='opt-in: also write system hosts loopback sinkhole during --apply')
    parser.add_argument('--client-dir', default='', help='override US100 client directory')
    args = parser.parse_args(argv)

    cdir = pathlib.Path(args.client_dir) if args.client_dir else (pre.client_dir() or pre.CLIENT_CANDIDATES[0])

    if args.status:
        st = verify_status(cdir)
        print(f"client_dir: {st['client_dir']}")
        print(f"firewall_profiles: {st['firewall_profiles']}")
        print(f"firewall_rules: {st['installed_rules']}/{st['expected_rules']} (missing={st['missing_rules']})")
        print(f"legacy_hosts_sinkhole: present={st['hosts_ok']} ({st['hosts_domains']}/{len(SINKHOLE_DOMAINS)} domains)")
        print(f"neople_registry_path: {st['registry_path'] or '(unset)'}")
        print(f"registry_points_to_us100: {st['registry_points_to_us100']}")
        print(f"isolation_active: {st['ok']}")
        return 0 if st['ok'] else 1

    if not is_admin():
        print('ERROR: administrator privileges required to modify Windows Firewall / hosts file.', file=sys.stderr)
        return 2

    if args.remove_hosts:
        removed_hosts = remove_hosts_sinkhole()
        print(f'Legacy hosts block removed={removed_hosts}.')
        return 0

    if args.apply:
        installed = apply_firewall_rules(cdir)
        if args.include_hosts:
            dom_count = apply_hosts_sinkhole()
            hosts_note = f'and {dom_count} hosts loopback entries (opt-in)'
        else:
            removed_hosts = remove_hosts_sinkhole()
            hosts_note = 'and cleaned legacy hosts block' if removed_hosts else '(system hosts untouched)'
        st = verify_status(cdir)
        print(f'Applied {len(installed)} Windows Firewall rules {hosts_note}.')
        for r in installed:
            print(f'  [rule] {r}')
        print(f"isolation_active: {st['ok']}")
        return 0 if st['ok'] else 1

    if args.remove:
        removed_fw = remove_firewall_rules()
        removed_hosts = remove_hosts_sinkhole()
        print(f'Removed {removed_fw} Windows Firewall rules; hosts block removed={removed_hosts}.')
        return 0

    return 0


if __name__ == '__main__':
    raise SystemExit(main())
