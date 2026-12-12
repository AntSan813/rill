#!/usr/bin/env python3
"""Install an official, checksum-verified Go toolchain inside this project."""
import hashlib
import json
from pathlib import Path
import platform
import tarfile
import urllib.request

root = Path(__file__).resolve().parents[1]
tools = root / ".tools"
target = tools / "go"
if (target / "bin/go").exists():
    print(f"Go already installed at {target}")
    raise SystemExit(0)
system = platform.system().lower()
arch = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
if system not in {"linux", "darwin"} or not arch:
    raise SystemExit("Install Go from https://go.dev/dl/ for this platform.")
with urllib.request.urlopen("https://go.dev/dl/?mode=json", timeout=30) as response:
    releases = json.load(response)
release = next(r for r in releases if r["stable"])
artifact = next(f for f in release["files"] if f["os"] == system and f["arch"] == arch and f["kind"] == "archive")
tools.mkdir(parents=True, exist_ok=True)
archive = tools / artifact["filename"]
digest = hashlib.sha256()
with urllib.request.urlopen("https://go.dev/dl/" + artifact["filename"], timeout=60) as response, archive.open("wb") as output:
    while chunk := response.read(1024 * 1024):
        digest.update(chunk)
        output.write(chunk)
if digest.hexdigest() != artifact["sha256"]:
    archive.unlink()
    raise SystemExit("Go archive checksum mismatch; nothing extracted.")
with tarfile.open(archive) as tar:
    for member in tar.getmembers():
        path = Path(member.name)
        if path.is_absolute() or ".." in path.parts or member.issym() or member.islnk() or path.parts[0] != "go":
            raise SystemExit("Unexpected Go archive member; nothing extracted.")
    tar.extractall(tools)
archive.unlink()
print(f"Installed {release['version']} at {target}")
print(f"Verified SHA-256: {artifact['sha256']}")
