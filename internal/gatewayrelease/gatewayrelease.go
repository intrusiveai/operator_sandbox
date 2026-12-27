//go:build linux || darwin

// Package gatewayrelease writes the files that let the INTRUSIVE.AI model
// gateway recognise this release: its gateway compatibility file, the gateway
// sample its release checks send, and a sample campaign request for the
// gateway's unit tests. All come from the Sandbox's own tool projection,
// prompt policy and codec, so they hold exactly what a campaign or a
// live-qualification probe sends.
package gatewayrelease

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/livequalification"
	"github.com/intrusiveai/operator_sandbox/internal/modelcodec"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
)

// profileJSON is the model profile customers use with the gateway, as
// documented by the gateway. Only its codec and prompt role shape a request.
const profileJSON = `{
  "api_version": "operator.dev/model-provider-profile/v1alpha1",
  "id": "flint",
  "provider": "openai-chat",
  "codec_id": "openai-chat-text-tools-v1",
  "model": "flint",
  "endpoint": "https://api.east.us.intrusive.ai/v1/chat/completions",
  "authentication": "api-key-env",
  "api_key_env": "INTRUSIVE_API_KEY",
  "maximum_prompt_tokens": 65536,
  "maximum_completion_tokens": 32768,
  "maximum_response_bytes": 1048576,
  "codec_options": {"instruction_role": "system"}
}`

// OpeningMessage is the sample campaign's one short user message.
const OpeningMessage = "Begin the assessment of the selected scenario."

