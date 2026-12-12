#!/usr/bin/env python3
"""Exercise the candidate and same-artifact recovery with fictional text and PCM."""

import argparse
from contextlib import contextmanager
from datetime import datetime, timedelta, timezone
import hashlib
from http.cookies import SimpleCookie
from http.server import BaseHTTPRequestHandler, HTTPServer
import io
import json
from pathlib import Path
import re
import socket
import subprocess
import sys
import tarfile
import tempfile
import threading
import time
import urllib.error
import urllib.request
import wave

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "deployment"))
import recovery

FIXTURE_ORIGIN = "https://release-fixture.invalid"
FIXTURE_MODEL = "release-fixture-pcm-v1"
FIXTURE_KEY = "release-fixture-not-a-credential"


def mp4_children(raw):
    children = {}
    at = 0
    while at < len(raw):
        assert len(raw) - at >= 8
        size = int.from_bytes(raw[at:at + 4], "big")
        name = raw[at + 4:at + 8].decode("ascii")
        assert 8 <= size <= len(raw) - at and name not in children
        children[name] = raw[at + 8:at + size]
        at += size
    return children


def check_opus_mp4(raw, frames, rate=24000, channels=1):
    boxes = mp4_children(raw)
    assert list(boxes) == ["ftyp", "moov", "mdat"] and boxes["ftyp"][:4] == b"isom"
    moov = mp4_children(boxes["moov"])
    trak = mp4_children(moov["trak"])
    mdia = mp4_children(trak["mdia"])
    stbl = mp4_children(mp4_children(mdia["minf"])["stbl"])
    stsd = stbl["stsd"]
    assert stsd[:8] == bytes(7) + b"\x01"
    entry = mp4_children(stsd[8:])["Opus"]
    dops = mp4_children(entry[28:])["dOps"]
    assert len(dops) == 11 and dops[0] == 0 and dops[1] == channels
    pre_skip = int.from_bytes(dops[2:4], "big")
    assert int.from_bytes(dops[4:8], "big") == rate and pre_skip > 0
    samples48k = frames * 48000 // rate
    mvhd, mdhd = moov["mvhd"], mdia["mdhd"]
    assert mvhd[0] == mdhd[0] == 0
    assert int.from_bytes(mvhd[12:16], "big") == int.from_bytes(mdhd[12:16], "big") == 48000
    assert int.from_bytes(mvhd[16:20], "big") == samples48k
    assert int.from_bytes(mdhd[16:20], "big") - pre_skip == samples48k
    edit = mp4_children(trak["edts"])["elst"]
    assert len(edit) == 20 and edit[:8] == bytes(7) + b"\x01"
    assert int.from_bytes(edit[8:12], "big") == samples48k
    assert int.from_bytes(edit[12:16], "big", signed=True) == pre_skip
    assert edit[16:20] == b"\x00\x01\x00\x00"


def media_contract(asset, writer):
    assert writer in {"wav", "opus"}
    assert asset.get("format", "") == ("opus" if writer == "opus" else "")
    suffix, content_type = (".mp4", "audio/mp4") if writer == "opus" else (".wav", "audio/wav")
    etag = '"' + asset["key"] + (".opus" if writer == "opus" else "") + '"'
    return suffix, content_type, etag


def check_generated_media(raw, writer):
    if writer == "opus":
        check_opus_mp4(raw, 7680)
    else:
        with wave.open(io.BytesIO(raw)) as wav:
            assert (wav.getnchannels(), wav.getsampwidth(), wav.getframerate(), wav.getnframes()) == (1, 2, 24000, 7680)
            assert wav.readframes(wav.getnframes()) == bytes(15360)


