"""Host-side move checks use private fixture directories and injected commands."""
from contextlib import ExitStack
from dataclasses import replace
from datetime import datetime, timezone
import copy
import io
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import move_host
import move_host_remote as remote
import recovery
import scheduled_backup as backup
import secret_files
from deploy_test import VALUES

NAMESPACE = {'name': 'rill', 'id': '01234567-0123-0123-0123-0123456789ab'}
REAL_CURRENT_SECRET_FILES = remote.promote.current_secret_files


def select_slot(root, slot):
    remote.slot_state.write_state({'slot': slot, 'selection': str(root / 'selections' / ('a' * 32)),
                                  'lease_ready': True, 'previous': None}, root=root)


class RemoteIngressTests(unittest.TestCase):
    def test_local_nginx_health_uses_loopback_and_public_host(self):
        with patch.object(remote, 'command', return_value='{"status":"ok"}') as command:
            self.assertTrue(remote.local_health())
        args = command.call_args.args
        self.assertIn('Host: rill.example', args)
        self.assertEqual(args[-1], 'http://127.0.0.1:80/health')
        self.assertNotIn('--resolve', args)

    def test_workflow_health_follows_green_selection(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            select_slot(root, 'green')
            response = io.BytesIO(json.dumps({'enabled': True, 'connected': True, 'polling': True}).encode())
            with patch.object(remote, 'CURRENT', root / 'current'), \
                    patch.object(remote.urllib.request, 'build_opener') as opener:
                opener.return_value.open.return_value = response
                self.assertTrue(remote.local_health(workflows=True))
                request = opener.return_value.open.call_args.args[0]
                self.assertEqual(request.full_url, 'http://127.0.0.1:8769/health/workflows')
                self.assertEqual(opener.return_value.open.call_args.kwargs, {'timeout': 5})


def fixture(root):
    data, backups, ops, release = (root / name for name in ('data', 'backups', 'ops', 'release'))
    for path in (data, backups, ops, release):
        path.mkdir()
    (ops / 'maintenance.lock').touch()
    with sqlite3.connect(data / recovery.DATABASE) as db:
        db.execute('CREATE TABLE accounts(id TEXT PRIMARY KEY, saved TEXT)')
        db.execute("INSERT INTO accounts VALUES('owner','retained private work')")
    audio = data / 'audio'
    audio.mkdir()
    (audio / ('a' * 24 + '.wav')).write_bytes(b'fictional retained recording')
    (audio / ('a' * 24 + '.json')).write_text(json.dumps({'key': 'a' * 24}))
    (audio / ('b' * 24 + '.mp4')).write_bytes(b'synthetic retained Opus recording')
    (audio / ('b' * 24 + '.json')).write_text(json.dumps({'key': 'b' * 24, 'format': 'opus'}))
    artifact = root / 'source-release.tar.gz'
    artifact.write_bytes(b'fixture exact source release')
    digest = recovery.sha256(artifact)
    snapshot = root / 'snapshot'
    manifest = recovery.backup_snapshot(data, snapshot, digest)
    temporal = root / 'temporal'
    temporal.mkdir()
    for name in backup.TEMPORAL_FILES:
        (temporal / name).write_bytes(b'PGDMP fixture' if name.endswith('.dump') else b'fixture configuration')
    hashes = {name: recovery.sha256(temporal / name) for name in backup.TEMPORAL_FILES}
    (temporal / 'FILES.sha256').write_text(''.join(f'{digest}  {name}\n' for name, digest in hashes.items()))
    manifest['move'] = {'mode': 'offline', 'namespace': NAMESPACE, 'open_workflows': 3, 'temporal_files_sha256': hashes}
    (snapshot / recovery.MANIFEST).write_text(json.dumps(manifest))
    archive = backups / 'fixture.tar.gz'
    backup.pack_archive(backup.Paths(data, backups, ops, release), snapshot, artifact, temporal, archive)
    expected = {'archive_bytes': archive.stat().st_size, 'archive_sha256': recovery.sha256(archive),
                'artifact_sha256': digest, 'move': manifest['move'], 'recovery_point': manifest['created_at'],
                'database_contents_sha256': manifest['database']['contents_sha256'], 'temporal_files_sha256': hashes}
    return data, ops, snapshot, temporal, archive, expected


class ArchiveTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.data, self.ops, self.snapshot, self.temporal, self.archive, self.expected = fixture(self.root)

    def test_operator_validates_every_embedded_payload_and_rejects_corruption(self):
        manifest, expanded = move_host.validate_archive(self.archive, self.expected)
        self.assertEqual(manifest['database']['rows'], {'accounts': 1})
        self.assertGreater(expanded, 0)
        corrupt = {**self.expected, 'archive_sha256': 'f' * 64}
        with self.assertRaisesRegex(move_host.MoveError, 'SHA-256'):
            move_host.validate_archive(self.archive, corrupt)

    def test_plaintext_secrets_are_rejected_even_with_a_matching_transport_hash(self):
        secret = self.root / 'runtime.env'
        secret.write_text('GEMINI_API_KEY=fixture-never-archive')
        tampered = self.root / 'tampered.tar.gz'
        with tarfile.open(self.archive) as source, tarfile.open(tampered, 'w:gz') as target:
            for entry in source.getmembers():
                target.addfile(entry, source.extractfile(entry) if entry.isfile() else None)
            target.add(secret, arcname='runtime.env')
        expected = {**self.expected, 'archive_bytes': tampered.stat().st_size, 'archive_sha256': recovery.sha256(tampered)}
        with self.assertRaisesRegex(move_host.MoveError, 'secrets are forbidden'):
            move_host.validate_archive(tampered, expected)

    def test_payload_change_is_detected_when_outer_hash_is_recomputed(self):
        tampered = self.root / 'tampered.tar.gz'
        with tarfile.open(self.archive) as source, tarfile.open(tampered, 'w:gz') as target:
            for entry in source.getmembers():
                body = source.extractfile(entry).read() if entry.isfile() else None
                if entry.name == 'release.tar.gz':
                    body = b'incorrect release'
                    entry.size = len(body)
                target.addfile(entry, io.BytesIO(body) if body is not None else None)
        expected = {**self.expected, 'archive_bytes': tampered.stat().st_size, 'archive_sha256': recovery.sha256(tampered)}
        with self.assertRaisesRegex(move_host.MoveError, 'payload differs'):
            move_host.validate_archive(tampered, expected)

    def test_online_sqlite_manifest_describes_snapshot_when_source_changes(self):
        initial_facts = recovery.database_facts(self.data / recovery.DATABASE)
        real_facts = recovery.database_facts
        def snapshot_facts(path, **kw):
            self.assertNotEqual(path, self.data / recovery.DATABASE)
            with sqlite3.connect(self.data / recovery.DATABASE) as db:
                db.execute("INSERT OR IGNORE INTO accounts VALUES('later','arrived after snapshot')")
            return real_facts(path, **kw)
        scratch = self.data / 'audio' / '.render-in-progress'
        scratch.write_bytes(b'unfinished render')
        with patch.object(recovery, 'database_facts', side_effect=snapshot_facts):
            manifest = recovery.backup_snapshot(self.data, self.root / 'online-snapshot', self.expected['artifact_sha256'], online=True)
        self.assertEqual(manifest['database'], initial_facts)
        self.assertEqual(real_facts(self.data / recovery.DATABASE)['rows'], {'accounts': 2})
        self.assertFalse((self.root / 'online-snapshot/audio/.render-in-progress').exists())
        recovery.validate_payload(self.root / 'online-snapshot', manifest)

    def test_online_count_and_dump_share_exported_postgres_snapshot(self):
        # psql reads SQL on stdin. This local fixture exports the same two
        # result lines and remains alive until the production helper closes it.
        script = 'import sys\nfor line in sys.stdin:\n if "SELECT count(*)" in line: print("00000003-0000001B-1\\n3",flush=True)\n if line.strip()=="\\\\q": break\n'
        real_popen = subprocess.Popen
        captured = []
        def launch(args, **kwargs):
            self.assertIn('rill_temporal_visibility', args)
            self.assertNotIn('fixture-secret', ' '.join(args))
            return real_popen([os.sys.executable, '-u', '-c', script], **kwargs)
        def snapshot(paths, destination, **kwargs):
            captured.append(kwargs['visibility_snapshot'])
            return self.expected['temporal_files_sha256']
        with patch.object(backup.subprocess, 'Popen', side_effect=launch), \
                patch.object(backup, 'temporal_snapshot', side_effect=snapshot):
            hashes, count = backup.counted_temporal_snapshot(backup.Paths(), self.root / 'dump', NAMESPACE['id'])
        self.assertEqual(count, 3)
        self.assertEqual(hashes, self.expected['temporal_files_sha256'])
        self.assertEqual(captured, ['00000003-0000001B-1'])

    def test_move_archive_modes_never_implicitly_stop_or_restart_services(self):
        artifact = self.root / 'artifacts' / (self.expected['artifact_sha256'] + '.tar.gz')
        artifact.parent.mkdir()
        artifact.write_bytes((self.root / 'source-release.tar.gz').read_bytes())
        release = self.root / self.expected['artifact_sha256']
        release.mkdir()
        current = self.root / 'current'
        current.symlink_to(release)
        paths = backup.Paths(self.data, self.root / 'backups', self.ops, current)
        def dump(_paths, destination, _namespace):
            import shutil
            shutil.copytree(self.temporal, destination)
            return self.expected['temporal_files_sha256'], 3
        for mode in ('online', 'offline'):
            with self.subTest(mode=mode), patch.object(backup, 'selected_artifact', return_value=release), \
                    patch.object(backup, 'temporal_size', return_value=100), \
                    patch.object(backup, 'counted_temporal_snapshot', side_effect=dump), \
                    patch.object(backup, 'command') as command, \
                    patch.object(recovery, 'check_service_stopped') as stopped, \
                    patch.object(recovery, 'check_writers_exited'):
                result = backup.move_archive(paths, datetime.now(timezone.utc), mode, NAMESPACE)
                command.assert_not_called()
                self.assertEqual(stopped.call_count, len(remote.slot_state.app_services()) if mode == 'offline' else 0)
                archive = Path(result['archive'])
                self.assertEqual(move_host.validate_archive(archive, result)[0]['move']['mode'], mode)


class RemoteTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.data, self.ops, self.snapshot, self.temporal, self.archive, self.expected = fixture(self.root)
        self.identity = 'a' * 32
        self.receipt = {'run': self.identity, 'role': 'target', 'mode': 'cutover', 'phase': 'unpacked',
                        'source': 'ec2', 'target': 'home', 'ingress': 'cloudflare-tunnel',
                        'target_started': False, 'archive': self.expected, 'was_empty': True,
                        'saved_units': {unit: {'LoadState': 'loaded', 'ActiveState': 'inactive', 'UnitFileState': 'disabled'} for unit in remote.UNITS}}
        self.units = copy.deepcopy(self.receipt['saved_units'])
        self.events = []
        self.current = self.root / 'current'
        release = self.root / self.expected['artifact_sha256']
        release.mkdir()
        self.current.symlink_to(release)
        self.pgdata = self.root / 'pgdata'
        self.pgdata.mkdir()
        self.stack.enter_context(patch.object(remote, 'OPS', self.ops))
        self.stack.enter_context(patch.object(remote, 'DATA', self.data))
        self.stack.enter_context(patch.object(remote, 'CURRENT', self.current))
        self.stack.enter_context(patch.object(remote, 'TEMPORAL', self.temporal))
        self.stack.enter_context(patch.object(remote, 'POSTGRES_DATA', self.pgdata))
        self.stack.enter_context(patch.object(remote, 'unit_state', side_effect=lambda u: self.units.get(u, {'LoadState': 'not-found'})))
        self.stack.enter_context(patch.object(remote, 'command', side_effect=self.command))
        self.stack.enter_context(patch.object(remote, 'compose', side_effect=self.compose))
        self.stack.enter_context(patch.object(remote, 'inspect', side_effect=self.inspect))
        self.stack.enter_context(patch.object(recovery, 'check_service_stopped'))
        self.stack.enter_context(patch.object(recovery, 'check_writers_exited'))
        self.stack.enter_context(patch.object(remote.promote, 'verify_release'))
        self.stack.enter_context(patch.object(remote.promote, 'current_secret_files', return_value=secret_files.render(VALUES)))
        self.run_dir = remote.directory(self.receipt)
        self.run_dir.mkdir(parents=True)
        import shutil
        shutil.copytree(self.snapshot, self.run_dir / 'unpacked' / 'snapshot')
        shutil.copytree(self.temporal, self.run_dir / 'unpacked' / 'temporal')
        self.postgres_calls = []
        self.stack.enter_context(patch.object(remote, 'postgres', side_effect=self.postgres))

    def inspect(self, _ingress):
        return {'empty': False, 'release': self.expected['artifact_sha256'], 'check_mode': False,
                'units': self.units, 'containers': []}

    def command(self, *args, **kwargs):
        self.events.append(args)
        if args[:2] == ('systemctl', 'disable'):
            self.units[args[-1]]['UnitFileState'] = 'disabled'
        if args[:2] == ('systemctl', 'stop') and args[-1] in self.units:
            self.units[args[-1]]['ActiveState'] = 'inactive'
        return ''

    def compose(self, *args, **kwargs):
        self.events.append(('compose', *args))
        return ''

    def postgres(self, args, **kwargs):
        self.postgres_calls.append(args)
        if args[0] == 'pg_restore':
            self.assertTrue(hasattr(kwargs['input'], 'read'), 'dumps must be streamed, not materialized')
            self.assertEqual(kwargs['input'].read(5), b'PGDMP')
        if args[0] == 'psql':
            self.assertIn('FROM executions_visibility', args[-1])
            return '3'
        return ''

    def test_restore_preserves_every_row_audio_and_both_temporal_dumps(self):
        receipt = remote.restore(self.receipt)
        self.assertEqual(receipt['phase'], 'restored')
        self.assertEqual(receipt['parity']['table_rows'], {'accounts': 1})
        self.assertEqual(receipt['parity']['audio_files'], 4)
        self.assertEqual((self.data / 'audio' / ('b' * 24 + '.mp4')).read_bytes(), b'synthetic retained Opus recording')
        self.assertEqual(receipt['parity']['open_workflows'], 3)
        self.assertEqual([args[0] for args in self.postgres_calls], ['createdb', 'pg_restore', 'createdb', 'pg_restore', 'psql'])
        self.assertFalse(any(event[:2] == ('systemctl', 'start') for event in self.events))
        self.assertTrue(Path(receipt['displaced']).is_dir())
        self.assertEqual(recovery.database_facts(self.data / recovery.DATABASE), self.expected_database())
        self.assertTrue(any('--force-recreate' in e and e[-1] == 'postgres' for e in self.events))

    def expected_database(self):
        return json.loads((self.snapshot / recovery.MANIFEST).read_text())['database']

    def check_secret_selection_replaces_stopped_target_truth(self, slot):
        p = remote.promote
        etc, runtime = self.root / 'etc', self.root / 'run'
        etc.mkdir(mode=0o700)
        runtime.mkdir()
        template, upstream = self.root / 'finalfm@.service', self.root / 'upstream.conf'
        if slot:
            template.write_text('[Service]\n')
        upstream.write_text(p.slot_state.upstream_text('blue'))
        for name, value in {'CURRENT': self.current, 'OPS': self.ops, 'DATA': self.data,
                            'RUNTIME': etc / 'runtime.env', 'SLOT_UNIT': template,
                            'UPSTREAM': upstream, 'OPERATOR': runtime / 'operator.sock',
                            'ROOT_UID': os.getuid()}.items():
            self.stack.enter_context(patch.object(p, name, value))
        self.stack.enter_context(patch.object(p, 'current_secret_files', side_effect=REAL_CURRENT_SECRET_FILES))
        old_files = secret_files.render({**VALUES, 'GEMINI_API_KEY': 'old-retained-fixture'})
        for name, content in old_files.items():
            if content is not None:
                p.atomic_private(etc / name, content)
        p.initialize_selection()
        p.initialize_slots(slot)
        old_state = p.slot_state.read_state(self.root)
        old_state['lease_ready'] = slot is not None
        p.slot_state.write_state(old_state, self.root)
        old_pair = Path(old_state['selection'])
        old_metadata = (old_pair / 'release-secrets.json').read_bytes()
        new_files = secret_files.render({**VALUES, 'GEMINI_API_KEY': 'new-target-fixture'})
        payload = {'files': new_files, 'secrets_blob_id': 'b' * 40}
        remote.save(self.receipt, 'unpacked')
        with patch.object(p, 'candidate_secrets', return_value=payload), \
                patch.object(p, 'provider_preflight', return_value={'provider_names': [], 'selected_providers': []}):
            result = remote.select_secrets(self.identity, self.root / 'secrets-upload.json')
        self.assertEqual(result['status'], 'restore_secrets_selected')
        selected = p.slot_state.read_state(self.root)
        self.assertNotEqual(selected['selection'], str(old_pair), 'The new secret pair must become durable truth')
        self.assertEqual(selected['slot'], slot)
        self.assertEqual(selected['lease_ready'], old_state['lease_ready'])
        self.assertEqual(selected['previous'], {'selection': str(old_pair), 'lease_ready': old_state['lease_ready']})
        self.assertEqual(p.current_secret_files(), new_files)
        new_pair = Path(selected['selection'])
        self.assertEqual(json.loads((new_pair / 'release-secrets.json').read_text())['secrets_blob_id'], payload['secrets_blob_id'])
        self.assertEqual((old_pair / 'release-secrets.json').read_bytes(), old_metadata)
        self.assertEqual((old_pair / 'secrets' / 'runtime.env').read_text(), old_files['runtime.env'])
        # Repeating stopped-target convergence derives every alias from truth.
        # The superseded pair cannot win again through a remembered symlink.
        p.select(old_pair, p.selected_link())
        p.initialize_slots(slot)
        self.assertEqual(p.slot_state.read_state(self.root), selected)
        self.assertEqual(p.selected_link().resolve(), new_pair)
        self.assertEqual(self.current.resolve(), (new_pair / 'release').resolve())
        if slot:
            self.assertEqual((self.root / 'slots' / slot).resolve(), new_pair)
        self.assertEqual(p.current_secret_files(), new_files)
        self.assertTrue((self.ops / 'maintenance-fence').is_file())
        self.assertFalse(any(e[:2] in {('systemctl', 'start'), ('systemctl', 'enable')} for e in self.events))

    def test_select_secrets_publishes_new_pair_for_stopped_blue_target(self):
        self.check_secret_selection_replaces_stopped_target_truth('blue')

    def test_select_secrets_publishes_new_pair_for_stopped_legacy_target(self):
        self.check_secret_selection_replaces_stopped_target_truth(None)

    def test_live_app_or_temporal_refuses_before_any_mutation(self):
        for live in ('app', 'blue', 'green', 'temporal'):
            with self.subTest(live=live):
                state = self.inspect('')
                state = copy.deepcopy(state)
                if live == 'app':
                    state['units']['finalfm.service']['ActiveState'] = 'active'
                elif live in {'blue', 'green'}:
                    state['units']['finalfm@' + live + '.service']['ActiveState'] = 'active'
                else:
                    state['containers'] = ['postgres', 'temporal']
                with patch.object(remote, 'inspect', return_value=state), self.assertRaisesRegex(RuntimeError, 'Refuse restore'):
                    remote.restore(self.receipt)
                self.assertFalse(self.events)

    def test_start_pins_selected_pair_and_uses_green_slot(self):
        select_slot(self.root, 'green')
        self.receipt.update(phase='restored', parity={'matches_archive': True})
        with patch.object(remote.promote, 'initialize_slots') as initialize, \
                patch.object(remote.promote, 'check_mode_dropin', return_value=self.root / 'no-check-mode'), \
                patch.object(remote, 'namespace', return_value=NAMESPACE):
            result = remote.start(self.receipt)
        initialize.assert_called_once_with('green')
        self.assertEqual(result['phase'], 'started')
        self.assertIn(('systemctl', 'start', 'finalfm@green.service'), self.events)
        self.assertFalse(any(event[:2] == ('systemctl', 'enable') and event[-1].startswith('finalfm@')
                             for event in self.events))
        self.assertIn(('systemctl', 'enable', 'finalfm-reconcile.service'), self.events)
        self.assertNotIn(('systemctl', 'start', 'finalfm.service'), self.events)

    def test_start_removes_stale_slot_boot_links_before_explicit_app_start(self):
        select_slot(self.root, 'green')
        self.receipt.update(phase='restored')
        for unit in remote.slot_state.app_services():
            self.units[unit]['UnitFileState'] = 'enabled'
        def command(*args, **kwargs):
            if args == ('systemctl', 'start', 'finalfm@green.service'):
                self.assertTrue(all(self.units[unit]['UnitFileState'] == 'disabled'
                                    for unit in remote.slot_state.app_services()))
            return self.command(*args, **kwargs)
        with patch.object(remote.promote, 'initialize_slots'), \
                patch.object(remote.promote, 'check_mode_dropin', return_value=self.root / 'no-check-mode'), \
                patch.object(remote, 'namespace', return_value=NAMESPACE), \
                patch.object(remote, 'command', side_effect=command):
            remote.start(self.receipt)
        self.assertFalse(any(event[:2] == ('systemctl', 'enable') and event[-1].startswith('finalfm@')
                             for event in self.events))

    def test_host_move_shutdown_fences_both_slots_before_writer_check(self):
        for name in ('finalfm@blue.service', 'finalfm@green.service'):
            self.units[name]['ActiveState'] = 'active'
        with patch.object(recovery, 'check_app_services_stopped') as stopped:
            stopped.side_effect = lambda: self.assertTrue(all(
                self.units[name]['ActiveState'] == 'inactive' for name in remote.slot_state.app_services()))
            remote.stop_writers()
        stopped.assert_called_once_with()
        for name in remote.slot_state.app_services():
            self.assertIn(('systemctl', 'stop', name), self.events)

    def test_rehearsal_check_policy_does_not_authorize_another_live_slot(self):
        state = copy.deepcopy(self.inspect(''))
        state['check_mode'] = True
        state['units']['finalfm.service']['ActiveState'] = 'active'
        state['units']['finalfm@green.service']['ActiveState'] = 'active'
        with patch.object(remote, 'inspect', return_value=state), self.assertRaisesRegex(remote.Refused, 'Refuse restore'):
            remote.restore(self.receipt)
        self.assertFalse(self.events)

    def test_restore_release_mismatch_refuses_before_data_changes(self):
        state = {**self.inspect(''), 'release': 'f' * 64}
        with patch.object(remote, 'inspect', return_value=state), self.assertRaisesRegex(RuntimeError, 'Releases differ'):
            remote.restore(self.receipt)
        self.assertFalse(self.events)

    def test_failed_parity_never_authorizes_start_and_leaves_recoverable_receipt(self):
        with patch.object(remote, 'open_workflows', return_value=4), self.assertRaisesRegex(RuntimeError, 'parity'):
            remote.restore(self.receipt)
        saved = json.loads((self.ops / remote.RECEIPT).read_text())
        self.assertEqual(saved['phase'], 'sqlite_restored')
        self.assertFalse(saved['target_started'])
        self.assertFalse(any(e[:2] == ('systemctl', 'start') for e in self.events))

    def test_existing_postgres_is_retained_and_recreated_with_selected_password(self):
        (self.pgdata / 'retained-history').write_bytes(b'previous PostgreSQL state')
        with patch.object(remote.os, 'chown'):
            receipt = remote.restore(self.receipt)
        self.assertEqual((Path(receipt['displaced_postgres']) / 'retained-history').read_bytes(), b'previous PostgreSQL state')
        self.assertEqual(list(self.pgdata.iterdir()), [])

    def test_rehearsal_reboot_cannot_activate_disabled_app_workers_or_tunnel(self):
        for unit in self.units:
            self.units[unit]['UnitFileState'] = 'enabled'
        remote.fence_target(self.receipt)
        self.assertTrue((self.ops / 'maintenance-fence').is_file())
        self.assertIn('finalfm-reconcile.service', remote.UNITS)
        for unit in remote.UNITS:
            self.assertEqual(self.units[unit]['UnitFileState'], 'disabled', unit)
        self.assertLess(self.events.index(('systemctl', 'stop', remote.RECONCILE)),
                        self.events.index(('systemctl', 'stop', 'finalfm.service')))
        # Negative control: a stop alone leaves boot enablement intact.
        self.units['cloudflared.service']['UnitFileState'] = 'enabled'
        self.command('systemctl', 'stop', 'cloudflared.service')
        self.assertEqual(self.units['cloudflared.service']['UnitFileState'], 'enabled')

    def test_interrupted_shutdown_has_a_persistent_fence_before_the_first_command(self):
        for action in ('source', 'target'):
            with self.subTest(action=action):
                fence = self.ops / 'maintenance-fence'
                fence.unlink(missing_ok=True)
                self.receipt.update(role=action)
                for state in self.units.values():
                    state['UnitFileState'] = 'enabled'
                self.receipt['saved_units'] = copy.deepcopy(self.units)
                def interrupted(*args, **kwargs):
                    self.assertTrue(fence.is_file(), 'A reboot could restart a writer before the durable fence')
                    self.assertEqual(fence.stat().st_mode & 0o777, 0o600)
                    raise SystemExit('fixture crash at first service command')
                with patch.object(remote, 'command', side_effect=interrupted), self.assertRaises(SystemExit):
                    (remote.fence if action == 'source' else remote.fence_target)(self.receipt)
                self.assertTrue(fence.is_file(), 'An interrupted shutdown lost its fence')

    def test_cutover_activation_clears_the_fence_before_any_writer_starts(self):
        self.receipt.update(phase='restored')
        fence = self.ops / 'maintenance-fence'
        fence.write_text('fixture move fence\n')
        def command(*args, **kwargs):
            if args[:2] in {('systemctl', 'start'), ('systemctl', 'enable')}:
                self.assertFalse(fence.exists())
            return self.command(*args, **kwargs)
        def compose(*args, **kwargs):
            self.assertFalse(fence.exists(), 'Compose could start writers while the host is fenced')
            return self.compose(*args, **kwargs)
        with patch.object(remote, 'command', side_effect=command), \
                patch.object(remote, 'compose', side_effect=compose), \
                patch.object(remote, 'namespace', return_value=NAMESPACE):
            remote.start(self.receipt)
        self.assertFalse(fence.exists())
        self.assertIn(('systemctl', 'enable', 'finalfm-reconcile.service'), self.events)

    def test_rehearsal_start_uses_outbound_sandbox_and_never_enables_tunnel_or_workers(self):
        self.receipt.update(mode='rehearse', phase='restored', parity={'matches_archive': True})
        with patch.object(remote.promote, 'check_mode') as check, patch.object(remote, 'namespace', return_value=NAMESPACE):
            result = remote.start(self.receipt)
        check.assert_called_once_with(True)
        self.assertTrue(result['target_started'])
        self.assertTrue((self.ops / 'maintenance-fence').is_file())
        self.assertFalse(any(e[:2] == ('systemctl', 'enable') or e == ('systemctl', 'start', 'cloudflared.service') for e in self.events))
        self.assertTrue(any('--force-recreate' in e and e[-2:] == ('temporal', 'ui') for e in self.events))

    def test_active_rehearsal_nginx_dependency_and_reboot_cannot_enable_a_writer(self):
        p = remote.promote
        pair = self.root / 'selections' / ('a' * 32)
        pair.mkdir(parents=True)
        (pair / 'release').symlink_to(self.current.resolve())
        select_slot(self.root, 'blue')
        upstream = self.root / 'upstream.conf'
        upstream.write_text(p.slot_state.upstream_text('blue'))
        runtime = self.root / 'run'
        runtime.mkdir()
        dropin = runtime / 'systemd/finalfm@blue.service.d/90-local-deploy.conf'
        commands = []
        def run(*args):
            commands.append(args)
            if args[:2] == ('systemctl', 'enable'):
                self.units[args[-1]]['UnitFileState'] = 'enabled'
            return ''
        def command(*args, **kwargs):
            value = self.command(*args, **kwargs)
            if args[:2] == ('systemctl', 'start') and args[-1] in self.units:
                if args[-1] == 'nginx.service':
                    # Model nginx Requires=finalfm-reconcile.service with the
                    # actual reconciler, rather than treating start as isolated.
                    self.assertEqual(p.reconcile()['status'], 'maintenance_fenced')
                self.units[args[-1]]['ActiveState'] = 'active'
            return value
        remote.fence_target(self.receipt)
        self.events.clear()
        self.receipt.update(mode='rehearse', phase='restored')
        with patch.object(p, 'CURRENT', self.current), patch.object(p, 'OPS', self.ops), \
                patch.object(p, 'DROPIN', dropin), patch.object(p, 'UPSTREAM', upstream), \
                patch.object(p, 'OPERATOR', runtime / 'operator.sock'), \
                patch.object(p, 'ROOT_UID', os.getuid()), patch.object(p, 'run', side_effect=run), \
                patch.object(p, 'service_state', return_value={'ActiveState': 'active', 'MainPID': '123', 'ControlPID': '0'}), \
                patch.object(p, 'wait_ready', return_value=True), patch.object(p, 'web'), \
                patch.object(remote, 'command', side_effect=command), \
                patch.object(remote, 'namespace', return_value=NAMESPACE):
            result = remote.start(self.receipt)
            self.assertEqual(result['phase'], 'started')
            self.assertEqual(self.units['finalfm@blue.service']['ActiveState'], 'active')
            self.assertEqual(self.units['finalfm@blue.service']['UnitFileState'], 'disabled')
            self.assertTrue((self.ops / 'maintenance-fence').is_file())
            self.assertNotIn('ExecCondition=', dropin.read_text())
            self.assertFalse(any(args[:2] in {('systemctl', 'enable'), ('systemctl', 'start')} for args in commands))
            # /run policy vanishes on reboot. No application has an independent
            # boot job, and an nginx-triggered reconciler still honors the fence.
            dropin.unlink()
            for unit in self.units.values():
                unit['ActiveState'] = 'inactive'
            self.assertTrue(all(self.units[unit]['UnitFileState'] == 'disabled'
                                for unit in remote.slot_state.app_services()))
            before = list(commands)
            self.assertEqual(p.reconcile()['status'], 'maintenance_fenced')
            self.assertEqual(commands, before)
            self.assertTrue((self.ops / 'maintenance-fence').is_file())

    def test_repeat_rehearsal_reinstalls_real_check_policy_while_app_is_stopped(self):
        self.receipt.update(mode='rehearse', phase='restored', parity={'matches_archive': True})
        dropin = self.root / 'systemd/finalfm.service.d/90-local-deploy.conf'
        with patch.object(remote.promote, 'DROPIN', dropin), patch.object(remote.promote, 'OPS', self.ops), \
                patch.object(remote.promote, 'run') as run, patch.object(remote, 'namespace', return_value=NAMESPACE):
            remote.promote.check_mode(True)
            old = dropin.read_text()
            result = remote.start(self.receipt)
            self.assertEqual(dropin.read_text(), old)
            self.assertIn('SystemCallFilter=~connect sendto sendmsg sendmmsg', old)
            self.assertIn('ExecStartPre=', old)
            self.assertEqual(run.call_count, 3)  # First run, removal, fresh policy.
        self.assertEqual(result['phase'], 'started')

    def test_start_intent_is_durable_even_if_first_start_command_fails(self):
        self.receipt.update(phase='restored', parity={'matches_archive': True})
        with patch.object(remote, 'compose', side_effect=RuntimeError('fixture compose unavailable')), self.assertRaises(RuntimeError):
            remote.start(self.receipt)
        saved = json.loads((self.ops / remote.RECEIPT).read_text())
        self.assertTrue(saved['target_started'])
        self.assertEqual(saved['phase'], 'starting')

    def test_target_stops_backup_jobs_before_the_final_app_stop(self):
        self.units['finalfm-backup.service'] = {'LoadState': 'loaded', 'ActiveState': 'active'}
        remote.fence_target(self.receipt)
        job = self.events.index(('systemctl', 'stop', 'finalfm-backup.service'))
        app = self.events.index(('systemctl', 'stop', 'finalfm.service'))
        self.assertLess(job, app)

    def test_every_shutdown_prevents_a_timer_restarting_a_stopped_backup(self):
        for action in ('fence-target', 'quiesce', 'stop', 'abort-rehearsal', 'retire'):
            with self.subTest(action=action):
                self.events.clear()
                self.units = {unit: {'LoadState': 'loaded', 'ActiveState': 'active', 'UnitFileState': 'enabled'}
                              for unit in (*remote.UNITS, *remote.JOBS)}
                if action == 'abort-rehearsal':
                    # Only the selected app is covered by its check sandbox.
                    for slot in ('blue', 'green'):
                        self.units['finalfm@' + slot + '.service']['ActiveState'] = 'inactive'
                self.receipt.update(role='source' if action in ('quiesce', 'retire') else 'target',
                                    mode='rehearse' if action == 'abort-rehearsal' else 'cutover',
                                    saved_units=copy.deepcopy({unit: self.units[unit] for unit in remote.UNITS}))
                remote.save(self.receipt, 'begun' if action == 'quiesce' else 'archived')
                late_jobs = []
                def command(*args, **kwargs):
                    result = self.command(*args, **kwargs)
                    if args[:2] == ('systemctl', 'stop') and args[-1] in remote.JOBS:
                        timer = args[-1].replace('.service', '.timer')
                        if self.units[timer]['ActiveState'] == 'active':
                            self.units[args[-1]]['ActiveState'] = 'active'
                            late_jobs.append(args[-1])
                        # A canceled backup's finally block may restart Rill.
                        if args[-1] == 'finalfm-backup.service':
                            self.units['finalfm.service']['ActiveState'] = 'active'
                    return result
                state = {**self.inspect(''), 'check_mode': action == 'abort-rehearsal'}
                with patch.object(remote, 'command', side_effect=command), \
                        patch.object(remote, 'inspect', return_value=state), \
                        patch.object(remote, 'inflight_operations', return_value=[]), \
                        patch.object(remote.promote, 'check_mode'), \
                        patch.object(remote, 'containers', return_value=['postgres']):
                    if action == 'fence-target':
                        remote.fence_target(self.receipt)
                    else:
                        remote.dispatch({'action': action, 'run': self.identity})
                self.assertTrue((self.ops / 'maintenance-fence').is_file(), action)
                self.assertEqual(late_jobs, [], 'An active timer launched a job after its stop')
                self.assertTrue(all(self.units[job]['ActiveState'] == 'inactive' for job in remote.JOBS))
                self.assertEqual(self.units['finalfm.service']['ActiveState'], 'inactive')
                timers = [self.events.index(('systemctl', 'stop', timer)) for timer in remote.TIMERS]
                jobs = [self.events.index(('systemctl', 'stop', job)) for job in remote.JOBS]
                app = self.events.index(('systemctl', 'stop', 'finalfm.service'))
                self.assertLess(max(timers), min(jobs))
                self.assertLess(max(jobs), app)
                self.assertLess(app, self.events.index(('compose', 'stop', 'ui', 'temporal')))

    def test_completed_rehearsal_stops_restartable_containers_and_clears_both_check_files(self):
        self.receipt.update(mode='rehearse', parity={'matches_archive': True})
        self.units['finalfm.service']['ActiveState'] = 'active'
        remote.save(self.receipt, 'verified')
        running = {'postgres', 'temporal', 'ui'}
        def compose(*args, **kwargs):
            self.compose(*args, **kwargs)
            if args[0] == 'stop':
                running.difference_update(args[1:])
            return ''
        dropin = self.root / 'run/check.conf'
        with patch.object(remote.promote, 'DROPIN', dropin), patch.object(remote.promote, 'OPS', self.ops), \
                patch.object(remote.promote, 'run'), patch.object(remote, 'compose', side_effect=compose), \
                patch.object(remote, 'inspect', return_value={**self.inspect(''), 'check_mode': True}), \
                patch.object(remote, 'containers', side_effect=lambda: sorted(running)):
            remote.promote.check_mode(True)
            result = remote.dispatch({'action': 'finish', 'run': self.identity})
            self.assertEqual(result['phase'], 'rehearsed')
            self.assertEqual(self.units['finalfm.service']['ActiveState'], 'inactive')
            self.assertFalse(running, 'unless-stopped containers would return on reboot')
            self.assertFalse(dropin.exists())
            self.assertFalse((self.ops / 'local-deploy.env').exists())
            self.assertTrue((self.ops / 'maintenance-fence').is_file())
        self.assertEqual(remote.read_receipt(self.identity)['phase'], 'rehearsed')

    def test_rehearsal_abort_clears_an_environment_file_left_after_reboot(self):
        self.receipt.update(mode='rehearse')
        remote.save(self.receipt, 'rehearsed')
        check_env = self.ops / 'local-deploy.env'
        check_env.write_text('FINALFM_TEMPORAL_ENABLED=false\n')
        with patch.object(remote.promote, 'DROPIN', self.root / 'missing-run-dropin'), \
                patch.object(remote.promote, 'OPS', self.ops), patch.object(remote.promote, 'run'), \
                patch.object(remote, 'containers', return_value=['postgres']):
            result = remote.dispatch({'action': 'abort-rehearsal', 'run': self.identity})
        self.assertEqual(result['phase'], 'aborted')
        self.assertFalse(check_env.exists())

    def test_root_rehearsal_abort_refuses_running_live_temporal(self):
        self.receipt.update(mode='rehearse')
        state = {**self.inspect(''), 'containers': ['postgres', 'temporal']}
        for action in ('abort-rehearsal', 'finish'):
            remote.save(self.receipt, 'verified')
            with self.subTest(action=action), patch.object(remote, 'inspect', return_value=state), \
                    self.assertRaisesRegex(RuntimeError, 'live Temporal'):
                remote.dispatch({'action': action, 'run': self.identity})
        self.assertFalse(self.events)

    def test_offline_quiesce_orders_traffic_timers_app_temporal_and_keeps_postgres(self):
        self.receipt.update(role='source', phase='begun')
        self.receipt['saved_units'] = copy.deepcopy(self.units)
        for state in self.receipt['saved_units'].values():
            state.update(ActiveState='active', UnitFileState='enabled')
        with patch.object(remote, 'containers', return_value=['postgres']):
            result = remote.fence(self.receipt)
        self.assertEqual(result['phase'], 'quiesced')
        traffic = self.events.index(('systemctl', 'stop', 'nginx.service'))
        timers = [self.events.index(('systemctl', 'stop', timer)) for timer in remote.TIMERS]
        app = self.events.index(('systemctl', 'stop', 'finalfm.service'))
        temporal = self.events.index(('compose', 'stop', 'ui', 'temporal'))
        self.assertTrue(all(traffic < timer < app < temporal for timer in timers))
        self.assertFalse(any('postgres' in event for event in self.events))
        self.assertIn('traffic_closed_at', result)
        self.assertTrue(all(state['UnitFileState'] == 'disabled' for name, state in self.units.items() if name in remote.UNITS))

    def test_root_abort_restores_original_enablement_and_active_units_then_checks_health(self):
        self.receipt.update(role='source', target_started=False, saved_containers=['postgres', 'temporal', 'ui'])
        select_slot(self.root, None)
        self.receipt['serving_selection'] = remote.serving_selection()
        saved = self.receipt['saved_units']
        saved['finalfm.service'].update(ActiveState='active', UnitFileState='enabled')
        saved['finalfm-backup.timer'].update(ActiveState='active', UnitFileState='enabled-runtime')
        fence = self.ops / 'maintenance-fence'
        fence.write_text('fixture move fence\n')
        def command(*args, **kwargs):
            if args[:2] == ('systemctl', 'start'):
                self.assertFalse(fence.exists(), 'Source abort starts must be deliberate unfenced activation')
            return self.command(*args, **kwargs)
        with patch.object(remote, 'local_health', return_value=True) as health, \
                patch.object(remote, 'command', side_effect=command), \
                patch.object(remote.promote, 'reconcile', return_value={'status': 'reconciled'}) as reconcile:
            result = remote.abort(self.receipt, {'run': self.identity, 'role': 'target', 'target_started': False})
        self.assertEqual(result['phase'], 'aborted')
        self.assertIn(('systemctl', 'enable', '--runtime', 'finalfm-backup.timer'), self.events)
        reconcile.assert_called_once()
        self.assertFalse(any(event[:2] == ('systemctl', 'start') and event[-1] in remote.slot_state.app_services()
                             for event in self.events))
        self.assertIn(('systemctl', 'start', 'finalfm-backup.timer'), self.events)
        self.assertNotIn(('systemctl', 'start', 'nginx.service'), self.events)
        self.assertFalse(fence.exists())
        health.assert_called_once_with()

    def test_move_mutation_lock_refuses_another_local_operation(self):
        with remote.operation_lock(), self.assertRaises(BlockingIOError):
            with remote.operation_lock():
                self.fail('second operation acquired the move lock')

    def prepare_finalize(self, role='target', phase='failed_stopped'):
        self.receipt.update(role=role, target_started=True)
        for unit in self.units.values():
            unit.update(ActiveState='inactive', UnitFileState='disabled')
        if role == 'target':
            self.units['finalfm.service'].update(ActiveState='active', UnitFileState='disabled')
            self.units[remote.RECONCILE]['UnitFileState'] = 'enabled'
            for name in ('rill-temporal.service', 'nginx.service', 'cloudflared.service'):
                self.units[name].update(ActiveState='active', UnitFileState='enabled')
        remote.save(self.receipt, phase)
        peer = {**self.receipt, 'role': 'source' if role == 'target' else 'target',
                'phase': 'retired' if role == 'target' else 'complete_public_unverified'}
        return peer

    def test_finalize_checks_and_writes_only_matching_receipts_and_is_idempotent(self):
        for role in ('source', 'target'):
            peer = self.prepare_finalize(role)
            original_units = copy.deepcopy(self.units)
            with self.subTest(role=role), patch.object(remote, 'containers', return_value=['temporal'] if role == 'target' else []), \
                    patch.object(remote, 'local_health', return_value=True) as health, \
                    patch.object(remote.promote, 'DROPIN', self.root / 'no-check-mode'):
                before = (self.ops / remote.RECEIPT).read_bytes()
                result = remote.dispatch({'action': 'finalize-check', 'run': self.identity})
                self.assertEqual(result['phase'], 'failed_stopped')
                self.assertEqual((self.ops / remote.RECEIPT).read_bytes(), before)
                for _ in range(2):
                    result = remote.dispatch({'action': 'finalize', 'run': self.identity, 'peer': peer})
                    self.assertEqual(result['phase'], 'complete' if role == 'target' else 'retired')
                self.assertEqual(json.loads((self.run_dir / 'receipt.json').read_text()),
                                 json.loads((self.ops / remote.RECEIPT).read_text()))
                self.assertEqual(self.units, original_units)
                if role == 'target':
                    self.assertIn(unittest.mock.call(workflows=True), health.call_args_list)
                    self.assertIn(unittest.mock.call(), health.call_args_list)
                else:
                    health.assert_not_called()
            self.assertFalse(self.events, 'finalize issued a service/container mutation')

    def test_finalize_follows_green_and_refuses_another_active_app_slot(self):
        self.prepare_finalize()
        select_slot(self.root, 'green')
        self.units['finalfm.service'].update(ActiveState='inactive', UnitFileState='disabled')
        self.units['finalfm@green.service'].update(ActiveState='active', UnitFileState='static')
        with patch.object(remote, 'containers', return_value=['temporal']), \
                patch.object(remote, 'local_health', return_value=True), \
                patch.object(remote.promote, 'check_mode_dropin', return_value=self.root / 'no-check-mode'):
            remote.finalize_check(self.receipt)
            self.assertFalse(self.events)
            self.units['finalfm@blue.service']['ActiveState'] = 'deactivating'
            with self.assertRaisesRegex(remote.Refused, 'another active app slot'):
                remote.finalize_check(self.receipt)
        self.assertFalse(self.events)

    def test_finalize_accepts_static_app_only_with_enabled_reconciler(self):
        self.prepare_finalize()
        select_slot(self.root, 'green')
        self.units['finalfm.service'].update(ActiveState='inactive', UnitFileState='disabled')
        self.units['finalfm@green.service'].update(ActiveState='active', UnitFileState='static')
        self.units[remote.RECONCILE].update(ActiveState='active', UnitFileState='enabled')
        with patch.object(remote, 'containers', return_value=['temporal']), \
                patch.object(remote, 'local_health', return_value=True), \
                patch.object(remote.promote, 'check_mode_dropin', return_value=self.root / 'no-check-mode'):
            remote.finalize_check(self.receipt)
            self.units[remote.RECONCILE]['UnitFileState'] = 'disabled'
            with self.assertRaisesRegex(remote.Refused, 'reconcile'):
                remote.finalize_check(self.receipt)
            self.units[remote.RECONCILE]['UnitFileState'] = 'enabled'
            self.units['finalfm@green.service']['UnitFileState'] = 'enabled'
            with self.assertRaisesRegex(remote.Refused, 'boot'):
                remote.finalize_check(self.receipt)
        self.assertFalse(self.events)

    def test_finalize_source_refuses_active_app_with_removed_unit_definition(self):
        self.prepare_finalize(role='source')
        # daemon-reload can report not-found after an active unit's file was
        # removed; its process still needs fencing before declaring retirement.
        self.units['finalfm.service'].update(LoadState='not-found', ActiveState='active', MainPID='123')
        with self.assertRaisesRegex(remote.Refused, 'Source must be stopped'):
            remote.finalize_check(self.receipt)
        self.assertFalse(self.events)

    def test_finalize_source_accepts_stopped_static_template_slots(self):
        for activity in ('inactive', 'failed'):
            peer = self.prepare_finalize(role='source')
            for slot in remote.slot_state.PORTS:
                self.units[remote.slot_state.unit(slot)].update(ActiveState=activity, UnitFileState='static')
            original_units = copy.deepcopy(self.units)
            with self.subTest(activity=activity), patch.object(remote, 'containers', return_value=[]):
                result = remote.dispatch({'action': 'finalize', 'run': self.identity, 'peer': peer})
                self.assertEqual(result['phase'], 'retired')
            self.assertEqual(self.units, original_units)
            self.assertFalse(self.events, 'finalize issued a service/container mutation')

    def test_finalize_source_static_exemption_is_only_for_template_slots(self):
        template_units = {remote.slot_state.unit(slot) for slot in remote.slot_state.PORTS}
        for unit in remote.UNITS:
            if unit in template_units:
                continue
            self.prepare_finalize(role='source')
            self.units[unit]['UnitFileState'] = 'static'
            with self.subTest(unit=unit), self.assertRaisesRegex(remote.Refused, 'Source must be stopped'):
                remote.finalize_check(self.receipt)
            self.assertFalse(self.events)

    def test_finalize_source_static_slots_still_require_stopped_and_unenabled(self):
        for slot in remote.slot_state.PORTS:
            for field, value in (('ActiveState', 'active'), ('ActiveState', 'activating'),
                                 ('UnitFileState', 'enabled'), ('UnitFileState', 'enabled-runtime')):
                self.prepare_finalize(role='source')
                unit = remote.slot_state.unit(slot)
                self.units[unit]['UnitFileState'] = 'static'
                self.units[unit][field] = value
                with self.subTest(unit=unit, field=field, value=value), \
                        self.assertRaisesRegex(remote.Refused, 'Source must be stopped'):
                    remote.finalize_check(self.receipt)
                self.assertFalse(self.events)

    def test_finalize_refuses_source_restart_risks_and_target_health_or_enablement_failures(self):
        changes = []
        for name in remote.UNITS:
            changes.extend([('source', name, 'ActiveState', 'active'),
                            ('source', name, 'UnitFileState', 'enabled-runtime')])
        for name in ('finalfm.service', 'rill-temporal.service', 'nginx.service', 'cloudflared.service'):
            changes.append(('target', name, 'ActiveState', 'activating'))
        for name in ('finalfm.service', 'rill-temporal.service', 'cloudflared.service'):
            changes.append(('target', name, 'UnitFileState', 'enabled-runtime'))
        changes.append(('target', remote.RECONCILE, 'UnitFileState', 'disabled'))
        for role, unit, key, value in changes:
            peer = self.prepare_finalize(role)
            self.units[unit][key] = value
            before = (self.ops / remote.RECEIPT).read_bytes()
            with self.subTest(role=role, unit=unit, key=key), \
                    patch.object(remote, 'containers', return_value=['temporal'] if role == 'target' else []), \
                    patch.object(remote, 'local_health', return_value=True), \
                    patch.object(remote.promote, 'DROPIN', self.root / 'no-check-mode'), self.assertRaises(remote.Refused):
                remote.dispatch({'action': 'finalize', 'run': self.identity, 'peer': peer})
            self.assertEqual((self.ops / remote.RECEIPT).read_bytes(), before)
            self.assertFalse(self.events)

    def test_finalize_rechecks_health_and_peer_identity_before_receipt_write(self):
        for change in ('workflow', 'nginx', 'peer_run', 'peer_names', 'check_mode'):
            peer = self.prepare_finalize()
            if change == 'peer_run':
                peer['run'] = 'f' * 32
            elif change == 'peer_names':
                peer['target'] = 'other'
            check = self.ops / 'local-deploy.env'
            if change == 'check_mode':
                check.write_text('FINALFM_TEMPORAL_ENABLED=false\n')
            def health(*, workflows=False):
                if (change == 'workflow' and workflows) or (change == 'nginx' and not workflows):
                    raise remote.Refused('fixture health failure')
                return True
            before = (self.ops / remote.RECEIPT).read_bytes()
            with self.subTest(change=change), patch.object(remote, 'containers', return_value=['temporal']), \
                    patch.object(remote, 'local_health', side_effect=health), \
                    patch.object(remote.promote, 'DROPIN', self.root / 'no-check-mode'), self.assertRaises(remote.Refused):
                remote.dispatch({'action': 'finalize', 'run': self.identity, 'peer': peer})
            self.assertEqual((self.ops / remote.RECEIPT).read_bytes(), before)
            self.assertFalse(self.events)
            if check.exists():
                check.unlink()

    def test_public_unverified_updates_both_receipt_files_without_changing_services(self):
        self.receipt.update(target_started=True, parity={'local_nginx_health': True, 'worker_connected': True})
        remote.save(self.receipt, 'verified')
        before_units = copy.deepcopy(self.units)
        result = remote.dispatch({'action': 'public-unverified', 'run': self.identity})
        self.assertEqual(result['phase'], 'complete_public_unverified')
        self.assertFalse(result['public_verified'])
        self.assertEqual(json.loads((self.run_dir / 'receipt.json').read_text()), result)
        self.assertEqual(remote.read_receipt(self.identity), result)
        self.assertEqual(self.units, before_units)
        self.assertFalse(self.events)

    def test_unverified_outcome_blocks_another_move_and_never_downgrades_completed_public_proof(self):
        self.receipt.update(target_started=True, parity={'local_nginx_health': True, 'worker_connected': True})
        remote.save(self.receipt, 'complete_public_unverified', public_verified=False)
        with self.assertRaisesRegex(remote.Refused, 'Interrupted move detected'):
            remote.begin({'run': 'b' * 32})
        remote.save(self.receipt, 'complete', public_verified=True)
        before = (self.ops / remote.RECEIPT).read_bytes()
        result = remote.dispatch({'action': 'public-unverified', 'run': self.identity})
        self.assertEqual(result['phase'], 'complete')
        self.assertTrue(result['public_verified'])
        self.assertEqual((self.ops / remote.RECEIPT).read_bytes(), before)
        self.assertFalse(self.events)

    def test_remote_cli_is_root_only_before_reading_a_request(self):
        with patch.object(remote.os, 'geteuid', return_value=1000), patch.object(remote.sys, 'stdin') as stdin:
            with self.assertRaisesRegex(RuntimeError, 'root'):
                remote.main([])
            stdin.buffer.read.assert_not_called()

    def test_root_abort_refuses_own_start_intent_even_if_peer_lies(self):
        self.receipt.update(role='source', target_started=True)
        with self.assertRaisesRegex(RuntimeError, 'Abort refused'):
            remote.abort(self.receipt, {'run': self.identity, 'role': 'target', 'target_started': False})
        self.assertFalse(self.events)

    def test_interrupted_receipt_refuses_new_run_without_touching_data(self):
        remote.save(self.receipt, 'restoring')
        with self.assertRaisesRegex(RuntimeError, 'Interrupted move detected'):
            remote.begin({'run': 'b' * 32})
        self.assertFalse(self.events)

    def test_pg_restore_transport_streams_file_and_never_logs_its_bytes(self):
        body = io.BytesIO(b'PGDMP private dump')
        result = subprocess.CompletedProcess(['fixture'], 0, stdout=b'', stderr=b'')
        with patch.object(remote.subprocess, 'run', return_value=result) as run:
            # Bypass fixture edge to exercise the production command boundary.
            original = RemoteCommand
            original('fixture-pg-restore', input=body)
            kwargs = run.call_args.kwargs
            self.assertIs(kwargs['stdin'], body)
            self.assertNotIn('input', kwargs)
            self.assertGreater(kwargs['timeout'], 0)


RemoteCommand = remote.command


class FailureReportTests(unittest.TestCase):
    def test_own_refusal_reason_reaches_the_operator_but_other_errors_stay_opaque(self):
        refused = json.loads(remote.failure_report(remote.Refused('Temporal deployment differs; install the source configuration before moving')))
        self.assertEqual(refused, {'error': 'Refused', 'reason': 'Temporal deployment differs; install the source configuration before moving'})
        opaque = remote.failure_report(RuntimeError('token=SECRET from a library'))
        self.assertEqual(json.loads(opaque), {'error': 'RuntimeError'})
        self.assertNotIn('SECRET', opaque)

    def test_operator_shows_the_reason_and_falls_back_to_the_receipt(self):
        stderr = 'Traceback noise\n' + remote.failure_report(remote.Refused('Target has not received the archive'))
        self.assertEqual(move_host.remote_reason(stderr), 'Target has not received the archive')
        for stderr in ('', 'not json', json.dumps({'error': 'RuntimeError'}),
                       json.dumps({'error': 'Refused', 'reason': 'x' * 301}),
                       json.dumps({'error': 'Refused', 'reason': 'line\nbreak'})):
            with self.subTest(stderr=stderr[:30]):
                self.assertEqual(move_host.remote_reason(stderr), 'inspect its move receipt')


if __name__ == '__main__':
    unittest.main()
