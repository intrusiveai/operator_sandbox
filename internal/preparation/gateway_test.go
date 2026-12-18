package preparation_test

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/gatewayrelease"
	"github.com/intrusiveai/operator_sandbox/internal/modelcodec"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
)

// Every tool a real campaign launch sends must be in the release's gateway
// compatibility file, and the gateway's prompt hash must be the hash of the
// Harness's shipped prompt bytes.
func TestGatewayCompatibilityCoversRealLaunches(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("startup contacted target") }))
	defer srv.Close()
	standard := fixture(t)
	web := fixture(t)
	httpInput(t, &web, srv)
	everySurface, _ := allSurfacesInput(t)
	raw, err := gatewayrelease.Compatibility(standard.Protocol)
	if err != nil {
		t.Fatal(err)
	}
	var file struct{ Tools map[string][]string }
	if err = json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for name, hashes := range file.Tools {
		for _, hash := range hashes {
			listed[name+" "+hash] = true
		}
	}
	for name, in := range map[string]preparation.Input{"interceptor target": standard, "HTTP target": web, "every injection surface": everySurface} {
		t.Run(name, func(t *testing.T) {
			target, err := preparation.Build(in)
			if err != nil {
				t.Fatal(err)
			}
			launch, err := target.BuildLaunch(launchConfig(t, target, "openai-chat-text-tools-v1"))
			if err != nil {
				t.Fatal(err)
			}
			for purpose, tools := range map[string]int{"generation": -1, "compaction": 0} {
				body := encode(map[string]any{"purpose": purpose, "conversation": []any{map[string]any{"role": "user", "content": gatewayrelease.OpeningMessage}}})
				native, err := modelcodec.Build(launch.ModelPolicy, body)
				if err != nil {
					t.Fatal(err)
				}
				var request map[string]any
				if err = json.Unmarshal(native, &request); err != nil {
					t.Fatal(err)
				}
				prompt, err := gatewayrelease.SystemPrompt(request)
				if err != nil || sha256.Sum256([]byte(prompt)) != sha256.Sum256(launch.Inputs.Prompt) {
					t.Fatalf("%s: prompt hash differs from the shipped prompt's: %v", purpose, err)
				}
				hashes, err := gatewayrelease.ToolHashes(request)
				if err != nil {
					t.Fatal(err)
				}
				if tools >= 0 && len(hashes) != tools || tools < 0 && len(hashes) == 0 {
					t.Fatalf("%s request has %d tools", purpose, len(hashes))
				}
				for tool, hash := range hashes {
					if !listed[tool+" "+hash] {
						t.Errorf("%s: tool %s (%s) is not in the gateway compatibility file", purpose, tool, hash)
					}
				}
			}
		})
	}
}
