"""Release dependency checks use fixture files and never invoke Git or a build."""

import hashlib
import importlib.util
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch


spec = importlib.util.spec_from_file_location("release_build", Path(__file__).resolve().parents[1] / "scripts/release.py")
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


class OpusBuildTests(unittest.TestCase):
    def test_manifest_toolchain_identifies_exact_static_archive(self):
        with tempfile.TemporaryDirectory() as directory:
            payload = b"explicit fixture static archive"
            (Path(directory) / "libopus.a").write_bytes(payload)
            with patch.object(release, "output", side_effect=["fixture-version", directory]):
                toolchain = release.opus_toolchain()
            self.assertEqual(toolchain, {"libopus": "fixture-version", "libopus_static_sha256": hashlib.sha256(payload).hexdigest()})

    def test_missing_static_archive_refuses_before_frontend_or_go_build(self):
        with tempfile.TemporaryDirectory() as directory, \
                patch.object(release, "output", side_effect=["fixture-version", directory]), \
                patch.object(release, "source_names") as sources, \
                patch.object(release.subprocess, "run") as run:
            with self.assertRaisesRegex(SystemExit, "libopus.a is missing"):
                release.build(Path(directory), {}, {}, {})
            sources.assert_not_called()
            run.assert_not_called()

    def test_missing_pkg_config_reports_required_packages(self):
        for error in (FileNotFoundError(), subprocess.CalledProcessError(1, ["pkg-config"])):
            with self.subTest(error=type(error).__name__), patch.object(release, "output", side_effect=error):
                with self.assertRaisesRegex(SystemExit, "pkg-config and libopus-dev"):
                    release.opus_toolchain()

    def test_writer_policy_comes_from_single_source_switch(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            source = root / "internal/audio/audio.go"
            source.parent.mkdir(parents=True)
            with patch.object(release, "ROOT", root):
                for value, expected in (("false", "wav"), ("true", "opus")):
                    source.write_text("package audio\nconst WriteOpusRecordings = " + value + "\n")
                    self.assertEqual(release.recording_writer(), expected)
                source.write_text("package audio\n")
                with self.assertRaisesRegex(SystemExit, "explicit WriteOpusRecordings"):
                    release.recording_writer()

    def test_copy_licenses_bundles_project_and_font_notices(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory) / "src"
            stage = Path(directory) / "stage"
            stage.mkdir()
            (root / "frontend/src/fonts").mkdir(parents=True)
            (root / "LICENSE").write_text("MIT License\n")
            (root / "frontend/src/fonts/OFL.txt").write_text("SIL Open Font License 1.1\n")
            with patch.object(release, "ROOT", root):
                release.copy_licenses(stage)
                self.assertEqual((stage / "LICENSE").read_text(), "MIT License\n")
                self.assertEqual((stage / "licenses/OFL.txt").read_text(), "SIL Open Font License 1.1\n")
                (root / "frontend/src/fonts/OFL.txt").unlink()
                with self.assertRaisesRegex(SystemExit, "Required license file is missing"):
                    release.copy_licenses(stage)


if __name__ == "__main__":
    unittest.main()
