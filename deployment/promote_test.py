from contextlib import ExitStack, nullcontext
import io
import json
import os
from pathlib import Path
import pwd
import shutil
import sqlite3
import stat
import subprocess
import tarfile
import tempfile
import unittest
import uuid
from types import SimpleNamespace
from unittest.mock import patch
from urllib.parse import urlparse

import promote as p
import secret_files
from deploy_test import VALUES


def fail_release(release, error):
    def check(_origin, served, _service=None):
        if served == release:
            raise error
    return check


HOST = {"name": "home", "ingress": "cloudflare-tunnel", "public_origin": "https://rill.example"}


class WebTests(unittest.TestCase):
    def test_public_html_can_vary_but_the_shell_and_script_must_match(self):
        with tempfile.TemporaryDirectory() as directory:
            release = Path(directory)
            assets = release / "web/assets"
            assets.mkdir(parents=True)
            shell = b'<div id="root"></div><script src="/assets/app.js"></script>'
            script = b'console.log("exact fixture bundle");'
            (release / "web/index.html").write_bytes(shell)
            (assets / "app.js").write_bytes(script)
            public = b'<div id="root"><h1>Frozen public transcript</h1></div><script src="/assets/app.js"></script>'
            baseline = {"/health": b'{"status":"ok"}', "/": public,
                        "/sign-in": shell, "/assets/app.js": script}
            cases = [("public content", {}, None),
                     ("wrong shell", {"/sign-in": b"another release"}, "Served HTML differs"),
                     ("wrong public entry", {"/": public.replace(b"app.js", b"old.js")}, "Served JavaScript differs"),
                     ("wrong script", {"/assets/app.js": b"another release"}, "Served JavaScript differs")]
            for name, replacements, failure in cases:
                with self.subTest(name=name):
                    responses = {**baseline, **replacements}
                    with patch.object(p.urllib.request, "build_opener") as build, \
                            patch.object(p, "run", return_value="42"), \
                            patch.object(Path, "resolve", return_value=release / "finalfm"):
                        def response(request, timeout):
                            body = io.BytesIO(responses[urlparse(request.full_url).path])
                            body.headers = {'X-Rill-Upstream': '127.0.0.1:8768'}
                            return body
                        build.return_value.open.side_effect = response
                        if failure:
                            with self.assertRaisesRegex(RuntimeError, failure):
                                p.web(p.LOCAL_ORIGIN, release)
                        else:
                            p.web(p.LOCAL_ORIGIN, release)


