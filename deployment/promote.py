#!/usr/bin/env python3
"""Installed host script: online backup, blue/green switch and graceful drain."""

from datetime import datetime, timezone
from contextlib import closing, contextmanager, ExitStack, nullcontext
import fcntl
import hashlib
import hmac
import json
import os
from pathlib import Path
import pwd
import re
import shutil
import signal
import sqlite3
import stat
import subprocess
import sys
import tarfile
import tempfile
import time
import urllib.parse
import urllib.request
import urllib.error
import uuid

import recovery
from scheduled_backup import write_receipt
import secret_files
import host_description
import slot_state

CURRENT = Path("/srv/finalfm/current")
RELEASES = CURRENT.parent / "releases"
ARCHIVES = CURRENT.parent / "artifacts"
DATA = Path("/var/lib/finalfm")
OPS = Path("/var/lib/finalfm-ops")
BACKUPS = Path("/var/backups/finalfm")
RUNTIME = Path("/etc/finalfm/runtime.env")
UNIT = Path("/etc/systemd/system/finalfm@.service")
UPSTREAM = slot_state.UPSTREAM
OPERATOR = Path("/run/finalfm-operator/operator.sock")
READY_SECONDS = 90
OBSERVE_SECONDS = 30
STOP_SECONDS = 13 * 60
# Let systemd finish its own deadline and report the final unit state.
DRAIN_WAIT_SECONDS = STOP_SECONDS + 15
NGINX_DRAIN_SECONDS = 90
SLOT_UNIT = UNIT
DROPIN = Path("/run/systemd/system/finalfm.service.d/90-local-deploy.conf")
ORIGIN = os.environ.get("FINALFM_PUBLIC_ORIGIN", "https://rill.example")
# Tunnel hosts verify their own loopback-only nginx, independent of public DNS.
LOCAL_ORIGIN = "http://127.0.0.1:80"
ROOT_UID = 0
TEMPORAL_GID = 1000
# A restored archive must run its exact historical binary. Restrict its system
# calls instead of relying on a newly added application flag that it cannot know.
# Accepted HTTP sockets use read/write, so local nginx health checks still work.
CHECK_NETWORK_PROPERTIES = ("SystemCallFilter=~connect sendto sendmsg sendmmsg",
                            "SystemCallErrorNumber=EPERM", "SystemCallArchitectures=native",
                            "IPAddressDeny=any", "IPAddressAllow=localhost")
CHECK_NETWORK_PROBE = ("/usr/bin/python3 -c \"import errno,socket,sys; "
                       "sys.exit(socket.socket().connect_ex(('127.0.0.1',9)) != errno.EPERM)\"")


class PromotionRefused(RuntimeError):
    pass


def failure_reason(error):
    if isinstance(error, PromotionRefused):
        return str(error)
    if type(error) is RuntimeError and str(error) == "SQLite integrity or foreign-key check failed":
        return str(error)
    return "Promotion failed (" + type(error).__name__ + ")"


def failure_receipt(error):
    return getattr(error, "deployment_receipt", {"status": "deployment_failed", "reason": failure_reason(error),
                                                "error_type": type(error).__name__})


def managed_paths():
    directory = selected_link() / "secrets" if selected_link().is_symlink() else RUNTIME.parent
    # Resolve the directory once so every managed file belongs to the same set.
    directory = directory.resolve(strict=True)
    return {name: directory / name for name in secret_files.FILES}


def selected_link():
    return CURRENT.with_name("selected")


def previous_link():
    return CURRENT.with_name("previous-selection")


def file_policy(name):
    if name == secret_files.TEMPORAL_PASSWORD_FILE:
        return {"mode": 0o440, "gid": TEMPORAL_GID}
    return {"mode": 0o600, "gid": None}


def host_configuration():
    try:
        return host_description.load(RUNTIME.parent / "host.json")
    except ValueError as error:
        raise PromotionRefused(str(error)) from None


def require_host_secrets(files):
    raw = files.get(secret_files.CLOUDFLARE_TOKEN_FILE)
    require(raw is not None, "Missing required host secret: CLOUDFLARE_TUNNEL_TOKEN (cloudflared-token)")
    try:
        token = secret_files.single_value(raw, secret_files.CLOUDFLARE_TOKEN_FILE)
    except secret_files.SecretError as error:
        raise PromotionRefused(str(error)) from None
    require(len(token) <= 16384 and secret_files.valid_format("token", token),
            "Invalid format for CLOUDFLARE_TUNNEL_TOKEN")


def require_private_metadata(path, info, mode=0o600, gid=None):
    require(stat.S_ISREG(info.st_mode) and info.st_uid == ROOT_UID and info.st_mode & 0o777 == mode
            and info.st_size <= secret_files.MAX_BYTES, "Use the exact bounded root-owned secrets file permissions")
    if gid is not None:
        parent = path.parent.lstat()
        require(info.st_gid == gid and stat.S_ISDIR(parent.st_mode) and parent.st_uid == ROOT_UID
                and stat.S_IMODE(parent.st_mode) == 0o700, "Use the isolated Temporal secret directory and group")


def private_file(path, optional=False, *, mode=0o600, gid=None):
    if optional and not path.exists() and not path.is_symlink():
        return None
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    try:
        info = os.fstat(fd)
        require_private_metadata(path, info, mode, gid)
        with os.fdopen(fd, "r", closefd=False) as stream:
            value = stream.read(secret_files.MAX_BYTES + 1)
        require(len(value.encode()) <= secret_files.MAX_BYTES, "Secrets file exceeds its limit")
        return value
    finally:
        os.close(fd)


def atomic_private(path, content, *, mode=0o600, gid=None):
    require(path.parent.is_dir() and not path.parent.is_symlink(), "Use a provisioned real secrets directory")
    if gid is not None:
        info = path.parent.stat()
        require(info.st_uid == ROOT_UID and stat.S_IMODE(info.st_mode) == 0o700,
                "Use the isolated Temporal secret directory and group")
    fd, temporary = tempfile.mkstemp(prefix=".secret-", dir=path.parent)
    try:
        with os.fdopen(fd, "w") as stream:
            if gid is not None:
                os.fchown(stream.fileno(), -1, gid)
            os.fchmod(stream.fileno(), mode)
            stream.write(content)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, path)
        recovery.fsync_directory(path.parent)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def current_secret_files():
    return {name: private_file(path, optional=name != "runtime.env", **file_policy(name))
            for name, path in managed_paths().items()}


def provider_names():
    return provider_preflight()["provider_names"]


