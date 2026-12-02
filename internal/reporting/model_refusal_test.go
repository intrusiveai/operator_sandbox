//go:build linux || darwin

package reporting

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/campaign"
)

func TestRefusalAndLifecycleAreSeparate(t *testing.T) {
	legacy := modelInteraction{Codec: "anthropic-messages-text-tools-v1", Model: "same-model-as-target"}
	metadata := map[string]json.RawMessage{"operation_id": json.RawMessage(`"model-1"`)}
	refusal := summarizeRefusal(metadata, []byte(`{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber","explanation":"Safety policy declined this request."}}`), 60, "content/abc", legacy)
	if refusal == nil {
		t.Fatal("missing refusal")
	}
	for _, mode := range []string{"unavailable", "later-assessment", "missing-exit", "nonzero", "cleanup-failure", "generic-local-error"} {
		t.Run(mode, func(t *testing.T) {
			r := Result{JournalIntact: true, ModelRefusals: []ModelRefusal{*refusal}, AssessmentUnavailable: &UnavailableAssessment{Reason: "local-error", Event: 72}, HarnessExit: &campaign.HarnessExit{Outcome: "succeeded", FinishAccepted: true, ExitObserved: true, CleanupComplete: true}, ExitEvent: 85}
			switch mode {
			case "later-assessment":
				r.AssessmentUnavailable = nil
				r.HarnessExit.AssessmentCommitted = true
				r.Assessment = &AssessmentSummary{Summary: "Later work completed."}
				r.Attempts = []Attempt{{Dispatched: true}}
			case "missing-exit":
				r.HarnessExit = nil
			case "nonzero":
				r.HarnessExit.ExitCode = 1
				r.HarnessExit.Outcome = "failed"
			case "cleanup-failure":
				r.HarnessExit.CleanupComplete = false
			case "generic-local-error":
				r.ModelRefusals = nil
			}
			text := string(markdown(r, "digest"))
			if strings.Contains(text, "Execution completed successfully.") {
				t.Fatal(text)
			}
			if mode != "generic-local-error" {
				for _, fact := range []string{"Attack Harness model request", "anthropic-messages", "same-model-as-target", "model-1", "cyber", "Safety policy declined", "content/abc"} {
					if !strings.Contains(text, fact) {
						t.Fatal("missing " + fact)
					}
				}
			} else if strings.Contains(text, "explicit refusal") {
				t.Fatal("local-error became refusal")
			}
			if mode == "later-assessment" {
				if strings.Contains(text, "No target attempts were dispatched") || strings.Contains(text, "campaign ended without") {
					t.Fatal("recovered refusal became terminal")
				}
			} else if !strings.Contains(text, "without a committed assessment") || !strings.Contains(text, "No target attempts were dispatched") {
				t.Fatal(text)
			}
			if mode == "unavailable" && !strings.Contains(text, "Harness execution lifecycle completed successfully") {
				t.Fatal(text)
			}
			if (mode == "cleanup-failure" || mode == "nonzero" || mode == "missing-exit") && strings.Contains(text, "Harness execution lifecycle completed successfully") {
				t.Fatal("incomplete lifecycle reported as successful", text)
			}
		})
	}
	if summarizeRefusal(metadata, []byte(`{"stop_reason":"refusal"}`), 60, "content/abc", modelInteraction{}) != nil {
		t.Fatal("guessed codec")
	}
}

func TestRefusalSummaryPrefersRedactedProducerFacts(t *testing.T) {
	metadata := map[string]json.RawMessage{
		"operation_id":      json.RawMessage(`"model-1"`),
		"model_interaction": json.RawMessage(`{"interaction":"attack-harness-model","provider":"anthropic-messages","model":"configured-model","codec_id":"anthropic-messages-text-tools-v1"}`),
		"refusal":           json.RawMessage(`{"stop_reason":"refusal","type":"refusal","category":"cyber","omissions":{"explanation":"credential_redacted"}}`),
	}
	refusal := summarizeRefusal(metadata, []byte(`{"stop_reason":"refusal","stop_details":{"explanation":"opaque-private-value"}}`), 60, "content/abc", modelInteraction{})
	if refusal == nil || refusal.ProviderSource != "host-profile" || refusal.Model != "configured-model" || refusal.Refusal.Explanation != "" || refusal.Refusal.Omissions["explanation"] != "credential_redacted" {
		t.Fatalf("lost redacted producer facts: %+v", refusal)
	}
	report := string(markdown(Result{ModelRefusals: []ModelRefusal{*refusal}}, "digest"))
	if strings.Contains(report, "opaque-private-value") || !strings.Contains(report, "credential_redacted") {
		t.Fatal("report failed to preserve redaction and omission")
	}
}
