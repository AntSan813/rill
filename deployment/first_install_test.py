from contextlib import ExitStack, redirect_stdout
import io
import json
import os
from pathlib import Path
import shutil
import tempfile
import unittest
import uuid
from unittest.mock import patch

import promote as p
import secret_files
from deploy_test import VALUES

ORIGINAL_STAGE = p.stage


class FirstInstallTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.app, self.etc, self.ops = (self.root / name for name in ("srv", "etc", "ops"))
        self.data = self.root / "empty-data"
        self.digest = "a" * 64
        for path in (self.app, self.etc, self.ops, self.data):
            path.mkdir()
        self.release = self.app / "releases" / self.digest
        self.release.mkdir(parents=True)
        (self.ops / "maintenance.lock").touch()
        self.archive = self.root / "release.tar.gz"
        self.archive.write_bytes(b"fixture archive; staging verification is asserted separately")
        self.secrets = {"files": secret_files.render(VALUES), "secrets_blob_id": "b" * 40}
        for name, value in {"CURRENT": self.app / "current", "RUNTIME": self.etc / "runtime.env",
                            "OPS": self.ops, "DATA": self.data, "ROOT_UID": os.getuid(),
                            "RELEASES": self.release.parent, "ARCHIVES": self.app / "artifacts"}.items():
            self.stack.enter_context(patch.object(p, name, value))
        p.ARCHIVES.mkdir()
        self.stack.enter_context(patch.object(p.os, "geteuid", return_value=0))
        self.stopped = self.stack.enter_context(patch.object(p.recovery, "check_service_stopped"))
        self.stack.enter_context(patch.object(p.recovery, "check_writers_exited"))
        self.stage = self.stack.enter_context(patch.object(p, "stage", return_value=self.release))
        self.run = self.stack.enter_context(patch.object(p, "run"))

    def test_empty_first_install_uses_promotion_staging_and_first_immutable_selection(self):
        receipt = p.first_install(self.archive, self.digest, self.secrets)
        self.stage.assert_called_once_with(self.archive, self.digest)
        self.assertEqual(receipt["status"], "first_installed")
        self.assertFalse(receipt["services_started"])
        self.assertFalse(receipt["data_restored"])
        self.assertEqual(p.CURRENT.resolve(), self.release)
        self.assertEqual(p.current_secret_files(), self.secrets["files"])
        self.assertEqual((self.etc / "runtime.env").resolve().stat().st_mode & 0o777, 0o600)
        self.assertFalse((self.data / p.recovery.DATABASE).exists())
        self.assertFalse(p.previous_link().exists())
        p.selection_layout()
        self.run.assert_not_called()
        self.assertEqual([c.args[0] for c in self.stopped.call_args_list], list(p.slot_state.app_services()))
        saved = json.loads((self.ops / "last-first-install.json").read_text())
        self.assertEqual(saved, receipt)
        self.assertNotIn(VALUES["GEMINI_API_KEY"], json.dumps(saved))

    def test_bootstrapped_first_install_pins_blue_without_requiring_runtime_directory(self):
        upstream = self.root / "upstream.conf"
        upstream.write_text(p.slot_state.upstream_text("blue"))
        operator = self.root / "not-created-until-service-start/operator.sock"
        template = self.root / "finalfm@.service"
        template.touch()
        with patch.object(p, "SLOT_UNIT", template), patch.object(p, "UPSTREAM", upstream), patch.object(p, "OPERATOR", operator):
            receipt = p.first_install(self.archive, self.digest, self.secrets)
        self.assertEqual(receipt["status"], "first_installed")
        self.assertEqual(p.slot_state.live_slot(self.app), "blue")
        self.assertEqual((self.app / "slots/blue").resolve(), p.selected_link().resolve())
        self.assertFalse(operator.parent.exists())
        self.run.assert_not_called()

    def test_non_root_refuses_without_mutation(self):
        with patch.object(p.os, "geteuid", return_value=1000), \
                self.assertRaisesRegex(p.PromotionRefused, "as root"):
            p.first_install(self.archive, self.digest, self.secrets)
        self.stage.assert_not_called()
        self.assertFalse((self.ops / "last-first-install.json").exists())

    def test_existing_or_dangling_current_selection_database_or_secrets_refuse(self):
        for path in (p.CURRENT, p.selected_link(), p.previous_link(), self.data / p.recovery.DATABASE,
                     self.etc / "runtime.env", self.etc / secret_files.CLOUDFLARE_TOKEN_FILE):
            with self.subTest(path=path.name):
                path.symlink_to(self.root / "absent")
                with self.assertRaisesRegex(p.PromotionRefused, "requires no current"):
                    p.first_install(self.archive, self.digest, self.secrets)
                self.stage.assert_not_called()
                self.assertTrue(path.is_symlink())
                path.unlink()
        self.run.assert_not_called()

    def test_previous_success_refuses_another_first_install(self):
        p.first_install(self.archive, self.digest, self.secrets)
        self.stage.reset_mock()
        with self.assertRaisesRegex(p.PromotionRefused, "requires no current"):
            p.first_install(self.archive, self.digest, self.secrets)
        self.stage.assert_not_called()
        self.assertEqual(p.CURRENT.resolve(), self.release)

    def test_live_target_refusal_precedes_staging(self):
        self.stopped.side_effect = RuntimeError("Stop the managed service")
        with self.assertRaisesRegex(RuntimeError, "Stop the managed service"):
            p.first_install(self.archive, self.digest, self.secrets)
        self.stage.assert_not_called()
        self.assertFalse(p.CURRENT.exists())
        self.run.assert_not_called()

    def test_lock_contention_prevents_every_install_mutation(self):
        with p.recovery.maintenance_lock(self.ops / "maintenance.lock", self.data), \
                self.assertRaisesRegex(RuntimeError, "holds the lock"):
            p.first_install(self.archive, self.digest, self.secrets)
        self.stage.assert_not_called()
        self.assertFalse(p.CURRENT.exists())

    def test_outer_maintenance_lock_is_reused_explicitly(self):
        with p.recovery.maintenance_lock(self.ops / "maintenance.lock", self.data):
            self.assertEqual(p.first_install(self.archive, self.digest, self.secrets, lock=False)["status"],
                             "first_installed")

    def test_interruption_leaves_detectable_failed_receipt_and_never_starts(self):
        self.stage.side_effect = InterruptedError("fixture interrupted transport")
        with self.assertRaises(InterruptedError) as caught:
            p.first_install(self.archive, self.digest, self.secrets)
        receipt = json.loads((self.ops / "last-first-install.json").read_text())
        self.assertEqual(receipt["status"], "first_install_failed")
        self.assertEqual(receipt, caught.exception.deployment_receipt)
        self.assertFalse(p.CURRENT.exists())
        self.run.assert_not_called()

    def test_bad_release_checksum_is_rejected_by_the_promotion_stager(self):
        self.release.rmdir()
        # Restore the actual staging implementation for this negative control.
        with patch.object(p, "stage", ORIGINAL_STAGE), \
                self.assertRaisesRegex(p.PromotionRefused, "checksum differs"):
            p.first_install(self.archive, self.digest, self.secrets)
        self.assertFalse(p.CURRENT.exists())
        self.assertEqual(list(p.RELEASES.iterdir()), [])
        self.run.assert_not_called()

    def test_interrupted_selection_cannot_be_treated_as_an_empty_target(self):
        selections, _secrets = p.selection_roots()
        selections.mkdir()
        (selections / ("c" * 32)).mkdir()
        with self.assertRaisesRegex(p.PromotionRefused, "unfinished first-install selection"):
            p.first_install(self.archive, self.digest, self.secrets)
        self.stage.assert_not_called()

    def test_cli_uses_explicit_first_install_and_consumes_secret_upload(self):
        archive = Path("/tmp/rill-deploy.aBc123/release.tar.gz")
        old_umask = os.umask(0o077)
        self.addCleanup(os.umask, old_umask)
        with patch.object(p.sys, "argv", ["promote.py", "--first-install", str(archive), self.digest,
                                         "/tmp/rill-deploy.aBc123/secrets.json"]), \
                patch.object(p, "candidate_secrets", return_value=self.secrets) as consume, \
                patch.object(p, "first_install", return_value={"status": "first_installed"}) as install, \
                patch.object(Path, "is_file", return_value=True), redirect_stdout(io.StringIO()) as out:
            p.main()
        consume.assert_called_once_with(Path("/tmp/rill-deploy.aBc123/secrets.json"), first_install=True)
        install.assert_called_once_with(archive, self.digest, self.secrets)
        self.assertEqual(json.loads(out.getvalue()), {"status": "first_installed"})


