"""The durable serving selection and its derived nginx/operator aliases."""

import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path('/srv/finalfm')
LIVE_SLOT = ROOT / 'live-slot'
UPSTREAM = Path('/etc/nginx/rill-upstream.conf')
PORTS = {'blue': 8768, 'green': 8769}
LEGACY = 'finalfm.service'


def validate_state(value, root):
    def selection(value):
        return (isinstance(value, str) and Path(value).parent == root / 'selections'
                and re.fullmatch(r'[a-f0-9]{32}', Path(value).name))
    if not (isinstance(value, dict) and set(value) == {'slot', 'selection', 'lease_ready', 'previous'}
            and value['slot'] in (None, *PORTS) and selection(value['selection'])
            and type(value['lease_ready']) is bool
            and (value['previous'] is None or
                 (isinstance(value['previous'], dict) and set(value['previous']) == {'selection', 'lease_ready'}
                  and selection(value['previous']['selection']) and type(value['previous']['lease_ready']) is bool))):
        raise ValueError('Invalid serving selection; inspect /srv/finalfm/live-slot')
    return value


def read_state(root=None):
    root = ROOT if root is None else Path(root)
    path = root / 'live-slot'
    if path.is_symlink():
        raise ValueError('Live slot must be a real file')
    try:
        value = json.loads(path.read_text())
    except FileNotFoundError:
        return None
    return validate_state(value, root)


def write_state(value, root=None):
    root = ROOT if root is None else Path(root)
    validate_state(value, root)
    atomic_write(root / 'live-slot', json.dumps(value, sort_keys=True) + '\n')


def overlap_safe(*selections):
    """Every possible writer must implement the shared background lease."""
    return all(selection['lease_ready'] for selection in selections if selection is not None)


def live_slot(root=None):
    value = read_state(root)
    return value['slot'] if value else None


def unit(slot):
    if slot not in PORTS:
        raise ValueError('Invalid application slot')
    return 'finalfm@' + slot + '.service'


def live_service(root=None):
    slot = live_slot(root)
    return unit(slot) if slot else LEGACY


def live_port(root=None):
    return PORTS[live_slot(root) or 'blue']


def app_services():
    return (LEGACY, *(unit(slot) for slot in PORTS))


def upstream_text(slot):
    unit(slot)  # Validate before using it in host configuration.
    return 'upstream rill_app {\n    server 127.0.0.1:%d;\n}\n' % PORTS[slot]


def atomic_write(path, content, mode=0o644):
    """Publish complete bytes by rename on the destination filesystem."""
    path = Path(path)
    descriptor, temporary = tempfile.mkstemp(prefix='.' + path.name + '.', dir=path.parent)
    try:
        with os.fdopen(descriptor, 'wb') as stream:
            os.fchmod(stream.fileno(), mode)
            stream.write(content.encode() if isinstance(content, str) else content)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, path)
        directory = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def switch_upstream(*, root=None, path=None, run=None, reload=True):
    """Regenerate from truth, validate, and reload running nginx.

    A failed/lost reply never restores independently remembered routing. The
    next reconcile repeats this same projection from the durable selection.
    """
    state = read_state(root)
    if state is None:
        raise ValueError('Initialize the serving selection before routing')
    path = UPSTREAM if path is None else Path(path)
    if path.is_symlink() or not path.is_file():
        raise ValueError('Bootstrap the real nginx upstream include first')
    if run is None:
        def run(*command):
            subprocess.run(command, check=True, capture_output=True, timeout=75)
    atomic_write(path, upstream_text(state['slot'] or 'blue'))
    run('nginx', '-t')
    if reload:
        run('systemctl', 'reload', 'nginx.service')


def operator_alias(slot, *, root=None, path=None):
    """Recreate the volatile operator alias at boot for the live instance only."""
    unit(slot)
    if live_slot(root) != slot:
        return
    path = Path('/run/finalfm-operator/operator.sock') if path is None else Path(path)
    descriptor, temporary = tempfile.mkstemp(prefix='.operator-alias-', dir=path.parent)
    os.close(descriptor)
    os.unlink(temporary)
    try:
        os.symlink(str(path.parent / (slot + '.sock')), temporary)
        os.replace(temporary, path)
    finally:
        if os.path.lexists(temporary):
            os.unlink(temporary)


if __name__ == '__main__':
    import argparse
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--operator-alias', choices=tuple(PORTS), required=True)
    operator_alias(parser.parse_args().operator_alias)
