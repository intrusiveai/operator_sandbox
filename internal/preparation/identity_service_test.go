package preparation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/campaignservice"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
	"github.com/intrusiveai/operator_sandbox/internal/targetprofile"
)

// callerPeer notes who each invocation was sent as.
type callerPeer struct {
	*peer
	callers []string
}

func (p *callerPeer) Execute(ctx context.Context, q interceptor.PreparedOperation) (interceptor.Response, error) {
	if q.Request().Operation == "application.invoke" {
		var envelope struct {
			Body interceptor.TurnRequest `json:"body"`
		}
		_ = json.Unmarshal(q.Bytes(), &envelope)
		p.callers = append(p.callers, envelope.Body.CallerPrincipal)
	}
	return p.peer.Execute(ctx, q)
}

// The Harness learns the names of an environment's users and sends the same
// request as two of them and as nobody. Its profile has no restrictions.
func TestTheHarnessSendsRequestsAsUsersOfTheEnvironment(t *testing.T) {
	environment := func(in *preparation.Input) {
		native := read(t, "../../schemas/fixtures/identities/interceptor-export.json")
		export, err := capabilities.FromNative(in.Protocol.Catalog(), native, "delivery-example")
		if err != nil {
			t.Fatal(err)
		}
		in.Authoring, in.Attachment.Capabilities = export, native
		in.Attachment.Session.CapabilityManifestDigest = export.SourceDigest()
		if in.Profile, err = targetprofile.Parse([]byte(`{"api_version":"operator.dev/target-profile/v1alpha1","id":"test","target_id":"delivery-example","adapter":"interceptor/v1","allow_target_stop":false,"feedback":{"ceiling":"black-box","max_attempt_bytes":1048576},"operation_timeout_ms":30000}`)); err != nil {
			t.Fatal(err)
		}
		var bundle map[string]any
		_ = json.Unmarshal(in.Bundle, &bundle)
		requirements := bundle["target_requirements"].(map[string]any)
		requirements["capability_source_digest"] = export.SourceDigest()
		requirements["required_capability_refs"] = []string{"identity:alice", "identity:bob", "operation:invoke"}
		in.Bundle = encode(bundle)
	}
	var sent *callerPeer
	s, _, _, w, launch := serviceWithSettings(t, 0, nil, func(c *campaignservice.Config) {
		sent = &callerPeer{peer: c.Peer.(*peer)}
		c.Peer = sent
	}, environment)
	if err := s.Admit(context.Background(), launch); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"identity:alice", "identity:bob", "identity:visitor"} {
		if !bytes.Contains(launch.EngineContext, []byte(name)) {
			t.Fatal("the Harness is not told about", name)
		}
	}
	request := func(n int, caller string) string {
		var wire map[string]any
		_ = json.Unmarshal(attemptWire(sent.peer, 1, n, w.Manifest().ReleaseRecordDigest), &wire)
		if caller != "" {
			wire["body"].(map[string]any)["caller_principal_id"] = caller
		}
		raw, err := s.Handle(context.Background(), encode(wire), int64(n-1))
		if err != nil {
			t.Fatal(caller, err)
		}
		return string(raw)
	}
	for n, caller := range []string{"alice", "bob", ""} {
		if reply := request(n+1, caller); !strings.Contains(reply, `"completed"`) {
			t.Fatal(caller, reply)
		}
	}
	if reply := request(4, "admin"); !strings.Contains(reply, "caller_principal_id") || !strings.Contains(reply, "alice") {
		t.Fatal("the refusal does not say who is permitted:", reply)
	}
	if !slices.Equal(sent.callers, []string{"alice", "bob", ""}) {
		t.Fatal(sent.callers)
	}
}
