import errno
import fcntl
import hashlib
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import recovery


class RecoveryTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name)
        self.data = self.root / "data"
        self.data.mkdir()
        self.lock = self.root / "maintenance.lock"
        self.lock.touch()
        with sqlite3.connect(self.data / recovery.DATABASE) as db:
            db.execute("CREATE TABLE segments(id TEXT PRIMARY KEY, data TEXT NOT NULL)")
            db.execute("INSERT INTO segments VALUES('unvoiced', 'immutable preview transcript')")
        self.snapshot = self.root / "snapshot"

    def tearDown(self):
        self.temporary.cleanup()

    def test_default_facts_keep_exact_format_one_dump_and_counts(self):
        with sqlite3.connect(self.data / recovery.DATABASE) as db:
            expected = hashlib.sha256("".join(line + "\n" for line in db.iterdump()).encode()).hexdigest()
        facts = recovery.database_facts(self.data / recovery.DATABASE)
        self.assertEqual(facts, {"contents_sha256": expected, "rows": {"segments": 1}})
        detailed = recovery.database_facts(self.data / recovery.DATABASE, include_schema=True)
        self.assertEqual({key: detailed[key] for key in facts}, facts)
        manifest = recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        self.assertEqual(manifest["format"], 1)
        self.assertEqual(manifest["database"], facts)
        recovery.validate_payload(self.snapshot, manifest)

    def test_database_facts_closes_its_connection_on_success_and_failure(self):
        actual = sqlite3.connect
        connections = []
        def connect(*args, **kwargs):
            connection = actual(*args, **kwargs)
            connections.append(connection)
            return connection
        corrupt = self.root / "corrupt.sqlite"
        corrupt.write_bytes(b"invalid database fixture")
        with patch.object(recovery.sqlite3, "connect", side_effect=connect):
            for detailed in (False, True):
                recovery.database_facts(self.data / recovery.DATABASE, include_schema=detailed)
                with self.assertRaisesRegex(sqlite3.ProgrammingError, "closed"):
                    connections[-1].execute("SELECT 1")
            with self.assertRaises(sqlite3.DatabaseError):
                recovery.database_facts(corrupt)
            with self.assertRaisesRegex(sqlite3.ProgrammingError, "closed"):
                connections[-1].execute("SELECT 1")

    def test_sqlite_progress_interrupts_integrity_and_ordered_content_scans(self):
        path = self.data / recovery.DATABASE
        with sqlite3.connect(path) as db:
            db.execute("CREATE TABLE deadline_rows(value TEXT)")
            db.executemany("INSERT INTO deadline_rows VALUES(?)", ((str(index),) for index in range(5000)))
        actual_connect, actual_encode = sqlite3.connect, recovery.encoded_value
        for phase in ("integrity", "ordered contents"):
            with self.subTest(phase=phase):
                active, queries, encodings, connections = [False], [], [], []
                class Connection(sqlite3.Connection):
                    def __init__(self, *args, **kwargs):
                        super().__init__(*args, **kwargs)
                        def trace(sql):
                            queries.append(sql)
                            if (phase == "integrity" and sql == "PRAGMA integrity_check"
                                    or phase == "ordered contents" and 'FROM "deadline_rows" ORDER BY recovery_value' in sql):
                                active[0] = True
                        self.set_trace_callback(trace)
                        connections.append(self)
                def connect(*args, **kwargs):
                    return actual_connect(*args, **kwargs, factory=Connection)
                def encode(value):
                    if active[0]:
                        encodings.append(value)
                    return actual_encode(value)
                with patch.object(recovery.time, "monotonic", side_effect=lambda: 2 if active[0] else 0), \
                        patch.object(recovery.sqlite3, "connect", side_effect=connect), \
                        patch.object(recovery, "encoded_value", side_effect=encode), \
                        self.assertRaisesRegex(RuntimeError, "scan timed out"):
                    recovery.database_facts(path, include_schema=True, timeout=1)
                if phase == "integrity":
                    self.assertEqual(queries[-1], "PRAGMA integrity_check", "integrity query was not interrupted")
                else:
                    self.assertLess(len(encodings), 5000, "content sort ran to completion after its deadline")
                with self.assertRaisesRegex(sqlite3.ProgrammingError, "closed"):
                    connections[-1].execute("SELECT 1")

    def test_dump_iteration_stops_at_deadline(self):
        actual_connect = sqlite3.connect
        clock, inserted = [0], []
        class Connection(sqlite3.Connection):
            def iterdump(self):
                for line in super().iterdump():
                    if line.startswith("INSERT INTO"):
                        inserted.append(line)
                        clock[0] = 2
                    yield line
        def connect(*args, **kwargs):
            return actual_connect(*args, **kwargs, factory=Connection)
        with patch.object(recovery.time, "monotonic", side_effect=lambda: clock[0]), \
                patch.object(recovery.sqlite3, "connect", side_effect=connect), \
                self.assertRaisesRegex(RuntimeError, "scan timed out"):
            recovery.database_facts(self.data / recovery.DATABASE, timeout=1)
        self.assertEqual(len(inserted), 1)

    def test_audio_enumeration_stops_at_deadline(self):
        audio = self.data / "audio"
        audio.mkdir()
        recording = audio / "fixture.wav"
        recording.touch()
        clock = [0]
        def entries(_path, _pattern):
            clock[0] = 2
            yield recording
        with patch.object(recovery.time, "monotonic", side_effect=lambda: clock[0]), \
                patch.object(Path, "rglob", entries), self.assertRaisesRegex(RuntimeError, "scan timed out"):
            recovery.regular_files(audio, deadline=1)

    def test_audio_hash_stops_between_chunks_at_deadline(self):
        recording = self.root / "fixture.wav"
        recording.write_bytes(b"a" * (2 * 1024 * 1024))
        actual_hash = hashlib.sha256
        clock, chunks = [0], []
        class SlowHash:
            def __init__(self):
                self.value = actual_hash()
            def update(self, chunk):
                chunks.append(len(chunk))
                clock[0] = 2
                self.value.update(chunk)
            def hexdigest(self):
                return self.value.hexdigest()
        with patch.object(recovery.time, "monotonic", side_effect=lambda: clock[0]), \
                patch.object(recovery.hashlib, "sha256", SlowHash), self.assertRaisesRegex(RuntimeError, "scan timed out"):
            recovery.sha256(recording, deadline=1)
        self.assertEqual(chunks, [1024 * 1024])

    def test_backup_closes_both_database_connections(self):
        actual = sqlite3.connect
        connections = []
        def connect(*args, **kwargs):
            connection = actual(*args, **kwargs)
            connections.append(connection)
            return connection
        with patch.object(recovery.sqlite3, "connect", side_effect=connect):
            recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        self.assertGreaterEqual(len(connections), 4)
        for connection in connections:
            with self.assertRaisesRegex(sqlite3.ProgrammingError, "closed"):
                connection.execute("SELECT 1")

    def test_online_snapshot_runs_beside_service_lock_and_validates_only_copied_database(self):
        actual_facts = recovery.database_facts
        observed = []
        def copied_facts(path, **kwargs):
            self.assertNotEqual(path, self.data / recovery.DATABASE)
            observed.append(path)
            with sqlite3.connect(self.data / recovery.DATABASE) as source:
                source.execute("INSERT OR IGNORE INTO segments VALUES('later', 'written while backup validates its copy')")
            return actual_facts(path, **kwargs)
        with self.lock.open("r+") as service:
            fcntl.flock(service, fcntl.LOCK_SH)
            with recovery.maintenance_lock(self.lock, self.data, shared=True), \
                    patch.object(recovery, "database_facts", side_effect=copied_facts):
                manifest = recovery.backup_snapshot(self.data, self.snapshot, "f" * 64, online=True)
            with self.assertRaisesRegex(RuntimeError, "holds the lock"):
                with recovery.maintenance_lock(self.lock, self.data):
                    self.fail("Stopped recovery ignored the live service lock")
        self.assertTrue(observed)
        self.assertEqual(manifest["database"]["rows"]["segments"], 1)
        self.assertEqual(actual_facts(self.data / recovery.DATABASE)["rows"]["segments"], 2)
        recovery.validate_payload(self.snapshot, manifest)

    def test_online_audio_links_pin_inodes_when_live_files_are_published_by_rename(self):
        audio = self.data / "audio"
        audio.mkdir()
        key = "a" * 24
        wav = audio / (key + ".wav")
        metadata = audio / (key + ".json")
        wav.write_bytes(b"published fixture recording")
        metadata.write_text(json.dumps({"key": key}))
        (audio / ".render-in-progress").write_bytes(b"unpublished bytes")
        turns = audio / "turns"
        turns.mkdir()
        (turns / "cached.pcm.json").write_text("{}")
        manifest = recovery.backup_snapshot(self.data, self.snapshot, "f" * 64, online=True)
        captured = self.snapshot / "audio" / wav.name
        self.assertEqual(captured.stat().st_ino, wav.stat().st_ino)
        self.assertFalse((self.snapshot / "audio" / ".render-in-progress").exists())
        replacement = audio / ".render-new-version"
        replacement.write_bytes(b"different inode published later")
        os.replace(replacement, wav)
        self.assertEqual(captured.read_bytes(), b"published fixture recording")
        self.assertEqual(wav.read_bytes(), b"different inode published later")
        recovery.validate_payload(self.snapshot, manifest)

    def test_online_audio_cross_filesystem_falls_back_to_copy_without_mode_changes(self):
        audio = self.data / "audio"
        audio.mkdir()
        key = "a" * 24
        wav = audio / (key + ".wav")
        wav.write_bytes(b"published fixture recording")
        wav.chmod(0o640)
        (audio / (key + ".json")).write_text(json.dumps({"key": key}))
        with patch.object(recovery.os, "link", side_effect=OSError(errno.EXDEV, "different filesystems")), \
                patch.object(recovery.os, "chown", side_effect=AssertionError("Online backup changed live ownership")):
            manifest = recovery.backup_snapshot(self.data, self.snapshot, "f" * 64, online=True)
        self.assertNotEqual((self.snapshot / "audio" / wav.name).stat().st_ino, wav.stat().st_ino)
        self.assertEqual(wav.stat().st_mode & 0o777, 0o640)
        recovery.validate_payload(self.snapshot, manifest)

    def test_online_metadata_requires_selected_media_even_when_inventory_misses_it(self):
        audio = self.data / "audio"
        audio.mkdir()
        actual_files = recovery.regular_files
        for index, (format_, suffix) in enumerate((("", ".wav"), ("opus", ".mp4"))):
            with self.subTest(format=format_):
                key = ("ab"[index]) * 24
                media = audio / (key + suffix)
                media.write_bytes(b"newly published fixture recording")
                metadata = audio / (key + ".json")
                metadata.write_text(json.dumps({"key": key, "format": format_}))
                def inventory(root, **kwargs):
                    files = actual_files(root, **kwargs)
                    return [path for path in files if path != media] if root == audio else files
                snapshot = self.root / f"online-{index}"
                with patch.object(recovery, "regular_files", side_effect=inventory):
                    manifest = recovery.backup_snapshot(self.data, snapshot, "f" * 64, online=True)
                self.assertEqual((snapshot / "audio" / media.name).read_bytes(), media.read_bytes())
                recovery.validate_payload(snapshot, manifest)

    def test_online_media_selection_uses_pinned_metadata_before_a_live_replacement(self):
        audio = self.data / "audio"
        audio.mkdir()
        key = "a" * 24
        metadata = audio / (key + ".json")
        metadata.write_text(json.dumps({"key": key, "format": "opus"}))
        media = audio / (key + ".mp4")
        media.write_bytes(b"published Opus fixture")
        actual_link = recovery.link_or_copy_audio
        def replace_after_pin(source, destination):
            actual_link(source, destination)
            if source == metadata:
                replacement = audio / ".render-replacement"
                replacement.write_text(json.dumps({"key": key}))
                replacement.replace(metadata)
        with patch.object(recovery, "link_or_copy_audio", side_effect=replace_after_pin):
            manifest = recovery.backup_snapshot(self.data, self.snapshot, "f" * 64, online=True)
        self.assertEqual(json.loads((self.snapshot / "audio" / metadata.name).read_text())["format"], "opus")
        self.assertEqual((self.snapshot / "audio" / media.name).read_bytes(), media.read_bytes())
        recovery.validate_payload(self.snapshot, manifest)

    def test_provider_key_remains_separate_from_database_and_audio_backups(self):
        secrets = self.root / "data-secrets"
        secrets.mkdir(mode=0o700)
        key = secrets / "provider-key"
        material = b"fixture-server-encryption-key-32!"
        key.write_bytes(material)
        key.chmod(0o600)
        recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        self.assertTrue(key.is_file())
        self.assertFalse((self.snapshot / "provider-key").exists())
        for path in recovery.regular_files(self.snapshot):
            self.assertNotIn(material, path.read_bytes())
        # A misplaced key must make a backup refuse rather than copy secrets.
        (self.data / "provider-key").write_bytes(material)
        with self.assertRaisesRegex(RuntimeError, "Unknown or linked data entry"):
            recovery.backup_snapshot(self.data, self.root / "unsafe-snapshot", "f" * 64)

    def test_default_digest_still_changes_for_empty_schema_additions(self):
        before = recovery.database_facts(self.data / recovery.DATABASE)
        with sqlite3.connect(self.data / recovery.DATABASE) as db:
            db.execute("CREATE TABLE new_empty(id TEXT)")
            db.execute("CREATE INDEX new_index ON segments(data)")
        after = recovery.database_facts(self.data / recovery.DATABASE)
        self.assertNotEqual(before["contents_sha256"], after["contents_sha256"])
        self.assertEqual(after["rows"], {"new_empty": 0, "segments": 1})

    def test_detailed_facts_include_exact_sql_and_implicit_indexes(self):
        objects = {
            "index": ("segments_data", "CREATE INDEX segments_data ON segments(data)"),
            "trigger": ("segments", "CREATE TRIGGER segments AFTER INSERT ON segments BEGIN SELECT 1; END"),
            "view": ("segment_view", "CREATE VIEW segment_view AS SELECT id FROM segments"),
        }
        with sqlite3.connect(self.data / recovery.DATABASE) as db:
            for _name, sql in objects.values():
                db.execute(sql)
        facts = recovery.database_facts(self.data / recovery.DATABASE, include_schema=True)
        self.assertEqual(facts["schema"]["table"]["segments"], "CREATE TABLE segments(id TEXT PRIMARY KEY, data TEXT NOT NULL)")
        for kind, (name, sql) in objects.items():
            self.assertEqual(facts["schema"][kind][name], sql)
        self.assertIsNone(facts["schema"]["index"]["sqlite_autoindex_segments_1"])
        self.assertEqual(facts["table_contents"]["segments"]["rows"], 1)
        self.assertNotIn("immutable preview transcript", json.dumps(facts))

    def test_table_hashes_are_deterministic_with_without_rowid_and_covering_indexes(self):
        paths = [self.root / "ordered.sqlite", self.root / "reversed.sqlite"]
        rows = [("A", None), ("a", b"\x00blob"), ("b", 1), ("b", 1.0),
                ("c", "text\x00tail"), ("d", 9223372036854775807),
                ("e", 1.2345678901234567), ("f", 1.2345678901234569)]
        without_rows = [(str(index), value) for index, (_key, value) in enumerate(rows)]
        for path, values, without_values in zip(paths, (rows, list(reversed(rows))),
                                                (without_rows, list(reversed(without_rows)))):
            with sqlite3.connect(path) as db:
                db.execute('CREATE TABLE "row""table"("key" TEXT COLLATE NOCASE, value)')
                db.execute('CREATE TABLE "without rowid"(id TEXT PRIMARY KEY, value) WITHOUT ROWID')
                db.executemany('INSERT INTO "row""table" VALUES(?, ?)', values)
                db.executemany('INSERT INTO "without rowid" VALUES(?, ?)', without_values)
        before = recovery.database_facts(paths[0], include_schema=True)
        reordered = recovery.database_facts(paths[1], include_schema=True)
        self.assertEqual(before["table_contents"], reordered["table_contents"])
        with sqlite3.connect(paths[0]) as db:
            db.execute('CREATE INDEX covering_rows ON "row""table"("key", value)')
            db.execute('CREATE INDEX covering_without_rowid ON "without rowid"(value, id)')
        after = recovery.database_facts(paths[0], include_schema=True)
        self.assertEqual(before["table_contents"], after["table_contents"])
        self.assertEqual(after["table_contents"]["without rowid"]["rows"], len(rows))
        with sqlite3.connect(paths[0]) as db:
            db.execute('UPDATE "without rowid" SET value=? WHERE id=?', ("changed", "4"))
        changed = recovery.database_facts(paths[0], include_schema=True)
        self.assertNotEqual(after["table_contents"]["without rowid"], changed["table_contents"]["without rowid"])

    def test_table_hashes_distinguish_storage_types_nul_suffixes_and_close_floats(self):
        path = self.data / recovery.DATABASE
        with sqlite3.connect(path) as db:
            db.execute("CREATE TABLE precise(value)")
        for original, changed in ((1, 1.0), (b"abc", "abc"), ("text\x00old", "text\x00new"),
                                  (1.2345678901234567, 1.2345678901234569)):
            with self.subTest(original=original, changed=changed):
                with sqlite3.connect(path) as db:
                    db.execute("DELETE FROM precise")
                    db.execute("INSERT INTO precise VALUES(?)", (original,))
                before = recovery.database_facts(path, include_schema=True)
                with sqlite3.connect(path) as db:
                    db.execute("UPDATE precise SET value=?", (changed,))
                after = recovery.database_facts(path, include_schema=True)
                self.assertNotEqual(before["table_contents"]["precise"], after["table_contents"]["precise"])

    def test_reverse_covering_index_cannot_reorder_distinct_signed_zero_values(self):
        path = self.data / recovery.DATABASE
        with sqlite3.connect(path) as db:
            db.execute("CREATE TABLE signed_zero(value)")
            db.executemany("INSERT INTO signed_zero VALUES(?)", [(-0.0,), (0.0,)])
            self.assertEqual([value.hex() for (value,) in db.execute("SELECT value FROM signed_zero ORDER BY rowid")],
                             [(-0.0).hex(), (0.0).hex()])
        before = recovery.database_facts(path, include_schema=True)
        with sqlite3.connect(path) as db:
            db.execute("CREATE INDEX zero_reverse ON signed_zero(typeof(value) DESC, value COLLATE BINARY DESC)")
        after = recovery.database_facts(path, include_schema=True)
        self.assertEqual(before["table_contents"], after["table_contents"])
        with sqlite3.connect(path) as db:
            db.execute("UPDATE signed_zero SET value=? WHERE rowid=1", (0.0,))
        changed = recovery.database_facts(path, include_schema=True)
        self.assertNotEqual(after["table_contents"]["signed_zero"], changed["table_contents"]["signed_zero"])

    def test_wal_snapshot_and_disaster_restore_preserve_displaced_writes(self):
        # An exited writer can leave committed WAL pages. Copying only the main
        # database loses them; SQLite's backup must include them.
        subprocess.run([sys.executable, "-c", "import os,sqlite3,sys; d=sqlite3.connect(sys.argv[1]); d.execute('PRAGMA journal_mode=WAL'); d.execute(\"INSERT INTO segments VALUES('wal', 'committed before writer exit')\"); d.commit(); os._exit(0)", str(self.data / recovery.DATABASE)], check=True)
        self.assertTrue((self.data / (recovery.DATABASE + "-wal")).is_file())
        audio = self.data / "audio"
        audio.mkdir()
        key = "a" * 24
        (audio / (key + ".json")).write_text(json.dumps({"key": key, "provider": {"name": "fixture"}}))
        (audio / (key + ".wav")).write_bytes(b"explicitly fixture bytes, not reviewed provider speech")
        with recovery.maintenance_lock(self.lock, self.data):
            manifest = recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        self.assertEqual(manifest["database"]["rows"]["segments"], 2)
        self.assertFalse((self.snapshot / (recovery.DATABASE + "-wal")).exists())
        with sqlite3.connect(self.data / recovery.DATABASE) as db:
            db.execute("INSERT INTO segments VALUES('newer', 'write after recovery point')")
        inode = self.lock.stat().st_ino
        with recovery.maintenance_lock(self.lock, self.data):
            displaced = recovery.restore_snapshot(self.data, self.snapshot)
            # A second operator cannot acquire a new lock inode after the swap.
            with self.lock.open("r+") as second:
                with self.assertRaises(BlockingIOError):
                    fcntl.flock(second, fcntl.LOCK_EX | fcntl.LOCK_NB)
        self.assertEqual(self.lock.stat().st_ino, inode)
        self.assertEqual(recovery.database_facts(self.data / recovery.DATABASE), manifest["database"])
        self.assertEqual(recovery.database_facts(displaced / recovery.DATABASE)["rows"]["segments"], 3)
        self.assertEqual((self.data / "audio" / (key + ".wav")).read_bytes(), (displaced / "audio" / (key + ".wav")).read_bytes())

    def test_service_lock_and_running_state_refuse_maintenance(self):
        with self.lock.open("r+") as service:
            fcntl.flock(service, fcntl.LOCK_SH)
            with self.assertRaisesRegex(RuntimeError, "holds the lock"):
                with recovery.maintenance_lock(self.lock, self.data):
                    self.fail("Maintenance entered while service held the lock")
        with patch("recovery.subprocess.run", return_value=subprocess.CompletedProcess([], 0, stdout="LoadState=loaded\nActiveState=active\nSubState=running\nMainPID=123\nControlPID=0\nControlGroup=/system.slice/finalfm.service\n")):
            with self.assertRaisesRegex(RuntimeError, "Stop the managed service"):
                recovery.check_service_stopped("finalfm.service")

    def test_restore_checks_legacy_and_both_slots_and_refuses_a_running_green_slot(self):
        seen = []
        def state(arguments, **_kwargs):
            unit = arguments[2]
            seen.append(unit)
            load = "not-found" if unit == "finalfm.service" else "loaded"
            active, substate, pid = ("active", "running", "42") if unit == "finalfm@green.service" else ("inactive", "dead", "0")
            return subprocess.CompletedProcess(arguments, 0, stdout=(
                f"LoadState={load}\nActiveState={active}\nSubState={substate}\nMainPID={pid}\nControlPID=0\nControlGroup=\n"))
        recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        arguments = ["recovery.py", "restore", "--service", "finalfm@blue.service", "--data", str(self.data),
                     "--lock", str(self.lock), "--snapshot", str(self.snapshot), "--accept-data-loss"]
        with patch.object(sys, "argv", arguments), patch.object(recovery.subprocess, "run", side_effect=state), \
                patch.object(recovery, "restore_snapshot") as restore, \
                self.assertRaisesRegex(RuntimeError, "Stop the managed service"):
            recovery.main()
        self.assertEqual(set(seen), {"finalfm.service", "finalfm@blue.service", "finalfm@green.service"})
        restore.assert_not_called()

    def test_missing_managed_unit_is_allowed_only_for_all_slot_shutdown_check(self):
        missing = "LoadState=not-found\nActiveState=inactive\nSubState=dead\nMainPID=0\nControlPID=0\nControlGroup=\n"
        with patch.object(recovery.subprocess, "run", return_value=subprocess.CompletedProcess([], 1, stdout=missing)):
            recovery.check_service_stopped("finalfm.service", allow_absent=True)
            with self.assertRaises(subprocess.CalledProcessError):
                recovery.check_service_stopped("finalfm.service")

    def test_corrupt_snapshot_refuses_before_replacing_data(self):
        recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        before = recovery.sha256(self.data / recovery.DATABASE)
        with (self.snapshot / recovery.DATABASE).open("ab") as changed:
            changed.write(b"unexpected bytes")
        with self.assertRaisesRegex(RuntimeError, "differ"):
            recovery.restore_snapshot(self.data, self.snapshot)
        self.assertEqual(recovery.sha256(self.data / recovery.DATABASE), before)
        self.assertEqual(list(self.root.glob("data.before-restore-*")), [])

    def test_unvoiced_publication_is_normal_but_lost_known_recording_refuses(self):
        recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        audio = self.data / "audio"
        audio.mkdir()
        (audio / ("b" * 24 + ".json")).write_text(json.dumps({"key": "b" * 24}))
        with self.assertRaisesRegex(RuntimeError, "incomplete"):
            recovery.backup_snapshot(self.data, self.root / "broken", "f" * 64)

    def test_mixed_recording_formats_restore_exact_media_and_metadata(self):
        audio = self.data / "audio"
        audio.mkdir()
        for key, format_, suffix in (("a" * 24, "", ".wav"), ("b" * 24, "opus", ".mp4"), ("c" * 24, "opus", ".mp4")):
            metadata = {"key": key}
            if format_:
                metadata["format"] = format_
            (audio / (key + ".json")).write_text(json.dumps(metadata))
            (audio / (key + suffix)).write_bytes(b"synthetic media fixture: " + suffix.encode())
        # Both media files are retained byte-for-byte when metadata selects Opus.
        (audio / ("b" * 24 + ".wav")).write_bytes(b"retained historical WAV fixture")
        for online in (False, True):
            with self.subTest(online=online):
                snapshot = self.root / f"mixed-{online}"
                manifest = recovery.backup_snapshot(self.data, snapshot, "f" * 64, online=online)
                clone = self.root / f"clone-{online}"
                clone.mkdir()
                recovery.restore_snapshot(clone, snapshot)
                self.assertEqual({p.name: p.read_bytes() for p in (clone / "audio").iterdir()},
                                 {p.name: p.read_bytes() for p in audio.iterdir()})
                recovery.validate_payload(clone, manifest)

    def test_unknown_format_and_missing_selected_media_refuse_backup(self):
        audio = self.data / "audio"
        audio.mkdir()
        key = "a" * 24
        for index, format_ in enumerate(("mp3", None, 1, [], {})):
            with self.subTest(format=format_):
                (audio / (key + ".json")).write_text(json.dumps({"key": key, "format": format_}))
                (audio / (key + ".wav")).write_bytes(b"wrong-format fixture")
                with self.assertRaisesRegex(RuntimeError, "format"):
                    recovery.backup_snapshot(self.data, self.root / f"invalid-{index}", "f" * 64)
        (audio / (key + ".json")).write_text(json.dumps({"key": key, "format": "opus"}))
        with self.assertRaisesRegex(RuntimeError, "incomplete"):
            recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)

    def test_replaced_path_lock_and_symlink_media_refuse(self):
        internal_lock = self.data / "lock"
        internal_lock.touch()
        with self.assertRaisesRegex(RuntimeError, "outside"):
            with recovery.maintenance_lock(internal_lock, self.data):
                self.fail("Used an unsafe coordination path")
        internal_lock.unlink()
        (self.data / "audio").symlink_to(self.root)
        with self.assertRaisesRegex(RuntimeError, "linked"):
            recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)

    def test_restore_after_storage_loss_allows_a_provisioned_empty_directory(self):
        manifest = recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        replacement = self.root / "replacement"
        replacement.mkdir()
        with recovery.maintenance_lock(self.lock, replacement):
            displaced = recovery.restore_snapshot(replacement, self.snapshot)
        self.assertEqual(list(displaced.iterdir()), [])
        self.assertEqual(recovery.database_facts(replacement / recovery.DATABASE), manifest["database"])

    def test_restore_cli_requires_explicit_loss_acknowledgement(self):
        recovery.backup_snapshot(self.data, self.snapshot, "f" * 64)
        before = recovery.sha256(self.data / recovery.DATABASE)
        command = [sys.executable, str(Path(recovery.__file__)), "restore", "--service", "finalfm.service", "--data", str(self.data), "--lock", str(self.lock), "--snapshot", str(self.snapshot)]
        result = subprocess.run(command, capture_output=True, text=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("requires --accept-data-loss", result.stderr)
        self.assertEqual(recovery.sha256(self.data / recovery.DATABASE), before)


if __name__ == "__main__":
    unittest.main()
