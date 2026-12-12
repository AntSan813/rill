from contextlib import redirect_stderr, redirect_stdout
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import deploy
import deploy_test
from deploy_test import VALUES, result
import import_server_secrets as importer
import promote
import secret_files as secrets


class SchemaTests(unittest.TestCase):
    def test_import_reads_handwritten_systemd_values_without_shell_word_splitting(self):
        raw = ('; operator comment\n# another comment\n'
               'FINALFM_SMTP_FROM=   Rill  "News" <radio@example.invalid>   \n'
               'FINALFM_SMTP_USERNAME=fixture\\ user\n'
               'FINALFM_SMTP_PASSWORD="  fixture \\$ \\` \\q \\\\ \\\"  "  \n'
               "GEMINI_API_KEY='  literal \\ $HOME  '  \n")
        values = secrets.parse_files({"runtime.env": raw, "aws-backup-credentials": None, "backup-s3.json": None})
        self.assertEqual(values["FINALFM_SMTP_FROM"], 'Rill  "News" <radio@example.invalid>')
        self.assertEqual(values["FINALFM_SMTP_USERNAME"], "fixture user")
        self.assertEqual(values["FINALFM_SMTP_PASSWORD"], '  fixture $ ` \\q \\ "  ')
        self.assertEqual(values["GEMINI_API_KEY"], '  literal \\ $HOME  ')
        self.assertEqual(secrets.parse_files(secrets.render(values)), values)

    def test_literal_dotenv_roundtrip_does_not_expand_or_drop_punctuation(self):
        value = ' fixture $HOME ${TOKEN} `command` # semi; equals= slash\\ quote" '
        values = {**VALUES, "GEMINI_API_KEY": value}
        self.assertEqual(secrets.dotenv("".join(name + "=" + item + "\n" for name, item in values.items())), values)
        self.assertEqual(secrets.parse_files(secrets.render(values)), values)

    def test_required_formats_and_groups_reject_bad_values_without_echoing_them(self):
        cases = [("FINALFM_PUBLIC_ORIGIN", "http://fixture.invalid"), ("FINALFM_PUBLIC_ORIGIN", "https://fixture.invalid/"),
                 ("FINALFM_ALLOWED_ORIGINS", "https://fixture.invalid,http://other.invalid"),
                 ("FINALFM_REFRESH_INTERVAL", "tomorrow"), ("FINALFM_SMTP_ADDR", "mail.example"),
                 ("FINALFM_SMTP_ADDR", "mail.example:99999"), ("FINALFM_SMTP_TLS", "none"),
                 ("GEMINI_API_KEY", "private\nvalue")]
        for name, value in cases:
            with self.subTest(name=name, kind="format"):
                with self.assertRaises(secrets.SecretError) as caught:
                    secrets.validate({**VALUES, name: value})
                self.assertNotIn(value, str(caught.exception))
        with self.assertRaisesRegex(secrets.SecretError, "AWS_SECRET_ACCESS_KEY"):
            secrets.validate({**VALUES, "AWS_ACCESS_KEY_ID": "fake-only"})
        with self.assertRaisesRegex(secrets.SecretError, "FINALFM_SMTP_FROM"):
            secrets.validate({**VALUES, "FINALFM_SMTP_ADDR": "mail.example:587"})
        valid = {**VALUES, "FINALFM_SMTP_ADDR": "[::1]:587", "FINALFM_SMTP_FROM": "Rill <fixture@example.invalid>",
                 "FINALFM_SMTP_TLS": "starttls"}
        self.assertEqual(secrets.validate(valid), valid)

    def test_selected_explicit_provider_keys_are_required_including_custom_entries(self):
        for provider, variable in [("anthropic", "ANTHROPIC_API_KEY"), ("openai", "OPENAI_API_KEY"),
                                   ("3p-provider", "FINALFM_PROVIDER_KEY_3P_PROVIDER")]:
            with self.subTest(provider=provider):
                values = {**VALUES, "FINALFM_TEXT_PROVIDER": provider}
                with self.assertRaisesRegex(secrets.SecretError, variable):
                    secrets.validate(values)
                secrets.validate({**values, variable: "fixture"}, [variable] if variable.startswith("FINALFM_PROVIDER_KEY_") else [])
        values = {name: value for name, value in VALUES.items() if name != "GEMINI_API_KEY"}
        with self.assertRaisesRegex(secrets.SecretError, "GEMINI_API_KEY"):
            secrets.validate({**values, "FINALFM_TEXT_PROVIDER": "gemini"})
        secrets.validate({**values, "FINALFM_TEXT_PROVIDER": "gemini", "GEMINI_API_KEY": "fixture"})

    def test_provider_id_mapping_matches_go_and_rejects_invalid_names(self):
        for identifier, variable in [("gemini", "GEMINI_API_KEY"), ("openai-compatible", "FINALFM_COMPATIBLE_API_KEY"),
                                     ("3p-provider", "FINALFM_PROVIDER_KEY_3P_PROVIDER"), ("custom-a", "FINALFM_PROVIDER_KEY_CUSTOM_A")]:
            self.assertEqual(secrets.provider_variable(identifier), variable)
        for identifier in ("a_b", "-a", "a-", "a--b", "A", "a" * 81):
            with self.assertRaises(secrets.SecretError):
                secrets.provider_variable(identifier)


