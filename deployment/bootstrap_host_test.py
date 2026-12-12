"""Fresh-host plans use fake observations; no administrative command is run."""

from dataclasses import replace
from ipaddress import ip_address, ip_network
from pathlib import Path
import os
import subprocess
import tempfile
import unittest
from unittest.mock import patch

import bootstrap_host as b


class FirewallTests(unittest.TestCase):
    IPV6_REJECT = '2000::/3                   REJECT OUT  Anywhere (v6)\n'
    STATUS = ('Status: active\nDefault: deny (incoming), allow (outgoing), disabled (routed)\n'
              'To                         Action      From\n'
              '--                         ------      ----\n'
              '22/tcp                     ALLOW IN    Anywhere\n'
              '22/tcp (v6)                ALLOW IN    Anywhere (v6)\n' + IPV6_REJECT)

    def setUp(self):
        defaults = patch.object(b.Path, 'read_text', return_value='IPV6=yes\n')
        defaults.start()
        self.addCleanup(defaults.stop)

    def test_certification_requires_both_ssh_families(self):
        action = b.Action('firewall', 'ssh-only')
        for missing in ('', '22/tcp                     ALLOW IN    Anywhere\n',
                        '22/tcp (v6)                ALLOW IN    Anywhere (v6)\n'):
            with self.subTest(missing=missing), patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                    patch.object(b, 'run', return_value=self.STATUS.replace(missing, '') if missing else self.STATUS):
                self.assertEqual(b.is_satisfied(action, b.State()), not bool(missing))

    def test_certification_requires_global_ipv6_reject(self):
        replacements = ('', self.IPV6_REJECT.replace('REJECT OUT', 'DENY OUT'),
                        self.IPV6_REJECT.replace('REJECT OUT', 'REJECT IN'),
                        self.IPV6_REJECT.replace('2000::/3', '::/0'),
                        self.IPV6_REJECT.replace('Anywhere (v6)', '2001:db8::/32'),
                        self.IPV6_REJECT.replace('2000::/3', '2000::/3 443/tcp'))
        for replacement in replacements:
            with self.subTest(rule=replacement), patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                    patch.object(b, 'run', return_value=self.STATUS.replace(self.IPV6_REJECT, replacement)):
                self.assertFalse(b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State()))
        # UFW versions may label both the IPv6 destination and source.
        with patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                patch.object(b, 'run', return_value=self.STATUS.replace('2000::/3', '2000::/3 (v6)')):
            self.assertTrue(b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State()))

    def test_certification_requires_ufw_ipv6_enabled(self):
        for defaults in ('IPV6=no\n', '# IPV6=yes\n', '', 'IPV6=yes\nIPV6=no\n'):
            with self.subTest(defaults=defaults), patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                    patch.object(b, 'run', return_value=self.STATUS), \
                    patch.object(b.Path, 'read_text', return_value=defaults):
                self.assertFalse(b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State()))
        with patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                patch.object(b, 'run', return_value=self.STATUS), \
                patch.object(b.Path, 'read_text', side_effect=FileNotFoundError):
            self.assertFalse(b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State()))

    def test_repair_requires_ufw_ipv6_before_any_firewall_mutation(self):
        with patch.object(b, 'run', return_value=self.STATUS) as run, \
                patch.object(b.Path, 'read_text', return_value='IPV6=no\n'), \
                self.assertRaisesRegex(b.BootstrapError, 'IPV6=yes.*etc/default/ufw'):
            b.execute_action(b.Action('firewall', 'ssh-only'))
        run.assert_called_once_with('ufw', 'status', 'verbose')

    def test_repair_preserves_local_ipv6_and_uses_reject_for_global_destinations(self):
        with patch.object(b, 'run', return_value=self.STATUS) as run:
            b.execute_action(b.Action('firewall', 'ssh-only'))
        commands = [call.args for call in run.call_args_list]
        reject = ('ufw', 'prepend', 'reject', 'out', 'to', '2000::/3')
        self.assertIn(reject, commands)
        self.assertLess(commands.index(reject), commands.index(('ufw', '--force', 'enable')))
        self.assertEqual(set(commands), {
            ('ufw', 'status', 'verbose'), ('ufw', 'default', 'deny', 'incoming'),
            ('ufw', 'default', 'allow', 'outgoing'), ('ufw', 'allow', '22/tcp'),
            reject, ('ufw', '--force', 'enable')})
        blocked = ip_network(reject[-1])
        for destination in ('2001:db8::1', '2606:4700::1111'):
            self.assertIn(ip_address(destination), blocked)
        for destination in ('::1', 'fe80::1', 'ff02::1:ff00:1', 'fd00::1', '192.0.2.1'):
            self.assertNotIn(ip_address(destination), blocked)

    def test_certification_requires_reject_before_overlapping_ipv6_outbound_rules(self):
        for action in ('ALLOW', 'DENY'):
            shadow = f'Anywhere (v6) {action} OUT Anywhere (v6)\n'
            for before in (True, False):
                rules = shadow + self.IPV6_REJECT if before else self.IPV6_REJECT + shadow
                with self.subTest(action=action, before=before), \
                        patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                        patch.object(b, 'run', return_value=self.STATUS.replace(self.IPV6_REJECT, rules)):
                    self.assertEqual(b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State()), not before)

    def test_repair_refuses_existing_shadowed_reject_before_mutation(self):
        for action in ('ALLOW', 'DENY'):
            shadow = f'Anywhere (v6) {action} OUT Anywhere (v6)\n'
            with self.subTest(action=action), \
                    patch.object(b, 'run', return_value=self.STATUS.replace(self.IPV6_REJECT, shadow + self.IPV6_REJECT)) as run, \
                    self.assertRaisesRegex(b.BootstrapError, f'shadow.*{action} OUT'):
                b.execute_action(b.Action('firewall', 'ssh-only'))
            run.assert_called_once_with('ufw', 'status', 'verbose')

    def test_disjoint_outbound_rules_do_not_shadow_global_ipv6_reject(self):
        disjoint = ('Anywhere ALLOW OUT Anywhere\n192.0.2.0/24 DENY OUT Anywhere\n'
                    'fe80::/10 ALLOW OUT Anywhere (v6)\nfd00::/8 DENY OUT Anywhere (v6)\n')
        with patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                patch.object(b, 'run', return_value=self.STATUS.replace(self.IPV6_REJECT, disjoint + self.IPV6_REJECT)):
            self.assertTrue(b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State()))

    def test_repair_inserts_missing_reject_before_existing_outbound_rules(self):
        for action in ('ALLOW', 'DENY'):
            with self.subTest(action=action):
                shadow = f'Anywhere (v6) {action} OUT Anywhere (v6)\n'
                status = self.STATUS.replace(self.IPV6_REJECT, shadow)

                def run(*args, **kwargs):
                    nonlocal status
                    if args == ('ufw', 'status', 'verbose'):
                        return status
                    if args == ('ufw', 'prepend', 'reject', 'out', 'to', '2000::/3'):
                        status = self.STATUS + shadow
                    return ''

                with patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), patch.object(b, 'run', side_effect=run):
                    b.execute_action(b.Action('firewall', 'ssh-only'))
                    self.assertTrue(b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State()))

    def test_repair_reobserves_effective_order_after_enable(self):
        shadow = 'Anywhere (v6) ALLOW OUT Anywhere (v6)\n'
        status = self.STATUS.replace(self.IPV6_REJECT, shadow)

        def run(*args, **kwargs):
            nonlocal status
            if args == ('ufw', 'status', 'verbose'):
                return status
            if args == ('ufw', 'prepend', 'reject', 'out', 'to', '2000::/3'):
                status += self.IPV6_REJECT  # Simulate insertion failing to establish the intended order.
            return ''

        with patch.object(b, 'run', side_effect=run), self.assertRaisesRegex(b.BootstrapError, 'shadow.*ALLOW OUT'):
            b.execute_action(b.Action('firewall', 'ssh-only'))

    def test_inactive_saved_reject_resumes_without_potential_shadow_rules(self):
        saved = ('ufw allow 22/tcp\nufw reject out to 2000::/3\n'
                 'ufw allow out to 192.0.2.0/24\nufw allow out from 192.0.2.1\n'
                 'ufw deny out to fe80::/10\nufw allow out to fd00::/8\n')
        enabled = False

        def run(*args, **kwargs):
            nonlocal enabled
            if args == ('ufw', 'status', 'verbose'):
                return self.STATUS if enabled else 'Status: inactive'
            if args == ('ufw', 'show', 'added'):
                return saved
            if args == ('ufw', '--force', 'enable'):
                enabled = True
            return ''

        with patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), patch.object(b, 'run', side_effect=run):
            b.execute_action(b.Action('firewall', 'ssh-only'))
            self.assertTrue(b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State()))

    def test_inactive_saved_reject_with_ambiguous_outbound_order_refuses_before_mutation(self):
        for action in ('allow', 'deny'):
            shadow = f'ufw {action} out to any'
            saved = f'ufw allow 22/tcp\nufw reject out to 2000::/3\n{shadow}\n'

            def run(*args, **kwargs):
                return saved if args == ('ufw', 'show', 'added') else 'Status: inactive'

            with self.subTest(action=action), patch.object(b, 'run', side_effect=run) as command, \
                    self.assertRaisesRegex(b.BootstrapError, f'inactive.*{shadow}'):
                b.execute_action(b.Action('firewall', 'ssh-only'))
            self.assertTrue(all(call.args in (('ufw', 'status', 'verbose'), ('ufw', 'show', 'added'))
                                for call in command.call_args_list))

    def test_certification_refuses_and_names_extra_inbound_allowances(self):
        extra = '443/tcp                    ALLOW IN    Anywhere\n5432/tcp (v6)              ALLOW IN    Anywhere (v6)\n'
        with patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                patch.object(b, 'run', return_value=self.STATUS + extra) as run, \
                self.assertRaisesRegex(b.BootstrapError, '443/tcp.*5432/tcp'):
            b.is_satisfied(b.Action('firewall', 'ssh-only'), b.State())
        run.assert_called_once_with('ufw', 'status', 'verbose')

    def test_repair_refuses_extra_allowances_before_any_firewall_mutation(self):
        for status, added in ((self.STATUS + '5432/tcp ALLOW IN Anywhere\n', ''),
                              ('Status: inactive', 'ufw allow 22/tcp\nufw allow 5432/tcp\n')):
            with self.subTest(status=status):
                def run(*args, **kwargs):
                    return added if args == ('ufw', 'show', 'added') else status
                with patch.object(b, 'run', side_effect=run) as command, \
                        self.assertRaisesRegex(b.BootstrapError, '5432/tcp'):
                    b.execute_action(b.Action('firewall', 'ssh-only'))
                self.assertTrue(all(call.args in (('ufw', 'status', 'verbose'), ('ufw', 'show', 'added'))
                                    for call in command.call_args_list))


