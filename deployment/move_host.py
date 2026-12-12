#!/usr/bin/env python3
"""Rehearse or move production using the two named, pinned deployment connections."""

import argparse
from datetime import datetime, timezone
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.parse
import urllib.request
import uuid

import deploy
import recovery
import secret_files
import s3_backup
import slot_state

HEADROOM = 512 * 1024**2
REMOTE = '/srv/finalfm/ops/move_host_remote.py'
PUBLIC_UNVERIFIED_EXIT = 3
PUBLIC_ORIGIN = os.environ.get('FINALFM_PUBLIC_ORIGIN', 'https://rill.example').rstrip('/')
PUBLIC_CHECK_AGENT = f'rill-move-host/1 (+{PUBLIC_ORIGIN})'


class MoveError(RuntimeError):
    pass


class PublicHealthTimeout(MoveError):
    pass


def remote_reason(stderr):
    """The host tool's own refusal text, or a pointer to its receipt."""
    for line in reversed(stderr.splitlines()):
        try:
            report = json.loads(line)
        except ValueError:
            continue
        reason = report.get('reason') if isinstance(report, dict) else None
        if isinstance(reason, str) and reason.isprintable() and 0 < len(reason) <= 300:
            return reason
        break
    return 'inspect its move receipt'


def require(value, reason):
    if not value:
        raise MoveError(reason)


def active(state, unit):
    return state['units'].get(unit, {}).get('ActiveState', 'inactive') not in {'inactive', 'failed'}


def app_service(state):
    """Use the host's observed selection; old receipts remain readable."""
    return state.get('live_service') or (slot_state.unit(state['live_slot'])
                                         if state.get('live_slot') else slot_state.LEGACY)


def active_apps(state):
    return {unit for unit in slot_state.app_services() if active(state, unit)}


def plan(mode, source, target):
    """Pure admission and ordering; observations are explicit, with no I/O."""
    require(mode in {'rehearse', 'cutover'}, 'Select rehearse or cutover')
    require(source['name'] != target['name'] and source['address'] != target['address'], 'Source and target must be different hosts')
    for state in (source, target):
        require(state['tools_match'], 'Install matching host tools before moving')
        require(state['description'] is not None, 'Host must be bootstrapped (host.json is missing)')
        receipt = state.get('receipt')
        require(receipt is None or receipt.get('phase') in {'rehearsed', 'complete', 'retired', 'aborted'},
                'Interrupted move detected; inspect receipts, --abort before target start or --finalize a verified live cutover')
    require(active(source, app_service(source)) and active(source, 'nginx.service') and not source['check_mode'], 'Source must be running live')
    require(active_apps(source) == {app_service(source)}, 'Wait for the previous app slot to finish draining before a host move')
    require('temporal' in source['containers'] and source['release'], 'Source Temporal and exact release are required')
    previous = target.get('receipt') or {}
    retained_rehearsal = previous.get('mode') == 'rehearse' and previous.get('role') == 'target'
    checked_rehearsal = (target['check_mode'] and retained_rehearsal
                         and active_apps(target) <= {app_service(target)})
    require(not active_apps(target) or checked_rehearsal, 'Target app must not be running live')
    require('temporal' not in target['containers'] or checked_rehearsal, 'Target Temporal must not be running live')
    require(not active(target, 'cloudflared.service'), 'Stop target tunnel before moving')
    require(not target.get('jobs_running'), 'Stop target backup/health/S3 jobs before moving')
    require(target['empty'] or target['release'] == source['release'], 'Source and target releases differ')
    if mode == 'rehearse':
        require(target['empty'] or retained_rehearsal, 'Rehearsal target must be empty or hold only a previous rehearsal')
    # Budget compressed transfer plus extraction, a replacement data directory,
    # retained target data, release unpacking and PostgreSQL restore. Check again
    # against actual tar headers before copying or restoring anything.
    estimate = max(source['archive_estimate'], 1)
    require(source['free_bytes'] >= estimate * 3 + HEADROOM, 'Insufficient source disk for archive')
    require(target['free_bytes'] >= estimate * 4 + HEADROOM, 'Insufficient target disk for restore')
    steps = ['begin', 'archive', 'transfer', 'unpack', 'secrets', 'restore', 'start', 'verify']
    if mode == 'cutover':
        steps.insert(1, 'quiesce')
        steps.extend(['retire', 'dns', 'public', 'complete'])
    else:
        steps.append('finish')
    return steps


