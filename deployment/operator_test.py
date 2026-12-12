from contextlib import ExitStack, nullcontext
import io
import os
from pathlib import Path
import shlex
import runpy
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import deploy
import rill_operator

# Default identities follow deployment/hosts.example.json in tests (operators configure deployment/hosts.json).
HOSTS_EXAMPLE = deploy.ROOT / "deployment/hosts.example.json"
DEFAULT = deploy.selected_target(environment={}, path=HOSTS_EXAMPLE)


class OperatorClientTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.stack.enter_context(patch.object(deploy, "HOSTS_PATH", HOSTS_EXAMPLE))
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory(dir=Path(__file__).parent)))
        self.key, self.hosts = (self.root / name for name in ("fixture-key", "fixture-hosts"))
        for value in (self.key, self.hosts):
            value.touch()

    def test_methods_are_an_exact_allowlist(self):
        for value in ("GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"):
            self.assertEqual(rill_operator.validate_method(value), value)
        for value in ("get", "OPTIONS", "TRACE", "CONNECT", "POST;id", "GET\n", "", "--config"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                rill_operator.validate_method(value)

    def test_paths_support_ids_and_encoded_query_pairs(self):
        for value in ("/v1/admin/pipeline", "/v1/channels/channel-fixture_1/settings",
                      "/v1/channels?collection=catalog&search=Politics%20UK",
                      "/v1/admin/sources/preview?url=https%3A%2F%2Ffixture.invalid%2Frss",
                      "/v1/admin/usage?limit=20&cursor=&from=2026-10-14T00:00:00%2BZ"):
            self.assertEqual(rill_operator.validate_path(value), value)

    def test_paths_refuse_shell_syntax_ambiguity_and_non_api_urls(self):
        for value in ("/v1/admin/pipeline;id", "/v1/admin/$(id)", "/v1/admin/`id`",
                      "/v1/admin/'id'", '/v1/admin/"id"', "/v1/admin/pipeline\n", "/v1/admin/pipeline\x00",
                      "http://evil.invalid/v1/admin/pipeline", "//evil.invalid/v1/admin/pipeline", "/health",
                      "/v1", "/v1/", "/v1//admin/pipeline", "/v1/admin/../pipeline", "/v1/admin/./pipeline",
                      "/v1/admin/%2e%2e/pipeline", "/v1/admin%2fpipeline", "/v1/admin\\pipeline",
                      "/v1/admin/pipeline#fragment", "/v1/admin/pipeline?", "/v1/admin/pipeline?flag",
                      "/v1/admin/pipeline?x=1&", "/v1/admin/pipeline?x=1?y=2", "/v1/admin/pipeline?x=%GG",
                      "/v1/admin/pipeline?x=%1", "/v1/admin/pipeline?x=space value",
                      "/v1/admin/pipeline?x=1;id", "/v1/admin/pipeline?x='id'", "/v1/admin/pipeline?x=$(id)",
                      "/v1/admin/pipeline?x=1\n", "/v1/admin/pipeline?x=" + "a" * 8192):
            with self.subTest(value=value), self.assertRaises(ValueError):
                rill_operator.validate_path(value)

    def test_remote_command_uses_default_socket_and_quoted_validated_arguments(self):
        path = "/v1/channels?collection=catalog&search=Politics%20UK"
        command = rill_operator.request_command("POST", path, self.key, self.hosts, "ubuntu")
        self.assertEqual(command[0], "ssh")
        self.assertEqual(command[-4:-1], ["-T", "--", "ubuntu@" + DEFAULT["address"]])
        self.assertEqual(shlex.split(command[-1]), [
            "curl", "--disable", "--silent", "--show-error", "--fail-with-body", "--noproxy", "*",
            "--unix-socket", "/run/finalfm-operator/operator.sock", "--max-time", "600", "--request", "POST",
            "--header", "Content-Type: application/json", "--data-binary", "@-", "--url", "http://operator" + path])
        self.assertIn("'http://operator" + path + "'", command[-1])
        self.assertNotIn("--retry", command[-1])
        self.assertNotIn("--location", command[-1])

    def test_slot_socket_override_and_stable_symlink_are_client_paths(self):
        for socket in ("/run/rill-blue/operator.sock", "/run/rill-green/operator.sock",
                       "/run/finalfm-operator/current.sock"):
            words = shlex.split(rill_operator.request_command(
                "GET", "/v1/admin/production", self.key, self.hosts, "ubuntu", socket=socket)[-1])
            self.assertEqual(words[words.index("--unix-socket") + 1], socket)
        for socket in ("relative.sock", "/run/../tmp/socket", "/run//operator.sock", "/run/./socket"):
            with self.subTest(socket=socket), self.assertRaises(ValueError):
                rill_operator.validate_socket(socket)

    def test_api_methods_only_add_body_for_mutations_and_head_is_bodyless(self):
        for method in ("GET", "HEAD", "DELETE"):
            with self.subTest(method=method):
                words = shlex.split(rill_operator.request_command(
                    method, "/v1/admin/pipeline", self.key, self.hosts, "ubuntu")[-1])
                self.assertNotIn("--data-binary", words)
                self.assertNotIn("@-", words)
                self.assertEqual("--head" in words, method == "HEAD")
        for method in ("POST", "PUT", "PATCH"):
            with self.subTest(method=method):
                words = shlex.split(rill_operator.request_command(
                    method, "/v1/admin/pipeline", self.key, self.hosts, "ubuntu")[-1])
                self.assertEqual(words[words.index("--data-binary") + 1], "@-")

    def test_request_validation_precedes_identity_access(self):
        with patch.object(deploy, "ssh_connection") as connection:
            for method, path in (("POST;id", "/v1/sources"), ("POST", "/v1/sources;id")):
                with self.assertRaises(ValueError):
                    rill_operator.request_command(method, path, self.key, self.hosts, "ubuntu")
            connection.assert_not_called()

    def test_sql_remote_command_uses_no_arguments_and_shared_pinned_transport(self):
        command = rill_operator.sql_command(self.key, self.hosts, "ubuntu")
        options, target = deploy.ssh_connection(self.key, self.hosts, "ubuntu")
        self.assertEqual(command, ["ssh", *options, "-T", "--", target,
                                   "sudo -n /srv/finalfm/ops/db-query.py"])
        self.assertEqual(shlex.split(command[-1]), ["sudo", "-n", "/srv/finalfm/ops/db-query.py"])

    def test_shared_ssh_connection_pins_identity_host_and_transport_options(self):
        options, target = deploy.ssh_connection(self.key, self.hosts, "ubuntu")
        self.assertEqual(target, "ubuntu@" + DEFAULT["address"])
        self.assertEqual(options, [
            "-F", "/dev/null", "-i", str(self.key), "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
            "-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
            "-o", "UserKnownHostsFile=" + str(self.hosts), "-o", "GlobalKnownHostsFile=/dev/null",
            "-o", "ConnectTimeout=15", "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"])
        command = rill_operator.request_command("GET", "/v1/admin/pipeline", self.key, self.hosts, "ubuntu")
        self.assertEqual(command[1:-4], options)

    def test_missing_identity_or_pinned_hosts_and_unsafe_user_refuse_transport(self):
        for key, hosts, user in ((self.root / "missing", self.hosts, "ubuntu"),
                                 (self.key, self.root / "missing", "ubuntu"),
                                 (self.key, self.hosts, "ubuntu;id"), (self.key, self.hosts, "-oProxyCommand=evil")):
            with self.subTest(user=user, key=key, hosts=hosts), self.assertRaises(RuntimeError):
                rill_operator.request_command("GET", "/v1/admin/pipeline", key, hosts, user)

    def test_default_identity_uses_existing_deploy_paths(self):
        with patch.object(deploy.Path, "home", return_value=self.root):
            key, hosts, user, address = deploy.configured_identity(self.root, {})
        self.assertEqual(key, self.root / ".config/finalfm-deploy/ssh" / DEFAULT["key"])
        self.assertEqual(hosts, self.root / ".config/finalfm-deploy/ssh/known_hosts")
        self.assertEqual(user, "ubuntu")

    def test_identity_path_and_user_overrides_reuse_deploy_environment(self):
        configuration = {"RILL_DEPLOY_KEY_PATH": str(self.key), "RILL_DEPLOY_KNOWN_HOSTS_PATH": str(self.hosts),
                         "RILL_DEPLOY_USER": "operator-fixture"}
        self.assertEqual(deploy.configured_identity(self.root, configuration), (self.key, self.hosts, "operator-fixture", DEFAULT["address"]))

    def test_identity_configuration_defaults_to_process_environment(self):
        configuration = {"RILL_DEPLOY_KEY_PATH": str(self.key), "RILL_DEPLOY_KNOWN_HOSTS_PATH": str(self.hosts),
                         "RILL_DEPLOY_USER": "operator-fixture"}
        with patch.dict(os.environ, configuration, clear=True):
            self.assertEqual(deploy.configured_identity(self.root), (self.key, self.hosts, "operator-fixture", DEFAULT["address"]))

    def test_inline_identity_overrides_are_private_and_keep_existing_precedence(self):
        configuration = {"RILL_DEPLOY_KEY_PATH": "unused", "RILL_DEPLOY_KNOWN_HOSTS_PATH": "unused",
                         "RILL_DEPLOY_KEY": "FICTIONAL IDENTITY\n\n", "RILL_DEPLOY_KNOWN_HOSTS": "FICTIONAL HOST\n"}
        key, hosts, user, address = deploy.configured_identity(self.root, configuration)
        self.assertEqual((key, hosts, user, address), (self.root / "identity", self.root / "known_hosts", "ubuntu", DEFAULT["address"]))
        self.assertEqual(key.read_text(), "FICTIONAL IDENTITY\n")
        self.assertEqual(hosts.read_text(), "FICTIONAL HOST\n")
        self.assertEqual(key.stat().st_mode & 0o777, 0o600)
        self.assertEqual(hosts.stat().st_mode & 0o777, 0o600)

    def main_with_streams(self, method="POST", path="/v1/sources", status=0, tty=False, error=None,
                          arguments=None, body=b'{"name":"literal $(id) `id` fixture"}',
                          response=b'{"ok":true}\n', remote_stderr=b""):
        stdin = io.TextIOWrapper(io.BytesIO(body))
        stdout, stderr = (io.TextIOWrapper(io.BytesIO()) for _ in range(2))
        self.addCleanup(stdin.close)
        self.addCleanup(stdout.close)
        self.addCleanup(stderr.close)

        def transport(command, **kwargs):
            if error:
                raise error
            if kwargs.get("stdin") == stdin.buffer:
                self.assertEqual(kwargs["stdin"].read(), body)
            self.assertIs(kwargs["stdout"], stdout.buffer)
            self.assertIs(kwargs["stderr"], stderr.buffer)
            kwargs["stdout"].write(response)
            kwargs["stderr"].write(remote_stderr)
            return subprocess.CompletedProcess(command, status)

        with patch.object(sys, "stdin", stdin), patch.object(sys, "stdout", stdout), patch.object(sys, "stderr", stderr), \
             patch.object(stdin, "isatty", return_value=tty), \
             patch.object(rill_operator.tempfile, "TemporaryDirectory", return_value=nullcontext(str(self.root))), \
             patch.object(deploy, "configured_identity", return_value=(self.key, self.hosts, "ubuntu", "198.51.100.20")) as configuration, \
             patch.object(rill_operator.subprocess, "run", side_effect=transport) as run:
            result = rill_operator.main([method, path] if arguments is None else arguments)
            stdout.flush()
            stderr.flush()
            output = stdout.buffer.getvalue()
            diagnostics = stderr.buffer.getvalue()
        configuration.assert_called_once_with(self.root, host=None)
        run.assert_called_once()
        return result, output, diagnostics, run.call_args

    def test_cli_streams_body_and_json_response_without_remote_interpolation(self):
        result, output, diagnostics, call = self.main_with_streams()
        self.assertEqual(result, 0)
        self.assertEqual(output, b'{"ok":true}\n')
        self.assertEqual(diagnostics, b"")
        self.assertEqual(call.kwargs["timeout"], 630)
        self.assertNotIn("literal", call.args[0][-1])
        self.assertNotIn("input", call.kwargs)

    def test_cli_interactive_get_sends_empty_stdin_without_waiting_for_a_body(self):
        result, output, diagnostics, call = self.main_with_streams(method="GET", path="/v1/admin/pipeline", tty=True)
        self.assertEqual(result, 0)
        self.assertEqual(call.kwargs["stdin"], subprocess.DEVNULL)

    def test_cli_noninteractive_read_methods_never_forward_stdin(self):
        for method in ("GET", "HEAD", "DELETE"):
            with self.subTest(method=method):
                result, _, _, call = self.main_with_streams(method=method, path="/v1/admin/pipeline")
                self.assertEqual(result, 0)
                self.assertEqual(call.kwargs["stdin"], subprocess.DEVNULL)
                self.assertNotIn("input", call.kwargs)

    def test_cli_noninteractive_body_methods_forward_stdin(self):
        for method in ("POST", "PUT", "PATCH"):
            with self.subTest(method=method):
                result, _, _, call = self.main_with_streams(method=method)
                self.assertEqual(result, 0)
                self.assertIn("stdin", call.kwargs)
                self.assertNotIn("input", call.kwargs)

    def test_head_cli_disables_curl_response_body(self):
        _, _, _, call = self.main_with_streams(method="HEAD", path="/v1/admin/pipeline")
        self.assertIn("--head", shlex.split(call.args[0][-1]))

    def test_http_and_ssh_errors_keep_response_and_nonzero_exit_code(self):
        for status in (22, 255):
            with self.subTest(status=status):
                result, output, _, _ = self.main_with_streams(status=status)
                self.assertEqual(result, status)
                self.assertEqual(output, b'{"ok":true}\n')

    def test_cli_reports_transport_startup_or_timeout_failure(self):
        for error in (OSError("fictional ssh unavailable"), subprocess.TimeoutExpired("fixture", 630)):
            with self.subTest(error=type(error).__name__):
                result, output, diagnostics, _ = self.main_with_streams(error=error)
                self.assertEqual(result, 1)
                self.assertEqual(output, b"")
                self.assertIn(b"Operator request failed:", diagnostics)

    def test_sql_cli_streams_query_response_errors_and_exit_status(self):
        query = b"SELECT 'literal $(id) `id`;\n-- fixture';\n"
        for status in (0, 1, 255):
            with self.subTest(status=status):
                response = b'{"columns":["fixture"],"rows":[[1]],"truncated":false,"elapsed_ms":1}\n'
                remote_stderr = b"" if status == 0 else b"fictional query refusal\n"
                result, output, diagnostics, call = self.main_with_streams(
                    arguments=["sql"], body=query, response=response,
                    remote_stderr=remote_stderr, status=status)
                self.assertEqual(result, status)
                self.assertEqual(output, response)
                self.assertEqual(diagnostics, remote_stderr)
                self.assertEqual(call.args[0][-1], "sudo -n /srv/finalfm/ops/db-query.py")
                self.assertEqual(call.kwargs["timeout"], 630)
                self.assertIn("stdin", call.kwargs)
                self.assertNotIn("input", call.kwargs)
                self.assertNotIn("literal", call.args[0][-1])

    def test_sql_cli_interactive_sends_empty_stdin_without_waiting_for_input(self):
        result, _, _, call = self.main_with_streams(arguments=["sql"], tty=True)
        self.assertEqual(result, 0)
        self.assertEqual(call.kwargs["input"], b"")
        self.assertNotIn("stdin", call.kwargs)

    def test_sql_cli_reports_transport_startup_or_timeout_failure(self):
        for error in (OSError("fictional ssh unavailable"), subprocess.TimeoutExpired("fixture", 630)):
            with self.subTest(error=type(error).__name__):
                result, output, diagnostics, _ = self.main_with_streams(arguments=["sql"], error=error)
                self.assertEqual(result, 1)
                self.assertEqual(output, b"")
                self.assertIn(b"Operator request failed:", diagnostics)

    def test_sql_cli_rejects_every_argument_before_identity_or_transport(self):
        with patch.object(deploy, "configured_identity", side_effect=AssertionError("Invalid SQL arguments reached identity access")) as configuration, \
             patch.object(deploy, "ssh_connection") as connection, \
             patch.object(rill_operator.tempfile, "TemporaryDirectory", return_value=nullcontext(str(self.root))), \
             patch.object(rill_operator.subprocess, "run") as run, patch.object(sys, "stderr", io.StringIO()):
            for arguments in (("sql", "/v1/admin/pipeline"), ("sql", "SELECT 1"),
                              ("sql", "--row-limit", "100"), ("sql", "/v1/query", "/v1/extra"),
                              ("sql", "--", "/v1/admin/pipeline")):
                with self.subTest(arguments=arguments):
                    with self.assertRaises(SystemExit) as error:
                        rill_operator.main(arguments)
                    self.assertEqual(error.exception.code, 2)
        configuration.assert_not_called()
        connection.assert_not_called()
        run.assert_not_called()

    def test_invalid_cli_arguments_never_read_identity_or_start_transport(self):
        with patch.object(deploy, "configured_identity", side_effect=AssertionError("Invalid arguments reached identity access")) as configuration, \
             patch.object(rill_operator.tempfile, "TemporaryDirectory", return_value=nullcontext(str(self.root))), \
             patch.object(rill_operator.subprocess, "run") as run, patch.object(sys, "stderr", io.StringIO()):
            for arguments in (("POST;id", "/v1/sources"), ("POST", "/v1/sources;id"), ("GET",), ()):
                with self.assertRaises(SystemExit) as error:
                    rill_operator.main(arguments)
                self.assertEqual(error.exception.code, 2)
        configuration.assert_not_called()
        run.assert_not_called()

    def test_missing_configuration_fails_without_starting_transport(self):
        with patch.object(deploy, "configured_identity", return_value=(self.root / "missing", self.hosts, "ubuntu", "198.51.100.20")), \
             patch.object(rill_operator.tempfile, "TemporaryDirectory", return_value=nullcontext(str(self.root))), \
             patch.object(rill_operator.subprocess, "run") as run, patch.object(sys, "stderr", io.StringIO()) as diagnostics:
            for arguments in (["GET", "/v1/admin/pipeline"], ["sql"]):
                with self.subTest(arguments=arguments):
                    self.assertEqual(rill_operator.main(arguments), 1)
        run.assert_not_called()
        self.assertIn("Configure the deployment identity and pinned host key", diagnostics.getvalue())

    def test_script_is_executable_and_calls_shared_client(self):
        script = Path(__file__).resolve().parents[1] / "scripts/rill-operator"
        self.assertEqual(script.stat().st_mode & 0o111, 0o111)
        with patch.object(rill_operator, "main", return_value=22) as client, patch.object(sys, "path", sys.path.copy()):
            with self.assertRaises(SystemExit) as error:
                runpy.run_path(str(script), run_name="__main__")
        self.assertEqual(error.exception.code, 22)
        client.assert_called_once_with()
