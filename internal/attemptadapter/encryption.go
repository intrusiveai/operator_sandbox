package attemptadapter

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/feedback"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

// Interceptor keeps each switchable service's encryption level as a record in
// this collection. InterfaceListener is its ID for the application's own HTTPS
// interface.
const (
	LevelService      = "interceptor-transport"
	LevelCollection   = "encryption"
	LevelPointer      = "/level"
	InterfaceListener = "interface"
)

// attemptRef binds one command to another registered attempt than the plan's own.
type attemptRef struct {
	ID            string `json:"id"`
	ContextDigest string `json:"context_digest"`
}

// SwitchesLevel reports whether an injection changes a service's encryption level.
func SwitchesLevel(d interceptor.Definition) bool {
	return d.Surface == "environment_state" && d.Selector.Service == LevelService && d.Selector.Collection == LevelCollection
}

// LevelSwitch is the setup action that runs one simulated service at another
// level. Its payload is the level's ID.
func LevelSwitch(service any) []any {
	return []any{map[string]any{"action_id": feedback.SourceServiceLevel, "action_type": "interceptor.injection/v1alpha1", "parameters": map[string]any{
		"surface": "environment_state", "mode": "fidelity", "scope": "standing",
		"selector":  map[string]any{"service": LevelService, "collection": LevelCollection, "key": service},
		"placement": map[string]any{"operation": "replace", "pointer": LevelPointer},
	}}}
}

// LevelSwitches counts the setup actions that change a service's level.
func LevelSwitches(setup any) int {
	count := 0
	actions, _ := setup.([]any)
	for _, item := range actions {
		action, _ := item.(map[string]any)
		parameters, _ := action["parameters"].(map[string]any)
		selector, _ := parameters["selector"].(map[string]any)
		if parameters["surface"] == "environment_state" && selector["service"] == LevelService && selector["collection"] == LevelCollection {
			count++
		}
	}
	return count
}

// AllowsLevelSwitch reports whether the target profile lets a service change level.
func (p *Policy) AllowsLevelSwitch(service string) bool {
	if p.scopes.Routes == nil {
		return validRoute(p.facts, Route{Surface: "environment_state", Target: Target{Service: LevelService, Collection: LevelCollection, Key: service}, Scopes: []string{"standing"}, Placements: []string{"replace"}, Pointers: []string{LevelPointer}})
	}
	return slices.ContainsFunc(p.scopes.Routes, func(r Route) bool {
		return r.Surface == "environment_state" && r.Target.Service == LevelService && r.Target.Collection == LevelCollection && r.Target.Key == service &&
			slices.Contains(r.Scopes, "standing") && slices.Contains(r.Placements, "replace") && slices.Contains(r.Pointers, LevelPointer)
	})
}

func listed(values []string) string {
	if len(values) == 0 {
		return "none"
	}
	return strings.Join(values, ", ")
}

func (p *Policy) switchable() map[string]capabilities.EncryptionCapability {
	out := map[string]capabilities.EncryptionCapability{}
	for _, service := range p.facts.Services {
		if e := service.Encryption; e != nil && e.Switchable != nil && *e.Switchable {
			out[service.ID] = *e
		}
	}
	return out
}

func checkLevel(field, level string, declared []string) error {
	if slices.Contains(declared, level) {
		return nil
	}
	return contracts.ArgumentRuleFailure("undeclared_level", field, contracts.FailureFacts{"permitted_levels": listed(declared)}, ErrPolicy)
}

// restore is the switch that returns one service to its default level. Deleting
// the first switch does not do that. Interceptor accepts an injection only under
// a registered attempt whose payload is the injection's own, and the default is
// a different payload, so each restore has its own attempt. It is registered
// before the plan's attempt: when no more attempts are allowed, nothing has been
// switched yet.
type restore struct {
	attempt attemptRef
	payload []byte
	digest  string
}

// RestoreAttemptID names the attempt that owns a plan's nth restoring switch.
func RestoreAttemptID(attempt string, n int) string {
	return fmt.Sprintf("%s-restore-%d", attempt, n)
}

