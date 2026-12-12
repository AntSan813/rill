#!/usr/bin/env python3
"""Daily local recovery archives; cloud copies remain a separate deployment check."""

import argparse
from dataclasses import dataclass
from datetime import datetime, timezone
import fcntl
import json
import os
from pathlib import Path
import re
import select
import shutil
import signal
import subprocess
import tarfile
import tempfile
import time

import recovery
from slot_state import live_service, live_slot


@dataclass(frozen=True)
class Paths:
    data: Path = Path("/var/lib/finalfm")
    backups: Path = Path("/var/backups/finalfm")
    ops: Path = Path("/var/lib/finalfm-ops")
    current: Path = Path("/srv/finalfm/current")
    temporal: Path = Path("/srv/finalfm-temporal")
    temporal_env: Path = Path("/etc/finalfm-temporal/compose.env")

    @property
    def service(self):
        return live_service(self.current.parent)


ARCHIVE = re.compile(r"scheduled-\d{8}T\d{12}Z\.tar\.gz")
TEMPORAL_DATABASES = ("rill_temporal", "rill_temporal_visibility")
TEMPORAL_FILES = tuple(database + ".dump" for database in TEMPORAL_DATABASES) + ("compose.yaml", "images.json")
DISK_HEADROOM = 512 * 1024 * 1024


def temporal_installed(paths):
    # An absent optional installation is normal. A present but broken one must
    # never produce a successful backup without its workflow history.
    if not paths.temporal.exists() and not paths.temporal.is_symlink():
        return False
    if paths.temporal.is_symlink() or not paths.temporal.is_dir() or any(
            path.is_symlink() or not path.is_file()
            for path in (paths.temporal / "compose.yaml", paths.temporal / "images.json", paths.temporal_env)):
        raise RuntimeError("Installed Temporal requires its Compose configuration and image identities")
    return True


def temporal_postgres(paths, arguments, *, stdout, timeout):
    # Only the container reads the mounted password. Both size estimation and
    # dumps use this path; no value enters host argv, output or environment.
    return subprocess.run(temporal_postgres_arguments(paths, arguments),
                          stdin=subprocess.DEVNULL, stdout=stdout, stderr=subprocess.PIPE, check=True, timeout=timeout)


def temporal_postgres_arguments(paths, arguments):
    script = 'PGPASSWORD="$(cat /run/secrets/postgres_password)"; test -n "$PGPASSWORD"; export PGPASSWORD; exec "$@"'
    return ["docker", "compose", "--env-file", str(paths.temporal_env), "-f", str(paths.temporal / "compose.yaml"),
            "exec", "-T", "postgres", "sh", "-eu", "-c", script, "sh", *arguments]


def temporal_size(paths):
    if not temporal_installed(paths):
        return 0
    # Physical database bytes conservatively estimate the compressed dumps.
    # Fail closed when an installed cluster cannot supply its size.
    query = "SELECT " + " + ".join(f"pg_database_size('{database}')" for database in TEMPORAL_DATABASES)
    result = temporal_postgres(paths, ["psql", "--no-psqlrc", "-At", "-v", "ON_ERROR_STOP=1", "-U", "temporal", "-d", "postgres", "-c", query],
                               stdout=subprocess.PIPE, timeout=30)
    value = result.stdout.strip()
    if not re.fullmatch(rb"[0-9]+", value):
        raise RuntimeError("Invalid Temporal database size")
    return int(value)


def require_space(paths, additional_bytes):
    if shutil.disk_usage(paths.backups).free < additional_bytes + DISK_HEADROOM:
        raise RuntimeError("Insufficient space for snapshot and archive")


