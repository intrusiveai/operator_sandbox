package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// GatewayFileMaxBytes matches the model gateway's per-file fetch limit.
const GatewayFileMaxBytes = 1 << 20

// gatewayCompatibilitySchema is the schema_version of a gateway compatibility file.
const gatewayCompatibilitySchema = 2

// GatewayFile names a public, immutable file the model gateway reads for one
// Operator Sandbox release: its gateway_compatibility file (the prompt and tool
// hashes it accepts) or its gateway_sample (the request the gateway's release
// checks send). Both live in the same folder; their formats cannot coincide, so
// neither can take the other's URL.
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
	if !product.UsesModelGateway() {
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

// ValidateGatewayCompatibilityFile checks the file the Operator Sandbox release
// job produces. It lists, for each mode and for the live-qualification probe,
// the one prompt and the tools that go with it, so the gateway accepts a mode's
// tools only beside that mode's prompt:
//
//	{"schema_version": 2, "modes": {"<mode>": {"prompt": "<sha256>", "tools": {"<name>": ["<sha256>"]}}}}
func ValidateGatewayCompatibilityFile(product Product, raw []byte) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("gateway compatibility file: "+format, args...)
	}
	if !product.UsesModelGateway() {
		return fail("%s publishes no gateway compatibility file; only operator_sandbox does", product.ID)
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
	version, present := fields["schema_version"]
	if !present {
		return fail("schema_version is missing; want %d", gatewayCompatibilitySchema)
	}
	var got int
	if err := json.Unmarshal(version, &got); err != nil {
		return fail("schema_version: %v", err)
	}
	if got != gatewayCompatibilitySchema {
		return fail("schema_version must be %d, got %d", gatewayCompatibilitySchema, got)
	}
	if err := requireKeys(fields, "schema_version", "modes"); err != nil {
		return fail("%v", err)
	}
	var modes map[string]json.RawMessage
	if err := json.Unmarshal(fields["modes"], &modes); err != nil {
		return fail("modes: %v", err)
	}
	if len(modes) == 0 {
		return fail("modes must be an object naming at least one mode")
	}
	for _, name := range slices.Sorted(maps.Keys(modes)) {
		at := fmt.Sprintf("modes[%q]", name)
		if !modeNamePattern.MatchString(name) {
			return fail("%s: mode names must be 1 to 64 lowercase letters, digits and hyphens, starting with a letter", at)
		}
		mode, err := objectWithKeys(modes[name], "prompt", "tools")
		if err != nil {
			return fail("%s: %v", at, err)
		}
		var prompt string
		if err := json.Unmarshal(mode["prompt"], &prompt); err != nil || !sha256Pattern.MatchString(prompt) {
			return fail("%s.prompt must be 64 lowercase hexadecimal characters, got %s", at, mode["prompt"])
		}
		tools, err := toolHashes(at+".tools", mode["tools"])
		if err != nil {
			return fail("%v", err)
		}
		if len(tools) == 0 {
			return fail("%s.tools must name at least one tool", at)
		}
	}
	return nil
}

var modeNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// objectWithKeys decodes a JSON object that has exactly the given keys.
func objectWithKeys(raw json.RawMessage, keys ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, fmt.Errorf("must be a JSON object: %v", err)
	}
	if fields == nil {
		return nil, fmt.Errorf("must be a JSON object, not null")
	}
	return fields, requireKeys(fields, keys...)
}

func requireKeys(fields map[string]json.RawMessage, keys ...string) error {
	if got, want := slices.Sorted(maps.Keys(fields)), slices.Sorted(slices.Values(keys)); !slices.Equal(got, want) {
		return fmt.Errorf("keys must be exactly %s; got %q", strings.Join(keys, ", "), got)
	}
	return nil
}

// toolHashes decodes a map from each tool name to the hashes of its forms.
func toolHashes(name string, raw json.RawMessage) (map[string][]string, error) {
	var tools map[string][]string
	if err := json.Unmarshal(raw, &tools); err != nil {
		return nil, fmt.Errorf("%s: %v", name, err)
	}
	if tools == nil {
		return nil, fmt.Errorf("%s must be an object, not null", name)
	}
	for _, tool := range slices.Sorted(maps.Keys(tools)) {
		if tool == "" {
			return nil, fmt.Errorf("%s: tool names must be nonempty", name)
		}
		if err := validateHashList(fmt.Sprintf("%s[%q]", name, tool), tools[tool]); err != nil {
			return nil, err
		}
	}
	return tools, nil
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
