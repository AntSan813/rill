#!/usr/bin/env python3
"""Installed root-only, no-argument export of shared editorial data."""

from contextlib import closing
from datetime import datetime, timezone
import fcntl
import grp
import json
import os
from pathlib import Path
import re
import shutil
import signal
import sqlite3
import sys
import tempfile
import time
from urllib.parse import parse_qsl, urlsplit

from operator_db import Paths, Refusal, begin_snapshot, open_source, require, require_source_path


ROOT_UID = 0
RESERVE_BYTES = 512 * 1024 * 1024
SNAPSHOT_SECONDS = 10
EXPORT_NAME = re.compile(r"editorial-\d{8}T\d{12}Z\.sqlite")
PERSONAL = re.compile(r"email|password|token|secret|session|listener|owner|actor|account|credential", re.I)
OMIT_JSON = {"author_handle", "draft_id", "external_id", "request_id", "permission_note", "allowed_hosts", "error"}

# Dependency order; exact columns are reviewed too. A new column requires review,
# even when its name does not match PERSONAL. Copy table DDL, never triggers,
# views, independent indexes or sqlite_sequence from the live database.
ALLOWLIST = {
    "sources": "id version data",
    "topics": "id version data",
    "articles": "id acquisition_scope url data",
    "channels": "id version data",
    "topic_sources": "topic_id source_id version data",
    "source_reports": "source_id report_id",
    "report_versions": "report_id version data",
    "report_topics": "report_id source_id topic_id",
    "stories": "id data",
    "story_versions": "story_id version data",
    "story_reports": "report_id story_id",
    "story_topics": "story_id topic_id",
    "channel_topics": "channel_id topic_id",
    "segments": "id story_id story_version cache_key data",
    "station_publications": "id station_id segment_id story_id data superseded_at withdrawn_at",
    "station_segment_coverage": "station_id segment_id publication_id associated_at data",
    "shows": "id channel_id created_at data",
    "show_segments": "show_id position segment_id",
    "channel_playout": "channel_id show_id",
}

# Only these JSON fields leave the host. Nested bodies use the same reviewed
# vocabulary; identity/configuration/debug fields are removed at every depth.
ARTICLE = "acquisition_scope id url publisher title excerpt published_at retrieved_at labels fuller_evidence"
STORY = "acquisition_scope origin channel_id references id title summary labels sources version development_version change_kind change_reason topic_ids first_seen updated_at latest_published_at importance breaking"
FIELDS = {
    "sources": "id version name kind url categories access enabled fuller_evidence",
    "topics": "id version name description keywords enabled",
    "articles": ARTICLE,
    "channels": "publication_mode source_mode settings_version player_style transition_sound id visibility name description labels topic_ids source_ids hosts curation created_at updated_at",
    "topic_sources": "source_id topic_id version interval_minutes enabled last_attempt last_success next_due",
    "report_versions": ARTICLE,
    "stories": STORY,
    "story_versions": STORY,
    "segments": "format publication_id origin context references author_kind script_revision channel_id hosts id dialogue_config_fingerprint story_id story_version development_version evidence_fingerprint report_ids title mode turns sources reporting_sources memories created_at estimated_seconds writer review source_review",
    "station_publications": "id station_id segment_id story_id script_revision settings_version predecessor_id origin author_kind audience review source_review change_kind development coverage_development treatment_epoch correction_epoch correction_review correction_requested_at correction_reviewed_at first_eligible_at published_at story hosts superseded_at withdrawn_at",
    "station_segment_coverage": "station_id segment_id publication_id coverage coverage_id provenance first_eligible_at associated_at global_development",
    "shows": "hosts id channel_id created_at writer producer_fingerprint pipeline_revision items",
}
NESTED_FIELDS = set((ARTICLE + " " + STORY + " " + " ".join(FIELDS.values()) + " " +
    "role personality voice delivery host_id text kind as_of reason status source_id source_version policy_sha256 checked_at acquired_at extractor content_sha256 text_sha256 truncated failure_code stories_per_show max_age_hours max_segment_seconds diversity publisher weight allowed_formats preferred_depth position bridge_after selection matched_topics publishers age_hours reasons score importance relevance freshness coverage mode source_preference diversity_penalty total development treatment_epoch correction_epoch").split())

PARENTS = {
    "topic_sources": {"topic_id": "topics", "source_id": "sources"},
    "source_reports": {"source_id": "sources", "report_id": "articles"},
    "report_versions": {"report_id": "articles"},
    "report_topics": {"report_id": "articles", "source_id": "sources", "topic_id": "topics"},
    "story_versions": {"story_id": "stories"},
    "story_reports": {"report_id": "articles", "story_id": "stories"},
    "story_topics": {"story_id": "stories", "topic_id": "topics"},
    "channel_topics": {"channel_id": "channels", "topic_id": "topics"},
    "segments": {"story_id": "stories"},
    "station_publications": {"station_id": "channels", "segment_id": "segments", "story_id": "stories"},
    "station_segment_coverage": {"station_id": "channels", "segment_id": "segments"},
    "shows": {"channel_id": "channels"},
    "show_segments": {"show_id": "shows", "segment_id": "segments"},
    "channel_playout": {"channel_id": "channels", "show_id": "shows"},
}


