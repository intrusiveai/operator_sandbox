//go:build linux || darwin

package modelprovider

import (
	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

// Refusal is an explicitly observed stop in a valid provider response, not an
// HTTP/transport failure or an instruction to terminate/retry the campaign.
type Refusal struct {
	StopReason  string            `json:"stop_reason"`
	Type        string            `json:"type,omitempty"`
	Category    string            `json:"category,omitempty"`
	Explanation string            `json:"explanation,omitempty"`
	Omissions   map[string]string `json:"omissions,omitempty"`
}

// ResponseRefusal only recognizes the declared codec's explicit stop marker.
// Do not infer refusals from prose, local-error, or an absence of tool calls.
// Live callers pass the request-local redacted audit copy. Historical evidence
// receives the common credential-pattern filtering before any text is displayed.
func ResponseRefusal(codec string, raw []byte) *Refusal {
	if codec != "anthropic-messages-text-tools-v1" {
		return nil
	}
	value, err := contracts.Decode(raw, contracts.OrdinaryLimit)
	root, ok := value.(map[string]any)
	if err != nil || !ok || root["stop_reason"] != "refusal" {
		return nil
	}
	result := &Refusal{StopReason: "refusal", Omissions: map[string]string{}}
	details, detailsObject := root["stop_details"].(map[string]any)
	redact := diagnostictext.Redactor(nil)
	for _, field := range []struct {
		name  string
		out   *string
		limit int
	}{{"type", &result.Type, 128}, {"category", &result.Category, 128}, {"explanation", &result.Explanation, 1024}} {
		text, omission := diagnostictext.Select(details[field.name], field.limit, redact)
		if root["stop_details"] != nil && !detailsObject {
			omission = "unsupported_value"
		}
		*field.out = text
		if omission != "" {
			result.Omissions[field.name] = omission
		}
	}
	return result
}
