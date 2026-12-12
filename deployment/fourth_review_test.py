"""Fourth review regressions; only disposable host state and HTTP responses."""

from contextlib import contextmanager
import io
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch
from urllib.parse import urlsplit
from types import SimpleNamespace

import promote as p
import promote_test
import transition_test
import handoff_test
import move_host_remote


class StartupTests(unittest.TestCase):
    setUp = promote_test.PromotionTests.setUp
    execute = promote_test.PromotionTests.execute
    command = promote_test.PromotionTests.command

    def test_reacquiring_a_stale_permit_cannot_start_an_unselected_boot_job(self):
        transition_test.TransitionTests.legacy(self)
        p.pin_slot('green', self.old_selection)
        self.states['finalfm.service'] = 'inactive'
        (p.OPS / 'deploy.lock').write_bytes(b'green')
        original = p.deployment_lock

        @contextmanager
        def concurrent_boot():
            with original() as fd:
                # Exercise the former ExecCondition with actual flock ownership:
                # a boot job could enter as soon as reconciliation took the lock.
                condition = getattr(p, 'allow_start', None)
                if condition and condition('green'):
                    p.run('systemctl', 'start', p.slot_state.unit('green'))
                yield fd

        with patch.object(p, 'deployment_lock', concurrent_boot):
            p.reconcile()
        starts = [call.args[-1] for call in self.run.call_args_list
                  if call.args[:2] == ('systemctl', 'start')]
        self.assertEqual(starts, [p.slot_state.LEGACY])
        self.assertFalse(hasattr(p, 'allow_start'))
        self.assertFalse(hasattr(p, 'permit_start'))

    def test_first_standalone_adoption_imports_the_selected_legacy_layout(self):
        transition_test.TransitionTests.legacy(self)
        (self.root / 'live-slot').unlink()
        receipt = p.adopt_slots()
        self.assertEqual(receipt['status'], 'slots_adopted')
        self.assertEqual(p.slot_state.read_state(self.root)['selection'], str(self.old_selection))
        self.assertEqual(self.states[p.slot_state.LEGACY], 'inactive')
        self.assertEqual(self.states[p.slot_state.unit('green')], 'active')
        self.assertEqual(self.enabled, set())

    def test_serial_candidate_refuses_a_predecessor_that_has_not_fully_stopped(self):
        transition_test.TransitionTests.legacy(self)
        actual = self.run.side_effect

        def incomplete_stop(*args):
            result = actual(*args)
            if args[:2] == ('systemctl', 'stop') and args[-1] == p.slot_state.LEGACY:
                self.states[p.slot_state.LEGACY] = 'deactivating'
            return result

        self.run.side_effect = incomplete_stop
        with self.assertRaisesRegex(p.PromotionRefused, 'Predecessor did not fully stop'):
            p.adopt_slots()
        self.assertNotIn(unittest.mock.call('systemctl', 'start', p.slot_state.unit('green')),
                         self.run.call_args_list)

    def test_move_fence_cannot_overtake_a_manual_reconciler_holding_the_deploy_lock(self):
        with patch.object(move_host_remote, 'OPS', p.OPS), \
                patch.object(move_host_remote, 'unit_state', return_value={'LoadState': 'loaded'}), \
                patch.object(move_host_remote, 'command') as command:
            with p.deployment_lock(), self.assertRaisesRegex(p.PromotionRefused, 'Another deployment'):
                move_host_remote.maintenance_fence(True)
            self.assertFalse(p.maintenance_fenced())
            command.assert_not_called()
            move_host_remote.maintenance_fence(True)
            self.assertTrue(p.maintenance_fenced())
            self.run.reset_mock()
            self.assertEqual(p.reconcile()['status'], 'maintenance_fenced')
            self.run.assert_not_called()


