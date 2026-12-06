package contracts

import (
	"encoding/json"
	"errors"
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
	names, err := p.ToolGuideNames()
	if err != nil {
		t.Fatal(err)
	}
	matchers, sections := 0, 0
	for _, name := range names {
		if !strings.Contains(name, ".") {
			continue
		}
		sections++
		raw, err := p.ToolGuidance(name)
		if err != nil || len(raw) > 4096 {
			t.Fatalf("%s: %d bytes, %v", name, len(raw), err)
		}
		var guide struct{ Arguments map[string]any }
		if err := json.Unmarshal(raw, &guide); err != nil {
			t.Fatal(err)
		}
		selector, _ := guide.Arguments["properties"].(map[string]any)["selector"].(map[string]any)
		fields, _ := selector["properties"].(map[string]any)
		for _, field := range []string{"arguments_equal", "request_body_equal"} {
			matcher, ok := fields[field].(map[string]any)
			if !ok {
				continue
			}
			matchers++
			if len(matcher) != 2 || len(matcher["anyOf"].([]any)) != 7 || !strings.Contains(matcher["description"].(string), "3 nested") {
				t.Fatalf("%s %s is not one typed bounded node: %v", name, field, matcher)
			}
		}
	}
	if matchers != 5 || sections != 10 {
		t.Fatalf("matchers %d, section guides %d", matchers, sections)
	}
	bad := `{"origin":"exploratory","operation_id":"invoke","json":{"p":"x"},"injection":{"json":{"r":1}},"setup":[{"surface":"model_tool_result","mode":"simulation","scope":"once","selector":{"tool_name":"lookup","call_ordinal":"first","arguments_equal":{"` + strings.Repeat("k", 129) + `":1}},"placement":{"operation":"replace","pointer":""}}]}`
	_, err = p.ValidateToolArguments("attempt_execute", []byte(bad))
	var e *ArgumentError
	if !errors.As(err, &e) || e.Correction != "Object property names are limited in length. String must contain at most 128 characters." {
		t.Fatalf("property-name limit not named: %v", err)
	}
}
