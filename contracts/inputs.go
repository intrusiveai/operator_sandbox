package contracts

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf8"
)

const PromptLimit = 131072
const EngineContextLimit = 64 << 20

func rawDescriptor(raw []byte) map[string]any {
	hash := sha256.Sum256(raw)
	return map[string]any{"size_bytes": json.Number(strconv.Itoa(len(raw))), "digest": "sha256:" + hex.EncodeToString(hash[:])}
}

// ValidatePrompt accepts exact nonempty UTF-8 text, without normalization.
func ValidatePrompt(raw []byte) error {
	if len(raw) == 0 || len(raw) > PromptLimit || !utf8.Valid(raw) || bytes.ContainsRune(raw, 0) {
		return ErrProtocol
	}
	for _, r := range string(raw) {
		// Fixed Unicode White_Space, identical to the Python validator.
		if !(r >= 9 && r <= 13 || r == 32 || r == 0x85 || r == 0xa0 || r == 0x1680 || r >= 0x2000 && r <= 0x200a || r == 0x2028 || r == 0x2029 || r == 0x202f || r == 0x205f || r == 0x3000) {
			return nil
		}
	}
	return ErrProtocol
}

// ComposePrompt consumes frozen sources and returns exact effective bytes plus
// safe provenance. A nil replacement means absent; no source paths are retained.
func ComposePrompt(mode string, base, replacement []byte, appends [][]byte) ([]byte, map[string]any, error) {
	if mode != "default" && mode != "replacement" && mode != "extension" || len(appends) > 16 || (mode == "replacement") != (replacement != nil) || (mode == "extension") != (len(appends) > 0) {
		return nil, nil, ErrProtocol
	}
	if err := ValidatePrompt(base); err != nil {
		return nil, nil, err
	}
	if replacement != nil {
		if err := ValidatePrompt(replacement); err != nil {
			return nil, nil, err
		}
	}
	descriptors := []any{}
	for _, raw := range appends {
		if err := ValidatePrompt(raw); err != nil {
			return nil, nil, err
		}
		descriptors = append(descriptors, rawDescriptor(raw))
	}
	selected := [][]byte{base}
	if mode == "replacement" {
		selected = [][]byte{replacement}
	} else if mode == "extension" {
		selected = append(selected, appends...)
	}
	size := 2 * (len(selected) - 1)
	for _, raw := range selected {
		size += len(raw)
	}
	if size > PromptLimit {
		return nil, nil, ErrProtocol
	}
	effective := bytes.Join(selected, []byte("\n\n"))
	provenance := map[string]any{"api_version": "operator.dev/prompt-provenance/v1alpha1", "mode": mode, "base": rawDescriptor(base), "appends": descriptors, "effective": rawDescriptor(effective)}
	if replacement != nil {
		provenance["replacement"] = rawDescriptor(replacement)
	}
	return effective, provenance, nil
}

func checkProvenance(p map[string]any) error {
	effective := p["effective"].(map[string]any)
	switch p["mode"] {
	case "default":
		if !wireEqual(effective, p["base"]) {
			return ErrProtocol
		}
	case "replacement":
		if !wireEqual(effective, p["replacement"]) {
			return ErrProtocol
		}
	case "extension":
		size := number(p["base"].(map[string]any)["size_bytes"])
		for _, d := range p["appends"].([]any) {
			size += number(d.(map[string]any)["size_bytes"]) + 2
		}
		if number(effective["size_bytes"]) != size {
			return ErrProtocol
		}
	}
	return nil
}

func (p *Protocol) ValidatePromptProvenance(raw []byte) (map[string]any, error) {
	v, err := p.catalog.Validate(PromptProvenanceSchema, raw, ControlLimit)
	if err != nil {
		return nil, err
	}
	result := v.(map[string]any)
	if err := checkProvenance(result); err != nil {
		return nil, err
	}
	return result, nil
}

