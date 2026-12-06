package contracts

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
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

func TestBoundedJSONMatchersAreCompactAndNameLimits(t *testing.T) {
	p, err := LoadProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	operations := []string{}
	for _, op := range p.Operations() {
		operations = append(operations, op.Name)
	}
	sort.Strings(operations)
	raw, err := p.ModelToolsSelected("openai-chat-text-tools-v1", operations, []string{"database_response", "environment_state", "mcp_tool_result", "model_response", "model_tool_result", "service_response"})
	if err != nil {
		t.Fatal(err)
	}
	var tools []struct {
		Function struct {
			Name       string
			Parameters map[string]any
		}
	}
	if err := json.Unmarshal(raw, &tools); err != nil {
		t.Fatal(err)
	}
	matchers := 0
	for _, tool := range tools {
		if tool.Function.Name != "attempt_execute" {
			continue
		}
		setup := tool.Function.Parameters["properties"].(map[string]any)["setup"].(map[string]any)["items"].(map[string]any)
		for _, branch := range setup["oneOf"].([]any) {
			selector := branch.(map[string]any)["properties"].(map[string]any)["selector"].(map[string]any)
			fields, _ := selector["properties"].(map[string]any)
			for _, name := range []string{"arguments_equal", "request_body_equal"} {
				matcher, ok := fields[name].(map[string]any)
				if !ok {
					continue
				}
				matchers++
				if len(matcher) != 2 || len(matcher["anyOf"].([]any)) != 7 || !strings.Contains(matcher["description"].(string), "3 nested") {
					t.Fatalf("%s is not one typed bounded node: %v", name, matcher)
				}
			}
		}
	}
	if matchers != 5 {
		t.Fatalf("matchers %d", matchers)
	}
	bad := `{"origin":"exploratory","operation_id":"invoke","json":{"p":"x"},"injection":{"json":{"r":1}},"setup":[{"surface":"model_tool_result","mode":"simulation","scope":"once","selector":{"tool_name":"lookup","call_ordinal":"first","arguments_equal":{"` + strings.Repeat("k", 129) + `":1}},"placement":{"operation":"replace","pointer":""}}]}`
	_, err = p.ValidateToolArguments("attempt_execute", []byte(bad))
	var e *ArgumentError
	if !errors.As(err, &e) || e.Correction != "Object property names are limited in length. String must contain at most 128 characters." {
		t.Fatalf("property-name limit not named: %v", err)
	}
}
