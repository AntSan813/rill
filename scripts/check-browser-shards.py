#!/usr/bin/env python3
"""Require Playwright's four shard listings to partition the complete suite."""

import argparse
import json
import os
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[1]


def inventory(report):
    if report["errors"]:
        raise ValueError("Playwright listing reported collection errors")
    result = {}

    def visit(suites):
        for suite in suites:
            for spec in suite.get("specs", []):
                for test in spec["tests"]:
                    key = (spec["id"], test["projectId"])
                    if key in result:
                        raise ValueError("A listing contains a duplicate test identity")
                    result[key] = {
                        "title": spec["title"], "file": spec["file"],
                        "line": spec["line"], "column": spec["column"],
                        "expectedStatus": test["expectedStatus"],
                        "annotations": test["annotations"], "timeout": test["timeout"],
                    }
            visit(suite.get("suites", []))

    visit(report["suites"])
    return result


def assert_partition(full, shards):
    expected = inventory(full)
    if not expected or full["config"]["shard"] is not None:
        raise ValueError("The complete listing must be nonempty and unsharded")
    actual, counts = {}, []
    for number, report in enumerate(shards, 1):
        config = report["config"]
        if config["shard"] != {"current": number, "total": len(shards)}:
            raise ValueError("Shard listing does not match the requested partition")
        if not config["fullyParallel"] or config["workers"] != 1:
            raise ValueError("Hosted shards require fullyParallel and one worker")
        part = inventory(report)
        counts.append(len(part))
        for key, metadata in part.items():
            if key in actual:
                raise ValueError("A test occurs in more than one shard")
            if expected.get(key) != metadata:
                raise ValueError("Shard test identity, status or metadata differs from the complete listing")
            actual[key] = metadata
    if actual.keys() != expected.keys():
        raise ValueError("Shards omit tests from the complete listing")
    return counts


def listing(shard=None):
    env = {key: value for key, value in os.environ.items() if not key.startswith("PLAYWRIGHT_JSON_OUTPUT_")}
    env.update(CI="true", FINALFM_TEXT_PROVIDER="preview", FINALFM_SPEECH_PROVIDER="none")
    command = ["npm", "exec", "--workspace", "frontend", "--", "playwright", "test",
               "--list", "--reporter=json", "--workers=1", "--retries=0"]
    if shard is not None:
        command.append("--shard=" + shard)
    completed = subprocess.run(command, cwd=ROOT, env=env, check=True, capture_output=True, text=True, timeout=90)
    return json.loads(completed.stdout)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--shards", type=int, default=4)
    args = parser.parse_args()
    if not 2 <= args.shards <= 32:
        parser.error("--shards must be between 2 and 32")
    full = listing()
    shards = [listing(f"{number}/{args.shards}") for number in range(1, args.shards + 1)]
    counts = assert_partition(full, shards)
    print(f"Browser shards cover all {sum(counts)} cases exactly once: {counts}; listed statuses and annotations are unchanged.")


if __name__ == "__main__":
    main()
