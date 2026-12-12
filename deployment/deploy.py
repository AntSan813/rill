#!/usr/bin/env python3
"""Prepare a named host, install its tools or upload a tested release."""

import argparse
import json
import os
from pathlib import Path
import re
import shlex
import subprocess
import sys
import tarfile
import tempfile

import recovery
import secret_files
import host_tools

ROOT = Path(__file__).resolve().parents[1]
REPOSITORY = os.environ.get("RILL_DEPLOY_REPOSITORY", "owner/rill")
SECRETS = "deployment/runtime.sops.env"
HOSTS_PATH = ROOT / "deployment/hosts.json"
HOST_TOOLS = host_tools.HOST_TOOLS
# Bound release metadata reads before parsing an uploaded archive.
RELEASE_MANIFEST_MAX_BYTES = 65536
# A chart marker must never keep a completed promotion waiting indefinitely.
DEPLOY_ANNOTATION_TIMEOUT_SECONDS = 30


def sops_environment(environment=None):
    result = dict(os.environ if environment is None else environment)
    result.setdefault("SOPS_AGE_KEY_FILE", str(Path.home() / ".config/finalfm-deploy/age.key"))
    return result


def encrypted_secrets(root=ROOT):
    path = root / SECRETS
    if not path.is_file() or path.is_symlink():
        raise secret_files.SecretError(f"Create and commit {SECRETS} before deploying")
    if command("git", "status", "--porcelain", "--untracked-files=all", "--", SECRETS, cwd=root):
        raise secret_files.SecretError(f"Commit {SECRETS} before deploying")
    blob = command("git", "rev-parse", "HEAD:" + SECRETS, cwd=root)
    if not re.fullmatch(r"[a-f0-9]{40}|[a-f0-9]{64}", blob):
        raise secret_files.SecretError("Invalid committed encrypted secrets identity")
    # Check the working bytes too; assume-unchanged must not hide a local edit.
    if command("git", "hash-object", "--", SECRETS, cwd=root) != blob:
        raise secret_files.SecretError(f"Commit {SECRETS} before deploying")
    result = subprocess.run(["sops", "--decrypt", "--config", "/dev/null", "--input-type", "dotenv", "--output-type", "dotenv", str(path)],
                            capture_output=True, text=True, env=sops_environment(), timeout=30)
    if result.returncode:
        raise secret_files.SecretError("SOPS decryption failed; check SOPS_AGE_KEY_FILE")
    return secret_files.dotenv(result.stdout), blob


def command(*args, **kwargs):
    return subprocess.check_output(args, text=True, **kwargs).strip()


def github(path):
    return json.loads(command("gh", "api", "repos/" + REPOSITORY + path))


def download_candidate(revision, directory):
    prs = github("/commits/" + revision + "/pulls?per_page=100")
    merged = [pr for pr in prs if pr.get("merged_at") and pr.get("merge_commit_sha") == revision
              and pr.get("base", {}).get("ref") == "main"]
    if len(merged) != 1:
        raise RuntimeError("Main must come from one merged PR")
    head = merged[0]["head"]["sha"]
    runs = github("/actions/workflows/verify.yml/runs?event=workflow_dispatch&head_sha=" + head + "&per_page=100")
    matching = [run for run in runs["workflow_runs"] if run["head_sha"] == head]
    latest = max(matching, key=lambda run: run["id"]) if matching else None
    if not latest or latest["status"] != "completed" or latest["conclusion"] != "success":
        raise RuntimeError("The PR head needs a successful pre-merge run")
    subprocess.run(["gh", "run", "download", str(latest["id"]), "--repo", REPOSITORY,
                    "--name", "finalfm-linux-amd64-" + head, "--dir", str(directory)], check=True)
    archives = list(directory.rglob("*.tar.gz"))
    if len(archives) != 1:
        raise RuntimeError("Expected one release archive")
    return archives[0]


