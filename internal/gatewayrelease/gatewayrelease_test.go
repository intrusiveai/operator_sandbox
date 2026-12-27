//go:build linux || darwin

package gatewayrelease

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/livequalification"
	"github.com/intrusiveai/operator_sandbox/internal/modelcodec"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/schemas"
)

func protocol(t *testing.T) *contracts.Protocol {
	t.Helper()
	p, err := contracts.LoadProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func sum(text string) string {
	digest := sha256.Sum256([]byte(text))
	return hex.EncodeToString(digest[:])
}

type file struct {
	SchemaVersion int               `json:"schema_version"`
	Modes         map[string]listed `json:"modes"`
}

func compatibility(t *testing.T, p *contracts.Protocol) (file, []byte) {
	t.Helper()
	raw, err := Compatibility(p)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var f file
	if err = decoder.Decode(&f); err != nil {
		t.Fatal(err)
	}
	return f, raw
}

// covers reports the first thing in a request that its mode's entry does not list.
func covers(mode listed, request map[string]any) error {
	prompt, err := SystemPrompt(request)
	if err != nil {
		return err
	}
	if mode.Prompt != sum(prompt) {
		return errors.New("the prompt is not the mode's")
	}
	tools, err := ToolHashes(request)
	if err != nil {
		return err
	}
	for name, hash := range tools {
		if !slices.Contains(mode.Tools[name], hash) {
			return fmt.Errorf("tool %s is not listed", name)
		}
	}
	return nil
}

func TestCompatibilityIsStableAndListsEveryFormOfEachMode(t *testing.T) {
	p := protocol(t)
	f, first := compatibility(t, p)
	if _, again := compatibility(t, p); !bytes.Equal(first, again) {
		t.Fatal("the same release gave different bytes")
	}
	surfaces, err := p.InjectionSurfaces()
	if err != nil || len(surfaces) == 0 {
		t.Fatal(surfaces, err)
	}
	if f.SchemaVersion != 2 || len(f.Modes) != 1+len(modes.All()) || len(first) > 1<<20 {
		t.Fatalf("file shape: %+v", f)
	}
	for _, mode := range modes.All() {
		if f.Modes[mode.ID].Prompt != sum(string(mode.Prompt())) {
			t.Fatalf("the %s prompt is not its own", mode.ID)
		}
	}
	// Exactly each mode's tools, so none is accepted beside another mode's prompt.
	files := []string{"artifact_publish", "finish_outputs", "record_progress", "reference_read", "source_list", "source_read", "source_search"}
	for id, want := range map[string][]string{
		ProbeMode: {"reference_read", "snapshot_list"},
		contracts.ModeAttackSimulation: {"artifact_publish", "attempt_execute", "finish", "finish_artifact", "finish_unavailable", "injection_delete",
			"observation_read", "record_coverage", "record_hypothesis", "record_lineage", "record_progress", "reference_read", "restore_request",
			"scenario_select", "snapshot_inspect", "snapshot_list", "snapshot_request"},
		contracts.ModePQCTesting:         {"connection_test", "finish", "listener_probe", "observation_read", "record_progress", "reference_read", "scenario_select"},
		contracts.ModeCodeReview:         files,
		contracts.ModeArtifactGeneration: files,
	} {
		if got := slices.Sorted(maps.Keys(f.Modes[id].Tools)); !slices.Equal(got, want) {
			t.Fatalf("%s lists %v, want %v", id, got, want)
		}
	}
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for id, mode := range f.Modes {
		for name, hashes := range mode.Tools {
			want := 1
			if name == "attempt_execute" {
				want = 1 << len(surfaces) // one per set of surfaces, the empty set included
			}
			if len(hashes) != want || !slices.IsSorted(hashes) || len(slices.Compact(slices.Clone(hashes))) != want {
				t.Fatalf("%s %s has %d forms, want %d distinct sorted hashes", id, name, len(hashes), want)
			}
			for _, hash := range hashes {
				if !hex64.MatchString(hash) {
					t.Fatalf("%s %s: %q", id, name, hash)
				}
			}
		}
	}
}

// The Sandbox's encoder escapes <, > and &, and a generic parser reads numbers
// differently; neither changes the hashes the gateway computes.
func TestHashesSurviveTheWireEncoding(t *testing.T) {
	p := protocol(t)
	profile, err := Profile()
	if err != nil {
		t.Fatal(err)
	}
	prompt := "Assess <target> & report \"findings\" — naïve ✓\n\nEnd.\n"
	tools, err := p.ModelToolsSelected(profile.Settings().Codec, []string{"engine.attempt_execute", "engine.injection_delete"}, []string{"model_response"})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := profile.Policy(tools, []byte(prompt))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := modelcodec.Build(policy, []byte(`{"purpose":"generation","conversation":[{"role":"user","content":"Begin."}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(wire, []byte("\\u003ctarget\\u003e \\u0026 report")) {
		t.Fatal("expected the escaped wire form")
	}
	var generic map[string]any // float64 numbers, as most JSON parsers read them
	if err = json.Unmarshal(wire, &generic); err != nil {
		t.Fatal(err)
	}
	exact, err := decodeObject(wire)
	if err != nil {
		t.Fatal(err)
	}
	content, err := SystemPrompt(generic)
	if err != nil || content != prompt || sum(content) != sum(prompt) {
		t.Fatalf("prompt changed on the wire: %q %v", content, err)
	}
	fromGeneric, err := ToolHashes(generic)
	if err != nil {
		t.Fatal(err)
	}
	fromExact, err := ToolHashes(exact)
	if err != nil || fromExact["attempt_execute"] == "" || !maps.Equal(fromExact, fromGeneric) {
		t.Fatal(fromExact, fromGeneric, err)
	}
	f, _ := compatibility(t, p)
	if !slices.Contains(f.Modes[contracts.ModeAttackSimulation].Tools["attempt_execute"], fromGeneric["attempt_execute"]) {
		t.Fatal("selected form is not listed")
	}
}

// The publisher checks only the sample's shape, so this is the check that the
// gateway accepts it: the same release's file lists its prompt and every tool
// under the probe's own entry.
func TestSampleIsTheProbeAndItsReleaseFileListsIt(t *testing.T) {
	raw, err := Sample()
	if err != nil {
		t.Fatal(err)
	}
	again, err := Sample()
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatal("the same release gave different sample bytes", err)
	}
	profile, err := Profile()
	if err != nil {
		t.Fatal(err)
	}
	probe, err := livequalification.FirstRequest(profile)
	if err != nil || !bytes.Equal(raw, probe) {
		t.Fatal("the sample is not the probe's first request", err)
	}
	// The gateway's own shape checks (iservice internal/releases/sample.go),
	// which the publisher repeats.
	var shape struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Function map[string]any `json:"function"`
		} `json:"tools"`
	}
	if err = json.Unmarshal(raw, &shape); err != nil || len(raw) > 1<<20 || len(shape.Messages) == 0 || len(shape.Tools) == 0 || shape.Tools[0].Function == nil {
		t.Fatalf("sample shape: %v", err)
	}
	if _, ok := shape.Messages[0].Content.(string); !ok {
		t.Fatal("the first message has no string content")
	}
	request, err := decodeObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := compatibility(t, protocol(t))
	if err = covers(f.Modes[ProbeMode], request); err != nil {
		t.Fatal(err)
	}
}

func TestCampaignSampleIsACampaignsFirstRequest(t *testing.T) {
	p := protocol(t)
	mode, err := modes.Of(contracts.ModeAttackSimulation)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := CampaignSample(p, "v0.1.7", "v0.1.7-candidate.12345.1")
	if err != nil {
		t.Fatal(err)
	}
	again, err := CampaignSample(p, "v0.1.7", "v0.1.7-candidate.12345.1")
	if err != nil || !bytes.Equal(raw, again) {
		t.Fatal("sample is not stable", err)
	}
	var sample struct {
		OperatorSandbox string         `json:"operator_sandbox"`
		AttackHarness   string         `json:"attack_harness"`
		Request         map[string]any `json:"request"`
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&sample); err != nil {
		t.Fatal(err)
	}
	if sample.OperatorSandbox != "v0.1.7" || sample.AttackHarness != "v0.1.7-candidate.12345.1" {
		t.Fatal(sample.OperatorSandbox, sample.AttackHarness)
	}
	content, err := SystemPrompt(sample.Request)
	messages := sample.Request["messages"].([]any)
	if err != nil || sum(content) != sum(string(mode.Prompt())) || len(messages) != 2 || messages[0].(map[string]any)["role"] != "system" ||
		messages[1].(map[string]any)["content"] != OpeningMessage || sample.Request["model"] != "flint" {
		t.Fatalf("request: %v %v", messages, err)
	}
	f, _ := compatibility(t, p)
	entry := f.Modes[mode.ID]
	if err = covers(entry, sample.Request); err != nil {
		t.Fatal(err)
	}
	if tools := sample.Request["tools"].([]any); len(tools) != len(entry.Tools) {
		t.Fatalf("the sample has %d of the mode's %d tools", len(tools), len(entry.Tools))
	}
	for _, bad := range [][2]string{{"0.1.7", "v0.1.7"}, {"v0.1.7", "latest"}, {"v0.1.7", ""}} {
		if _, err := CampaignSample(p, bad[0], bad[1]); err == nil {
			t.Fatal("accepted versions", bad)
		}
	}
}
