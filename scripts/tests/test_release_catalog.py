"""Candidate -> service catalog -> stable metadata, using the production helpers."""
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
import publish_host_release as release
import test_candidate_workflow as workflow_fixture
from test_candidate_workflow import GitHubFixture, FIRST, pull


class CatalogGitHub(GitHubFixture):
    def __init__(self):
        super().__init__()
        self.request = None
        self.conclusion = "success"
        self.dispatched = []
        self.public_catalog = None
        self.never_started = False
        self.status = "completed"
        self.cancelled = False

    def download_catalog(self, tag):
        return json.loads(self.uploaded[release.CATALOG_ASSET])

    def api(self, path, method="GET", data=None, missing=False):
        if path.endswith("publish-catalog.yml/dispatches"):
            self.request = data["inputs"]["request_id"]
            self.dispatched.append(data)
            # Simulate the tagged caller checking actual release assets before
            # invoking the committed local publisher. No writes if validation fails.
            entry = release.catalog_context(self, data["ref"], self.tag)
            if self.conclusion == "success":
                self.public_catalog = entry
            return None
        if "/runs?event=" in path:
            return {"workflow_runs": [] if self.never_started else [self.run()]}
        if path == "actions/runs/123":
            return self.run()
        if path == "actions/runs/123/cancel":
            self.cancelled = True
            return None
        return super().api(path, method, data, missing)

    def run(self):
        return {"id": 123, "display_title": self.request, "head_sha": self.head,
                "status": self.status, "conclusion": self.conclusion,
                "html_url": "https://github.com/intrusiveai/operator_sandbox/actions/runs/123"}