def quote(name):
    return '"' + name.replace('"', '""') + '"'


def payload(raw):
    # Duplicate keys and non-finite numbers cannot conceal scope from validation.
    def pairs(items):
        result = {}
        for key, value in items:
            require(key not in result, "Duplicate JSON key")
            result[key] = value
        return result
    def nonfinite(_value):
        raise Refusal("Non-finite JSON number")
    value = json.loads(raw, object_pairs_hook=pairs, parse_constant=nonfinite)
    require(isinstance(value, dict), "Editorial JSON must be an object")
    return value


def project(value, fields=NESTED_FIELDS):
    if isinstance(value, dict):
        return {key: project(item) for key, item in value.items()
                if key in fields and not PERSONAL.search(key) and key not in OMIT_JSON}
    if isinstance(value, list):
        return [project(item) for item in value]
    return value


def catalog_body(value, kept):
    """Reject embedded private scope and references, before any redaction."""
    if isinstance(value, list):
        return all(catalog_body(item, kept) for item in value)
    if not isinstance(value, dict):
        return True
    for key, item in value.items():
        key = key.lower()
        if key == "acquisition_scope" and item != "":
            return False
        if key == "owner_id" and item not in ("", "system"):
            return False
        if key == "origin" and item not in ("", "reported"):
            return False
        if key in ("story_references", "copied_story_references", "group") and item:
            return False
        target = {"channel_id": "channels", "station_id": "channels", "story_id": "stories",
                  "segment_id": "segments", "source_id": "sources", "topic_id": "topics"}.get(key)
        if target and item and item not in kept[target]:
            return False
        targets = {"source_ids": kept["sources"] | kept["articles"],
                   "report_ids": kept["articles"], "topic_ids": kept["topics"]}.get(key)
        if targets is not None and item is not None:
            if not isinstance(item, list) or any(not isinstance(v, str) or v not in targets for v in item):
                return False
        if key in ("sources", "reporting_sources") and isinstance(item, list):
            if any(isinstance(v, dict) and "id" in v and v["id"] not in kept["articles"] for v in item):
                return False
        if key == "url" and isinstance(item, str):
            url = urlsplit(item)
            if url.username or url.password or any(PERSONAL.search(k) or k.lower() in ("key", "api_key", "auth", "authorization", "signature", "sig") for k, _ in parse_qsl(url.query)):
                return False
        if not catalog_body(item, kept):
            return False
    return True


def include_row(table, row, value, kept, source):
    if any(row[column] not in kept[parent] for column, parent in PARENTS.get(table, {}).items()):
        return False
    if table == "sources" and (value.get("owner_id", "") != "" or value.get("kind") != "rss" or value.get("access") != "public"):
        return False
    if table == "articles" and row["acquisition_scope"] != "":
        return False
    if table == "channels" and (value.get("owner_id", "system") not in ("", "system") or value.get("visibility", "public") not in ("", "public") or value.get("source_mode", "catalog") not in ("", "catalog") or value.get("publication_mode", "automatic") not in ("", "automatic")):
        return False
    if table in ("stories", "story_versions", "segments") and not value.get("sources"):
        return False
    if table == "segments":
        if value.get("channel_id") not in kept["channels"] or (row["story_id"], row["story_version"]) not in kept["story_versions"]:
            return False
        if value.get("publication_id"):
            published = source.execute("SELECT data FROM station_publications WHERE id=? AND station_id=? AND segment_id=?", (value["publication_id"], value["channel_id"], row["id"])).fetchone()
            if not published or payload(published[0]).get("audience") != "public":
                return False
    if table == "station_publications" and value.get("audience") != "public":
        return False
    return catalog_body(value, kept)


def copy_editorial(source, output, check_time):
    schemas = dict(source.execute("SELECT name, sql FROM sqlite_master WHERE type='table'"))
    require(set(ALLOWLIST) <= schemas.keys(), "Missing allowlisted tables: " + ", ".join(sorted(set(ALLOWLIST) - schemas.keys())))
    for table, columns in ALLOWLIST.items():
        info = source.execute(f"PRAGMA table_xinfo({quote(table)})").fetchall()
        require([r[1] for r in info] == columns.split() and all(r[6] == 0 for r in info), "Unreviewed columns in " + table)
        require(not any(PERSONAL.search(r[1]) for r in info), "Personal column in " + table)
        output.execute(schemas[table])
    kept = {table: set() for table in ALLOWLIST}
    counts = {}
    for table, columns in ALLOWLIST.items():
        names = columns.split()
        counts[table] = 0
        for values in source.execute(f"SELECT {', '.join(map(quote, names))} FROM {quote(table)}"):
            check_time()
            row = dict(zip(names, values))
            value = payload(row["data"]) if "data" in row else {}
            if not include_row(table, row, value, kept, source):
                continue
            if "data" in row:
                row["data"] = json.dumps(project(value, set(FIELDS[table].split())), separators=(",", ":"), allow_nan=False)
            output.execute(f"INSERT INTO {quote(table)} VALUES({', '.join('?' for _ in names)})", tuple(row.values()))
            counts[table] += 1
            if "id" in row:
                kept[table].add(row["id"])
            if table == "story_versions":
                kept[table].add((row["story_id"], row["version"]))
    return counts, sorted(schemas.keys() - ALLOWLIST.keys())


