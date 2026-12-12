"""Live-slot and nginx switch checks use private files and injected commands."""

from pathlib import Path
import json
import os
import stat
import tempfile
import unittest
from unittest.mock import Mock, patch

import slot_state as slots


def select(root, slot):
    value = {'slot': slot, 'selection': str(root / 'selections' / ('a' * 32)),
             'lease_ready': slot is not None, 'previous': None}
    slots.write_state(value, root=root)
    return value


class LiveSlotTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.state = self.root / 'live-slot'

    def test_absent_state_keeps_the_legacy_transition_fallback(self):
        self.assertIsNone(slots.live_slot(self.root))
        self.assertEqual(slots.live_service(self.root), 'finalfm.service')
        self.assertEqual(slots.live_port(self.root), 8768)

    def test_green_state_controls_port_and_service_and_is_read_again(self):
        select(self.root, 'green')
        with patch.object(slots, 'ROOT', self.root):
            self.assertEqual(slots.live_slot(), 'green')
            self.assertEqual(slots.live_port(), 8769)
            self.assertEqual(slots.live_service(), 'finalfm@green.service')
            select(self.root, 'blue')
            self.assertEqual(slots.live_service(), 'finalfm@blue.service')
            self.assertEqual(slots.live_port(), 8768)

    def test_invalid_state_cannot_silently_fall_back_to_blue_or_legacy(self):
        for value in ('', 'blue', 'green', 'Green', 'blue\ngreen', '../green', '"green"', '{}', '[]'):
            self.state.write_text(value)
            for discover in (slots.live_slot, slots.live_port, slots.live_service):
                with self.subTest(value=value, discover=discover.__name__), self.assertRaises(ValueError):
                    discover(self.root)

    def test_legacy_state_still_pins_the_exact_selection(self):
        value = select(self.root, None)
        self.assertEqual(slots.read_state(self.root), value)
        self.assertIsNone(slots.live_slot(self.root))
        self.assertEqual(slots.live_service(self.root), 'finalfm.service')

    def test_invalid_selection_and_previous_metadata_refuse_before_publication(self):
        selected = select(self.root, 'green')
        before = self.state.read_bytes()
        for changes in ({'selection': '/srv/unrelated'}, {'lease_ready': 1},
                        {'previous': {'selection': selected['selection'], 'lease_ready': 'true'}},
                        {'previous': {'selection': '/srv/unrelated', 'lease_ready': True}}, {'slot': 'red'}):
            with self.subTest(changes=changes), self.assertRaises(ValueError):
                slots.write_state({**selected, **changes}, root=self.root)
            self.assertEqual(self.state.read_bytes(), before)

    def test_linked_state_refuses_both_valid_and_missing_targets(self):
        target = self.root / 'other-state'
        target.write_text(json.dumps({'slot': 'green', 'selection': str(self.root / 'selections' / ('a' * 32)),
                                      'lease_ready': True, 'previous': None}))
        self.state.symlink_to(target)
        for missing in (False, True):
            if missing:
                target.unlink()
            for discover in (slots.live_slot, slots.live_port, slots.live_service):
                with self.subTest(missing=missing, discover=discover.__name__), self.assertRaises(ValueError):
                    discover(self.root)


class AtomicRoutingTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.include = self.root / 'rill-upstream.conf'
        self.before = slots.upstream_text('blue').encode()
        self.after = slots.upstream_text('green').encode()
        self.include.write_bytes(self.before)
        self.include.chmod(0o644)
        select(self.root, 'green')

    def test_atomic_write_keeps_open_readers_complete_and_sets_public_mode_under_private_umask(self):
        previous_umask = os.umask(0o077)
        self.addCleanup(os.umask, previous_umask)
        replace = os.replace
        replacements = []
        with self.include.open('rb') as reader:
            inode = os.fstat(reader.fileno()).st_ino

            def replace_complete(source, target):
                # Before publication, both a fresh reader and the already open
                # descriptor must still see the whole previous configuration.
                self.assertEqual(self.include.read_bytes(), self.before)
                self.assertEqual(reader.read(), self.before)
                reader.seek(0)
                self.assertEqual(Path(source).read_bytes(), self.after)
                self.assertEqual(stat.S_IMODE(Path(source).stat().st_mode), 0o644)
                replacements.append((Path(source), Path(target)))
                return replace(source, target)

            with patch.object(slots.os, 'replace', side_effect=replace_complete):
                slots.atomic_write(self.include, self.after)
            self.assertEqual(reader.read(), self.before)
            self.assertNotEqual(self.include.stat().st_ino, inode)
        self.assertEqual(self.include.read_bytes(), self.after)
        self.assertEqual(stat.S_IMODE(self.include.stat().st_mode), 0o644)
        self.assertEqual(len(replacements), 1)
        self.assertEqual(replacements[0][1], self.include)
        self.assertEqual(set(self.root.iterdir()), {self.include, self.root / 'live-slot'})

    def test_switch_validates_complete_candidate_and_only_reloads_nginx(self):
        commands = []

        def run(*command):
            self.assertEqual(self.include.read_bytes(), self.after)
            commands.append(command)

        slots.switch_upstream(root=self.root, path=self.include, run=run)
        self.assertEqual(commands, [('nginx', '-t'), ('systemctl', 'reload', 'nginx.service')])
        self.assertEqual(self.include.read_bytes(), self.after)

    def test_nginx_validation_failure_retains_derived_include_without_reload(self):
        commands = []

        def refuse(*command):
            self.assertEqual(self.include.read_bytes(), self.after)
            commands.append(command)
            raise RuntimeError('fixture nginx validation refused')

        with self.assertRaisesRegex(RuntimeError, 'validation refused'):
            slots.switch_upstream(root=self.root, path=self.include, run=refuse)
        self.assertEqual(commands, [('nginx', '-t')])
        self.assertEqual(self.include.read_bytes(), self.after)
        self.assertEqual(stat.S_IMODE(self.include.stat().st_mode), 0o644)

    def test_reload_lost_reply_and_retry_project_the_same_durable_route(self):
        commands = []
        active_route = {'value': self.before}

        def reload_with_lost_reply(*command):
            commands.append(command)
            if command == ('nginx', '-t'):
                self.assertEqual(self.include.read_bytes(), self.after)
                return
            self.assertEqual(command, ('systemctl', 'reload', 'nginx.service'))
            active_route['value'] = self.include.read_bytes()
            if len(commands) == 2:
                self.assertEqual(active_route['value'], self.after)
                raise RuntimeError('fixture reload reply lost after applying green')

        with self.assertRaisesRegex(RuntimeError, 'reply lost'):
            slots.switch_upstream(root=self.root, path=self.include, run=reload_with_lost_reply)
        self.assertEqual(commands, [('nginx', '-t'), ('systemctl', 'reload', 'nginx.service')])
        self.assertEqual(self.include.read_bytes(), self.after)
        self.assertEqual(active_route['value'], self.after)
        slots.switch_upstream(root=self.root, path=self.include, run=reload_with_lost_reply)
        self.assertEqual(commands, [('nginx', '-t'), ('systemctl', 'reload', 'nginx.service'),
                                    ('nginx', '-t'), ('systemctl', 'reload', 'nginx.service')])
        self.assertEqual(self.include.read_bytes(), self.after)
        self.assertEqual(active_route['value'], self.after)

    def test_boot_projects_and_validates_without_reloading_stopped_nginx(self):
        run = Mock()
        slots.switch_upstream(root=self.root, path=self.include, run=run, reload=False)
        self.assertEqual(self.include.read_bytes(), self.after)
        run.assert_called_once_with('nginx', '-t')

    def test_missing_state_refuses_without_using_an_independent_route(self):
        (self.root / 'live-slot').unlink()
        run = Mock()
        with self.assertRaises(ValueError):
            slots.switch_upstream(root=self.root, path=self.include, run=run)
        self.assertEqual(self.include.read_bytes(), self.before)
        run.assert_not_called()

    def test_missing_or_linked_include_refuses_before_commands_and_preserves_target(self):
        self.include.unlink()
        run = Mock()
        with self.assertRaises(ValueError):
            slots.switch_upstream(root=self.root, path=self.include, run=run)
        self.assertFalse(self.include.exists())
        target = self.root / 'real-include'
        target.write_bytes(self.before)
        self.include.symlink_to(target)
        for missing in (False, True):
            if missing:
                target.unlink()
            with self.subTest(missing=missing), self.assertRaises(ValueError):
                slots.switch_upstream(root=self.root, path=self.include, run=run)
            self.assertTrue(self.include.is_symlink())
            if not missing:
                self.assertEqual(target.read_bytes(), self.before)
        run.assert_not_called()

    def test_invalid_state_refuses_without_changing_routing_or_running_commands(self):
        (self.root / 'live-slot').write_text('{"slot":"red"}')
        run = Mock()
        with self.assertRaises(ValueError):
            slots.switch_upstream(root=self.root, path=self.include, run=run)
        self.assertEqual(self.include.read_bytes(), self.before)
        run.assert_not_called()


class OperatorAliasTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        self.runtime = self.root / 'run'
        self.runtime.mkdir()
        self.alias = self.runtime / 'operator.sock'
        self.state = self.root / 'live-slot'
        select(self.root, 'green')

    def test_boot_recreates_the_live_green_operator_alias_without_a_socket_yet(self):
        self.assertFalse(self.alias.is_symlink())
        slots.operator_alias('green', root=self.root, path=self.alias)
        self.assertTrue(self.alias.is_symlink())
        self.assertEqual(self.alias.readlink(), self.runtime / 'green.sock')
        self.assertEqual(list(self.runtime.iterdir()), [self.alias])

    def test_starting_idle_blue_cannot_repoint_the_live_green_alias(self):
        slots.operator_alias('green', root=self.root, path=self.alias)
        with patch.object(slots.os, 'replace') as replace:
            slots.operator_alias('blue', root=self.root, path=self.alias)
        replace.assert_not_called()
        self.assertEqual(self.alias.readlink(), self.runtime / 'green.sock')
        self.assertEqual(list(self.runtime.iterdir()), [self.alias])

    def test_invalid_live_state_refuses_and_preserves_the_existing_alias(self):
        self.alias.symlink_to(self.runtime / 'blue.sock')
        self.state.write_text('unknown\n')
        with patch.object(slots.os, 'replace') as replace, self.assertRaises(ValueError):
            slots.operator_alias('green', root=self.root, path=self.alias)
        replace.assert_not_called()
        self.assertEqual(self.alias.readlink(), self.runtime / 'blue.sock')
        self.assertEqual(list(self.runtime.iterdir()), [self.alias])


if __name__ == '__main__':
    unittest.main()
