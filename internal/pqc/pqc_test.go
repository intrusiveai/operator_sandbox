package pqc

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

func reference(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../schemas/fixtures/encryption-levels/pqc-reference-public.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func create(t *testing.T, requirements string) ([]byte, []NotTested, error) {
	t.Helper()
	r, err := ParseRequirements([]byte(requirements))
	if err != nil {
		return nil, nil, err
	}
	return Create(r, reference(t), nil)
}

const enforcedEverywhere = `{"api_version":"operator.dev/pqc-requirements/v1alpha1","requirement":"enforced","interfaces":{"redis":{"requirement":"compatible"},"idle":{"exclude":"No client connects to it."}}}`

// Whatever Operator accepts also follows the published format.
func TestRequirementsFollowThePublishedFormat(t *testing.T) {
	const start = `{"api_version":"operator.dev/pqc-requirements/v1alpha1"`
	for rest, accepted := range map[string]bool{
		strings.TrimPrefix(enforcedEverywhere, start):                                                                   true,
		`,"requirement":"compatible","accepted_key_exchanges":["X25519MLKEM768"],"accepted_certificate_algorithms":[]}`: true,
		`,"requirement":"compatible","accepted_key_exchanges":null,"interfaces":null}`:                                  true,
		`}`:                         false,
		`,"requirement":"maximum"}`: false,
		`,"requirement":"enforced","interfaces":{"a":{}}}`:                        false,
		`,"requirement":"enforced","interfaces":{"a":{"exclude":" "}}}`:           false,
		`,"requirement":"enforced","interfaces":{"a":{"requirement":"maximum"}}}`: false,
		`,"requirement":"enforced","other":1}`:                                    false,
	} {
		_, err := ParseRequirements([]byte(start + rest))
		format := outputs.Fits("urn:operator:schema:pqc-requirements:v1alpha1", "the file", []byte(start+rest), contracts.ControlLimit)
		if (err == nil) != accepted || (format == nil) != accepted {
			t.Error(rest, err, format)
		}
	}
}

// A review of the source says which connections exist and what the code appears to use.
// It adds to what is reported, and changes nothing that is required or tested.
func TestReviewNeverChangesTheTest(t *testing.T) {
	without, _, err := create(t, enforcedEverywhere)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseRequirements([]byte(enforcedEverywhere))
	if err != nil {
		t.Fatal(err)
	}
	tls := []Use{{"Orders TLS", "library default", "unknown"}}
	connections := []Connection{
		{Component: "orders-db", Name: "Orders", Interface: "database", Uses: tls},
		{Component: "cache", Name: "Cache", Interface: "idle"},
		{Component: "help", Name: "Help pages", Interface: "help-pages"},
		{Component: "queue", Name: "Queue", Reason: "it is unsupported in the environment: " + strings.Repeat("é", 1200), Uses: tls},
	}
	with, notTested, err := Create(r, reference(t), connections)
	if err != nil {
		t.Fatal(err)
	}
	if c := connections; !c[0].Tested || c[0].Reason != "" || c[1].Tested || c[1].Reason != "No client connects to it." || c[2].Tested || c[3].Tested {
		t.Fatal(connections)
	}
	if n := notTested; len(n) != 4 || n[2].Interface != "connection:help" || !strings.Contains(n[2].Reason, "Help pages: the environment records no encryption for help-pages") || n[3].Interface != "connection:queue" || len([]rune(n[3].Reason)) != reasonLimit {
		t.Fatal(notTested)
	}
	var a, b map[string]any
	if json.Unmarshal(without, &a) != nil || json.Unmarshal(with, &b) != nil {
		t.Fatal("not JSON")
	}
	for _, bundle := range []map[string]any{a, b} {
		delete(bundle["pqc"].(map[string]any), "not_tested")
	}
	if !reflect.DeepEqual(a, b) {
		t.Fatal("the review changed the test")
	}
}

func TestCreateCoversEveryDeclaredLevel(t *testing.T) {
	bundle, notTested, err := create(t, enforcedEverywhere)
	if err != nil {
		t.Fatal(err)
	}
	again, _, err := create(t, enforcedEverywhere)
	if err != nil || !bytes.Equal(bundle, again) {
		t.Fatal("the same inputs gave different bytes", err)
	}
	if want := []NotTested{{"idle", "No client connects to it."}, {"plain", "no levels declared"}}; !slices.Equal(notTested, want) {
		t.Fatal(notTested)
	}
	plan, err := ReadPlan(bundle)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.Accepted.KeyExchanges, []string{"X25519MLKEM768", "SecP256r1MLKEM768", "SecP384r1MLKEM1024", "MLKEM1024"}) || plan.Accepted.Certificates == nil || len(plan.Accepted.Certificates) != 0 {
		t.Fatal(plan.Accepted)
	}
	levels, requirements := map[string][]string{}, map[string]string{}
	for _, s := range plan.Scenarios {
		levels[s.Test.Interface], requirements[s.Test.Interface] = s.Test.Levels, s.Test.Requirement
	}
	direct := []string{"pq", "pq-classical-cert", "classical-pq-cert", "classical-tls13", "tls12"}
	for id, want := range map[string][]string{"api": direct, "database": append(slices.Clone(direct), "no-encryption"), "interface": direct, "grpc-listener": direct} {
		if !slices.Equal(levels[id], want) {
			t.Fatal(id, levels[id])
		}
	}
	if requirements["redis"] != Compatible || requirements["database"] != Enforced || len(levels) != 11 {
		t.Fatal(requirements)
	}
	environment, err := Read(reference(t))
	if err != nil {
		t.Fatal(err)
	}
	if err = environment.Check(plan); err != nil {
		t.Fatal(err)
	}
}

