#!/usr/bin/env python3
"""Copy a completed local recovery archive to pinned private S3 and verify retrieval."""

import argparse
import base64
import configparser
from contextlib import contextmanager
from dataclasses import dataclass
from datetime import datetime, timezone
import fcntl
import json
import os
from pathlib import Path, PurePosixPath
import re
import shutil
import signal
import stat
import subprocess
import tarfile
import tempfile

import recovery
import scheduled_backup
import slot_state


ROOT_UID = 0
MAX_PUT_BYTES = 5_000_000_000  # Conservative 5 GB single-PutObject ceiling; no multipart.
MAX_EXPANDED_BYTES = 2 * MAX_PUT_BYTES
PROFILE = "finalfm-backup"
PUBLIC_BLOCKS = ("BlockPublicAcls", "IgnorePublicAcls", "BlockPublicPolicy", "RestrictPublicBuckets")


@dataclass(frozen=True)
class Paths:
    config: Path = Path("/srv/finalfm/selected/secrets/backup-s3.json")
    credentials: Path = Path("/srv/finalfm/selected/secrets/aws-backup-credentials")
    backups: Path = Path("/var/backups/finalfm")
    ops: Path = Path("/var/lib/finalfm-ops")
    aws: Path = Path("/usr/local/bin/aws")
    root: Path = slot_state.ROOT

    @property
    def service(self):
        return slot_state.live_service(self.root)


class BackupGuardError(RuntimeError):
    """One fixed guard reason authored in this module, without input payloads."""

    def __init__(self, reason):
        self.reason = reason
        super().__init__(reason)


def require(condition, message):
    if not condition:
        raise BackupGuardError(message)


def private_directory(path):
    info = path.lstat()
    require(path.is_absolute() and path.resolve(strict=True) == path and stat.S_ISDIR(info.st_mode)
            and info.st_uid == ROOT_UID and not info.st_mode & 0o022, "Use provisioned root-owned real directories")


def private_read(path, limit=65536):
    private_directory(path.parent)
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    try:
        info = os.fstat(fd)
        require(stat.S_ISREG(info.st_mode) and info.st_uid == ROOT_UID and stat.S_IMODE(info.st_mode) == 0o600
                and info.st_size <= limit, "Use a bounded root-owned mode-0600 file")
        with os.fdopen(fd, "rb", closefd=False) as stream:
            raw = stream.read(limit + 1)
        require(len(raw) <= limit, "Private file exceeds its bound")
        return raw
    finally:
        os.close(fd)


def settings(paths):
    # Pin the directory once so both files come from one selected secret set.
    # The files themselves must still be real root-only files, never symlinks.
    directory = paths.config.parent.resolve(strict=True)
    credentials_directory = directory if paths.credentials.parent == paths.config.parent else paths.credentials.parent.resolve(strict=True)
    value = json.loads(private_read(directory / paths.config.name, 4096))
    require(set(value) == {"bucket", "region", "expected_account_id", "expected_principal_arn"}, "Use the exact S3 backup configuration fields")
    require(isinstance(value["bucket"], str) and re.fullmatch(r"[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]", value["bucket"])
            and ".." not in value["bucket"] and not re.fullmatch(r"[0-9.]+", value["bucket"]), "Use one ordinary S3 bucket name")
    require(isinstance(value["region"], str) and re.fullmatch(r"[a-z]{2}-[a-z]+-[0-9]+", value["region"])
            and isinstance(value["expected_account_id"], str) and re.fullmatch(r"\d{12}", value["expected_account_id"]),
            "Pin the personal account and explicitly configured commercial AWS region")
    require(isinstance(value["expected_principal_arn"], str) and re.fullmatch(
        r"arn:aws:iam::" + value["expected_account_id"] + r":user/[A-Za-z0-9+=,.@_/-]{1,512}", value["expected_principal_arn"]),
        "Pin one dedicated IAM backup user ARN")
    raw = private_read(credentials_directory / paths.credentials.name, 16384)
    credentials = configparser.ConfigParser(interpolation=None)
    credentials.read_string(raw.decode())
    require(credentials.sections() == [PROFILE] and not credentials.defaults(), "Credentials must contain only finalfm-backup")
    fields = dict(credentials[PROFILE])
    require(set(fields) in ({"aws_access_key_id", "aws_secret_access_key"},
                           {"aws_access_key_id", "aws_secret_access_key", "aws_session_token"})
            and all(v.strip() for v in fields.values()), "Use explicit keys only; role/process/default credential fallback is forbidden")
    return value, raw