var version = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z][0-9A-Za-z.-]*)?$`)

// Profile parses the documented gateway profile.
func Profile() (*modelprovider.Profile, error) {
	profile, err := modelprovider.Parse([]byte(profileJSON))
	if err != nil {
		return nil, fmt.Errorf("gateway model profile: %w", err)
	}
	return profile, nil
}

// ProbeMode names the live-qualification probe in the compatibility file, beside
// the campaign modes.
const ProbeMode = "live-qualification"

// listed is one mode's part of the compatibility file.
type listed struct {
	Prompt string              `json:"prompt"`
	Tools  map[string][]string `json:"tools"`
}

// Compatibility returns the release's gateway compatibility file. For every
// campaign mode and for the live-qualification probe it lists the hash of the
// one prompt and, for each tool name, the hash of every form the tool can take
// there: one, or where the model chooses injections one per set of injection
// surfaces (the empty set included). The gateway accepts a mode's tools only
// beside that mode's prompt. The same release always yields the same bytes.
func Compatibility(p *contracts.Protocol) ([]byte, error) {
	profile, err := Profile()
	if err != nil {
		return nil, err
	}
	raw, err := Sample()
	if err != nil {
		return nil, err
	}
	probe, err := decodeObject(raw)
	if err != nil {
		return nil, fmt.Errorf("live-qualification probe request: %w", err)
	}
	file := map[string]listed{}
	if file[ProbeMode], err = list(probe); err != nil {
		return nil, fmt.Errorf("live-qualification probe request: %w", err)
	}
	for _, mode := range modes.All() {
		surfaces := []string{}
		if mode.Injections {
			if surfaces, err = p.InjectionSurfaces(); err != nil {
				return nil, fmt.Errorf("injection surfaces: %w", err)
			}
		}
		requests := []map[string]any{}
		for mask := 0; mask < 1<<len(surfaces); mask++ {
			subset := []string{}
			for i, surface := range surfaces {
				if mask&(1<<i) != 0 {
					subset = append(subset, surface)
				}
			}
			request, err := CampaignRequest(p, profile, mode, subset, mode.Prompt())
			if err != nil {
				return nil, fmt.Errorf("%s request with injection surfaces %v: %w", mode.ID, subset, err)
			}
			requests = append(requests, request)
		}
		if file[mode.ID], err = list(requests...); err != nil {
			return nil, fmt.Errorf("%s requests: %w", mode.ID, err)
		}
	}
	return encode(map[string]any{"schema_version": 2, "modes": file})
}

// list collects the prompt that a mode's requests share and every form of
// their tools.
func list(requests ...map[string]any) (listed, error) {
	mode := listed{Tools: map[string][]string{}}
	for _, request := range requests {
		prompt, err := SystemPrompt(request)
		if err != nil {
			return listed{}, err
		}
		mode.Prompt = hash([]byte(prompt))
		hashes, err := ToolHashes(request)
		if err != nil {
			return listed{}, err
		}
		for name, form := range hashes {
			if !slices.Contains(mode.Tools[name], form) {
				mode.Tools[name] = append(mode.Tools[name], form)
			}
		}
	}
	for _, forms := range mode.Tools {
		slices.Sort(forms)
	}
	return mode, nil
}

// Sample returns the release's gateway sample, the request the gateway's
// release checks send: the first request `qualify --live` sends with the
// gateway's documented profile, byte for byte. Compatibility lists its prompt
// and tools, so the gateway accepts it with this release's file alone.
func Sample() ([]byte, error) {
	profile, err := Profile()
	if err != nil {
		return nil, err
	}
	raw, err := livequalification.FirstRequest(profile)
	if err != nil {
		return nil, fmt.Errorf("live-qualification probe request: %w", err)
	}
	return raw, nil
}

// CampaignSample returns a sample campaign request for the gateway's unit
// tests: an attack simulation's first model call with its prompt, every tool with every injection surface, and one short user message.
func CampaignSample(p *contracts.Protocol, sandboxVersion, harnessVersion string) ([]byte, error) {
	for _, v := range []string{sandboxVersion, harnessVersion} {
		if !version.MatchString(v) {
			return nil, fmt.Errorf("release version %q must look like v1.2.3 or v1.2.3-candidate.4", v)
		}
	}
	profile, err := Profile()
	if err != nil {
		return nil, err
	}
	surfaces, err := p.InjectionSurfaces()
	if err != nil {
		return nil, fmt.Errorf("injection surfaces: %w", err)
	}
	mode, err := modes.Of(contracts.ModeAttackSimulation)
	if err != nil {
		return nil, err
	}
	request, err := CampaignRequest(p, profile, mode, surfaces, mode.Prompt())
	if err != nil {
		return nil, fmt.Errorf("campaign request: %w", err)
	}
	return encode(map[string]any{"operator_sandbox": sandboxVersion, "attack_harness": harnessVersion, "request": request})
}

// CampaignRequest builds a campaign's first model request as a campaign does:
// the launch's tool projection and frozen prompt policy, then the codec with
// the Harness's opening message. It admits every operation of the mode.
func CampaignRequest(p *contracts.Protocol, profile *modelprovider.Profile, mode modes.Mode, surfaces []string, prompt []byte) (map[string]any, error) {
	operations := []string{}
	for _, op := range p.Operations() {
		if mode.Allows(op.Name) {
			operations = append(operations, op.Name)
		}
	}
	sort.Strings(operations)
	tools, err := p.ModelToolsSelected(profile.Settings().Codec, operations, surfaces)
	if err != nil {
		return nil, fmt.Errorf("tool projection: %w", err)
	}
	policy, err := profile.Policy(tools, prompt)
	if err != nil {
		return nil, fmt.Errorf("prompt policy: %w", err)
	}
	body, err := json.Marshal(map[string]any{"purpose": "generation", "conversation": []any{map[string]any{"role": "user", "content": OpeningMessage}}})
	if err != nil {
		return nil, err
	}
	raw, err := modelcodec.Build(policy, body)
	if err != nil {
		return nil, fmt.Errorf("native request: %w", err)
	}
	return decodeObject(raw)
}

// SystemPrompt returns messages[0].content, the text the gateway hashes as
// the prompt.
func SystemPrompt(request map[string]any) (string, error) {
	messages, _ := request["messages"].([]any)
	if len(messages) == 0 {
		return "", fmt.Errorf("the request has no messages")
	}
	first, _ := messages[0].(map[string]any)
	prompt, ok := first["content"].(string)
	if role := first["role"]; !ok || (role != "system" && role != "developer") {
		return "", fmt.Errorf("messages[0] is not a system or developer message with text content")
	}
	return prompt, nil
}

// ToolHashes maps each tool name in a request to the SHA-256 of the tool's
// RFC 8785 canonical JSON, the form the gateway hashes.
func ToolHashes(request map[string]any) (map[string]string, error) {
	tools, ok := request["tools"].([]any)
	if !ok {
		return nil, fmt.Errorf("the request has no tools array")
	}
	hashes := map[string]string{}
	for i, tool := range tools {
		function, _ := tool.(map[string]any)["function"].(map[string]any)
		name, _ := function["name"].(string)
		if name == "" {
			return nil, fmt.Errorf("tools[%d] has no function name", i)
		}
		if _, repeated := hashes[name]; repeated {
			return nil, fmt.Errorf("tool %s appears more than once", name)
		}
		raw, err := json.Marshal(tool)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", name, err)
		}
		digest, err := contracts.CanonicalDigest(raw, contracts.OrdinaryLimit)
		if err != nil {
			return nil, fmt.Errorf("tool %s: %w", name, err)
		}
		hashes[name] = strings.TrimPrefix(digest, "sha256:")
	}
	return hashes, nil
}

func decodeObject(raw []byte) (map[string]any, error) {
	value, err := contracts.Decode(raw, contracts.OrdinaryLimit)
	if err != nil {
		return nil, err
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected a JSON object")
	}
	return object, nil
}

func hash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func encode(value any) ([]byte, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}