def check_archive(path, tree):
    with tarfile.open(path) as archive:
        entry = archive.getmember("release.json")
        if not entry.isfile() or entry.size > RELEASE_MANIFEST_MAX_BYTES:
            raise RuntimeError("Invalid release manifest")
        manifest = json.load(archive.extractfile(entry))
    if manifest.get("dirty") is not False or manifest.get("git_tree_sha") != tree:
        raise RuntimeError("Archive must contain the exact committed source tree")
    return recovery.sha256(path)


def selected_target(host=None, environment=None, path=None):
    environment = os.environ if environment is None else environment
    try:
        configuration = json.loads((path or HOSTS_PATH).read_text())
        name = host if host is not None else environment.get("RILL_DEPLOY_HOST", configuration["default"])
        target = configuration["hosts"].get(name)
    except (OSError, ValueError, KeyError, TypeError, AttributeError):
        raise RuntimeError("Invalid deployment hosts configuration") from None
    if not isinstance(name, str) or not re.fullmatch(r"[a-z][a-z0-9-]*", name):
        raise RuntimeError("Invalid deployment host name")
    if target is None:
        raise RuntimeError("Unknown deployment host: " + name)
    if not isinstance(target, dict) or set(target) != {"address", "user", "key", "ingress"} or not all(
            isinstance(value, str) for value in target.values()):
        raise RuntimeError("Invalid deployment target: " + name)
    target = {**target, "name": name, "address": environment.get("RILL_DEPLOY_ADDRESS", target["address"]),
              "user": environment.get("RILL_DEPLOY_USER", target["user"])}
    if (not valid_address(target["address"]) or not re.fullmatch(r"[a-z][a-z0-9-]*", target["user"]) or
            not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", target["key"]) or
            target["key"] in {".", ".."}):
        raise RuntimeError("Invalid deployment target: " + name)
    if target["ingress"] != "cloudflare-tunnel":
        raise RuntimeError("Unsupported deployment ingress; only cloudflare-tunnel is supported")
    return target


def valid_address(value):
    # DNS names and IPv4 literals are safe both as SSH destinations and SCP hosts.
    return isinstance(value, str) and len(value) <= 253 and re.fullmatch(
        r"[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?", value) is not None


def ssh_connection(key, hosts, user, address=None):
    address = selected_target()["address"] if address is None else address
    if (not re.fullmatch(r"[a-z][a-z0-9-]*", user) or not valid_address(address) or
            not key.is_file() or not hosts.is_file()):
        raise RuntimeError("Configure the deployment identity and pinned host key")
    options = ["-F", "/dev/null", "-i", str(key), "-o", "IdentitiesOnly=yes",
               "-o", "IdentityAgent=none", "-o", "ForwardAgent=no", "-o", "BatchMode=yes",
               "-o", "StrictHostKeyChecking=yes", "-o", "UserKnownHostsFile=" + str(hosts),
               "-o", "GlobalKnownHostsFile=/dev/null", "-o", "ConnectTimeout=15",
               "-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"]
    return options, user + "@" + address


def configured_identity(temporary, environment=None, host=None):
    environment = os.environ if environment is None else environment
    target = selected_target(host, environment)
    local_keys = Path.home() / ".config/finalfm-deploy/ssh"
    key = Path(environment.get("RILL_DEPLOY_KEY_PATH", str(local_keys / target["key"])))
    hosts = Path(environment.get("RILL_DEPLOY_KNOWN_HOSTS_PATH", str(local_keys / "known_hosts")))
    for name, variable in (("identity", "RILL_DEPLOY_KEY"), ("known_hosts", "RILL_DEPLOY_KNOWN_HOSTS")):
        if variable in environment:
            value = temporary / name
            value.write_text(environment[variable].rstrip() + "\n")
            value.chmod(0o600)
            if name == "identity":
                key = value
            else:
                hosts = value
    return key, hosts, target["user"], target["address"]


