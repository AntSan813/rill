"""Shared fixed-path, read-only database boundary for installed operator tools."""

from dataclasses import dataclass
from pathlib import Path
import sqlite3


@dataclass(frozen=True)
class Paths:
    # Same fixed DATA / recovery.DATABASE location as promote.py.
    database: Path = Path("/var/lib/finalfm/finalfm.sqlite")
    exports: Path = Path("/var/lib/finalfm-export")


class Refusal(RuntimeError):
    pass


def require(value, message):
    if not value:
        raise Refusal(message)


def require_source_path(database):
    require(database.is_file() and not database.is_symlink() and not database.parent.is_symlink(),
            "Live database is missing or linked")


def open_source(database):
    source = sqlite3.connect(database.resolve().as_uri() + "?mode=ro", uri=True, timeout=0.1)
    try:
        source.execute("PRAGMA query_only=ON")
        source.execute("PRAGMA trusted_schema=OFF")
        return source
    except BaseException:
        source.close()
        raise


def begin_snapshot(source):
    require(source.execute("PRAGMA journal_mode").fetchone()[0] == "wal",
            "Live database must use WAL for a nonblocking snapshot")
    source.execute("BEGIN")
    # BEGIN is deferred: an actual read pins the snapshot before user SQL runs.
    source.execute("SELECT 1 FROM sqlite_schema LIMIT 1").fetchall()
