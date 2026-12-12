from contextlib import ExitStack, closing, redirect_stderr, redirect_stdout
from datetime import datetime, timedelta, timezone
import hashlib
import io
import json
import os
from pathlib import Path
import re
import sqlite3
import sys
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import export_editorial as e
import operator_db


ROOT = Path(__file__).resolve().parents[1]
EXPECTED_TABLES = {
    "sources", "topics", "articles", "channels", "topic_sources", "source_reports",
    "report_versions", "report_topics", "stories", "story_versions", "story_reports",
    "story_topics", "channel_topics", "segments", "station_publications",
    "station_segment_coverage", "shows", "show_segments", "channel_playout",
}
PERSONAL = re.compile(r"email|password|token|secret|session|listener|owner|actor|account|credential", re.I)
PRIVATE = "private-person@example.invalid"


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def create_statements():
    result = {}
    for path in sorted((ROOT / "internal/store").glob("*.go")):
        if not path.name.endswith("_test.go"):
            for match in re.finditer(r"CREATE TABLE (?:IF NOT EXISTS )?(\w+)\s*\(.*?;", path.read_text(), re.S):
                result[match[1]] = match[0]
    result.pop("articles_scoped")  # Temporary migration replacement, not a table.
    return result


class EditorialExportTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.paths = e.Paths(self.root / "live.sqlite", self.root / "exports")
        self.now = datetime(2026, 10, 14, 12, tzinfo=timezone.utc)
        self.stack.enter_context(patch.object(e, "ROOT_UID", os.getuid()))
        self.db = self.stack.enter_context(closing(sqlite3.connect(self.paths.database, timeout=0.1)))
        # Frozen Store.Open/EnsureListenerSchema baseline, plus its one additive
        # successor table from the current Go DDL. No Go toolchain or network.
        self.db.executescript((ROOT / "internal/store/testdata/player_styles_main.sql").read_text())
        existing = {name for (name,) in self.db.execute("SELECT name FROM sqlite_master WHERE type='table'")}
        for table, statement in create_statements().items():  # Additive tables newer than the frozen main schema.
            if table not in existing:
                self.db.execute(statement)
        self.db.execute("PRAGMA journal_mode=WAL")
        self.db.execute("PRAGMA foreign_keys=ON")
        self.fixture()
        self.db.commit()
        self.db.execute("PRAGMA wal_checkpoint(TRUNCATE)")

    def insert(self, table, **values):
        values = {k: json.dumps(v) if isinstance(v, (dict, list)) else v for k, v in values.items()}
        self.db.execute(f"INSERT INTO {table}({','.join(values)}) VALUES({','.join('?' for _ in values)})", tuple(values.values()))

    def fixture(self):
        self.report = {"id": "report", "url": "https://fixture.invalid/story", "publisher": "Fixture Press", "title": "Fictional reporting", "excerpt": "Public fixture evidence", "labels": ["AI"]}
        private_report = dict(self.report, id="private-report", acquisition_scope="private-person", excerpt=PRIVATE)
        self.story = {"id": "story", "title": "Fictional story", "summary": "Shared fixture summary", "sources": [self.report], "version": 1, "topic_ids": ["topic"]}
        private_story = dict(self.story, id="private-story", acquisition_scope="private-person", sources=[private_report], summary=PRIVATE)
        self.insert("sources", id="source", version=1, data={"id": "source", "owner_id": "", "kind": "rss", "access": "public", "url": "https://fixture.invalid/feed", "name": "Catalog", "fuller_evidence": {"enabled": True, "permission_note": PRIVATE, "allowed_hosts": [PRIVATE]}, "future_private_field": PRIVATE})
        self.insert("sources", id="private-source", version=1, data={"id": "private-source", "owner_id": "private-person", "kind": "rss", "access": "public", "url": "https://fixture.invalid/private", "name": PRIVATE})
        self.insert("topics", id="topic", version=1, data={"id": "topic", "name": "AI", "description": "Before concurrent edit"})
        for station, owner, visibility in (("station", "system", "public"), ("private-station", "private-person", "private"), ("community-station", "private-person", "community")):
            self.insert("channels", id=station, version=1, data={"id": station, "owner_id": owner, "visibility": visibility, "source_mode": "catalog", "publication_mode": "automatic", "source_ids": ["source"], "topic_ids": ["topic"], "name": "Catalog" if owner == "system" else PRIVATE})
            self.insert("channel_topics", channel_id=station, topic_id="topic")
        for report, source in ((self.report, "source"), (private_report, "private-source")):
            self.insert("articles", id=report["id"], acquisition_scope=report.get("acquisition_scope", ""), url=report["url"], data=report)
            self.insert("report_versions", report_id=report["id"], version=1, data=report)
            self.insert("source_reports", source_id=source, report_id=report["id"])
            self.insert("topic_sources", source_id=source, topic_id="topic", version=1, data={"source_id": source, "topic_id": "topic", "interval_minutes": 30, "error": PRIVATE})
            self.insert("report_topics", report_id=report["id"], source_id=source, topic_id="topic")
        for story in (self.story, private_story, dict(self.story, id="creator-story", origin="creator", summary=PRIVATE)):
            self.insert("stories", id=story["id"], data=story)
            self.insert("story_versions", story_id=story["id"], version=1, data=story)
            self.insert("story_topics", story_id=story["id"], topic_id="topic")
        self.insert("story_reports", report_id="report", story_id="story")
        self.insert("story_reports", report_id="private-report", story_id="private-story")
        self.insert("story_versions", story_id="story", version=2, data=dict(self.story, sources=[private_report]))
        self.segment = {"id": "segment", "story_id": "story", "story_version": 1, "channel_id": "station", "publication_id": "publication", "origin": "reported", "sources": [self.report], "hosts": [{"id": "mara", "name": "Mara", "voice": "Sulafat"}], "turns": [{"host_id": "mara", "text": "Explicit fictional fixture transcript.", "source_ids": ["report"], "EMAIL": PRIVATE, "future_private_field": PRIVATE}], "memories": []}
        for segment in (self.segment, dict(self.segment, id="private-segment", publication_id="private-publication", channel_id="private-station", context=PRIVATE), dict(self.segment, id="mixed-segment", publication_id="", memories=[{"acquisition_scope": "private-person", "summary": PRIVATE}]), dict(self.segment, id="unscoped-segment", publication_id="", channel_id="")):
            self.insert("segments", id=segment["id"], story_id="story", story_version=1, cache_key=segment["id"], data=segment)
        publication = {"id": "publication", "station_id": "station", "story_id": "story", "segment_id": "segment", "origin": "reported", "audience": "public", "story": self.story, "author_handle": PRIVATE, "draft_id": PRIVATE}
        self.insert("station_publications", id="publication", station_id="station", segment_id="segment", story_id="story", data=publication)
        self.insert("station_publications", id="private-publication", station_id="private-station", segment_id="private-segment", story_id="story", data=dict(publication, id="private-publication", station_id="private-station", segment_id="private-segment", audience="private"))
        self.insert("station_segment_coverage", station_id="station", segment_id="segment", publication_id="publication", associated_at="fixture", data={"station_id": "station", "segment_id": "segment", "publication_id": "publication", "coverage": {"station_id": "station", "story_id": "story", "development": 1}})
        self.insert("station_segment_coverage", station_id="private-station", segment_id="private-segment", publication_id="private-publication", associated_at="fixture", data={"station_id": "private-station"})
        for show, station, segment in (("show", "station", "segment"), ("private-show", "private-station", "private-segment"), ("mixed-show", "station", "private-segment")):
            self.insert("shows", id=show, channel_id=station, created_at="fixture", data={"id": show, "channel_id": station, "items": [{"segment_id": segment, "story_id": "story", "position": 1}]})
            self.insert("show_segments", show_id=show, position=1, segment_id=segment)
        self.insert("channel_playout", channel_id="station", show_id="show")
        self.insert("accounts", id="private-person", listener_id="private-person", handle="private-person", role="listener", active=1, created_at="fixture", email=PRIVATE, password_hash=PRIVATE)
        self.insert("account_sessions", session_hash=PRIVATE, account_id="private-person", created_at="fixture", expires_at="fixture")
        self.insert("listener_history", listener_id="private-person", segment_id="segment", completed_at="fixture")
        self.insert("listener_preferences", listener_id="private-person", version=1, favorite_stations=[], playback_rate=1, volume=1)
        self.insert("usage_events", at="fixture", station_id="private-station", payer_id="private-person", data={"email": PRIVATE})
        self.insert("reviewed_segments", cache_key="private-cache", data={"context": PRIVATE})
        self.db.execute("CREATE TABLE future_private_table(id TEXT, data TEXT)")
        self.insert("future_private_table", id="private-person", data=PRIVATE)

    def run_export(self, now=None):
        return e.export(self.paths, now or self.now, os.getgid())

    def main_result(self):
        output, error = io.StringIO(), io.StringIO()
        with patch.object(e, "Paths", return_value=self.paths), patch.object(e.grp, "getgrnam", return_value=SimpleNamespace(gr_gid=os.getgid())), patch.object(e.os, "umask"), patch.object(e.signal, "signal"), patch.object(sys, "argv", ["export-editorial.py"]), redirect_stdout(output), redirect_stderr(error):
            with self.assertRaises(SystemExit) as stopped:
                e.main()
        self.assertNotEqual(stopped.exception.code, 0)
        self.assertEqual(output.getvalue(), "")
        return error.getvalue()

    def test_fixture_matches_current_schema(self):
        actual = dict(self.db.execute("SELECT name,sql FROM sqlite_master WHERE type='table'"))
        current = create_statements()
        self.assertEqual(set(actual) - {"sqlite_sequence", "future_private_table"}, set(current))
        normalize = lambda sql: re.sub(r"\s+", "", sql.replace("IF NOT EXISTS ", "")).rstrip(";")
        for table in EXPECTED_TABLES:
            with self.subTest(table=table):
                self.assertEqual(normalize(actual[table]), normalize(current[table]))

    def test_allowlist_scope_counts_schema_and_transcript(self):
        result = self.run_export()
        self.assertEqual(result["tables"], {table: 1 for table in EXPECTED_TABLES})
        with closing(sqlite3.connect(result["path"])) as exported:
            tables = {r[0] for r in exported.execute("SELECT name FROM sqlite_master WHERE type='table'")}
            self.assertEqual(tables, EXPECTED_TABLES)
            for table in tables:
                self.assertEqual(exported.execute(f"SELECT count(*) FROM {table}").fetchone()[0], result["tables"][table])
                self.assertEqual(exported.execute("SELECT sql FROM sqlite_master WHERE name=?", (table,)).fetchone(), self.db.execute("SELECT sql FROM sqlite_master WHERE name=?", (table,)).fetchone())
            self.assertEqual(exported.execute("SELECT id FROM sources").fetchall(), [("source",)])
            self.assertEqual(exported.execute("SELECT id FROM channels").fetchall(), [("station",)])
            segment = json.loads(exported.execute("SELECT data FROM segments").fetchone()[0])
            self.assertEqual(segment["turns"][0]["text"], self.segment["turns"][0]["text"])
            self.assertEqual(exported.execute("PRAGMA foreign_key_check").fetchall(), [])
        self.assertIn("future_private_table", result["excluded_tables"])
        self.assertIn("accounts", result["excluded_tables"])
        for table in set(create_statements()) - EXPECTED_TABLES:
            self.assertIn(table, result["excluded_tables"])
        self.assertNotIn(PRIVATE.encode(), Path(result["path"]).read_bytes())
        # Real automatic production records its publication in the coverage
        # map; it does not require a creator station_publications row.
        automatic = dict(self.segment)
        automatic.pop("publication_id")
        self.db.execute("UPDATE segments SET data=? WHERE id='segment'", (json.dumps(automatic),))
        self.db.execute("DELETE FROM station_publications")
        self.db.commit()
        automatic_result = self.run_export(self.now + timedelta(seconds=1))
        self.assertEqual(automatic_result["tables"]["station_publications"], 0)
        self.assertEqual(automatic_result["tables"]["station_segment_coverage"], 1)
        self.assertEqual(automatic_result["tables"]["segments"], 1)

    def test_no_personal_columns_or_json_fields(self):
        result = self.run_export()
        def inspect(value):
            if isinstance(value, dict):
                for key, item in value.items():
                    self.assertIsNone(PERSONAL.search(key), key)
                    self.assertNotIn(key, {"author_handle", "draft_id", "permission_note", "allowed_hosts", "error", "future_private_field"})
                    inspect(item)
            elif isinstance(value, list):
                for item in value:
                    inspect(item)
        with closing(sqlite3.connect(result["path"])) as exported:
            for table in EXPECTED_TABLES:
                columns = [r[1] for r in exported.execute(f"PRAGMA table_xinfo({table})")]
                for column in columns:
                    self.assertIsNone(PERSONAL.search(column))
                if "data" in columns:
                    for (raw,) in exported.execute(f"SELECT data FROM {table}"):
                        inspect(json.loads(raw))

    def test_provider_credentials_and_audit_are_never_exported(self):
        ciphertext = b"encrypted-provider-fixture-withheld-from-export"
        self.insert("provider_credentials", provider="gemini", revision=1, ciphertext=ciphertext, updated_at="fixture")
        self.insert("provider_credentials_revisions", provider="gemini", revision=1, ciphertext=ciphertext,
                    actor_id="private-person", action="replace", at="fixture", result="success")
        self.db.commit()
        result = self.run_export()
        for table in ("provider_credentials", "provider_credentials_revisions"):
            self.assertNotIn(table, result["tables"])
            self.assertIn(table, result["excluded_tables"])
            self.assertNotIn(table, e.ALLOWLIST)
        with closing(sqlite3.connect(result["path"])) as exported:
            self.assertEqual(exported.execute("SELECT name FROM sqlite_master WHERE name LIKE 'provider_credentials%'").fetchall(), [])
        self.assertNotIn(ciphertext, Path(result["path"]).read_bytes())

    def test_read_only_source_and_unchanged_live_files(self):
        before = {p.name: digest(p) for p in (self.paths.database, self.paths.database.with_name("live.sqlite-wal"))}
        original = e.copy_editorial
        def attempt_write(source, output, check_time):
            with self.assertRaises(sqlite3.OperationalError):
                source.execute("UPDATE topics SET version=999")
            # query_only alone is insufficient: mode=ro must also enforce it.
            source.execute("PRAGMA query_only=OFF")
            with self.assertRaises(sqlite3.OperationalError):
                source.execute("UPDATE topics SET version=999")
            source.execute("PRAGMA query_only=ON")
            return original(source, output, check_time)
        with patch.object(e, "copy_editorial", side_effect=attempt_write):
            self.run_export()
        self.assertEqual(before, {p.name: digest(p) for p in (self.paths.database, self.paths.database.with_name("live.sqlite-wal"))})

    def test_consistent_snapshot_allows_concurrent_writer(self):
        original = e.copy_editorial
        def concurrent_edit(source, output, check_time):
            changed = False
            def between_rows():
                nonlocal changed
                check_time()
                # sources have already pinned the snapshot; this commit must
                # neither block nor change the later topic/story reads.
                if not changed:
                    self.db.execute("UPDATE topics SET data=?", (json.dumps({"id": "topic", "name": "After concurrent edit"}),))
                    self.db.execute("UPDATE stories SET data=? WHERE id='story'", (json.dumps(dict(self.story, title="After concurrent edit")),))
                    self.db.commit()
                    changed = True
            return original(source, output, between_rows)
        with patch.object(e, "copy_editorial", side_effect=concurrent_edit):
            result = self.run_export()
        with closing(sqlite3.connect(result["path"])) as exported:
            self.assertEqual(json.loads(exported.execute("SELECT data FROM topics").fetchone()[0])["name"], "AI")
            self.assertEqual(json.loads(exported.execute("SELECT data FROM stories").fetchone()[0])["title"], "Fictional story")
        self.assertIn("After concurrent edit", self.db.execute("SELECT data FROM topics").fetchone()[0])

    def test_modes_ownership_and_private_staging(self):
        original = e.self_check
        def inspect_staging(output):
            staged = list(self.paths.exports.glob(".editorial-*.sqlite"))
            self.assertEqual(len(staged), 1)
            self.assertEqual(staged[0].stat().st_mode & 0o777, 0o600)
            original(output)
        with patch.object(e, "self_check", side_effect=inspect_staging):
            path = Path(self.run_export()["path"])
        self.assertEqual(self.paths.exports.stat().st_mode & 0o777, 0o750)
        self.assertEqual(path.stat().st_mode & 0o777, 0o640)
        self.assertEqual((path.stat().st_uid, path.stat().st_gid), (os.getuid(), os.getgid()))
        self.assertEqual((self.paths.exports.stat().st_uid, self.paths.exports.stat().st_gid), (os.getuid(), os.getgid()))

    def test_retention_keeps_three_and_unrelated_entries(self):
        paths = [Path(self.run_export(self.now + timedelta(seconds=i))["path"]) for i in range(5)]
        unrelated = self.paths.exports / "manual.sqlite"
        unrelated.write_bytes(b"retained")
        link = self.paths.exports / "editorial-20200101T000000000000Z.sqlite"
        link.symlink_to(unrelated)
        directory = self.paths.exports / "editorial-20200102T000000000000Z.sqlite"
        directory.mkdir()
        self.run_export(self.now + timedelta(seconds=5))
        regular = [p for p in self.paths.exports.iterdir() if e.EXPORT_NAME.fullmatch(p.name) and p.is_file() and not p.is_symlink()]
        self.assertEqual(len(regular), 3)
        self.assertFalse(any(p.exists() for p in paths[:3]))
        self.assertTrue(all(p.exists() for p in paths[3:]))
        self.assertEqual(unrelated.read_bytes(), b"retained")
        self.assertTrue(link.is_symlink())
        self.assertTrue(directory.is_dir())

    def test_missing_database_refuses_clearly(self):
        self.paths = e.Paths(self.root / "missing.sqlite", self.paths.exports)
        self.assertIn("Live database is missing", self.main_result())
        self.assertFalse(self.paths.database.exists())

    def test_missing_allowlisted_table_refuses_clearly(self):
        self.db.execute("DROP TABLE channel_playout")
        self.db.commit()
        self.assertIn("Missing allowlisted tables: channel_playout", self.main_result())
        self.assertEqual(list(self.paths.exports.glob("*.sqlite")), [])

    def test_unreviewed_column_refuses(self):
        self.db.execute("ALTER TABLE topics ADD COLUMN future_private_field TEXT")
        self.db.commit()
        self.assertIn("Unreviewed columns in topics", self.main_result())

    def test_low_disk_refuses_before_file_creation(self):
        with patch.object(e.shutil, "disk_usage", return_value=SimpleNamespace(free=0)):
            with self.assertRaisesRegex(e.Refusal, "Insufficient disk space"):
                self.run_export()
        self.assertFalse(self.paths.exports.exists())

    def test_self_check_rejects_unlisted_table(self):
        self.inject_and_refuse("CREATE TABLE private_table(value TEXT)", "allowlist check")

    def test_self_check_rejects_personal_column(self):
        self.inject_and_refuse("ALTER TABLE topics ADD COLUMN AcToR_id TEXT", "personal-column check")

    def inject_and_refuse(self, sql, message):
        original = e.copy_editorial
        def inject(source, output, check_time):
            result = original(source, output, check_time)
            output.execute(sql)
            return result
        with patch.object(e, "copy_editorial", side_effect=inject):
            with self.assertRaisesRegex(e.Refusal, message):
                self.run_export()
        self.assertEqual(list(self.paths.exports.glob("*.sqlite")), [])
        self.assertEqual(list(self.paths.exports.glob(".editorial-*")), [])

    def test_failure_deletes_staging_and_preserves_previous_export(self):
        old = Path(self.run_export()["path"])
        before = digest(old)
        with patch.object(e, "self_check", side_effect=e.Refusal("Injected self-check failure")):
            with self.assertRaisesRegex(e.Refusal, "Injected self-check"):
                self.run_export(self.now + timedelta(seconds=1))
        self.assertEqual(digest(old), before)
        self.assertEqual(list(self.paths.exports.glob("*.sqlite")), [old])
        self.assertEqual(list(self.paths.exports.glob(".editorial-*")), [])

    def test_snapshot_deadline_refuses(self):
        with patch.object(e.time, "monotonic", side_effect=[0] + [100] * 100):
            with self.assertRaisesRegex(e.Refusal, "time limit"):
                self.run_export()

    def test_non_wal_refuses(self):
        self.db.execute("PRAGMA journal_mode=DELETE")
        with self.assertRaisesRegex(e.Refusal, "must use WAL"):
            self.run_export()

    def test_overlapping_export_refuses(self):
        e.prepare_directory(self.paths.exports, os.getgid())
        with (self.paths.exports / ".export.lock").open("w") as lock:
            e.fcntl.flock(lock, e.fcntl.LOCK_EX | e.fcntl.LOCK_NB)
            with self.assertRaisesRegex(e.Refusal, "Another editorial export"):
                self.run_export()

    def test_root_and_no_argument_cli(self):
        for uid, argv in ((os.getuid() + 1, ["export-editorial.py"]), (os.getuid(), ["export-editorial.py", "/tmp/redirect.sqlite"]), (os.getuid(), ["export-editorial.py", "--help"])):
            with self.subTest(uid=uid, argv=argv), patch.object(e.os, "geteuid", return_value=uid), patch.object(sys, "argv", argv), patch.object(e.grp, "getgrnam", return_value=SimpleNamespace(gr_gid=os.getgid())), patch.object(e.os, "umask"), patch.object(e.signal, "signal"), patch.object(e, "export", return_value={}) as run, redirect_stderr(io.StringIO()), redirect_stdout(io.StringIO()):
                with self.assertRaises(SystemExit):
                    e.main()
                run.assert_not_called()

    def test_success_prints_only_one_json_metadata_line(self):
        stdout, stderr = io.StringIO(), io.StringIO()
        with patch.object(e, "Paths", return_value=self.paths), patch.object(e.grp, "getgrnam", return_value=SimpleNamespace(gr_gid=os.getgid())), patch.object(e.os, "umask"), patch.object(e.signal, "signal"), patch.object(sys, "argv", ["export-editorial.py"]), redirect_stdout(stdout), redirect_stderr(stderr):
            e.main()
        self.assertEqual(stderr.getvalue(), "")
        self.assertEqual(len(stdout.getvalue().splitlines()), 1)
        result = json.loads(stdout.getvalue())
        self.assertEqual(result["tables"], {table: 1 for table in EXPECTED_TABLES})
        self.assertNotIn(PRIVATE, stdout.getvalue())


