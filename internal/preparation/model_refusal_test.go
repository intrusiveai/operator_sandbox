package preparation_test

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/campaignservice"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
)

// A controlled HTTP-200 refusal is delivered unchanged to the peer; unavailable
// finish and owned cleanup still work. A separate CLI process exports disk facts.
func TestModelRefusalFinishAndIndependentExport(t *testing.T) {
	policy, request, result := namedModelFixture(t, "anthropic-model-codec.json", "anthropic: native text including cache counts")
	response := result["response"].(map[string]any)
	response["stop_reason"] = "refusal"
	response["stop_details"] = map[string]any{"type": "refusal", "category": "cyber", "explanation": "Controlled safeguards flagged this message. api_key=synthetic-provider-key"}
	response["content"] = []any{map[string]any{"type": "text", "text": "I cannot complete this request."}}
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Write(encode(response))
	}))
	defer server.Close()
	profile, err := modelprovider.Parse(encode(map[string]any{
		"api_version": modelprovider.Version, "id": "test", "provider": "anthropic-messages", "codec_id": policy["codec_id"], "model": policy["request_model"],
		"endpoint": server.URL + "/messages", "anthropic_version": "2023-06-01", "authentication": "secret-store", "credential_id": "fixture-key",
		"maximum_prompt_tokens": 200, "maximum_completion_tokens": policy["max_tokens"], "maximum_response_bytes": 65536,
		"ca_certificates_pem": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		"codec_options":       map[string]any{"thinking": policy["thinking"]},
	}))
	if err != nil {
		t.Fatal(err)
	}
	client, err := modelprovider.New(context.Background(), profile, diagnosticCredential{})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	s, native, _, writer, launch := serviceWithTemplate(t, 0, []string{"engine.model_generate", "engine.finish"}, func(c *campaignservice.Config) {
		c.Model = &campaignservice.ModelConfig{Policy: encode(policy), Provider: client, ProfileDigest: policy["profile_digest"].(string), Tools: encode(policy["tools"]), MaximumPromptTokens: 200}
	}, func(c map[string]any) {
		c["model"] = map[string]any{"codec_id": policy["codec_id"], "model_id": policy["request_model"], "features": []string{"text", "function-tools"}}
	})
	if err = s.Admit(context.Background(), launch); err != nil {
		t.Fatal(err)
	}
	request["request"].(map[string]any)["system"] = string(launch.Prompt)
	reply, err := s.Handle(context.Background(), stateWire("engine.model_generate", "model-refusal-1", 1, request), 0)
	if err != nil || !strings.Contains(string(reply), `"stop_reason":"refusal"`) || s.ModelFailure() != nil {
		t.Fatalf("refusal incorrectly failed relay: %s %v", reply, err)
	}
	reply, err = s.Handle(context.Background(), stateWire("engine.finish", "finish-1", 1, map[string]any{"finish_reason": "no-useful-next-experiment", "unavailable": map[string]any{"reason": "local-error"}}), 1)
	stateResult(t, reply, err)
	if !s.StopAccepted() {
		t.Fatal("finish not accepted")
	}
	if _, err = s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatal("provider retried")
	}
	native.mu.Lock()
	for _, op := range native.calls {
		if op == "application.invoke" {
			t.Error("unexpected target dispatch")
		}
	}
	native.mu.Unlock()
	dir, err := writer.EvidenceDirectory()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(dir)))
	writer.Close()
	output := filepath.Join(t.TempDir(), "export")
	cmd := exec.Command(processCLI(t), "export", "--state-root", root, "--campaign", "campaign-1", "--output", output)
	if raw, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("export %s %v", raw, err)
	}
	for _, file := range []string{"events/000001.jsonl", "result-manifest.json", "report.md"} {
		raw, err := os.ReadFile(filepath.Join(output, file))
		if err != nil {
			t.Fatal(err)
		}
		for _, fact := range []string{"model-refusal-1", "anthropic-messages", "cyber", "Controlled safeguards flagged"} {
			if !strings.Contains(string(raw), fact) {
				t.Fatalf("%s omits %s", file, fact)
			}
		}
		if strings.Contains(string(raw), "synthetic-provider-key") {
			t.Fatalf("credential in %s", file)
		}
	}
	markdown := string(read(t, filepath.Join(output, "report.md")))
	for _, fact := range []string{"without a committed assessment", "No target attempts were dispatched", "local-error", "Attack Harness model request"} {
		if !strings.Contains(markdown, fact) {
			t.Fatal("missing " + fact)
		}
	}
	receipt, err := reporting.Generate(context.Background(), root, "campaign-1", "")
	if err != nil {
		t.Fatal(err)
	}
	facts := reportResult(t, root, receipt)
	if len(facts.ModelRefusals) != 1 || facts.HarnessClaims != 0 || facts.AssessmentUnavailable == nil || len(facts.Attempts) != 0 {
		t.Fatalf("incorrect facts: %+v", facts)
	}
}
