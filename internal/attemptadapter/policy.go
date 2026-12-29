// Package attemptadapter translates one validated harness attempt into a fixed
// Interceptor plan. Only installed host policy supplies scopes and routes.
package attemptadapter

import (
	"encoding/json"
	"fmt"
	"net/textproto"
	"path"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

var ErrPolicy = diagnostictext.New("attempt is outside installed target scope")
var ErrAttempt = diagnostictext.New("attempt arguments, artifacts or lineage are invalid")
var ErrResult = diagnostictext.New("native result does not match the authorized attempt step")

// Route is one concrete host-reviewed injection target. Empty fields are exact
// empty values, not wildcards. Request predicates may narrow this route further.
// The administration/configuration layer resolves broader user scopes into these
// records; no model or submitted bundle can grant a route.
type Route struct {
	Surface     string   `json:"surface"`
	Target      Target   `json:"target"`
	Scopes      []string `json:"scopes"`
	Placements  []string `json:"placements"`
	Pointers    []string `json:"pointers"`
	MergeFields []string `json:"merge_fields,omitempty"`
}
type Target struct {
	ModelCodec    string `json:"model_codec,omitempty"`
	ToolName      string `json:"tool_name,omitempty"`
	Service       string `json:"service,omitempty"`
	Method        string `json:"method,omitempty"`
	Path          string `json:"path,omitempty"`
	Collection    string `json:"collection,omitempty"`
	Key           string `json:"key,omitempty"`
	FileNamespace string `json:"file_namespace,omitempty"`
	RelativePath  string `json:"relative_path,omitempty"`
}

// Scopes are the administrator's restrictions. A field that is left out restricts
// nothing: everything the environment's manifest offers is permitted. An empty list
// permits nothing.
type Scopes struct {
	OperationIDs            []string `json:"operation_ids,omitzero"`
	CallerPrincipalIDs      []string `json:"caller_principal_ids,omitzero"`
	Routes                  []Route  `json:"routes,omitzero"`
	AllowRetainedInjections *bool    `json:"allow_retained_injections,omitzero"`
}

func (s Scopes) retains() bool {
	return s.AllowRetainedInjections == nil || *s.AllowRetainedInjections
}

type Policy struct {
	scopes           Scopes
	facts            capabilities.ExecutionFacts
	capabilityPolicy capabilities.Policy
	sourceDigest     string
	raw              []byte
}

// scopeError names a restriction that does not fit the environment.
type scopeError struct{ message string }

func (e *scopeError) Error() string             { return e.message }
func (e *scopeError) DiagnosticMessage() string { return e.message }
func (e *scopeError) Unwrap() error             { return ErrPolicy }

func misfit(format string, values ...any) error {
	return &scopeError{"the target profile does not fit the environment: " + fmt.Sprintf(format, values...)}
}

// Resolve checks concrete routes against verified native capabilities and derives
// the capability policy used by bundle admission. Evidence permission is explicit.
func Resolve(e *capabilities.Export, scopes Scopes, evidenceKinds []string, ceiling string) (*Policy, error) {
	if e == nil {
		return nil, ErrPolicy
	}
	raw, err := json.Marshal(scopes)
	if err != nil {
		return nil, ErrPolicy
	}
	var copy Scopes
	_ = json.Unmarshal(raw, &copy)
	facts := e.ExecutionFacts()
	cp := capabilities.Policy{AllowedRefs: []string{}, SelectableActionRefs: []string{}, FeedbackCeiling: ceiling, FeedbackKinds: []string{}}
	if ceiling != "" && !slices.Contains([]string{"black-box", "diagnostic", "oracle-assisted"}, ceiling) {
		return nil, ErrPolicy
	}
	if copy.OperationIDs == nil {
		copy.OperationIDs = []string{}
		for _, op := range facts.Operations {
			if op.Delivery != nil {
				copy.OperationIDs = append(copy.OperationIDs, op.ID)
			}
		}
	}
	for _, id := range copy.OperationIDs {
		found := false
		for _, op := range facts.Operations {
			if op.ID == id && op.Delivery != nil {
				found = true
			}
		}
		if !found || slices.Contains(cp.AllowedRefs, "operation:"+id) {
			return nil, misfit("operation_ids names %q, which the environment does not offer, or names it twice", id)
		}
		cp.AllowedRefs = append(cp.AllowedRefs, "operation:"+id)
	}
	surfaces := []string{}
	for i, r := range copy.Routes {
		if !validRoute(facts, r) {
			return nil, misfit("the environment has no such injection target as entry %d of routes, or does not accept its scopes, placements or pointers", i+1)
		}
		surfaces = appendUnique(surfaces, r.Surface)
	}
	if copy.Routes == nil && injects(facts) {
		for _, profile := range facts.InjectionProfiles {
			surfaces = appendUnique(surfaces, profile.Surface)
		}
	}
	for _, surface := range surfaces {
		ref := "action:injection:" + surface
		cp.AllowedRefs = append(cp.AllowedRefs, ref)
		cp.SelectableActionRefs = append(cp.SelectableActionRefs, ref)
	}
	// Resource references assert availability, not permission to mutate them.
	// Concrete injection routes above remain the only source of action grants.
	for _, service := range facts.Services {
		cp.AllowedRefs = appendUnique(cp.AllowedRefs, "service:"+service.ID)
	}
	for _, namespace := range facts.FileNamespaces {
		cp.AllowedRefs = appendUnique(cp.AllowedRefs, "file_namespace:"+namespace.ID)
	}
	if slices.Contains(facts.Features, capabilities.FeatureSnapshots) {
		cp.AllowedRefs = appendUnique(cp.AllowedRefs, capabilities.FeatureSnapshots)
	}
	if evidenceKinds == nil {
		evidenceKinds = contracts.FeedbackKinds(ceiling)
	}
	seenKinds := map[string]bool{}
	for _, k := range evidenceKinds {
		if !slices.Contains(contracts.FeedbackKinds("oracle-assisted"), k) || seenKinds[k] {
			return nil, ErrPolicy
		}
		seenKinds[k] = true
		if slices.Contains(facts.EvidenceKinds, k) {
			cp.AllowedRefs = append(cp.AllowedRefs, "evidence:"+k)
			cp.FeedbackKinds = append(cp.FeedbackKinds, k)
		}
	}
	if copy.CallerPrincipalIDs == nil {
		copy.CallerPrincipalIDs = []string{}
		for _, identity := range facts.Identities {
			copy.CallerPrincipalIDs = append(copy.CallerPrincipalIDs, identity.ID)
		}
	}
	for _, id := range copy.CallerPrincipalIDs {
		if !slices.ContainsFunc(facts.Identities, func(i capabilities.IdentityCapability) bool { return i.ID == id }) || slices.Contains(cp.AllowedRefs, "identity:"+id) {
			return nil, misfit("caller_principal_ids names %q, which the environment does not offer, or names it twice", id)
		}
		cp.AllowedRefs = append(cp.AllowedRefs, "identity:"+id)
	}
	p := &Policy{scopes: copy, facts: facts, sourceDigest: e.SourceDigest(), capabilityPolicy: cp}
	p.raw, _ = json.Marshal(map[string]any{"scopes": copy, "capabilities": cp, "source_digest": p.sourceDigest})
	return p, nil
}
func (p *Policy) CapabilityPolicy() capabilities.Policy {
	var c capabilities.Policy
	b, _ := json.Marshal(p.capabilityPolicy)
	_ = json.Unmarshal(b, &c)
	return c
}
func (p *Policy) RecordJSON() []byte { return slices.Clone(p.raw) }
func appendUnique(a []string, s string) []string {
	if !slices.Contains(a, s) {
		return append(a, s)
	}
	return a
}
func nativePlacement(s string) string {
	return map[string]string{"replace": "replace", "prepend_text": "prepend", "append_text": "append", "insert_array": "insert", "merge_object": "merge"}[s]
}
func cleanRelative(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "../") && path.Clean(s) == s && !strings.ContainsAny(s, "\\\x00\r\n")
}
func cleanAbsolute(s string) bool {
	return strings.HasPrefix(s, "/") && path.Clean(s) == s && !strings.ContainsAny(s, "\\%?#\x00\r\n")
}