def verify_remote_tools(key, hosts, user, address=None):
    options, target = ssh_connection(key, hosts, user, address)
    expected = expected_tool_hashes()
    paths = list(expected)
    result = subprocess.run(["ssh", *options, "-T", "--", target, "sudo -n sha256sum " + " ".join(paths)],
                            capture_output=True, text=True, timeout=30)
    actual = {}
    for line in result.stdout.splitlines():
        match = re.fullmatch(r"([a-f0-9]{64})  (/srv/finalfm/ops/[a-z0-9_-]+\.py)", line)
        if not match or match[2] in actual:
            raise secret_files.SecretError("Invalid installed deployment tool checksums")
        actual[match[2]] = match[1]
    if result.returncode or actual != expected:
        raise secret_files.SecretError("Installed deployment tools differ; run deploy.py --host NAME --install-host-tools")


def expected_tool_hashes(source=None):
    sources = host_tools.read_sources(source or ROOT / "deployment")
    return {"/srv/finalfm/ops/" + name: digest for name, digest in host_tools.source_hashes(sources).items()}


def remote_preflight(key, hosts, user, address=None):
    options, target = ssh_connection(key, hosts, user, address)
    result = subprocess.run(["ssh", *options, "-T", "--", target,
                             "sudo -n /srv/finalfm/ops/promote.py --secrets-preflight"],
                            capture_output=True, text=True, timeout=30)
    if result.returncode:
        raise secret_files.SecretError("Cannot read the installed provider registry; install the reviewed deployment tools first")
    try:
        registry = json.loads(result.stdout)
    except ValueError:
        raise secret_files.SecretError("Invalid installed provider registry") from None
    if not isinstance(registry, dict) or set(registry) != {"provider_names", "selected_providers"} or not all(
            isinstance(items, list) and all(isinstance(item, str) for item in items) for items in registry.values()):
        raise secret_files.SecretError("Invalid installed provider registry")
    for identifier in registry["selected_providers"]:
        secret_files.provider_variable(identifier)
    return registry


def remote_provider_names(key, hosts, user, address=None):
    return remote_preflight(key, hosts, user, address)["provider_names"]


def post_deploy_annotation(archive, key, hosts, user, address=None):
    """Best-effort marker through the protected operator socket, including old servers."""
    try:
        import rill_operator

        with tarfile.open(archive) as package:
            entry = package.getmember("release.json")
            if not entry.isfile() or entry.size > RELEASE_MANIFEST_MAX_BYTES:
                raise ValueError("Invalid release manifest")
            revision = json.load(package.extractfile(entry))["revision"]
        if not isinstance(revision, str) or not re.fullmatch(r"[a-f0-9]{40}|[a-f0-9]{64}", revision):
            raise ValueError("Invalid release revision")
        payload = json.dumps({"kind": "deploy", "label": "Release " + revision[:12], "ref": Path(archive).name})
        arguments = rill_operator.request_command("POST", "/v1/admin/insights/annotations", key, hosts, user, address)
        response = subprocess.run(arguments, input=payload, capture_output=True, text=True,
                                  timeout=DEPLOY_ANNOTATION_TIMEOUT_SECONDS)
        if response.returncode:
            # Do not echo transport bodies; an older server returns 404 here.
            raise RuntimeError("Annotation request failed")
        return True
    except Exception:
        print("Warning: release promoted, but the deploy annotation could not be saved.", file=sys.stderr)
        return False


