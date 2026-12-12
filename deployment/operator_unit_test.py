import configparser
from pathlib import Path
import unittest


class OperatorUnitTests(unittest.TestCase):
    def test_socket_group_runtime_directory_and_hardening(self):
        path = Path(__file__).with_name("finalfm@.service")
        unit = configparser.ConfigParser(interpolation=None, strict=False)
        unit.read(path)
        service = unit["Service"]
        self.assertEqual(service["User"], "finalfm")
        self.assertEqual(service["Group"], "finalfm")
        self.assertEqual(service["SupplementaryGroups"], "rill-operator")
        self.assertEqual(service["RuntimeDirectory"], "finalfm-operator")
        self.assertEqual(service["RuntimeDirectoryMode"], "0755")
        self.assertEqual(service["RuntimeDirectoryPreserve"], "yes")
        self.assertEqual(service["StateDirectory"], "finalfm-secrets")
        self.assertEqual(service["StateDirectoryMode"], "0700")
        self.assertEqual(service["UMask"], "0077")
        self.assertEqual(service["ProtectSystem"], "strict")
        for setting in ("ProtectHome", "PrivateTmp", "NoNewPrivileges"):
            self.assertEqual(service[setting], "true")
        self.assertEqual(service["KillMode"], "mixed")
        self.assertEqual(service["TimeoutStopSec"], "13min")
        self.assertEqual(service["Restart"], "on-failure")
        self.assertEqual(service["RestartSec"], "5")
        self.assertEqual(service["OOMScoreAdjust"], "-500")
        self.assertEqual(service["WorkingDirectory"], "/srv/finalfm/slots/%i/release")
        self.assertEqual(service["ExecStartPre"], "/usr/bin/python3 /srv/finalfm/ops/slot_state.py --operator-alias %i")
        self.assertEqual([line for line in path.read_text().splitlines() if line.startswith("EnvironmentFile=")],
                         ["EnvironmentFile=/srv/finalfm/slots/%i/secrets/runtime.env", "EnvironmentFile=/etc/finalfm/%i.env"])
        self.assertEqual(set(service["ReadWritePaths"].split()),
                         {"/var/lib/finalfm", "/var/lib/finalfm-secrets", "/var/lib/finalfm-ops", "/run/finalfm-operator"})
        start = service["ExecStart"]
        self.assertIn("-operator-socket=/run/finalfm-operator/%i.sock", start)
        self.assertIn("-addr=127.0.0.1:${FINALFM_SLOT_PORT}", start)
        self.assertIn("/srv/finalfm/slots/%i/release/finalfm", start)
        self.assertIn("-web=/srv/finalfm/slots/%i/release/web", start)
        self.assertIn("-data=/var/lib/finalfm ", start)
        self.assertNotIn("-provider-key-file", start)
        self.assertIn("-production -access-mode=invited", start)
        self.assertIn("--shared --nonblock --no-fork /var/lib/finalfm-ops/maintenance.lock", start)

    def test_boot_reconcile_can_start_applications_without_an_ordering_cycle(self):
        directory = Path(__file__).parent
        def read(name):
            config = configparser.ConfigParser(interpolation=None, strict=False)
            config.read(directory / name)
            return config
        reconcile = read('finalfm-reconcile.service')
        self.assertEqual(reconcile['Service']['Type'], 'oneshot')
        self.assertEqual(reconcile['Service']['RemainAfterExit'], 'yes')
        self.assertEqual(reconcile['Service']['ExecStart'], '/usr/bin/python3 /srv/finalfm/ops/promote.py --reconcile')
        before = set(reconcile['Unit']['Before'].split())
        self.assertEqual(before, {'nginx.service', 'finalfm-backup.service', 'finalfm-s3-backup.service'})
        nginx = read('nginx-reconcile.conf')['Unit']
        self.assertEqual(nginx['Requires'], 'finalfm-reconcile.service')
        self.assertEqual(nginx['After'], 'finalfm-reconcile.service')
        unit = read('finalfm@.service')
        # Reconcile synchronously starts and checks readiness. Ordering app
        # starts after it would deadlock that boot transaction.
        self.assertNotIn('finalfm-reconcile.service', unit.get('Unit', 'After', fallback='').split())
        self.assertNotIn('finalfm-reconcile.service', unit.get('Unit', 'Requires', fallback='').split())
        self.assertNotIn('ExecCondition', unit['Service'])
        self.assertNotIn('Install', unit)


if __name__ == "__main__":
    unittest.main()
