#!/usr/bin/env python3
"""Install only reviewed host tools on bootstrapped hosts."""

import argparse
import ast
from contextlib import contextmanager
import fcntl
from graphlib import TopologicalSorter
import hashlib
import json
import os
from pathlib import Path
import stat
import sys
import tempfile


# Both bootstrap and deploy consume this one source-to-installed mapping. Keep
# operator names stable: sudo rules refer to their existing hyphenated paths.
HOST_TOOLS = ('promote.py', 'recovery.py', 'secret_files.py', 'host_description.py',
              'scheduled_backup.py', 's3_backup.py', 'health_check.py', 'operator_db.py',
              'host_tools.py', 'move_host_remote.py', 'slot_state.py')
OPERATOR_TOOLS = {'db_query.py': 'db-query.py', 'export_editorial.py': 'export-editorial.py'}
TOOL_FILES = {**{name: name for name in HOST_TOOLS}, **OPERATOR_TOOLS}
OPERATIONS = Path('/srv/finalfm/ops')
LOCK = Path('/var/lib/finalfm-ops/host-tools.lock')


class ToolError(RuntimeError):
    pass


def sha256(content):
    return hashlib.sha256(content).hexdigest()


def read_sources(directory):
    sources = {}
    for source in TOOL_FILES:
        path = directory / source
        if not path.is_file() or path.is_symlink():
            raise ToolError('Missing real host tool: ' + source)
        sources[source] = path.read_bytes()
    return sources


def install_order(sources):
    """Dependencies precede importing tools, including on interrupted upgrades."""
    modules = {Path(source).stem: source for source in TOOL_FILES}
    dependencies = {}
    for source in TOOL_FILES:
        imports = set()
        for node in ast.walk(ast.parse(sources[source])):
            if isinstance(node, ast.Import):
                imports.update(alias.name.split('.')[0] for alias in node.names)
            elif isinstance(node, ast.ImportFrom) and node.module:
                imports.add(node.module.split('.')[0])
        dependencies[source] = [modules[name] for name in sorted(imports) if name in modules]
    return tuple(TopologicalSorter(dependencies).static_order())


def source_hashes(sources):
    if set(sources) != set(TOOL_FILES):
        raise ToolError('Host-tool source set differs from the reviewed allowlist')
    return {TOOL_FILES[source]: sha256(sources[source]) for source in install_order(sources)}


def observe(directory):
    installed = {}
    for name in TOOL_FILES.values():
        path = directory / name
        try:
            info = path.lstat()
        except FileNotFoundError:
            installed[name] = {'sha256': None, 'metadata_matches': False}
            continue
        if not stat.S_ISREG(info.st_mode):
            raise ToolError('Installed host tool is not a real file: ' + name)
        installed[name] = {'sha256': sha256(path.read_bytes()),
                           'metadata_matches': (info.st_uid, info.st_gid, stat.S_IMODE(info.st_mode)) == (0, 0, 0o755)}
    return installed


def plan(sources, installed):
    """Pure delta from reviewed bytes and explicit installed observations."""
    return [name for name, digest in source_hashes(sources).items()
            if installed.get(name) != {'sha256': digest, 'metadata_matches': True}]


def atomic_write(path, content):
    descriptor, temporary = tempfile.mkstemp(prefix='.' + path.name + '.', dir=path.parent)
    try:
        with os.fdopen(descriptor, 'wb') as stream:
            os.fchown(stream.fileno(), 0, 0)
            os.fchmod(stream.fileno(), 0o755)
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, path)
        directory = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        try:
            os.unlink(temporary)
        except FileNotFoundError:
            pass


def install(sources, directory, changed):
    if directory.is_symlink() or not directory.is_dir():
        raise ToolError('Host operations directory must already exist and be real')
    by_name = {name: sources[source] for source, name in TOOL_FILES.items()}
    for source in install_order(sources):
        name = TOOL_FILES[source]
        if name not in changed:
            continue
        path = directory / name
        # Snapshot the old bytes before replacement. Copying instead of moving
        # keeps the active path valid if the process stops between these writes.
        if path.exists() or path.is_symlink():
            if path.is_symlink() or not path.is_file():
                raise ToolError('Installed host tool is not a real file: ' + name)
            atomic_write(directory / (name + '.previous'), path.read_bytes())
        atomic_write(path, by_name[name])


@contextmanager
def installer_lock(path):
    # The app holds a shared data-maintenance lock for its entire lifetime.
    # Tools must be installable on that live source before moving production;
    # this separate lock serializes installers without stopping the app or
    # changing data protected by maintenance.lock.
    descriptor = os.open(path, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    try:
        os.fchmod(descriptor, 0o600)
        try:
            fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise ToolError('Another host-tool installation is active') from None
        yield
    finally:
        os.close(descriptor)


def execute(sources, directory, check=False):
    changed = plan(sources, observe(directory))
    if not check:
        install(sources, directory, changed)
    installed = observe(directory)
    matches = not plan(sources, installed)
    return {'status': ('checked' if check else 'installed') if matches else 'mismatch',
            'changed': changed,
            'files': {name: {'local_sha256': digest, 'installed_sha256': installed[name]['sha256'],
                             'metadata_matches': installed[name]['metadata_matches']}
                      for name, digest in source_hashes(sources).items()}}


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--source-dir', type=Path, required=True)
    parser.add_argument('--check', action='store_true', help='Report installed hashes without changing files')
    args = parser.parse_args(argv)
    if os.geteuid() != 0:
        raise ToolError('Host-tool installation requires root')
    sources = read_sources(args.source_dir)
    with installer_lock(LOCK):
        receipt = execute(sources, OPERATIONS, args.check)
    print(json.dumps(receipt, sort_keys=True))
    return 0 if receipt['status'] in {'checked', 'installed'} else 1


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (OSError, ToolError) as error:
        raise SystemExit('Host-tool installation failed: ' + str(error)) from None