class CatalogTest(unittest.TestCase):
    def setUp(self):
        self.fixture = workflow_fixture.CandidateWorkflowTest()
        self.fixture.setUp()
        self.addCleanup(self.fixture.doCleanups)
        self.github = CatalogGitHub()
        self.fixture.github = self.github
        self.fixture.publish()

    def test_complete_candidate_and_stable_catalog_workflow_preserves_packages(self):
        packages = dict(self.github.uploaded)
        result = release.sync_catalog(self.github, "v1.2.3", FIRST)
        self.assertTrue(result.endswith("/123"))
        candidate = self.github.public_catalog
        self.assertEqual(candidate["tags"], ["rc"])
        self.assertEqual(candidate["contract_package_version"], "0.2.1")
        self.assertEqual({a["platform"] for a in candidate["artifacts"]}, release.PLATFORMS)
        for artifact in candidate["artifacts"]:
            self.assertEqual(artifact["filename"],
                             "operator_sandbox-v1.2.3-" + artifact["platform"].replace("/", "_") + ".tar.gz")
            self.assertEqual(artifact["sha256"], release.hashlib.sha256(packages[artifact["filename"]]).hexdigest())
        self.github.pr = pull(FIRST)
        release.promote(self.github, 42)
        release.sync_catalog(self.github, "v1.2.3", FIRST)
        stable = self.github.public_catalog
        self.assertEqual(stable["tags"], ["release"])
        self.assertEqual(stable["artifacts"], candidate["artifacts"])
        self.assertEqual(stable["contract_package_version"], candidate["contract_package_version"])
        self.assertEqual({k:v for k,v in self.github.uploaded.items() if k != release.CATALOG_ASSET}, packages)
        self.assertEqual(self.github.dispatched[-1]["ref"], "v1.2.3")
        # A retry derives release status from GitHub; it cannot revert to rc.
        release.sync_catalog(self.github, "v1.2.3", FIRST)
        self.assertEqual(self.github.public_catalog["tags"], ["release"])

    def test_failed_or_skipped_service_does_not_count_as_success_and_can_retry(self):
        for conclusion in ("failure", "skipped", "cancelled"):
            self.github.conclusion = conclusion
            with self.assertRaisesRegex(RuntimeError, "publication failed"):
                release.sync_catalog(self.github, "v1.2.3", FIRST)
        self.github.conclusion = "success"
        release.sync_catalog(self.github, "v1.2.3", FIRST)
        self.assertEqual(self.github.public_catalog["tags"], ["rc"])

    def test_stale_source_entry_and_wrong_product_cannot_reach_service(self):
        with self.assertRaisesRegex(ValueError, "source/tag"):
            release.sync_catalog(self.github, "v1.2.3", "b"*40)
        release.sync_catalog(self.github, "v1.2.3", FIRST)
        entry = self.github.download_catalog("v1.2.3")
        entry["tags"] = ["release"]
        self.github.uploaded[release.CATALOG_ASSET] = json.dumps(entry).encode()
        with self.assertRaisesRegex(ValueError, "stale"):
            release.catalog_context(self.github, "v1.2.3", FIRST)
        self.github.repository = "intrusiveai/interceptor_sandbox"
        with self.assertRaisesRegex(ValueError, "restricted"):
            release.catalog_entry(self.github, "v1.2.3", FIRST)

    def test_no_observed_run_is_not_publication_success(self):
        self.github.never_started = True
        with patch.object(release.time, "monotonic", side_effect=[0, 0, 2]), patch.object(release.time, "sleep"):
            with self.assertRaisesRegex(RuntimeError, "timed out"):
                release.sync_catalog(self.github, "v1.2.3", FIRST, timeout=1)

    def test_changing_only_github_prerelease_flag_does_not_qualify_stable_catalog(self):
        self.github.current["prerelease"] = False
        with self.assertRaisesRegex(ValueError, "verified candidate PR"):
            release.catalog_entry(self.github, "v1.2.3", FIRST)
        self.github.pr = pull(FIRST)
        # An explicit promotion retry checks the merge and repairs its receipt.
        release.promote(self.github, 42)
        self.assertEqual(release.catalog_entry(self.github, "v1.2.3", FIRST)["tags"], ["release"])

    def test_known_running_job_is_cancelled_on_timeout(self):
        self.github.status = "in_progress"
        with patch.object(release.time, "monotonic", side_effect=[0, 0, 2]), patch.object(release.time, "sleep"):
            with self.assertRaisesRegex(RuntimeError, "timed out"):
                release.sync_catalog(self.github, "v1.2.3", FIRST, timeout=1)
        self.assertTrue(self.github.cancelled)

    def test_cross_product_asset_url_is_rejected(self):
        original = self.github.assets
        def altered(item):
            assets = original(item)
            assets[0]["browser_download_url"] = "https://github.com/intrusiveai/interceptor_sandbox/releases/download/v1.2.3/operator_sandbox-v1.2.3-darwin_amd64.tar.gz"
            # Explicitly alter one of the archives, rather than a signature.
            for a in assets:
                if a["name"] == "operator_sandbox-v1.2.3-darwin_amd64.tar.gz":
                    a["browser_download_url"] = "https://example.invalid/archive.tar.gz"
            return assets
        self.github.assets = altered
        with self.assertRaisesRegex(ValueError, "URL"):
            release.catalog_entry(self.github, "v1.2.3", FIRST)

    def test_inventory_download_digest_and_binding_are_verified(self):
        original = self.github.download_inventory("v1.2.3")
        for data in (b"{}", b"x" * (release.INVENTORY_LIMIT + 1)):
            with patch.object(self.github, "download_inventory", return_value=data):
                with self.assertRaisesRegex(ValueError, "inventory"):
                    release.catalog_entry(self.github, "v1.2.3", FIRST)
        inventory = json.loads(original)
        record = release.release_record(self.github.current["body"])
        for field, bad in (("version", "9.9.9"), ("source_commit", "c" * 40), ("assets", {})):
            changed = dict(inventory, **{field: bad})
            raw = json.dumps(changed).encode()
            # Even a correctly hashed receipt must describe the same artifacts.
            revised_record = dict(record, assets=dict(record["assets"]))
            revised_record["assets"][release.INVENTORY_ASSET] = "sha256:" + release.hashlib.sha256(raw).hexdigest()
            with self.assertRaisesRegex(ValueError, "does not describe"):
                release.verify_inventory(raw, revised_record)

    def test_invalid_contract_blocks_publication_and_promotion(self):
        inventory = json.loads(self.github.download_inventory("v1.2.3"))
        del inventory["contract"]["package_version"]
        raw = json.dumps(inventory).encode()
        self.github.uploaded[release.INVENTORY_ASSET] = raw
        record = release.release_record(self.github.current["body"])
        record["assets"][release.INVENTORY_ASSET] = "sha256:" + release.hashlib.sha256(raw).hexdigest()
        self.github.current["body"] = release.release_body(record, self.github.notes[FIRST].decode())
        with self.assertRaisesRegex(ValueError, "contract.package_version"):
            release.sync_catalog(self.github, "v1.2.3", FIRST)
        self.github.pr = pull(FIRST)
        with self.assertRaisesRegex(ValueError, "contract.package_version"):
            release.promote(self.github, 42)
        self.assertTrue(self.github.current["prerelease"])
        self.assertEqual(self.github.dispatched, [])


