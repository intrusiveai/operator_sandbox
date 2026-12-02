//go:build linux || darwin

package modelprovider

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExplicitResponseRefusal(t *testing.T) {
	codec := "anthropic-messages-text-tools-v1"
	for _, raw := range []string{`{"stop_reason":"end_turn","content":[{"text":"I refuse"}]}`, `{"reason":"local-error"}`, `{"stop_reason":"refusal","stop_reason":"end_turn"}`, `{`} {
		if ResponseRefusal(codec, []byte(raw)) != nil {
			t.Fatal("inferred refusal", raw)
		}
	}
	raw := []byte(`{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber","explanation":"Cyber safeguards flagged this message. api_key=synthetic-secret https://private.invalid"},"content":[{"text":"do not copy this"}]}`)
	r := ResponseRefusal(codec, raw)
	if r == nil || r.Category != "cyber" || !strings.Contains(r.Explanation, "Cyber safeguards") {
		t.Fatal(r)
	}
	encoded, _ := json.Marshal(r)
	for _, secret := range []string{"synthetic-secret", "private.invalid", "do not copy"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatal(string(encoded))
		}
	}
	if ResponseRefusal("openai-chat-text-tools-v1", raw) != nil {
		t.Fatal("wrong codec classified")
	}
	for _, value := range []any{nil, []any{"private"}, strings.Repeat("x", 2000), "unsafe\u202evalue"} {
		body, _ := json.Marshal(map[string]any{"stop_reason": "refusal", "stop_details": map[string]any{"explanation": value}})
		r := ResponseRefusal(codec, body)
		if r == nil || len(r.Explanation) > 1024 || r.Omissions["explanation"] == "" {
			t.Fatal(r)
		}
	}
	if r := ResponseRefusal(codec, []byte(`{"stop_reason":"refusal","stop_details":[]}`)); r == nil || r.Omissions["explanation"] != "unsupported_value" {
		t.Fatal(r)
	}
	// Live callers use the existing request-local audit redaction before selecting
	// refusal facts, including credentials that have no recognizable key prefix.
	body := privateResponse([]byte(`{"stop_reason":"refusal","stop_details":{"explanation":"opaque-secret-value"}}`), []string{"opaque-secret-value"})
	if r := ResponseRefusal(codec, body.Body); r == nil || r.Explanation != "" || r.Omissions["explanation"] != "credential_redacted" {
		t.Fatal(r)
	}
}