class ArchiveTests(unittest.TestCase):
    def test_bad_checksum_and_unsafe_path_cannot_stage(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            releases, archives = root / "releases", root / "archives"
            releases.mkdir()
            archives.mkdir()
            package = root / "release.tar.gz"
            with tarfile.open(package, "w:gz") as archive:
                entry = tarfile.TarInfo("../outside")
                entry.size = 1
                archive.addfile(entry, io.BytesIO(b"x"))
            with patch.object(p, "RELEASES", releases), patch.object(p, "ARCHIVES", archives):
                for digest in ("a" * 64, p.recovery.sha256(package)):
                    with self.assertRaises(RuntimeError):
                        p.stage(package, digest)
            self.assertEqual(list(releases.iterdir()), [])
            self.assertEqual(list(archives.iterdir()), [])
            self.assertFalse((root / "outside").exists())


class PromotionTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.previous, self.candidate = root / 'previous', root / 'candidate'
        self.previous.mkdir()
        self.candidate.mkdir()
        self.current = root / 'current'
        self.current.symlink_to(self.previous)
        self.data = root / 'data'
        self.data.mkdir()
        self.database = self.data / p.recovery.DATABASE
        self.execute("CREATE TABLE accounts(id TEXT PRIMARY KEY, value TEXT NOT NULL);"
                     "INSERT INTO accounts VALUES('first','original'),('second','retained');")
        audio = self.data / 'audio'
        audio.mkdir()
        self.recording = audio / ('a' * 24 + '.wav')
        self.recording.write_bytes(b'fixture audio')
        self.recording.with_suffix('.json').write_text(json.dumps({'key': 'a' * 24}))
        (audio / ('b' * 24 + '.mp4')).write_bytes(b'synthetic retained Opus fixture')
        (audio / ('b' * 24 + '.json')).write_text(json.dumps({'key': 'b' * 24, 'format': 'opus'}))
        self.etc = root / 'etc'
        self.etc.mkdir(mode=0o700)
        (self.etc / 'host.json').write_text(json.dumps(HOST))
        (self.etc / 'host.json').chmod(0o644)
        self.old = {**VALUES, 'GEMINI_API_KEY': 'old-private-fixture'}
        self.new = {**VALUES, 'GEMINI_API_KEY': 'new-private-fixture'}
        self.secrets = {'files': secret_files.render(self.new), 'secrets_blob_id': 'b' * 40}
        self.operator = root / 'run/operator.sock'
        self.operator.parent.mkdir()
        self.unit = root / 'finalfm@.service'
        self.unit.write_text('[Service]\n')
        self.unit.chmod(0o644)
        for name in ('finalfm-reconcile.service', 'nginx-reconcile.conf'):
            target = (self.unit.with_name(name) if name.endswith('.service') else self.unit.parent /
                      (('nginx' if name.startswith('nginx') else 'finalfm') + '.service.d/20-rill-reconcile.conf'))
            target.parent.mkdir(exist_ok=True)
            target.write_bytes(Path(__file__).with_name(name).read_bytes())
            target.chmod(0o644)
        for slot, port in p.slot_state.PORTS.items():
            path = self.etc / (slot + '.env')
            path.write_text(f'FINALFM_SLOT_PORT={port}\n')
            path.chmod(0o644)
        self.upstream = root / 'upstream.conf'
        self.upstream.write_text(p.slot_state.upstream_text('blue'))
        self.upstream.chmod(0o644)
        for name, value in {'CURRENT': self.current, 'OPS': root, 'DATA': self.data, 'BACKUPS': root,
                            'DROPIN': root / 'override', 'RUNTIME': self.etc / 'runtime.env',
                            'UPSTREAM': self.upstream, 'OPERATOR': self.operator,
                            'ROOT_UID': os.getuid(), 'UNIT': self.unit}.items():
            self.stack.enter_context(patch.object(p, name, value))
        self.stack.enter_context(patch.object(p, 'verify_release', return_value={}))
        self.stack.enter_context(patch.object(p.pwd, 'getpwnam', return_value=pwd.getpwuid(os.getuid())))
        for name, content in secret_files.render(self.old).items():
            if content is not None:
                p.atomic_private(self.etc / name, content)
        p.initialize_selection()
        self.old_selection = p.selected_link().resolve()
        p.initialize_slots('blue')
        state = p.slot_state.read_state(root)
        p.slot_state.write_state({**state, 'lease_ready': True}, root)
        self.config = self.stack.enter_context(patch.object(p, 'configuration', return_value={'runtime': 'unchanged'}))
        self.stack.enter_context(patch.object(p.recovery, 'maintenance_lock', side_effect=lambda *args, **kwargs: nullcontext()))
        self.stack.enter_context(patch.object(p.recovery, 'check_service_stopped'))
        self.stack.enter_context(patch.object(p.recovery, 'check_writers_exited'))
        self.backup = self.stack.enter_context(patch.object(p.recovery, 'backup_snapshot', wraps=p.recovery.backup_snapshot))
        self.web = self.stack.enter_context(patch.object(p, 'web'))
        # The command model applies reloads immediately. Real asynchronous
        # worker convergence runs through the actual helper in the nginx tests.
        self.stack.enter_context(patch.object(p, 'web_after_reload',
                                 side_effect=lambda release, service: p.web(p.LOCAL_ORIGIN, release, service)))
        self.readiness = self.stack.enter_context(patch.object(p, 'wait_ready', return_value=True))
        self.native_ready = self.stack.enter_context(patch.object(p, 'ready', return_value=True))
        self.drain_wait = self.stack.enter_context(patch.object(p, 'wait_for_drain', side_effect=lambda service: p.stopped(service)))
        self.observation = self.stack.enter_context(patch.object(p, 'observe'))
        self.receipt = self.stack.enter_context(patch.object(p, 'write_receipt', wraps=p.write_receipt))
        self.states = {'finalfm.service': 'inactive', 'finalfm@blue.service': 'active', 'finalfm@green.service': 'inactive'}
        self.enabled = set()
        self.drain = False
        self.run = self.stack.enter_context(patch.object(p, 'run', side_effect=self.command))

    def command(self, *args):
        if args == ('systemctl', 'show', 'nginx.service', '--property=ActiveState', '--value'):
            return 'active'
        if args == ('systemctl', 'show', 'nginx.service', '--property=MainPID', '--value'):
            return '99'
        if args == ('ps', '-eo', 'ppid=,args='):
            return '99 nginx: worker process'
        if args[:2] == ('systemctl', 'show'):
            state = self.states[args[2]]
            pid = 0 if state in ('inactive', 'failed') else 123
            return f'ActiveState={state}\nSubState=running\nMainPID={pid}\nControlPID=0'
        if args[:2] == ('systemctl', 'is-active'):
            return 'active'
        if args == ('systemctl', 'is-enabled', 'finalfm-reconcile.service'):
            return 'enabled'
        if args[:2] == ('systemctl', 'start'):
            self.states[args[-1]] = 'active'
        if args[:2] == ('systemctl', 'stop'):
            self.states[args[-1]] = 'deactivating' if self.drain and '--no-block' in args else 'inactive'
        if args[:2] == ('systemctl', 'enable'):
            self.enabled.add(args[-1])
        if args[:2] == ('systemctl', 'disable'):
            self.enabled.discard(args[-1])
        return ''

    def execute(self, sql):
        with sqlite3.connect(self.database) as db:
            db.executescript(sql)

    def startup(self, sql, fail_https=False):
        applied = False
        def check(origin, release, service=None):
            nonlocal applied
            if origin == 'http://127.0.0.1:8769' and not applied:
                self.execute(sql)
                applied = True
            elif fail_https and release == self.candidate:
                raise RuntimeError('HTTPS check failed')
        self.web.side_effect = check

    def assert_live(self, slot, release):
        self.assertEqual(p.slot_state.live_slot(self.root), slot)
        self.assertEqual(self.upstream.read_text(), p.slot_state.upstream_text(slot))
        self.assertEqual(self.current.resolve(), release)
        self.assertEqual(self.operator.readlink().name, slot + '.sock')

    def assert_no_nginx_stop(self):
        self.assertFalse(any(c.args[:2] == ('systemctl', 'stop') and 'nginx.service' in c.args for c in self.run.call_args_list))

    def test_success_keeps_current_data_and_takes_backup(self):
        receipt = p.promote(self.candidate)
        self.assertEqual(receipt['status'], 'deployed')
        self.assertFalse(receipt['data_restored'])
        self.assert_live('green', self.candidate)
        self.backup.assert_called_once()
        self.assertTrue(self.backup.call_args.kwargs['online'])
        self.assertEqual(p.recovery.database_facts(self.database)['rows'], {'accounts': 2})
        self.assertEqual(self.states['finalfm@blue.service'], 'inactive')
        self.assert_no_nginx_stop()
        self.assertLess(self.run.call_args_list.index(unittest.mock.call('systemctl','reload','nginx.service')),
                        self.run.call_args_list.index(unittest.mock.call('systemctl','stop','--no-block','finalfm@blue.service')))

    def test_route_target_runs_without_boot_enablement_through_reload_and_observation(self):
        actual = self.run.side_effect
        def command(*args):
            if args == ('systemctl', 'reload', 'nginx.service'):
                target = next(slot for slot in p.slot_state.PORTS
                              if self.upstream.read_text() == p.slot_state.upstream_text(slot))
                self.assertEqual(self.states[p.slot_state.unit(target)], 'active')
                self.assertFalse(self.enabled)
            return actual(*args)
        self.run.side_effect = command
        self.observation.side_effect = lambda origin, **kwargs: self.assertFalse(self.enabled)
        p.promote(self.candidate)
        self.assertEqual(self.enabled, set())

    def test_verified_native_initial_selection_can_overlap_without_an_extra_gap(self):
        state = p.slot_state.read_state(self.root)
        p.slot_state.write_state({**state, 'lease_ready': False}, self.root)
        actual = self.run.side_effect
        def command(*args):
            if args == ('systemctl', 'start', 'finalfm@green.service'):
                self.assertEqual(self.states['finalfm@blue.service'], 'active')
            return actual(*args)
        self.run.side_effect = command
        self.assertEqual(p.promote(self.candidate)['status'], 'deployed')
        self.assert_live('green', self.candidate)
        self.assertTrue(p.slot_state.read_state(self.root)['previous']['lease_ready'])

    def test_backup_space_refusal_writes_receipt_and_never_stops_services(self):
        with patch.object(p.shutil, 'disk_usage', return_value=SimpleNamespace(free=0)), self.assertRaisesRegex(RuntimeError, 'Insufficient backup space'):
            p.promote(self.candidate)
        self.assert_live('blue', self.previous)
        self.assertFalse(any(c.args[1] in {'stop','start'} for c in self.run.call_args_list))
        self.assertEqual(self.receipt.call_args.args[1]['status'], 'refused_before_downtime')

    def test_failure_after_start_before_switch_leaves_old_slot_serving(self):
        self.web.side_effect = fail_release(self.candidate, RuntimeError('bad candidate bytes'))
        with self.assertRaisesRegex(RuntimeError, 'bad candidate bytes'):
            p.promote(self.candidate)
        self.assert_live('blue', self.previous)
        self.assertEqual(self.states['finalfm@blue.service'], 'active')
        self.assertEqual(p.slot_state.read_state(self.root)['selection'], str(self.old_selection))
        self.assertNotIn(unittest.mock.call('systemctl','stop','--no-block','finalfm@blue.service'), self.run.call_args_list)
        self.assert_no_nginx_stop()

    def test_observation_failure_switches_back_without_stopping_old_slot(self):
        self.observation.side_effect = RuntimeError('candidate became unready')
        with self.assertRaisesRegex(RuntimeError, 'became unready'):
            p.promote(self.candidate, self.secrets)
        self.assert_live('blue', self.previous)
        self.assertEqual(secret_files.parse_files(p.current_secret_files()), self.old)
        self.assertEqual(self.states['finalfm@blue.service'], 'active')
        self.assertEqual(self.states['finalfm@green.service'], 'inactive')
        self.assertIn(unittest.mock.call('systemctl','reload','nginx.service'), self.run.call_args_list)
        self.assertEqual(self.receipt.call_args.args[1]['status'], 'failed_previous_release_retained')
        self.assert_no_nginx_stop()

    def test_failed_switch_back_keeps_both_slots_alive_and_records_uncertainty(self):
        original = p.activate_selection
        def switch(slot, pair, *args, **kwargs):
            if slot == 'blue':
                raise RuntimeError('rollback reload failed')
            return original(slot, pair, *args, **kwargs)
        def unready(*args, **kwargs):
            def readiness(origin):
                if origin.endswith(':8769'):
                    raise RuntimeError('still unready')
                return True
            self.readiness.side_effect = readiness
            raise RuntimeError('unready')
        self.observation.side_effect = unready
        with patch.object(p, 'activate_selection', side_effect=switch), self.assertRaisesRegex(RuntimeError, 'unready'):
            p.promote(self.candidate)
        self.assertEqual(self.states['finalfm@blue.service'], 'active')
        self.assertEqual(self.states['finalfm@green.service'], 'active')
        self.assertEqual(self.receipt.call_args.args[1]['status'], 'failed_selected_release_retained')
        self.assert_no_nginx_stop()

    def test_second_deploy_is_refused_while_old_slot_drains(self):
        self.drain = True
        p.promote(self.candidate)
        self.assertEqual(self.states['finalfm@blue.service'], 'deactivating')
        self.run.reset_mock()
        with self.assertRaisesRegex(p.PromotionRefused, 'still running or draining'):
            p.promote(self.previous)
        self.assert_live('green', self.candidate)
        self.assertFalse(any(c.args[1] in {'stop','start'} for c in self.run.call_args_list))

    def test_ready_timeout_never_switches_or_stops_previous(self):
        self.readiness.side_effect = p.PromotionRefused('Candidate readiness timed out')
        with self.assertRaisesRegex(p.PromotionRefused, 'readiness timed out'):
            p.promote(self.candidate)
        self.assert_live('blue', self.previous)
        self.assertEqual(self.states['finalfm@blue.service'], 'active')
        self.assert_no_nginx_stop()

    def test_online_promotion_preserves_mixed_format_recordings_in_backup(self):
        audio = self.data / 'audio'
        before = {path.name: path.read_bytes() for path in audio.iterdir()}
        receipt = p.promote(self.candidate)
        snapshot = Path(receipt['snapshot'])
        manifest = json.loads((snapshot / p.recovery.MANIFEST).read_text())
        p.recovery.validate_payload(snapshot, manifest)
        self.assertEqual({path.name: path.read_bytes() for path in (snapshot / 'audio').iterdir()}, before)
        self.assertEqual({path.name: path.read_bytes() for path in audio.iterdir()}, before)
        self.assertEqual(sum(name.startswith('audio/') and name.endswith('.json') for name in manifest['files']), 2)
        self.assertTrue(self.backup.call_args.kwargs['online'])
        self.assert_live('green', self.candidate)
        self.assertEqual(receipt['stopped_seconds'], 0)
        self.assert_no_nginx_stop()

    def test_changed_configuration_is_refused(self):
        self.config.side_effect = [{'runtime':'old'}, {'runtime':'new'}, {'runtime':'changed'}]
        with self.assertRaisesRegex(p.PromotionRefused, 'Host configuration changed'):
            p.promote(self.candidate)
        self.assert_live('blue', self.previous)
        self.assertEqual(self.states['finalfm@blue.service'], 'active')

    def test_interruption_retains_previous_release(self):
        self.web.side_effect = fail_release(self.candidate, InterruptedError('fixture interrupted'))
        with self.assertRaises(InterruptedError):
            p.promote(self.candidate, self.secrets)
        self.assert_live('blue', self.previous)
        self.assertEqual(self.states['finalfm@blue.service'], 'active')
        self.assertEqual(self.receipt.call_args.args[1]['status'], 'failed_previous_release_retained')
        self.assert_no_nginx_stop()

    def test_failed_backup_never_selects_candidate(self):
        self.backup.side_effect = RuntimeError('failed online backup')
        with self.assertRaisesRegex(RuntimeError, 'failed online backup'):
            p.promote(self.candidate)
        self.assert_live('blue', self.previous)
        self.assertFalse(any(c.args[1] in {'stop','start'} for c in self.run.call_args_list))

    def test_additive_startup_changes_are_kept_without_content_comparison(self):
        self.startup("CREATE TABLE additive(id INTEGER); INSERT INTO additive VALUES(1); UPDATE accounts SET value='new writes';")
        self.assertEqual(p.promote(self.candidate)['status'], 'deployed')
        self.assertEqual(p.recovery.database_facts(self.database)['rows']['additive'], 1)
        self.assertFalse(hasattr(p, 'contents'))
        self.assertFalse(hasattr(p, 'rehearse'))
        self.assert_no_nginx_stop()

    def test_previous_slot_stop_failure_does_not_roll_back_verified_release(self):
        actual = self.run.side_effect
        def command(*args):
            if args == ('systemctl','stop','--no-block','finalfm@blue.service'):
                raise subprocess.CalledProcessError(1, args)
            return actual(*args)
        self.run.side_effect = command
        receipt = p.promote(self.candidate)
        self.assertEqual(receipt['status'], 'deployed')
        self.assertIn('reconcile_reason', receipt)
        self.assert_live('green', self.candidate)


class SecretPromotionTests(unittest.TestCase):
    setUp = PromotionTests.setUp
    execute = PromotionTests.execute
    command = PromotionTests.command
    assert_live = PromotionTests.assert_live

    def test_candidate_check_and_final_start_use_the_same_selected_pair(self):
        seen = []
        def check(origin, release, service=None):
            if release != self.candidate:
                return
            slot = 'green'
            pair = (self.root / 'slots' / slot).resolve()
            seen.append(pair)
            self.assertEqual((pair / 'release').resolve(), self.candidate)
            self.assertEqual(secret_files.parse_files({n:p.private_file((pair/'secrets'/n).resolve(), optional=n!='runtime.env') for n in secret_files.FILES}), self.new)
        self.web.side_effect = check
        p.promote(self.candidate, self.secrets)
        self.assertEqual(seen[0], seen[1])
        self.assertEqual(p.previous_link().resolve(), self.old_selection)
        self.assertEqual((self.root/'slots/blue').resolve(), self.old_selection)

    def test_secrets_only_restarts_and_checks_the_current_release(self):
        receipt = p.promote(self.previous, self.secrets, secrets_only=True)
        self.assertEqual(receipt['status'], 'deployed')
        self.assert_live('green', self.previous)
        self.assertEqual(secret_files.parse_files(p.current_secret_files()), self.new)
        self.backup.assert_called_once()

    def test_failed_check_keeps_previous_values_and_no_live_secret_install(self):
        self.web.side_effect = fail_release(self.candidate, RuntimeError('bad candidate'))
        with self.assertRaises(RuntimeError):
            p.promote(self.candidate, self.secrets)
        self.assert_live('blue', self.previous)
        self.assertEqual(secret_files.parse_files(p.current_secret_files()), self.old)

    def test_next_success_keeps_exactly_one_previous_secret_set(self):
        p.promote(self.candidate, self.secrets)
        p.promote(self.previous, {'files':secret_files.render(self.old), 'secrets_blob_id':'c'*40})
        self.assertEqual(len(list(p.selection_roots()[0].iterdir())), 2)
        self.assertEqual(len(list(p.selection_roots()[1].iterdir())), 2)
        self.assert_live('blue', self.previous)

    def test_partial_install_failure_restores_previous_files(self):
        with patch.object(p, 'prepare_selection', side_effect=OSError('cannot stage')), self.assertRaises(OSError):
            p.promote(self.candidate, self.secrets)
        self.assertEqual(secret_files.parse_files(p.current_secret_files()), self.old)
        self.assert_live('blue', self.previous)


class RestorePreviousTests(unittest.TestCase):
    execute = PromotionTests.execute
    command = PromotionTests.command
    assert_live = PromotionTests.assert_live

    def setUp(self):
        PromotionTests.setUp(self)
        p.promote(self.candidate, self.secrets)
        self.web.reset_mock()
        self.run.reset_mock()
        self.backup.reset_mock()

    def test_restore_reselects_previous_pair_and_verifies_nginx_without_restoring_data(self):
        self.execute("UPDATE accounts SET value='post-deploy writes';")
        receipt = p.restore_previous()
        self.assertEqual(receipt['status'], 'previous_restored')
        self.assert_live('blue', self.previous)
        with sqlite3.connect(self.database) as db:
            self.assertEqual(db.execute('SELECT DISTINCT value FROM accounts').fetchall(), [('post-deploy writes',)])
        self.assertFalse(receipt['data_restored'])
        self.backup.assert_called_once()

    def test_failed_restore_keeps_current_slot_serving(self):
        self.web.side_effect = fail_release(self.previous, RuntimeError('bad previous release'))
        with self.assertRaisesRegex(RuntimeError, 'bad previous release'):
            p.restore_previous()
        self.assert_live('green', self.candidate)
        self.assertEqual(self.states['finalfm@green.service'], 'active')

    def test_missing_previous_refuses_before_start_and_records_the_reason(self):
        state = p.slot_state.read_state(self.root)
        p.slot_state.write_state({**state, 'previous': None}, self.root)
        with self.assertRaisesRegex(p.PromotionRefused, 'No previous selection'):
            p.restore_previous()
        self.assert_live('green', self.candidate)
        self.assertFalse(any(c.args[1] in {'start','stop'} for c in self.run.call_args_list))
        self.assertIsNone(p.slot_state.read_state(self.root)['previous'])

    def test_cli_restore_requires_root_and_does_not_consume_secrets(self):
        with patch.object(p.sys, 'argv', ['promote.py','--restore-previous']), patch.object(p,'candidate_secrets') as upload:
            mask = os.umask(0o077)
            try:
                with patch.object(p.os, 'geteuid', return_value=1000), self.assertRaisesRegex(RuntimeError,'as root'):
                    p.main()
                with patch.object(p.os, 'geteuid', return_value=0), patch('builtins.print') as output:
                    p.main()
                self.assertEqual(json.loads(output.call_args.args[0])['status'], 'previous_restored')
                upload.assert_not_called()
            finally:
                os.umask(mask)


class DatabaseOwnershipTests(unittest.TestCase):
    setUp = PromotionTests.setUp
    execute = PromotionTests.execute
    command = PromotionTests.command

    def test_handoff_preserves_every_inode_mode_and_byte(self):
        paths = [self.database]
        for suffix, mode in (("-wal", 0o640), ("-shm", 0o600)):
            path = self.database.with_name(self.database.name + suffix)
            path.write_bytes(b"retained incident evidence " + suffix.encode())
            path.chmod(mode)
            paths.append(path)
        before = {path: (path.stat().st_ino, stat.S_IMODE(path.stat().st_mode), path.read_bytes()) for path in paths}
        owner = self.database.stat()
        actual = os.fchown
        changed = []
        def chown(fd, uid, gid):
            changed.append(Path(os.readlink(f"/proc/self/fd/{fd}")))
            self.assertEqual((uid, gid), (owner.st_uid, owner.st_gid))
            return actual(fd, uid, gid)
        with patch.object(p.os, "fchown", side_effect=chown):
            p.handoff_database_ownership()
        self.assertEqual(set(changed), set(paths))
        self.assertEqual({path: (path.stat().st_ino, stat.S_IMODE(path.stat().st_mode), path.read_bytes()) for path in paths}, before)
        p.recovery.check_writers_exited.assert_called_once_with(self.data)

    def test_handoff_validates_all_files_before_changing_any_ownership(self):
        wal = self.database.with_name(self.database.name + "-wal")
        wal.write_bytes(b"retained WAL fixture")
        shm = self.database.with_name(self.database.name + "-shm")
        for kind in ("symlink", "hardlink", "directory", "fifo"):
            with self.subTest(kind=kind), patch.object(p.os, "fchown") as chown:
                if kind == "symlink":
                    shm.symlink_to(self.database)
                elif kind == "hardlink":
                    os.link(wal, shm)
                elif kind == "directory":
                    shm.mkdir()
                else:
                    os.mkfifo(shm)
                try:
                    with self.assertRaisesRegex(RuntimeError, "regular file|hard-linked"):
                        p.handoff_database_ownership()
                    chown.assert_not_called()
                    self.assertEqual(wal.read_bytes(), b"retained WAL fixture")
                finally:
                    shm.rmdir() if kind == "directory" else shm.unlink()

    def test_handoff_refuses_running_services_and_unmanaged_writers(self):
        for check in ("check_service_stopped", "check_writers_exited"):
            with self.subTest(check=check), patch.object(p.recovery, check, side_effect=RuntimeError("writer still running")), \
                    patch.object(p.os, "fchown") as chown:
                with self.assertRaisesRegex(RuntimeError, "writer still running"):
                    p.handoff_database_ownership()
                chown.assert_not_called()

    def test_manual_handoff_cli_shares_validation_under_both_locks(self):
        with patch.object(p.sys, "argv", ["promote.py", "--handoff-database-ownership"]), \
                patch.object(p.os, "geteuid", return_value=0), patch.object(p, "candidate_secrets") as consume, \
                patch.object(p.fcntl, "flock", wraps=p.fcntl.flock) as lock, patch("builtins.print"):
            p.main()
        self.assertEqual(lock.call_args.args[1], p.fcntl.LOCK_EX | p.fcntl.LOCK_NB)
        p.recovery.maintenance_lock.assert_called_once_with(p.OPS / "maintenance.lock", self.data)
        p.recovery.check_writers_exited.assert_called_once_with(self.data)
        consume.assert_not_called()


class FailureReceiptTests(unittest.TestCase):
    def test_unknown_errors_never_expose_values_but_authored_refusals_keep_the_reason(self):
        for error in (RuntimeError("GEMINI_API_KEY=private-fixture"),
                      subprocess.CalledProcessError(1, ["private-fixture"]),
                      OSError("private-fixture")):
            receipt = p.failure_receipt(error)
            self.assertEqual(receipt["status"], "deployment_failed")
            self.assertNotIn("private-fixture", json.dumps(receipt))
        self.assertEqual(p.failure_receipt(p.PromotionRefused("Candidate rehearsal health timed out"))["reason"],
                         "Candidate rehearsal health timed out")


class SecretFileTests(unittest.TestCase):
    def test_candidate_upload_is_canonical_and_unknown_names_or_wrong_modes_are_refused(self):
        root = Path("/tmp/rill-deploy." + uuid.uuid4().hex[:6])
        root.mkdir(mode=0o700)
        self.addCleanup(lambda: shutil.rmtree(root))
        path = root / "secrets.json"
        payload = {"files": secret_files.render({**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": "fixture-token"}), "secrets_blob_id": "b" * 40}
        path.write_text(json.dumps(payload))
        path.chmod(0o600)
        with patch.object(p, "provider_preflight", return_value={"provider_names": [], "selected_providers": []}), \
                patch.object(p, "host_configuration", return_value=HOST):
            self.assertEqual(p.candidate_secrets(path), payload)
            self.assertFalse(path.exists())
            path.write_text(json.dumps(payload))
            path.chmod(0o644)
            with self.assertRaisesRegex(RuntimeError, "Invalid secrets upload"):
                p.candidate_secrets(path)
            path.write_text(json.dumps({**payload, "files": secret_files.render({**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": "fixture-token", "GEMINI_AP_KEY": "fake"})}))
            path.chmod(0o600)
            with self.assertRaisesRegex(secret_files.SecretError, "Unknown secret names"):
                p.candidate_secrets(path)
            path.write_text(json.dumps({**payload, "files": {**payload["files"], "runtime.env": "GEMINI_API_KEY=fixture\n"}}))
            path.chmod(0o600)
            with self.assertRaisesRegex(secret_files.SecretError, "Missing required secret names"):
                p.candidate_secrets(path)
            path.write_text(json.dumps({**payload, "files": {**payload["files"], "runtime.env": payload["files"]["runtime.env"] + "# extra\n"}}))
            path.chmod(0o600)
            with self.assertRaisesRegex(RuntimeError, "canonical"):
                p.candidate_secrets(path)

    def test_atomic_replacement_keeps_the_old_inode_complete_and_private(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "runtime.env"
            path.write_text("old fixture")
            path.chmod(0o600)
            with path.open() as previous:
                inode = path.stat().st_ino
                p.atomic_private(path, "new fixture")
                self.assertEqual(previous.read(), "old fixture")
                self.assertNotEqual(path.stat().st_ino, inode)
            self.assertEqual(path.read_text(), "new fixture")
            self.assertEqual(path.stat().st_mode & 0o777, 0o600)
            self.assertEqual(list(path.parent.iterdir()), [path])

    def test_check_worker_replaces_old_environment_files_before_new_values_and_worker_override(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            runtime, dropin = root / "candidate/runtime.env", root / "dropins/override"
            runtime.parent.mkdir()
            runtime_text = "GEMINI_API_KEY=new-fixture\nFINALFM_REFRESH_INTERVAL=2m\nFINALFM_TEMPORAL_ENABLED=true\n"
            runtime.write_text(runtime_text)
            with patch.object(p, "OPS", root), patch.object(p, "DROPIN", dropin), patch.object(p, "run"):
                p.check_mode(True, runtime)
                lines = dropin.read_text().splitlines()
                self.assertEqual(lines[1], "EnvironmentFile=")
                self.assertEqual(lines[2], "EnvironmentFile=" + str(runtime))
                self.assertEqual(lines[3], "EnvironmentFile=" + str(root / "local-deploy.env"))
                self.assertEqual((root / "local-deploy.env").read_text(),
                                 "FINALFM_REFRESH_INTERVAL=0\nFINALFM_TEMPORAL_ENABLED=false\n")
                self.assertEqual((root / "local-deploy.env").stat().st_mode & 0o777, 0o600)
                for setting in p.CHECK_NETWORK_PROPERTIES:
                    self.assertIn(setting, lines)
                self.assertIn("ExecStartPre=" + p.CHECK_NETWORK_PROBE, lines)
                p.check_mode(False)
                self.assertFalse(dropin.exists())
                self.assertFalse((root / "local-deploy.env").exists())
                self.assertEqual(runtime.read_text(), runtime_text)

    def test_name_report_compares_values_with_one_private_per_install_hmac_key(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            old = {**VALUES, "OPENAI_API_KEY": "removed-fixture"}
            new = {**VALUES, "GEMINI_API_KEY": "changed-fixture", "ANTHROPIC_API_KEY": "added-fixture"}
            with patch.object(p, "RUNTIME", root / "runtime.env"), patch.object(p, "OPS", root), \
                    patch.object(p, "ROOT_UID", os.getuid()):
                for name, content in secret_files.render(old).items():
                    if content is not None:
                        p.atomic_private(root / name, content)
                changes = p.secret_changes(secret_files.render(new))
                key = p.private_file(root / "secrets-hmac.key")
                self.assertEqual(changes, {"added": ["ANTHROPIC_API_KEY"], "removed": ["OPENAI_API_KEY"], "changed": ["GEMINI_API_KEY"]})
                self.assertEqual(len(key), 64)
                self.assertNotIn(key, json.dumps(changes))
                self.assertEqual(p.secret_changes(secret_files.render(old)), {"added": [], "removed": [], "changed": []})
                self.assertEqual(p.private_file(root / "secrets-hmac.key"), key)
                with patch.object(p.hmac, "new", wraps=p.hmac.new) as fingerprints:
                    p.secret_changes(secret_files.render(new))
                self.assertTrue(fingerprints.called)
                self.assertTrue(all(call.args[0] == bytes.fromhex(key) for call in fingerprints.call_args_list))

    def test_registry_is_read_only_and_never_selects_ciphertext(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            with sqlite3.connect(root / p.recovery.DATABASE) as db:
                db.execute("CREATE TABLE provider_entries(id TEXT, removed INTEGER, ciphertext BLOB)")
                db.executemany("INSERT INTO provider_entries VALUES(?,?,?)", [
                    ("3p-provider", 0, b"must-not-open"), ("removed-entry", 1, b"must-not-open"), ("openai", 0, b"must-not-open")])
            actual = sqlite3.connect
            queries = []
            def connect(*args, **kwargs):
                self.assertIn("?mode=ro", args[0])
                connection = actual(*args, **kwargs)
                connection.set_trace_callback(queries.append)
                return connection
            with patch.object(p, "DATA", root), patch.object(p.sqlite3, "connect", side_effect=connect):
                self.assertEqual(p.provider_names(), ["FINALFM_PROVIDER_KEY_3P_PROVIDER"])
            self.assertFalse(any("ciphertext" in query for query in queries))
