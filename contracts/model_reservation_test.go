package contracts

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/intrusiveai/operator_sandbox/schemas"
)

// Shared vectors exercise exchange semantics identically in Go and Python.
func TestEstimatedReservationExchanges(t *testing.T) {
	p, err := LoadProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("../schemas/fixtures/model-reservations.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name                   string
		Valid                  bool
		Model, Request, Result json.RawMessage
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			_, err := p.ValidateModelExchange(c.Model, c.Request, c.Result)
			if (err == nil) != c.Valid {
				t.Fatal(err)
			}
		})
	}
}
func TestLegacyContextBudgetRead(t *testing.T) {
	old := []byte(`{"input_tokens":100,"output_tokens":20,"total_tokens":120,"requested_completion_tokens":100,"reserved_tokens":1100,"remaining_prompt_tokens":900,"near_prompt_limit":false,"remaining_model_tokens":2000,"remaining_model_turns":2}`)
	if b := DecodeContextBudget(old); b == nil || b.Reservation != nil {
		t.Fatal(b)
	}
}