class GatewayGitHub:
    repository = workflow_fixture.REPO

    def __init__(self, archive):
        self.archive = archive

    def download_asset(self, tag, name, directory):
        path = Path(directory) / name
        path.write_bytes(self.archive)
        return path


_build = None


def operatorctl():
    """This checkout's operatorctl, built once per test run."""
    global _build
    if _build is None:
        _build = tempfile.TemporaryDirectory()
        # Build as `make test` does, whatever Go settings a publisher test applied.
        env = {k: v for k, v in os.environ.items() if k not in ("GOWORK", "GOPROXY", "GOTOOLCHAIN")}
        subprocess.run(["go", "build", "-o", str(Path(_build.name) / "operatorctl"), "./cmd/operatorctl"],
                       cwd=workflow_fixture.ROOT, env=env, check=True)
    return Path(_build.name) / "operatorctl"


def release_archive(member=release.BINARY_MEMBER):
    """A release archive holding this checkout's operatorctl."""
    buffer = io.BytesIO()
    with tarfile.open(fileobj=buffer, mode="w:gz") as tar:
        tar.add(operatorctl(), arcname=member)
    return buffer.getvalue()


def gateway_entry(raw):
    return {"artifacts": [{"platform": platform, "filename": release.asset_stem("1.2.3", platform) + ".tar.gz",
                           "sha256": release.hashlib.sha256(raw if platform == release.GATEWAY_PLATFORM else b"other").hexdigest()}
                          for platform in sorted(release.PLATFORMS)]}


def released_gateway_files(directory, raw=None):
    """Run the catalog job's gateway step on a release archive; return both files' bytes."""
    raw = raw or release_archive()
    compatibility, sample = Path(directory) / "gateway-compatibility.json", Path(directory) / "gateway-sample.json"
    release.gateway_files(GatewayGitHub(raw), "v1.2.3", gateway_entry(raw), compatibility, sample)
    return compatibility.read_bytes(), sample.read_bytes()


class GatewayFilesTest(unittest.TestCase):
    """The catalog job runs the released binary to write the gateway's files."""

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.directory = Path(temp.name)

    def test_released_binary_writes_the_same_files_every_time(self):
        raw = release_archive()
        candidate = released_gateway_files(self.directory, raw)
        # Promotion runs the same step again; a rerun replaces its own outputs.
        self.assertEqual(released_gateway_files(self.directory, raw), candidate)
        direct = []
        for command in ("gateway-compatibility", "gateway-sample"):
            output = self.directory / ("direct-" + command + ".json")
            subprocess.run([str(operatorctl()), "release", command, "--output", str(output)], check=True, capture_output=True)
            direct.append(output.read_bytes())
        self.assertEqual(list(candidate), direct)
        compatibility, sample = (json.loads(body) for body in candidate)
        self.assertEqual(compatibility["schema_version"], 2)
        self.assertEqual(sorted(compatibility["modes"]), ["artifact-generation", "attack-simulation", "code-review",
                                                          "live-qualification", "pqc-testing"])
        self.assertIn("attempt_execute", compatibility["modes"]["attack-simulation"]["tools"])
        self.assertNotIn("attempt_execute", compatibility["modes"]["code-review"]["tools"])
        self.assertEqual(sample["messages"][0]["role"], "system")
        self.assertIn("snapshot_list", [tool["function"]["name"] for tool in sample["tools"]])

    def test_changed_archive_or_missing_binary_writes_nothing(self):
        raw = release_archive()
        outputs = (self.directory / "gateway-compatibility.json", self.directory / "gateway-sample.json")
        with self.assertRaisesRegex(ValueError, "differs from its catalog SHA-256"):
            release.gateway_files(GatewayGitHub(raw + b"x"), "v1.2.3", gateway_entry(raw), *outputs)
        other = release_archive("operator_sandbox/bin/other")
        with self.assertRaisesRegex(KeyError, "operator_sandbox/bin/operatorctl"):
            release.gateway_files(GatewayGitHub(other), "v1.2.3", gateway_entry(other), *outputs)
        self.assertFalse(any(output.exists() for output in outputs))


if __name__ == "__main__":
    unittest.main()