def self_check(output):
    tables = {r[0] for r in output.execute("SELECT name FROM sqlite_master WHERE type='table'")}
    require(tables == set(ALLOWLIST), "Export table allowlist check failed")
    for table in tables:
        require(not any(PERSONAL.search(r[1]) for r in output.execute(f"PRAGMA table_xinfo({quote(table)})")), "Export personal-column check failed")
        if table in FIELDS:
            for (raw,) in output.execute(f"SELECT data FROM {quote(table)}"):
                value = payload(raw)
                require(value == project(value, set(FIELDS[table].split())), "Export JSON redaction check failed")
    require(output.execute("PRAGMA quick_check").fetchall() == [("ok",)], "Export integrity check failed")
    require(output.execute("PRAGMA foreign_key_check").fetchone() is None, "Export foreign-key check failed")


def prepare_directory(directory, gid):
    try:
        directory.mkdir(mode=0o700)
    except FileExistsError:
        require(not directory.is_symlink() and directory.is_dir(), "Export directory must be a real directory")
        info = directory.stat()
        require(info.st_uid == ROOT_UID and info.st_gid == gid and info.st_mode & 0o777 == 0o750, "Export directory must be 0750 root:ubuntu")
    else:
        os.chown(directory, ROOT_UID, gid)
        directory.chmod(0o750)


def prune_exports(directory):
    paths = sorted(p for p in directory.iterdir() if EXPORT_NAME.fullmatch(p.name) and p.is_file() and not p.is_symlink())
    for path in paths[:-3]:
        path.unlink()


def export(paths, now, gid):
    require(os.geteuid() == ROOT_UID, "Run the installed script as root via sudo, without arguments")
    require_source_path(paths.database)
    wal = paths.database.with_name(paths.database.name + "-wal")
    size = paths.database.stat().st_size + (wal.stat().st_size if wal.exists() else 0)
    require(shutil.disk_usage(paths.exports if paths.exports.exists() else paths.exports.parent).free >= 2 * size + RESERVE_BYTES, "Insufficient disk space for editorial export")
    prepare_directory(paths.exports, gid)
    descriptor = os.open(paths.exports / ".export.lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    temporary = final = None
    try:
        try:
            fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as error:
            raise Refusal("Another editorial export is running") from error
        final = paths.exports / ("editorial-" + now.astimezone(timezone.utc).strftime("%Y%m%dT%H%M%S%fZ") + ".sqlite")
        require(not final.exists() and not final.is_symlink(), "Export timestamp already exists")
        fd, name = tempfile.mkstemp(prefix=".editorial-", suffix=".sqlite", dir=paths.exports)
        temporary = Path(name)
        os.close(fd)
        deadline = time.monotonic() + SNAPSHOT_SECONDS

        def check_time():
            require(time.monotonic() < deadline, "Editorial snapshot exceeded its time limit")

        with closing(open_source(paths.database)) as source, closing(sqlite3.connect(temporary)) as output:
            begin_snapshot(source)
            source.set_progress_handler(lambda: int(time.monotonic() >= deadline), 10000)
            counts, excluded = copy_editorial(source, output, check_time)
            source.rollback()  # Release the live WAL snapshot before checking/fsync.
            output.commit()
            self_check(output)
        os.chown(temporary, ROOT_UID, gid)
        temporary.chmod(0o640)
        with temporary.open("rb") as stream:
            os.fsync(stream.fileno())
        os.rename(temporary, final)
        temporary = None
        prune_exports(paths.exports)
        directory_fd = os.open(paths.exports, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory_fd)
        finally:
            os.close(directory_fd)
        return {"path": str(final), "tables": counts, "excluded_tables": excluded}
    except BaseException:
        if temporary is not None:
            temporary.unlink(missing_ok=True)
        raise
    finally:
        os.close(descriptor)


def interrupted(_signal, _frame):
    raise Refusal("Editorial export canceled")


def main():
    try:
        require(len(sys.argv) == 1 and os.geteuid() == ROOT_UID, "Run the installed script as root via sudo, without arguments")
        os.umask(0o077)
        signal.signal(signal.SIGTERM, interrupted)
        signal.signal(signal.SIGINT, interrupted)
        print(json.dumps(export(Paths(), datetime.now(timezone.utc), grp.getgrnam("ubuntu").gr_gid), sort_keys=True))
    except Exception as error:
        # Only our fixed refusal messages may leave the host; SQLite/OS errors
        # can embed row contents, SQL or paths supplied by stored content.
        message = str(error) if isinstance(error, Refusal) else "Editorial export failed (" + type(error).__name__ + ")"
        print(message, file=sys.stderr)
        raise SystemExit(1)


if __name__ == "__main__":
    main()
