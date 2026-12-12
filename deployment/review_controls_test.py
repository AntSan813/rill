"""Serving-state invariants and focused protection-removal controls."""

import inspect
import json
from pathlib import Path
import unittest
from unittest.mock import patch

import handoff_test
import promote as p
import promote_test
import transition_test


class RecoveryTests(unittest.TestCase):
    def setUp(self):
        self.fixture = handoff_test.HandoffTests().fixture()
        self.addCleanup(self.fixture.doCleanups)
        self.model = handoff_test.HandoffTests().model(self.fixture)

    def candidate(self):
        f = self.fixture
        pair = p.prepare_selection(f.candidate, f.secrets['files'], f.secrets['secrets_blob_id'])
        p.pin_slot('green', pair)
        return pair

    def test_boot_replaces_a_stale_upstream_with_the_durable_selection(self):
        self.candidate()
        p.slot_state.atomic_write(self.fixture.upstream, p.slot_state.upstream_text('green'))
        self.model.reboot()
        self.model.assert_serving()
        self.assertEqual(self.model.read()['route'], 'blue')

    def test_reconcile_removes_obsolete_slot_boot_links_without_restarting_live(self):
        self.candidate()
        p.run('systemctl', 'enable', 'finalfm@green.service')
        p.reconcile()
        self.model.assert_serving()
        self.assertEqual(self.model.read()['states']['finalfm@green.service'], 'inactive')

    def test_retry_of_selected_release_never_reopens_observation_or_restarts_it(self):
        f = self.fixture
        p.promote(f.candidate, f.secrets)
        truth = p.slot_state.read_state(f.root)
        f.observation.reset_mock()
        f.observation.side_effect = RuntimeError('must not reobserve a selected release')
        f.run.reset_mock()
        self.assertEqual(p.promote(f.candidate, f.secrets)['status'], 'already_deployed')
        self.assertEqual(p.slot_state.read_state(f.root), truth)
        f.observation.assert_not_called()
        self.assertFalse(any(call.args[:2] == ('systemctl', 'start') for call in f.run.call_args_list))
        self.model.assert_serving()

    def test_initialized_legacy_without_json_imports_once_before_boot_start(self):
        f = self.fixture
        transition_test.TransitionTests.legacy(f)
        state = self.model.read()
        state.update(states=f.states, enabled=sorted(f.enabled))
        self.model.write(state)
        self.model.prelease = f.previous
        (f.root / 'live-slot').unlink()
        self.model.reboot()
        self.model.assert_serving()
        self.assertIsNone(p.slot_state.read_state(f.root)['slot'])
        self.assertEqual(p.slot_state.read_state(f.root)['selection'], str(f.old_selection))

    def test_legacy_boot_restores_truth_after_partial_alias_switch(self):
        f = self.fixture
        transition_test.TransitionTests.legacy(f)
        # Also tell the process model this host's previous binary is pre-lease.
        self.model.prelease = f.previous
        state = self.model.read()
        state.update(states=f.states, enabled=sorted(f.enabled), route='blue')
        self.model.write(state)
        pair = self.candidate()
        p.select(pair, p.selected_link())
        self.model.reboot()
        self.model.assert_serving()
        self.assertEqual(p.selected_link().resolve(), f.old_selection)
        self.assertEqual(self.model.read()['states']['finalfm@green.service'], 'inactive')

    def test_stale_staging_symlink_cannot_block_selection_or_recovery(self):
        pair = self.candidate()
        p.selected_link().with_name('.selected-deploy').symlink_to(pair)
        p.select(pair, p.selected_link())
        self.model.reboot()
        self.model.assert_serving()

    def test_diagnostic_receipts_do_not_choose_what_serves(self):
        f = self.fixture
        p.promote(f.candidate, f.secrets)
        p.write_receipt(f.root / 'last-deploy.json', {'live_slot': 'blue', 'status': 'starting_candidate'})
        result = p.reconcile()
        self.assertEqual(result['status'], 'reconciled')
        self.assertEqual(result['live_slot'], 'green')
        self.assertEqual(json.loads((f.root / 'last-reconcile.json').read_text()), result)
        self.model.assert_serving()

    def test_deploy_lock_excludes_reconcile_without_changing_processes(self):
        self.candidate()
        with p.deployment_lock():
            p.run('systemctl', 'start', 'finalfm@green.service')
            before = self.model.read()
            with self.assertRaisesRegex(p.PromotionRefused, 'active'):
                p.reconcile()
            self.assertEqual(self.model.read(), before)
        p.reconcile()
        self.model.assert_serving()

    def test_fence_wins_over_reconcile_and_promotion(self):
        f = self.fixture
        (p.OPS / 'maintenance-fence').write_text('fixture maintenance\n')
        before = self.model.read()
        self.assertEqual(p.reconcile()['status'], 'maintenance_fenced')
        with self.assertRaisesRegex(p.PromotionRefused, 'fenced'):
            p.promote(f.candidate)
        self.assertEqual(self.model.read(), before)

    def test_commit_requires_disabled_started_ready_and_byte_verified_candidate(self):
        f = self.fixture
        write = p.slot_state.write_state
        def commit(state, root=None):
            if Path(state['selection']) != f.old_selection:
                self.assertFalse(self.model.read()['enabled'])
                self.assertEqual(self.model.read()['states']['finalfm@green.service'], 'active')
                f.readiness.assert_any_call('http://127.0.0.1:8769')
                f.web.assert_any_call('http://127.0.0.1:8769', f.candidate, 'finalfm@green.service')
            return write(state, root)
        with patch.object(p.slot_state, 'write_state', side_effect=commit):
            p.promote(f.candidate, f.secrets)
        self.model.assert_serving()

    def test_explicit_rollback_can_replace_an_unhealthy_selected_release(self):
        f = self.fixture
        p.promote(f.candidate, f.secrets)
        f.web.side_effect = promote_test.fail_release(f.candidate, RuntimeError('bad selected release'))
        self.assertEqual(p.restore_previous()['status'], 'previous_restored')
        self.assertEqual(p.selected_link().resolve(), f.old_selection)
        truth = p.slot_state.read_state(f.root)
        self.assertEqual(p.restore_previous()['status'], 'previous_restored')
        self.assertEqual(p.slot_state.read_state(f.root), truth)
        self.model.assert_serving()


    def test_explicit_rollback_does_not_depend_on_current_readiness(self):
        f = self.fixture
        p.promote(f.candidate, f.secrets)
        ready = f.readiness.side_effect
        def unavailable(origin):
            if origin.endswith(':8769'):
                raise OSError('selected process is unavailable')
            return ready(origin)
        f.readiness.side_effect = f.native_ready.side_effect = unavailable
        self.assertEqual(p.restore_previous()['status'], 'previous_restored')
        self.assertEqual(p.selected_link().resolve(), f.old_selection)
        self.model.assert_serving()

    def test_already_selected_rollback_target_cannot_report_unverified_success(self):
        f = self.fixture
        p.promote(f.candidate, f.secrets)
        p.restore_previous()
        f.web.side_effect = promote_test.fail_release(f.previous, RuntimeError('restored release unavailable'))
        with self.assertRaisesRegex(RuntimeError, 'restored release unavailable'):
            p.restore_previous()
        self.assertEqual(p.selected_link().resolve(), f.old_selection)
        self.assertNotEqual(json.loads((f.root / 'last-deploy.json').read_text())['status'], 'previous_restored')


