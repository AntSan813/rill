#!/usr/bin/env python3
"""Rehearse the pinned self-hosted stack on disposable data, without Rill/providers."""

import json
import os
from pathlib import Path
import secrets
import shutil
import subprocess
import tempfile
import time


HERE = Path(__file__).resolve().parent
LOCK = json.loads((HERE / "images.json").read_text())
POSTGRES = next(image for image in LOCK["images"] if image["repository"] == "postgres")
PG_IMAGE = f"postgres:{POSTGRES['version']}@{POSTGRES['index_digest']}"


def command(args, env, *, data=None, timeout=180, cwd=None):
    result = subprocess.run(args, input=data, capture_output=True, env=env, timeout=timeout, cwd=cwd)
    if result.returncode:
        raise RuntimeError("fixture command failed: " + " ".join(args[:4]) + "\n" +
                           (result.stdout + result.stderr).decode(errors="replace")[-6000:])
    return result.stdout


def execute(root, env):
    compose = ["docker", "compose", "-p", root.name, "-f", str(HERE / "compose.yaml")]

    def dc(*args, data=None, timeout=180):
        return command([*compose, *args], env, data=data, timeout=timeout)

    def admin(*args):
        return dc("run", "--rm", "--no-deps", "admin", *args)

    def cli(*args):
        return admin("temporal", "--address", "temporal:7233", *args)

    def prepare_data(path):
        path.mkdir(mode=0o700)
        postgres = path / "postgres"
        postgres.mkdir(mode=0o700)
        command(["docker", "run", "--rm", "--user", "0", "--entrypoint", "/bin/sh",
                 "-v", f"{postgres}:/data", PG_IMAGE, "-c", "chown 999:1000 /data; chmod 0700 /data"], env)

    def describe():
        raw = cli("--output", "json", "workflow", "describe", "--namespace", "rill-fixture",
                  "--workflow-id", "rill-fixture-recovery")
        info = json.loads(raw)["workflowExecutionInfo"]
        if info["status"] != "WORKFLOW_EXECUTION_STATUS_RUNNING":
            raise RuntimeError("unpolled fixture workflow did not remain running")
        return info["execution"]["runId"]

    data_dirs = [root / "data", root / "restored"]
    env["COMPOSE_PROJECT_NAME"] = root.name
    env["FINALFM_TEMPORAL_POSTGRES_PASSWORD_FILE"] = str(root / "postgres-password")
    env["FINALFM_TEMPORAL_HOST_PORT"] = "0"
    (root / "postgres-password").write_text(secrets.token_urlsafe(36) + "\n")
    (root / "postgres-password").chmod(0o440)
    env["FINALFM_TEMPORAL_DATA_DIR"] = str(data_dirs[0])
    try:
        print("Validating private Compose configuration", flush=True)
        dc("config", "--quiet")
        command(["docker", "run", "--rm", "--user", "0", "--entrypoint", "/bin/sh",
                 "-v", f"{root / 'postgres-password'}:/password", PG_IMAGE, "-c",
                 "chown 0:1000 /password; chmod 0440 /password"], env)
        prepare_data(data_dirs[0])
        print("Initializing isolated PostgreSQL and matching Temporal schemas", flush=True)
        dc("up", "-d", "--wait", "--wait-timeout", "120", "postgres")
        admin("/bin/sh", "/rill/schema.sh", "bootstrap")
        print("Starting production Temporal server", flush=True)
        dc("up", "-d", "--wait", "--wait-timeout", "180", "temporal")
        cli("operator", "cluster", "health")
        cli("operator", "namespace", "create", "--namespace", "rill-fixture", "--retention", "1d")
        cli("workflow", "start", "--namespace", "rill-fixture", "--workflow-id", "rill-fixture-recovery",
            "--type", "rill.fixture.no-worker.v1", "--task-queue", "rill-fixture-unpolled")
        run_id = describe()
        stats = command(["docker", "stats", "--no-stream", "--format", "{{json .}}",
                         *dc("ps", "-q", "temporal", "postgres").decode().split()], env).decode().splitlines()
        print("Checking server restart preserves an exact pending workflow", flush=True)
        dc("restart", "temporal")
        dc("up", "-d", "--wait", "--wait-timeout", "180", "temporal")
        if describe() != run_id:
            raise RuntimeError("server restart changed the workflow run")
        print("Rehearsing consistent database dumps and restore to a new directory", flush=True)
        dc("stop", "temporal")
        snapshot = root / "snapshot"
        command(["/bin/sh", str(HERE / "backup.sh"), str(snapshot)], env)
        command(["sha256sum", "--check", "FILES.sha256"], env, cwd=snapshot)
        dumps = {database: (snapshot / f"{database}.dump").read_bytes()
                 for database in ("rill_temporal", "rill_temporal_visibility")}
        dc("down", "--remove-orphans")
        prepare_data(data_dirs[1])
        env["FINALFM_TEMPORAL_DATA_DIR"] = str(data_dirs[1])
        dc("up", "-d", "--wait", "--wait-timeout", "120", "postgres")
        for database, dump in dumps.items():
            dc("exec", "-T", "postgres", "createdb", "-U", "temporal", database)
            dc("exec", "-T", "postgres", "pg_restore", "-U", "temporal", "-d", database,
               "--exit-on-error", "--no-owner", "--no-acl", data=dump)
        dc("up", "-d", "--wait", "--wait-timeout", "180", "temporal")
        cli("operator", "cluster", "health")
        cli("operator", "namespace", "describe", "--namespace", "rill-fixture")
        if describe() != run_id:
            raise RuntimeError("restored database lost the exact workflow run")
        print(json.dumps({"result": "passed", "production_server": "1.32.1", "postgres": "16.15",
                          "checks": ["schema_bootstrap", "cluster_health", "namespace", "exact_run_restart",
                                     "two_database_restore_to_new_directory", "exact_run_after_restore"],
                          "idle_container_stats": [json.loads(line) for line in stats],
                          "provider_requests": 0}, indent=2), flush=True)
    except Exception:
        print(dc("logs", "--no-color", "--tail", "50", "postgres", "temporal").decode(errors="replace"), flush=True)
        raise
    finally:
        dc("down", "--remove-orphans")
        for path in data_dirs:
            if path.exists():
                command(["docker", "run", "--rm", "--user", "0", "--entrypoint", "/bin/sh",
                         "-v", f"{path}:/data", PG_IMAGE, "-c",
                         f"rm -rf /data/postgres; chown {os.getuid()}:{os.getgid()} /data; chmod 0700 /data"], env)


def main():
    os.umask(0o077)
    root = Path(tempfile.mkdtemp(prefix="rill-temporal-fixture-"))
    env = dict(os.environ)
    started = time.monotonic()
    try:
        execute(root, env)
        print(f"Fixture elapsed: {time.monotonic() - started:.1f}s", flush=True)
    finally:
        shutil.rmtree(root)


if __name__ == "__main__":
    main()
