import hashlib
import functools
import http.server
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import threading
import unittest
import urllib.request

ROOT = Path(__file__).resolve().parents[2]


class CatalogTests(unittest.TestCase):
    product = "attack_harness"
    kind = "oci_image"
    @classmethod
    def setUpClass(cls):
        cls.build = tempfile.TemporaryDirectory()
        cls.binary = Path(cls.build.name) / "releasectl"
        subprocess.run(["go", "build", "-o", str(cls.binary), "./cmd/catalog-publisher"], cwd=ROOT, check=True)

    @classmethod
    def tearDownClass(cls):
        cls.build.cleanup()

    def setUp(self):
        self.key = f"docs/releases/{self.product}.json"
        self.work = tempfile.TemporaryDirectory()
        self.addCleanup(self.work.cleanup)
        self.path = Path(self.work.name)
        self.bucket = self.path / "bucket"
        self.bucket.mkdir()
        metadata = self.path / "metadata"
        metadata.mkdir()
        self.stub = self.path / "bin"
        self.stub.mkdir()
        shutil.copy2(ROOT / "scripts/tests/fake_s3.py", self.stub / "aws")
        (self.stub / "aws").chmod(0o755)
        (self.stub / "go").write_text('#!/usr/bin/env bash\nset -eu\nshift 2\nexec "$TEST_BINARY" "$@"\n')
        (self.stub / "go").chmod(0o755)
        class Handler(http.server.SimpleHTTPRequestHandler):
            def log_message(self, *args):
                pass
        self.server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), functools.partial(Handler, directory=str(self.bucket)))
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)
        self.origin = f"http://127.0.0.1:{self.server.server_port}"
        self.env = dict(os.environ, PATH=f"{self.stub}:{os.environ['PATH']}", TEST_BINARY=str(self.binary),
                        TEST_BUCKET=str(self.bucket), TEST_METADATA=str(metadata), RELEASE_ORIGIN=self.origin,
                        CONTENT_BUCKET="fixture", CLOUDFRONT_DISTRIBUTION_ID="fixture")

    def entry(self, version="v1.0.0", tag="rc", digest="a"):
        result = {"version": version, "latest": True, "tags": [tag]}
        if self.product != "interceptor_sandbox":
            result["contract_package_version"] = "1.3.0"
        if self.product != "attack_harness":
            result["interceptor_contract_version"] = "2.0.0"
        if self.kind == "oci_image":
            result.update(image=f"ghcr.io/intrusiveai/attack_harness:{version}", digest="sha256:" + digest * 64)
        else:
            result["artifacts"] = [{"platform": "linux/amd64", "filename": "product.tar.gz",
                "url": f"https://github.com/intrusiveai/{self.product}/releases/download/{version}/product.tar.gz",
                "sha256": digest * 64}]
        return result

    def gateway_file(self, seed="a"):
        """A valid model gateway compatibility file for this product."""
        tools = {"run_command": ["b" * 64, "c" * 64]} if self.product == "operator_sandbox" else {}
        return json.dumps({"schema_version": 1, "prompts": [seed * 64], "tools": tools}).encode()

    def gateway_sample(self, seed="a"):
        """A valid Operator Sandbox gateway sample: a chat completions request."""
        return json.dumps({"model": "flint", "stream": False,
                           "messages": [{"role": "system", "content": "Probe " + seed}, {"role": "user", "content": "Reply OK."}],
                           "tools": [{"type": "function", "function": {"name": "run_command", "parameters": {"type": "object"}}}]}).encode()

    def publish(self, entry, success=True, notes=b"Changes for this release.\n", gateway=None, sample=None):
        path = self.path / "entry.json"
        path.write_text(json.dumps(entry))
        command = ["bash", str(ROOT / "scripts/publish-catalog.sh"), str(path), self.product]
        files = [("notes.txt", notes), ("gateway-compatibility.json", gateway), ("gateway-sample.json", sample)]
        while files and files[-1][1] is None:
            files.pop()
        for name, body in files:
            if body is None:
                command.append("")  # An empty path skips that file.
                continue
            file_path = self.path / name
            file_path.write_bytes(body)
            command.append(str(file_path))
        result = subprocess.run(command,
                                cwd=ROOT, env=self.env, capture_output=True, text=True)
        if success:
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
        else:
            self.assertNotEqual(result.returncode, 0)
        return result

    def get(self, key):
        with urllib.request.urlopen(f"{self.origin}/{key}") as response:
            return response.read()

    def test_candidate_replacement_promotion_and_stale_retries(self):
        self.publish(self.entry("v0.9.0", tag="release", digest="c"))
        self.publish(self.entry())
        self.assertEqual(json.loads(self.get(self.key))["releases"][0]["tags"], ["rc"])
        self.publish(self.entry(digest="b"))  # A rebuilt, still-unqualified candidate.
        self.publish(self.entry(tag="release", digest="b"))
        promoted = self.get(self.key)
        self.publish(self.entry(tag="release", digest="b"))
        self.assertEqual(self.get(self.key), promoted)
        for entry in [self.entry(digest="b"), self.entry(), self.entry(tag="release", digest="a")]:
            self.publish(entry, success=False)
            self.assertEqual(self.get(self.key), promoted)
        entries = json.loads(promoted)["releases"]
        self.assertEqual([e["version"] for e in entries], ["v1.0.0", "v0.9.0"])
        self.assertEqual([e["latest"] for e in entries], [True, False])
        self.assertEqual(entries[0]["tags"], ["release"])

    def test_shared_contract_lifecycle(self):
        if self.product == "interceptor_sandbox":
            self.publish(dict(self.entry(), contract_package_version="1.3.0"), success=False)
            return
        missing = self.entry()
        del missing["contract_package_version"]
        self.publish(missing, success=False)
        self.assertFalse((self.bucket / self.key).exists())
        self.publish(self.entry())
        candidate = self.get(self.key)
        self.publish(dict(self.entry(tag="release"), contract_package_version="1.4.0"), success=False)
        self.assertEqual(self.get(self.key), candidate)
        rebuilt = dict(self.entry(digest="b"), contract_package_version="1.4.0")
        self.publish(rebuilt)
        self.publish(dict(rebuilt, tags=["release"]))
        final = self.get(self.key)
        self.assertEqual(json.loads(final)["releases"][0]["contract_package_version"], "1.4.0")
        self.publish(dict(rebuilt, tags=["release"], contract_package_version="1.3.0"), success=False)
        self.publish(rebuilt, success=False)
        self.assertEqual(self.get(self.key), final)

    def test_notes_required_and_verified_before_release_publication(self):
        final = self.entry(tag="release")
        for invalid in [None, b"", b" \n", b"bad\x00notes", b"\xff"]:
            self.publish(final, notes=invalid, success=False)
        self.assertEqual(list(self.bucket.rglob("*.txt")), [])
        self.assertFalse((self.bucket / self.key).exists())
        # Notes are optional while the candidate is being qualified.
        self.publish(self.entry(), notes=None)
        notes = "# Release notes\n\n- Fixed café handling.\n<script>literal text</script>\n".encode()
        self.publish(final, notes=notes)
        catalog = self.get(self.key)
        note = json.loads(catalog)["releases"][0]["release_notes"]
        digest = hashlib.sha256(notes).hexdigest()
        self.assertEqual(note, {"url": f"/docs/release-notes/{self.product}/v1.0.0/{digest}.txt", "sha256": digest})
        self.assertEqual(self.get(note["url"].lstrip("/")), notes)
        self.publish(final, notes=notes)  # Existing immutable object is an identical-byte success.
        self.assertEqual(self.get(self.key), catalog)
        self.publish(final, notes=b"Changed final notes", success=False)
        self.publish(final, notes=None, success=False)
        self.assertEqual(self.get(self.key), catalog)

    def assert_upload_failures_block_catalog(self, key, body, publish):
        """Every failed immutable upload must leave the catalog unpublished."""
        def refused(reason):
            self.assertIn(reason, publish().stderr)
            self.assertFalse((self.bucket / self.key).exists())
        def place(content):
            """Store an object at key, as if uploaded earlier with an unsafe content type."""
            (self.bucket / key).parent.mkdir(parents=True, exist_ok=True)
            (self.bucket / key).write_bytes(content)
            metadata = Path(self.env["TEST_METADATA"]) / hashlib.sha256(key.encode()).hexdigest()
            metadata.write_text(json.dumps({"ContentType": "text/html", "CacheControl": "public,max-age=31536000,immutable"}))
        self.env["TEST_CONFLICT_PREFIX"] = key
        refused("all five attempts")
        del self.env["TEST_CONFLICT_PREFIX"]
        # Even successful S3 upload must not expose an entry if public delivery fails.
        self.env["RELEASE_ORIGIN"] = self.origin + "/missing"
        refused("404")
        self.env["RELEASE_ORIGIN"] = self.origin
        # A conflicting existing object must not be silently accepted or overwritten.
        place(b"wrong bytes")
        refused("differs from the submitted file")
        self.assertEqual((self.bucket / key).read_bytes(), b"wrong bytes")
        # Matching bytes with an unsafe content type are not a valid retry.
        place(body)
        refused("unexpected headers")

    def test_notes_failures_do_not_publish_catalog(self):
        notes = b"Reviewed notes"
        digest = hashlib.sha256(notes).hexdigest()
        key = f"docs/release-notes/{self.product}/v1.0.0/{digest}.txt"
        self.assert_upload_failures_block_catalog(
            key, notes, lambda: self.publish(self.entry(tag="release"), notes=notes, success=False))

    def test_gateway_compatibility_lifecycle(self):
        gateway_files = self.bucket / "docs/gateway-compatibility"
        if self.product == "interceptor_sandbox":
            self.publish(self.entry(), notes=None, gateway=self.gateway_file(), success=False)
            self.assertFalse(gateway_files.exists())
            self.assertFalse((self.bucket / self.key).exists())
            return
        invalid = [b"", b"not json", b"[]", b'{"schema_version":1,"prompts":["' + b"a" * 64 + b'"]}',
                   json.dumps({"schema_version": 2, "prompts": ["a" * 64], "tools": {}}).encode(),
                   json.dumps({"schema_version": 1, "prompts": [], "tools": {}}).encode(),
                   json.dumps({"schema_version": 1, "prompts": ["a" * 64, "a" * 64], "tools": {}}).encode(),
                   json.dumps({"schema_version": 1, "prompts": ["A" * 64], "tools": {}}).encode(),
                   json.dumps({"schema_version": 1, "prompts": ["a" * 64], "tools": {"x": ["b" * 64]}
                               if self.product == "attack_harness" else {}}).encode(),
                   self.gateway_file()[:-1] + b', "pad": "' + b" " * (1 << 20) + b'"}']
        for body in invalid:
            self.publish(self.entry(), notes=None, gateway=body, success=False)
        self.assertFalse(gateway_files.exists())
        self.assertFalse((self.bucket / self.key).exists())
        # The field is optional, and a candidate may change its file before promotion.
        first, second = self.gateway_file("a"), self.gateway_file("d")
        self.publish(self.entry(), notes=None, gateway=first)
        catalog = json.loads(self.get(self.key))
        field = catalog["releases"][0]["gateway_compatibility"]
        digest = hashlib.sha256(first).hexdigest()
        self.assertEqual(field, {"url": f"/docs/gateway-compatibility/{self.product}/v1.0.0/{digest}.json", "sha256": digest})
        self.assertEqual(self.get(field["url"].lstrip("/")), first)
        key = field["url"].lstrip("/")
        headers = json.loads((Path(self.env["TEST_METADATA"]) / hashlib.sha256(key.encode()).hexdigest()).read_text())
        self.assertEqual((headers["ContentType"], headers["CacheControl"]), ("application/json", "public,max-age=31536000,immutable"))
        # An entry naming a file is refused unless its bytes are submitted.
        self.publish(dict(self.entry(), gateway_compatibility=field), notes=None, success=False)
        self.publish(self.entry(), notes=None, gateway=second)
        candidate = self.get(self.key)
        # Promotion keeps the candidate's file; it cannot change or drop it.
        self.publish(self.entry(tag="release"), gateway=first, success=False)
        self.publish(self.entry(tag="release"), success=False)
        self.assertEqual(self.get(self.key), candidate)
        self.publish(self.entry(tag="release"), gateway=second)
        final = self.get(self.key)
        self.publish(self.entry(tag="release"), gateway=second)  # Identical retry.
        self.assertEqual(self.get(self.key), final)
        # A published file is never replaced with different bytes.
        self.publish(self.entry(tag="release"), gateway=first, success=False)
        self.assertEqual(self.get(self.key), final)
        # Dropping the field withdraws the release from the gateway; the file stays.
        published_key = json.loads(final)["releases"][0]["gateway_compatibility"]["url"].lstrip("/")
        self.publish(self.entry(tag="release"))
        withdrawn = json.loads(self.get(self.key))["releases"][0]
        self.assertNotIn("gateway_compatibility", withdrawn)
        self.assertEqual(withdrawn["tags"], ["release"])
        self.assertEqual(self.get(published_key), second)
        # A candidate published without a file may add one when promoted.
        self.publish(self.entry("v2.0.0", digest="b"), notes=None)
        self.publish(self.entry("v2.0.0", tag="release", digest="b"), gateway=first)
        self.assertIn("gateway_compatibility", json.loads(self.get(self.key))["releases"][0])

    def test_gateway_compatibility_failures_do_not_publish_catalog(self):
        if self.product == "interceptor_sandbox":
            return
        body = self.gateway_file()
        digest = hashlib.sha256(body).hexdigest()
        key = f"docs/gateway-compatibility/{self.product}/v1.0.0/{digest}.json"
        self.assert_upload_failures_block_catalog(
            key, body, lambda: self.publish(self.entry(), notes=None, gateway=body, success=False))

    def test_gateway_sample_lifecycle(self):
        gateway_files = self.bucket / "docs/gateway-compatibility"
        if self.product != "operator_sandbox":
            gateway = None if self.product == "interceptor_sandbox" else self.gateway_file()
            self.publish(self.entry(), notes=None, gateway=gateway, sample=self.gateway_sample(), success=False)
            self.assertFalse(gateway_files.exists())
            self.assertFalse((self.bucket / self.key).exists())
            return
        tool = [{"type": "function", "function": {"name": "run_command"}}]
        message = [{"role": "system", "content": "Probe"}]
        invalid = [b"", b"not json", b"[]", b"null",
                   json.dumps({"messages": [], "tools": tool}).encode(),
                   json.dumps({"messages": [{"role": "system", "content": [{"type": "text", "text": "Probe"}]}], "tools": tool}).encode(),
                   json.dumps({"messages": message, "tools": []}).encode(),
                   json.dumps({"messages": message, "tools": [{"type": "function"}]}).encode(),
                   json.dumps({"messages": message, "tools": tool, "pad": " " * (1 << 20)}).encode()]
        for body in invalid:
            self.publish(self.entry(), notes=None, gateway=self.gateway_file(), sample=body, success=False)
        # A sample needs its release's compatibility file.
        self.publish(self.entry(), notes=None, sample=self.gateway_sample(), success=False)
        self.assertFalse(gateway_files.exists())
        self.assertFalse((self.bucket / self.key).exists())
        # The field is optional, and a candidate may change its sample before promotion.
        gateway, first, second = self.gateway_file(), self.gateway_sample("a"), self.gateway_sample("d")
        self.publish(self.entry(), notes=None, gateway=gateway, sample=first)
        field = json.loads(self.get(self.key))["releases"][0]["gateway_sample"]
        digest = hashlib.sha256(first).hexdigest()
        self.assertEqual(field, {"url": f"/docs/gateway-compatibility/{self.product}/v1.0.0/{digest}.json", "sha256": digest})
        key = field["url"].lstrip("/")
        self.assertEqual(self.get(key), first)
        headers = json.loads((Path(self.env["TEST_METADATA"]) / hashlib.sha256(key.encode()).hexdigest()).read_text())
        self.assertEqual((headers["ContentType"], headers["CacheControl"]), ("application/json", "public,max-age=31536000,immutable"))
        # An entry naming a sample is refused unless its bytes are submitted.
        self.publish(dict(self.entry(), gateway_sample=field), notes=None, gateway=gateway, success=False)
        self.publish(self.entry(), notes=None, gateway=gateway, sample=second)
        candidate = self.get(self.key)
        # Promotion keeps the candidate's sample; it cannot change or drop it.
        self.publish(self.entry(tag="release"), gateway=gateway, sample=first, success=False)
        self.publish(self.entry(tag="release"), gateway=gateway, success=False)
        self.assertEqual(self.get(self.key), candidate)
        self.publish(self.entry(tag="release"), gateway=gateway, sample=second)
        final = self.get(self.key)
        self.publish(self.entry(tag="release"), gateway=gateway, sample=second)  # Identical retry.
        self.assertEqual(self.get(self.key), final)
        # A published sample is never replaced with different bytes.
        self.publish(self.entry(tag="release"), gateway=gateway, sample=first, success=False)
        self.assertEqual(self.get(self.key), final)
        # Withdrawing the release from the gateway drops both fields; the files stay.
        published = json.loads(final)["releases"][0]
        self.publish(self.entry(tag="release"), sample=second, success=False)
        self.publish(self.entry(tag="release"))
        withdrawn = json.loads(self.get(self.key))["releases"][0]
        self.assertNotIn("gateway_compatibility", withdrawn)
        self.assertNotIn("gateway_sample", withdrawn)
        self.assertEqual(self.get(published["gateway_sample"]["url"].lstrip("/")), second)
        # A candidate published without a sample may add one when promoted.
        self.publish(self.entry("v2.0.0", digest="b"), notes=None, gateway=gateway)
        self.publish(self.entry("v2.0.0", tag="release", digest="b"), gateway=gateway, sample=first)
        self.assertIn("gateway_sample", json.loads(self.get(self.key))["releases"][0])

    def test_gateway_sample_failures_do_not_publish_catalog(self):
        if self.product != "operator_sandbox":
            return
        body = self.gateway_sample()
        digest = hashlib.sha256(body).hexdigest()
        key = f"docs/gateway-compatibility/{self.product}/v1.0.0/{digest}.json"
        self.assert_upload_failures_block_catalog(
            key, body, lambda: self.publish(self.entry(), notes=None, gateway=self.gateway_file(), sample=body, success=False))

    def test_interceptor_contract_lifecycle(self):
        if self.product == "attack_harness":
            self.publish(dict(self.entry(), interceptor_contract_version="2.0.0"), success=False)
            return
        for invalid in [None, "", "2", "v2.0.0", "2.0.0-rc.1", "2.0.0\n"]:
            self.publish(dict(self.entry(), interceptor_contract_version=invalid), success=False)
        missing = self.entry()
        del missing["interceptor_contract_version"]
        self.publish(missing, success=False)
        self.assertFalse((self.bucket / self.key).exists())
        self.publish(self.entry())
        candidate = self.get(self.key)
        self.publish(dict(self.entry(tag="release"), interceptor_contract_version="2.1.0"), success=False)
        self.assertEqual(self.get(self.key), candidate)
        rebuilt = dict(self.entry(digest="b"), interceptor_contract_version="2.1.0")
        self.publish(rebuilt)
        self.publish(dict(rebuilt, tags=["release"]))
        final = self.get(self.key)
        published = json.loads(final)["releases"][0]
        self.assertEqual(published["interceptor_contract_version"], "2.1.0")
        self.assertEqual(published.get("contract_package_version"), self.entry().get("contract_package_version"))
        self.publish(dict(rebuilt, tags=["release"], interceptor_contract_version="2.0.0"), success=False)
        self.publish(rebuilt, success=False)
        self.assertEqual(self.get(self.key), final)

    def test_conflicting_writer_is_merged_instead_of_lost(self):
        self.publish(self.entry())
        concurrent = {"schema_version": 1, "product": self.product, "kind": self.kind,
                      "releases": [self.entry("v2.0.0", digest="b"), dict(self.entry(), latest=False)]}
        race = self.path / "race.json"
        race.write_text(json.dumps(concurrent))
        self.env["TEST_RACE_BODY"] = str(race)
        self.publish(self.entry(tag="release"))
        entries = json.loads(self.get(self.key))["releases"]
        self.assertEqual([e["version"] for e in entries], ["v2.0.0", "v1.0.0"])
        self.assertEqual(entries[1]["tags"], ["release"])

    def test_rejects_invalid_input_and_access_errors(self):
        self.publish(dict(self.entry(), image="ghcr.io/other/image:v1.0.0"), success=False)
        self.assertFalse((self.bucket / self.key).exists())
        self.env["TEST_ACCESS_DENIED"] = "1"
        self.publish(self.entry(), success=False)
        self.assertFalse((self.bucket / self.key).exists())

    def test_conflicts_are_bounded_and_promotion_cannot_change_image(self):
        self.publish(self.entry())
        before = self.get(self.key)
        self.publish(self.entry(tag="release", digest="b"), success=False)
        self.env["TEST_ALWAYS_CONFLICT"] = "1"
        result = self.publish(self.entry(tag="release"), success=False)
        self.assertIn("all five attempts", result.stderr)
        self.assertEqual(self.get(self.key), before)


class OperatorCatalogTests(CatalogTests):
    product = "operator_sandbox"
    kind = "github_release"


class InterceptorCatalogTests(CatalogTests):
    product = "interceptor_sandbox"
    kind = "github_release"
