"""Optional real-nginx handoff check; all listeners and files are disposable."""

from contextlib import contextmanager, ExitStack
import hashlib
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import os
import shutil
import signal
import socket
import subprocess
import tempfile
import threading
import time
from types import SimpleNamespace
import unittest
import uuid
from unittest.mock import patch

import promote
import promote_test
import slot_state


NGINX = shutil.which("nginx")
DOCKER = os.environ.get('RILL_NGINX_DOCKER') == '1'
NGINX_IMAGE = 'nginx:1.28.0-alpine'
REAL_WEB_AFTER_RELOAD = promote.web_after_reload


@contextmanager
def nginx_server(root, config):
    """Only a disposable prefix is mounted; no installed nginx is used."""
    arguments = ['-p', str(root) + '/', '-c', str(config)]
    if DOCKER:
        endpoint = subprocess.check_output(['docker', 'context', 'inspect', '--format',
                                            '{{.Endpoints.docker.Host}}'], text=True, timeout=10).strip()
        if os.environ.get('DOCKER_HOST', endpoint) != 'unix:///var/run/docker.sock' or endpoint != 'unix:///var/run/docker.sock':
            raise RuntimeError('The harness requires the local Docker socket, never a remote daemon')
        name = 'rill-nginx-harness-' + uuid.uuid4().hex
        base = ['docker', 'exec', name, 'nginx', *arguments]
        try:
            subprocess.run(['docker', 'run', '--detach', '--rm', '--pull=never', '--network=host', '--name', name,
                            '--user', f'{os.getuid()}:{os.getgid()}', '--entrypoint', 'nginx',
                            '--mount', f'type=bind,source={root},target={root}',
                            NGINX_IMAGE, *arguments, '-g', 'daemon off;'],
                           check=True, capture_output=True, timeout=180)
            def running():
                return subprocess.run(['docker', 'inspect', '--format', '{{.State.Running}}', name],
                                      capture_output=True, text=True, timeout=10).stdout.strip() == 'true'
            print('nginx harness image: ' + subprocess.check_output(
                ['docker', 'image', 'inspect', NGINX_IMAGE, '--format', '{{.Id}}'],
                text=True, timeout=10).strip(), flush=True)
            yield base, running
        finally:
            subprocess.run(['docker', 'rm', '-f', name], capture_output=True, timeout=10)
    else:
        base = [NGINX, *arguments]
        process = subprocess.Popen([*base, '-g', 'daemon off;'],
                                   stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        try:
            yield base, lambda: process.poll() is None
        finally:
            try:
                subprocess.run([*base, '-s', 'quit'], check=True, capture_output=True, timeout=5)
                process.wait(timeout=5)
            except (OSError, subprocess.SubprocessError):
                process.terminate()
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=5)
            process.stderr.close()


SHELL = b'<div id="root"></div><script src="/assets/app.js"></script>'
SCRIPT = b'console.log("identical assets in both slots");'


@contextmanager
def fake_app(slot, *, publication=False):
    started, release = threading.Event(), threading.Event()
    uploads = []

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            body = self.rfile.read(int(self.headers['Content-Length']))
            uploads.append(body)
            result = (slot + ':upload:' + hashlib.sha256(body).hexdigest()).encode()
            self.send_response(200)
            self.send_header('Content-Length', str(len(result)))
            self.end_headers()
            self.wfile.write(result)

        def do_GET(self):
            if self.path == "/slow":
                started.set()
                if not release.wait(50):
                    self.send_error(504, "Harness did not release slow request")
                    return
                body = (slot + ":slow").encode()
            elif publication and self.path in {"/health", "/health/ready"}:
                body = b'{"status":"ready"}' if self.path.endswith("ready") else b'{"status":"ok"}'
            elif publication and self.path in {"/", "/sign-in"}:
                body = SHELL
            elif publication and self.path == "/assets/app.js":
                body = SCRIPT
            elif self.path == "/health/ready":
                body = slot.encode()
            else:
                self.send_error(404)
                return
            self.send_response(200)
            self.send_header("Content-Length", str(len(body)))
            self.send_header("Content-Type", "application/json" if self.path.startswith("/health") else "text/html")
            # A backend-controlled value must not masquerade as nginx evidence.
            self.send_header("X-Rill-Upstream", "spoofed-upstream")
            self.end_headers()
            try:
                self.wfile.write(body)
            except (BrokenPipeError, ConnectionResetError):
                # Expected when the proxy-stop negative control drops upstream
                # sockets. Client failures remain recorded by the hammer.
                pass

        def log_message(self, _format, *_args):
            pass

    server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
    server.daemon_threads = True
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        yield SimpleNamespace(port=server.server_port, started=started, release=release, uploads=uploads,
                              stop=lambda: (server.shutdown(), server.server_close(), thread.join(timeout=3)))
    finally:
        release.set()
        server.shutdown()
        server.server_close()
        thread.join(timeout=3)