def temporal_snapshot(paths, destination, *, visibility_snapshot=None):
    if not temporal_installed(paths):
        return None
    destination.mkdir(mode=0o700)
    for database in TEMPORAL_DATABASES:
        target = destination / (database + ".dump")
        with target.open("xb") as output:
            arguments = ["pg_dump", "-U", "temporal", "-d", database, "-Fc", "--no-owner", "--no-acl"]
            if database == "rill_temporal_visibility" and visibility_snapshot is not None:
                arguments.extend(["--snapshot", visibility_snapshot])
            temporal_postgres(paths, arguments,
                              stdout=output, timeout=300)
        require_space(paths, 0)
        with target.open("rb") as source:
            if source.read(5) != b"PGDMP":
                raise RuntimeError("Temporal dump is not a PostgreSQL custom archive")
    for name in ("compose.yaml", "images.json"):
        shutil.copyfile(paths.temporal / name, destination / name)
    hashes = {name: recovery.sha256(destination / name) for name in TEMPORAL_FILES}
    (destination / "FILES.sha256").write_text("".join(f"{digest}  {name}\n" for name, digest in hashes.items()))
    recovery.fsync_tree(destination)
    return hashes


def counted_temporal_snapshot(paths, destination, namespace_id):
    """Pin the count and visibility dump to one PostgreSQL read transaction.

    Online rehearsals can overlap workflow completions. Counting through the
    API before pg_dump would make an honest restore fail parity at random.
    """
    if not re.fullmatch(r"[a-f0-9-]{36}", namespace_id):
        raise RuntimeError("Invalid Temporal namespace identity")
    query = ("BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;\nSELECT pg_export_snapshot();\n"
             "SELECT count(*) FROM executions_visibility WHERE namespace_id='" + namespace_id + "' AND status=1;\n")
    process = subprocess.Popen(temporal_postgres_arguments(paths, [
        "psql", "--no-psqlrc", "-qAt", "-v", "ON_ERROR_STOP=1", "-U", "temporal", "-d", "rill_temporal_visibility"]),
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0)
    try:
        process.stdin.write(query.encode())
        process.stdin.flush()
        lines, pending = [], b""
        deadline = time.monotonic() + 30
        while len(lines) < 2:
            remaining = deadline - time.monotonic()
            if remaining <= 0 or not select.select([process.stdout], [], [], max(0, remaining))[0]:
                raise RuntimeError("Temporal count snapshot timed out")
            chunk = os.read(process.stdout.fileno(), 1024)
            if not chunk or len(pending) + len(chunk) > 4096:
                raise RuntimeError("Temporal count snapshot failed")
            pending += chunk
            while b"\n" in pending:
                line, pending = pending.split(b"\n", 1)
                lines.append(line)
        token, count = (line.decode("ascii") for line in lines)
        if not re.fullmatch(r"[0-9A-Fa-f-]{1,128}", token) or not count.isdecimal():
            raise RuntimeError("Invalid Temporal snapshot/count")
        hashes = temporal_snapshot(paths, destination, visibility_snapshot=token)
        process.stdin.write(b"ROLLBACK;\n\\q\n")
        process.stdin.flush()
        if process.wait(timeout=10) != 0:
            raise RuntimeError("Temporal count transaction failed")
        return hashes, int(count)
    finally:
        if process.poll() is None:
            process.kill()
            process.wait(timeout=10)
        process.stdin.close()
        process.stdout.close()


