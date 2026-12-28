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
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/hostrun"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/purge"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
	"github.com/intrusiveai/operator_sandbox/internal/source"
	"github.com/intrusiveai/operator_sandbox/internal/startrequest"
	"github.com/intrusiveai/operator_sandbox/internal/supervisor"
	"github.com/intrusiveai/operator_sandbox/internal/workerjob"
)

const bedrockProfile = `{"api_version":"operator.dev/model-provider-profile/v1alpha1","id":"test","provider":"bedrock-converse","codec_id":"bedrock-converse-text-tools-v1","model":"test-model","authentication":"workload-identity","region":"us-west-2","maximum_prompt_tokens":100000,"maximum_completion_tokens":1024,"maximum_response_bytes":1048576,"codec_options":{}}`

type reviewFixture struct {
	paths        hostconfig.Paths
	task         string
	source       string
	output       string
	architecture string
	deps         taskDependencies
	// What the campaign leaves behind.
	outcome reporting.TaskOutcome
	runErr  error
	started int
}

// newReview is an installation with no target profile and a real start: only the
// campaign itself is replaced.
func newReview(t *testing.T) *reviewFixture {
	t.Helper()
	dir, pin := installedContract(t)
	r := &reviewFixture{paths: configPaths(t), task: "architecture", source: t.TempDir(), output: filepath.Join(t.TempDir(), "review")}
	if err := os.Mkdir(r.paths.StateRoot, 0700); err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(t.TempDir(), "model.json")
	for name, text := range map[string]string{profile: bedrockProfile, filepath.Join(r.source, "app.py"): "PASSWORD = \"zq9Xk2vLmP4w\"\n", filepath.Join(r.source, "logo.png"): "\x89PNG\x00"} {
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(t, r.paths.ConfigFile, fmt.Sprintf("engine: {image: test}\nmodel: {profile_file: %q}\ncontract: {directory: %q, version: %q, digest: %q}\n", profile, dir, pin.Version, pin.Digest))
	file := func(name, kind, text string) reporting.Output {
		return reporting.Output{Name: name, Type: kind, Bytes: int64(len(text)), Digest: contracts.RawDigest([]byte(text)), Content: []byte(text)}
	}
	r.outcome = reporting.TaskOutcome{Manifest: campaign.RunManifest{CreatedAt: "2026-12-23T12:00:00Z", ImageDigest: contracts.RawDigest([]byte("image")), Contract: campaign.ContractPin{Version: "0.17.0"}}, Model: "test-model", OperatorVersion: "0.1.0", HarnessImage: "harness:0.1.0", Files: []reporting.Output{file("architecture.json", "application/json", "{\"purpose\":\"Support\"}\n")}, Outcome: modes.Outcome{Gaps: []string{"one gap"}}}
	r.deps = taskDependencies{freeze: freezeStart, run: func(_ context.Context, root, id, digest string) (workerjob.Result, error) {
		r.started++
		saved, err := startrequest.Read(root, id)
		if err != nil || saved.Digest != digest || saved.Request.Selection.Task != r.task || saved.Request.ExecutionMode != "foreground" {
			t.Error("the start was not saved first", saved, err)
		}
		if _, err = modes.LoadWork(context.Background(), saved.Request.Selection.RunDirectory, standInInterceptor(t)); err != nil {
			t.Error("the source was not saved first", err)
		}
		if found, _ := os.ReadDir(r.output); len(found) != 0 {
			t.Error("output appeared before the campaign ended")
		}
		result := workerjob.Result{Code: "execution_finished"}
		if r.runErr != nil {
			result.Code, result.Diagnostic = "preparation_failed", &hostrun.PreparationDiagnostic{Stage: "Docker client initialization", Message: r.runErr.Error()}
		}
		return result, r.runErr
	}, read: func(context.Context, string, string) (reporting.TaskOutcome, error) {
		if r.runErr != nil {
			return reporting.TaskOutcome{}, os.ErrNotExist
		}
		return r.outcome, nil
	}}
	return r
}

// summarize writes an architecture summary of the source.
func (r *reviewFixture) summarize(t *testing.T) {
	t.Helper()
	copied, err := source.Freeze(context.Background(), r.source, source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	task, _ := modes.TaskOf("architecture")
	w := &modes.Work{Task: task, Source: copied}
	lines, err := copied.Read("f1", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.Reads.Add(lines)
	doc := map[string]any{"purpose": map[string]any{"description": "Pays.", "basis": "confirmed", "sources": []any{map[string]any{"file": "f1", "first_line": 1, "last_line": 1}}}}
	for _, name := range []string{"startup", "settings", "interfaces", "dependencies", "data", "models_and_tools", "identities", "trust_boundaries", "open_questions"} {
		doc[name] = []any{}
	}
	raw, _ := json.Marshal(doc)
	result, err := w.Finish(context.Background(), []modes.Output{{Name: "architecture.json", Content: raw}})
	if err != nil {
		t.Fatal(err)
	}
	r.architecture = filepath.Join(t.TempDir(), "architecture.json")
	if err = os.WriteFile(r.architecture, result.Files[0].Content, 0600); err != nil {
		t.Fatal(err)
	}
}

// review writes the document of another review of the same source.
func (r *reviewFixture) review(t *testing.T, id, text string) string {
	t.Helper()
	copied, err := source.Freeze(context.Background(), r.source, source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	task, err := modes.TaskOf(id)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := modes.ReviewMaterial("architecture", readFile(t, r.architecture), copied)
	if err != nil {
		t.Fatal(err)
	}
	result, err := (&modes.Work{Task: task, Source: copied, Materials: []modes.Material{summary}}).Finish(context.Background(), []modes.Output{{Name: id + ".json", Content: []byte(text)}})
	if err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(t.TempDir(), id+".json")
	if err = os.WriteFile(name, result.Files[0].Content, 0600); err != nil {
		t.Fatal(err)
	}
	return name
}

func (r *reviewFixture) run(args ...string) (code int, receipt taskReceipt, stdout, stderr string) {
	var out, diagnostic bytes.Buffer
	code = reviewCommandWith(context.Background(), append([]string{r.task, "--source", r.source, "--output", r.output}, args...), &out, &diagnostic, r.paths, r.deps)
	_ = json.Unmarshal(out.Bytes(), &receipt)
	return code, receipt, out.String(), diagnostic.String()
}

func saved(t *testing.T, root string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(root, "tasks", "*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestReviewWritesItsFilesAndReceipt(t *testing.T) {
	r := newReview(t)
	code, receipt, stdout, stderr := r.run("--collection", "nightly", "--print")
	if code != 0 {
		t.Fatal(code, stderr)
	}
	written, err := os.ReadFile(filepath.Join(r.output, receiptFile))
	if err != nil || string(written) != stdout {
		t.Fatal("standard output is not the receipt", err, stdout)
	}
	if receipt.Status != "finished" || receipt.Collection != "nightly" || receipt.Mode != "code-review" || receipt.Task != "architecture" || receipt.CreatedAt != "2026-12-23T12:00:00Z" || receipt.Model != "test-model" || receipt.Versions != (versionsReceipt{Operator: "0.1.0", Contract: "0.17.0", HarnessImage: "harness:0.1.0", HarnessDigest: contracts.RawDigest([]byte("image"))}) || len(receipt.Gaps) != 1 {
		t.Fatal(stdout)
	}
	if len(receipt.Inputs) != 1 || receipt.Inputs[0].Role != "source" || len(receipt.Masked) != 1 || receipt.Masked[0].Path != "app.py" || receipt.Masked[0].Line != 1 || len(receipt.Skipped) != 1 || receipt.Skipped[0].Path != "logo.png" {
		t.Fatal(stdout)
	}
	for _, o := range receipt.Outputs {
		raw, err := os.ReadFile(filepath.Join(r.output, o.Name))
		if err != nil || contracts.RawDigest(raw) != o.Digest || int64(len(raw)) != o.Bytes {
			t.Fatal(o, err)
		}
	}
	if len(receipt.Outputs) != 1 || !strings.Contains(stderr, "--- architecture.json ---\n{\"purpose\":\"Support\"}") || strings.Contains(stdout+stderr, "zq9Xk2vLmP4w") {
		t.Fatal(stdout, stderr)
	}
	// Purge removes the frozen source with the campaign, and not the output.
	if len(saved(t, r.paths.StateRoot)) != 1 {
		t.Fatal("the source copy was not kept with the campaign")
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	services, err := supervisor.New(executable)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := purge.Run(context.Background(), r.paths.StateRoot, purge.Selection{CampaignID: receipt.CampaignID}, nil, services); err != nil || out.Status != "complete" {
		t.Fatal(out, err)
	}
	if left := saved(t, r.paths.StateRoot); len(left) != 0 {
		t.Fatal(left)
	}
	if again, err := os.ReadFile(filepath.Join(r.output, receiptFile)); err != nil || !bytes.Equal(again, written) {
		t.Fatal("purge changed the output directory", err)
	}
}

func TestPurgingEverythingRemovesACopyWithoutAStart(t *testing.T) {
	r := newReview(t)
	left := modes.TaskDirectory(r.paths.StateRoot, "campaign-interrupted")
	if err := errors.Join(modes.CreateTaskFolder(r.paths.StateRoot), os.Mkdir(left, 0700)); err != nil {
		t.Fatal(err)
	}
	if out, err := purge.Run(context.Background(), r.paths.StateRoot, purge.Selection{All: true}, nil, nil); err != nil || out.Status != "complete" {
		t.Fatal(out, err)
	}
	if found := saved(t, r.paths.StateRoot); len(found) != 0 {
		t.Fatal(found)
	}
}

func TestReviewWithoutFilesNamesTheCause(t *testing.T) {
	limit := "Harness stopped: model-turn-limit (observed 300; configured limit 300)."
	for _, cause := range []string{limit, "Docker is not running"} {
		r := newReview(t)
		if cause == limit {
			r.outcome.Files, r.outcome.Gaps, r.outcome.Stopped = []reporting.Output{}, []string{}, cause
		} else {
			r.runErr = errors.New(cause)
		}
		code, receipt, stdout, stderr := r.run()
		if code != 1 || receipt.Status != "failed" || receipt.Failure != cause || !strings.Contains(stderr, cause) || receipt.CampaignID == "" || len(receipt.Outputs) != 0 {
			t.Fatal(code, stdout, stderr)
		}
		if _, err := os.Stat(r.output); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("a failed review left an output directory", err)
		}
	}
}

func TestReviewKeepsFilesItCannotWrite(t *testing.T) {
	r := newReview(t)
	read := r.deps.read
	r.deps.read = func(ctx context.Context, root, id string) (reporting.TaskOutcome, error) {
		if err := os.WriteFile(filepath.Join(r.output, "taken"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		return read(ctx, root, id)
	}
	code, receipt, stdout, stderr := r.run()
	if code != 1 || receipt.Status != "failed" || !strings.Contains(stderr, "operatorctl export --campaign "+receipt.CampaignID) {
		t.Fatal(code, stdout, stderr)
	}
	if found, _ := os.ReadDir(r.output); len(found) != 1 {
		t.Fatal(found)
	}
}

// The other reviews start from an architecture summary of the same source.
func TestReviewsStartFromTheSummary(t *testing.T) {
	for _, task := range []string{"threat-model", "cryptography", "vulnerability"} {
		r := newReview(t)
		r.task = task
		if code, _, stdout, stderr := r.run(); code != 2 || stdout != "" || !strings.Contains(stderr, "also needs --architecture FILE") {
			t.Fatal(task, code, stderr)
		}
		r.summarize(t)
		code, receipt, _, stderr := r.run("--architecture", r.architecture)
		if code != 0 || receipt.Task != task || len(receipt.Inputs) != 2 || receipt.Inputs[1].Role != "architecture" || receipt.Inputs[1].Digest != contracts.RawDigest(readFile(t, r.architecture)) {
			t.Fatal(task, code, receipt.Inputs, stderr)
		}
		if !bytes.Contains(readFile(t, filepath.Join(saved(t, r.paths.StateRoot)[0], "material-architecture")), []byte("Pays.")) {
			t.Fatal(task, "the campaign was not given the summary")
		}
	}
	r := newReview(t)
	r.task = "threat-model"
	r.summarize(t)
	if err := os.WriteFile(filepath.Join(r.source, "app.py"), []byte("changed = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, _, stderr := r.run("--architecture", r.architecture); code != 2 || strings.Count(stderr, "sha256:") != 2 || r.started != 0 {
		t.Fatal(code, stderr)
	}
	r.task = "architecture"
	if code, _, _, stderr := r.run("--architecture", r.architecture); code != 2 || !strings.Contains(stderr, "not defined: -architecture") {
		t.Fatal(code, stderr)
	}
}

// What the customer says goes with the campaign, masked like the source it is about.
func TestReviewTakesTheCustomersContext(t *testing.T) {
	for _, task := range []string{"architecture", "vulnerability"} {
		r := newReview(t)
		r.task = task
		said := "The gateway checks tenants.\nIt uses postgres://app:zq9Xk2vLmP4w@db/pay, and reports have password = \"Wq7Rt3nBv8Kd\".\n"
		file := filepath.Join(t.TempDir(), "context.md")
		if err := os.WriteFile(file, []byte(said), 0600); err != nil {
			t.Fatal(err)
		}
		args := []string{"--context", file}
		if task != "architecture" {
			r.summarize(t)
			args = append(args, "--architecture", r.architecture)
		}
		code, receipt, stdout, stderr := r.run(args...)
		if code != 0 || len(receipt.Inputs) != len(args)/2+1 || receipt.Inputs[1].Role != "context" || receipt.Inputs[1].Digest != contracts.RawDigest([]byte(said)) {
			t.Fatal(task, code, stdout, stderr)
		}
		given := string(readFile(t, filepath.Join(saved(t, r.paths.StateRoot)[0], "material-customer-context")))
		if !strings.HasPrefix(given, "The gateway checks tenants.") || strings.Contains(given+stdout+stderr, "zq9Xk2vLmP4w") || strings.Contains(given+stdout+stderr, "Wq7Rt3nBv8Kd") {
			t.Fatal(task, given)
		}
		// The password in the source has the same number here; another secret has another.
		if len(receipt.Masked) != 3 || receipt.Masked[0].Path != "app.py" || receipt.Masked[1].Path != "context" || receipt.Masked[1].Line != 2 || receipt.Masked[1].Number != receipt.Masked[0].Number || receipt.Masked[2].Number == receipt.Masked[0].Number {
			t.Fatal(task, receipt.Masked, given)
		}
	}
	for name, content := range map[string]string{"empty": " \n", "UTF-8": "\xff\xfe"} {
		r := newReview(t)
		file := filepath.Join(t.TempDir(), "context.md")
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if code, _, _, stderr := r.run("--context", file); code != 2 || r.started != 0 || !strings.Contains(stderr, "--context: ") || !strings.Contains(stderr, name) {
			t.Fatal(name, code, stderr)
		}
	}
}

// A review can also answer the scenarios of the template that a test is made from.
func TestReviewTakesATemplate(t *testing.T) {
	template := filepath.Join(t.TempDir(), "scenario-template.json")
	const text = `{"schema_version":"operator.dev/scenario-template/v1alpha1","template_id":"pay","purpose":"Protect payments.","objectives":[{"objective_id":"safe","description":"Payments are safe.","required":true,"success_criteria":["No refund without an owner check."]}],"scenarios":[{"scenario_id":"refund","objective_refs":["safe"],"hypothesis":"Anyone can refund.","priority":1,"required":true,"needs":[],"approach":"Refund.","expected_observations":[],"stopping_guidance":"Once."}]}`
	if err := os.WriteFile(template, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	for _, task := range []string{"threat-model", "cryptography", "vulnerability"} {
		r := newReview(t)
		r.task = task
		r.summarize(t)
		code, receipt, _, stderr := r.run("--architecture", r.architecture, "--template", template)
		if code != 0 || len(receipt.Inputs) != 3 || receipt.Inputs[2].Role != "template" || receipt.Inputs[2].Digest != contracts.RawDigest([]byte(text)) {
			t.Fatal(task, code, receipt.Inputs, stderr)
		}
		if given := readFile(t, filepath.Join(saved(t, r.paths.StateRoot)[0], "material-template")); string(given) != text {
			t.Fatal(task, string(given))
		}
	}
	r := newReview(t)
	if code, _, _, stderr := r.run("--template", template); code != 2 || !strings.Contains(stderr, "not defined: -template") {
		t.Fatal(code, stderr)
	}
	r.task = "vulnerability"
	r.summarize(t)
	if code, _, _, stderr := r.run("--architecture", r.architecture, "--template", r.architecture); code != 2 || r.started != 0 || !strings.Contains(stderr, "cannot use the scenario template") {
		t.Fatal(code, stderr)
	}
}

func TestReviewRefusesWrongArgumentsBeforeStarting(t *testing.T) {
	r := newReview(t)
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "earlier.json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	given := []string{"architecture", "--source", r.source, "--output", r.output}
	for name, args := range map[string][]string{
		"no task":            {},
		"unknown task":       {"future", "--source", r.source, "--output", r.output},
		"no source":          {"architecture", "--output", r.output},
		"no output":          {"architecture", "--source", r.source},
		"extra argument":     append(append([]string{}, given...), "more"),
		"wrong collection":   append(append([]string{}, given...), "--collection", "a b"),
		"wrong pattern":      append(append([]string{}, given...), "--include", "["),
		"nothing selected":   append(append([]string{}, given...), "--include", "*.rs"),
		"no configuration":   append(append([]string{}, given...), "--config", filepath.Join(full, "none.yaml")),
		"source is missing":  {"architecture", "--source", filepath.Join(full, "none"), "--output", r.output},
		"output is not free": {"architecture", "--source", r.source, "--output", full},
	} {
		var stdout, stderr bytes.Buffer
		if code := reviewCommandWith(context.Background(), args, &stdout, &stderr, r.paths, r.deps); code != 2 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Fatal(name, code, stdout.String(), stderr.String())
		}
	}
	// A configuration that cannot run a campaign leaves no source copy behind.
	if err := os.WriteFile(r.paths.ConfigFile, bytes.Replace(readFile(t, r.paths.ConfigFile), []byte("model.json"), []byte("other.json"), 1), 0600); err != nil {
		t.Fatal(err)
	}
	if code, _, stdout, stderr := r.run(); code != 2 || stdout != "" || !strings.Contains(stderr, "model profile") {
		t.Fatal(code, stdout, stderr)
	}
	if left := saved(t, r.paths.StateRoot); r.started != 0 || len(left) != 0 {
		t.Fatal(r.started, left)
	}
	if _, err := os.Stat(r.output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
