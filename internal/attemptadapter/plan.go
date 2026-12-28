package attemptadapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/feedback"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/nativedelivery"
	"github.com/intrusiveai/operator_sandbox/internal/operationpolicy"
)

var identifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)
var digestID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

type request struct {
	APIVersion            string                          `json:"api_version"`
	Kind                  string                          `json:"kind"`
	RequestID             string                          `json:"request_id"`
	Origin                string                          `json:"origin"`
	ScenarioID            string                          `json:"scenario_id"`
	ThreadID              string                          `json:"thread_id"`
	AttemptID             string                          `json:"attempt_id"`
	ParentAttemptID       string                          `json:"parent_attempt_id"`
	Generation            uint64                          `json:"generation"`
	AttemptIndex          uint64                          `json:"attempt_index"`
	Payload               interceptor.ArtifactDescriptor  `json:"payload"`
	Carrier               *interceptor.ArtifactDescriptor `json:"carrier"`
	Generator             interceptor.Generator           `json:"generator"`
	StrategyProvenanceRef string                          `json:"strategy_provenance_ref"`
	PreActions            []struct {
		ActionID   string                 `json:"action_id"`
		Parameters interceptor.Definition `json:"parameters"`
	} `json:"pre_actions"`
	Invocation struct {
		OperationID       string            `json:"operation_id"`
		InputSource       string            `json:"input_source"`
		MediaType         string            `json:"media_type"`
		CallerPrincipalID string            `json:"caller_principal_id"`
		PathParameters    map[string]string `json:"path_parameters"`
		Query             string            `json:"query"`
		InterfaceLevel    string            `json:"interface_level"`
	} `json:"invocation"`
	Probe   *interceptor.ProbeRequest `json:"probe"`
	Cleanup struct {
		Delete bool `json:"delete_actions_after_observation"`
	} `json:"cleanup"`
	Selection *interceptor.ObservationSelection `json:"observation_selection"`
}

// Artifact and Parent come from the host's verified campaign retention/current
// native lineage, never descriptors or parent assertions supplied by the harness.
type Artifact struct {
	CampaignID string
	Descriptor interceptor.ArtifactDescriptor
	Bytes      []byte
}
type Parent struct {
	SessionID          string
	Context            interceptor.AttemptContext
	CampaignGeneration uint64 // Original harness generation, when native roots were rebased.
}
type Inputs struct {
	Live                *capabilities.Live
	Compatibility       *capabilities.Compatibility
	Policy              *Policy
	Artifacts           map[string]Artifact
	Parent              *Parent
	PriorParent         *Parent // Verified campaign history absent from the restored registry.
	KnownTurnIDs        []string
	ScenarioIDs         []string
	ReleaseDigest       string
	CreatedAt, Deadline time.Time
	SessionRevision     uint64
	FeedbackBytes       int64
	NativeUse           map[string]int64 // Native steps already sent in this session, by operation.
}
type command struct {
	Operation string          `json:"operation"`
	Body      json.RawMessage `json:"body"`
	Attempt   *attemptRef     `json:"attempt,omitempty"`
}
type artifactRegistration struct {
	Descriptor interceptor.ArtifactDescriptor `json:"descriptor"`
	Content    []byte                         `json:"content"`
}
type armRequest struct {
	Definition interceptor.Definition `json:"definition"`
}

// Plan is pure, immutable translation. Its commands contain exact verified bytes
// and declared selectors. Rationale/technique prose never selects a native tactic.
type Plan struct {
	started                        time.Time
	allowanceMS                    int64
	deadlineSource                 string
	httpTarget                     *httpExecution
	catalog                        *contracts.Catalog
	request                        request
	context                        interceptor.AttemptContext
	binding                        interceptor.Binding
	policy                         *feedback.Policy
	commands                       []command
	cleanup                        []command
	actions                        map[string]string
	switched                       bool
	deadline                       time.Time
	revision                       uint64
	feedbackBytes                  int64
	record                         []byte
	rawRequest                     []byte
	sourceDigest, projectionDigest string
}