class UpstreamIdentityTests(unittest.TestCase):
    def test_identical_web_assets_cannot_identify_a_different_responding_backend(self):
        with tempfile.TemporaryDirectory() as temporary:
            release = Path(temporary)
            assets = release / 'web/assets'
            assets.mkdir(parents=True)
            shell = b'<script src="/assets/app.js"></script>'
            (release / 'web/index.html').write_bytes(shell)
            (assets / 'app.js').write_bytes(b'exact same bundle')
            bodies = {'/health': b'{"status":"ok"}', '/sign-in': shell,
                      '/': shell, '/assets/app.js': b'exact same bundle'}
            for identity in (None, '127.0.0.1:8768', '127.0.0.1:8768, 127.0.0.1:8769',
                             '127.0.0.1:8769'):
                with self.subTest(identity=identity):
                    def response(request, timeout):
                        self.assertEqual(request.get_header('Host'), 'rill.example')
                        body = io.BytesIO(bodies[urlsplit(request.full_url).path])
                        body.headers = {} if identity is None else {'X-Rill-Upstream': identity}
                        return body
                    with patch.object(p.urllib.request, 'build_opener') as build, \
                            patch.object(p, 'run', return_value='42'), \
                            patch.object(p.time, 'sleep'), \
                            patch.object(Path, 'resolve', return_value=release / 'finalfm'):
                        build.return_value.open.side_effect = response
                        if identity == '127.0.0.1:8769':
                            p.web(p.LOCAL_ORIGIN, release, p.slot_state.unit('green'))
                        else:
                            with self.assertRaisesRegex(p.PromotionRefused, 'Nginx upstream'):
                                p.web(p.LOCAL_ORIGIN, release, p.slot_state.unit('green'))


class PruningTests(unittest.TestCase):
    def fixture(self):
        harness = handoff_test.HandoffTests()
        fixture = harness.fixture()
        self.addCleanup(fixture.doCleanups)
        model = harness.model(fixture)
        # A secrets-only deployment can have the exact same release and assets
        # in both processes while live truth has already committed green.
        pair = p.prepare_selection(fixture.previous, fixture.secrets['files'], fixture.secrets['secrets_blob_id'])
        p.pin_slot('green', pair)
        p.slot_state.write_state({'slot': 'green', 'selection': str(pair), 'lease_ready': True,
                                 'previous': {'selection': str(fixture.old_selection), 'lease_ready': True}}, fixture.root)
        state = model.read()
        state['states'][p.slot_state.unit('green')] = 'active'
        model.write(state)
        return fixture, model

    def test_matching_assets_on_the_old_receiver_do_not_authorize_pruning(self):
        fixture, model = self.fixture()

        def delayed_reload(*args):
            if args == ('systemctl', 'reload', 'nginx.service'):
                return ''
            return model.command(*args)

        fixture.run.side_effect = delayed_reload
        with patch.object(p.time, 'monotonic', side_effect=(0, 6)), \
                self.assertRaisesRegex(p.PromotionRefused, 'Nginx upstream'):
            p.reconcile()
        self.assertEqual(model.read()['route'], 'blue')
        self.assertEqual(set(model.read()['states'].values()), {'active', 'inactive'})
        self.assertEqual(model.read()['states'][p.slot_state.unit('blue')], 'active')
        self.assertEqual(model.read()['states'][p.slot_state.unit('green')], 'active')
        self.assertFalse(any(call.args[:2] == ('systemctl', 'stop') for call in fixture.run.call_args_list))

    def test_inactive_nginx_cannot_authorize_pruning(self):
        fixture, model = self.fixture()
        state = model.read()
        state['nginx_active'] = False
        model.write(state)
        result = p.reconcile()
        self.assertIn('pruning_deferred', result)
        self.assertEqual(model.read()['states'][p.slot_state.unit('blue')], 'active')
        self.assertEqual(model.read()['states'][p.slot_state.unit('green')], 'active')
        self.assertFalse(any(call.args[:2] == ('systemctl', 'stop') for call in fixture.run.call_args_list))


class ReloadStabilityTests(unittest.TestCase):
    def clock(self):
        ticks = iter(value / 10 for value in range(1000))
        return SimpleNamespace(monotonic=lambda: next(ticks), sleep=lambda _seconds: None)

    def test_a_live_response_followed_by_an_old_worker_response_does_not_finish_verification(self):
        responses = [None, p.PromotionRefused('Nginx upstream still answers from the old worker')] + [None] * 30
        with patch.object(p, 'time', self.clock()), patch.object(p, 'web', side_effect=responses) as web:
            p.web_after_reload(Path('/unused-fixture-release'), p.slot_state.unit('green'))
        self.assertGreater(web.call_count, 2)

    def test_continually_alternating_old_and_live_workers_refuse_pruning(self):
        responses = [None, p.PromotionRefused('Nginx upstream still answers from the old worker')] * 100
        with patch.object(p, 'time', self.clock()), patch.object(p, 'web', side_effect=responses), \
                self.assertRaisesRegex(p.PromotionRefused, 'Nginx upstream'):
            p.web_after_reload(Path('/unused-fixture-release'), p.slot_state.unit('green'))


if __name__ == '__main__':
    unittest.main(verbosity=2)
