package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"
)

// GatewayFileMaxBytes matches the model gateway's per-file fetch limit.
const GatewayFileMaxBytes = 1 << 20

// GatewayFile names a public, immutable, product-owned file the model gateway
// reads for one release: its gateway_compatibility file (the prompt and tool
// hashes it accepts) or, for Operator Sandbox, its gateway_sample (the request
// the gateway's release checks send). Both live in the same folder; their
// formats cannot coincide, so neither can take the other's URL.
type GatewayFile struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

func GatewayFileURL(product, version, digest string) string {
	return "/docs/gateway-compatibility/" + product + "/" + version + "/" + digest + ".json"
}

// identifies reports whether the file is this product/version's, named by its SHA-256.
func (f GatewayFile) identifies(product, version string) bool {
	return sha256Pattern.MatchString(f.SHA256) && f.URL == GatewayFileURL(product, version, f.SHA256) && len(f.URL) <= 1024
}

// gatewaySampleRequest is the part of a chat completions request the model
// gateway's release checks read: they change the first message's content and
// the first tool's function, so both must be there (iservice internal/releases/sample.go).
type gatewaySampleRequest struct {
	Messages []gatewaySampleMessage `json:"messages"`
	Tools    []gatewaySampleTool    `json:"tools"`
}

type gatewaySampleMessage struct {
	Content any `json:"content"`
}

type gatewaySampleTool struct {
	Function map[string]any `json:"function"`
}

// ValidateGatewaySampleFile checks an Operator Sandbox gateway sample: the
// request body of its live-qualification probe. It refuses everything the
// gateway's release checks refuse, so a bad file fails at publication rather
// than at the gateway's next deploy.
func ValidateGatewaySampleFile(product Product, raw []byte) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("gateway sample: "+format, args...)
	}
	if !product.UsesGatewaySample() {
		return fail("%s publishes no gateway sample; only operator_sandbox does", product.ID)
	}
	if len(raw) > GatewayFileMaxBytes {
		return fail("%d bytes exceeds the %d-byte limit", len(raw), GatewayFileMaxBytes)
	}
	if !utf8.Valid(raw) {
		return fail("must be UTF-8 JSON")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fail("must be a JSON object: %v", err)
	}
	if fields == nil {
		return fail("must be a JSON object, not null")
	}
	// Decode exactly as the gateway does, so a type it refuses is refused here.
	var request gatewaySampleRequest
	if err := json.Unmarshal(raw, &request); err != nil {
		return fail("%v", err)
	}
	if len(request.Messages) == 0 {
		return fail("messages must be a nonempty array")
	}
	if _, ok := request.Messages[0].Content.(string); !ok {
		return fail("messages[0].content must be a string, got %T", request.Messages[0].Content)
	}
	if len(request.Tools) == 0 {
		return fail("tools must be a nonempty array")
	}
	if request.Tools[0].Function == nil {
		return fail("tools[0].function must be an object")
	}
	return nil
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
	if len(raw) > GatewayFileMaxBytes {
		return fail("%d bytes exceeds the %d-byte limit", len(raw), GatewayFileMaxBytes)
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
