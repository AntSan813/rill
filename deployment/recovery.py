#!/usr/bin/env python3
"""Online/stopped snapshots and deliberate stopped-service disaster restore."""

import argparse
from contextlib import closing, contextmanager
from datetime import datetime, timezone
import errno
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import subprocess
import tempfile
import time

from slot_state import app_services

DATABASE = "finalfm.sqlite"
MANIFEST = "backup.json"


def check_scan_deadline(deadline):
    if deadline is not None and time.monotonic() >= deadline:
        raise RuntimeError("Integrity/content scan timed out")


def sha256(path, *, deadline=None):
    check_scan_deadline(deadline)
    value = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            check_scan_deadline(deadline)
            value.update(chunk)
    check_scan_deadline(deadline)
    return value.hexdigest()


def regular_files(root, *, deadline=None, ignore_render=False):
    check_scan_deadline(deadline)
    files = []
    for path in root.rglob("*"):
        check_scan_deadline(deadline)
        if ignore_render and any(part.startswith(".render-") for part in path.relative_to(root).parts):
            continue
        if path.is_symlink() or not (path.is_dir() or path.is_file()):
            raise RuntimeError(f"Unsupported data entry: {path}")
        if path.is_file():
            files.append(path)
    check_scan_deadline(deadline)
    return sorted(files)


def payload_files(root, require_database=True, *, online=False):
    if require_database and not (root / DATABASE).is_file():
        raise RuntimeError("Database is missing")
    # This tool deliberately knows only the one database and recording directory.
    allowed = {DATABASE, DATABASE + "-wal", DATABASE + "-shm", "audio", MANIFEST}
    for path in root.iterdir():
        if path.name not in allowed or path.is_symlink():
            raise RuntimeError(f"Unknown or linked data entry: {path}")
    return [path for path in regular_files(root, ignore_render=online) if path.name not in {MANIFEST, DATABASE + "-wal", DATABASE + "-shm"}]


def encoded_value(item):
    if isinstance(item, bytes):
        item = {"blob_hex": item.hex()}
    return json.dumps(item, ensure_ascii=True, separators=(",", ":"))


def table_facts(db, name):
    db.create_function("recovery_value", 1, encoded_value, deterministic=True)
    quoted = '"' + name.replace('"', '""') + '"'
    columns = ['"' + row[1].replace('"', '""') + '"'
               for row in db.execute(f"PRAGMA table_xinfo({quoted})") if row[6] != 1]
    # Sort the exact encoded values: SQL numeric ordering ties distinct signed
    # zeros, and a new index can reverse those ties. No rowid is needed.
    order = ", ".join(f"recovery_value({column}) COLLATE BINARY" for column in columns)
    value, count = hashlib.sha256(), 0
    for row in db.execute(f"SELECT {', '.join(columns)} FROM {quoted} ORDER BY {order}"):
        # JSON preserves text (including NUL), integers and full float precision;
        # blobs have an unambiguous tag. Only the digest leaves this helper.
        encoded = "[" + ",".join(encoded_value(item) for item in row) + "]\n"
        value.update(encoded.encode())
        count += 1
    return {"rows": count, "contents_sha256": value.hexdigest()}


def database_facts(path, *, include_schema=False, timeout=60):
    deadline = time.monotonic() + timeout
    def expired():
        return time.monotonic() >= deadline
    def check_deadline():
        if expired():
            raise RuntimeError("SQLite integrity/content scan timed out")
    with closing(sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True, timeout=min(timeout, 5))) as db:
        db.set_progress_handler(expired, 1000)
        try:
            return _database_facts(db, include_schema, check_deadline)
        except sqlite3.OperationalError:
            check_deadline()
            raise


