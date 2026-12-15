#!/usr/bin/env python3
"""Build the Linux/amd64 candidate and optionally compare two complete builds."""

import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
import tarfile
import tempfile
import zlib

ROOT = Path(__file__).resolve().parents[1]
BINARIES = ("finalfm", "finalfm-access")
BINARY_PACKAGES = {"finalfm": "./cmd/rill", "finalfm-access": "./cmd/rill-access"}


def output(command, **kwargs):
    return subprocess.check_output(command, cwd=ROOT, text=True, **kwargs).strip()


def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest() if hasattr(hashlib, "file_digest") else _stream_digest(stream)


def _stream_digest(stream):
    value = hashlib.sha256()
    for chunk in iter(lambda: stream.read(1024 * 1024), b""):
        value.update(chunk)
    return value.hexdigest()


def source_names():
    names = subprocess.check_output(
        ["git", "ls-files", "--cached", "--others", "--exclude-standard", "-z"], cwd=ROOT,
    ).decode().split("\0")
    return sorted(set(names) - {""})


def source_identity():
    # Include local changes and new, nonignored files; .env/data/tool caches never enter.
    value = hashlib.sha256()
    for name in source_names():
        path = ROOT / name
        if not path.is_file():
            value.update((name + "\0deleted\0").encode())
            continue
        if path.is_symlink():
            raise SystemExit(f"Release input must not be a symlink: {name}")
        value.update((name + "\0" + str(path.stat().st_mode & 0o111) + "\0" + digest(path) + "\0").encode())
    return {
        "revision": output(["git", "rev-parse", "HEAD"]),
        "git_tree_sha": output(["git", "rev-parse", "HEAD^{tree}"]),
        "source_tree_sha256": value.hexdigest(),
        "dirty": bool(output(["git", "status", "--porcelain"])),
        "source_date_epoch": int(output(["git", "show", "-s", "--format=%ct", "HEAD"])),
    }


def opus_toolchain(env=None):
    try:
        version = output(["pkg-config", "--modversion", "opus"], env=env)
        directory = output(["pkg-config", "--variable=libdir", "opus"], env=env)
    except (OSError, subprocess.CalledProcessError) as error:
        raise SystemExit("Static libopus is required; install pkg-config and libopus-dev") from error
    archive = Path(directory) / "libopus.a"
    if not version or not directory or not archive.is_file():
        raise SystemExit("Static libopus.a is missing; install libopus-dev before building")
    return {"libopus": version, "libopus_static_sha256": digest(archive)}


def recording_writer():
    source = (ROOT / "internal/audio/audio.go").read_text()
    policy = re.search(r"^const WriteOpusRecordings(?: bool)? = (true|false)\s*$", source, re.MULTILINE)
    if policy is None:
        raise SystemExit("Recording writer policy must be an explicit WriteOpusRecordings constant")
    return "opus" if policy[1] == "true" else "wav"


def copy_licenses(stage):
    project_license = ROOT / "LICENSE"
    font_license = ROOT / "frontend/src/fonts/OFL.txt"
    for source in (project_license, font_license):
        if not source.is_file() or source.is_symlink():
            raise SystemExit(f"Required license file is missing: {source.relative_to(ROOT)}")
    shutil.copyfile(project_license, stage / "LICENSE")
    licenses_dir = stage / "licenses"
    licenses_dir.mkdir(exist_ok=True)
    shutil.copyfile(font_license, licenses_dir / "OFL.txt")


def build(stage, identity, pins, env):
    opus = opus_toolchain(env)
    writer = recording_writer()
    known_sources = set(source_names())
    for asset in (ROOT / "frontend/public").rglob("*"):
        if asset.is_symlink() or (asset.is_file() and asset.relative_to(ROOT).as_posix() not in known_sources):
            raise SystemExit(f"Ignored or linked public asset cannot enter the release: {asset.relative_to(ROOT)}")
    subprocess.run(["npm", "run", "typecheck"], cwd=ROOT, env=env, check=True)
    # Reuse the application Vite config while explicitly disabling all dotenv
    # and VITE_* inputs and fixing same-origin API routing for the release.
    subprocess.run(["node", "scripts/release-vite.mjs"], cwd=ROOT, env=env, check=True)
    for name in BINARIES:
        subprocess.run([
            str(ROOT / "scripts/go.sh"), "build", "-trimpath", "-buildvcs=false",
            "-tags=netgo,osusergo,sqlite_omit_load_extension", "-ldflags=-s -w -buildid= -linkmode external -extldflags '-static -Wl,--build-id=none'",
            "-o", str(stage / name), BINARY_PACKAGES[name],
        ], cwd=ROOT, env=env, check=True)
        # A static ELF has neither an interpreter nor dynamically needed libraries.
        headers = output(["readelf", "-l", "-d", str(stage / name)])
        if "INTERP" in headers or "(NEEDED)" in headers:
            raise SystemExit(f"Release binary unexpectedly requires a dynamic runtime: {name}")
    shutil.copytree(ROOT / "frontend/dist", stage / "web")
    copy_licenses(stage)
    compiler = env["CC"]
    libc = Path(output([compiler, "-print-file-name=libc.a"]))
    libgcc = Path(output([compiler, "-print-libgcc-file-name"]))
    manifest = {
        "format": 1, **identity, "target": f"{pins['TARGET_OS']}/{pins['TARGET_ARCH']}",
        "linkage": "static-cgo", "build_tags": ["netgo", "osusergo", "sqlite_omit_load_extension"],
        "recording_writer": writer,
        "binaries": {name: digest(stage / name) for name in BINARIES},
        "frontend_environment": {"dotenv": False, "VITE_API_URL": "", "mode": "production"},
        "toolchain": {
            "go": output([str(ROOT / "scripts/go.sh"), "version"]),
            "node": output(["node", "--version"]), "npm": output(["npm", "--version"]),
            "c_compiler": output([compiler, "--version"]).splitlines()[0],
            "c_target": output([compiler, "-dumpmachine"]),
            "linker": output(["ld", "--version"]).splitlines()[0],
            "libc_static_sha256": digest(libc), "libgcc_sha256": digest(libgcc),
            **opus,
            "python": platform.python_version(), "zlib": zlib.ZLIB_RUNTIME_VERSION,
        },
        "inputs": {name: digest(ROOT / name) for name in ("go.mod", "go.sum", "package-lock.json")},
    }
    (stage / "release.json").write_text(json.dumps(manifest, sort_keys=True, indent=2) + "\n")
    files = sorted(path for path in stage.rglob("*") if path.is_file())
    (stage / "FILES.sha256").write_text("".join(f"{digest(path)}  {path.relative_to(stage).as_posix()}\n" for path in files))


