"""Operator move tests use an independent host-state model, never SSH."""

from contextlib import redirect_stderr, redirect_stdout
from copy import deepcopy
from email.message import Message
import hashlib
import io
import json
from pathlib import Path
from types import SimpleNamespace
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import move_host as move


RUN = 'a' * 32
RELEASE = 'b' * 64
UNITS = ('finalfm.service', 'rill-temporal.service', 'nginx.service', 'cloudflared.service',
         'finalfm-backup.timer', 'finalfm-health.timer', 'finalfm-s3-backup.timer')
EC2 = {'name': 'ec2', 'address': '198.51.100.20', 'ingress': 'cloudflare-tunnel'}
HOME = {'name': 'home', 'address': '192.0.2.20', 'ingress': 'cloudflare-tunnel'}


def host_state(host, *, live=False, empty=False):
    units = {name: {'LoadState': 'loaded', 'ActiveState': 'inactive', 'UnitFileState': 'disabled', 'MainPID': '0'}
             for name in UNITS}
    if live:
        for name in ('finalfm.service', 'rill-temporal.service', 'nginx.service', 'finalfm-backup.timer', 'finalfm-health.timer'):
            units[name].update(ActiveState='active', UnitFileState='enabled', MainPID='101')
        if host['ingress'] == 'cloudflare-tunnel':
            units['cloudflared.service'].update(ActiveState='active', UnitFileState='enabled', MainPID='102')
    elif host['ingress'] == 'cloudflare-tunnel':
        # The bootstrap's loopback nginx can already be running on an empty VM.
        units['nginx.service'].update(ActiveState='active', UnitFileState='enabled', MainPID='103')
        units['cloudflared.service']['UnitFileState'] = 'enabled'
    return {**host, 'description': {'name': host['name'], 'ingress': host['ingress'], 'public_origin': 'https://rill.example'},
            'tools_match': True, 'units': units, 'containers': ['postgres', 'temporal'] if live else [],
            'release': None if empty else RELEASE, 'empty': empty, 'check_mode': False, 'receipt': None, 'jobs_running': [],
            'free_bytes': 20 * 1024**3, 'archive_estimate': 1024**2, 'nginx_health': True, 'workflow_health': True}


class FakeHosts:
    """Physical writers and service enablement are independent of planner steps.

    Calls may fail before the host accepts them or after their effects when a
    reply is lost. Writer samples observe every mutation, including failures.
    """
    def __init__(self, source=EC2, target=HOME, *, empty=True, failure=None):
        self.source, self.target = deepcopy(source), deepcopy(target)
        self.states = {source['name']: host_state(source, live=True),
                       target['name']: host_state(target, empty=empty)}
        self.data = {source['name']: {'rows': {'stories': 7, 'sessions': 3}, 'audio': [100, 250],
                                      'namespace': 'rill', 'open_workflows': 4, 'writes': 0},
                     target['name']: {'rows': {}, 'audio': [], 'namespace': None, 'open_workflows': 0, 'writes': 0}}
        self.events, self.samples, self.receipt_history = [], [], []
        self.snapshots = {}
        self.failure, self.failed = failure, False
        self.archive_digest = RELEASE
        self.first_installs = []
        self.archive_was_live = []
        self.sample('initial')

    def writers(self):
        return {name for name, state in self.states.items()
                if state['units']['finalfm.service']['ActiveState'] == 'active' and not state['check_mode']}

    def sample(self, event):
        self.samples.append((event, set(self.writers())))

    def fail(self, host, action, timing):
        if not self.failed and self.failure == (host, action, timing):
            self.failed = True
            raise OSError('injected transport failure: ' + action)

    def edge(self, host, action, operation):
        self.events.append((host, action))
        self.fail(host, action, 'before')
        result = operation()
        self.sample((host, action))
        self.fail(host, action, 'after')
        return deepcopy(result)

    def tools(self, name):
        return self.edge(name, 'tools', lambda: None)

    def fence(self, name, *, keep_postgres=False):
        state = self.states[name]
        for item in state['units'].values():
            item.update(ActiveState='inactive', UnitFileState='disabled', MainPID='0')
        state['containers'] = [service for service in state['containers'] if keep_postgres and service == 'postgres']

    def save(self, name, phase, **extra):
        self.states[name]['receipt'].update(phase=phase, **extra)
        value = deepcopy(self.states[name]['receipt'])
        self.receipt_history.append((name, value))
        return value

    def call(self, name, action, **values):
        def operation():
            state = self.states[name]
            if action == 'inspect':
                return state
            if action == 'begin':
                state['receipt'] = {**values, 'phase': 'begun', 'target_started': False,
                                    'saved_units': deepcopy(state['units']), 'saved_containers': list(state['containers']),
                                    'saved_check': state['check_mode']}
                if values['role'] == 'target':
                    self.fence(name)
                return self.save(name, 'begun')
            receipt = state['receipt']
            if action == 'quiesce':
                operations = state.get('inflight_operations', [])
                if operations and values.get('allow_inflight') is not True:
                    return {'phase': 'blocked_inflight', 'operations': operations, 'more_operations': False}
                self.fence(name, keep_postgres=True)
                return self.save(name, 'quiesced', traffic_closed_at='2026-10-19T12:00:00+00:00')
            if action == 'archive':
                self.archive_was_live.append(name in self.writers())
                self.snapshots[values['run']] = deepcopy(self.data[name])
                expected = {'artifact_sha256': self.archive_digest, 'archive_bytes': 1000,
                            'archive_sha256': 'c' * 64, 'temporal_files_sha256': {},
                            'move': {'namespace': self.data[name]['namespace'], 'open_workflows': self.data[name]['open_workflows']}}
                return self.save(name, 'archived', archive=expected)
            if action == 'unpack':
                return self.save(name, 'unpacked', archive=values['archive'])
            if action == 'restore':
                if name in self.writers():
                    raise AssertionError('the model refuses restore over a live target')
                self.data[name] = deepcopy(self.snapshots[values['run']])
                return self.save(name, 'restored')
            if action == 'target-start-intent':
                return self.save(name, receipt['phase'], target_started=True)
            if action == 'start':
                self.save(name, 'starting', target_started=True)
                state['check_mode'] = receipt['mode'] == 'rehearse'
                state['containers'] = ['postgres', 'temporal']
                for unit in ('finalfm.service', 'nginx.service'):
                    state['units'][unit].update(ActiveState='active', MainPID='200')
                if not state['check_mode']:
                    for unit in ('finalfm.service', 'rill-temporal.service', 'nginx.service',
                                 'finalfm-backup.timer', 'finalfm-health.timer'):
                        state['units'][unit].update(ActiveState='active', UnitFileState='enabled', MainPID='200')
                    if state['ingress'] == 'cloudflare-tunnel':
                        state['units']['cloudflared.service'].update(ActiveState='active', UnitFileState='enabled')
                    # Starting live production can commit immediately. Source
                    # data must never be restarted automatically after this.
                    self.data[name]['writes'] += 1
                return self.save(name, 'started')
            if action == 'verify':
                snapshot = self.snapshots[values['run']]
                if any(self.data[name][key] != snapshot[key] for key in ('rows', 'audio', 'namespace', 'open_workflows')):
                    raise RuntimeError('snapshot parity mismatch')
                return self.save(name, 'verified', parity={'matches_archive': True, 'table_rows': snapshot['rows'],
                                  'audio_files': len(snapshot['audio']), 'audio_bytes': sum(snapshot['audio']),
                                  'namespace': snapshot['namespace'], 'open_workflows': snapshot['open_workflows'],
                                  'sqlite_integrity_check': 'ok', 'local_nginx_health': True,
                                  'worker_connected': not state['check_mode']})
            if action in {'stop', 'retire'}:
                self.fence(name)
                return self.save(name, 'retired' if action == 'retire' else 'failed_stopped')
            if action == 'complete':
                return self.save(name, 'complete', public_verified=True)
            if action == 'public-unverified':
                return receipt if receipt['phase'] == 'complete' else self.save(name, 'complete_public_unverified', public_verified=False)
            if action in {'finalize-check', 'finalize'}:
                if receipt['role'] == 'source':
                    if any(unit['ActiveState'] not in {'inactive', 'failed'} or unit['UnitFileState'] != 'disabled'
                           for unit in state['units'].values()) or state['containers'] or state['jobs_running']:
                        raise move.MoveError('Source is not persistently fenced')
                else:
                    required = ['finalfm.service', 'rill-temporal.service', 'nginx.service']
                    if state['ingress'] == 'cloudflare-tunnel':
                        required.append('cloudflared.service')
                    if any(state['units'][unit]['ActiveState'] != 'active' or state['units'][unit]['UnitFileState'] != 'enabled'
                           for unit in required) or state['check_mode'] or 'temporal' not in state['containers']:
                        raise move.MoveError('Target is not persistently running')
                    if not state['nginx_health'] or not state['workflow_health']:
                        raise move.MoveError('Target health failed')
                if action == 'finalize-check':
                    return receipt
                return self.save(name, 'retired' if receipt['role'] == 'source' else 'complete', public_verified=True)
            if action == 'finish':
                if receipt['role'] == 'target':
                    self.fence(name)
                    state['check_mode'] = False
                return self.save(name, 'rehearsed')
            if action == 'abort':
                if receipt['target_started'] or values['peer']['target_started']:
                    raise RuntimeError('cannot abort after target start intent')
                state['units'] = deepcopy(receipt['saved_units'])
                state['containers'] = list(receipt['saved_containers'])
                state['check_mode'] = receipt['saved_check']
                return self.save(name, 'aborted', health_verified=True)
            if action == 'abort-target':
                return self.save(name, 'aborted')
            if action == 'abort-rehearsal':
                if receipt['mode'] != 'rehearse':
                    raise RuntimeError('only a rehearsal can be discarded')
                if receipt['role'] == 'target':
                    if name in self.writers():
                        raise RuntimeError('cannot discard a live production target')
                    self.fence(name)
                    state['check_mode'] = False
                return self.save(name, 'aborted')
            raise AssertionError('Unexpected model action ' + action)
        return self.edge(name, action, operation)

    def transfer(self, source, target, identity, expected, archive):
        return self.edge(target, 'transfer', lambda: self.save(target, 'received'))

    def secrets(self, source, target, identity, archive, first):
        def operation():
            self.first_installs.append(first)
            if first:
                self.states[target].update(release=self.archive_digest, empty=False)
        return self.edge(target, 'secrets', operation)

    def public(self, target, timeout):
        return self.edge(target['name'], 'public', lambda: True)