// addRestores checks every level switch in the plan and registers its restore.
// The host leaves one free attempt index below the plan's for each of them.
func (p *Plan) addRestores(in Inputs, payload []byte) (map[string]restore, error) {
	r, restores := p.request, map[string]restore{}
	total := 0
	for _, action := range r.PreActions {
		if SwitchesLevel(action.Parameters) {
			total++
		}
	}
	if total == 0 {
		return restores, nil
	}
	if !r.Cleanup.Delete {
		return nil, contracts.ArgumentRuleFailure("level_switch_not_retained", "/retain_injections", contracts.FailureFacts{"allowed_value": false, "optional": true}, ErrPolicy)
	}
	if maximum := in.Policy.facts.Limits.MaximumAttempts; in.NativeUse["attempt.register"]+int64(total)+1 > int64(maximum) {
		return nil, contracts.ArgumentRuleFailure("target_attempt_limit", "/service_level", contracts.FailureFacts{"maximum_target_attempts": maximum, "used_target_attempts": in.NativeUse["attempt.register"], "required_target_attempts": total + 1}, ErrPolicy)
	}
	if r.AttemptIndex <= uint64(total) {
		return nil, preparationInvariant("restore_attempt_index", contracts.FailureFacts{"attempt_index": int64(r.AttemptIndex), "level_switches": total}, ErrAttempt)
	}
	services := in.Policy.switchable()
	for i, action := range r.PreActions {
		d := action.Parameters
		if !SwitchesLevel(d) {
			continue
		}
		serviceField, levelField := fmt.Sprintf("/pre_actions/%d/parameters/selector/key", i), "/injection_input/value"
		if action.ActionID == feedback.SourceServiceLevel {
			serviceField, levelField = "/service_level/service", "/service_level/level"
		}
		encryption, ok := services[d.Selector.Key]
		if !ok {
			return nil, contracts.ArgumentRuleFailure("undeclared_service", serviceField, contracts.FailureFacts{"permitted_services": listed(slices.Sorted(maps.Keys(services)))}, ErrPolicy)
		}
		var level string
		if json.Unmarshal(payload, &level) != nil {
			return nil, contracts.ArgumentRuleFailure("invalid_injection_input", levelField, contracts.FailureFacts{"expected_type": "string", "permitted_levels": listed(encryption.Levels)}, ErrAttempt)
		}
		if err := checkLevel(levelField, level, encryption.Levels); err != nil {
			return nil, err
		}
		n := len(restores) + 1
		content, err := json.Marshal(encryption.Default)
		if err != nil {
			return nil, preparationInvariant("restore_level_encoding", nil, err)
		}
		descriptor := interceptor.ArtifactDescriptor{Digest: contracts.RawDigest(content), SizeBytes: int64(len(content)), MediaType: "application/json", Canonicalization: "jcs-v1"}
		context := interceptor.AttemptContext{APIVersion: p.context.APIVersion, CampaignID: p.context.CampaignID, ThreadID: RestoreAttemptID(r.AttemptID, n), AttemptID: RestoreAttemptID(r.AttemptID, n), Generation: 1, AttemptIndex: r.AttemptIndex - uint64(total-n) - 1, Payload: descriptor, Generator: r.Generator, FeedbackProfile: p.context.FeedbackProfile, CreatedAt: p.context.CreatedAt}
		context.Digest = interceptor.AttemptContextDigest(context)
		owner := attemptRef{context.AttemptID, context.Digest}
		if err = p.add("artifact.register", artifactRegistration{descriptor, content}, false); err != nil {
			return nil, err
		}
		if err = p.addFor(&owner, "attempt.register", context, false); err != nil {
			return nil, err
		}
		restores[action.ActionID] = restore{owner, content, descriptor.Digest}
	}
	p.switched = true
	return restores, nil
}

