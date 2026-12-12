from contextlib import ExitStack, closing, redirect_stderr, redirect_stdout
import hashlib
import io
from itertools import chain, repeat
import json
import os
from pathlib import Path
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

import db_query as q
import operator_db as db


class DatabaseQueryTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.paths = q.Paths(self.root / "live.sqlite", self.root / "exports")
        self.stack.enter_context(patch.object(q, "ROOT_UID", os.getuid()))
        self.writer = self.stack.enter_context(closing(sqlite3.connect(self.paths.database, timeout=0.1)))
        self.writer.execute("PRAGMA journal_mode=WAL")
        self.writer.execute("CREATE TABLE items(id INTEGER PRIMARY KEY, value TEXT)")
        self.writer.executemany("INSERT INTO items(value) VALUES(?)", (("value " + str(i),) for i in range(1002)))
        self.writer.commit()
        self.writer.execute("PRAGMA wal_checkpoint(TRUNCATE)")

    def run_query(self, statement):
        return q.query(self.paths, statement)

    def main_result(self, statement, error=False):
        stdout, stderr = io.StringIO(), io.StringIO()
        with patch.object(q, "Paths", return_value=self.paths), patch.object(q.os, "umask"), patch.object(q.signal, "signal"), patch.object(q, "limit_process_memory"), patch.object(sys, "argv", ["db-query.py"]), patch.object(sys, "stdin", io.StringIO(statement)), redirect_stdout(stdout), redirect_stderr(stderr):
            if error:
                with self.assertRaises(SystemExit) as stopped:
                    q.main()
                self.assertEqual(stopped.exception.code, 1)
                self.assertEqual(stdout.getvalue(), "")
            else:
                q.main()
                self.assertEqual(stderr.getvalue(), "")
        return stdout.getvalue(), stderr.getvalue()

    def test_selects_joins_ctes_functions_and_json(self):
        result = self.run_query("/* one statement */ WITH chosen AS (SELECT id, value FROM items WHERE id<=2) SELECT a.id, upper(a.value) AS title, b.id, NULL AS missing, 0.5 AS ratio FROM chosen a JOIN chosen b ON a.id=b.id ORDER BY a.id;")
        self.assertEqual(result["columns"], ["id", "title", "id", "missing", "ratio"])
        self.assertEqual(result["rows"], [[1, "VALUE 0", 1, None, 0.5], [2, "VALUE 1", 2, None, 0.5]])
        self.assertIs(result["truncated"], False)
        self.assertGreaterEqual(result["elapsed_ms"], 0)
        self.assertEqual(set(result), {"columns", "rows", "truncated", "elapsed_ms"})
        recursive = self.run_query("WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<3) SELECT sum(x) AS total FROM n")
        self.assertEqual(recursive["rows"], [[6]])
        self.assertEqual(self.run_query("SELECT x'00ff' AS binary")["rows"], [[{"base64": "AP8="}]])
        output, _ = self.main_result("SELECT id FROM items WHERE id=1")
        self.assertEqual(len(output.splitlines()), 1)
        self.assertEqual(json.loads(output)["rows"], [[1]])

    def test_authorizer_blocks_mutations_on_a_writable_connection(self):
        # Neither mode=ro nor query_only can hide an absent authorizer here.
        self.writer.execute("PRAGMA query_only=OFF")
        cases = [
            "INSERT INTO items(value) VALUES('changed')",
            "WITH chosen AS (SELECT 1) INSERT INTO items(value) SELECT * FROM chosen",
            "UPDATE items SET value='changed'",
            "DELETE FROM items",
            "CREATE TABLE injected(value TEXT)",
            "CREATE INDEX injected ON items(value)",
            "DROP TABLE items",
            "ALTER TABLE items RENAME TO changed",
            "ATTACH DATABASE ':memory:' AS injected",
            "DETACH DATABASE main",
            "PRAGMA user_version=99",
            "PRAGMA query_only=OFF",
            "PRAGMA writable_schema=ON",
            "PRAGMA trusted_schema=ON",
            "PRAGMA table_info(items)",
            "VACUUM",
            "BEGIN", "COMMIT", "ROLLBACK", "SAVEPOINT injected",
            "EXPLAIN DELETE FROM items",
        ]
        for statement in cases:
            with self.subTest(statement=statement):
                with closing(sqlite3.connect(":memory:", isolation_level=None)) as source:
                    source.execute("CREATE TABLE items(id INTEGER PRIMARY KEY, value TEXT)")
                    source.execute("INSERT INTO items(value) VALUES('original')")
                    with self.assertRaisesRegex(q.Refusal, "SQL statement is not permitted"):
                        q.execute_read(source, statement, float("inf"))
        self.assertEqual(self.writer.execute("SELECT count(*) FROM items").fetchone(), (1002,))
        self.assertEqual(self.writer.execute("PRAGMA user_version").fetchone(), (0,))
        self.assertEqual([r[1] for r in self.writer.execute("PRAGMA database_list")], ["main"])
        self.assertEqual(self.writer.execute("PRAGMA query_only").fetchone(), (0,))

    def test_authorizer_blocks_extension_function_before_invocation(self):
        # A replacement with no external library dependency proves denial comes
        # from our authorizer, independently of SQLite's disabled extensions.
        called = []
        self.writer.create_function("load_extension", 1, lambda name: called.append(name))
        for spelling in ("load_extension", "LOAD_EXTENSION", "LoAd_ExTeNsIoN"):
            with self.subTest(spelling=spelling):
                with self.assertRaisesRegex(q.Refusal, "SQL statement is not permitted"):
                    q.execute_read(self.writer, f"SELECT {spelling}('fictional-library')", float("inf"))
                self.assertEqual(called, [])

    def test_one_statement_and_empty_input_refuse(self):
        for statement in ("SELECT 1; SELECT 2", "SELECT ';' AS text; SELECT 2", "", " -- comment only\n /* still empty */ ", ";"):
            with self.subTest(statement=statement):
                _, stderr = self.main_result(statement, error=True)
                self.assertEqual(stderr, "Supply exactly one read statement\n")
        self.assertEqual(self.run_query("SELECT ';' AS text; -- trailing comment")["rows"], [[";"]])

    def test_default_row_limit_and_exact_truncation_flag(self):
        result = self.run_query("SELECT id FROM items ORDER BY id")
        self.assertEqual(len(result["rows"]), 1000)
        self.assertEqual(result["rows"][0], [1])
        self.assertEqual(result["rows"][-1], [1000])
        self.assertIs(result["truncated"], True)
        self.assertIs(self.run_query("SELECT id FROM items LIMIT 1000")["truncated"], False)
        self.assertEqual(self.run_query("SELECT id FROM items WHERE 0")["rows"], [])
        self.assertIs(self.run_query("SELECT id FROM items WHERE 0")["truncated"], False)

    def test_deadline_interrupts_sqlite_before_expensive_query_finishes(self):
        called = []
        original = q.open_source

        def with_counter(path):
            source = original(path)
            source.create_function("tick", 1, lambda value: called.append(value) or value)
            return source

        # Finite even with the boundary removed; distinguish interrupted work
        # from a deadline check that only runs after doing all the work.
        clock = chain([0, 0], repeat(20))
        with patch.object(q, "open_source", side_effect=with_counter), patch.object(q.time, "monotonic", side_effect=clock):
            with self.assertRaisesRegex(q.Refusal, "time limit"):
                self.run_query("WITH RECURSIVE n(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM n WHERE x<10000) SELECT sum(tick(x)) FROM n")
        self.assertGreater(len(called), 0)
        self.assertLess(len(called), 500)

    def test_live_database_and_wal_are_unchanged(self):
        def hashes():
            return {path.name: hashlib.sha256(path.read_bytes()).hexdigest()
                    for path in (self.paths.database, self.paths.database.with_name("live.sqlite-wal"))}

        before = hashes()
        self.run_query("SELECT id, value FROM items")
        for statement in ("UPDATE items SET value='changed'", "PRAGMA user_version=99", "ATTACH ':memory:' AS injected"):
            with self.assertRaises(q.Refusal):
                self.run_query(statement)
        self.assertEqual(hashes(), before)

    def test_open_source_enforces_both_read_only_guards(self):
        with closing(q.open_source(self.paths.database)) as source:
            self.assertEqual(source.execute("PRAGMA query_only").fetchone(), (1,))
            with self.assertRaises(sqlite3.OperationalError):
                source.execute("UPDATE items SET value='changed'")
            source.execute("PRAGMA query_only=OFF")
            with self.assertRaises(sqlite3.OperationalError):
                source.execute("UPDATE items SET value='changed'")

    def test_trusted_schema_is_disabled(self):
        self.writer.execute("CREATE VIEW unsafe AS SELECT hostile(value) AS value FROM items")
        self.writer.commit()
        called = []
        with closing(q.open_source(self.paths.database)) as source:
            source.create_function("hostile", 1, lambda value: called.append(value) or value)
            self.assertEqual(source.execute("PRAGMA trusted_schema").fetchone(), (0,))
            with self.assertRaisesRegex(q.Refusal, "Database query failed"):
                q.execute_read(source, "SELECT value FROM unsafe", float("inf"))
        self.assertEqual(called, [])

    def test_wal_snapshot_is_consistent_and_allows_writer(self):
        original = q.execute_read

        def concurrent_write(source, statement, deadline):
            self.writer.execute("UPDATE items SET value='new value' WHERE id=1")
            self.writer.commit()  # Busy timeout is 0.1s; a write lock fails this.
            return original(source, statement, deadline)

        with patch.object(q, "execute_read", side_effect=concurrent_write):
            result = self.run_query("SELECT value FROM items WHERE id=1")
        self.assertEqual(result["rows"], [["value 0"]])
        self.assertEqual(self.writer.execute("SELECT value FROM items WHERE id=1").fetchone(), ("new value",))

    def test_non_wal_database_refuses(self):
        self.writer.execute("PRAGMA journal_mode=DELETE")
        with self.assertRaisesRegex(q.Refusal, "must use WAL"):
            self.run_query("SELECT 1")

    def test_missing_or_linked_database_refuses_without_creation(self):
        original = self.paths.database
        for path in (self.root / "missing.sqlite", self.root / "alias.sqlite", self.root / "alias-dir" / "live.sqlite"):
            if path.name == "alias.sqlite":
                path.symlink_to(original)
            if path.parent.name == "alias-dir":
                path.parent.symlink_to(self.root, target_is_directory=True)
            self.paths = q.Paths(path)
            with self.subTest(path=path):
                _, stderr = self.main_result("SELECT 1", error=True)
                self.assertEqual(stderr, "Live database is missing or linked\n")
        self.assertFalse((self.root / "missing.sqlite").exists())

    def test_root_and_no_argument_cli(self):
        for uid, argv in ((os.getuid() + 1, ["db-query.py"]), (os.getuid(), ["db-query.py", "/tmp/redirect.sqlite"]), (os.getuid(), ["db-query.py", "--help"])):
            with self.subTest(uid=uid, argv=argv), patch.object(q.os, "geteuid", return_value=uid), patch.object(sys, "argv", argv), patch.object(q, "query", return_value={}) as run, patch.object(q, "limit_process_memory"), patch.object(sys, "stdin", io.StringIO("SELECT 1")), redirect_stdout(io.StringIO()), redirect_stderr(io.StringIO()):
                with self.assertRaises(SystemExit):
                    q.main()
                run.assert_not_called()

    def test_query_function_also_requires_root(self):
        with patch.object(q.os, "geteuid", return_value=os.getuid() + 1):
            with self.assertRaisesRegex(q.Refusal, "Run the installed script"):
                self.run_query("SELECT 1")

    def test_errors_never_echo_sql_or_stored_content(self):
        secret = "fictional-private-content"
        _, stderr = self.main_result("SELECT * FROM " + secret, error=True)
        self.assertEqual(stderr, "Database query failed\n")
        with patch.object(q, "query", side_effect=OSError(secret)):
            _, stderr = self.main_result("SELECT 1", error=True)
        self.assertEqual(stderr, "Database query failed (OSError)\n")

    def test_nonfinite_number_refuses_instead_of_printing_invalid_json(self):
        with self.assertRaisesRegex(q.Refusal, "non-finite"):
            self.run_query("SELECT 1e999")

    def test_cancellation_refuses(self):
        with self.assertRaisesRegex(q.Refusal, "canceled"):
            q.interrupted(None, None)

    def test_memory_ceiling_preserves_stricter_inherited_limits(self):
        mib = 1024 * 1024
        for inherited, expected in (((-1, -1), 256 * mib), ((128 * mib, -1), 128 * mib), ((128 * mib, 192 * mib), 128 * mib), ((512 * mib, 512 * mib), 256 * mib)):
            with self.subTest(inherited=inherited), patch.object(q.resource, "getrlimit", return_value=inherited), patch.object(q.resource, "setrlimit") as limit:
                q.limit_process_memory()
                limit.assert_called_once_with(q.resource.RLIMIT_AS, (expected, expected))

    def test_cli_caps_memory_before_reading_sql(self):
        with patch.object(q.resource, "getrlimit", return_value=(-1, -1)), patch.object(q.resource, "setrlimit") as limit:
            class Input:
                def read(_self):
                    limit.assert_called_once_with(q.resource.RLIMIT_AS, (256 * 1024 * 1024, 256 * 1024 * 1024))
                    return "SELECT 1"

            with patch.object(q, "Paths", return_value=self.paths), patch.object(sys, "argv", ["db-query.py"]), patch.object(sys, "stdin", Input()), patch.object(q.os, "umask"), patch.object(q.signal, "signal"), redirect_stdout(io.StringIO()), redirect_stderr(io.StringIO()):
                try:
                    q.main()
                except SystemExit:
                    self.fail("CLI did not apply the memory limit before reading SQL")

    def test_builtin_allocation_obeys_real_process_memory_ceiling(self):
        # A separate process keeps the test runner's own limit unchanged. Use a
        # smaller injectable cap and only return a scalar, even if it regresses.
        script = "\n".join([
            "import os, sys",
            "sys.path.insert(0, sys.argv.pop(1))",
            "import db_query as q",
            "from pathlib import Path",
            "database = Path(sys.argv.pop(1))",
            "q.Paths = lambda: type('Paths', (), {'database': database})()",
            "q.ROOT_UID = os.geteuid()",
            "q.MEMORY_BYTES = 64 * 1024 * 1024",
            "q.main()",
        ])
        result = subprocess.run([sys.executable, "-c", script, str(Path(__file__).parent), str(self.paths.database)],
                                input="SELECT length(randomblob(128*1024*1024))", text=True,
                                capture_output=True, timeout=5)
        self.assertEqual(result.returncode, 1)
        self.assertEqual(result.stdout, "")
        self.assertEqual(result.stderr, "Database query failed (MemoryError)\n")


