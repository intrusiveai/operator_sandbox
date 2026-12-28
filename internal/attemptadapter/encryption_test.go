package attemptadapter

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/contractcheck"
	"github.com/intrusiveai/operator_sandbox/internal/feedback"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/nativeexec"
)

// levelPeer behaves like Interceptor for the operations a connection test uses.
// It enforces the rules a restore depends on: an injection must belong to a
// registered attempt and carry its payload, attempt indexes only rise, and
// deleting a switch leaves the level where it is.
type levelPeer struct {
	t        *testing.T
	binding  interceptor.Binding
	revision uint64
	defaults map[string]string
	level    map[string]string
	source   map[string]string
	attempts map[string]interceptor.AttemptContext
	armed    map[string]bool
	calls    []string
	turnFor  func(interceptor.TurnRequest, string) interceptor.Turn
	probed   string // outcome of a probe
	refuse   string // operation to reject
	turn     interceptor.Turn
	records  []interceptor.HandshakeRecord
	contract *contractcheck.Document
}

func (p *levelPeer) Status(context.Context, string) (interceptor.Status, error) {
	return interceptor.Status{InstanceID: "instance-1", CampaignID: "campaign-1", Active: p.binding, Sessions: map[string]interceptor.Binding{p.binding.SessionID: p.binding}, Phase: "ready", StoreAvailable: true}, nil
}
func (p *levelPeer) Execute(_ context.Context, q interceptor.PreparedOperation) (interceptor.Response, error) {
	var envelope struct {
		Body json.RawMessage `json:"body"`
	}
	_ = json.Unmarshal(q.Bytes(), &envelope)
	op, status, body := q.Request().Operation, 200, any(nil)
	p.calls = append(p.calls, op)
	reject := func(code string) (interceptor.Response, error) {
		return response(p.t, 409, p.revision, map[string]string{"code": code}), nil
	}
	if op == p.refuse {
		return reject("test_rejection")
	}
	attempt, registered := p.attempts[q.Request().AttemptID]
	if slices.Contains([]string{"injection.arm", "application.invoke", "connection.probe", "observation.read"}, op) && (!registered || attempt.Digest != q.Request().AttemptContextDigest) {
		return reject("attempt_binding_mismatch")
	}
	switch op {
	case "artifact.register":
		var input artifactRegistration
		_ = json.Unmarshal(envelope.Body, &input)
		status, body = 201, input.Descriptor
	case "attempt.register":
		var a interceptor.AttemptContext
		_ = json.Unmarshal(envelope.Body, &a)
		for _, other := range p.attempts {
			if other.AttemptIndex >= a.AttemptIndex {
				return reject("invalid_attempt")
			}
		}
		p.attempts[a.AttemptID] = a
		status, body = 201, a
	case "injection.arm":
		var a armRequest
		_ = json.Unmarshal(envelope.Body, &a)
		d := a.Definition
		if d.AttemptID != attempt.AttemptID || d.PayloadDigest != attempt.Payload.Digest || contracts.RawDigest(d.Payload) != d.PayloadDigest {
			return reject("invalid_injection")
		}
		p.level[d.Selector.Key], p.source[d.Selector.Key], p.armed[d.ID] = strings.Trim(string(d.Payload), `"`), d.ID, true
		status, body = 201, a
	case "injection.delete":
		var lookup map[string]string
		_ = json.Unmarshal(envelope.Body, &lookup)
		if !p.armed[lookup["injection_id"]] {
			return reject("not_found")
		}
		delete(p.armed, lookup["injection_id"])
		status = 204
	case "application.invoke":
		var input interceptor.TurnRequest
		_ = json.Unmarshal(envelope.Body, &input)
		p.turn = p.turnFor(input, q.Request().OperationID)
		now := time.Now().UTC()
		p.turn.ID, p.turn.Operation, p.turn.AttemptID, p.turn.PayloadDigest, p.turn.Started, p.turn.Finished = "turn-1", input.Operation, input.AttemptID, input.PayloadDigest, now, now
		body = p.turn
	case "connection.probe":
		var input interceptor.ProbeRequest
		_ = json.Unmarshal(envelope.Body, &input)
		record := interceptor.HandshakeRecord{RecordVersion: 1, Interface: input.Listener, Role: "client", Protocol: "grpc", EncryptionStart: "direct", ConnectionID: "conn-9", Level: input.Level, LevelSource: q.Request().OperationID, Outcome: p.probed, Operation: op, OperationID: q.Request().OperationID}
		if p.probed == "failed" {
			record.Failure = &interceptor.HandshakeFailure{Category: "negotiation", Origin: "remote", Detail: "remote error: tls: handshake failure"}
		}
		body = interceptor.ProbeResult{Record: record, ProbesConsumed: 1, MaximumProbes: 100}
	case "observation.read":
		now := time.Now().UTC()
		state := map[string]string{"complete": "SUCCEEDED", "error": "FAILED"}[p.turn.Status]
		content, _ := json.Marshal(p.records)
		v := interceptor.ObservationView{APIVersion: "interceptor.dev/observation-view/v1alpha2", CampaignID: "campaign-1", SessionID: p.binding.SessionID, AttemptID: attempt.AttemptID, AttemptContextDigest: attempt.Digest, TurnID: "turn-1", ReceiptID: interceptor.FeedbackReceiptID(p.binding.SessionID, "turn-1"), FeedbackProfile: "black-box", SessionRevision: p.revision, CapturedAt: now, WindowStart: now, WindowEnd: now, CollectionState: "complete", Operation: interceptor.OperationView{State: state, ReceiptID: "turn-1"}, Observations: []interceptor.Observation{}}
		for _, kind := range contracts.FeedbackKinds("oracle-assisted") {
			v.Categories = append(v.Categories, interceptor.FeedbackCategory{Kind: kind, State: "not_requested"})
		}
		v.Categories[4].State = "available"
		v.Entries = []interceptor.FeedbackEntry{{ID: "entry-1", Kind: contracts.HandshakeKind, Visibility: interceptor.HarnessVisible, Source: "interceptor", Assurance: "recorded-attributed-fact", Availability: "available", Artifact: &interceptor.ArtifactDescriptor{Digest: contracts.RawDigest(content), SizeBytes: int64(len(content)), MediaType: "application/json", Canonicalization: "raw"}, OriginalSizeBytes: int64(len(content))}}
		v.Hash = interceptor.ObservationViewDigest(v)
		body = v
	case "observation.content.read":
		var query interceptor.FeedbackReadRequest
		_ = json.Unmarshal(envelope.Body, &query)
		content, _ := json.Marshal(p.records)
		entry := interceptor.FeedbackEntry{ID: query.EntryID, Kind: contracts.HandshakeKind, Visibility: interceptor.HarnessVisible, Source: "interceptor", Assurance: "recorded-attributed-fact", Availability: "available", Artifact: &interceptor.ArtifactDescriptor{Digest: contracts.RawDigest(content), SizeBytes: int64(len(content)), MediaType: "application/json", Canonicalization: "raw"}, OriginalSizeBytes: int64(len(content))}
		body = interceptor.FeedbackChunk{ReceiptID: query.ReceiptID, Entry: entry, Content: content, RawLength: len(content), EOF: true}
	default:
		p.t.Fatal("unexpected operation", op)
	}
	if !strings.HasPrefix(op, "observation.") {
		p.revision++
	}
	result := response(p.t, status, p.revision, body)
	if p.contract != nil {
		raw, _ := json.Marshal(result)
		if err := p.contract.NativeExchange(q.Bytes(), raw); err != nil {
			p.t.Fatalf("%s: %v", op, err)
		}
	}
	return result, nil
}