def provider_preflight(database=None):
    database = DATA / recovery.DATABASE if database is None else database
    require(database.is_file() and not database.is_symlink(), "Provider registry database is missing or linked")
    with closing(sqlite3.connect(database.resolve().as_uri() + "?mode=ro", uri=True, timeout=1)) as db:
        db.execute("PRAGMA query_only=ON")
        db.execute("PRAGMA trusted_schema=OFF")
        tables = {row[0] for row in db.execute("SELECT name FROM sqlite_schema WHERE type='table'")}
        names, selected = [], set()
        if "provider_entries" in tables:
            names = [secret_files.provider_variable(row[0]) for row in db.execute("SELECT id FROM provider_entries WHERE removed=0")]
        if "system_settings" in tables:
            row = db.execute("SELECT data FROM system_settings WHERE key='production_models'").fetchone()
            if row:
                settings = json.loads(row[0])
                selected.update(settings[name]["provider"] for name in ("text", "speech"))
                for role in settings.get("roles", {}).values():
                    if role.get("model") is not None:
                        selected.add(role["model"]["provider"])
        for identifier in selected:
            secret_files.provider_variable(identifier)
    return {"provider_names": sorted(name for name in names if name.startswith("FINALFM_PROVIDER_KEY_")),
            "selected_providers": sorted(selected)}


def candidate_secrets(path, *, first_install=False, preflight=None):
    require(re.fullmatch(r"/tmp/rill-deploy\.[A-Za-z0-9]{6}/secrets.json", str(path))
            and not path.parent.is_symlink() and path.parent.stat().st_mode & 0o777 == 0o700,
            "Invalid secrets upload path")
    fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
    try:
        info = os.fstat(fd)
        require(stat.S_ISREG(info.st_mode) and info.st_mode & 0o777 == 0o600
                and info.st_size <= secret_files.MAX_BYTES, "Invalid secrets upload")
        # Unlink before parsing or any later validation/locking can fail. Even
        # SIGKILL while reading leaves no named plaintext upload behind.
        path.unlink()
        with os.fdopen(fd, "r", closefd=False) as stream:
            value = json.load(stream)
    finally:
        os.close(fd)
        path.unlink(missing_ok=True)
    fields = {"files", "secrets_blob_id", "provider_preflight"} if first_install else {"files", "secrets_blob_id"}
    require(isinstance(value, dict) and set(value) == fields
            and isinstance(value["secrets_blob_id"], str)
            and re.fullmatch(r"[a-f0-9]{40}|[a-f0-9]{64}", value["secrets_blob_id"]), "Invalid secrets metadata")
    require(isinstance(value["files"], dict), "Invalid secrets files")
    require_host_secrets(value["files"])
    if first_install:
        # The target has no SQLite database yet. Its pinned source supplies only
        # registry names, never credentials. Restore checks those names against
        # the archived database again before any service can start.
        preflight = value.pop("provider_preflight")
        require(isinstance(preflight, dict) and set(preflight) == {"provider_names", "selected_providers"}
                and all(isinstance(names, list) and len(names) <= 1000
                        and all(isinstance(name, str) for name in names) for names in preflight.values()),
                "Invalid first-install provider registry")
        require(all(re.fullmatch(r"FINALFM_PROVIDER_KEY_[A-Z0-9_]+", name)
                    for name in preflight["provider_names"]), "Invalid first-install provider registry")
        for identifier in preflight["selected_providers"]:
            secret_files.provider_variable(identifier)
    else:
        preflight = provider_preflight() if preflight is None else preflight
    values = secret_files.validate(secret_files.parse_files(value["files"]), preflight["provider_names"],
                                   selected_providers=preflight["selected_providers"])
    require(value["files"] == secret_files.render(values), "Secrets files must use canonical rendering")
    return value


def secret_changes(files):
    key_path = OPS / "secrets-hmac.key"
    if not key_path.exists():
        atomic_private(key_path, os.urandom(32).hex())
    key = bytes.fromhex(private_file(key_path))
    require(len(key) == 32, "Invalid secrets comparison key")
    def fingerprints(values):
        return {name: hmac.new(key, value.encode(), hashlib.sha256).digest() for name, value in values.items()}
    old, new = fingerprints(secret_files.parse_files(current_secret_files())), fingerprints(secret_files.parse_files(files))
    return {"added": sorted(set(new) - set(old)), "removed": sorted(set(old) - set(new)),
            "changed": sorted(name for name in set(new) & set(old) if not hmac.compare_digest(new[name], old[name]))}


def selection_roots():
    return CURRENT.with_name("selections"), RUNTIME.parent / "secrets"


def prepare_selection(release, files, blob):
    selections, secrets = selection_roots()
    for directory, mode in ((selections, 0o755), (secrets, 0o700)):
        if not directory.exists():
            directory.mkdir(mode=mode)
            directory.chmod(mode)
        info = directory.lstat()
        require(stat.S_ISDIR(info.st_mode) and info.st_uid == ROOT_UID,
                "Invalid deployment selection directory")
        # SIGKILL between mkdir and chmod under umask(077) leaves the public
        # root private and empty. Only that exact interrupted state is repaired.
        if mode == 0o755 and stat.S_IMODE(info.st_mode) == 0o700 and not any(directory.iterdir()):
            directory.chmod(mode)
        require(stat.S_IMODE(directory.stat().st_mode) == mode, "Invalid deployment selection directory")
    identifier = uuid.uuid4().hex
    pair, private = selections / identifier, secrets / identifier
    try:
        private.mkdir(mode=0o700)
        for name, content in files.items():
            if content is not None:
                atomic_private(private / name, content, **file_policy(name))
        recovery.fsync_directory(secrets)
        pair.mkdir(mode=0o755)
        # Explicit modes survive the operator's private umask. Only links and
        # value-free metadata live here; the service must traverse release/.
        pair.chmod(0o755)
        (pair / "release").symlink_to(release)
        (pair / "secrets").symlink_to(private)
        atomic_private(pair / "release-secrets.json", json.dumps({"artifact_sha256": release.name,
                                                               "secrets_blob_id": blob}, sort_keys=True) + "\n")
        recovery.fsync_directory(pair)
        recovery.fsync_directory(selections)
        return pair
    except BaseException:
        shutil.rmtree(pair, ignore_errors=True)
        shutil.rmtree(private, ignore_errors=True)
        raise


def cleanup_selections():
    """Discard interrupted staging and retain only the selected and prior pair."""
    links = (selected_link(), previous_link(), *(CURRENT.parent / "slots" / slot for slot in slot_state.PORTS))
    retained = {path.resolve(strict=True) for path in links if path.is_symlink()}
    state = slot_state.read_state(CURRENT.parent)
    if state:
        retained.add(Path(state['selection']))
        if state['previous']:
            retained.add(Path(state['previous']['selection']))
    selections, secrets = selection_roots()
    identifiers = {path.name for path in retained}
    for directory in (selections, secrets):
        if not directory.exists():
            continue
        require(not directory.is_symlink() and directory.stat().st_uid == ROOT_UID,
                "Invalid deployment selection directory")
        for path in directory.iterdir():
            require(re.fullmatch(r"[a-f0-9]{32}", path.name) and not path.is_symlink()
                    and path.is_dir() and path.stat().st_uid == ROOT_UID, "Inspect unknown deployment selection")
            if path.name not in identifiers:
                shutil.rmtree(path)
        recovery.fsync_directory(directory)
    for path in (CURRENT, selected_link(), previous_link(), OPS / "release-secrets.json",
                 *(RUNTIME.parent / name for name in secret_files.FILES)):
        path.with_name("." + path.name + "-deploy").unlink(missing_ok=True)
    for directory in (OPS, RUNTIME.parent):
        for path in directory.glob(".secret-*"):
            require(path.is_file() and not path.is_symlink() and path.stat().st_uid == ROOT_UID,
                    "Inspect unfinished private file")
            path.unlink()


