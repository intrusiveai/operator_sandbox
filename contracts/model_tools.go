package contracts

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
)

// ModelTools returns the package-owned native projection for a verified operation
// set. This only declares tools; the fixed runtime dispatcher grants no authority
// from a declaration and independently validates every call and live binding.
func (p *Protocol) ModelTools(codec string, operations []string) ([]byte, error) {
	return p.modelTools(codec, operations, nil)
}

// ModelToolsSelected freezes the supported injection alternatives for a campaign.
func (p *Protocol) ModelToolsSelected(codec string, operations, surfaces []string) ([]byte, error) {
	if surfaces == nil {
		surfaces = []string{}
	}
	known, err := p.InjectionSurfaces()
	if err != nil {
		return nil, err
	}
	previous := ""
	for _, s := range surfaces {
		if s <= previous || !slices.Contains(known, s) {
			return nil, ErrProtocol
		}
		previous = s
	}
	return p.modelTools(codec, operations, surfaces)
}

// InjectionSurfaces lists, sorted, every injection surface a campaign can
// select: the surfaces attempt_execute's authoritative setup schema accepts.
func (p *Protocol) InjectionSurfaces() ([]string, error) {
	raw, ok := p.catalog.sources[ModelToolArgumentsSchema]
	if !ok {
		return nil, ErrCatalog
	}
	var document struct {
		OneOf []struct {
			Properties struct {
				Name      struct{ Const string } `json:"name"`
				Arguments struct {
					Properties struct {
						Setup struct {
							Items struct {
								Properties struct {
									Surface struct{ Enum []string } `json:"surface"`
								} `json:"properties"`
							} `json:"items"`
						} `json:"setup"`
					} `json:"properties"`
				} `json:"arguments"`
			} `json:"properties"`
		} `json:"oneOf"`
	}
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	for _, branch := range document.OneOf {
		if branch.Properties.Name.Const == "attempt_execute" {
			surfaces := slices.Clone(branch.Properties.Arguments.Properties.Setup.Items.Properties.Surface.Enum)
			if len(surfaces) == 0 {
				break
			}
			sort.Strings(surfaces)
			return surfaces, nil
		}
	}
	return nil, ErrCatalog
}

// toolOffered reports whether a campaign's permitted operations include a tool.
func toolOffered(branch map[string]any, admitted map[string]bool) bool {
	for _, op := range branch["x-operator-required-operations"].([]any) {
		if !admitted[op.(string)] {
			return false
		}
	}
	excluded, _ := branch["x-operator-excluded-operations"].([]any)
	return !slices.ContainsFunc(excluded, func(op any) bool { return admitted[op.(string)] })
}

// addConditionalProperties declares the arguments that a tool requires only in
// campaigns permitting a particular operation.
func addConditionalProperties(branch, parameters map[string]any, admitted map[string]bool) {
	conditional, _ := branch["x-operator-conditional-properties"].(map[string]any)
	for _, field := range slices.Sorted(maps.Keys(conditional)) {
		rule := conditional[field].(map[string]any)
		if admitted[rule["required_operation"].(string)] {
			parameters["properties"].(map[string]any)[field] = rule["schema"]
			parameters["required"] = append(parameters["required"].([]any), field)
		}
	}
}

// targetless is what a tool says instead in campaigns that cannot reach a
// target. Validation of the arguments does not change.
func targetless(branch map[string]any) map[string]any {
	other, _ := branch["x-operator-without-target"].(map[string]any)
	return other
}

