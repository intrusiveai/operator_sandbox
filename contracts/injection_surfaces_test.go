package contracts

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/intrusiveai/operator_sandbox/schemas"
)

func TestEngineContextInjectionSurfaces(t *testing.T) {
	p, err := LoadProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../schemas/fixtures/context-injection-surfaces.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name     string   `json:"name"`
		Surfaces []string `json:"surfaces"`
		Valid    bool     `json:"valid"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	template, err := os.ReadFile("../schemas/fixtures/engine-context-example.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			var value map[string]any
			if err := json.Unmarshal(template, &value); err != nil {
				t.Fatal(err)
			}
			value["model"].(map[string]any)["tool_selection"] = map[string]any{"injection_surfaces": c.Surfaces}
			encoded, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.ValidateEngineContext(encoded)
			if (err == nil) != c.Valid {
				t.Fatalf("valid=%v: %v", c.Valid, err)
			}
		})
	}
}
