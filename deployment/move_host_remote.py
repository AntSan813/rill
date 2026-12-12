#!/usr/bin/env python3
"""Root-only half of move_host.py. Requests and receipts contain no secrets."""

import argparse
from contextlib import closing, contextmanager, nullcontext
from datetime import datetime, timezone
import fcntl
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.parse
import urllib.request
import uuid

import host_description
import operator_db
import promote
import recovery
import scheduled_backup
import secret_files
import s3_backup
import slot_state

OPS = Path('/var/lib/finalfm-ops')
DATA = Path('/var/lib/finalfm')
CURRENT = Path('/srv/finalfm/current')
TEMPORAL = Path('/srv/finalfm-temporal')
TEMPORAL_ENV = Path('/etc/finalfm-temporal/compose.env')
POSTGRES_DATA = Path('/var/lib/finalfm-temporal/postgres')
RECEIPT = 'move-host.json'
TIMERS = ('finalfm-backup.timer', 'finalfm-health.timer', 'finalfm-s3-backup.timer')
JOBS = ('finalfm-backup.service', 'finalfm-health.service', 'finalfm-s3-backup.service')
RECONCILE = 'finalfm-reconcile.service'
UNITS = (RECONCILE, *slot_state.app_services(), 'rill-temporal.service', 'nginx.service', 'cloudflared.service', *TIMERS)
# Only these phases allow replacing a receipt with another move. A terminal
# complete_public_unverified outcome still needs --finalize before replacement.
TERMINAL = {'rehearsed', 'complete', 'retired', 'aborted'}
# internal/domain/workflows.go ClosedWorkflowStatuses; unknown states stay open.
CLOSED_WORKFLOWS = ('ready', 'done', 'rejected', 'expired', 'failed', 'interrupted', 'canceled', 'superseded')


class Refused(RuntimeError):
    """A refusal this tool wrote itself; its fixed text is safe to report."""


def require(value, reason):
    if not value:
        raise Refused(reason)


def run_id(value):
    require(isinstance(value, str) and re.fullmatch(r'[a-f0-9]{32}', value), 'Invalid move identity')
    return value


def command(*args, timeout=180, input=None):
    # Failure output may contain application data. Only a fixed operation name
    # crosses the receipt/log boundary, never CalledProcessError or stderr.
    options = {'stdin': input} if hasattr(input, 'read') else {'input': input}
    result = subprocess.run(args, **options, capture_output=True, timeout=timeout)
    require(result.returncode == 0, 'Host command failed: ' + args[0])
    return result.stdout.decode().strip()


def compose(*args, timeout=240):
    return command('docker', 'compose', '--env-file', str(TEMPORAL_ENV), '-f', str(TEMPORAL / 'compose.yaml'),
                   *args, timeout=timeout)


def unit_state(unit):
    value = command('systemctl', 'show', unit, '--property=LoadState', '--property=ActiveState',
                    '--property=UnitFileState', '--property=MainPID', timeout=20)
    return dict(line.split('=', 1) for line in value.splitlines() if '=' in line)


def containers():
    value = compose('ps', '--status', 'running', '--format', 'json', timeout=30)
    if not value:
        return []
    # Compose supports either an array or one JSON object per line.
    rows = json.loads(value) if value.startswith('[') else [json.loads(line) for line in value.splitlines()]
    return sorted(row['Service'] for row in rows)


def namespace():
    settings = secret_files.parse_files(promote.current_secret_files())
    name = settings.get('FINALFM_TEMPORAL_NAMESPACE', 'rill')
    require(re.fullmatch(r'[A-Za-z0-9_.-]{1,128}', name), 'Invalid Temporal namespace')
    raw = json.loads(compose('run', '--rm', '--no-deps', 'admin', 'temporal', '--address', 'temporal:7233',
                             '--output', 'json', 'operator', 'namespace', 'describe', '--namespace', name, timeout=45))
    info = raw.get('namespaceInfo', {})
    require(info.get('name') == name and re.fullmatch(r'[a-f0-9-]{36}', info.get('id', '')), 'Temporal namespace missing')
    return {'name': name, 'id': info['id']}


def app_service():
    return slot_state.live_service(CURRENT.parent)


def active_apps(state):
    return {unit for unit in slot_state.app_services() if active_unit(state, unit)}


def checked_target(state):
    # The sandbox is installed on one selected unit. A second live process is
    # never covered merely because that unit has a check-mode drop-in.
    return state['check_mode'] and active_apps(state) <= {app_service()}


def check_mode_active():
    return promote.check_mode_dropin().is_file() or (OPS / 'local-deploy.env').is_file()


def pin_target_slot(*, pair=None, previous=None):
    """A stopped move target can adopt slots without a traffic transition."""
    slot = slot_state.live_slot(CURRENT.parent)
    if slot is None and promote.SLOT_UNIT.exists():
        slot = 'blue'
    if pair is not None:
        promote.initialize_slots(slot, pair=pair, previous=previous)
    elif slot is not None:
        promote.initialize_slots(slot)


