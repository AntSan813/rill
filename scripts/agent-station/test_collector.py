"""Fictional, local-only checks for the private session collector."""

from contextlib import redirect_stderr, redirect_stdout
import copy
import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

import collector


FIXTURES = Path(__file__).parent / "fixtures"
COLLECTED = "2026-10-06T12:00:00Z"
FIXTURE_TOKEN = "ffagent_" + "A" * 43  # Fictional zero nonce, never a credential.


def row(kind, payload, time="2026-10-06T10:00:00Z"):
    return collector.canonical({"timestamp": time, "type": kind, "payload": payload}) + b"\n"


class CollectorTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        self.config = collector.validate_config(json.loads((FIXTURES / "config.json").read_text()))
        self.mapping = json.loads((FIXTURES / "work-items.json").read_text())
        self.session = self.directory / "session.jsonl"
        self.session.write_bytes((FIXTURES / "session-a.jsonl").read_bytes())

    def prepared(self, sessions=None):
        return collector.prepare(self.config, collector.empty_state(self.config), sessions or [self.session], self.mapping, COLLECTED)

    def exported(self):
        state, review, _ = self.prepared()
        review["reviewed"] = True
        # Material selection is deliberate, and applies to one selected claim.
        review["reports"][0]["material"] = True
        review["reports"][0]["development_id"] = "fictional-invitations-proposed"
        result, frozen = collector.export_review(self.config, state, review)
        return result, frozen

    def receipt(self, frozen):
        body = json.loads(frozen)
        return {
            "station_id": self.config["station_id"], "project_id": body["project_id"],
            "harness": "codex", "request_id": body["request_id"],
            "request_payload_hash": collector.digest(frozen), "received_at": COLLECTED,
            "events": [{"event_id": report["event_id"], "payload_hash": "a" * 64,
                        "report_id": "fictional-report", "story_id": "fictional-story",
                        "development": 1, "status": "accepted" if report["material"] else "evidence_only"} for report in body["reports"]],
        }

    def test_claims_and_exact_check_have_distinct_provenance(self):
        _, review, counts = self.prepared()
        self.assertEqual(counts, {"candidates": 3, "ignored_records": 1, "incomplete_files": 0})
        claim = next(item for item in review["reports"] if "every check passed" in item["excerpt"])
        self.assertEqual((claim["kind"], claim["status"], claim["evidence"][0]["kind"]),
                         ("implementation_claim", "in_progress", "agent_claim"))
        check = next(item for item in review["reports"] if item["kind"] == "verification")
        self.assertEqual([item["exit_code"] for item in check["evidence"]], [0, 0])
        self.assertEqual(len({item["locator"] for item in check["evidence"]}), 2)
        self.assertNotIn("aggregated_output", collector.canonical(review).decode())
        self.assertFalse(review["reviewed"])
        self.assertTrue(all(item["material"] is False and item["development_id"] == "" for item in review["reports"]))

    def test_same_work_item_spans_sessions_and_failed_check_stays_scoped(self):
        state, first, _ = self.prepared()
        second_path = self.directory / "second.jsonl"
        second_path.write_bytes((FIXTURES / "session-b.jsonl").read_bytes())
        _, combined, _ = collector.prepare(self.config, state, [second_path], self.mapping, COLLECTED)
        self.assertEqual(len(combined["reports"]), 6)
        self.assertEqual({item["work_item_id"] for item in combined["reports"]}, {first["reports"][0]["work_item_id"]})
        check = next(item for item in combined["reports"] if item["kind"] == "verification" and item["session_id"] == "fictional-session-b")
        self.assertEqual(check["status"], "observed_check")
        self.assertEqual(check["evidence"][0]["exit_code"], 1)

    def test_explicit_event_mapping_can_separate_a_second_feature(self):
        state, review, _ = self.prepared()
        event_id = review["reports"][1]["event_id"]
        mapping = {"by_event": {event_id: {"work_item_id": "fictional-recovery", "work_item_title": "Fictional recovery"}}}
        _, changed, _ = collector.prepare(self.config, state, [self.session], mapping, COLLECTED)
        mapped = next(item for item in changed["reports"] if item["event_id"] == event_id)
        self.assertEqual(mapped["work_item_id"], "fictional-recovery")
        self.assertFalse(mapped["material"])

    def test_rescan_and_copied_path_keep_event_identity(self):
        state, first, _ = self.prepared()
        copied = self.directory / "copied.jsonl"
        copied.write_bytes(self.session.read_bytes())
        _, repeated, _ = collector.prepare(self.config, state, [self.session, copied], self.mapping, COLLECTED)
        self.assertEqual(first["reports"], repeated["reports"])

    def test_same_session_offset_cannot_silently_change_in_copied_path(self):
        state, _, _ = self.prepared()
        copied = self.directory / "changed.jsonl"
        copied.write_bytes(self.session.read_bytes().replace(b"single-use", b"double-use", 1))
        with self.assertRaisesRegex(collector.CollectorError, "different evidence"):
            collector.prepare(self.config, state, [copied], self.mapping, COLLECTED)

    def test_incomplete_tail_waits_and_paired_check_survives_cursor(self):
        lines = self.session.read_bytes().splitlines(keepends=True)
        self.session.write_bytes(b"".join(lines[:4]) + lines[4][:50])
        state, first, counts = self.prepared()
        self.assertEqual(counts["incomplete_files"], 1)
        self.assertEqual(len(first["reports"]), 2)
        offset = state["inputs"][str(self.session.resolve())]["offset"]
        self.assertEqual(offset, len(b"".join(lines[:4])))
        self.session.write_bytes(b"".join(lines))
        resumed, review, counts = collector.prepare(self.config, state, [self.session], self.mapping, COLLECTED)
        self.assertEqual(len(review["reports"]), 3)
        self.assertEqual(counts["incomplete_files"], 0)
        self.assertFalse(resumed["inputs"][str(self.session.resolve())]["pending_checks"])

    def test_truncated_or_rewritten_checkpoint_does_not_advance_state(self):
        for transform in (lambda data: data[:30], lambda data: data.replace(b"single-use", b"double-use", 1)):
            with self.subTest(transform=transform):
                self.session.write_bytes((FIXTURES / "session-a.jsonl").read_bytes())
                state, _, _ = self.prepared()
                before = copy.deepcopy(state)
                self.session.write_bytes(transform(self.session.read_bytes()))
                with self.assertRaisesRegex(collector.CollectorError, "checkpointed prefix"):
                    collector.prepare(self.config, state, [self.session], self.mapping, COLLECTED)
                self.assertEqual(state, before)

    def test_project_and_turn_cwd_are_checked(self):
        original = self.session.read_bytes()
        for changed in (original.replace(b"/fictional/finalfm", b"/fictional/other", 1),
                        original + row("turn_context", {"cwd": "/fictional/other"})):
            self.session.write_bytes(changed)
            with self.assertRaises(collector.CollectorError):
                self.prepared()

    def test_ambiguous_or_unpaired_checks_are_not_observed(self):
        metadata = self.session.read_bytes().splitlines(keepends=True)[0]
        begin = {"type": "exec_command_begin", "call_id": "fixture-call", "cwd": self.config["project_cwd"], "command": ["scripts/go.sh", "test", "./..."]}
        end = {"type": "exec_command_end", "call_id": "fixture-call", "exit_code": 0}
        for records in ([end], [begin, begin, end], [begin, {**end, "exit_code": False}],
                        [{**begin, "cwd": "/fictional/other"}, end], [{**begin, "command": ["echo", "passed"]}, end]):
            with self.subTest(records=records):
                self.session.write_bytes(metadata + b"".join(row("event_msg", record) for record in records))
                _, review, _ = self.prepared()
                self.assertEqual(review["reports"], [])

    def test_bounded_records_files_and_malformed_complete_record(self):
        with mock.patch.object(collector, "MAX_FILE_BYTES", 10):
            with self.assertRaises(collector.CollectorError):
                self.prepared()
        with mock.patch.object(collector, "MAX_RECORD_BYTES", 32):
            with self.assertRaises(collector.CollectorError):
                self.prepared()
        self.session.write_bytes(self.session.read_bytes() + b'{"fictional-secret": invalid}\n')
        with self.assertRaisesRegex(collector.CollectorError, "content is omitted"):
            self.prepared()

    def test_review_and_material_development_must_be_deliberate(self):
        state, review, _ = self.prepared()
        with self.assertRaisesRegex(collector.CollectorError, "Explicit review"):
            collector.export_review(self.config, state, review)
        review["reviewed"] = True
        review["reports"][0]["material"] = True
        with self.assertRaisesRegex(collector.CollectorError, "development_id"):
            collector.export_review(self.config, state, review)
        review["reports"][0]["development_id"] = "fixture-development"
        _, frozen = collector.export_review(self.config, state, review)
        self.assertEqual(json.loads(frozen)["reports"][0]["development_id"], "fixture-development")

    def test_prose_cannot_manufacture_check_or_rewrite_provenance(self):
        state, original, _ = self.prepared()
        for change in (lambda report: report.update(kind="verification", status="observed_check"),
                       lambda report: report["evidence"][0].update(kind="observed_check", check="fictional check", exit_code=0, scope="fixture"),
                       lambda report: report.update(event_time="2026-10-06T10:01:00Z")):
            review = copy.deepcopy(original)
            review["reviewed"] = True
            review["reports"] = [next(item for item in review["reports"] if item["kind"] == "implementation_claim")]
            change(review["reports"][0])
            with self.assertRaises(collector.CollectorError):
                collector.export_review(self.config, state, review)

    def test_observed_check_retains_both_references_and_status(self):
        state, review, _ = self.prepared()
        review["reviewed"] = True
        review["reports"] = [next(item for item in review["reports"] if item["kind"] == "verification")]
        review["reports"][0]["evidence"].pop()
        with self.assertRaisesRegex(collector.CollectorError, "both exact"):
            collector.export_review(self.config, state, review)

    def test_redaction_bounds_and_nonmaterial_restatement(self):
        state, original, _ = self.prepared()
        for change in (lambda report: report.update(summary="x" * 1501),
                       lambda report: report.update(excerpt="Read /home/fictional/private.log"),
                       lambda report: report.update(excerpt="Read C:\\private\\fixture.log")):
            review = copy.deepcopy(original)
            review["reviewed"] = True
            change(review["reports"][0])
            with self.assertRaises(collector.CollectorError):
                collector.export_review(self.config, state, review)
        original["reviewed"] = True
        _, frozen = collector.export_review(self.config, state, original)
        self.assertTrue(all(not report["material"] and not report["development_id"] for report in json.loads(frozen)["reports"]))

    def test_explicit_discard_and_empty_heartbeat_do_not_create_material(self):
        state, review, _ = self.prepared()
        review["reviewed"] = True
        discarded = review["reports"][0]["event_id"]
        review["discarded_event_ids"] = [discarded]
        review["reports"] = []
        result, frozen = collector.export_review(self.config, state, review)
        self.assertEqual(json.loads(frozen)["reports"], [])
        self.assertNotIn(discarded, result["candidates"])
        copied = self.directory / "copied.jsonl"
        copied.write_bytes(self.session.read_bytes())
        _, next_review, _ = collector.prepare(self.config, result, [copied], self.mapping, COLLECTED)
        self.assertNotIn(discarded, {item["event_id"] for item in next_review["reports"]})

    def test_exports_are_frozen_and_failed_delivery_retries_exact_bytes(self):
        state, frozen = self.exported()
        before = copy.deepcopy(state)
        calls = []
        def unavailable(url, token, data):
            calls.append(data)
            raise collector.CollectorError("Fictional timeout")
        with self.assertRaises(collector.CollectorError):
            collector.deliver(self.config, state, frozen, collector.digest(frozen), FIXTURE_TOKEN, unavailable)
        self.assertEqual(state, before)
        def accepted(url, token, data):
            calls.append(data)
            self.assertEqual(url, "https://fixture.invalid/v1/channels/fictional-agent-station/agent-reports")
            return self.receipt(data)
        result, _ = collector.deliver(self.config, state, frozen, collector.digest(frozen), FIXTURE_TOKEN, accepted)
        retried, _ = collector.deliver(self.config, result, frozen, collector.digest(frozen), FIXTURE_TOKEN, accepted)
        self.assertEqual(calls, [frozen, frozen, frozen])
        self.assertEqual(result, retried)
        self.assertEqual(result["candidates"], {})

    def test_complete_export_matches_shared_backend_contract_fixture(self):
        _, frozen = self.exported()
        self.assertEqual(frozen, (FIXTURES / "reviewed-batch.json").read_bytes())
        self.assertEqual(collector.digest(frozen), "207a4e791552f6bdecbf6932e97ad9f6130e575047c270faeb2b2e610d415e05")

    def test_wrong_hash_and_modified_retry_are_blocked_before_transport(self):
        state, frozen = self.exported()
        transport = mock.Mock()
        for data, approved in ((frozen, "0" * 64), (frozen + b"\n", collector.digest(frozen + b"\n"))):
            with self.assertRaises(collector.CollectorError):
                collector.deliver(self.config, state, data, approved, FIXTURE_TOKEN, transport)
        transport.assert_not_called()

    def test_receipt_identity_digest_exact_event_set_and_hash_are_required(self):
        state, frozen = self.exported()
        for mutate in (lambda value: value.update(station_id="other-station"),
                       lambda value: value.update(project_id="other-project"),
                       lambda value: value.update(request_id="other-request"),
                       lambda value: value.update(request_payload_hash="0" * 64),
                       lambda value: value["events"].pop(),
                       lambda value: value["events"].append(copy.deepcopy(value["events"][0])),
                       lambda value: value["events"][0].update(event_id="unexpected"),
                       lambda value: value["events"][0].update(payload_hash="invalid"),
                       lambda value: value["events"][0].update(development=True),
                       lambda value: value["events"][0].pop("report_id"),
                       lambda value: value["events"][1].update(status="accepted")):
            receipt = self.receipt(frozen)
            mutate(receipt)
            before = copy.deepcopy(state)
            with self.assertRaises(collector.CollectorError):
                collector.deliver(self.config, state, frozen, collector.digest(frozen), FIXTURE_TOKEN, lambda *_: receipt)
            self.assertEqual(state, before)

    def test_delivered_event_is_not_requeued_from_copied_session(self):
        state, frozen = self.exported()
        result, _ = collector.deliver(self.config, state, frozen, collector.digest(frozen), FIXTURE_TOKEN, lambda *_: self.receipt(frozen))
        copied = self.directory / "copied.jsonl"
        copied.write_bytes(self.session.read_bytes())
        _, review, _ = collector.prepare(self.config, result, [copied], self.mapping, COLLECTED)
        self.assertEqual(review["reports"], [])

    def test_only_exact_https_origins_and_explicit_private_tokens(self):
        for origin in ("http://fixture.invalid", "https://fixture.invalid/api", "https://user:secret@fixture.invalid", "https://fixture.invalid?token=secret", "https://fixture.invalid#route"):
            with self.assertRaises(collector.CollectorError):
                collector.validate_origin(origin)
        token = self.directory / "token"
        token.write_text(FIXTURE_TOKEN + "\n")
        token.chmod(0o600)
        self.assertEqual(collector.load_token(token_file=token), FIXTURE_TOKEN)
        token.chmod(0o640)
        with self.assertRaises(collector.CollectorError):
            collector.load_token(token_file=token)
        link = self.directory / "token-link"
        link.symlink_to(token)
        with self.assertRaises(OSError):
            collector.load_token(token_file=link)
        with mock.patch.dict(os.environ, {"FICTIONAL_EXPLICIT_TOKEN": FIXTURE_TOKEN}):
            self.assertEqual(collector.load_token(token_env="FICTIONAL_EXPLICIT_TOKEN"), FIXTURE_TOKEN)
        with mock.patch.dict(os.environ, {"FICTIONAL_UNRELATED_KEY": "sk_fictional_unrelated_key"}):
            with self.assertRaises(collector.CollectorError):
                collector.load_token(token_env="FICTIONAL_UNRELATED_KEY")
        with self.assertRaises(collector.CollectorError):
            collector.load_token()

    def test_transport_has_no_proxy_cookie_or_redirect_handler(self):
        state, frozen = self.exported()
        response = mock.MagicMock()
        response.__enter__.return_value = response
        response.status = 200
        response.read.return_value = collector.canonical(self.receipt(frozen))
        opener = mock.Mock()
        opener.open.return_value = response
        with mock.patch("urllib.request.build_opener", return_value=opener) as build:
            collector.send_https("https://fixture.invalid/v1/channels/fictional-agent-station/agent-reports", FIXTURE_TOKEN, frozen)
        handlers = build.call_args.args
        self.assertEqual(handlers[0].proxies, {})
        self.assertIsInstance(handlers[1], collector.NoRedirect)
        self.assertIsNone(handlers[1].redirect_request(None, None, 302, "redirect", {}, "https://other.invalid"))
        request = opener.open.call_args.args[0]
        self.assertEqual(request.data, frozen)
        self.assertNotIn("Cookie", request.headers)

    def test_nonfinalfm_token_and_changed_delivered_event_never_reach_transport(self):
        state, frozen = self.exported()
        transport = mock.Mock()
        with self.assertRaisesRegex(collector.CollectorError, "dedicated FinalFM"):
            collector.deliver(self.config, state, frozen, collector.digest(frozen), "sk_fictional_unrelated_key", transport)
        event_id = json.loads(frozen)["reports"][0]["event_id"]
        state["delivered"][event_id] = {"local_hash": "0" * 64}
        with self.assertRaisesRegex(collector.CollectorError, "cannot be changed"):
            collector.deliver(self.config, state, frozen, collector.digest(frozen), FIXTURE_TOKEN, transport)
        transport.assert_not_called()

    def test_state_scope_private_modes_and_concurrent_command_lock(self):
        state_path = self.directory / "private" / "state.json"
        state, _, _ = self.prepared()
        collector.save_state(state_path, state)
        self.assertEqual(state_path.stat().st_mode & 0o777, 0o600)
        self.assertEqual(collector.load_state(state_path, self.config), state)
        with self.assertRaises(collector.CollectorError):
            collector.load_state(state_path, {**self.config, "station_id": "other-station"})
        with collector.state_lock(state_path):
            with self.assertRaisesRegex(collector.CollectorError, "Another collector"):
                with collector.state_lock(state_path):
                    pass

    def test_invalid_cli_arguments_do_not_echo_private_values(self):
        errors = io.StringIO()
        with redirect_stderr(errors), self.assertRaises(SystemExit):
            collector.main(["--config", "fixture-config", "--state", "fixture-state", "deliver", "--export", "fixture-export", "--reviewed-sha256", "0" * 64, "--token-env", "FICTIONAL_TOKEN", "--unexpected-secret", "fictional-private-value"])
        self.assertNotIn("fictional-private-value", errors.getvalue())
        self.assertIn("values are omitted", errors.getvalue())

    def test_cli_prepare_and_export_are_local_and_preserve_review_edits(self):
        config_path, mapping_path = self.directory / "config.json", self.directory / "mapping.json"
        config_path.write_bytes(collector.canonical(self.config))
        mapping_path.write_bytes(collector.canonical(self.mapping))
        state_path, review_path = self.directory / "state.json", self.directory / "review.json"
        output, errors = io.StringIO(), io.StringIO()
        arguments = ["--config", str(config_path), "--state", str(state_path), "prepare", "--session", str(self.session), "--mapping", str(mapping_path), "--review", str(review_path), "--collected-at", COLLECTED]
        with mock.patch.object(collector, "send_https") as transport, redirect_stdout(output), redirect_stderr(errors):
            self.assertEqual(collector.main(arguments), 0)
            original = review_path.read_bytes()
            self.assertEqual(collector.main(arguments), 1)
            self.assertEqual(review_path.read_bytes(), original)
            review = json.loads(original)
            review["reviewed"] = True
            review_path.write_bytes(collector.canonical(review))
            exported_path = self.directory / "batch.json"
            self.assertEqual(collector.main(["--config", str(config_path), "--state", str(state_path), "export", "--review", str(review_path), "--out", str(exported_path)]), 0)
            self.assertTrue(exported_path.is_file())
            transport.assert_not_called()
        self.assertTrue(all(json.loads(line)["local_only"] for line in output.getvalue().splitlines()))
        self.assertNotIn("Fictional update", errors.getvalue())
        self.assertEqual(review_path.stat().st_mode & 0o777, 0o600)


if __name__ == "__main__":
    unittest.main()
