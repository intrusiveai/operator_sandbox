//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPQCBundleIsCreatedWithoutAModelAndSubmits(t *testing.T) {
	dir, pin := installedContract(t)
	paths := configPaths(t)
	writeConfig(t, paths.ConfigFile, fmt.Sprintf("engine: {image: test}\ncontract: {directory: %q, version: %q, digest: %q}\n", dir, pin.Version, pin.Digest))
	env := t.TempDir()
	put := func(name, content string) string {
		t.Helper()
		file := filepath.Join(env, name)
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	call := func(want int, args ...string) (string, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := runWithDefaults(context.Background(), args, &out, &stderr, paths); code != want {
			t.Fatalf("got %d want %d: %s %s", code, want, out.String(), stderr.String())
		}
		return out.String(), stderr.String()
	}
	restricted := strings.ReplaceAll(strings.Replace(adminTarget, "delivery-example", "pqc-reference", 1), `"invoke"`, `"check-api"`)
	profile := put("target-profile.json", restricted)
	native, _ := filepath.Abs("../../schemas/fixtures/encryption-levels/pqc-reference-export.json")
	call(0, "capabilities", "export", "--native", native, "--target-profile", profile, "--output", filepath.Join(env, "capabilities.json"))
	requirements := put("requirements.json", `{"api_version":"operator.dev/pqc-requirements/v1alpha1","requirement":"enforced","interfaces":{"idle":{"exclude":"No client connects to it."}}}`)
	output := filepath.Join(env, "bundle")
	args := []string{"pqc-bundle", "create", "--requirements", requirements, "--environment", env, "--output", output}
	// A profile that forbids what the test needs is found now, not at launch.
	if _, stderr := call(1, args...); !strings.Contains(stderr, "evidence:transport_handshake (host_policy)") {
		t.Fatal(stderr)
	}
	put("target-profile.json", strings.Replace(restricted, `["target_output"]`, `["target_output","transport_handshake"]`, 1))
	if _, stderr := call(1, args...); !strings.Contains(stderr, "The target profile has no route that lets Operator change the encryption level of: ") {
		t.Fatal(stderr)
	}
	// One without restrictions permits everything in the environment.
	put("target-profile.json", `{"api_version":"operator.dev/target-profile/v1alpha1","id":"local","target_id":"pqc-reference","adapter":"interceptor/v1","allow_target_stop":false,"feedback":{"ceiling":"diagnostic","max_attempt_bytes":1048576},"operation_timeout_ms":30000}`)
	stdout, stderr := call(0, args...)
	var receipt pqcBundleReceipt
	if json.Unmarshal([]byte(stdout), &receipt) != nil || stderr != "" || receipt.TargetID != "pqc-reference" || !slices.Contains(receipt.Tested, "grpc-listener") || len(receipt.NotTested) != 2 || receipt.NotTested[1].Reason != "no levels declared" {
		t.Fatal(stdout, stderr)
	}
	call(0, "submit", "--bundle", receipt.BundleFile, "--environment", env, "--output", filepath.Join(env, "run"))
	// The bundle's directory holds what it was made for.
	call(0, "submit", "--bundle", receipt.BundleFile, "--output", filepath.Join(env, "run-alone"))
	alone := put("alone.json", string(readFile(t, receipt.BundleFile)))
	if err := os.Rename(filepath.Join(env, "capabilities.json"), filepath.Join(env, "elsewhere.json")); err != nil {
		t.Fatal(err)
	}
	if _, stderr := call(1, "submit", "--bundle", alone, "--output", filepath.Join(env, "run-lost")); !strings.Contains(stderr, "name them with --capabilities or --environment") {
		t.Fatal(stderr)
	}
	if err := os.Rename(filepath.Join(env, "elsewhere.json"), filepath.Join(env, "capabilities.json")); err != nil {
		t.Fatal(err)
	}
	call(1, args...) // An existing output directory is never changed.
	call(2, "pqc-bundle", "create", "--requirements", requirements, "--output", output)

	// Nothing is written when the requirements cannot be tested.
	put("requirements.json", `{"api_version":"operator.dev/pqc-requirements/v1alpha1","requirement":"enforced","interfaces":{"orders":{"exclude":"x"}}}`)
	args[len(args)-1] = filepath.Join(env, "refused")
	if _, stderr = call(1, args...); !strings.Contains(stderr, `the environment has no interface "orders"`) {
		t.Fatal(stderr)
	}
	if _, err := os.Stat(args[len(args)-1]); !os.IsNotExist(err) {
		t.Fatal(err)
	}

	// A bundle edited by hand passes the same checks.
	raw, err := os.ReadFile(receipt.BundleFile)
	if err != nil {
		t.Fatal(err)
	}
	var bundle map[string]any
	if err = json.Unmarshal(raw, &bundle); err != nil {
		t.Fatal(err)
	}
	test := bundle["scenarios"].([]any)[0].(map[string]any)["pqc"].(map[string]any)
	test["levels"] = slices.DeleteFunc(test["levels"].([]any), func(v any) bool { return v == "tls12" })
	raw, _ = json.Marshal(bundle)
	edited := put("edited.json", string(raw))
	if _, stderr = call(1, "submit", "--bundle", edited, "--environment", env, "--output", filepath.Join(env, "edited-run")); !strings.Contains(stderr, "leaves out") || !strings.Contains(stderr, "tls12") {
		t.Fatal(stderr)
	}
}