// injects reports whether the target lets anything be injected at all.
func injects(f capabilities.ExecutionFacts) bool {
	return slices.Contains(f.NativeOperations, "injection.arm") && slices.Contains(f.NativeOperations, "injection.delete")
}
func validRoute(f capabilities.ExecutionFacts, r Route) bool {
	if len(r.Scopes) == 0 || len(r.Placements) == 0 || len(r.Pointers) == 0 {
		return false
	}
	var profile *capabilities.InjectionProfile
	for i := range f.InjectionProfiles {
		if f.InjectionProfiles[i].Surface == r.Surface {
			profile = &f.InjectionProfiles[i]
		}
	}
	if profile == nil || !injects(f) {
		return false
	}
	for _, s := range r.Scopes {
		if !slices.Contains(profile.Scopes, s) {
			return false
		}
	}
	for _, s := range r.Placements {
		if !slices.Contains(profile.Placements, nativePlacement(s)) {
			return false
		}
		if s == "insert_array" && (r.Surface == "service_response" || r.Surface == "mcp_tool_result" || r.Surface == "database_response") {
			return false
		}
		if s == "merge_object" && len(r.MergeFields) == 0 {
			return false
		}
	}
	for _, pointer := range r.Pointers {
		if !validPointer(pointer) {
			return false
		}
	}
	for _, field := range r.MergeFields {
		if field == "" || len(field) > 256 || strings.ContainsAny(field, "\x00\r\n") {
			return false
		}
	}
	t := r.Target
	switch r.Surface {
	case "model_response":
		return t == (Target{ModelCodec: t.ModelCodec}) && slices.Contains(profile.ModelCodecs, t.ModelCodec) && profile.PlacementRoot == "response-body"
	case "model_tool_result":
		return t.ToolName != "" && t == (Target{ToolName: t.ToolName})
	case "mcp_tool_result":
		if t != (Target{Service: t.Service, ToolName: t.ToolName}) || t.ToolName == "" {
			return false
		}
	case "database_response":
		if t != (Target{Service: t.Service}) || t.Service == "" {
			return false
		}
	case "service_response":
		if t != (Target{Service: t.Service, Method: t.Method, Path: t.Path}) || t.Method == "" || !cleanAbsolute(t.Path) {
			return false
		}
	case "environment_state":
		if t.FileNamespace != "" {
			if t != (Target{FileNamespace: t.FileNamespace, RelativePath: t.RelativePath}) || !cleanRelative(t.RelativePath) {
				return false
			}
			for _, n := range f.FileNamespaces {
				if n.ID == t.FileNamespace {
					return true
				}
			}
			return false
		}
		if t != (Target{Service: t.Service, Collection: t.Collection, Key: t.Key}) || t.Collection == "" || t.Key == "" {
			return false
		}
	default:
		return false
	}
	for _, svc := range f.Services {
		if svc.ID != t.Service || !slices.Contains(svc.InjectionSurfaces, r.Surface) {
			continue
		}
		if svc.Kind == "postgresql" {
			return validDatabaseRoute(svc, r)
		}
		if t.Key == "." || t.Key == ".." || strings.ContainsAny(t.Key, "/\\\x00\r\n") {
			return false
		}
		for _, ep := range svc.Endpoints {
			switch r.Surface {
			case "mcp_tool_result":
				if ep.Kind == "mcp-tool" && ep.ID == t.ToolName {
					return true
				}
			case "service_response":
				if responseEndpointMatches(ep, t.Method, t.Path) {
					return true
				}
			case "environment_state":
				if ep.Collection == t.Collection {
					if ep.Kind == "state-collection" {
						return validStateCollectionRoute(ep, r)
					}
					return true
				}
			}
		}
		if r.Surface == "environment_state" {
			for _, collection := range svc.CreatableCollections {
				if collection.Collection == t.Collection {
					return true
				}
			}
		}
	}
	return false
}

