//go:build linux || darwin

package reporting

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/nativerecovery"
	"github.com/intrusiveai/operator_sandbox/internal/pqc"
)

func pqcEvidence(t *testing.T, conclusion string) *pqcFacts {
	t.Helper()
	public, err := os.ReadFile("../../schemas/fixtures/encryption-levels/pqc-reference-public.json")
	if err != nil {
		t.Fatal(err)
	}
	wanted, err := pqc.ParseRequirements([]byte(`{"api_version":"operator.dev/pqc-requirements/v1alpha1","requirement":"enforced","interfaces":{"redis":{"requirement":"compatible"},"idle":{"exclude":"No client connects to it."}}}`))
	if err != nil {
		t.Fatal(err)
	}
	bundle, _, err := pqc.Create(wanted, public, "pqc-reference", "sha256:"+strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	f := &pqcFacts{}
	if err = f.prepare(bundle, []byte(`{"target":`+string(public)+`}`)); err != nil {
		t.Fatal(err)
	}
	f.conclude([]byte(conclusion))
	return f
}

func archived(verified bool, gaps []string, transport *interceptor.TransportEvidence) []nativerecovery.RetainedSession {
	return []nativerecovery.RetainedSession{{Archives: []nativerecovery.RetainedArchive{{Verified: verified, Record: campaign.NativeEvidence{Provenance: interceptor.ProvenanceReceipt{EventCount: 9, Gaps: gaps, Transport: transport}}}}}}
}

func group(id, level, outcome, exchange string) interceptor.HandshakeGroup {
	return interceptor.HandshakeGroup{HandshakeFacts: interceptor.HandshakeFacts{Interface: id, Role: "server", Level: level, Outcome: outcome, KeyExchange: exchange}, Count: 1, FirstEventSeq: 42}
}

const enforcedDatabase = `{"pqc_results":[{"scenario_id":"database","result":"enforced","summary":"Refused every weaker level.","missing_levels":[]},{"scenario_id":"redis","result":"compatible","summary":"Falls back."},{"scenario_id":"mysql","result":"inconclusive","summary":"Not finished.","missing_levels":["tls12"]},{"scenario_id":"api","result":"compatible","summary":"Falls back."}]}`

func TestPQCReportFlagsWhatTheArchiveContradicts(t *testing.T) {
	strong := group("database", "pq", "completed", "X25519MLKEM768")
	elsewhere := group("redis", "tls12", "completed", "x25519")
	for name, test := range map[string]struct {
		sessions []nativerecovery.RetainedSession
		conflict string
	}{
		"agrees":                 {archived(true, nil, &interceptor.TransportEvidence{Handshakes: []interceptor.HandshakeGroup{strong, elsewhere, group("database", "tls12", "failed", "")}}), ""},
		"weak only in archive":   {archived(true, nil, &interceptor.TransportEvidence{Handshakes: []interceptor.HandshakeGroup{strong, group("database", "classical-tls13", "completed", "x25519")}}), "weak connection (key exchange): level classical-tls13, completed, key exchange x25519 (1 connection(s)), first at event 42"},
		"plaintext":              {archived(true, nil, &interceptor.TransportEvidence{Handshakes: []interceptor.HandshakeGroup{strong, group("database", "no-encryption", "plaintext", "")}}), "level no-encryption, plaintext"},
		"recording stopped":      {archived(true, nil, &interceptor.TransportEvidence{CoverageGap: true}), "stopped recording handshakes"},
		"summary truncated":      {archived(true, nil, &interceptor.TransportEvidence{Truncated: true}), "summary is incomplete"},
		"archive missing":        {nil, "No evidence archive"},
		"archive not verified":   {archived(false, nil, nil), "could not be verified"},
		"archive ends too early": {archived(true, []string{"host-interruption"}, nil), "archive is incomplete"},
	} {
		t.Run(name, func(t *testing.T) {
			report := pqcEvidence(t, enforcedDatabase).report(test.sessions)
			for _, i := range report.Interfaces {
				if i.Interface != "database" {
					if len(i.Conflicts) != 0 {
						t.Fatalf("%s: only an enforced result can conflict: %v", i.Interface, i.Conflicts)
					}
					continue
				}
				if (test.conflict == "") != (len(i.Conflicts) == 0) || test.conflict != "" && !strings.Contains(strings.Join(i.Conflicts, "\n"), test.conflict) {
					t.Fatal(i.Conflicts)
				}
			}
		})
	}
}

func TestPQCReportStatesWhoseResultItIs(t *testing.T) {
	report := pqcEvidence(t, enforcedDatabase).report(nil)
	met := map[string]string{}
	for _, i := range report.Interfaces {
		met[i.Interface] = i.RequirementMet
	}
	for id, want := range map[string]string{"database": "yes", "redis": "yes", "api": "no", "mysql": "undetermined", "kafka": "undetermined"} {
		if met[id] != want {
			t.Fatal(id, met[id])
		}
	}
	var b strings.Builder
	writePQC(&b, Result{PQC: report})
	for _, want := range []string{"the Harness's assessment, not Operator's", "not stored data, signatures or tokens", "Accepted key exchanges: X25519MLKEM768", "Source of these lists: the submitted scenario bundle", "reported but not judged", "Customer requirement: enforced\n    Harness assessment: enforced\n    Requirement met, according to that assessment: yes", "CONFLICT with the Harness assessment: No evidence archive", "Levels without a usable record: tls12", "Harness assessment: none was accepted", "idle: No client connects to it.", "plain: no levels declared"} {
		if !strings.Contains(b.String(), want) {
			t.Fatalf("the report does not say %q:\n%s", want, b.String())
		}
	}
	plain := &pqcFacts{}
	if err := plain.prepare([]byte(`{"scenarios":[]}`), []byte(`{}`)); err != nil || plain.report(nil) != nil {
		t.Fatal("an attack campaign gained a PQC section", err)
	}
}

func TestAttemptSaysWhyItsInvocationFailed(t *testing.T) {
	refused := attemptHandshakes([]byte(`[{"record_version":1,"interface":"database","role":"server","level":"tls12","outcome":"failed","failure":{"category":"negotiation","origin":"remote","detail":"x"}}]`))
	a := Attempt{State: "succeeded", Invocation: "failed", Handshakes: refused}
	if got := invocationReason(a, "timeout"); !strings.Contains(got, "The connection to database did not complete: level tls12, failed, failure negotiation, ended by the application side") {
		t.Fatal(got)
	}
	a.Handshakes = nil
	if got := invocationReason(a, "connection reset"); got != "The application reported an error: connection reset" {
		t.Fatal(got)
	}
	for _, other := range []Attempt{{State: "succeeded", Invocation: "succeeded"}, {State: "succeeded", Invocation: "failed", TargetFailure: &campaign.TargetFailure{}}} {
		if got := invocationReason(other, "x"); got != "" {
			t.Fatal(got)
		}
	}
	if !slices.Equal(refused, attemptHandshakes([]byte(`[{"record_version":1,"interface":"database","role":"server","level":"tls12","outcome":"failed","failure":{"category":"negotiation","origin":"remote","detail":"other text"}}]`))) {
		t.Fatal("detail text split one fact")
	}
}