def archive(stage, path, epoch):
    with path.open("wb") as stream, gzip.GzipFile(filename="", fileobj=stream, mode="wb", mtime=epoch) as compressed:
        with tarfile.open(fileobj=compressed, mode="w", format=tarfile.GNU_FORMAT) as tar:
            for source in sorted(stage.rglob("*")):
                if source.is_symlink() or not (source.is_file() or source.is_dir()):
                    raise SystemExit(f"Unexpected release asset: {source}")
                info = tar.gettarinfo(str(source), source.relative_to(stage).as_posix())
                info.uid = info.gid = 0
                info.uname = info.gname = ""
                info.mtime = epoch
                info.mode = 0o755 if source.is_dir() or source.relative_to(stage).as_posix() in BINARIES else 0o644
                if source.is_file():
                    with source.open("rb") as content:
                        tar.addfile(info, content)
                else:
                    tar.addfile(info)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--verify-reproducible", action="store_true", help="Build twice in separate staging paths and require identical archives")
    parser.add_argument("--require-clean", action="store_true", help="Refuse an uncommitted source tree")
    args = parser.parse_args()
    pins = dict(line.split("=", 1) for line in (ROOT / "deployment/build.env").read_text().splitlines() if line and not line.startswith("#"))
    if platform.system() != "Linux" or platform.machine() not in {"x86_64", "amd64"}:
        raise SystemExit("Build this candidate on Linux/amd64 with native CGO support")
    opus_toolchain()
    if output([str(ROOT / "scripts/go.sh"), "env", "GOVERSION"]) != "go" + pins["GO_VERSION"] or output(["node", "--version"]) != "v" + pins["NODE_VERSION"]:
        raise SystemExit("Install the exact Go and Node versions in deployment/build.env")
    identity = source_identity()
    if args.require_clean and identity["dirty"]:
        raise SystemExit("Candidate promotion requires a clean committed source tree")
    env = {key: os.environ[key] for key in ("PATH", "TMPDIR", "GOCACHE", "GOMODCACHE") if key in os.environ}
    env.update({"GOOS": pins["TARGET_OS"], "GOARCH": pins["TARGET_ARCH"], "GOAMD64": "v1", "CGO_ENABLED": "1", "GOFLAGS": "", "CGO_CFLAGS": "-O2 -g0", "CGO_CPPFLAGS": "", "CGO_CXXFLAGS": "", "CGO_LDFLAGS": "", "CC": os.environ.get("CC", "gcc"), "SOURCE_DATE_EPOCH": str(identity["source_date_epoch"]), "TZ": "UTC", "LC_ALL": "C"})
    out = ROOT / ".tools/release"
    out.mkdir(parents=True, exist_ok=True)
    name = f"finalfm-{identity['revision'][:12]}-{identity['source_tree_sha256'][:12]}-linux-amd64.tar.gz"
    with tempfile.TemporaryDirectory(prefix="build-", dir=out) as temporary:
        temporary = Path(temporary)
        first = temporary / "first"
        first.mkdir()
        build(first, identity, pins, env)
        candidate = temporary / name
        archive(first, candidate, identity["source_date_epoch"])
        if args.verify_reproducible:
            second = temporary / "second"
            second.mkdir()
            build(second, identity, pins, env)
            repeated = temporary / "repeated.tar.gz"
            archive(second, repeated, identity["source_date_epoch"])
            if digest(candidate) != digest(repeated):
                raise SystemExit("Repeated build differs; no candidate promoted")
            print("Two complete builds produced identical archive bytes.", flush=True)
        if source_identity() != identity:
            raise SystemExit("Source changed during the build; rebuild the candidate")
        destination = out / name
        shutil.copyfile(candidate, destination)
        (out / "SHA256SUMS").write_text(f"{digest(destination)}  {name}\n")
        (out / "release.json").write_bytes((first / "release.json").read_bytes())
        (out / "artifact.path").write_text(str(destination.relative_to(ROOT)) + "\n")
    print(f"Candidate: {destination.relative_to(ROOT)}", flush=True)


if __name__ == "__main__":
    main()