def local_health(*, workflows=False):
    if workflows:
        request = urllib.request.Request('http://127.0.0.1:' + str(slot_state.live_port(CURRENT.parent)) + '/health/workflows')
        client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        with client.open(request, timeout=5) as response:
            value = json.load(response)
        require(value.get('enabled') is True and value.get('connected') is True and value.get('polling') is True,
                'Temporal worker is not connected')
        return True
    host = urllib.parse.urlsplit(promote.ORIGIN).hostname or 'rill.example'
    args = ['curl', '--silent', '--show-error', '--fail', '--max-time', '8', '--noproxy', '*',
            '-H', 'Host: ' + host, 'http://127.0.0.1:80/health']
    require(json.loads(command(*args, timeout=10)) == {'status': 'ok'}, 'Local nginx health failed')
    return True


def inspect(ingress):
    description = host_description.load()
    require(description['ingress'] == ingress and description['public_origin'] == promote.ORIGIN, 'Host identity differs')
    info = host_description.HOST_FILE.stat()
    require(info.st_uid == 0 and stat.S_IMODE(info.st_mode) == 0o644, 'Host description must be root-owned 0644')
    states = {unit: unit_state(unit) for unit in UNITS}
    jobs = [unit for unit in JOBS if unit_state(unit).get('ActiveState') in {'active', 'activating', 'deactivating'}]
    current = CURRENT.resolve() if CURRENT.exists() else None
    if current is not None:
        promote.verify_release(current)
    receipt = json.loads((OPS / RECEIPT).read_text()) if (OPS / RECEIPT).exists() else None
    active_containers = containers()
    empty = not (CURRENT.exists() or CURRENT.is_symlink() or promote.selected_link().exists()
                 or promote.selected_link().is_symlink() or (DATA / recovery.DATABASE).exists())
    check = promote.check_mode_dropin().is_file() and (OPS / 'local-deploy.env').is_file()
    estimate = sum(path.stat().st_size for path in recovery.payload_files(DATA, require_database=False))
    if current is not None:
        estimate += (CURRENT.parent / 'artifacts' / (current.name + '.tar.gz')).stat().st_size
    # PostgreSQL may not exist yet on a bootstrapped target.
    if 'postgres' in active_containers:
        estimate += scheduled_backup.temporal_size(scheduled_backup.Paths())
    return {'description': description, 'ingress': ingress, 'units': states, 'containers': active_containers,
            'release': current.name if current else None, 'empty': empty, 'check_mode': check,
            'live_slot': slot_state.live_slot(CURRENT.parent), 'live_service': app_service(),
            'receipt': receipt, 'jobs_running': jobs, 'free_bytes': min(shutil.disk_usage(DATA).free, shutil.disk_usage(CURRENT.parent).free,
                                               shutil.disk_usage(OPS).free, shutil.disk_usage('/var/backups/finalfm').free),
            'archive_estimate': estimate}