func (p *Protocol) modelTools(codec string, operations, surfaces []string) ([]byte, error) {
	if len(operations) > 64 {
		return nil, ErrProtocol
	}
	admitted := map[string]bool{}
	previous := ""
	for _, name := range operations {
		if _, ok := p.operations[name]; !ok || name <= previous {
			return nil, ErrProtocol
		}
		admitted[name] = true
		previous = name
	}
	raw, ok := p.catalog.sources[ModelToolArgumentsSchema]
	if !ok {
		return nil, ErrCatalog
	}
	v, err := Decode(raw, OrdinaryLimit)
	if err != nil {
		return nil, err
	}
	tools := []any{}
	declarations := []any{}
	for _, value := range v.(map[string]any)["oneOf"].([]any) {
		branch := value.(map[string]any)
		if !toolOffered(branch, admitted) {
			continue
		}
		properties := branch["properties"].(map[string]any)
		name := properties["name"].(map[string]any)["const"]
		parameters := properties["arguments"]
		if projected, ok := branch["x-operator-provider-parameters"]; ok {
			parameters = projected
		}
		if codec == "openai-chat-text-tools-v1" || codec == responsesCodec || codec == anthropicCodec {
			if projected, ok := branch["x-operator-object-root-parameters"]; ok {
				parameters = projected
			}
		}
		addConditionalProperties(branch, parameters.(map[string]any), admitted)
		if name == "attempt_execute" && (!admitted["engine.injection_delete"] || (surfaces != nil && len(surfaces) == 0)) {
			// Each declaration is decoded afresh, so narrowing cannot mutate the catalog.
			props := parameters.(map[string]any)["properties"].(map[string]any)
			for _, field := range []string{"setup", "injection", "retain_injections"} {
				delete(props, field)
			}
			if rules, ok := parameters.(map[string]any)["allOf"].([]any); ok {
				kept := []any{}
				for _, rule := range rules {
					condition, _ := rule.(map[string]any)["if"].(map[string]any)
					fields, _ := condition["properties"].(map[string]any)
					if _, setup := fields["setup"]; !setup {
						kept = append(kept, rule)
					}
				}
				parameters.(map[string]any)["allOf"] = kept
			}
		}
		if name == "attempt_execute" && admitted["engine.injection_delete"] && len(surfaces) > 0 {
			injection := parameters.(map[string]any)["properties"].(map[string]any)["setup"].(map[string]any)["items"].(map[string]any)
			surfaceValues := []any{}
			for _, s := range surfaces {
				surfaceValues = append(surfaceValues, s)
			}
			injection["properties"].(map[string]any)["surface"] = map[string]any{"enum": surfaceValues}
		}
		description := branch["description"]
		if other := targetless(branch); other != nil && !admitted["engine.attempt_execute"] {
			description = other["description"]
			if arguments, ok := other["arguments"]; ok {
				parameters = arguments
			}
		}
		switch codec {
		case "openai-chat-text-tools-v1":
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": name, "description": description, "parameters": parameters, "strict": false}})
		case responsesCodec:
			tools = append(tools, map[string]any{"type": "function", "name": name, "description": description, "parameters": parameters, "strict": false})
		case anthropicCodec:
			tools = append(tools, map[string]any{"name": name, "description": description, "input_schema": parameters})
		case bedrockCodec:
			tools = append(tools, map[string]any{"toolSpec": map[string]any{"name": name, "description": description, "inputSchema": map[string]any{"json": parameters}}})
		case geminiCodec:
			declarations = append(declarations, map[string]any{"name": name, "description": description, "parametersJsonSchema": parameters})
		default:
			return nil, ErrProtocol
		}
	}
	if codec == geminiCodec && len(declarations) > 0 {
		tools = append(tools, map[string]any{"functionDeclarations": declarations})
	}
	return canonicalValue(tools, OrdinaryLimit)
}

