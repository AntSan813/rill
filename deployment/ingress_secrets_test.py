"""Host ingress and secret checks use local fixtures only."""

from contextlib import redirect_stderr, redirect_stdout
import io
import json
import os
from pathlib import Path
import shutil
import tempfile
import unittest
import uuid
from unittest.mock import patch
from urllib.parse import urlsplit

from deploy_test import VALUES
import health_check
import host_description
import promote as p
import promote_test
import secret_files as secrets


HOME = {"name": "home", "ingress": "cloudflare-tunnel", "public_origin": "https://rill.example"}
TOKEN = "eyJfixture_NeverUseForAccess+/=="


def assert_loopback_verification(case, calls, allowed, direct, proxied):
    # Convergence checks both the existing and requested selections. Every
    # check must still use an exact loopback origin/release/service triple.
    actual = [call.args for call in calls]
    case.assertTrue(actual)
    for check in actual:
        case.assertIn(check, allowed)
    case.assertIn(direct, actual)
    case.assertIn(proxied, actual)
    case.assertLess(actual.index(direct), actual.index(proxied))
    case.assertEqual(actual[-1], proxied)


class HostDescriptionTests(unittest.TestCase):
    def test_loads_tunnel_host_and_requires_host_file(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "host.json"
            with self.assertRaisesRegex(ValueError, "Missing host description"):
                host_description.load(path)
            path.write_text(json.dumps(HOME))
            self.assertEqual(host_description.load(path), HOME)

    def test_negative_control_rejects_invalid_shape_name_ingress_and_origin(self):
        broken = [[], {}, {**HOME, "unknown": "field"}, {**HOME, "name": "../home"},
                  {**HOME, "name": None}, {**HOME, "ingress": "direct"}, {**HOME, "ingress": "nginx" + "-tls"},
                  {**HOME, "ingress": []}, {**HOME, "public_origin": "http://rill.example"}]
        for value in broken:
            with self.subTest(value=value), self.assertRaises(ValueError):
                host_description.validate(value)
        for value in (None, "https://rill.example/", "https://rill.example/path", "https://rill.example?q=1",
                      "https://rill.example#part", "https://user:password@rill.example", "https://rill.example:99999",
                      "https://rill.example:bad", "https://rill.example\n", "https://rill .fm"):
            with self.subTest(origin=value), self.assertRaises(ValueError):
                host_description.validate_origin(value)
        self.assertEqual(host_description.validate_origin("https://rill.example"), "https://rill.example")


class HealthHostTests(unittest.TestCase):
    def test_health_reads_host_file_without_origin_flag(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "host.json"
            path.write_text(json.dumps(HOME))
            self.assertEqual(health_check.configured_origin(host_file=path), "https://rill.example")
        with patch.object(health_check.host_description, "load", return_value=HOME), \
                patch.object(health_check, "observe", return_value={"OpsHealthy": 1}) as observe, \
                patch("sys.argv", ["health_check.py", "--defer-cloud-backup"]), redirect_stdout(io.StringIO()):
            with self.assertRaises(SystemExit) as done:
                health_check.main()
            self.assertEqual(done.exception.code, 0)
            self.assertEqual(observe.call_args.args[0], "https://rill.example")
            self.assertIs(observe.call_args.kwargs["require_cloud_backup"], False)

    def test_health_refuses_missing_or_invalid_host_file(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "host.json"
            with self.assertRaisesRegex(ValueError, "Missing host description"):
                health_check.configured_origin(host_file=path)
            for raw in ('{"name":', json.dumps({**HOME, "public_origin": "http://rill.example"})):
                path.write_text(raw)
                with self.subTest(raw=raw), self.assertRaises(ValueError):
                    health_check.configured_origin(host_file=path)

    def test_legacy_origin_flag_is_refused_before_observation(self):
        with patch("sys.argv", ["health_check.py", "--origin", "https://rill.example"]), \
                patch.object(health_check, "observe") as observe, redirect_stderr(io.StringIO()), \
                self.assertRaises(SystemExit) as refused:
            health_check.main()
        self.assertEqual(refused.exception.code, 2)
        observe.assert_not_called()


class TunnelSecretTests(unittest.TestCase):
    def test_token_is_optional_host_file_and_never_enters_runtime_environment(self):
        self.assertEqual(secrets.validate(VALUES), VALUES)
        self.assertIsNone(secrets.render(VALUES)[secrets.CLOUDFLARE_TOKEN_FILE])
        values = {**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": TOKEN}
        self.assertEqual(secrets.validate(values), values)
        files = secrets.render(values)
        self.assertEqual(files[secrets.CLOUDFLARE_TOKEN_FILE], TOKEN + "\n")
        self.assertNotIn(TOKEN, files["runtime.env"])
        self.assertNotIn("CLOUDFLARE_TUNNEL_TOKEN", files["runtime.env"])
        self.assertEqual(secrets.parse_files(files), values)
        legacy = {name: value for name, value in secrets.render(VALUES).items() if name in secrets.LEGACY_FILES}
        self.assertEqual(secrets.parse_files(legacy), VALUES)

    def test_negative_control_rejects_bad_token_format_without_echoing_values(self):
        for token in ("private token", "private\nvalue", "private\tvalue", "private`command`", "private" * 3000):
            with self.subTest(length=len(token)), self.assertRaisesRegex(secrets.SecretError, "CLOUDFLARE_TUNNEL_TOKEN") as caught:
                secrets.validate({**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": token})
            self.assertNotIn(token, str(caught.exception))
        files = secrets.render({**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": TOKEN})
        for raw in (TOKEN, "\n", TOKEN + "\n\n", TOKEN + "\nextra\n"):
            with self.subTest(lines=raw.count("\n")), self.assertRaises(secrets.SecretError) as caught:
                secrets.parse_files({**files, secrets.CLOUDFLARE_TOKEN_FILE: raw})
            self.assertNotIn(TOKEN, str(caught.exception))

    def test_target_token_is_required_and_missing_name_is_clear(self):
        files = secrets.render(VALUES)
        with self.assertRaisesRegex(p.PromotionRefused, "Missing required host secret: CLOUDFLARE_TUNNEL_TOKEN") as caught:
            p.require_host_secrets(files)
        self.assertNotIn(VALUES["GEMINI_API_KEY"], p.failure_reason(caught.exception))
        p.require_host_secrets(secrets.render({**VALUES, "CLOUDFLARE_TUNNEL_TOKEN": TOKEN}))
        with self.assertRaisesRegex(p.PromotionRefused, "Invalid format for CLOUDFLARE_TUNNEL_TOKEN"):
            p.require_host_secrets({secrets.CLOUDFLARE_TOKEN_FILE: "private token\n"})

    def test_candidate_check_reads_target_description_and_always_removes_upload(self):
        root = Path("/tmp/rill-deploy." + uuid.uuid4().hex[:6])
        root.mkdir(mode=0o700)
        self.addCleanup(lambda: shutil.rmtree(root))
        path = root / "secrets.json"
        etc = root / "etc"
        etc.mkdir()
        (etc / "host.json").write_text(json.dumps(HOME))
        for token in (None, TOKEN):
            values = {**VALUES, **({"CLOUDFLARE_TUNNEL_TOKEN": token} if token else {})}
            payload = {"files": secrets.render(values), "secrets_blob_id": "b" * 40}
            path.write_text(json.dumps(payload))
            path.chmod(0o600)
            with self.subTest(token_present=token is not None), \
                    patch.object(p, "RUNTIME", etc / "runtime.env"), \
                    patch.object(p, "provider_preflight", return_value={"provider_names": [], "selected_providers": []}):
                if token:
                    self.assertEqual(p.candidate_secrets(path), payload)
                else:
                    with self.assertRaisesRegex(p.PromotionRefused, "CLOUDFLARE_TUNNEL_TOKEN"):
                        p.candidate_secrets(path)
                self.assertFalse(path.exists())


class TunnelWebTests(unittest.TestCase):
    def test_local_nginx_checks_keep_public_host_and_verify_exact_asset_bytes(self):
        with tempfile.TemporaryDirectory() as temporary:
            release = Path(temporary)
            assets = release / "web/assets"
            assets.mkdir(parents=True)
            shell = b'<script src="/assets/app.js"></script>'
            script = b'console.log("fixture");'
            (release / "web/index.html").write_bytes(shell)
            (assets / "app.js").write_bytes(script)
            responses = {"/health": b'{"status":"ok"}', "/": shell,
                         "/sign-in": shell, "/assets/app.js": script}
            requests = []
            def response(request, timeout):
                requests.append(request)
                body = io.BytesIO(responses[urlsplit(request.full_url).path])
                body.headers = {'X-Rill-Upstream': '127.0.0.1:8768'}
                return body
            with patch.object(p.urllib.request, "build_opener") as build, \
                    patch.object(p, "run", return_value="42"), \
                    patch.object(Path, "resolve", return_value=release / "finalfm"):
                build.return_value.open.side_effect = response
                p.web(p.LOCAL_ORIGIN, release)
                self.assertTrue(requests)
                self.assertTrue(all(request.full_url.startswith("http://127.0.0.1:80/") for request in requests))
                self.assertTrue(all(request.get_header("Host") == "rill.example" for request in requests))
                responses["/assets/app.js"] = b"wrong host release"
                with self.assertRaisesRegex(p.PromotionRefused, "Served JavaScript differs"):
                    p.web(p.LOCAL_ORIGIN, release)


class TunnelPromotionTests(unittest.TestCase):
    execute = promote_test.PromotionTests.execute
    command = promote_test.PromotionTests.command

    def setUp(self):
        promote_test.SecretPromotionTests.setUp(self)
        self.host_file = self.etc / "host.json"
        self.host_file.write_text(json.dumps(HOME))
        self.host_file.chmod(0o644)

    def test_promotion_checks_loopback_nginx_without_public_dns(self):
        p.promote(self.candidate)
        direct = ('http://127.0.0.1:8769', self.candidate, 'finalfm@green.service')
        proxied = (p.LOCAL_ORIGIN, self.candidate, 'finalfm@green.service')
        allowed = {direct, proxied,
                   ('http://127.0.0.1:8768', self.previous, 'finalfm@blue.service'),
                   (p.LOCAL_ORIGIN, self.previous, 'finalfm@blue.service')}
        assert_loopback_verification(self, self.web.call_args_list, allowed, direct, proxied)
        self.web.reset_mock()
        p.promote(self.candidate)
        assert_loopback_verification(self, self.web.call_args_list, {direct, proxied}, direct, proxied)

    def test_failed_switched_release_returns_traffic_to_previous_slot(self):
        def check(origin, release, service=None):
            if origin == p.LOCAL_ORIGIN and release == self.candidate:
                raise RuntimeError("fixture local nginx failure")
        self.web.side_effect = check
        with self.assertRaisesRegex(RuntimeError, "fixture local nginx failure"):
            p.promote(self.candidate)
        self.assertIn(unittest.mock.call("http://127.0.0.1:80", self.candidate, "finalfm@green.service"),
                      self.web.call_args_list)
        self.assertEqual(self.web.call_args.args, ("http://127.0.0.1:80", self.previous, "finalfm@blue.service"))
        self.assertEqual(p.slot_state.live_slot(p.CURRENT.parent), "blue")
        self.assertEqual(p.UPSTREAM.read_text(), p.slot_state.upstream_text("blue"))
        self.assertEqual(p.CURRENT.resolve(), self.previous)
        self.assertFalse(any(call.args[:2] == ("systemctl", "stop") and "finalfm@blue.service" in call.args
                             for call in self.run.call_args_list))
        self.assertFalse(any(call.args[:2] == ("systemctl", "stop") and "nginx.service" in call.args
                             for call in self.run.call_args_list))
        self.assertEqual(self.receipt.call_args.args[1]["status"], "failed_previous_release_retained")

    def test_selection_alias_and_root_private_token_are_managed_with_other_files(self):
        values = {**self.new, "CLOUDFLARE_TUNNEL_TOKEN": TOKEN}
        p.promote(self.candidate, {**self.secrets, "files": secrets.render(values)})
        alias = self.etc / secrets.CLOUDFLARE_TOKEN_FILE
        self.assertTrue(alias.is_symlink())
        self.assertEqual(alias.readlink(), p.selected_link() / "secrets" / secrets.CLOUDFLARE_TOKEN_FILE)
        token = alias.resolve()
        self.assertEqual(token.stat().st_uid, os.getuid())
        self.assertEqual(token.stat().st_mode & 0o777, 0o600)
        self.assertEqual(token.read_text(), TOKEN + "\n")
        self.assertEqual(secrets.parse_files(p.current_secret_files()), values)

    def test_configuration_checks_existing_token_and_protects_host_description(self):
        unit = self.etc / "finalfm@.service"
        unit.write_text("[Service]\n")
        lock = p.OPS / "maintenance.lock"
        lock.touch()
        # Exercise real checks; the shared promotion fixture normally stubs them.
        with patch.object(p, "UNIT", unit):
            real = REAL_CONFIGURATION
            with self.assertRaisesRegex(p.PromotionRefused, "CLOUDFLARE_TUNNEL_TOKEN"):
                real()
            token = p.managed_paths()[secrets.CLOUDFLARE_TOKEN_FILE]
            p.atomic_private(token, TOKEN + "\n")
            baseline = real()
            self.assertIn(str(self.host_file) + ":sha256", baseline)
            self.assertIn(str(self.etc / secrets.CLOUDFLARE_TOKEN_FILE) + ":sha256", baseline)
            token.chmod(0o644)
            with self.assertRaisesRegex(p.PromotionRefused, "secrets file permissions"):
                real()
            token.chmod(0o600)
            self.host_file.chmod(0o600)
            with self.assertRaisesRegex(p.PromotionRefused, "0644 host.json"):
                real()
            self.host_file.chmod(0o644)
            self.host_file.write_text(json.dumps({**HOME, "name": "home-two"}))
            self.assertNotEqual(real(), baseline)


class TunnelRestoreTests(unittest.TestCase):
    execute = promote_test.PromotionTests.execute
    command = promote_test.PromotionTests.command

    def setUp(self):
        promote_test.RestorePreviousTests.setUp(self)
        (self.etc / "host.json").write_text(json.dumps(HOME))

    def test_restore_previous_checks_local_nginx(self):
        receipt = p.restore_previous()
        self.assertEqual(receipt["status"], "previous_restored")
        direct = ('http://127.0.0.1:8768', self.previous, 'finalfm@blue.service')
        proxied = (p.LOCAL_ORIGIN, self.previous, 'finalfm@blue.service')
        allowed = {direct, proxied,
                   ('http://127.0.0.1:8769', self.candidate, 'finalfm@green.service'),
                   (p.LOCAL_ORIGIN, self.candidate, 'finalfm@green.service')}
        assert_loopback_verification(self, self.web.call_args_list, allowed, direct, proxied)
        self.assertEqual(p.slot_state.live_slot(p.CURRENT.parent), "blue")


REAL_CONFIGURATION = p.configuration


if __name__ == "__main__":
    unittest.main()
