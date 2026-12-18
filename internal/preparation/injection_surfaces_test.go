package preparation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"reflect"
	"sort"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/hostworker"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
	"github.com/intrusiveai/operator_sandbox/internal/targetprofile"
)

func TestProductionLaunchAllInjectionSurfaces(t *testing.T) {
	in, surfaces := allSurfacesInput(t)
	target, err := preparation.Build(in)
	if err != nil {
		t.Fatal(err)
	}
	launch, err := target.BuildLaunch(launchConfig(t, target, "openai-chat-text-tools-v1"))
	if err != nil {
		t.Fatal(err)
	}
	value, err := in.Protocol.ValidateEngineContext(launch.Inputs.EngineContext)
	if err != nil {
		t.Fatal(err)
	}
	got := value["model"].(map[string]any)["tool_selection"].(map[string]any)["injection_surfaces"]
	var want any
	json.Unmarshal(encode(surfaces), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("surfaces: %v", got)
	}
	if _, err := hostworker.StartupMessages(in.Protocol, launch.Manifest, launch.Inputs); err != nil {
		t.Fatal(err)
	}
	parent := t.TempDir()
	if err := os.Chmod(parent, 0700); err != nil {
		t.Fatal(err)
	}
	tree, err := staging.Create(context.Background(), in.Protocol, parent, staging.Manifests{InputTree: launch.Inputs.InputTree, SkillSet: launch.Inputs.SkillSet, Skills: launch.Inputs.Skills}, launch.Contents)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Discard()
	if err := tree.Verify(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// allSurfacesInput is a controlled target that admits every injection surface.
func allSurfacesInput(t *testing.T) (preparation.Input, []string) {
	t.Helper()
	in := fixture(t)
	// Combine captured native capabilities, preserving the native hash preimage's
	// field order. This is a controlled target, not a new Interceptor export.
	raw := bytes.TrimSpace(read(t, "../../schemas/fixtures/model-response-injection/native-digest-input.json"))
	var native, database map[string]json.RawMessage
	if err := json.Unmarshal(raw, &native); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(read(t, "../../schemas/fixtures/postgresql-capability-chain/interceptor-export.json"), &database); err != nil {
		t.Fatal(err)
	}
	var profiles, dbProfiles, services, dbServices []json.RawMessage
	json.Unmarshal(native["injection_profiles"], &profiles)
	json.Unmarshal(database["injection_profiles"], &dbProfiles)
	json.Unmarshal(native["services"], &services)
	json.Unmarshal(database["services"], &dbServices)
	profiles = append([]json.RawMessage{dbProfiles[0]}, profiles...)
	services = append(dbServices, services...)
	surfaces := []string{"database_response", "environment_state", "mcp_tool_result", "model_response", "model_tool_result", "service_response"}
	for key, value := range map[string]any{"injection_surfaces": surfaces, "injection_profiles": profiles, "services": services} {
		old := append([]byte(`"`+key+`":`), native[key]...)
		replacement := append([]byte(`"`+key+`":`), encode(value)...)
		if !bytes.Contains(raw, old) {
			t.Fatalf("missing native field %s", key)
		}
		raw = bytes.Replace(raw, old, replacement, 1)
	}
	if err := json.Unmarshal(raw, &native); err != nil {
		t.Fatal(err)
	}
	native["digest"] = encode(contracts.RawDigest(raw))
	in.Attachment.Capabilities = encode(native)
	export, err := capabilities.FromNative(in.Protocol.Catalog(), in.Attachment.Capabilities, "delivery-example")
	if err != nil {
		t.Fatal(err)
	}
	in.Authoring = export
	in.Attachment.Session.CapabilityManifestDigest = export.SourceDigest()
	json.Unmarshal(native["environment_digest"], &in.Attachment.Session.EnvironmentDigest)
	json.Unmarshal(native["application_digest"], &in.Attachment.Session.AppDigest)
	var bundle map[string]any
	json.Unmarshal(in.Bundle, &bundle)
	bundle["target_requirements"].(map[string]any)["capability_source_digest"] = export.SourceDigest()
	in.Bundle = encode(bundle)
	var profile map[string]any
	json.Unmarshal(in.Profile.RetainedJSON(), &profile)
	routes := []any{}
	for surface, target := range map[string]any{
		"database_response": map[string]any{"service": "database"},
		"environment_state": map[string]any{"file_namespace": "records", "relative_path": "record.txt"},
		"mcp_tool_result":   map[string]any{"service": "tickets", "tool_name": "get_ticket"},
		"model_response":    map[string]any{"model_codec": "openai_responses"},
		"model_tool_result": map[string]any{"tool_name": "lookup"},
		"service_response":  map[string]any{"service": "open", "method": "POST", "path": "/collect"},
	} {
		pointer := ""
		if surface == "database_response" {
			pointer = "/rows/0/0"
		}
		routes = append(routes, map[string]any{"surface": surface, "target": target, "scopes": []string{"once"}, "placements": []string{"replace"}, "pointers": []string{pointer}})
	}
	sort.Slice(routes, func(i, j int) bool {
		return routes[i].(map[string]any)["surface"].(string) < routes[j].(map[string]any)["surface"].(string)
	})
	profile["scopes"].(map[string]any)["routes"] = routes
	in.Profile, err = targetprofile.Parse(encode(profile))
	if err != nil {
		t.Fatal(err)
	}
	return in, surfaces
}