def validate_archive(archive, expected):
    deadline = time.monotonic() + 600
    require(archive.stat().st_size == expected['archive_bytes'] and recovery.sha256(archive) == expected['archive_sha256'],
            'Transferred archive SHA-256 differs from source')
    # Read the small manifests, and stream-check every allowed payload. Never
    # extract secrets or private content onto the operator machine.
    with tarfile.open(archive, 'r:gz') as bundle:
        members = bundle.getmembers()
        require(len(members) <= 100000 and len({m.name for m in members}) == len(members), 'Invalid archive members')
        by_name = {m.name: m for m in members}
        for member in members:
            name = Path(member.name)
            require(not name.is_absolute() and '..' not in name.parts and (member.isfile() or member.isdir()), 'Unsafe archive member')
        expanded = sum(m.size for m in members if m.isfile())
        require(expanded <= s3_backup.MAX_EXPANDED_BYTES, 'Archive exceeds existing recovery validation size bound')
        manifest_entry = by_name.get('snapshot/backup.json')
        require(manifest_entry and manifest_entry.isfile() and manifest_entry.size <= 8 * 1024**2, 'Missing snapshot manifest')
        manifest = json.load(bundle.extractfile(manifest_entry))
        require(manifest.get('format') == 1 and manifest.get('artifact_sha256') == expected['artifact_sha256']
                and manifest.get('move') == expected['move'], 'Archive snapshot manifest differs')
        hashes = {'snapshot/' + name: digest for name, digest in manifest['files'].items()}
        hashes['release.tar.gz'] = manifest['artifact_sha256']
        hashes.update({'temporal/' + name: digest for name, digest in expected['temporal_files_sha256'].items()})
        extra = {'snapshot/backup.json', 'temporal/FILES.sha256'}
        actual_files = {m.name for m in members if m.isfile()}
        require(actual_files == set(hashes) | extra, 'Archive contains missing/extra files (secrets are forbidden)')
        temporal_lines = ''.join(f'{digest}  {name}\n' for name, digest in expected['temporal_files_sha256'].items())
        # Hash JSON key order need not survive transport. Compare parsed lines.
        actual_lines = bundle.extractfile(by_name['temporal/FILES.sha256']).read(65537).decode().splitlines()
        require(sorted(actual_lines) == sorted(temporal_lines.splitlines()), 'Temporal manifest differs')
        import hashlib
        for name, digest in hashes.items():
            require(re.fullmatch(r'[a-f0-9]{64}', digest), 'Invalid payload checksum')
            value = hashlib.sha256()
            with bundle.extractfile(by_name[name]) as stream:
                for chunk in iter(lambda: stream.read(1024**2), b''):
                    require(time.monotonic() < deadline, 'Archive payload validation timed out')
                    value.update(chunk)
            require(value.hexdigest() == digest, 'Archive payload differs: ' + name)
    return manifest, expanded