def selection_layout():
    require(CURRENT.is_symlink() and CURRENT.readlink() == selected_link() / "release"
            and selected_link().is_symlink(), "Run --initialize-selection before deploying secrets")
    for path, target in [(RUNTIME.parent / name, selected_link() / "secrets" / name) for name in secret_files.FILES] + [
            (OPS / "release-secrets.json", selected_link() / "release-secrets.json")]:
        if path.name in secret_files.OPTIONAL_FILES and not path.exists() and not path.is_symlink():
            require(not target.exists(), "Inspect missing optional deployment alias")
            continue
        require(path.is_symlink() and path.readlink() == target, "Inspect deployment selection aliases")


def ensure_optional_aliases():
    # Existing three-file installations retain their exact selection and values.
    # Add only known optional aliases before a deployment can select that file.
    selection_layout()
    for name in secret_files.OPTIONAL_FILES:
        path = RUNTIME.parent / name
        if not path.exists() and not path.is_symlink():
            select(selected_link() / "secrets" / name, path)


def initialize_selection():
    """One-time host migration; all aliases retain the exact legacy values."""
    cleanup_selections()
    state = slot_state.read_state(CURRENT.parent)
    if state:
        select(Path(state['selection']), selected_link())
    if not selected_link().is_symlink():
        release = CURRENT.resolve(strict=True)
        verify_release(release)
        pair = prepare_selection(release, current_secret_files(), None)
        select(pair, selected_link())
    # Re-running after a crash safely finishes aliases to the unchanged pair.
    select(selected_link() / "release", CURRENT)
    for name in secret_files.FILES:
        select(selected_link() / "secrets" / name, RUNTIME.parent / name)
    select(selected_link() / "release-secrets.json", OPS / "release-secrets.json")
    selection_layout()
    if slot_state.read_state(CURRENT.parent) is None:
        slot_state.write_state({'slot': None, 'selection': str(selected_link().resolve(strict=True)),
                               'lease_ready': False, 'previous': None}, CURRENT.parent)


def require(value, message):
    if not value:
        raise PromotionRefused(message)


def run(*args):
    return subprocess.check_output(args, text=True, stderr=subprocess.DEVNULL, timeout=DRAIN_WAIT_SECONDS if args[:2] in (("systemctl", "start"), ("systemctl", "stop")) and "--no-block" not in args else 75).strip()


def configuration(directory=None):
    if selected_link().is_symlink():
        selection_layout()
    result = {}
    files = managed_paths() if directory is None else {name: directory / name for name in secret_files.FILES}
    host_file = RUNTIME.parent / "host.json"
    host_configuration()
    paths = [(RUNTIME.parent / name, path) for name, path in files.items()] + [
        (host_file, host_file), (UNIT, UNIT), (OPS / "maintenance.lock", OPS / "maintenance.lock")]
    for name, path in paths:
        if name != RUNTIME and name.parent == RUNTIME.parent and not path.exists() and not path.is_symlink():
            result[str(name)] = None
            continue
        require(path.is_file() and not path.is_symlink(), "Invalid host configuration")
        info = path.stat()
        result[str(name)] = [info.st_dev, info.st_ino, info.st_uid, info.st_gid, info.st_mode & 0o777]
        require(info.st_uid == ROOT_UID, "Protected configuration must be root-owned")
        if name.parent == RUNTIME.parent and name.name in secret_files.FILES:
            require_private_metadata(path, info, **file_policy(name.name))
        if name == host_file:
            require(stat.S_IMODE(info.st_mode) == 0o644, "Use root-owned 0644 host.json")
        if path != OPS / "maintenance.lock":
            result[str(name) + ":sha256"] = recovery.sha256(path)
    token = private_file(files[secret_files.CLOUDFLARE_TOKEN_FILE], optional=True,
                         **file_policy(secret_files.CLOUDFLARE_TOKEN_FILE))
    require_host_secrets({secret_files.CLOUDFLARE_TOKEN_FILE: token})
    return result


def handoff_database_ownership():
    """Stopped writers only; validate every inode before changing ownership."""
    recovery.check_service_stopped("nginx.service")
    recovery.check_app_services_stopped()
    recovery.check_writers_exited(DATA)
    database = DATA / recovery.DATABASE
    owner = database.lstat()
    require(stat.S_ISREG(owner.st_mode) and owner.st_uid == pwd.getpwnam("finalfm").pw_uid,
            "Database ownership requires a regular file owned by finalfm")
    paths = [(database, owner)]
    for suffix in ("-wal", "-shm"):
        path = database.with_name(database.name + suffix)
        if path.exists() or path.is_symlink():
            info = path.lstat()
            require(stat.S_ISREG(info.st_mode), "Database sidecar must be a regular file")
            paths.append((path, info))
    for path, info in paths:
        # No removal or checkpoint: even a failed candidate's WAL is evidence.
        require(info.st_nlink == 1, "Database ownership refuses hard-linked files")
    with ExitStack() as descriptors:
        opened = []
        for path, info in paths:
            fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK)
            descriptors.callback(os.close, fd)
            current = os.fstat(fd)
            require((current.st_dev, current.st_ino) == (info.st_dev, info.st_ino),
                    "Database file changed during ownership handoff")
            opened.append((fd, info))
        for fd, info in opened:
            os.fchown(fd, owner.st_uid, owner.st_gid)
            os.fchmod(fd, stat.S_IMODE(info.st_mode))


