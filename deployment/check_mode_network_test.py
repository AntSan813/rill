"""Exercise the check-mode syscall boundary with real local fake transports.

This checks the kernel boundary without invoking systemd or using a real host.
The unit's ExecStartPre probe separately refuses a host that cannot enforce it.
"""

from contextlib import ExitStack
import http.client
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import platform
import selectors
import socketserver
import subprocess
import sys
import threading
import unittest

import promote as p


CHILD = r'''
import ctypes, errno, http.client, json, os, platform, shlex, smtplib, socket, subprocess, sys, urllib.error, urllib.request
config = json.loads(sys.argv[1])
if config["filtered"]:
    # Linux classic BPF, matching the syscall names in SystemCallFilter.
    numbers = {
        "x86_64": {"connect": 42, "sendto": 44, "sendmsg": 46, "sendmmsg": 307},
        "aarch64": {"connect": 203, "sendto": 206, "sendmsg": 211, "sendmmsg": 269},
    }[platform.machine()]
    class Filter(ctypes.Structure):
        _fields_ = [("code", ctypes.c_ushort), ("jt", ctypes.c_ubyte), ("jf", ctypes.c_ubyte), ("k", ctypes.c_uint)]
    class Program(ctypes.Structure):
        _fields_ = [("len", ctypes.c_ushort), ("filter", ctypes.POINTER(Filter))]
    rules = [Filter(0x20, 0, 0, 0)]
    for name in config["denied"]:
        rules.extend((Filter(0x15, 0, 1, numbers[name]), Filter(0x06, 0, 0, 0x00050000 | errno.EPERM)))
    rules.append(Filter(0x06, 0, 0, 0x7fff0000))
    array = (Filter * len(rules))(*rules)
    program = Program(len(rules), array)
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.prctl(38, 1, 0, 0, 0) or libc.prctl(22, 2, ctypes.byref(program), 0, 0):
        raise OSError(ctypes.get_errno(), "Could not install test seccomp policy")
results = {}
for label in ("ai", "tts", "resend", "feed"):
    try:
        with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(
                "http://127.0.0.1:%d/%s" % (config["http"], label), timeout=2) as response:
            assert response.read() == b"fixture"
        results[label] = "sent"
    except urllib.error.URLError as error:
        if getattr(error.reason, "errno", None) != errno.EPERM:
            raise
        results[label] = "blocked"
try:
    sender = smtplib.SMTP("127.0.0.1", config["smtp"], timeout=2)
    sender.quit()
    results["smtp"] = "sent"
except OSError as error:
    if error.errno != errno.EPERM:
        raise
    results["smtp"] = "blocked"
try:
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as udp:
        udp.sendto(b"fixture", ("127.0.0.1", config["udp"]))
    results["udp"] = "sent"
except OSError as error:
    if error.errno != errno.EPERM:
        raise
    results["udp"] = "blocked"
# Accepted HTTP connections must remain usable: nginx is outside the app unit.
with socket.socket() as server:
    server.bind(("127.0.0.1", 0))
    server.listen(1)
    server.settimeout(5)
    probe = subprocess.run(shlex.split(config["probe"]), capture_output=True, timeout=3)
    assert probe.returncode == (0 if config["filtered"] else 1), probe.stderr
    print(json.dumps({"results": results, "health_port": server.getsockname()[1]}), flush=True)
    connection, _ = server.accept()
    with connection:
        connection.settimeout(3)
        connection.recv(4096)
        # Go's netFD.Write uses write(2), whereas Python's socket.sendall uses
        # sendto(2) even on connected sockets. Exercise the deployed Go path.
        os.write(connection.fileno(), b'HTTP/1.0 200 OK\r\nContent-Length: 15\r\n\r\n{"status":"ok"}')
'''


@unittest.skipUnless(sys.platform == "linux" and platform.machine() in {"x86_64", "aarch64"},
                     "Native Linux seccomp fixture requires x86_64 or aarch64")
class CheckModeNetworkTests(unittest.TestCase):
    def exercise(self, filtered):
        seen, datagram = [], threading.Event()

        class HTTP(BaseHTTPRequestHandler):
            def do_GET(self):
                seen.append(self.path)
                self.send_response(200)
                self.end_headers()
                self.wfile.write(b"fixture")

            def log_message(self, *args):
                pass

        class SMTP(socketserver.StreamRequestHandler):
            def handle(self):
                seen.append("smtp")
                self.wfile.write(b"220 local fixture\r\n")
                self.wfile.flush()
                if self.rfile.readline().strip() == b"quit":
                    self.wfile.write(b"221 closing\r\n")

        class UDP(socketserver.BaseRequestHandler):
            def handle(self):
                seen.append("udp")
                datagram.set()

        with ExitStack() as stack:
            servers = [ThreadingHTTPServer(("127.0.0.1", 0), HTTP),
                       socketserver.ThreadingTCPServer(("127.0.0.1", 0), SMTP),
                       socketserver.ThreadingUDPServer(("127.0.0.1", 0), UDP)]
            for server in servers:
                stack.callback(server.server_close)
                thread = threading.Thread(target=server.serve_forever, daemon=True)
                thread.start()
                stack.callback(thread.join, 3)
                stack.callback(server.shutdown)
            denied = p.CHECK_NETWORK_PROPERTIES[0].removeprefix("SystemCallFilter=~").split()
            config = {"filtered": filtered, "denied": denied, "probe": p.CHECK_NETWORK_PROBE,
                      **dict(zip(("http", "smtp", "udp"), (server.server_address[1] for server in servers)))}
            process = subprocess.Popen([sys.executable, "-c", CHILD, json.dumps(config)],
                                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            def cleanup():
                if process.poll() is None:
                    process.kill()
                process.wait(timeout=5)
                process.stdout.close()
                process.stderr.close()
            stack.callback(cleanup)
            with selectors.DefaultSelector() as ready:
                ready.register(process.stdout, selectors.EVENT_READ)
                self.assertTrue(ready.select(10), "Transport fixture did not report before deadline")
            line = process.stdout.readline()
            if not line:
                _out, error = process.communicate(timeout=5)
                self.fail("Transport fixture exited early: " + error)
            report = json.loads(line)
            health = http.client.HTTPConnection("127.0.0.1", report["health_port"], timeout=5)
            stack.callback(health.close)
            health.request("GET", "/health")
            response = health.getresponse()
            self.assertEqual(response.status, 200)
            self.assertEqual(response.read(), b'{"status":"ok"}')
            _out, error = process.communicate(timeout=5)
            self.assertEqual(process.returncode, 0, error)
            if not filtered:
                self.assertTrue(datagram.wait(2), "Negative control UDP request never arrived")
            return report["results"], seen

    def test_check_mode_blocks_ai_tts_resend_smtp_and_feed_transports_but_serves_health(self):
        results, seen = self.exercise(True)
        self.assertEqual(results, {label: "blocked" for label in ("ai", "tts", "resend", "feed", "smtp", "udp")})
        self.assertEqual(seen, [])

    def test_negative_control_without_filter_reaches_every_transport(self):
        results, seen = self.exercise(False)
        self.assertEqual(results, {label: "sent" for label in ("ai", "tts", "resend", "feed", "smtp", "udp")})
        self.assertEqual(set(seen), {"/ai", "/tts", "/resend", "/feed", "smtp", "udp"})


if __name__ == "__main__":
    unittest.main()
