//go:build linux || darwin

package modelprovider

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestProfileDiagnosticsIdentifyRuleWithoutPrivateValues(t *testing.T) {
	baseline := map[string]any{"api_version": Version, "id": "model", "provider": "openai-chat", "codec_id": "openai-chat-text-tools-v1", "model": "test", "endpoint": "https://example.test/chat/completions", "authentication": "api-key-env", "api_key_env": "MODEL_KEY", "maximum_prompt_tokens": 1000, "maximum_completion_tokens": 100, "maximum_response_bytes": 4096, "codec_options": map[string]any{}}
	for _, tc := range []struct {
		field string
		value any
		path  string
	}{
		{"codec_id", "wrong", "/codec_id"}, {"maximum_prompt_tokens", 0, "/maximum_prompt_tokens"}, {"ca_certificates_pem", "SYNTHETIC_SECRET", "/ca_certificates_pem"}, {"authentication", "azure-cli", "/api_key_env"}, {"endpoint", "https://user:SYNTHETIC_SECRET@example.test/other", "/endpoint"}, {"codec_options", map[string]any{"instruction_role": "SYNTHETIC_SECRET"}, "/codec_options/instruction_role"},
	} {
		t.Run(tc.field, func(t *testing.T) {
			v := map[string]any{}
			for k, x := range baseline {
				v[k] = x
			}
			v[tc.field] = tc.value
			raw, _ := json.Marshal(v)
			_, err := Parse(raw)
			var detail *ProfileError
			if !errors.Is(err, ErrProfile) || !errors.As(err, &detail) || detail.Field != tc.path || detail.Correction == "" || strings.Contains(err.Error(), "SYNTHETIC_SECRET") {
				t.Fatal(err, detail)
			}
		})
	}
}

func TestReservationProfileDefaultsAndOverrides(t *testing.T) {
	raw := []byte(`{"api_version":"operator.dev/model-provider-profile/v1alpha1","id":"model","provider":"openai-chat","codec_id":"openai-chat-text-tools-v1","model":"test","endpoint":"https://example.test/chat/completions","authentication":"api-key-env","api_key_env":"MODEL_KEY","maximum_prompt_tokens":100000,"maximum_completion_tokens":1024,"maximum_response_bytes":4096,"codec_options":{}}`)
	p, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if p.Settings().ReservationBufferPercent != 20 || p.Settings().ReservationMinimumBuffer != 256 {
		t.Fatal(p.Settings())
	}
	q, err := Parse(p.JSON())
	if err != nil || q.Digest() != p.Digest() {
		t.Fatal(err)
	}
	var fields map[string]any
	_ = json.Unmarshal(raw, &fields)
	for _, tc := range []struct {
		percent, minimum int64
		valid            bool
	}{{0, 0, true}, {100, 512, true}, {-1, 0, false}, {101, 0, false}, {20, -1, false}} {
		fields["reservation_buffer_percent"] = tc.percent
		fields["reservation_minimum_buffer_tokens"] = tc.minimum
		data, _ := json.Marshal(fields)
		q, err = Parse(data)
		if (err == nil) != tc.valid {
			t.Fatal(tc, err)
		}
		if tc.valid && (q.Settings().ReservationBufferPercent != tc.percent || q.Settings().ReservationMinimumBuffer != tc.minimum || q.Digest() == p.Digest()) {
			t.Fatal("defaults erased explicit policy", tc)
		}
	}
}
