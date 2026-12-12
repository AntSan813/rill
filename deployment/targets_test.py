"""Named target and bootstrap transport checks; every remote operation is mocked."""

from contextlib import redirect_stderr, redirect_stdout
import io
import json
import os
from pathlib import Path
import shlex
import subprocess
import sys
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import deploy
import import_server_secrets as importer
import rill_operator


HOME = {"address": "192.0.2.10", "user": "ubuntu", "key": "rill-deploy-ed25519", "ingress": "cloudflare-tunnel"}
EC2 = {"address": "198.51.100.20", "user": "ubuntu", "key": "ec2-prod-ed25519", "ingress": "cloudflare-tunnel"}


def completed(stdout="", returncode=0, stderr=""):
    return subprocess.CompletedProcess([], returncode, stdout, stderr)


class NamedTargetTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.configuration = self.root / "hosts.json"
        self.configuration.write_text(json.dumps({"default": "home", "hosts": {"ec2": EC2, "home": HOME}}))
        hosts_patch = patch.object(deploy, "HOSTS_PATH", self.configuration)
        hosts_patch.start()
        self.addCleanup(hosts_patch.stop)

    def target(self, host=None, environment=None):
        return deploy.selected_target(host, {} if environment is None else environment, self.configuration)

    def test_home_is_default_and_host_flag_precedes_environment(self):
        self.assertEqual(self.target(), {**HOME, "name": "home"})
        self.assertEqual(self.target(environment={"RILL_DEPLOY_HOST": "ec2"}), {**EC2, "name": "ec2"})
        self.assertEqual(self.target("home", {"RILL_DEPLOY_HOST": "ec2"})["name"], "home")
        self.assertEqual(self.target("home")["address"], "192.0.2.10")

    def test_retired_host_is_unknown_in_repository_configuration(self):
        name = "light" + "sail"
        with self.assertRaisesRegex(RuntimeError, "Unknown deployment host: " + name):
            deploy.selected_target(name, {})
        self.assertEqual(deploy.selected_target(environment={}), {**HOME, "name": "home"})

    def test_retired_and_unknown_ingresses_are_refused(self):
        for ingress in ("nginx" + "-tls", "unreviewed", ""):
            self.configuration.write_text(json.dumps({"default": "home", "hosts": {"home": {**HOME, "ingress": ingress}}}))
            with self.subTest(ingress=ingress), self.assertRaisesRegex(RuntimeError, "only cloudflare-tunnel is supported"):
                self.target()

    def test_unknown_and_unsafe_target_names_fail(self):
        for name in ("missing", "", "home;id", "../home", "-oProxyCommand=fixture"):
            with self.subTest(name=name), self.assertRaisesRegex(RuntimeError, "deployment host"):
                self.target(name)

    def test_invalid_target_fields_fail_instead_of_becoming_transport_arguments(self):
        for field, value in (("address", "-oProxyCommand=fixture"), ("address", "192.0.2.10;id"),
                             ("user", "ubuntu;id"), ("key", "../other-key")):
            self.configuration.write_text(json.dumps({"default": "home", "hosts": {"home": {**HOME, field: value}}}))
            with self.subTest(field=field, value=value), self.assertRaisesRegex(RuntimeError, "Invalid deployment target"):
                self.target()

    def test_process_environment_selects_target(self):
        with patch.dict(os.environ, {"RILL_DEPLOY_HOST": "home"}, clear=True):
            self.assertEqual(deploy.selected_target()["name"], "home")

    def test_home_identity_uses_named_key_and_shared_known_hosts(self):
        with patch.object(deploy.Path, "home", return_value=self.root):
            key, hosts, user, address = deploy.configured_identity(self.root, {}, host="home")
        self.assertEqual(key, self.root / ".config/finalfm-deploy/ssh/rill-deploy-ed25519")
        self.assertEqual(hosts, self.root / ".config/finalfm-deploy/ssh/known_hosts")
        self.assertEqual((user, address), ("ubuntu", "192.0.2.10"))

    def test_existing_overrides_preserve_precedence_for_named_target(self):
        environment = {"RILL_DEPLOY_HOST": "home", "RILL_DEPLOY_KEY_PATH": "/fixture/key",
                       "RILL_DEPLOY_KNOWN_HOSTS_PATH": "/fixture/hosts", "RILL_DEPLOY_USER": "operator-fixture",
                       "RILL_DEPLOY_ADDRESS": "host.fixture.invalid"}
        self.assertEqual(deploy.configured_identity(self.root, environment),
                         (Path("/fixture/key"), Path("/fixture/hosts"), "operator-fixture", "host.fixture.invalid"))
        environment.update({"RILL_DEPLOY_KEY": "FICTIONAL KEY\n\n", "RILL_DEPLOY_KNOWN_HOSTS": "FICTIONAL HOST\n"})
        key, hosts, user, address = deploy.configured_identity(self.root, environment)
        self.assertEqual((user, address), ("operator-fixture", "host.fixture.invalid"))
        self.assertEqual((key.read_text(), hosts.read_text()), ("FICTIONAL KEY\n", "FICTIONAL HOST\n"))
        self.assertEqual((key.stat().st_mode & 0o777, hosts.stat().st_mode & 0o777), (0o600, 0o600))

    def test_explicit_address_reaches_operator_api_sql_and_secret_export(self):
        key = self.root / "key"
        key.touch()
        api = rill_operator.request_command("GET", "/v1/admin/pipeline", key, key, "ubuntu", HOME["address"])
        sql = rill_operator.sql_command(key, key, "ubuntu", HOME["address"])
        for command in (api, sql):
            self.assertIn("ubuntu@192.0.2.10", command)
            self.assertIn("StrictHostKeyChecking=yes", command)
        with patch.object(importer.subprocess, "run", return_value=completed("{}")) as run:
            self.assertEqual(importer.export_server(key, key, "ubuntu", HOME["address"]), {})
        self.assertIn("ubuntu@192.0.2.10", run.call_args.args[0])

    def test_operator_cli_passes_host_selection_and_exact_address(self):
        stdout, stderr = (io.TextIOWrapper(io.BytesIO()) for _ in range(2))
        self.addCleanup(stdout.close)
        self.addCleanup(stderr.close)
        stdin = io.TextIOWrapper(io.BytesIO())
        self.addCleanup(stdin.close)
        key = self.root / "key"
        key.touch()
        for arguments in (["--host", "home", "GET", "/v1/admin/pipeline"], ["sql", "--host", "home"]):
            with self.subTest(arguments=arguments), patch.object(sys, "stdin", stdin), patch.object(sys, "stdout", stdout), \
                    patch.object(sys, "stderr", stderr), \
                    patch.object(deploy, "configured_identity", return_value=(key, key, "ubuntu", HOME["address"])) as identity, \
                    patch.object(rill_operator.subprocess, "run", return_value=completed()) as run:
                self.assertEqual(rill_operator.main(arguments), 0)
                self.assertEqual(identity.call_args.kwargs, {"host": "home"})
                self.assertIn("ubuntu@192.0.2.10", run.call_args.args[0])

    def test_secret_import_cli_passes_host_and_address_to_every_remote_operation(self):
        with patch.object(deploy, "ROOT", self.root), \
                patch.object(deploy, "configured_identity", return_value=(Path("key"), Path("hosts"), "ubuntu", HOME["address"])) as identity, \
                patch.object(deploy, "verify_remote_tools") as verify, \
                patch.object(importer, "export_server", return_value={}) as export, \
                patch.object(deploy, "remote_provider_names", return_value=[]) as providers, \
                patch.object(importer, "encrypt_import", return_value=[]) as encrypt, redirect_stdout(io.StringIO()):
            importer.main(["--host", "home"])
        self.assertEqual(identity.call_args.kwargs, {"host": "home"})
        for function in (verify, export, providers):
            self.assertEqual(function.call_args.args, (Path("key"), Path("hosts"), "ubuntu", HOME["address"]))
        encrypt.assert_called_once()

    def test_unknown_deploy_target_fails_before_secrets_or_transport(self):
        with patch.object(deploy, "encrypted_secrets") as secrets, patch.object(deploy, "bootstrap") as bootstrap:
            with self.assertRaisesRegex(RuntimeError, "Unknown deployment host: missing"):
                deploy.main(["--host", "missing", "--bootstrap-host"])
        secrets.assert_not_called()
        bootstrap.assert_not_called()


class BootstrapTransportTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.key = self.root / "key"
        self.key.touch()
        self.description = {**HOME, "name": "home"}
        self.configuration = self.root / "hosts.json"
        self.configuration.write_text(json.dumps({"default": "home", "hosts": {"ec2": EC2, "home": HOME}}))
        hosts_patch = patch.object(deploy, "HOSTS_PATH", self.configuration)
        hosts_patch.start()
        self.addCleanup(hosts_patch.stop)

    def test_cli_bootstrap_skips_secrets_git_and_installed_host_preflight(self):
        with patch.object(deploy, "configured_identity", return_value=(self.key, self.key, "ubuntu", HOME["address"])) as identity, \
                patch.object(deploy, "bootstrap", return_value=23) as bootstrap, \
                patch.object(deploy, "encrypted_secrets") as secrets, patch.object(deploy, "command") as command, \
                patch.object(deploy, "verify_remote_tools") as verify, patch.object(deploy, "remote_preflight") as registry, \
                redirect_stdout(io.StringIO()) as output:
            self.assertEqual(deploy.main(["--host", "home", "--bootstrap-host", "--check"]), 23)
        self.assertIn("Deploy target: home (192.0.2.10)", output.getvalue())
        self.assertEqual(identity.call_args.kwargs, {"host": "home"})
        self.assertEqual(bootstrap.call_args.args, (self.key, self.key, "ubuntu", HOME["address"], self.description, True))
        for function in (secrets, command, verify, registry):
            function.assert_not_called()

    def test_cli_bootstrap_environment_selects_target(self):
        with patch.dict(os.environ, {"RILL_DEPLOY_HOST": "home"}, clear=True), \
                patch.object(deploy, "configured_identity", return_value=(self.key, self.key, "ubuntu", HOME["address"])), \
                patch.object(deploy, "bootstrap", return_value=0) as bootstrap, redirect_stdout(io.StringIO()):
            self.assertEqual(deploy.main(["--bootstrap-host"]), 0)
        self.assertEqual(bootstrap.call_args.args[4]["name"], "home")

    def test_invalid_mode_combinations_fail_before_identity_or_secret_access(self):
        cases = (["--bootstrap-host", "--secrets-only"], ["--check", "--secrets-only"],
                 ["--bootstrap-host", "release.tar.gz"], ["--check"], [])
        with patch.object(deploy, "configured_identity") as identity, patch.object(deploy, "encrypted_secrets") as secrets, \
                redirect_stderr(io.StringIO()):
            for arguments in cases:
                with self.subTest(arguments=arguments), self.assertRaises(SystemExit) as error:
                    deploy.main(arguments)
                self.assertEqual(error.exception.code, 2)
        identity.assert_not_called()
        secrets.assert_not_called()

    def test_archive_contains_only_explicit_source_manifest(self):
        manifest = ("bootstrap_host.py", "finalfm.service", "temporal/compose.yaml")
        for name in (*manifest, "unreviewed-file"):
            path = self.root / name
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text("fixture")
        archive = self.root / "bootstrap.tar.gz"
        with patch.dict(sys.modules, {"bootstrap_host": SimpleNamespace(SOURCE_FILES=manifest)}):
            deploy.bootstrap_archive(archive, self.root)
        with tarfile.open(archive) as package:
            self.assertEqual(package.getnames(), list(manifest))

    def test_archive_missing_or_symlink_source_refuses(self):
        archive = self.root / "bootstrap.tar.gz"
        link = self.root / "linked.py"
        link.symlink_to(self.key)
        for name in ("missing.py", "linked.py", "../outside.py", "/absolute.py"):
            with self.subTest(name=name), patch.dict(sys.modules, {"bootstrap_host": SimpleNamespace(SOURCE_FILES=(name,))}), \
                    self.assertRaisesRegex(RuntimeError, "Missing or unsafe bootstrap source"):
                deploy.bootstrap_archive(archive, self.root)

    def test_staging_uses_pinned_home_directory_then_sudo_and_returns_exact_status(self):
        for check, status in ((False, 0), (True, 17)):
            with self.subTest(check=check), patch.object(deploy, "bootstrap_archive"), \
                    patch.object(deploy, "command", return_value="/home/ubuntu/rill-bootstrap.abc123") as command, \
                    patch.object(deploy.subprocess, "run", side_effect=[completed(), completed("planned\n", status, "diagnostic\n"), completed()]) as run, \
                    redirect_stdout(io.StringIO()) as output, redirect_stderr(io.StringIO()) as diagnostics:
                self.assertEqual(deploy.bootstrap(self.key, self.key, "ubuntu", HOME["address"], self.description, check), status)
            self.assertEqual(output.getvalue(), "planned\n")
            self.assertEqual(diagnostics.getvalue(), "diagnostic\n")
            self.assertIn('mktemp -d "$HOME/rill-bootstrap.XXXXXX"', command.call_args.args[-1])
            calls = [call.args[0] for call in run.call_args_list]
            self.assertEqual([call[0] for call in calls], ["scp", "ssh", "ssh"])
            for call in calls:
                self.assertIn("StrictHostKeyChecking=yes", call)
                self.assertIn("ubuntu@192.0.2.10", " ".join(call))
            remote = calls[1][-1]
            invocation = remote.split(" && ", 1)[1]
            words = shlex.split(invocation)
            self.assertEqual(words[:5], ["sudo", "-n", "python3", "-B", "/home/ubuntu/rill-bootstrap.abc123/bootstrap_host.py"])
            for option, value in (("--name", "home"), ("--ingress", "cloudflare-tunnel"),
                                  ("--public-origin", "https://rill.example"), ("--deploy-user", "ubuntu"),
                                  ("--source-dir", "/home/ubuntu/rill-bootstrap.abc123")):
                self.assertEqual(words[words.index(option) + 1], value)
            self.assertEqual("--check" in words, check)
            self.assertIn("trap 'rm -rf -- /home/ubuntu/rill-bootstrap.abc123 || exit 74' EXIT", remote)
            self.assertEqual(calls[2][-1], "rm -rf -- /home/ubuntu/rill-bootstrap.abc123")

    def test_invalid_staging_response_never_uploads_or_runs_bootstrap(self):
        for incoming in ("relative/rill-bootstrap.abc123", "/home/ubuntu/../rill-bootstrap.abc123", "/tmp/x;id", ""):
            with self.subTest(incoming=incoming), patch.object(deploy, "bootstrap_archive"), \
                    patch.object(deploy, "command", return_value=incoming), patch.object(deploy.subprocess, "run") as run:
                with self.assertRaisesRegex(RuntimeError, "Invalid bootstrap staging directory"):
                    deploy.bootstrap(self.key, self.key, "ubuntu", HOME["address"], self.description)
                run.assert_not_called()

    def test_failed_upload_only_cleans_staging_and_never_runs_sudo(self):
        with patch.object(deploy, "bootstrap_archive"), \
                patch.object(deploy, "command", return_value="/home/ubuntu/rill-bootstrap.abc123"), \
                patch.object(deploy.subprocess, "run", side_effect=[subprocess.CalledProcessError(1, "scp"), completed()]) as run:
            with self.assertRaises(subprocess.CalledProcessError):
                deploy.bootstrap(self.key, self.key, "ubuntu", HOME["address"], self.description)
        self.assertEqual(len(run.call_args_list), 2)
        self.assertNotIn("sudo", run.call_args_list[-1].args[0][-1])


if __name__ == "__main__":
    unittest.main()