class MovePlanningTests(unittest.TestCase):
    def test_move_plan_uses_green_source_and_refuses_another_draining_slot(self):
        source = host_state(EC2, live=True)
        target = host_state(HOME, empty=True)
        source['units']['finalfm@green.service'] = source['units'].pop('finalfm.service')
        source['live_slot'] = 'green'
        source['live_service'] = 'finalfm@green.service'
        self.assertIn('quiesce', move.plan('cutover', source, target))
        # A second process can hold database/media files even while nginx uses
        # green; host movement must wait for its full drain before archiving.
        source['units']['finalfm@blue.service'] = {'ActiveState': 'deactivating'}
        with self.assertRaisesRegex(move.MoveError, 'draining'):
            move.plan('cutover', source, target)

    def test_move_plan_refuses_a_live_target_slot_even_when_legacy_is_stopped(self):
        source = host_state(EC2, live=True)
        target = host_state(HOME, empty=True)
        target['units']['finalfm@green.service'] = {'ActiveState': 'active'}
        with self.assertRaisesRegex(move.MoveError, 'Target app'):
            move.plan('cutover', source, target)

    def setUp(self):
        self.source = host_state(EC2, live=True)
        self.target = host_state(HOME, empty=True)

    def test_pure_plan_keeps_snapshot_before_transfer_and_start_after_restore(self):
        before = deepcopy((self.source, self.target))
        with patch.object(move.subprocess, 'run', side_effect=AssertionError('pure plan attempted I/O')):
            online = move.plan('rehearse', self.source, self.target)
            offline = move.plan('cutover', self.source, self.target)
        self.assertEqual((self.source, self.target), before)
        self.assertNotIn('quiesce', online)
        self.assertLess(offline.index('quiesce'), offline.index('archive'))
        for steps in (online, offline):
            self.assertLess(steps.index('archive'), steps.index('transfer'))
            self.assertLess(steps.index('restore'), steps.index('start'))
            self.assertLess(steps.index('start'), steps.index('verify'))
        self.assertLess(offline.index('verify'), offline.index('retire'))

    def test_each_host_requires_current_tools_and_interrupted_receipts_refuse(self):
        for role in ('source', 'target'):
            for change, reason in (({'tools_match': False}, 'host tools'),
                                   ({'description': None}, 'bootstrapped'),
                                   ({'receipt': {'phase': 'restoring'}}, 'Interrupted move')):
                source, target = deepcopy(self.source), deepcopy(self.target)
                (source if role == 'source' else target).update(change)
                with self.subTest(role=role, change=change), self.assertRaisesRegex(move.MoveError, reason):
                    move.plan('cutover', source, target)

    def test_same_host_name_or_address_cannot_move_to_itself(self):
        for change in ({'name': self.source['name']}, {'address': self.source['address']}):
            with self.subTest(change=change), self.assertRaisesRegex(move.MoveError, 'different hosts'):
                move.plan('cutover', self.source, {**self.target, **change})

    def test_live_target_app_temporal_and_tunnel_are_refused_before_any_restore(self):
        for mode in ('rehearse', 'cutover'):
            for unit in ('finalfm.service', 'cloudflared.service'):
                target = deepcopy(self.target)
                target['units'][unit]['ActiveState'] = 'active'
                with self.subTest(mode=mode, unit=unit), self.assertRaises(move.MoveError):
                    move.plan(mode, self.source, target)
            with self.subTest(mode=mode, unit='temporal'), self.assertRaisesRegex(move.MoveError, 'Temporal'):
                move.plan(mode, self.source, {**self.target, 'containers': ['postgres', 'temporal']})

    def test_nonempty_target_release_must_match_exact_source(self):
        for mode in ('rehearse', 'cutover'):
            with self.subTest(mode=mode), self.assertRaisesRegex(move.MoveError, 'releases differ'):
                move.plan(mode, self.source, {**self.target, 'empty': False, 'release': 'd' * 64})

    def test_previous_rehearsal_is_reusable_but_check_mode_alone_is_not_proof(self):
        target = deepcopy(self.target)
        target.update(check_mode=True, empty=False, release=RELEASE,
                      receipt={'mode': 'rehearse', 'role': 'target', 'phase': 'rehearsed'})
        target['units']['finalfm.service']['ActiveState'] = 'active'
        target['containers'] = ['postgres', 'temporal']
        self.assertIn('restore', move.plan('rehearse', self.source, target))
        target['receipt'] = None
        with self.assertRaises(move.MoveError):
            move.plan('rehearse', self.source, target)

    def test_both_disk_budgets_have_positive_and_negative_boundaries(self):
        estimate = self.source['archive_estimate']
        self.source['free_bytes'] = 3 * estimate + move.HEADROOM
        self.target['free_bytes'] = 4 * estimate + move.HEADROOM
        self.assertIn('archive', move.plan('cutover', self.source, self.target))
        for role in ('source', 'target'):
            source, target = deepcopy(self.source), deepcopy(self.target)
            (source if role == 'source' else target)['free_bytes'] -= 1
            with self.subTest(role=role), self.assertRaisesRegex(move.MoveError, role + ' disk'):
                move.plan('cutover', source, target)

    def test_source_must_have_live_app_ingress_temporal_and_release(self):
        cases = []
        for unit in ('finalfm.service', 'nginx.service'):
            source = deepcopy(self.source)
            source['units'][unit]['ActiveState'] = 'inactive'
            cases.append(source)
        cases.extend({**self.source, **value} for value in ({'check_mode': True}, {'containers': ['postgres']}, {'release': None}))
        for source in cases:
            with self.subTest(source=source), self.assertRaises(move.MoveError):
                move.plan('cutover', source, self.target)