@contextmanager
def backup_lock(paths):
    for directory in (paths.backups, paths.ops):
        private_directory(directory)
    fd = os.open(paths.ops / "backup.lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        info = os.fstat(fd)
        require(stat.S_ISREG(info.st_mode) and info.st_uid == ROOT_UID and stat.S_IMODE(info.st_mode) == 0o600,
                "Use the existing private backup lock inode")
        fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        yield
    finally:
        os.close(fd)


class AWSCommandError(RuntimeError):
    def __init__(self, operation, code="unclassified"):
        self.operation, self.code = operation, code
        super().__init__("AWS backup command failed")  # Never expose stderr, credentials or payloads.


def failure_event(error):
    result = {"event": "cloud_backup_failed", "error_type": type(error).__name__}
    if isinstance(error, AWSCommandError):
        result.update(operation=error.operation, code=error.code)
    elif isinstance(error, BackupGuardError):
        result["reason"] = error.reason
    return result


class AWSCLI:
    def __init__(self, executable, credentials, config):
        resolved = executable.resolve(strict=True)
        info = resolved.stat()
        require(executable.is_absolute() and stat.S_ISREG(info.st_mode) and info.st_uid == ROOT_UID
                and not info.st_mode & 0o022 and info.st_mode & 0o111, "Install the official AWS CLI v2 as a root-owned executable")
        self.executable, self.config = str(resolved), config
        # Construct from nothing. No ambient profiles, keys, endpoint/proxy/CA
        # overrides, web identity, container credentials or IMDS are inherited.
        self.env = {"PATH": "/usr/bin:/bin", "LANG": "C.UTF-8", "LC_ALL": "C.UTF-8",
                    "AWS_CONFIG_FILE": "/dev/null", "AWS_SHARED_CREDENTIALS_FILE": str(credentials),
                    "AWS_PROFILE": PROFILE, "AWS_REGION": config["region"], "AWS_DEFAULT_REGION": config["region"],
                    "AWS_EC2_METADATA_DISABLED": "true", "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS": "true",
                    "AWS_PAGER": "", "AWS_CLI_AUTO_PROMPT": "off", "AWS_MAX_ATTEMPTS": "1", "AWS_RETRY_MODE": "standard"}
        version = self.run(["--version"], timeout=15).strip()
        require(version.startswith("aws-cli/2."), "Only AWS CLI v2 is supported")

    def run(self, arguments, timeout):
        result = subprocess.run([self.executable, *arguments], env=self.env, stdin=subprocess.DEVNULL,
                                capture_output=True, text=True, timeout=timeout)
        if result.returncode:
            # AWS CLI's service errors include the code in parentheses. Unknown
            # formats fail closed; only a recognized missing object admits PUT.
            match = re.search(r"\(([A-Za-z0-9]{1,64})\)\s+(?:when calling|occurred)", result.stderr)
            raise AWSCommandError(arguments[1] if len(arguments) > 1 else "version", match[1] if match else "unclassified")
        require(len(result.stdout) <= 65536, "AWS metadata response exceeds its bound")
        return result.stdout

    def call(self, service, operation, *arguments, transfer=False):
        common = ["--profile", PROFILE, "--region", self.config["region"], "--output", "json", "--no-cli-pager",
                  "--no-cli-auto-prompt", "--cli-error-format", "legacy", "--cli-connect-timeout", "10",
                  "--cli-read-timeout", "60" if transfer else "30"]
        raw = self.run([service, operation, *arguments, *common], timeout=600 if transfer else 60)
        result = json.loads(raw) if raw.strip() else {}
        require(isinstance(result, dict), "AWS command must return bounded object metadata")
        return result

    def s3(self, operation, *arguments, transfer=False):
        return self.call("s3api", operation, "--bucket", self.config["bucket"],
                         "--expected-bucket-owner", self.config["expected_account_id"], *arguments, transfer=transfer)


def check_cloud(client, config):
    caller = client.call("sts", "get-caller-identity")
    require(caller.get("Account") == config["expected_account_id"] and caller.get("Arn") == config["expected_principal_arn"],
            "AWS caller differs from the pinned personal account/principal")
    bucket = client.s3("head-bucket")
    require(bucket.get("BucketRegion") == config["region"], "Bucket must be in the pinned region")
    blocks = client.s3("get-public-access-block").get("PublicAccessBlockConfiguration", {})
    require(all(blocks.get(k) is True for k in PUBLIC_BLOCKS), "All S3 public access blocks must be enabled")
    try:
        policy_private = client.s3("get-bucket-policy-status").get("PolicyStatus", {}).get("IsPublic") is False
    except AWSCommandError as error:
        if error.code != "NoSuchBucketPolicy":
            raise
        policy_private = True  # No bucket policy; public blocks and disabled ACLs still apply.
    require(policy_private, "Bucket policy must be private")
    rules = client.s3("get-bucket-ownership-controls").get("OwnershipControls", {}).get("Rules", [])
    require(rules == [{"ObjectOwnership": "BucketOwnerEnforced"}], "Bucket owner enforcement must disable object ACLs")
    require(client.s3("get-bucket-versioning").get("Status") == "Enabled", "Bucket versioning must be enabled")
    rules = client.s3("get-bucket-encryption").get("ServerSideEncryptionConfiguration", {}).get("Rules", [])
    require(len(rules) == 1 and rules[0].get("ApplyServerSideEncryptionByDefault") == {"SSEAlgorithm": "AES256"},
            "Bucket default encryption must be SSE-S3 AES256")


def local_receipt(paths, now):
    value = json.loads(private_read(paths.ops / "local-backup.json"))
    require(value.get("event") == "local_backup_complete", "Require a completed, restarted local backup")
    archive = Path(value["archive"])
    require(archive.parent == paths.backups and scheduled_backup.ARCHIVE.fullmatch(archive.name) and not archive.is_symlink(),
            "Select only the exact scheduled archive in the provisioned backup directory")
    info = archive.stat()
    require(stat.S_ISREG(info.st_mode) and info.st_uid == ROOT_UID and stat.S_IMODE(info.st_mode) == 0o600,
            "Archive must remain a private root-owned regular file")
    require(0 < info.st_size <= MAX_PUT_BYTES and info.st_size == value["archive_bytes"], "Single PutObject supports at most 5,000,000,000 bytes")
    for field in ("archive_sha256", "artifact_sha256", "database_contents_sha256"):
        require(isinstance(value[field], str) and re.fullmatch(r"[a-f0-9]{64}", value[field]), "Require exact local backup hashes")
    point = datetime.fromisoformat(value["recovery_point"].replace("Z", "+00:00"))
    require(point.tzinfo is not None and point <= now, "Use the actual nonfuture recovery timestamp")
    return value, archive


def object_key(receipt):
    return "recovery/" + Path(receipt["archive"]).name.removesuffix(".tar.gz") + "-" + receipt["archive_sha256"] + ".tar.gz"


def verify_temporal(stage, receipt):
    directory = stage / "temporal"
    hashes = receipt.get("temporal_files_sha256")
    require(directory.exists() == (hashes is not None), "Temporal backup differs from the local recovery evidence")
    if hashes is None:
        return {}
    require(isinstance(hashes, dict) and set(hashes) == set(scheduled_backup.TEMPORAL_FILES)
            and all(isinstance(value, str) and re.fullmatch(r"[a-f0-9]{64}", value) for value in hashes.values()),
            "Require both Temporal dumps and configuration hashes")
    require(directory.is_dir() and {path.name for path in directory.iterdir()} == set(scheduled_backup.TEMPORAL_FILES) | {"FILES.sha256"},
            "Temporal backup is incomplete")
    require(all((directory / name).is_file() and recovery.sha256(directory / name) == hashes[name]
                for name in scheduled_backup.TEMPORAL_FILES), "Temporal backup bytes differ from their checksums")
    expected = "".join(f"{hashes[name]}  {name}\n" for name in scheduled_backup.TEMPORAL_FILES)
    require((directory / "FILES.sha256").read_text() == expected, "Temporal checksum manifest differs from the recovery evidence")
    for name in ("rill_temporal.dump", "rill_temporal_visibility.dump"):
        with (directory / name).open("rb") as source:
            require(source.read(5) == b"PGDMP", "Temporal dump is not a PostgreSQL custom archive")
    return {"temporal_dumps_validated": True, "temporal_restore_verified": False}


def verify_archive(archive, receipt, temporary):
    require(archive.stat().st_size == receipt["archive_bytes"] and recovery.sha256(archive) == receipt["archive_sha256"],
            "Archive size/hash differs from the verified local receipt")
    with tempfile.TemporaryDirectory(prefix=".validate-", dir=temporary) as directory:
        stage = Path(directory)
        with tarfile.open(archive, "r:gz") as bundle:
            members = bundle.getmembers()
            require(len(members) <= 100000, "Archive has too many entries")
            names, expanded = set(), 0
            for member in members:
                name = PurePosixPath(member.name)
                require(not name.is_absolute() and ".." not in name.parts and member.name not in names
                        and (member.isfile() or member.isdir()), "Archive contains linked, duplicate or unsafe entries")
                names.add(member.name)
                allowed = member.name in ("snapshot", "snapshot/audio", "temporal") and member.isdir() or (
                    member.name in ("release.tar.gz", "snapshot/backup.json", "snapshot/finalfm.sqlite") and member.isfile()) or (
                    len(name.parts) > 2 and name.parts[:2] == ("snapshot", "audio")) or (
                    len(name.parts) == 2 and name.parts[0] == "temporal"
                    and name.parts[1] in (*scheduled_backup.TEMPORAL_FILES, "FILES.sha256") and member.isfile())
                require(allowed, "Archive contains an entry outside the recovery contract")
                expanded += member.size if member.isfile() else 0
            require(expanded <= MAX_EXPANDED_BYTES and shutil.disk_usage(stage).free >= expanded + 512 * 1024 * 1024,
                    "Insufficient bounded space for archive validation")
            # Copy regular bytes only, preserving no tar ownership, links or modes.
            for member in members:
                target = stage / member.name
                if member.isdir():
                    target.mkdir(mode=0o700, parents=True, exist_ok=True)
                else:
                    target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
                    with bundle.extractfile(member) as source, target.open("xb") as destination:
                        shutil.copyfileobj(source, destination)
                    target.chmod(0o600)
        snapshot = stage / "snapshot"
        manifest = json.loads((snapshot / recovery.MANIFEST).read_text())
        require(manifest.get("format") == 1 and manifest["created_at"] == receipt["recovery_point"]
                and manifest["artifact_sha256"] == receipt["artifact_sha256"]
                and manifest["database"]["contents_sha256"] == receipt["database_contents_sha256"],
                "Archive manifest differs from the local recovery evidence")
        recovery.validate_payload(snapshot, manifest)
        require(recovery.sha256(stage / "release.tar.gz") == receipt["artifact_sha256"], "Embedded release archive differs from its identity")
        temporal = verify_temporal(stage, receipt)
        return {"snapshot_validated": True, "sqlite_integrity_validated": True, "audio_pairs_validated": True,
                "audio_files": len(list((snapshot / "audio").glob("*.json"))), "release_archive_validated": True,
                "application_restore_verified": False, **temporal}


def checksum(receipt):
    return base64.b64encode(bytes.fromhex(receipt["archive_sha256"])).decode()


def check_object(value, receipt, version=None):
    actual_version = value.get("VersionId")
    require(isinstance(actual_version, str) and 0 < len(actual_version) <= 1024 and actual_version != "null"
            and (version is None or actual_version == version), "Require the exact nonnull S3 object version")
    require(value.get("ContentLength") == receipt["archive_bytes"] and value.get("ServerSideEncryption") == "AES256"
            and value.get("ChecksumSHA256") == checksum(receipt) and not value.get("DeleteMarker", False),
            "S3 object differs in size/encryption/checksum")
    require(value.get("Metadata", {}).get("archive-sha256") == receipt["archive_sha256"], "S3 object content identity differs")
    return actual_version


def get_verified(client, receipt, key, version, destination, temporary):
    require(type(receipt["archive_bytes"]) is int and 0 < receipt["archive_bytes"] <= MAX_PUT_BYTES,
            "Downloaded archive must fit the single-object bound")
    require(shutil.disk_usage(destination.parent).free >= receipt["archive_bytes"] + 512 * 1024 * 1024,
            "Insufficient space for bounded cloud download")
    value = client.s3("get-object", "--key", key, "--version-id", version, "--checksum-mode", "ENABLED",
                      str(destination), transfer=True)
    check_object(value, receipt, version)
    destination.chmod(0o600)
    return verify_archive(destination, receipt, temporary)


def same_backup(prior, config, receipt):
    return prior.get("cloud_verified") is True and prior.get("verification") == "exact_version_archive_sqlite_audio" and (
        all(prior.get(k) == config[k] for k in config) and
        all(prior.get(k) == receipt[k] for k in ("archive", "archive_sha256", "archive_bytes", "artifact_sha256", "database_contents_sha256", "recovery_point"))
        and prior.get("temporal_files_sha256") == receipt.get("temporal_files_sha256")
        and prior.get("object_key") == object_key(receipt) and isinstance(prior.get("object_version"), str)
        and prior["object_version"] not in ("", "null"))


def transfer(paths, now, download_to=None):
    config, credentials = settings(paths)
    with backup_lock(paths):
        if download_to is None:
            result = subprocess.run(["/usr/bin/systemctl", "is-active", paths.service], env={"PATH": "/usr/bin:/bin"},
                                    stdin=subprocess.DEVNULL, capture_output=True, text=True, timeout=15)
            require(result.returncode == 0 and result.stdout.strip() == "active", "Copy only while the live application is active")
            receipt, archive = local_receipt(paths, now)
        else:
            require(download_to.is_absolute() and not download_to.exists() and not download_to.is_symlink(), "Use a fresh retained-archive path")
            private_directory(download_to.parent)
            require(not download_to.is_relative_to(Path("/var/lib/finalfm")), "Never download into live application data")
            receipt = json.loads(private_read(paths.ops / "cloud-backup.json"))
            require(receipt.get("cloud_verified") is True and receipt.get("verification") == "exact_version_archive_sqlite_audio"
                    and all(receipt.get(k) == config[k] for k in config) and receipt.get("object_key") == object_key(receipt),
                    "Select the exact verified cloud receipt for this account/bucket")
        if download_to is None and (paths.ops / "cloud-backup.json").exists():
            prior = json.loads(private_read(paths.ops / "cloud-backup.json"))
            if same_backup(prior, config, receipt):
                return {"event": "cloud_backup_already_verified", "cloud_verified": True,
                        "recovery_point": prior["recovery_point"], "verified_at": prior["verified_at"], "archive_sha256": prior["archive_sha256"]}
        with tempfile.TemporaryDirectory(prefix=".s3-backup-", dir=paths.ops if download_to is None else download_to.parent) as directory:
            temporary = Path(directory)
            frozen_credentials = temporary / "credentials"
            frozen_credentials.write_bytes(credentials)
            frozen_credentials.chmod(0o600)
            client = AWSCLI(paths.aws, frozen_credentials, config)
            check_cloud(client, config)
            key = object_key(receipt)
            downloaded = temporary / "retrieved.tar.gz"
            if download_to is not None:
                head = client.s3("head-object", "--key", key, "--version-id", receipt["object_version"], "--checksum-mode", "ENABLED")
                version = check_object(head, receipt, receipt["object_version"])
            else:
                verify_archive(archive, receipt, temporary)
                try:
                    head = client.s3("head-object", "--key", key, "--checksum-mode", "ENABLED")
                except AWSCommandError as error:
                    if error.code not in ("404", "NoSuchKey", "NotFound"):
                        raise
                    created = client.s3("put-object", "--key", key, "--body", str(archive), "--content-length", str(receipt["archive_bytes"]),
                                        "--server-side-encryption", "AES256", "--checksum-algorithm", "SHA256", "--checksum-sha256", checksum(receipt),
                                        "--metadata", json.dumps({"archive-sha256": receipt["archive_sha256"]}), "--if-none-match", "*", transfer=True)
                    created_version = created.get("VersionId")
                    require(isinstance(created_version, str) and created_version not in ("", "null"), "PUT must return an immutable object version")
                    head = client.s3("head-object", "--key", key, "--version-id", created_version, "--checksum-mode", "ENABLED")
                    require(head.get("VersionId") == created_version, "HEAD must retain the exact created object version")
                version = check_object(head, receipt)
            evidence = get_verified(client, receipt, key, version, downloaded, temporary)
            verified = {**config, **receipt, **evidence, "event": "cloud_backup_complete", "cloud_verified": True,
                        "object_key": key, "object_version": version, "verification": "exact_version_archive_sqlite_audio",
                        "verified_at": datetime.now(timezone.utc).isoformat()}
            if download_to is not None:
                # The staging directory uses the destination filesystem. Linking
                # is atomic and refuses an unexpected existing destination.
                with downloaded.open("rb") as stream:
                    os.fsync(stream.fileno())
                os.link(downloaded, download_to)
                recovery.fsync_directory(download_to.parent)
                return {"event": "cloud_recovery_archive_verified", "archive": str(download_to),
                        "archive_sha256": receipt["archive_sha256"], "object_key": key, "object_version": version,
                        "recovery_point": receipt["recovery_point"], **evidence}
            scheduled_backup.write_receipt(paths.ops / "cloud-backup.json", verified)
            return verified


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--download-to", type=Path, help="Retain the exact verified cloud archive at a new path for a separate restore rehearsal")
    args = parser.parse_args()
    if os.geteuid() != 0:
        parser.error("Run as root with the dedicated personal-account backup files")
    os.umask(0o077)
    signal.signal(signal.SIGTERM, scheduled_backup.interrupted)
    signal.signal(signal.SIGINT, scheduled_backup.interrupted)
    try:
        print(json.dumps(transfer(Paths(), datetime.now(timezone.utc), args.download_to), sort_keys=True))
    except Exception as error:
        print(json.dumps(failure_event(error), sort_keys=True))
        raise SystemExit(1)


if __name__ == "__main__":
    main()
