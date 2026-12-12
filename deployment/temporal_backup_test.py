from contextlib import ExitStack
from datetime import datetime, timezone
import json
from pathlib import Path
import sqlite3
import subprocess
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import recovery
import scheduled_backup


class TemporalBackupTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.paths = scheduled_backup.Paths(*(self.root / name for name in ("data", "backups", "ops", "current")),
                                            temporal=self.root / "temporal-install", temporal_env=self.root / "compose.env")
        for path in (self.paths.data, self.paths.backups, self.paths.ops):
            path.mkdir()
        (self.paths.ops / "maintenance.lock").touch()
        artifact = self.root / "artifacts/fixture"
        artifact.parent.mkdir()
        artifact.write_bytes(b"immutable release fixture")
        digest = recovery.sha256(artifact)
        artifact.rename(artifact.with_name(digest + ".tar.gz"))
        self.release = self.root / digest
        self.release.mkdir()
        self.paths.current.symlink_to(self.release)
        with sqlite3.connect(self.paths.data / recovery.DATABASE) as database:
            database.execute("CREATE TABLE receipts(id TEXT PRIMARY KEY)")
            database.execute("INSERT INTO receipts VALUES('fictional-provider-receipt')")
        self.now = datetime(2026, 10, 18, tzinfo=timezone.utc)
        self.active, self.commands, self.dumps = True, [], []
        self.database_bytes = 600 * 1024 * 1024
        self.size_queries = 0
        self.stack.enter_context(patch("scheduled_backup.selected_artifact", return_value=self.release))
        self.stack.enter_context(patch("scheduled_backup.command", side_effect=self.command))
        self.stack.enter_context(patch("scheduled_backup.shutil.disk_usage", return_value=SimpleNamespace(free=10 * 1024**3)))
        self.stack.enter_context(patch("recovery.check_app_services_stopped", side_effect=AssertionError("Online backup checked for stopped apps")))
        self.stack.enter_context(patch("recovery.check_writers_exited", side_effect=AssertionError("Online backup waited for live writers")))
        self.run = self.stack.enter_context(patch("scheduled_backup.subprocess.run", side_effect=self.dump))

    def install(self):
        self.paths.temporal.mkdir()
        (self.paths.temporal / "compose.yaml").write_text("name: rill-temporal-fixture\n")
        (self.paths.temporal / "images.json").write_text('{"images": ["pinned-fixture"]}\n')
        # Only a path is in Compose config; the value stays inside the container.
        self.paths.temporal_env.write_text("FINALFM_TEMPORAL_POSTGRES_PASSWORD_FILE=/fixture/protected-password\n")

    def command(self, *arguments):
        self.commands.append(arguments)
        if arguments[1] == "is-active":
            return "active" if self.active else "inactive"
        if arguments[1] in {"stop", "start", "restart"}:
            self.fail("Online backup issued an application lifecycle command")
        return ""

    def dump(self, arguments, **options):
        self.assertEqual(arguments[:10], ["docker", "compose", "--env-file", str(self.paths.temporal_env), "-f",
                                        str(self.paths.temporal / "compose.yaml"), "exec", "-T", "postgres", "sh"])
        self.assertEqual(arguments[10:12], ["-eu", "-c"])
        self.assertIn('PGPASSWORD="$(cat /run/secrets/postgres_password)"', arguments[12])
        self.assertEqual(arguments[13], "sh")
        self.assertNotIn("fixture-secret", " ".join(arguments))
        self.assertNotIn("--password", arguments)
        self.assertIs(options["stdin"], subprocess.DEVNULL)
        self.assertIs(options["stderr"], subprocess.PIPE)
        self.assertTrue(options["check"])
        self.assertLessEqual(options["timeout"], 300)
        if "psql" in arguments:
            self.size_queries += 1
            self.assertLessEqual(options["timeout"], 30)
            self.assertEqual(self.commands[-1], ("systemctl", "is-active", self.paths.service))
            self.assertIn("pg_database_size('rill_temporal')", arguments[-1])
            self.assertIn("pg_database_size('rill_temporal_visibility')", arguments[-1])
            self.assertIn("--no-psqlrc", arguments)
            self.assertIn("ON_ERROR_STOP=1", arguments)
            self.assertIs(options["stdout"], subprocess.PIPE)
            return subprocess.CompletedProcess(arguments, 0, stdout=str(self.database_bytes).encode() + b"\n")
        self.assertTrue(self.active, "pg_dump must run beside the active application")
        if "pg_dump" in arguments:
            self.assertIn('exec "$@"', arguments[12])
            database = arguments[arguments.index("-d") + 1]
            self.assertEqual(arguments[-3:], ["-Fc", "--no-owner", "--no-acl"])
        else:
            self.assertIn('exec pg_dump -U temporal -d "$1" -Fc --no-owner --no-acl', arguments[12])
            database = arguments[-1]
        self.dumps.append(database)
        options["stdout"].write(b"PGDMP fictional custom dump: " + database.encode())
        return subprocess.CompletedProcess(arguments, 0)

    def test_temporal_size_is_budgeted_without_stopping_rill(self):
        self.install()
        # The old SQLite/artifact-only budget fits easily in 1 GiB; two copies
        # of the 600 MiB Temporal estimate plus the 512 MiB reserve do not.
        with patch("scheduled_backup.shutil.disk_usage", return_value=SimpleNamespace(free=1024**3)):
            with self.assertRaisesRegex(RuntimeError, "Insufficient space"):
                scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.size_queries, 1)
        self.assertEqual(self.dumps, [])
        self.assertEqual(self.commands, [("systemctl", "is-active", self.paths.service)])
        self.assertEqual(list(self.paths.backups.iterdir()), [])

    def test_post_dump_headroom_is_checked_before_packing_and_partial_files_are_removed(self):
        self.install()
        previous = self.paths.backups / "previous-verified.tar.gz"
        previous.write_bytes(b"previous archive")
        receipt = self.paths.ops / "local-backup.json"
        receipt.write_text('"previous verified receipt"')

        def available(_path):
            if len(self.dumps) < 2:
                return SimpleNamespace(free=10 * 1024**3)
            # A reserve alone still fits, but another copy of the snapshot,
            # release and already written dumps would consume it.
            return SimpleNamespace(free=512 * 1024**2 + 1)

        with patch("scheduled_backup.shutil.disk_usage", side_effect=available), \
                patch("scheduled_backup.tarfile.open", wraps=tarfile.open) as packing:
            with self.assertRaisesRegex(RuntimeError, "Insufficient space"):
                scheduled_backup.backup(self.paths, self.now)
            packing.assert_not_called()
        self.assertEqual(self.dumps, ["rill_temporal", "rill_temporal_visibility"])
        self.assertTrue(self.active)
        self.assertEqual(receipt.read_text(), '"previous verified receipt"')
        self.assertEqual(list(self.paths.backups.iterdir()), [previous])

    def test_both_dumps_and_config_identities_are_paired_with_online_receipts(self):
        self.install()
        result = scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.dumps, ["rill_temporal", "rill_temporal_visibility"])
        self.assertEqual([arguments[1] for arguments in self.commands], ["is-active"])
        self.assertEqual(result["stopped_seconds"], 0)
        with tarfile.open(result["archive"]) as archive:
            names = set(archive.getnames())
            self.assertIn("snapshot/finalfm.sqlite", names)
            self.assertIn("release.tar.gz", names)
            self.assertEqual({name for name in names if name.startswith("temporal/")},
                             {"temporal/" + name for name in (*scheduled_backup.TEMPORAL_FILES, "FILES.sha256")})
            checksums = archive.extractfile("temporal/FILES.sha256").read().decode()
            for name in scheduled_backup.TEMPORAL_FILES:
                payload = self.root / (name + ".copied")
                payload.write_bytes(archive.extractfile("temporal/" + name).read())
                digest = recovery.sha256(payload)
                self.assertEqual(result["temporal_files_sha256"][name], digest)
                self.assertIn(f"{digest}  {name}\n", checksums)
        self.assertEqual(json.loads((self.paths.ops / "local-backup.json").read_text()), result)

    def test_database_size_failure_or_invalid_value_aborts_before_maintenance(self):
        self.install()
        for result in (subprocess.CalledProcessError(1, ["docker"], stderr=b"fixture-private-error"),
                       subprocess.TimeoutExpired(["docker"], 30), b"", b"-1\n", b"unknown\n"):
            with self.subTest(result=type(result).__name__):
                self.commands.clear()
                def size_result(_arguments, **_options):
                    if isinstance(result, Exception):
                        raise result
                    return subprocess.CompletedProcess(["docker"], 0, stdout=result)

                with patch("scheduled_backup.subprocess.run", side_effect=size_result), self.assertRaises(
                        (RuntimeError, subprocess.SubprocessError)):
                    scheduled_backup.backup(self.paths, self.now)
                self.assertTrue(self.active)
                self.assertEqual(self.commands, [("systemctl", "is-active", self.paths.service)])
                self.assertEqual(list(self.paths.backups.iterdir()), [])

    def test_low_headroom_after_first_dump_aborts_before_second_and_cleans_up(self):
        self.install()
        def available(_path):
            return SimpleNamespace(free=10 * 1024**3 if not self.dumps else 512 * 1024**2 - 1)

        with patch("scheduled_backup.shutil.disk_usage", side_effect=available), \
                self.assertRaisesRegex(RuntimeError, "Insufficient space"):
            scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.dumps, ["rill_temporal"])
        self.assertTrue(self.active)
        self.assertEqual(list(self.paths.backups.iterdir()), [])
        self.assertFalse((self.paths.ops / "local-backup.json").exists())

    def test_absent_optional_installation_skips_without_docker_or_false_temporal_receipt(self):
        result = scheduled_backup.backup(self.paths, self.now)
        self.run.assert_not_called()
        self.assertNotIn("temporal_files_sha256", result)
        with tarfile.open(result["archive"]) as archive:
            self.assertFalse(any(name.startswith("temporal") for name in archive.getnames()))

    def test_installed_broken_configuration_is_not_silently_skipped(self):
        self.install()
        self.paths.temporal_env.unlink()
        with self.assertRaisesRegex(RuntimeError, "Installed Temporal"):
            scheduled_backup.backup(self.paths, self.now)
        self.run.assert_not_called()
        self.assertTrue(self.active)
        self.assertFalse((self.paths.ops / "local-backup.json").exists())
        self.assertEqual(list(self.paths.backups.iterdir()), [])

    def test_dump_failure_and_cancellation_keep_previous_success_and_running_application(self):
        self.install()
        previous = self.paths.backups / "previous-verified.tar.gz"
        previous.write_bytes(b"previous archive")
        receipt = self.paths.ops / "local-backup.json"
        receipt.write_text('"previous verified receipt"')
        for error in (subprocess.CalledProcessError(1, ["docker"], stderr=b"fixture-secret"),
                      subprocess.TimeoutExpired(["docker"], 300), InterruptedError("fixture cancellation")):
            with self.subTest(error=type(error).__name__):
                # The first dump needs valid bytes before the second fails.
                def fail_second(arguments, **options):
                    if "pg_dump" in arguments and "rill_temporal_visibility" in arguments:
                        raise error
                    return self.dump(arguments, **options)

                with patch("scheduled_backup.subprocess.run", side_effect=fail_second), self.assertRaises(type(error)):
                    scheduled_backup.backup(self.paths, self.now)
                self.assertTrue(self.active)
                self.assertEqual(receipt.read_text(), '"previous verified receipt"')
                self.assertEqual(list(self.paths.backups.iterdir()), [previous])
                self.assertEqual(previous.read_bytes(), b"previous archive")

    def test_empty_successful_dump_is_rejected(self):
        self.install()
        def empty_dump(arguments, **options):
            if "psql" in arguments:
                return self.dump(arguments, **options)
            return subprocess.CompletedProcess(arguments, 0)

        with patch("scheduled_backup.subprocess.run", side_effect=empty_dump):
            with self.assertRaisesRegex(RuntimeError, "custom archive"):
                scheduled_backup.backup(self.paths, self.now)
        self.assertTrue(self.active)
        self.assertFalse((self.paths.ops / "local-backup.json").exists())
        self.assertEqual(list(self.paths.backups.iterdir()), [])


if __name__ == "__main__":
    unittest.main()