class MoveExecutorTests(unittest.TestCase):
    def execute(self, transport, mode='cutover', **kwargs):
        output = []
        self.output = output
        return move.execute(mode, transport.source, transport.target, transport, Path('/tmp/not-opened-by-fake'),
                            identity=RUN, public=transport.public, output=output.append, **kwargs)

    def assert_one_writer_at_most(self, transport):
        self.assertTrue(all(len(writers) <= 1 for _, writers in transport.samples), transport.samples)

    def test_negative_control_independent_monitor_detects_two_live_writers(self):
        transport = FakeHosts()
        transport.states['home']['units']['finalfm.service']['ActiveState'] = 'active'
        transport.sample('unsafe independent startup')
        self.assertEqual(transport.samples[-1][1], {'ec2', 'home'})

    def test_online_rehearsal_keeps_source_live_and_leaves_verified_target_stopped(self):
        transport = FakeHosts()
        original = deepcopy(transport.states['ec2'])
        result = self.execute(transport, 'rehearse')
        self.assertEqual(transport.writers(), {'ec2'})
        self.assertFalse(transport.states['home']['check_mode'])
        self.assertEqual(transport.states['home']['units']['finalfm.service']['ActiveState'], 'inactive')
        self.assertNotIn('temporal', transport.states['home']['containers'])
        self.assertEqual(transport.states['home']['units']['cloudflared.service']['ActiveState'], 'inactive')
        self.assertEqual(transport.states['home']['units']['finalfm-backup.timer']['ActiveState'], 'inactive')
        self.assertEqual(transport.states['ec2']['units'], original['units'])
        self.assertEqual(transport.states['ec2']['containers'], original['containers'])
        self.assertEqual(transport.archive_was_live, [True])
        self.assertEqual(transport.data['home']['writes'], 0)
        self.assertEqual(transport.first_installs, [True])
        self.assertEqual(result['parity']['audio_bytes'], 350)
        self.assertFalse(result['parity']['worker_connected'])
        self.assertFalse(result['public_verified'])
        self.assertNotIn(('home', 'public'), transport.events)
        self.assert_one_writer_at_most(transport)

    def test_completed_rehearsal_after_reboot_allows_cutover_or_abort_but_never_live_target(self):
        for action in ('cutover', 'abort', 'live-app', 'live-temporal'):
            with self.subTest(action=action):
                transport = FakeHosts()
                self.execute(transport, 'rehearse')
                target = transport.states['home']
                # /run has vanished; manually stopped containers stay stopped.
                target['check_mode'] = False
                self.assertEqual(target['receipt']['phase'], 'rehearsed')
                if action == 'cutover':
                    self.assertIn('quiesce', move.plan('cutover', transport.states['ec2'], target))
                elif action == 'abort':
                    self.assertEqual(move.abort_rehearsal(transport.source, transport.target, transport)['phase'], 'aborted')
                    self.assertEqual(transport.writers(), {'ec2'})
                else:
                    if action == 'live-app':
                        target['units']['finalfm.service']['ActiveState'] = 'active'
                    else:
                        target['containers'].append('temporal')
                    with self.assertRaises(move.MoveError):
                        move.plan('cutover', transport.states['ec2'], target)
                    with self.assertRaises(move.MoveError):
                        move.abort_rehearsal(transport.source, transport.target, transport)

    def test_inflight_guard_reports_operations_without_quiescing_or_archiving_and_override_is_explicit(self):
        transport = FakeHosts()
        original = deepcopy(transport.states['ec2']['units'])
        transport.states['ec2']['inflight_operations'] = [{'id': 'preparation', 'kind': 'dialogue', 'status': 'running'}]
        with self.assertRaisesRegex(move.MoveError, 'wait.*--allow-inflight'):
            self.execute(transport)
        self.assertEqual(transport.states['ec2']['units'], original)
        self.assertNotIn(('ec2', 'archive'), transport.events)
        self.assertNotIn(('home', 'start'), transport.events)
        self.assertTrue(any('preparation' in line and 'running' in line for line in self.output))
        move.abort_move(transport.source, transport.target, transport)
        result = self.execute(transport, allow_inflight=True)
        self.assertEqual(result['mode'], 'cutover')
        self.assertEqual(transport.writers(), {'home'})

    def test_cli_threads_only_the_explicit_allow_inflight_flag_to_quiescence(self):
        for override in (False, True):
            transport = FakeHosts()
            transport.states['ec2']['inflight_operations'] = [{'id': 'preparation', 'kind': 'dialogue', 'status': 'running'}]
            arguments = ['cutover', '--from', 'ec2', '--to', 'home', '--no-await-public']
            if override:
                arguments.append('--allow-inflight')
            with self.subTest(override=override), patch.object(move, 'SSHTransport', return_value=transport), \
                    patch.object(move.deploy, 'selected_target', side_effect=lambda name: EC2 if name == 'ec2' else HOME), \
                    redirect_stdout(io.StringIO()):
                if override:
                    self.assertEqual(move.main(arguments), 0)
                    self.assertEqual(transport.writers(), {'home'})
                else:
                    with self.assertRaisesRegex(move.MoveError, '--allow-inflight'):
                        move.main(arguments)
                    self.assertEqual(transport.writers(), {'ec2'})

    def test_cutover_and_reverse_rollback_have_the_same_safety_and_data_pipeline(self):
        event_shapes = []
        for source, target, empty in ((EC2, HOME, True), (HOME, EC2, False)):
            with self.subTest(source=source['name']):
                transport = FakeHosts(source, target, empty=empty)
                original_source_data = deepcopy(transport.data[source['name']])
                result = self.execute(transport)
                self.assertEqual(transport.writers(), {target['name']})
                self.assertEqual(transport.data[source['name']], original_source_data)
                self.assertEqual(transport.archive_was_live, [False])
                self.assertEqual(transport.states[source['name']]['receipt']['phase'], 'retired')
                self.assertTrue(all(state['UnitFileState'] == 'disabled' for state in transport.states[source['name']]['units'].values()))
                self.assertEqual(transport.states[target['name']]['release'], RELEASE)
                self.assertEqual(transport.states[target['name']]['receipt']['phase'], 'complete')
                self.assertEqual(transport.first_installs, [empty])
                self.assertTrue(result['parity']['worker_connected'])
                self.assertTrue(result['public_verified'])
                self.assertIn('traffic_closed', result['timings'])
                self.assertIn('public_at', result['timings'])
                self.assertTrue(any('deployment/hosts.json default to ' + target['name'] in line for line in self.output))
                event_shapes.append([(name == source['name'], action) for name, action in transport.events])
                self.assert_one_writer_at_most(transport)
        self.assertEqual(*event_shapes)

    def test_prestart_rehearsal_after_first_install_can_abort_and_retry_without_check_mode(self):
        transport = FakeHosts(failure=('home', 'restore', 'before'))
        original_source = deepcopy(transport.states['ec2']['units'])
        with self.assertRaises(move.MoveError):
            self.execute(transport, 'rehearse')
        self.assertFalse(transport.states['home']['empty'])
        self.assertFalse(transport.states['home']['check_mode'])
        move.abort_rehearsal(transport.source, transport.target, transport)
        self.execute(transport, 'rehearse')
        self.assertEqual(transport.first_installs, [True, False])
        self.assertEqual(transport.states['ec2']['units'], original_source)
        self.assertEqual(transport.writers(), {'ec2'})
        self.assert_one_writer_at_most(transport)

    def test_actual_archive_release_mismatch_refuses_before_transfer_or_start_and_can_abort(self):
        transport = FakeHosts()
        original_units = deepcopy(transport.states['ec2']['units'])
        transport.archive_digest = 'e' * 64
        with self.assertRaisesRegex(move.MoveError, 'exact current release'):
            self.execute(transport)
        self.assertNotIn(('home', 'transfer'), transport.events)
        self.assertNotIn(('home', 'start'), transport.events)
        self.assertFalse(transport.writers())
        self.assertTrue(any('--abort' in line for line in self.output))
        result = move.abort_move(transport.source, transport.target, transport)
        self.assertTrue(result['health_verified'])
        self.assertEqual(transport.states['ec2']['units'], original_units)
        self.assertEqual(transport.writers(), {'ec2'})
        self.assert_one_writer_at_most(transport)

    def test_preflight_and_each_prestart_edge_failure_never_start_the_target(self):
        steps = [('ec2', 'tools'), ('ec2', 'inspect'), ('home', 'tools'), ('home', 'inspect'),
                 ('ec2', 'begin'), ('home', 'begin'), ('ec2', 'quiesce'), ('ec2', 'archive'),
                 ('home', 'transfer'), ('home', 'unpack'), ('home', 'secrets'), ('home', 'restore'),
                 ('ec2', 'target-start-intent')]
        for name, action in steps:
            for timing in ('before', 'after'):
                with self.subTest(host=name, action=action, timing=timing):
                    transport = FakeHosts(failure=(name, action, timing))
                    with self.assertRaises((move.MoveError, OSError)):
                        self.execute(transport)
                    self.assertTrue(transport.failed)
                    self.assertNotIn(('home', 'start'), transport.events)
                    self.assertNotIn('home', transport.writers())
                    self.assert_one_writer_at_most(transport)

    def test_failures_before_confirmed_local_verification_and_retirement_stop_both_including_lost_replies(self):
        for name, action in (('home', 'start'), ('home', 'verify'), ('ec2', 'retire')):
            for timing in ('before', 'after'):
                with self.subTest(host=name, action=action, timing=timing):
                    transport = FakeHosts(failure=(name, action, timing))
                    with self.assertRaises(move.MoveError):
                        self.execute(transport)
                    self.assertFalse(transport.writers())
                    for state in transport.states.values():
                        self.assertEqual(state['units']['finalfm.service']['ActiveState'], 'inactive')
                        self.assertNotIn('temporal', state['containers'])
                        self.assertEqual(state['units']['finalfm.service']['UnitFileState'], 'disabled')
                    self.assertTrue(any('Both hosts' in line and 'stopped' in line for line in self.output))
                    with self.assertRaisesRegex(move.MoveError, 'Abort refused'):
                        move.abort_move(transport.source, transport.target, transport)
                    self.assert_one_writer_at_most(transport)

    def test_failures_after_local_verification_and_retirement_preserve_the_sole_target(self):
        for action in ('public', 'complete', 'public-unverified'):
            for timing in ('before', 'after'):
                transport = FakeHosts(failure=('home', action, timing))
                with self.subTest(action=action, timing=timing), self.assertRaises(move.MoveError):
                    self.execute(transport, await_public=action != 'public-unverified')
                self.assertEqual(transport.writers(), {'home'})
                self.assertEqual(transport.states['ec2']['receipt']['phase'], 'retired')
                expected = 'complete' if action == 'complete' and timing == 'after' else 'complete_public_unverified'
                self.assertEqual(transport.states['home']['receipt']['phase'], expected)
                self.assertFalse(any(action == 'stop' for _, action in transport.events))
                self.assertTrue(any('--finalize' in line for line in self.output))
                self.assert_one_writer_at_most(transport)

    def test_rehearsal_failure_and_lost_start_reply_preserve_source_service_states(self):
        for name, action in (('home', 'start'), ('home', 'verify'), ('home', 'finish'), ('ec2', 'finish')):
            for timing in ('before', 'after'):
                with self.subTest(host=name, action=action, timing=timing):
                    transport = FakeHosts(failure=(name, action, timing))
                    original = deepcopy(transport.states['ec2'])
                    with self.assertRaises(move.MoveError):
                        self.execute(transport, 'rehearse')
                    self.assertEqual(transport.writers(), {'ec2'})
                    self.assertEqual(transport.states['ec2']['units'], original['units'])
                    self.assertEqual(transport.states['ec2']['containers'], original['containers'])
                    self.assertNotIn(('ec2', 'stop'), transport.events)
                    self.assertEqual(transport.states['home']['units']['finalfm.service']['ActiveState'], 'inactive')
                    self.assert_one_writer_at_most(transport)

    def test_rehearsal_abort_after_failed_verification_discards_only_checked_target(self):
        for checked_target_still_running in (False, True):
            with self.subTest(checked_target_still_running=checked_target_still_running):
                transport = FakeHosts(failure=('home', 'verify', 'before'))
                original = deepcopy(transport.states['ec2'])
                original_data = deepcopy(transport.data['ec2'])
                with self.assertRaises(move.MoveError):
                    self.execute(transport, 'rehearse')
                if checked_target_still_running:
                    # Simulate an operator confirming that a failed cleanup
                    # left the check-only process running, with no live writer.
                    transport.states['home']['units']['finalfm.service']['ActiveState'] = 'active'
                    transport.states['home']['containers'] = ['postgres', 'temporal']
                checkpoint = len(transport.events)
                self.assertEqual(move.abort_rehearsal(transport.source, transport.target, transport)['phase'], 'aborted')
                self.assertEqual(transport.states['ec2']['receipt']['phase'], 'aborted')
                self.assertEqual(transport.states['home']['receipt']['phase'], 'aborted')
                self.assertEqual(transport.states['ec2']['units'], original['units'])
                self.assertEqual(transport.states['ec2']['containers'], original['containers'])
                self.assertEqual(transport.data['ec2'], original_data)
                self.assertEqual(transport.writers(), {'ec2'})
                self.assertEqual(transport.states['home']['units']['finalfm.service']['ActiveState'], 'inactive')
                self.assertNotIn('temporal', transport.states['home']['containers'])
                self.assertEqual(transport.events[checkpoint:], [('ec2', 'inspect'), ('home', 'inspect'),
                                                                 ('home', 'abort-rehearsal'), ('ec2', 'abort-rehearsal')])
                self.assert_one_writer_at_most(transport)

    def test_source_only_begun_rehearsal_can_abort_without_changing_either_host_runtime(self):
        transport = FakeHosts(failure=('home', 'begin', 'before'))
        original_source = deepcopy(transport.states['ec2'])
        original_target = deepcopy(transport.states['home'])
        original_data = deepcopy(transport.data)
        with self.assertRaises(move.MoveError):
            self.execute(transport, 'rehearse')
        self.assertIsNone(transport.states['home']['receipt'])
        checkpoint = len(transport.events)
        self.assertEqual(move.abort_rehearsal(transport.source, transport.target, transport)['phase'], 'aborted')
        self.assertEqual(transport.states['ec2']['units'], original_source['units'])
        self.assertEqual(transport.states['ec2']['containers'], original_source['containers'])
        self.assertEqual(transport.states['home'], original_target)
        self.assertEqual(transport.data, original_data)
        self.assertEqual(transport.writers(), {'ec2'})
        self.assertEqual(transport.events[checkpoint:], [('ec2', 'inspect'), ('home', 'inspect'),
                                                         ('ec2', 'abort-rehearsal')])

    def test_rehearsal_abort_refuses_live_target_and_mixed_cutover_receipts(self):
        for change in ('live_target', 'source_cutover', 'target_cutover'):
            transport = FakeHosts(failure=('home', 'verify', 'before'))
            with self.assertRaises(move.MoveError):
                self.execute(transport, 'rehearse')
            if change == 'live_target':
                transport.states['home']['check_mode'] = False
                transport.states['home']['units']['finalfm.service']['ActiveState'] = 'active'
            else:
                transport.states['ec2' if change == 'source_cutover' else 'home']['receipt']['mode'] = 'cutover'
            original_source = deepcopy(transport.states['ec2'])
            original_data = deepcopy(transport.data['ec2'])
            checkpoint = len(transport.events)
            with self.subTest(change=change), self.assertRaises(move.MoveError):
                move.abort_rehearsal(transport.source, transport.target, transport)
            self.assertEqual(transport.events[checkpoint:], [('ec2', 'inspect'), ('home', 'inspect')])
            self.assertEqual(transport.states['ec2'], original_source)
            self.assertEqual(transport.data['ec2'], original_data)

    def test_target_backup_health_or_s3_job_prevents_begin_in_both_modes(self):
        for mode in ('rehearse', 'cutover'):
            for job in ('finalfm-backup.service', 'finalfm-health.service', 'finalfm-s3-backup.service'):
                transport = FakeHosts()
                transport.states['home']['jobs_running'] = [job]
                original_source = deepcopy(transport.states['ec2'])
                with self.subTest(mode=mode, job=job), self.assertRaisesRegex(move.MoveError, 'target backup/health/S3 jobs'):
                    self.execute(transport, mode)
                self.assertFalse(any(action == 'begin' for _, action in transport.events))
                self.assertEqual(transport.states['ec2'], original_source)

    def test_prestart_abort_restores_enabled_runtime_disabled_and_active_states_exactly(self):
        transport = FakeHosts(failure=('home', 'restore', 'after'))
        source = transport.states['ec2']
        source['units']['finalfm-backup.timer']['UnitFileState'] = 'enabled-runtime'
        source['units']['finalfm-health.timer']['UnitFileState'] = 'disabled'
        source['units']['finalfm-s3-backup.timer'].update(ActiveState='active', UnitFileState='enabled', MainPID='204')
        original_units, original_containers = deepcopy(source['units']), list(source['containers'])
        original_data = deepcopy(transport.data['ec2'])
        with self.assertRaises(move.MoveError):
            self.execute(transport)
        self.assertFalse(transport.writers())
        result = move.abort_move(transport.source, transport.target, transport)
        self.assertEqual(source['units'], original_units)
        self.assertEqual(source['containers'], original_containers)
        self.assertEqual(transport.data['ec2'], original_data)
        self.assertTrue(result['health_verified'])
        self.assertEqual(source['receipt']['phase'], 'aborted')
        self.assertEqual(transport.writers(), {'ec2'})
        self.assert_one_writer_at_most(transport)

    def test_interruption_between_host_begins_has_a_working_safe_abort(self):
        transport = FakeHosts(failure=('home', 'begin', 'before'))
        original_units = deepcopy(transport.states['ec2']['units'])
        with self.assertRaises(move.MoveError):
            self.execute(transport)
        self.assertIsNone(transport.states['home']['receipt'])
        self.assertEqual(move.abort_move(transport.source, transport.target, transport)['phase'], 'aborted')
        self.assertEqual(transport.states['ec2']['units'], original_units)
        self.assertEqual(transport.writers(), {'ec2'})

    def test_interrupted_receipt_on_either_host_prevents_a_second_run(self):
        for role in ('ec2', 'home'):
            transport = FakeHosts()
            transport.states[role]['receipt'] = {'run': 'f' * 32, 'phase': 'restoring'}
            with self.subTest(role=role), self.assertRaisesRegex(move.MoveError, 'Interrupted move'):
                self.execute(transport)
            self.assertFalse(any(action == 'begin' for _, action in transport.events))

    def test_abort_rejects_unpaired_receipts_live_target_or_any_target_start_intent(self):
        for change in ('different_run', 'source_intent', 'target_intent', 'target_live', 'target_temporal'):
            transport = FakeHosts(failure=('home', 'restore', 'before'))
            with self.assertRaises(move.MoveError):
                self.execute(transport)
            source, target = transport.states['ec2'], transport.states['home']
            if change == 'different_run':
                target['receipt']['run'] = 'f' * 32
            elif change == 'source_intent':
                source['receipt']['target_started'] = True
            elif change == 'target_intent':
                target['receipt']['target_started'] = True
            elif change == 'target_live':
                target['units']['finalfm.service']['ActiveState'] = 'active'
            else:
                target['containers'] = ['postgres', 'temporal']
            count = len(transport.events)
            with self.subTest(change=change), self.assertRaises(move.MoveError):
                move.abort_move(transport.source, transport.target, transport)
            self.assertNotIn(('ec2', 'abort'), transport.events[count:])

    def test_optional_no_await_public_retires_source_but_needs_finalization(self):
        transport = FakeHosts()
        result = self.execute(transport, await_public=False)
        self.assertEqual(transport.states['ec2']['receipt']['phase'], 'retired')
        self.assertEqual(transport.states['home']['receipt']['phase'], 'complete_public_unverified')
        self.assertNotIn(('home', 'public'), transport.events)
        self.assertFalse(result['public_verified'])
        self.assertTrue(any('Public verified: no (--no-await-public)' in line for line in self.output))
        with self.assertRaisesRegex(move.MoveError, 'Interrupted move'):
            move.plan('cutover', transport.states['home'], transport.states['ec2'])
        self.assert_one_writer_at_most(transport)

    def test_cli_public_timeout_returns_distinct_status_three_with_target_left_running(self):
        transport = FakeHosts()
        clock, opener = Clock(), Opener([Response(status=502)])
        execute = move.execute
        def run(*args, **kwargs):
            return execute(*args, **kwargs, public=lambda target, timeout: move.public_health(
                target, timeout, clock=clock.clock, sleep=clock.sleep, opener=opener))
        with patch.object(move, 'SSHTransport', return_value=transport), \
                patch.object(move.deploy, 'selected_target', side_effect=lambda name: EC2 if name == 'ec2' else HOME), \
                patch.object(move, 'execute', side_effect=run), redirect_stdout(io.StringIO()), \
                patch.object(move.sys, 'stderr', io.StringIO()) as stderr:
            result = move.main(['cutover', '--from', 'ec2', '--to', 'home'])
        self.assertEqual(result, 3)
        self.assertIn('timed out after 600s', stderr.getvalue())
        self.assertEqual(transport.writers(), {'home'})
        self.assertEqual(transport.states['home']['receipt']['phase'], 'complete_public_unverified')

    def test_october_19_dns_delay_keeps_locally_verified_only_writer_running(self):
        transport = FakeHosts()
        clock = Clock()
        # Dashboard setup took over ten minutes; the first tunnel route used
        # HTTPS on the HTTP origin. Neither response proves public readiness.
        opener = Opener([Response(cf_ray=None), Response(status=502)])
        def public(target, timeout):
            return move.public_health(target, timeout, clock=clock.clock, sleep=clock.sleep, opener=opener)
        transport.public = public
        with self.assertRaisesRegex(move.MoveError, 'timed out after 600s'):
            self.execute(transport)
        self.assertEqual(clock.now, 600)
        self.assertEqual(transport.writers(), {'home'})
        self.assertEqual(transport.states['home']['receipt']['phase'], 'complete_public_unverified')
        self.assertEqual(transport.states['ec2']['receipt']['phase'], 'retired')
        self.assertFalse(any(action == 'stop' for _, action in transport.events))
        self.assertTrue(all(unit['UnitFileState'] == 'disabled' for unit in transport.states['ec2']['units'].values()))
        for unit in ('finalfm.service', 'rill-temporal.service', 'nginx.service', 'cloudflared.service'):
            self.assertEqual(transport.states['home']['units'][unit]['ActiveState'], 'active')
            self.assertEqual(transport.states['home']['units'][unit]['UnitFileState'], 'enabled')
        self.assertGreaterEqual(sum('No DNS change' in line for line in self.output), 2)
        self.assertTrue(any('python3 deployment/move_host.py cutover --from ec2 --to home --finalize' in line
                            for line in self.output))
        self.assert_one_writer_at_most(transport)


