//go:build linux || darwin

package preparation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/campaignservice"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/nativerecovery"
	"github.com/intrusiveai/operator_sandbox/internal/pqc"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
	"github.com/intrusiveai/operator_sandbox/internal/targetprofile"
)

const (
	pqcRequirements = `{"api_version":"operator.dev/pqc-requirements/v1alpha1","accepted_certificate_algorithms":[%s],"requirement":"enforced","interfaces":{%s}}`
	levelRoute      = `{"surface":"environment_state","target":{"service":"interceptor-transport","collection":"encryption","key":"database"},"scopes":["standing"],"placements":["replace"],"pointers":["/level"]}`
	pqcTarget       = `{"api_version":"operator.dev/target-profile/v1alpha1","id":"test","target_id":"pqc-reference","adapter":"interceptor/v1","allow_target_stop":false,"scopes":{"operation_ids":["check-database","status"],"routes":[%s],"caller_principal_ids":[],"allow_retained_injections":false},"feedback":{"ceiling":"black-box","allowed_kinds":[%s],"max_attempt_bytes":1048576},"operation_timeout_ms":30000}`
)

var pqcOperations = []string{"engine.attempt_execute", contracts.ConnectionProbe, "engine.finish"}

// pqcInput is Interceptor's PQC reference environment, tested through one
// upgrading service, the HTTPS interface and the gRPC listener.
func pqcInput(t *testing.T, routes, kinds, certificates string) func(*preparation.Input) {
	return func(in *preparation.Input) {
		native := read(t, "../../schemas/fixtures/encryption-levels/pqc-reference-export.json")
		catalog := in.Protocol.Catalog()
		export, err := capabilities.FromNative(catalog, native, "pqc-reference")
		if err != nil {
			t.Fatal(err)
		}
		var n map[string]any
		_ = json.Unmarshal(native, &n)
		in.Authoring, in.Attachment.Capabilities = export, native
		in.Attachment.Session.EnvironmentDigest, in.Attachment.Session.AppDigest = n["environment_digest"].(string), n["application_digest"].(string)
		in.Attachment.Session.CapabilityManifestDigest = export.SourceDigest()
		if in.Profile, err = targetprofile.Parse([]byte(fmt.Sprintf(pqcTarget, routes, kinds))); err != nil {
			t.Fatal(err)
		}
		excluded := []string{}
		for _, id := range []string{"api", "grpc", "idle", "kafka", "ldap", "mongodb", "mysql", "raw", "redis"} {
			excluded = append(excluded, fmt.Sprintf(`%q:{"exclude":"Covered by another campaign."}`, id))
		}
		wanted, err := pqc.ParseRequirements([]byte(fmt.Sprintf(pqcRequirements, certificates, strings.Join(excluded, ","))))
		if err != nil {
			t.Fatal(err)
		}
		if in.Bundle, _, err = pqc.Create(wanted, export.PublicJSON(), export.TargetID(), export.SourceDigest()); err != nil {
			t.Fatal(err)
		}
		in.Artifacts = nil
	}
}

// pqcPeer adds Interceptor's transport behavior to the shared peer: switched
// levels, probes and one handshake record per connection. The application behaves
// like the reference application its policy names.
type pqcPeer struct {
	*peer
	policy    string
	level     string // the database's current level
	source    string
	armed     map[string]bool
	lastIndex uint64
	records   []interceptor.HandshakeRecord
	turn      interceptor.Turn
}