def _database_facts(db, include_schema, check_deadline):
    check_deadline()
    db.execute("PRAGMA query_only=ON")
    if db.execute("PRAGMA integrity_check").fetchall() != [("ok",)] or db.execute("PRAGMA foreign_key_check").fetchone() is not None:
        raise RuntimeError("SQLite integrity or foreign-key check failed")
    # The dump is only hashed, never stored/logged; it includes exact rows and schema.
    value = hashlib.sha256()
    for line in db.iterdump():
        check_deadline()
        value.update(line.encode() + b"\n")
    counts = {}
    for (name,) in db.execute("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name"):
        quoted = '"' + name.replace('"', '""') + '"'
        counts[name] = db.execute(f"SELECT count(*) FROM {quoted}").fetchone()[0]
    facts = {"contents_sha256": value.hexdigest(), "rows": counts}
    if include_schema:
        # Optional inspection detail for recovery tooling. Online snapshots
        # inspect the copied database, never compare a changing live database.
        schema = {kind: {} for kind in ("table", "index", "trigger", "view")}
        for kind, name, sql in db.execute("SELECT type, name, sql FROM sqlite_master ORDER BY type, name"):
            schema.setdefault(kind, {})[name] = sql
        facts["schema"] = schema
        facts["table_contents"] = {name: table_facts(db, name) for name in schema["table"]}
    check_deadline()
    return facts


def recording_media(metadata):
    key = metadata.stem
    if not re.fullmatch(r"[a-f0-9]{24}", key):
        raise RuntimeError(f"Unknown recording metadata name: {metadata.name}")
    value = json.loads(metadata.read_text())
    format_ = value.get("format", "")
    if format_ not in ("", "opus"):
        raise RuntimeError(f"Unknown recording format: {key}")
    if value.get("key") != key:
        raise RuntimeError(f"Known recording is incomplete: {key}")
    return metadata.with_suffix(".mp4" if format_ == "opus" else ".wav")


def recording_pairs(root):
    # A published script without metadata/audio is normal. Metadata for a known
    # recording without its selected WAV/Opus MP4 is a recovery fault.
    for metadata in sorted((root / "audio").glob("*.json")):
        if not recording_media(metadata).is_file():
            raise RuntimeError(f"Known recording is incomplete: {metadata.stem}")


def validate_payload(root, manifest):
    actual = {path.relative_to(root).as_posix(): sha256(path) for path in payload_files(root)}
    if actual != manifest["files"]:
        raise RuntimeError("Snapshot files differ from the recorded manifest")
    recording_pairs(root)
    if database_facts(root / DATABASE) != manifest["database"]:
        raise RuntimeError("Restored database differs from the snapshot")


def fsync_tree(root):
    for path in regular_files(root):
        with path.open("rb") as stream:
            os.fsync(stream.fileno())
    for path in [*sorted((p for p in root.rglob("*") if p.is_dir()), reverse=True), root]:
        descriptor = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(descriptor)
        finally:
            os.close(descriptor)


