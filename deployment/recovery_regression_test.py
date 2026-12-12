"""The third review's three crash/fence failures, using disposable host models."""

import os
import unittest

import handoff_test
import promote as p


class RecoveryRegressionTests(unittest.TestCase):
    def fixture(self, *, legacy=False):
        harness = handoff_test.HandoffTests()
        fixture = harness.fixture(legacy=legacy)
        self.addCleanup(fixture.doCleanups)
        return fixture, harness.model(fixture)

    def crash(self, action):
        pid = os.fork()
        if pid == 0:
            try:
                action()
            except BaseException:
                os._exit(92)
            os._exit(93)
        _, status = os.waitpid(pid, 0)
        self.assertEqual(os.waitstatus_to_exitcode(status), 91, 'Expected a real process interruption')

    def test_failed_retry_never_stops_the_backend_nginx_targets(self):
        fixture, model = self.fixture()
        # This is after the actual activation and before the old journal's
        # commit: SIGKILL bypasses every exception/finally rollback handler.
        fixture.observation.side_effect = lambda *_args, **_kwargs: os._exit(91)
        self.crash(lambda: p.promote(fixture.candidate, fixture.secrets))
        fixture.observation.side_effect = None

        def failing_readiness(origin, *_args, **_kwargs):
            if origin.endswith(':8769'):
                raise p.PromotionRefused('fixture retry readiness failure')
            return True
        fixture.readiness.side_effect = failing_readiness
        with self.assertRaisesRegex(p.PromotionRefused, 'fixture retry readiness failure'):
            p.promote(fixture.candidate, fixture.secrets)
        state = model.read()
        self.assertEqual(state['route'], 'green', state)
        self.assertEqual(state['enabled'], [], state)
        self.assertEqual(state['states'][p.slot_state.unit('green')], 'active', state)
        fixture.readiness.side_effect = model.readiness
        model.reboot()
        model.assert_serving()

    def test_reboot_honors_a_persistent_host_move_fence(self):
        fixture, model = self.fixture()
        (p.OPS / 'maintenance-fence').write_text('host move cleanup\n')
        for service in p.slot_state.app_services():
            model.command('systemctl', 'stop', service)
            model.command('systemctl', 'disable', service)
        model.reboot()
        state = model.read()
        self.assertTrue(all(value == 'inactive' for value in state['states'].values()), state)
        self.assertEqual(state['enabled'], [], state)
        self.assertTrue((p.OPS / 'maintenance-fence').is_file())

    def test_adoption_retry_repairs_interrupted_rollback_before_success(self):
        fixture, model = self.fixture(legacy=True)
        fixture.observation.side_effect = RuntimeError('fixture adoption observation failure')
        original = model.command

        def stop_then_crash(*args):
            result = original(*args)
            if args[:2] == ('systemctl', 'stop') and args[-1] == p.slot_state.unit('green'):
                os._exit(91)
            return result
        fixture.run.side_effect = stop_then_crash
        self.crash(p.adopt_slots)
        fixture.run.side_effect = model.command
        fixture.observation.side_effect = None
        receipt = p.adopt_slots()
        self.assertIn(receipt['status'], {'slots_adopted', 'slots_already_adopted'})
        model.assert_serving()


if __name__ == '__main__':
    unittest.main(verbosity=2)
