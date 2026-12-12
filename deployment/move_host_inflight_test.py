"""Cutover admission reads persisted production receipts, never a real host."""

from contextlib import ExitStack
import json
from pathlib import Path
import sqlite3
import tempfile
import unittest
from unittest.mock import patch

import move_host_remote as remote
import recovery


CLOSED = ('ready', 'done', 'rejected', 'expired', 'failed', 'interrupted', 'canceled', 'superseded')


class InflightTests(unittest.TestCase):
    def setUp(self):
        self.stack = ExitStack()
        self.addCleanup(self.stack.close)
        self.root = Path(self.stack.enter_context(tempfile.TemporaryDirectory()))
        self.database = self.root / recovery.DATABASE
        with sqlite3.connect(self.database) as db:
            db.executescript('''CREATE TABLE workflow_operations(
                id TEXT PRIMARY KEY, kind TEXT NOT NULL, station_id TEXT NOT NULL,
                resource_id TEXT NOT NULL, status TEXT NOT NULL, created_at TEXT NOT NULL, data TEXT NOT NULL);
                CREATE TABLE creator_draft_generations(id TEXT PRIMARY KEY, station_id TEXT, data TEXT);
                CREATE TABLE station_setup_suggestions(id TEXT PRIMARY KEY, station_id TEXT, data TEXT);
                CREATE TABLE story_match_decisions(article_id TEXT PRIMARY KEY, acquisition_scope TEXT NOT NULL, data TEXT NOT NULL);''')
        self.stack.enter_context(patch.object(remote, 'DATA', self.root))
        self.stack.enter_context(patch.object(remote, 'operation_lock'))
        self.receipt = {'run': 'a' * 32, 'role': 'source', 'mode': 'cutover', 'phase': 'begun'}
        self.stack.enter_context(patch.object(remote, 'read_receipt', return_value=self.receipt))
        self.fence = self.stack.enter_context(patch.object(remote, 'fence', return_value={'phase': 'quiesced'}))

    def workflow(self, status, identity='preparation'):
        with sqlite3.connect(self.database) as db:
            db.execute('INSERT INTO workflow_operations VALUES(?,?,?,?,?,?,?)',
                       (identity, 'station_preparation', 'station', 'story', status, '2026-10-19',
                        json.dumps({'input': 'PRIVATE SCRIPT AND CREDENTIAL MUST NOT BE REPORTED'})))

    def quiesce(self, **values):
        return remote.dispatch({'action': 'quiesce', 'run': self.receipt['run'], **values})

    def test_open_workflow_refuses_before_source_quiescence_and_reports_only_safe_fields(self):
        for status in ('pending', 'running', 'waiting', 'future_open_status'):
            with self.subTest(status=status):
                with sqlite3.connect(self.database) as db:
                    db.execute('DELETE FROM workflow_operations')
                self.workflow(status)
                before = self.database.read_bytes()
                result = self.quiesce()
                self.assertEqual(result['phase'], 'blocked_inflight')
                self.assertEqual(result['operations'], [{'id': 'preparation', 'kind': 'station_preparation', 'status': status}])
                self.assertNotIn('PRIVATE', json.dumps(result))
                self.assertEqual(self.database.read_bytes(), before)
                self.fence.assert_not_called()
                self.assertEqual(self.receipt['phase'], 'begun')

    def test_all_real_closed_workflow_statuses_allow_quiescence(self):
        for status in CLOSED:
            self.workflow(status, identity=status)
        self.assertEqual(self.quiesce()['phase'], 'quiesced')
        self.fence.assert_called_once_with(self.receipt)

    def test_running_creator_generation_and_setup_suggestion_also_refuse(self):
        for table, kind in (('creator_draft_generations', 'creator_generation'),
                            ('station_setup_suggestions', 'station_suggestion')):
            with self.subTest(table=table):
                with sqlite3.connect(self.database) as db:
                    db.execute('INSERT INTO ' + table + ' VALUES(?,?,?)', ('authoring', 'station', json.dumps({'status': 'running', 'input': 'PRIVATE'})))
                result = self.quiesce()
                self.assertEqual(result['phase'], 'blocked_inflight')
                self.assertEqual(result['operations'], [{'id': 'authoring', 'kind': kind, 'status': 'running'}])
                self.fence.assert_not_called()
                with sqlite3.connect(self.database) as db:
                    db.execute('DELETE FROM ' + table)

    def test_pending_story_match_claim_refuses_and_settled_claims_do_not(self):
        with sqlite3.connect(self.database) as db:
            for article, status in (('matched', 'matched'), ('failed', 'failed'), ('retained', 'retained')):
                db.execute('INSERT INTO story_match_decisions VALUES(?,?,?)', (article, 'scope', json.dumps({'status': status})))
        self.assertEqual(self.quiesce()['phase'], 'quiesced')
        self.fence.reset_mock()
        with sqlite3.connect(self.database) as db:
            db.execute('INSERT INTO story_match_decisions VALUES(?,?,?)',
                       ('article', 'scope', json.dumps({'status': 'pending', 'prompt': 'PRIVATE'})))
        result = self.quiesce()
        self.assertEqual(result['phase'], 'blocked_inflight')
        self.assertEqual(result['operations'], [{'id': 'article', 'kind': 'story_match', 'status': 'pending'}])
        self.assertNotIn('PRIVATE', json.dumps(result))
        self.fence.assert_not_called()

    def test_succeeded_and_failed_authored_operations_are_closed(self):
        with sqlite3.connect(self.database) as db:
            for table in ('creator_draft_generations', 'station_setup_suggestions'):
                for status in ('succeeded', 'failed'):
                    db.execute('INSERT INTO ' + table + ' VALUES(?,?,?)', (status, 'station', json.dumps({'status': status})))
        self.assertEqual(self.quiesce()['phase'], 'quiesced')

    def test_only_explicit_boolean_override_allows_inflight_quiescence(self):
        self.workflow('running')
        for value in (False, 'false', 1):
            with self.subTest(value=value):
                self.assertEqual(self.quiesce(allow_inflight=value)['phase'], 'blocked_inflight')
                self.fence.assert_not_called()
        self.assertEqual(self.quiesce(allow_inflight=True)['phase'], 'quiesced')
        self.fence.assert_called_once_with(self.receipt)

    def test_report_is_bounded_and_indicates_omitted_operations(self):
        for index in range(25):
            self.workflow('running', identity=f'op-{index:03}')
        result = self.quiesce()
        self.assertEqual(result['phase'], 'blocked_inflight')
        self.assertEqual(len(result['operations']), 20)
        self.assertTrue(result['more_operations'])
        self.fence.assert_not_called()

    def test_missing_database_or_operation_schema_refuses_without_quiescing(self):
        with sqlite3.connect(self.database) as db:
            db.execute('DROP TABLE workflow_operations')
        with self.assertRaises((RuntimeError, sqlite3.Error)):
            self.quiesce()
        self.database.unlink()
        with self.assertRaises(RuntimeError):
            self.quiesce()
        self.assertFalse(self.database.exists())
        self.fence.assert_not_called()

    def test_long_operation_scan_hits_the_read_deadline_before_quiescence(self):
        with sqlite3.connect(self.database) as db:
            db.executemany('INSERT INTO workflow_operations VALUES(?,?,?,?,?,?,?)',
                           ((str(index), 'dialogue', 'station', 'story', 'done', '2026-10-19', '{}')
                            for index in range(1000)))
        before = self.database.read_bytes()
        with patch.object(remote.time, 'monotonic', side_effect=[0] + [6] * 100), \
                self.assertRaisesRegex(sqlite3.OperationalError, 'interrupted'):
            self.quiesce()
        self.assertEqual(self.database.read_bytes(), before)
        self.fence.assert_not_called()


if __name__ == '__main__':
    unittest.main()