def pack_archive(paths, snapshot, artifact, temporal, packed):
    files = recovery.regular_files(snapshot)
    if temporal is not None:
        files += recovery.regular_files(temporal)
    payload_bytes = sum(path.stat().st_size for path in files) + artifact.stat().st_size
    require_space(paths, payload_bytes + payload_bytes // 100 + 1024 * 1024)
    with tarfile.open(packed, "w:gz") as output:
        output.add(snapshot, arcname="snapshot")
        output.add(artifact, arcname="release.tar.gz")
        if temporal is not None:
            output.add(temporal, arcname="temporal")
    with packed.open("rb") as stream:
        os.fsync(stream.fileno())
    os.chmod(packed, 0o600)


def move_archive(paths, now, mode, namespace):
    """Same recovery set as scheduled backup; no implicit stop or restart.

    The move coordinator owns service lifecycle. An offline call must already
    be quiesced; an online call takes a shared lock beside the running service.
    """
    if mode not in {"online", "offline"}:
        raise ValueError("Select online or offline archive mode")
    descriptor = os.open(paths.ops / "backup.lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        release = selected_artifact(paths) if mode == "online" else selected_release(paths)
        if not re.fullmatch(r"[a-f0-9]{64}", release.name):
            raise RuntimeError("Invalid selected archive identity")
        artifact = paths.current.parent / "artifacts" / (release.name + ".tar.gz")
        if artifact.is_symlink() or recovery.sha256(artifact) != release.name:
            raise RuntimeError("Selected release archive differs")
        require_space(paths, 2 * (sum(p.stat().st_size for p in recovery.regular_files(paths.data, ignore_render=mode == "online")) + temporal_size(paths))
                      + artifact.stat().st_size)
        archive = paths.backups / ("scheduled-" + now.astimezone(timezone.utc).strftime("%Y%m%dT%H%M%S%fZ") + ".tar.gz")
        if archive.exists():
            raise RuntimeError("Use a new archive name")
        with recovery.maintenance_lock(paths.ops / "maintenance.lock", paths.data, shared=mode == "online"), \
                tempfile.TemporaryDirectory(prefix=".move-archive-", dir=paths.backups) as temporary:
            if mode == "offline":
                recovery.check_app_services_stopped()
                recovery.check_writers_exited(paths.data)
            snapshot, temporal = Path(temporary) / "snapshot", Path(temporary) / "temporal"
            manifest = recovery.backup_snapshot(paths.data, snapshot, release.name, online=mode == "online")
            hashes, count = counted_temporal_snapshot(paths, temporal, namespace["id"])
            manifest["move"] = {"mode": mode, "namespace": namespace, "open_workflows": count,
                                "temporal_files_sha256": hashes}
            (snapshot / recovery.MANIFEST).write_text(json.dumps(manifest, sort_keys=True) + "\n")
            recovery.fsync_tree(snapshot)
            packed = Path(temporary) / "archive.tar.gz"
            pack_archive(paths, snapshot, artifact, temporal, packed)
            if selected_release(paths) != release:
                raise RuntimeError("Source selection changed while archiving")
            os.rename(packed, archive)
            recovery.fsync_directory(paths.backups)
        return {"archive": str(archive), "archive_sha256": recovery.sha256(archive),
                "archive_bytes": archive.stat().st_size, "artifact_sha256": release.name,
                "recovery_point": manifest["created_at"], "database_contents_sha256": manifest["database"]["contents_sha256"],
                "temporal_files_sha256": hashes, "move": manifest["move"]}
    finally:
        os.close(descriptor)


def command(*args):
    return subprocess.run(args, capture_output=True, text=True, check=True, timeout=75).stdout.strip()


def write_receipt(path, value):
    fd, temporary = tempfile.mkstemp(prefix=".receipt-", dir=path.parent)
    try:
        with os.fdopen(fd, "w") as output:
            json.dump(value, output, sort_keys=True)
            output.write("\n")
            output.flush()
            os.fsync(output.fileno())
        os.replace(temporary, path)
        recovery.fsync_directory(path.parent)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def selected_release(paths):
    root = paths.current.parent
    slot = live_slot(root)
    selection = root / "slots" / slot / "release" if slot else paths.current
    return selection.resolve(strict=True)


def selected_artifact(paths):
    release = selected_release(paths)
    if not re.fullmatch(r"[a-f0-9]{64}", release.name):
        raise RuntimeError("Release directory must use the verified archive digest")
    manifest = json.loads((release / "release.json").read_text())
    if recovery.sha256(release / "finalfm") != manifest["binaries"]["finalfm"]:
        raise RuntimeError("Selected application differs from its release manifest")
    pid = int(command("systemctl", "show", "--property=MainPID", "--value", live_service(paths.current.parent)))
    if pid <= 0 or Path(f"/proc/{pid}/exe").resolve() != release / "finalfm":
        raise RuntimeError("Running process differs from the selected release")
    return release


def prune_archives(root, keep):
    # Never remove bootstrap snapshots, operator backups or unrelated entries.
    archives = sorted(path for path in root.iterdir() if ARCHIVE.fullmatch(path.name) and path.is_file() and not path.is_symlink())
    for path in archives[:-keep]:
        path.unlink()
    recovery.fsync_directory(root)


def backup(paths, now, keep=3):
    if keep < 1 or keep > 30:
        raise ValueError("Local retention must be between 1 and 30 archives")
    for path in (paths.data, paths.backups, paths.ops):
        if path.is_symlink() or not path.is_dir():
            raise RuntimeError("Backup paths must be provisioned real directories")
    # Serialize scheduled/manual invocations of this runner. The existing stable
    # maintenance lock still coordinates all database and recording operations.
    descriptor = os.open(paths.ops / "backup.lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        service = live_service(paths.current.parent)
        if command("systemctl", "is-active", service) != "active":
            raise RuntimeError("An intentionally inactive service is left stopped")
        release = selected_artifact(paths)
        artifact = paths.current.parent / "artifacts" / (release.name + ".tar.gz")
        if artifact.is_symlink() or not artifact.is_file() or recovery.sha256(artifact) != release.name:
            raise RuntimeError("Retain the exact verified release archive before scheduling backups")
        # The online copy includes committed WAL pages, which may be much
        # larger than the main database before its next checkpoint.
        size = sum(path.stat().st_size for path in recovery.regular_files(paths.data, ignore_render=True))
        require_space(paths, 2 * (size + temporal_size(paths)) + artifact.stat().st_size)
        name = "scheduled-" + now.astimezone(timezone.utc).strftime("%Y%m%dT%H%M%S%fZ") + ".tar.gz"
        archive = paths.backups / name
        if archive.exists():
            raise RuntimeError("Use a new archive name")
        with tempfile.TemporaryDirectory(prefix=".scheduled-", dir=paths.backups) as temporary:
            snapshot = Path(temporary) / "snapshot"
            with recovery.maintenance_lock(paths.ops / "maintenance.lock", paths.data, shared=True):
                if selected_release(paths) != release or live_service(paths.current.parent) != service:
                    raise RuntimeError("Release selection changed during backup")
                manifest = recovery.backup_snapshot(paths.data, snapshot, release.name, online=True)
            # SQLite and PostgreSQL are independent online recovery points.
            # Durable SQLite receipts remain authoritative for app effects.
            temporal = Path(temporary) / "temporal"
            temporal_hashes = temporal_snapshot(paths, temporal)
            # Rebudget using the actual snapshot and dumps, including archive
            # headers and compression overhead for incompressible inputs.
            packed = Path(temporary) / "archive.tar.gz"
            pack_archive(paths, snapshot, artifact, temporal if temporal_hashes is not None else None, packed)
            if selected_release(paths) != release or live_service(paths.current.parent) != service:
                raise RuntimeError("Release selection changed during backup")
            os.rename(packed, archive)
            recovery.fsync_directory(paths.backups)
        result = {
            "event": "local_backup_complete", "archive": str(archive),
            "archive_sha256": recovery.sha256(archive), "archive_bytes": archive.stat().st_size,
            "artifact_sha256": release.name, "recovery_point": manifest["created_at"],
            "database_contents_sha256": manifest["database"]["contents_sha256"],
            "stopped_seconds": 0, "mode": "online", "cloud_verified": False,
        }
        if temporal_hashes is not None:
            result["temporal_files_sha256"] = temporal_hashes
        write_receipt(paths.ops / "local-backup.json", result)
        prune_archives(paths.backups, keep)
        return result
    finally:
        os.close(descriptor)


def interrupted(_signal, _frame):
    raise InterruptedError("Backup canceled")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--keep", type=int, default=3)
    args = parser.parse_args()
    if os.geteuid() != 0:
        parser.error("Run as the host operator to read private snapshots and retained archives")
    os.umask(0o077)
    signal.signal(signal.SIGTERM, interrupted)
    signal.signal(signal.SIGINT, interrupted)
    try:
        print(json.dumps(backup(Paths(), datetime.now(timezone.utc), args.keep), sort_keys=True))
    except Exception as error:
        # Never copy exception payloads, database content or credentials into logs.
        print(json.dumps({"event": "local_backup_failed", "error_type": type(error).__name__}))
        raise SystemExit(1)


if __name__ == "__main__":
    main()
