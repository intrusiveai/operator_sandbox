//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/targetprofile"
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
	if json.Unmarshal([]byte(stdout), &receipt) != nil || !strings.Contains(stderr, "Wrote 3 files and receipt.json to "+output) || receipt.TargetID != "pqc-reference" || !slices.Contains(receipt.Tested, "grpc-listener") || len(receipt.NotTested) != 2 || receipt.NotTested[1].Reason != "no levels declared" {
		t.Fatal(stdout, stderr)
	}
	saved := filepath.Join(output, bundleFile)
	if !bytes.Equal(readFile(t, filepath.Join(output, receiptFile)), []byte(stdout)) || len(receipt.Outputs) != 3 || receipt.Outputs[0].Name != bundleFile {
		t.Fatal("the printed and the saved receipt differ", stdout)
	}
	for _, f := range receipt.Outputs {
		if raw := readFile(t, filepath.Join(output, f.Name)); f.Digest != contracts.RawDigest(raw) || f.Bytes != int64(len(raw)) {
			t.Error(f)
		}
	}
	used, err := targetprofile.Load(profile)
	if err != nil || !reflect.DeepEqual(receipt.Inputs, []inputReceipt{{Role: "requirements", Digest: contracts.RawDigest(readFile(t, requirements))}, {Role: "capabilities", Name: "pqc-reference", Digest: contracts.RawDigest(readFile(t, filepath.Join(env, "capabilities.json")))}, {Role: "target-profile", Name: "local", Digest: used.Digest()}}) {
		t.Fatal(receipt.Inputs, err)
	}
	call(0, "submit", "--bundle", saved, "--environment", env, "--output", filepath.Join(env, "run"))
	// The bundle's directory holds what it was made for.
	call(0, "submit", "--bundle", saved, "--output", filepath.Join(env, "run-alone"))
	alone := put("alone.json", string(readFile(t, saved)))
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
	raw, err := os.ReadFile(saved)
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

// With a blueprint and a cryptography review, the receipt says what is known about each
// of the application's connections. The test itself stays the same.
func TestPQCBundleListsTheConnectionsOfAReview(t *testing.T) {
	r := newReview(t)
	r.summarize(t)
	config := string(readFile(t, r.paths.ConfigFile))
	writeConfig(t, r.paths.ConfigFile, config+fmt.Sprintf("interceptor: {executable: %q}\n", standInInterceptor(t)))
	dir := t.TempDir()
	put := func(name, text string) string {
		t.Helper()
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		return file
	}
	review := r.review(t, "cryptography", `{"connections":[],"uses":[],"open_questions":[]}`)
	blueprint := filepath.Dir(put("blueprint/environment.yaml", "# PQC\nseed: assets/a.json\n"))
	put("blueprint/assets/a.json", "{}")
	profile := put("target-profile.json", `{"api_version":"operator.dev/target-profile/v1alpha1","id":"local","target_id":"pqc-reference","adapter":"interceptor/v1","allow_target_stop":false,"feedback":{"ceiling":"black-box","max_attempt_bytes":1048576},"operation_timeout_ms":30000}`)
	requirements := put("requirements.json", `{"api_version":"operator.dev/pqc-requirements/v1alpha1","requirement":"compatible"}`)
	create := func(output string, more ...string) (int, string, string) {
		var out, stderr bytes.Buffer
		args := append([]string{"pqc-bundle", "create", "--requirements", requirements, "--target-profile", profile, "--output", filepath.Join(dir, output)}, more...)
		code := runWithDefaults(context.Background(), args, &out, &stderr, r.paths)
		return code, out.String(), stderr.String()
	}
	if code, _, stderr := create("plain", "--blueprint", blueprint); code != 0 {
		t.Fatal(stderr)
	}
	if code, _, stderr := create("lost", "--blueprint", blueprint, "--cryptography", review); code != 1 || !strings.Contains(stderr, "the blueprint's receipt") {
		t.Fatal(code, stderr)
	}
	put("blueprint/receipt.json", `{"schema_version":"operator.dev/task-receipt/v1alpha1","campaign_id":"c","mode":"artifact-generation","task":"environment-blueprint","status":"finished","created_at":"2026-12-28T00:00:00Z","outputs":[],"inputs":[],"versions":{"operator":"0.1.6"},"masked":[],"skipped":[],"gaps":[]}`)
	code, stdout, stderr := create("reviewed", "--blueprint", blueprint, "--cryptography", review)
	var receipt pqcBundleReceipt
	if code != 0 || json.Unmarshal([]byte(stdout), &receipt) != nil || len(receipt.Tested) == 0 || len(receipt.Inputs) != 4 || receipt.Inputs[1].Role != "cryptography" || receipt.Inputs[1].Digest != contracts.RawDigest(readFile(t, review)) {
		t.Fatal(code, stdout, stderr)
	}
	if !bytes.Equal(readFile(t, filepath.Join(dir, "plain", "scenario-bundle.json")), readFile(t, filepath.Join(dir, "reviewed", bundleFile))) {
		t.Fatal("the review changed the test")
	}
	if code, _, stderr := create("none", "--environment", dir, "--target-profile", "", "--cryptography", review); code != 2 || !strings.Contains(stderr, "--cryptography needs --blueprint") {
		t.Fatal(code, stderr)
	}
}
