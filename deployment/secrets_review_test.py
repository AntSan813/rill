"""Local regressions for the deploy-managed-secrets review; no host access."""

from contextlib import ExitStack, redirect_stdout
from dataclasses import replace
import io
import json
import os
from pathlib import Path
import shutil
import signal
import sqlite3
import tempfile
import unittest
from unittest.mock import patch
import uuid

import deploy
from deploy_test import VALUES, result
import import_server_secrets as importer
import promote as p
import promote_test
import s3_backup
import secret_files as secrets

CONFIGURATION = p.configuration


class PreflightReviewTests(unittest.TestCase):
    def setUp(self):
        hosts_patch = patch.object(deploy, "HOSTS_PATH", deploy.ROOT / "deployment/hosts.example.json")
        hosts_patch.start()
        self.addCleanup(hosts_patch.stop)

    def test_saved_text_speech_and_every_role_selection_are_read_without_credentials(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            queries = []
            with sqlite3.connect(root / p.recovery.DATABASE) as db:
                db.execute("CREATE TABLE system_settings(key TEXT, data TEXT)")
                db.execute("CREATE TABLE provider_entries(id TEXT, removed INTEGER, ciphertext TEXT)")
                db.execute("INSERT INTO provider_entries VALUES('custom-model', 0, 'never-read')")
                settings = {"text": {"provider": "openai"}, "speech": {"provider": "gemini"}, "roles": {
                    name: {"model": {"provider": name + "-provider"}} for name in
                    ("writer", "reviewer", "grouping", "segue", "assistant", "matcher", "judge")}}
                settings["roles"]["writer"] = {"model": None}
                db.execute("INSERT INTO system_settings VALUES('production_models', ?)", (json.dumps(settings),))
            connect = sqlite3.connect
            def readonly(*args, **kwargs):
                self.assertIn("?mode=ro", args[0])
                connection = connect(*args, **kwargs)
                connection.set_trace_callback(queries.append)
                return connection
            with patch.object(p, "DATA", root), patch.object(p.sqlite3, "connect", side_effect=readonly):
                registry = p.provider_preflight()
            self.assertEqual(registry["provider_names"], ["FINALFM_PROVIDER_KEY_CUSTOM_MODEL"])
            self.assertEqual(registry["selected_providers"], sorted(["openai", "gemini", *(
                name + "-provider" for name in ("reviewer", "grouping", "segue", "assistant", "matcher", "judge"))]))
            self.assertTrue(any("query_only=ON" in query for query in queries))
            self.assertFalse(any("ciphertext" in query for query in queries))

    def test_saved_anthropic_override_fails_locally_before_upload_or_stop(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            key = root / "identity"
            key.touch()
            with sqlite3.connect(root / p.recovery.DATABASE) as db:
                db.execute("CREATE TABLE system_settings(key TEXT, data TEXT)")
                db.execute("INSERT INTO system_settings VALUES('production_models', ?)", (json.dumps({
                    "text": {"provider": "preview"}, "speech": {"provider": "none"},
                    "roles": {"reviewer": {"model": {"provider": "anthropic"}}}}),))
            with patch.object(p, "DATA", root):
                registry = p.provider_preflight()
            with patch("sys.argv", ["deploy.py", "--secrets-only"]), \
                    patch.object(deploy, "encrypted_secrets", return_value=(VALUES, "b" * 40)), \
                    patch.object(deploy, "configured_identity", return_value=(key, key, "ubuntu", "198.51.100.20")), \
                    patch.object(deploy, "verify_remote_tools"), \
                    patch.object(deploy.subprocess, "run", return_value=result(json.dumps(registry))) as transport, \
                    patch.object(deploy, "upload") as upload:
                with self.assertRaisesRegex(secrets.SecretError, "ANTHROPIC_API_KEY"):
                    deploy.main()
                upload.assert_not_called()
                self.assertEqual(transport.call_args.args[0][-1], "sudo -n /srv/finalfm/ops/promote.py --secrets-preflight")

    def test_smtp_credentials_are_a_pair_and_fail_before_any_remote_action(self):
        smtp = {**VALUES, "FINALFM_SMTP_ADDR": "mail.example:587", "FINALFM_SMTP_FROM": "radio@example.invalid"}
        secrets.validate(smtp)
        secrets.validate({**smtp, "FINALFM_SMTP_USERNAME": "fixture-user", "FINALFM_SMTP_PASSWORD": "fixture-password"})
        for present, missing in (("FINALFM_SMTP_USERNAME", "FINALFM_SMTP_PASSWORD"),
                                 ("FINALFM_SMTP_PASSWORD", "FINALFM_SMTP_USERNAME")):
            with self.subTest(present=present), patch("sys.argv", ["deploy.py", "--secrets-only"]), \
                    patch.object(deploy, "encrypted_secrets", return_value=({**smtp, present: "fixture-private"}, "b" * 40)), \
                    patch.object(deploy, "configured_identity", return_value=(Path("fixture-key"), Path("fixture-hosts"), "ubuntu", "198.51.100.20")) as identity, \
                    patch.object(deploy, "verify_remote_tools"), \
                    patch.object(deploy, "remote_preflight", return_value={"provider_names": [], "selected_providers": []}), \
                    patch.object(deploy, "upload") as upload:
                with self.assertRaisesRegex(secrets.SecretError, missing) as caught:
                    deploy.main()
                self.assertNotIn("fixture-private", str(caught.exception))
                identity.assert_not_called()
                upload.assert_not_called()

    def test_managed_schema_accepts_only_the_canonical_gemini_name(self):
        with self.assertRaisesRegex(secrets.SecretError, "Unknown secret names: GOOGLE_API_KEY"):
            secrets.validate({**VALUES, "GOOGLE_API_KEY": "different-fixture"})

    def test_http_base_urls_require_exact_private_allowance_but_origins_stay_https(self):
        for base in ("ANTHROPIC_BASE_URL", "OPENAI_BASE_URL", "GEMINI_BASE_URL", "FINALFM_COMPATIBLE_BASE_URL"):
            for allowance in (None, "false", "true"):
                values = {**VALUES, base: "http://127.0.0.1:8080/v1"}
                if allowance is not None:
                    values["FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS"] = allowance
                with self.subTest(base=base, allowance=allowance):
                    if allowance == "true":
                        try:
                            secrets.validate(values)
                        except secrets.SecretError:
                            self.fail("Explicit private allowance rejected a base URL")
                    else:
                        with self.assertRaisesRegex(secrets.SecretError, base):
                            secrets.validate(values)
        for origin in ("FINALFM_PUBLIC_ORIGIN", "FINALFM_ALLOWED_ORIGINS"):
            with self.assertRaisesRegex(secrets.SecretError, origin):
                secrets.validate({**VALUES, "FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS": "true", origin: "http://localhost"})

    def test_installed_tool_mismatches_fail_before_registry_or_upload(self):
        with tempfile.TemporaryDirectory() as temporary:
            key = Path(temporary) / "identity"
            key.touch()
            hashes = deploy.expected_tool_hashes()
            self.assertIn("/srv/finalfm/ops/secret_files.py", hashes)
            for mismatch in hashes:
                raw = "\n".join(("0" * 64 if name == mismatch else digest) + "  " + name for name, digest in hashes.items())
                with self.subTest(tool=Path(mismatch).name), patch("sys.argv", ["deploy.py", "--secrets-only"]), \
                        patch.object(deploy, "encrypted_secrets", return_value=(VALUES, "b" * 40)), \
                        patch.object(deploy, "configured_identity", return_value=(key, key, "ubuntu", "198.51.100.20")), \
                        patch.object(deploy.subprocess, "run", return_value=result(raw)), \
                        patch.object(deploy, "remote_preflight") as registry, patch.object(deploy, "upload") as upload:
                    with self.assertRaisesRegex(secrets.SecretError, "Installed deployment tools differ"):
                        deploy.main()
                    registry.assert_not_called()
                    upload.assert_not_called()
            with patch.object(deploy.subprocess, "run", return_value=result("\n".join(
                    digest + "  " + name for name, digest in hashes.items()))):
                deploy.verify_remote_tools(key, key, "ubuntu")


class ImportReviewTests(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.root = Path(self.directory.name)
        (self.root / ".sops.yaml").write_text("creation_rules:\n  - age: age1fixture\n")
        self.output = self.root / "runtime.sops.env"
        self.encrypt = patch.object(importer.subprocess, "run", return_value=result("ciphertext-fixture\n"))
        self.command = self.encrypt.start()
        self.addCleanup(self.encrypt.stop)

    def test_import_maps_the_previously_effective_google_key_when_both_are_set(self):
        importer.encrypt_import({**VALUES, "GOOGLE_API_KEY": "effective-google-fixture"}, self.output, self.root, {})
        values = secrets.dotenv(self.command.call_args.kwargs["input"])
        self.assertEqual(values["GEMINI_API_KEY"], "effective-google-fixture")
        self.assertNotIn("GOOGLE_API_KEY", values)

    def test_interrupted_ciphertext_write_leaves_no_destination_or_temp_file(self):
        for operation in ("fsync", "rename"):
            with self.subTest(operation=operation), patch.object(importer.os, operation, side_effect=OSError("fixture interruption")):
                with self.assertRaises(OSError):
                    importer.encrypt_import(VALUES, self.output, self.root, {})
                self.assertFalse(self.output.exists())
                self.assertEqual([path.name for path in self.root.iterdir()], [".sops.yaml"])

    def test_ciphertext_is_complete_in_the_same_directory_before_atomic_rename(self):
        rename = os.rename
        def publish(source, destination):
            self.assertEqual(Path(source).parent, destination.parent)
            self.assertFalse(destination.exists())
            self.assertEqual(Path(source).read_text(), "ciphertext-fixture\n")
            return rename(source, destination)
        with patch.object(importer.os, "rename", side_effect=publish) as commit:
            importer.encrypt_import(VALUES, self.output, self.root, {})
        commit.assert_called_once()
        self.assertEqual(self.output.read_text(), "ciphertext-fixture\n")
        self.assertEqual(sorted(path.name for path in self.root.iterdir()), [".sops.yaml", "runtime.sops.env"])


class UploadReviewTests(unittest.TestCase):
    def setUp(self):
        hosts_patch = patch.object(deploy, "HOSTS_PATH", deploy.ROOT / "deployment/hosts.example.json")
        hosts_patch.start()
        self.addCleanup(hosts_patch.stop)

    def test_cleanup_failure_and_timeout_are_fatal_and_name_only_the_upload_path(self):
        with tempfile.TemporaryDirectory() as temporary:
            key = Path(temporary) / "identity"
            key.touch()
            receipt = json.dumps({"status": "deployed"})
            private = VALUES["GEMINI_API_KEY"]
            import subprocess
            cases = [(result(receipt), result(private, 1, private)),
                     (result(receipt), subprocess.TimeoutExpired("ssh", 30)),
                     (result(receipt, 74), result())]
            for responses in cases:
                with self.subTest(kind=type(responses[-1]).__name__), \
                        patch.object(deploy, "command", return_value="/tmp/rill-deploy.abc123"), \
                        patch.object(deploy.subprocess, "run", side_effect=responses), redirect_stdout(io.StringIO()):
                    with self.assertRaisesRegex(secrets.SecretError, "cleanup failed.*leftover path: /tmp/rill-deploy.abc123") as caught:
                        deploy.upload(None, None, key, key, "ubuntu", VALUES, "b" * 40)
                    self.assertNotIn(private, str(caught.exception))

    def test_payload_is_unlinked_before_parsing_including_on_parse_or_validation_failure(self):
        root = Path("/tmp/rill-deploy." + uuid.uuid4().hex[:6])
        root.mkdir(mode=0o700)
        self.addCleanup(shutil.rmtree, root)
        path = root / "secrets.json"
        load = json.load
        def read(stream):
            self.assertFalse(path.exists(), "plaintext upload still named when read")
            return load(stream)
        payload = {"files": secrets.render({**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": "fixture-token"}), "secrets_blob_id": "b" * 40}
        for raw, expected in ((json.dumps(payload), None), ("{broken", ValueError),
                              (json.dumps({**payload, "secrets_blob_id": "invalid"}), RuntimeError)):
            path.write_text(raw)
            path.chmod(0o600)
            with patch.object(p, "host_configuration", return_value={"ingress": "cloudflare-tunnel"}), \
                    patch.object(p.json, "load", side_effect=read), patch.object(p, "provider_preflight", return_value={
                    "provider_names": [], "selected_providers": []}):
                if expected:
                    with self.assertRaises(expected):
                        p.candidate_secrets(path)
                else:
                    self.assertEqual(p.candidate_secrets(path), payload)
            self.assertFalse(path.exists())

    def test_payload_is_gone_when_promotion_fails_before_staging(self):
        root = Path("/tmp/rill-deploy." + uuid.uuid4().hex[:6])
        root.mkdir(mode=0o700)
        self.addCleanup(shutil.rmtree, root)
        path, archive = root / "secrets.json", root / "release.tar.gz"
        archive.touch()
        path.write_text(json.dumps({"files": secrets.render({**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": "fixture-token"}), "secrets_blob_id": "b" * 40}))
        path.chmod(0o600)
        (root / "host.json").write_text(json.dumps(promote_test.HOST))
        (root / "host.json").chmod(0o644)
        def fail(*args):
            self.assertFalse(path.exists())
            raise OSError("fixture stage failure")
        with patch("sys.argv", ["promote.py", str(archive), "a" * 64, str(path)]), \
                patch.object(p.os, "geteuid", return_value=0), patch.object(p, "OPS", root), \
                patch.object(p, "CURRENT", root / "current"), patch.object(p, "RUNTIME", root / "runtime.env"), \
                patch.object(p, "provider_preflight", return_value={"provider_names": [], "selected_providers": []}), \
                patch.object(p, "stage", side_effect=fail):
            # main's umask is process-global; restore it for the rest of the suite.
            mask = os.umask(0o077)
            try:
                with self.assertRaisesRegex(OSError, "fixture stage failure"):
                    p.main()
            finally:
                os.umask(mask)
        self.assertFalse(path.exists())


class AtomicSelectionReviewTests(unittest.TestCase):
    def fixture(self):
        fixture = promote_test.SecretPromotionTests()
        fixture.setUp()
        self.addCleanup(fixture.doCleanups)
        return fixture

    def test_bootstrap_is_idempotent_and_preserves_the_legacy_pair_and_modes(self):
        mask = os.umask(0o077)
        try:
            fixture = self.fixture()
        finally:
            os.umask(mask)
        old = p.selected_link().resolve()
        p.initialize_selection()
        self.assertEqual(p.selected_link().resolve(), old)
        self.assertEqual(p.CURRENT.resolve(), fixture.previous)
        self.assertEqual(secrets.parse_files(p.current_secret_files()), fixture.old)
        self.assertEqual((old / "secrets").stat().st_mode & 0o777, 0o700)
        self.assertEqual(old.stat().st_mode & 0o777, 0o755)
        self.assertEqual(p.RUNTIME.stat().st_mode & 0o777, 0o600)

    @unittest.skipUnless(hasattr(os, "fork"), "requires process-death simulation")
    def test_initialize_selection_recovers_sigkill_after_root_mkdir(self):
        for root_name in ("selections", "secrets"):
            with self.subTest(root=root_name), tempfile.TemporaryDirectory() as temporary, ExitStack() as stack:
                root = Path(temporary)
                etc, release = root / "etc", root / "release"
                etc.mkdir(mode=0o700)
                release.mkdir()
                current = root / "current"
                current.symlink_to(release)
                for name, value in {"CURRENT": current, "RUNTIME": etc / "runtime.env",
                                    "OPS": root, "ROOT_UID": os.getuid()}.items():
                    stack.enter_context(patch.object(p, name, value))
                stack.enter_context(patch.object(p, "verify_release"))
                files = secrets.render(VALUES)
                for name, value in files.items():
                    if value is not None:
                        p.atomic_private(etc / name, value)
                interrupted = dict(zip(("selections", "secrets"), p.selection_roots()))[root_name]
                mkdir = Path.mkdir
                pid = os.fork()
                if pid == 0:
                    try:
                        os.umask(0o077)
                        def kill_after_mkdir(path, *args, **kwargs):
                            mkdir(path, *args, **kwargs)
                            if path == interrupted:
                                os.kill(os.getpid(), signal.SIGKILL)
                        with patch.object(Path, "mkdir", new=kill_after_mkdir):
                            p.initialize_selection()
                        os._exit(98)
                    except BaseException:
                        os._exit(99)
                _, status = os.waitpid(pid, 0)
                self.assertEqual(os.waitstatus_to_exitcode(status), -signal.SIGKILL)
                self.assertEqual(interrupted.stat().st_mode & 0o777, 0o700)
                self.assertEqual(list(interrupted.iterdir()), [])
                self.assertFalse(p.selected_link().exists())
                self.assertEqual(p.CURRENT.resolve(), release)
                self.assertEqual(p.current_secret_files(), files)
                p.initialize_selection()
                selection = p.selected_link().resolve()
                p.initialize_selection()
                self.assertEqual(p.selected_link().resolve(), selection)
                self.assertEqual(p.CURRENT.resolve(), release)
                self.assertEqual(p.current_secret_files(), files)
                self.assertEqual([path.stat().st_mode & 0o777 for path in p.selection_roots()], [0o755, 0o700])
                self.assertEqual(selection.stat().st_mode & 0o777, 0o755)

    def test_selection_root_repair_rejects_other_directory_states(self):
        for case in ("nonempty", "mode-0750", "mode-0777", "special-mode", "symlink", "wrong-owner"):
            with self.subTest(case=case), tempfile.TemporaryDirectory() as temporary, ExitStack() as stack:
                root = Path(temporary)
                etc = root / "etc"
                etc.mkdir(mode=0o700)
                selections = root / "selections"
                target = root / "target" if case == "symlink" else selections
                target.mkdir(mode=0o700)
                target.chmod({"mode-0750": 0o750, "mode-0777": 0o777, "special-mode": 0o2700}.get(case, 0o700))
                if case == "symlink":
                    selections.symlink_to(target)
                if case == "nonempty":
                    (selections / "unknown").touch()
                before = target.stat().st_mode
                for name, value in {"CURRENT": root / "current", "RUNTIME": etc / "runtime.env",
                                    "ROOT_UID": os.getuid() + (case == "wrong-owner")}.items():
                    stack.enter_context(patch.object(p, name, value))
                with self.assertRaisesRegex(RuntimeError, "Invalid deployment selection directory"):
                    p.prepare_selection(root / "release", {}, None)
                self.assertEqual(target.stat().st_mode, before)

    def test_real_configuration_preserves_protected_files_and_rejects_a_changed_alias(self):
        with tempfile.TemporaryDirectory() as temporary, ExitStack() as stack:
            root = Path(temporary)
            srv, etc, ops = (root / name for name in ("srv", "etc", "ops"))
            for directory in (srv, etc, ops):
                directory.mkdir()
            release = srv / "legacy"
            release.mkdir()
            current = srv / "current"
            current.symlink_to(release)
            unit = root / "finalfm.service"
            unit.write_text("fixture unit")
            (etc / "host.json").write_text(json.dumps(promote_test.HOST))
            (etc / "host.json").chmod(0o644)
            (ops / "maintenance.lock").touch()
            for name, value in {"CURRENT": current, "RUNTIME": etc / "runtime.env", "OPS": ops,
                                "UNIT": unit, "ROOT_UID": os.getuid()}.items():
                stack.enter_context(patch.object(p, name, value))
            stack.enter_context(patch.object(p, "verify_release"))
            values = {**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": "fixture-token"}
            for name, value in secrets.render(values).items():
                if value is not None:
                    p.atomic_private(etc / name, value)
            p.initialize_selection()
            before = CONFIGURATION()
            candidate = p.prepare_selection(release, secrets.render({**values, "OPENAI_API_KEY": "fixture-new"}), "b" * 40)
            expected = CONFIGURATION((candidate / "secrets").resolve())
            p.select(candidate, p.selected_link())
            self.assertEqual(CONFIGURATION(), expected)
            for path in (unit, ops / "maintenance.lock"):
                self.assertEqual(before[str(path)], expected[str(path)])
            p.RUNTIME.unlink()
            p.RUNTIME.symlink_to(root / "unexpected-runtime")
            with self.assertRaisesRegex(RuntimeError, "selection aliases"):
                CONFIGURATION()

    def test_durable_state_retains_both_secret_pairs_without_projection_links(self):
        fixture = self.fixture()
        p.promote(fixture.candidate, fixture.secrets)
        state = p.slot_state.read_state(fixture.root)
        p.previous_link().unlink()
        (fixture.root / 'slots/blue').unlink()
        p.cleanup_selections()
        # Recovery must not depend on aliases having caught up with truth.
        for descriptor, expected in ((state, fixture.new), (state['previous'], fixture.old)):
            pair = Path(descriptor['selection'])
            files = {name: p.private_file(pair / 'secrets' / name, optional=True, **p.file_policy(name))
                     for name in secrets.FILES}
            self.assertEqual(secrets.parse_files(files), expected)
            self.assertEqual(json.loads((pair / 'release-secrets.json').read_text())['artifact_sha256'],
                             (pair / 'release').resolve().name)
        self.assertEqual(len(list(p.selection_roots()[0].iterdir())), 2)


class BackupSelectionReviewTests(unittest.TestCase):
    def test_backup_reads_both_files_from_one_directory_even_if_selection_changes(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            first, second, selected = root / "first", root / "second", root / "selected"
            config = {"bucket": "rill-fixture", "region": "us-east-1", "expected_account_id": "123456789012",
                      "expected_principal_arn": "arn:aws:iam::123456789012:user/fixture"}
            for directory, key in ((first, "first-fixture"), (second, "second-fixture")):
                directory.mkdir(mode=0o700)
                (directory / "backup-s3.json").write_text(json.dumps(config))
                (directory / "aws-backup-credentials").write_text("[finalfm-backup]\naws_access_key_id=" + key + "\naws_secret_access_key=fixture\n")
                for path in directory.iterdir():
                    path.chmod(0o600)
            selected.symlink_to(first)
            paths = replace(s3_backup.Paths(), config=selected / "backup-s3.json", credentials=selected / "aws-backup-credentials")
            private_read = s3_backup.private_read
            def read(path, limit):
                value = private_read(path, limit)
                if path.name == "backup-s3.json":
                    selected.unlink()
                    selected.symlink_to(second)
                return value
            with patch.object(s3_backup, "ROOT_UID", os.getuid()), patch.object(s3_backup, "private_read", side_effect=read):
                _, credentials = s3_backup.settings(paths)
            self.assertIn(b"first-fixture", credentials)
            self.assertNotIn(b"second-fixture", credentials)