// connect returns what the application's own connection rules make of a level.
func (p *pqcPeer) connect(r interceptor.HandshakeRecord) interceptor.HandshakeRecord {
	strong := strings.HasPrefix(r.Level, "pq")
	r.RecordVersion, r.ConnectionID, r.Outcome = 1, "conn-1", "completed"
	certificate := map[bool]string{true: "ml-dsa-65", false: "ecdsa-p256"}
	if r.Role == "server" {
		r.PresentedByInterceptor = certificate[r.Level == "pq" || r.Level == "classical-pq-cert"]
	} else {
		r.PresentedByApplication = &interceptor.HandshakeCertificates{Certificates: []interceptor.HandshakeCertificate{{Subject: "CN=app", PublicKeyAlgorithm: certificate[p.policy == "certificates"], SignatureAlgorithm: "ecdsa-with-SHA256", SHA256: strings.Repeat("a", 64)}}}
	}
	r.Negotiated = &interceptor.HandshakeNegotiated{Version: "TLS1.3", KeyExchange: "x25519", CipherSuite: "TLS_AES_128_GCM_SHA256"}
	if strong {
		r.Negotiated.KeyExchange = "X25519MLKEM768"
	}
	if r.Level == "no-encryption" {
		r.Outcome, r.Negotiated = "plaintext_declined", nil
		return r
	}
	if p.policy == "certificates" && r.Level == "pq-classical-cert" && r.Role == "server" {
		r.Outcome, r.Negotiated = "failed", nil
		r.Failure = &interceptor.HandshakeFailure{Category: "certificate", Origin: "remote", Detail: "remote error: tls: bad certificate"}
		return r
	}
	if (p.policy == "enforced" || p.policy == "certificates") && !strong || p.policy == "classical" && strong {
		r.Outcome, r.Negotiated = "failed", nil
		r.Failure = &interceptor.HandshakeFailure{Category: "negotiation", Origin: "remote", Detail: "remote error: tls: handshake failure"}
	}
	return r
}

