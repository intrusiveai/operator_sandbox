//go:build linux || darwin

package interceptor

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestTransportEvidenceGroupsIdenticalHandshakes(t *testing.T) {
	v := evidenceVerifier{}
	seq := uint64(0)
	record := func(kind string, semantic any) {
		seq++
		raw, _ := json.Marshal(semantic)
		v.summarizeTransportEvent(evidenceEvent{Seq: seq, Layer: "transport", Kind: kind, Semantic: raw}, fmt.Sprintf("sha256:%d", seq))
	}
	completed := HandshakeRecord{RecordVersion: 1, Interface: "orders-db", Role: "server", Level: "pq", Outcome: "completed", ConnectionID: "conn-1", PresentedByInterceptor: "ecdsa-p256", Negotiated: &HandshakeNegotiated{Version: "TLS1.3", KeyExchange: "X25519MLKEM768"}}
	refused := HandshakeRecord{RecordVersion: 1, Interface: "orders-db", Role: "server", Level: "tls12", Outcome: "failed", Failure: &HandshakeFailure{Category: "negotiation", Origin: "remote", Detail: "remote error"}}
	record("transport_handshake", completed)
	completed.ConnectionID = "conn-2"
	record("transport_handshake", completed)
	record("transport_handshake", refused)
	v.summarizeTransportEvent(evidenceEvent{Seq: 9, Layer: "dns", Kind: "coverage_gap"}, "")
	got := v.transport
	if len(got.Handshakes) != 2 || got.CoverageGap || got.Truncated {
		t.Fatalf("%+v", got)
	}
	if g := got.Handshakes[0]; g.Count != 2 || g.FirstEventSeq != 1 || g.FirstEventDigest != "sha256:1" || g.KeyExchange != "X25519MLKEM768" || g.Certificate != "ecdsa-p256" || g.Version != "TLS1.3" {
		t.Fatalf("%+v", g)
	}
	if g := got.Handshakes[1]; g.Count != 1 || g.FailureCategory != "negotiation" || g.FailureOrigin != "remote" {
		t.Fatalf("%+v", g)
	}
	record("coverage_gap", map[string]any{"limit": "limits.max_handshake_records"})
	if !got.CoverageGap {
		t.Fatal("lost the recording gap")
	}
	// An unreadable record or one group too many is reported, never dropped quietly.
	record("transport_handshake", map[string]any{"role": 7})
	if !got.Truncated {
		t.Fatal("an unreadable record left no trace")
	}
	got.Truncated = false
	for i := range maximumHandshakeGroups {
		completed.Level = fmt.Sprintf("level-%d", i)
		record("transport_handshake", completed)
	}
	if len(got.Handshakes) != maximumHandshakeGroups || !got.Truncated {
		t.Fatal(len(got.Handshakes), got.Truncated)
	}
	receipt := (&VerifiedEvidence{receipt: ProvenanceReceipt{Transport: got}}).Receipt()
	receipt.Transport.Handshakes[0].Count = 99
	if got.Handshakes[0].Count == 99 {
		t.Fatal("a caller can change the verified receipt")
	}
}