def unused_loopback_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


def fetch(port, path="/health/ready", timeout=5, *, include_upstream=False):
    connection = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
    try:
        connection.request("GET", path, headers={"Host": "rill.example", "Connection": "close"})
        response = connection.getresponse()
        result = response.status, response.read().decode()
        return (*result, tuple(response.headers.get_all("X-Rill-Upstream", []))) if include_upstream else result
    finally:
        connection.close()


def nginx_config(root, port):
    """Use the managed site, changing only disposable paths and listener ports."""
    site = Path(__file__).with_name("nginx-tunnel.conf.example").read_text()
    site = site.replace("/etc/nginx/rill-upstream.conf", str(root / "rill-upstream.conf"))
    site = site.replace("listen 127.0.0.1:80 default_server;", f"listen 127.0.0.1:{port} default_server;")
    site = site.replace("listen [::1]:80 default_server;", "")
    return f"""worker_processes 1;
pid {root}/nginx.pid;
error_log {root}/error.log notice;
events {{ worker_connections 256; }}
http {{
    access_log off;
    client_body_temp_path {root}/client-body;
    proxy_temp_path {root}/proxy-temp;
    fastcgi_temp_path {root}/fastcgi-temp;
    uwsgi_temp_path {root}/uwsgi-temp;
    scgi_temp_path {root}/scgi-temp;
    {site}
}}
"""


def reject_reload(base, root, config):
    """Invalidate after nginx -t, then signal only this disposable master."""
    config.write_text(config.read_text() + "\ninvalid_harness_reload_directive;\n")
    if DOCKER:
        subprocess.run(["docker", "kill", "--signal", "HUP", base[2]],
                       check=True, capture_output=True, timeout=10)
    else:
        os.kill(int((root / "nginx.pid").read_text()), signal.SIGHUP)
    deadline = time.monotonic() + 5
    while 'unknown directive "invalid_harness_reload_directive"' not in (root / "error.log").read_text():
        if time.monotonic() >= deadline:
            raise AssertionError("Disposable nginx did not reject its invalid reload")
        time.sleep(.01)


def nginx_master(root, base):
    return (subprocess.check_output(['docker', 'inspect', '--format', '{{.State.Pid}}', base[2]],
                                    text=True, timeout=10).strip() if DOCKER else (root / 'nginx.pid').read_text().strip())


def nginx_process_titles(base):
    if DOCKER:
        # docker top needs the PID header to map its host process IDs. Normalize
        # its output to the same PPID/title rows as the installed host's ps.
        output = subprocess.check_output(['docker', 'top', base[2], '-eo', 'pid,ppid,args'], text=True, timeout=10)
        return '\n'.join(line.split(None, 1)[1] for line in output.splitlines()[1:] if line.strip())
    return subprocess.check_output(['ps', '-eo', 'ppid=,args='], text=True, timeout=10)


