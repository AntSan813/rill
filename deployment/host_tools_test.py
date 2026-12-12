"""Host-tool installation uses temporary files and fake pinned transports."""

from contextlib import redirect_stderr, redirect_stdout
import ast
import io
import fcntl
import json
import os
from pathlib import Path
import stat
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch
import zipfile

import bootstrap_host
import deploy
import host_tools as tools
import secret_files


def completed(stdout='', status=0):
    return subprocess.CompletedProcess([], status, stdout, '')


class HostToolPlanTests(unittest.TestCase):
    def setUp(self):
        self.sources = {name: ('# fixture ' + name).encode() for name in tools.TOOL_FILES}

    def matching(self):
        return {name: {'sha256': digest, 'metadata_matches': True}
                for name, digest in tools.source_hashes(self.sources).items()}

    def test_bootstrap_and_deploy_share_the_full_mapping_including_renamed_tools(self):
        self.assertIs(bootstrap_host.TOOL_FILES, tools.TOOL_FILES)
        self.assertIs(deploy.HOST_TOOLS, tools.HOST_TOOLS)
        self.assertEqual(tools.TOOL_FILES['db_query.py'], 'db-query.py')
        self.assertEqual(tools.TOOL_FILES['export_editorial.py'], 'export-editorial.py')
        for name in ('s3_backup.py', 'health_check.py', 'operator_db.py', 'host_tools.py', 'move_host_remote.py'):
            self.assertIn(name, tools.TOOL_FILES)
        self.assertTrue(set(tools.TOOL_FILES).issubset(bootstrap_host.SOURCE_FILES))

    def test_pure_plan_detects_missing_changed_and_wrong_metadata(self):
        self.assertEqual(tools.plan(self.sources, self.matching()), [])
        for name in tools.TOOL_FILES.values():
            for state in (None, {'sha256': '0' * 64, 'metadata_matches': True},
                          {'sha256': tools.source_hashes(self.sources)[name], 'metadata_matches': False}):
                with self.subTest(name=name, state=state):
                    installed = self.matching()
                    if state is None:
                        del installed[name]
                    else:
                        installed[name] = state
                    self.assertEqual(tools.plan(self.sources, installed), [name])

    def test_source_set_cannot_add_or_omit_a_file(self):
        for sources in ({**self.sources, 'unreviewed.py': b'ignored'},
                        {name: content for name, content in self.sources.items() if name != 'promote.py'}):
            with self.subTest(count=len(sources)), self.assertRaisesRegex(tools.ToolError, 'allowlist'):
                tools.plan(sources, {})

    def test_source_reader_refuses_missing_and_linked_files(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            for name, content in self.sources.items():
                (root / name).write_bytes(content)
            self.assertEqual(tools.read_sources(root), self.sources)
            for linked in (False, True):
                (root / 'promote.py').unlink(missing_ok=True)
                if linked:
                    (root / 'promote.py').symlink_to(root / 'recovery.py')
                with self.subTest(linked=linked), self.assertRaisesRegex(tools.ToolError, 'real host tool'):
                    tools.read_sources(root)


class HostToolInstallTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.sources = {name: ('# fixture ' + name).encode() for name in tools.TOOL_FILES}

    def execute(self, check=False):
        # Real files and atomic replaces, without changing fixture ownership.
        with patch.object(tools.os, 'fchown'):
            return tools.execute(self.sources, self.root, check)

    def test_real_tools_install_local_imports_before_their_dependents(self):
        sources = tools.read_sources(Path(__file__).parent)
        order = tools.plan(sources, {})
        local = {Path(source).stem: installed for source, installed in tools.TOOL_FILES.items()}
        for source, installed in tools.TOOL_FILES.items():
            for node in ast.walk(ast.parse(sources[source])):
                imports = ([item.name for item in node.names] if isinstance(node, ast.Import)
                           else [node.module] if isinstance(node, ast.ImportFrom) and node.module else [])
                for name in imports:
                    if name.split('.')[0] in local:
                        with self.subTest(tool=source, dependency=name):
                            self.assertLess(order.index(local[name.split('.')[0]]), order.index(installed))

    def test_interruption_after_each_file_keeps_installed_tools_importable(self):
        sources = tools.read_sources(Path(__file__).parent)
        legacy = {installed: sources[source] for source, installed in tools.TOOL_FILES.items()}
        program = '''import importlib.util, pathlib, sys
sys.path.insert(0, str(pathlib.Path.cwd()))
for path in sorted(pathlib.Path.cwd().glob('*.py')):
    name = path.stem.replace('-', '_')
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
'''
        def assert_importable(installed):
            result = subprocess.run([os.sys.executable, '-I', '-B', '-c', program], cwd=installed,
                                    capture_output=True, text=True, timeout=30)
            self.assertEqual(result.returncode, 0, result.stderr)
        for boundary in tools.TOOL_FILES.values():
            with self.subTest(interrupted_after=boundary), tempfile.TemporaryDirectory() as temporary:
                installed = Path(temporary)
                for name, content in legacy.items():
                    (installed / name).write_bytes(content)
                assert_importable(installed)
                write = tools.atomic_write
                def interrupted(path, content):
                    write(path, content)
                    if path.name == boundary:
                        raise InterruptedError('fixture interruption after ' + boundary)
                with patch.object(tools.os, 'fchown'), patch.object(tools, 'atomic_write', side_effect=interrupted), \
                        self.assertRaises(InterruptedError):
                    tools.install(sources, installed, tools.plan(sources, {}))
                assert_importable(installed)
                with patch.object(tools.os, 'fchown'):
                    tools.install(sources, installed, tools.plan(sources, {}))
                assert_importable(installed)

    def test_install_preserves_previous_bytes_and_sets_mode_before_atomic_replace(self):
        old = self.root / 'promote.py'
        old.write_bytes(b'# previous promoter')
        old.chmod(0o600)
        real_replace = os.replace
        observed = []

        def replace(source, target):
            source = Path(source)
            observed.append((Path(target).name, source.read_bytes(), stat.S_IMODE(source.stat().st_mode)))
            real_replace(source, target)

        with patch.object(tools.os, 'fchown') as owner, patch.object(tools.os, 'replace', side_effect=replace):
            tools.execute(self.sources, self.root)
        self.assertEqual((self.root / 'promote.py.previous').read_bytes(), b'# previous promoter')
        self.assertEqual((self.root / 'promote.py').read_bytes(), self.sources['promote.py'])
        self.assertEqual(observed[0], ('promote.py.previous', b'# previous promoter', 0o755))
        self.assertEqual(observed[1], ('promote.py', self.sources['promote.py'], 0o755))
        self.assertEqual(owner.call_count, len(tools.TOOL_FILES) + 1)
        self.assertTrue(all(call.args[1:] == (0, 0) for call in owner.call_args_list))
        self.assertEqual({path.name for path in self.root.iterdir()}, set(tools.TOOL_FILES.values()) | {'promote.py.previous'})

    def test_interruption_between_previous_and_current_keeps_old_current(self):
        target = self.root / 'promote.py'
        target.write_bytes(b'old')
        real_replace = os.replace

        def replace(source, destination):
            if Path(destination).name == 'promote.py':
                raise OSError('interrupted')
            real_replace(source, destination)

        with patch.object(tools.os, 'fchown'), patch.object(tools.os, 'replace', side_effect=replace), \
                self.assertRaisesRegex(OSError, 'interrupted'):
            tools.execute(self.sources, self.root)
        self.assertEqual(target.read_bytes(), b'old')
        self.assertEqual((self.root / 'promote.py.previous').read_bytes(), b'old')
        self.assertFalse(any(path.name.startswith('.') for path in self.root.iterdir()))

    def test_check_is_read_only_and_missing_or_changed_files_fail_parity(self):
        with patch.object(tools, 'install') as install:
            receipt = tools.execute(self.sources, self.root, check=True)
        install.assert_not_called()
        self.assertEqual(receipt['status'], 'mismatch')
        self.assertEqual(list(self.root.iterdir()), [])
        self.assertTrue(all(entry['installed_sha256'] is None for entry in receipt['files'].values()))

    def test_successful_install_check_and_repeat_preserve_previous_snapshot(self):
        original_observe = tools.observe

        def observe(directory):
            result = original_observe(directory)
            # Fixture ownership stands in for root; fchown arguments are
            # independently asserted in the atomic replacement test.
            for name, entry in result.items():
                path = directory / name
                entry['metadata_matches'] = path.exists() and stat.S_IMODE(path.stat().st_mode) == 0o755
            return result

        (self.root / 'promote.py').write_bytes(b'previous')
        with patch.object(tools, 'observe', side_effect=observe), patch.object(tools.os, 'fchown'):
            first = tools.execute(self.sources, self.root)
            checked = tools.execute(self.sources, self.root, check=True)
            repeated = tools.execute(self.sources, self.root)
        self.assertEqual(first['status'], 'installed')
        self.assertEqual(checked['status'], 'checked')
        self.assertEqual(repeated['changed'], [])
        self.assertEqual((self.root / 'promote.py.previous').read_bytes(), b'previous')
        for name, entry in first['files'].items():
            self.assertEqual(entry['local_sha256'], entry['installed_sha256'])
            self.assertTrue(entry['metadata_matches'])

    def test_installed_symlink_is_refused_without_touching_its_target(self):
        outside = self.root / 'other-file'
        outside.write_bytes(b'keep')
        (self.root / 'promote.py').symlink_to(outside)
        with self.assertRaisesRegex(tools.ToolError, 'real file'):
            self.execute()
        self.assertEqual(outside.read_bytes(), b'keep')

    def test_installer_is_root_only_before_source_reads_or_locks(self):
        with patch.object(tools.os, 'geteuid', return_value=1000), patch.object(tools, 'read_sources') as read, \
                patch.object(tools, 'installer_lock') as lock:
            with self.assertRaisesRegex(tools.ToolError, 'requires root'):
                tools.main(['--source-dir', str(self.root)])
        read.assert_not_called()
        lock.assert_not_called()

    def test_installer_lock_creates_private_file_and_refuses_another_installer(self):
        lock = self.root / 'host-tools.lock'
        with tools.installer_lock(lock), self.assertRaisesRegex(tools.ToolError, 'host-tool installation'):
            self.assertEqual(stat.S_IMODE(lock.stat().st_mode), 0o600)
            with tools.installer_lock(lock):
                self.fail('second lock acquired')

    def test_shared_app_maintenance_lock_does_not_prevent_tool_installation(self):
        data_lock = self.root / 'maintenance.lock'
        data_lock.touch()
        with data_lock.open('rb') as app:
            fcntl.flock(app, fcntl.LOCK_SH | fcntl.LOCK_NB)
            with tools.installer_lock(self.root / 'host-tools.lock'):
                self.execute()
            self.assertEqual((self.root / 'promote.py').read_bytes(), self.sources['promote.py'])
            # The running app still owns its shared lock after tool replacement.
            with data_lock.open('rb') as exclusive:
                with self.assertRaises(BlockingIOError):
                    fcntl.flock(exclusive, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_installer_lock_refuses_a_symlink(self):
        outside = self.root / 'keep'
        outside.write_bytes(b'keep')
        lock = self.root / 'host-tools.lock'
        lock.symlink_to(outside)
        with self.assertRaises(OSError):
            with tools.installer_lock(lock):
                self.fail('linked lock acquired')
        self.assertEqual(outside.read_bytes(), b'keep')


class HostToolTransportTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.key = self.root / 'identity'
        self.key.touch()
        self.sources = {name: ('# fixture ' + name).encode() for name in tools.TOOL_FILES}
        self.expected = {'/srv/finalfm/ops/' + name: digest for name, digest in tools.source_hashes(self.sources).items()}

    def receipt(self, check=False):
        return {'status': 'checked' if check else 'installed', 'changed': [],
                'files': {Path(path).name: {'local_sha256': digest, 'installed_sha256': digest,
                                           'metadata_matches': True} for path, digest in self.expected.items()}}

    def test_archive_stages_exactly_bootstrap_tool_sources(self):
        source = self.root / 'source'
        source.mkdir()
        for name, content in self.sources.items():
            (source / name).write_bytes(content)
        (source / 'secrets-not-allowed').write_text('fake-private-value')
        archive = self.root / 'host-tools.tar.gz'
        deploy.host_tools_archive(archive, source)
        with tarfile.open(archive) as package:
            self.assertEqual(package.getnames(), list(tools.TOOL_FILES))
            self.assertNotIn('fake-private-value', repr([package.extractfile(name).read() for name in package.getnames()]))

    def test_install_and_check_use_pinned_transport_staging_cleanup_and_full_hash_report(self):
        for check in (False, True):
            with self.subTest(check=check), patch.object(deploy, 'expected_tool_hashes', return_value=self.expected), \
                    patch.object(deploy, 'host_tools_archive'), \
                    patch.object(deploy, 'command', return_value='/home/ubuntu/rill-host-tools.abc123'), \
                    patch.object(deploy.subprocess, 'run', side_effect=[completed(), completed(json.dumps(self.receipt(check))), completed()]) as run, \
                    redirect_stdout(io.StringIO()) as output:
                self.assertEqual(deploy.install_host_tools(self.key, self.key, 'ubuntu', '192.0.2.10', check), 0)
            calls = [call.args[0] for call in run.call_args_list]
            self.assertEqual([call[0] for call in calls], ['scp', 'ssh', 'ssh'])
            self.assertTrue(all('StrictHostKeyChecking=yes' in call for call in calls))
            self.assertIn('sudo -n python3 -B /home/ubuntu/rill-host-tools.abc123/host_tools.py', calls[1][-1])
            self.assertEqual('--check' in calls[1][-1], check)
            self.assertIn("trap 'rm -rf -- /home/ubuntu/rill-host-tools.abc123 || exit 74' EXIT", calls[1][-1])
            self.assertEqual(calls[2][-1], 'rm -rf -- /home/ubuntu/rill-host-tools.abc123')
            self.assertEqual(output.getvalue().count('local SHA-256'), len(tools.TOOL_FILES))
            self.assertEqual(output.getvalue().count('installed SHA-256'), len(tools.TOOL_FILES))
            self.assertTrue(all(0 < call.kwargs['timeout'] <= 120 for call in run.call_args_list))

    def test_each_bad_missing_or_wrong_local_hash_is_rejected(self):
        for name in tools.TOOL_FILES.values():
            for field in ('installed_sha256', 'local_sha256', 'metadata_matches', 'missing'):
                receipt = self.receipt()
                if field == 'missing':
                    del receipt['files'][name]
                else:
                    receipt['files'][name][field] = False if field == 'metadata_matches' else '0' * 64
                with self.subTest(name=name, field=field), redirect_stdout(io.StringIO()), \
                        self.assertRaises(secret_files.SecretError):
                    deploy.validate_tool_receipt(receipt, self.expected, False)

    def test_deployment_hash_check_covers_every_installed_path(self):
        raw = '\n'.join(digest + '  ' + name for name, digest in self.expected.items())
        with patch.object(deploy, 'expected_tool_hashes', return_value=self.expected), \
                patch.object(deploy.subprocess, 'run', return_value=completed(raw)) as run:
            deploy.verify_remote_tools(self.key, self.key, 'ubuntu', '192.0.2.10')
        for path in self.expected:
            self.assertIn(path, run.call_args.args[0][-1])
        for missing in self.expected:
            raw = '\n'.join(digest + '  ' + name for name, digest in self.expected.items() if name != missing)
            with self.subTest(missing=missing), patch.object(deploy, 'expected_tool_hashes', return_value=self.expected), \
                    patch.object(deploy.subprocess, 'run', return_value=completed(raw)), \
                    self.assertRaisesRegex(secret_files.SecretError, 'Installed deployment tools differ'):
                deploy.verify_remote_tools(self.key, self.key, 'ubuntu', '192.0.2.10')

    def test_upload_failure_cleans_staging_without_installing(self):
        with patch.object(deploy, 'expected_tool_hashes', return_value=self.expected), patch.object(deploy, 'host_tools_archive'), \
                patch.object(deploy, 'command', return_value='/home/ubuntu/rill-host-tools.abc123'), \
                patch.object(deploy.subprocess, 'run', side_effect=[subprocess.CalledProcessError(1, 'scp'), completed()]) as run:
            with self.assertRaises(subprocess.CalledProcessError):
                deploy.install_host_tools(self.key, self.key, 'ubuntu', '192.0.2.10')
        self.assertEqual(len(run.call_args_list), 2)
        self.assertNotIn('sudo', run.call_args_list[1].args[0][-1])

    def test_cli_install_skips_secrets_git_and_bootstrap_for_tunnel_hosts(self):
        for host, address in (('ec2', '198.51.100.20'), ('home', '192.0.2.10')):
            with self.subTest(host=host), \
                    patch.object(deploy, 'selected_target', return_value={'name': host, 'address': address, 'ingress': 'cloudflare-tunnel'}), \
                    patch.object(deploy, 'configured_identity', return_value=(self.key, self.key, 'ubuntu', address)), \
                    patch.object(deploy, 'install_host_tools', return_value=0) as install, \
                    patch.object(deploy, 'encrypted_secrets') as secrets, patch.object(deploy, 'command') as command, \
                    patch.object(deploy, 'bootstrap') as bootstrap, redirect_stdout(io.StringIO()):
                self.assertEqual(deploy.main(['--host', host, '--install-host-tools', '--check']), 0)
            self.assertEqual(install.call_args.args, (self.key, self.key, 'ubuntu', address, True))
            for function in (secrets, command, bootstrap):
                function.assert_not_called()

    def test_invalid_install_mode_combinations_never_access_identity_or_secrets(self):
        with patch.object(deploy, 'configured_identity') as identity, patch.object(deploy, 'encrypted_secrets') as secrets, \
                redirect_stderr(io.StringIO()):
            for extra in (['--bootstrap-host'], ['--secrets-only'], ['release.tar.gz']):
                with self.subTest(extra=extra), self.assertRaises(SystemExit) as caught:
                    deploy.main(['--install-host-tools', *extra])
                self.assertEqual(caught.exception.code, 2)
        identity.assert_not_called()
        secrets.assert_not_called()


class FirstInstallTransportTests(unittest.TestCase):
    def test_first_install_uses_only_existing_secret_stdin_transport(self):
        values = {'GEMINI_API_KEY': 'fake-private-token', 'FINALFM_PUBLIC_ORIGIN': 'https://rill.example',
                  'FINALFM_ALLOWED_ORIGINS': 'https://rill.example', 'FINALFM_TEXT_PROVIDER': 'preview',
                  'FINALFM_SPEECH_PROVIDER': 'none', 'FINALFM_REFRESH_INTERVAL': '0'}
        registry = {'provider_names': [], 'selected_providers': []}
        with tempfile.TemporaryDirectory() as temporary:
            key = Path(temporary) / 'identity'
            key.touch()
            receipt = {'status': 'first_installed', 'secrets_changes': {}}
            with patch.object(deploy, 'command', return_value='/tmp/rill-deploy.abc123'), \
                    patch.object(deploy.subprocess, 'run', side_effect=[completed(), completed(json.dumps(receipt)), completed()]) as run, \
                    redirect_stdout(io.StringIO()) as output, redirect_stderr(io.StringIO()) as error:
                deploy.upload(key, 'a' * 64, key, key, 'ubuntu', values, 'b' * 40, '192.0.2.10',
                              first_install=True, provider_preflight=registry)
            calls = run.call_args_list
            self.assertIn('--first-install /tmp/rill-deploy.abc123/release.tar.gz', calls[1].args[0][-1])
            self.assertIn('fake-private-token', calls[1].kwargs['input'])
            self.assertEqual(json.loads(calls[1].kwargs['input'])['provider_preflight'], registry)
            self.assertNotIn('fake-private-token', repr([call.args for call in calls]) + output.getvalue() + error.getvalue())

    def test_first_install_without_archive_refuses_before_transport(self):
        with patch.object(deploy, 'ssh_connection') as connection, self.assertRaisesRegex(secret_files.SecretError, 'requires a release'):
            deploy.upload(None, None, Path('unused'), Path('unused'), 'ubuntu', {}, 'b' * 40, first_install=True)
        connection.assert_not_called()

    def test_first_install_without_source_provider_registry_refuses_before_transport(self):
        with patch.object(deploy, 'ssh_connection') as connection, self.assertRaisesRegex(secret_files.SecretError, 'source provider registry'):
            deploy.upload(Path('archive'), 'a' * 64, Path('key'), Path('hosts'), 'ubuntu', {}, 'b' * 40, first_install=True)
        connection.assert_not_called()


class RestoreSecretsTransportTests(unittest.TestCase):
    def test_stopped_target_selection_uses_the_same_secret_stdin_and_cleanup(self):
        values = {'GEMINI_API_KEY': 'fake-private-move-token'}
        move_run = 'c' * 32
        with tempfile.TemporaryDirectory() as temporary:
            key = Path(temporary) / 'identity'
            key.touch()
            receipt = {'status': 'restore_secrets_selected', 'secrets_changes': {}}
            with patch.object(deploy, 'command', return_value='/tmp/rill-deploy.abc123'), \
                    patch.object(deploy.subprocess, 'run', side_effect=[completed(json.dumps(receipt)), completed()]) as run, \
                    redirect_stdout(io.StringIO()) as output, redirect_stderr(io.StringIO()) as error:
                self.assertEqual(deploy.upload(None, None, key, key, 'ubuntu', values, 'b' * 40,
                                               '192.0.2.10', move_run=move_run), receipt)
            self.assertEqual(len(run.call_args_list), 2)
            call, cleanup = run.call_args_list
            remote = call.args[0][-1]
            self.assertIn('sudo -n /srv/finalfm/ops/move_host_remote.py --select-secrets ' + move_run, remote)
            self.assertNotIn('promote.py', remote)
            self.assertIn('cat > /tmp/rill-deploy.abc123/secrets.json', remote)
            self.assertIn("trap 'rm -rf -- /tmp/rill-deploy.abc123 || exit 74' EXIT", remote)
            envelope = json.loads(call.kwargs['input'])
            self.assertEqual(set(envelope), {'files', 'secrets_blob_id'})
            self.assertIn('fake-private-move-token', call.kwargs['input'])
            self.assertNotIn('fake-private-move-token', repr([item.args for item in run.call_args_list]) + output.getvalue() + error.getvalue())
            self.assertEqual(cleanup.args[0][-1], 'rm -rf -- /tmp/rill-deploy.abc123')

    def test_invalid_restore_selection_modes_refuse_before_transport(self):
        cases = [(None, None, False, ''), (None, None, False, 'a' * 31),
                 (None, None, False, 'a' * 32 + ';id'), (None, None, False, True),
                 (None, None, True, 'a' * 32), (Path('archive'), 'b' * 64, False, 'a' * 32),
                 (None, 'b' * 64, False, 'a' * 32)]
        with patch.object(deploy, 'ssh_connection') as connection:
            for archive, digest, first_install, move_run in cases:
                with self.subTest(case=(archive, digest, first_install, move_run)), \
                        self.assertRaisesRegex(secret_files.SecretError, 'Restore secrets require'):
                    deploy.upload(archive, digest, Path('key'), Path('hosts'), 'ubuntu', {}, 'b' * 40,
                                  first_install=first_install, move_run=move_run)
        connection.assert_not_called()

    def test_restore_selection_does_not_accept_a_live_promotion_receipt(self):
        with tempfile.TemporaryDirectory() as temporary:
            key = Path(temporary) / 'identity'
            key.touch()
            with patch.object(deploy, 'command', return_value='/tmp/rill-deploy.abc123'), \
                    patch.object(deploy.subprocess, 'run', side_effect=[completed('{"status":"deployed"}'), completed()]), \
                    self.assertRaisesRegex(secret_files.SecretError, 'Invalid deployment receipt'):
                deploy.upload(None, None, key, key, 'ubuntu', {}, 'b' * 40, '192.0.2.10', move_run='a' * 32)


if __name__ == '__main__':
    unittest.main()