class FinalizeTests(unittest.TestCase):
    def recovered(self, phase='failed_stopped', source=EC2, target=HOME):
        transport = FakeHosts(source, target)
        transport.fence(source['name'])
        # Today's operator manually enabled the verified target after the old
        # timeout cleanup. Its current data has advanced beyond the source.
        transport.states[target['name']] = host_state(target, live=True)
        for name, role in ((source['name'], 'source'), (target['name'], 'target')):
            transport.states[name]['receipt'] = {'run': RUN, 'mode': 'cutover', 'role': role,
                'source': source['name'], 'target': target['name'], 'phase': phase if role == 'target' else
                ('failed_stopped' if phase == 'failed_stopped' else 'retired'), 'target_started': True}
        transport.data[target['name']]['writes'] = 42
        return transport

    def finalize(self, transport):
        self.output = []
        return move.finalize_move(transport.source, transport.target, transport,
                                  public=transport.public, output=self.output.append)

    def test_todays_failed_stopped_and_new_unverified_moves_finalize_idempotently_without_service_changes(self):
        for phase in ('failed_stopped', 'complete_public_unverified'):
            transport = self.recovered(phase)
            original = deepcopy((transport.states, transport.data))
            with self.subTest(phase=phase):
                for _ in range(2):
                    result = self.finalize(transport)
                    self.assertEqual(result['run'], RUN)
                    self.assertTrue(result['public_verified'])
                    self.assertEqual(transport.states['home']['receipt']['phase'], 'complete')
                    self.assertEqual(transport.states['ec2']['receipt']['phase'], 'retired')
                for name in transport.states:
                    self.assertEqual({k: v for k, v in transport.states[name].items() if k != 'receipt'},
                                     {k: v for k, v in original[0][name].items() if k != 'receipt'})
                self.assertEqual(transport.data, original[1])
                self.assertTrue(all(action in {'tools', 'inspect', 'finalize-check', 'public', 'finalize'}
                                    for _, action in transport.events))
                self.assertIn('quiesce', move.plan('cutover', transport.states['home'], transport.states['ec2']))
                self.assertTrue(any('complete' in line and 'retired' in line for line in self.output))

    def test_finalize_refuses_unpaired_receipts_wrong_roles_modes_names_phases_or_missing_start_intent(self):
        changes = [('home', 'run', 'f' * 32), ('home', 'role', 'source'), ('ec2', 'mode', 'rehearse'),
                   ('home', 'source', 'other'), ('ec2', 'target', 'other'), ('home', 'phase', 'started'),
                   ('ec2', 'phase', 'archived'), ('home', 'target_started', False),
                   ('ec2', 'target_started', False)]
        for name, key, value in changes:
            transport = self.recovered()
            transport.states[name]['receipt'][key] = value
            original = deepcopy(transport.states)
            with self.subTest(name=name, key=key), self.assertRaises(move.MoveError):
                self.finalize(transport)
            self.assertEqual(transport.states, original)
            self.assertFalse(any(action in {'finalize', 'public'} for _, action in transport.events))

    def test_finalize_refuses_unsafe_services_or_failed_local_checks_without_receipt_changes(self):
        changes = []
        for unit in UNITS:
            changes.extend([('ec2', unit, 'ActiveState', 'active'),
                            ('ec2', unit, 'UnitFileState', 'enabled')])
        for unit in ('finalfm.service', 'rill-temporal.service', 'nginx.service', 'cloudflared.service'):
            changes.extend([('home', unit, 'ActiveState', 'inactive'),
                            ('home', unit, 'UnitFileState', 'disabled')])
        changes.extend([('home', None, 'check_mode', True), ('home', None, 'nginx_health', False),
                        ('home', None, 'workflow_health', False), ('home', None, 'containers', []),
                        ('ec2', None, 'jobs_running', ['finalfm-backup.service']),
                        ('ec2', None, 'containers', ['temporal'])])
        for name, unit, key, value in changes:
            transport = self.recovered()
            state = transport.states[name] if unit is None else transport.states[name]['units'][unit]
            state[key] = value
            original = deepcopy(transport.states)
            with self.subTest(name=name, unit=unit, key=key), self.assertRaises(move.MoveError):
                self.finalize(transport)
            self.assertEqual(transport.states, original)
            self.assertNotIn(('home', 'public'), transport.events)

    def test_finalize_public_failure_never_changes_services_or_receipts(self):
        transport = self.recovered()
        original = deepcopy((transport.states, transport.data))
        def public(*args):
            raise move.MoveError('public health failed')
        transport.public = public
        with self.assertRaisesRegex(move.MoveError, 'public health failed'):
            self.finalize(transport)
        self.assertEqual((transport.states, transport.data), original)

    def test_finalize_enforces_tunnel_public_gate_in_both_directions_before_any_receipt_write(self):
        for source, target, responses in (
                (EC2, HOME, [Response(cf_ray=None), Response()]),
                (HOME, EC2, [Response(cf_ray=None), Response()])):
            for response in responses:
                transport = self.recovered(source=source, target=target)
                clock, opener = Clock(), Opener([response])
                def public(host, timeout):
                    return move.public_health(host, timeout, clock=clock.clock, sleep=clock.sleep, opener=opener)
                transport.public = public
                original = deepcopy(transport.states)
                with self.subTest(target=target['name'], headers=response.headers):
                    if response is responses[0]:
                        with self.assertRaises(move.PublicHealthTimeout):
                            self.finalize(transport)
                        self.assertEqual(transport.states, original)
                    else:
                        self.assertTrue(self.finalize(transport)['public_verified'])

    def test_finalize_lost_receipt_write_response_is_retryable(self):
        for name in ('ec2', 'home'):
            for timing in ('before', 'after'):
                transport = self.recovered()
                transport.failure = (name, 'finalize', timing)
                with self.subTest(name=name, timing=timing):
                    with self.assertRaises(OSError):
                        self.finalize(transport)
                    self.assertEqual(transport.writers(), {'home'})
                    self.assertTrue(self.finalize(transport)['public_verified'])

    def test_cli_finalize_is_exclusive_and_uses_no_move_pipeline(self):
        transport = self.recovered()
        arguments = ['cutover', '--from', 'ec2', '--to', 'home', '--finalize']
        with patch.object(move, 'SSHTransport', return_value=transport), \
                patch.object(move.deploy, 'selected_target', side_effect=lambda name: EC2 if name == 'ec2' else HOME), \
                patch.object(move, 'public_health', side_effect=transport.public), \
                patch.object(move, 'execute', side_effect=AssertionError('finalize entered the move pipeline')), \
                redirect_stdout(io.StringIO()):
            self.assertEqual(move.main(arguments), 0)
        for extra in ('--status', '--abort'):
            with self.subTest(extra=extra), patch.object(move, 'SSHTransport') as connect, \
                    redirect_stderr(io.StringIO()), self.assertRaises((move.MoveError, SystemExit)):
                move.main(arguments + [extra])
            connect.assert_not_called()
        with patch.object(move, 'SSHTransport') as connect, self.assertRaises(move.MoveError):
            move.main(arguments + ['--no-await-public'])
        connect.assert_not_called()
        with patch.object(move, 'SSHTransport') as connect, self.assertRaises(move.MoveError):
            move.main(['rehearse', '--from', 'ec2', '--to', 'home', '--finalize'])
        connect.assert_not_called()