def upload(archive, digest, key, hosts, user, values, blob, address=None, first_install=False,
           provider_preflight=None, move_run=None, serial_upgrade=False):
    if move_run is not None and (archive is not None or digest is not None or first_install or
                                 not isinstance(move_run, str) or not re.fullmatch(r"[a-f0-9]{32}", move_run)):
        raise secret_files.SecretError("Restore secrets require a valid move run without a release upload or first install")
    if first_install and (archive is None or not re.fullmatch(r"[a-f0-9]{64}", digest or "")):
        raise secret_files.SecretError("First install requires a release archive and SHA-256")
    if first_install:
        if (not isinstance(provider_preflight, dict) or set(provider_preflight) != {"provider_names", "selected_providers"} or
                not all(isinstance(items, list) and all(isinstance(item, str) for item in items)
                        for items in provider_preflight.values())):
            raise secret_files.SecretError("First install requires the source provider registry")
        secret_files.validate(values, provider_preflight["provider_names"],
                              selected_providers=provider_preflight["selected_providers"])
    elif provider_preflight is not None:
        raise secret_files.SecretError("Source provider registry requires first-install mode")
    options, target = ssh_connection(key, hosts, user, address)
    incoming = command("ssh", *options, "-T", "--", target, "mktemp -d /tmp/rill-deploy.XXXXXX", timeout=30)
    if not re.fullmatch(r"/tmp/rill-deploy\.[A-Za-z0-9]{6}", incoming):
        raise RuntimeError("Invalid upload directory")
    try:
        if archive is not None:
            subprocess.run(["scp", *options, "--", str(archive), target + ":" + incoming + "/release.tar.gz"],
                           check=True, capture_output=True, timeout=120)
        envelope = {"files": secret_files.render(values), "secrets_blob_id": blob}
        if first_install:
            envelope["provider_preflight"] = provider_preflight
        payload = json.dumps(envelope)
        arguments = ("--secrets-only " if archive is None else incoming + "/release.tar.gz " + digest + " ")
        tool = "/srv/finalfm/ops/promote.py"
        if serial_upgrade:
            arguments = "--serial-upgrade " + arguments
        if first_install:
            arguments = "--first-install " + arguments
        elif move_run is not None:
            # A stopped rollback/rehearsal target needs a fresh SOPS selection
            # before restore, without the ordinary live promotion/start path.
            tool = "/srv/finalfm/ops/move_host_remote.py"
            arguments = "--select-secrets " + move_run + " "
        # Upload, promotion and cleanup share a session; EXIT also covers a
        # failed upload/promoter. A second session below checks cleanup again.
        remote = ("trap 'rm -rf -- " + incoming + " || exit 74' EXIT; trap 'exit 1' HUP INT TERM; "
                  "umask 077; cat > " + incoming + "/secrets.json && "
                  "sudo -n " + tool + " " + arguments + incoming + "/secrets.json")
        result = subprocess.run(["ssh", *options, "-T", "--", target,
                                 remote], input=payload, capture_output=True, text=True, timeout=1200)
        if result.returncode == 74:
            raise secret_files.SecretError("Upload cleanup failed; inspect leftover path: " + incoming)
        try:
            receipt = json.loads(result.stdout)
        except ValueError:
            raise secret_files.SecretError("Invalid deployment receipt") from None
        successful = ({"first_installed"} if first_install else {"restore_secrets_selected"} if move_run is not None
                      else {"deployed", "already_deployed"})
        if not isinstance(receipt, dict) or receipt.get("status") not in {
                *successful, "deployment_failed", "first_install_failed", "failed_before_promotion",
                "refused_before_downtime", "failed_previous_release_retained", "failed_traffic_closed_data_preserved",
                "failed_switch_recovery_required",
                }:
            raise secret_files.SecretError("Invalid deployment receipt")
        if result.returncode:
            reason = receipt.get("reason", "")
            if not isinstance(reason, str) or len(reason) > 1024 or any(not char.isprintable() for char in reason):
                raise secret_files.SecretError("Invalid deployment failure reason")
            # Keep structured diagnosis useful even if a host tool echoes an uploaded value.
            for value in sorted(set(values.values()), key=len, reverse=True):
                if value:
                    reason = reason.replace(value, "[redacted]")
            raise secret_files.SecretError("Deployment failed: " + receipt["status"] + (": " + reason if reason else ""))
        # Only authored metadata and names cross this logging boundary.
        changes = receipt.get("secrets_changes", {})
        for kind in ("added", "removed", "changed"):
            names = changes.get(kind, [])
            if not isinstance(names, list) or not all(isinstance(name, str) and
                    re.fullmatch(r"[A-Z][A-Z0-9_]*", name) for name in names):
                raise secret_files.SecretError("Invalid secrets change report")
            print("Secrets " + kind + ": " + (", ".join(names) or "none"))
        print("Deployment: " + receipt["status"])
        if archive is not None and receipt["status"] in successful:
            post_deploy_annotation(archive, key, hosts, user, address)
        return receipt
    finally:
        try:
            cleanup = subprocess.run(["ssh", *options, "-T", "--", target, "rm -rf -- " + incoming],
                                     capture_output=True, timeout=30)
            if cleanup.returncode:
                raise OSError("cleanup failed")
        except (OSError, subprocess.SubprocessError):
            raise secret_files.SecretError("Upload cleanup failed; inspect leftover path: " + incoming) from None


