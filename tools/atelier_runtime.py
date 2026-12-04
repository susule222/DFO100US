"""Identity and completeness checks for immutable launcher catalog generations."""
import hashlib
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
BASE = ROOT / 'server-us100' / 'configs' / 'us100'
DATA = ROOT / 'runtime' / 'atelier-data'
MOD_CACHE = ROOT / 'runtime' / 'mod-pvf-cache'
PENDING_MOD_TRANSACTION = 'transaction.pending'
INPUTS = ('equipment.generated.json', 'loot.generated.json', 'rules.bag.json', 'rules.wear.json')
OUTPUTS = ('items.sqlite', 'equipment.json', 'loot.json')


def inputs():
    return {n: hashlib.sha256((BASE / n).read_bytes()).hexdigest() for n in INPUTS}


def pvf_identity(path):
    if path is None:
        return None
    resolved = Path(path).resolve()
    if not resolved.is_file():
        return None
    st = resolved.stat()
    raw = f'{str(resolved).lower()}|{st.st_size}|{st.st_mtime_ns}'.encode('utf-8')
    return {'path': str(resolved), 'name': resolved.name, 'size': st.st_size,
            'mtime_ns': st.st_mtime_ns, 'key': hashlib.sha256(raw).hexdigest()[:20]}


def matches_pvf(meta, identity):
    pvf = meta.get('pvf')
    if not isinstance(pvf, dict) or not identity:
        return False
    name = pvf.get('path')
    return (isinstance(name, str) and name.lower() == identity['path'].lower()
            and pvf.get('size') == identity['size']
            and pvf.get('mtime_ns') == identity['mtime_ns']
            and (not pvf.get('key') or pvf['key'] == identity['key']))


def check_generation(meta, required=OUTPUTS):
    gen = meta.get('generation') if isinstance(meta, dict) else None
    if not isinstance(gen, str) or not gen or Path(gen).name != gen or gen in ('.', '..'):
        raise ValueError('全量目录指针缺少有效的 generation，请重新同步 PVF。')
    folder = DATA / gen
    if folder.resolve().parent != DATA.resolve():
        raise ValueError('全量目录指针越界，请重新同步 PVF。')
    if meta.get('inputs') != inputs():
        raise ValueError('全量目录与当前基础目录不一致，请重新同步 PVF。')
    missing = [n for n in required if not (p := folder / n).is_file() or p.stat().st_size == 0]
    if missing:
        raise ValueError('全量目录缺失或为空：' + '、'.join(missing) + '，请重新同步 PVF。')
    return folder


def _read_current():
    try:
        meta = json.loads((DATA / 'current.json').read_bytes())
        if not isinstance(meta, dict):
            raise ValueError('invalid current catalog metadata')
        return meta
    except FileNotFoundError:
        return None
    except ValueError as exc:
        raise ValueError('全量目录指针 current.json 无法读取，请重新同步 PVF。') from exc


def current():
    meta = _read_current()
    return check_generation(meta, ('items.sqlite',)) if meta is not None else None


def mod_transaction_pending():
    return (MOD_CACHE / PENDING_MOD_TRANSACTION).exists()


def _digest(path):
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def _check_workshop_state(client_pvf, has_catalog):
    st = MOD_CACHE / 'state.json'
    try:
        state = json.loads(st.read_bytes())
        if not isinstance(state, dict):
            raise ValueError('invalid Mod state')
    except FileNotFoundError:
        state = {}
    except ValueError as exc:
        raise ValueError(f'Mod 状态记录无法读取，请检查：{st}') from exc

    applied = state.get('applied_pvf_sha256')
    if applied:
        if not has_catalog:
            raise ValueError('已应用的 Mod PVF 缺少全量目录，请先同步客户端 Script.pvf。')
        if not client_pvf or _digest(Path(client_pvf)) != applied:
            raise ValueError('当前 Script.pvf 校验值与已应用的 Mod 状态不一致，请先检查资源。')
        return

    baseline = MOD_CACHE / 'baseline' / 'Script.pvf'
    if baseline.exists() and (not has_catalog or not state.get('baseline_pvf_sha256')):
        if not client_pvf or not baseline.is_file() or not Path(client_pvf).is_file():
            raise ValueError('Mod 基线或客户端 Script.pvf 不完整，请先检查并同步 PVF。')
        if _digest(baseline) != _digest(Path(client_pvf)):
            raise ValueError('客户端 PVF 与 Mod 基线不一致，无法确认此前操作完整提交。')


def gateway_current(client_pvf):
    """A cached preview directory is not automatically valid for the real client."""
    if mod_transaction_pending():
        raise ValueError(f'Mod 事务尚未完成：{MOD_CACHE / PENDING_MOD_TRANSACTION}；请先完成应用或处理回滚。')
    meta = _read_current()
    folder = None
    if meta is not None:
        folder = check_generation(meta)
        if not matches_pvf(meta, pvf_identity(client_pvf)):
            raise ValueError('全量目录不对应当前客户端 Script.pvf。请在登录器切回「自动跟随客户端」，等待 PVF 同步后重试。')
    # Only allow an unindexed vanilla setup to use the built-in catalogs.
    _check_workshop_state(client_pvf, has_catalog=folder is not None)
    if mod_transaction_pending():
        raise ValueError('Mod 事务正在进行，请等待操作完成后再启动。')
    return folder