class Clock:
    def __init__(self):
        self.now = 0
        self.sleeps = []

    def clock(self):
        return self.now

    def sleep(self, delay):
        self.sleeps.append(delay)
        self.now += delay


class Response:
    def __init__(self, *, status=200, body=b'{"status":"ok"}\n', cf_ray='fixture-ray'):
        self.status, self.body = status, body
        self.headers = Message()
        if cf_ray is not None:
            self.headers['CF-Ray'] = cf_ray

    def read(self, limit):
        return self.body[:limit]

    def __enter__(self):
        return self

    def __exit__(self, *args):
        pass


class Opener:
    def __init__(self, responses):
        self.responses = iter(responses)
        self.calls = []
        self.last = None

    def open(self, request, *, timeout):
        self.calls.append((request, timeout))
        self.last = next(self.responses, self.last)
        if isinstance(self.last, Exception):
            raise self.last
        return self.last


class PublicHealthTests(unittest.TestCase):
    def health(self, target, responses, timeout=3):
        self.time, self.opener = Clock(), Opener(responses)
        return move.public_health(target, timeout, clock=self.time.clock, sleep=self.time.sleep, opener=self.opener)

    def test_tunnel_public_gate_requires_success_and_cf_ray(self):
        self.assertTrue(self.health(HOME, [Response()]))
        self.assertEqual(len(self.opener.calls), 1)
        for response in (Response(cf_ray=None), Response(status=503), Response(body=b'{"status":"failed"}'), OSError('offline')):
            with self.subTest(response=response), self.assertRaisesRegex(move.MoveError, 'timed out after 3s'):
                self.health(HOME, [response])
            self.assertEqual(self.time.now, 3)
            self.assertLessEqual(len(self.opener.calls), 2)
            self.assertTrue(all(0 < timeout <= 3 for _, timeout in self.opener.calls))

    def test_public_gate_can_wait_for_dns_and_has_no_proxy_or_cached_request(self):
        self.assertTrue(self.health(HOME, [Response(cf_ray=None), Response()], timeout=5))
        self.assertEqual(self.time.sleeps, [2])
        request = self.opener.calls[-1][0]
        self.assertEqual(request.full_url, 'https://rill.example/health')
        self.assertEqual(request.get_header('Cache-control'), 'no-cache')
        # Without a named agent Cloudflare returns 403 (error 1010) to urllib.
        self.assertEqual(request.get_header('User-agent'), 'rill-move-host/1 (+https://rill.example)')