func TestUnusableRequirementsAreNamed(t *testing.T) {
	const version = `"api_version":"operator.dev/pqc-requirements/v1alpha1"`
	for name, test := range map[string]struct{ file, want string }{
		"version":           {`{"requirement":"enforced"}`, "api_version must be"},
		"requirement":       {`{` + version + `}`, `requirement must be "compatible" or "enforced"`},
		"unknown field":     {`{` + version + `,"requirement":"enforced","level":"pq"}`, `unknown field "level"`},
		"repeated name":     {`{` + version + `,"requirement":"enforced","requirement":"compatible"}`, "repeats a name"},
		"unknown interface": {`{` + version + `,"requirement":"enforced","interfaces":{"orders":{"exclude":"x"}}}`, `no interface "orders"; its interfaces: api, database`},
		"both changes":      {`{` + version + `,"requirement":"enforced","interfaces":{"api":{"exclude":"x","requirement":"enforced"}}}`, `interface "api" needs either`},
		"neither change":    {`{` + version + `,"requirement":"enforced","interfaces":{"api":{}}}`, `interface "api" needs either`},
		"interface value":   {`{` + version + `,"requirement":"enforced","interfaces":{"api":{"requirement":"best"}}}`, `interface "api": requirement must be`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := create(t, test.file); !errors.Is(err, ErrRequirements) || !strings.Contains(err.Error(), test.want) {
				t.Fatal(err)
			}
		})
	}
}