// ValidateToolArguments validates local arguments; the host allocates attempt bookkeeping.
func (p *Protocol) ValidateToolArguments(name string, raw []byte) (map[string]any, error) {
	value, err := Decode(raw, OrdinaryLimit)
	if err != nil {
		var issue *ArgumentError
		if errors.As(err, &issue) {
			return nil, err
		}
		return nil, argumentIssue("invalid_json", "", "Supply one valid UTF-8 JSON object with unique keys, finite JSON-safe numbers and bounded nesting; do not replay completed actions.")
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, argumentIssue("invalid_structure", "", "Expected object. Supply named tool arguments in one JSON object.")
	}
	if name == "attempt_execute" {
		if err := ValidateAttemptOrigin(object, nil); err != nil {
			return nil, err
		}
	}

	if name == "finish" {
		if _, exists := object["assessment"]; exists {
			return nil, argumentIssue("obsolete_wrapper", "/assessment", "Put summary, objectives and optional assessment collections beside finish_reason; omit the assessment wrapper.")
		}
	}
	if name == "attempt_execute" || name == "artifact_publish" {
		if _, err := modelContent(object, ""); err != nil {
			return nil, err
		}
	}
	if name == "attempt_execute" {
		if err := p.checkModelContent(object, ""); err != nil {
			var issue *ArgumentError
			if errors.As(err, &issue) {
				return nil, err
			}
		}
	}
	if input, ok := object["input"].(map[string]any); ok && name == "connection_test" {
		if err := p.checkModelContent(input, "/input"); err != nil {
			return nil, err
		}
	}
	document, _ := Decode(p.catalog.sources[ModelToolArgumentsSchema], OrdinaryLimit)
	matched := false
	for index, value := range document.(map[string]any)["oneOf"].([]any) {
		branch := value.(map[string]any)
		if branch["properties"].(map[string]any)["name"].(map[string]any)["const"] != name {
			continue
		}
		matched = true
		argsSchema := branch["properties"].(map[string]any)["arguments"].(map[string]any)
		if err := checkModelChoices(name, object, argsSchema); err != nil {
			return nil, err
		}
		if err := p.catalog.schemas[ModelToolArgumentsSchema].OneOf[index].Properties["arguments"].Validate(object); err != nil {
			return nil, p.catalog.schemaArgumentIssue(err)
		}
		break
	}
	if !matched {
		return nil, argumentIssue("unsupported_tool", "/name", "Use a tool from the advertised catalog.")
	}
	if name == "attempt_execute" {
		if err := p.checkModelContent(object, ""); err != nil {
			return nil, err
		}
	}
	if name == "snapshot_request" {
		if err := checkSnapshotDescription(object); err != nil {
			return nil, err
		}
	}
	if name == "artifact_publish" {
		if err := checkPublishedContent(object); err != nil {
			return nil, err
		}
	}
	if name == "reference_read" || name == "observation_read" {
		if _, ok := object["offset"]; !ok {
			object["offset"] = json.Number("0")
		}
		if _, ok := object["max_bytes"]; !ok {
			object["max_bytes"] = json.Number("4096")
		}
	}
	return object, nil
}

// ModelToolNames lists the authoritative catalog, including local tools.
func (p *Protocol) ModelToolNames() ([]string, error) {
	guides, err := p.ToolGuideNames()
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, name := range guides {
		if !strings.Contains(name, ".") {
			names = append(names, name)
		}
	}
	return names, nil
}