class ArchiveValidationTests(unittest.TestCase):
    @staticmethod
    def archive(directory, *, extra=None, corrupt=None):
        data = {'finalfm.sqlite': b'fixture snapshot', 'audio/story.wav': b'fixture speech'}
        temporal = {'postgres.dump': b'temporal rows', 'postgres_visibility.dump': b'visibility rows'}
        release = b'exact historical release archive'
        digest = lambda value: hashlib.sha256(value).hexdigest()
        manifest = {'format': 1, 'artifact_sha256': digest(release),
                    'files': {name: digest(value) for name, value in data.items()},
                    'move': {'namespace': {'name': 'rill', 'id': 'fixture-id'}, 'open_workflows': 2}}
        temporal_hashes = {name: digest(value) for name, value in temporal.items()}
        payloads = {**{'snapshot/' + name: value for name, value in data.items()}, 'release.tar.gz': release,
                    **{'temporal/' + name: value for name, value in temporal.items()},
                    'snapshot/backup.json': json.dumps(manifest).encode(),
                    'temporal/FILES.sha256': ''.join(value + '  ' + name + '\n' for name, value in temporal_hashes.items()).encode()}
        if extra:
            payloads.update(extra)
        if corrupt:
            payloads[corrupt] += b'corrupted'
        archive = directory / 'move.tar.gz'
        with tarfile.open(archive, 'w:gz') as bundle:
            for name, content in payloads.items():
                member = tarfile.TarInfo(name)
                member.size = len(content)
                bundle.addfile(member, io.BytesIO(content))
        expected = {'archive_bytes': archive.stat().st_size, 'archive_sha256': digest(archive.read_bytes()),
                    'artifact_sha256': manifest['artifact_sha256'], 'move': manifest['move'],
                    'temporal_files_sha256': temporal_hashes}
        return archive, expected, manifest

    def test_archive_checks_every_payload_against_its_own_manifest(self):
        with tempfile.TemporaryDirectory() as temporary:
            archive, expected, manifest = self.archive(Path(temporary))
            actual, expanded = move.validate_archive(archive, expected)
        self.assertEqual(actual, manifest)
        self.assertGreater(expanded, 0)

    def test_outer_digest_inner_corruption_and_extra_secret_file_are_all_refused(self):
        with tempfile.TemporaryDirectory() as temporary:
            for case in ('outer', 'inner', 'secret', 'traversal'):
                extra = {'secrets/runtime.env': b'fixture private token'} if case == 'secret' else {'../outside': b'x'} if case == 'traversal' else None
                archive, expected, _ = self.archive(Path(temporary), extra=extra,
                                                    corrupt='snapshot/finalfm.sqlite' if case == 'inner' else None)
                if case == 'outer':
                    expected['archive_sha256'] = '0' * 64
                with self.subTest(case=case), self.assertRaises(move.MoveError):
                    move.validate_archive(archive, expected)