class BootstrapTests(unittest.TestCase):
    def setUp(self):
        self.host = b.Host('home', 'cloudflare-tunnel', 'https://rill.example', 'ubuntu')
        self.sources = b.read_sources(Path(__file__).parent)
        self.state = b.State(users={'ubuntu': (1000, 1000, '/home/ubuntu', '/bin/bash')},
                             groups={'ubuntu': 1000}, members={})

    def plan(self, state=None, host=None):
        return b.plan(host or self.host, state or self.state, self.sources)

    def find(self, actions, kind, target):
        return next(a for a in actions if (a.kind, a.target) == (kind, target))

    def satisfied_state(self):
        # Simulate the observable postconditions, not an on-host receipt file.
        first = self.plan()
        user = self.find(first, 'user', 'finalfm')
        group = self.find(first, 'group', 'finalfm')
        operator = self.find(first, 'group', 'rill-operator')
        users = dict(self.state.users, finalfm=(int(user.args[0]), int(group.args[0]),
                                             '/var/lib/finalfm', '/usr/sbin/nologin'))
        groups = dict(self.state.groups, finalfm=int(group.args[0]), **{'rill-operator': int(operator.args[0])})
        state = replace(self.state, users=users, groups=groups)
        return replace(state, satisfied=frozenset(b.requirements(self.host, state, self.sources)))

    def test_plan_covers_runbook_layout_with_exact_permissions(self):
        actions = self.plan()
        for path in ('/srv/finalfm/releases', '/srv/finalfm/artifacts', '/srv/finalfm/ops',
                     '/srv/finalfm/slots', '/etc/finalfm', '/var/lib/finalfm', '/var/backups/finalfm'):
            self.find(actions, 'directory', path)
        lock = self.find(actions, 'lock', '/var/lib/finalfm-ops/maintenance.lock')
        self.assertEqual((lock.owner, lock.group, lock.mode), ('root', 'finalfm', 0o660))
        db = self.find(actions, 'directory', '/var/lib/finalfm-temporal/postgres')
        self.assertEqual((db.owner, db.group, db.mode), ('999', '1000', 0o700))
        parent = self.find(actions, 'directory', '/var/lib/finalfm-temporal')
        self.assertEqual((parent.owner, parent.mode), ('root', 0o700))
        for name in b.HOST_TOOLS:
            tool = self.find(actions, 'file', '/srv/finalfm/ops/' + name)
            self.assertEqual((tool.owner, tool.group, tool.mode), ('root', 'root', 0o755))
        self.find(actions, 'file', '/srv/finalfm/ops/db-query.py')
        self.find(actions, 'file', '/srv/finalfm/ops/export-editorial.py')

    def test_second_plan_is_empty_and_drift_is_repaired(self):
        state = self.satisfied_state()
        self.assertEqual(self.plan(state), [])
        broken = next(a for a in state.satisfied if a.kind == 'lock')
        self.assertEqual(self.plan(replace(state, satisfied=state.satisfied - {broken})), [broken])

    def test_firewall_repair_converges_from_observed_ipv6_rule_and_detects_drift(self):
        state = self.satisfied_state()
        action = next(a for a in state.satisfied if a.kind == 'firewall')
        status = FirewallTests.STATUS.replace(FirewallTests.IPV6_REJECT, '')

        def run(*args, **kwargs):
            nonlocal status
            if args == ('ufw', 'status', 'verbose'):
                return status
            if args == ('ufw', 'prepend', 'reject', 'out', 'to', '2000::/3'):
                status = FirewallTests.STATUS
            return ''

        def observed():
            return replace(state, satisfied=(state.satisfied - {action}) |
                           ({action} if b.is_satisfied(action, state) else set()))

        with patch.object(b.shutil, 'which', return_value='/usr/sbin/ufw'), \
                patch.object(b.Path, 'read_text', return_value='IPV6=yes\n'), patch.object(b, 'run', side_effect=run):
            self.assertEqual(self.plan(observed()), [action])
            b.execute_action(action)
            self.assertEqual(self.plan(observed()), [])
            status = status.replace(FirewallTests.IPV6_REJECT, '')
            self.assertEqual(self.plan(observed()), [action])

    def test_updated_source_replaces_tool_without_resetting_lock(self):
        state = self.satisfied_state()
        self.sources['recovery.py'] += b'\n# fixture update\n'
        actions = self.plan(state)
        self.find(actions, 'file', '/srv/finalfm/ops/recovery.py')
        self.assertFalse(any(a.kind == 'lock' for a in actions))

    def test_uid_999_is_reserved_for_postgres(self):
        user = self.find(self.plan(), 'user', 'finalfm')
        self.assertNotEqual(int(user.args[0]), 999)
        state = replace(self.state, users=dict(self.state.users, finalfm=(999, 998, '/var/lib/finalfm', '/usr/sbin/nologin')),
                        groups=dict(self.state.groups, finalfm=998))
        with self.assertRaisesRegex(b.BootstrapError, '999'):
            self.plan(state)

    def test_uid_allocation_avoids_existing_accounts(self):
        users = dict(self.state.users, fixture=(998, 998, '/', '/usr/sbin/nologin'))
        state = replace(self.state, users=users, groups=dict(self.state.groups, fixture=998))
        self.assertNotIn(int(self.find(self.plan(state), 'user', 'finalfm').args[0]), (998, 999, 1000))

    def test_wrong_ubuntu_gid_refuses_before_actions(self):
        state = replace(self.state, users={'ubuntu': (1000, 1001, '/home/ubuntu', '/bin/bash')})
        with self.assertRaisesRegex(b.BootstrapError, '1000'):
            self.plan(state)

    def test_non_ubuntu_platform_refuses(self):
        for state in (replace(self.state, architecture='arm64'), replace(self.state, os_version='22.04'),
                      replace(self.state, os_id='debian')):
            with self.subTest(state=state), self.assertRaises(b.BootstrapError):
                self.plan(state)

    def test_app_gets_operator_membership_but_no_docker_membership(self):
        actions = self.plan()
        self.find(actions, 'member', 'ubuntu:rill-operator')
        self.assertFalse(any(a.kind == 'member' and a.target.endswith(':docker') for a in actions))
        state = replace(self.satisfied_state(), members={'docker': frozenset({'finalfm'})})
        with self.assertRaisesRegex(b.BootstrapError, 'Docker'):
            self.plan(state)

    def test_package_repositories_and_exact_docker_versions(self):
        actions = self.plan()
        source = self.find(actions, 'file', '/etc/apt/sources.list.d/docker.sources').content.decode()
        self.assertIn('Signed-By: /etc/apt/keyrings/docker.asc', source)
        self.assertIn('Architectures: amd64', source)
        self.assertIn('signed-by=', self.find(actions, 'file', '/etc/apt/sources.list.d/cloudflared.list').content.decode())
        self.assertEqual(self.find(actions, 'package', 'docker-ce').args, ('29.9.1',))
        self.assertEqual(self.find(actions, 'package', 'docker-compose-plugin').args, ('5.6.0',))
        self.assertLess(actions.index(self.find(actions, 'repository-key', '/etc/apt/keyrings/docker.asc')),
                        actions.index(self.find(actions, 'package', 'docker-ce')))

    def test_no_app_or_temporal_start_or_schema_creation(self):
        actions = self.plan()
        self.find(actions, 'enable', 'finalfm-backup.timer')
        self.find(actions, 'enable', 'finalfm-health.timer')
        self.find(actions, 'disable', 'finalfm-s3-backup.timer')
        for unit in ('finalfm.service', 'finalfm@blue.service', 'finalfm@green.service',
                     'rill-temporal.service', 'cloudflared.service'):
            self.assertFalse(any(a.kind == 'start' and a.target == unit for a in actions))
        self.find(actions, 'enable', 'cloudflared.service')
        self.assertFalse(any('schema.sh' in a.args or 'namespace' in a.args for a in actions))
        self.assertFalse(any(a.target.endswith('cloudflared-token') for a in actions))
        for unit in ('finalfm-backup.timer', 'finalfm-health.timer'):
            self.assertFalse(any(a.kind == 'start' and a.target == unit for a in actions))
        self.find(actions, 'enable', 'nginx.service')
        self.find(actions, 'start', 'nginx.service')

    def test_slot_layout_installs_template_ports_without_touching_legacy_or_selection(self):
        actions = self.plan()
        self.find(actions, 'file', '/etc/systemd/system/finalfm@.service')
        for slot, port in (('blue', 8768), ('green', 8769)):
            env = self.find(actions, 'file', '/etc/finalfm/' + slot + '.env')
            self.assertEqual(env.content, ('FINALFM_SLOT_PORT=' + str(port) + '\n').encode())
            self.assertEqual((env.owner, env.group, env.mode), ('root', 'root', 0o644))
        self.assertFalse(any(a.target == '/etc/systemd/system/finalfm.service' for a in actions))
        self.assertFalse(any(a.target.startswith('/srv/finalfm/slots/') or a.target == '/srv/finalfm/live-slot'
                             for a in actions))
        self.assertFalse(any(a.kind in ('disable', 'start', 'enable') and a.target.startswith('finalfm@')
                             for a in actions))

    def test_reconciler_is_the_only_slot_boot_starter(self):
        slot = self.sources['finalfm@.service'].decode()
        self.assertNotIn('ExecCondition=', slot)
        self.assertNotIn('[Install]', slot)
        self.assertNotIn('WantedBy=', slot)
        reconcile = self.sources['finalfm-reconcile.service'].decode()
        before = [line for line in reconcile.splitlines() if line.startswith('Before=')]
        self.assertTrue(any('nginx.service' in line for line in before))
        self.assertFalse(any('finalfm@' in line or 'finalfm.service' in line for line in before))
        self.assertIn('WantedBy=multi-user.target', reconcile)

    def test_bootstrap_removes_legacy_admission_and_slot_boot_links_without_stopping_apps(self):
        actions = self.plan()
        removed = self.find(actions, 'remove', '/etc/systemd/system/finalfm.service.d/20-rill-reconcile.conf')
        nginx = self.find(actions, 'start', 'nginx.service')
        self.assertLess(actions.index(removed), actions.index(nginx))
        for slot in ('blue', 'green'):
            disabled = self.find(actions, 'disable-boot', 'finalfm@' + slot + '.service')
            self.assertLess(actions.index(disabled), actions.index(nginx))
            for target in ('/srv/finalfm/ops/promote.py', '/etc/systemd/system/finalfm@.service'):
                self.assertLess(actions.index(disabled), actions.index(self.find(actions, 'file', target)))
        self.assertFalse(any(a.target == 'finalfm.service' and a.kind in ('disable', 'disable-boot') for a in actions))

    def test_disabling_slot_boot_keeps_a_running_slot_and_accepts_static_unit_state(self):
        action = b.Action('disable-boot', 'finalfm@green.service')
        with patch.object(b, 'run') as run:
            b.execute_action(action)
        run.assert_called_once_with('systemctl', 'disable', 'finalfm@green.service')
        for unit_state in ('static', 'disabled', 'masked', 'enabled', 'enabled-runtime'):
            with self.subTest(unit_state=unit_state), patch.object(b, 'run', return_value=unit_state) as run:
                self.assertEqual(b.is_satisfied(action, self.state), unit_state in {'static', 'disabled', 'masked'})
                run.assert_called_once_with('systemctl', 'show', '--property=UnitFileState', '--value', action.target)

    def test_disable_slot_boot_accepts_absent_unit_but_refuses_loaded_unit_failure(self):
        action = b.Action('disable-boot', 'finalfm@green.service')
        failure = subprocess.CalledProcessError(1, ['systemctl', 'disable', action.target])
        for load_state in ('not-found', 'loaded'):
            with self.subTest(load_state=load_state), patch.object(b, 'run', side_effect=[failure, load_state]):
                if load_state == 'loaded':
                    with self.assertRaisesRegex(b.BootstrapError, 'Cannot disable'):
                        b.execute_action(action)
                else:
                    b.execute_action(action)

    def test_initial_upstream_follows_live_slot_or_preserves_legacy_blue(self):
        for live, port in ((None, 8768), ('blue', 8768), ('green', 8769)):
            with self.subTest(live_slot=live):
                actions = self.plan(replace(self.state, live_slot=live))
                upstream = self.find(actions, 'initialize-upstream', '/etc/nginx/rill-upstream.conf')
                self.assertIn(('server 127.0.0.1:' + str(port) + ';').encode(), upstream.content)
                self.assertLess(actions.index(upstream), actions.index(self.find(actions, 'file', '/etc/nginx/sites-available/rill')))

    def test_initial_upstream_is_atomic_and_never_replaces_existing_selection(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / 'rill-upstream.conf'
            action = b.Action('initialize-upstream', str(path), content=b.slot_state.upstream_text('blue').encode(),
                              mode=0o644, owner=str(os.getuid()), group=str(os.getgid()))
            original_link = os.link
            observed = []
            def link(source, target):
                self.assertFalse(path.exists())
                observed.append(Path(source).read_bytes())
                original_link(source, target)
            with patch.object(b.os, 'link', side_effect=link):
                b.execute_action(action)
            self.assertEqual(observed, [action.content])
            self.assertTrue(b.is_satisfied(action, self.state))
            path.write_text(b.slot_state.upstream_text('green'))
            inode = path.stat().st_ino
            b.execute_action(action)
            self.assertEqual(path.read_text(), b.slot_state.upstream_text('green'))
            self.assertEqual(path.stat().st_ino, inode)
            self.assertEqual(list(Path(temporary).glob('.rill-upstream-*')), [])

    def test_concurrent_promotion_wins_initial_upstream_creation(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / 'rill-upstream.conf'
            action = b.Action('initialize-upstream', str(path), content=b.slot_state.upstream_text('blue').encode(),
                              mode=0o644, owner=str(os.getuid()), group=str(os.getgid()))
            def promote_before_link(_source, _target):
                path.write_text(b.slot_state.upstream_text('green'))
                path.chmod(0o644)
                raise FileExistsError()
            with patch.object(b.os, 'link', side_effect=promote_before_link):
                b.execute_action(action)
            self.assertEqual(path.read_text(), b.slot_state.upstream_text('green'))

    def test_initial_upstream_refuses_unrecognized_or_linked_file(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / 'rill-upstream.conf'
            action = b.Action('initialize-upstream', str(path), content=b.slot_state.upstream_text('blue').encode(),
                              mode=0o644, owner=str(os.getuid()), group=str(os.getgid()))
            path.write_text('upstream rill_app { server 192.0.2.1:8768; }\n')
            path.chmod(0o644)
            with self.assertRaisesRegex(b.BootstrapError, 'Unrecognized nginx upstream'):
                b.execute_action(action)
            path.unlink()
            target = Path(temporary) / 'target'
            target.write_text(b.slot_state.upstream_text('green'))
            path.symlink_to(target)
            with self.assertRaisesRegex(b.BootstrapError, 'Unsafe managed nginx upstream'):
                b.execute_action(action)

    def test_memory_journal_firewall_and_pinned_images(self):
        actions = self.plan()
        self.assertEqual(self.find(actions, 'swap', '/swapfile').args, (str(2 * 1024**3),))
        self.find(actions, 'swappiness', '10')
        self.find(actions, 'firewall', 'ssh-only')
        journal = self.find(actions, 'file', '/etc/systemd/journald.conf.d/60-rill.conf').content
        self.assertIn(b'Storage=persistent', journal)
        self.assertIn(b'SystemMaxUse=256M', journal)
        images = [a.target for a in actions if a.kind == 'image']
        self.assertEqual(len(images), 4)
        self.assertTrue(all('@sha256:' in image for image in images))

    def test_temporal_compose_refuses_a_public_port(self):
        self.sources['temporal/compose.yaml'] = self.sources['temporal/compose.yaml'].replace(b'127.0.0.1:8233', b'0.0.0.0:8233')
        with self.assertRaisesRegex(b.BootstrapError, 'loopback'):
            self.plan()

    def test_temporal_compose_refuses_extra_flow_style_ports_and_unpinned_images(self):
        original = self.sources['temporal/compose.yaml']
        self.sources['temporal/compose.yaml'] = original.replace(b'  postgres:\n', b'  postgres:\n    ports: ["0.0.0.0:5432:5432"]\n', 1)
        with self.assertRaisesRegex(b.BootstrapError, 'loopback'):
            self.plan()
        self.sources['temporal/compose.yaml'] = original.replace(b'postgres:16.15-bookworm@sha256:', b'postgres:latest # sha256:')
        with self.assertRaisesRegex(b.BootstrapError, 'digest-pinned'):
            self.plan()

    def test_nginx_render_preserves_stream_settings_and_cf_headers(self):
        config = b.render_nginx(self.host, self.sources['nginx-tunnel.conf.example']).decode()
        for text in ('listen 127.0.0.1:80', 'listen [::1]:80', 'server_name rill.example;',
                     'X-Real-IP $http_cf_connecting_ip;', 'X-Forwarded-For $http_cf_connecting_ip;',
                     'X-Forwarded-Proto https;', 'proxy_buffering off;', 'proxy_read_timeout 660s;',
                     'client_max_body_size 2m;', 'proxy_next_upstream off;',
                     'include /etc/nginx/rill-upstream.conf;', 'proxy_pass http://rill_app;'):
            self.assertIn(text, config)
        self.assertNotIn('ssl_certificate', config)
        self.assertNotIn('return 308', config)
        self.assertNotIn('X-Real-IP $remote_addr', config)
        actions = self.plan()
        self.find(actions, 'remove', '/etc/nginx/sites-enabled/default')
        self.find(actions, 'remove', '/etc/nginx/sites-available/default')

    def test_nginx_template_with_public_listen_is_refused(self):
        template = self.sources['nginx-tunnel.conf.example'].replace(b'listen 127.0.0.1:80', b'listen 80')
        with self.assertRaisesRegex(b.BootstrapError, 'loopback'):
            b.render_nginx(self.host, template)
        broken = self.sources['nginx-tunnel.conf.example'].replace(b'X-Real-IP $http_cf_connecting_ip', b'X-Real-IP $remote_addr')
        with self.assertRaisesRegex(b.BootstrapError, 'Cloudflare proxy headers'):
            b.render_nginx(self.host, broken)
        with self.assertRaisesRegex(b.BootstrapError, 'DNS hostname'):
            b.render_nginx(replace(self.host, public_origin='https://rill.example;'), self.sources['nginx-tunnel.conf.example'])

    def test_unknown_ingress_is_refused_by_planner_and_executor_before_side_effects(self):
        host = replace(self.host, ingress='nginx' + '-tls')
        with self.assertRaisesRegex(ValueError, 'only cloudflare-tunnel is supported'):
            self.plan(host=host)
        with patch.object(b, 'execute_action') as execute, self.assertRaisesRegex(b.BootstrapError, 'only cloudflare-tunnel is supported'):
            b.execute(host, [])
        execute.assert_not_called()

    def test_cloudflared_unit_waits_for_token_and_is_hardened(self):
        text = self.sources['cloudflared.service'].decode()
        self.assertIn('ConditionPathExists=/etc/finalfm/cloudflared-token', text)
        self.assertIn('tunnel --no-autoupdate --edge-ip-version 4 run --token-file /etc/finalfm/cloudflared-token', text)
        for name in ('home', 'ec2'):
            installed = self.find(self.plan(host=replace(self.host, name=name)), 'file', '/etc/systemd/system/cloudflared.service')
            self.assertEqual(installed.content, self.sources['cloudflared.service'])
        for setting in ('After=network-online.target', 'Restart=always', 'NoNewPrivileges=true', 'ProtectSystem=strict'):
            self.assertIn(setting, text)

    def test_aws_key_is_pinned_and_signature_failure_prevents_installer(self):
        with tempfile.TemporaryDirectory() as temporary:
            calls = []
            def run(*args, **kwargs):
                calls.append(args)
                if '--verify' in args:
                    raise subprocess.CalledProcessError(1, args)
                if '--with-colons' in args:
                    return 'fpr:::::::::' + b.AWS_FINGERPRINT + ':\n'
                return ''
            with patch.object(b, 'run', side_effect=run), patch.object(b, 'download'), \
                    self.assertRaises(subprocess.CalledProcessError):
                b.install_aws(self.sources['aws-cli-public-key.asc'], Path(temporary))
            self.assertFalse(any(str(arg).endswith('/aws/install') for args in calls for arg in args))

    def test_wrong_aws_signing_key_prevents_signature_and_installer(self):
        with tempfile.TemporaryDirectory() as temporary, patch.object(b, 'run', return_value='fpr:::::::::BAD:\n') as run, \
                patch.object(b, 'download'), self.assertRaisesRegex(b.BootstrapError, 'signing key'):
            b.install_aws(self.sources['aws-cli-public-key.asc'], Path(temporary))
        self.assertFalse(any('--verify' in call.args for call in run.call_args_list))

    def test_aws_existing_v2_skips_but_v1_requires_installation(self):
        action = b.Action('aws-cli', '/fixture/aws')
        for version, want in (('aws-cli/2.37.10 fixture', True), ('aws-cli/1.42 fixture', False)):
            with self.subTest(version=version), patch.object(Path, 'exists', return_value=True), patch.object(b, 'run', return_value=version):
                self.assertEqual(b.is_satisfied(action, self.state), want)

    def test_file_observations_detect_content_and_mode_drift(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / 'tool'
            path.write_bytes(b'fixture')
            path.chmod(0o755)
            action = b.Action('file', str(path), content=b'fixture', mode=0o755, owner=str(os.getuid()), group=str(os.getgid()))
            self.assertTrue(b.is_satisfied(action, self.state))
            path.write_bytes(b'wrong bytes')
            self.assertFalse(b.is_satisfied(action, self.state))
            path.write_bytes(b'fixture')
            path.chmod(0o777)
            self.assertFalse(b.is_satisfied(action, self.state))

    def test_lock_repair_preserves_existing_inode_and_content(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / 'maintenance.lock'
            path.write_bytes(b'existing lock')
            inode = path.stat().st_ino
            action = b.Action('lock', str(path), mode=0o660, owner=str(os.getuid()), group=str(os.getgid()))
            b.execute_action(action)
            self.assertEqual(path.stat().st_ino, inode)
            self.assertEqual(path.read_bytes(), b'existing lock')
            self.assertTrue(b.is_satisfied(action, self.state))

    def test_pinned_docker_packages_resolve_together_or_refuse(self):
        actions = [b.Action('package', name, (version,)) for name, version in b.DOCKER_PACKAGES.items() if version]
        def available(*args, **kwargs):
            if args[:2] == ('apt-cache', 'madison'):
                version = b.DOCKER_PACKAGES[args[2]]
                return f'{args[2]} | 5:{version}-1~ubuntu.24.04~noble | https://download.docker.com/linux/ubuntu noble/stable amd64 Packages'
            return ''
        with patch.object(b, 'run', side_effect=available) as run:
            b.apt_packages(actions)
        installs = [call.args for call in run.call_args_list if call.args[:2] == ('apt-get', 'install')]
        self.assertEqual(len(installs), 1)
        for package in b.DOCKER_PACKAGES:
            if b.DOCKER_PACKAGES[package]:
                self.assertTrue(any(arg.startswith(package + '=') for arg in installs[0]))
        with patch.object(b, 'run', return_value='') as run, self.assertRaisesRegex(b.BootstrapError, 'version unavailable'):
            b.apt_packages(actions)
        self.assertFalse(any(call.args[:2] == ('apt-get', 'install') for call in run.call_args_list))

    def test_nginx_validation_precedes_start_and_invalid_config_never_starts(self):
        action = self.find(self.plan(), 'nginx', '/var/lib/finalfm-ops/nginx-config.sha256')
        events = []
        with patch.object(b, 'run', side_effect=lambda *args, **kw: events.append(args)), \
                patch.object(b, 'write_file', side_effect=lambda a: events.append(('receipt', a.target))), \
                patch.object(b, 'succeeds', return_value=False), \
                patch.object(b, 'http_listeners', return_value=b.NGINX_LISTENERS):
            b.execute_action(action)
        self.assertLess(events.index(('nginx', '-t')), events.index(('systemctl', 'start', 'nginx.service')))
        self.assertLess(events.index(('systemctl', 'start', 'nginx.service')), events.index(('receipt', action.target)))
        with patch.object(b, 'run', side_effect=subprocess.CalledProcessError(1, ['nginx', '-t'])) as run, \
                patch.object(b, 'write_file') as receipt, self.assertRaises(subprocess.CalledProcessError):
            b.execute_action(action)
        self.assertEqual(run.call_count, 1)
        receipt.assert_not_called()

    def test_interrupted_nginx_activation_is_retried_and_disk_drift_forces_reload(self):
        state = self.satisfied_state()
        activation = next(a for a in state.satisfied if a.kind == 'nginx')
        pending = replace(state, satisfied=state.satisfied - {activation})
        self.assertEqual(self.plan(pending), [activation])
        site = next(a for a in state.satisfied if a.target == '/etc/nginx/sites-available/rill')
        pending = replace(state, satisfied=state.satisfied - {site})
        self.assertEqual(self.plan(pending), [site, activation])
        with patch.object(b, 'run') as run, patch.object(b, 'succeeds', return_value=True), patch.object(b, 'write_file'), \
                patch.object(b, 'http_listeners', return_value=b.NGINX_LISTENERS):
            b.execute_action(activation)
        self.assertEqual([call.args for call in run.call_args_list], [('nginx', '-t'), ('systemctl', 'reload', 'nginx.service')])

    def test_wildcard_listener_left_by_package_forces_restart_not_reload(self):
        # nginx keeps sockets across a reload, so the packaged site's 0.0.0.0:80
        # survives until a restart even though only loopback is configured.
        activation = self.find(self.plan(), 'nginx', '/var/lib/finalfm-ops/nginx-config.sha256')
        observed = iter([frozenset({'0.0.0.0:80', '[::]:80'}), b.NGINX_LISTENERS])
        with patch.object(b, 'run') as run, patch.object(b, 'succeeds', return_value=True), \
                patch.object(b, 'write_file') as receipt, \
                patch.object(b, 'http_listeners', side_effect=lambda: next(observed)):
            b.execute_action(activation)
        self.assertEqual([call.args for call in run.call_args_list], [('nginx', '-t'), ('systemctl', 'restart', 'nginx.service')])
        receipt.assert_called_once()

    def test_public_listener_after_activation_refuses_receipt(self):
        activation = self.find(self.plan(), 'nginx', '/var/lib/finalfm-ops/nginx-config.sha256')
        with patch.object(b, 'run'), patch.object(b, 'succeeds', return_value=True), \
                patch.object(b, 'write_file') as receipt, \
                patch.object(b, 'http_listeners', return_value=frozenset({'0.0.0.0:80'})), \
                self.assertRaisesRegex(b.BootstrapError, 'nginx listens on 0.0.0.0:80 instead of loopback only'):
            b.execute_action(activation)
        receipt.assert_not_called()

    def test_matching_receipt_with_public_listener_is_not_satisfied(self):
        activation = self.find(self.plan(), 'nginx', '/var/lib/finalfm-ops/nginx-config.sha256')
        with patch.object(b, 'metadata_matches', return_value=True), \
                patch.object(b.Path, 'read_bytes', return_value=activation.content), \
                patch.object(b, 'succeeds', return_value=True):
            with patch.object(b, 'http_listeners', return_value=frozenset({'0.0.0.0:80', '127.0.0.1:80'})):
                self.assertFalse(b.is_satisfied(activation, self.state))
            with patch.object(b, 'http_listeners', return_value=b.NGINX_LISTENERS):
                self.assertTrue(b.is_satisfied(activation, self.state))

    def test_previous_nginx_receipt_is_invalidated_before_any_repair(self):
        with tempfile.TemporaryDirectory() as temporary:
            receipt = Path(temporary) / 'nginx-config.sha256'
            receipt.write_text('previous activation\n')
            actions = [b.Action('remove', '/etc/nginx/sites-enabled/default'), b.Action('nginx', str(receipt))]
            def interrupted(action):
                self.assertFalse(receipt.exists())
                raise RuntimeError('fixture interrupted repair')
            with patch.object(b, 'execute_action', side_effect=interrupted), patch('sys.stdout'), \
                    self.assertRaisesRegex(RuntimeError, 'interrupted repair'):
                b.execute(self.host, actions)
            self.assertFalse(receipt.exists())

    def test_check_does_not_execute_or_create_files(self):
        with patch.object(b, 'observe', return_value=self.state), patch.object(b, 'execute') as execute, \
                patch.object(b.os, 'geteuid', return_value=0), patch('sys.stdout'), \
                patch('sys.argv', ['bootstrap_host.py', '--name', 'home', '--ingress', 'cloudflare-tunnel',
                                   '--source-dir', str(Path(__file__).parent), '--check']):
            self.assertEqual(b.main(), 0)
        execute.assert_not_called()

    def test_converge_replans_until_actions_created_mid_run_are_handled(self):
        # Installing nginx creates its default site after the first plan was made.
        satisfied = self.satisfied_state()
        default = next(a for a in b.requirements(self.host, satisfied, self.sources)
                       if (a.kind, a.target) == ('remove', '/etc/nginx/sites-enabled/default'))
        observations = iter([self.state, replace(satisfied, satisfied=satisfied.satisfied - {default}), satisfied])
        executed = []
        with patch.object(b, 'observe', side_effect=lambda *_: next(observations)), \
                patch.object(b, 'execute', side_effect=lambda host, actions: executed.append(actions)), \
                patch('sys.stdout'):
            b.converge(self.host, self.sources)
        self.assertEqual(len(executed), 2)
        self.assertIn(default, executed[1])

    def test_converge_refuses_a_host_that_never_matches(self):
        with patch.object(b, 'observe', return_value=self.state), patch.object(b, 'execute') as execute, \
                patch('sys.stdout'), self.assertRaisesRegex(b.BootstrapError, 'did not converge after 3 passes'):
            b.converge(self.host, self.sources)
        self.assertEqual(execute.call_count, 3)

    def test_already_converged_host_executes_nothing(self):
        with patch.object(b, 'observe', return_value=self.satisfied_state()), \
                patch.object(b, 'execute') as execute, patch('sys.stdout'):
            b.converge(self.host, self.sources)
        execute.assert_not_called()

    def test_missing_source_refuses_before_execution(self):
        self.sources.pop('recovery.py')
        with self.assertRaisesRegex(b.BootstrapError, 'recovery.py'):
            self.plan()


if __name__ == '__main__':
    unittest.main()