def host_tools_archive(path, source=None):
    source = source or ROOT / "deployment"
    # Validate every source before writing any archive member. Only this shared
    # allowlist is staged; secrets and bootstrap configuration cannot slip in.
    host_tools.read_sources(source)
    with tarfile.open(path, "w:gz") as archive:
        for name in host_tools.TOOL_FILES:
            archive.add(source / name, arcname=name, recursive=False)


def validate_tool_receipt(receipt, expected, check):
    names = {Path(path).name for path in expected}
    if (not isinstance(receipt, dict) or set(receipt) != {"status", "changed", "files"} or
            receipt.get("status") not in {"checked" if check else "installed", "mismatch"} or
            not isinstance(receipt.get("files"), dict) or set(receipt["files"]) != names or
            not isinstance(receipt.get("changed"), list) or
            not all(isinstance(name, str) and name in names for name in receipt["changed"]) or
            len(receipt["changed"]) != len(set(receipt["changed"]))):
        raise secret_files.SecretError("Invalid host-tool installation receipt")
    matches = True
    for path, local in expected.items():
        name = Path(path).name
        actual = receipt["files"][name]
        if (not isinstance(actual, dict) or set(actual) != {"local_sha256", "installed_sha256", "metadata_matches"} or
                actual.get("local_sha256") != local or type(actual.get("metadata_matches")) is not bool or
                (actual.get("installed_sha256") is not None and not re.fullmatch(r"[a-f0-9]{64}",
                                                                             str(actual["installed_sha256"])))):
            raise secret_files.SecretError("Invalid host-tool installation checksums")
        installed = actual["installed_sha256"]
        print(name + " local SHA-256 " + local + " installed SHA-256 " + (installed or "missing"))
        if installed != local or not actual["metadata_matches"]:
            matches = False
    if not matches or receipt["status"] == "mismatch":
        raise secret_files.SecretError("Installed deployment tools differ from the reviewed host-tool set")


