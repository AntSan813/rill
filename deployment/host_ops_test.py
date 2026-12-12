from contextlib import ExitStack
from datetime import datetime, timedelta, timezone
import fcntl
import json
from pathlib import Path
import sqlite3
import subprocess
import tarfile
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import health_check
import recovery
import scheduled_backup
import slot_state

REAL_SELECTED_ARTIFACT = scheduled_backup.selected_artifact


class ScheduledBackupTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.paths = scheduled_backup.Paths(*(self.root / name for name in ("data", "backups", "ops", "current")))
        for path in (self.paths.data, self.paths.backups, self.paths.ops):
            path.mkdir()
        (self.paths.ops / "maintenance.lock").touch()
        artifact_dir = self.root / "artifacts"
        artifact_dir.mkdir()
        artifact = artifact_dir / "fixture"
        artifact.write_bytes(b"exact immutable release archive fixture")
        artifact_hash = recovery.sha256(artifact)
        artifact.rename(artifact_dir / (artifact_hash + ".tar.gz"))
        self.release = self.root / artifact_hash
        self.release.mkdir()
        self.paths.current.symlink_to(self.release)
        with sqlite3.connect(self.paths.data / recovery.DATABASE) as db:
            db.execute("CREATE TABLE account_fixture(id TEXT PRIMARY KEY, value TEXT NOT NULL)")
            db.execute("INSERT INTO account_fixture VALUES('original', 'retained account and grant fixture')")
        audio = self.paths.data / "audio"
        audio.mkdir()
        (audio / ("a" * 24 + ".json")).write_text(json.dumps({"key": "a" * 24}))
        (audio / ("a" * 24 + ".wav")).write_bytes(b"fictional fixture recording")
        (audio / ("b" * 24 + ".json")).write_text(json.dumps({"key": "b" * 24, "format": "opus"}))
        (audio / ("b" * 24 + ".mp4")).write_bytes(b"synthetic Opus recovery fixture")
        self.events = []
        self.active = True
        self.stack.enter_context(patch("scheduled_backup.selected_artifact", return_value=self.release))
        self.stack.enter_context(patch("scheduled_backup.command", side_effect=self.command))
        self.stack.enter_context(patch("recovery.check_app_services_stopped", side_effect=AssertionError("Online backup checked for stopped apps")))
        self.stack.enter_context(patch("recovery.check_writers_exited", side_effect=AssertionError("Online backup waited for live writers")))
        self.now = datetime(2026, 10, 6, 7, tzinfo=timezone.utc)

    def command(self, *args):
        self.events.append(args[1])
        if args[1] == "is-active":
            return "active" if self.active else "inactive"
        if args[1] in {"stop", "start", "restart"}:
            self.fail("Online backup issued an application lifecycle command")
        return ""

    def test_archive_restores_database_and_recording_without_stopping_service(self):
        original_open = tarfile.open

        def packing(*args, **kwargs):
            self.assertTrue(self.active, "compression must run beside the live app")
            return original_open(*args, **kwargs)

        with patch("scheduled_backup.tarfile.open", side_effect=packing):
            result = scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.events, ["is-active"])
        self.assertEqual(result["stopped_seconds"], 0)
        self.assertEqual(result["mode"], "online")
        archive = Path(result["archive"])
        self.assertEqual(archive.stat().st_mode & 0o777, 0o600)
        self.assertEqual(recovery.sha256(archive), result["archive_sha256"])
        self.assertFalse(result["cloud_verified"])
        receipt = json.loads((self.paths.ops / "local-backup.json").read_text())
        self.assertEqual(receipt, result)
        extracted = self.root / "downloaded"
        extracted.mkdir()
        with tarfile.open(archive) as source:
            # This archive is created entirely from this test's private fixture.
            source.extractall(extracted)
        snapshot = extracted / "snapshot"
        self.assertEqual(recovery.sha256(extracted / "release.tar.gz"), result["artifact_sha256"])
        manifest = json.loads((snapshot / recovery.MANIFEST).read_text())
        recovery.validate_payload(snapshot, manifest)
        clone = self.root / "restore"
        clone.mkdir()
        recovery.restore_snapshot(clone, snapshot)
        self.assertEqual(recovery.database_facts(clone / recovery.DATABASE), manifest["database"])
        self.assertEqual((clone / "audio" / ("a" * 24 + ".wav")).read_bytes(), b"fictional fixture recording")
        self.assertEqual((clone / "audio" / ("b" * 24 + ".mp4")).read_bytes(), b"synthetic Opus recovery fixture")

    def test_snapshot_failure_and_cancellation_leave_service_running_without_false_success(self):
        for error in (OSError("fixture disk failure"), InterruptedError("fixture cancellation")):
            with self.subTest(error=type(error).__name__):
                self.events.clear()
                with patch("recovery.backup_snapshot", side_effect=error):
                    with self.assertRaises(type(error)):
                        scheduled_backup.backup(self.paths, self.now)
                self.assertTrue(self.active)
                self.assertEqual(self.events, ["is-active"])
                self.assertFalse((self.paths.ops / "local-backup.json").exists())
                self.assertEqual(list(self.paths.backups.iterdir()), [])

    def test_archive_failure_preserves_previous_receipt_without_service_lifecycle(self):
        receipt = self.paths.ops / "local-backup.json"
        receipt.write_text('"previous verified snapshot"')

        with patch("scheduled_backup.pack_archive", side_effect=OSError("archive failure")):
            with self.assertRaises(OSError):
                scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(receipt.read_text(), '"previous verified snapshot"')
        self.assertEqual(self.events, ["is-active"])
        self.assertTrue(self.active)

    def test_inactive_service_and_full_disk_never_stop_or_start_app(self):
        self.active = False
        with self.assertRaises(RuntimeError):
            scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.events, ["is-active"])
        self.active = True
        self.events.clear()
        with patch("scheduled_backup.shutil.disk_usage", return_value=type("Disk", (), {"free": 0})()):
            with self.assertRaisesRegex(RuntimeError, "Insufficient space"):
                scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.events, ["is-active"])

    def test_online_disk_budget_includes_committed_wal_bytes(self):
        with sqlite3.connect(self.paths.data / recovery.DATABASE) as writer:
            writer.execute("PRAGMA journal_mode=WAL")
            writer.execute("INSERT INTO account_fixture VALUES('wal', ?)", ("x" * (1024 * 1024),))
            writer.commit()
            wal = self.paths.data / (recovery.DATABASE + "-wal")
            self.assertGreater(wal.stat().st_size, (self.paths.data / recovery.DATABASE).stat().st_size)
            live_bytes = sum(path.stat().st_size for path in recovery.regular_files(self.paths.data, ignore_render=True))
            artifact_bytes = (self.root / "artifacts" / (self.release.name + ".tar.gz")).stat().st_size
            with patch("scheduled_backup.require_space") as require_space:
                scheduled_backup.backup(self.paths, self.now)
            self.assertEqual(require_space.call_args_list[0].args, (self.paths, 2 * live_bytes + artifact_bytes))
        self.assertEqual(self.events, ["is-active"])

    def test_overlapping_runner_refuses_before_reading_service(self):
        with (self.paths.ops / "backup.lock").open("w") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            with self.assertRaises(BlockingIOError):
                scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.events, [])

    def test_missing_or_changed_release_archive_refuses_without_lifecycle_commands(self):
        artifact = self.root / "artifacts" / (self.release.name + ".tar.gz")
        artifact.write_bytes(b"wrong artifact")
        with self.assertRaisesRegex(RuntimeError, "exact verified release archive"):
            scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.events, ["is-active"])

    def test_retention_preserves_manual_backups_and_unrelated_links(self):
        for day in range(1, 6):
            (self.paths.backups / f"scheduled-2026100{day}T070000000000Z.tar.gz").write_bytes(b"older fixture")
        manual = self.paths.backups / "bootstrap-snapshot"
        manual.mkdir()
        unrelated = self.paths.backups / "operator-copy.tar.gz"
        unrelated.write_bytes(b"operator controlled")
        link = self.paths.backups / "scheduled-20260101T070000000000Z.tar.gz"
        link.symlink_to(unrelated)
        scheduled_backup.prune_archives(self.paths.backups, 3)
        self.assertEqual(len([p for p in self.paths.backups.iterdir() if scheduled_backup.ARCHIVE.fullmatch(p.name) and not p.is_symlink()]), 3)
        self.assertTrue(manual.is_dir())
        self.assertEqual(unrelated.read_bytes(), b"operator controlled")
        self.assertTrue(link.is_symlink())

    def test_release_change_during_snapshot_prevents_success_receipt(self):
        other = self.root / ("b" * 64)
        other.mkdir()

        actual_snapshot = recovery.backup_snapshot
        def changed(*args, **kwargs):
            result = actual_snapshot(*args, **kwargs)
            self.paths.current.unlink()
            self.paths.current.symlink_to(other)
            return result

        with patch("recovery.backup_snapshot", side_effect=changed):
            with self.assertRaisesRegex(RuntimeError, "Release selection changed"):
                scheduled_backup.backup(self.paths, self.now)
        self.assertEqual(self.events, ["is-active"])
        self.assertTrue(self.active)
        self.assertFalse((self.paths.ops / "local-backup.json").exists())
        self.assertEqual(list(self.paths.backups.iterdir()), [])

    def test_green_selection_and_main_pid_are_used_for_archive_validation(self):
        root = self.paths.current.parent
        slot_state.write_state({'slot': 'green', 'selection': str(root / 'selections' / ('a' * 32)),
                                'lease_ready': True, 'previous': None}, root=root)
        selection = root / "slots" / "green"
        selection.mkdir(parents=True)
        (selection / "release").symlink_to(self.release)
        binary = self.release / "finalfm"
        binary.write_bytes(b"fixture binary")
        (self.release / "release.json").write_text(json.dumps({"binaries": {"finalfm": recovery.sha256(binary)}}))
        # The legacy alias may lag a verified live-slot selection; it must not
        # decide which executable the backup bundles or checks.
        self.paths.current.unlink()
        self.paths.current.symlink_to(root / ("b" * 64))
        actual_resolve = Path.resolve
        def resolve(path, *args, **kwargs):
            return binary if str(path) == "/proc/123/exe" else actual_resolve(path, *args, **kwargs)
        # Remove this fixture's selected_artifact mock for the direct check.
        with patch("scheduled_backup.command", return_value="123") as command, \
                patch.object(Path, "resolve", resolve):
            self.assertEqual(scheduled_backup.selected_release(self.paths), self.release)
            # Invoke the underlying function retained before the setUp patch.
            release = REAL_SELECTED_ARTIFACT(self.paths)
        self.assertEqual(release, self.release)
        command.assert_called_once_with("systemctl", "show", "--property=MainPID", "--value", "finalfm@green.service")


class HealthCheckTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.stack.enter_context(patch("health_check.workflow_health", return_value={"enabled": False}))
        self.stack.enter_context(patch("health_check.container_health", return_value=None))
        self.stack.enter_context(patch("health_check.available_memory_mib", return_value=512))

    def test_explicit_cloud_deferral_keeps_local_failures_visible(self):
        self.assertEqual(health_check.findings(True, 100, 60, 1, None, require_cloud_backup=False), [])
        self.assertEqual(health_check.findings(False, 48, 14, None, None, require_cloud_backup=False), ["https_health", "certificate_expiry", "disk_space", "local_backup_age"])
        with tempfile.TemporaryDirectory() as temporary, patch("health_check.https_health", return_value=(True, 100)), patch("health_check.backup_age", side_effect=[1, None]), patch("health_check.shutil.disk_usage", return_value=SimpleNamespace(total=100, free=60)):
            root = Path(temporary)
            result = health_check.observe("https://192.0.2.10", datetime.now(timezone.utc), root, root, require_cloud_backup=False)
        self.assertEqual(result["OpsHealthy"], 1)
        self.assertFalse(result["cloud_backup_required"])
        self.assertIsNone(result["cloud_backup_age_hours"])

    def test_missing_cloud_proof_is_unhealthy_even_with_local_success(self):
        self.assertEqual(health_check.findings(True, 100, 60, 1, None), ["cloud_backup_age"])
        self.assertEqual(health_check.findings(True, 100, 60, 1, 1), [])

    def test_expiry_storage_and_stale_backup_thresholds(self):
        self.assertEqual(health_check.findings(False, 48, 14.9, 36.1, 36.1), ["https_health", "certificate_expiry", "disk_space", "local_backup_age", "cloud_backup_age"])
        self.assertEqual(health_check.findings(True, 48.1, 15, 36, 36), [])

    def test_backup_receipt_requires_existing_archive_or_verified_cloud_copy(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            receipt, archive = root / "receipt.json", root / "archive.tar.gz"
            now = datetime(2026, 10, 6, tzinfo=timezone.utc)
            value = {"event": "local_backup_complete", "archive": str(archive), "recovery_point": (now - timedelta(hours=2)).isoformat(), "cloud_verified": False}
            receipt.write_text(json.dumps(value))
            self.assertIsNone(health_check.backup_age(receipt, now))
            archive.write_bytes(b"fixture")
            self.assertEqual(health_check.backup_age(receipt, now), 2)
            self.assertIsNone(health_check.backup_age(receipt, now, cloud=True))
            value["cloud_verified"] = True
            receipt.write_text(json.dumps(value))
            self.assertEqual(health_check.backup_age(receipt, now, cloud=True), 2)
            value["recovery_point"] = (now + timedelta(hours=1)).isoformat()
            receipt.write_text(json.dumps(value))
            self.assertIsNone(health_check.backup_age(receipt, now, cloud=True))

    def test_bad_tls_or_endpoint_stays_unhealthy_and_emits_one_bounded_metric(self):
        with tempfile.TemporaryDirectory() as temporary, patch("health_check.https_health", side_effect=OSError("fixture TLS failure")):
            root = Path(temporary)
            result = health_check.observe("https://192.0.2.10", datetime.now(timezone.utc), root, root)
        self.assertEqual(result["OpsHealthy"], 0)
        self.assertIn("https_health", result["failed_checks"])
        self.assertIn("cloud_backup_age", result["failed_checks"])
        self.assertEqual(len(result["_aws"]["CloudWatchMetrics"][0]["Metrics"]), 1)
        self.assertNotIn("fixture TLS failure", json.dumps(result))


class WorkflowHealthTests(unittest.TestCase):
    def setUp(self):
        self.now = datetime(2026, 10, 18, 12, tzinfo=timezone.utc)
        self.ready = {
            "enabled": True, "connected": True, "polling": True,
            "connected_since": (self.now - timedelta(minutes=10)).isoformat(),
            "disconnected_since": None, "production_deadline_seconds": 600,
            "operations": {"pending": 0, "running": 0, "waiting": 0},
            "oldest_pending_age_seconds": None, "oldest_running_age_seconds": None,
            "oldest_waiting_age_seconds": None,
        }

    def observe(self, *, workflows=None, containers=None, memory=512):
        with tempfile.TemporaryDirectory() as temporary, \
                patch("health_check.https_health", return_value=(True, 100)), \
                patch("health_check.backup_age", return_value=1), \
                patch("health_check.shutil.disk_usage", return_value=SimpleNamespace(total=100, free=60)), \
                patch("health_check.workflow_health", return_value=self.ready if workflows is None else workflows), \
                patch("health_check.container_health", return_value=containers), \
                patch("health_check.available_memory_mib", return_value=memory):
            return health_check.observe("https://192.0.2.10", self.now, Path(temporary), Path(temporary))

    def test_disconnect_grace_uses_state_since_and_alerts_after_five_minutes(self):
        value = dict(self.ready, connected=False, disconnected_since=(self.now - timedelta(seconds=300)).isoformat())
        self.assertEqual(health_check.workflow_findings(value, self.now), [])
        value["disconnected_since"] = (self.now - timedelta(seconds=301)).isoformat()
        self.assertEqual(health_check.workflow_findings(value, self.now), ["temporal_disconnected"])
        value["disconnected_since"] = None
        self.assertEqual(health_check.workflow_findings(value, self.now), ["workflow_health"])

    def test_no_pollers_is_visible_even_when_connected_and_no_operations_exist(self):
        self.assertEqual(health_check.workflow_findings(self.ready, self.now), [])
        result = self.observe(workflows=dict(self.ready, polling=False))
        self.assertEqual(result["failed_checks"], ["workflow_pollers"])
        self.assertEqual(result["OpsHealthy"], 0)
        self.assertEqual(health_check.workflow_findings({"enabled": False}, self.now), [])

    def test_progressing_activity_saturation_is_reported_without_a_failed_poller_finding(self):
        result = self.observe(workflows=dict(self.ready, activity_saturated=True))
        self.assertEqual(result["failed_checks"], [])
        self.assertEqual(result["OpsHealthy"], 1)
        self.assertIs(result["workflow_activity_saturated"], True)
        # A full activity pool cannot override a missing workflow poller or
        # expired activity progress, both represented by polling=False.
        result = self.observe(workflows=dict(self.ready, polling=False, activity_saturated=True))
        self.assertEqual(result["failed_checks"], ["workflow_pollers"])
        self.assertEqual(result["OpsHealthy"], 0)
        self.assertIs(result["workflow_activity_saturated"], True)

    def test_oldest_active_operation_exceeding_deadline_is_reported(self):
        for state in ("pending", "running", "waiting"):
            with self.subTest(state=state):
                value = dict(self.ready, operations=dict(self.ready["operations"], **{state: 1}))
                value[f"oldest_{state}_age_seconds"] = 600
                self.assertEqual(health_check.workflow_findings(value, self.now), [])
                value[f"oldest_{state}_age_seconds"] = 601
                self.assertEqual(self.observe(workflows=value)["failed_checks"], ["workflow_deadline"])

    def test_invalid_or_unavailable_workflow_check_cannot_report_success(self):
        for value in (None, {}, {"enabled": "false"}, dict(self.ready, polling="true"), dict(self.ready, operations={}),
                      dict(self.ready, production_deadline_seconds=0), dict(self.ready, oldest_running_age_seconds=1)):
            with self.subTest(value=value):
                self.assertEqual(health_check.workflow_findings(value, self.now), ["workflow_health"])

    def test_loopback_http_endpoint_is_read_directly_without_proxy(self):
        with tempfile.TemporaryDirectory() as temporary, patch("health_check.http.client.HTTPConnection") as client:
            root = Path(temporary)
            response = client.return_value.getresponse.return_value
            response.status = 200
            response.read.return_value = json.dumps(self.ready).encode()
            self.assertEqual(health_check.workflow_health(root), self.ready)
            client.assert_called_once_with("127.0.0.1", 8768, timeout=3)
            client.return_value.request.assert_called_once_with("GET", "/health/workflows")
            client.return_value.close.assert_called_once()
            response.status = 403
            with self.assertRaises(ValueError):
                health_check.workflow_health(root)

    def test_loopback_workflow_check_follows_green_live_slot(self):
        with tempfile.TemporaryDirectory() as temporary, patch("health_check.http.client.HTTPConnection") as client:
            root = Path(temporary)
            state = {'slot': 'green', 'selection': str(root / 'selections' / ('a' * 32)),
                     'lease_ready': True, 'previous': None}
            slot_state.write_state(state, root=root)
            response = client.return_value.getresponse.return_value
            response.status = 200
            response.read.return_value = json.dumps(self.ready).encode()
            self.assertEqual(health_check.workflow_health(root), self.ready)
            client.assert_called_once_with("127.0.0.1", 8769, timeout=3)
            # Negative control: changing the authoritative selection changes
            # this check's endpoint, without a process restart or cached port.
            slot_state.write_state({**state, 'slot': 'blue'}, root=root)
            self.assertEqual(health_check.workflow_health(root), self.ready)
            self.assertEqual(client.call_args.args, ("127.0.0.1", 8768))

    def test_compose_ps_accepts_array_and_json_lines_and_checks_both_services(self):
        ready = [{"Service": name, "State": "running", "Health": "healthy"} for name in health_check.CONTAINERS]
        with tempfile.TemporaryDirectory() as temporary:
            compose = Path(temporary) / "compose.yaml"
            compose.touch()
            environment = Path(temporary) / "compose.env"
            for raw in (json.dumps(ready), "\n".join(json.dumps(value) for value in ready)):
                with self.subTest(format=raw[:1]), patch("health_check.subprocess.run", return_value=SimpleNamespace(stdout=raw)) as run:
                    result = health_check.container_health(compose, environment)
                    self.assertTrue(all(result[name]["healthy"] for name in health_check.CONTAINERS))
                    run.assert_called_once_with(
                        ["/usr/bin/docker", "compose", "--env-file", str(environment), "-f", str(compose),
                         "ps", "--all", "--format", "json", "postgres", "temporal"],
                        stdin=subprocess.DEVNULL, capture_output=True, text=True, check=True, timeout=8)
            for name in health_check.CONTAINERS:
                for state, health in (("exited", "healthy"), ("running", "unhealthy"), ("running", "starting")):
                    broken = [dict(value, State=state, Health=health) if value["Service"] == name else value for value in ready]
                    with self.subTest(name=name, state=state, health=health), \
                            patch("health_check.subprocess.run", return_value=SimpleNamespace(stdout=json.dumps(broken))):
                        result = self.observe(containers=health_check.container_health(compose, environment))
                        self.assertEqual(result["failed_checks"], [f"{name}_container"])
            with patch("health_check.subprocess.run", return_value=SimpleNamespace(stdout="")):
                result = self.observe(containers=health_check.container_health(compose, environment))
                self.assertEqual(result["failed_checks"], ["postgres_container", "temporal_container"])

    def test_absent_installation_skips_docker_but_installed_check_failure_is_visible(self):
        with tempfile.TemporaryDirectory() as temporary, patch("health_check.subprocess.run") as run:
            self.assertIsNone(health_check.container_health(Path(temporary) / "absent"))
            run.assert_not_called()
        with tempfile.TemporaryDirectory() as temporary, \
                patch("health_check.https_health", return_value=(True, 100)), \
                patch("health_check.backup_age", return_value=1), \
                patch("health_check.workflow_health", side_effect=OSError("private fixture detail")), \
                patch("health_check.container_health", side_effect=subprocess.TimeoutExpired("private docker payload", 8)), \
                patch("health_check.available_memory_mib", return_value=512):
            result = health_check.observe("https://192.0.2.10", self.now, Path(temporary), Path(temporary))
        self.assertIn("workflow_health", result["failed_checks"])
        self.assertIn("temporal_containers", result["failed_checks"])
        self.assertNotIn("private", json.dumps(result))

    def test_memory_uses_linux_available_not_free_and_reports_below_150_mib(self):
        with tempfile.TemporaryDirectory() as temporary:
            info = Path(temporary) / "meminfo"
            info.write_text("MemTotal: 1950720 kB\nMemFree: 1024 kB\nMemAvailable: 153600 kB\n")
            self.assertEqual(health_check.available_memory_mib(info), 150)
            self.assertEqual(self.observe(memory=150)["failed_checks"], [])
            result = self.observe(memory=149.9)
            self.assertEqual(result["failed_checks"], ["available_memory"])
            self.assertEqual(result["memory_available_mib"], 149.9)
            info.write_text("MemFree: 1024 kB\n")
            with self.assertRaises(ValueError):
                health_check.available_memory_mib(info)


if __name__ == "__main__":
    unittest.main()