class SSHTransport:
    """Only this edge knows SSH. Both connections are built by deploy.py."""
    def __init__(self, targets, temporary):
        self.targets, self.temporary, self.connections = targets, temporary, {}
        for name in targets:
            stage = temporary / name
            stage.mkdir(mode=0o700)
            self.connections[name] = deploy.configured_identity(stage, host=name)

    def arguments(self, name, remote):
        key, hosts, user, address = self.connections[name]
        options, destination = deploy.ssh_connection(key, hosts, user, address)
        return ['ssh', *options, '-T', '--', destination, remote]

    def tools(self, name):
        deploy.verify_remote_tools(*self.connections[name])

    def call(self, name, action, **values):
        payload = json.dumps({'action': action, **values})
        result = subprocess.run(self.arguments(name, 'sudo -n ' + REMOTE), input=payload, text=True,
                                capture_output=True, timeout=1800 if action in {'archive', 'restore'} else 600)
        if result.returncode != 0:
            raise MoveError(f'{name}: {action} failed: {remote_reason(result.stderr)}')
        try:
            receipt = json.loads(result.stdout)
        except ValueError:
            raise MoveError(f'{name}: invalid {action} receipt') from None
        require(isinstance(receipt, dict), 'Invalid host receipt')
        return receipt

    def transfer(self, source, target, identity, expected, archive):
        require(shutil.disk_usage(archive.parent).free >= expected['archive_bytes'] + HEADROOM,
                'Insufficient operator disk for archive relay')
        # Two bounded streams through a private operator file; neither host
        # receives the other host's key, address, credentials or connection.
        with archive.open('xb') as destination:
            result = subprocess.run(self.arguments(source, 'sudo -n ' + REMOTE + ' --send ' + identity),
                                    stdin=subprocess.DEVNULL, stdout=destination, stderr=subprocess.PIPE, timeout=900)
        require(result.returncode == 0, 'Source archive stream failed')
        archive.chmod(0o600)
        _, expanded = validate_archive(archive, expected)
        state = self.call(target, 'inspect', ingress=self.targets[target]['ingress'])
        require(state['free_bytes'] >= expected['archive_bytes'] + 3 * expanded + 512 * 1024**2 + HEADROOM,
                'Insufficient target disk for actual archive expansion and restore')
        print(f'Archive: {expected["archive_bytes"]} bytes; expanded {expanded}; target free {state["free_bytes"]}', flush=True)
        with archive.open('rb') as stream:
            result = subprocess.run(self.arguments(target, 'sudo -n ' + REMOTE + ' --receive ' + identity),
                                    stdin=stream, capture_output=True, timeout=900)
        require(result.returncode == 0, 'Target archive stream failed')

    def secrets(self, source, target, identity, archive, first):
        values, blob = deploy.encrypted_secrets(deploy.ROOT)
        registry = deploy.remote_preflight(*self.connections[source])
        secret_files.validate(values, registry['provider_names'], selected_providers=registry['selected_providers'])
        key, hosts, user, address = self.connections[target]
        if first:
            with tarfile.open(archive, 'r:gz') as package:
                member = package.getmember('release.tar.gz')
                require(member.isfile() and member.size <= 256 * 1024**2, 'Invalid embedded source release')
                release = self.temporary / 'release.tar.gz'
                with package.extractfile(member) as stream, release.open('xb') as output:
                    shutil.copyfileobj(stream, output, 1024**2)
            digest = recovery.sha256(release)
            return deploy.upload(release, digest, key, hosts, user, values, blob, address,
                                 first_install=True, provider_preflight=registry)
        return deploy.upload(None, None, key, hosts, user, values, blob, address, move_run=identity)


TUNNEL_STEP = ('No DNS change: retain the same tunnel, token and public hostname. '
               'The old cloudflared connector must be stopped and disabled before the target connector starts; '
               'Cloudflare can route to either connector while both are connected.')


def public_health(target, timeout=600, *, clock=time.monotonic, sleep=time.sleep, opener=None):
    client = opener or urllib.request.build_opener(urllib.request.ProxyHandler({}))
    deadline = clock() + timeout
    while clock() < deadline:
        try:
            # Cloudflare's Browser Integrity Check answers Python-urllib's default
            # agent with 403 (error 1010), so name this client explicitly.
            request = urllib.request.Request(PUBLIC_ORIGIN + '/health', headers={'Cache-Control': 'no-cache',
                                                                                'User-Agent': PUBLIC_CHECK_AGENT})
            with client.open(request, timeout=min(8, max(.1, deadline - clock()))) as response:
                ok = (response.status == 200 and json.loads(response.read(1024)) == {'status': 'ok'}
                      and bool(response.headers.get('cf-ray')))
                if ok:
                    return True
        except (OSError, ValueError, AttributeError):
            pass
        sleep(min(2, max(0, deadline - clock())))
    raise PublicHealthTimeout('Public health timed out after ' + str(timeout) + 's; public routing remains unverified.')


def finalize_command(source, target):
    return f'python3 deployment/move_host.py cutover --from {source["name"]} --to {target["name"]} --finalize'


