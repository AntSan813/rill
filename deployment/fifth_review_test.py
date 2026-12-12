"""Fifth host review regressions; real locks with disposable service models."""

import copy
from types import SimpleNamespace
from unittest.mock import patch
import unittest

import move_host_remote as remote
import promote as p
import promote_test
import fourth_review_test


class MoveAbortTests(unittest.TestCase):
    execute = promote_test.PromotionTests.execute
    command = promote_test.PromotionTests.command

    def setUp(self):
        promote_test.PromotionTests.setUp(self)
        for name, value in {'OPS': self.root, 'CURRENT': self.current}.items():
            self.stack.enter_context(patch.object(remote, name, value))
        self.stack.enter_context(patch.object(remote, 'inspect', side_effect=self.inspect))
        self.stack.enter_context(patch.object(remote, 'namespace', return_value={'name': 'fixture'}))
        self.stack.enter_context(patch.object(remote.scheduled_backup, 'selected_artifact', return_value=self.previous))
        self.stack.enter_context(patch.object(remote, 'unit_state', side_effect=lambda unit:
                                 self.inspect('')['units'].get(unit, {'LoadState': 'not-found'})))
        self.stack.enter_context(patch.object(remote, 'command', side_effect=lambda *args, **kwargs: p.run(*args)))
        self.stack.enter_context(patch.object(remote, 'compose'))
        self.stack.enter_context(patch.object(remote, 'containers', return_value=['postgres']))
        self.stack.enter_context(patch.object(remote, 'local_health', return_value=True))
        self.stack.enter_context(patch.object(remote, 'inflight_operations', return_value=[]))

    def inspect(self, _ingress):
        return {'units': {unit: {'LoadState': 'loaded',
                                'ActiveState': self.states.get(unit, 'active'),
                                'UnitFileState': 'static' if unit.startswith('finalfm@') else 'enabled'}
                          for unit in remote.UNITS},
                'containers': [], 'release': self.previous.name, 'empty': False, 'check_mode': False}

    def begin(self):
        return remote.begin({'run': 'a' * 32, 'mode': 'cutover', 'role': 'source',
                             'source': 'fixture-source', 'target': 'fixture-target', 'ingress': 'cloudflare-tunnel'})

    def peer(self, receipt):
        return {'run': receipt['run'], 'role': 'target', 'target_started': False}

    def prelease_green(self):
        p.pin_slot('green', self.old_selection)
        state = p.slot_state.read_state(self.root)
        p.slot_state.write_state({**state, 'slot': 'green', 'lease_ready': False}, self.root)
        self.states.update({'finalfm@green.service': 'active', 'finalfm@blue.service': 'inactive'})
        self.native_ready.side_effect = lambda origin: origin.endswith(':' + str(p.slot_state.PORTS['blue']))
        self.readiness.side_effect = self.native_ready.side_effect

    def test_abort_refuses_serial_upgrade_after_quiescence_loses_the_deploy_lock(self):
        self.prelease_green()
        receipt = self.begin()
        with p.deployment_lock(), self.assertRaisesRegex(p.PromotionRefused, 'Another deployment'):
            remote.dispatch({'action': 'quiesce', 'run': receipt['run']})
        self.assertFalse(p.maintenance_fenced())
        p.promote(self.candidate, self.secrets, serial_upgrade=True)
        self.assertEqual(p.slot_state.live_slot(self.root), 'blue')
        receipt = remote.read_receipt(receipt['run'])
        self.run.reset_mock()
        with self.assertRaisesRegex(remote.Refused, 'serving selection changed since the move began'):
            remote.abort(receipt, self.peer(receipt))
        self.assertEqual(self.states['finalfm@blue.service'], 'active')
        self.assertEqual(self.states['finalfm@green.service'], 'inactive')
        self.run.assert_not_called()

    def test_abort_serially_restores_live_green_after_upgrade_dies_before_commit(self):
        self.prelease_green()
        receipt = self.begin()
        with p.deployment_lock(), self.assertRaises(p.PromotionRefused):
            remote.dispatch({'action': 'quiesce', 'run': receipt['run']})
        selected = p.prepare_selection(self.candidate, self.secrets['files'], self.secrets['secrets_blob_id'])
        with p.deployment_lock() as deployment, \
                patch.object(p.slot_state, 'write_state', side_effect=SystemExit('fixture death before commit')), \
                self.assertRaises(SystemExit):
            p.activate_selection('blue', selected, {'selection': str(self.old_selection), 'lease_ready': False},
                                 deployment, serial=True)
        self.assertEqual(p.slot_state.live_slot(self.root), 'green')
        self.assertEqual(self.states['finalfm@blue.service'], 'active')
        self.assertEqual(self.states['finalfm@green.service'], 'inactive')
        actual = self.run.side_effect

        def command(*args):
            if args == ('systemctl', 'start', 'finalfm@green.service'):
                self.assertEqual(self.states['finalfm@blue.service'], 'inactive', 'Abort overlapped an unleased predecessor')
            return actual(*args)

        self.run.side_effect = command
        receipt = remote.read_receipt(receipt['run'])
        self.assertEqual(remote.abort(receipt, self.peer(receipt))['phase'], 'aborted')
        self.assertEqual(self.states['finalfm@blue.service'], 'inactive')
        self.assertEqual(self.states['finalfm@green.service'], 'active')

    def test_abort_reconciles_current_selection_under_lock_instead_of_saved_app_activity(self):
        receipt = self.begin()
        remote.fence(receipt)
        # Even stale application activity must never supply the startup choice.
        receipt['saved_units']['finalfm@blue.service']['ActiveState'] = 'inactive'
        receipt['saved_units']['finalfm@green.service']['ActiveState'] = 'active'
        actual = self.run.side_effect

        def command(*args):
            if args[:2] == ('systemctl', 'start') and args[-1] in p.slot_state.app_services():
                with self.assertRaises(p.PromotionRefused), p.deployment_lock():
                    self.fail('Abort application startup was not deployment-excluded')
            return actual(*args)

        self.run.reset_mock()
        with patch.object(p, 'reconcile', wraps=p.reconcile) as reconcile:
            self.run.side_effect = command
            self.assertEqual(remote.abort(receipt, self.peer(receipt))['phase'], 'aborted')
            reconcile.assert_called_once()
        starts = [call.args[-1] for call in self.run.call_args_list
                  if call.args[:2] == ('systemctl', 'start') and call.args[-1] in p.slot_state.app_services()]
        self.assertEqual(starts, ['finalfm@blue.service'])
        self.assertEqual(self.states['finalfm@green.service'], 'inactive')
        self.assertFalse(p.maintenance_fenced())

    def test_abort_lock_contention_preserves_fence_and_receipt(self):
        receipt = self.begin()
        remote.fence(receipt)
        before = copy.deepcopy(receipt)
        self.run.reset_mock()
        with p.deployment_lock(), self.assertRaisesRegex(p.PromotionRefused, 'Another deployment'):
            remote.abort(receipt, self.peer(receipt))
        self.assertTrue(p.maintenance_fenced())
        self.assertEqual(receipt, before)
        self.run.assert_not_called()

    def test_abort_refuses_missing_selection_snapshot_before_clearing_the_fence(self):
        receipt = self.begin()
        remote.fence(receipt)
        del receipt['serving_selection']
        self.run.reset_mock()
        with self.assertRaisesRegex(remote.Refused, 'move receipt has no serving selection'):
            remote.abort(receipt, self.peer(receipt))
        self.assertTrue(p.maintenance_fenced())
        self.run.assert_not_called()