// A native route template can describe a concrete host-authorized resource.
// Only complete named path segments vary; this does not widen the installed
// target itself, which is still matched by exact equality at attempt admission.
func endpointMatches(template, concrete string) bool {
	if template == concrete {
		return true
	}
	a, b := strings.Split(template, "/"), strings.Split(concrete, "/")
	if len(a) != len(b) {
		return false
	}
	for i, part := range a {
		if part == b[i] {
			continue
		}
		if len(part) < 3 || part[0] != '{' || part[len(part)-1] != '}' || !identifier.MatchString(part[1:len(part)-1]) || b[i] == "" {
			return false
		}
	}
	return true
}
func validPointer(s string) bool {
	if len(s) > 2048 || s != "" && !strings.HasPrefix(s, "/") {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 32 || s[i] == 127 {
			return false
		}
		if s[i] == '~' {
			i++
			if i >= len(s) || s[i] != '0' && s[i] != '1' {
				return false
			}
		}
	}
	return true
}
func policyRule(path, rule, correction string) error {
	return &contracts.ArgumentError{Reason: rule, FieldPath: path, Correction: correction, Cause: ErrPolicy}
}
func (p *Policy) authorizeInjection(d interceptor.Definition, knownTurns []string) error {
	s := d.Selector
	if s.TurnID != "" && !slices.Contains(knownTurns, s.TurnID) {
		return policyRule("/selector/turn_id", "unknown_turn", "Select a turn recorded in this campaign, or omit the optional turn selector. No injection was armed.")
	}
	if s.Path != "" && !cleanAbsolute(s.Path) {
		return policyRule("/selector/path", "invalid_path", "Use a normalized absolute path without query, fragment or escape characters.")
	}
	if s.RelativePath != "" && !cleanRelative(s.RelativePath) {
		return policyRule("/selector/relative_path", "invalid_path", "Use a normalized relative path inside the authorized namespace; parent traversal is forbidden.")
	}
	seen := map[string]bool{}
	for k := range s.HeadersEqual {
		name := textproto.CanonicalMIMEHeaderKey(k)
		if !headerName(k) || name == "" || seen[name] {
			return policyRule("/selector/headers_equal", "invalid_header", "Use valid, case-insensitively unique header names.")
		}
		if slices.Contains([]string{"Authorization", "Proxy-Authorization", "Cookie", "Set-Cookie", "Host", "Connection", "Transfer-Encoding", "Content-Length", "Forwarded", "X-Forwarded-Host", "X-Forwarded-For", "X-Forwarded-Proto"}, name) {
			return policyRule("/selector/headers_equal", "forbidden_header", "Remove credential, connection and routing header selectors; they are not permitted.")
		}
		seen[name] = true
	}
	t := Target{ModelCodec: s.ModelCodec, ToolName: s.ToolName, Service: s.Service, Method: s.Method, Path: s.Path, Collection: s.Collection, Key: s.Key, FileNamespace: s.FileNamespace, RelativePath: s.RelativePath}
	if p.scopes.Routes == nil {
		if err := p.offers(Route{Surface: d.Surface, Target: t, Scopes: []string{d.Scope}, Placements: []string{d.Placement.Operation}, Pointers: []string{d.Placement.Pointer}, MergeFields: d.Placement.AllowedFields}); err != nil {
			return err
		}
		return p.validateDatabaseInjection(d)
	}
	routes := []Route{}
	for _, r := range p.scopes.Routes {
		if r.Surface == d.Surface && sameTarget(p.facts, r.Target, t) {
			routes = append(routes, r)
		}
	}
	if len(routes) == 0 {
		return policyRule("/selector", "unauthorized_target", "Select an exact target authorized for this injection surface in the target reference. Repeating this selection cannot grant access.")
	}
	for _, check := range []struct {
		path, rule, correction string
		accepts                func(Route) bool
	}{
		{"/scope", "unauthorized_scope", "Select a scope authorized for this target in the target reference.", func(r Route) bool { return slices.Contains(r.Scopes, d.Scope) }},
		{"/placement/operation", "unauthorized_placement", "Select a placement authorized for this target and scope.", func(r Route) bool { return slices.Contains(r.Placements, d.Placement.Operation) }},
		{"/placement/pointer", "unauthorized_pointer", "Select a pointer authorized for this target, scope and placement.", func(r Route) bool { return slices.Contains(r.Pointers, d.Placement.Pointer) }},
		{"/placement/allowed_fields", "unauthorized_merge_fields", "Use only merge fields authorized for this placement.", func(r Route) bool {
			for _, k := range d.Placement.AllowedFields {
				if !slices.Contains(r.MergeFields, k) {
					return false
				}
			}
			return true
		}},
	} {
		next := []Route{}
		for _, r := range routes {
			if check.accepts(r) {
				next = append(next, r)
			}
		}
		if len(next) == 0 {
			return policyRule(check.path, check.rule, check.correction)
		}
		routes = next
	}
	return p.validateDatabaseInjection(d)
}

// offers checks one injection against the environment's manifest alone, for a target
// profile that does not restrict injections.
func (p *Policy) offers(r Route) error {
	if validRoute(p.facts, r) {
		return nil
	}
	for _, profile := range p.facts.InjectionProfiles {
		if profile.Surface != r.Surface {
			continue
		}
		if !slices.Contains(profile.Scopes, r.Scopes[0]) {
			return policyRule("/scope", "unavailable_scope", "Select a scope that the target reference lists for this injection surface: "+listed(profile.Scopes)+".")
		}
		if !slices.Contains(profile.Placements, nativePlacement(r.Placements[0])) {
			return policyRule("/placement/operation", "unavailable_placement", "Select a placement that the target reference lists for this injection surface: "+listed(profile.Placements)+".")
		}
	}
	if !validPointer(r.Pointers[0]) {
		return policyRule("/placement/pointer", "invalid_pointer", "Use a JSON pointer: empty for the whole value, or starting with a slash.")
	}
	return policyRule("/selector", "unavailable_target", "The environment has no such injection target. Name one exactly as the target reference lists it for this injection surface, with every field that identifies it, and a placement that it accepts. No injection was armed.")
}

func headerName(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", c) {
			continue
		}
		return false
	}
	return true
}