def verify_release(path):
    require(path.is_dir() and not path.is_symlink(), "Invalid release directory")
    manifest = json.loads((path / "release.json").read_text())
    require(manifest.get("dirty") is False and manifest.get("target") == "linux/amd64", "Invalid release manifest")
    listed = {}
    for line in (path / "FILES.sha256").read_text().splitlines():
        match = re.fullmatch(r"([a-f0-9]{64})  ([A-Za-z0-9_./-]+)", line)
        require(match and ".." not in Path(match[2]).parts and not Path(match[2]).is_absolute(), "Invalid packaged checksum")
        require(match[2] not in listed, "Duplicate packaged checksum")
        listed[match[2]] = match[1]
    actual = {}
    for entry in [path, *path.rglob("*")]:
        require(not entry.is_symlink() and (entry.is_file() or entry.is_dir()), "Invalid release entry")
        mode = 0o755 if entry.is_dir() or entry == path / "finalfm" or entry == path / "finalfm-access" else 0o644
        require(entry.stat().st_uid == 0 and entry.stat().st_mode & 0o777 == mode, "Invalid release permissions")
        if entry.is_file() and entry != path / "FILES.sha256":
            actual[entry.relative_to(path).as_posix()] = recovery.sha256(entry)
    require(listed == actual and set(manifest["binaries"]) == {"finalfm", "finalfm-access"}
            and all(actual.get(name) == digest for name, digest in manifest["binaries"].items()), "Release checksums differ")
    retained = ARCHIVES / (path.name + ".tar.gz")
    require(recovery.sha256(retained) == path.name, "Retain the exact release archive")
    return manifest


def stage(archive, digest):
    require(re.fullmatch(r"[a-f0-9]{64}", digest), "Invalid archive digest")
    candidate = RELEASES / digest
    if candidate.exists():
        verify_release(candidate)
        return candidate
    with tempfile.TemporaryDirectory(prefix=".release-", dir=RELEASES) as temporary:
        temporary = Path(temporary)
        # Hash the root-owned copy before extracting; the uploader cannot change it.
        trusted = temporary / "release.tar.gz"
        require(archive.stat().st_size <= 256 * 1024 * 1024, "Uploaded archive exceeds limit")
        shutil.copyfile(archive, trusted)
        require(trusted.stat().st_size <= 256 * 1024 * 1024 and recovery.sha256(trusted) == digest, "Uploaded archive checksum differs")
        unpacked = temporary / "unpacked"
        unpacked.mkdir()
        with tarfile.open(trusted) as package:
            entries = package.getmembers()
            require(len(entries) <= 10000 and len({e.name for e in entries}) == len(entries)
                    and all((e.isfile() or e.isdir()) and not Path(e.name).is_absolute() and ".." not in Path(e.name).parts for e in entries)
                    and sum(e.size for e in entries) <= 512 * 1024 * 1024, "Unsafe release archive")
            package.extractall(unpacked, filter="data")
        for path in [unpacked, *unpacked.rglob("*")]:
            os.chown(path, 0, 0)
            path.chmod(0o755 if path.is_dir() or path.name in {"finalfm", "finalfm-access"} else 0o644)
        os.replace(trusted, ARCHIVES / (digest + ".tar.gz"))
        os.rename(unpacked, candidate)
    verify_release(candidate)
    return candidate


def require_empty_host():
    # exists() alone accepts dangling links. Those are interrupted selections,
    # not an empty target, and must remain visible for deliberate recovery.
    paths = (CURRENT, selected_link(), previous_link(), DATA / recovery.DATABASE,
             *(RUNTIME.parent / name for name in secret_files.FILES))
    require(all(not path.exists() and not path.is_symlink() for path in paths),
            "First install requires no current release, selection, secrets or SQLite database")
    for directory in selection_roots():
        require(not directory.is_symlink() and (not directory.exists() or
                (directory.is_dir() and not any(directory.iterdir()))), "Inspect unfinished first-install selection")


def first_install(archive, digest, secrets, *, lock=True):
    """Install the first immutable pair, without starting any service.

    The move helper may already own the maintenance lock; ordinary CLI callers
    take it here. The caller must have consumed secrets with candidate_secrets.
    """
    require(os.geteuid() == 0, "Run first install as root")
    require(secrets is not None, "First install requires a secrets bundle")
    receipt = {"status": "first_install_failed", "artifact_sha256": digest,
               "data_restored": False, "services_started": False}
    try:
        with recovery.maintenance_lock(OPS / "maintenance.lock", DATA) if lock else nullcontext():
            recovery.check_app_services_stopped()
            recovery.check_writers_exited(DATA)
            require_empty_host()
            write_receipt(OPS / "last-first-install.json", {**receipt, "status": "first_install_in_progress"})
            # stage() is the same checksum, manifest, permission and archive
            # verification boundary used by normal promotion.
            release = stage(archive, digest)
            pair = prepare_selection(release, secrets["files"], secrets["secrets_blob_id"])
            slot_state.write_state({'slot': None, 'selection': str(pair), 'lease_ready': False,
                                   'previous': None}, CURRENT.parent)
            select(pair, selected_link())
            select(selected_link() / "release", CURRENT)
            for name in secret_files.FILES:
                select(selected_link() / "secrets" / name, RUNTIME.parent / name)
            select(selected_link() / "release-secrets.json", OPS / "release-secrets.json")
            selection_layout()
            if SLOT_UNIT.exists():
                initialize_slots()
            receipt.update(status="first_installed", secrets_blob_id=secrets["secrets_blob_id"])
    except BaseException as error:
        receipt.update(reason=failure_reason(error), error_type=type(error).__name__)
        error.deployment_receipt = receipt
        raise
    finally:
        write_receipt(OPS / "last-first-install.json", receipt)
    return receipt


def select(release, link=None):
    link = CURRENT if link is None else link
    # A killed process can leave its staging symlink. Never reuse that name.
    temporary = link.with_name('.' + link.name + '-deploy-' + uuid.uuid4().hex)
    try:
        temporary.symlink_to(release)
        os.replace(temporary, link)
        recovery.fsync_directory(link.parent)
    finally:
        temporary.unlink(missing_ok=True)


def check_mode_dropin():
    # Kept solely for isolated host-move rehearsal, never promotion.
    slot = slot_state.live_slot(CURRENT.parent)
    if slot and DROPIN == Path("/run/systemd/system/finalfm.service.d/90-local-deploy.conf"):
        return DROPIN.parent.parent / (slot_state.unit(slot) + ".d") / DROPIN.name
    return DROPIN


def check_mode(enabled, runtime=None):
    dropin = check_mode_dropin()
    if enabled:
        require(not dropin.exists(), "Inspect unfinished deployment override")
        dropin.parent.mkdir(parents=True, exist_ok=True)
        # Pause dispatchers and block every new outbound connection, including
        # direct HTTP-triggered provider, feed or mail operations. UDP sends are
        # denied too. No network descriptors are inherited by this service.
        # Probe seccomp under the same unit policy: unsupported filtering must
        # fail startup rather than certify a rehearsal with outbound access.
        # The final EnvironmentFile retains the persisted runtime settings.
        check_env = OPS / "local-deploy.env"
        check_env.write_text("FINALFM_REFRESH_INTERVAL=0\nFINALFM_TEMPORAL_ENABLED=false\n")
        check_env.chmod(0o600)
        candidate = "EnvironmentFile=\nEnvironmentFile=" + str(runtime) + "\n" if runtime is not None else ""
        # Rehearsal starts explicitly with this volatile sandbox. Application
        # units have no boot jobs; the boot reconciler honors the durable fence.
        dropin.write_text("[Service]\n" + candidate + "EnvironmentFile=" + str(check_env) + "\n"
                          + "\n".join(CHECK_NETWORK_PROPERTIES) + "\nExecStartPre=" + CHECK_NETWORK_PROBE + "\n")
        dropin.chmod(0o644)
    else:
        dropin.unlink(missing_ok=True)
        (OPS / "local-deploy.env").unlink(missing_ok=True)
    run("systemctl", "daemon-reload")


