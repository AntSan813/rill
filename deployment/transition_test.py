"""Legacy transition and bounded readiness/drain controls; disposable fixtures only."""

import io
import json
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import threading
import urllib.error
import unittest
from unittest.mock import patch

import promote as p
import promote_test

REAL_READY = p.ready
LEGACY_HTML = (b'<!doctype html><html lang="en"><head><meta charset="UTF-8" />'
               b'<script type="module" crossorigin src="/assets/index-Dj71s.js"></script>'
               b'</head><body><div id="root"></div></body></html>')


@contextmanager
def legacy_http():
    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            body = b'{"status":"ok"}\n' if self.path == '/health' else LEGACY_HTML
            self.send_response(200)
            self.send_header('Content-Type', 'application/json' if self.path == '/health' else 'text/html; charset=utf-8')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_args):
            pass
    server = ThreadingHTTPServer(('127.0.0.1', 0), Handler)
    assert server.server_port not in {8768, 8769}
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield f'http://127.0.0.1:{server.server_port}'
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=3)


class TransitionTests(unittest.TestCase):
    setUp = promote_test.PromotionTests.setUp
    execute = promote_test.PromotionTests.execute
    command = promote_test.PromotionTests.command
    assert_live = promote_test.PromotionTests.assert_live
    assert_no_nginx_stop = promote_test.PromotionTests.assert_no_nginx_stop

    def legacy(self):
        state = p.slot_state.read_state(self.root)
        p.slot_state.write_state({**state, 'slot': None, 'lease_ready': False}, self.root)
        (self.root / 'slots/blue').unlink()
        self.operator.unlink()
        self.states['finalfm@blue.service'] = 'inactive'
        self.states['finalfm.service'] = 'active'
        self.enabled = {'finalfm.service'}
        def native(origin):
            slot = next((slot for slot, port in p.slot_state.PORTS.items() if origin.endswith(':' + str(port))), None)
            pin = self.root / 'slots' / slot if slot else None
            return bool(pin and pin.is_symlink() and (pin / 'release').resolve() != self.previous)
        self.native_ready.side_effect = native
        self.readiness.side_effect = lambda origin: self.native_ready(origin)

    def test_adoption_uses_current_release_without_overlapping_legacy_work(self):
        self.legacy()
        actual = self.run.side_effect
        def command(*args):
            if args == ('systemctl', 'start', 'finalfm@green.service'):
                self.assertEqual(self.states['finalfm.service'], 'inactive')
                self.assertEqual(p.slot_state.read_state(self.root)['slot'], None)
            return actual(*args)
        self.run.side_effect = command
        receipt = p.adopt_slots()
        self.assertEqual(receipt['status'], 'slots_adopted')
        self.assert_live('green', self.previous)
        self.assertFalse(p.slot_state.read_state(self.root)['lease_ready'])
        self.assertEqual((self.root / 'slots/green').resolve(), self.old_selection)
        self.assert_no_nginx_stop()
        self.run.reset_mock()
        self.assertEqual(p.adopt_slots()['status'], 'slots_already_adopted')
        self.assertFalse(any(c.args[1] in {'stop', 'start'} for c in self.run.call_args_list))

    def test_legacy_html_adoption_and_serial_rollback_preserve_non_overlap(self):
        self.legacy()
        native = self.native_ready.side_effect
        with legacy_http() as origin:
            self.native_ready.side_effect = lambda _origin: REAL_READY(origin)
            p.adopt_slots()
        self.assertFalse(p.slot_state.read_state(self.root)['lease_ready'])
        self.native_ready.side_effect = native
        p.promote(self.candidate, self.secrets, serial_upgrade=True)
        self.assertFalse(p.slot_state.read_state(self.root)['previous']['lease_ready'])
        # The retained pre-lease release uses the same path with a serial stop.
        p.restore_previous()
        self.assert_live('green', self.previous)
        self.assertFalse(p.slot_state.read_state(self.root)['lease_ready'])
        self.assertEqual(self.states['finalfm@blue.service'], 'inactive')

    def test_adoption_refuses_missing_bootstrap_before_stopping_legacy(self):
        self.legacy()
        self.unit.unlink()
        with self.assertRaisesRegex(p.PromotionRefused, 'Bootstrap slot units'):
            p.adopt_slots()
        self.assertEqual(self.states['finalfm.service'], 'active')
        self.assertFalse(any(c.args[1] in {'stop', 'start'} for c in self.run.call_args_list))

    def test_reconcile_repairs_serial_gap_before_retrying_adoption(self):
        self.legacy()
        p.pin_slot('green', self.old_selection)
        self.states['finalfm.service'] = 'inactive'
        self.states['finalfm@green.service'] = 'active'
        p.reconcile()
        self.assertEqual(self.states['finalfm@green.service'], 'inactive')
        self.assertEqual(self.states['finalfm.service'], 'active')
        calls = self.run.call_args_list
        self.assertLess(calls.index(unittest.mock.call('systemctl', 'stop', 'finalfm@green.service')),
                        calls.index(unittest.mock.call('systemctl', 'start', 'finalfm.service')))
        self.assertEqual(p.adopt_slots()['status'], 'slots_adopted')
        self.assert_live('green', self.previous)

    def test_adoption_retry_starts_the_selected_backend_before_reporting_success(self):
        self.legacy()
        p.adopt_slots()
        self.states['finalfm@green.service'] = 'inactive'
        self.enabled.clear()
        self.assertEqual(p.adopt_slots()['status'], 'slots_already_adopted')
        self.assertEqual(self.states['finalfm@green.service'], 'active')
        self.assertEqual(self.enabled, set())

    def test_adopted_prelease_release_requires_serial_upgrade(self):
        self.legacy()
        p.adopt_slots()
        self.run.reset_mock()
        with self.assertRaisesRegex(p.PromotionRefused, 'lease readiness'):
            p.promote(self.candidate, self.secrets)
        self.assert_live('green', self.previous)
        self.assertFalse(any(c.args[1] in {'stop', 'start'} for c in self.run.call_args_list))

    def test_serial_upgrade_can_transition_directly_from_legacy(self):
        self.legacy()
        actual = self.run.side_effect
        def command(*args):
            if args == ('systemctl', 'start', 'finalfm@green.service'):
                self.assertEqual(self.states['finalfm.service'], 'inactive')
            return actual(*args)
        self.run.side_effect = command
        receipt = p.promote(self.candidate, self.secrets, serial_upgrade=True)
        self.assertEqual(receipt['status'], 'deployed')
        self.assert_live('green', self.candidate)
        self.assertEqual(self.states['finalfm.service'], 'inactive')
        self.assertTrue(p.slot_state.read_state(self.root)['lease_ready'])
        self.assert_no_nginx_stop()

    def test_serial_stop_lost_reply_restarts_truth_before_any_candidate_start(self):
        self.legacy()
        actual = self.run.side_effect
        def command(*args):
            result = actual(*args)
            if args == ('systemctl', 'stop', 'finalfm.service'):
                raise RuntimeError('stop reply lost after exit')
            return result
        self.run.side_effect = command
        with self.assertRaisesRegex(RuntimeError, 'stop reply lost'):
            p.promote(self.candidate, self.secrets, serial_upgrade=True)
        self.assertEqual(self.states['finalfm.service'], 'active')
        self.assertEqual(self.current.resolve(), self.previous)
        self.assertNotIn(unittest.mock.call('systemctl', 'start', 'finalfm@green.service'), self.run.call_args_list)
        self.assert_no_nginx_stop()

    def test_post_commit_serial_failure_promotes_old_selection_through_a_slot(self):
        self.legacy()
        actual = self.run.side_effect
        def command(*args):
            if args == ('systemctl', 'start', 'finalfm@blue.service'):
                self.assertEqual(self.states['finalfm@green.service'], 'inactive')
                self.assertEqual((self.root / 'slots/blue').resolve(), self.old_selection)
            return actual(*args)
        self.run.side_effect = command
        self.observation.side_effect = RuntimeError('candidate unready')
        with self.assertRaisesRegex(RuntimeError, 'candidate unready'):
            p.promote(self.candidate, self.secrets, serial_upgrade=True)
        self.assert_live('blue', self.previous)
        self.assertEqual(p.secret_files.parse_files(p.current_secret_files()), self.old)
        self.assertEqual(self.states['finalfm@green.service'], 'inactive')
        self.assertFalse(p.slot_state.read_state(self.root)['lease_ready'])

    def test_historical_first_install_without_lease_still_refuses_overlap(self):
        state = p.slot_state.read_state(self.root)
        p.slot_state.write_state({**state, 'lease_ready': False}, self.root)
        self.native_ready.return_value = False
        self.readiness.return_value = False
        with self.assertRaisesRegex(p.PromotionRefused, 'lacks lease readiness'):
            p.promote(self.candidate)
        self.assert_live('blue', self.previous)
        self.assertFalse(any(c.args[1] in {'start', 'stop'} for c in self.run.call_args_list))

    def test_native_promotion_after_serial_upgrade_preserves_overlap(self):
        self.legacy()
        p.promote(self.candidate, self.secrets, serial_upgrade=True)
        another = self.root / 'next-native'
        another.mkdir()
        actual = self.run.side_effect
        def command(*args):
            if args == ('systemctl', 'start', 'finalfm@blue.service'):
                self.assertEqual(self.states['finalfm@green.service'], 'active')
            return actual(*args)
        self.run.side_effect = command
        self.run.reset_mock()
        self.assertEqual(p.promote(another, self.secrets)['status'], 'deployed')
        self.assert_live('blue', another)
        calls = self.run.call_args_list
        self.assertLess(calls.index(unittest.mock.call('systemctl', 'start', 'finalfm@blue.service')),
                        calls.index(unittest.mock.call('systemctl', 'stop', '--no-block', 'finalfm@green.service')))

    def test_failed_prelease_restore_stops_it_before_native_fallback_start(self):
        self.legacy()
        p.promote(self.candidate, self.secrets, serial_upgrade=True)
        actual = self.run.side_effect
        def command(*args):
            if args == ('systemctl', 'start', 'finalfm@green.service'):
                self.assertEqual(self.states['finalfm@blue.service'], 'inactive')
            return actual(*args)
        self.run.side_effect = command
        self.observation.side_effect = RuntimeError('restored prelease failed observation')
        with self.assertRaisesRegex(RuntimeError, 'restored prelease failed observation'):
            p.restore_previous()
        self.assert_live('green', self.candidate)
        self.assertEqual(self.states['finalfm@green.service'], 'active')
        self.assertEqual(self.states['finalfm@blue.service'], 'inactive')
        self.assertNotIn('rollback_reason', json.loads((self.root / 'last-deploy.json').read_text()))

    def test_receipt_is_deployed_before_full_old_slot_drain_is_recorded(self):
        self.drain = True
        def drain(service):
            receipt = json.loads((self.root / 'last-deploy.json').read_text())
            self.assertEqual(receipt['status'], 'deployed')
            self.assertTrue(receipt['old_slot_stop_requested'])
            self.assertFalse(receipt['old_slot_drained'])
            return True
        self.drain_wait.side_effect = drain
        receipt = p.promote(self.candidate)
        self.assertTrue(receipt['old_slot_drained'])
        self.assertEqual(json.loads((self.root / 'last-deploy.json').read_text()), receipt)


