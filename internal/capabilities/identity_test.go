package capabilities

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

func TestIdentitiesAreListedWithoutCredentials(t *testing.T) {
	read := func(name string) []byte {
		raw, err := os.ReadFile("../../schemas/fixtures/identities/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	raw, public := read("interceptor-export.json"), read("public-capabilities.json")
	e, err := Import(catalogForTest(t), public, raw, "delivery-example")
	if err != nil {
		t.Fatal(err)
	}
	if facts := e.ExecutionFacts().Identities; len(facts) != 3 || facts[0] != (IdentityCapability{"alice", "api_key", "An ordinary customer with one open order"}) {
		t.Fatal(facts)
	}
	n := e.native
	n.Digest = ""
	if !bytes.Equal(marshal(t, n), read("native-digest-input.json")) {
		t.Fatal("the list is not where Interceptor puts it")
	}

	// changed gives the manifest another list and its matching digest.
	changed := func(list string) []byte {
		input := read("native-digest-input.json")
		from, to := bytes.Index(input, []byte(`"identities":`))+len(`"identities":`), bytes.Index(input, []byte(`,"oracle_types":`))
		input = slices.Concat(input[:from], []byte(list), input[to:])
		return bytes.Replace(input, []byte(`"digest":""`), []byte(`"digest":"`+contracts.RawDigest(input)+`"`), 1)
	}
	for name, list := range map[string]string{
		"unknown sign-in": `[{"id":"alice","sign_in":"session_cookie"}]`,
		"listed twice":    `[{"id":"alice","sign_in":"basic"},{"id":"alice","sign_in":"basic"}]`,
		"with a secret":   `[{"id":"alice","sign_in":"api_key","api_key":"synthetic-key-alice-01"}]`,
	} {
		if _, err = FromNative(catalogForTest(t), changed(list), "delivery-example"); err == nil {
			t.Error("accepted a manifest with an identity", name)
		}
	}
	other, err := FromNative(catalogForTest(t), changed(`[{"id":"alice","sign_in":"api_key","description":"An ordinary customer with one open order"},{"id":"carol","sign_in":"api_key"}]`), "delivery-example")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(changes(e, other), "; "); !strings.Contains(got, "identity:bob") || !strings.Contains(got, "identity:carol") || strings.Contains(got, "identity:alice") {
		t.Fatal(got)
	}

	// An environment without users keeps the document it had before.
	plain, err := FromNative(catalogForTest(t), fixture(t, "interceptor-export.json"), "delivery-example")
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	_ = json.Unmarshal(plain.PublicJSON(), &document)
	if _, listed := document["capabilities"].(map[string]any)["identities"]; listed {
		t.Fatal("identities listed for an environment without any")
	}
}