def install_host_tools(key, hosts, user, address, check=False):
    options, target = ssh_connection(key, hosts, user, address)
    expected = expected_tool_hashes()
    with tempfile.TemporaryDirectory(prefix="rill-host-tools-") as temporary:
        archive = Path(temporary) / "host-tools.tar.gz"
        host_tools_archive(archive)
        incoming = command("ssh", *options, "-T", "--", target,
                           'umask 077; mktemp -d "$HOME/rill-host-tools.XXXXXX"', timeout=30)
        if (not re.fullmatch(r"(?:/[A-Za-z0-9_.-]+)+/rill-host-tools\.[A-Za-z0-9]{6}", incoming) or
                ".." in Path(incoming).parts):
            raise RuntimeError("Invalid host-tool staging directory")
        try:
            subprocess.run(["scp", *options, "--", str(archive), target + ":" + incoming + "/host-tools.tar.gz"],
                           check=True, capture_output=True, timeout=120)
            arguments = ["sudo", "-n", "python3", "-B", incoming + "/host_tools.py", "--source-dir", incoming]
            if check:
                arguments.append("--check")
            remote = ("trap 'rm -rf -- " + incoming + " || exit 74' EXIT; trap 'exit 1' HUP INT TERM; "
                      "tar -xzf " + incoming + "/host-tools.tar.gz -C " + incoming + " && " + shlex.join(arguments))
            result = subprocess.run(["ssh", *options, "-T", "--", target, remote],
                                    capture_output=True, text=True, timeout=120)
            if result.returncode == 74:
                raise RuntimeError("Host-tool cleanup failed; inspect leftover path: " + incoming)
            try:
                receipt = json.loads(result.stdout)
            except ValueError:
                raise secret_files.SecretError("Invalid host-tool installation receipt") from None
            validate_tool_receipt(receipt, expected, check)
            if result.returncode:
                raise secret_files.SecretError("Host-tool installation failed")
            return 0
        finally:
            try:
                cleanup = subprocess.run(["ssh", *options, "-T", "--", target, "rm -rf -- " + incoming],
                                         capture_output=True, timeout=30)
                if cleanup.returncode:
                    raise OSError("cleanup failed")
            except (OSError, subprocess.SubprocessError):
                raise RuntimeError("Host-tool cleanup failed; inspect leftover path: " + incoming) from None


def bootstrap_archive(path, source=ROOT / "deployment"):
    import bootstrap_host

    # The bootstrap owns this allowlist; no secrets, release, local data or test
    # fixture is included just because it appears in the deployment directory.
    with tarfile.open(path, "w:gz") as archive:
        for name in bootstrap_host.SOURCE_FILES:
            relative = Path(name)
            entry = source / relative
            if relative.is_absolute() or ".." in relative.parts or not entry.is_file() or entry.is_symlink():
                raise RuntimeError("Missing or unsafe bootstrap source: " + name)
            archive.add(entry, arcname=name, recursive=False)


