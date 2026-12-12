"""Temporal deployment regressions using private local fixtures only."""

from contextlib import redirect_stderr, redirect_stdout
import io
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import deploy_test
from deploy_test import VALUES
import import_server_secrets as importer
import promote as p
import promote_test
import secret_files as secrets


CONFIGURATION = p.configuration
PASSWORD = "private-fixture-temporal-password-20261016"
TEMPORAL = {
    "FINALFM_TEMPORAL_ENABLED": "true",
    "FINALFM_TEMPORAL_ADDRESS": "127.0.0.1:7233",
    "FINALFM_TEMPORAL_NAMESPACE": "rill",
    "FINALFM_TEMPORAL_TASK_QUEUE": "rill-workflows-v1",
    "FINALFM_TEMPORAL_TLS": "false",
    "FINALFM_TEMPORAL_POSTGRES_PASSWORD": PASSWORD,
}


class TemporalSchemaTests(unittest.TestCase):
    def test_production_deadline_roundtrips_as_a_duration(self):
        name = "FINALFM_TEMPORAL_PRODUCTION_DEADLINE"
        for duration in ("6h", "45m", "1h30m", "2.5s"):
            values = {**VALUES, **TEMPORAL, name: duration}
            with self.subTest(duration=duration):
                self.assertEqual(secrets.validate(values), values)
                files = secrets.render(values)
                self.assertIn(name + '="' + duration + '"\n', files["runtime.env"])
                self.assertEqual(secrets.parse_files(files), values)
        # The application refuses a zero deadline at startup, so validation must too.
        for duration in ("tomorrow", "6", "1d", "1h 30m", "-1h", "1e3s", "0", "0s", "0h", "0m0s"):
            with self.subTest(duration=duration):
                with self.assertRaisesRegex(secrets.SecretError, name) as caught:
                    secrets.validate({**VALUES, **TEMPORAL, name: duration})
                self.assertNotIn(duration, str(caught.exception))

    def test_optional_password_is_separate_from_runtime_and_s3(self):
        values = {**VALUES, **TEMPORAL}
        self.assertEqual(secrets.missing_names(values), [])
        self.assertEqual(secrets.validate(values), values)
        files = secrets.render(values)
        self.assertEqual(files[secrets.TEMPORAL_PASSWORD_FILE], PASSWORD + "\n")
        self.assertNotIn(PASSWORD, files["runtime.env"])
        self.assertNotIn("FINALFM_TEMPORAL_POSTGRES_PASSWORD", files["runtime.env"])
        self.assertIsNone(files["aws-backup-credentials"])
        self.assertIsNone(files["backup-s3.json"])
        self.assertEqual(secrets.parse_files(files), values)

    def test_existing_three_file_installs_roundtrip_without_temporal(self):
        files = {name: value for name, value in secrets.render(VALUES).items() if name in secrets.LEGACY_FILES}
        self.assertEqual(secrets.parse_files(files), VALUES)
        self.assertIsNone(secrets.render(VALUES)[secrets.TEMPORAL_PASSWORD_FILE])
        self.assertEqual(secrets.missing_names(VALUES), [])
        with self.assertRaises(secrets.SecretError):
            secrets.parse_files({**files, "unregistered-secret": PASSWORD})
        with self.assertRaises(secrets.SecretError):
            secrets.parse_files({name: value for name, value in files.items() if name != "runtime.env"})

    def test_password_file_roundtrip_and_unsafe_template_characters_fail_before_render(self):
        password = "URL-safe-fixture_password-with-256-bit-token-shape"
        values = {**VALUES, "FINALFM_TEMPORAL_POSTGRES_PASSWORD": password}
        secrets.validate(values)
        files = secrets.render(values)
        self.assertEqual(files[secrets.TEMPORAL_PASSWORD_FILE], password + "\n")
        self.assertEqual(secrets.parse_files(files), values)
        for raw in (PASSWORD, PASSWORD + "\n\n", "\n"):
            with self.subTest(format=raw.count("\n")), self.assertRaises(secrets.SecretError) as caught:
                secrets.parse_files({**files, secrets.TEMPORAL_PASSWORD_FILE: raw})
            self.assertNotIn(PASSWORD, str(caught.exception))
        for char in ('"', "'", "\\", " ", "\t", "$", "`", "+", "/", "="):
            unsafe = PASSWORD + char + "private"
            with self.subTest(character=repr(char)), self.assertRaises(secrets.SecretError) as caught:
                secrets.validate({**values, "FINALFM_TEMPORAL_POSTGRES_PASSWORD": unsafe})
            self.assertNotIn(unsafe, str(caught.exception))

    def test_enabled_client_requires_configuration_and_safe_transport(self):
        for missing in ("FINALFM_TEMPORAL_ADDRESS", "FINALFM_TEMPORAL_NAMESPACE"):
            values = {**VALUES, "FINALFM_TEMPORAL_ENABLED": "true"}
            with self.subTest(missing=missing), self.assertRaisesRegex(secrets.SecretError, missing):
                secrets.validate(values)
        for overrides in (
            {"FINALFM_TEMPORAL_ADDRESS": "private-host.example:7233"},
            {"FINALFM_TEMPORAL_API_KEY": PASSWORD},
            {"FINALFM_TEMPORAL_ADDRESS": "private-host.example:99999"},
            {"FINALFM_TEMPORAL_POSTGRES_PASSWORD": "private-short"},
            {"FINALFM_TEMPORAL_ENABLED": "private-not-a-boolean"},
        ):
            with self.subTest(names=sorted(overrides)), self.assertRaises(secrets.SecretError) as caught:
                secrets.validate({**VALUES, **TEMPORAL, **overrides})
            self.assertNotIn(PASSWORD, str(caught.exception))
            for value in overrides.values():
                self.assertNotIn(value, str(caught.exception))
        secrets.validate({**VALUES, **TEMPORAL, "FINALFM_TEMPORAL_ADDRESS": "[::1]:7233"})
        secrets.validate({**VALUES, **TEMPORAL, "FINALFM_TEMPORAL_ADDRESS": "private-host.example:7233",
                          "FINALFM_TEMPORAL_TLS": "true"})
        self.assertEqual(secrets.validate({**VALUES, "FINALFM_TEMPORAL_ENABLED": "false"})["FINALFM_TEMPORAL_ENABLED"], "false")