class RelayTransportTests(unittest.TestCase):
    def transport(self, temporary):
        # Skip identity setup; actual SSH execution is forbidden in this suite.
        transport = object.__new__(move.SSHTransport)
        transport.temporary = temporary
        transport.targets = {'ec2': EC2, 'home': HOME}
        transport.connections = {'ec2': ('source-key', 'known-hosts', 'ubuntu', EC2['address']),
                                 'home': ('target-key', 'known-hosts', 'ubuntu', HOME['address'])}
        transport.arguments = lambda name, remote: ['fake-ssh-never-executed', name, remote]
        return transport

    def test_relay_checks_source_manifest_before_target_receive_and_bounds_each_stream(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source, expected, _ = ArchiveValidationTests.archive(root)
            payload = source.read_bytes()
            destination = root / 'relay.tar.gz'
            transport = self.transport(root)
            seen = []

            def run(arguments, **kwargs):
                seen.append((arguments, kwargs))
                if '--send ' in arguments[-1]:
                    kwargs['stdout'].write(payload)
                else:
                    self.assertIn('--receive ' + RUN, arguments[-1])
                    self.assertEqual(kwargs['stdin'].read(), payload)
                return SimpleNamespace(returncode=0)

            with patch.object(move.subprocess, 'run', side_effect=run), \
                    patch.object(move.shutil, 'disk_usage', return_value=SimpleNamespace(free=20 * 1024**3)), \
                    patch.object(transport, 'call', return_value={'free_bytes': 20 * 1024**3}), redirect_stdout(io.StringIO()):
                transport.transfer('ec2', 'home', RUN, expected, destination)
            self.assertEqual([call[0][1] for call in seen], ['ec2', 'home'])
            self.assertEqual(destination.stat().st_mode & 0o777, 0o600)
            self.assertTrue(all(0 < kwargs['timeout'] <= 900 for _, kwargs in seen))
            self.assertEqual(move.validate_archive(destination, expected)[0]['move']['open_workflows'], 2)

    def test_corrupted_source_or_target_disk_shortage_never_reaches_receive(self):
        for failure in ('source', 'checksum', 'target_disk', 'operator_disk'):
            with self.subTest(failure=failure), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                source, expected, _ = ArchiveValidationTests.archive(root)
                payload = source.read_bytes()
                transport = self.transport(root)
                seen = []

                def run(arguments, **kwargs):
                    seen.append(arguments)
                    self.assertIn('--send ' + RUN, arguments[-1], 'an unverified payload reached target receive')
                    kwargs['stdout'].write(payload + (b'corrupt' if failure == 'checksum' else b''))
                    return SimpleNamespace(returncode=1 if failure == 'source' else 0)

                with patch.object(move.subprocess, 'run', side_effect=run), \
                        patch.object(move.shutil, 'disk_usage', return_value=SimpleNamespace(free=0 if failure == 'operator_disk' else 20 * 1024**3)), \
                        patch.object(transport, 'call', return_value={'free_bytes': 0 if failure == 'target_disk' else 20 * 1024**3}), \
                        redirect_stdout(io.StringIO()), self.assertRaises(move.MoveError):
                    transport.transfer('ec2', 'home', RUN, expected, root / 'relay.tar.gz')
                self.assertEqual(len(seen), 0 if failure == 'operator_disk' else 1)

    def test_root_action_calls_have_bounded_timeouts_and_reject_invalid_receipts(self):
        with tempfile.TemporaryDirectory() as temporary:
            transport = self.transport(Path(temporary))
            for action, limit in (('archive', 1800), ('restore', 1800), ('start', 600), ('inspect', 600)):
                with self.subTest(action=action), patch.object(move.subprocess, 'run', return_value=SimpleNamespace(returncode=0, stdout='{}')) as run:
                    self.assertEqual(transport.call('home', action, run=RUN), {})
                self.assertEqual(run.call_args.kwargs['timeout'], limit)
                request = json.loads(run.call_args.kwargs['input'])
                self.assertEqual(request, {'action': action, 'run': RUN})
            for code, body in ((1, '{}'), (0, 'not JSON'), (0, '[]')):
                with self.subTest(code=code, body=body), \
                        patch.object(move.subprocess, 'run', return_value=SimpleNamespace(returncode=code, stdout=body, stderr='')), \
                        self.assertRaises(move.MoveError):
                    transport.call('home', 'restore', run=RUN)

    def test_secrets_use_exact_embedded_release_and_existing_deploy_path_in_both_target_states(self):
        values = {'FINALFM_PUBLIC_ORIGIN': 'https://rill.example', 'FINALFM_ALLOWED_ORIGINS': 'https://rill.example',
                  'FINALFM_TEXT_PROVIDER': 'preview', 'FINALFM_SPEECH_PROVIDER': 'none', 'FINALFM_REFRESH_INTERVAL': '0'}
        registry = {'provider_names': [], 'selected_providers': []}
        for first in (False, True):
            with self.subTest(first=first), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                archive, expected, _ = ArchiveValidationTests.archive(root)
                transport = self.transport(root)
                uploads = []

                def upload(*args, **kwargs):
                    uploads.append((args, kwargs))
                    if first:
                        self.assertEqual(args[0].read_bytes(), b'exact historical release archive')
                        self.assertEqual(args[1], expected['artifact_sha256'])
                    return {'status': 'fixture'}

                with patch.object(move.deploy, 'encrypted_secrets', return_value=(values, 'c' * 40)), \
                        patch.object(move.deploy, 'remote_preflight', return_value=registry), \
                        patch.object(move.deploy, 'upload', side_effect=upload):
                    transport.secrets('ec2', 'home', RUN, archive, first)
                args, kwargs = uploads[0]
                self.assertEqual(args[2:6], ('target-key', 'known-hosts', 'ubuntu', values))
                if first:
                    self.assertEqual(kwargs, {'first_install': True, 'provider_preflight': registry})
                else:
                    self.assertEqual(args[:2], (None, None))
                    self.assertEqual(kwargs, {'move_run': RUN})
                    self.assertFalse((root / 'release.tar.gz').exists())


if __name__ == '__main__':
    unittest.main()
