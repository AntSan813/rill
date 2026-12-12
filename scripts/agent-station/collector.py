#!/usr/bin/env python3
"""Prepare explicitly selected Codex records for a private, reviewed station."""

import argparse
from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request


VERSION = 1
MAX_FILE_BYTES = 64 * 1024 * 1024
MAX_RECORD_BYTES = 256 * 1024
MAX_LOCAL_UPDATE_CHARS = 16000
MAX_STATE_BYTES = 16 * 1024 * 1024
MAX_PENDING = 512
MAX_BODY_BYTES = 256 * 1024
MAX_REPORTS = 32
IDENTIFIER = re.compile(r"[A-Za-z0-9][A-Za-z0-9_.:-]{0,159}\Z")
HASH = re.compile(r"[a-f0-9]{64}\Z")
INGESTION_TOKEN = re.compile(r"ffagent_[A-Za-z0-9_-]{43}\Z")
LOCAL_PATH = re.compile(r"/(?:home|users|tmp|var|root|private|mnt|media)/|[A-Z]:[\\/]|~/", re.IGNORECASE)
KINDS = {"decision", "implementation_claim", "verification", "blocker", "correction"}
STATUSES = {"proposed", "in_progress", "agent_reported_complete", "observed_check", "blocked"}
REPORT_FIELDS = {
    "event_id", "source_event_id", "session_id", "work_item_id", "work_item_title",
    "development_id", "material", "event_time", "actor", "kind", "status",
    "summary", "excerpt", "evidence",
}


class CollectorError(Exception):
    pass


class PrivateArgumentParser(argparse.ArgumentParser):
    def error(self, message):
        self.print_usage(sys.stderr)
        self.exit(2, "Invalid command arguments; use --help. Argument values are omitted from diagnostics.\n")


def canonical(value):
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")


def digest(data):
    return hashlib.sha256(data).hexdigest()


def fields(value, allowed, required=()):
    if not isinstance(value, dict) or set(value) - set(allowed) or set(required) - set(value):
        raise CollectorError("Unsupported or missing object fields")


def text_value(value, name, maximum, empty=False):
    if not isinstance(value, str) or len(value) > maximum or (not empty and not value.strip()):
        raise CollectorError(f"Invalid {name}")
    if "\x00" in value:
        raise CollectorError(f"Invalid {name}")
    return value


def identifier(value, name, empty=False):
    if empty and value == "":
        return value
    if not isinstance(value, str) or not IDENTIFIER.fullmatch(value):
        raise CollectorError(f"Invalid {name}")
    return value


def timestamp(value):
    if not isinstance(value, str) or not re.fullmatch(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})", value):
        raise CollectorError("Expected an RFC3339 timestamp with timezone")
    try:
        return datetime.fromisoformat(value.replace("Z", "+00:00")).astimezone(timezone.utc)
    except ValueError:
        raise CollectorError("Invalid timestamp") from None


def now_text():
    return datetime.now(timezone.utc).isoformat(timespec="seconds").replace("+00:00", "Z")


def decode_json(data):
    try:
        return json.loads(data.decode("utf-8"))
    except (ValueError, UnicodeError):
        raise CollectorError("Invalid UTF-8 JSON; input content is omitted from diagnostics") from None


def read_bounded(path, maximum):
    path = Path(path)
    if not path.is_file() or path.stat().st_size > maximum:
        raise CollectorError("Input file is unavailable or exceeds its size limit")
    with path.open("rb") as stream:
        data = stream.read(maximum + 1)
    if len(data) > maximum:
        raise CollectorError("Input exceeds its size limit")
    return data


