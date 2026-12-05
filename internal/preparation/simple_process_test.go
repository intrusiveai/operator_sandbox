//go:build linux || darwin

package preparation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/campaignservice"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
)

func TestSimplePythonSpoolAndSeparateCLI(t *testing.T) {
	if os.Getenv("OPERATOR_CONTROLLED_PEER_TEST") != "1" {
		t.Skip("opt-in controlled Python process peer")
	}
	operator, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	python := os.Getenv("OPERATOR_TEST_PYTHON")
	if python == "" {
		python = filepath.Join(operator, ".venv/bin/python")
	}
	binary := filepath.Join(t.TempDir(), "operatorctl")
	build := exec.Command("go", "build", "-o", binary, "./cmd/operatorctl")
	build.Dir = operator
	if out, e := build.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	for _, mode := range []string{"direct", "corrected", "typed-json-corrected", "qa-corrected", "invalid-limit", "pagination-corrected", "budget-001", "budget-002", "estimated", "estimated-overrun", "estimated-denial"} {
		t.Run(mode, func(t *testing.T) {
			budgetMode := strings.HasPrefix(mode, "budget-")
			estimatedMode := strings.HasPrefix(mode, "estimated")
			unavailableEstimate := estimatedMode && mode != "estimated"
			var modelPolicy map[string]any
			var modelProvider *provider
			if estimatedMode {
				policy, _, result := modelFixture(t)
				modelPolicy = policy
				response := result["response"].(map[string]any)
				input := 8000
				if mode == "estimated-overrun" {
					input = 12000
				}
				response["usage"] = map[string]any{"prompt_tokens": input, "completion_tokens": 20, "total_tokens": input + 20}
				modelProvider = &provider{response: encode(response)}
			}
			var root string
			operations := append(append([]string{}, completionRoutes...), "engine.attempt_execute", "engine.observation_read", "engine.diagnostic_report")
			if estimatedMode {
				operations = append(operations, "engine.model_generate")
			}
			s, p, _, w, launch := serviceWithTemplate(t, 0, operations, func(c *campaignservice.Config) {
				root = c.StateRoot
				if estimatedMode {
					c.Model = &campaignservice.ModelConfig{Policy: encode(modelPolicy), Provider: modelProvider, ProfileDigest: modelPolicy["profile_digest"].(string), Tools: encode(modelPolicy["tools"]), MaximumPromptTokens: 100000, ReservationBufferPercent: 20, ReservationMinimumBuffer: 256}
				}
			}, func(v map[string]any) {
				if estimatedMode {
					digest, err := contracts.CanonicalDigest(encode(modelPolicy["tools"]), contracts.OrdinaryLimit)
					if err != nil {
						t.Fatal(err)
					}
					v["model"] = map[string]any{"codec_id": modelPolicy["codec_id"], "profile_id": modelPolicy["profile_id"], "profile_digest": modelPolicy["profile_digest"], "model_id": modelPolicy["request_model"], "features": []string{"text", "function-tools"}, "codec_settings": map[string]any{"max_tokens": modelPolicy["max_tokens"], "tools_digest": digest}}
					v["limits"].(map[string]any)["campaign"].(map[string]any)["model_tokens"] = 10000
					v["remaining_limits"].(map[string]any)["model_tokens"] = 10000
				}
				v["limits"].(map[string]any)["campaign"].(map[string]any)["observation_bytes"] = 4096
				v["remaining_limits"].(map[string]any)["observation_bytes"] = 4096
				// This fixture covers four invocations; the generic startup
				// fixture intentionally budgets only one observation read.
				v["limits"].(map[string]any)["campaign"].(map[string]any)["observation_reads"] = 16
				v["remaining_limits"].(map[string]any)["observation_reads"] = 16
			})
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			var child *exec.Cmd
			var output bytes.Buffer
			serviceSpool(t, s, p, w, launch, func(dir string) {
				child = exec.CommandContext(ctx, python, "-I", "-B", filepath.Join(operator, "internal/preparation/testdata/simple_peer.py"), operator, dir, mode)
				child.Stdout = &output
				child.Stderr = &output
				if e := child.Start(); e != nil {
					t.Fatal(e)
				}
			})
			if e := child.Wait(); e != nil {
				t.Fatal(e, output.String(), w.Fence().Err())
			}
			var result struct {
				Dispatched int
				Calls      int `json:"ordinary_calls"`
			}
			if e := json.Unmarshal(output.Bytes(), &result); e != nil {
				t.Fatal(e, output.String())
			}
			expected := 1
			if mode == "qa-corrected" {
				expected = 4
			}
			if mode == "invalid-limit" || unavailableEstimate {
				expected = 0
			}
			if estimatedMode && modelProvider.calls != 1 {
				t.Fatal("model call repeated", modelProvider.calls)
			}
			if result.Dispatched != expected || !s.StopAccepted() {
				t.Fatal(output.String())
			}
			if mode == "direct" && result.Calls != 5 {
				t.Fatal("ordinary workflow requires extra steps", output.String())
			} // Three model calls, one internal selection audit and duplicate-finish test.
			terminal, e := s.Shutdown(context.Background())
			if e != nil || terminal.Closure != "confirmed" || terminal.CleanupState != "complete" {
				t.Fatal(terminal, e)
			}
			if e = w.Close(); e != nil {
				t.Fatal(e)
			}
			nativeCalls := 0
			p.mu.Lock()
			for _, op := range p.calls {
				if op == "application.invoke" {
					nativeCalls++
				}
			}
			p.mu.Unlock()
			if nativeCalls != expected {
				t.Fatal("unexpected dispatch or replay", nativeCalls)
			}
			publicArtifacts, records := 0, 0
			_, e = campaign.Inspect(root, "campaign-1", func(event campaign.Event) error {
				if event.Kind == "assessment.record" {
					records++
				}
				if event.Kind == "service.request" {
					for _, ref := range event.Content {
						raw, readErr := os.ReadFile(filepath.Join(root, "campaigns", "campaign-1", filepath.FromSlash(ref.Path)))
						if readErr != nil {
							return readErr
						}
						var request struct{ Operation string }
						_ = json.Unmarshal(raw, &request)
						if strings.HasPrefix(request.Operation, "engine.artifact_") {
							publicArtifacts++
						}
					}
				}
				return nil
			})
			if e != nil || publicArtifacts != 0 || records != 0 {
				t.Fatal("ordinary path required artifacts or records", publicArtifacts, records, e)
			}
			for _, verb := range []string{"inspect", "report", "export"} {
				args := []string{verb, "--state-root", root, "--campaign", "campaign-1"}
				destination := filepath.Join(t.TempDir(), "export")
				if verb == "export" {
					args = append(args, "--output", destination)
				}
				command := exec.CommandContext(ctx, binary, args...)
				raw, e := command.CombinedOutput()
				if e != nil {
					t.Fatal(args, e, string(raw))
				}
				if verb == "inspect" && estimatedMode {
					var observed struct {
						Context    *contracts.ContextBudget     `json:"last_model_context"`
						Event      int64                        `json:"last_model_context_event"`
						Diagnostic *campaign.WorkflowDiagnostic `json:"workflow_diagnostic"`
					}
					if json.Unmarshal(raw, &observed) != nil || observed.Context == nil || observed.Context.Reservation == nil || observed.Event < 1 {
						t.Fatal("CLI inspection lost accounting", string(raw))
					}
					if mode == "estimated-denial" && (observed.Diagnostic == nil || observed.Diagnostic.Budget == nil || observed.Diagnostic.Budget.Remaining != 1980) {
						t.Fatal("CLI lost admission cause", string(raw))
					}
				}
				if verb == "report" || verb == "export" {
					var receipt reporting.Receipt
					if json.Unmarshal(raw, &receipt) != nil {
						t.Fatal(string(raw))
					}
					result := reportResult(t, root, receipt)
					if mode == "typed-json-corrected" {
						found := false
						for _, d := range result.WorkflowDiagnostics {
							if d.Source == "operator" && d.FieldPath == "/json" && d.Constraint != nil && d.Constraint.Keyword == "type" && strings.Contains(d.Correction, "JSON value itself") {
								found = true
							}
						}
						if !found {
							t.Fatal("lost target input rejection in report")
						}
						if verb == "export" {
							markdown, e := os.ReadFile(filepath.Join(destination, "report.md"))
							if e != nil || !bytes.Contains(markdown, []byte("Received string")) {
								t.Fatal("lost correction in Markdown", e)
							}
						}
					}
					if estimatedMode {
						if len(result.ModelContexts) != 1 {
							t.Fatal("missing model usage", result)
						}
						u := result.ModelContexts[0].Budget
						if u.Reservation == nil || u.Reservation.Method != "cl100k-json-4k-v1" || u.ReservedTokens >= 10000 || u.TotalTokens <= u.ReservedTokens || result.Usage["model_tokens"] != u.TotalTokens || result.Usage["model_tokens_unconfirmed_reserved"] != 0 {
							t.Fatal("estimate and actual usage not separated", u, result.Usage)
						}
						if mode == "estimated-overrun" && (u.BudgetOverrunTokens != 2020 || u.RemainingModelTokens != 0) {
							t.Fatal(u)
						}
						if verb == "export" {
							markdown, e := os.ReadFile(filepath.Join(destination, "report.md"))
							if e != nil {
								t.Fatal(e)
							}
							if !strings.Contains(string(markdown), "Actual usage exceeded the estimate-based reservation") {
								t.Fatal("missing estimation summary", string(markdown))
							}
							if mode == "estimated-overrun" && !strings.Contains(string(markdown), "Campaign model-token budget overrun: 2020") {
								t.Fatal("missing overrun", string(markdown))
							}
							if mode == "estimated-denial" && !strings.Contains(string(markdown), "remaining: 1980; required reservation:") {
								t.Fatal("missing denial facts", string(markdown))
							}
							files, _ := filepath.Glob(filepath.Join(destination, "events", "*.jsonl"))
							found := false
							for _, file := range files {
								events, e := os.ReadFile(file)
								if e != nil {
									t.Fatal(e)
								}
								for _, line := range bytes.Split(bytes.TrimSpace(events), []byte("\n")) {
									var ev campaign.Event
									if json.Unmarshal(line, &ev) != nil {
										continue
									}
									if ev.Kind == "model.exchange" {
										var m map[string]json.RawMessage
										_ = json.Unmarshal(ev.Metadata, &m)
										b := contracts.DecodeContextBudget(m["context_budget"])
										if b == nil || b.Reservation == nil || b.TotalTokens != u.TotalTokens {
											t.Fatal("export lost budget", string(line))
										}
										found = true
									}
								}
							}
							if !found {
								t.Fatal("no exported model exchange")
							}
						}
					}

					if mode == "invalid-limit" {
						if len(result.WorkflowDiagnostics) != 6 || len(result.Attempts) != 0 || result.HarnessClaims != 0 {
							t.Fatal(result)
						}
						for i, d := range result.WorkflowDiagnostics[:5] {
							if d.Reason != "content_choice" || d.Stage != "arguments" || d.Stopping != "" || d.Tool != "attempt_execute" || d.CallID != fmt.Sprintf("bad-%d", i+1) {
								t.Fatal("lost separate rejection history", d)
							}
						}
						d := result.WorkflowDiagnostics[5]
						if d.Reason != "invalid_call_limit" || d.Stage != "termination" || d.Stopping != "invalid-call-limit" || d.Observed != 5 || d.Limit != 5 || d.Tool != "" || d.CallID != "" || d.FieldPath != "" {
							t.Fatal("lost terminal cause", d)
						}
					} else if budgetMode {
						if len(result.WorkflowDiagnostics) != 2 || result.WorkflowDiagnostics[1].Budget == nil || result.HarnessClaims != 0 {
							t.Fatal("missing token budget facts", result)
						}
					} else if unavailableEstimate {
						if result.HarnessClaims != 0 {
							t.Fatal("unavailable assessment counted as committed")
						}
					} else if result.HarnessClaims != 1 {
						t.Fatal("accepted assessment missing from report", result)
					}
					if verb == "export" {
						data, e := os.ReadFile(filepath.Join(destination, "result-manifest.json"))
						if e != nil {
							t.Fatal(e)
						}
						if mode != "invalid-limit" && !budgetMode && !unavailableEstimate {
							files, err := filepath.Glob(filepath.Join(destination, "events", "*.jsonl"))
							if err != nil {
								t.Fatal(err)
							}
							selections := 0
							for _, file := range files {
								raw, err := os.ReadFile(file)
								if err != nil {
									t.Fatal(err)
								}
								for _, line := range bytes.Split(raw, []byte("\n")) {
									if len(line) == 0 {
										continue
									}
									var event struct {
										Kind     string
										Metadata struct {
											Selections []map[string]any `json:"observation_selections"`
										}
									}
									if err = json.Unmarshal(line, &event); err != nil {
										t.Fatal(err)
									}
									if event.Kind == "workflow.diagnostic" {
										selections += len(event.Metadata.Selections)
									}
								}
							}
							if selections != expected && mode != "pagination-corrected" {
								t.Fatalf("exported %d observation selections; want %d", selections, expected)
							}
						}
						if mode == "invalid-limit" {
							if !bytes.Contains(data, []byte("invalid-call-limit")) {
								t.Fatal("export lost stopping cause")
							}
							markdown, err := os.ReadFile(filepath.Join(destination, "report.md"))
							if err != nil {
								t.Fatal(err)
							}
							for _, fact := range []string{"Harness stopped after 5 invalid tool calls (configured limit 5)", "No final assessment was committed", "Preceding tool rejection (separate from the stopping cause)"} {
								if !bytes.Contains(markdown, []byte(fact)) {
									t.Fatalf("exported report lost %q: %s", fact, markdown)
								}
							}
							files, err := filepath.Glob(filepath.Join(destination, "events", "*.jsonl"))
							if err != nil {
								t.Fatal(err)
							}
							var diagnostics []campaign.WorkflowDiagnostic
							for _, file := range files {
								events, err := os.ReadFile(file)
								if err != nil {
									t.Fatal(err)
								}
								for _, line := range bytes.Split(bytes.TrimSpace(events), []byte("\n")) {
									var event struct {
										Kind     string
										Metadata struct{ Diagnostic campaign.WorkflowDiagnostic }
									}
									if err := json.Unmarshal(line, &event); err != nil {
										t.Fatal(err)
									}
									if event.Kind == "workflow.diagnostic" {
										diagnostics = append(diagnostics, event.Metadata.Diagnostic)
									}
								}
							}
							actual, _ := json.Marshal(diagnostics)
							want, _ := json.Marshal(result.WorkflowDiagnostics)
							if !bytes.Equal(actual, want) {
								t.Fatalf("exported events differ from retained diagnostics: %s; want %s", actual, want)
							}
						}
					}
				}
				if budgetMode {
					consumed, remaining := "493460", "30828"
					if mode == "budget-002" {
						consumed, remaining = "502198", "22090"
					}
					if verb == "inspect" {
						for _, fact := range []string{`"kind":"model-tokens"`, consumed, remaining, "36864", "524288"} {
							compact := bytes.ReplaceAll(raw, []byte(" "), nil)
							if !bytes.Contains(compact, []byte(fact)) {
								t.Fatalf("inspection lost %s: %s", fact, raw)
							}
						}
					}
					if verb == "export" {
						markdown, err := os.ReadFile(filepath.Join(destination, "report.md"))
						if err != nil {
							t.Fatal(err)
						}
						events, err := os.ReadFile(filepath.Join(destination, "events", "000001.jsonl"))
						if err != nil {
							t.Fatal(err)
						}
						for _, fact := range []string{consumed, remaining, "36864", "524288"} {
							if !bytes.Contains(markdown, []byte(fact)) || !bytes.Contains(events, []byte(fact)) {
								t.Fatalf("export lost %s", fact)
							}
						}
						if !bytes.Contains(markdown, []byte("Harness could not request another model response")) || !bytes.Contains(events, []byte("invalid_structure")) {
							t.Fatal("lost separate causes")
						}
						t.Log("budget summary retained in report and event export")
					}
				}
				if mode == "invalid-limit" && verb == "inspect" {
					var inspect struct {
						Diagnostic *campaign.WorkflowDiagnostic `json:"workflow_diagnostic"`
					}
					if json.Unmarshal(raw, &inspect) != nil || inspect.Diagnostic == nil || inspect.Diagnostic.Stopping != "invalid-call-limit" || inspect.Diagnostic.Observed != 5 || inspect.Diagnostic.Limit != 5 || inspect.Diagnostic.Reason != "invalid_call_limit" || inspect.Diagnostic.Stage != "termination" || inspect.Diagnostic.Tool != "" || inspect.Diagnostic.CallID != "" || inspect.Diagnostic.FieldPath != "" {
						t.Fatal(string(raw))
					}
					t.Log("separate inspection:", inspect.Diagnostic.Message())
				}
			}
			t.Log("controlled peer:", output.String())
		})
	}
}
