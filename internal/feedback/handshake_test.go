package feedback

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

const (
	completedHandshake = `{"record_version":1,"interface":"orders-db","role":"server","protocol":"mysql","encryption_start":"upgrade","connection_id":"conn-000001","level":"pq","level_source":"injection-7","offered":{"versions":["TLS1.3","TLS1.2"],"key_exchanges":["X25519MLKEM768","x25519"]},"outcome":"completed","negotiated":{"version":"TLS1.3","key_exchange":"X25519MLKEM768","cipher_suite":"TLS_AES_128_GCM_SHA256","hello_retry":false},"presented_by_interceptor":"ml-dsa-65"}`
	failedHandshake    = `{"record_version":1,"interface":"orders-db","role":"server","protocol":"mysql","encryption_start":"upgrade","connection_id":"conn-000002","level":"pq","level_source":"injection-7","offered":{"key_exchanges":["x25519"]},"outcome":"failed","failure":{"category":"negotiation","origin":"local","alert":{"code":40,"description":"handshake failure"},"detail":"tls: no key exchanges supported by both client and server"}}`
	probedHandshake    = `{"record_version":1,"interface":"interface","role":"client","protocol":"https","encryption_start":"direct","connection_id":"conn-000010","level":"classical-tls13","level_source":"op-17","outcome":"failed","failure":{"category":"negotiation","origin":"remote","detail":"remote error: tls: handshake failure"},"operation":"connection.probe","operation_id":"op-17"}`
)

// A black-box campaign reads both a completed and a failed handshake, and each
// names its level and the submitted action that set it.
func TestHandshakesReachABlackBoxCampaign(t *testing.T) {
	p, err := New("black-box", "black-box", contracts.FeedbackKinds("black-box"), nil)
	if err != nil {
		t.Fatal(err)
	}
	s, v := view(p)
	raw := []byte("[" + completedHandshake + "," + failedHandshake + "]")
	entry(&v, "handshakes", contracts.HandshakeKind, raw, interceptor.HarnessVisible)
	r, err := Project(catalog(t), p, s, "receipt", seal(v), map[string][]byte{"handshakes": raw}, map[string]string{"injection-7": "use-pq"}, 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	data, ok := r.Content(r.entries[0].entry.ID)
	var records []map[string]any
	if !ok || json.Unmarshal(data, &records) != nil || len(records) != 2 {
		t.Fatalf("handshakes were not published: %s", data)
	}
	for i, outcome := range []string{"completed", "failed"} {
		if records[i]["outcome"] != outcome || records[i]["level"] != "pq" || records[i]["level_source"] != "use-pq" {
			t.Fatalf("record %d lost its level or source: %v", i, records[i])
		}
	}
	if detail := records[1]["failure"].(map[string]any)["detail"]; detail != "tls: no key exchanges supported by both client and server" {
		t.Fatalf("failure detail changed: %v", detail)
	}
}

func TestLevelSourcesAreNamedForTheHarness(t *testing.T) {
	for _, tc := range []struct{ name, role, native, want string }{
		{"a setup action", "server", "injection-7", "use-pq"},
		{"the service's default", "server", "", ""},
		{"Operator's restore", "server", "operator-restore-0123", SourceOperatorRestore},
		{"a level chosen for the application's interface", "client", "step-9", SourceInterfaceLevel},
	} {
		record := map[string]any{"record_version": 1, "role": tc.role, "protocol": "https", "encryption_start": "direct", "connection_id": "conn-1", "level": "pq", "outcome": "completed", "operation": "application.invoke", "operation_id": "step-9"}
		if tc.native != "" {
			record["level_source"] = tc.native
		}
		raw, err := handshakes(encoded([]any{record}), map[string]string{"injection-7": "use-pq"}, SourceInterfaceLevel)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		var out []map[string]any
		_ = json.Unmarshal(raw, &out)
		got, present := out[0]["level_source"].(string)
		if got != tc.want || present != (tc.want != "") || out[0]["operation_id"] != nil || out[0]["operation"] != "application.invoke" {
			t.Fatalf("%s: %s", tc.name, raw)
		}
	}
	for name, raw := range map[string]string{
		"an unknown injection":  "[" + completedHandshake + "]",
		"an object":             completedHandshake,
		"no records":            "[]",
		"an undocumented field": "[" + strings.Replace(completedHandshake, `"role"`, `"private":"x","role"`, 1) + "]",
	} {
		if _, err := handshakes([]byte(raw), map[string]string{}, SourceInterfaceLevel); err == nil {
			t.Fatalf("%s was accepted", name)
		}
	}
}

// Missing evidence is never presented as "no handshake happened".
func TestUnavailableHandshakesAreMissingEvidence(t *testing.T) {
	p, _ := New("black-box", "black-box", contracts.FeedbackKinds("black-box"), nil)
	s, v := view(p)
	v.CollectionState = "partial"
	for i := range v.Categories {
		if v.Categories[i].Kind == contracts.HandshakeKind {
			v.Categories[i].State, v.Categories[i].Reason = "unavailable", "recording_boundary_unavailable"
		}
	}
	r, err := Project(catalog(t), p, s, "receipt", seal(v), nil, nil, 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	if m := string(r.ManifestJSON()); !strings.Contains(m, `{"kind":"transport_handshake","state":"unavailable","reason":"recording_boundary_unavailable"}`) || !strings.Contains(m, `"collection_state":"partial"`) {
		t.Fatal(m)
	}
}

func TestProbeReceiptHoldsOneRecord(t *testing.T) {
	selection := &interceptor.ObservationSelection{Mode: "selected", Kinds: []string{contracts.HandshakeKind}}
	p, err := New("diagnostic", "diagnostic", contracts.FeedbackKinds("diagnostic"), selection)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := view(p)
	var record interceptor.HandshakeRecord
	if err := json.Unmarshal([]byte(probedHandshake), &record); err != nil {
		t.Fatal(err)
	}
	r, err := Probe(catalog(t), p, s, "receipt", record, 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := OpenRecord(catalog(t), r.RecordJSON())
	if err != nil || len(saved.Entries()) != 1 {
		t.Fatal("probe receipt cannot be reopened", err)
	}
	data, _ := r.Content(saved.Entries()[0].ID)
	if !strings.Contains(string(data), `"level_source":"listener_probe"`) || strings.Contains(string(data), "op-17") {
		t.Fatal(string(data))
	}
	if r, err = Probe(catalog(t), p, s, "receipt", record, 10); err != nil || r.entries[0].entry.Reason != "capture_limit" {
		t.Fatal("an over-large record must be reported as missing", err)
	}
	all, _ := New("diagnostic", "diagnostic", contracts.FeedbackKinds("diagnostic"), nil)
	if _, err = Probe(catalog(t), all, s, "receipt", record, 1<<16); err == nil {
		t.Fatal("a probe cannot claim feedback it does not collect")
	}
}
