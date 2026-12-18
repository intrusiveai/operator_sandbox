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
			oversized := []byte(`{"schema_version":1,"prompts":["` + hash + `"],"tools":{"x":["` + hash + `"]},"pad":"` + strings.Repeat(" ", GatewayCompatibilityMaxBytes) + `"}`)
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

func TestGatewayCompatibilityLifecycle(t *testing.T) {
	notes := []byte("Reviewed notes\n")
	for _, product := range Products {
		t.Run(product.ID, func(t *testing.T) {
			candidate := gatewayTestEntry(t, product, "v8.0.0", "rc")
			release := gatewayTestEntry(t, product, "v8.0.0", "release")
			fileA, fileB, fileC := gatewayTestFile(product.ID, "a"), gatewayTestFile(product.ID, "b"), gatewayTestFile(product.ID, "c")
			if !product.UsesGatewayCompatibility() {
				if _, err := PrepareEntry(product.ID, candidate, nil, gatewayTestFile("operator_sandbox", "a")); err == nil {
					t.Fatal("prepared a gateway file for a product without gateway support")
				}
				var e Entry
				json.Unmarshal(candidate, &e)
				digest := strings.Repeat("a", 64)
				e.GatewayCompatibility = &GatewayCompatibility{URL: GatewayCompatibilityURL(product.ID, e.Version, digest), SHA256: digest}
				raw, _ := json.Marshal(e)
				if _, err := MergeCatalogEntry(product.ID, nil, raw); err == nil {
					t.Fatal("merged gateway_compatibility for a product without gateway support")
				}
				return
			}
			prepare := func(entry, notes, gateway []byte) []byte {
				t.Helper()
				prepared, err := PrepareEntry(product.ID, entry, notes, gateway)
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
			releaseEntry := func(catalog []byte) Entry {
				var index Index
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
			got := releaseEntry(current).GatewayCompatibility
			if got == nil || got.SHA256 != sha256Hex(fileA) || got.URL != "/docs/gateway-compatibility/"+product.ID+"/v8.0.0/"+sha256Hex(fileA)+".json" {
				t.Fatalf("unexpected gateway_compatibility %+v", got)
			}
			if _, err := PrepareEntry(product.ID, withA, nil, nil); err == nil {
				t.Fatal("accepted gateway_compatibility without its file")
			}
			// A candidate may change or drop its file.
			current = merge(current, prepare(candidate, nil, fileB))
			merge(current, prepare(candidate, nil, nil))
			// Promotion keeps the candidate's file unchanged.
			for _, changed := range [][]byte{prepare(release, notes, fileC), prepare(release, notes, nil)} {
				if _, err := MergeCatalogEntry(product.ID, current, changed); err == nil {
					t.Fatal("promotion changed the candidate's gateway file")
				}
			}
			final := merge(current, prepare(release, notes, fileB))
			if again := merge(final, prepare(release, notes, fileB)); !bytes.Equal(final, again) {
				t.Fatal("identical retry changed the catalog")
			}
			// A published file is never replaced, but the release may withdraw it.
			if _, err := MergeCatalogEntry(product.ID, final, prepare(release, notes, fileA)); err == nil {
				t.Fatal("replaced a published release's gateway file")
			}
			withdrawn := merge(final, prepare(release, notes, nil))
			if releaseEntry(withdrawn).GatewayCompatibility != nil {
				t.Fatal("withdrawal kept gateway_compatibility")
			}
			if _, err := MergeCatalogEntry(product.ID, withdrawn, candidate); err == nil {
				t.Fatal("withdrawal allowed demotion")
			}
			// A release published without a file, or a candidate without one, may add it.
			merge(withdrawn, prepare(release, notes, fileB))
			merge(plain, prepare(release, notes, fileA))
			// Historical entries keep their files when another version is published.
			next := merge(final, prepare(gatewayTestEntry(t, product, "v9.0.0", "rc"), nil, nil))
			var index Index
			json.Unmarshal(next, &index)
			if len(index.Releases) != 2 || *index.Releases[1].GatewayCompatibility != *releaseEntry(final).GatewayCompatibility {
				t.Fatal("rewrote a historical gateway file")
			}
		})
	}
}

func TestGatewayCompatibilityURLValidation(t *testing.T) {
	for _, product := range Products {
		if !product.UsesGatewayCompatibility() {
			continue
		}
		t.Run(product.ID, func(t *testing.T) {
			prepared, err := PrepareEntry(product.ID, gatewayTestEntry(t, product, "v8.0.0", "rc"), nil, gatewayTestFile(product.ID, "a"))
			if err != nil {
				t.Fatal(err)
			}
			var entry Entry
			json.Unmarshal(prepared, &entry)
			valid := *entry.GatewayCompatibility
			other := "operator_sandbox"
			if product.ID == other {
				other = "attack_harness"
			}
			for _, bad := range []GatewayCompatibility{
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
				entry.GatewayCompatibility = &bad
				raw, _ := json.Marshal(entry)
				if _, err := MergeCatalogEntry(product.ID, nil, raw); err == nil {
					t.Errorf("accepted unsafe gateway URL %q", bad.URL)
				}
			}
			// A URL longer than the gateway accepts is refused even when well-formed.
			long := "v8.0.0-" + strings.Repeat("x", 1024)
			if _, err := PrepareEntry(product.ID, gatewayTestEntry(t, product, long, "rc"), nil, gatewayTestFile(product.ID, "a")); err == nil {
				t.Fatal("accepted a gateway URL over 1024 characters")
			}
		})
	}
}
