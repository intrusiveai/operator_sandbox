//go:build linux || darwin

package gatewayrelease

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	SchemaVersion int                 `json:"schema_version"`
	Prompts       []string            `json:"prompts"`
	Tools         map[string][]string `json:"tools"`
}

func TestCompatibilityIsStableAndListsEveryForm(t *testing.T) {
	p := protocol(t)
	first, err := Compatibility(p)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Compatibility(p)
	if err != nil || !bytes.Equal(first, again) {
		t.Fatal("the same release gave different bytes", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(first))
	decoder.DisallowUnknownFields()
	var f file
	if err = decoder.Decode(&f); err != nil {
		t.Fatal(err)
	}
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	surfaces, err := p.InjectionSurfaces()
	if err != nil || len(surfaces) == 0 {
		t.Fatal(surfaces, err)
	}
	if f.SchemaVersion != 1 || len(f.Prompts) != 1+len(modes.All()) || !hex64.MatchString(f.Prompts[0]) || len(first) > 1<<20 {
		t.Fatalf("file shape: %+v", f)
	}
	for i, mode := range modes.All() {
		if f.Prompts[i+1] != sum(string(mode.Prompt())) {
			t.Fatalf("the %s prompt is not listed", mode.ID)
		}
	}
	for _, name := range []string{"connection_test", "listener_probe"} {
		if len(f.Tools[name]) == 0 {
			t.Fatalf("%s is not listed", name)
		}
	}
	for name, hashes := range f.Tools {
		want := 1
		if name == "finish" {
			want = 2 // a PQC test also requires pqc_results
		}
		if name == "reference_read" || name == "record_progress" {
			want = 2 // campaigns without a target have no scenarios or test evidence
		}
		if name == "attempt_execute" {
			want = 1 << len(surfaces) // one per set of surfaces, the empty set included
		}
		if len(hashes) != want || !slices.IsSorted(hashes) || len(slices.Compact(slices.Clone(hashes))) != want {
			t.Fatalf("%s has %d forms, want %d distinct sorted hashes", name, len(hashes), want)
		}
		for _, hash := range hashes {
			if !hex64.MatchString(hash) {
				t.Fatalf("%s: %q", name, hash)
			}
		}
	}
	// The probe's prompt and tools, exactly as `qualify --live` sends them.
	profile, err := Profile()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := livequalification.FirstRequest(profile)
	if err != nil {
		t.Fatal(err)
	}
	var probe map[string]any
	if err = json.Unmarshal(raw, &probe); err != nil {
		t.Fatal(err)
	}
	prompt, err := SystemPrompt(probe)
	if err != nil || f.Prompts[0] != sum(prompt) {
		t.Fatal("probe prompt hash", err)
	}
	tools, err := ToolHashes(probe)
	if err != nil || len(tools) == 0 {
		t.Fatal(tools, err)
	}
	for name, hash := range tools {
		if !slices.Contains(f.Tools[name], hash) {
			t.Fatalf("probe tool %s is not listed", name)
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
	listed, err := Compatibility(p)
	if err != nil {
		t.Fatal(err)
	}
	var f file
	if err = json.Unmarshal(listed, &f); err != nil || !slices.Contains(f.Tools["attempt_execute"], fromGeneric["attempt_execute"]) {
		t.Fatal("selected form is not listed", err)
	}
}

// The publisher checks only the sample's shape, so this is the check that the
// gateway accepts it: its prompt and every tool are in the same release's file.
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
	prompt, err := SystemPrompt(request)
	if err != nil {
		t.Fatal(err)
	}
	tools, err := ToolHashes(request)
	if err != nil || len(tools) == 0 {
		t.Fatal(tools, err)
	}
	compatibility, err := Compatibility(protocol(t))
	if err != nil {
		t.Fatal(err)
	}
	var f file
	if err = json.Unmarshal(compatibility, &f); err != nil || !slices.Contains(f.Prompts, sum(prompt)) {
		t.Fatal("the sample's prompt is not listed", err)
	}
	for name, hash := range tools {
		if !slices.Contains(f.Tools[name], hash) {
			t.Fatalf("the sample's tool %s is not listed", name)
		}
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
	tools, err := ToolHashes(sample.Request)
	if err != nil {
		t.Fatal(err)
	}
	compatibility, err := Compatibility(p)
	if err != nil {
		t.Fatal(err)
	}
	var f file
	if err = json.Unmarshal(compatibility, &f); err != nil {
		t.Fatal(err)
	}
	// Tools of the other modes do not belong in an attack campaign.
	others := []string{"connection_test", "listener_probe", "source_list", "source_search", "source_read", "finish_outputs"}
	for name := range f.Tools {
		if (tools[name] == "") != slices.Contains(others, name) {
			t.Fatalf("sample tool %s: %q", name, tools[name])
		}
	}
	for name, hash := range tools {
		if !slices.Contains(f.Tools[name], hash) {
			t.Fatalf("sample tool %s is not listed", name)
		}
	}
	for _, bad := range [][2]string{{"0.1.7", "v0.1.7"}, {"v0.1.7", "latest"}, {"v0.1.7", ""}} {
		if _, err := CampaignSample(p, bad[0], bad[1]); err == nil {
			t.Fatal("accepted versions", bad)
		}
	}
}