@contextmanager
def operation_lock():
    fd = os.open(OPS / 'move.lock', os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield
    finally:
        os.close(fd)


def save(receipt, phase, **extra):
    receipt.update(extra, phase=phase, updated_at=datetime.now(timezone.utc).isoformat())
    scheduled_backup.write_receipt(OPS / RECEIPT, receipt)
    # Keep both the latest checkpoint and the exact run's history head.
    directory = OPS / 'moves' / run_id(receipt['run'])
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    scheduled_backup.write_receipt(directory / 'receipt.json', receipt)
    return dict(receipt)


def read_receipt(identity):
    receipt = json.loads((OPS / RECEIPT).read_text())
    require(receipt.get('run') == run_id(identity), 'Host receipt belongs to another move; inspect it first')
    return receipt


def serving_selection():
    state = slot_state.read_state(CURRENT.parent)
    if state is not None:
        return {key: state[key] for key in ('slot', 'selection')}
    # A pre-adoption source may not have imported its legacy selection yet.
    selected = CURRENT.with_name('selected')
    require(selected.is_symlink(), 'Source serving selection is missing; inspect before aborting')
    return {'slot': None, 'selection': str(selected.resolve(strict=True))}


def begin(request):
    with promote.deployment_lock(OPS / 'deploy.lock') if request.get('role') == 'source' else nullcontext():
        return begin_move(request)


def begin_move(request):
    previous = json.loads((OPS / RECEIPT).read_text()) if (OPS / RECEIPT).exists() else None
    require(previous is None or previous.get('phase') in TERMINAL, 'Interrupted move detected; use status/abort before another run')
    state = inspect(request['ingress'])
    receipt = {'run': run_id(request['run']), 'mode': request['mode'], 'role': request['role'],
               'source': request['source'], 'target': request['target'], 'ingress': request['ingress'],
               'saved_units': state['units'], 'saved_containers': state['containers'], 'release': state['release'],
               'target_started': False, 'was_empty': state['empty']}
    require(request['mode'] in {'rehearse', 'cutover'} and request['role'] in {'source', 'target'}, 'Invalid move mode/role')
    if request['role'] == 'source':
        receipt['serving_selection'] = serving_selection()
        scheduled_backup.selected_artifact(scheduled_backup.Paths())
        receipt['namespace'] = namespace()
        require(state['units'].get(app_service(), {}).get('ActiveState') == 'active' and not state['check_mode'], 'Source is not live')
        require(active_apps(state) == {app_service()}, 'Wait for the previous app slot to finish draining before a host move')
    else:
        require('temporal' not in state['containers'] or state['check_mode'], 'Target Temporal is live')
        require(not active_apps(state) or checked_target(state), 'Target app is live')
        require(state['empty'] or state['release'] == request['release'], 'Source and target releases differ')
        if request['mode'] == 'rehearse':
            require(state['empty'] or (previous and previous['role'] == 'target' and previous['mode'] == 'rehearse'),
                    'Rehearsal requires an empty target or previous rehearsal')
    if request['role'] == 'target':
        save(receipt, 'preparing_target')
        fence_target(receipt)
    return save(receipt, 'begun')


def stop_writers():
    # Timers must be inactive before any of their jobs stop. Fence both slots,
    # including a previous slot that is still draining, before replacing data.
    for unit in (*TIMERS, *JOBS, *slot_state.app_services()):
        if unit_state(unit)['LoadState'] == 'loaded':
            command('systemctl', 'stop', unit, timeout=795 if unit in slot_state.app_services() else 180)
    recovery.check_app_services_stopped()
    recovery.check_writers_exited(DATA)
    compose('stop', 'ui', 'temporal')  # PostgreSQL stays up for the two dumps.
    require('temporal' not in containers(), 'Temporal did not stop')


def inflight_operations():
    """Bounded, read-only projection; never load private operation payloads."""
    database = DATA / recovery.DATABASE
    operator_db.require_source_path(database)
    deadline = time.monotonic() + 5
    with closing(operator_db.open_source(database)) as db:
        db.set_progress_handler(lambda: int(time.monotonic() >= deadline), 1000)
        db.execute('BEGIN')
        placeholders = ','.join('?' for _ in CLOSED_WORKFLOWS)
        rows = db.execute('SELECT id,kind,status FROM workflow_operations WHERE status NOT IN (' + placeholders + ') LIMIT 21',
                          CLOSED_WORKFLOWS).fetchall()
        # Explicit authored generation and setup suggestions predate workflows
        # and retain their own running/succeeded/failed receipts in JSON.
        for table, kind in (('creator_draft_generations', 'creator_generation'),
                            ('station_setup_suggestions', 'station_suggestion')):
            rows.extend(db.execute("SELECT id,?,json_extract(data,'$.status') FROM " + table +
                                   " WHERE coalesce(json_extract(data,'$.status'),'') NOT IN ('succeeded','failed') LIMIT ?",
                                   (kind, 21 - len(rows))).fetchall())
        # Source refresh persists a pending claim while its paid matching request
        # runs; cutting that request off can charge again when it is retried.
        rows.extend(db.execute("SELECT article_id,'story_match','pending' FROM story_match_decisions"
                               " WHERE json_extract(data,'$.status')='pending' LIMIT ?", (21 - len(rows),)).fetchall())
    return [dict(zip(('id', 'kind', 'status'), row)) for row in rows]


def maintenance_fence(enabled, *, deployment=None):
    """Publish reboot fencing before shutdown; remove only for deliberate start."""
    path = OPS / 'maintenance-fence'
    # A manually invoked reconciler is not the systemd reconcile unit. Publish
    # under its same exclusion so no already-admitted startup can outlive this
    # fence. Contention refuses before stopping traffic or writers.
    with promote.deployment_lock(OPS / 'deploy.lock') if deployment is None else nullcontext():
        if enabled:
            slot_state.atomic_write(path, 'host-move\n', mode=0o600)
        else:
            path.unlink(missing_ok=True)
            directory = os.open(OPS, os.O_RDONLY | os.O_DIRECTORY)
            try:
                os.fsync(directory)
            finally:
                os.close(directory)
    if enabled and unit_state(RECONCILE)['LoadState'] == 'loaded':
        command('systemctl', 'stop', RECONCILE)


def fence(receipt, *, traffic=True):
    # Persist disablement before a target can start: rebooting the source during
    # transfer must not resurrect a second writer. Abort reconciles serving
    # truth and restores only the ancillary saved service/container states.
    save(receipt, 'closing_traffic')
    maintenance_fence(True)
    if traffic:
        command('systemctl', 'stop', 'nginx.service')
        save(receipt, 'traffic_closed', traffic_closed_at=datetime.now(timezone.utc).isoformat())
    stop_writers()
    if receipt['saved_units']['cloudflared.service']['LoadState'] == 'loaded':
        command('systemctl', 'stop', 'cloudflared.service')
    for unit, state in receipt['saved_units'].items():
        if state['LoadState'] == 'loaded' and state.get('UnitFileState') in {'enabled', 'enabled-runtime'}:
            command('systemctl', 'disable', unit)
    return save(receipt, 'quiesced')


def archive_source(receipt):
    require(receipt['role'] == 'source' and receipt['phase'] in {'begun', 'quiesced'}, 'Invalid source archive phase')
    if receipt['mode'] == 'cutover':
        require(receipt['phase'] == 'quiesced', 'Close source traffic and writers before archiving')
    save(receipt, 'archiving')
    result = scheduled_backup.move_archive(scheduled_backup.Paths(), datetime.now(timezone.utc),
                                           'online' if receipt['mode'] == 'rehearse' else 'offline', receipt['namespace'])
    require(result['artifact_sha256'] == receipt['release'], 'Source release changed')
    return save(receipt, 'archived', archive=result)


def directory(receipt):
    return OPS / 'moves' / run_id(receipt['run'])


def unpack(receipt, expected):
    require(receipt['role'] == 'target' and receipt['phase'] == 'received', 'Target has not received the archive')
    save(receipt, 'unpacking')
    path = directory(receipt) / 'archive.tar.gz'
    # Existing validation checks every payload hash and refuses every unknown
    # member, including secrets. Extract only after validating that allowlist.
    s3_backup.verify_archive(path, expected, directory(receipt))
    stage = directory(receipt) / 'unpacked'
    require(not stage.exists(), 'Unfinished target extraction; inspect the receipt')
    stage.mkdir(mode=0o700)
    with tarfile.open(path, 'r:gz') as archive:
        archive.extractall(stage, filter='data')
    manifest = json.loads((stage / 'snapshot' / recovery.MANIFEST).read_text())
    require(manifest.get('move') == expected['move'] and manifest['artifact_sha256'] == expected['artifact_sha256'],
            'Move manifest differs from source receipt')
    require(recovery.sha256(stage / 'release.tar.gz') == expected['artifact_sha256'], 'Embedded release differs')
    for name in ('compose.yaml', 'images.json'):
        require((stage / 'temporal' / name).read_bytes() == (TEMPORAL / name).read_bytes(),
                'Temporal deployment differs; install the source configuration before moving')
    return save(receipt, 'unpacked', archive=expected)


def postgres(arguments, *, input=None):
    # Password is read only within the container, from the selected secret file.
    return command(*scheduled_backup.temporal_postgres_arguments(scheduled_backup.Paths(), arguments),
                   input=input, timeout=600)


def open_workflows(namespace_id):
    require(re.fullmatch(r'[a-f0-9-]{36}', namespace_id), 'Invalid namespace ID')
    value = postgres(['psql', '--no-psqlrc', '-At', '-v', 'ON_ERROR_STOP=1', '-U', 'temporal',
                      '-d', 'rill_temporal_visibility', '-c',
                      "SELECT count(*) FROM executions_visibility WHERE namespace_id='" + namespace_id + "' AND status=1"])
    require(value.isdecimal(), 'Invalid open-workflow count')
    return int(value)


def restore(receipt):
    require(receipt['role'] == 'target' and receipt['phase'] == 'unpacked', 'Invalid target restore phase')
    # Stop a previous checked rehearsal; never stop a live target as a shortcut.
    state = inspect(receipt['ingress'])
    require(state['empty'] or state['release'] == receipt['archive']['artifact_sha256'], 'Releases differ before restore')
    require(not active_apps(state) or checked_target(state), 'Refuse restore over live app')
    require('temporal' not in state['containers'] or state['check_mode'], 'Refuse restore over live Temporal')
    save(receipt, 'restoring')
    fence_target(receipt)
    snapshot = directory(receipt) / 'unpacked' / 'snapshot'
    manifest = json.loads((snapshot / recovery.MANIFEST).read_text())
    with recovery.maintenance_lock(OPS / 'maintenance.lock', DATA):
        recovery.check_app_services_stopped()
        recovery.check_writers_exited(DATA)
        require(CURRENT.resolve().name == manifest['artifact_sha256'], 'Target release differs from snapshot')
        promote.verify_release(CURRENT.resolve())
        # The first-install envelope is checked again against the restored
        # registry before any workers, ingress or mail handlers can start.
        registry = promote.provider_preflight(database=snapshot / recovery.DATABASE)
        secret_files.validate(secret_files.parse_files(promote.current_secret_files()), registry['provider_names'],
                              selected_providers=registry['selected_providers'])
        displaced = recovery.restore_snapshot(DATA, snapshot)
        save(receipt, 'sqlite_restored', displaced=str(displaced))
        # Reinitialize PostgreSQL with the selected SOPS password. Reusing the
        # old cluster would retain its old role password even after selection.
        # Retain all its bytes; never drop or overwrite a previous cluster.
        pgdata = POSTGRES_DATA
        compose('stop', 'postgres')
        if any(pgdata.iterdir()):
            old = pgdata.with_name('postgres.before-move-' + receipt['run'])
            require(not old.exists() and pgdata.is_dir() and not pgdata.is_symlink(), 'Invalid target Postgres directory')
            os.rename(pgdata, old)
            pgdata.mkdir(mode=0o700)
            os.chown(pgdata, 999, 1000)
            save(receipt, 'postgres_displaced', displaced_postgres=str(old))
        compose('up', '-d', '--force-recreate', '--wait', '--wait-timeout', '120', 'postgres')
        for database in scheduled_backup.TEMPORAL_DATABASES:
            postgres(['createdb', '-U', 'temporal', database])
            # Stream the custom dump through stdin; no password or dump body is
            # placed in argv, exception text, receipts or operator logs.
            with (directory(receipt) / 'unpacked' / 'temporal' / (database + '.dump')).open('rb') as source:
                postgres(['pg_restore', '-U', 'temporal', '-d', database, '--exit-on-error', '--no-owner', '--no-acl'], input=source)
        actual = recovery.database_facts(DATA / recovery.DATABASE)
        audio = [p for p in recovery.regular_files(DATA / 'audio') if p.is_file()]
        expected_audio = [p for p in recovery.regular_files(snapshot / 'audio') if p.is_file()]
        count = open_workflows(manifest['move']['namespace']['id'])
        require(actual == manifest['database'], 'SQLite parity failed')
        require(len(audio) == len(expected_audio) and sum(p.stat().st_size for p in audio) == sum(p.stat().st_size for p in expected_audio),
                'Audio parity failed')
        require(count == manifest['move']['open_workflows'], 'Temporal open-workflow parity failed')
        parity = {'sqlite_integrity_check': 'ok', 'table_rows': actual['rows'], 'audio_files': len(audio),
                  'audio_bytes': sum(p.stat().st_size for p in audio), 'open_workflows': count,
                  'namespace': manifest['move']['namespace'], 'matches_archive': True}
    return save(receipt, 'restored', parity=parity)


def select_secrets(identity, path):
    """The existing deploy.upload secrets path for a stopped, retained target."""
    with operation_lock():
        receipt = read_receipt(identity)
        require(receipt['role'] == 'target' and receipt['phase'] == 'unpacked', 'Target secrets require a verified restore set')
        state = inspect(receipt['ingress'])
        require(not active_apps(state) or checked_target(state), 'Refuse secrets selection on live target')
        fence_target(receipt)
        snapshot = directory(receipt) / 'unpacked' / 'snapshot'
        # candidate_secrets performs the same bounded, canonical validation and
        # unlinks the upload before parsing. Its read-only registry must be the
        # archive's exact snapshot, rather than the target's older database.
        registry = promote.provider_preflight(database=snapshot / recovery.DATABASE)
        secrets = promote.candidate_secrets(path, preflight=registry)
        with recovery.maintenance_lock(OPS / 'maintenance.lock', DATA):
            recovery.check_app_services_stopped()
            recovery.check_writers_exited(DATA)
            if slot_state.read_state(CURRENT.parent) is None:
                promote.initialize_selection()
            state = slot_state.read_state(CURRENT.parent)
            old = Path(state['selection'])
            release = (old / 'release').resolve(strict=True)
            require(release.name == receipt['archive']['artifact_sha256'], 'Target release differs')
            promote.verify_release(release)
            pair = promote.prepare_selection(release, secrets['files'], secrets['secrets_blob_id'])
            pin_target_slot(pair=pair, previous={'selection': str(old), 'lease_ready': state['lease_ready']})
            promote.ensure_optional_aliases()
            promote.selection_layout()
        return {'status': 'restore_secrets_selected', 'secrets_changes': {}}


def active_unit(state, unit):
    return state['units'].get(unit, {}).get('ActiveState', 'inactive') not in {'inactive', 'failed'}


def fence_target(receipt):
    # Persistent disablement precedes secrets/data installation. A power loss
    # must not start a restored app or an enabled tunnel with its new token.
    maintenance_fence(True)
    for unit in UNITS:
        if unit_state(unit)['LoadState'] == 'loaded' and unit_state(unit).get('UnitFileState') in {'enabled', 'enabled-runtime'}:
            command('systemctl', 'disable', unit)
    for unit in ('cloudflared.service', 'nginx.service'):
        if unit_state(unit)['LoadState'] == 'loaded':
            command('systemctl', 'stop', unit)
    stop_writers()
    if unit_state('rill-temporal.service')['LoadState'] == 'loaded':
        command('systemctl', 'stop', 'rill-temporal.service')
    # Rehearsals start Compose directly, so an inactive oneshot unit's
    # ExecStop cannot be relied on to stop its restartable PostgreSQL container.
    compose('stop', 'postgres')


def stop_rehearsal(receipt):
    state = inspect(receipt['ingress'])
    require(not active_apps(state) or checked_target(state), 'Target is live')
    require('temporal' not in state['containers'] or state['check_mode'], 'Refuse to stop live Temporal')
    fence_target(receipt)
    promote.check_mode(False)


def start(receipt):
    require(receipt['role'] == 'target' and receipt['phase'] == 'restored', 'Restore and verify data before starting')
    # Start intent is durable before the first possible writer. A lost reply
    # therefore cannot incorrectly authorize source --abort.
    save(receipt, 'starting', target_started=True)
    if receipt['mode'] == 'rehearse':
        maintenance_fence(True)
    recovery.check_app_services_stopped()
    recovery.check_writers_exited(DATA)
    pin_target_slot()
    if receipt['mode'] == 'rehearse':
        # The retained data/receipt establishes rehearsal provenance; /run can
        # disappear on reboot or survive an earlier check. Reinstall the policy
        # while stopped so every run gets today's fail-closed sandbox.
        if check_mode_active():
            promote.check_mode(False)
        promote.check_mode(True)
    else:
        if check_mode_active():
            promote.check_mode(False)
        maintenance_fence(False)
    compose('up', '-d', '--no-deps', '--force-recreate', '--wait', '--wait-timeout', '180', 'temporal', 'ui')
    require(namespace() == receipt['archive']['move']['namespace'], 'Restored Temporal namespace differs')
    # The selected application is explicitly started for this move. Only the
    # reconciler may start application slots on subsequent boots.
    for unit in slot_state.app_services():
        state = unit_state(unit)
        if state.get('LoadState') == 'loaded' and state.get('UnitFileState') in {'enabled', 'enabled-runtime'}:
            command('systemctl', 'disable', unit)
    command('systemctl', 'start', app_service())
    command('systemctl', 'start', 'nginx.service')
    if receipt['mode'] == 'cutover':
        if unit_state(RECONCILE)['LoadState'] == 'loaded':
            command('systemctl', 'enable', RECONCILE)
        for unit in ('rill-temporal.service', 'nginx.service', 'finalfm-backup.timer', 'finalfm-health.timer'):
            command('systemctl', 'enable', '--now', unit)
        command('systemctl', 'enable', '--now', 'cloudflared.service')
        # Deliberately preserve the target's S3 timer state, including disabled.
        state = receipt['saved_units']['finalfm-s3-backup.timer']
        if state.get('UnitFileState') in {'enabled', 'enabled-runtime'}:
            command('systemctl', 'enable', *(['--runtime'] if state['UnitFileState'] == 'enabled-runtime' else []), 'finalfm-s3-backup.timer')
        if state['ActiveState'] == 'active':
            command('systemctl', 'start', 'finalfm-s3-backup.timer')
    return save(receipt, 'started')


def verify(receipt):
    require(receipt['phase'] == 'started', 'Target has not started')
    deadline = time.monotonic() + 90
    while True:
        try:
            local_health()
            if receipt['mode'] == 'cutover':
                local_health(workflows=True)
            break
        except (OSError, ValueError, RuntimeError):
            if time.monotonic() >= deadline:
                raise RuntimeError('Target health timed out') from None
            time.sleep(1)
    if receipt['mode'] == 'rehearse':
        require(unit_state('cloudflared.service')['ActiveState'] != 'active', 'Rehearsal tunnel is running')
        listeners = command('ss', '-H', '-ltn', 'sport = :80', timeout=10).splitlines()
        require(listeners and all(line.split()[3] in {'127.0.0.1:80', '[::1]:80'} for line in listeners),
                'Rehearsal nginx must listen only on loopback')
    return save(receipt, 'verified', parity={**receipt['parity'], 'local_nginx_health': True,
                                           'worker_connected': receipt['mode'] == 'cutover'})


def finalizable_receipt(receipt):
    require(receipt.get('mode') == 'cutover' and receipt.get('role') in {'source', 'target'}
            and receipt.get('target_started') is True, 'Finalize requires a cutover with durable target start intent')
    phases = {'failed_stopped', 'retired'} if receipt['role'] == 'source' else {
        'failed_stopped', 'complete_public_unverified', 'complete'}
    require(receipt.get('phase') in phases, 'Move receipt is not finalizable')


def finalize_check(receipt):
    """Read current services and health; never restore, start, stop or enable."""
    finalizable_receipt(receipt)
    if receipt['role'] == 'source':
        for unit in UNITS:
            state = unit_state(unit)
            require(state.get('LoadState') in {'loaded', 'masked', 'not-found'}
                    and state.get('ActiveState') in {'inactive', 'failed'}
                    and (state.get('LoadState') == 'not-found' or state.get('UnitFileState') in {'disabled', 'masked'}
                         or (unit in {slot_state.unit(slot) for slot in slot_state.PORTS}
                             and state.get('UnitFileState') == 'static')),
                    'Source must be stopped and persistently disabled: ' + unit)
        require(not {'temporal', 'ui'} & set(containers()), 'Source Temporal containers are still running')
        for unit in JOBS:
            state = unit_state(unit)
            require(state.get('LoadState') == 'not-found' or state.get('ActiveState') in {'inactive', 'failed'},
                    'Source scheduled job is still running: ' + unit)
    else:
        require(not check_mode_active(), 'Target is in check mode')
        application = unit_state(app_service())
        require(application.get('LoadState') == 'loaded' and application.get('ActiveState') == 'active'
                and application.get('UnitFileState') in {'disabled', 'static'},
                'Target app must be active without independent boot enablement: ' + app_service())
        require(unit_state(RECONCILE).get('LoadState') == 'loaded'
                and unit_state(RECONCILE).get('UnitFileState') == 'enabled',
                'Target reconcile service must be enabled')
        units = ['rill-temporal.service', 'nginx.service', 'cloudflared.service']
        for unit in units:
            state = unit_state(unit)
            require(state.get('LoadState') == 'loaded' and state.get('ActiveState') == 'active'
                    and state.get('UnitFileState') == 'enabled', 'Target must be active and enabled: ' + unit)
        require(active_apps({'units': {unit: unit_state(unit) for unit in slot_state.app_services()}}) == {app_service()},
                'Target has another active app slot')
        require('temporal' in containers(), 'Target Temporal container is not running')
        local_health()
        local_health(workflows=True)
    return receipt


def finalize(receipt, peer):
    finalizable_receipt(peer)
    require(all(receipt.get(key) == peer.get(key) for key in ('run', 'source', 'target', 'mode'))
            and receipt.get('role') != peer.get('role'), 'Finalize needs matching paired receipts')
    finalize_check(receipt)
    return save(receipt, 'retired' if receipt['role'] == 'source' else 'complete', public_verified=True)


def stop(receipt):
    save(receipt, 'stopping')
    fence_target(receipt)
    # Keep data and selected secrets, but prevent reboot activation after a
    # failed start. A fresh move must inspect/abort this incomplete receipt.
    for unit in UNITS:
        if unit_state(unit)['LoadState'] == 'loaded':
            command('systemctl', 'disable', unit)
    return save(receipt, 'failed_stopped')


def abort(receipt, peer):
    require(receipt['role'] == 'source' and receipt['mode'] == 'cutover', 'Only a cutover source can abort')
    require(not receipt['target_started'] and peer.get('run') == receipt['run'] and peer.get('role') == 'target'
            and peer.get('target_started') is False,
            'Abort refused: target start occurred or is uncertain; keep both stopped')
    with promote.deployment_lock(OPS / 'deploy.lock') as deployment:
        require('serving_selection' in receipt, 'Abort refused: move receipt has no serving selection; inspect the source')
        require(receipt['serving_selection'] == serving_selection(),
                'Abort refused: serving selection changed since the move began; inspect the source before recovery')
        save(receipt, 'aborting')
        for unit, state in receipt['saved_units'].items():
            if state['LoadState'] != 'loaded' or unit in slot_state.app_services():
                continue
            enabled = state.get('UnitFileState')
            if enabled in {'enabled', 'enabled-runtime'}:
                command('systemctl', 'enable', *(['--runtime'] if enabled.endswith('-runtime') else []), unit)
            elif enabled == 'disabled':
                command('systemctl', 'disable', unit)
        maintenance_fence(False, deployment=deployment)
        if receipt['saved_containers']:
            compose('up', '-d', '--wait', '--wait-timeout', '180', *receipt['saved_containers'])
        if receipt['saved_units'].get('rill-temporal.service', {}).get('ActiveState') == 'active':
            command('systemctl', 'start', 'rill-temporal.service')
        # Only current serving truth chooses an application, under the same
        # exclusion as deployment. Saved application activity is never replayed.
        require(promote.reconcile(deployment=deployment)['status'] == 'reconciled', 'Source reconciliation did not complete')
    # Nginx's systemd dependency can invoke reconciliation; release exclusion
    # before starting ingress. No application is started from saved activity.
    for unit in ('nginx.service', 'cloudflared.service', *TIMERS):
        if receipt['saved_units'].get(unit, {}).get('ActiveState') == 'active':
            command('systemctl', 'start', unit)
    local_health()
    return save(receipt, 'aborted')


def dispatch(request):
    action = request['action']
    if action == 'inspect':
        return inspect(request['ingress'])
    with operation_lock():
        if action == 'begin':
            return begin(request)
        receipt = read_receipt(request['run'])
        if action == 'status':
            return receipt
        if action == 'target-start-intent':
            require(receipt['role'] == 'source' and receipt['phase'] == 'archived', 'Source is not ready for target start')
            return save(receipt, receipt['phase'], target_started=True)
        if action == 'quiesce':
            require(receipt['mode'] == 'cutover' and receipt['role'] == 'source' and receipt['phase'] == 'begun', 'Invalid quiesce')
            operations = inflight_operations()
            if operations and request.get('allow_inflight') is not True:
                return {'phase': 'blocked_inflight', 'operations': operations[:20], 'more_operations': len(operations) > 20}
            return fence(receipt)
        if action == 'archive':
            return archive_source(receipt)
        if action == 'unpack':
            return unpack(receipt, request['archive'])
        if action == 'restore':
            return restore(receipt)
        if action == 'start':
            return start(receipt)
        if action == 'verify':
            return verify(receipt)
        if action == 'finalize-check':
            return finalize_check(receipt)
        if action == 'finalize':
            return finalize(receipt, request['peer'])
        if action == 'stop':
            return stop(receipt)
        if action == 'abort':
            return abort(receipt, request['peer'])
        if action == 'abort-target':
            require(receipt['role'] == 'target' and not receipt['target_started'], 'Target already started')
            return save(receipt, 'aborted')
        if action == 'abort-rehearsal':
            require(receipt['mode'] == 'rehearse', 'Only a rehearsal can be discarded')
            if receipt['role'] == 'source':
                require(unit_state(app_service())['ActiveState'] == 'active' and not check_mode_active(),
                        'Rehearsal source must still be live')
                local_health()
            else:
                stop_rehearsal(receipt)
            return save(receipt, 'aborted')
        if action == 'finish':
            require(receipt['mode'] == 'rehearse' and receipt['phase'] in {'verified', 'archived'}, 'Invalid rehearsal completion')
            if receipt['role'] == 'target':
                stop_rehearsal(receipt)
            return save(receipt, 'rehearsed')
        if action == 'retire':
            require(receipt['role'] == 'source' and receipt['phase'] == 'archived' and receipt['mode'] == 'cutover', 'Invalid retirement')
            fence_target(receipt)
            for unit, state in receipt['saved_units'].items():
                if state['LoadState'] == 'loaded':
                    command('systemctl', 'disable', unit)
            return save(receipt, 'retired')
        if action == 'complete':
            require(receipt['role'] == 'target' and receipt['phase'] == 'verified', 'Target is not verified')
            return save(receipt, 'complete', public_verified=True)
        if action == 'public-unverified':
            require(receipt['role'] == 'target' and receipt['mode'] == 'cutover'
                    and receipt['phase'] in {'verified', 'complete_public_unverified', 'complete'}
                    and receipt.get('parity', {}).get('local_nginx_health') is True
                    and receipt.get('parity', {}).get('worker_connected') is True,
                    'Target is not locally verified')
            # A lost successful complete reply must not downgrade public proof.
            return receipt if receipt['phase'] == 'complete' else save(receipt, 'complete_public_unverified', public_verified=False)
        raise RuntimeError('Unknown move action')


def transfer(identity, receive):
    with operation_lock():
        receipt = read_receipt(identity)
        if receive:
            require(receipt['role'] == 'target' and receipt['phase'] == 'begun', 'Target is not ready to receive')
            save(receipt, 'receiving')
            path = directory(receipt) / 'archive.tar.gz'
            require(not path.exists(), 'Incoming archive already exists')
            deadline = time.monotonic() + 900
            size = 0
            with path.open('xb') as output:
                while True:
                    require(time.monotonic() < deadline, 'Archive receive timed out')
                    # The SSH transport also has a wall-clock timeout.
                    import select
                    remaining = deadline - time.monotonic()
                    require(remaining > 0 and select.select([sys.stdin.buffer], [], [], remaining)[0], 'Archive receive timed out')
                    chunk = os.read(sys.stdin.buffer.fileno(), 1024 * 1024)
                    if not chunk:
                        break
                    size += len(chunk)
                    require(size <= 100 * 1024**3, 'Incoming archive exceeds bound')
                    output.write(chunk)
                output.flush()
                os.fsync(output.fileno())
            save(receipt, 'received')
        else:
            require(receipt['role'] == 'source' and receipt['phase'] == 'archived', 'Source archive is not ready')
            path = Path(receipt['archive']['archive'])
            require(recovery.sha256(path) == receipt['archive']['archive_sha256'], 'Source archive changed')
            with path.open('rb') as source:
                shutil.copyfileobj(source, sys.stdout.buffer, 1024 * 1024)


def failure_report(error):
    # Do not echo requests, commands, credentials or database payloads. Only
    # this tool's own refusals carry text, so the operator sees why it stopped.
    report = {'error': type(error).__name__}
    if isinstance(error, Refused):
        report['reason'] = str(error)
    return json.dumps(report)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--receive')
    parser.add_argument('--send')
    parser.add_argument('--select-secrets', nargs=2, metavar=('RUN', 'SECRETS'))
    args = parser.parse_args(argv)
    require(os.geteuid() == 0, 'Run as root')
    os.umask(0o077)
    if args.select_secrets:
        require(not args.receive and not args.send, 'Select one operation')
        print(json.dumps(select_secrets(run_id(args.select_secrets[0]), Path(args.select_secrets[1])), sort_keys=True))
    elif args.receive or args.send:
        require(not (args.receive and args.send), 'Select one transfer direction')
        transfer(run_id(args.receive or args.send), bool(args.receive))
    else:
        request = json.loads(sys.stdin.buffer.read(1024 * 1024 + 1))
        print(json.dumps(dispatch(request), sort_keys=True))


if __name__ == '__main__':
    try:
        main()
    except Exception as error:
        print(failure_report(error), file=sys.stderr)
        sys.exit(1)