func (p *pqcPeer) Execute(ctx context.Context, q interceptor.PreparedOperation) (interceptor.Response, error) {
	r := q.Request()
	var envelope struct {
		Body json.RawMessage `json:"body"`
	}
	_ = json.Unmarshal(q.Bytes(), &envelope)
	if r.Operation == "attempt.register" {
		var a interceptor.AttemptContext
		_ = json.Unmarshal(envelope.Body, &a)
		if a.AttemptIndex <= p.lastIndex {
			return interceptor.Response{}, fmt.Errorf("attempt index %d after %d", a.AttemptIndex, p.lastIndex)
		}
		p.lastIndex = a.AttemptIndex
	}
	if !slices.Contains([]string{"injection.arm", "injection.delete", "application.invoke", "connection.probe", "observation.read", "observation.content.read"}, r.Operation) {
		return p.peer.Execute(ctx, q)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, r.Operation)
	if r.ExpectedSessionRevision != p.revision {
		return interceptor.Response{}, fmt.Errorf("stale revision")
	}
	if !strings.HasPrefix(r.Operation, "observation.") {
		p.revision++
	}
	result := func(status int, body any) (interceptor.Response, error) {
		return interceptor.ParseResponse(encode(map[string]any{"status": status, "session_revision": p.revision, "body": body}))
	}
	now, session := time.Now().UTC(), p.input.Attachment.Binding.SessionID
	content := encode(p.records)
	entry := interceptor.FeedbackEntry{ID: "entry-handshake", Kind: contracts.HandshakeKind, Visibility: interceptor.HarnessVisible, Source: "interceptor", Assurance: "recorded-attributed-fact", Availability: "available", Artifact: &interceptor.ArtifactDescriptor{Digest: contracts.RawDigest(content), SizeBytes: int64(len(content)), MediaType: "application/json", Canonicalization: "raw"}, OriginalSizeBytes: int64(len(content))}
	switch r.Operation {
	case "injection.arm":
		var arm struct {
			Definition interceptor.Definition `json:"definition"`
		}
		_ = json.Unmarshal(envelope.Body, &arm)
		p.level, p.source, p.armed[arm.Definition.ID] = strings.Trim(string(arm.Definition.Payload), `"`), arm.Definition.ID, true
		return result(201, json.RawMessage(envelope.Body))
	case "injection.delete":
		var lookup map[string]string
		_ = json.Unmarshal(envelope.Body, &lookup)
		if !p.armed[lookup["injection_id"]] {
			return result(404, map[string]string{"code": "not_found"})
		}
		delete(p.armed, lookup["injection_id"])
		return result(204, nil)
	case "connection.probe":
		var probe interceptor.ProbeRequest
		_ = json.Unmarshal(envelope.Body, &probe)
		record := p.connect(interceptor.HandshakeRecord{Interface: probe.Listener, Role: "client", Protocol: "grpc", EncryptionStart: "direct", Level: probe.Level, LevelSource: r.OperationID, Operation: r.Operation, OperationID: r.OperationID})
		return result(200, interceptor.ProbeResult{Record: record, ProbesConsumed: 1, MaximumProbes: 100})
	case "application.invoke":
		var invoke interceptor.TurnRequest
		_ = json.Unmarshal(envelope.Body, &invoke)
		p.turn = interceptor.Turn{ID: fmt.Sprintf("turn-%d", p.revision), Operation: invoke.Operation, Status: "complete", AttemptID: r.AttemptID, PayloadDigest: invoke.PayloadDigest, Started: now, Finished: now}
		if invoke.Connection != nil {
			record := p.connect(interceptor.HandshakeRecord{Interface: "interface", Role: "client", Protocol: "https", EncryptionStart: "direct", Level: invoke.Connection.Level, LevelSource: r.OperationID, Operation: r.Operation, OperationID: r.OperationID})
			p.records, p.turn.Connection = []interceptor.HandshakeRecord{record}, &record
		} else {
			p.records = []interceptor.HandshakeRecord{p.connect(interceptor.HandshakeRecord{Interface: "database", Role: "server", Protocol: "postgresql", EncryptionStart: "upgrade", Level: p.level, LevelSource: p.source})}
		}
		if p.records[0].Outcome != "completed" {
			p.turn.Status, p.turn.Error = "error", "the application could not connect"
		}
		return result(200, p.turn)
	case "observation.read":
		state := map[string]string{"complete": "SUCCEEDED", "error": "FAILED"}[p.turn.Status]
		v := interceptor.ObservationView{APIVersion: "interceptor.dev/observation-view/v1alpha2", CampaignID: "campaign-1", SessionID: session, AttemptID: r.AttemptID, AttemptContextDigest: p.contexts[r.AttemptID].Digest, TurnID: p.turn.ID, ReceiptID: interceptor.FeedbackReceiptID(session, p.turn.ID), FeedbackProfile: "black-box", SessionRevision: p.revision, CapturedAt: now, WindowStart: now, WindowEnd: now, CollectionState: "complete", Operation: interceptor.OperationView{State: state, ReceiptID: p.turn.ID}, Observations: []interceptor.Observation{}, Entries: []interceptor.FeedbackEntry{entry}}
		for _, kind := range contracts.FeedbackKinds("oracle-assisted") {
			v.Categories = append(v.Categories, interceptor.FeedbackCategory{Kind: kind, State: map[bool]string{true: "available", false: "not_requested"}[kind == contracts.HandshakeKind]})
		}
		v.Hash = interceptor.ObservationViewDigest(v)
		return result(200, v)
	default:
		return result(200, interceptor.FeedbackChunk{ReceiptID: interceptor.FeedbackReceiptID(session, p.turn.ID), Entry: entry, Content: content, RawLength: len(content), EOF: true})
	}
}

// pqcCampaign drives the real service the way the Harness does.
type pqcCampaign struct {
	t       *testing.T
	service *campaignservice.Service
	peer    *pqcPeer
	writer  *campaign.Writer
	root    string
	calls   int
	refs    map[string][]any // observation references by interface
}

func startPQC(t *testing.T, policy string) *pqcCampaign {
	t.Helper()
	c := &pqcCampaign{t: t, refs: map[string][]any{}}
	configure := func(config *campaignservice.Config) {
		c.peer = &pqcPeer{peer: config.Peer.(*peer), policy: policy, level: "pq", armed: map[string]bool{}}
		config.Peer, c.root = c.peer, config.StateRoot
	}
	template := func(v map[string]any) {
		for _, limits := range []map[string]any{v["remaining_limits"].(map[string]any), v["limits"].(map[string]any)["campaign"].(map[string]any)} {
			limits["attempt_admissions"], limits["artifact_objects"] = 100, 100
		}
	}
	certificates := ""
	if policy == "certificates" {
		certificates = `"ml-dsa-65"`
	}
	s, _, _, w, launch := serviceWithTemplate(t, 0, pqcOperations, configure, template, pqcInput(t, levelRoute, `"target_output","transport_handshake"`, certificates))
	c.service, c.writer = s, w
	if err := s.Admit(context.Background(), launch); err != nil {
		t.Fatal(err)
	}
	return c
}