class NegativeControlTests(unittest.TestCase):
    def detects(self, function, old, new, case):
        source = inspect.getsource(function)
        self.assertEqual(source.count(old), 1, 'Control must target a unique protection')
        namespace = {}
        exec(compile(source.replace(old, new), '<negative-control>', 'exec'), function.__globals__, namespace)
        with patch.object(p, function.__name__, namespace[function.__name__]):
            result = unittest.TestResult()
            case.run(result)
        self.assertTrue(result.failures or result.errors, 'Protection removal escaped: ' + str(result.errors))

    def test_status_only_readiness_is_detected(self):
        self.detects(p.ready, "body, content_type = get('/health/ready')",
                     "body, content_type = get('/health/ready')\n        return True",
                     transition_test.ReadinessTests('test_realistic_legacy_html_200_does_not_prove_lease_readiness'))

    def test_independent_application_boot_enablement_is_detected(self):
        self.detects(p.activate_selection, '    pin_slot(slot, pair)\n',
                     "    pin_slot(slot, pair)\n    run('systemctl', 'enable', service)\n",
                     RecoveryTests('test_commit_requires_disabled_started_ready_and_byte_verified_candidate'))

    def test_missing_route_repair_is_detected(self):
        self.detects(p.reconcile,
                     '        slot_state.switch_upstream(root=CURRENT.parent, path=UPSTREAM, run=run, reload=nginx_active)\n', '',
                     RecoveryTests('test_boot_replaces_a_stale_upstream_with_the_durable_selection'))

    def test_reusing_staging_symlink_names_is_detected(self):
        self.detects(p.select, "temporary = link.with_name('.' + link.name + '-deploy-' + uuid.uuid4().hex)",
                     "temporary = link.with_name('.' + link.name + '-deploy')",
                     RecoveryTests('test_stale_staging_symlink_cannot_block_selection_or_recovery'))

    def test_short_drain_wait_is_detected(self):
        self.detects(p.wait_for_drain, 'seconds=DRAIN_WAIT_SECONDS', 'seconds=735',
                     transition_test.ReadinessTests('test_drain_wait_covers_systemd_deadline_and_cleanup'))


if __name__ == '__main__':
    unittest.main(verbosity=2)
