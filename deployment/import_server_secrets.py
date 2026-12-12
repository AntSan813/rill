#!/usr/bin/env python3
"""Import current host configuration directly into a new encrypted dotenv file."""

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile

import deploy
import secret_files


def export_server(key, hosts, user, address=None):
    options, target = deploy.ssh_connection(key, hosts, user, address)
    result = subprocess.run(["ssh", *options, "-T", "--", target,
                             "sudo -n /srv/finalfm/ops/promote.py --export-secrets"],
                            capture_output=True, text=True, timeout=30)
    if result.returncode:
        raise secret_files.SecretError("Server secrets import failed; install the reviewed deployment tools first")
    try:
        values = json.loads(result.stdout)
    except ValueError:
        raise secret_files.SecretError("Invalid server secrets export") from None
    secret_files.require(isinstance(values, dict), "Invalid server secrets export")
    return values


def encrypt_import(values, output, root=deploy.ROOT, environment=None, provider_names=()):
    secret_files.require(not output.exists() and not output.is_symlink(), "Refusing to replace an existing encrypted secrets file")
    values = {name: value for name, value in values.items() if value != ""}
    if "GOOGLE_API_KEY" in values:
        values["GEMINI_API_KEY"] = values.pop("GOOGLE_API_KEY")
    secret_files.validate(values, provider_names, allow_missing=True)
    plaintext = "".join(name + "=" + value + "\n" for name, value in sorted(values.items()))
    recipients = re.findall(r"(?m)^\s*(?:-\s*)?age:\s*(age1[a-z0-9]+)\s*$", (root / ".sops.yaml").read_text())
    secret_files.require(len(recipients) == 1, "Use one age recipient in .sops.yaml")
    # SOPS 3.8.1 matches creation rules against /dev/stdin and has no filename override.
    result = subprocess.run(["sops", "--encrypt", "--config", "/dev/null", "--age", recipients[0],
                             "--input-type", "dotenv", "--output-type", "dotenv", "/dev/stdin"], input=plaintext,
                            capture_output=True, text=True, env=deploy.sops_environment(environment), cwd=root, timeout=30)
    if result.returncode:
        raise secret_files.SecretError("SOPS encryption failed; no secrets file was written")
    fd, temporary = tempfile.mkstemp(prefix=".secrets-import-", dir=output.parent)
    try:
        with os.fdopen(fd, "w") as stream:
            stream.write(result.stdout)
            stream.flush()
            os.fsync(stream.fileno())
        secret_files.require(not output.exists() and not output.is_symlink(),
                             "Refusing to replace an existing encrypted secrets file")
        os.rename(temporary, output)
        deploy.recovery.fsync_directory(output.parent)
    finally:
        Path(temporary).unlink(missing_ok=True)
    return secret_files.missing_names(values)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--host", help="Named deployment target from deployment/hosts.json (or RILL_DEPLOY_HOST)")
    args = parser.parse_args(argv)
    output = deploy.ROOT / deploy.SECRETS
    secret_files.require(not output.exists() and not output.is_symlink(), "Refusing to replace an existing encrypted secrets file")
    with tempfile.TemporaryDirectory(prefix="rill-secrets-import-") as temporary:
        key, hosts, user, address = deploy.configured_identity(Path(temporary), host=args.host)
        deploy.verify_remote_tools(key, hosts, user, address)
        values = export_server(key, hosts, user, address)
        names = deploy.remote_provider_names(key, hosts, user, address)
        missing = encrypt_import(values, output, provider_names=names)
    print("Created " + deploy.SECRETS)
    print("Missing required names: " + (", ".join(missing) or "none"))
    print("Database provider keys were not imported. Add ANTHROPIC_API_KEY and OPENAI_API_KEY to " + deploy.SECRETS + " if selected.")


if __name__ == "__main__":
    try:
        main()
    except secret_files.SecretError as error:
        raise SystemExit(str(error)) from None
    except Exception as error:
        raise SystemExit("Secrets import failed (" + type(error).__name__ + ")") from None