class NegativeControlTests(unittest.TestCase):
    def test_protection_removals_are_detected(self):
        # Run the same positive test against one deliberately weakened boundary.
        # Expected assertion failures are captured, never reported as suite passes
        # for the weakened exporter; arbitrary errors do not count as detection.
        require = e.require
        def omit_refusal(prefix):
            return lambda value, message: None if message.startswith(prefix) else require(value, message)
        mutations = [
            ("scope", "test_allowlist_scope_counts_schema_and_transcript", patch.object(e, "include_row", return_value=True)),
            ("redaction", "test_no_personal_columns_or_json_fields", patch.object(e, "project", side_effect=lambda value, *args: value)),
            ("table self-check", "test_self_check_rejects_unlisted_table", patch.object(e, "self_check")),
            ("column self-check", "test_self_check_rejects_personal_column", patch.object(e, "self_check")),
            ("read-only source", "test_read_only_source_and_unchanged_live_files", patch.object(e, "open_source", side_effect=lambda path: sqlite3.connect(path))),
            ("snapshot transaction", "test_consistent_snapshot_allows_concurrent_writer", patch.object(e, "begin_snapshot")),
            ("retention", "test_retention_keeps_three_and_unrelated_entries", patch.object(e, "prune_exports")),
            ("disk reserve", "test_low_disk_refuses_before_file_creation", patch.object(e, "RESERVE_BYTES", -10**18)),
            ("file modes", "test_modes_ownership_and_private_staging", patch.object(Path, "chmod")),
            ("missing database", "test_missing_database_refuses_clearly", patch.object(operator_db, "require", side_effect=omit_refusal("Live database is missing"))),
            ("missing table", "test_missing_allowlisted_table_refuses_clearly", patch.object(e, "require", side_effect=omit_refusal("Missing allowlisted"))),
            ("schema review", "test_unreviewed_column_refuses", patch.object(e, "require", side_effect=omit_refusal("Unreviewed columns"))),
            ("cleanup", "test_failure_deletes_staging_and_preserves_previous_export", patch.object(Path, "unlink")),
            ("deadline", "test_snapshot_deadline_refuses", patch.object(e, "SNAPSHOT_SECONDS", float("inf"))),
            ("WAL guard", "test_non_wal_refuses", patch.object(operator_db, "require", side_effect=omit_refusal("Live database must use WAL"))),
            ("serialization", "test_overlapping_export_refuses", patch.object(e.fcntl, "flock")),
            ("CLI authorization", "test_root_and_no_argument_cli", patch.object(e, "require", side_effect=omit_refusal("Run the installed"))),
        ]
        for name, test, mutation in mutations:
            with self.subTest(protection=name):
                result = unittest.TestResult()
                with mutation:
                    EditorialExportTests(test).run(result)
                self.assertEqual(result.testsRun, 1)
                self.assertEqual(result.errors, [], result.errors)
                self.assertGreaterEqual(len(result.failures), 1, "Negative control survived: " + name)


if __name__ == "__main__":
    unittest.main()
