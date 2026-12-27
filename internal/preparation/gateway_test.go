//go:build linux || darwin

package preparation_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/gatewayrelease"
	"github.com/intrusiveai/operator_sandbox/internal/modelcodec"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
)

// Everything a real campaign launch sends must be listed under its own mode in the
// release's gateway compatibility file: the prompt and every tool.
func TestGatewayCompatibilityCoversRealLaunches(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("startup contacted target") }))
	defer srv.Close()
	standard, web, encryption := fixture(t), fixture(t), fixture(t)
	httpInput(t, &web, srv)
	everySurface, _ := allSurfacesInput(t)
	pqcInput(t, levelRoute, `"target_output","transport_handshake"`, "")(&encryption)
	live := func(in preparation.Input) func(*testing.T) (*preparation.Target, error) {
		return func(*testing.T) (*preparation.Target, error) { return preparation.Build(in) }
	}
	task := func(save func(*testing.T, string) *modes.Work) func(*testing.T) (*preparation.Target, error) {
		return func(t *testing.T) (*preparation.Target, error) {
			root := t.TempDir()
			_ = os.Chmod(root, 0700)
			return preparation.BuildTask(context.Background(), standard.Protocol, "campaign-1", save(t, root))
		}
	}
	raw, err := gatewayrelease.Compatibility(standard.Protocol)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Modes map[string]struct {
			Prompt string
			Tools  map[string][]string
		}
	}
	if err = json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	covered := map[string]bool{gatewayrelease.ProbeMode: true} // Its own tests compare the probe.
	for _, tc := range []struct {
		name, mode string
		build      func(*testing.T) (*preparation.Target, error)
	}{
		{"interceptor target", contracts.ModeAttackSimulation, live(standard)},
		{"HTTP target", contracts.ModeAttackSimulation, live(web)},
		{"every injection surface", contracts.ModeAttackSimulation, live(everySurface)},
		{"encryption levels", contracts.ModePQCTesting, live(encryption)},
		{"source review", contracts.ModeCodeReview, task(savedReview)},
		{"file from source", contracts.ModeArtifactGeneration, task(savedBlueprint)},
		{"file without source", contracts.ModeArtifactGeneration, task(savedScenarios)},
	} {
		covered[tc.mode] = true
		t.Run(tc.name, func(t *testing.T) {
			target, err := tc.build(t)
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
				if sum := sha256.Sum256([]byte(prompt)); err != nil || hex.EncodeToString(sum[:]) != file.Modes[tc.mode].Prompt {
					t.Fatalf("%s: the prompt is not the one listed for %s: %v", purpose, tc.mode, err)
				}
				hashes, err := gatewayrelease.ToolHashes(request)
				if err != nil {
					t.Fatal(err)
				}
				if tools >= 0 && len(hashes) != tools || tools < 0 && len(hashes) == 0 {
					t.Fatalf("%s request has %d tools", purpose, len(hashes))
				}
				for tool, hash := range hashes {
					if !slices.Contains(file.Modes[tc.mode].Tools[tool], hash) {
						t.Errorf("%s: tool %s (%s) is not listed for %s", purpose, tool, hash, tc.mode)
					}
				}
			}
		})
	}
	for id := range file.Modes {
		if !covered[id] {
			t.Errorf("no launch of mode %s was compared", id)
		}
	}
}
