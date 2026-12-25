package modes

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

// The approved attack prompt moved here from the Harness image unchanged.
const approvedAttackPrompt = "sha256:ba1e9daedb83c4865bfe53a7afabc00dafe5805d54fa379434644a862b84fe68"

func TestEveryModeIsComplete(t *testing.T) {
	raw, err := os.ReadFile("../../schemas/operations.json")
	if err != nil {
		t.Fatal(err)
	}
	var registry struct {
		Operations []struct {
			Name string `json:"name"`
		} `json:"operations"`
	}
	if err = json.Unmarshal(raw, &registry); err != nil || len(registry.Operations) == 0 {
		t.Fatal(err)
	}
	for _, mode := range All() {
		if same, err := Of(mode.ID); err != nil || same.ID != mode.ID {
			t.Fatal(mode.ID, err)
		}
		if _, _, err := contracts.ComposePrompt("default", mode.Prompt(), nil, nil); err != nil {
			t.Fatal(mode.ID, err)
		}
		if !mode.Allows("engine.finish") || !mode.Allows("engine.model_generate") {
			t.Fatal(mode.ID, "cannot finish")
		}
		for _, name := range mode.operations {
			found := false
			for _, o := range registry.Operations {
				found = found || o.Name == name
			}
			if !found {
				t.Fatal(mode.ID, "permits an unknown operation", name)
			}
		}
	}
}

func TestAttackPromptIsTheApprovedOne(t *testing.T) {
	mode, err := Of("")
	if err != nil || mode.ID != contracts.ModeAttackSimulation {
		t.Fatal("a record without a mode is an attack simulation", mode.ID, err)
	}
	if got := contracts.RawDigest(mode.Prompt()); got != approvedAttackPrompt {
		t.Fatal(got)
	}
}

func TestPQCPromptTreatsTargetTextAsEvidence(t *testing.T) {
	mode, _ := Of(contracts.ModePQCTesting)
	if text := string(mode.Prompt()); !strings.Contains(text, "evidence") || !strings.Contains(text, "instructions") {
		t.Fatal("the prompt does not say that target text is evidence, not instructions")
	}
}

func TestModesSelectTheirOwnTools(t *testing.T) {
	attack, _ := Of(contracts.ModeAttackSimulation)
	pqc, _ := Of(contracts.ModePQCTesting)
	for _, only := range []string{"engine.injection_delete", "engine.snapshot_create", "engine.artifact_publish"} {
		if !attack.Allows(only) || pqc.Allows(only) {
			t.Fatal(only)
		}
	}
	if attack.Allows(contracts.ConnectionProbe) || !pqc.Allows(contracts.ConnectionProbe) {
		t.Fatal("only PQC testing may probe a connection")
	}
}

func TestTheBundleDecidesTheMode(t *testing.T) {
	for bundle, want := range map[string]string{`{"scenarios":[]}`: contracts.ModeAttackSimulation, `{"pqc":{}}`: contracts.ModePQCTesting} {
		if got := ForBundle([]byte(bundle)).ID; got != want {
			t.Fatal(bundle, got)
		}
	}
	if _, err := Of("future-mode"); err != ErrMode {
		t.Fatal("an unknown mode was accepted", err)
	}
}
