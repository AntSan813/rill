#!/usr/bin/env python3
"""Installed root-only, no-argument, bounded read-only database query command."""

import base64
from contextlib import closing
import json
import math
import os
import resource
import signal
import sqlite3
import sys
import time

from operator_db import Paths, Refusal, begin_snapshot, open_source, require, require_source_path


ROOT_UID = 0
QUERY_SECONDS = 10
ROW_LIMIT = 1000
MEMORY_BYTES = 256 * 1024 * 1024
PROGRESS_STEPS = 1000
ALLOWED_ACTIONS = {sqlite3.SQLITE_SELECT, sqlite3.SQLITE_READ,
                   sqlite3.SQLITE_FUNCTION, sqlite3.SQLITE_RECURSIVE}
BLOCKED_FUNCTIONS = {"load_extension"}
TIME_LIMIT = "Database query exceeded its time limit"


def limit_process_memory():
    # A progress handler cannot preempt one SQLite built-in allocation. Bound
    # this process before reading stdin as well as executing any supplied SQL.
    inherited = resource.getrlimit(resource.RLIMIT_AS)
    ceiling = min([MEMORY_BYTES] + [value for value in inherited if value != resource.RLIM_INFINITY])
    resource.setrlimit(resource.RLIMIT_AS, (ceiling, ceiling))


def json_value(value):
    # Preserve binary data without producing invalid JSON or assuming UTF-8.
    if isinstance(value, bytes):
        return {"base64": base64.b64encode(value).decode("ascii")}
    require(not isinstance(value, float) or math.isfinite(value),
            "Query result contains a non-finite number")
    return value


def execute_read(source, statement, deadline):
    denied = selected = False

    def authorize(action, _first, second, _database, _origin):
        nonlocal denied, selected
        if action == sqlite3.SQLITE_SELECT:
            selected = True
        allowed = action in ALLOWED_ACTIONS and not (
            action == sqlite3.SQLITE_FUNCTION and (second or "").casefold() in BLOCKED_FUNCTIONS)
        denied |= not allowed
        return sqlite3.SQLITE_OK if allowed else sqlite3.SQLITE_DENY

    def expired():
        return time.monotonic() >= deadline

    source.set_authorizer(authorize)
    source.set_progress_handler(lambda: int(expired()), PROGRESS_STEPS)
    try:
        require(not expired(), TIME_LIMIT)
        # execute(), unlike executescript(), delegates single-statement parsing
        # to SQLite/Python and refuses any second statement before execution.
        with closing(source.execute(statement)) as cursor:
            require(selected and cursor.description is not None,
                    "Supply exactly one read statement")
            columns = [item[0] for item in cursor.description]
            rows = []
            truncated = False
            for row in cursor:
                require(not expired(), TIME_LIMIT)
                if len(rows) == ROW_LIMIT:
                    truncated = True
                    break
                rows.append([json_value(value) for value in row])
            require(not expired(), TIME_LIMIT)
            return {"columns": columns, "rows": rows, "truncated": truncated}
    except (sqlite3.Error, sqlite3.Warning) as error:
        if denied:
            raise Refusal("SQL statement is not permitted") from error
        if expired():
            raise Refusal(TIME_LIMIT) from error
        if isinstance(error, (sqlite3.ProgrammingError, sqlite3.Warning)):
            raise Refusal("Supply exactly one read statement") from error
        # SQLite errors may include SQL, stored content or filesystem paths.
        raise Refusal("Database query failed") from error
    finally:
        # Python 3.10 accepts None but installs a denying callback; explicit
        # removal by None is only supported by Python 3.11 and later. No user
        # SQL runs after this point; the owning query immediately closes it.
        source.set_authorizer(lambda *_args: sqlite3.SQLITE_OK)
        source.set_progress_handler(None, 0)


def query(paths, statement):
    require(os.geteuid() == ROOT_UID,
            "Run the installed script as root via sudo, without arguments")
    require_source_path(paths.database)
    started = time.monotonic()
    with closing(open_source(paths.database)) as source:
        begin_snapshot(source)
        result = execute_read(source, statement, started + QUERY_SECONDS)
    result["elapsed_ms"] = round((time.monotonic() - started) * 1000, 3)
    return result


def interrupted(_signal, _frame):
    raise Refusal("Database query canceled")


def main():
    try:
        require(len(sys.argv) == 1 and os.geteuid() == ROOT_UID,
                "Run the installed script as root via sudo, without arguments")
        os.umask(0o077)
        signal.signal(signal.SIGTERM, interrupted)
        signal.signal(signal.SIGINT, interrupted)
        limit_process_memory()
        print(json.dumps(query(Paths(), sys.stdin.read()), allow_nan=False))
    except Exception as error:
        message = str(error) if isinstance(error, Refusal) else "Database query failed (" + type(error).__name__ + ")"
        print(message, file=sys.stderr)
        raise SystemExit(1)


if __name__ == "__main__":
    main()
