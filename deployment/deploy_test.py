import json
from contextlib import redirect_stderr, redirect_stdout
import io
import os
from pathlib import Path
import shutil
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import deploy
import secret_files


VALUES = {"FINALFM_PUBLIC_ORIGIN": "https://rill.example", "FINALFM_ALLOWED_ORIGINS": "https://rill.example",
          "FINALFM_TEXT_PROVIDER": "preview", "FINALFM_SPEECH_PROVIDER": "none", "FINALFM_REFRESH_INTERVAL": "0",
          "GEMINI_API_KEY": "fake-private-value-do-not-log"}


def result(stdout="", returncode=0, stderr=""):
    return subprocess.CompletedProcess([], returncode, stdout, stderr)


class DeploymentClientTests(unittest.TestCase):
    def setUp(self):
        hosts_patch = patch.object(deploy, "HOSTS_PATH", deploy.ROOT / "deployment/hosts.example.json")
        hosts_patch.start()
        self.addCleanup(hosts_patch.stop)

    def annotation_archive(self, directory):
        root = Path(directory)
        manifest = root / "release.json"
        manifest.write_text(json.dumps({"revision": "c" * 40}))
        archive = root / "finalfm-release.tar.gz"
        with tarfile.open(archive, "w:gz") as package:
            package.add(manifest, arcname="release.json")
        return archive

    def test_deploy_annotation_uses_operator_socket_and_exact_release_reference(self):
        with tempfile.TemporaryDirectory() as directory:
            archive = self.annotation_archive(directory)
            key = Path(directory) / "key"
            key.touch()
            with patch.object(deploy.subprocess, "run", return_value=result()) as transport:
                self.assertTrue(deploy.post_deploy_annotation(archive, key, key, "ubuntu", "host.example"))
            invocation = transport.call_args
            payload = json.loads(invocation.kwargs["input"])
            self.assertEqual(payload, {"kind": "deploy", "label": "Release " + "c" * 12, "ref": archive.name})
            self.assertIn("--unix-socket /run/finalfm-operator/operator.sock", invocation.args[0][-1])
            self.assertIn("--request POST", invocation.args[0][-1])
            self.assertIn("http://operator/v1/admin/insights/annotations", invocation.args[0][-1])
            self.assertEqual(invocation.kwargs["timeout"], deploy.DEPLOY_ANNOTATION_TIMEOUT_SECONDS)

    def test_missing_annotation_route_and_transport_failure_only_warn(self):
        with tempfile.TemporaryDirectory() as directory:
            archive = self.annotation_archive(directory)
            key = Path(directory) / "key"
            key.touch()
            for failure in (result("PRIVATE RESPONSE", 22, "404 PRIVATE RESPONSE"),
                            subprocess.TimeoutExpired("ssh", 30), OSError("PRIVATE ERROR")):
                stderr = io.StringIO()
                with self.subTest(failure=type(failure).__name__), redirect_stderr(stderr), \
                        patch.object(deploy.subprocess, "run", **({"side_effect": failure} if isinstance(failure, Exception) else {"return_value": failure})):
                    self.assertFalse(deploy.post_deploy_annotation(archive, key, key, "ubuntu", "host.example"))
                    self.assertIn("Warning:", stderr.getvalue())
                    self.assertNotIn("PRIVATE", stderr.getvalue())

    def test_annotation_runs_only_after_a_successful_release_promotion(self):
        with tempfile.TemporaryDirectory() as directory:
            key = Path(directory) / "key"
            key.touch()
            archive = self.annotation_archive(directory)
            for status, returncode, release in (("deployed", 0, archive), ("already_deployed", 0, archive),
                                                ("deployment_failed", 1, archive), ("deployed", 0, None)):
                calls = [result()] if release is not None else []
                calls.extend([result(json.dumps({"status": status}), returncode), result()])
                with self.subTest(status=status, release=release), \
                        patch.object(deploy, "command", return_value="/tmp/rill-deploy.abc123"), \
                        patch.object(deploy.subprocess, "run", side_effect=calls) as transport, \
                        patch.object(deploy, "post_deploy_annotation", return_value=False) as annotation, \
                        redirect_stdout(io.StringIO()):
                    if returncode:
                        with self.assertRaises(secret_files.SecretError):
                            deploy.upload(release, "a" * 64 if release else None, key, key, "ubuntu", VALUES, "b" * 40)
                        annotation.assert_not_called()
                    else:
                        receipt = deploy.upload(release, "a" * 64 if release else None, key, key, "ubuntu", VALUES, "b" * 40)
                        self.assertEqual(receipt["status"], status)
                        self.assertEqual(annotation.call_count, int(release is not None))
                    self.assertIn("promote.py", transport.call_args_list[-2].args[0][-1])

    def test_archive_requires_exact_clean_tree(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            for dirty, tree in ((False, "a" * 40), (True, "a" * 40), (False, "b" * 40)):
                manifest = root / "release.json"
                manifest.write_text(json.dumps({"dirty": dirty, "git_tree_sha": tree}))
                archive = root / "release.tar.gz"
                with tarfile.open(archive, "w:gz") as package:
                    package.add(manifest, arcname="release.json")
                if dirty or tree != "a" * 40:
                    with self.assertRaises(RuntimeError):
                        deploy.check_archive(archive, "a" * 40)
                else:
                    self.assertEqual(len(deploy.check_archive(archive, "a" * 40)), 64)

    def test_failed_latest_run_cannot_use_older_success(self):
        pr = {"merged_at": "now", "merge_commit_sha": "a" * 40, "base": {"ref": "main"}, "head": {"sha": "b" * 40}}
        runs = {"workflow_runs": [{"id": 1, "head_sha": "b" * 40, "status": "completed", "conclusion": "success"},
                                  {"id": 2, "head_sha": "b" * 40, "status": "completed", "conclusion": "failure"}]}
        with patch.object(deploy, "github", side_effect=[[pr], runs]), patch.object(deploy.subprocess, "run") as download:
            with self.assertRaises(RuntimeError):
                deploy.download_candidate("a" * 40, Path("unused"))
            download.assert_not_called()

    def test_direct_push_cannot_deploy(self):
        with patch.object(deploy, "github", return_value=[]):
            with self.assertRaises(RuntimeError):
                deploy.download_candidate("a" * 40, Path("unused"))

    def test_upload_before_promote_and_cleanup_afterward(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            key, hosts, archive = (root / name for name in ("key", "hosts", "archive"))
            for path in (key, hosts, archive):
                path.touch()
            receipt = json.dumps({"status": "deployed", "secrets_changes": {"added": ["GEMINI_API_KEY"], "removed": [], "changed": []}})
            with patch.object(deploy, "command", return_value="/tmp/rill-deploy.abc123"), \
                    patch.object(deploy.subprocess, "run", side_effect=[result(), result(receipt), result()]) as transport, \
                    redirect_stdout(io.StringIO()):
                deploy.upload(archive, "a" * 64, key, hosts, "ubuntu", VALUES, "b" * 40)
            calls = [call.args[0] for call in transport.call_args_list]
            self.assertEqual([args[0] for args in calls], ["scp", "ssh", "ssh"])
            self.assertIn("StrictHostKeyChecking=yes", calls[0])
            self.assertIn("sudo -n /srv/finalfm/ops/promote.py", calls[1][-1])
            self.assertIn("trap 'rm -rf -- /tmp/rill-deploy.abc123 || exit 74' EXIT", calls[1][-1])
            self.assertIn("cat > /tmp/rill-deploy.abc123/secrets.json && sudo", calls[1][-1])
            self.assertEqual(calls[2][-1], "rm -rf -- /tmp/rill-deploy.abc123")

    def test_serial_upgrade_passes_only_flag_and_allows_the_720_second_drain(self):
        with tempfile.TemporaryDirectory() as root:
            key = Path(root) / 'fixture-key'
            key.touch()
            receipt = json.dumps({'status':'deployed'})
            with patch.object(deploy, 'command', return_value='/tmp/rill-deploy.abc123'), \
                    patch.object(deploy.subprocess, 'run', side_effect=[result(),result(receipt),result()]) as transport, \
                    redirect_stdout(io.StringIO()):
                deploy.upload(key, 'a'*64, key, key, 'ubuntu', VALUES, 'b'*40, serial_upgrade=True)
            invocation = transport.call_args_list[1]
            self.assertIn('promote.py --serial-upgrade /tmp/rill-deploy.abc123/release.tar.gz', invocation.args[0][-1])
            self.assertGreater(invocation.kwargs['timeout'], 90 + 30 + 720)
            self.assertNotIn(VALUES['GEMINI_API_KEY'], repr(invocation.args))

    def test_failed_upload_never_invokes_promoter(self):
        with tempfile.TemporaryDirectory() as root:
            root = Path(root)
            key = root / "key"
            key.touch()
            with patch.object(deploy, "command", return_value="/tmp/rill-deploy.abc123"), \
                 patch.object(deploy.subprocess, "run", side_effect=[subprocess.CalledProcessError(1, "scp"), result()]) as transport:
                with self.assertRaises(subprocess.CalledProcessError):
                    deploy.upload(key, "a" * 64, key, key, "ubuntu", VALUES, "b" * 40)
            self.assertNotIn("promote.py", transport.call_args_list[-1].args[0][-1])

    def test_upload_has_only_names_in_output_and_values_only_on_stdin(self):
        secret = VALUES["GEMINI_API_KEY"]
        with tempfile.TemporaryDirectory() as root:
            key = Path(root) / "key"
            key.touch()
            receipt = json.dumps({"status": "deployed", "secrets_changes": {
                "added": ["GEMINI_API_KEY"], "removed": ["OPENAI_API_KEY"], "changed": ["FINALFM_SMTP_PASSWORD"]}})
            out, err = io.StringIO(), io.StringIO()
            with patch.object(deploy, "command", return_value="/tmp/rill-deploy.abc123"), \
                    patch.object(deploy.subprocess, "run", side_effect=[result(receipt), result()]) as transport, \
                    redirect_stdout(out), redirect_stderr(err):
                deploy.upload(None, None, key, key, "ubuntu", VALUES, "b" * 40)
            self.assertIn("Secrets added: GEMINI_API_KEY", out.getvalue())
            self.assertIn("Secrets removed: OPENAI_API_KEY", out.getvalue())
            self.assertIn("Secrets changed: FINALFM_SMTP_PASSWORD", out.getvalue())
            for call in transport.call_args_list:
                self.assertNotIn(secret, repr(call.args))
            self.assertIn(secret, transport.call_args_list[0].kwargs["input"])
            self.assertNotIn(secret, out.getvalue() + err.getvalue())
            self.assertIn("--secrets-only", transport.call_args_list[0].args[0][-1])
            self.assertFalse(any(call.args[0][0] == "scp" for call in transport.call_args_list))

    def test_failed_secrets_upload_does_not_echo_transport_output(self):
        with tempfile.TemporaryDirectory() as root:
            key = Path(root) / "key"
            key.touch()
            secret = VALUES["GEMINI_API_KEY"]
            out, err = io.StringIO(), io.StringIO()
            with patch.object(deploy, "command", return_value="/tmp/rill-deploy.abc123"), \
                    patch.object(deploy.subprocess, "run", side_effect=[result(secret, 1, secret), result()]) as transport, \
                    redirect_stdout(out), redirect_stderr(err):
                with self.assertRaises(secret_files.SecretError) as caught:
                    deploy.upload(None, None, key, key, "ubuntu", VALUES, "b" * 40)
            self.assertNotIn(secret, str(caught.exception) + out.getvalue() + err.getvalue())
            self.assertEqual(len(transport.call_args_list), 2)

    def test_promoter_failure_reason_is_visible_without_secret_values(self):
        for status in ("deployment_failed", "refused_before_downtime", "failed_traffic_closed_data_preserved"):
            with self.subTest(status=status), tempfile.TemporaryDirectory() as root:
                key = Path(root) / "key"
                key.touch()
                secret = VALUES["GEMINI_API_KEY"]
                reason = "Candidate rehearsal: SQLite integrity check failed; GEMINI_API_KEY=" + secret
                receipt = json.dumps({"status": status, "reason": reason})
                out, err = io.StringIO(), io.StringIO()
                with patch.object(deploy, "command", return_value="/tmp/rill-deploy.abc123"), \
                        patch.object(deploy.subprocess, "run", side_effect=[result(receipt, 1, secret), result()]), \
                        redirect_stdout(out), redirect_stderr(err):
                    with self.assertRaises(secret_files.SecretError) as caught:
                        deploy.upload(None, None, key, key, "ubuntu", VALUES, "b" * 40)
                message = str(caught.exception)
                self.assertIn(status, message)
                self.assertIn("SQLite integrity check failed", message)
                self.assertIn("[redacted]", message)
                self.assertNotIn(secret, message + out.getvalue() + err.getvalue())

    def test_invalid_failure_reason_is_not_echoed(self):
        with tempfile.TemporaryDirectory() as root:
            key = Path(root) / "key"
            key.touch()
            secret = VALUES["GEMINI_API_KEY"]
            for reason in ({"value": secret}, "failure\n" + secret, secret * 100):
                receipt = json.dumps({"status": "deployment_failed", "reason": reason})
                with self.subTest(reason_type=type(reason).__name__), \
                        patch.object(deploy, "command", return_value="/tmp/rill-deploy.abc123"), \
                        patch.object(deploy.subprocess, "run", side_effect=[result(receipt, 1), result()]):
                    with self.assertRaises(secret_files.SecretError) as caught:
                        deploy.upload(None, None, key, key, "ubuntu", VALUES, "b" * 40)
                self.assertNotIn(secret, str(caught.exception))

    def test_secrets_only_main_skips_archive_download_and_validation(self):
        with patch("sys.argv", ["deploy.py", "--secrets-only"]), \
                patch.object(deploy, "encrypted_secrets", return_value=(VALUES, "b" * 40)), \
                patch.object(deploy, "verify_remote_tools"), \
                patch.object(deploy, "remote_preflight", return_value={"provider_names": [], "selected_providers": []}), \
                patch.object(deploy, "configured_identity", return_value=(Path("key"), Path("hosts"), "ubuntu", "198.51.100.20")), \
                patch.object(deploy, "check_archive") as archive, patch.object(deploy, "download_candidate") as download, \
                patch.object(deploy, "upload") as upload:
            deploy.main()
        archive.assert_not_called()
        download.assert_not_called()
        self.assertEqual(upload.call_args.args[:2], (None, None))

    def test_missing_unknown_and_unregistered_custom_names_refuse(self):
        cases = [({key: value for key, value in VALUES.items() if key != "FINALFM_PUBLIC_ORIGIN"}, "Missing required"),
                 ({**VALUES, "GEMINI_AP_KEY": VALUES["GEMINI_API_KEY"]}, "Unknown secret names"),
                 ({**VALUES, "FINALFM_PROVIDER_KEY_TYPO": VALUES["GEMINI_API_KEY"]}, "Unknown secret names")]
        for values, reason in cases:
            with self.subTest(reason=reason), self.assertRaisesRegex(secret_files.SecretError, reason) as caught:
                secret_files.validate(values)
            self.assertNotIn(VALUES["GEMINI_API_KEY"], str(caught.exception))
        secret_files.validate({**VALUES, "FINALFM_PROVIDER_KEY_CUSTOM": "fixture"}, ["FINALFM_PROVIDER_KEY_CUSTOM"])


@unittest.skipUnless(shutil.which("sops") and shutil.which("age-keygen"), "SOPS and age-keygen required")
class SOPSDeploymentTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        (self.root / "deployment").mkdir()
        self.key = self.root / "age.key"
        keygen = subprocess.run(["age-keygen", "-o", str(self.key)], capture_output=True, text=True, check=True)
        self.recipient = keygen.stderr.strip().split()[-1]
        self.env = {**os.environ, "SOPS_AGE_KEY_FILE": str(self.key)}
        (self.root / ".sops.yaml").write_text("creation_rules:\n  - age: " + self.recipient + "\n")
        self.path = self.root / deploy.SECRETS
        encrypted = subprocess.run(["sops", "--encrypt", "--config", "/dev/null", "--age", self.recipient,
                                    "--input-type", "dotenv", "--output-type", "dotenv", "/dev/stdin"],
                                   input="".join(name + "=" + value + "\n" for name, value in VALUES.items()),
                                   cwd=self.root, env=self.env, capture_output=True, text=True, check=True)
        self.path.write_text(encrypted.stdout)

    def git(self, *args, **kwargs):
        return "" if args[1] == "status" else "b" * 40

    def test_decrypt_is_in_memory_with_a_committed_blob_and_no_value_in_argv_or_logs(self):
        actual = subprocess.run
        out, err = io.StringIO(), io.StringIO()
        with patch.object(deploy, "command", side_effect=self.git), patch.dict(os.environ, self.env), \
                patch.object(deploy.subprocess, "run", wraps=actual) as calls, redirect_stdout(out), redirect_stderr(err):
            values, blob = deploy.encrypted_secrets(self.root)
        self.assertEqual(values, VALUES)
        self.assertEqual(blob, "b" * 40)
        secret = VALUES["GEMINI_API_KEY"]
        self.assertNotIn(secret, repr([call.args for call in calls.call_args_list]) + out.getvalue() + err.getvalue())
        self.assertNotIn(secret, self.path.read_text())
        self.assertEqual({path.name for path in self.root.iterdir()}, {"deployment", "age.key", ".sops.yaml"})

    def test_uncommitted_staged_untracked_and_hidden_working_changes_refuse_before_decrypt(self):
        for status in (" M deployment/runtime.sops.env", "M  deployment/runtime.sops.env", "?? deployment/runtime.sops.env"):
            with self.subTest(status=status), patch.object(deploy, "command", return_value=status), \
                    patch.object(deploy.subprocess, "run") as decrypt:
                with self.assertRaisesRegex(secret_files.SecretError, "Commit"):
                    deploy.encrypted_secrets(self.root)
                decrypt.assert_not_called()
        with patch.object(deploy, "command", side_effect=["", "b" * 40, "c" * 40]), \
                patch.object(deploy.subprocess, "run") as decrypt:
            with self.assertRaisesRegex(secret_files.SecretError, "Commit"):
                deploy.encrypted_secrets(self.root)
            decrypt.assert_not_called()

    def test_failed_decrypt_never_echoes_sops_output(self):
        secret = VALUES["GEMINI_API_KEY"]
        with patch.object(deploy, "command", side_effect=self.git), \
                patch.object(deploy.subprocess, "run", return_value=result(secret, 1, secret)):
            with self.assertRaises(secret_files.SecretError) as caught:
                deploy.encrypted_secrets(self.root)
        self.assertNotIn(secret, str(caught.exception))