@unittest.skipUnless(shutil.which("sops") and shutil.which("age-keygen"), "SOPS and age-keygen required")
class ImportTests(unittest.TestCase):
    def setUp(self):
        deploy_test.SOPSDeploymentTests.setUp(self)
        hosts_patch = patch.object(deploy, "HOSTS_PATH", deploy.ROOT / "deployment/hosts.example.json")
        hosts_patch.start()
        self.addCleanup(hosts_patch.stop)

    def test_fake_server_files_import_to_ciphertext_without_database_or_admin_bootstrap_secrets(self):
        self.path.unlink()
        server = self.root / "server/etc/finalfm"
        server.mkdir(parents=True)
        values = {**VALUES, "AWS_ACCESS_KEY_ID": "AKIAFAKE", "AWS_SECRET_ACCESS_KEY": "fake-aws-secret-value",
                  "FINALFM_BACKUP_S3_BUCKET": "rill-fixture", "FINALFM_BACKUP_S3_REGION": "us-east-1",
                  "FINALFM_BACKUP_S3_ACCOUNT_ID": "123456789012",
                  "FINALFM_BACKUP_S3_PRINCIPAL_ARN": "arn:aws:iam::123456789012:user/fixture"}
        for name, content in secrets.render(values).items():
            if content is not None:
                (server / name).write_text(content)
                (server / name).chmod(0o600)
        (server / "admin-account.json").write_text('{"password":"retired-admin-fixture"}')
        out, err = io.StringIO(), io.StringIO()
        actual = subprocess.run
        with patch.object(promote, "RUNTIME", server / "runtime.env"), patch.object(promote, "ROOT_UID", os.getuid()):
            files = promote.current_secret_files()
        exported = secrets.parse_files(files)
        self.assertEqual(exported, values)
        with patch.object(importer.subprocess, "run", wraps=actual) as commands, redirect_stdout(out), redirect_stderr(err):
            missing = importer.encrypt_import(exported, self.path, self.root, self.env)
        self.assertEqual(missing, [])
        self.assertNotIn(VALUES["GEMINI_API_KEY"], self.path.read_text())
        self.assertNotIn("fake-aws-secret-value", self.path.read_text())
        self.assertNotIn("retired-admin-fixture", self.path.read_text())
        self.assertTrue(all(VALUES["GEMINI_API_KEY"] not in repr(call.args) for call in commands.call_args_list))
        self.assertIn(VALUES["GEMINI_API_KEY"], commands.call_args.kwargs["input"])
        self.assertNotIn(VALUES["GEMINI_API_KEY"], out.getvalue() + err.getvalue())
        decoded = subprocess.run(["sops", "--decrypt", "--config", "/dev/null", "--input-type", "dotenv", "--output-type", "dotenv", str(self.path)],
                                 env=self.env, capture_output=True, text=True, check=True)
        self.assertEqual(secrets.dotenv(decoded.stdout), values)
        self.assertEqual({path.name for path in self.root.iterdir()}, {"server", "deployment", "age.key", ".sops.yaml"})

    def test_missing_required_names_are_reported_after_encryption_and_google_alias_is_normalized(self):
        self.path.unlink()
        values = {key: value for key, value in VALUES.items() if key not in {"GEMINI_API_KEY", "FINALFM_PUBLIC_ORIGIN"}}
        values.update(FINALFM_TEXT_PROVIDER="openai", GOOGLE_API_KEY="fake-google-alias")
        missing = importer.encrypt_import(values, self.path, self.root, self.env)
        self.assertEqual(missing, ["FINALFM_PUBLIC_ORIGIN", "OPENAI_API_KEY"])
        decoded = subprocess.run(["sops", "--decrypt", "--config", "/dev/null", "--input-type", "dotenv", "--output-type", "dotenv", str(self.path)],
                                 env=self.env, capture_output=True, text=True, check=True)
        self.assertEqual(secrets.dotenv(decoded.stdout)["GEMINI_API_KEY"], "fake-google-alias")
        self.assertNotIn("GOOGLE_API_KEY", secrets.dotenv(decoded.stdout))

    def test_failed_encryption_writes_no_file_and_never_echoes_tool_output(self):
        self.path.unlink()
        secret = VALUES["GEMINI_API_KEY"]
        out, err = io.StringIO(), io.StringIO()
        with patch.object(importer.subprocess, "run", return_value=result(secret, 1, secret)), redirect_stdout(out), redirect_stderr(err):
            with self.assertRaises(secrets.SecretError) as caught:
                importer.encrypt_import(VALUES, self.path, self.root, self.env)
        self.assertNotIn(secret, str(caught.exception) + out.getvalue() + err.getvalue())
        self.assertFalse(self.path.exists())

    def test_existing_ciphertext_is_never_replaced(self):
        original = self.path.read_bytes()
        with patch.object(importer.subprocess, "run") as encrypt:
            with self.assertRaisesRegex(secrets.SecretError, "Refusing to replace"):
                importer.encrypt_import(VALUES, self.path, self.root, self.env)
            encrypt.assert_not_called()
        self.assertEqual(self.path.read_bytes(), original)

    def test_remote_export_uses_fixed_command_and_captures_plaintext(self):
        key = self.root / "identity"
        key.touch()
        with patch.object(importer.subprocess, "run", return_value=result(json.dumps(VALUES))) as transport, \
                redirect_stdout(io.StringIO()) as out, redirect_stderr(io.StringIO()) as err:
            self.assertEqual(importer.export_server(key, key, "ubuntu"), VALUES)
        self.assertEqual(transport.call_args.args[0][-1], "sudo -n /srv/finalfm/ops/promote.py --export-secrets")
        self.assertTrue(transport.call_args.kwargs["capture_output"])
        self.assertNotIn(VALUES["GEMINI_API_KEY"], repr(transport.call_args.args) + out.getvalue() + err.getvalue())
