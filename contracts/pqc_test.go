package contracts

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/intrusiveai/operator_sandbox/schemas"
)

func TestUsableHandshakes(t *testing.T) {
	raw, err := os.ReadFile("../schemas/fixtures/usable-handshakes.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Interface, Level string
		Usable                 bool
		Record                 map[string]any
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) == 0 {
		t.Fatal(err, len(cases))
	}
	for _, c := range cases {
		if got := UsableHandshake(c.Record, c.Interface, c.Level); got != c.Usable {
			t.Errorf("%s: usable %v", c.Name, got)
		}
	}
}

func TestToolGuidesMatchTheCampaign(t *testing.T) {
	p, err := LoadProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	pqc := []string{"engine.attempt_execute", "engine.connection_probe", "engine.finish"}
	attack := []string{"engine.attempt_execute", "engine.finish"}
	required := func(operations []string) []any {
		raw, err := p.ToolGuidance("finish", operations...)
		if err != nil {
			t.Fatal(err)
		}
		value, err := Decode(raw, OrdinaryLimit)
		if err != nil {
			t.Fatal(err)
		}
		return value.(map[string]any)["arguments"].(map[string]any)["required"].([]any)
	}
	if slices.Contains(required(attack), any("pqc_results")) || !slices.Contains(required(pqc), any("pqc_results")) || slices.Contains(required(nil), any("pqc_results")) {
		t.Fatal("pqc_results must be required only where connection probes are permitted")
	}
	names, err := p.ToolGuideNames(pqc...)
	if err != nil || slices.Contains(names, "attempt_execute") || !slices.Contains(names, "connection_test") {
		t.Fatal(names, err)
	}
}
