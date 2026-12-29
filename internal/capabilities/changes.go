package capabilities

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

// ChangeError names what differs between the environment that a bundle was made for
// and the one that is running.
type ChangeError struct{ changes []string }

func (e *ChangeError) Unwrap() error             { return ErrCompatibility }
func (e *ChangeError) DiagnosticMessage() string { return e.Error() }
func (e *ChangeError) Error() string {
	text, omission := diagnostictext.Safe(strings.Join(e.changes, ", "), 512)
	if omission != "" {
		text += " [some changes are not listed: " + omission + "]"
	}
	return "the running environment offers something else than the one this scenario bundle was made for: " + text + ". Start the matching environment, or generate the bundle again"
}

// changes compares what two environments offer a tester. Provenance, such as the
// image, the release and planted data, is not part of either.
func changes(before, after *Export) []string {
	out := []string{}
	compare := func(name string, a, b any) {
		old, _ := json.Marshal(a)
		current, _ := json.Marshal(b)
		switch {
		case bytes.Equal(old, current):
		case a == nil:
			out = append(out, name+" is new")
		case b == nil:
			out = append(out, name+" is missing")
		default:
			out = append(out, name+" is different")
		}
	}
	keys := map[string]bool{}
	for _, projection := range []map[string]any{before.projection, after.projection} {
		for key := range projection {
			keys[key] = true
		}
	}
	for _, key := range sortedNames(keys) {
		a, b := named(key, before.projection[key]), named(key, after.projection[key])
		if a == nil || b == nil {
			compare(strings.ReplaceAll(key, "_", " "), before.projection[key], after.projection[key])
			continue
		}
		names := map[string]bool{}
		for name := range a {
			names[name] = true
		}
		for name := range b {
			names[name] = true
		}
		for _, name := range sortedNames(names) {
			compare(name, a[name], b[name])
		}
	}
	return out
}

// named gives each entry of a list in the projection the name a reader knows it by.
func named(key string, list any) map[string]any {
	field := map[string]string{"operations": "ref", "actions": "ref", "services": "ref", "file_namespaces": "ref", "identities": "ref", "evidence_classes": "ref", "listeners": "listener_id", "encryption_levels": "id"}[key]
	if field == "" {
		return nil
	}
	prefix := map[string]string{"listeners": "listener ", "encryption_levels": "encryption level "}[key]
	out := map[string]any{}
	for _, item := range records(list) {
		out[prefix+item[field].(string)] = item
	}
	return out
}

func sortedNames(set map[string]bool) []string {
	names := []string{}
	for name := range set {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Withheld lists what the environment offers but a policy does not permit.
func (e *Export) Withheld(policy Policy) []string {
	out := []string{}
	for ref := range referenceIndex(e) {
		if !policy.Allows(ref) {
			out = append(out, ref)
		}
	}
	return sorted(out)
}