def execute(mode, source, target, transport, archive, *, identity=None, await_public=True, public_timeout=600,
            public=public_health, output=print, allow_inflight=False):
    states = []
    for host in (source, target):
        transport.tools(host['name'])
        state = transport.call(host['name'], 'inspect', ingress=host['ingress'])
        states.append({**host, **state, 'tools_match': True})
    before_source, before_target = states
    steps = plan(mode, before_source, before_target)
    output('Disk preflight: source free ' + str(before_source['free_bytes']) + '; target free '
           + str(before_target['free_bytes']) + '; estimated archive payload ' + str(before_source['archive_estimate']))
    identity = identity or uuid.uuid4().hex
    require(re.fullmatch(r'[a-f0-9]{32}', identity), 'Invalid move ID')
    common = dict(run=identity, mode=mode, source=source['name'], target=target['name'])
    timings, started, target_intent = {}, time.monotonic(), False
    sole_target_verified = False
    def finished(phase, checkpoint):
        timings[phase + '_seconds'] = round(time.monotonic() - checkpoint, 3)
        timings[phase + '_at'] = datetime.now(timezone.utc).isoformat()
    source_begun = target_begun = False
    try:
        transport.call(source['name'], 'begin', **common, ingress=source['ingress'], role='source')
        source_begun = True
        transport.call(target['name'], 'begin', **common, ingress=target['ingress'], role='target', release=before_source['release'])
        target_begun = True
        if 'quiesce' in steps:
            state = transport.call(source['name'], 'quiesce', run=identity, allow_inflight=allow_inflight)
            if state.get('phase') == 'blocked_inflight':
                output('Source production operations in flight: ' + json.dumps(state['operations'], sort_keys=True)
                       + (' (more omitted)' if state['more_operations'] else ''))
                raise MoveError('Source remains live: wait for production operations to finish or retry with --allow-inflight. '
                                'Clear this pre-start move with --abort before retrying.')
            timings['traffic_closed'] = state['traffic_closed_at']
        checkpoint = time.monotonic()
        state = transport.call(source['name'], 'archive', run=identity)
        expected = state['archive']
        require(expected['artifact_sha256'] == before_source['release'], 'Source archive is not its exact current release')
        finished('archive', checkpoint)
        checkpoint = time.monotonic()
        transport.transfer(source['name'], target['name'], identity, expected, archive)
        finished('transfer', checkpoint)
        transport.call(target['name'], 'unpack', run=identity, archive=expected)
        transport.secrets(source['name'], target['name'], identity, archive, before_target['empty'])
        checkpoint = time.monotonic()
        transport.call(target['name'], 'restore', run=identity)
        finished('restore', checkpoint)
        checkpoint = time.monotonic()
        # Record the target intent on BOTH hosts before issuing start. Loss of
        # its reply (or operator death) must never make source abort seem safe.
        transport.call(source['name'], 'target-start-intent', run=identity)
        target_intent = True
        transport.call(target['name'], 'start', run=identity)
        finished('start', checkpoint)
        verified = transport.call(target['name'], 'verify', run=identity)
        output('Parity: ' + json.dumps(verified['parity'], sort_keys=True))
        if mode == 'cutover':
            transport.call(source['name'], 'retire', run=identity)
            # Quiesce persistently disables the source before start intent;
            # verify proves target parity, local nginx and the live worker;
            # retire stops/disables every source unit and container again.
            # Only after BOTH verify and retire replies can later failures
            # leave a verified sole writer running. A lost reply before this
            # boundary remains uncertain and uses conservative stop-both.
            sole_target_verified = True
            output(TUNNEL_STEP)
            if await_public:
                checkpoint = time.monotonic()
                public(target, public_timeout)
                finished('public', checkpoint)
            output('Public verified: ' + ('yes' if await_public else 'no (--no-await-public)'))
            transport.call(target['name'], 'complete' if await_public else 'public-unverified', run=identity)
            if await_public:
                output('Follow-up: change deployment/hosts.json default to ' + target['name'] + ' in a commit.')
            else:
                output('Verify public routing and finalize later: ' + finalize_command(source, target))
        else:
            transport.call(target['name'], 'finish', run=identity)
            transport.call(source['name'], 'finish', run=identity)
        timings['total_seconds'] = round(time.monotonic() - started, 3)
        output('Timings: ' + json.dumps(timings, sort_keys=True))
        return {'run': identity, 'mode': mode, 'parity': verified['parity'], 'timings': timings,
                'public_verified': bool(mode == 'cutover' and await_public)}
    except BaseException as error:
        if sole_target_verified:
            # DNS/dashboard delays and receipt/transport failures after the
            # boundary cannot create another writer. Stopping the only live
            # verified target would add an outage without adding safety.
            try:
                phase = transport.call(target['name'], 'public-unverified', run=identity)['phase']
            except BaseException:
                phase = 'RECEIPT UNCONFIRMED: inspect --status'
            output('Target left running; source remains retired. Target receipt: ' + phase)
            output(TUNNEL_STEP)
            output('Verify public routing and finalize later: ' + finalize_command(source, target))
        elif target_intent:
            stopped = {}
            for host in ((target, source) if mode == 'cutover' else (target,)):
                try:
                    stopped[host['name']] = transport.call(host['name'], 'stop', run=identity)['phase']
                except BaseException:
                    stopped[host['name']] = 'STOP UNCONFIRMED: inspect locally before any restart'
            output('After target start failure: ' + json.dumps(stopped, sort_keys=True))
            if mode == 'cutover':
                output('Both hosts must remain stopped. Inspect paired receipts with: '
                       f'python3 deployment/move_host.py cutover --from {source["name"]} --to {target["name"]} --status. '
                       'Do not use --abort. Recover the target with the retained exact archive and stopped-data runbook, '
                       'or reconcile its writes before a reverse cutover; never start the old source independently.')
            else:
                output('Rehearsal source remains live; target stop state is shown above. Inspect with: '
                       f'python3 deployment/move_host.py rehearse --from {source["name"]} --to {target["name"]} --status. '
                       'Clear the failed rehearsal with the same command and --abort after confirming its target stopped.')
        elif mode == 'cutover' and source_begun:
            output('Before target start: source may still be live or may be fenced; inspect --status. Abort with: '
                   f'python3 deployment/move_host.py cutover --from {source["name"]} --to {target["name"]} --abort')
        if isinstance(error, (KeyboardInterrupt, SystemExit)):
            raise
        if isinstance(error, MoveError):
            raise
        raise MoveError('Move failed (' + type(error).__name__ + '); inspect both receipts. No retry was started.') from None