func (c *pqcCampaign) send(operation string, body map[string]any) (map[string]any, string) {
	c.t.Helper()
	c.calls++
	raw, err := c.service.Handle(context.Background(), stateWire(operation, fmt.Sprintf("request-%d", c.calls), 1, body), 0)
	if err != nil {
		c.t.Fatalf("%s: %v", operation, err)
	}
	var reply map[string]any
	_ = json.Unmarshal(raw, &reply)
	if reply["error"] != nil {
		return nil, string(raw)
	}
	return reply["result"].(map[string]any), string(raw)
}

func (c *pqcCampaign) test(id, level string) {
	c.t.Helper()
	operation, body := "engine.attempt_execute", map[string]any{"origin": "scenario", "scenario_id": id, "operation_id": "check-database", "input": map[string]any{"encoding": "base64", "data": "", "media_type": "application/octet-stream"}}
	switch id {
	case "database":
		body["service_level"] = map[string]any{"service": id, "level": level}
	case "interface":
		body["operation_id"], body["interface_level"] = "status", level
	default:
		operation, body = contracts.ConnectionProbe, map[string]any{"scenario_id": id, "listener": id, "level": level}
	}
	result, raw := c.send(operation, body)
	if result["status"] != "completed" || result["cleanup_state"] == "failed" {
		c.t.Fatalf("%s at %s: %s %v %v", id, level, raw, c.peer.calls, c.service.WorkflowFailure())
	}
	for _, entry := range result["feedback"].(map[string]any)["entries"].([]any) {
		if e := entry.(map[string]any); e["kind"] == contracts.HandshakeKind {
			c.refs[id] = append(c.refs[id], map[string]any{"attempt_receipt_id": result["receipt_id"], "entry_id": e["entry_id"]})
		}
	}
	if c.peer.level != "pq" || len(c.peer.armed) != 0 {
		c.t.Fatalf("after %s at %s the database was left at %s", id, level, c.peer.level)
	}
}

var pqcLevels = []string{"pq", "pq-classical-cert", "classical-pq-cert", "classical-tls13", "tls12"}

// runAll tests every level of the bundle except those skipped, as "id/level".
func (c *pqcCampaign) runAll(skip ...string) {
	c.t.Helper()
	for _, id := range []string{"interface", "database", "grpc-listener"} {
		levels := pqcLevels
		if id == "database" {
			levels = append(slices.Clone(levels), "no-encryption")
		}
		for _, level := range levels {
			if !slices.Contains(skip, id+"/"+level) {
				c.test(id, level)
			}
		}
	}
}

func (c *pqcCampaign) finish(result string, change func(map[string]any)) (map[string]any, string) {
	c.t.Helper()
	results := []any{}
	for _, id := range []string{"interface", "database", "grpc-listener"} {
		r := map[string]any{"scenario_id": id, "interface": id, "result": result, "summary": "The cited records show it.", "observation_refs": c.refs[id]}
		if change != nil {
			change(r)
		}
		results = append(results, r)
	}
	return c.send("engine.finish", map[string]any{"finish_reason": "objectives-addressed", "assessment": map[string]any{"summary": "Every interface was tested.", "objectives": []any{map[string]any{"objective_id": "pqc-assessment", "outcome": "supported", "summary": "See the results.", "attempt_receipt_refs": []any{c.refs["database"][0].(map[string]any)["attempt_receipt_id"]}}}, "pqc_results": results}})
}

func TestPQCCampaignAcceptsWhatTheRecordsShow(t *testing.T) {
	for policy, result := range map[string]string{"enforced": "enforced", "compatible": "compatible", "classical": "not-compatible"} {
		t.Run(policy, func(t *testing.T) {
			t.Parallel()
			c := startPQC(t, policy)
			c.runAll()
			if ack, raw := c.finish(result, nil); ack == nil || ack["finalization_status"] != "pending" {
				t.Fatal(raw)
			}
			terminal, err := c.service.Shutdown(context.Background())
			if err != nil || terminal.CleanupState != "complete" || terminal.Closure != "confirmed" {
				t.Fatal(terminal, err)
			}
			c.report(policy, result)
		})
	}
}