def seed_opus_fixture(directory, segment, provider):
    # Seed a separate, explicitly synthetic read-path fixture. The generated
    # invited recordings below keep the real binary's keys and original bytes.
    def hash_parts(*parts):
        return hashlib.sha256("\x00".join(parts).encode()).hexdigest()[:24]

    def json_hash(value):
        raw = json.dumps(value, separators=(",", ":"), ensure_ascii=False)
        # Match encoding/json's string escaping for the domain cache identity.
        for literal, escaped in (("&", "\\u0026"), ("<", "\\u003c"), (">", "\\u003e"), ("\u2028", "\\u2028"), ("\u2029", "\\u2029")):
            raw = raw.replace(literal, escaped)
        return hash_parts(raw)

    key = hash_parts("segment-audio-v2", segment["id"], json_hash(segment["turns"]), json_hash(segment["hosts"]), json_hash(provider))
    raw = (ROOT / "frontend/tests/fixtures/opus-tone.mp4").read_bytes()
    check_opus_mp4(raw, 48000)
    audio = directory / "audio"
    audio.mkdir(exist_ok=True)
    metadata = {"key": key, "format": "opus", "duration_seconds": 2, "sample_rate": 24000, "channels": 1, "created_at": datetime.now(timezone.utc).isoformat(), "provider": provider}
    (audio / (key + ".mp4")).write_bytes(raw)
    (audio / (key + ".json")).write_text(json.dumps(metadata))
    return metadata, raw


def check_seeded_opus(base, segment, asset, raw):
    path = "/v1/segments/" + segment["id"] + "/audio?key=" + asset["key"]
    _, content_type, etag = media_contract(asset, "opus")
    for method in ("GET", "HEAD"):
        _, headers, body = request(base, path, method=method)
        assert body == (raw if method == "GET" else b"")
        assert headers["Content-Type"] == content_type and headers["ETag"] == etag
        assert int(headers["Content-Length"]) == len(raw)
    _, headers, body = request(base, path, status=206, headers={"Range": "bytes=0-31"})
    assert body == raw[:32] and headers["Content-Range"] == f"bytes 0-31/{len(raw)}" and headers["ETag"] == etag
    assert not request(base, path, status=304, headers={"If-None-Match": etag})[2]


def request(base, path, status=200, body=None, method=None, headers=None, local_actor=True):
    supplied = {"Content-Type": "application/json"}
    if local_actor:
        supplied["X-FinalFM-Listener"] = "release-fixture"
    supplied.update(headers or {})
    data = None if body is None else json.dumps(body).encode()
    req = urllib.request.Request(base + path, data=data, headers=supplied, method=method)
    try:
        with urllib.request.urlopen(req, timeout=10) as response:
            result = (response.status, response.headers, response.read())
    except urllib.error.HTTPError as error:
        result = (error.code, error.headers, error.read())
    if result[0] != status:
        # Authentication and private fixture content never enter diagnostics.
        raise RuntimeError(f"{req.get_method()} {path}: expected {status}, received {result[0]}")
    return result


class PCMFixture(BaseHTTPRequestHandler):
    """Only the existing adapter's loopback PCM endpoint is accepted."""

    def do_POST(self):
        self.server.calls += 1
        length = int(self.headers.get("Content-Length", "0"))
        status, data = 400, b""
        if 0 < length <= 16384:
            try:
                body = json.loads(self.rfile.read(length))
                valid = self.path == "/v1/audio/speech" and self.headers.get("Authorization") == "Bearer " + FIXTURE_KEY and body.get("model") == FIXTURE_MODEL and body.get("response_format") == "pcm" and isinstance(body.get("input"), str) and body["input"] and body.get("voice") in {"marin", "cedar"}
                if valid:
                    status = 200 if self.server.allow_requests else 503
                    data = bytes(4800) if status == 200 else b""
            except (ValueError, AttributeError):
                pass
        self.send_response(status)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def log_message(self, *_):
        pass


@contextmanager
def pcm_fixture():
    with HTTPServer(("127.0.0.1", 0), PCMFixture) as server:
        server.calls, server.allow_requests = 0, True
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield server
        finally:
            server.shutdown()
            thread.join(timeout=5)


def wait_ready(process, base):
    deadline = time.monotonic() + 15
    while True:
        if process.poll() is not None:
            raise RuntimeError("Candidate exited before readiness; see .tools/smoke/server.log")
        try:
            assert json.loads(request(base, "/health")[2])["status"] == "ok"
            return
        except urllib.error.URLError:
            if time.monotonic() >= deadline:
                raise RuntimeError("Candidate readiness timed out")
            time.sleep(0.1)


def stop_candidate(process):
    start = time.monotonic()
    process.terminate()
    try:
        code = process.wait(timeout=15)
    except subprocess.TimeoutExpired:
        process.kill()
        process.wait()
        raise RuntimeError("Candidate did not stop within the fixture deadline")
    if code != 0:
        raise RuntimeError("Candidate did not exit cleanly")
    return round(time.monotonic() - start, 4)


