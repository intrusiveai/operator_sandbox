//go:build linux || darwin

package reporting

import (
	"encoding/json"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
	"strings"
	"testing"
)

func TestCredentialProjectionOmitsInvalidFieldsAndKeepsTime(t *testing.T) {
	metadata := map[string]json.RawMessage{"credential_id": json.RawMessage(`"https://user:password@example.test"`), "cache_hit": json.RawMessage(`null`), "backend": json.RawMessage(`"Bearer SECRET"`)}
	record, projected := projectCredential(7, "2026-10-19T00:00:00Z", metadata)
	raw, _ := json.Marshal(projected)
	if record.CacheHit != nil || len(record.Omitted) == 0 || record.Event != 7 || record.RecordedAt == "" || strings.Contains(string(raw), "password") || strings.Contains(string(raw), "SECRET") {
		t.Fatal(record, string(raw))
	}
}

func TestExitCleanupAndMissingFactsStayApart(t *testing.T) {
	describe := func(h *campaign.HarnessExit) RecordedExecution {
		var f Recorded
		f.describe(Result{HarnessExit: h, ContainerCleanup: "complete", TargetClosure: "unconfirmed"})
		if c := f.Execution.Cleanup; c.Container != "complete" || c.Closure != "unconfirmed" {
			t.Fatal(c)
		}
		return f.Execution
	}
	if e := describe(nil); e.Outcome != "unconfirmed" || e.ExitCode != nil || e.Finished || e.Cleanup.Complete {
		t.Fatal(e)
	}
	if e := describe(&campaign.HarnessExit{Outcome: "succeeded", FinishAccepted: true, AssessmentCommitted: true, ExitObserved: true, CleanupComplete: true}); e.Outcome != "succeeded" || e.ExitCode == nil || *e.ExitCode != 0 || !e.Finished || !e.Assessed || !e.Cleanup.Complete {
		t.Fatal(e)
	}
	if e := describe(&campaign.HarnessExit{Outcome: "failed", FinishAccepted: true, ExitObserved: true, ExitCode: 1, Cause: "controlled fatal error"}); *e.ExitCode != 1 || !strings.Contains(e.Summary, "controlled fatal error") || e.Cleanup.Complete {
		t.Fatal(e)
	}
	if e := describe(&campaign.HarnessExit{Outcome: "failed", ExitUnavailable: "wait-failed"}); e.ExitCode != nil {
		t.Fatal("an exit code was invented", *e.ExitCode)
	}
}

func TestOnlyTheRecordedTriggerEndedTheCampaign(t *testing.T) {
	model := modelprovider.Diagnostic{Provider: "openai-chat", Model: "same-model-as-target", OperationID: "model-2"}.WithFailure("timeout", "deadline_exceeded")
	workflow := campaign.NewWorkflowDiagnostic("target-1", "unknown", "delivery", "target_outcome_unknown", "", "", "")
	rejections := []SubmissionRejection{{OperationID: "target-1", Code: "OUTCOME_UNKNOWN", Message: "Explained by the workflow diagnostic."}, {OperationID: "finish-1", Code: "CONCLUSION_INVALID", Message: "A reference was missing."}}
	for trigger, ended := range map[string]string{"model": "model-2", "workflow": "target-1", "": ""} {
		r := Result{ModelFailures: []modelprovider.Diagnostic{model}, WorkflowDiagnostics: []campaign.WorkflowDiagnostic{workflow}, Rejections: rejections}
		if trigger != "" {
			r.FailureTrigger = &campaign.FailureTrigger{Kind: trigger, OperationID: ended}
		}
		got := failures(r)
		if len(got) != 3 || got[0].Message != model.Details() || got[1].Message != workflow.Message() || got[2].Message != "CONCLUSION_INVALID: A reference was missing." {
			t.Fatalf("%+v", got)
		}
		for _, f := range got {
			if f.Ended != (f.Operation == ended) {
				t.Errorf("trigger %q: %+v", trigger, f)
			}
		}
	}
}

func TestCredentialFailureProjectionAndReport(t *testing.T) {
	metadata := map[string]json.RawMessage{}
	values := map[string]any{"credential_id": "key", "profile_id": "profile", "backend": "azure-key-vault", "outcome": "failed", "code": "resolution_failed", "cache_hit": false, "step": "secret-read", "category": "permission-denied", "backend_code": "Forbidden", "http_status": 403}
	for k, v := range values {
		metadata[k], _ = json.Marshal(v)
	}
	c, projected := projectCredential(9, "2026-11-09T00:00:00Z", metadata)
	if c.Category != "permission-denied" || c.BackendCode != "Forbidden" || c.HTTPStatus != 403 || string(projected["http_status"]) != "403" {
		t.Fatal(c, projected)
	}
}
