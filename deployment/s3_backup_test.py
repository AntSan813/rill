import contextlib
from datetime import datetime, timezone
import fcntl
import io
import json
import os
from pathlib import Path
import shutil
import sqlite3
import subprocess
import tarfile
import tempfile
import unittest
from unittest.mock import Mock, patch

import health_check
import recovery
import s3_backup
import scheduled_backup
import slot_state


class S3BackupTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        for name in ("config", "backups", "ops", "data"):
            (self.root / name).mkdir(mode=0o700)
        self.paths = s3_backup.Paths(config=self.root / "config/backup-s3.json", credentials=self.root / "config/credentials",
                                    backups=self.root / "backups", ops=self.root / "ops", aws=self.root / "aws", root=self.root)
        self.paths.aws.write_text("Fixture executable; subprocess execution is always mocked.\n")
        self.paths.aws.chmod(0o755)
        self.config = {"bucket": "example-backup-bucket-fixture", "region": "us-east-1", "expected_account_id": "123456789012",
                       "expected_principal_arn": "arn:aws:iam::123456789012:user/backup-fixture"}
        self.private_json(self.paths.config, self.config)
        self.credentials = b"[finalfm-backup]\naws_access_key_id=fixture-access\naws_secret_access_key=fixture-secret\n"
        self.paths.credentials.write_bytes(self.credentials)
        self.paths.credentials.chmod(0o600)
        self.addCleanup(patch.stopall)
        # Real fixture files belong to the test user; production requires UID 0.
        patch("s3_backup.ROOT_UID", os.getuid()).start()
        self.calls, self.credential_copies, self.objects, self.service_checks = [], [], {}, []
        self.caller = {"Account": self.config["expected_account_id"], "Arn": self.config["expected_principal_arn"]}
        self.bucket_region = "us-east-1"
        self.active, self.cli_version, self.policy_missing = True, "aws-cli/2.37.10 fixture", False
        self.failures, self.corrupt_get, self.lose_put = {}, False, False
        self.counter = 0
        self.data = self.root / "data"
        with sqlite3.connect(self.data / recovery.DATABASE) as database:
            database.execute("CREATE TABLE publications(id TEXT PRIMARY KEY, data TEXT NOT NULL)")
            database.execute("INSERT INTO publications VALUES('fixture', 'private fictional transcript; never log this payload')")
        audio = self.data / "audio"
        audio.mkdir()
        (audio / ("a" * 24 + ".json")).write_text(json.dumps({"key": "a" * 24, "provider": {"name": "fixture"}}))
        (audio / ("a" * 24 + ".wav")).write_bytes(b"fictional fixture bytes, not reviewed provider speech")
        (audio / ("b" * 24 + ".json")).write_text(json.dumps({"key": "b" * 24, "format": "opus"}))
        (audio / ("b" * 24 + ".mp4")).write_bytes(b"synthetic Opus backup fixture")
        self.receipt, self.archive, self.snapshot = self.make_archive()
        patch("s3_backup.subprocess.run", side_effect=self.run_cli).start()

    def private_json(self, path, value):
        path.write_text(json.dumps(value))
        path.chmod(0o600)

    def make_archive(self, mutate=None, temporal=False, mutate_temporal=None):
        self.counter += 1
        artifact = self.root / f"release-{self.counter}.tar.gz"
        with tarfile.open(artifact, "w:gz") as bundle:
            text = b"Explicit recovery fixture; contains no runnable application."
            member = tarfile.TarInfo("fixture.txt")
            member.size = len(text)
            bundle.addfile(member, io.BytesIO(text))
        snapshot = self.root / f"snapshot-{self.counter}"
        manifest = recovery.backup_snapshot(self.data, snapshot, recovery.sha256(artifact))
        if mutate:
            mutate(snapshot, manifest)
            (snapshot / recovery.MANIFEST).write_text(json.dumps(manifest))
        temporal_directory, temporal_hashes = self.root / f"temporal-{self.counter}", None
        if temporal:
            temporal_directory.mkdir()
            for name in scheduled_backup.TEMPORAL_FILES:
                payload = b"PGDMP fictional PostgreSQL custom dump" if name.endswith(".dump") else b"pinned fixture configuration"
                (temporal_directory / name).write_bytes(payload + b": " + name.encode())
            temporal_hashes = {name: recovery.sha256(temporal_directory / name) for name in scheduled_backup.TEMPORAL_FILES}
            (temporal_directory / "FILES.sha256").write_text("".join(f"{digest}  {name}\n" for name, digest in temporal_hashes.items()))
            if mutate_temporal:
                mutate_temporal(temporal_directory)
        archive = self.paths.backups / f"scheduled-20261007T070000{self.counter:06d}Z.tar.gz"
        with tarfile.open(archive, "w:gz") as bundle:
            bundle.add(snapshot, arcname="snapshot")
            bundle.add(artifact, arcname="release.tar.gz")
            if temporal_directory.exists():
                bundle.add(temporal_directory, arcname="temporal")
        archive.chmod(0o600)
        receipt = {"event": "local_backup_complete", "archive": str(archive), "archive_bytes": archive.stat().st_size,
                   "archive_sha256": recovery.sha256(archive), "artifact_sha256": manifest["artifact_sha256"],
                   "database_contents_sha256": manifest["database"]["contents_sha256"],
                   "recovery_point": manifest["created_at"], "cloud_verified": False, "stopped_seconds": 0.125}
        if temporal_hashes is not None:
            receipt["temporal_files_sha256"] = temporal_hashes
        self.private_json(self.paths.ops / "local-backup.json", receipt)
        return receipt, archive, snapshot

    def response(self, arguments, value, status=0, stderr=""):
        return subprocess.CompletedProcess(arguments, status, stdout=json.dumps(value) if value is not None else "", stderr=stderr)

    def run_cli(self, arguments, **options):
        self.assertIn("timeout", options)
        self.assertIs(options["stdin"], subprocess.DEVNULL)
        if arguments[0] == "/usr/bin/systemctl":
            self.assertEqual(arguments, ["/usr/bin/systemctl", "is-active", self.paths.service])
            self.service_checks.append(arguments[-1])
            return subprocess.CompletedProcess(arguments, 0 if self.active else 3, stdout="active\n" if self.active else "inactive\n", stderr="")
        env = options["env"]
        for forbidden in ("HOME", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_ENDPOINT_URL",
                          "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_WEB_IDENTITY_TOKEN_FILE", "HTTPS_PROXY", "HTTP_PROXY", "AWS_CA_BUNDLE"):
            self.assertNotIn(forbidden, env)
        self.assertEqual(env["AWS_EC2_METADATA_DISABLED"], "true")
        self.assertEqual(env["AWS_IGNORE_CONFIGURED_ENDPOINT_URLS"], "true")
        self.assertEqual(env["AWS_CONFIG_FILE"], "/dev/null")
        self.assertEqual(env["AWS_PROFILE"], "finalfm-backup")
        self.assertEqual(env["AWS_REGION"], self.config["region"])
        self.assertEqual(env["AWS_DEFAULT_REGION"], self.config["region"])
        credentials = Path(env["AWS_SHARED_CREDENTIALS_FILE"])
        self.assertNotEqual(credentials, self.paths.credentials)
        self.assertEqual(credentials.read_bytes(), self.credentials)
        self.assertEqual(credentials.stat().st_mode & 0o777, 0o600)
        self.assertEqual(credentials.parent.stat().st_mode & 0o777, 0o700)
        self.credential_copies.append(credentials)
        if arguments[1:] == ["--version"]:
            self.calls.append("version")
            return subprocess.CompletedProcess(arguments, 0, stdout=self.cli_version, stderr="")
        service, operation = arguments[1:3]
        self.assertEqual(arguments[arguments.index("--region") + 1], self.config["region"])
        self.calls.append(operation)
        if operation in self.failures:
            failure = self.failures[operation]
            if isinstance(failure, BaseException):
                raise failure
            return self.response(arguments, None, 254, f"An error occurred ({failure}) when calling the Fixture operation: sanitized-test-only")
        if service == "sts":
            self.assertEqual(operation, "get-caller-identity")
            return self.response(arguments, self.caller)
        self.assertEqual(service, "s3api")
        flags = {arguments[i]: arguments[i + 1] for i in range(3, len(arguments) - 1) if arguments[i].startswith("--") and not arguments[i + 1].startswith("--")}
        self.assertEqual(flags["--bucket"], self.config["bucket"])
        self.assertEqual(flags["--expected-bucket-owner"], self.config["expected_account_id"])
        self.assertEqual(flags["--cli-error-format"], "legacy")
        if operation == "head-bucket":
            return self.response(arguments, {"BucketRegion": self.bucket_region})
        if operation == "get-public-access-block":
            return self.response(arguments, {"PublicAccessBlockConfiguration": {k: True for k in s3_backup.PUBLIC_BLOCKS}})
        if operation == "get-bucket-policy-status":
            if self.policy_missing:
                return self.response(arguments, None, 254, "An error occurred (NoSuchBucketPolicy) when calling the GetBucketPolicyStatus operation: none")
            return self.response(arguments, {"PolicyStatus": {"IsPublic": False}})
        if operation == "get-bucket-ownership-controls":
            return self.response(arguments, {"OwnershipControls": {"Rules": [{"ObjectOwnership": "BucketOwnerEnforced"}]}})
        if operation == "get-bucket-versioning":
            return self.response(arguments, {"Status": "Enabled"})
        if operation == "get-bucket-encryption":
            return self.response(arguments, {"ServerSideEncryptionConfiguration": {"Rules": [{"ApplyServerSideEncryptionByDefault": {"SSEAlgorithm": "AES256"}}]}})
        key = flags["--key"]
        self.assertTrue(key.startswith("recovery/"))
        if operation == "put-object":
            self.assertEqual(flags["--if-none-match"], "*")
            self.assertEqual(flags["--server-side-encryption"], "AES256")
            self.assertEqual(flags["--checksum-algorithm"], "SHA256")
            self.assertEqual(options["timeout"], 600)
            self.assertNotIn(key, self.objects)
            body = Path(flags["--body"]).read_bytes()
            version = "fixture-version-" + str(len(self.objects) + 1)
            metadata = {"VersionId": version, "ContentLength": len(body), "ServerSideEncryption": "AES256",
                        "ChecksumSHA256": flags["--checksum-sha256"], "Metadata": json.loads(flags["--metadata"])}
            self.objects[key] = (body, metadata)
            if self.lose_put:
                self.lose_put = False
                raise subprocess.TimeoutExpired(arguments, 600)
            return self.response(arguments, {"VersionId": version, "ChecksumSHA256": flags["--checksum-sha256"], "ServerSideEncryption": "AES256"})
        if key not in self.objects:
            return self.response(arguments, None, 254, "An error occurred (404) when calling the HeadObject operation: Not Found")
        body, metadata = self.objects[key]
        self.assertEqual(flags["--checksum-mode"], "ENABLED")
        if "--version-id" in flags:
            self.assertEqual(flags["--version-id"], metadata["VersionId"])
        if operation == "get-object":
            self.assertIn("--version-id", flags)
            self.assertEqual(options["timeout"], 600)
            destination = Path(arguments[arguments.index("ENABLED") + 1])
            destination.write_bytes((bytes([body[0] ^ 1]) + body[1:]) if self.corrupt_get else body)
        else:
            self.assertEqual(operation, "head-object")
        return self.response(arguments, metadata)

    def transfer(self, **arguments):
        return s3_backup.transfer(self.paths, datetime.now(timezone.utc), **arguments)

    def test_exact_version_retrieval_preserves_recovery_point_and_cleans_credentials(self):
        with patch.dict(os.environ, {"AWS_ACCESS_KEY_ID": "work-account-do-not-use", "AWS_ENDPOINT_URL": "http://invalid.fixture", "HTTPS_PROXY": "http://invalid.fixture"}):
            result = self.transfer()
        self.assertTrue(result["cloud_verified"])
        self.assertTrue(result["snapshot_validated"] and result["audio_pairs_validated"] and result["sqlite_integrity_validated"])
        self.assertFalse(result["application_restore_verified"])
        self.assertEqual(result["recovery_point"], self.receipt["recovery_point"])
        self.assertEqual(result["audio_files"], 2)
        self.assertIn(self.receipt["archive_sha256"], result["object_key"])
        self.assertEqual(self.calls.count("put-object"), 1)
        self.assertEqual(self.calls.count("get-object"), 1)
        self.assertTrue(all(not p.exists() for p in self.credential_copies))
        self.assertEqual((self.paths.ops / "cloud-backup.json").stat().st_mode & 0o777, 0o600)
        self.assertFalse(json.loads((self.paths.ops / "local-backup.json").read_text())["cloud_verified"])
        self.assertNotIn("private fictional transcript", json.dumps(result))
        self.assertEqual(self.archive.read_bytes(), self.objects[result["object_key"]][0])
        self.assertIsNotNone(health_check.backup_age(self.paths.ops / "cloud-backup.json", datetime.now(timezone.utc), cloud=True))

    def test_same_verified_archive_never_recopies_or_refreshes_cloud_success(self):
        self.transfer()
        before = (self.paths.ops / "cloud-backup.json").read_bytes()
        self.calls.clear()
        result = self.transfer()
        self.assertEqual(result["event"], "cloud_backup_already_verified")
        self.assertEqual(self.calls, [])
        self.assertEqual((self.paths.ops / "cloud-backup.json").read_bytes(), before)

    def test_upload_gate_follows_the_live_green_slot(self):
        slot_state.write_state({"slot": "green", "selection": str(self.root / "selections" / ("a" * 32)),
                               "lease_ready": True, "previous": None}, self.root)
        self.assertTrue(self.transfer()["cloud_verified"])
        self.assertEqual(self.service_checks, ["finalfm@green.service"])
        # Negative control: the gate reads the authoritative slot again even
        # when the same completed archive already has a verified cloud copy.
        slot_state.write_state({"slot": "blue", "selection": str(self.root / "selections" / ("a" * 32)),
                               "lease_ready": True, "previous": None}, self.root)
        self.assertEqual(self.transfer()["event"], "cloud_backup_already_verified")
        self.assertEqual(self.service_checks, ["finalfm@green.service", "finalfm@blue.service"])

    def test_temporal_dumps_and_hashes_are_uploaded_and_validated_again_after_exact_download(self):
        self.receipt, self.archive, self.snapshot = self.make_archive(temporal=True)
        with patch("s3_backup.verify_temporal", wraps=s3_backup.verify_temporal) as validation:
            result = self.transfer()
        self.assertEqual(validation.call_count, 2, "validate Temporal before PUT and after exact-version GET")
        self.assertTrue(result["temporal_dumps_validated"])
        self.assertFalse(result["temporal_restore_verified"])
        self.assertEqual(result["temporal_files_sha256"], self.receipt["temporal_files_sha256"])
        body = self.objects[result["object_key"]][0]
        self.assertEqual(body, self.archive.read_bytes())
        with tarfile.open(fileobj=io.BytesIO(body), mode="r:gz") as uploaded:
            for name, digest in self.receipt["temporal_files_sha256"].items():
                copy = self.root / ("uploaded-" + name)
                copy.write_bytes(uploaded.extractfile("temporal/" + name).read())
                self.assertEqual(recovery.sha256(copy), digest)
        destination = self.root / "paired-retrieved.tar.gz"
        downloaded = self.transfer(download_to=destination)
        self.assertTrue(downloaded["temporal_dumps_validated"])
        self.assertEqual(destination.read_bytes(), body)

    def test_corrupt_missing_and_partial_temporal_sets_refuse_before_upload(self):
        mutations = {
            "corrupt_dump": lambda root: (root / "rill_temporal.dump").write_bytes(b"PGDMP changed dump"),
            "missing_visibility": lambda root: (root / "rill_temporal_visibility.dump").unlink(),
            "missing_checksum_file": lambda root: (root / "FILES.sha256").unlink(),
            "changed_checksum_file": lambda root: (root / "FILES.sha256").write_text("incorrect checksums\n"),
            "changed_configuration": lambda root: (root / "compose.yaml").write_text("unrecorded image\n"),
            "missing_entire_set": shutil.rmtree,
        }
        for name, mutation in mutations.items():
            with self.subTest(mutation=name):
                self.calls.clear()
                self.receipt, self.archive, self.snapshot = self.make_archive(temporal=True, mutate_temporal=mutation)
                with self.assertRaises(RuntimeError):
                    self.transfer()
                self.assertNotIn("put-object", self.calls)
                self.assertFalse((self.paths.ops / "cloud-backup.json").exists())
        self.receipt, self.archive, self.snapshot = self.make_archive(temporal=True)
        del self.receipt["temporal_files_sha256"]["rill_temporal_visibility.dump"]
        self.private_json(self.paths.ops / "local-backup.json", self.receipt)
        self.calls.clear()
        with self.assertRaisesRegex(RuntimeError, "both Temporal dumps"):
            self.transfer()
        self.assertNotIn("put-object", self.calls)

    def test_downloaded_temporal_payload_is_revalidated_before_cloud_success(self):
        self.transfer()
        prior = (self.paths.ops / "cloud-backup.json").read_bytes()
        self.receipt, self.archive, self.snapshot = self.make_archive(temporal=True)
        validation, count = s3_backup.verify_temporal, 0

        def missing_downloaded_dump(stage, receipt):
            nonlocal count
            count += 1
            if count == 2:
                (stage / "temporal/rill_temporal_visibility.dump").unlink()
            return validation(stage, receipt)

        with patch("s3_backup.verify_temporal", side_effect=missing_downloaded_dump):
            with self.assertRaisesRegex(RuntimeError, "Temporal backup is incomplete"):
                self.transfer()
        self.assertEqual(count, 2)
        self.assertEqual((self.paths.ops / "cloud-backup.json").read_bytes(), prior)

    def test_uncertain_put_is_reconciled_by_head_without_another_copy(self):
        self.lose_put = True
        with self.assertRaises(subprocess.TimeoutExpired):
            self.transfer()
        self.assertFalse((self.paths.ops / "cloud-backup.json").exists())
        result = self.transfer()
        self.assertTrue(result["cloud_verified"])
        self.assertEqual(self.calls.count("put-object"), 1)
        self.assertTrue(self.archive.exists())

    def test_identity_and_bucket_safety_fail_before_any_upload(self):
        for mutation in ("account", "principal", "bucket_owner", "region", "versioning", "public", "policy", "ownership", "encryption"):
            with self.subTest(mutation=mutation):
                self.calls.clear()
                self.caller = {"Account": self.config["expected_account_id"], "Arn": self.config["expected_principal_arn"]}
                self.failures = {}
                real = self.run_cli

                def bad_metadata(arguments, **options):
                    if mutation == "account":
                        self.caller["Account"] = "999999999999"
                    if mutation == "principal":
                        self.caller["Arn"] = "arn:aws:iam::123456789012:user/unapproved"
                    if mutation == "bucket_owner":
                        self.failures["head-bucket"] = "403"
                    value = real(arguments, **options)
                    operation = arguments[2] if len(arguments) > 2 else ""
                    replacement = {"head-bucket": {"BucketRegion": "us-west-2"}, "get-bucket-versioning": {"Status": "Suspended"},
                                   "get-public-access-block": {"PublicAccessBlockConfiguration": {}}, "get-bucket-policy-status": {"PolicyStatus": {"IsPublic": True}},
                                   "get-bucket-ownership-controls": {"OwnershipControls": {"Rules": [{"ObjectOwnership": "ObjectWriter"}]}},
                                   "get-bucket-encryption": {"ServerSideEncryptionConfiguration": {"Rules": [{"ApplyServerSideEncryptionByDefault": {"SSEAlgorithm": "aws:kms"}}]}}}
                    target = {"region": "head-bucket", "versioning": "get-bucket-versioning", "public": "get-public-access-block",
                              "policy": "get-bucket-policy-status", "ownership": "get-bucket-ownership-controls", "encryption": "get-bucket-encryption"}.get(mutation)
                    return self.response(arguments, replacement[operation]) if operation == target else value

                with patch("s3_backup.subprocess.run", side_effect=bad_metadata), self.assertRaises(RuntimeError):
                    self.transfer()
                self.assertNotIn("put-object", self.calls)
                self.assertFalse((self.paths.ops / "cloud-backup.json").exists())

    def test_absent_bucket_policy_still_requires_private_bucket_controls(self):
        self.policy_missing = True
        self.assertTrue(self.transfer()["cloud_verified"])

    def test_explicit_ohio_region_passes_only_when_the_actual_bucket_matches(self):
        self.config["region"] = "us-east-2"
        self.private_json(self.paths.config, self.config)
        with self.assertRaisesRegex(RuntimeError, "pinned region"):
            self.transfer()  # Configured Ohio; fixture bucket is still N. Virginia.
        self.assertNotIn("put-object", self.calls)
        self.assertFalse((self.paths.ops / "cloud-backup.json").exists())
        self.bucket_region = "us-east-2"
        result = self.transfer()
        self.assertEqual(result["region"], "us-east-2")
        self.assertTrue(result["cloud_verified"])

    def test_download_failure_keeps_previous_cloud_success_and_all_local_archives(self):
        self.transfer()
        before = (self.paths.ops / "cloud-backup.json").read_bytes()
        self.receipt, self.archive, self.snapshot = self.make_archive()
        self.corrupt_get = True
        archives = sorted(self.paths.backups.iterdir())
        with self.assertRaisesRegex(RuntimeError, "size/hash"):
            self.transfer()
        self.assertEqual((self.paths.ops / "cloud-backup.json").read_bytes(), before)
        self.assertEqual(sorted(self.paths.backups.iterdir()), archives)
        self.assertTrue(all(not p.exists() for p in self.credential_copies))

    def test_private_credentials_missing_wrong_owner_mode_symlink_and_profile_never_fall_back(self):
        original = self.credentials
        for mutation in ("mode", "owner", "missing", "symlink", "profile", "process"):
            with self.subTest(mutation=mutation):
                self.calls.clear()
                if self.paths.credentials.is_symlink():
                    self.paths.credentials.unlink()
                self.paths.credentials.write_bytes(original)
                self.paths.credentials.chmod(0o600)
                if mutation == "mode":
                    self.paths.credentials.chmod(0o644)
                if mutation == "missing":
                    self.paths.credentials.unlink()
                if mutation == "symlink":
                    self.paths.credentials.unlink()
                    self.paths.credentials.symlink_to(self.paths.config)
                if mutation == "profile":
                    self.paths.credentials.write_bytes(original + b"\n[default]\naws_access_key_id=work\naws_secret_access_key=work\n")
                if mutation == "process":
                    self.paths.credentials.write_bytes(original + b"credential_process=unapproved\n")
                owner = os.getuid() + 1 if mutation == "owner" else os.getuid()
                with patch("s3_backup.ROOT_UID", owner), self.assertRaises((RuntimeError, OSError)):
                    self.transfer()
                self.assertEqual(self.calls, [])
        if self.paths.credentials.is_symlink():
            self.paths.credentials.unlink()

    def test_oversize_and_inactive_app_refuse_without_cloud_calls(self):
        with self.archive.open("r+b") as archive:
            archive.truncate(s3_backup.MAX_PUT_BYTES + 1)
        with self.assertRaisesRegex(RuntimeError, "5,000,000,000"):
            self.transfer()
        self.assertEqual(self.calls, [])
        self.active = False
        with self.assertRaisesRegex(RuntimeError, "live application is active"):
            self.transfer()
        self.assertEqual(self.calls, [])

    def test_backup_lock_excludes_local_pruning_and_overlapping_uploads(self):
        lock = self.paths.ops / "backup.lock"
        lock.touch(mode=0o600)
        with lock.open("r+") as file:
            fcntl.flock(file, fcntl.LOCK_EX | fcntl.LOCK_NB)
            with self.assertRaises(BlockingIOError):
                self.transfer()
        self.assertEqual(self.calls, [])
        with s3_backup.backup_lock(self.paths):
            with lock.open("r+") as second:
                with self.assertRaises(BlockingIOError):
                    fcntl.flock(second, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_disk_pressure_and_unbounded_receipt_refuse_before_get_object(self):
        client = Mock()
        for size in (self.receipt["archive_bytes"], -1, s3_backup.MAX_PUT_BYTES + 1):
            with self.subTest(size=size), patch("s3_backup.shutil.disk_usage", return_value=type("Disk", (), {"free": 0})()):
                receipt = dict(self.receipt, archive_bytes=size)
                with self.assertRaises(RuntimeError):
                    s3_backup.get_verified(client, receipt, "recovery/fixture", "fixture-version", self.root / "download.tar.gz", self.root)
        client.s3.assert_not_called()

    def test_linked_archive_cannot_escape_validation_or_reach_cloud_write(self):
        before = recovery.sha256(self.data / recovery.DATABASE)
        with tarfile.open(self.archive, "w:gz") as bundle:
            member = tarfile.TarInfo("snapshot/audio/escaped")
            member.type, member.linkname = tarfile.SYMTYPE, str(self.data / recovery.DATABASE)
            bundle.addfile(member)
        receipt = dict(self.receipt, archive_bytes=self.archive.stat().st_size, archive_sha256=recovery.sha256(self.archive))
        self.private_json(self.paths.ops / "local-backup.json", receipt)
        with self.assertRaisesRegex(RuntimeError, "unsafe"):
            self.transfer()
        self.assertEqual(recovery.sha256(self.data / recovery.DATABASE), before)
        self.assertNotIn("put-object", self.calls)

    def test_audio_pair_and_sqlite_validation_run_before_cloud_write(self):
        def missing_audio(snapshot, manifest):
            (snapshot / "audio" / ("a" * 24 + ".wav")).unlink()
            del manifest["files"]["audio/" + "a" * 24 + ".wav"]

        def corrupt_database(snapshot, manifest):
            (snapshot / recovery.DATABASE).write_bytes(b"invalid SQLite recovery fixture")
            manifest["files"][recovery.DATABASE] = recovery.sha256(snapshot / recovery.DATABASE)

        def missing_opus(snapshot, manifest):
            name = "audio/" + "b" * 24 + ".mp4"
            (snapshot / name).unlink()
            del manifest["files"][name]

        for mutation in (missing_audio, missing_opus, corrupt_database):
            with self.subTest(mutation=mutation.__name__):
                self.calls.clear()
                self.receipt, self.archive, self.snapshot = self.make_archive(mutation)
                with self.assertRaises((RuntimeError, sqlite3.DatabaseError)):
                    self.transfer()
                self.assertNotIn("put-object", self.calls)
                self.assertFalse((self.paths.ops / "cloud-backup.json").exists())

    def test_recovery_download_retains_exact_archive_without_refreshing_receipt(self):
        published = self.transfer()
        cloud_before = (self.paths.ops / "cloud-backup.json").read_bytes()
        self.archive.unlink()  # Cloud retrieval does not need retained local bytes.
        self.calls.clear()
        destination = self.root / "retrieved.tar.gz"
        result = self.transfer(download_to=destination)
        self.assertEqual(result["object_version"], published["object_version"])
        self.assertEqual(recovery.sha256(destination), published["archive_sha256"])
        self.assertEqual(destination.stat().st_mode & 0o777, 0o600)
        self.assertEqual(result["recovery_point"], self.receipt["recovery_point"])
        self.assertFalse(result["application_restore_verified"])
        self.assertNotIn("put-object", self.calls)
        self.assertEqual((self.paths.ops / "cloud-backup.json").read_bytes(), cloud_before)
        with self.assertRaisesRegex(RuntimeError, "fresh"):
            self.transfer(download_to=destination)

    def test_cli_v1_and_transfer_failure_logs_do_not_expose_private_data(self):
        self.cli_version = "aws-cli/1.42 fixture"
        with self.assertRaisesRegex(RuntimeError, "CLI v2"):
            self.transfer()
        self.assertEqual(self.calls, ["version"])
        self.cli_version = "aws-cli/2.37.10 fixture"
        self.failures["get-object"] = "AccessDenied"
        output = io.StringIO()
        with patch("s3_backup.Paths", return_value=self.paths), patch("s3_backup.os.geteuid", return_value=0), patch("sys.argv", ["s3_backup.py"]), contextlib.redirect_stdout(output):
            with self.assertRaises(SystemExit) as stopped:
                s3_backup.main()
        self.assertEqual(stopped.exception.code, 1)
        log = json.loads(output.getvalue())
        self.assertEqual(log, {"event": "cloud_backup_failed", "error_type": "AWSCommandError", "operation": "get-object", "code": "AccessDenied"})
        self.assertNotIn("fixture-secret", output.getvalue())
        self.assertNotIn("private fictional transcript", output.getvalue())
        self.assertFalse((self.paths.ops / "cloud-backup.json").exists())

    def test_failure_projection_exposes_only_fixed_guards_or_sanitized_aws_codes(self):
        guard = s3_backup.BackupGuardError("Bucket versioning must be enabled")
        self.assertEqual(s3_backup.failure_event(guard), {"event": "cloud_backup_failed", "error_type": "BackupGuardError",
                                                        "reason": "Bucket versioning must be enabled"})
        aws = s3_backup.AWSCommandError("head-object", "403")
        self.assertEqual(s3_backup.failure_event(aws), {"event": "cloud_backup_failed", "error_type": "AWSCommandError",
                                                      "operation": "head-object", "code": "403"})
        for error in (RuntimeError("fixture-secret and private transcript"),
                      subprocess.TimeoutExpired(["fixture-secret"], 600, stderr="private transcript")):
            event = s3_backup.failure_event(error)
            self.assertEqual(set(event), {"event", "error_type"})
            self.assertNotIn("fixture-secret", json.dumps(event))
            self.assertNotIn("private transcript", json.dumps(event))


if __name__ == "__main__":
    unittest.main()
