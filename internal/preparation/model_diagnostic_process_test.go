//go:build linux || darwin

package preparation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/credentials"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
)

type diagnosticCredential struct{}

func (diagnosticCredential) Resolve(context.Context, string) (credentials.Resolution, error) {
	return credentials.Resolution{Value: "synthetic-provider-key"}, nil
}

// Production Python bootstrap/dispatch + Go campaign service + real HTTPS client,
// followed by independent CLI processes. Docker/Interceptor are controlled peers;
// this does not claim native Docker or live provider qualification.
func TestPythonProcessModelDiagnosticInspectionAndExport(t *testing.T) {
	if os.Getenv("OPERATOR_HARNESS_INTEGRATION") != "1" {
		t.Skip("set OPERATOR_HARNESS_INTEGRATION=1 with sibling Harness and Python environment")
	}
	binary := processCLI(t)
	for _, transport := range []string{"fifo", "spool"} {
		for _, mode := range []string{"http-rejection", "contract-invalid", "usage-input", "usage-both"} {
			// Error categories are transport-independent; keep a rejection/export smoke on spool.
			if transport == "spool" && mode != "http-rejection" {
				continue
			}
			status := 200
			if mode == "http-rejection" {
				status = 400
			}
			t.Run(fmt.Sprintf("%s/%s", transport, mode), func(t *testing.T) {
				usageFailure := strings.HasPrefix(mode, "usage-")
				var completion atomic.Int64
				var calls atomic.Int32
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if usageFailure {
						var request struct {
							Completion int64 `json:"max_completion_tokens"`
						}
						if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
							t.Error(err)
						}
						completion.Store(request.Completion)
					} else {
						_, _ = io.Copy(io.Discard, r.Body)
					}
					w.Header().Set("Content-Type", "application/json")
					w.Header().Set("X-Request-Id", "req_0123456789abcdef0123456789abcdef")
					if transport == "spool" && status == 400 {
						w.Header().Set("X-Request-Id", "unsupported-request-id-format")
					}
					w.Header().Set("X-Private", "synthetic-private-header")
					w.WriteHeader(status)
					if usageFailure {
						input := int64(10001)
						if mode == "usage-both" {
							input = 10000 + completion.Load()
						}
						fmt.Fprintf(w, `{"id":"chat-local-1","object":"chat.completion","created":1,"model":"test-model","choices":[{"index":0,"message":{"role":"assistant","content":"synthetic-private-body"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":3,"total_tokens":%d}}`, input, input+3)
						return
					}
					fmt.Fprint(w, `{"error":{"code":"unsupported_parameter","type":"invalid_request_error","param":"temperature","message":"Parameter temperature is unsupported; api_key=synthetic-provider-key","debug":"synthetic-private-body"}}`)
				}))
				defer server.Close()
				p, e := modelprovider.Parse(encode(map[string]any{
					"api_version": modelprovider.Version, "id": "test", "provider": "openai-chat", "codec_id": "openai-chat-text-tools-v1", "model": "test-model",
					"endpoint": server.URL + "/v1/chat/completions", "authentication": "secret-store", "credential_id": "fixture-key",
					"maximum_prompt_tokens": 10000, "maximum_completion_tokens": 4096, "maximum_response_bytes": 65536,
					"ca_certificates_pem": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
					"codec_options":       map[string]any{"instruction_role": "developer", "response_models": []string{"test-model"}},
				}))
				if e != nil {
					t.Fatal(e)
				}
				client, e := modelprovider.New(context.Background(), p, diagnosticCredential{})
				if e != nil {
					t.Fatal(e)
				}
				defer client.Close()
				r := newProcessRun(t, processCase{transport: transport, prompt: "default", modelProvider: client})
				r.failed(t)
				d := r.service.ModelFailure()
				if d == nil || d.HTTPStatus != status || d.Provider != "openai-chat" || d.OperationID != "model-generate-0000000000000001" || calls.Load() != 1 {
					t.Fatalf("diagnostic=%+v calls=%d", d, calls.Load())
				}
				if transport == "spool" && status == 400 {
					if d.RequestID != "" || d.Omissions.RequestID != "unrecognized_format" {
						t.Fatal("missing omission reason", d)
					}
				} else if d.RequestID == "" {
					t.Fatal("request ID missing", d)
				}
				category := "http_rejection"
				if status == 200 {
					category = "response_validation"
				}
				if usageFailure {
					u := d.UsageAllowance
					input := int64(10001)
					if mode == "usage-both" {
						input = 10000 + completion.Load()
					}
					if d.Reason != "usage_exceeds_reservation" || u.InputTokens != input || u.OutputTokens != 3 || u.TotalTokens != input+3 || u.MaximumPromptTokens != 10000 || u.RequestedCompletionTokens != completion.Load() || (u.ReservedTokens <= completion.Load() || u.ReservedTokens > 10000+completion.Load()) || !u.PromptAllowanceExceeded || u.TotalReservationExceeded != (u.TotalTokens > u.ReservedTokens) {
						t.Fatal("usage diagnostics lost", d)
					}
				} else if d.UsageAllowance != (modelprovider.UsageAllowance{}) {
					t.Fatal("unvalidated counts retained", d)
				}
				if d.Category != category {
					t.Fatal(d)
				}
				if status == 400 && (d.ProviderMessage != "Parameter temperature is unsupported; api_key=[REDACTED]" || d.ProviderType != "invalid_request_error" || d.ProviderParameter != "temperature" || d.ProviderCode != "unsupported_parameter") {
					t.Fatalf("provider detail lost: %+v", d)
				}
				r.native.mu.Lock()
				closed := r.native.closed
				nativeCalls := append([]string{}, r.native.calls...)
				r.native.mu.Unlock()
				if !closed {
					t.Fatal("target left open")
				}
				for _, call := range nativeCalls {
					if strings.Contains(call, "attempt") || strings.Contains(call, "injection.arm") {
						t.Fatal("target invoked", call)
					}
				}
				if e = r.channel.Close(); e != nil {
					t.Fatal(e)
				}
				if e = r.channel.CleanupAfterExit(true); e != nil {
					t.Fatal(e)
				}
				if e = r.tree.Discard(); e != nil {
					t.Fatal(e)
				}
				if _, e = os.Stat(r.ipc); !os.IsNotExist(e) {
					t.Fatal("transport not removed", e)
				}
				if e = r.service.Admit(context.Background(), r.launch.Inputs); e == nil {
					t.Fatal("failed campaign resumed")
				}
				count := 0
				_, e = campaign.Inspect(r.root, "campaign-1", func(event campaign.Event) error {
					if event.Kind == "model.exchange" {
						count++
						if status == 400 && len(event.Content) != 0 {
							t.Fatal("HTTP error body retained")
						}
						if status == 200 && (len(event.Content) != 1 || event.Content[0].Role != "provider-response-rejected-untrusted") {
							t.Fatal("rejected response evidence missing")
						}
					}
					return nil
				})
				if e != nil || count != 1 {
					t.Fatal(count, e)
				}
				cli := func(args ...string) []byte {
					t.Helper()
					ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, binary, args...)
					var stderr bytes.Buffer
					cmd.Stderr = &stderr
					out, err := cmd.Output()
					if err != nil {
						t.Fatal(args, err, stderr.String(), string(out))
					}
					return out
				}
				for _, verb := range []string{"inspect", "status"} {
					args := []string{verb, "--state-root", r.root, "--campaign", "campaign-1"}
					if verb == "status" {
						args = append([]string{"campaign"}, args...)
					}
					raw := cli(args...)
					var inspected struct {
						Diagnostic *modelprovider.Diagnostic `json:"model_diagnostic"`
					}
					if e = json.Unmarshal(raw, &inspected); e != nil || inspected.Diagnostic == nil || *inspected.Diagnostic != *d {
						t.Fatal("separate inspection differs", string(raw), e)
					}
					t.Logf("operatorctl %s --campaign campaign-1: %s", verb, encode(inspected.Diagnostic))
				}
				for _, verb := range []string{"report", "export"} {
					args := []string{verb, "--state-root", r.root, "--campaign", "campaign-1"}
					output := filepath.Join(t.TempDir(), "export")
					if verb == "export" {
						args = append(args, "--output", output)
					}
					raw := cli(args...)
					var receipt reporting.Receipt
					if e = json.Unmarshal(raw, &receipt); e != nil {
						t.Fatal(e, string(raw))
					}
					result := reportResult(t, r.root, receipt)
					if len(result.ModelFailures) != 1 || result.ModelFailures[0] != *d || len(result.Attempts) != 0 || result.TargetClosure != "confirmed" {
						t.Fatalf("bad result %+v", result)
					}
					if usageFailure {
						if result.Usage["model_tokens"] != d.UsageAllowance.TotalTokens || result.Usage["model_tokens_unconfirmed_reserved"] != 0 || result.Usage["model_tokens_budget_charged"] != d.UsageAllowance.TotalTokens {
							t.Fatal("validated usage not settled", result.Usage)
						}
					} else if result.Usage["model_tokens"] != 0 || result.Usage["model_tokens_unconfirmed_reserved"] <= 0 || result.Usage["model_tokens_budget_charged"] != result.Usage["model_tokens_unconfirmed_reserved"] {
						t.Fatal("reservation presented as usage", result.Usage)
					}
					if verb == "export" {
						if usageFailure {
							markdown, err := os.ReadFile(filepath.Join(output, "report.md"))
							if err != nil || !strings.Contains(string(markdown), d.Summary()) {
								t.Fatal("missing human-readable usage", err, string(markdown))
							}
							for _, line := range strings.Split(d.UsageDetailsText(), "\n") {
								if !strings.Contains(string(markdown), line) {
									t.Fatal("missing usage comparison", line)
								}
							}
						}
						diagnosticFound := false
						e = filepath.WalkDir(output, func(path string, entry os.DirEntry, err error) error {
							if err != nil {
								return err
							}
							if entry.IsDir() {
								return nil
							}
							b, err := os.ReadFile(path)
							if err != nil {
								return err
							}
							if bytes.Contains(b, []byte(`"diagnostic"`)) && bytes.Contains(b, []byte(d.OperationID)) {
								diagnosticFound = true
								if usageFailure && !bytes.Contains(b, []byte(`"usage_allowance"`)) {
									t.Fatal("export removed numeric diagnostic", path)
								}
							}
							for _, secret := range []string{"synthetic-provider-key", "synthetic-private-header"} {
								if bytes.Contains(b, []byte(secret)) {
									t.Fatal("export leaked secret", path)
								}
							}
							return nil
						})
						if e != nil || !diagnosticFound {
							t.Fatal("missing exported event diagnostic", e)
						}
					}
				}
				e = filepath.WalkDir(r.root, func(path string, entry os.DirEntry, err error) error {
					if err != nil {
						return err
					}
					if entry.IsDir() {
						return nil
					}
					b, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					for _, secret := range []string{"synthetic-provider-key", "synthetic-private-header"} {
						if bytes.Contains(b, []byte(secret)) {
							t.Fatal("retained secret", path)
						}
					}
					return nil
				})
				if e != nil {
					t.Fatal(e)
				}
			})
		}
	}
}
