import copy
import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location("browser_shards", Path(__file__).resolve().parents[1] / "scripts/check-browser-shards.py")
shards = importlib.util.module_from_spec(spec)
spec.loader.exec_module(shards)


def report(identities, shard=None):
    return {
        "errors": [], "config": {"shard": shard, "fullyParallel": True, "workers": 1},
        "suites": [{"specs": [
            {"id": identity, "title": identity, "file": "fixture.spec.ts", "line": number, "column": 1,
             "tests": [{"projectId": "", "expectedStatus": "skipped" if identity == "skip" else "passed",
                        "annotations": [{"type": "skip", "description": "Retained fixture skip"}] if identity == "skip" else [],
                        "timeout": 30000}]}
            for number, identity in enumerate(identities, 1)
        ]}],
    }


class BrowserShardsTest(unittest.TestCase):
    def setUp(self):
        self.full = report(["play", "skip"])
        self.parts = [copy.deepcopy(self.full), copy.deepcopy(self.full)]
        for number, part in enumerate(self.parts, 1):
            part["config"]["shard"] = {"current": number, "total": 2}
            part["suites"][0]["specs"] = [part["suites"][0]["specs"][number - 1]]

    def test_complete_partition_retains_skips(self):
        self.assertEqual(shards.assert_partition(self.full, self.parts), [1, 1])

    def test_missing_case_rejects_partition(self):
        self.parts[1]["suites"][0]["specs"] = []
        with self.assertRaisesRegex(ValueError, "omit"):
            shards.assert_partition(self.full, self.parts)

    def test_duplicate_case_rejects_partition(self):
        self.parts[1]["suites"][0]["specs"].append(copy.deepcopy(self.parts[0]["suites"][0]["specs"][0]))
        with self.assertRaisesRegex(ValueError, "more than one"):
            shards.assert_partition(self.full, self.parts)

    def test_changed_skip_rejects_partition(self):
        self.parts[1]["suites"][0]["specs"][0]["tests"][0]["expectedStatus"] = "passed"
        with self.assertRaisesRegex(ValueError, "metadata"):
            shards.assert_partition(self.full, self.parts)

    def test_collection_failure_rejects_partition(self):
        self.parts[0]["errors"] = [{"message": "Fictional collection failure"}]
        with self.assertRaisesRegex(ValueError, "collection"):
            shards.assert_partition(self.full, self.parts)

    def test_wrong_shard_rejects_partition(self):
        self.parts[1]["config"]["shard"]["current"] = 1
        with self.assertRaisesRegex(ValueError, "requested partition"):
            shards.assert_partition(self.full, self.parts)