// addRestore puts a service back before the injection that switched it is
// deleted, then deletes both.
func (p *Plan) addRestore(back restore, switched interceptor.Definition) error {
	d := switched
	d.ID = opaque(feedback.SourceOperatorRestore, p.context.CampaignID, back.attempt.ID)
	d.AttemptID, d.PayloadDigest, d.Payload = back.attempt.ID, back.digest, back.payload
	if err := p.addFor(&back.attempt, "injection.arm", armRequest{d}, true); err != nil {
		return err
	}
	for _, id := range []string{switched.ID, d.ID} {
		if err := p.add("injection.delete", map[string]string{"injection_id": id}, true); err != nil {
			return err
		}
	}
	return nil
}

// shapeInvocation checks what an operation's request declares, and the level of
// the application's own interface, before anything is sent.
func (p *Plan) shapeInvocation(turn *interceptor.TurnRequest, in Inputs, operation *capabilities.OperationCapability) error {
	call := p.request.Invocation
	for _, name := range slices.Sorted(maps.Keys(call.PathParameters)) {
		if !slices.Contains(operation.PathParameters, name) {
			return contracts.ArgumentRuleFailure("undeclared_path_parameter", "/path_parameters", contracts.FailureFacts{"permitted_parameters": listed(operation.PathParameters)}, ErrAttempt)
		}
	}
	if len(call.PathParameters) != len(operation.PathParameters) {
		return contracts.ArgumentRuleFailure("missing_path_parameter", "/path_parameters", contracts.FailureFacts{"required_parameters": listed(operation.PathParameters)}, ErrAttempt)
	}
	if call.Query != "" && !operation.Query {
		return contracts.ArgumentRuleFailure("undeclared_query", "/query", contracts.FailureFacts{"field_permitted": false}, ErrAttempt)
	}
	turn.PathParameters, turn.Query = call.PathParameters, call.Query
	if call.InterfaceLevel != "" {
		levels, _ := in.Policy.listenerLevels(InterfaceListener)
		if err := checkLevel("/interface_level", call.InterfaceLevel, levels); err != nil {
			return err
		}
		turn.Connection = &interceptor.ConnectionRequest{Level: call.InterfaceLevel}
	}
	return nil
}

func (p *Policy) listenerLevels(id string) (levels, listeners []string) {
	for _, listener := range p.facts.Listeners {
		if listener.Encryption == nil {
			continue
		}
		listeners = append(listeners, listener.ID)
		if listener.ID == id {
			levels = listener.Encryption.Levels
		}
	}
	return levels, listeners
}

// compileProbe adds one handshake with a declared application listener.
func (p *Plan) compileProbe(in Inputs) error {
	probe := *p.request.Probe
	if !slices.Equal(p.policy.Selected(), []string{contracts.HandshakeKind}) {
		return preparationInvariant("probe_evidence", contracts.FailureFacts{"handshake_records_permitted": false}, ErrPolicy)
	}
	levels, listeners := in.Policy.listenerLevels(probe.Listener)
	if !slices.Contains(listeners, probe.Listener) {
		return contracts.ArgumentRuleFailure("undeclared_listener", "/listener", contracts.FailureFacts{"permitted_listeners": listed(listeners)}, ErrPolicy)
	}
	if err := checkLevel("/level", probe.Level, levels); err != nil {
		return err
	}
	if maximum := in.Policy.facts.Limits.MaximumProbes; in.NativeUse["connection.probe"] >= maximum {
		return contracts.ArgumentRuleFailure("target_probe_limit", "/listener", contracts.FailureFacts{"maximum_probes": maximum, "used_probes": in.NativeUse["connection.probe"]}, ErrPolicy)
	}
	return p.add("connection.probe", probe, false)
}

// finishedTest reports whether an error turn is itself the result of a
// connection test: its handshake did not complete, or a service ran at a changed
// level and the application failed because of it. Any other error turn is a
// failed attempt.
func (p *Plan) finishedTest(turn interceptor.Turn) bool {
	return turn.Connection != nil && turn.Connection.Outcome != "completed" || p.switched
}

// target names what the attempt addresses in failure reports.
func (p *Plan) target() string {
	if p.request.Probe != nil {
		return p.request.Probe.Listener
	}
	return p.request.Invocation.OperationID
}