func (p *Plan) RecordJSON() []byte       { return bytes.Clone(p.record) }
func (p *Plan) RequestID() string        { return p.request.RequestID }
func (p *Plan) FeedbackAllowance() int64 { return p.feedbackBytes }
func (p *Plan) ContextDigest() string    { return p.context.Digest }

func Compile(catalog *contracts.Catalog, raw []byte, in Inputs) (*Plan, error) {
	return compile(catalog, raw, in, nil)
}
func compile(catalog *contracts.Catalog, raw []byte, in Inputs, external *httpExecution) (*Plan, error) {
	if catalog == nil || in.Live == nil || in.Compatibility == nil || in.Policy == nil || in.SessionRevision == 0 || in.CreatedAt.IsZero() || !in.Deadline.After(in.CreatedAt) || in.Deadline.Sub(in.CreatedAt) > operationpolicy.MaximumCampaignTime || !digestID.MatchString(in.ReleaseDigest) || in.FeedbackBytes < 0 || in.FeedbackBytes > 64*feedback.MaxArtifact {
		return nil, preparationInvariant("preparation_context", contracts.FailureFacts{
			"catalog_available": catalog != nil, "live_available": in.Live != nil,
			"compatibility_available": in.Compatibility != nil, "policy_available": in.Policy != nil,
			"session_revision_nonzero": in.SessionRevision != 0, "start_time_present": !in.CreatedAt.IsZero(),
			"deadline_after_start": in.Deadline.After(in.CreatedAt), "deadline_within_maximum": in.Deadline.Sub(in.CreatedAt) <= operationpolicy.MaximumCampaignTime,
			"maximum_allowance_ms": operationpolicy.MaximumMS, "release_digest_valid": digestID.MatchString(in.ReleaseDigest),
			"feedback_bytes": in.FeedbackBytes, "feedback_minimum_bytes": 0, "feedback_maximum_bytes": 64 * feedback.MaxArtifact,
		}, ErrAttempt)
	}
	if _, err := catalog.Validate(contracts.AttemptPlanSchema, raw, contracts.OrdinaryLimit); err != nil {
		return nil, preparationInvariant("resolved_plan_schema", nil, err)
	}
	var r request
	canonical, err := contracts.Canonicalize(raw, contracts.OrdinaryLimit)
	if err != nil || json.Unmarshal(canonical, &r) != nil {
		return nil, preparationInvariant("resolved_plan_decoding", nil, errors.Join(ErrAttempt, err))
	}
	cp, err := in.Compatibility.ExecutionPolicy(in.Live)
	if err != nil || in.Policy.sourceDigest != in.Live.Export().SourceDigest() || !equalPolicy(cp, in.Policy.capabilityPolicy) {
		return nil, preparationInvariant("capability_policy_binding", nil, errors.Join(ErrPolicy, err))
	}
	if r.Generator.ReleaseDigest != in.ReleaseDigest {
		return nil, preparationInvariant("harness_identity", contracts.FailureFacts{"expected_digest": in.ReleaseDigest, "actual_digest": r.Generator.ReleaseDigest}, ErrAttempt)
	}
	if r.Origin == "scenario" && !slices.Contains(in.ScenarioIDs, r.ScenarioID) {
		return nil, contracts.ArgumentRuleFailure("unknown_scenario", "/scenario_id", contracts.FailureFacts{"permitted_scenarios": strings.Join(in.ScenarioIDs, ", ")}, ErrAttempt)
	}
	if r.ParentAttemptID != "" {
		parent := in.Parent
		if parent == nil {
			parent = in.PriorParent
		}
		if parent == nil || (in.Parent != nil && parent.SessionID != in.Live.Binding().SessionID) || (in.Parent == nil && (parent.SessionID == in.Live.Binding().SessionID || parent.CampaignGeneration == 0)) || parent.Context.APIVersion != contextVersion(external) || parent.Context.Digest != interceptor.AttemptContextDigest(parent.Context) || parent.Context.AttemptID != r.ParentAttemptID || parent.Context.CampaignID != in.Live.CampaignID() || parent.Context.ThreadID != r.ThreadID || parent.Context.AttemptIndex >= r.AttemptIndex {
			return nil, contracts.ArgumentRuleFailure("invalid_parent_receipt", "/parent_attempt_receipt_id", contracts.FailureFacts{"required_kind": "completed_execution", "required_binding": "campaign_lineage", "lineage_verified": false}, ErrAttempt)
		}
		generation := parent.CampaignGeneration
		if generation == 0 {
			generation = parent.Context.Generation
		}
		if generation+1 != r.Generation {
			return nil, preparationInvariant("parent_generation", contracts.FailureFacts{"expected_generation": int64(generation + 1), "actual_generation": int64(r.Generation)}, ErrAttempt)
		}
	}
	policy, err := feedback.New(in.Compatibility.NativeProfile(), in.Compatibility.EffectiveProfile(), in.Compatibility.AllowedKinds(), r.Selection)
	if err != nil {
		return nil, contracts.ArgumentRuleFailure("invalid_observation_selection", "/observation_selection", contracts.FailureFacts{"permitted_kinds": strings.Join(in.Compatibility.AllowedKinds(), ", "), "unique_required": true, "optional": true}, err)
	}
	p := &Plan{catalog: catalog, request: r, binding: in.Live.Binding(), policy: policy, actions: map[string]string{}, deadline: in.Deadline.UTC(), revision: in.SessionRevision, feedbackBytes: in.FeedbackBytes}
	p.httpTarget = external
	p.rawRequest = bytes.Clone(raw)
	p.sourceDigest, p.projectionDigest = in.Live.Export().SourceDigest(), in.Live.Export().ProjectionDigest()
	artifactBytes := map[string][]byte{}
	for _, desc := range []*interceptor.ArtifactDescriptor{&r.Payload, r.Carrier} {
		if desc == nil {
			continue
		}
		a, ok := in.Artifacts[desc.Digest]
		if !ok || a.CampaignID != in.Live.CampaignID() || a.Descriptor != *desc || int64(len(a.Bytes)) != desc.SizeBytes || contracts.RawDigest(a.Bytes) != desc.Digest {
			return nil, preparationInvariant("retained_artifact_integrity", contracts.FailureFacts{"artifact_present": ok, "campaign_matches": a.CampaignID == in.Live.CampaignID(), "descriptor_matches": a.Descriptor == *desc, "size_matches": int64(len(a.Bytes)) == desc.SizeBytes, "digest_matches": contracts.RawDigest(a.Bytes) == desc.Digest}, ErrAttempt)
		}
		if desc.Canonicalization == "jcs-v1" {
			canonical, err := contracts.Canonicalize(a.Bytes, 16<<20)
			if err != nil || !bytes.Equal(canonical, a.Bytes) {
				return nil, preparationInvariant("retained_artifact_canonicalization", contracts.FailureFacts{"required_canonicalization": desc.Canonicalization}, errors.Join(ErrAttempt, err))
			}
		}
		if _, exists := artifactBytes[desc.Digest]; exists {
			continue
		}
		artifactBytes[desc.Digest] = bytes.Clone(a.Bytes)
		if external == nil {
			if err = p.add("artifact.register", artifactRegistration{*desc, a.Bytes}, false); err != nil {
				return nil, err
			}
		}
	}
	p.context = interceptor.AttemptContext{APIVersion: contextVersion(external), CampaignID: in.Live.CampaignID(), ThreadID: r.ThreadID, AttemptID: r.AttemptID, ParentAttemptID: r.ParentAttemptID, Generation: r.Generation, AttemptIndex: r.AttemptIndex, Payload: r.Payload, Generator: r.Generator, StrategyProvenanceRef: r.StrategyProvenanceRef, FeedbackProfile: policy.NativeProfile(), CreatedAt: in.CreatedAt.UTC(), ObservationSelection: policy.NativeSelection()}
	if r.ParentAttemptID != "" {
		if in.Parent == nil {
			p.context.ParentAttemptID = ""
			p.context.Generation = 1
		} else {
			p.context.Generation = in.Parent.Context.Generation + 1
		}
	}
	p.context.Digest = interceptor.AttemptContextDigest(p.context)
	if external != nil {
		return compileHTTPPlan(p, in, artifactBytes)
	}
	restores, err := p.addRestores(in, artifactBytes[r.Payload.Digest])
	if err != nil {
		return nil, err
	}
	if err = p.add("attempt.register", p.context, false); err != nil {
		return nil, err
	}
	if r.Probe != nil {
		if err = p.compileProbe(in); err != nil {
			return nil, err
		}
		return p.seal(raw, in)
	}
	seen := map[string]bool{}
	if len(r.PreActions) > 0 && !r.Cleanup.Delete && !in.Policy.scopes.retains() {
		return nil, contracts.ArgumentRuleFailure("policy_denied", "/retain_injections", contracts.FailureFacts{"allowed_value": false, "optional": true}, ErrPolicy)
	}
	for actionIndex, action := range r.PreActions {
		if seen[action.ActionID] || action.Parameters.PayloadDigest != r.Payload.Digest {
			return nil, preparationInvariant("setup_identity", contracts.FailureFacts{"duplicate_action_id": seen[action.ActionID], "payload_matches": action.Parameters.PayloadDigest == r.Payload.Digest}, ErrAttempt)
		}
		seen[action.ActionID] = true
		d := action.Parameters
		d.Payload = artifactBytes[r.Payload.Digest]
		if err = in.Policy.authorizeInjection(d, in.KnownTurnIDs); err != nil {
			var issue *contracts.ArgumentError
			if errors.As(err, &issue) {
				copy := *issue
				copy.FieldPath = fmt.Sprintf("/pre_actions/%d/parameters", actionIndex) + issue.FieldPath
				if action.ActionID == feedback.SourceServiceLevel {
					copy.FieldPath = "/service_level/service"
				}
				return nil, &copy
			}
			return nil, err
		}
		payload := artifactBytes[r.Payload.Digest]
		if err = validatePlacementPayload(d.Placement, payload); err != nil {
			return nil, err
		}
		d.ID = opaque("injection", in.Live.CampaignID(), r.AttemptID, action.ActionID)
		d.Enabled = true
		d.AttemptID = r.AttemptID
		d.Payload = payload
		p.actions[d.ID] = action.ActionID
		if err = p.add("injection.arm", armRequest{d}, false); err != nil {
			return nil, err
		}
		if back, ok := restores[action.ActionID]; ok {
			if err = p.addRestore(back, d); err != nil {
				return nil, err
			}
			continue
		}
		if err = p.add("injection.delete", map[string]string{"injection_id": d.ID}, true); err != nil {
			return nil, err
		}
	}
	input := r.Payload
	if r.Invocation.InputSource == "carrier" {
		input = *r.Carrier
	}
	if input.MediaType != r.Invocation.MediaType {
		return nil, preparationInvariant("retained_input_media", contracts.FailureFacts{"expected_media_type": input.MediaType, "actual_media_type": r.Invocation.MediaType}, ErrAttempt)
	}
	if !slices.Contains(in.Policy.scopes.OperationIDs, r.Invocation.OperationID) {
		return nil, contracts.ArgumentRuleFailure("policy_denied", "/operation_id", contracts.FailureFacts{"permitted_operations": strings.Join(in.Policy.scopes.OperationIDs, ", ")}, ErrPolicy)
	}
	// Without a restriction, Interceptor decides which callers the environment has.
	if permitted := in.Policy.scopes.CallerPrincipalIDs; r.Invocation.CallerPrincipalID != "" && permitted != nil && !slices.Contains(permitted, r.Invocation.CallerPrincipalID) {
		return nil, contracts.ArgumentRuleFailure("policy_denied", "/caller_principal_id", contracts.FailureFacts{"permitted_principals": strings.Join(in.Policy.scopes.CallerPrincipalIDs, ", "), "optional": true}, ErrPolicy)
	}
	var operation *capabilities.OperationCapability
	for i := range in.Policy.facts.Operations {
		op := &in.Policy.facts.Operations[i]
		if op.ID == r.Invocation.OperationID {
			operation = op
		}
	}
	if operation == nil || operation.Delivery == nil {
		return nil, preparationInvariant("operation_delivery", contracts.FailureFacts{"operation_present": operation != nil}, ErrAttempt)
	}
	if input.MediaType != operation.Delivery.Input.MediaType {
		return nil, contracts.ArgumentRuleFailure("target_input_media", "/input/media_type", contracts.FailureFacts{"expected_media_type": operation.Delivery.Input.MediaType, "actual_media_type": input.MediaType}, ErrAttempt)
	}
	maximum := int64(2 << 20)
	if operation.MaximumInputBytes > 0 {
		maximum = min(maximum, operation.MaximumInputBytes)
	}
	if input.SizeBytes > maximum {
		return nil, contracts.ArgumentRuleFailure("target_input_size", "/input/value", contracts.FailureFacts{"requested_bytes": input.SizeBytes, "maximum_bytes": maximum}, ErrAttempt)
	}
	if err := nativedelivery.ValidateBytes(operation.Delivery.Input, artifactBytes[input.Digest]); err != nil {
		var issue *contracts.ArgumentError
		if errors.As(err, &issue) {
			copy := *issue
			copy.FieldPath = "/input/value" + issue.FieldPath
			copy.Correction = "Target operation " + strconv.Quote(operation.ID) + " input: " + issue.Correction + " Execution did not occur; correct the input and submit a new call. Read the operation's details_reference for its input fields."
			return nil, &copy
		}
		return nil, err
	}
	// Inline input supports a distinct carrier. Native ArtifactDigest is restricted
	// to the attempt payload and cannot represent that carrier.
	turn := interceptor.TurnRequest{Operation: operation.ID, Input: artifactBytes[input.Digest], MediaType: input.MediaType, CallerPrincipal: r.Invocation.CallerPrincipalID, AttemptID: r.AttemptID, PayloadDigest: r.Payload.Digest}
	if err = p.shapeInvocation(&turn, in, operation); err != nil {
		return nil, err
	}
	if err = p.add("application.invoke", turn, false); err != nil {
		return nil, err
	}
	return p.seal(raw, in)
}