class NegativeControlTests(unittest.TestCase):
    def test_security_boundary_removals_are_detected(self):
        require = q.require

        def omit_refusal(prefix):
            return lambda value, message: None if message.startswith(prefix) else require(value, message)

        connect = db.sqlite3.connect

        def writable_connection(address, **options):
            return connect(str(address).replace("?mode=ro", "?mode=rw"), **options)

        class WithoutQueryOnly(sqlite3.Connection):
            def execute(self, sql, *args, **kwargs):
                if sql == "PRAGMA query_only=ON":
                    sql = "PRAGMA query_only=OFF"
                return super().execute(sql, *args, **kwargs)

        class WithoutTrustedSchema(sqlite3.Connection):
            def execute(self, sql, *args, **kwargs):
                if sql == "PRAGMA trusted_schema=OFF":
                    sql = "PRAGMA trusted_schema=ON"
                return super().execute(sql, *args, **kwargs)

        class WithoutAuthorizer(sqlite3.Connection):
            def set_authorizer(self, authorizer):
                return super().set_authorizer(lambda *_args: sqlite3.SQLITE_OK)

        class WithoutSingleStatement(sqlite3.Connection):
            def execute(self, sql, *args, **kwargs):
                if sql.startswith("SELECT 1; SELECT 2"):
                    sql = "SELECT 1"
                return super().execute(sql, *args, **kwargs)

        def with_factory(factory):
            return patch.object(sqlite3, "connect", side_effect=lambda *args, **kwargs: connect(*args, **dict(kwargs, factory=factory)))

        mutations = [
            ("authorizer action guard", "test_authorizer_blocks_mutations_on_a_writable_connection", with_factory(WithoutAuthorizer)),
            ("extension function guard", "test_authorizer_blocks_extension_function_before_invocation", patch.object(q, "BLOCKED_FUNCTIONS", set())),
            ("single-statement parser", "test_one_statement_and_empty_input_refuse", with_factory(WithoutSingleStatement)),
            ("read statement guard", "test_one_statement_and_empty_input_refuse", patch.object(q, "require", side_effect=omit_refusal("Supply exactly one"))),
            ("row limit", "test_default_row_limit_and_exact_truncation_flag", patch.object(q, "ROW_LIMIT", 10000)),
            ("progress interruption", "test_deadline_interrupts_sqlite_before_expensive_query_finishes", patch.object(q, "PROGRESS_STEPS", 10**9)),
            ("mode=ro", "test_open_source_enforces_both_read_only_guards", patch.object(db.sqlite3, "connect", side_effect=writable_connection)),
            ("query_only", "test_open_source_enforces_both_read_only_guards", with_factory(WithoutQueryOnly)),
            ("trusted_schema", "test_trusted_schema_is_disabled", with_factory(WithoutTrustedSchema)),
            ("snapshot", "test_wal_snapshot_is_consistent_and_allows_writer", patch.object(q, "begin_snapshot")),
            ("WAL requirement", "test_non_wal_database_refuses", patch.object(db, "require", side_effect=omit_refusal("Live database must use WAL"))),
            ("source path", "test_missing_or_linked_database_refuses_without_creation", patch.object(q, "require_source_path")),
            ("CLI authorization", "test_root_and_no_argument_cli", patch.object(q, "require", side_effect=omit_refusal("Run the installed"))),
            ("query authorization", "test_query_function_also_requires_root", patch.object(q, "require", side_effect=omit_refusal("Run the installed"))),
            ("non-finite JSON", "test_nonfinite_number_refuses_instead_of_printing_invalid_json", patch.object(q, "require", side_effect=omit_refusal("Query result contains"))),
            ("binary JSON", "test_selects_joins_ctes_functions_and_json", patch.object(q, "json_value", side_effect=lambda value: value)),
            ("cancellation", "test_cancellation_refuses", patch.object(q, "interrupted")),
            ("memory ceiling", "test_memory_ceiling_preserves_stricter_inherited_limits", patch.object(q, "MEMORY_BYTES", 512 * 1024 * 1024)),
            ("memory before stdin", "test_cli_caps_memory_before_reading_sql", patch.object(q, "limit_process_memory")),
            ("exception sanitization", "test_errors_never_echo_sql_or_stored_content", patch.object(q, "Refusal", Exception)),
        ]
        for name, test, mutation in mutations:
            with self.subTest(protection=name):
                result = unittest.TestResult()
                with mutation:
                    DatabaseQueryTests(test).run(result)
                self.assertEqual(result.testsRun, 1)
                self.assertEqual(result.errors, [], result.errors)
                self.assertGreaterEqual(len(result.failures), 1, "Negative control survived: " + name)


if __name__ == "__main__":
    unittest.main()