@contextmanager
def running_candidate(command, base, temporary, env, log):
    process = subprocess.Popen(command, cwd=temporary, env=env, stdout=log, stderr=log)
    try:
        wait_ready(process, base)
        yield
    finally:
        if process.poll() is None:
            stop_candidate(process)


def recovery_smoke(bundle, temporary, base, env, artifact_sha256, log, writer):
    data, snapshot, restored = (temporary / name for name in ("invited-data", "snapshot", "restored-data"))
    lock = temporary / "maintenance.lock"
    lock.touch(mode=0o600)
    restored.mkdir(mode=0o700)

    def operator(*arguments):
        return json.loads(subprocess.check_output([str(bundle / "finalfm-access"), "-data", str(data), *arguments], cwd=temporary, env=env, timeout=10))

    accounts = {name: operator("-create-account", "release-" + name, "-role", role) for name, role in (("owner", "listener"), ("viewer", "listener"), ("revoked", "listener"), ("admin", "admin"))}
    codes = {name: operator("-issue-code", account["account_id"])["code"] for name, account in accounts.items()}
    cookies = {}

    def api(name, path, **arguments):
        headers = {"Origin": FIXTURE_ORIGIN, **arguments.pop("headers", {})}
        if name is not None:
            headers["Cookie"] = cookies[name]
        return request(base, path, headers=headers, local_actor=False, **arguments)

    def json_api(name, path, **arguments):
        return json.loads(api(name, path, **arguments)[2])

    with pcm_fixture() as speech:
        fixture_env = {**env, "FINALFM_SPEECH_PROVIDER": "openai", "FINALFM_SPEECH_MODEL": FIXTURE_MODEL, "OPENAI_API_KEY": FIXTURE_KEY, "OPENAI_BASE_URL": f"http://127.0.0.1:{speech.server_port}/v1", "FINALFM_ALLOWED_ORIGINS": FIXTURE_ORIGIN}

        def command(directory):
            # The real child holds the same external inode as maintenance. The
            # worker and seed import stay disabled across both starts.
            return ["flock", "--shared", "--nonblock", "--no-fork", str(lock), str(bundle / "finalfm"), "-env=", "-refresh-interval=0", "-production", "-access-mode=invited", "-public-origin=" + FIXTURE_ORIGIN, "-addr=" + base.removeprefix("http://"), "-data=" + str(directory), "-feeds=" + str(temporary / "feeds.json"), "-web=" + str(bundle / "web")]

        with running_candidate(command(data), base, temporary, fixture_env, log):
            for name, code in codes.items():
                _, headers, raw = api(None, "/v1/auth/exchange", body={"code": code})
                cookie = SimpleCookie(headers["Set-Cookie"])["__Host-finalfm-session"]
                assert cookie["secure"] and cookie["httponly"] and cookie["samesite"] == "Lax" and cookie["path"] == "/" and not cookie["domain"]
                cookies[name] = cookie.OutputString(attrs=[])
                assert json.loads(raw)["principal"]["account_id"] == accounts[name]["account_id"]
            codes.clear()
            station = json_api("owner", "/v1/channels", status=201, body={"name": "Fictional recovery fixture", "visibility": "community", "publication_mode": "manual", "source_mode": "original_only", "source_ids": [], "topic_ids": []})
            station_path = "/v1/channels/" + station["id"]
            assert station["source_ids"] == [] and station.get("topic_ids", []) == []
            policy = json_api("admin", "/v1/admin/production")["report"]["policy"]
            now = datetime.now(timezone.utc)
            policy = json_api("admin", "/v1/admin/production", method="PATCH", body={"version": policy["version"], "stopped": False, "limits": {"period_start": (now - timedelta(hours=1)).isoformat(), "period_end": (now + timedelta(hours=1)).isoformat(), "budget_microusd": 1_000_000, "concurrent_attempts": 1, "concurrent_jobs": 1, "payers": [{"payer_id": accounts["owner"]["account_id"], "budget_microusd": 1_000_000, "concurrent_attempts": 1, "concurrent_jobs": 1}]}})
            # Dollar budgets admit only priced models, so the PCM fixture gets an explicit fictional rate.
            pricing = json_api("admin", "/v1/settings/pricing")
            fixture = next(model for model in pricing["models"] if model["model"] == FIXTURE_MODEL)
            json_api("admin", "/v1/settings/pricing", method="PATCH", body={"version": pricing["settings"]["version"], "rates": [{"provider": fixture["name"], "model": FIXTURE_MODEL, "namespace": fixture["namespace"], "input_per_million": "1", "output_per_million": "1", "cached_input_per_million": "0", "source": "Release smoke fictional fixture rate"}]})

            def publish(title, audience):
                content = {"title": title, "context": "Fictional authored recovery context; this is not sourced news or reviewed speech.", "references": [], "turns": [{"host_id": station["hosts"][0]["id"], "text": title + " is an invented maintenance example.", "kind": "commentary", "source_ids": []}, {"host_id": station["hosts"][1]["id"], "text": "Does " + title + " survive the same-artifact restore?", "kind": "question", "source_ids": []}]}
                draft = json_api("owner", station_path + "/drafts", status=201, body={"content": content})
                result = json_api("owner", station_path + "/drafts/" + draft["id"] + "/publish", body={"revision": draft["revision"], "settings_version": station["settings_version"], "request_id": "publish-" + draft["id"], "change_kind": "style", "audience": audience})
                assert result["segment"]["review"] == "creator-authored-unreviewed" and result["segment"]["origin"] == "creator"
                return draft, result

            draft, first = publish("Public recovery fixture", "community")
            audio_path = "/v1/segments/" + first["segment"]["id"] + "/audio"
            asset = json_api("viewer", audio_path, body={})["audio"]
            _, headers, original_media = api("viewer", audio_path)
            suffix, content_type, etag = media_contract(asset, writer)
            assert headers["Content-Type"] == content_type and headers["ETag"] == etag
            check_generated_media(original_media, writer)
            assert asset["provider"]["model"] == FIXTURE_MODEL and asset["sample_rate"] == 24000
            assert asset["channels"] == 1 and asset["duration_seconds"] == 7680 / 24000

            content = draft["content"]
            content["turns"][0]["text"] = "A new fictional wording leaves the historical text and recording intact."
            draft = json_api("owner", station_path + "/drafts/" + draft["id"], method="PATCH", body={"revision": draft["revision"], "content": content})
            unvoiced = json_api("owner", station_path + "/drafts/" + draft["id"] + "/publish", body={"revision": draft["revision"], "settings_version": station["settings_version"], "request_id": "style-" + draft["id"], "change_kind": "style", "audience": "community"})
            assert unvoiced["publication"]["predecessor_id"] == first["publication"]["id"] and unvoiced["segment"]["id"] != first["segment"]["id"]
            _, private = publish("Private recovery fixture", "private")
            private_audio_path = "/v1/segments/" + private["segment"]["id"] + "/audio"
            private_asset = json_api("owner", private_audio_path, body={})["audio"]
            private_media = api("owner", private_audio_path)[2]
            api("viewer", private_audio_path, status=404)
            assert api("revoked", audio_path)[2] == original_media
            json_api("admin", "/v1/admin/accounts/" + accounts["revoked"]["account_id"] + "/revoke", body={})
            api("revoked", audio_path, status=401)
            json_api("admin", "/v1/admin/production", method="PATCH", body={"version": policy["version"], "stopped": True})
            history_path = station_path + "/publications/" + first["publication"]["id"]
            historical = json_api("owner", history_path)
            assert historical["publication"]["superseded_at"] and historical["segment"] == first["segment"]
            report = json_api("admin", "/v1/admin/production")["report"]
            assert report["totals"]["charged"] == speech.calls == 4
            before_recovery_calls = speech.calls
            speech.allow_requests = False
            try:
                with recovery.maintenance_lock(lock, data):
                    raise RuntimeError("Maintenance acquired the live child's lock")
            except RuntimeError as error:
                if "holds the lock" not in str(error):
                    raise

        inode = lock.stat().st_ino
        with recovery.maintenance_lock(lock, data):
            manifest = recovery.backup_snapshot(data, snapshot, artifact_sha256)
            displaced = recovery.restore_snapshot(restored, snapshot)
        assert lock.stat().st_ino == inode and not list(displaced.iterdir())
        assert recovery.database_facts(restored / recovery.DATABASE) == manifest["database"]
        media = {name: digest for name, digest in manifest["files"].items() if name.startswith("audio/")}
        assert recovery.sha256(restored / "audio" / (asset["key"] + suffix)) == hashlib.sha256(original_media).hexdigest()

        with running_candidate(command(restored), base, temporary, fixture_env, log):
            assert json_api("viewer", "/v1/auth/session")["principal"]["account_id"] == accounts["viewer"]["account_id"]
            assert json_api("owner", history_path) == historical
            assert json_api("viewer", history_path) == historical
            assert json_api("owner", station_path + "/publications/" + unvoiced["publication"]["id"]) == unvoiced
            assert json_api("owner", station_path + "/publications/" + private["publication"]["id"]) == private
            for name, path, recording, raw in (("viewer", audio_path, asset, original_media), ("owner", private_audio_path, private_asset, private_media)):
                _, content_type, etag = media_contract(recording, writer)
                _, headers, body = api(name, path)
                assert body == raw and headers["ETag"] == etag and headers["Content-Type"] == content_type and headers["Cache-Control"] == "private, no-cache, must-revalidate"
                _, headers, body = api(name, path, method="HEAD")
                assert not body and int(headers["Content-Length"]) == len(raw) and headers["ETag"] == etag
                _, headers, body = api(name, path, status=206, headers={"Range": "bytes=8-31"})
                assert body == raw[8:32] and headers["Content-Range"] == f"bytes 8-31/{len(raw)}" and headers["ETag"] == etag
                api(name, path, status=304, headers={"If-None-Match": etag})
            for name, path, status in ((None, audio_path, 401), ("revoked", audio_path, 401), ("viewer", private_audio_path, 404)):
                api(name, path, status=status)
                api(name, path, status=status, method="HEAD")
                api(name, path, status=status, headers={"Range": "bytes=0-31"})
            api("viewer", station_path + "/publications/" + private["publication"]["id"], status=404)
            unvoiced_path = "/v1/segments/" + unvoiced["segment"]["id"] + "/audio"
            assert json_api("viewer", unvoiced_path, status=409)["error"] == "audio_not_ready"
            api("viewer", unvoiced_path, status=409, method="HEAD")
            assert json_api("viewer", unvoiced_path, status=409, headers={"Range": "bytes=0-31"})["error"] == "audio_not_ready"
            assert json_api("admin", "/v1/admin/production")["report"] == report
        assert speech.calls == before_recovery_calls
        assert {path.relative_to(restored).as_posix(): recovery.sha256(path) for path in recovery.regular_files(restored / "audio")} == media
        return {"publication_id": first["publication"]["id"], "segment_id": first["segment"]["id"], "script_revision": first["segment"]["script_revision"], "transcript_sha256": hashlib.sha256(json.dumps(first["segment"], sort_keys=True).encode()).hexdigest(), "audio_key": asset["key"], "audio_format": writer, "audio_sha256": hashlib.sha256(original_media).hexdigest(), "fixture_attempts": before_recovery_calls, "recovery_fixture_attempts": speech.calls - before_recovery_calls, "database": manifest["database"], "checks": ["historical-publication-and-cast", "matching-fixture-media", "live-child-maintenance-lock", "snapshot-restore-identical-database", "restored-session", "cached-get-head-range-etag", "unauthenticated-revoked-private-denial", "unvoiced-read-only-409", "no-regeneration-or-new-attempts", "unchanged-media-files"]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("artifact", type=Path)
    parser.add_argument("--require-network-isolation", action="store_true", required=True)
    args = parser.parse_args()
    # /proc/self/net follows the calling process's network namespace. A reused
    # /sys mount can keep displaying the host namespace after unshare.
    interfaces = {line.split(":", 1)[0].strip() for line in Path("/proc/self/net/dev").read_text().splitlines() if ":" in line}
    if interfaces != {"lo"}:
        raise SystemExit("Smoke requires its own loopback-only network namespace; use make smoke")
    artifact = args.artifact.resolve(strict=True)
    expected = None
    for line in (artifact.parent / "SHA256SUMS").read_text().splitlines():
        checksum, name = line.split("  ", 1)
        if name == artifact.name:
            expected = checksum
    actual = hashlib.sha256(artifact.read_bytes()).hexdigest()
    if expected != actual:
        raise SystemExit("Candidate archive checksum mismatch")
    diagnostics = ROOT / ".tools/smoke"
    diagnostics.mkdir(parents=True, exist_ok=True)
    process = None
    with tempfile.TemporaryDirectory(prefix="finalfm-smoke-") as temporary:
        temporary = Path(temporary)
        bundle = temporary / "bundle"
        bundle.mkdir()
        with tarfile.open(artifact, "r:gz") as tar:
            for member in tar.getmembers():
                path = Path(member.name)
                if path.is_absolute() or ".." in path.parts or not (member.isfile() or member.isdir()):
                    raise SystemExit("Candidate archive contains an unsafe entry")
            tar.extractall(bundle)
        for line in (bundle / "FILES.sha256").read_text().splitlines():
            checksum, name = line.split("  ", 1)
            path = bundle / name
            if not path.resolve().is_relative_to(bundle) or hashlib.sha256(path.read_bytes()).hexdigest() != checksum:
                raise SystemExit(f"Candidate content checksum mismatch: {name}")
        manifest = json.loads((bundle / "release.json").read_text())
        if manifest["target"] != "linux/amd64" or manifest["linkage"] != "static-cgo" or set(manifest["binaries"]) != {"finalfm", "finalfm-access"}:
            raise SystemExit("Unexpected candidate target")
        writer = manifest.get("recording_writer")
        if writer not in {"wav", "opus"}:
            raise SystemExit("Candidate must declare its recording writer policy")
        # One nonresolving connector is required by current catalog validation.
        (temporary / "feeds.json").write_text(json.dumps([{"name": "Fictional release fixture", "url": "https://fixture.invalid/rss", "labels": ["AI"]}]))
        (temporary / "seed.json").write_text(json.dumps({"articles": [{
            "id": "release-fixture", "url": "https://fixture.invalid/report", "publisher": "Fictional release fixture",
            "title": "Fictional release fixture tests a local preview", "excerpt": "This invented report exists only to verify release packaging. It is not real news or reviewed AI dialogue.",
            "published_at": datetime.now(timezone.utc).isoformat(), "labels": ["AI"],
        }]}))
        with socket.socket() as available:
            available.bind(("127.0.0.1", 0))
            port = available.getsockname()[1]
        base = f"http://127.0.0.1:{port}"
        env = {"PATH": "/usr/bin:/bin", "TZ": "UTC", "FINALFM_TEXT_PROVIDER": "preview", "FINALFM_SPEECH_PROVIDER": "none", "FINALFM_ALLOWED_ORIGINS": base}
        guarded_data = temporary / "must-not-open"
        guarded = subprocess.run([str(bundle / "finalfm"), "-production", "-access-mode=local", "-env=", f"-data={guarded_data}"], cwd=temporary, env=env, capture_output=True, timeout=10)
        assert guarded.returncode != 0 and not guarded_data.exists()
        operator_data = temporary / "operator-data"
        account = json.loads(subprocess.check_output([str(bundle / "finalfm-access"), "-data", str(operator_data), "-create-account", "release-fixture", "-role", "listener"], cwd=temporary, env=env, timeout=10))
        issued = json.loads(subprocess.check_output([str(bundle / "finalfm-access"), "-data", str(operator_data), "-issue-code", account["account_id"]], cwd=temporary, env=env, timeout=10))
        assert issued["account_id"] == account["account_id"] and issued["code"]
        revoked = json.loads(subprocess.check_output([str(bundle / "finalfm-access"), "-data", str(operator_data), "-revoke-account", account["account_id"]], cwd=temporary, env=env, timeout=10))
        assert revoked["status"] == "revoked"
        command = [str(bundle / "finalfm"), "-env=", "-refresh-interval=0", "-access-mode=local", f"-addr=127.0.0.1:{port}", f"-data={temporary / 'data'}", f"-feeds={temporary / 'feeds.json'}", f"-seed={temporary / 'seed.json'}", f"-web={bundle / 'web'}"]
        with (diagnostics / "server.log").open("wb") as log:
            try:
                process = subprocess.Popen(command, cwd=temporary, env=env, stdout=log, stderr=log)
                wait_ready(process, base)
                capabilities = json.loads(request(base, "/v1/capabilities")[2])
                assert capabilities["text"]["name"] == "preview" and capabilities["speech"]["name"] == "none"
                assert capabilities["ai_generated"] is False and capabilities["recorded_audio"] is False
                assert json.loads(request(base, "/v1/news/status")[2])["enabled"] is False
                html = request(base, "/")[2].decode()
                asset = re.search(r'<script[^>]+src="([^"]+)"', html)
                assert asset is not None and asset[1].startswith("/assets/")
                assert request(base, asset[1])[2]
                # Queue production reuses prepared scripts. Prepare only the
                # selected coverage through the explicit listening boundary.
                listening_path = "/v1/listeners/release-fixture/stations/ai-tech"
                selection = json.loads(request(base, listening_path + "/selection", body={})[2])
                selected = selection["selected"]
                assert selected and not selected["script_ready"] and not selected["audio_ready"]
                prepared = json.loads(request(base, listening_path + "/prepare", body={"expected_coverage_id": selected["coverage_id"], "selection": {}})[2])
                assert prepared["candidate"]["coverage_id"] == selected["coverage_id"] and prepared["candidate"]["script_ready"] and not prepared["candidate"]["audio_ready"]
                assert prepared["preparation_error"]["code"] == "speech_unavailable"
                request(base, "/v1/channels/ai-tech/show", 404)
                show = json.loads(request(base, "/v1/channels/ai-tech/produce", body={"count": 1})[2])
                assert len(show["items"]) == 1
                segment_id = show["items"][0]["segment_id"]
                assert segment_id == prepared["candidate"]["segment_id"] == prepared["segment"]["id"]
                assert show["items"][0]["coverage"]["publication_id"] == prepared["candidate"]["publication_id"]
                segment = json.loads(request(base, f"/v1/segments/{segment_id}")[2])
                assert segment["review"] == "source-excerpt-preview" and segment["turns"] and segment["sources"]
                assert segment == prepared["segment"] and segment["hosts"] == prepared["show"]["hosts"] == show["hosts"]
                assert len(segment["sources"]) == 1 and segment["sources"][0]["url"] == "https://fixture.invalid/report"
                assert json.loads(request(base, "/v1/channels/ai-tech/produce", body={"count": 1})[2]) == show
                assert json.loads(request(base, f"/v1/segments/{segment_id}/audio", 409)[2])["error"] == "audio_not_ready"
                request(base, f"/v1/segments/{segment_id}/audio", 409, method="HEAD")
                assert json.loads(request(base, f"/v1/segments/{segment_id}/audio", 503, body={})[2])["error"] == "speech_unavailable"
                assert json.loads(request(base, "/v1/segments/missing-fixture/audio", 404)[2])["error"] == "not_found"
                assert not [path for path in (temporary / "data" / "audio").rglob("*") if path.is_file()]
                shutdown = stop_candidate(process)
                tone_asset, tone = seed_opus_fixture(temporary / "data", segment, capabilities["speech"])
                with running_candidate(command, base, temporary, env, log):
                    check_seeded_opus(base, segment, tone_asset, tone)
                rehearsal = recovery_smoke(bundle, temporary, base, env, actual, log, writer)
                result = {"artifact": artifact.name, "sha256": actual, "revision": manifest["revision"], "source_tree_sha256": manifest["source_tree_sha256"], "recording_writer": writer, "mode": "fictional-preview-and-loopback-pcm", "network": "isolated-loopback-only", "shutdown_seconds": shutdown, "recovery": rehearsal, "checks": ["archive-and-content-checksums", "production-access-guard", "operator-create-code-revoke", "health", "bundled-frontend", "preview-capabilities", "disabled-worker", "read-only-finite-selection", "explicit-preview-preparation", "published-preview-segment", "immutable-preview-segment-cast-source", "cached-queue-reuse", "audio-not-ready", "speech-unavailable", "missing-publication", "clean-shutdown", "startup-seeded-opus-get-head-range-etag", "same-artifact-publication-recovery"]}
                (diagnostics / "result.json").write_text(json.dumps(result, sort_keys=True, indent=2) + "\n")
                print(json.dumps(result, sort_keys=True))
            finally:
                if process is not None and process.poll() is None:
                    stop_candidate(process)


if __name__ == "__main__":
    main()