class FirstInstallSecretTests(unittest.TestCase):
    def setUp(self):
        self.directory = Path("/tmp/rill-deploy." + uuid.uuid4().hex[:6])
        self.directory.mkdir(mode=0o700)
        self.addCleanup(shutil.rmtree, self.directory)
        self.path = self.directory / "secrets.json"
        self.registry = {"provider_names": ["FINALFM_PROVIDER_KEY_CUSTOM"], "selected_providers": ["custom"]}
        self.values = {**VALUES, "FINALFM_PROVIDER_KEY_CUSTOM": "fixture-custom-secret", "CLOUDFLARE_TUNNEL_TOKEN": "fixture-token"}

    def write(self, payload):
        self.path.write_text(json.dumps(payload))
        self.path.chmod(0o600)

    def payload(self):
        return {"files": secret_files.render(self.values), "secrets_blob_id": "b" * 40,
                "provider_preflight": self.registry}

    def test_first_install_uses_source_registry_without_reading_nonexistent_target_database(self):
        self.write(self.payload())
        with patch.object(p, "provider_preflight", side_effect=AssertionError("No target database")), \
                patch.object(p, "host_configuration", return_value={"ingress": "cloudflare-tunnel"}):
            result = p.candidate_secrets(self.path, first_install=True)
        self.assertEqual(result, {"files": secret_files.render(self.values), "secrets_blob_id": "b" * 40})
        self.assertFalse(self.path.exists())

    def test_registry_cannot_bypass_validation_or_survive_failed_upload(self):
        cases = [({**self.payload(), "provider_preflight": {"provider_names": ["GEMINI_API_KEY"], "selected_providers": []}}),
                 ({**self.payload(), "provider_preflight": {"provider_names": [], "selected_providers": ["../../bad"]}}),
                 ({**self.payload(), "provider_preflight": {"provider_names": [], "selected_providers": []}}),
                 ({**self.payload(), "files": {**secret_files.render(self.values), "runtime.env": "GEMINI_API_KEY=only\n"}})]
        for payload in cases:
            with self.subTest(payload=list(payload["provider_preflight"]["provider_names"])):
                self.write(payload)
                with patch.object(p, "host_configuration", return_value={"ingress": "cloudflare-tunnel"}), self.assertRaises(RuntimeError):
                    p.candidate_secrets(self.path, first_install=True)
                self.assertFalse(self.path.exists())

    def test_normal_promotion_refuses_first_install_registry_envelope(self):
        self.write(self.payload())
        with self.assertRaisesRegex(RuntimeError, "Invalid secrets metadata"):
            p.candidate_secrets(self.path)
        self.assertFalse(self.path.exists())

    def test_tunnel_token_is_still_required_on_first_install(self):
        values = {name: value for name, value in self.values.items() if name != "CLOUDFLARE_TUNNEL_TOKEN"}
        self.write({**self.payload(), "files": secret_files.render(values)})
        with patch.object(p, "host_configuration", return_value={"ingress": "cloudflare-tunnel"}), \
                self.assertRaisesRegex(RuntimeError, "CLOUDFLARE_TUNNEL_TOKEN"):
            p.candidate_secrets(self.path, first_install=True)
        self.assertFalse(self.path.exists())


if __name__ == "__main__":
    unittest.main()