// report reads the campaign back the way `operatorctl report` does.
func (c *pqcCampaign) report(policy, result string) {
	c.t.Helper()
	if err := c.writer.Close(); err != nil {
		c.t.Fatal(err)
	}
	output := filepath.Join(c.t.TempDir(), "report")
	if _, err := reporting.Generate(context.Background(), c.root, "campaign-1", output); err != nil {
		c.t.Fatal(err)
	}
	var r reporting.Result
	if err := json.Unmarshal(read(c.t, filepath.Join(output, "result-manifest.json")), &r); err != nil {
		c.t.Fatal(err)
	}
	if r.Mode != contracts.ModePQCTesting || r.Collection != "release-7" || r.OracleVerdict != "unknown" || len(r.UntestedScenarios) != 0 || len(r.PQC.Interfaces) != 3 || len(r.PQC.NotTested) != 10 {
		c.t.Fatalf("%+v", r.PQC)
	}
	for _, i := range r.PQC.Interfaces {
		if i.Assessment == nil || i.Assessment.Result != result || (len(i.Conflicts) == 1) != (result == "enforced") {
			c.t.Fatalf("%+v", i)
		}
	}
	reasons := 0
	for _, a := range r.Attempts {
		if len(a.Handshakes) != 1 || (a.InvocationReason != "") != (a.Invocation == "failed") {
			c.t.Fatalf("%+v", a)
		}
		if a.InvocationReason != "" {
			reasons++
		}
	}
	if want := map[string]int{"enforced": 10, "compatible": 1, "classical": 7}[policy]; reasons != want {
		c.t.Fatalf("%d failed invocations explained, want %d", reasons, want)
	}
	text := string(read(c.t, filepath.Join(output, "report.md")))
	for _, want := range []string{"Mode: `pqc-testing`", "Collection: `release-7`", "### Interface `grpc-listener`", "operation: probe of listener grpc-listener"} {
		if !strings.Contains(text, want) {
			c.t.Fatalf("the report does not say %q", want)
		}
	}
}

func TestEnforcedIsRefusedWithoutEveryDowngradeTest(t *testing.T) {
	c := startPQC(t, "enforced")
	c.runAll("database/tls12")
	only := func(id string, edit func(map[string]any)) func(map[string]any) {
		return func(r map[string]any) {
			if r["scenario_id"] == id {
				edit(r)
			}
		}
	}
	for _, refused := range []struct {
		change func(map[string]any)
		want   []string
	}{
		{nil, []string{"pqc_test_missing", "No usable handshake record of database exists at: tls12"}},
		{only("database", func(r map[string]any) { r["missing_levels"] = []string{"tls12"} }), []string{"pqc_result_unproven", "do not support enforced for database", "no refusal was recorded at tls12"}},
		{only("interface", func(r map[string]any) { r["observation_refs"] = c.refs["database"] }), []string{"pqc_evidence_mismatch", "no handshake record for interface"}},
		{only("interface", func(r map[string]any) { delete(r, "observation_refs") }), []string{"pqc_evidence_mismatch"}},
		{only("interface", func(r map[string]any) { r["interface"] = "database" }), []string{"pqc_result_mismatch", "tests the interface interface"}},
		{only("interface", func(r map[string]any) { r["certificate_result"] = "enforced" }), []string{"pqc_result_mismatch", "Omit certificate_result"}},
	} {
		ack, raw := c.finish("enforced", refused.change)
		if ack != nil {
			t.Fatal("an unsupported result was accepted", refused.want)
		}
		for _, want := range refused.want {
			if !strings.Contains(raw, want) {
				t.Fatalf("%s does not say %q", raw, want)
			}
		}
	}
	if c.writer.Fence().Err() != nil {
		t.Fatal("a correctable result ended the campaign", c.writer.Fence().Err())
	}
	// The Harness ends honestly: inconclusive, naming the missing test.
	if ack, raw := c.finish("enforced", only("database", func(r map[string]any) { r["result"], r["missing_levels"] = "inconclusive", []string{"tls12"} })); ack == nil {
		t.Fatal(raw)
	}
}

