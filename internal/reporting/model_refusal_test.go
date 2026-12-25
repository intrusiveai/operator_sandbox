//go:build linux || darwin

package reporting

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestRefusalAndLifecycleAreSeparate(t *testing.T) {
	legacy := modelInteraction{Codec: "anthropic-messages-text-tools-v1", Model: "same-model-as-target"}
	metadata := map[string]json.RawMessage{"operation_id": json.RawMessage(`"model-1"`)}
	refusal := summarizeRefusal(metadata, []byte(`{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber","explanation":"Safety policy declined this request."}}`), 60, "content/abc", legacy)
	if refusal == nil || refusal.Model != "same-model-as-target" {
		t.Fatal("missing refusal", refusal)
	}
	kinds := func(r Result) string {
		out := []string{}
		for _, f := range failures(r) {
			out = append(out, fmt.Sprint(f.Kind, " ", f.Ended))
		}
		return strings.Join(out, ", ")
	}
	r := Result{ModelRefusals: []ModelRefusal{*refusal}, AssessmentUnavailable: &UnavailableAssessment{Reason: "local-error", Event: 72}}
	if got := kinds(r); got != "model-refusal false, no-assessment true" {
		t.Fatal(got)
	}
	if said := failures(r)[0]; said.Operation != "model-1" || !strings.Contains(said.Message, `category: "cyber"`) || !strings.Contains(said.Message, "Safety policy declined this request.") {
		t.Fatal(said)
	}
	if r.AssessmentUnavailable = nil; kinds(r) != "model-refusal false" {
		t.Fatal("a refusal that the campaign got over ended it")
	}
	if r = (Result{AssessmentUnavailable: &UnavailableAssessment{Reason: "local-error"}}); kinds(r) != "no-assessment true" {
		t.Fatal("a local error became a refusal")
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
	report := refusal.message()
	if strings.Contains(report, "opaque-private-value") || !strings.Contains(report, "credential_redacted") {
		t.Fatal("report failed to preserve redaction and omission")
	}
}
