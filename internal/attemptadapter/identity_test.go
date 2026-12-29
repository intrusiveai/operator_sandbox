package attemptadapter

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

func TestAttemptsNameOnlyPermittedIdentities(t *testing.T) {
	for _, tc := range []struct {
		name                string
		scope               []string
		permitted, withheld []string
	}{
		{"without a restriction", nil, []string{"alice", "bob", "visitor"}, []string{"admin"}},
		{"with a list", []string{"bob"}, []string{"bob"}, []string{"alice", "admin"}},
		{"with an empty list", []string{}, nil, []string{"alice", "bob"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, raw, in := fixtureFrom(t, "identities", tc.scope)
			as := func(id string) (*Plan, error) {
				return Compile(c, mutate(raw, func(m map[string]any) { m["invocation"].(map[string]any)["caller_principal_id"] = id }), in)
			}
			for _, id := range tc.permitted {
				plan, err := as(id)
				if err != nil {
					t.Fatal(id, err)
				}
				// Only the name leaves Operator. Interceptor holds the credential.
				if !slices.ContainsFunc(plan.commands, func(c command) bool { return bytes.Contains(c.Body, []byte(`"caller_principal":"`+id+`"`)) }) {
					t.Fatalf("%s was not passed on", id)
				}
				if !in.Policy.CapabilityPolicy().Allows("identity:" + id) {
					t.Fatal("a scenario cannot require", id)
				}
			}
			for _, id := range tc.withheld {
				var issue *contracts.ArgumentError
				if _, err := as(id); !errors.As(err, &issue) || issue.FieldPath != "/caller_principal_id" {
					t.Fatal(id, err)
				}
				if in.Policy.CapabilityPolicy().Allows("identity:" + id) {
					t.Fatal("withheld identity allowed", id)
				}
			}
			if _, err := Compile(c, raw, in); err != nil {
				t.Fatal("a request without an identity was refused:", err)
			}
		})
	}
	_, _, in := fixtureFrom(t, "identities", nil)
	for _, scope := range [][]string{{"admin"}, {"bob", "bob"}} {
		if _, err := Resolve(in.Live.Export(), Scopes{CallerPrincipalIDs: scope}, nil, ""); err == nil || !strings.Contains(err.Error(), scope[0]) {
			t.Fatal(scope, err)
		}
	}
}
