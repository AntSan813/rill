import importlib.util
import io
from pathlib import Path
import sys
import unittest
from unittest.mock import patch
import urllib.error

spec = importlib.util.spec_from_file_location("release_smoke", Path(__file__).resolve().parents[1] / "scripts/release-smoke.py")
smoke = importlib.util.module_from_spec(spec)
spec.loader.exec_module(smoke)


class SmokeTests(unittest.TestCase):
    def test_committed_opus_fixture_has_exact_presentation_and_rejects_wrong_timing(self):
        raw = (smoke.ROOT / "frontend/tests/fixtures/opus-tone.mp4").read_bytes()
        smoke.check_opus_mp4(raw, 48000)
        with self.assertRaises(AssertionError):
            smoke.check_opus_mp4(raw, 47999)
        with self.assertRaises(AssertionError):
            smoke.check_opus_mp4(raw[:-1], 48000)

    def test_generated_media_contract_tracks_both_release_policies(self):
        key = "a" * 24
        self.assertEqual(smoke.media_contract({"key": key}, "wav"), (".wav", "audio/wav", '"' + key + '"'))
        self.assertEqual(smoke.media_contract({"key": key, "format": "opus"}, "opus"), (".mp4", "audio/mp4", '"' + key + '.opus"'))
        with self.assertRaises(AssertionError):
            smoke.media_contract({"key": key, "format": "opus"}, "wav")

    def test_namespace_refusal_precedes_archive_or_process_access(self):
        with patch.object(sys, "argv", ["release-smoke.py", "unused-artifact", "--require-network-isolation"]), patch.object(Path, "read_text", return_value="lo: 0\neth0: 0\n"), patch.object(smoke.subprocess, "Popen") as start:
            with self.assertRaisesRegex(SystemExit, "loopback-only"):
                smoke.main()
            start.assert_not_called()

    def test_invited_transport_preserves_scope_without_prototype_identity(self):
        seen = []

        def response(req, **_):
            seen.append(req)
            raise urllib.error.HTTPError(req.full_url, 404, "fixture", {}, io.BytesIO(b'{"error":"not_found"}'))

        with patch.object(smoke.urllib.request, "urlopen", side_effect=response):
            smoke.request("http://127.0.0.1:1", "/private/audio", status=404, method="HEAD", headers={"Cookie": "fixture-cookie", "Origin": smoke.FIXTURE_ORIGIN, "Range": "bytes=0-31"}, local_actor=False)
        headers = {name.lower(): value for name, value in seen[0].header_items()}
        self.assertEqual(seen[0].method, "HEAD")
        self.assertEqual(headers["cookie"], "fixture-cookie")
        self.assertEqual(headers["origin"], smoke.FIXTURE_ORIGIN)
        self.assertEqual(headers["range"], "bytes=0-31")
        self.assertNotIn("x-finalfm-listener", headers)
        self.assertNotIn("x-finalfm-admin", headers)

    def test_failure_diagnostics_do_not_copy_codes_or_private_content(self):
        private = b"fixture-login-secret and private transcript"
        error = urllib.error.HTTPError("http://127.0.0.1:1", 500, "fixture", {}, io.BytesIO(private))
        with patch.object(smoke.urllib.request, "urlopen", side_effect=error):
            with self.assertRaises(RuntimeError) as failed:
                smoke.request("http://127.0.0.1:1", "/v1/auth/exchange", body={"code": "fixture-login-secret"}, local_actor=False)
        self.assertIn("received 500", str(failed.exception))
        self.assertNotIn("fixture-login-secret", str(failed.exception))
        self.assertNotIn("private transcript", str(failed.exception))

    def test_pcm_fixture_accepts_only_the_exact_adapter_and_rejects_later_work(self):
        with smoke.pcm_fixture() as server:
            base = f"http://127.0.0.1:{server.server_port}"
            body = {"model": smoke.FIXTURE_MODEL, "input": "Fictional maintenance fixture", "voice": "marin", "response_format": "pcm"}
            headers = {"Authorization": "Bearer " + smoke.FIXTURE_KEY}
            self.assertEqual(smoke.request(base, "/v1/audio/speech", body=body, headers=headers, local_actor=False)[2], bytes(4800))
            for path, payload, auth in (("/v1/responses", body, headers), ("/v1/audio/speech", {**body, "model": "other-model"}, headers), ("/v1/audio/speech", body, {})):
                self.assertEqual(smoke.request(base, path, status=400, body=payload, headers=auth, local_actor=False)[2], b"")
            server.allow_requests = False
            self.assertEqual(smoke.request(base, "/v1/audio/speech", status=503, body=body, headers=headers, local_actor=False)[2], b"")
            self.assertEqual(server.calls, 5)


if __name__ == "__main__":
    unittest.main()