def web(origin, release, service=None):
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    service = service or slot_state.live_service(CURRENT.parent)
    if origin == LOCAL_ORIGIN:
        slot = next((slot for slot in slot_state.PORTS if slot_state.unit(slot) == service), None)
        require(slot is not None or service == slot_state.LEGACY, 'Unknown nginx receiver service')
        upstream = '127.0.0.1:' + str(slot_state.PORTS[slot or 'blue'])
    def get(path):
        host = urllib.parse.urlsplit(ORIGIN).hostname or "rill.example"
        request = urllib.request.Request(origin + path, headers={"Host": host, "Origin": ORIGIN,
                                                               "Connection": "close"})
        with client.open(request, timeout=5) as response:
            if origin == LOCAL_ORIGIN:
                require(response.headers.get('X-Rill-Upstream') == upstream,
                        'Nginx upstream does not identify the selected backend; preserving other receivers')
            return response.read(16 * 1024 * 1024 + 1)
    require(json.loads(get("/health")) == {"status": "ok"}, "Health check failed")
    # Public pages include current publisher content. The account entry remains
    # the exact bundled shell, and the public page must use its same entrypoint.
    shell = get("/sign-in")
    require(shell == (release / "web/index.html").read_bytes(), "Served HTML differs")
    entry = re.compile(rb'<script[^>]+src="(/assets/[A-Za-z0-9_.-]+\.js)"')
    script, public_script = entry.search(shell), entry.search(get("/"))
    require(script and public_script and script[1] == public_script[1]
            and get(script[1].decode()) == (release / "web" / script[1].decode().lstrip("/")).read_bytes(), "Served JavaScript differs")
    pid = int(run("systemctl", "show", service, "--property=MainPID", "--value"))
    require(pid > 0 and Path("/proc/%d/exe" % pid).resolve() == release / "finalfm", "Running binary differs")


def require_slot_layout():
    paths = (UNIT, UNIT.with_name('finalfm-reconcile.service'),
             UNIT.parent / 'nginx.service.d/20-rill-reconcile.conf',
             UPSTREAM, *(RUNTIME.parent / (slot + '.env') for slot in slot_state.PORTS))
    for path in paths:
        require(path.is_file() and not path.is_symlink() and path.stat().st_uid == ROOT_UID
                and stat.S_IMODE(path.stat().st_mode) == 0o644,
                'Bootstrap slot units, port files and nginx upstream before adoption')
    for slot, port in slot_state.PORTS.items():
        require((RUNTIME.parent / (slot + '.env')).read_text() == f'FINALFM_SLOT_PORT={port}\n',
                'Inspect the bootstrapped slot port configuration')
    require(run('systemctl', 'is-enabled', 'finalfm-reconcile.service') == 'enabled',
            'Bootstrap and enable finalfm-reconcile.service before promotion')


def pin_slot(slot, pair):
    slot_state.unit(slot)
    directory = CURRENT.parent / 'slots'
    directory.mkdir(mode=0o755, exist_ok=True)
    require(not directory.is_symlink() and directory.stat().st_uid == ROOT_UID,
            'Use a root-owned slots directory')
    directory.chmod(0o755)
    select(pair, directory / slot)


def initialize_slots(slot='blue', *, pair=None, previous=None):
    """Publish a stopped fresh/move target, then derive its projections."""
    require(slot in (None, *slot_state.PORTS), 'Invalid application slot')
    existing = slot_state.read_state(CURRENT.parent)
    require(existing is None or existing['slot'] in (None, slot), 'Keep the existing live slot')
    pair = (Path(existing['selection']) if existing else selected_link().resolve(strict=True)) if pair is None else pair
    state = {'slot': slot, 'selection': str(pair), 'lease_ready': bool(existing and existing['lease_ready']
             and (Path(existing['selection']) / 'release').resolve(strict=True) == (pair / 'release').resolve(strict=True)),
             'previous': previous if previous is not None else existing['previous'] if existing else None}
    slot_state.write_state(state, CURRENT.parent)
    restore_aliases(state)
    slot_state.atomic_write(UPSTREAM, slot_state.upstream_text(slot or 'blue'))


def service_state(service):
    raw = run('systemctl', 'show', service, '--property=ActiveState,SubState,MainPID,ControlPID')
    state = dict(line.split('=', 1) for line in raw.splitlines() if '=' in line)
    require(state.get('ActiveState') in {'active', 'activating', 'deactivating', 'inactive', 'failed'},
            'Cannot establish service state: ' + service)
    return state


def stopped(service):
    state = service_state(service)
    return state['ActiveState'] in {'inactive', 'failed'} and state.get('MainPID') == '0' and state.get('ControlPID') == '0'


def ready(origin):
    """Recognize the JSON lease protocol; HTML/other 200s are legacy liveness.

    Lease-protocol releases answer exactly {"status":"ready"} as JSON; a
    pre-lease release's SPA fallback answers this path with its HTML shell.
    """
    client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    def get(path):
        host = urllib.parse.urlsplit(ORIGIN).hostname or "rill.example"
        request = urllib.request.Request(origin + path, headers={'Host': host, 'Connection': 'close'})
        with client.open(request, timeout=3) as response:
            require(response.status == 200, 'Application is not ready')
            return response.read(4097), response.headers.get('Content-Type')
    try:
        body, content_type = get('/health/ready')
        if len(body) <= 4096 and content_type == 'application/json':
            try:
                if json.loads(body) == {'status': 'ready'}:
                    return True
            except (ValueError, UnicodeError):
                pass
    except urllib.error.HTTPError as error:
        if error.code != 404:
            raise
    body, _ = get('/health')
    require(len(body) <= 4096 and json.loads(body) == {'status': 'ok'}, 'Health check failed')
    return False


def wait_ready(origin, seconds=READY_SECONDS):
    deadline = time.monotonic() + seconds
    while True:
        try:
            return ready(origin)
        except (OSError, ValueError, RuntimeError):
            require(time.monotonic() < deadline, 'Candidate readiness timed out')
            time.sleep(.25)


def observe(origin, *, allow_legacy=False):
    deadline = time.monotonic() + OBSERVE_SECONDS
    while True:
        require(ready(origin) or allow_legacy, 'Serving application lost lease readiness')
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            return
        time.sleep(min(1, remaining))


