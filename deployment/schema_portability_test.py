import re
import sqlite3
import unittest

from export_editorial_test import ROOT, create_statements


BANNED = set("""julianday datetime date time strftime unixepoch timediff
random randomblob changes total_changes last_insert_rowid current_timestamp current_date current_time
sqlite_version sqlite_source_id sqlite_compileoption_get sqlite_compileoption_used load_extension""".split())
TOKENS = re.compile(r"'(?:(?:'')|[^'])*'|--[^\n]*|/\*.*?\*/|\"(?:\"\"|[^\"])*\"|`(?:``|[^`])*`|\[[^\]]*\]|[a-zA-Z_][a-zA-Z_0-9]*|[^\s]", re.S)


def unstable_functions(statement, registered=()):
    # Tokenize before checking names: literals/comments and quoted columns are
    # not clock keywords. Quoting a function call still invokes that function.
    tokens = [token.lower() for token in TOKENS.findall(statement)
              if not token.startswith(("'", "--", "/*"))]
    declarations = set()
    def object_name(index):
        declarations.add(index)
        if index + 1 < len(tokens) and tokens[index + 1] == ".":
            declarations.add(index + 2)
            return index + 3
        return index + 1
    # Only the CREATE prefix declares an object (and ON a table for indexes).
    # An ON in a view's JOIN condition introduces an expression instead.
    position = 1
    while position < len(tokens) and tokens[position] in {"temp", "temporary", "unique", "virtual"}:
        position += 1
    if tokens[:1] == ["create"] and position < len(tokens) and tokens[position] in {"table", "index", "view", "trigger"}:
        kind = tokens[position]
        position += 1
        if tokens[position:position + 3] == ["if", "not", "exists"]:
            position += 3
        position = object_name(position)
        if kind == "index" and tokens[position:position + 1] == ["on"]:
            object_name(position + 1)
    violations = []
    for index, token in enumerate(tokens):
        quoted = token.startswith(('"', '`', '['))
        name = token[1:-1].replace(token[0] * 2, token[0]) if quoted else token
        call = index + 1 < len(tokens) and tokens[index + 1] == "("
        if name in BANNED | set(registered) and index not in declarations and (call or not quoted and name.startswith("current_")):
            violations.append(name)
    return violations


def create_indexes():
    for path in sorted((ROOT / "internal/store").glob("*.go")):
        if not path.name.endswith("_test.go"):
            for match in re.finditer(r"CREATE (?:UNIQUE )?INDEX (?:IF NOT EXISTS )?(\w+)\s+ON\s+\w+\s*\(.*?(?=;|`)", path.read_text(), re.S):
                yield path.name, match[1], match[0]


class SchemaPortabilityTests(unittest.TestCase):
    def test_go_indexes_with_host_sqlite(self):
        with sqlite3.connect(":memory:") as db:
            db.executescript((ROOT / "internal/store/testdata/player_styles_main.sql").read_text())
            existing = {name for (name,) in db.execute("SELECT name FROM sqlite_master WHERE type='table'")}
            for name, statement in create_statements().items():
                if name not in existing:
                    db.execute(statement)
            # Older host Python builds expose JSON1 extraction as an extension.
            registered = {row[0].lower() for row in db.execute("PRAGMA function_list")
                          if (not row[1] and row[0].lower() not in {"json_extract", "json_type"})
                          or row[2] == "s" and not row[5] & 0x800}
            indexes = list(create_indexes())
            self.assertGreater(len(indexes), 20)
            # The October 18, 2026 report_capture_checked_at index passed on the
            # dev machine and failed on host SQLite 3.45.1. The ban, rather than
            # this machine's integrity result, protects cross-version recovery.
            for path, name, statement in indexes:
                with self.subTest(path=path, index=name):
                    self.assertEqual(unstable_functions(statement, registered), [])
                    db.execute(statement)
            self.assertEqual(db.execute("PRAGMA integrity_check").fetchall(), [("ok",)])

    def test_old_index_and_all_banned_functions_are_rejected(self):
        old_index = """CREATE INDEX report_capture_checked_at
ON report_versions(julianday(json_extract(data,'$.fuller_evidence.checked_at')))
WHERE json_type(data,'$.fuller_evidence')='object'"""
        self.assertEqual(unstable_functions(old_index), ["julianday"])
        for function in sorted(BANNED):
            with self.subTest(function=function):
                self.assertEqual(unstable_functions(f"CREATE INDEX bad ON reports({function}(value))"), [function])
        self.assertEqual(unstable_functions("CREATE VIEW clock AS SELECT CURRENT_TIMESTAMP"), ["current_timestamp"])
        self.assertEqual(unstable_functions('CREATE INDEX bad ON reports("julianday"(value))'), ["julianday"])
        self.assertEqual(unstable_functions("""CREATE VIEW clock AS SELECT "current_timestamp",
CURRENT_DATE, CURRENT_TIME, random /* comment */ (), 'date()'"""),
                         ["current_date", "current_time", "random"])
        self.assertEqual(unstable_functions("CREATE INDEX bad ON reports(application_clock(value))", {"application_clock"}), ["application_clock"])
        self.assertEqual(unstable_functions("""CREATE INDEX safe ON reports(json_extract(data,'$.date(random())'))
WHERE json_type(data,'$.capture')='object' /* time() */ -- datetime()
"""), [])

    def test_quoted_identifiers_and_literals_are_not_functions(self):
        for statement in (
            'CREATE TABLE safe("current_timestamp" TEXT, "date" TEXT)',
            'CREATE INDEX safe ON reports(`current_date`, [current_time])',
            'CREATE TABLE "current_timestamp"("random" TEXT)',
            'CREATE TABLE IF NOT EXISTS main."current_timestamp"("date" TEXT)',
            'CREATE INDEX "random" ON "date"("current_timestamp")',
            '''CREATE VIEW safe AS SELECT 'it''s current_timestamp random()',
"escaped""current_date", `escaped``current_time` /* current_timestamp */ -- random()
''',
        ):
            with self.subTest(statement=statement):
                self.assertEqual(unstable_functions(statement, {"application_clock"}), [])

    def test_quoted_function_calls_remain_guarded(self):
        for name in ("julianday", "current_timestamp", "application_clock"):
            for quoted in ('"' + name + '"', '`' + name + '`', '[' + name + ']'):
                with self.subTest(quoted=quoted):
                    self.assertEqual(unstable_functions(f"CREATE VIEW bad AS SELECT {quoted} /* comment */ (value)",
                                                       {"application_clock"}), [name])

    def test_view_join_functions_remain_guarded(self):
        for expression in ('random()', '"random"()'):
            with self.subTest(expression=expression):
                self.assertEqual(unstable_functions("CREATE VIEW bad AS SELECT a.value FROM reports a "
                                                   "JOIN reports b ON " + expression + " > 0"), ["random"])