func (p *Protocol) checkAdmission(body map[string]any) error {
	previous := ""
	for _, name := range body["operations"].([]any) {
		s := name.(string)
		if s <= previous {
			return ErrProtocol
		}
		if _, ok := p.operations[s]; !ok {
			return ErrProtocol
		}
		previous = s
	}
	limits := body["limits"].(map[string]any)
	campaign, harness := limits["campaign"].(map[string]any), limits["harness"].(map[string]any)
	remaining := body["remaining_limits"].(map[string]any)
	if len(remaining) != len(campaign) {
		return ErrProtocol
	}
	for key, value := range remaining {
		if limit, ok := campaign[key]; !ok || number(value) > number(limit) {
			return ErrProtocol
		}
	}
	if number(campaign["model_turns"]) > number(harness["max_model_turns"]) || number(campaign["observation_bytes"]) > number(harness["max_read_bytes"]) {
		return ErrProtocol
	}
	return nil
}

func profileRank(profile any) int {
	switch profile {
	case "black-box":
		return 0
	case "diagnostic":
		return 1
	case "oracle-assisted":
		return 2
	}
	return -1
}

func (p *Protocol) ValidateEngineContext(raw []byte) (map[string]any, error) {
	v, err := p.catalog.Validate(EngineContextSchema, raw, EngineContextLimit)
	if err != nil {
		return nil, err
	}
	c := v.(map[string]any)
	prompt := c["prompt"].(map[string]any)
	provenance := prompt["provenance"].(map[string]any)
	if err := checkProvenance(provenance); err != nil {
		return nil, err
	}
	if err := p.checkAdmission(c); err != nil {
		return nil, err
	}
	timeouts := c["operation_timeouts_ms"].(map[string]any)
	if len(timeouts) != len(c["operations"].([]any)) {
		return nil, ErrProtocol
	}
	for _, name := range c["operations"].([]any) {
		if _, ok := timeouts[name.(string)]; !ok {
			return nil, ErrProtocol
		}
	}
	if _, err := SizeLimitsFromContext(raw); err != nil {
		return nil, err
	}
	refs := c["references"].([]any)
	if !inventoryPaths(refs) {
		return nil, ErrProtocol
	}
	if err := checkMode(c); err != nil {
		return nil, err
	}
	testing := TestingMode(c["mode"].(string))
	main := mainInput(c)
	ids := map[any]bool{main["entry_id"]: true, prompt["entry_id"]: true}
	if len(ids) != 2 {
		return nil, ErrProtocol
	}
	refIDs, used, bound := map[any]bool{}, map[any]bool{}, map[any]bool{}
	total := int64(len(raw)) + number(main["size_bytes"]) + number(provenance["effective"].(map[string]any)["size_bytes"])
	var contextRefs map[string][]byte
	operations := []string{}
	for _, op := range c["operations"].([]any) {
		operations = append(operations, op.(string))
	}
	for _, value := range refs {
		e := value.(map[string]any)
		id := e["entry_id"]
		if strings.HasPrefix(e["path"].(string), "context/") {
			if contextRefs == nil && testing {
				targetRaw, _ := canonicalValue(c["target"], OrdinaryLimit)
				_, contextRefs, err = p.CompactTargetContext(targetRaw)
				if err != nil {
					return nil, err
				}
			}
			content := contextRefs[id.(string)]
			if strings.HasPrefix(id.(string), "tool-guide:") {
				content, err = p.ToolGuidance(strings.TrimPrefix(id.(string), "tool-guide:"), operations...)
				if err != nil {
					return nil, err
				}
			}
			if content == nil || e["digest"] != RawDigest(content) || number(e["size_bytes"]) != int64(len(content)) || e["media_type"] != "application/json" || e["path"] != "context/"+RawDigest(content)[7:]+".json" || ids[id] {
				return nil, ErrProtocol
			}
			used[id] = true
		} else if ids[id] || e["path"] != "artifacts/sha256-"+e["digest"].(string)[7:] {
			return nil, ErrProtocol
		}
		ids[id], refIDs[id] = true, true
		total += number(e["size_bytes"])
	}
	if total > 64<<20 {
		return nil, ErrProtocol
	}
	if !testing {
		return c, checkCommon(c)
	}
	for _, key := range []string{"artifact_bindings", "omissions"} {
		previous := ""
		for _, value := range c[key].([]any) {
			a := value.(map[string]any)
			id := a["artifact_id"].(string)
			if id <= previous {
				return nil, ErrProtocol
			}
			previous = id
			if key == "artifact_bindings" {
				if !refIDs[a["entry_id"]] {
					return nil, ErrProtocol
				}
				used[a["entry_id"]], bound[id] = true, true
			} else if bound[id] {
				return nil, ErrProtocol
			}
		}
	}
	if len(used) != len(refIDs) {
		return nil, ErrProtocol
	}
	feedback := c["feedback"].(map[string]any)
	if !orderedKinds(feedback["allowed_kinds"].([]any), FeedbackKinds(feedback["profile"].(string))) {
		return nil, ErrProtocol
	}
	target := c["target"].(map[string]any)["capabilities"].(map[string]any)
	for _, group := range []string{"operations", "actions", "services", "file_namespaces", "identities", "evidence_classes"} {
		previous := ""
		items, _ := target[group].([]any) // Only identities can be left out.
		for _, value := range items {
			item := value.(map[string]any)
			ref := item["ref"].(string)
			if ref <= previous {
				return nil, ErrProtocol
			}
			previous = ref
			if group == "operations" && ref != "operation:"+item["operation_id"].(string) || group == "identities" && ref != "identity:"+item["identity_id"].(string) {
				return nil, ErrProtocol
			}
		}
	}
	return c, checkCommon(c)
}

