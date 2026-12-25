package preparation_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaignlimits"
	"github.com/intrusiveai/operator_sandbox/internal/campaignservice"
	"github.com/intrusiveai/operator_sandbox/internal/operationpolicy"
	"github.com/intrusiveai/operator_sandbox/schemas"
)

// Run a campaign service under the host's own limits and waits, as configured,
// with a fake clock. Each model call takes wait and reports input tokens.
func TestCampaignRunsToItsConfiguredTimeAndTokenLimits(t *testing.T) {
	for _, tc := range []struct {
		name, limits string
		timeouts     map[string]int64
		wait         time.Duration
		input        int64
		calls        int // Calls that succeed before the limit stops the campaign.
		stop         string
	}{
		{name: "default time", limits: `{}`, wait: 11 * time.Minute, input: 100, calls: 5, stop: "deadline"},
		{name: "default tokens", limits: `{}`, wait: time.Second, input: 1000000, calls: 5, stop: "tokens"},
		{name: "lower time", limits: `{"max_active_seconds":1200}`, wait: 11 * time.Minute, input: 100, calls: 1, stop: "deadline"},
		{name: "lower tokens", limits: `{"max_model_tokens":2500000}`, wait: time.Second, input: 1000000, calls: 3, stop: "tokens"},
		{name: "default model timeout", limits: `{}`, wait: 16 * time.Minute, input: 100, calls: 0, stop: "timeout"},
		{name: "overridden model timeout", limits: `{}`, timeouts: map[string]int64{"engine.model_generate": 120000}, wait: 3 * time.Minute, input: 100, calls: 0, stop: "timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				policy, request, result := modelFixture(t)
				response := result["response"].(map[string]any)
				response["usage"] = map[string]any{"prompt_tokens": tc.input, "completion_tokens": 1, "total_tokens": tc.input + 1}
				dispatched := 0
				p := diagnosticProviderFunc(func(ctx context.Context, raw []byte) ([]byte, error) {
					dispatched++
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(tc.wait):
						return encode(response), nil
					}
				})
				host, err := campaignlimits.ParseHost([]byte(tc.limits))
				if err != nil {
					t.Fatal(err)
				}
				protocol, err := contracts.LoadProtocol(schemas.Files)
				if err != nil {
					t.Fatal(err)
				}
				limits, err := campaignlimits.Resolve(protocol, host, []byte(`{}`), []string{"engine.attempt_execute", "engine.model_generate"})
				if err != nil {
					t.Fatal(err)
				}
				waits, err := operationpolicy.Select([]string{"engine.model_generate"}, tc.timeouts)
				if err != nil {
					t.Fatal(err)
				}
				s, _, _, _, launch := serviceWithTemplate(t, 0, []string{"engine.model_generate"}, func(c *campaignservice.Config) {
					c.Model = &campaignservice.ModelConfig{Policy: encode(policy), Provider: p, ProfileDigest: policy["profile_digest"].(string), Tools: encode(policy["tools"]), MaximumPromptTokens: 1000000}
				}, func(c map[string]any) {
					for name, value := range waits {
						c["operation_timeouts_ms"].(map[string]int64)[name] = value
					}
					c["remaining_limits"], c["limits"] = limits.Campaign, map[string]any{"campaign": limits.Campaign, "harness": limits.Harness}
				})
				if err = s.Admit(t.Context(), launch); err != nil {
					t.Fatal(err)
				}
				request["request"].(map[string]any)["messages"].([]any)[0].(map[string]any)["content"] = string(launch.Prompt)
				start := time.Now()
				call := func(n int) ([]byte, error) {
					var wire map[string]any
					_ = json.Unmarshal(stateWire("engine.model_generate", "model-"+string(rune('a'+n)), 1, request), &wire)
					wire["timeout_ms"] = waits["engine.model_generate"]
					return s.Handle(t.Context(), encode(wire), int64(n))
				}
				for n := range tc.calls {
					raw, err := call(n)
					stateResult(t, raw, err)
				}
				raw, err := call(tc.calls)
				switch tc.stop {
				case "tokens":
					if err != nil || !strings.Contains(string(raw), `"error"`) || dispatched != tc.calls {
						t.Fatalf("a call over the token limit reached the provider: %s %v", raw, err)
					}
				case "deadline", "timeout":
					limit := time.Duration(limits.Campaign["campaign_time_ms"]) * time.Millisecond
					if tc.stop == "timeout" {
						limit = time.Duration(waits["engine.model_generate"]) * time.Millisecond
					}
					if elapsed := time.Since(start); elapsed != limit {
						t.Fatalf("stopped after %s, want %s (%s %v)", elapsed, limit, raw, err)
					}
					if d := s.ModelFailure(); d == nil || (d.DeadlineSource == "campaign") != (tc.stop == "deadline") {
						t.Fatalf("diagnostic %+v", d)
					}
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
				defer cancel()
				if _, err := s.Shutdown(ctx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
			})
		})
	}
}
