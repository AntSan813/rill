"""SIGKILL at each real boundary, followed by the same retry/boot reconciler.

Only temporary files and modeled commands are used. Child processes call
os._exit, so Python exception handlers and finally blocks cannot repair a crash.
Application slots have no boot jobs. Reconciliation starts the selected
application under exclusion, and fenced boot reconciliation starts none.
"""

from contextlib import ExitStack
import json
import os
from pathlib import Path
import unittest
from unittest.mock import patch

import promote as p
import promote_test
import transition_test


class HandoffTests(unittest.TestCase):
    def fixture(self, legacy=False):
        fixture = promote_test.PromotionTests('test_success_keeps_current_data_and_takes_backup')
        fixture.setUp()
        if legacy:
            transition_test.TransitionTests.legacy(fixture)
        return fixture

    def model(self, fixture):
        class Model:
            def __init__(self):
                self.path = fixture.root / 'systemd-model.json'
                self.prelease = (fixture.previous if not
                                 p.slot_state.read_state(fixture.root)['lease_ready'] else None)
                self.write({'states': fixture.states, 'enabled': sorted(fixture.enabled),
                            'route': 'blue', 'nginx_active': True, 'validated_route': 'blue',
                            'ready': {}, 'bytes': {}})

            def read(self):
                return json.loads(self.path.read_text())

            def write(self, state):
                self.path.write_text(json.dumps(state))

            def release(self, service):
                if service == p.slot_state.LEGACY:
                    return fixture.previous
                slot = next(name for name in p.slot_state.PORTS if p.slot_state.unit(name) == service)
                return (fixture.root / 'slots' / slot / 'release').resolve(strict=True)

            def readiness(self, origin, *_args, **_kwargs):
                slot = next(name for name, port in p.slot_state.PORTS.items() if origin.endswith(':' + str(port)))
                state = self.read()
                service = (p.slot_state.LEGACY if slot == 'blue' and
                           state['states'][p.slot_state.LEGACY] == 'active' else p.slot_state.unit(slot))
                assert state['states'][service] == 'active', 'readiness checked a stopped application'
                state['ready'][service] = str(self.release(service))
                self.write(state)
                return self.release(service) != self.prelease

            def web(self, origin, release, service=None):
                assert service, 'byte checks must name the exact application'
                state = self.read()
                assert state['states'][service] == 'active', 'byte check targets an inactive application'
                assert self.release(service) == release, 'byte check targets a different release'
                if origin == p.LOCAL_ORIGIN:
                    slot = next((slot for slot in p.slot_state.PORTS if p.slot_state.unit(slot) == service), 'blue')
                    p.require(state['route'] == slot, 'Nginx upstream does not identify the selected backend')
                state['bytes'][service] = str(release)
                self.write(state)

            def assert_switch_ready(self):
                truth = p.slot_state.read_state(fixture.root)
                state = self.read()
                service = p.slot_state.unit(truth['slot']) if truth['slot'] else p.slot_state.LEGACY
                release = str((Path(truth['selection']) / 'release').resolve(strict=True))
                if truth['slot']:
                    assert not state['enabled'], 'application boot enablement survived serving commit'
                assert state['states'][service] == 'active', 'serving selection committed before startup'
                assert state['ready'].get(service) == release, 'serving selection committed before readiness'
                assert state['bytes'].get(service) == release, 'serving selection committed before byte checks'

            def assert_dependencies(self):
                truth = p.slot_state.read_state(fixture.root)
                selections = [truth['selection']]
                if truth['previous']:
                    selections.append(truth['previous']['selection'])
                for name in selections:
                    pair = Path(name)
                    assert pair.is_dir() and not pair.is_symlink(), 'missing authoritative selection'
                    assert pair.parent == p.selection_roots()[0].resolve(), 'selection escaped its root'
                    assert {path.name for path in pair.iterdir()} == {'release', 'secrets', 'release-secrets.json'}
                    release = (pair / 'release').resolve(strict=True)
                    assert release in {fixture.previous, fixture.candidate}, 'unknown selected artifact'
                    private = (pair / 'secrets').resolve(strict=True)
                    assert private.is_dir() and private.parent == p.selection_roots()[1].resolve()
                    files = {name: p.private_file(private / name, optional=name != 'runtime.env', **p.file_policy(name))
                             for name in p.secret_files.FILES}
                    assert p.secret_files.parse_files(files) == (fixture.new if release == fixture.candidate else fixture.old)
                    metadata = json.loads(p.private_file(pair / 'release-secrets.json'))
                    assert metadata == {'artifact_sha256': release.name,
                                        'secrets_blob_id': 'b' * 40 if release == fixture.candidate else None}

            def derived_route(self):
                return next(slot for slot in p.slot_state.PORTS
                            if fixture.upstream.read_text() == p.slot_state.upstream_text(slot))

            def assert_target(self, state, route):
                truth = p.slot_state.read_state(fixture.root)
                target = (p.slot_state.LEGACY if route == 'blue' and truth['slot'] is None
                          else p.slot_state.unit(route))
                assert state['states'][target] == 'active', 'nginx targets an inactive application'

            def command(self, *args):
                state = self.read()
                fixture.states = state['states']
                fixture.enabled = set(state['enabled'])
                if args == ('systemctl', 'show', 'nginx.service', '--property=ActiveState', '--value'):
                    return 'active' if state['nginx_active'] else 'inactive'
                app_command = len(args) > 2 and args[-1] in p.slot_state.app_services()
                if app_command and args[:2] in {('systemctl', 'start'), ('systemctl', 'enable')}:
                    assert not (p.OPS / 'maintenance-fence').exists(), 'fenced writer was enabled or started'
                if app_command and args[:2] == ('systemctl', 'start'):
                    service = args[-1]
                    if state['states'][service] in {'inactive', 'failed'}:
                        for other, status in state['states'].items():
                            if other != service and status not in {'inactive', 'failed'}:
                                assert self.prelease not in {self.release(service), self.release(other)}, \
                                    'pre-lease writer overlap'
                    state['ready'].pop(service, None)
                    state['bytes'].pop(service, None)
                assert args != ('systemctl', 'stop', 'nginx.service'), 'nginx must never be stopped'
                result = fixture.command(*args)
                state.update(states=fixture.states, enabled=sorted(fixture.enabled))
                if args == ('nginx', '-t'):
                    state['validated_route'] = self.derived_route()
                if args == ('systemctl', 'reload', 'nginx.service'):
                    assert state['nginx_active'], 'cannot reload inactive nginx'
                    state['route'] = self.derived_route()
                    assert state['route'] == state['validated_route'], 'nginx reload skipped validation'
                    self.assert_target(state, state['route'])
                self.write(state)
                return result

            def reboot(self):
                state = self.read()
                assert not set(state['enabled']) & {p.slot_state.unit(slot) for slot in p.slot_state.PORTS}, \
                    'application slot has an independent boot job'
                state['states'] = {unit: 'inactive' for unit in p.slot_state.app_services()}
                state.update(nginx_active=False, route=None, validated_route=None, ready={}, bytes={})
                self.write(state)
                fixture.operator.unlink(missing_ok=True)
                p.reconcile()
                state = self.read()
                if not (p.OPS / 'maintenance-fence').exists():
                    route = self.derived_route()
                    assert state['validated_route'] == route, 'boot nginx include was not validated'
                    self.assert_target(state, route)
                    state.update(nginx_active=True, route=route)
                    self.write(state)

            def assert_serving(self):
                self.assert_dependencies()
                state = self.read()
                truth = p.slot_state.read_state(fixture.root)
                slot = truth['slot']
                service = p.slot_state.unit(slot) if slot else p.slot_state.LEGACY
                assert state['nginx_active'], state
                assert not set(state['enabled']) - ({p.slot_state.LEGACY} if slot is None else set()), state
                assert state['route'] == (slot or 'blue'), state
                assert state['states'][service] == 'active', state
                assert all(status == 'inactive' for unit, status in state['states'].items()
                           if unit != service), state
                pair = Path(truth['selection'])
                assert p.selected_link().resolve() == pair
                assert fixture.current.resolve() == (pair / 'release').resolve()
                if slot:
                    assert (fixture.root / 'slots' / slot).resolve() == pair
                    assert fixture.operator.readlink().name == slot + '.sock'
                else:
                    assert not fixture.operator.is_symlink()
                assert fixture.upstream.read_text() == p.slot_state.upstream_text(slot or 'blue')

        model = Model()
        fixture.run.side_effect = model.command
        fixture.native_ready.side_effect = model.readiness
        fixture.readiness.side_effect = model.readiness
        fixture.web.side_effect = model.web
        return model

    def sweep(self, kind, recovery):
        # The final, noncrashing run establishes the boundary count. Every
        # earlier process must actually die at the requested real boundary.
        for boundary in range(1, 220):
            with self.subTest(kind=kind, recovery=recovery, boundary=boundary):
                fixture = self.fixture(legacy=kind in {'serial', 'adoption', 'serial_rollback'})
                try:
                    model = self.model(fixture)
                    if kind == 'restore':
                        p.promote(fixture.candidate, fixture.secrets)
                    if kind in {'rollback', 'serial_rollback'}:
                        fixture.observation.side_effect = RuntimeError('fixture observation failed')
                    trace = fixture.root / 'crash-boundary.json'

                    def action():
                        if kind == 'adoption':
                            return p.adopt_slots()
                        if kind == 'restore':
                            return p.restore_previous()
                        try:
                            return p.promote(fixture.candidate, fixture.secrets,
                                             serial_upgrade=kind in {'serial', 'serial_rollback'})
                        except RuntimeError as error:
                            if kind not in {'rollback', 'serial_rollback'} or str(error) != 'fixture observation failed':
                                raise
                            return p.failure_receipt(error)

                    pid = os.fork()
                    if pid == 0:
                        counter = 0

                        def after(label):
                            nonlocal counter
                            counter += 1
                            if counter == boundary:
                                trace.write_text(json.dumps({'boundary': counter, 'label': label}))
                                os._exit(91)

                        try:
                            with ExitStack() as stack:
                                original_replace = os.replace

                                def replace(source, target):
                                    original_replace(source, target)
                                    if Path(target) == fixture.root / 'live-slot':
                                        model.assert_switch_ready()
                                    after('publish:' + str(Path(target).relative_to(fixture.root)))
                                stack.enter_context(patch.object(os, 'replace', side_effect=replace))
                                original_symlink = os.symlink

                                def symlink(target, path, *args, **kwargs):
                                    original_symlink(target, path, *args, **kwargs)
                                    after('symlink:' + str(Path(path).relative_to(fixture.root)))
                                stack.enter_context(patch.object(os, 'symlink', symlink))
                                original_unlink = os.unlink

                                def unlink(path, *args, **kwargs):
                                    original_unlink(path, *args, **kwargs)
                                    after('unlink:' + str(path))
                                stack.enter_context(patch.object(os, 'unlink', unlink))

                                def run(*args):
                                    result = model.command(*args)
                                    if args[:2] in {('systemctl', 'start'), ('systemctl', 'stop'),
                                                   ('systemctl', 'enable'), ('systemctl', 'disable'),
                                                   ('systemctl', 'reload')} or args == ('nginx', '-t'):
                                        after(' '.join(args))
                                    return result
                                fixture.run.side_effect = run
                                for name in ('wait_ready', 'web', 'observe'):
                                    original = getattr(p, name)

                                    def checked(*args, _original=original, _name=name, **kwargs):
                                        result = _original(*args, **kwargs)
                                        after(_name)
                                        return result
                                    stack.enter_context(patch.object(p, name, side_effect=checked))
                                action()
                            trace.write_text(json.dumps({'total': counter}))
                            os._exit(0)
                        except BaseException as error:
                            trace.write_text(json.dumps({'error': type(error).__name__, 'reason': str(error)}))
                            os._exit(92)
                    _, status = os.waitpid(pid, 0)
                    result = json.loads(trace.read_text())
                    code = os.waitstatus_to_exitcode(status)
                    self.assertIn(code, {0, 91}, result)
                    if code == 0:
                        self.assertEqual(boundary, result['total'] + 1)
                        model.assert_serving()
                        print(f'handoff crash sweep completed: {kind}/{recovery}, boundaries={result["total"]}', flush=True)
                        break
                    model.assert_dependencies()
                    if recovery == 'boot':
                        model.reboot()
                    else:
                        action()
                    model.assert_serving()
                finally:
                    fixture.doCleanups()
        else:
            self.fail('Crash sweep exceeded its finite step limit')

    def test_reboot_after_every_normal_promotion_boundary(self):
        self.sweep('normal', 'boot')

    def test_retry_after_every_normal_promotion_boundary(self):
        self.sweep('normal', 'retry')

    def test_reboot_after_every_serial_upgrade_boundary(self):
        self.sweep('serial', 'boot')

    def test_retry_after_every_serial_upgrade_boundary(self):
        self.sweep('serial', 'retry')

    def test_reboot_after_every_adoption_boundary(self):
        self.sweep('adoption', 'boot')

    def test_retry_after_every_adoption_boundary(self):
        self.sweep('adoption', 'retry')

    def test_reboot_after_every_failure_rollback_boundary(self):
        self.sweep('rollback', 'boot')

    def test_retry_after_every_failure_rollback_boundary(self):
        self.sweep('rollback', 'retry')

    def test_reboot_after_every_serial_failure_rollback_boundary(self):
        self.sweep('serial_rollback', 'boot')

    def test_retry_after_every_serial_failure_rollback_boundary(self):
        self.sweep('serial_rollback', 'retry')

    def test_reboot_after_every_explicit_restore_boundary(self):
        self.sweep('restore', 'boot')

    def test_retry_after_every_explicit_restore_boundary(self):
        self.sweep('restore', 'retry')

    def test_reconcile_stops_interrupted_prelease_rollback_before_restarting_native_live(self):
        fixture = self.fixture(legacy=True)
        try:
            model = self.model(fixture)
            p.promote(fixture.candidate, fixture.secrets, serial_upgrade=True)
            original = model.command

            def start_then_crash(*args):
                result = original(*args)
                if args[:2] == ('systemctl', 'start') and args[-1] == p.slot_state.unit('blue'):
                    os._exit(91)
                return result
            fixture.run.side_effect = start_then_crash
            pid = os.fork()
            if pid == 0:
                try:
                    p.restore_previous()
                except BaseException:
                    os._exit(92)
                os._exit(93)
            _, status = os.waitpid(pid, 0)
            self.assertEqual(os.waitstatus_to_exitcode(status), 91)
            fixture.run.side_effect = model.command
            self.assertEqual(p.slot_state.read_state(fixture.root)['slot'], 'green')
            self.assertEqual(model.read()['states'][p.slot_state.unit('blue')], 'active')
            model.assert_dependencies()
            p.reconcile()
            model.assert_serving()
        finally:
            fixture.doCleanups()


if __name__ == '__main__':
    unittest.main(verbosity=2)
