package contracts

import (
	"encoding/json"
	"testing"

	"github.com/intrusiveai/operator_sandbox/schemas"
)

func TestTypedJSONToolsDoNotCoerce(t *testing.T) {
	p, err := LoadProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`{"message":"hi"}`, `[]`, `null`, `false`, `12`, `1.5`, `"123"`, `"true"`, `"{\"message\":\"hi\"}"`} {
		raw := []byte(`{"origin":"exploratory","operation_id":"invoke","json":` + value + `}`)
		n, e := p.NormalizeToolArguments("attempt_execute", raw, ToolResolution{CampaignID: "campaign-1", CallID: "call-1", Resources: map[string]ToolResource{}})
		if e != nil {
			t.Fatal(value, e)
		}
		actual, _ := json.Marshal(n.Arguments["input"].(map[string]any)["value"])
		if string(actual) != value {
			t.Fatalf("rewrote %s into %s", value, actual)
		}
		if _, e := p.ValidateToolArguments("artifact_publish", []byte(`{"purpose":"payload","media_type":"application/json","json":`+value+`}`)); e != nil {
			t.Fatal(e)
		}
	}
}
