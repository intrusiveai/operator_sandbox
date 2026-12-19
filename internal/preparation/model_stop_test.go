package preparation_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/campaignservice"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
)

// A campaign survives a request the provider refused as too long, keeps the
// requests the model declined as history, and names the cause that ended it.
func TestModelStopCausesReachInspectionAndReport(t *testing.T) {
	for _, tc := range []struct {
		condition, finish string
		observed, limit   int
		facts             map[string]any
		want              string
	}{
		{"model-reply-cut-off", "harness-error", 2, 2, map[string]any{"maximum_completion_tokens": 32768, "completion_state": "length"}, "The model's reply was cut off at 32768 tokens (maximum_completion_tokens in the model profile), 2 times in a row."},
		{"model-refusal", "harness-error", 5, 5, nil, "The model declined 5 requests in a row (limit 5)."},
		{"model-reply-filtered", "harness-error", 1, 1, map[string]any{"completion_state": "content_filter"}, "The model provider filtered the model's reply."},
		{"model-context-exceeded", "context-limit", 2, 2, map[string]any{"maximum_prompt_tokens": 65536, "maximum_completion_tokens": 32768}, "lower maximum_prompt_tokens (65536) or maximum_completion_tokens (32768)"},
		{"no-progress-limit", "no-useful-next-experiment", 10, 10, map[string]any{"model_refusals": 4}, "The model declined the request in 4 of those turns."},
	} {
		t.Run(tc.condition, func(t *testing.T) {
			policy, request, result := modelFixture(t)
			p := &provider{response: encode(result["response"])}
			p.err = modelprovider.FailureError(modelprovider.Diagnostic{Provider: "openai-chat", Model: "test-model", HTTPStatus: 400, ProviderCode: "context_length_exceeded", ProviderMessage: "The prompt is too long for the model."}.WithFailure("http_rejection", "http_rejected"))
			s, _, _, w, launch := serviceWithSettings(t, 0, []string{"engine.model_generate", "engine.diagnostic_report", "engine.finish"}, func(c *campaignservice.Config) {
				c.Model = &campaignservice.ModelConfig{Policy: encode(policy), Provider: p, ProfileDigest: policy["profile_digest"].(string), Tools: encode(policy["tools"]), MaximumPromptTokens: 200}
			})
			if err := s.Admit(t.Context(), launch); err != nil {
				t.Fatal(err)
			}
			request["request"].(map[string]any)["messages"].([]any)[0].(map[string]any)["content"] = string(launch.Prompt)

			raw, err := s.Handle(t.Context(), stateWire("engine.model_generate", "model-long", 1, request), 0)
			var refused struct {
				Error struct {
					Code, Disposition string
					Effect            string `json:"effect_state"`
					Diagnostic        struct {
						Reason string
						Facts  map[string]any
					}
				}
			}
			if err != nil || json.Unmarshal(raw, &refused) != nil {
				t.Fatal(string(raw), err)
			}
			if e := refused.Error; e.Code != "LIMIT_EXCEEDED" || e.Disposition != "correct-and-resubmit" || e.Effect != "none" || e.Diagnostic.Reason != "model_context_exceeded" || e.Diagnostic.Facts["provider_code"] != "context_length_exceeded" || e.Diagnostic.Facts["maximum_prompt_tokens"] != 200.0 {
				t.Fatalf("refusal of a long conversation: %s", raw)
			}
			if s.ModelFailure() != nil || s.FailureTrigger() != nil || w.Fence().Err() != nil {
				t.Fatal("a long conversation ended the campaign", s.ModelFailure(), s.FailureTrigger(), w.Fence().Err())
			}

			p.err = nil
			raw, err = s.Handle(t.Context(), stateWire("engine.model_generate", "model-fresh", 1, request), 1)
			budget := stateResult(t, raw, err)["context_budget"].(map[string]any)
			remaining := w.Manifest().RemainingLimits
			var start map[string]int64
			if json.Unmarshal(remaining, &start) != nil || int64(budget["remaining_model_tokens"].(float64)) != start["model_tokens"]-int64(budget["total_tokens"].(float64)) || int64(budget["remaining_model_turns"].(float64)) != start["model_turns"]-2 {
				t.Fatalf("the refused request must cost a turn and no tokens: %v from %s", budget, remaining)
			}

			report := func(id string, seq int64, body map[string]any) {
				raw, err := s.Handle(t.Context(), stateWire("engine.diagnostic_report", id, 1, body), seq)
				stateResult(t, raw, err)
			}
			report("declined-1", 2, map[string]any{"diagnostic": map[string]any{"source": "harness-local", "stage": "model", "reason": "model_refusal", "message": "The model declined a request.", "execution_occurred": "no", "resubmission_safe": false, "facts": map[string]any{"scenario_id": "scenario-marker", "model_operation_id": "model-fresh", "consecutive_refusals": 1}}})
			if s.FailureTrigger() != nil || s.WorkflowFailure() != nil {
				t.Fatal("a declined request became the campaign's failure")
			}
			stop := map[string]any{"source": "harness-local", "stage": "termination", "reason": strings.ReplaceAll(tc.condition, "-", "_"), "message": "Harness stopped.", "execution_occurred": "no", "resubmission_safe": false}
			if tc.condition == "no-progress-limit" {
				stop["reason"] = "no_progress_limit"
			}
			if tc.facts != nil {
				stop["facts"] = tc.facts
			}
			report("stopping", 3, map[string]any{"diagnostic": stop, "stopping": map[string]any{"condition": tc.condition, "observed_count": tc.observed, "configured_limit": tc.limit}})
			raw, err = s.Handle(t.Context(), stateWire("engine.finish", "finish", 1, map[string]any{"finish_reason": tc.finish, "unavailable": map[string]any{"reason": tc.condition}}), 4)
			stateResult(t, raw, err)
			if _, err = s.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}
			dir, err := w.EvidenceDirectory()
			if err != nil {
				t.Fatal(err)
			}
			root := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
			w.Close()

			output := filepath.Join(t.TempDir(), "export")
			inspected, err := exec.Command(processCLI(t), "inspect", "--state-root", root, "--campaign", "campaign-1").CombinedOutput()
			var inspection struct {
				Summary string `json:"failure_summary"`
			}
			if err != nil || json.Unmarshal(inspected, &inspection) != nil || !strings.Contains(inspection.Summary, tc.want) {
				t.Fatalf("inspection does not name the cause: %s %v", inspected, err)
			}
			if raw, err := exec.Command(processCLI(t), "export", "--state-root", root, "--campaign", "campaign-1", "--output", output).CombinedOutput(); err != nil {
				t.Fatalf("%s %v", raw, err)
			}
			markdown, err := os.ReadFile(filepath.Join(output, "report.md"))
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []string{tc.want, "Harness declared assessment unavailable: " + tc.condition, "Requests the model declined: 1 (model-fresh)", "## Model requests refused as too long", `Provider message: "The prompt is too long for the model."`} {
				if !strings.Contains(string(markdown), want) {
					t.Errorf("report lacks %q", want)
				}
			}
			if strings.Contains(string(markdown), "## Model request failure") {
				t.Error("report presents a recovered request as a failure")
			}
			manifest, err := os.ReadFile(filepath.Join(output, "result-manifest.json"))
			var saved reporting.Result
			if err != nil || json.Unmarshal(manifest, &saved) != nil || len(saved.RecoveredModelErrors) != 1 || len(saved.ModelFailures) != 0 || saved.FailureTrigger == nil || saved.FailureTrigger.OperationID != "stopping" {
				t.Fatalf("exported facts: %+v %v", saved.FailureTrigger, err)
			}
		})
	}
}
