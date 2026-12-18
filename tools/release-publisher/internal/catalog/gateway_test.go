package catalog

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func sha256Hex(raw []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func gatewayTestEntry(t *testing.T, product Product, version, tag string) []byte {
	t.Helper()
	e := Entry{Version: version, Tags: []string{tag}}
	if product.UsesHarnessContract() {
		e.ContractPackageVersion = "1.3.0"
	}
	if product.UsesInterceptorContract() {
		e.InterceptorContractVersion = "2.0.0"
	}
	if product.Kind == "oci_image" {
		e.Image = "ghcr.io/intrusiveai/" + product.ID + ":" + version
		e.Digest = "sha256:" + strings.Repeat("a", 64)
	} else {
		e.Artifacts = []Artifact{{Platform: "linux/amd64", Filename: "product.tar.gz", URL: "https://github.com/intrusiveai/" + product.ID + "/releases/download/" + version + "/product.tar.gz", SHA256: strings.Repeat("a", 64)}}
	}
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// gatewayTestFile returns a valid file for the product; seed varies its bytes.
func gatewayTestFile(product, seed string) []byte {
	tools := `{}`
	if product == "operator_sandbox" {
		tools = `{"run_command":["` + strings.Repeat("b", 64) + `","` + strings.Repeat("c", 64) + `"]}`
	}
	return []byte(`{"schema_version":1,"prompts":["` + strings.Repeat(seed, 64) + `"],"tools":` + tools + "}\n")
}

func TestGatewayCompatibilityFileValidation(t *testing.T) {
	hash := strings.Repeat("d", 64)
	for _, product := range Products {
		t.Run(product.ID, func(t *testing.T) {
			if !product.UsesGatewayCompatibility() {
				if err := ValidateGatewayCompatibilityFile(product, gatewayTestFile("operator_sandbox", "a")); err == nil {
					t.Fatal("accepted a gateway file for a product without gateway support")
				}
				return
			}
			if err := ValidateGatewayCompatibilityFile(product, gatewayTestFile(product.ID, "a")); err != nil {
				t.Fatal(err)
			}
			tool := `{"run_command":["` + hash + `"]}`
			wrongTools := tool
			if product.ID == "operator_sandbox" {
				wrongTools = `{}`
			}
			oversized := []byte(`{"schema_version":1,"prompts":["` + hash + `"],"tools":{"x":["` + hash + `"]},"pad":"` + strings.Repeat(" ", GatewayFileMaxBytes) + `"}`)
			for name, raw := range map[string]string{
				"not json":              `schema_version: 1`,
				"array":                 `[]`,
				"null":                  `null`,
				"trailing value":        string(gatewayTestFile(product.ID, "a")) + `{}`,
				"missing key":           `{"schema_version":1,"prompts":["` + hash + `"]}`,
				"extra key":             `{"schema_version":1,"prompts":["` + hash + `"],"tools":{},"models":[]}`,
				"schema version 2":      `{"schema_version":2,"prompts":["` + hash + `"],"tools":` + tool + `}`,
				"schema version string": `{"schema_version":"1","prompts":["` + hash + `"],"tools":` + tool + `}`,
				"schema version float":  `{"schema_version":1.5,"prompts":["` + hash + `"],"tools":` + tool + `}`,
				"empty prompts":         `{"schema_version":1,"prompts":[],"tools":` + tool + `}`,
				"null prompts":          `{"schema_version":1,"prompts":null,"tools":` + tool + `}`,
				"duplicate prompts":     `{"schema_version":1,"prompts":["` + hash + `","` + hash + `"],"tools":` + tool + `}`,
				"uppercase prompt":      `{"schema_version":1,"prompts":["` + strings.ToUpper(hash) + `"],"tools":` + tool + `}`,
				"short prompt":          `{"schema_version":1,"prompts":["` + hash[:63] + `"],"tools":` + tool + `}`,
				"null tools":            `{"schema_version":1,"prompts":["` + hash + `"],"tools":null}`,
				"tools array":           `{"schema_version":1,"prompts":["` + hash + `"],"tools":[]}`,
				"wrong tools":           `{"schema_version":1,"prompts":["` + hash + `"],"tools":` + wrongTools + `}`,
				"empty tool hashes":     `{"schema_version":1,"prompts":["` + hash + `"],"tools":{"run_command":[]}}`,
				"duplicate tool hashes": `{"schema_version":1,"prompts":["` + hash + `"],"tools":{"run_command":["` + hash + `","` + hash + `"]}}`,
				"bad tool hash":         `{"schema_version":1,"prompts":["` + hash + `"],"tools":{"run_command":["sha256:` + hash + `"]}}`,
				"empty tool name":       `{"schema_version":1,"prompts":["` + hash + `"],"tools":{"":["` + hash + `"]}}`,
				"invalid utf-8":         "{\"schema_version\":1,\"prompts\":[\"" + hash + "\"],\"tools\":{\"\xff\":[\"" + hash + "\"]}}",
				"oversized":             string(oversized),
			} {
				if err := ValidateGatewayCompatibilityFile(product, []byte(raw)); err == nil {
					t.Errorf("%s: accepted invalid gateway file", name)
				}
			}
		})
	}
}

// gatewaySampleTestFile returns a valid Operator Sandbox gateway sample; seed varies its bytes.
func gatewaySampleTestFile(seed string) []byte {
	return []byte(`{"model":"flint","messages":[{"role":"system","content":"Probe ` + seed + `"},{"role":"user","content":"Reply OK."}],` +
		`"tools":[{"type":"function","function":{"name":"run_command","parameters":{"type":"object"}}}],"stream":false}` + "\n")
}

func TestGatewaySampleFileValidation(t *testing.T) {
	for _, product := range Products {
		t.Run(product.ID, func(t *testing.T) {
			if !product.UsesGatewaySample() {
				if err := ValidateGatewaySampleFile(product, gatewaySampleTestFile("a")); err == nil {
					t.Fatal("accepted a gateway sample for a product that publishes none")
				}
				return
			}
			tool := `[{"type":"function","function":{"name":"run_command"}}]`
			message := `[{"role":"system","content":"Probe"}]`
			// The gateway only reads the first message's content and the first tool's function.
			for name, raw := range map[string]string{
				"probe":                       string(gatewaySampleTestFile("a")),
				"empty content":               `{"messages":[{"content":""}],"tools":` + tool + `}`,
				"empty function":              `{"messages":` + message + `,"tools":[{"function":{}}]}`,
				"later content parts":         `{"messages":[{"content":"Probe"},{"content":[{"type":"text","text":"hi"}]}],"tools":` + tool + `}`,
				"later tool without function": `{"messages":` + message + `,"tools":[{"function":{}},{"type":"function"}]}`,
			} {
				if err := ValidateGatewaySampleFile(product, []byte(raw)); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
			oversized := `{"messages":` + message + `,"tools":` + tool + `,"pad":"` + strings.Repeat(" ", GatewayFileMaxBytes) + `"}`
			for name, raw := range map[string]string{
				"not json":                   `messages: []`,
				"array":                      `[]`,
				"null":                       `null`,
				"string":                     `"request"`,
				"trailing value":             string(gatewaySampleTestFile("a")) + `{}`,
				"no messages":                `{"tools":` + tool + `}`,
				"empty messages":             `{"messages":[],"tools":` + tool + `}`,
				"null messages":              `{"messages":null,"tools":` + tool + `}`,
				"messages object":            `{"messages":{"content":"Probe"},"tools":` + tool + `}`,
				"message not object":         `{"messages":["Probe"],"tools":` + tool + `}`,
				"later message not object":   `{"messages":[{"content":"Probe"},5],"tools":` + tool + `}`,
				"no content":                 `{"messages":[{"role":"system"}],"tools":` + tool + `}`,
				"null content":               `{"messages":[{"content":null}],"tools":` + tool + `}`,
				"content parts":              `{"messages":[{"content":[{"type":"text","text":"Probe"}]}],"tools":` + tool + `}`,
				"no tools":                   `{"messages":` + message + `}`,
				"empty tools":                `{"messages":` + message + `,"tools":[]}`,
				"null tools":                 `{"messages":` + message + `,"tools":null}`,
				"tools object":               `{"messages":` + message + `,"tools":{"run_command":{}}}`,
				"tool without function":      `{"messages":` + message + `,"tools":[{"type":"function"}]}`,
				"null function":              `{"messages":` + message + `,"tools":[{"function":null}]}`,
				"function string":            `{"messages":` + message + `,"tools":[{"function":"run_command"}]}`,
				"later tool function string": `{"messages":` + message + `,"tools":[{"function":{}},{"function":"run_command"}]}`,
				"invalid utf-8":              "{\"messages\":[{\"content\":\"\xff\"}],\"tools\":" + tool + "}",
				"oversized":                  oversized,
			} {
				if err := ValidateGatewaySampleFile(product, []byte(raw)); err == nil {
					t.Errorf("%s: accepted invalid gateway sample", name)
				}
			}
		})
	}
}

// gatewayFileKind is one catalog field naming a gateway file, so the lifecycle
// and URL tests cover gateway_compatibility and gateway_sample alike.
type gatewayFileKind struct {
	field string
	uses  func(Product) bool
	file  func(product, seed string) []byte
	// alone submits only this kind's file; submit adds the notes and any file it needs.
	alone  func(file []byte) Files
	submit func(product string, notes, file []byte) Files
	get    func(*Entry) **GatewayFile
}

var gatewayFileKinds = []gatewayFileKind{
	{
		field:  "gateway_compatibility",
		uses:   Product.UsesGatewayCompatibility,
		file:   gatewayTestFile,
		alone:  func(file []byte) Files { return Files{GatewayCompatibility: file} },
		submit: func(_ string, notes, file []byte) Files { return Files{Notes: notes, GatewayCompatibility: file} },
		get:    func(e *Entry) **GatewayFile { return &e.GatewayCompatibility },
	},
	{
		field: "gateway_sample",
		uses:  Product.UsesGatewaySample,
		file:  func(_, seed string) []byte { return gatewaySampleTestFile(seed) },
		alone: func(file []byte) Files { return Files{GatewaySample: file} },
		// A sample needs its release's compatibility file, which stays unchanged here.
		submit: func(product string, notes, file []byte) Files {
			return Files{Notes: notes, GatewayCompatibility: gatewayTestFile(product, "e"), GatewaySample: file}
		},
		get: func(e *Entry) **GatewayFile { return &e.GatewaySample },
	},
}

func TestGatewayFileLifecycle(t *testing.T) {
	notes := []byte("Reviewed notes\n")
	for _, kind := range gatewayFileKinds {
		for _, product := range Products {
			t.Run(kind.field+"/"+product.ID, func(t *testing.T) {
				candidate := gatewayTestEntry(t, product, "v8.0.0", "rc")
				release := gatewayTestEntry(t, product, "v8.0.0", "release")
				fileA, fileB, fileC := kind.file(product.ID, "a"), kind.file(product.ID, "b"), kind.file(product.ID, "c")
				field := func(raw []byte) *GatewayFile {
					t.Helper()
					var e Entry
					if err := json.Unmarshal(raw, &e); err != nil {
						t.Fatal(err)
					}
					return *kind.get(&e)
				}
				if !kind.uses(product) {
					// Submit only this kind's file, so the product is the reason for refusal.
					if _, err := PrepareEntry(product.ID, candidate, kind.alone(kind.file("operator_sandbox", "a"))); err == nil || !strings.Contains(err.Error(), product.ID) {
						t.Fatalf("prepared %s for a product without it: %v", kind.field, err)
					}
					var e Entry
					json.Unmarshal(candidate, &e)
					digest := strings.Repeat("a", 64)
					*kind.get(&e) = &GatewayFile{URL: GatewayFileURL(product.ID, e.Version, digest), SHA256: digest}
					raw, _ := json.Marshal(e)
					if _, err := MergeCatalogEntry(product.ID, nil, raw); err == nil || !strings.Contains(err.Error(), kind.field+" is only supported") {
						t.Fatalf("merged %s for a product without it: %v", kind.field, err)
					}
					return
				}
				prepare := func(entry, notes, file []byte) []byte {
					t.Helper()
					prepared, err := PrepareEntry(product.ID, entry, kind.submit(product.ID, notes, file))
					if err != nil {
						t.Fatal(err)
					}
					return prepared
				}
				merge := func(current, entry []byte) []byte {
					t.Helper()
					merged, err := MergeCatalogEntry(product.ID, current, entry)
					if err != nil {
						t.Fatal(err)
					}
					return merged
				}
				releaseEntry := func(catalog []byte) []byte {
					t.Helper()
					var index struct{ Releases []json.RawMessage }
					if err := json.Unmarshal(catalog, &index); err != nil {
						t.Fatal(err)
					}
					return index.Releases[0]
				}
				// The field is optional for candidates and releases alike.
				plain := merge(nil, prepare(candidate, nil, nil))
				merge(plain, prepare(release, notes, nil))

				withA := prepare(candidate, nil, fileA)
				current := merge(nil, withA)
				got := field(releaseEntry(current))
				if got == nil || got.SHA256 != sha256Hex(fileA) || got.URL != "/docs/gateway-compatibility/"+product.ID+"/v8.0.0/"+sha256Hex(fileA)+".json" {
					t.Fatalf("unexpected %s %+v", kind.field, got)
				}
				if _, err := PrepareEntry(product.ID, withA, kind.submit(product.ID, nil, nil)); err == nil || !strings.Contains(err.Error(), kind.field+" bytes") {
					t.Fatalf("accepted %s without its file: %v", kind.field, err)
				}
				// A candidate may change or drop its file.
				current = merge(current, prepare(candidate, nil, fileB))
				merge(current, prepare(candidate, nil, nil))
				// Promotion keeps the candidate's file unchanged.
				for _, changed := range [][]byte{prepare(release, notes, fileC), prepare(release, notes, nil)} {
					if _, err := MergeCatalogEntry(product.ID, current, changed); err == nil || !strings.Contains(err.Error(), "promotion must keep") {
						t.Fatalf("promotion changed the candidate's %s: %v", kind.field, err)
					}
				}
				final := merge(current, prepare(release, notes, fileB))
				if again := merge(final, prepare(release, notes, fileB)); !bytes.Equal(final, again) {
					t.Fatal("identical retry changed the catalog")
				}
				// A published file is never replaced, but the release may withdraw it.
				if _, err := MergeCatalogEntry(product.ID, final, prepare(release, notes, fileA)); err == nil || !strings.Contains(err.Error(), "omit "+kind.field) {
					t.Fatalf("replaced a published release's %s: %v", kind.field, err)
				}
				withdrawn := merge(final, prepare(release, notes, nil))
				if field(releaseEntry(withdrawn)) != nil {
					t.Fatalf("withdrawal kept %s", kind.field)
				}
				if _, err := MergeCatalogEntry(product.ID, withdrawn, candidate); err == nil {
					t.Fatal("withdrawal allowed demotion")
				}
				// A release published without a file, or a candidate without one, may add it.
				merge(withdrawn, prepare(release, notes, fileB))
				merge(plain, prepare(release, notes, fileA))
				// Historical entries keep their files when another version is published.
				next := merge(final, prepare(gatewayTestEntry(t, product, "v9.0.0", "rc"), nil, nil))
				var index struct{ Releases []json.RawMessage }
				json.Unmarshal(next, &index)
				if len(index.Releases) != 2 || *field(index.Releases[1]) != *field(releaseEntry(final)) {
					t.Fatalf("rewrote a historical %s", kind.field)
				}
			})
		}
	}
}

// The gateway ignores a release without gateway_compatibility, so a sample may
// not outlive it: withdrawing a release from the gateway drops both.
func TestGatewaySampleRequiresCompatibility(t *testing.T) {
	product, _ := LookupProduct("operator_sandbox")
	notes := []byte("Reviewed notes\n")
	compatibility, sample := gatewayTestFile(product.ID, "a"), gatewaySampleTestFile("a")
	candidate := gatewayTestEntry(t, product, "v8.0.0", "rc")
	if _, err := PrepareEntry(product.ID, candidate, Files{GatewaySample: sample}); err == nil || !strings.Contains(err.Error(), "gateway_sample requires gateway_compatibility") {
		t.Fatalf("prepared a sample without a compatibility file: %v", err)
	}
	release := gatewayTestEntry(t, product, "v8.0.0", "release")
	prepared, err := PrepareEntry(product.ID, release, Files{Notes: notes, GatewayCompatibility: compatibility, GatewaySample: sample})
	if err != nil {
		t.Fatal(err)
	}
	final, err := MergeCatalogEntry(product.ID, nil, prepared)
	if err != nil {
		t.Fatal(err)
	}
	var entry Entry
	json.Unmarshal(prepared, &entry)
	entry.GatewayCompatibility = nil
	orphan, _ := json.Marshal(entry)
	if _, err := MergeCatalogEntry(product.ID, final, orphan); err == nil || !strings.Contains(err.Error(), "gateway_sample requires gateway_compatibility") {
		t.Fatalf("withdrew gateway_compatibility but kept gateway_sample: %v", err)
	}
	withdrawn, err := PrepareEntry(product.ID, release, Files{Notes: notes})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := MergeCatalogEntry(product.ID, final, withdrawn); err != nil {
		t.Fatalf("withdrawing both files: %v", err)
	}
}

func TestGatewayFileURLValidation(t *testing.T) {
	for _, kind := range gatewayFileKinds {
		for _, product := range Products {
			if !kind.uses(product) {
				continue
			}
			t.Run(kind.field+"/"+product.ID, func(t *testing.T) {
				prepared, err := PrepareEntry(product.ID, gatewayTestEntry(t, product, "v8.0.0", "rc"), kind.submit(product.ID, nil, kind.file(product.ID, "a")))
				if err != nil {
					t.Fatal(err)
				}
				var entry Entry
				json.Unmarshal(prepared, &entry)
				target := kind.get(&entry)
				valid := **target
				other := "operator_sandbox"
				if product.ID == other {
					other = "attack_harness"
				}
				for _, bad := range []GatewayFile{
					{URL: "https://evil.example/gateway.json", SHA256: valid.SHA256},
					{URL: "//evil.example" + valid.URL, SHA256: valid.SHA256},
					{URL: valid.URL + "?x=1", SHA256: valid.SHA256},
					{URL: strings.Replace(valid.URL, "v8.0.0", "v7.0.0", 1), SHA256: valid.SHA256},
					{URL: strings.Replace(valid.URL, product.ID, other, 1), SHA256: valid.SHA256},
					{URL: strings.Replace(valid.URL, ".json", ".txt", 1), SHA256: valid.SHA256},
					{URL: "/docs/gateway-compatibility/../release-notes/" + valid.SHA256 + ".json", SHA256: valid.SHA256},
					{URL: strings.ToUpper(valid.URL), SHA256: strings.ToUpper(valid.SHA256)},
					{URL: valid.URL, SHA256: strings.Repeat("f", 64)},
				} {
					bad := bad
					*target = &bad
					raw, _ := json.Marshal(entry)
					if _, err := MergeCatalogEntry(product.ID, nil, raw); err == nil || !strings.Contains(err.Error(), kind.field+" must identify") {
						t.Errorf("accepted unsafe %s URL %q: %v", kind.field, bad.URL, err)
					}
				}
				// A URL longer than the gateway accepts is refused even when well-formed.
				long := "v8.0.0-" + strings.Repeat("x", 1024)
				if _, err := PrepareEntry(product.ID, gatewayTestEntry(t, product, long, "rc"), kind.submit(product.ID, nil, kind.file(product.ID, "a"))); err == nil {
					t.Fatalf("accepted a %s URL over 1024 characters", kind.field)
				}
			})
		}
	}
}