def bootstrap(key, hosts, user, address, description, check=False):
    options, target = ssh_connection(key, hosts, user, address)
    with tempfile.TemporaryDirectory(prefix="rill-bootstrap-") as temporary:
        archive = Path(temporary) / "bootstrap.tar.gz"
        bootstrap_archive(archive)
        incoming = command("ssh", *options, "-T", "--", target,
                           'umask 077; mktemp -d "$HOME/rill-bootstrap.XXXXXX"', timeout=30)
        if (not re.fullmatch(r"(?:/[A-Za-z0-9_.-]+)+/rill-bootstrap\.[A-Za-z0-9]{6}", incoming) or
                ".." in Path(incoming).parts):
            raise RuntimeError("Invalid bootstrap staging directory")
        try:
            subprocess.run(["scp", *options, "--", str(archive), target + ":" + incoming + "/bootstrap.tar.gz"],
                           check=True, capture_output=True, timeout=120)
            # -B: root must not leave bytecode the deploy user cannot clean up.
            public_origin = os.environ.get("FINALFM_PUBLIC_ORIGIN", "https://rill.example")
            arguments = ["sudo", "-n", "python3", "-B", incoming + "/bootstrap_host.py", "--name", description["name"],
                         "--ingress", description["ingress"], "--public-origin", public_origin, "--deploy-user", user,
                         "--source-dir", incoming]
            if check:
                arguments.append("--check")
            remote = ("trap 'rm -rf -- " + incoming + " || exit 74' EXIT; trap 'exit 1' HUP INT TERM; "
                      "tar -xzf " + incoming + "/bootstrap.tar.gz -C " + incoming + " && " + shlex.join(arguments))
            result = subprocess.run(["ssh", *options, "-T", "--", target, remote],
                                    capture_output=True, text=True, timeout=1800)
            print(result.stdout, end="")
            print(result.stderr, end="", file=sys.stderr)
            return result.returncode
        finally:
            try:
                cleanup = subprocess.run(["ssh", *options, "-T", "--", target, "rm -rf -- " + incoming],
                                         capture_output=True, timeout=30)
                if cleanup.returncode:
                    raise OSError("cleanup failed")
            except (OSError, subprocess.SubprocessError):
                raise RuntimeError("Bootstrap cleanup failed; inspect leftover path: " + incoming) from None


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("archive", nargs="?", type=Path)
    parser.add_argument("--host", help="Named deployment target from deployment/hosts.json (or RILL_DEPLOY_HOST)")
    parser.add_argument("--bootstrap-host", action="store_true", help="Prepare host prerequisites without data, secrets or a release")
    parser.add_argument("--install-host-tools", action="store_true", help="Atomically install the reviewed tools on an existing host")
    parser.add_argument("--check", action="store_true", help="Check host tools or print the bootstrap plan without applying changes")
    parser.add_argument("--github-revision", help="Download the successful pre-merge build for this main commit")
    parser.add_argument("--secrets-only", action="store_true", help="Install committed secrets with the current live release")
    parser.add_argument("--serial-upgrade", action="store_true", help="One-time pre-lease upgrade; stops the old app before starting the lease-enabled release")
    args = parser.parse_args(argv)
    if sum(map(bool, (args.archive, args.github_revision, args.secrets_only, args.bootstrap_host, args.install_host_tools))) != 1:
        parser.error("Select an archive, a GitHub revision, --secrets-only, --bootstrap-host, or --install-host-tools")
    if args.check and not (args.bootstrap_host or args.install_host_tools):
        parser.error("--check requires --bootstrap-host or --install-host-tools")
    if args.github_revision and not re.fullmatch(r"[a-f0-9]{40}", args.github_revision):
        parser.error("Use an exact main commit")
    if args.serial_upgrade and (args.bootstrap_host or args.install_host_tools or args.secrets_only):
        parser.error("--serial-upgrade requires a lease-enabled application archive")
    target = selected_target(args.host)
    print("Deploy target: " + target["name"] + " (" + target["address"] + ")", flush=True)
    if args.install_host_tools:
        with tempfile.TemporaryDirectory(prefix="rill-deploy-") as temporary:
            key, hosts, user, address = configured_identity(Path(temporary), host=target["name"])
            return install_host_tools(key, hosts, user, address, args.check)
    if args.bootstrap_host:
        with tempfile.TemporaryDirectory(prefix="rill-deploy-") as temporary:
            key, hosts, user, address = configured_identity(Path(temporary), host=target["name"])
            return bootstrap(key, hosts, user, address, target, args.check)
    values, blob = encrypted_secrets(ROOT)
    secret_files.validate(values, provider_names=[name for name in values if name.startswith("FINALFM_PROVIDER_KEY_")])
    with tempfile.TemporaryDirectory(prefix="rill-deploy-") as temporary:
        temporary = Path(temporary)
        archive = None
        digest = None
        if not args.secrets_only:
            tree = command("git", "rev-parse", "HEAD^{tree}", cwd=ROOT)
            archive = args.archive.resolve() if args.archive else download_candidate(args.github_revision, temporary / "candidate")
            digest = check_archive(archive, tree)
        if args.github_revision and command("git", "rev-parse", "HEAD", cwd=ROOT) != args.github_revision:
            raise RuntimeError("Check out the requested main commit")
        key, hosts, user, address = configured_identity(temporary, host=target["name"])
        verify_remote_tools(key, hosts, user, address)
        registry = remote_preflight(key, hosts, user, address)
        secret_files.validate(values, registry["provider_names"], selected_providers=registry["selected_providers"])
        if args.serial_upgrade:
            upload(archive, digest, key, hosts, user, values, blob, address, serial_upgrade=True)
        else:
            upload(archive, digest, key, hosts, user, values, blob, address)
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except secret_files.SecretError as error:
        raise SystemExit(str(error)) from None
    except Exception as error:
        raise SystemExit("Deployment failed (" + type(error).__name__ + ")") from None
