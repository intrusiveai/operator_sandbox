//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/hostrun"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
	"github.com/intrusiveai/operator_sandbox/internal/startrequest"
)

func recordedCampaign(id string) reporting.Recorded {
	digest := contracts.RawDigest([]byte("result"))
	return reporting.Recorded{CampaignID: id, Mode: contracts.ModeAttackSimulation, CreatedAt: "2026-12-23T12:00:00Z", Versions: reporting.RecordedVersions{Contract: "0.17.0", HarnessDigest: digest},
		Bundle:    &reporting.RecordedBundle{ID: "bundle-1", Digest: digest, Objectives: []reporting.RecordedObjective{}, Scenarios: []reporting.RecordedScenario{}},
		Execution: reporting.RecordedExecution{Outcome: "succeeded"}, Usage: map[string]int64{}, Coverage: reporting.RecordedCoverage{Scenarios: []string{}, Objectives: []string{}, Operations: []string{}, Routes: []reporting.RouteCoverage{}},
		Attempts: []reporting.RecordedAttempt{}, Failures: []reporting.RecordedFailure{}, Gaps: []string{}, Evidence: &reporting.RecordedEvidence{Generation: digest, Result: digest}}
}

func TestReportAnalyzesAFinishedCampaign(t *testing.T) {
	r := newReview(t)
	run := t.TempDir()
	if err := os.Chmod(run, 0700); err != nil {
		t.Fatal(err)
	}
	selected := hostrun.NewSelection(run)
	tested := selected.CampaignID
	start, err := startrequest.Save(context.Background(), startrequest.Request{APIVersion: startrequest.Version, ConfigurationFile: r.paths.ConfigFile, StateRoot: r.paths.StateRoot, DockerEndpoint: "unix:///saved/socket", InputsFingerprint: contracts.RawDigest([]byte("inputs")), Selection: selected})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := startrequest.LockRun(run)
	if err != nil {
		t.Fatal(err)
	}
	if err = errors.Join(lock.PublishLink(context.Background(), start, false), lock.Close()); err != nil {
		t.Fatal(err)
	}
	r.task = "report"
	asked, facts, refused := []string{}, recordedCampaign(tested), error(nil)
	r.deps.tested = func(_ context.Context, root, id string) (reporting.Recorded, map[string]string, error) {
		asked = append(asked, id)
		if root != r.paths.StateRoot {
			t.Error("wrong state directory", root)
		}
		return facts, map[string]string{"bundle.json": "{}\n", "campaign.json": "{}\n"}, refused
	}
	installed := r.paths
	report := func(args ...string) (code int, receipt taskReceipt, stdout, stderr string) {
		var out, diagnostic bytes.Buffer
		code = reportCommandWith(context.Background(), append([]string{"--output", r.output}, args...), &out, &diagnostic, installed, r.deps)
		_ = json.Unmarshal(out.Bytes(), &receipt)
		return code, receipt, out.String(), diagnostic.String()
	}
	accepted := func(args ...string) {
		t.Helper()
		r.output = filepath.Join(t.TempDir(), "report")
		code, receipt, _, stderr := report(args...)
		if code != 0 || receipt.Mode != "artifact-generation" || receipt.Task != "report" || len(receipt.Inputs) != 1 || receipt.Inputs[0].Role != "campaign" || receipt.Inputs[0].Name != tested || receipt.Inputs[0].Digest != facts.Evidence.Result || len(receipt.Masked) != 0 {
			t.Fatal(args, code, receipt.Inputs, stderr)
		}
	}
	accepted("--run", run)
	accepted("--campaign", tested)
	// What the campaign's records lack is said, and the report is written.
	facts.Gaps = []string{"session_evidence_incomplete:s", "target_profile_not_recorded", "environment_not_recorded"}
	r.output = filepath.Join(t.TempDir(), "report")
	if code, _, _, stderr := report("--campaign", tested); code != 0 || !strings.Contains(stderr, "do not say which target profile it ran with.\n") || !strings.Contains(stderr, "do not say which environment it ran against.\n") {
		t.Fatal(code, stderr)
	}
	facts.Gaps = []string{}
	// A run brings its own configuration, unless another one is named.
	installed = hostconfig.Paths{ConfigFile: filepath.Join(t.TempDir(), "missing.yaml"), StateRoot: t.TempDir()}
	accepted("--run", run)
	r.output = filepath.Join(t.TempDir(), "again")
	if code, _, stdout, stderr := report("--run", run, "--config", installed.ConfigFile); code != 2 || stdout != "" || !strings.Contains(stderr, "cannot load host configuration") {
		t.Fatal(code, stderr)
	}
	installed = r.paths
	if len(asked) != 4 || asked[0] != tested || asked[1] != tested || r.started != 4 {
		t.Fatal(asked, r.started)
	}
	for _, args := range [][]string{{}, {"--run", run, "--campaign", tested}, {"--campaign", tested, "extra"}, {"--source", r.source, "--campaign", tested}, {"--run", r.source}, {"--state-root", r.paths.StateRoot, "--campaign", tested}} {
		if code, _, stdout, stderr := report(args...); code != 2 || stdout != "" || stderr == "" {
			t.Fatal(args, code, stderr)
		}
	}
	refused = errors.New("campaign x has not finished")
	if code, _, stdout, stderr := report("--campaign", "x"); code != 2 || stdout != "" || !strings.Contains(stderr, "cannot read campaign x: campaign x has not finished") {
		t.Fatal(code, stderr)
	}
	// Facts outside the published format never reach a model.
	refused, facts.Execution.Outcome = nil, "splendid"
	if code, _, stdout, stderr := report("--campaign", tested); code != 2 || stdout != "" || !strings.Contains(stderr, "operator.dev/campaign-record/v1alpha2") {
		t.Fatal(code, stderr)
	}
	if r.started != 4 || len(asked) != 6 {
		t.Fatal("a refused request started a campaign", r.started, asked)
	}
	if _, err := os.Stat(r.output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused request left its output directory", err)
	}
}

func TestGenerateHasNoReport(t *testing.T) {
	var out, diagnostic bytes.Buffer
	if code := generateCommandWith(context.Background(), []string{"report", "--campaign", "x"}, &out, &diagnostic, hostconfig.Paths{}, taskDependencies{}); code != 2 || diagnostic.String() != "usage: operatorctl generate environment-blueprint|scenario-template|scenario-bundle ...\n" {
		t.Fatal(code, diagnostic.String())
	}
}