class ReadinessTests(unittest.TestCase):
    def response(self, body=b'', content_type=None):
        result = io.BytesIO(body)
        result.status = 200
        result.headers = {} if content_type is None else {'Content-Type': content_type}
        return result

    def test_realistic_legacy_html_200_does_not_prove_lease_readiness(self):
        with patch.object(p.urllib.request, 'build_opener') as opener:
            opener.return_value.open.side_effect = [self.response(LEGACY_HTML, 'text/html; charset=utf-8'),
                                                   self.response(b'{"status":"ok"}', 'application/json')]
            self.assertFalse(p.ready('http://fixture.invalid'))

    def test_native_readiness_requires_exact_json_shape_and_content_type(self):
        cases = ((b'{"status":"ready"}', 'application/json', True),
                 (b'{"status":"ready"}\n', 'application/json', True),
                 (b'', None, False),  # Current companion handler, not the required JSON protocol.
                 (b'{"status":"ready"}', 'text/html; charset=utf-8', False),
                 (b'{"status":"ready"}', None, False),
                 (b'{"status":"ok"}', 'application/json', False),
                 (b'{"status":"ready","worker":true}', 'application/json', False),
                 (b'not json', 'application/json', False),
                 (b' ' * 4097 + b'{"status":"ready"}', 'application/json', False))
        for body, content_type, native in cases:
            with self.subTest(body=body[:50], content_type=content_type), \
                    patch.object(p.urllib.request, 'build_opener') as opener:
                opener.return_value.open.side_effect = [self.response(body, content_type),
                                                       self.response(b'{"status":"ok"}', 'application/json')]
                self.assertEqual(p.ready('http://fixture.invalid'), native)
                self.assertEqual(opener.return_value.open.call_count, 1 if native else 2)

    def test_observation_rejects_liveness_after_native_readiness_disappears(self):
        with patch.object(p, 'ready', return_value=False), self.assertRaisesRegex(p.PromotionRefused, 'lost lease readiness'):
            p.observe('http://fixture.invalid')

    def test_ready_falls_back_only_for_404_and_checks_legacy_health_body(self):
        for status, fallback in ((404, True), (503, False), (401, False)):
            with self.subTest(status=status), patch.object(p.urllib.request, 'build_opener') as opener:
                error = urllib.error.HTTPError('http://fixture.invalid/health/ready', status, 'fixture', {}, None)
                opener.return_value.open.side_effect = [error, self.response(b'{"status":"ok"}')]
                if fallback:
                    self.assertFalse(p.ready('http://fixture.invalid'))
                    self.assertEqual([c.args[0].full_url for c in opener.return_value.open.call_args_list],
                                     ['http://fixture.invalid/health/ready','http://fixture.invalid/health'])
                else:
                    with self.assertRaises(urllib.error.HTTPError):
                        p.ready('http://fixture.invalid')
                    self.assertEqual(opener.return_value.open.call_count, 1)

    def test_wait_ready_is_bounded_and_does_not_mask_503_as_liveness(self):
        with patch.object(p, 'ready', side_effect=OSError('not listening')), self.assertRaisesRegex(p.PromotionRefused, 'timed out'):
            p.wait_ready('http://fixture.invalid', seconds=0)

    def test_observation_checks_readiness_and_fails_on_later_unready_response(self):
        with patch.object(p, 'ready', side_effect=[True, OSError('unready')]) as ready, \
                patch.object(p, 'OBSERVE_SECONDS', .001), patch.object(p.time, 'monotonic', return_value=0), \
                patch.object(p.time, 'sleep'), self.assertRaisesRegex(OSError,'unready'):
            p.observe('http://fixture.invalid')
        self.assertEqual(ready.call_count, 2)

    def test_full_byte_verification_retries_the_worker_reload_race(self):
        with patch.object(p, 'web', side_effect=[p.PromotionRefused('Served HTML differs'), None, None]) as web, \
                patch.object(p.time, 'monotonic', side_effect=[0, .1, .2, .8]), patch.object(p.time, 'sleep'):
            p.web_after_reload('fixture-release', 'fixture-service')
        self.assertEqual(web.call_count, 3)

    def test_drain_wait_records_exit_and_has_a_finite_bound(self):
        with patch.object(p, 'stopped', side_effect=[False,True]), patch.object(p.time, 'sleep'):
            self.assertTrue(p.wait_for_drain('fixture-service'))
        with patch.object(p, 'stopped', return_value=False):
            self.assertFalse(p.wait_for_drain('fixture-service', seconds=0))

    def test_drain_wait_covers_systemd_deadline_and_cleanup(self):
        self.assertEqual(p.STOP_SECONDS, 780)
        with patch.object(p, 'stopped', side_effect=[False, False, True]), \
                patch.object(p.time, 'monotonic', side_effect=[0, 725, 785]), patch.object(p.time, 'sleep'):
            self.assertTrue(p.wait_for_drain('fixture-service'))
        with patch.object(p.subprocess, 'check_output', return_value='') as command:
            p.run('systemctl', 'stop', 'fixture-service')
        self.assertEqual(command.call_args.kwargs['timeout'], 795)