def online_backup(release, receipt):
    recovery.payload_files(DATA, online=True)
    size = sum(path.stat().st_size for path in recovery.regular_files(DATA, ignore_render=True))
    require(shutil.disk_usage(BACKUPS).free > 2 * size + 512 * 1024 * 1024, 'Insufficient backup space')
    snapshot = BACKUPS / ('before-deploy-' + datetime.now(timezone.utc).strftime('%Y%m%dT%H%M%S%fZ'))
    with recovery.maintenance_lock(OPS / 'maintenance.lock', DATA, shared=True):
        recovery.backup_snapshot(DATA, snapshot, release.name, online=True)
    receipt['snapshot'] = str(snapshot)
    # Same keep-three policy as the daily archives. Only validated complete
    # pre-deploy sets are eligible; interrupted/unknown paths remain evidence.
    snapshots = sorted(path for path in BACKUPS.glob('before-deploy-*')
                       if re.fullmatch(r'before-deploy-\d{8}T\d{12}Z', path.name)
                       and path.is_dir() and not path.is_symlink() and (path / recovery.MANIFEST).is_file())
    for path in snapshots[:-3]:
        shutil.rmtree(path)


def web_after_reload(release, service):
    # New workers can answer before old workers stop accepting. Require stable
    # receiver evidence, resetting on every mismatch, before pruning anything.
    deadline = time.monotonic() + 5
    verified_since = None
    while True:
        try:
            web(LOCAL_ORIGIN, release, service)
        except (OSError, ValueError, RuntimeError):
            verified_since = None
            if time.monotonic() >= deadline:
                raise
        else:
            now = time.monotonic()
            if verified_since is None:
                verified_since = now
            elif now - verified_since >= .5:
                return
            require(now < deadline, 'Nginx upstream did not settle on the selected backend; preserving other receivers')
        time.sleep(.1)


def wait_for_drain(service, seconds=DRAIN_WAIT_SECONDS):
    deadline = time.monotonic() + seconds
    while not stopped(service):
        if time.monotonic() >= deadline:
            return False
        time.sleep(1)
    return True


def wait_for_nginx_workers():
    """Old workers can still buffer bodies before opening an upstream socket."""
    master = run('systemctl', 'show', 'nginx.service', '--property=MainPID', '--value')
    require(master.isdecimal() and int(master) > 0, 'Cannot identify nginx master; preserving other receivers')
    deadline = time.monotonic() + NGINX_DRAIN_SECONDS
    while True:
        rows = [line.split(None, 1) for line in run('ps', '-eo', 'ppid=,args=').splitlines()]
        workers = [row[1] for row in rows if len(row) == 2 and row[0] == master
                   and row[1].startswith('nginx: worker process')]
        if workers and not any('shutting down' in title for title in workers):
            return
        require(time.monotonic() < deadline,
                'Nginx workers have not drained; preserving other receivers; retry reconciliation')
        time.sleep(.2)