// change edits the generated bundle or the capability document as plain JSON.
func change(t *testing.T, raw []byte, edit func(map[string]any)) []byte {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	edit(v)
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func scenarioTest(v map[string]any, id string) map[string]any {
	for _, s := range v["scenarios"].([]any) {
		if s.(map[string]any)["scenario_id"] == id {
			return s.(map[string]any)["pqc"].(map[string]any)
		}
	}
	return nil
}

func without(level string) func([]any) []any {
	return func(levels []any) []any {
		return slices.DeleteFunc(levels, func(v any) bool { return v == level })
	}
}

func TestCheckNamesWhatABundleLacks(t *testing.T) {
	bundle, _, err := create(t, enforcedEverywhere)
	if err != nil {
		t.Fatal(err)
	}
	drop := func(id, level string) func(map[string]any) {
		return func(v map[string]any) {
			test := scenarioTest(v, id)
			test["levels"] = without(level)(test["levels"].([]any))
		}
	}
	for name, test := range map[string]struct {
		edit func(map[string]any)
		want []string
	}{
		"older version left out":     {drop("database", "tls12"), []string{`interface "database"`, "leaves out", "tls12"}},
		"weaker exchange left out":   {drop("api", "classical-tls13"), []string{`interface "api"`, "leaves out", "classical-tls13"}},
		"plaintext left out":         {drop("database", "no-encryption"), []string{"withholds encryption", "no-encryption"}},
		"compatible may be shorter":  {drop("redis", "tls12"), nil},
		"one strong level is enough": {drop("api", "pq-classical-cert"), nil},
		"unknown level":              {func(v map[string]any) { scenarioTest(v, "api")["levels"] = []any{"quantum"} }, []string{`no level "quantum"`, "declared levels: pq"}},
		"unknown interface":          {func(v map[string]any) { scenarioTest(v, "api")["interface"] = "orders" }, []string{`interface "orders"`, "no encrypted service or listener"}},
		"interface tested twice":     {func(v map[string]any) { scenarioTest(v, "grpc")["interface"] = "api" }, []string{"already tests this interface"}},
		"no declared levels":         {func(v map[string]any) { scenarioTest(v, "api")["interface"] = "plain" }, []string{"declares no encryption levels"}},
		"unknown algorithm":          {func(v map[string]any) { v["pqc"].(map[string]any)["accepted_key_exchanges"] = []any{"RSA"} }, []string{`no key exchange named "RSA"`}},
	} {
		t.Run(name, func(t *testing.T) {
			environment, err := Read(reference(t))
			if err != nil {
				t.Fatal(err)
			}
			plan, err := ReadPlan(change(t, bundle, test.edit))
			if err != nil {
				t.Fatal(err)
			}
			err = environment.Check(plan)
			if (err == nil) != (test.want == nil) {
				t.Fatal(err)
			}
			for _, want := range test.want {
				if !errors.Is(err, ErrBundle) || !strings.Contains(err.Error(), want) {
					t.Fatalf("%v does not say %q", err, want)
				}
			}
		})
	}
	t.Run("the environment declares no such level", func(t *testing.T) {
		environment, err := Read(change(t, reference(t), func(v map[string]any) {
			for _, s := range v["capabilities"].(map[string]any)["services"].([]any) {
				if e, ok := s.(map[string]any)["encryption"].(map[string]any); ok {
					e["levels"] = without("tls12")(e["levels"].([]any))
				}
			}
		}))
		if err != nil {
			t.Fatal(err)
		}
		plan, _ := ReadPlan(change(t, bundle, func(v map[string]any) { drop("api", "tls12")(v) }))
		if err = environment.Check(plan); err == nil || !strings.Contains(err.Error(), "TLS 1.2 or lower, and the environment declares no such level") {
			t.Fatal(err)
		}
	})
	t.Run("no operation can be invoked", func(t *testing.T) {
		environment, err := Read(change(t, reference(t), func(v map[string]any) {
			for _, o := range v["capabilities"].(map[string]any)["operations"].([]any) {
				o.(map[string]any)["delivery_status"] = "missing-input-contract"
			}
		}))
		if err != nil {
			t.Fatal(err)
		}
		plan, _ := ReadPlan(bundle)
		if err = environment.Check(plan); err == nil || !strings.Contains(err.Error(), "no operation has an input contract") {
			t.Fatal(err)
		}
	})
}

func handshake(id, level, outcome string, edit ...func(*interceptor.HandshakeRecord)) interceptor.HandshakeRecord {
	r := interceptor.HandshakeRecord{Interface: id, Role: "server", Level: level, Outcome: outcome}
	for _, e := range edit {
		e(&r)
	}
	return r
}

func TestEnforcedNeedsEveryDowngradeTest(t *testing.T) {
	environment, err := Read(reference(t))
	if err != nil {
		t.Fatal(err)
	}
	bundle, _, err := create(t, enforcedEverywhere)
	if err != nil {
		t.Fatal(err)
	}
	plan, _ := ReadPlan(bundle)
	criteria := environment.Criteria(plan)
	database, _ := environment.Interface("database")
	refused := func(category string) func(*interceptor.HandshakeRecord) {
		return func(r *interceptor.HandshakeRecord) { r.Failure = &interceptor.HandshakeFailure{Category: category} }
	}
	with := func(exchange string) func(*interceptor.HandshakeRecord) {
		return func(r *interceptor.HandshakeRecord) {
			r.Negotiated = &interceptor.HandshakeNegotiated{Version: "TLS1.3", KeyExchange: exchange}
		}
	}
	complete := []interceptor.HandshakeRecord{
		handshake("database", "pq", "completed", with("X25519MLKEM768")),
		handshake("database", "classical-tls13", "failed", refused("negotiation")),
		handshake("database", "classical-pq-cert", "failed", refused("negotiation")),
		handshake("database", "tls12", "failed", refused("negotiation")),
		handshake("database", "no-encryption", "plaintext_declined"),
	}
	if missing := environment.Unproven(database, criteria, complete, false); len(missing) != 0 {
		t.Fatal(missing)
	}
	for i, r := range complete {
		missing := environment.Unproven(database, criteria, slices.Delete(slices.Clone(complete), i, i+1), false)
		want := r.Level
		if i == 0 {
			want = "no connection with an accepted key exchange"
		}
		if len(missing) != 1 || !strings.Contains(missing[0], want) {
			t.Fatalf("without %s: %v", r.Level, missing)
		}
	}
	for name, weak := range map[string]interceptor.HandshakeRecord{
		"completed with a classical exchange": handshake("database", "classical-tls13", "completed", with("x25519")),
		"plaintext":                           handshake("database", "no-encryption", "plaintext"),
		"tried plaintext":                     handshake("database", "no-encryption", "plaintext_rejected"),
	} {
		if missing := environment.Unproven(database, criteria, append(slices.Clone(complete), weak), false); len(missing) != 1 || !strings.Contains(missing[0], "weak connection was recorded at "+weak.Level) {
			t.Fatal(name, missing)
		}
	}
	// A refusal for another reason, or by another interface, proves nothing here.
	for name, r := range map[string]interceptor.HandshakeRecord{
		"certificate failure": handshake("database", "tls12", "failed", refused("certificate")),
		"other interface":     handshake("api", "tls12", "failed", refused("negotiation")),
	} {
		records := slices.Clone(complete)
		records[3] = r
		if missing := environment.Unproven(database, criteria, records, false); len(missing) != 1 || !strings.Contains(missing[0], "no refusal was recorded at tls12") {
			t.Fatal(name, missing)
		}
	}
}