@contextmanager
def maintenance_lock(lock, data, *, shared=False):
    if lock.is_relative_to(data) or lock == data:
        raise RuntimeError("Coordination lock must be outside the replaced data directory")
    # Provision this stable inode once. Neither service nor maintenance replaces it.
    descriptor = os.open(lock, os.O_RDWR | os.O_NOFOLLOW)
    try:
        try:
            fcntl.flock(descriptor, (fcntl.LOCK_SH if shared else fcntl.LOCK_EX) | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise RuntimeError("Service or another maintenance operation holds the lock") from error
        yield
    finally:
        os.close(descriptor)


def check_service_stopped(service, *, allow_absent=False):
    properties = ["LoadState", "ActiveState", "SubState", "MainPID", "ControlPID", "ControlGroup"]
    result = subprocess.run(["systemctl", "show", service, *("--property=" + prop for prop in properties)], capture_output=True, text=True, check=False)
    state = dict(line.split("=", 1) for line in result.stdout.splitlines() if "=" in line)
    if result.returncode != 0 and not (allow_absent and state.get("LoadState") == "not-found"):
        result.check_returncode()
    load_states = {"loaded", "not-found"} if allow_absent else {"loaded"}
    if state.get("LoadState") not in load_states or state.get("ActiveState") != "inactive" or state.get("SubState") != "dead" or state.get("MainPID") != "0" or state.get("ControlPID") != "0" or "ControlGroup" not in state:
        raise RuntimeError("Stop the managed service and confirm its processes have exited")
    group = state.get("ControlGroup")
    if group:
        processes = Path("/sys/fs/cgroup") / group.lstrip("/") / "cgroup.procs"
        if processes.exists() and processes.read_text().strip():
            raise RuntimeError("Managed service cgroup still contains processes")


def check_app_services_stopped():
    # A retained legacy unit or the other (possibly draining) slot can still
    # hold writers even when the selected live unit has stopped.
    for service in app_services():
        check_service_stopped(service, allow_absent=True)


def check_writers_exited(data):
    # Additional Linux check, not a universal exclusion proof. The stable lock and
    # stopped systemd service are primary; operators must exclude unmanaged writers.
    for process in Path("/proc").iterdir():
        if not process.name.isdigit() or int(process.name) == os.getpid():
            continue
        try:
            descriptors = list((process / "fd").iterdir())
            for descriptor in descriptors:
                target = os.readlink(descriptor).removesuffix(" (deleted)")
                if not target.startswith(str(data) + "/"):
                    continue
                info = (process / "fdinfo" / descriptor.name).read_text()
                flags = next(int(line.split()[1], 8) for line in info.splitlines() if line.startswith("flags:"))
                if (flags & os.O_ACCMODE) in {os.O_WRONLY, os.O_RDWR}:
                    raise RuntimeError(f"Writer has not exited: PID {process.name}")
        except (FileNotFoundError, ProcessLookupError):
            continue  # Process or descriptor exited during inspection.
        except PermissionError as error:
            raise RuntimeError("Cannot inspect writers through /proc; run as the host operator with sufficient access") from error


def link_or_copy_audio(source, destination):
    # audio.atomicFile publishes a fresh inode by rename, without editing an
    # existing inode. Never chmod/chown a link: the live file shares its inode.
    if source.is_symlink() or not source.is_file():
        raise RuntimeError(f"Unsupported audio entry: {source}")
    try:
        os.link(source, destination, follow_symlinks=False)
    except OSError as error:
        if error.errno != errno.EXDEV:
            raise
        shutil.copy2(source, destination)


def online_audio_snapshot(source, destination):
    files = regular_files(source, ignore_render=True)
    destination.mkdir(mode=0o700)
    # Pin metadata first, then select media from that immutable copy even if
    # readdir missed the media during publication. Go publishes media before
    # JSON; extra unpublished media can remain in the inventory too.
    metadata = [path for path in files if path.parent == source and path.suffix == ".json"]
    others = set(files) - set(metadata)
    for path in metadata:
        target = destination / path.name
        link_or_copy_audio(path, target)
        others.add(source / recording_media(target).name)
    for path in sorted(others):
        target = destination / path.relative_to(source)
        target.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        link_or_copy_audio(path, target)


def backup_snapshot(data, destination, artifact_sha256, *, online=False):
    if destination.exists() or destination.is_relative_to(data) or data.is_relative_to(destination):
        raise RuntimeError("Use a fresh backup directory outside live data")
    payload_files(data, online=online)
    if not online:
        recording_pairs(data)
    facts = None if online else database_facts(data / DATABASE)
    with tempfile.TemporaryDirectory(prefix=".snapshot-", dir=destination.parent) as temporary:
        stage = Path(temporary) / "snapshot"
        stage.mkdir(mode=0o700)
        recovery_point = datetime.now(timezone.utc).isoformat()
        deadline = time.monotonic() + 60
        def progress(_status, _remaining, _total):
            check_scan_deadline(deadline)
        with closing(sqlite3.connect((data / DATABASE).as_uri() + "?mode=ro", uri=True)) as source, \
                closing(sqlite3.connect(stage / DATABASE)) as target:
            source.backup(target, pages=256, progress=progress)
            target.execute("PRAGMA journal_mode=DELETE")
        if (data / "audio").exists():
            if online:
                online_audio_snapshot(data / "audio", stage / "audio")
            else:
                shutil.copytree(data / "audio", stage / "audio")
        if online:
            facts = database_facts(stage / DATABASE)
        manifest = {"format": 1, "created_at": recovery_point, "artifact_sha256": artifact_sha256, "sqlite_version": sqlite3.sqlite_version, "database": facts, "files": {path.relative_to(stage).as_posix(): sha256(path) for path in payload_files(stage)}}
        validate_payload(stage, manifest)
        (stage / MANIFEST).write_text(json.dumps(manifest, sort_keys=True, indent=2) + "\n")
        fsync_tree(stage)
        os.rename(stage, destination)
    fsync_directory(destination.parent)
    return manifest


def fsync_directory(path):
    descriptor = os.open(path, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(descriptor)
    finally:
        os.close(descriptor)


def restore_snapshot(data, source):
    if source.is_relative_to(data) or data.is_relative_to(source):
        raise RuntimeError("Snapshot must be outside live data")
    manifest = json.loads((source / MANIFEST).read_text())
    if manifest.get("format") != 1:
        raise RuntimeError("Unknown backup format")
    validate_payload(source, manifest)
    payload_files(data, require_database=False)
    ownership = data.stat()
    displaced = data.with_name(f"{data.name}.before-restore-{time.time_ns()}")
    with tempfile.TemporaryDirectory(prefix=".restore-", dir=data.parent) as temporary:
        stage = Path(temporary) / "data"
        stage.mkdir(mode=ownership.st_mode & 0o777)
        shutil.copy2(source / DATABASE, stage / DATABASE)
        if (source / "audio").exists():
            shutil.copytree(source / "audio", stage / "audio")
        validate_payload(stage, manifest)
        if os.geteuid() == 0:
            for path in [stage, *stage.rglob("*")]:
                os.chown(path, ownership.st_uid, ownership.st_gid)
        fsync_tree(stage)
        os.rename(data, displaced)
        fsync_directory(data.parent)
        try:
            os.rename(stage, data)
            fsync_directory(data.parent)
        except OSError:
            # No service restart occurs here; preserve the previous directory.
            if not data.exists():
                os.rename(displaced, data)
                fsync_directory(data.parent)
            raise
    return displaced


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=["backup", "restore"])
    parser.add_argument("--service", required=True, help="Managed systemd unit, e.g. finalfm.service")
    parser.add_argument("--data", type=Path, required=True)
    parser.add_argument("--lock", type=Path, required=True)
    parser.add_argument("--snapshot", type=Path, required=True, help="Fresh destination for backup; existing source for restore")
    parser.add_argument("--artifact-sha256", help="Digest of the artifact running at the backup point")
    parser.add_argument("--online", action="store_true", help="Back up beside running services; never valid for restore")
    parser.add_argument("--accept-data-loss", action="store_true", help="Deliberately accept replacing live data with this disaster recovery point")
    args = parser.parse_args()
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.@-]*\.service", args.service):
        parser.error("Select one exact managed .service unit")
    if args.data.is_symlink() or args.lock.is_symlink() or args.snapshot.is_symlink():
        parser.error("Use real data, snapshot and stable lock paths")
    data = args.data.resolve(strict=True)
    lock = args.lock.resolve(strict=True)
    snapshot = args.snapshot.resolve()
    if args.action == "backup" and not re.fullmatch(r"[a-f0-9]{64}", args.artifact_sha256 or ""):
        parser.error("Backup requires the running artifact SHA-256")
    if args.action == "restore" and not args.accept_data_loss:
        parser.error("Disaster restore requires --accept-data-loss; compatible binary rollback does not use restore")
    if args.action == "restore" and args.online:
        parser.error("Disaster restore requires all application slots stopped")
    with maintenance_lock(lock, data, shared=args.online):
        if not args.online:
            check_app_services_stopped()
            if args.service not in app_services():
                check_service_stopped(args.service)
            check_writers_exited(data)
        if args.action == "backup":
            manifest = backup_snapshot(data, snapshot, args.artifact_sha256, online=args.online)
            print(json.dumps({"snapshot": str(snapshot), "recovery_point": manifest["created_at"], "database": manifest["database"]}, sort_keys=True))
        else:
            displaced = restore_snapshot(data, snapshot)
            print(json.dumps({"restored": str(snapshot), "displaced": str(displaced), "service": "left stopped"}, sort_keys=True))


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, sqlite3.Error, subprocess.CalledProcessError) as error:
        raise SystemExit(f"Recovery refused: {error}")