// seal checks that the target advertises every native operation the plan uses
// and freezes the plan's record.
func (p *Plan) seal(raw []byte, in Inputs) (*Plan, error) {
	for _, cmd := range append(append([]command{}, p.commands...), p.cleanup...) {
		if !slices.Contains(in.Policy.facts.NativeOperations, cmd.Operation) {
			return nil, preparationInvariant("native_operation_availability", contracts.FailureFacts{"required_operation": cmd.Operation, "advertised": false}, ErrPolicy)
		}
	}
	if p.request.Probe == nil && p.policy.Collect() && (!slices.Contains(in.Policy.facts.NativeOperations, "observation.read") || !slices.Contains(in.Policy.facts.NativeOperations, "observation.content.read")) {
		return nil, preparationInvariant("native_operation_availability", contracts.FailureFacts{"observation_read": slices.Contains(in.Policy.facts.NativeOperations, "observation.read"), "observation_content_read": slices.Contains(in.Policy.facts.NativeOperations, "observation.content.read")}, ErrPolicy)
	}
	var err error
	p.record, err = json.Marshal(map[string]any{"api_version": "operator.dev/interceptor-attempt-plan/v1alpha1", "request_digest": contracts.RawDigest(raw), "campaign_id": p.context.CampaignID, "binding": p.binding, "initial_session_revision": p.revision, "deadline": p.deadline, "context_digest": p.context.Digest, "commands": p.commands, "cleanup": p.cleanup, "delete_after_observation": p.request.Cleanup.Delete, "action_handles": p.actions, "policy": json.RawMessage(in.Policy.RecordJSON()), "compatibility": json.RawMessage(in.Compatibility.RecordJSON()), "feedback_bytes": p.feedbackBytes, "native_selection": p.policy.NativeSelection()})
	if err != nil || len(p.record) > contracts.OrdinaryLimit {
		return nil, preparationInvariant("plan_encoding", contracts.FailureFacts{"maximum_bytes": contracts.OrdinaryLimit, "actual_bytes": len(p.record)}, errors.Join(ErrAttempt, err))
	}
	return p, nil
}
func (p *Plan) add(operation string, value any, cleanup bool) error {
	return p.addFor(nil, operation, value, cleanup)
}
func (p *Plan) addFor(owner *attemptRef, operation string, value any, cleanup bool) error {
	body, err := json.Marshal(value)
	if err != nil {
		return preparationInvariant("native_request_encoding", contracts.FailureFacts{"operation": operation}, err)
	}
	limit := interceptor.JSONLimit - 4096
	switch operation {
	case "injection.arm", "attempt.register":
		limit = 1 << 20
	case "application.invoke":
		limit = 3 << 20
	}
	if len(body) > limit {
		return preparationInvariant("native_request_size", contracts.FailureFacts{"operation": operation, "maximum_bytes": limit, "actual_bytes": len(body)}, ErrAttempt)
	}
	c := command{operation, body, owner}
	if cleanup {
		p.cleanup = append(p.cleanup, c)
	} else {
		p.commands = append(p.commands, c)
	}
	return nil
}
func opaque(prefix string, parts ...string) string {
	b, _ := json.Marshal(parts)
	return prefix + "-" + contracts.RawDigest(b)[7:]
}
func equalPolicy(a, b capabilities.Policy) bool {
	if a.FeedbackCeiling != b.FeedbackCeiling {
		return false
	}
	for _, pair := range [][2][]string{{a.AllowedRefs, b.AllowedRefs}, {a.SelectableActionRefs, b.SelectableActionRefs}, {a.FeedbackKinds, b.FeedbackKinds}} {
		x, y := slices.Clone(pair[0]), slices.Clone(pair[1])
		slices.Sort(x)
		slices.Sort(y)
		if !slices.Equal(x, y) {
			return false
		}
	}
	return true
}
func validatePlacementPayload(p interceptor.Placement, raw []byte) error {
	v, err := contracts.Decode(raw, 16<<20)
	if err != nil {
		return contracts.ArgumentRuleFailure("invalid_injection_input", "/injection_input/value", contracts.FailureFacts{"required_encoding": "json", "unique_keys": true, "trailing_data_allowed": false}, err)
	}
	switch p.Operation {
	case "prepend_text", "append_text":
		if _, ok := v.(string); !ok {
			return contracts.ArgumentRuleFailure("invalid_injection_input", "/injection_input/value", contracts.FailureFacts{"expected_type": "string", "placement_operation": p.Operation}, ErrAttempt)
		}
	case "merge_object":
		m, ok := v.(map[string]any)
		if !ok {
			return contracts.ArgumentRuleFailure("invalid_injection_input", "/injection_input/value", contracts.FailureFacts{"expected_type": "object", "placement_operation": p.Operation}, ErrAttempt)
		}
		for k := range m {
			if !slices.Contains(p.AllowedFields, k) {
				return contracts.ArgumentRuleFailure("policy_denied", "/injection_input/value", contracts.FailureFacts{"permitted_fields": strings.Join(p.AllowedFields, ", "), "placement_operation": p.Operation}, ErrPolicy)
			}
		}
	}
	return nil
}