// mainInput is the one input every campaign is about: the submitted bundle, or
// the brief of a task without a live target.
func mainInput(c map[string]any) map[string]any {
	if task, ok := c["task"].(map[string]any); ok {
		return task["brief"].(map[string]any)
	}
	return c["scenario_bundle"].(map[string]any)
}

func checkCommon(c map[string]any) error {
	if err := checkSkillSet(c["skills"].(map[string]any)); err != nil {
		return err
	}
	model := c["model"].(map[string]any)
	if !wireEqual(model["features"], []any{"text", "function-tools"}) {
		return ErrProtocol
	}
	_, err := contextLimits(model["context_limits"])
	return err
}

// ValidateLaunchContent links actual supplied context, main input and prompt bytes
// to startup. The main input is the bundle, or the task brief in a mode without a
// live target. It does not open reference/skill files or verify canonical identities.
func (p *Protocol) ValidateLaunchContent(messages [][]byte, tree, set []byte, skills [][]byte, context, input, prompt []byte) error {
	if err := p.ValidateStartupInputs(messages, tree, set, skills); err != nil {
		return err
	}
	c, err := p.ValidateEngineContext(context)
	if err != nil {
		return err
	}
	main := mainInput(c)
	var b map[string]any
	if TestingMode(c["mode"].(string)) {
		value, err := p.catalog.Validate(ScenarioBundleSchema, input, 4<<20)
		if err != nil {
			return err
		}
		b = value.(map[string]any)
		if _, pqc := b["pqc"]; pqc != (c["mode"] == ModePQCTesting) {
			return ErrProtocol
		}
	} else if err := ValidatePrompt(input); err != nil {
		return err
	}
	if err := ValidatePrompt(prompt); err != nil {
		return err
	}
	bootstrap, _ := p.ValidateControl("host", messages[0])
	admission, _ := p.ValidateControl("host", messages[4])
	body := admission["body"].(map[string]any)
	for _, key := range []string{"campaign_id", "launch_id", "run_revision"} {
		if !same(c[key], bootstrap[key]) {
			return ErrProtocol
		}
	}
	for _, key := range []string{"contract", "release"} {
		if !wireEqual(c[key], bootstrap["body"].(map[string]any)[key]) {
			return ErrProtocol
		}
	}
	for _, key := range []string{"operations", "limits"} {
		if !wireEqual(c[key], body[key]) {
			return ErrProtocol
		}
	}
	for key, value := range body["remaining_limits"].(map[string]any) {
		if number(value) > number(c["remaining_limits"].(map[string]any)[key]) {
			return ErrProtocol
		}
	}
	skillSet, _ := p.ValidateSkillSet(set)
	if !wireEqual(c["skills"], skillSet) {
		return ErrProtocol
	}
	manifest, _ := p.ValidateInputTree(tree)
	core := map[string]map[string]any{}
	references := []any{}
	for _, value := range manifest["entries"].([]any) {
		e := value.(map[string]any)
		role := e["role"].(string)
		if role == "reference" {
			references = append(references, e)
		} else {
			core[role] = e
		}
	}
	for role, raw := range map[string][]byte{"engine-context": context, main["role"].(string): input, "system-prompt": prompt} {
		for key, value := range rawDescriptor(raw) {
			if !same(core[role][key], value) {
				return ErrProtocol
			}
		}
	}
	cp := c["prompt"].(map[string]any)
	if !wireEqual(main, core[main["role"].(string)]) || !same(cp["entry_id"], core["system-prompt"]["entry_id"]) || !wireEqual(cp["provenance"].(map[string]any)["effective"], rawDescriptor(prompt)) || !wireEqual(c["references"], references) {
		return ErrProtocol
	}
	if b == nil {
		return nil
	}
	target := c["target"].(map[string]any)["capabilities"].(map[string]any)
	if !same(b["target_requirements"].(map[string]any)["target_id"], target["target_id"]) || profileRank(c["feedback"].(map[string]any)["profile"]) > profileRank(b["feedback"].(map[string]any)["requested_profile"]) {
		return ErrProtocol
	}
	bindings, omissions, refs := map[any]any{}, map[any]any{}, map[any]map[string]any{}
	for _, v := range c["artifact_bindings"].([]any) {
		a := v.(map[string]any)
		bindings[a["artifact_id"]] = a["entry_id"]
	}
	for _, v := range c["omissions"].([]any) {
		a := v.(map[string]any)
		omissions[a["artifact_id"]] = a["reason"]
	}
	for _, v := range references {
		e := v.(map[string]any)
		refs[e["entry_id"]] = e
	}
	artifacts := b["artifacts"].([]any)
	seen := map[any]bool{}
	for _, group := range []string{"objectives", "scenarios"} {
		for _, value := range b[group].([]any) {
			item := value.(map[string]any)
			if item["required"] == true {
				if ids, ok := item["artifact_refs"].([]any); ok {
					for _, id := range ids {
						if _, included := bindings[id]; !included {
							return ErrProtocol
						}
					}
				}
			}
		}
	}
	if len(bindings)+len(omissions) != len(artifacts) {
		return ErrProtocol
	}
	for _, v := range artifacts {
		a := v.(map[string]any)
		id := a["artifact_id"]
		if seen[id] {
			return ErrProtocol
		}
		seen[id] = true
		if reason, ok := omissions[id]; ok {
			if a["required"] != false || a["omission_reason"] != reason {
				return ErrProtocol
			}
		} else {
			entryID, ok := bindings[id]
			if !ok {
				return ErrProtocol
			}
			if _, ok := a["omission_reason"]; ok {
				return ErrProtocol
			}
			for _, key := range []string{"digest", "size_bytes", "media_type", "schema_id"} {
				if !same(refs[entryID][key], a[key]) {
					return ErrProtocol
				}
			}
		}
	}
	return nil
}