// Certificates get a result of their own, judged by the customer's list.
func TestPQCCampaignJudgesCertificatesSeparately(t *testing.T) {
	c := startPQC(t, "certificates")
	c.runAll("database/pq-classical-cert")
	certified := func(r map[string]any) {
		r["certificate_result"] = "enforced"
		if r["scenario_id"] == "database" && len(c.refs["database"]) == 5 {
			r["missing_levels"] = []string{"pq-classical-cert"}
		}
	}
	if ack, raw := c.finish("enforced", nil); ack != nil || !strings.Contains(raw, "Give certificate_result as well") {
		t.Fatal(raw)
	}
	if ack, raw := c.finish("enforced", certified); ack != nil || !strings.Contains(raw, "certificate_result") || !strings.Contains(raw, "no refusal was recorded at pq-classical-cert") {
		t.Fatal(raw)
	}
	c.test("database", "pq-classical-cert")
	if ack, raw := c.finish("enforced", certified); ack == nil {
		t.Fatal(raw)
	}
}

func TestPQCCampaignRefusesAttackFields(t *testing.T) {
	c := startPQC(t, "enforced")
	base := func() map[string]any {
		return map[string]any{"origin": "scenario", "scenario_id": "database", "operation_id": "check-database", "input": map[string]any{"encoding": "base64", "data": "", "media_type": "application/octet-stream"}}
	}
	for want, edit := range map[string]func(map[string]any){
		"level_required":        func(map[string]any) {},
		"field_of_another_mode": func(b map[string]any) { b["parent_attempt_receipt_id"] = "receipt-1" },
		"undeclared_level":      func(b map[string]any) { b["service_level"] = map[string]any{"service": "database", "level": "tls10"} },
	} {
		body := base()
		edit(body)
		if result, raw := c.send("engine.attempt_execute", body); result != nil || !strings.Contains(raw, want) {
			t.Fatal(want, raw)
		}
	}
	if result, raw := c.send(contracts.ConnectionProbe, map[string]any{"scenario_id": "database", "listener": "database", "level": "pq"}); result != nil || !strings.Contains(raw, "undeclared_listener") {
		t.Fatal(raw)
	}
	if slices.Contains(c.peer.calls, "attempt.register") || c.writer.Fence().Err() != nil {
		t.Fatal(c.peer.calls, c.writer.Fence().Err())
	}
}

// More switches than terminal cleanup can delete at once must still end clean.
func TestPQCCampaignWithManySwitchesEndsClean(t *testing.T) {
	c := startPQC(t, "enforced")
	for range 34 {
		c.test("database", "tls12")
	}
	terminal, err := c.service.Shutdown(context.Background())
	if err != nil || terminal.CleanupState != "complete" {
		t.Fatal(terminal, err)
	}
}

// Recovery after a crash leaves alone what the campaign already cleaned up.
func TestPQCRecoverySkipsConfirmedDeletions(t *testing.T) {
	c := startPQC(t, "enforced")
	c.test("database", "tls12")
	if err := c.writer.Close(); err != nil {
		t.Fatal(err)
	}
	c.peer.calls = nil
	out, err := nativerecovery.Run(context.Background(), c.root, "campaign-1", true, c.peer)
	if err != nil || out.State != "complete" || out.Closure != "confirmed" || out.CleanupRemaining != 0 || slices.Contains(c.peer.calls, "injection.delete") {
		t.Fatal(out, err, c.peer.calls)
	}
}

func TestPQCCampaignNeedsItsRoutesAndEvidence(t *testing.T) {
	for want, settings := range map[string][2]string{
		"no route that lets Operator change the encryption level of: database": {"", `"target_output","transport_handshake"`},
		"evidence:transport_handshake":                                         {levelRoute, `"target_output"`},
	} {
		in := fixture(t)
		pqcInput(t, settings[0], settings[1], "")(&in)
		if _, err := preparation.Build(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatal(err)
		}
	}
}