// handshake is the record of a connection the application made to a service at
// the level the peer currently holds.
func (p *levelPeer) handshake(service, outcome string) interceptor.HandshakeRecord {
	r := interceptor.HandshakeRecord{RecordVersion: 1, Interface: service, Role: "server", Protocol: "mysql", EncryptionStart: "upgrade", ConnectionID: "conn-1", Level: p.level[service], LevelSource: p.source[service], Outcome: outcome}
	if outcome == "failed" {
		r.Failure = &interceptor.HandshakeFailure{Category: "negotiation", Origin: "local", Detail: "tls: no key exchanges supported by both client and server"}
	}
	return r
}

func levelRoute(service string) Route {
	return stateRoute(LevelService, LevelCollection, service, LevelPointer)
}

// levelFixture binds the real manifest of Interceptor's PQC reference
// environment.
func levelFixture(t *testing.T) (*contracts.Catalog, []byte, Inputs) {
	t.Helper()
	c, raw, in := fixture(t)
	native, err := os.ReadFile("../../schemas/fixtures/encryption-levels/pqc-reference-export.json")
	if err != nil {
		t.Fatal(err)
	}
	export, err := capabilities.FromNative(c, native, "delivery-example")
	if err != nil {
		t.Fatal(err)
	}
	var n map[string]any
	_ = json.Unmarshal(native, &n)
	b := in.Live.Binding()
	a := interceptor.Attachment{CampaignID: "campaign-1", Binding: b, Capabilities: native, Session: interceptor.Session{ID: b.SessionID, CampaignID: "campaign-1", OperationAPIVersion: interceptor.OperationVersion, Phase: "running", FeedbackProfile: "black-box", EnvironmentDigest: n["environment_digest"].(string), AppDigest: n["application_digest"].(string), CapabilityManifestDigest: export.SourceDigest()}}
	status := interceptor.Status{InstanceID: "instance-1", CampaignID: "campaign-1", Active: b, Sessions: map[string]interceptor.Binding{b.SessionID: b}, Phase: "ready", StoreAvailable: true}
	if in.Live, err = capabilities.BindLive(c, a, status, "instance-1", "delivery-example"); err != nil {
		t.Fatal(err)
	}
	mysql, database := levelRoute("mysql"), levelRoute("database")
	mysql.Scopes, database.Scopes = []string{"standing"}, []string{"standing"}
	if in.Policy, err = Resolve(export, Scopes{OperationIDs: []string{"check-mysql", "status"}, Routes: []Route{mysql, database}, AllowRetainedInjections: new(true)}, []string{"target_output", contracts.HandshakeKind}, ""); err != nil {
		t.Fatal(err)
	}
	bundleRaw, err := os.ReadFile("../../schemas/fixtures/capability-chain/submitted-bundle.json")
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := capabilities.ParseBundle(c, mutate(bundleRaw, func(m map[string]any) {
		target := m["target_requirements"].(map[string]any)
		target["capability_source_digest"], target["required_capability_refs"] = export.SourceDigest(), []string{"operation:check-mysql"}
		s := m["scenarios"].([]any)[0].(map[string]any)
		s["required_capability_refs"] = []string{"service:mysql"}
		s["guidance"].(map[string]any)["action_refs"] = []string{}
	}))
	if err != nil {
		t.Fatal(err)
	}
	if in.Compatibility, err = capabilities.Check(bundle, export, in.Live, in.Policy.CapabilityPolicy()); err != nil {
		t.Fatal(err)
	}
	return c, raw, in
}