class TemporalPromotionTests(unittest.TestCase):
    execute = promote_test.PromotionTests.execute
    command = promote_test.PromotionTests.command

    def setUp(self):
        promote_test.SecretPromotionTests.setUp(self)
        # Production always uses GID1000. Unit fixtures may run under another
        # unprivileged CI identity; they verify the same policy with that GID.
        self.assertEqual(p.TEMPORAL_GID, 1000)
        self.stack.enter_context(patch.object(p, "TEMPORAL_GID", os.getgid()))

    def install_password(self):
        values = {**self.new, **TEMPORAL}
        p.promote(self.candidate, {**self.secrets, "files": secrets.render(values)})
        return values, p.managed_paths()[secrets.TEMPORAL_PASSWORD_FILE]

    def test_promotion_keeps_existing_secrets_private_and_password_readable_to_container_group(self):
        values, password = self.install_password()
        self.assertEqual(password.read_text(), PASSWORD + "\n")
        self.assertEqual(password.stat().st_uid, os.getuid())
        self.assertEqual(password.stat().st_gid, os.getgid())
        self.assertEqual(password.stat().st_mode & 0o777, 0o440)
        self.assertEqual(password.parent.stat().st_mode & 0o777, 0o700)
        self.assertEqual(p.RUNTIME.stat().st_mode & 0o777, 0o600)
        self.assertEqual((p.OPS / "secrets-hmac.key").stat().st_mode & 0o777, 0o600)
        self.assertEqual(secrets.parse_files(p.current_secret_files()), values)
        self.assertNotIn(PASSWORD, p.RUNTIME.read_text())
        self.assertEqual((self.etc / secrets.TEMPORAL_PASSWORD_FILE).resolve(), password)

    def test_existing_three_file_aliases_migrate_without_changing_current_values(self):
        alias = self.etc / secrets.TEMPORAL_PASSWORD_FILE
        alias.unlink()
        old_selection = p.selected_link().resolve()
        p.selection_layout()
        self.assertEqual(secrets.parse_files(p.current_secret_files()), self.old)
        self.assertEqual(p.selected_link().resolve(), old_selection)
        p.promote(self.candidate, {**self.secrets, "files": secrets.render(self.old)})
        self.assertEqual(secrets.parse_files(p.current_secret_files()), self.old)
        self.assertTrue(alias.is_symlink())
        self.assertFalse(alias.exists())

    def test_optional_alias_migration_refuses_an_unexpected_real_file(self):
        alias = self.etc / secrets.TEMPORAL_PASSWORD_FILE
        alias.unlink()
        alias.write_text("unrelated-file")
        with self.assertRaisesRegex(RuntimeError, "aliases"):
            p.promote(self.candidate, self.secrets)
        self.assertEqual(alias.read_text(), "unrelated-file")

    def test_configuration_rechecks_password_mode_group_parent_and_hash(self):
        _, password = self.install_password()
        p.atomic_private(p.managed_paths()[secrets.CLOUDFLARE_TOKEN_FILE], "fixture-token\n")
        unit = self.etc.parent / "fixture.service"
        unit.write_text("fictional service")
        (p.OPS / "maintenance.lock").touch()
        self.stack.enter_context(patch.object(p, "UNIT", unit))
        self.config.side_effect = CONFIGURATION
        baseline = p.configuration()
        password.chmod(0o600)
        password.write_text(PASSWORD + "-changed\n")
        password.chmod(0o440)
        self.assertNotEqual(p.configuration(), baseline)
        self.assertNotEqual(p.configuration()[str(self.etc / secrets.TEMPORAL_PASSWORD_FILE) + ":sha256"],
                            baseline[str(self.etc / secrets.TEMPORAL_PASSWORD_FILE) + ":sha256"])
        password.chmod(0o600)
        password.write_text(PASSWORD + "\n")
        with self.assertRaises(RuntimeError):
            p.configuration()
        password.chmod(0o440)
        with patch.object(p, "TEMPORAL_GID", os.getgid() + 1), self.assertRaises(RuntimeError):
            p.configuration()
        password.parent.chmod(0o750)
        try:
            with self.assertRaises(RuntimeError):
                p.configuration()
        finally:
            password.parent.chmod(0o700)
        self.assertEqual(p.configuration(), baseline)

    def test_failed_candidate_keeps_previous_slot_and_private_secret_values(self):
        values = {**self.new, **TEMPORAL}
        self.web.side_effect = promote_test.fail_release(self.candidate, RuntimeError("candidate-failed"))
        with self.assertRaises(RuntimeError):
            p.promote(self.candidate, {**self.secrets, "files": secrets.render(values)})
        self.web.assert_any_call("http://127.0.0.1:8769", self.candidate, "finalfm@green.service")
        self.assertEqual(self.web.call_args.args, (p.LOCAL_ORIGIN, self.previous, "finalfm@blue.service"))
        self.assertEqual(p.slot_state.live_slot(p.CURRENT.parent), "blue")
        self.assertEqual(p.UPSTREAM.read_text(), p.slot_state.upstream_text("blue"))
        self.assertEqual(p.selected_link().resolve(), self.old_selection)
        self.assertEqual(secrets.parse_files(p.current_secret_files()), self.old)
        self.assertFalse((self.etc / secrets.TEMPORAL_PASSWORD_FILE).exists())
        self.assertEqual(p.RUNTIME.stat().st_mode & 0o777, 0o600)
        self.assertFalse(any(call.args[:2] == ("systemctl", "stop") and
                             ("finalfm@blue.service" in call.args or "nginx.service" in call.args)
                             for call in self.run.call_args_list))


@unittest.skipUnless(shutil.which("sops") and shutil.which("age-keygen"), "SOPS and age-keygen required")
class TemporalEncryptedImportTests(unittest.TestCase):
    setUp = deploy_test.SOPSDeploymentTests.setUp

    def test_import_preserves_separate_password_in_ciphertext_without_arguments_or_output_leak(self):
        self.path.unlink()
        values = {**VALUES, **TEMPORAL}
        out, err = io.StringIO(), io.StringIO()
        actual = subprocess.run
        with patch.object(importer.subprocess, "run", wraps=actual) as calls, redirect_stdout(out), redirect_stderr(err):
            self.assertEqual(importer.encrypt_import(values, self.path, self.root, self.env), [])
        self.assertNotIn(PASSWORD, self.path.read_text() + repr([call.args for call in calls.call_args_list]) + out.getvalue() + err.getvalue())
        decoded = subprocess.run(["sops", "--decrypt", "--config", "/dev/null", "--input-type", "dotenv", "--output-type", "dotenv", str(self.path)],
                                 env=self.env, capture_output=True, text=True, check=True)
        self.assertEqual(secrets.dotenv(decoded.stdout), values)
