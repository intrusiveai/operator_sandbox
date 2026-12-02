//go:build linux || darwin

package reporting

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
)

type modelInteraction struct {
	Interaction string `json:"interaction"`
	Provider    string `json:"provider"`
	Model       string `json:"model"`
	Codec       string `json:"codec_id"`
}
type ModelRefusal struct {
	Interaction    string                `json:"interaction"`
	Provider       string                `json:"provider"`
	ProviderSource string                `json:"provider_source"`
	Model          string                `json:"model"`
	OperationID    string                `json:"operation_id"`
	Event          int64                 `json:"event"`
	Evidence       string                `json:"evidence"`
	Refusal        modelprovider.Refusal `json:"refusal"`
}
type UnavailableAssessment struct {
	Reason string `json:"reason"`
	Event  int64  `json:"event"`
}

func summarizeRefusal(metadata map[string]json.RawMessage, raw []byte, event int64, path string, legacy modelInteraction) *ModelRefusal {
	var interaction modelInteraction
	source := "host-profile"
	if json.Unmarshal(metadata["model_interaction"], &interaction) != nil || interaction.Interaction != "attack-harness-model" {
		interaction = legacy
		source = "retained-context-codec"
	}
	if interaction.Codec != "anthropic-messages-text-tools-v1" {
		return nil
	}
	refusal := modelprovider.ResponseRefusal(interaction.Codec, raw)
	if refusal == nil {
		return nil
	}
	// Prefer the live producer's credential-redacted selected details. Older
	// campaigns have only the verified private provider response and context.
	var saved modelprovider.Refusal
	if json.Unmarshal(metadata["refusal"], &saved) == nil && saved.StopReason == "refusal" {
		sanitized, _ := json.Marshal(map[string]any{"stop_reason": saved.StopReason, "stop_details": saved})
		refusal = modelprovider.ResponseRefusal(interaction.Codec, sanitized)
		for key, value := range saved.Omissions {
			if key == "type" || key == "category" || key == "explanation" {
				refusal.Omissions[key], _ = modelprovider.SafeDiagnosticText(value, 64)
			}
		}
	}
	var op string
	if json.Unmarshal(metadata["operation_id"], &op) != nil || !safeContextOperation(op) {
		return nil
	}
	provider, _ := modelprovider.SafeDiagnosticText(interaction.Provider, 128)
	if provider == "" && source == "retained-context-codec" {
		provider = "anthropic-messages"
	}
	model, _ := modelprovider.SafeDiagnosticText(interaction.Model, 256)
	return &ModelRefusal{Interaction: "attack-harness-model", Provider: provider, ProviderSource: source, Model: model, OperationID: op, Event: event, Evidence: path, Refusal: *refusal}
}

func writeModelRefusals(b *strings.Builder, r Result) {
	if len(r.ModelRefusals) == 0 {
		return
	}
	b.WriteString("The Attack Harness model returned an explicit refusal in a successful model response. This is distinct from an HTTP rejection, a target-agent failure, and Harness process completion.\n\n")
	for _, v := range r.ModelRefusals {
		dataBlock(b, fmt.Sprintf("Interaction: Attack Harness model request\nProvider route: %s (identity source: %s)\nModel: %s\nOperation: %s\nStop reason: %s", valueOrUnknown(v.Provider), v.ProviderSource, valueOrUnknown(v.Model), v.OperationID, v.Refusal.StopReason))
		for _, field := range []struct{ name, value string }{{"type", v.Refusal.Type}, {"category", v.Refusal.Category}, {"explanation", v.Refusal.Explanation}} {
			if field.value != "" {
				dataBlock(b, fmt.Sprintf("Provider refusal %s: %q", field.name, field.value))
			}
			if reason := v.Refusal.Omissions[field.name]; reason != "" {
				dataBlock(b, "Provider refusal "+field.name+" omission: "+reason)
			}
		}
		fmt.Fprintf(b, "Source: %s; [retained provider response](%s).\n\n", eventLink(v.Event), v.Evidence)
	}
	b.WriteString("These are observed provider stops. Harness's separately reported stopping reason remains below; a generic local error alone does not establish refusal or causal order.\n\n")
}