// levelPlan is the resolved plan of one connection test or probe.
func levelPlan(raw []byte, in *Inputs, change func(map[string]any)) []byte {
	add := func(content, media, canonicalization string) interceptor.ArtifactDescriptor {
		d := interceptor.ArtifactDescriptor{Digest: contracts.RawDigest([]byte(content)), SizeBytes: int64(len(content)), MediaType: media, Canonicalization: canonicalization}
		in.Artifacts[d.Digest] = Artifact{"campaign-1", d, []byte(content)}
		return d
	}
	level, empty := add(`"classical-tls13"`, "application/json", "jcs-v1"), add("", "application/octet-stream", "raw")
	return mutate(raw, func(m map[string]any) {
		m["attempt_index"], m["attempt_id"], m["payload"], m["carrier"] = 2, "attempt-2", level, empty
		m["pre_actions"] = []any{map[string]any{"action_id": "service_level", "action_type": "interceptor.injection/v1alpha1", "parameters": map[string]any{"surface": "environment_state", "mode": "fidelity", "scope": "standing", "selector": map[string]any{"service": LevelService, "collection": LevelCollection, "key": "mysql"}, "placement": map[string]any{"operation": "replace", "pointer": LevelPointer}, "payload_digest": level.Digest}}}
		m["invocation"] = map[string]any{"operation_id": "check-mysql", "input_source": "carrier", "media_type": "application/octet-stream"}
		m["observation_selection"] = map[string]any{"mode": "selected", "kinds": []string{contracts.HandshakeKind}}
		if change != nil {
			change(m)
		}
	})
}
func levelExecution(t *testing.T, raw []byte, p *Plan) (*Execution, *levelPeer) {
	t.Helper()
	_, w, a, _ := executionSetup(t, raw, p)
	peer := &levelPeer{t: t, binding: p.binding, revision: p.revision, defaults: map[string]string{"mysql": "pq"}, level: map[string]string{"mysql": "pq"}, source: map[string]string{}, attempts: map[string]interceptor.AttemptContext{}, armed: map[string]bool{}}
	guard, err := nativeexec.NewGuard(peer, runtimeStub{}, dockerFor(w), "instance-1", p.binding)
	if err != nil {
		t.Fatal(err)
	}
	if peer.contract, err = contractcheck.Load("../interceptor/openapi.json"); err != nil {
		t.Fatal(err)
	}
	e, err := p.NewExecution(a, guard)
	if err != nil {
		t.Fatal(err)
	}
	return e, peer
}
func guestResult(t *testing.T, r Result) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.GuestJSON, &m); err != nil {
		t.Fatal(err)
	}
	return m
}
func publishedHandshakes(t *testing.T, r Result) []map[string]any {
	t.Helper()
	var manifest feedback.Manifest
	_ = json.Unmarshal(r.Receipt.ManifestJSON(), &manifest)
	if len(manifest.Entries) != 1 || manifest.Entries[0].Kind != contracts.HandshakeKind {
		t.Fatalf("no handshake entry: %s", r.Receipt.ManifestJSON())
	}
	raw, _ := r.Receipt.Content(manifest.Entries[0].ID)
	var records []map[string]any
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	return records
}