def write_private(path, data):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    descriptor, temporary = tempfile.mkstemp(prefix=".agent-station-", dir=path.parent)
    try:
        with os.fdopen(descriptor, "wb") as stream:
            os.fchmod(stream.fileno(), 0o600)
            stream.write(data)
            stream.flush()
            os.fsync(stream.fileno())
        os.replace(temporary, path)
        directory = os.open(path.parent, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


@contextmanager
def state_lock(path):
    lock_path = Path(str(path) + ".lock")
    lock_path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
    descriptor = os.open(lock_path, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    try:
        os.fchmod(descriptor, 0o600)
        try:
            fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            raise CollectorError("Another collector command is using this checkpoint; retry after it finishes") from None
        yield
    finally:
        os.close(descriptor)


def validate_origin(origin):
    if not isinstance(origin, str) or any(character.isspace() for character in origin):
        raise CollectorError("Configure an exact HTTPS origin")
    parsed = urllib.parse.urlsplit(origin)
    try:
        parsed.port
    except ValueError:
        raise CollectorError("Invalid HTTPS origin") from None
    if parsed.scheme != "https" or not parsed.hostname or parsed.username or parsed.password or parsed.path not in {"", "/"} or parsed.query or parsed.fragment:
        raise CollectorError("Configure an exact HTTPS origin without credentials, path, query or fragment")
    return origin.rstrip("/")


def validate_config(config):
    fields(config, {"project_id", "project_cwd", "harness", "station_id", "api_origin", "checks"}, {"project_id", "project_cwd", "harness", "station_id"})
    identifier(config["project_id"], "project_id")
    identifier(config["station_id"], "station_id")
    if config["harness"] != "codex":
        raise CollectorError("The pilot supports only the Codex adapter")
    cwd = text_value(config["project_cwd"], "project_cwd", 4096)
    if not os.path.isabs(cwd) or os.path.normpath(cwd) != cwd:
        raise CollectorError("project_cwd must be one exact normalized absolute project path")
    if "api_origin" in config:
        validate_origin(config["api_origin"])
    checks = config.get("checks", [])
    if not isinstance(checks, list) or len(checks) > 16:
        raise CollectorError("Too many configured checks")
    seen = set()
    for check in checks:
        fields(check, {"command", "check", "scope"}, {"command", "check", "scope"})
        if not isinstance(check["command"], list) or not check["command"] or len(check["command"]) > 32:
            raise CollectorError("Check command must be an exact argument list")
        for argument in check["command"]:
            text_value(argument, "check argument", 1024)
        key = tuple(check["command"])
        if key in seen:
            raise CollectorError("A check command has more than one mapping")
        seen.add(key)
        text_value(check["check"], "check label", 500)
        text_value(check["scope"], "check scope", 1000)
    return config


def empty_state(config):
    return {"version": VERSION, "config_hash": digest(canonical(config)), "inputs": {}, "candidates": {}, "source_hashes": {}, "batches": {}, "delivered": {}}


def load_state(path, config):
    if not Path(path).exists():
        return empty_state(config)
    state = decode_json(read_bounded(path, MAX_STATE_BYTES))
    fields(state, {"version", "config_hash", "inputs", "candidates", "source_hashes", "batches", "delivered"}, {"version", "config_hash", "inputs", "candidates", "source_hashes", "batches", "delivered"})
    if state["version"] != VERSION or state["config_hash"] != digest(canonical(config)):
        raise CollectorError("State belongs to a different project, station, origin or adapter configuration")
    if not all(isinstance(state[key], dict) for key in ("inputs", "candidates", "source_hashes", "batches", "delivered")):
        raise CollectorError("Invalid local state")
    return state


def save_state(path, state):
    data = canonical(state)
    if len(data) > MAX_STATE_BYTES:
        raise CollectorError("Local state exceeds its size limit")
    write_private(path, data)


def work_mapping(mapping, event_id):
    fields(mapping, {"default", "by_event"})
    by_event = mapping.get("by_event", {})
    if not isinstance(by_event, dict):
        raise CollectorError("by_event must contain explicit event mappings")
    value = by_event.get(event_id, mapping.get("default", {}))
    fields(value, {"work_item_id", "work_item_title"})
    item_id = value.get("work_item_id", "")
    title = value.get("work_item_title", "")
    identifier(item_id, "work_item_id", empty=True)
    text_value(title, "work_item_title", 200, empty=True)
    if bool(item_id) != bool(title):
        raise CollectorError("A work-item mapping needs both an ID and title")
    return item_id, title


def record_identity(config, session_id, offset, number):
    source_id = f"record-{offset}"
    event_id = "codex-" + digest(canonical([config["project_id"], "codex", session_id, source_id]))[:48]
    locator = f"session:{session_id}/event:{source_id}/record:{number}"
    return event_id, source_id, locator


def candidate(config, session_id, offset, number, event_time, excerpt, mapping, evidence=None):
    event_id, source_id, locator = record_identity(config, session_id, offset, number)
    item_id, title = work_mapping(mapping, event_id)
    observed = evidence is not None
    return {
        "event_id": event_id, "source_event_id": source_id, "session_id": session_id,
        "work_item_id": item_id, "work_item_title": title, "development_id": "",
        "material": False, "event_time": event_time, "actor": "codex",
        "kind": "verification" if observed else "implementation_claim",
        "status": "observed_check" if observed else "in_progress",
        "summary": excerpt[:1200], "excerpt": excerpt,
        "evidence": evidence if observed else [{"kind": "agent_claim", "locator": locator}],
    }


def parse_session(data, previous, config, mapping):
    """Recognize only complete, explicitly supported rollout records."""
    cursor = json.loads(json.dumps(previous)) if previous else {
        "offset": 0, "prefix_hash": digest(b""), "record_number": 0,
        "session_id": "", "pending_checks": {}, "seen_call_ids": [],
    }
    offset = cursor["offset"]
    if len(data) < offset or digest(data[:offset]) != cursor["prefix_hash"]:
        raise CollectorError("Selected session was truncated or its checkpointed prefix changed")
    candidates, skipped = [], 0
    seen_calls = set(cursor["seen_call_ids"])
    checks = {tuple(check["command"]): check for check in config.get("checks", [])}
    while offset < len(data):
        end = data.find(b"\n", offset)
        if end < 0:
            if len(data) - offset > MAX_RECORD_BYTES:
                raise CollectorError("Incomplete session record exceeds its size limit")
            break
        if end - offset > MAX_RECORD_BYTES:
            raise CollectorError("Session record exceeds its size limit")
        row = decode_json(data[offset:end])
        if not isinstance(row, dict) or not isinstance(row.get("type"), str) or not isinstance(row.get("payload"), dict):
            raise CollectorError("Unsupported JSONL envelope")
        number = cursor["record_number"] + 1
        payload, row_type = row["payload"], row["type"]
        if row_type == "session_meta":
            session_id = identifier(payload.get("id"), "session metadata ID")
            if payload.get("cwd") != config["project_cwd"] or (cursor["session_id"] and cursor["session_id"] != session_id):
                raise CollectorError("Selected session metadata does not match the configured project/session")
            cursor["session_id"] = session_id
        elif not cursor["session_id"]:
            raise CollectorError("The selected JSONL file must begin with session_meta")
        elif row_type == "turn_context" and payload.get("cwd") != config["project_cwd"]:
            raise CollectorError("A session turn changed the configured project cwd")
        elif row_type == "event_msg" and payload.get("type") == "agent_message":
            message = payload.get("message")
            if not isinstance(message, str) or not message.strip() or len(message) > MAX_LOCAL_UPDATE_CHARS:
                skipped += 1
            else:
                timestamp(row.get("timestamp"))
                candidates.append(candidate(config, cursor["session_id"], offset, number, row["timestamp"], message, mapping))
        elif row_type == "event_msg" and payload.get("type") == "exec_command_begin":
            call_id = payload.get("call_id")
            if not isinstance(call_id, str) or not IDENTIFIER.fullmatch(call_id):
                skipped += 1
            elif call_id in seen_calls:
                cursor["pending_checks"].pop(call_id, None)
                skipped += 1
            else:
                seen_calls.add(call_id)
                command = payload.get("command")
                check = checks.get(tuple(command)) if isinstance(command, list) and all(isinstance(item, str) for item in command) else None
                if check and payload.get("cwd") == config["project_cwd"]:
                    timestamp(row.get("timestamp"))
                    _, _, locator = record_identity(config, cursor["session_id"], offset, number)
                    cursor["pending_checks"][call_id] = {"check": check["check"], "scope": check["scope"], "locator": locator, "time": row["timestamp"]}
                else:
                    skipped += 1
        elif row_type == "event_msg" and payload.get("type") == "exec_command_end":
            call_id = payload.get("call_id")
            start = cursor["pending_checks"].pop(call_id, None) if isinstance(call_id, str) else None
            exit_code = payload.get("exit_code")
            if start and type(exit_code) is int and -255 <= exit_code <= 255:
                end_time = timestamp(row.get("timestamp"))
                if end_time < timestamp(start["time"]):
                    raise CollectorError("Check result precedes its paired command")
                _, _, locator = record_identity(config, cursor["session_id"], offset, number)
                evidence = [{"kind": "observed_check", "locator": reference, "check": start["check"], "exit_code": exit_code, "scope": start["scope"]} for reference in (start["locator"], locator)]
                excerpt = f"{start['check']}: observed process exit code {exit_code}. Scope: {start['scope']}"
                candidates.append(candidate(config, cursor["session_id"], offset, number, row["timestamp"], excerpt, mapping, evidence))
            else:
                skipped += 1
        else:
            skipped += 1
        offset = end + 1
        cursor["record_number"] = number
    cursor.update(offset=offset, prefix_hash=digest(data[:offset]), seen_call_ids=sorted(seen_calls))
    return cursor, candidates, skipped


def prepare(config, state, sessions, mapping, collected_at):
    timestamp(collected_at)
    result = json.loads(json.dumps(state))
    skipped, incomplete = 0, 0
    if not sessions or len(sessions) > 16:
        raise CollectorError("Select between one and sixteen explicit session files")
    for supplied_path in sessions:
        path = str(Path(supplied_path).resolve())
        data = read_bounded(path, MAX_FILE_BYTES)
        cursor, candidates, count = parse_session(data, result["inputs"].get(path), config, mapping)
        result["inputs"][path] = cursor
        skipped += count
        incomplete += int(cursor["offset"] < len(data))
        for report in candidates:
            event_id = report["event_id"]
            source_hash = digest(canonical([report[key] for key in ("source_event_id", "session_id", "event_time", "actor", "excerpt", "evidence")]))
            previous_hash = result["source_hashes"].get(event_id)
            if previous_hash and previous_hash != source_hash:
                raise CollectorError("The same source event identity has different evidence in a selected file")
            if not previous_hash:
                result["source_hashes"][event_id] = source_hash
                result["candidates"][event_id] = report
    if len(result["candidates"]) > MAX_PENDING:
        raise CollectorError("Too many pending local candidates; review or discard existing candidates first")
    for report in result["candidates"].values():
        if mapping and ("default" in mapping or report["event_id"] in mapping.get("by_event", {})):
            report["work_item_id"], report["work_item_title"] = work_mapping(mapping, report["event_id"])
    reports = json.loads(json.dumps(sorted(result["candidates"].values(), key=lambda report: (report["event_time"], report["event_id"]))))
    manifest = {"version": VERSION, "station_id": config["station_id"], "project_id": config["project_id"], "harness": "codex", "collected_at": collected_at, "reviewed": False, "reports": reports, "discarded_event_ids": []}
    return result, manifest, {"candidates": len(reports), "ignored_records": skipped, "incomplete_files": incomplete}


def validate_report(report, original, collected_at):
    fields(report, REPORT_FIELDS, REPORT_FIELDS)
    for key in ("event_id", "source_event_id", "session_id", "event_time", "actor"):
        if report[key] != original[key]:
            raise CollectorError("Review changed immutable source identity or attribution")
    identifier(report["work_item_id"], "work_item_id")
    identifier(report["development_id"], "development_id", empty=True)
    text_value(report["work_item_title"], "work_item_title", 200)
    if type(report["material"]) is not bool or (report["material"] and not report["development_id"]):
        raise CollectorError("A material report requires an explicitly reviewed development_id")
    if report["kind"] not in KINDS or report["status"] not in STATUSES:
        raise CollectorError("Unsupported reviewed kind or status")
    text_value(report["summary"], "summary", 1500)
    text_value(report["excerpt"], "excerpt", 4000)
    if any(LOCAL_PATH.search(report[key]) for key in ("work_item_title", "actor", "summary", "excerpt")):
        raise CollectorError("Redact local absolute paths before export")
    event_time = timestamp(report["event_time"])
    if not collected_at - timedelta(days=90) <= event_time <= collected_at + timedelta(minutes=5):
        raise CollectorError("Report event time is outside the supported collection window")
    if not isinstance(report["evidence"], list) or not 1 <= len(report["evidence"]) <= 8:
        raise CollectorError("Select between one and eight evidence references")
    original_evidence = {item["locator"]: item for item in original["evidence"]}
    seen = set()
    for evidence in report["evidence"]:
        fields(evidence, {"kind", "locator", "check", "exit_code", "scope"}, {"kind", "locator"})
        if evidence.get("locator") in seen or evidence != original_evidence.get(evidence.get("locator")):
            raise CollectorError("Review cannot manufacture an observed check or change source evidence references")
        seen.add(evidence["locator"])
        if len(evidence["locator"]) > 240:
            raise CollectorError("Evidence locator exceeds its size limit")
        if evidence["kind"] == "observed_check" and (LOCAL_PATH.search(evidence["check"]) or LOCAL_PATH.search(evidence["scope"])):
            raise CollectorError("Use reviewed check labels and scopes without local absolute paths")
    observed = any(item["kind"] == "observed_check" for item in report["evidence"])
    claims = any(item["kind"] == "agent_claim" for item in report["evidence"])
    if (report["kind"] == "verification" or report["status"] == "observed_check") and not observed:
        raise CollectorError("Assistant prose cannot be promoted to observed verification")
    if observed and set(original_evidence) != seen:
        raise CollectorError("Keep both exact command/result references for an observed check")
    if report["kind"] == "verification" and (report["status"] != "observed_check" or claims) or report["kind"] == "implementation_claim" and (not claims or report["status"] == "observed_check") or report["status"] == "observed_check" and report["kind"] not in {"verification", "correction"} or report["status"] == "agent_reported_complete" and not claims:
        raise CollectorError("Keep completion claims separate from the specific observed check")


def export_review(config, state, review):
    fields(review, {"version", "station_id", "project_id", "harness", "collected_at", "reviewed", "reports", "discarded_event_ids"}, {"version", "station_id", "project_id", "harness", "collected_at", "reviewed", "reports"})
    if review["version"] != VERSION or review["reviewed"] is not True or any(review[key] != config[key] for key in ("station_id", "project_id", "harness")):
        raise CollectorError("Explicit review and the exact configured project/station are required")
    collected_at = timestamp(review["collected_at"])
    reports = review["reports"]
    if not isinstance(reports, list) or len(reports) > MAX_REPORTS:
        raise CollectorError("A reviewed batch may contain at most 32 reports")
    hashes = {}
    for report in reports:
        if not isinstance(report, dict) or report.get("event_id") not in state["candidates"]:
            raise CollectorError("Reviewed report is not a prepared local candidate")
        event_id = report["event_id"]
        if event_id in hashes:
            raise CollectorError("A batch cannot repeat an event ID")
        validate_report(report, state["candidates"][event_id], collected_at)
        hashes[event_id] = digest(canonical(report))
        previous = state["delivered"].get(event_id)
        if previous and previous["local_hash"] != hashes[event_id]:
            raise CollectorError("A delivered event cannot be changed; prepare a new correction event")
    discarded = review.get("discarded_event_ids", [])
    if not isinstance(discarded, list) or len(set(discarded)) != len(discarded) or any(item not in state["candidates"] or item in hashes for item in discarded):
        raise CollectorError("Discard only explicitly prepared, unselected candidate IDs")
    body = {"project_id": config["project_id"], "harness": "codex", "collected_at": review["collected_at"], "reports": reports}
    body["request_id"] = "agent-" + digest(canonical(body))[:48]
    frozen = canonical(body)
    if len(frozen) > MAX_BODY_BYTES:
        raise CollectorError("Reviewed batch exceeds the 256 KiB transport limit")
    result = json.loads(json.dumps(state))
    result["batches"][body["request_id"]] = {"body_hash": digest(frozen), "events": hashes, "delivered": False}
    for event_id in discarded:
        del result["candidates"][event_id]
    return result, frozen


def validate_receipt(receipt, body, body_hash, config):
    if not isinstance(receipt, dict) or any(receipt.get(key) != expected for key, expected in {
        "station_id": config["station_id"], "project_id": config["project_id"], "harness": "codex", "request_id": body["request_id"], "request_payload_hash": body_hash,
    }.items()):
        raise CollectorError("Server receipt does not match the exact reviewed request")
    events = receipt.get("events")
    expected = {report["event_id"]: report for report in body["reports"]}
    if not isinstance(events, list) or len(events) != len(expected):
        raise CollectorError("Server receipt does not include the exact submitted event set")
    received = {}
    for event in events:
        if not isinstance(event, dict) or event.get("event_id") not in expected or event["event_id"] in received or event.get("status") not in {"accepted", "duplicate", "evidence_only"} or not isinstance(event.get("payload_hash"), str) or not HASH.fullmatch(event["payload_hash"]):
            raise CollectorError("Server receipt contains invalid or unexpected event evidence")
        identifier(event.get("report_id"), "receipt report_id")
        identifier(event.get("story_id"), "receipt story_id")
        if type(event.get("development")) is not int or event["development"] < 0 or event["status"] == "accepted" and (event["development"] == 0 or not expected[event["event_id"]]["material"]):
            raise CollectorError("Server receipt contains invalid development evidence")
        received[event["event_id"]] = event
    timestamp(receipt.get("received_at"))
    return received


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, request, response, code, message, headers, target):
        return None


def send_https(url, token, frozen):
    validate_token(token)
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
    request = urllib.request.Request(url, data=frozen, method="POST", headers={"Content-Type": "application/json", "Authorization": "Bearer " + token})
    try:
        with opener.open(request, timeout=15) as response:
            if response.status != 200:
                raise CollectorError("Ingestion returned an unexpected HTTP status")
            data = response.read(MAX_BODY_BYTES + 1)
            if len(data) > MAX_BODY_BYTES:
                raise CollectorError("Server receipt exceeds its size limit")
            return decode_json(data)
    except urllib.error.HTTPError as error:
        raise CollectorError(f"Ingestion failed with HTTP {error.code}; reviewed bytes remain available for retry") from None
    except (urllib.error.URLError, TimeoutError, OSError):
        raise CollectorError("Ingestion was unavailable; reviewed bytes remain available for exact retry") from None


def load_token(token_file=None, token_env=None):
    if bool(token_file) == bool(token_env):
        raise CollectorError("Choose one explicit restrictive token file or token environment variable")
    if token_file:
        path = Path(token_file)
        descriptor = os.open(path, os.O_RDONLY | os.O_NOFOLLOW)
        with os.fdopen(descriptor, "rb") as stream:
            info = os.fstat(stream.fileno())
            if not stat.S_ISREG(info.st_mode) or info.st_uid != os.getuid() or stat.S_IMODE(info.st_mode) & 0o077:
                raise CollectorError("Token file must be an owner-only regular file (0600 or stricter)")
            raw = stream.read(513)
            if len(raw) > 512:
                raise CollectorError("Dedicated token file exceeds its size limit")
            token = raw.decode("ascii").strip()
    else:
        token = os.environ.get(token_env, "")
    return validate_token(token)


def validate_token(token):
    if not isinstance(token, str) or not INGESTION_TOKEN.fullmatch(token):
        raise CollectorError("Provide only the dedicated FinalFM ingestion token")
    return token


def deliver(config, state, frozen, reviewed_hash, token, transport=send_https):
    body_hash = digest(frozen)
    if not isinstance(reviewed_hash, str) or not HASH.fullmatch(reviewed_hash) or reviewed_hash != body_hash:
        raise CollectorError("The explicit reviewed digest does not match the frozen export")
    body = decode_json(frozen)
    if not isinstance(body, dict) or any(body.get(key) != config[key] for key in ("project_id", "harness")):
        raise CollectorError("Export belongs to a different project or harness")
    batch = state["batches"].get(body.get("request_id"))
    if not batch or batch["body_hash"] != body_hash:
        raise CollectorError("Export is not an exact locally reviewed batch")
    hashes = {report["event_id"]: digest(canonical(report)) for report in body["reports"]}
    if batch["events"] != hashes:
        raise CollectorError("Frozen export differs from its locally reviewed event fingerprints")
    if any(event_id in state["delivered"] and state["delivered"][event_id]["local_hash"] != payload_hash for event_id, payload_hash in hashes.items()):
        raise CollectorError("A delivered event cannot be changed; prepare a new correction event")
    origin = validate_origin(config.get("api_origin"))
    validate_token(token)
    station = urllib.parse.quote(config["station_id"], safe="")
    receipt = transport(f"{origin}/v1/channels/{station}/agent-reports", token, frozen)
    events = validate_receipt(receipt, body, body_hash, config)
    result = json.loads(json.dumps(state))
    for event_id, event in events.items():
        result["delivered"][event_id] = {"local_hash": batch["events"][event_id], "server_hash": event["payload_hash"], "request_id": body["request_id"]}
        result["candidates"].pop(event_id, None)
    result["batches"][body["request_id"]]["delivered"] = True
    return result, receipt


def main(argv=None):
    parser = PrivateArgumentParser(description=__doc__)
    parser.add_argument("--config", required=True, help="Explicit local project/station configuration")
    parser.add_argument("--state", required=True, help="Private local checkpoint file")
    commands = parser.add_subparsers(dest="command", required=True)
    command = commands.add_parser("prepare", help="Prepare LOCAL review candidates from explicit JSONL paths")
    command.add_argument("--session", action="append", required=True)
    command.add_argument("--mapping", help="Explicit work-item mapping; never inferred")
    command.add_argument("--review", required=True, help="New local review manifest path")
    command.add_argument("--collected-at", help="Explicit RFC3339 clock for fictional fixtures")
    command = commands.add_parser("export", help="Freeze a selected, redacted, explicitly reviewed batch locally")
    command.add_argument("--review", required=True)
    command.add_argument("--out", required=True)
    command = commands.add_parser("deliver", help="Deliver one exact reviewed export; retries reuse its bytes")
    command.add_argument("--export", dest="export_path", required=True)
    command.add_argument("--reviewed-sha256", required=True)
    credentials = command.add_mutually_exclusive_group(required=True)
    credentials.add_argument("--token-file")
    credentials.add_argument("--token-env", help="Explicit environment variable NAME, never a token argument")
    args = parser.parse_args(argv)
    try:
        config = validate_config(decode_json(read_bounded(args.config, MAX_RECORD_BYTES)))
        with state_lock(args.state):
            return run_command(args, config)
    except (CollectorError, OSError, UnicodeError, KeyError, TypeError, ValueError) as error:
        # No raw records, response bodies, filesystem locations or credentials.
        print(str(error) if isinstance(error, CollectorError) else "Local file operation failed; private details omitted", file=sys.stderr)
        return 1


def run_command(args, config):
    state = load_state(args.state, config)
    if args.command == "prepare":
        if Path(args.review).exists():
            raise CollectorError("Review output already exists; select a new path to preserve edits")
        mapping = decode_json(read_bounded(args.mapping, MAX_RECORD_BYTES)) if args.mapping else {}
        result, review, counts = prepare(config, state, args.session, mapping, args.collected_at or now_text())
        save_state(args.state, result)
        write_private(args.review, json.dumps(review, ensure_ascii=False, indent=2).encode("utf-8") + b"\n")
        print(json.dumps({"local_only": True, "review_required": True, **counts}))
    elif args.command == "export":
        if Path(args.out).exists():
            raise CollectorError("Frozen output already exists; preserve it for exact retries")
        review = decode_json(read_bounded(args.review, MAX_STATE_BYTES))
        result, frozen = export_review(config, state, review)
        write_private(args.out, frozen)
        save_state(args.state, result)
        print(json.dumps({"local_only": True, "sha256": digest(frozen), "reports": len(review["reports"])}))
    else:
        frozen = read_bounded(args.export_path, MAX_BODY_BYTES)
        token = load_token(args.token_file, args.token_env)
        result, receipt = deliver(config, state, frozen, args.reviewed_sha256, token)
        save_state(args.state, result)
        print(json.dumps({"request_id": receipt["request_id"], "confirmed_events": len(receipt["events"])}))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