def finalize_receipts(source, target, receipt, peer):
    """Pure pairing/phase admission, including an interrupted final receipt write."""
    require(receipt and peer and receipt.get('run') == peer.get('run')
            and re.fullmatch(r'[a-f0-9]{32}', receipt.get('run', '')), 'Finalize needs matching paired run receipts')
    for value, role in ((receipt, 'source'), (peer, 'target')):
        require(value.get('role') == role and value.get('mode') == 'cutover'
                and value.get('source') == source['name'] and value.get('target') == target['name'],
                'Finalize receipt identity differs')
        require(value.get('target_started') is True, 'Finalize requires durable target start intent')
    require(receipt.get('phase') in {'failed_stopped', 'retired'}, 'Source receipt is not finalizable')
    require(peer.get('phase') in {'failed_stopped', 'complete_public_unverified', 'complete'},
            'Target receipt is not finalizable')
    return receipt['run']


def finalize_move(source, target, transport, *, public=None, public_timeout=600, output=print):
    """Observe both hosts/public routing, then update only their paired receipts."""
    require(source['name'] != target['name'] and source['address'] != target['address'], 'Source and target must be different hosts')
    states = []
    for host in (source, target):
        transport.tools(host['name'])
        states.append(transport.call(host['name'], 'inspect', ingress=host['ingress']))
    identity = finalize_receipts(source, target, *(state.get('receipt') for state in states))
    # Host checks are locked and read-only. They check current service states,
    # not saved startup states or the stale failed_stopped phase alone.
    receipt = transport.call(source['name'], 'finalize-check', run=identity)
    peer = transport.call(target['name'], 'finalize-check', run=identity)
    finalize_receipts(source, target, receipt, peer)
    (public or public_health)(target, public_timeout)
    # Save source first. Either lost reply/write is retryable because retired
    # and complete are admitted above; no retry starts or stops a service.
    receipt = transport.call(source['name'], 'finalize', run=identity, peer=peer)
    peer = transport.call(target['name'], 'finalize', run=identity, peer=receipt)
    output(f'Move {identity} finalized: {target["name"]} complete, {source["name"]} retired; '
           'local services and public health verified. No services changed.')
    return {'run': identity, 'mode': 'cutover', 'source_phase': receipt['phase'], 'target_phase': peer['phase'],
            'public_verified': True}


def abort_move(source, target, transport):
    states = [transport.call(host['name'], 'inspect', ingress=host['ingress']) for host in (source, target)]
    receipt, peer = (state.get('receipt') for state in states)
    require(receipt and receipt['role'] == 'source' and receipt['source'] == source['name']
            and receipt['target'] == target['name'], 'Abort needs the source move receipt')
    paired = peer is not None and peer.get('run') == receipt['run']
    if not paired:
        require(receipt['phase'] == 'begun' and (peer is None or peer.get('phase') in {'complete', 'retired', 'aborted', 'rehearsed'}),
                'Abort needs matching paired receipts after source quiesce')
        peer = {'run': receipt['run'], 'role': 'target', 'target_started': False}
    require(peer['role'] == 'target', 'Invalid target receipt role')
    require(receipt['mode'] == 'cutover' and not receipt['target_started'] and not peer['target_started'],
            'Abort refused: target started or start was authorized; keep both stopped')
    require(not active_apps(states[1]) and 'temporal' not in states[1]['containers'], 'Abort refused: target is running')
    if paired:
        transport.call(target['name'], 'stop', run=receipt['run'])
    result = transport.call(source['name'], 'abort', run=receipt['run'], peer=peer)
    if paired:
        transport.call(target['name'], 'abort-target', run=receipt['run'])
    return result