class NginxWorkerTests(unittest.TestCase):
    def test_waits_for_own_old_workers_and_ignores_another_master(self):
        commands = []
        def run(*args):
            commands.append(args)
            if args[:2] == ('systemctl', 'show'):
                return '100'
            return ('100 nginx: worker process\n100 nginx: worker process is shutting down' if len(commands) == 2 else
                    '100 nginx: worker process\n200 nginx: worker process is shutting down')
        with patch.object(p, 'run', side_effect=run), patch.object(p.time, 'sleep') as sleep:
            p.wait_for_nginx_workers()
        self.assertEqual(sleep.call_count, 1)
        self.assertEqual(commands.count(('ps', '-eo', 'ppid=,args=')), 2)

    def test_timeout_or_absent_workers_cannot_prune_an_old_listener(self):
        for titles in ('99 nginx: worker process\n99 nginx: worker process is shutting down', '',
                       '100 nginx: worker process'):
            harness = fourth_review_test.PruningTests()
            fixture, model = harness.fixture()
            self.addCleanup(harness.doCleanups)
            actual = fixture.run.side_effect
            fixture.run.side_effect = lambda *args: titles if args == ('ps', '-eo', 'ppid=,args=') else actual(*args)
            ticks = iter((0, 1, 91))
            clock = SimpleNamespace(monotonic=lambda: next(ticks), sleep=lambda _seconds: None)
            with self.subTest(titles=titles), patch.object(p, 'time', clock), \
                    self.assertRaisesRegex(p.PromotionRefused, 'Nginx workers have not drained'):
                p.reconcile()
            self.assertEqual(model.read()['states'][p.slot_state.unit('blue')], 'active')
            self.assertEqual(model.read()['states'][p.slot_state.unit('green')], 'active')
            self.assertFalse(any(call.args[:2] == ('systemctl', 'stop') for call in fixture.run.call_args_list))
            harness.doCleanups()

    def test_missing_master_or_failed_inspection_refuses_pruning(self):
        for pid in ('', '0', 'not-a-pid'):
            with self.subTest(pid=pid), patch.object(p, 'run', return_value=pid), \
                    self.assertRaisesRegex(p.PromotionRefused, 'Cannot identify nginx master'):
                p.wait_for_nginx_workers()
        with patch.object(p, 'run', side_effect=['99', OSError('fixture ps failed')]), self.assertRaises(OSError):
            p.wait_for_nginx_workers()


if __name__ == '__main__':
    unittest.main(verbosity=2)