class NginxHarnessTests(unittest.TestCase):
    @unittest.skipUnless(NGINX or DOCKER, "Install nginx or set RILL_NGINX_DOCKER=1 for the real proxy harness")
    def test_real_reload_keeps_hammer_and_in_flight_old_request_successful(self):
        with tempfile.TemporaryDirectory(prefix="rill-nginx-harness-") as temporary, \
                fake_app("blue") as blue, fake_app("green") as green, \
                patch.dict(slot_state.PORTS, {"blue": blue.port, "green": green.port}, clear=True):
            root = Path(temporary)
            port = unused_loopback_port()
            self.assertTrue(all(value > 1024 and value not in {8768, 8769}
                                for value in (port, blue.port, green.port)))
            upstream, config = root / "rill-upstream.conf", root / "nginx.conf"
            state = {'slot': 'blue', 'selection': str(root / 'selections' / ('a' * 32)),
                     'lease_ready': True, 'previous': None}
            slot_state.write_state(state, root=root)
            slot_state.atomic_write(upstream, slot_state.upstream_text("blue"))
            # The exact managed site uses proxy_pass to the generated upstream
            # block. Only its local port and prefix differ from the host site.
            config.write_text(nginx_config(root, port))
            expected = {slot: (200, slot, (f"127.0.0.1:{app.port}",))
                        for slot, app in (("blue", blue), ("green", green))}
            def run(*command):
                if command == ("nginx", "-t"):
                    arguments = [*base, "-t"]
                elif command == ("systemctl", "reload", "nginx.service"):
                    arguments = [*base, "-s", "reload"]
                elif command == ('nginx', '-s', 'stop'):
                    arguments = [*base, '-s', 'stop']  # Negative control, disposable proxy only.
                else:
                    self.fail(f"Unexpected switch command: {command}")
                subprocess.run(arguments, check=True, capture_output=True, timeout=10)

            stop, slow_done = threading.Event(), threading.Event()
            condition = threading.Condition()
            results, failures, slow_result, hammers = [], [], [], []

            def slow_request():
                try:
                    slow_result.append(fetch(port, "/slow", timeout=55, include_upstream=True))
                except Exception as error:
                    slow_result.append((None, type(error).__name__))
                finally:
                    slow_done.set()

            def hammer():
                while not stop.is_set():
                    try:
                        result = fetch(port, include_upstream=True)
                    except Exception as error:
                        result = (None, type(error).__name__)
                    with condition:
                        results.append(result)
                        if result not in expected.values():
                            failures.append(result)
                        condition.notify_all()

            def wait_for_slot(slot, count):
                deadline = time.monotonic() + 10
                with condition:
                    while results.count(expected[slot]) < count:
                        remaining = deadline - time.monotonic()
                        self.assertGreater(remaining, 0, f"No sustained {slot} traffic: {results[-5:]}")
                        condition.wait(timeout=min(remaining, 0.2))

            slow = threading.Thread(target=slow_request, daemon=True)
            with nginx_server(root, config) as (base, running):
                try:
                    deadline = time.monotonic() + 10
                    while True:
                        self.assertTrue(running(), "Disposable nginx failed to start")
                        try:
                            if fetch(port, include_upstream=True) == expected["blue"]:
                                break
                        except OSError:
                            pass
                        self.assertLess(time.monotonic(), deadline, "Disposable nginx never became ready")
                        stop.wait(0.02)
                    slow.start()
                    self.assertTrue(blue.started.wait(5), "Slow request did not reach the old upstream")
                    for _ in range(4):
                        thread = threading.Thread(target=hammer, daemon=True)
                        hammers.append(thread)
                        thread.start()
                    wait_for_slot("blue", 100)
                    slot_state.write_state({**state, 'slot': 'green'}, root=root)
                    slot_state.switch_upstream(root=root, path=upstream, run=run)
                    wait_for_slot("green", 100)
                    self.assertFalse(slow_done.is_set(), "Old in-flight request ended before release")
                    blue.release.set()
                    self.assertTrue(slow_done.wait(5), "Old in-flight request did not finish after reload")
                    self.assertEqual(slow_result, [(200, "blue:slow", (f"127.0.0.1:{blue.port}",))])
                finally:
                    stop.set()
                    blue.release.set()
                    for thread in hammers:
                        thread.join(timeout=6)
                    if slow.ident is not None:
                        slow.join(timeout=6)
            self.assertTrue(all(not thread.is_alive() for thread in hammers), "Hammer client did not stop")
            self.assertFalse(failures, f"Requests failed across reload: {failures[:5]}")
            counts = {slot: results.count(expected[slot]) for slot in ("blue", "green")}
            self.assertGreaterEqual(counts["blue"], 100)
            self.assertGreaterEqual(counts["green"], 100)
            print(f"nginx handoff: hammer={len(results)}, blue={counts['blue']}, green={counts['green']}, "
                  f"slow=1, total={len(results) + 1}, non_200={len(failures)}", flush=True)

    @unittest.skipUnless(NGINX or DOCKER, "Install nginx or set RILL_NGINX_DOCKER=1 for the real proxy harness")
    def test_reconcile_keeps_old_receiver_until_upstream_identity_proves_switch(self):
        for failure in ("delayed", "rejected"):
            with self.subTest(reload=failure), \
                    tempfile.TemporaryDirectory(prefix="rill-nginx-reconcile-") as temporary, \
                    fake_app("blue", publication=True) as blue, fake_app("green", publication=True) as green, \
                    ExitStack() as patches:
                root = Path(temporary)
                port = unused_loopback_port()
                self.assertTrue(all(value > 1024 and value not in {8768, 8769}
                                    for value in (port, blue.port, green.port)))
                patches.enter_context(patch.dict(slot_state.PORTS, {"blue": blue.port, "green": green.port}, clear=True))
                release = root / "release"
                (release / "web/assets").mkdir(parents=True)
                (release / "web/index.html").write_bytes(SHELL)
                (release / "web/assets/app.js").write_bytes(SCRIPT)
                previous, selected = (root / "selections" / (letter * 32) for letter in ("a", "b"))
                for pair in (previous, selected):
                    pair.mkdir(parents=True)
                    (pair / "release").symlink_to(release)
                upstream, config = root / "rill-upstream.conf", root / "nginx.conf"
                upstream.write_text(slot_state.upstream_text("blue"))
                valid_config = nginx_config(root, port)
                config.write_text(valid_config)
                slot_state.write_state({"slot": "green", "selection": str(selected), "lease_ready": True,
                                        "previous": {"selection": str(previous), "lease_ready": True}}, root)
                states = {slot_state.LEGACY: "inactive", slot_state.unit("blue"): "active",
                          slot_state.unit("green"): "active"}
                calls = []
                reload_mode = failure

                def run(*command):
                    calls.append(command)
                    if command == ("nginx", "-t"):
                        subprocess.run([*base, "-t"], check=True, capture_output=True, timeout=10)
                    elif command == ("systemctl", "reload", "nginx.service"):
                        if reload_mode == "rejected":
                            reject_reload(base, root, config)
                        elif reload_mode == "ready":
                            subprocess.run([*base, "-s", "reload"], check=True, capture_output=True, timeout=10)
                    elif command == ("systemctl", "show", "nginx.service", "--property=ActiveState", "--value"):
                        return "active"
                    elif command == ("systemctl", "show", "nginx.service", "--property=MainPID", "--value"):
                        return nginx_master(root, base)
                    elif command == ('ps', '-eo', 'ppid=,args='):
                        return nginx_process_titles(base)
                    elif command[:2] == ("systemctl", "show"):
                        if command[3:] == ("--property=MainPID", "--value"):
                            return "42"
                        state = states[command[2]]
                        return (f"ActiveState={state}\nSubState=running\n"
                                f"MainPID={0 if state == 'inactive' else 42}\nControlPID=0")
                    elif command[:2] == ("systemctl", "start"):
                        states[command[-1]] = "active"
                    elif command[:2] == ("systemctl", "stop"):
                        self.assertEqual(fetch(port, include_upstream=True)[2], (f"127.0.0.1:{green.port}",),
                                         "Pruning began before nginx proved its live receiver")
                        states[command[-1]] = "inactive"
                    elif command[:2] not in {("systemctl", "enable"), ("systemctl", "disable")}:
                        self.fail(f"Unexpected reconcile command: {command}")
                    return ""

                # Lifecycle and installed-binary identity are fixture boundaries;
                # HTTP, nginx parsing/reload and the reconciler/web logic run real.
                original_resolve = Path.resolve
                def resolve(path, *args, **kwargs):
                    return release / "finalfm" if str(path) == "/proc/42/exe" else original_resolve(path, *args, **kwargs)
                for name, value in {"CURRENT": root / "current", "OPS": root, "ROOT_UID": os.getuid(),
                                    "UPSTREAM": upstream, "OPERATOR": root / "unused-run/operator.sock",
                                    "LOCAL_ORIGIN": f"http://127.0.0.1:{port}"}.items():
                    patches.enter_context(patch.object(promote, name, value))
                patches.enter_context(patch.object(promote, "verify_release", return_value={}))
                patches.enter_context(patch.object(promote, "run", side_effect=run))
                patches.enter_context(patch.object(Path, "resolve", autospec=True, side_effect=resolve))
                with nginx_server(root, config) as (base, running):
                    deadline = time.monotonic() + 10
                    while True:
                        self.assertTrue(running(), "Disposable nginx failed to start")
                        try:
                            if fetch(port, include_upstream=True) == (200, '{"status":"ready"}', (f"127.0.0.1:{blue.port}",)):
                                break
                        except OSError:
                            pass
                        self.assertLess(time.monotonic(), deadline, "Disposable nginx never became ready")
                        time.sleep(.02)
                    # Only the expected refusal uses an accelerated promoter
                    # clock. The repaired asynchronous reload retains real time.
                    ticks = iter(range(0, 1000000, 10))
                    refusal_clock = SimpleNamespace(monotonic=lambda: next(ticks), sleep=lambda _seconds: None)
                    with patch.object(promote, "time", refusal_clock), \
                            self.assertRaisesRegex(RuntimeError, "[Uu]pstream"):
                        promote.reconcile()
                    self.assertEqual(states[slot_state.unit("blue")], "active", "Unproven reload pruned nginx's actual receiver")
                    self.assertFalse(any(command[:2] == ("systemctl", "stop") for command in calls), calls)
                    self.assertEqual(fetch(port, include_upstream=True)[2], (f"127.0.0.1:{blue.port}",))
                    config.write_text(valid_config)
                    reload_mode = "ready"
                    self.assertEqual(promote.reconcile()["status"], "reconciled")
                    self.assertEqual(fetch(port, include_upstream=True)[2], (f"127.0.0.1:{green.port}",))
                    self.assertEqual(states[slot_state.unit("blue")], "inactive")
                    self.assertEqual(states[slot_state.unit("green")], "active")
                    print(f"nginx reconcile: {failure} reload retained old receiver; proven green reload pruned blue", flush=True)

    @unittest.skipUnless(NGINX or DOCKER, 'Install nginx or set RILL_NGINX_DOCKER=1 for the buffered upload check')
    def test_reconcile_preserves_buffered_slow_upload_before_pruning(self):
        with tempfile.TemporaryDirectory(prefix='rill-nginx-upload-') as temporary, \
                fake_app('blue') as blue, fake_app('green') as green, ExitStack() as patches:
            root = Path(temporary)
            port = unused_loopback_port()
            self.assertTrue(all(value > 1024 and value not in {8768, 8769}
                                for value in (port, blue.port, green.port)))
            patches.enter_context(patch.dict(slot_state.PORTS, {'blue': blue.port, 'green': green.port}, clear=True))
            fixture = promote_test.PromotionTests('test_success_keeps_current_data_and_takes_backup')
            fixture.setUp()
            patches.callback(fixture.doCleanups)
            upstream, config = root / 'rill-upstream.conf', root / 'nginx.conf'
            upstream.write_text(slot_state.upstream_text('blue'))
            config.write_text(nginx_config(root, port))
            patches.enter_context(patch.object(promote, 'UPSTREAM', upstream))
            # Model death after the atomic commit: both listeners remain, nginx
            # still routes blue, and retry reconciliation owns cleanup.
            selected = promote.prepare_selection(fixture.candidate, fixture.secrets['files'], fixture.secrets['secrets_blob_id'])
            promote.pin_slot('green', selected)
            slot_state.write_state({'slot': 'green', 'selection': str(selected), 'lease_ready': True,
                                    'previous': {'selection': str(fixture.old_selection), 'lease_ready': True}}, fixture.root)
            fixture.states[slot_state.unit('green')] = 'active'
            actual_command = fixture.run.side_effect
            pruned, completed = threading.Event(), threading.Event()
            errors = []

            def run(*command):
                if command == ('nginx', '-t'):
                    subprocess.run([*base, '-t'], check=True, capture_output=True, timeout=10)
                elif command == ('systemctl', 'reload', 'nginx.service'):
                    subprocess.run([*base, '-s', 'reload'], check=True, capture_output=True, timeout=10)
                elif command == ('systemctl', 'show', 'nginx.service', '--property=MainPID', '--value'):
                    return nginx_master(root, base)
                elif command == ('ps', '-eo', 'ppid=,args='):
                    return nginx_process_titles(base)
                elif command[:2] == ('systemctl', 'stop') and command[-1] == slot_state.unit('blue'):
                    blue.stop()  # Really close the predecessor's listener.
                    pruned.set()
                return actual_command(*command)

            fixture.run.side_effect = run
            # Keep the existing sampled receiver check, then run real process
            # title inspection. App readiness/identity stays a lifecycle fixture.
            fixture.stack.enter_context(patch.object(promote, 'web_after_reload', side_effect=REAL_WEB_AFTER_RELOAD))
            def reconcile():
                try:
                    promote.reconcile()
                except Exception as error:
                    errors.append(error)
                finally:
                    completed.set()

            with nginx_server(root, config) as (base, running):
                deadline = time.monotonic() + 10
                while True:
                    self.assertTrue(running())
                    try:
                        if fetch(port) == (200, 'blue'):
                            break
                    except OSError:
                        pass
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(.02)
                upload = http.client.HTTPConnection('127.0.0.1', port, timeout=10)
                worker = threading.Thread(target=reconcile, daemon=True)
                payload = b'buffered-upload-fixture-' * 4096
                try:
                    upload.putrequest('POST', '/upload', skip_host=True)
                    for name, value in {'Host': 'rill.example', 'Content-Length': str(len(payload)),
                                        'Expect': '100-continue', 'Connection': 'close'}.items():
                        upload.putheader(name, value)
                    upload.endheaders()
                    interim = b''
                    while not interim.endswith(b'\r\n\r\n'):
                        interim += upload.sock.recv(1)
                    self.assertIn(b'100 Continue', interim, 'Nginx did not accept the upload headers')
                    upload.send(payload[:16384])
                    self.assertFalse(blue.uploads, 'Request buffering was bypassed')
                    worker.start()
                    deadline = time.monotonic() + 10
                    while fetch(port) != (200, 'green') or 'nginx: worker process is shutting down' not in nginx_process_titles(base):
                        self.assertLess(time.monotonic(), deadline, 'No old worker retained the accepted upload')
                        time.sleep(.02)
                    # Give the starting (unguarded) reconciler time to prune.
                    completed.wait(1)
                    pruned_before_body = pruned.is_set()
                    upload.send(payload[16384:])
                    response = upload.getresponse()
                    result = response.status, response.read().decode()
                    self.assertTrue(completed.wait(10), 'Reconciliation did not finish after the upload')
                    self.assertFalse(errors, errors)
                    self.assertEqual(result, (200, 'blue:upload:' + hashlib.sha256(payload).hexdigest()))
                    self.assertFalse(pruned_before_body, 'Old listener was stopped with an accepted body outstanding')
                    self.assertEqual(blue.uploads, [payload])
                    self.assertFalse(green.uploads)
                    self.assertTrue(pruned.is_set(), 'Old slot was never pruned after its worker exited')
                    self.assertEqual(fetch(port), (200, 'green'))
                    print(f'nginx buffered upload: {len(payload)} exact bytes via blue, HTTP 200, then blue pruned; fresh green HTTP 200', flush=True)
                finally:
                    upload.close()
                    if worker.ident is not None:
                        worker.join(timeout=15)
                    self.assertFalse(worker.is_alive(), 'Reconciler outlived the disposable harness')

    @unittest.skipUnless(NGINX or DOCKER, 'Install nginx or set RILL_NGINX_DOCKER=1 for the upload control')
    def test_negative_control_detects_pruning_before_buffered_upload_finishes(self):
        with patch.object(promote, 'wait_for_nginx_workers', return_value=None, create=True):
            result = unittest.TestResult()
            NginxHarnessTests('test_reconcile_preserves_buffered_slow_upload_before_pruning').run(result)
        self.assertFalse(result.errors, result.errors)
        self.assertTrue(result.failures, 'Removing the nginx worker wait escaped the upload regression')
        self.assertIn('502', result.failures[0][1])

    @unittest.skipUnless(NGINX or DOCKER, 'Install nginx or set RILL_NGINX_DOCKER=1 for the real proxy control')
    def test_negative_control_detects_stopping_the_disposable_proxy(self):
        def stop_instead_of_reload(*, root, path, run):
            run('nginx', '-s', 'stop')
        with patch.object(slot_state, 'switch_upstream', side_effect=stop_instead_of_reload):
            result = unittest.TestResult()
            NginxHarnessTests('test_real_reload_keeps_hammer_and_in_flight_old_request_successful').run(result)
        self.assertTrue(result.failures, 'The proxy-stop control did not fail a continuity assertion: ' + str(result.errors))


if __name__ == "__main__":
    unittest.main(verbosity=2)
