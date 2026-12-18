//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/gatewayrelease"
	"github.com/intrusiveai/operator_sandbox/schemas"
)

func TestReleaseAndInstallRejectMissingSelections(t *testing.T) {
	for _, args := range [][]string{{"release", "check"}, {"release", "archive"}, {"install"}, {"install", "provision-linux", "--unexpected"}, {"release", "check", "--directory", "/a", "--archive", "/b"}} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), args, &out, &stderr); code != 2 {
			t.Fatalf("%v: %d %s", args, code, stderr.String())
		}
	}
}

func TestGatewayReleaseCommandsWriteNewFilesFromThisBinary(t *testing.T) {
	dir := t.TempDir()
	compatibility, sample, campaign, prompt := filepath.Join(dir, "gateway-compatibility.json"), filepath.Join(dir, "gateway-sample.json"), filepath.Join(dir, "campaign-sample.json"), filepath.Join(dir, "default-system-prompt.txt")
	if err := os.WriteFile(prompt, []byte("Conduct only authorized experiments.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := contracts.LoadProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		file string
		want func() ([]byte, error)
	}{
		{[]string{"release", "gateway-compatibility", "--output", compatibility}, compatibility, func() ([]byte, error) { return gatewayrelease.Compatibility(p) }},
		{[]string{"release", "gateway-sample", "--output", sample}, sample, gatewayrelease.Sample},
		{[]string{"release", "gateway-campaign-sample", "--harness-prompt", prompt, "--harness-version", "v0.1.0-candidate.7.1", "--output", campaign}, campaign, func() ([]byte, error) {
			return gatewayrelease.CampaignSample(p, "v"+operatorVersion, "v0.1.0-candidate.7.1", []byte("Conduct only authorized experiments.\n"))
		}},
	} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), c.args, &out, &stderr); code != 0 {
			t.Fatal(c.args, code, stderr.String())
		}
		written, err := os.ReadFile(c.file)
		want, wantErr := c.want()
		var result map[string]string
		if err != nil || wantErr != nil || !bytes.Equal(written, want) || json.Unmarshal(out.Bytes(), &result) != nil || result["sha256"] != hex.EncodeToString(sha256Sum(written)) {
			t.Fatal(c.args, err, wantErr, out.String())
		}
		// Never replace an existing file.
		out.Reset()
		stderr.Reset()
		if code := run(context.Background(), c.args, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), "file exists") {
			t.Fatal("replaced", c.file, code, stderr.String())
		}
	}
	for _, args := range [][]string{
		{"release", "gateway-compatibility"},
		{"release", "gateway-compatibility", "--output", filepath.Join(dir, "x"), "--harness-version", "v1.0.0"},
		{"release", "gateway-sample"},
		{"release", "gateway-sample", "--output", filepath.Join(dir, "y"), "--harness-prompt", prompt, "--harness-version", "v1.0.0"},
		{"release", "gateway-campaign-sample", "--output", filepath.Join(dir, "y"), "--harness-prompt", prompt},
	} {
		var out, stderr bytes.Buffer
		if code := run(context.Background(), args, &out, &stderr); code != 2 {
			t.Fatal(args, code)
		}
	}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"release", "gateway-campaign-sample", "--harness-prompt", prompt, "--harness-version", "latest", "--output", filepath.Join(dir, "z")}, &out, &stderr); code != 1 || !strings.Contains(stderr.String(), `release version "latest"`) {
		t.Fatal(code, stderr.String())
	}
}

func sha256Sum(raw []byte) []byte { sum := sha256.Sum256(raw); return sum[:] }
