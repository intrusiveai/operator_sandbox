"""Reviewed notes follow the same source and artifact lifecycle as the release."""
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

import test_candidate_workflow as fixture
from test_release_catalog import CatalogGitHub
import publish_host_release as release


class ReleaseNotesTest(unittest.TestCase):
    def setUp(self):
        self.case = fixture.CandidateWorkflowTest()
        self.case.setUp()
        self.addCleanup(self.case.doCleanups)
        self.github = CatalogGitHub()
        self.case.github = self.github
        self.github.pr = fixture.pull(fixture.FIRST)

    def test_candidate_without_notes_cannot_promote_or_mutate(self):
        self.github.notes = {}
        self.assertEqual(self.case.publish(), "prerelease-published")
        with patch.object(release.time, "sleep"):
            release.sync_catalog(self.github, "v1.2.3", fixture.FIRST)
        self.assertEqual(self.github.public_catalog["tags"], ["rc"])
        before = dict(self.github.current)
        calls = len(self.github.calls)
        with self.assertRaisesRegex(ValueError, "requires reviewed release-notes/v1.2.3.md"):
            release.promote(self.github, 42)
        self.assertEqual(self.github.current, before)
        self.assertTrue(all(method == "GET" for _, method, _ in self.github.calls[calls:]))

    def test_notes_are_source_bound_and_visible_after_identical_promotion(self):
        self.case.publish()
        assets = dict(self.github.uploaded)
        notes = self.github.notes[fixture.FIRST].decode()
        self.assertTrue(self.github.current["body"].endswith("\n-->\n" + notes))
        release.promote(self.github, 42)
        self.assertEqual(self.github.uploaded, assets)
        record = release.release_record(self.github.current["body"])
        self.assertEqual(record["notes"], release.notes_identity("1.2.3", notes))
        self.assertEqual(record["promotion_pr"], 42)
        self.assertIn("qualification", record)
        self.assertEqual(release.promote(self.github, 42), "already-stable")
        self.github.notes[fixture.FIRST] = b"changed text\n"
        with self.assertRaisesRegex(ValueError, "identity differs"):
            release.promote(self.github, 42)

    def test_edited_github_notes_are_not_silently_repaired(self):
        self.case.publish()
        self.github.current["body"] += "Unreviewed addition"
        for operation in (lambda: release.promote(self.github, 42),
                          lambda: release.catalog_entry(self.github, "v1.2.3", fixture.FIRST)):
            with self.assertRaisesRegex(ValueError, "GitHub release notes differ"):
                operation()
        self.assertTrue(self.github.current["prerelease"])

    def test_invalid_notes_reject_candidate_before_any_write(self):
        for raw in (b"", b" \n\t", b"bad\0text", b"\xff", b"x" * (release.NOTES_LIMIT + 1)):
            with self.subTest(raw=raw[:20]):
                self.github.notes[fixture.FIRST] = raw
                with self.assertRaises(ValueError):
                    self.case.publish()
                self.assertIsNone(self.github.current)
                self.assertTrue(all(method == "GET" for _, method, _ in self.github.calls))

    def test_legacy_candidate_can_be_replaced_not_promoted_without_notes(self):
        self.github.notes = {}
        self.case.publish()
        record = release.release_record(self.github.current["body"])
        self.github.current["body"] = release.MARKER + "\n" + json.dumps(record)
        self.assertEqual(release.catalog_entry(self.github, "v1.2.3", fixture.FIRST)["tags"], ["rc"])
        self.github.head = fixture.SECOND
        self.github.notes[fixture.SECOND] = b"Reviewed new candidate notes.\n"
        self.case.publish(fixture.SECOND)
        self.github.pr = fixture.pull(fixture.SECOND)
        self.assertEqual(release.promote(self.github, 42), "promoted-existing-assets")

    def test_catalog_command_snapshots_exact_reviewed_bytes_and_removes_stale_file(self):
        self.github.notes[fixture.FIRST] = "# Changes\r\n\r\nUTF-8 café.\r\n".encode()
        self.case.publish()
        with patch.object(release.time, "sleep"):
            release.sync_catalog(self.github, "v1.2.3", fixture.FIRST)
        output, notes = self.case.root / "outputs", self.case.root / "notes.txt"
        command = ["publish_host_release.py", "catalog-context", "--tag", "v1.2.3", "--source", fixture.FIRST, "--notes-output", str(notes)]
        def run():
            with patch.object(sys, "argv", command), patch.object(release, "GitHub", return_value=self.github), \
                    patch.dict(os.environ, GITHUB_REPOSITORY=fixture.REPO, GITHUB_OUTPUT=str(output)), contextlib.redirect_stdout(io.StringIO()):
                release.main()
        run()
        self.assertEqual(notes.read_bytes(), self.github.notes[fixture.FIRST])
        self.assertEqual(json.loads(output.read_text().strip().removeprefix("json="))["tags"], ["rc"])
        self.github.notes = {}
        self.case.publish()
        with patch.object(release.time, "sleep"):
            release.sync_catalog(self.github, "v1.2.3", fixture.FIRST)
        run()
        self.assertFalse(notes.exists())

    def test_local_promotion_check_uses_fixed_path_and_rejects_missing_or_symlink(self):
        command = [sys.executable, str(fixture.ROOT / "scripts/publish_host_release.py"), "notes-check", "--version", "1.2.3"]
        def run(required=True):
            return subprocess.run(command + (["--required"] if required else []), cwd=self.case.root, capture_output=True, text=True)
        self.assertEqual(run(False).returncode, 0)
        self.assertNotEqual(run().returncode, 0)
        path = self.case.root / "release-notes/v1.2.3.md"
        path.parent.mkdir()
        path.write_text("Reviewed notes.\n")
        self.assertEqual(run().returncode, 0)
        path.unlink()
        path.symlink_to(self.case.root / "elsewhere")
        self.assertNotEqual(run().returncode, 0)

    def test_remote_symlink_is_rejected(self):
        with patch.object(self.github, "api", return_value={"type": "symlink", "target": "somewhere"}):
            with self.assertRaisesRegex(ValueError, "regular"):
                release.release_notes(self.github, "1.2.3", fixture.FIRST)


if __name__ == "__main__":
    unittest.main()
