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
	profile := put("target-profile.json", strings.ReplaceAll(strings.Replace(adminTarget, "delivery-example", "pqc-reference", 1), `"invoke"`, `"check-api"`))
	native, _ := filepath.Abs("../../schemas/fixtures/encryption-levels/pqc-reference-export.json")
	call(0, "capabilities", "export", "--native", native, "--target-profile", profile, "--output", filepath.Join(env, "capabilities.json"))
	requirements := put("requirements.json", `{"api_version":"operator.dev/pqc-requirements/v1alpha1","requirement":"enforced","interfaces":{"idle":{"exclude":"No client connects to it."}}}`)
	output := filepath.Join(env, "bundle")
	args := []string{"pqc-bundle", "create", "--requirements", requirements, "--environment", env, "--output", output}
	stdout, stderr := call(0, args...)
	var receipt pqcBundleReceipt
	if json.Unmarshal([]byte(stdout), &receipt) != nil || stderr != "" || receipt.TargetID != "pqc-reference" || !slices.Contains(receipt.Tested, "grpc-listener") || len(receipt.NotTested) != 2 || receipt.NotTested[1].Reason != "no levels declared" {
		t.Fatal(stdout, stderr)
	}
	call(0, "submit", "--bundle", receipt.BundleFile, "--environment", env, "--output", filepath.Join(env, "run"))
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