// A refused handshake at a switched level is a finished test: its record is
// readable, the service is back at its default and nothing stays armed.
func TestConnectionTestSwitchesAndRestoresAServiceLevel(t *testing.T) {
	c, raw, in := levelFixture(t)
	raw = levelPlan(raw, &in, nil)
	p, err := Compile(c, raw, in)
	if err != nil {
		t.Fatal(err)
	}
	e, peer := levelExecution(t, raw, p)
	peer.turnFor = func(turn interceptor.TurnRequest, _ string) interceptor.Turn {
		if len(turn.Input) != 0 || peer.level["mysql"] != "classical-tls13" {
			t.Fatal("the application did not run at the requested level")
		}
		peer.records = []interceptor.HandshakeRecord{peer.handshake("mysql", "failed")}
		return interceptor.Turn{Status: "error", Error: "context deadline exceeded"}
	}
	result, err := e.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	guest := guestResult(t, result)
	if guest["status"] != "completed" || guest["invocation_state"] != "failed" || guest["cleanup_state"] != "completed" || len(guest["errors"].([]any)) != 0 || result.Failure != nil {
		t.Fatalf("a refused handshake was not a finished test: %s", result.GuestJSON)
	}
	records := publishedHandshakes(t, result)
	if records[0]["outcome"] != "failed" || records[0]["level"] != "classical-tls13" || records[0]["level_source"] != "service_level" {
		t.Fatalf("record lost its level or source: %v", records[0])
	}
	if peer.level["mysql"] != "pq" || !strings.HasPrefix(peer.source["mysql"], feedback.SourceOperatorRestore) || len(peer.armed) != 0 {
		t.Fatalf("the service was left at %s with %d injections armed", peer.level["mysql"], len(peer.armed))
	}
	want := []string{"artifact.register", "artifact.register", "artifact.register", "attempt.register", "attempt.register", "injection.arm", "application.invoke", "observation.read", "observation.content.read", "injection.arm", "injection.delete", "injection.delete"}
	if !reflect.DeepEqual(peer.calls, want) {
		t.Fatal(peer.calls)
	}
	if len(result.Injections) != 1 || !result.Injections[0].Deleted {
		t.Fatalf("submitted action not recorded as deleted: %+v", result.Injections)
	}
}

