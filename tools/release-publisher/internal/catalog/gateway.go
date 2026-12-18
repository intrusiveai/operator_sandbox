package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"
)

// GatewayCompatibilityMaxBytes matches the model gateway's per-file fetch limit.
const GatewayCompatibilityMaxBytes = 1 << 20

// GatewayCompatibility identifies the prompt and tool hashes the model gateway
// accepts for one release. The file is public, immutable, and product-owned.
type GatewayCompatibility struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

func GatewayCompatibilityURL(product, version, digest string) string {
	return "/docs/gateway-compatibility/" + product + "/" + version + "/" + digest + ".json"
}

// ValidateGatewayCompatibilityFile checks the file produced by a product release
// job: {"schema_version": 1, "prompts": [...], "tools": {...}}.
func ValidateGatewayCompatibilityFile(product Product, raw []byte) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("gateway compatibility file: "+format, args...)
	}
	if !product.UsesGatewayCompatibility() {
		return fail("%s has no model gateway support", product.ID)
	}
	if len(raw) > GatewayCompatibilityMaxBytes {
		return fail("%d bytes exceeds the %d-byte limit", len(raw), GatewayCompatibilityMaxBytes)
	}
	if !utf8.Valid(raw) {
		return fail("must be UTF-8 JSON")
	}
	var fields map[string]json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(&fields); err != nil {
		return fail("must be a JSON object: %v", err)
	}
	if err := RequireJSONEOF(decoder); err != nil {
		return fail("%v", err)
	}
	if fields == nil {
		return fail("must be a JSON object, not null")
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"prompts", "schema_version", "tools"}) {
		return fail("keys must be exactly schema_version, prompts, and tools; got %q", keys)
	}
	field := func(name string, target any) error {
		if err := json.Unmarshal(fields[name], target); err != nil {
			return fail("%s: %v", name, err)
		}
		return nil
	}
	var schemaVersion int
	if err := field("schema_version", &schemaVersion); err != nil {
		return err
	}
	if schemaVersion != 1 {
		return fail("schema_version must be 1, got %d", schemaVersion)
	}
	var prompts []string
	if err := field("prompts", &prompts); err != nil {
		return err
	}
	if err := validateHashList("prompts", prompts); err != nil {
		return fail("%v", err)
	}
	var tools map[string][]string
	if err := field("tools", &tools); err != nil {
		return err
	}
	if tools == nil {
		return fail("tools must be an object, not null")
	}
	switch product.ID {
	case "attack_harness":
		if len(tools) != 0 {
			return fail("tools must be {} for attack_harness, got %d tools", len(tools))
		}
	case "operator_sandbox":
		if len(tools) == 0 {
			return fail("tools must name at least one tool for operator_sandbox")
		}
	}
	for name, hashes := range tools {
		if name == "" {
			return fail("tool names must be nonempty")
		}
		if err := validateHashList(fmt.Sprintf("tools[%q]", name), hashes); err != nil {
			return fail("%v", err)
		}
	}
	return nil
}

func validateHashList(name string, hashes []string) error {
	if len(hashes) == 0 {
		return fmt.Errorf("%s must be a nonempty array", name)
	}
	seen := make(map[string]struct{}, len(hashes))
	for position, hash := range hashes {
		if !sha256Pattern.MatchString(hash) {
			return fmt.Errorf("%s[%d] must be 64 lowercase hexadecimal characters, got %q", name, position, hash)
		}
		if _, exists := seen[hash]; exists {
			return fmt.Errorf("%s[%d] duplicates %q", name, position, hash)
		}
		seen[hash] = struct{}{}
	}
	return nil
}