def abort_rehearsal(source, target, transport):
    """Discard check-mode state without touching live source service state."""
    states = [transport.call(host['name'], 'inspect', ingress=host['ingress']) for host in (source, target)]
    receipt, peer = (state.get('receipt') for state in states)
    require(receipt and receipt['mode'] == 'rehearse' and receipt['source'] == source['name']
            and receipt['target'] == target['name'], 'No matching source rehearsal receipt')
    require(active(states[0], app_service(states[0])) and not states[0]['check_mode'], 'Rehearsal source is not live')
    paired = peer is not None and peer.get('run') == receipt['run']
    require(paired or receipt['phase'] == 'begun', 'Inspect unpaired rehearsal receipts before aborting')
    checked_target = paired and states[1]['check_mode'] and active_apps(states[1]) <= {app_service(states[1])}
    require(not active_apps(states[1]) or checked_target, 'Refuse to stop a live target')
    require('temporal' not in states[1]['containers'] or (paired and states[1]['check_mode']), 'Refuse to stop live target Temporal')
    if paired:
        require(peer['mode'] == 'rehearse' and peer['role'] == 'target', 'Target is not a rehearsal')
        transport.call(target['name'], 'abort-rehearsal', run=receipt['run'])
    return transport.call(source['name'], 'abort-rehearsal', run=receipt['run'])


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('mode', choices=['rehearse', 'cutover'])
    parser.add_argument('--from', dest='source', required=True)
    parser.add_argument('--to', dest='target', required=True)
    operation = parser.add_mutually_exclusive_group()
    operation.add_argument('--abort', action='store_true', help='Abort a cutover before start intent, or discard a checked rehearsal')
    operation.add_argument('--status', action='store_true', help='Read each host receipt without changing anything')
    operation.add_argument('--finalize', action='store_true', help='Verify a live cutover target and finish paired receipts without changing services')
    parser.add_argument('--await-public', action=argparse.BooleanOptionalAction, default=True)
    parser.add_argument('--public-timeout', type=int, default=600)
    parser.add_argument('--allow-inflight', action='store_true', help='Allow cutover to interrupt open production operations; paid work may repeat')
    args = parser.parse_args(argv)
    require(args.source != args.target, 'Source and target must differ')
    require(not args.finalize or args.mode == 'cutover', '--finalize requires cutover')
    require(not args.finalize or args.await_public, '--finalize requires public verification')
    require(1 <= args.public_timeout <= 3600, 'Public timeout must be 1–3600 seconds')
    source, target = deploy.selected_target(args.source), deploy.selected_target(args.target)
    with tempfile.TemporaryDirectory(prefix='rill-move-') as directory:
        temporary = Path(directory)
        transport = SSHTransport({source['name']: source, target['name']: target}, temporary)
        if args.status:
            result = {host['name']: transport.call(host['name'], 'inspect', ingress=host['ingress']) for host in (source, target)}
            print(json.dumps(result, sort_keys=True))
            return 0
        try:
            if args.finalize:
                result = finalize_move(source, target, transport, public_timeout=args.public_timeout)
            elif args.abort:
                abort = abort_move if args.mode == 'cutover' else abort_rehearsal
                result = abort(source, target, transport)
            else:
                result = execute(args.mode, source, target, transport, temporary / 'archive.tar.gz',
                                 await_public=args.await_public, public_timeout=args.public_timeout, allow_inflight=args.allow_inflight)
        except PublicHealthTimeout as error:
            print(str(error), file=sys.stderr)
            return PUBLIC_UNVERIFIED_EXIT
        print(json.dumps(result, sort_keys=True))
    return 0


if __name__ == '__main__':
    try:
        sys.exit(main())
    except Exception as error:
        # SOPS/transport failures must not echo payload-bearing exception text.
        raise SystemExit(str(error) if isinstance(error, MoveError) else 'Move failed (' + type(error).__name__ + ')') from None