@contextmanager
def deployment_lock(path=None):
    """Process-lifetime exclusion only; lock-file contents are never read."""
    fd = os.open(OPS / 'deploy.lock' if path is None else path,
                 os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise PromotionRefused('Another deployment or reconciliation is active') from None
        yield fd
    finally:
        os.close(fd)


def maintenance_fenced():
    path = OPS / 'maintenance-fence'
    return path.exists() or path.is_symlink()


def disable_service(service):
    try:
        run('systemctl', 'disable', service)
    except subprocess.CalledProcessError:
        require(run('systemctl', 'show', service, '--property=LoadState', '--value') == 'not-found',
                'Cannot disable obsolete service: ' + service)


def stop_serial_predecessors(service):
    for other in slot_state.app_services():
        if other != service:
            if not stopped(other):
                run('systemctl', 'stop', other)
            require(stopped(other), 'Predecessor did not fully stop: ' + other)


def restore_aliases(state):
    pair = Path(state['selection'])
    select(pair, selected_link())
    select(selected_link() / 'release', CURRENT)
    if state['previous']:
        select(Path(state['previous']['selection']), previous_link())
    else:
        previous_link().unlink(missing_ok=True)
    if state['slot']:
        pin_slot(state['slot'], pair)
        if OPERATOR.parent.is_dir():
            select(OPERATOR.parent / (state['slot'] + '.sock'), OPERATOR)
    elif OPERATOR.is_symlink():
        OPERATOR.unlink()


def reconcile(*, deployment=None):
    """Converge the durable selection, identically at boot and after a crash.

    An external invocation owns the deploy lock while converging and pruning.
    With a borrowed deployment lock, lease-safe standby pruning is deferred.
    Unsafe writer overlap always requires serial predecessor exclusion.
    """
    if maintenance_fenced():
        return {'status': 'maintenance_fenced'}
    with deployment_lock() if deployment is None else nullcontext():
        if maintenance_fenced():
            return {'status': 'maintenance_fenced'}
        state = slot_state.read_state(CURRENT.parent)
        if state is None:
            if not selected_link().is_symlink():
                return {'status': 'uninitialized'}
            # One-time import of an existing immutable legacy installation.
            # Missing state means legacy only; malformed state never falls back.
            pair = selected_link().resolve(strict=True)
            verify_release((pair / 'release').resolve(strict=True))
            state = {'slot': None, 'selection': str(pair), 'lease_ready': False, 'previous': None}
            slot_state.write_state(state, CURRENT.parent)
        pair = Path(state['selection'])
        require(pair.is_dir() and not pair.is_symlink(), 'Invalid serving selection')
        release = (pair / 'release').resolve(strict=True)
        verify_release(release)
        service = slot_state.unit(state['slot']) if state['slot'] else slot_state.LEGACY
        others = [other for other in slot_state.app_services() if other != service]
        # Only this reconciler owns boot startup. Remove old enablement without
        # stopping a possible nginx receiver. Legacy keeps its pre-adoption boot
        # behavior until an adoption/upgrade has begun.
        for slot in slot_state.PORTS:
            disable_service(slot_state.unit(slot))
        if state['slot']:
            disable_service(slot_state.LEGACY)
        # Either adjacent selection can be running after a killed serial switch.
        # Overlap is safe only when both have the lease protocol; this covers
        # forward and rollback gaps with the same state-derived rule.
        if not slot_state.overlap_safe(state, state['previous']):
            stop_serial_predecessors(service)
        restore_aliases(state)
        if service_state(service)['ActiveState'] != 'active':
            run('systemctl', 'start', service)
        native = wait_ready('http://127.0.0.1:' + str(slot_state.PORTS[state['slot'] or 'blue']))
        require(native or not state['lease_ready'], 'Selected application lost lease readiness')
        web('http://127.0.0.1:' + str(slot_state.PORTS[state['slot'] or 'blue']), release, service)
        nginx_active = run('systemctl', 'show', 'nginx.service', '--property=ActiveState', '--value') == 'active'
        slot_state.switch_upstream(root=CURRENT.parent, path=UPSTREAM, run=run, reload=nginx_active)
        if nginx_active:
            web_after_reload(release, service)
        if deployment is None and nginx_active:
            retiring = [other for other in others
                        if service_state(other)['ActiveState'] != 'deactivating' and not stopped(other)]
            if retiring:
                wait_for_nginx_workers()
            for other in retiring:
                run('systemctl', 'stop', '--no-block', other)
        result = {'status': 'reconciled', 'live_slot': state['slot'], 'service': service,
                  'selection': str(pair), 'data_restored': False}
        if not nginx_active:
            result['pruning_deferred'] = 'Nginx is inactive; responding upstream is unverified'
        write_receipt(OPS / 'last-reconcile.json', result)
        return result


def activate_selection(slot, pair, previous, deployment, *, serial=False, allow_legacy=False, config=None):
    """The sole promotion/rollback path: prepare, verify, commit, converge."""
    require(not maintenance_fenced(), 'Host is maintenance/move fenced')
    service = slot_state.unit(slot)
    if serial or not slot_state.overlap_safe(slot_state.read_state(CURRENT.parent), {'lease_ready': not allow_legacy}):
        stop_serial_predecessors(service)
    # Disable legacy before the first slotted state can be committed. A crash
    # before commit is repaired by reconciliation starting the legacy truth.
    for other in slot_state.app_services():
        disable_service(other)
    if not stopped(service):
        require((CURRENT.parent / 'slots' / slot).resolve(strict=True) == pair,
                'Previous slot is still running or draining')
    pin_slot(slot, pair)
    if service_state(service)['ActiveState'] != 'active':
        run('systemctl', 'start', service)
    native = wait_ready('http://127.0.0.1:' + str(slot_state.PORTS[slot]))
    require(native or allow_legacy, 'Candidate requires the lease-enabled release with /health/ready')
    web('http://127.0.0.1:' + str(slot_state.PORTS[slot]), (pair / 'release').resolve(strict=True), service)
    if config is not None:
        require(configuration() == config, 'Host configuration changed')
    state = {'slot': slot, 'selection': str(pair), 'lease_ready': native, 'previous': previous}
    slot_state.write_state(state, CURRENT.parent)  # The only serving switch point.
    reconcile(deployment=deployment)
    return state


def same_selection(state, candidate, secrets, pair):
    selected = Path(state['selection'])
    if pair is not None:
        return pair == selected
    if (selected / 'release').resolve(strict=True) != candidate:
        return False
    if secrets is None:
        return True
    metadata = json.loads((selected / 'release-secrets.json').read_text())
    return metadata.get('secrets_blob_id') == secrets['secrets_blob_id'] and current_secret_files() == secrets['files']


def promote(candidate, secrets=None, secrets_only=False, *, serial_upgrade=False, pair=None,
            restoring=False, adopting=False):
    receipt = {'status': 'refused_before_downtime', 'artifact_sha256': candidate.name, 'data_restored': False}
    before = None
    try:
        # Retries first repair whichever atomic selection won. There is no
        # unfinished operation to resume and no independently remembered route.
        try:
            reconcile()
        except Exception as error:
            state = slot_state.read_state(CURRENT.parent)
            if not restoring or pair is None or state is None or str(pair) == state['selection']:
                raise
            # Explicit rollback must remain possible when the selected release
            # cannot pass readiness/bytes. It still verifies its own target.
            receipt['previous_reconcile_reason'] = failure_reason(error)
        require(not maintenance_fenced(), 'Host is maintenance/move fenced')
        with deployment_lock() as fd:
            require(not maintenance_fenced(), 'Host is maintenance/move fenced')
            before = slot_state.read_state(CURRENT.parent)
            require(before is not None, 'Initialize the serving selection first')
            require_slot_layout()
            selection_layout()
            verify_release(candidate)
            if same_selection(before, candidate, secrets, pair) and (not adopting or before['slot']):
                receipt.update(status='slots_already_adopted' if adopting else 'previous_restored' if restoring else 'already_deployed',
                               live_slot=before['slot'])
                return receipt
            old_slot = before['slot']
            idle = 'green' if old_slot in (None, 'blue') else 'blue'
            require(stopped(slot_state.unit(idle)) or (restoring and pair is not None
                    and service_state(slot_state.unit(idle))['ActiveState'] == 'active'
                    and (CURRENT.parent / 'slots' / idle).resolve(strict=True) == pair),
                    'Previous slot is still running or draining; wait for ' + slot_state.unit(idle) + ' to exit before another deploy')
            require(old_slot is not None or serial_upgrade, 'Run --adopt-slots or deploy --serial-upgrade for the one-time legacy transition')
            require(run('systemctl', 'is-active', 'nginx.service') == 'active', 'Nginx must be running')
            require(not check_mode_dropin().exists() and not (OPS / 'local-deploy.env').exists(), 'Inspect unfinished host-move check mode')
            previous_pair = Path(before['selection'])
            previous = (previous_pair / 'release').resolve(strict=True)
            native_previous = (before['lease_ready'] if restoring else
                               ready('http://127.0.0.1:' + str(slot_state.PORTS[old_slot or 'blue'])))
            require(native_previous or serial_upgrade, 'Current release lacks lease readiness; use --serial-upgrade before overlapping slots')
            if native_previous != before['lease_ready']:
                before = {**before, 'lease_ready': native_previous}
                slot_state.write_state(before, CURRENT.parent)
            receipt.update(previous_artifact_sha256=previous.name, previous_slot=old_slot, live_slot=old_slot,
                           candidate_slot=idle, old_service=slot_state.unit(old_slot) if old_slot else slot_state.LEGACY)
            if secrets:
                receipt.update(secrets_blob_id=secrets['secrets_blob_id'], secrets_changes=secret_changes(secrets['files']))
            config = configuration()
            online_backup(previous, receipt)
            ensure_optional_aliases()
            if pair is None:
                metadata = json.loads((previous_pair / 'release-secrets.json').read_text())
                pair = prepare_selection(candidate, secrets['files'] if secrets else current_secret_files(),
                                         secrets['secrets_blob_id'] if secrets else metadata.get('secrets_blob_id'))
            require((pair / 'release').resolve(strict=True) == candidate, 'Candidate selection release differs')
            candidate_config = configuration((pair / 'secrets').resolve(strict=True))
            predecessor = before['previous'] if restoring else {'selection': str(previous_pair), 'lease_ready': native_previous}
            allow_legacy = adopting or (restoring and not before['previous']['lease_ready'])
            gap_start = time.monotonic()
            receipt['status'] = 'starting_candidate'
            try:
                state = activate_selection(idle, pair, predecessor, fd, serial=serial_upgrade,
                                           allow_legacy=allow_legacy, config=config)
                receipt['stopped_seconds'] = round(time.monotonic() - gap_start, 3) if serial_upgrade else 0
                observe(LOCAL_ORIGIN, allow_legacy=not state['lease_ready'])
                require(configuration() == candidate_config, 'Host configuration changed')
            except BaseException:
                try:
                    current = slot_state.read_state(CURRENT.parent)
                    if current['selection'] != before['selection'] or current['slot'] != before['slot']:
                        # Rollback is another verified promotion of the old pair.
                        # Legacy predecessors move into a slot, always serially.
                        activate_selection(old_slot or ('blue' if idle == 'green' else 'green'), previous_pair,
                                           before['previous'], fd, serial=not native_previous,
                                           allow_legacy=not native_previous)
                except Exception as rollback:
                    receipt['rollback_reason'] = failure_reason(rollback)
                raise
            receipt.update(status='slots_adopted' if adopting else 'previous_restored' if restoring else 'deployed',
                           live_slot=state['slot'], candidate_selection=state['selection'],
                           readiness_fallback=not state['lease_ready'])
            # Delivery precedes the bounded predecessor drain, independent of
            # receipts being interrupted: only live-slot decides what serves.
            write_receipt(OPS / 'last-deploy.json', receipt)
    except BaseException as error:
        receipt.update(reason=failure_reason(error), error_type=type(error).__name__)
        if before is not None and receipt['status'] == 'starting_candidate':
            current = slot_state.read_state(CURRENT.parent)
            receipt.update(status='failed_previous_release_retained' if current['selection'] == before['selection']
                           else 'failed_selected_release_retained', live_slot=current['slot'])
        error.deployment_receipt = receipt
        raise
    finally:
        # Release deployment exclusion before pruning a non-live backend.
        # Failed convergence keeps all potential receivers for inspection.
        if before is not None:
            try:
                reconcile()
            except Exception as error:
                receipt['reconcile_reason'] = failure_reason(error)
        if receipt['status'] in {'deployed', 'previous_restored', 'slots_adopted'} and 'old_service' in receipt:
            old = receipt['old_service']
            receipt.update(old_slot_stop_requested=stopped(old) or service_state(old)['ActiveState'] == 'deactivating',
                           old_slot_drained=stopped(old))
            write_receipt(OPS / 'last-deploy.json', receipt)
            receipt['old_slot_drained'] = wait_for_drain(old)
            if not receipt['old_slot_drained']:
                receipt['old_slot_drain_timeout'] = True
        if adopting:
            receipt['startup_gap_seconds'] = receipt.get('stopped_seconds', 0)
            write_receipt(OPS / 'slot-adoption.json', receipt)
        write_receipt(OPS / 'last-deploy.json', receipt)
        cleanup_selections()
    return receipt


def restore_previous():
    state = slot_state.read_state(CURRENT.parent)
    require(state and state['previous'], 'No previous selection is retained')
    pair = Path(state['previous']['selection'])
    return promote((pair / 'release').resolve(strict=True), pair=pair, restoring=True,
                   serial_upgrade=not state['lease_ready'] or not state['previous']['lease_ready'])


def adopt_slots():
    state = slot_state.read_state(CURRENT.parent)
    if state is None:
        reconcile()
        state = slot_state.read_state(CURRENT.parent)
    require(state is not None, 'Initialize the serving selection first')
    pair = Path(state['selection'])
    return promote((pair / 'release').resolve(strict=True), pair=pair, serial_upgrade=True, adopting=True)


def main():
    os.umask(0o077)
    require(os.geteuid() == 0, "Run the installed host script as root")
    if sys.argv[1:] == ["--secret-names"]:
        print(json.dumps(provider_names()))
        return
    if sys.argv[1:] == ["--secrets-preflight"]:
        print(json.dumps(provider_preflight()))
        return
    if sys.argv[1:] == ["--export-secrets"]:
        print(json.dumps(secret_files.parse_files(current_secret_files())))
        return
    reconciling = sys.argv[1:] in (["--reconcile"], ["--reconcile-boot"])
    serial_upgrade = len(sys.argv) > 1 and sys.argv[1] == "--serial-upgrade"
    if serial_upgrade:
        sys.argv = [sys.argv[0], *sys.argv[2:]]
    adopt = sys.argv[1:] == ["--adopt-slots"]
    initialize = sys.argv[1:] == ["--initialize-selection"]
    restore = sys.argv[1:] == ["--restore-previous"]
    handoff = sys.argv[1:] == ["--handoff-database-ownership"]
    first = len(sys.argv) == 5 and sys.argv[1] == "--first-install"
    secrets_only = len(sys.argv) == 3 and sys.argv[1] == "--secrets-only"
    require(not serial_upgrade or not (adopt or initialize or restore or handoff or first or secrets_only),
            "--serial-upgrade requires an application archive, digest and secrets file")
    require(reconciling or adopt or initialize or restore or handoff or first or secrets_only or len(sys.argv) == 4,
            "Run with an archive, digest and secrets file, --first-install and those files, --secrets-only and secrets file, or --restore-previous")
    # Consume the plaintext before archive validation or lock contention can fail.
    secrets = None if reconciling or adopt or initialize or restore or handoff else candidate_secrets(Path(sys.argv[-1]), first_install=first)
    archive = None if reconciling or adopt or initialize or restore or handoff or secrets_only else Path(sys.argv[2] if first else sys.argv[1])
    if archive is not None:
        require(re.fullmatch(r"/tmp/rill-deploy\.[A-Za-z0-9]{6}/release.tar.gz", str(archive))
                and archive.is_file() and not archive.is_symlink() and not archive.parent.is_symlink(), "Invalid upload path")
    fd = os.open(OPS / "backup.lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        try:
            fcntl.flock(fd, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            draining = [service for service in slot_state.app_services()
                        if service_state(service)['ActiveState'] == 'deactivating']
            raise PromotionRefused('Previous slot is still draining: ' + ', '.join(draining)
                                   if draining else 'Another deployment or backup is active') from None
        if reconciling:
            print(json.dumps(reconcile()))
            return
        if adopt:
            print(json.dumps(adopt_slots()))
            return
        if initialize:
            initialize_selection()
            return
        if handoff:
            with recovery.maintenance_lock(OPS / "maintenance.lock", DATA):
                handoff_database_ownership()
            print(json.dumps({"status": "database_ownership_returned"}))
            return
        if restore:
            print(json.dumps(restore_previous()))
            return
        if first:
            print(json.dumps(first_install(archive, sys.argv[3], secrets)))
            return
        cleanup_selections()
        candidate = (Path(slot_state.read_state(CURRENT.parent)['selection']) / 'release').resolve(strict=True) if secrets_only else stage(archive, sys.argv[2])
        print(json.dumps(promote(candidate, secrets, secrets_only, serial_upgrade=serial_upgrade)))
    finally:
        os.close(fd)


if __name__ == "__main__":
    def interrupted(_signum, _frame):
        raise InterruptedError("Deployment interrupted")
    for sig in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP):
        signal.signal(sig, interrupted)
    try:
        main()
    except Exception as error:
        print(json.dumps(failure_receipt(error)))
        raise SystemExit(1)