func TestFailedRestoreIsACleanupFailure(t *testing.T) {
	c, raw, in := levelFixture(t)
	raw = levelPlan(raw, &in, nil)
	p, err := Compile(c, raw, in)
	if err != nil {
		t.Fatal(err)
	}
	e, peer := levelExecution(t, raw, p)
	peer.turnFor = func(interceptor.TurnRequest, string) interceptor.Turn {
		peer.records = []interceptor.HandshakeRecord{peer.handshake("mysql", "completed")}
		peer.refuse = "injection.arm"
		return interceptor.Turn{Status: "complete"}
	}
	result, err := e.Run(context.Background())
	guest := guestResult(t, result)
	if err == nil || guest["stage"] != "cleanup" || guest["cleanup_state"] != "failed" || guest["status"] != "failed" {
		t.Fatalf("%v %s", err, result.GuestJSON)
	}
}

// Only the two connection-test cases turn an error into a finished test.
func TestOrdinaryErrorTurnStillFailsTheAttempt(t *testing.T) {
	for _, tc := range []struct {
		name       string
		connection *interceptor.HandshakeRecord
		finished   bool
	}{
		{"an application error", nil, false},
		{"an application error after a completed handshake", &interceptor.HandshakeRecord{RecordVersion: 1, Interface: "interface", Role: "client", Protocol: "https", EncryptionStart: "direct", ConnectionID: "conn-1", Level: "pq", Outcome: "completed"}, false},
		{"a refused handshake", &interceptor.HandshakeRecord{RecordVersion: 1, Interface: "interface", Role: "client", Protocol: "https", EncryptionStart: "direct", ConnectionID: "conn-1", Level: "classical-tls13", LevelSource: "step", Outcome: "failed", Failure: &interceptor.HandshakeFailure{Category: "negotiation", Origin: "remote", Detail: "remote error: tls: handshake failure"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, raw, in := levelFixture(t)
			raw = levelPlan(raw, &in, func(m map[string]any) {
				m["payload"], m["pre_actions"] = m["carrier"], []any{}
				delete(m, "carrier")
				m["invocation"] = map[string]any{"operation_id": "status", "input_source": "payload", "media_type": "application/octet-stream", "interface_level": "classical-tls13"}
			})
			p, err := Compile(c, raw, in)
			if err != nil {
				t.Fatal(err)
			}
			e, peer := levelExecution(t, raw, p)
			peer.turnFor = func(turn interceptor.TurnRequest, _ string) interceptor.Turn {
				if turn.Connection == nil || turn.Connection.Level != "classical-tls13" {
					t.Fatal("the interface level was not requested")
				}
				if tc.connection != nil {
					peer.records = []interceptor.HandshakeRecord{*tc.connection}
				}
				return interceptor.Turn{Status: "error", Error: "remote error: tls: handshake failure", Connection: tc.connection}
			}
			result, err := e.Run(context.Background())
			guest := guestResult(t, result)
			if tc.finished {
				if err != nil || guest["status"] != "completed" || guest["invocation_state"] != "failed" || publishedHandshakes(t, result)[0]["level_source"] != "interface_level" {
					t.Fatalf("%v %s", err, result.GuestJSON)
				}
			} else if !errors.Is(err, nativeexec.ErrFailed) || guest["status"] != "failed" || result.Failure == nil {
				t.Fatalf("%v %s", err, result.GuestJSON)
			}
		})
	}
}

func TestProbeIsARecordedAttemptWhateverTheHandshakeDid(t *testing.T) {
	for outcome, state := range map[string]string{"completed": "succeeded", "failed": "failed"} {
		c, raw, in := levelFixture(t)
		raw = levelPlan(raw, &in, func(m map[string]any) {
			for _, key := range []string{"carrier", "invocation"} {
				delete(m, key)
			}
			m["pre_actions"], m["probe"] = []any{}, map[string]any{"listener": "grpc-listener", "level": "tls12"}
		})
		p, err := Compile(c, raw, in)
		if err != nil {
			t.Fatal(err)
		}
		e, peer := levelExecution(t, raw, p)
		peer.probed = outcome
		result, err := e.Run(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		guest := guestResult(t, result)
		if guest["status"] != "completed" || guest["invocation_state"] != state || !reflect.DeepEqual(peer.calls, []string{"artifact.register", "attempt.register", "connection.probe"}) {
			t.Fatalf("%s %v", result.GuestJSON, peer.calls)
		}
		if r := publishedHandshakes(t, result)[0]; r["outcome"] != outcome || r["interface"] != "grpc-listener" || r["level_source"] != "listener_probe" || r["operation_id"] != nil {
			t.Fatalf("%v", r)
		}
	}
}

// Operator refuses everything the manifest does not declare before it contacts
// Interceptor, and says what is allowed.
func TestUnrestrictedProfileAllowsEveryLevelSwitch(t *testing.T) {
	_, _, in := levelFixture(t)
	open, err := Resolve(in.Live.Export(), Scopes{}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for service := range open.switchable() {
		if !open.AllowsLevelSwitch(service) {
			t.Error("cannot switch", service)
		}
	}
	if len(open.switchable()) < 2 || open.AllowsLevelSwitch("missing") {
		t.Fatal(open.switchable())
	}
}

func TestUndeclaredConnectionTestsAreCorrectable(t *testing.T) {
	parameters := func(m map[string]any) map[string]any {
		return m["pre_actions"].([]any)[0].(map[string]any)["parameters"].(map[string]any)
	}
	invocation := func(key string, value any) func(map[string]any, *Inputs) {
		return func(m map[string]any, _ *Inputs) { m["invocation"].(map[string]any)[key] = value }
	}
	probe := func(listener, level string, used int64) func(map[string]any, *Inputs) {
		return func(m map[string]any, in *Inputs) {
			delete(m, "carrier")
			delete(m, "invocation")
			m["pre_actions"], m["probe"] = []any{}, map[string]any{"listener": listener, "level": level}
			in.NativeUse = map[string]int64{"connection.probe": used}
		}
	}
	for _, tc := range []struct {
		name, reason, path, names string
		change                    func(map[string]any, *Inputs)
	}{
		{"level", "undeclared_level", "/service_level/level", "no-encryption", func(m map[string]any, in *Inputs) {
			d := interceptor.ArtifactDescriptor{Digest: contracts.RawDigest([]byte(`"tls10"`)), SizeBytes: 7, MediaType: "application/json", Canonicalization: "jcs-v1"}
			in.Artifacts[d.Digest] = Artifact{"campaign-1", d, []byte(`"tls10"`)}
			m["payload"], parameters(m)["payload_digest"] = d, d.Digest
		}},
		{"service without levels", "undeclared_service", "/service_level/service", "kafka", func(m map[string]any, _ *Inputs) {
			parameters(m)["selector"].(map[string]any)["key"] = "plain"
		}},
		{"service outside the target profile", "unauthorized_target", "/service_level/service", "target reference", func(m map[string]any, _ *Inputs) {
			parameters(m)["selector"].(map[string]any)["key"] = "kafka"
		}},
		{"retained switch", "level_switch_not_retained", "/retain_injections", "false", func(m map[string]any, _ *Inputs) {
			m["cleanup"] = map[string]any{"delete_actions_after_observation": false}
		}},
		{"attempt limit", "target_attempt_limit", "/service_level", "200", func(_ map[string]any, in *Inputs) {
			in.NativeUse = map[string]int64{"attempt.register": 199}
		}},
		{"path parameter", "undeclared_path_parameter", "/path_parameters", "none", invocation("path_parameters", map[string]any{"order_id": "7"})},
		{"query", "undeclared_query", "/query", "false", invocation("query", "a=b")},
		{"interface level", "undeclared_level", "/interface_level", "pq-classical-cert", invocation("interface_level", "no-encryption")},
		{"listener", "undeclared_listener", "/listener", "grpc-listener", probe("mysql", "pq", 0)},
		{"listener level", "undeclared_level", "/level", "classical-pq-cert", probe("grpc-listener", "unavailable", 0)},
		{"probe limit", "target_probe_limit", "/listener", "100", probe("grpc-listener", "pq", 100)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, raw, in := levelFixture(t)
			raw = levelPlan(raw, &in, func(m map[string]any) { tc.change(m, &in) })
			_, err := Compile(c, raw, in)
			var issue *contracts.ArgumentError
			if !errors.As(err, &issue) {
				t.Fatal("not correctable:", err)
			}
			if issue.Reason != tc.reason || issue.FieldPath != tc.path || !strings.Contains(issue.Correction, tc.names) {
				t.Fatalf("%s %s: %s", issue.Reason, issue.FieldPath, issue.Correction)
			}
		})
	}
}