// ToolGuideNames lists every tool-guide reference: one per tool plus the
// section guides that carry details omitted from model-facing declarations.
// Permitted operations, when given, limit it to the tools a campaign offers.
func (p *Protocol) ToolGuideNames(operations ...string) ([]string, error) {
	guides, err := p.toolGuides()
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(guides))
	for name, guide := range guides {
		if operations == nil || toolOffered(guide.branch, operationSet(operations)) {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names, nil
}

// ToolGuidance returns a caller-owned copy of immutable, versioned reference
// material. Preparing guides once avoids decoding the whole catalog for every
// reference during repeated engine-context integrity checks. Permitted
// operations, when given, select the arguments that the campaign requires.
func (p *Protocol) ToolGuidance(name string, operations ...string) ([]byte, error) {
	guides, err := p.toolGuides()
	if err != nil {
		return nil, err
	}
	guide, ok := guides[name]
	if !ok {
		return nil, ErrProtocol
	}
	for op, raw := range guide.conditional {
		if slices.Contains(operations, op) {
			return bytes.Clone(raw), nil
		}
	}
	if guide.withoutTarget != nil && len(operations) > 0 && !slices.Contains(operations, "engine.attempt_execute") {
		return bytes.Clone(guide.withoutTarget), nil
	}
	return bytes.Clone(guide.raw), nil
}
func operationSet(operations []string) map[string]bool {
	set := map[string]bool{}
	for _, op := range operations {
		set[op] = true
	}
	return set
}

// toolGuide is one prepared guide, its form in campaigns that permit an operation on
// which some of the tool's arguments depend, and its form in campaigns without a target.
type toolGuide struct {
	branch        map[string]any
	raw           []byte
	conditional   map[string][]byte
	withoutTarget []byte
}

// The cache belongs to this loaded protocol, never a process-wide tool name.
// Runtime argument validation and capability-specific declarations remain separate.
func (p *Protocol) loadToolGuides() (map[string]toolGuide, error) {
	v, err := Decode(p.catalog.sources[ModelToolArgumentsSchema], OrdinaryLimit)
	if err != nil {
		return nil, err
	}
	guides := map[string]toolGuide{}
	for _, item := range v.(map[string]any)["oneOf"].([]any) {
		branch := item.(map[string]any)
		props := branch["properties"].(map[string]any)
		name := props["name"].(map[string]any)["const"].(string)
		// The guide serves the model-facing declaration; runtime validation of
		// the complete arguments remains authoritative.
		guide := map[string]any{"tool": name, "description": branch["description"], "arguments": branch["x-operator-provider-parameters"], "guidance": "Use the selected resource's details_reference for valid selectors and content. Use typed handles from corresponding verified inputs or tool results; never manufacture them. Runtime rejects invalid values before dispatch."}
		sections, _ := branch["x-operator-guides"].(map[string]any)
		if len(sections) > 0 {
			refs := []any{}
			for section := range sections {
				refs = append(refs, "tool-guide:"+name+"."+section)
			}
			sort.Slice(refs, func(i, j int) bool { return refs[i].(string) < refs[j].(string) })
			guide["section_guides"] = refs
		}
		if examples, ok := branch["x-operator-guidance"]; ok {
			guide["examples"] = examples
		}
		raw, err := canonicalValue(guide, OrdinaryLimit)
		if err != nil {
			return nil, err
		}
		prepared := toolGuide{branch: branch, raw: raw, conditional: map[string][]byte{}}
		conditional, _ := branch["x-operator-conditional-properties"].(map[string]any)
		for _, rule := range conditional {
			op := rule.(map[string]any)["required_operation"].(string)
			// Decoded afresh so that the variant cannot change the ordinary guide.
			source, err := canonicalValue(guide["arguments"], OrdinaryLimit)
			if err != nil {
				return nil, err
			}
			arguments, err := Decode(source, OrdinaryLimit)
			if err != nil {
				return nil, err
			}
			addConditionalProperties(branch, arguments.(map[string]any), map[string]bool{op: true})
			variant := maps.Clone(guide)
			variant["arguments"] = arguments
			if prepared.conditional[op], err = canonicalValue(variant, OrdinaryLimit); err != nil {
				return nil, err
			}
		}
		if other := targetless(branch); other != nil {
			variant := maps.Clone(guide)
			if _, ok := other["arguments"]; ok {
				delete(variant, "examples") // They describe the arguments that are replaced.
			}
			maps.Copy(variant, other)
			if prepared.withoutTarget, err = canonicalValue(variant, OrdinaryLimit); err != nil {
				return nil, err
			}
		}
		guides[name] = prepared
		for section, detail := range sections {
			entry := map[string]any{"tool": name, "guide": name + "." + section}
			for k, v := range detail.(map[string]any) {
				entry[k] = v
			}
			if raw, err = canonicalValue(entry, OrdinaryLimit); err != nil {
				return nil, err
			}
			guides[name+"."+section] = toolGuide{branch: branch, raw: raw}
		}
	}
	return guides, nil
}
