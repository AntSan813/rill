"""Execute the maintenance examples with fixture-only host commands."""

import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import unittest


README = Path(__file__).parent / "temporal" / "README.md"


# PATH contains only these fakes. No sudo, service, filesystem administration or
# HTTP command can reach the host, even when the extracted example is broken.
FAKE_COMMAND = r'''
import json
import os
from pathlib import Path
import sys

state_path = Path(os.environ["RUNBOOK_STATE"])
fixture = Path(os.environ["RUNBOOK_ROOT"])

def load():
    return json.loads(state_path.read_text())

def save(state):
    state_path.write_text(json.dumps(state))

def event(command, args):
    state = load()
    state["commands"].append([command, *args])
    if state.get("fail") == [command, *args]:
        state["fail"] = None
        save(state)
        raise SystemExit(1)
    save(state)

def workflows():
    state = load()
    if not state["backup_completed"]:
        return {"enabled": True, "connected": True, "polling": True}
    state["workflow_reads"] += 1
    samples = state["samples"]
    health = samples[min(state["workflow_reads"] - 1, len(samples) - 1)]
    if all(health.get(field) is True for field in ("enabled", "connected", "polling")):
        state["ready_after_backup"] = True
    save(state)
    return health

def fake_urlopen(url, timeout=None):
    import io
    port = 8769 if state_path.is_file() and load().get("live_service") == "finalfm@green.service" else 8768
    if url != f"http://127.0.0.1:{port}/health/workflows" or not timeout or timeout > 5:
        raise AssertionError("readiness must use only its bounded local endpoint")
    return io.BytesIO(json.dumps(workflows()).encode())

def fake_sleep(seconds):
    state = load()
    state["elapsed"] += seconds
    save(state)
    if state["elapsed"] >= float(os.environ.get("RUNBOOK_TIMEOUT", "60")):
        raise SystemExit(124)

def main(command, args):
    if command == "sudo":
        return main(args[0], args[1:])
    event(command, args)
    state = load()
    if command == "systemctl":
        operation, *units = args
        if operation in ("start", "stop"):
            for unit in units:
                state["units"][unit] = operation == "start"
            if operation == "start" and "finalfm-backup.service" in units:
                state["backup_completed"] = True
                state["workflow_reads"] = 0
                state["ready_after_backup"] = False
            if operation == "start" and "finalfm-health.service" in units:
                if not state["ready_after_backup"]:
                    save(state)
                    return 1
        save(state)
    elif command == "swapon":
        if args and args[0].startswith("--show"):
            if state["swap_active"]:
                print(fixture / "swapfile")
        else:
            assert args == [str(fixture / "swapfile")]
            state["swap_active"] = True
            save(state)
    elif command == "fallocate":
        assert args == ["-l", "2G", str(fixture / "swapfile")]
        Path(args[-1]).write_text("fixture swap")
    elif command == "grep":
        import re
        flags, pattern, *files = args
        value = Path(files[0]).read_text() if files else sys.stdin.read()
        if flags == "-Fxq":
            return 0 if pattern in value.splitlines() else 1
        if flags == "-Eq":
            pattern = pattern.replace("[[:space:]]", r"\s")
            return 0 if re.search(pattern, value, re.M) else 1
        raise AssertionError("unsupported fixture grep: " + repr(args))
    elif command == "tee":
        append = args[0] == "-a"
        target = Path(args[-1])
        assert target.is_relative_to(fixture)
        content = sys.stdin.read()
        with target.open("a" if append else "w") as output:
            output.write(content)
        print(content, end="")
    elif command == "curl":
        if args[-1].endswith("/health/workflows"):
            print(json.dumps(workflows()))
    elif command == "timeout":
        import subprocess
        duration = float(args[0].rstrip("s"))
        assert 0 < duration <= 60
        state["readiness_bound"] = duration
        save(state)
        env = dict(os.environ, RUNBOOK_TIMEOUT=str(duration))
        return subprocess.run(args[1:], input=sys.stdin.read(), text=True, env=env, timeout=3).returncode
    elif command == "python3":
        import time
        import urllib.request
        from types import SimpleNamespace
        sys.modules["slot_state"] = SimpleNamespace(
            live_service=lambda: load().get("live_service", "finalfm.service"),
            live_port=lambda: 8769 if load().get("live_service") == "finalfm@green.service" else 8768)
        def fake_opener(proxy):
            assert isinstance(proxy, urllib.request.ProxyHandler)
            assert proxy.proxies == {}, "local readiness must bypass ambient HTTP proxies"
            return SimpleNamespace(open=fake_urlopen)
        urllib.request.build_opener = fake_opener
        time.sleep = fake_sleep
        if args == ["-"]:
            exec(compile(sys.stdin.read(), "<runbook readiness>", "exec"), {"__name__": "__main__"})
        elif len(args) == 2 and args[0] == "-c":
            exec(compile(args[1], "<runbook readiness>", "exec"), {"__name__": "__main__"})
        elif args == ["deployment/deploy.py", "--host", "home", "--install-host-tools"]:
            pass  # The client transport is covered independently; no SSH here.
        else:
            raise AssertionError("unsupported fixture Python invocation")
    elif command not in ("install", "chmod", "mkswap", "sysctl", "free", "sed", "docker", "journalctl"):
        raise AssertionError("unexpected host command: " + command)
    return 0

raise SystemExit(main(Path(sys.argv[0]).name, sys.argv[1:]))
'''


class TemporalRunbookTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.upload = self.root / "upload"
        self.upload.mkdir()
        self.fstab = self.root / "fstab"
        self.fstab.write_text("")
        self.state_path = self.root / "state.json"
        self.state_path.write_text(json.dumps({
            "commands": [], "units": {"finalfm.service": True, "finalfm-health.timer": True,
                                        "finalfm-backup.timer": True},
            "swap_active": False, "backup_completed": False, "ready_after_backup": False,
            "workflow_reads": 0, "elapsed": 0,
            "samples": [{"enabled": True, "connected": True, "polling": True}],
        }))
        fake = self.bin / "fake"
        fake.write_text(f"#!{sys.executable}\n" + FAKE_COMMAND)
        fake.chmod(0o755)
        for name in ("sudo", "systemctl", "install", "fallocate", "chmod", "mkswap", "swapon", "grep",
                     "tee", "sysctl", "free", "sed", "docker", "curl", "journalctl", "timeout", "python3"):
            (self.bin / name).symlink_to(fake)
        section = README.read_text().split("## Apply the operations update on the existing host\n", 1)[1]
        section = section.split("## Recovery and upgrades", 1)[0]
        self.blocks = re.findall(r"```sh\n(.*?)```", section, re.S)
        self.assertEqual(len(self.blocks), 2)

    def state(self):
        return json.loads(self.state_path.read_text())

    def configure(self, **values):
        self.state_path.write_text(json.dumps(dict(self.state(), **values)))

    def run_block(self, index):
        script = self.blocks[index]
        for original, fixture in (("/home/ubuntu/rill-ops-hardening", str(self.upload)),
                                  ("/swapfile", str(self.root / "swapfile")),
                                  ("/etc/fstab", str(self.fstab)),
                                  ("/etc/sysctl.d/60-rill-memory.conf", str(self.root / "sysctl.conf"))):
            script = script.replace(original, fixture)
        return subprocess.run(["/bin/sh", "-c", script], text=True, capture_output=True, timeout=45,
                              env={"PATH": str(self.bin), "RUNBOOK_STATE": str(self.state_path),
                                   "RUNBOOK_ROOT": str(self.root)})

    def assert_timers_restored(self):
        state = self.state()
        for unit in ("finalfm-health.timer", "finalfm-backup.timer"):
            self.assertTrue(state["units"][unit], f"{unit} remains disabled")

    def test_operator_tool_failure_keeps_timers_active(self):
        install = ["python3", "deployment/deploy.py", "--host", "home", "--install-host-tools"]
        self.configure(fail=install)
        self.assertNotEqual(self.run_block(0).returncode, 0)
        self.assert_timers_restored()

    def test_operator_tool_step_keeps_timers_active_before_separate_promotion(self):
        result = self.run_block(0)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assert_timers_restored()

    def test_later_failures_restore_timers_and_application(self):
        for command in (["systemctl", "restart", "rill-temporal.service"],
                        ["systemctl", "start", "finalfm.service"],
                        ["systemctl", "start", "finalfm-backup.service"],
                        ["systemctl", "start", "finalfm-health.service"]):
            with self.subTest(command=command):
                self.assertEqual(self.run_block(0).returncode, 0)
                # Each scenario starts with the existing absent/unused swapfile.
                (self.root / "swapfile").unlink(missing_ok=True)
                self.configure(fail=command, swap_active=False, backup_completed=False,
                               ready_after_backup=False)
                result = self.run_block(1)
                self.assertNotEqual(result.returncode, 0)
                self.assert_timers_restored()
                self.assertTrue(self.state()["units"]["finalfm.service"])

    def test_backup_restart_waits_for_enabled_connected_pollers(self):
        self.assertEqual(self.run_block(0).returncode, 0)
        samples = [{"enabled": False, "connected": True, "polling": True},
                   {"enabled": True, "connected": False, "polling": True},
                   {"enabled": True, "connected": True, "polling": False},
                   {"enabled": True, "connected": True, "polling": True, "activity_saturated": True}]
        self.configure(samples=samples)
        result = self.run_block(1)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.state()["workflow_reads"], 4)
        self.assertLessEqual(self.state()["readiness_bound"], 60)
        self.assert_timers_restored()

    def test_maintenance_follows_green_slot_for_restart_and_workflow_check(self):
        self.assertEqual(self.run_block(0).returncode, 0)
        state = self.state()
        units = dict(state["units"], **{"finalfm@green.service": True})
        units["finalfm.service"] = False
        self.configure(live_service="finalfm@green.service", units=units)
        result = self.run_block(1)
        self.assertEqual(result.returncode, 0, result.stderr)
        commands = self.state()["commands"]
        self.assertIn(["systemctl", "stop", "finalfm@green.service"], commands)
        self.assertIn(["systemctl", "start", "finalfm@green.service"], commands)
        self.assertNotIn(["systemctl", "start", "finalfm.service"], commands)
        self.assertNotIn(["systemctl", "stop", "finalfm.service"], commands)
        self.assertTrue(self.state()["ready_after_backup"])

    def test_unready_pollers_fail_within_bound_and_restore_timers(self):
        self.assertEqual(self.run_block(0).returncode, 0)
        self.configure(samples=[{"enabled": True, "connected": True, "polling": False}])
        result = self.run_block(1)
        self.assertNotEqual(result.returncode, 0)
        self.assert_timers_restored()
        self.assertGreater(self.state()["workflow_reads"], 1)
        self.assertLessEqual(self.state()["readiness_bound"], 60)
        self.assertFalse(self.state()["ready_after_backup"])

    def test_existing_active_swap_and_fstab_entry_are_idempotent(self):
        self.assertEqual(self.run_block(0).returncode, 0)
        swap = self.root / "swapfile"
        swap.write_text("preserve active swap")
        # Existing options/whitespace must not cause another entry for this path.
        entry = f"{swap}\tnone\tswap\tdefaults\t0 0\n"
        self.fstab.write_text(entry)
        self.configure(swap_active=True)
        for _ in range(2):
            result = self.run_block(1)
            self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(swap.read_text(), "preserve active swap")
        self.assertEqual(self.fstab.read_text(), entry)
        self.assertFalse(any(command[0] in ("fallocate", "mkswap") or command == ["swapon", str(swap)]
                             for command in self.state()["commands"]))

    def test_existing_inactive_swap_is_enabled_without_reformatting(self):
        self.assertEqual(self.run_block(0).returncode, 0)
        swap = self.root / "swapfile"
        swap.write_text("preserve inactive swap")
        result = self.run_block(1)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(swap.read_text(), "preserve inactive swap")
        self.assertTrue(self.state()["swap_active"])
        self.assertEqual(self.fstab.read_text(), f"{swap} none swap sw 0 0\n")
        self.assertFalse(any(command[0] in ("fallocate", "mkswap") for command in self.state()["commands"]))


if __name__ == "__main__":
    unittest.main()
