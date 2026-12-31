//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
	"github.com/intrusiveai/operator_sandbox/internal/targetprofile"
	"github.com/intrusiveai/operator_sandbox/internal/workerjob"
)

const applicationImage = "payments-api@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func standInInterceptor(t *testing.T) string {
	t.Helper()
	name, err := filepath.Abs("../../internal/interceptorcli/testdata/interceptor")
	if err != nil {
		t.Fatal(err)
	}
	return name
}

type blueprintFixture struct {
	*reviewFixture
	dockerCalls string
}

// newBlueprint adds the programs the task uses and a summary of the same source.
func newBlueprint(t *testing.T) *blueprintFixture {
	t.Helper()
	b := &blueprintFixture{reviewFixture: newReview(t)}
	b.task = "environment-blueprint"
	dir := t.TempDir()
	b.dockerCalls = filepath.Join(dir, "calls")
	docker := filepath.Join(dir, "docker")
	script := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %q
case "$*" in *%s) ;; *) echo "Error: No such image: x" >&2; exit 1 ;; esac
echo '{"id": "sha256:%s", "os": "linux", "architecture": "arm64", "config": {"Env": ["PATH=/usr/bin", "DB_PASSWORD=correct-horse"], "Cmd": ["serve"], "WorkingDir": "/app"}}'
`, b.dockerCalls, applicationImage[len("payments-api@"):], strings.Repeat("a", 64))
	if err := os.WriteFile(docker, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	config := string(readFile(t, b.paths.ConfigFile))
	writeConfig(t, b.paths.ConfigFile, config+fmt.Sprintf("docker: {executable: %q}\ninterceptor: {executable: %q}\n", docker, standInInterceptor(t)))
	b.summarize(t)
	return b
}

func (b *blueprintFixture) run(change ...string) (code int, receipt taskReceipt, stdout, stderr string) {
	args := map[string]string{"--architecture": b.architecture, "--source": b.source, "--image": applicationImage, "--output": b.output}
	for i := 0; i+1 < len(change); i += 2 {
		args[change[i]] = change[i+1]
	}
	list := []string{"environment-blueprint"}
	for name, value := range args {
		if value != "" {
			list = append(list, name, value)
		}
	}
	var out, diagnostic bytes.Buffer
	code = generateCommandWith(context.Background(), list, &out, &diagnostic, b.paths, b.deps)
	_ = json.Unmarshal(out.Bytes(), &receipt)
	return code, receipt, out.String(), diagnostic.String()
}

// environment is an administrator's environment directory for the delivery example.
func environment(t *testing.T, paths hostconfig.Paths) string {
	t.Helper()
	env := t.TempDir()
	profile := filepath.Join(env, "target-profile.json")
	if err := os.WriteFile(profile, []byte(adminTarget), 0600); err != nil {
		t.Fatal(err)
	}
	native, _ := filepath.Abs("../../schemas/fixtures/capability-chain/interceptor-export.json")
	var out, stderr bytes.Buffer
	if code := runWithDefaults(context.Background(), []string{"capabilities", "export", "--native", native, "--target-profile", profile, "--output", filepath.Join(env, "capabilities.json")}, &out, &stderr, paths); code != 0 {
		t.Fatal(stderr.String())
	}
	return env
}

func (r *reviewFixture) generate(args ...string) (code int, receipt taskReceipt, stdout, stderr string) {
	var out, diagnostic bytes.Buffer
	code = generateCommandWith(context.Background(), append([]string{r.task, "--output", r.output}, args...), &out, &diagnostic, r.paths, r.deps)
	_ = json.Unmarshal(out.Bytes(), &receipt)
	return code, receipt, out.String(), diagnostic.String()
}

func TestGenerateTemplateNeedsOnlyADescription(t *testing.T) {
	r := newReview(t)
	r.task = "scenario-template"
	intent := filepath.Join(t.TempDir(), "intent.md")
	if err := os.WriteFile(intent, []byte("Can a customer read the orders of another?\nPassword: never shown\nTest key "+"AKIA"+"Z7QK3MPL5XWT2RVB\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, receipt, _, stderr := r.generate("--intent", intent)
	if code != 0 || len(receipt.Inputs) != 1 || receipt.Inputs[0].Role != "intent" || receipt.Inputs[0].Digest != contracts.RawDigest(readFile(t, intent)) || len(receipt.Masked) != 1 || receipt.Masked[0].Path != "intent" {
		t.Fatal(code, receipt, stderr)
	}
	kept := string(readFile(t, filepath.Join(saved(t, r.paths.StateRoot)[0], "material-intent")))
	if strings.Contains(kept, "Z7QK3MPL5XWT2RVB") || !strings.Contains(kept, "Password: never shown") {
		t.Fatal(kept)
	}
	for _, args := range [][]string{{}, {"--intent", filepath.Join(r.source, "none")}, {"--intent", filepath.Join(r.source, "logo.png")}, {"--intent", intent, "--source", r.source}} {
		r.output = filepath.Join(t.TempDir(), "again")
		if code, _, stdout, stderr := r.generate(args...); code != 2 || stdout != "" || stderr == "" {
			t.Fatal(args, code, stderr)
		}
	}
	if r.started != 1 {
		t.Fatal(r.started)
	}
}

func TestGenerateBundleUsesThePublicExport(t *testing.T) {
	r := newReview(t)
	r.task = "scenario-bundle"
	env := environment(t, r.paths)
	template, _ := filepath.Abs("../../internal/modes/guides/scenario-template.json")
	code, receipt, _, stderr := r.generate("--template", template, "--environment", env)
	if code != 0 || len(receipt.Inputs) != 3 || receipt.Inputs[0].Role != "template" || receipt.Inputs[1].Role != "capabilities" || receipt.Inputs[1].Name != "delivery-example" || receipt.Inputs[1].Digest != contracts.RawDigest(readFile(t, filepath.Join(env, "capabilities.json"))) {
		t.Fatal(code, receipt.Inputs, stderr)
	}
	profile, err := targetprofile.Load(filepath.Join(env, "target-profile.json"))
	if err != nil || receipt.Inputs[2].Role != "target-profile" || receipt.Inputs[2].Name != profile.Settings().ID || receipt.Inputs[2].Digest != profile.Digest() {
		t.Fatal(receipt.Inputs, err)
	}
	r.output = filepath.Join(t.TempDir(), "again")
	other := filepath.Join(t.TempDir(), "template.json")
	if err := os.WriteFile(other, bytes.Replace(readFile(t, template), []byte("a tool that"), []byte("service:x that"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args []string
		says string
	}{
		"no target":          {[]string{"--template", template}, "usage: operatorctl generate scenario-bundle"},
		"two targets":        {[]string{"--template", template, "--environment", env, "--capabilities", env}, "usage: operatorctl generate scenario-bundle"},
		"no template":        {[]string{"--environment", env}, "usage: operatorctl generate scenario-bundle"},
		"template of target": {[]string{"--template", other, "--environment", env}, "say what is needed in plain words"},
		"not a threat model": {[]string{"--template", template, "--environment", env, "--threat-model", template}, "operatorctl review threat-model"},
		"not an environment": {[]string{"--template", template, "--environment", r.source}, "cannot load target profile"},
	} {
		if code, _, stdout, stderr := r.generate(c.args...); code != 2 || stdout != "" || !strings.Contains(stderr, c.says) {
			t.Fatal(name, code, stderr)
		}
	}
	// A need that nothing meets is the campaign's own answer, and the command fails.
	r.outcome.Files, r.outcome.Stopped, r.outcome.Outcome = []reporting.Output{}, "Required scenario x cannot be tested", modes.Outcome{Failure: "Required scenario x cannot be tested", Gaps: []string{}, Needs: []modes.Need{{Scenario: "x", Need: "a tool", Capabilities: []string{}, Explanation: "None."}}}
	code, receipt, stdout, stderr := r.generate("--template", template, "--environment", env)
	if code != 1 || receipt.Status != "failed" || receipt.Failure != r.outcome.Stopped || len(receipt.Needs) != 1 || !strings.Contains(stderr, r.outcome.Stopped) {
		t.Fatal(code, stdout, stderr)
	}
}

// One command makes the blueprint and then the bundle, as two campaigns with a receipt
// each. The capabilities come from the blueprint, and nobody handles them.
func TestGenerateBlueprintAndBundle(t *testing.T) {
	b := newBlueprint(t)
	config := string(readFile(t, b.paths.ConfigFile))
	profile := filepath.Join(t.TempDir(), "target-profile.json")
	if err := os.WriteFile(profile, []byte(adminTarget), 0600); err != nil {
		t.Fatal(err)
	}
	template, _ := filepath.Abs("../../internal/modes/guides/scenario-template.json")
	blueprint, bundle := b.output, filepath.Join(t.TempDir(), "bundle")
	made := func(name, text string) reporting.Output {
		return reporting.Output{Name: name, Bytes: int64(len(text)), Digest: contracts.RawDigest([]byte(text)), Content: []byte(text)}
	}
	tasks, campaign := []string{}, b.deps.run
	var bundleErr error
	b.deps.run = func(ctx context.Context, root, id, digest string) (workerjob.Result, error) {
		b.task, b.output, b.outcome.Files, b.runErr = "environment-blueprint", blueprint, []reporting.Output{made("environment.yaml", "seed: assets/a.json\n"), made("assets/a.json", "{}")}, nil
		if len(tasks) > 0 {
			b.task, b.output, b.outcome.Files, b.runErr = "scenario-bundle", bundle, []reporting.Output{made("scenario-bundle.json", "{}")}, bundleErr
		}
		tasks = append(tasks, b.task)
		return campaign(ctx, root, id, digest)
	}
	found := b.review(t, "vulnerability", `{"findings":[],"open_questions":[]}`)
	flags := []string{"--template", template, "--bundle-output", bundle, "--target-profile", profile, "--collection", "nightly", "--vulnerability", found}
	code, _, stdout, stderr := b.run(flags...)
	if code != 0 || strings.Join(tasks, " ") != "environment-blueprint scenario-bundle" {
		t.Fatal(code, tasks, stderr)
	}
	receipts := []taskReceipt{}
	for d := json.NewDecoder(strings.NewReader(stdout)); d.More(); {
		var receipt taskReceipt
		if err := d.Decode(&receipt); err != nil {
			t.Fatal(err)
		}
		receipts = append(receipts, receipt)
	}
	if len(receipts) != 2 || receipts[0].Mode != "artifact-generation" || receipts[0].Task != "environment-blueprint" || receipts[1].Mode != "artifact-generation" || receipts[1].Task != "scenario-bundle" || receipts[0].CampaignID == receipts[1].CampaignID {
		t.Fatal(stdout)
	}
	roles := func(r taskReceipt) string {
		out := []string{}
		for _, in := range r.Inputs {
			out = append(out, in.Role)
		}
		return strings.Join(out, " ")
	}
	// Both campaigns get the reviews and the template.
	if roles(receipts[0]) != "source architecture template vulnerability image" || roles(receipts[1]) != "template architecture vulnerability capabilities target-profile" || receipts[1].Inputs[3].Name != "delivery-example" {
		t.Fatal(stdout)
	}
	// This profile permits one operation and no injections: the model is told.
	restricted := false
	for _, name := range saved(t, b.paths.StateRoot) {
		raw, err := os.ReadFile(filepath.Join(name, "material-restrictions"))
		restricted = restricted || err == nil && bytes.Contains(raw, []byte("action:injection:"))
	}
	if !restricted {
		t.Fatal("the target profile's restrictions were not given to the bundle campaign")
	}

	// If the bundle fails, the finished blueprint stays.
	tasks, bundleErr = tasks[:0], errors.New("no model")
	blueprint, bundle = filepath.Join(t.TempDir(), "blueprint"), filepath.Join(t.TempDir(), "bundle")
	b.output, flags[3] = blueprint, bundle
	if code, _, _, stderr = b.run(append(flags, "--output", blueprint)...); code == 0 || !strings.Contains(stderr, "stays in "+blueprint) {
		t.Fatal(code, stderr)
	}
	if _, err := os.Stat(filepath.Join(blueprint, "environment.yaml")); err != nil {
		t.Fatal(err)
	}

	// What would stop the bundle is found before the blueprint campaign.
	tasks = tasks[:0]
	b.output = filepath.Join(t.TempDir(), "blueprint")
	for name, c := range map[string]struct {
		change []string
		says   string
	}{
		"no template":     {[]string{"--template", ""}, "usage: operatorctl generate environment-blueprint"},
		"no bundle":       {[]string{"--bundle-output", ""}, "usage: operatorctl generate environment-blueprint"},
		"another review":  {[]string{"--threat-model", found}, "cannot use the threat model"},
		"bad template":    {[]string{"--template", profile}, "cannot use the scenario template"},
		"no profile":      {[]string{"--target-profile", ""}, "name one with --target-profile"},
		"same directory":  {[]string{"--bundle-output", b.output}, "must be another directory than --output"},
		"holds the other": {[]string{"--bundle-output", filepath.Dir(b.output)}, "must be another directory than --output"},
		"not empty":       {[]string{"--bundle-output", b.source}, "--bundle-output: "},
	} {
		flags := append(append([]string{}, flags...), "--output", b.output, "--bundle-output", filepath.Join(t.TempDir(), "bundle"))
		if code, _, stdout, stderr := b.run(append(flags, c.change...)...); code != 2 || stdout != "" || len(tasks) != 0 || !strings.Contains(stderr, c.says) {
			t.Fatal(name, code, tasks, stderr)
		}
	}

	// A bundle can also be made from a blueprint that exists.
	r := *b.reviewFixture
	r.task, r.output, r.runErr = "scenario-bundle", filepath.Join(t.TempDir(), "again"), nil
	r.deps.run = campaign
	b.task, b.output, b.runErr = r.task, r.output, nil
	if code, receipt, _, stderr := r.generate("--template", template, "--blueprint", blueprint, "--target-profile", profile); code != 0 || receipt.Inputs[1].Name != "delivery-example" {
		t.Fatal(code, stderr)
	}
	writeConfig(t, b.paths.ConfigFile, strings.Replace(config, standInInterceptor(t), "/nonexistent/interceptor", 1))
	r.output = filepath.Join(t.TempDir(), "none")
	if code, _, _, stderr := r.generate("--template", template, "--blueprint", blueprint, "--target-profile", profile); code != 2 || !strings.Contains(stderr, "set interceptor.executable in the Operator configuration") {
		t.Fatal(code, stderr)
	}
}

func TestGenerateBlueprintSaysWhatItWasMadeFrom(t *testing.T) {
	b := newBlueprint(t)
	b.outcome.Verification = "validated"
	b.outcome.Dependencies = []modes.Dependency{{ID: "db", Name: "Orders", Result: "unsupported", Effect: "No orders."}}
	code, receipt, stdout, stderr := b.run("--collection", "nightly")
	if code != 0 {
		t.Fatal(code, stderr)
	}
	if receipt.Mode != "artifact-generation" || receipt.Task != "environment-blueprint" || receipt.Verification != "validated" || receipt.Versions.Interceptor != "0.1.6" || len(receipt.Dependencies) != 1 || receipt.Dependencies[0].Result != "unsupported" {
		t.Fatal(stdout)
	}
	if in := receipt.Inputs; len(in) != 3 || in[0].Role != "source" || in[1].Role != "architecture" || in[2].Role != "image" || in[2].Name+"@"+in[2].Digest != applicationImage {
		t.Fatal(stdout)
	}
	if m := receipt.Masked; len(m) != 2 || m[0].Path != "app.py" || m[1].Path != "image setting DB_PASSWORD" || strings.Contains(stdout+stderr, "correct-horse") {
		t.Fatal(stdout)
	}
	if calls := string(readFile(t, b.dockerCalls)); strings.Count(calls, "\n") != 1 || !strings.Contains(calls, " image inspect ") {
		t.Fatal("Docker was asked for more than one inspection:", calls)
	}
	// Nothing kept with the campaign holds the image's secret.
	for _, name := range saved(t, b.paths.StateRoot) {
		if raw := readFile(t, filepath.Join(name, "material-image")); bytes.Contains(raw, []byte("correct-horse")) || !bytes.Contains(raw, []byte("[MASKED:password:")) {
			t.Fatal(string(raw))
		}
	}
}

func TestGenerateBlueprintRefusesInputsBeforeStarting(t *testing.T) {
	b := newBlueprint(t)
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "app.py"), []byte("changed = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change []string
		says   string
	}{
		"no summary":       {[]string{"--architecture", ""}, "usage: operatorctl generate environment-blueprint"},
		"no image":         {[]string{"--image", ""}, "usage: operatorctl generate environment-blueprint"},
		"summary missing":  {[]string{"--architecture", filepath.Join(other, "none.json")}, "none.json"},
		"another document": {[]string{"--architecture", b.paths.ConfigFile}, "cannot use the architecture summary"},
		"other source":     {[]string{"--source", other}, "the architecture summary was made from different source: it names sha256:"},
		"tag, not hash":    {[]string{"--image", "payments-api:latest"}, "NAME@sha256:HASH"},
		"image not local":  {[]string{"--image", strings.Replace(applicationImage, "0123", "9123", 1)}, "is not in the local Docker store"},
	} {
		code, _, stdout, stderr := b.run(c.change...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, c.says) {
			t.Fatal(name, code, stdout, stderr)
		}
	}
	config := string(readFile(t, b.paths.ConfigFile))
	writeConfig(t, b.paths.ConfigFile, strings.Replace(config, standInInterceptor(t), "/nonexistent/interceptor", 1))
	if code, _, _, stderr := b.run(); code != 2 || !strings.Contains(stderr, "set interceptor.executable in the Operator configuration") {
		t.Fatal(code, stderr)
	}
	if left := saved(t, b.paths.StateRoot); b.started != 0 || len(left) != 0 {
		t.Fatal(b.started, left)
	}
	if _, err := os.Stat(b.output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := generateCommandWith(context.Background(), []string{"future"}, &stdout, &stderr, b.paths, b.deps); code != 2 || !strings.Contains(stderr.String(), "generate environment-blueprint") {
		t.Fatal(code, stderr.String())
	}
}
