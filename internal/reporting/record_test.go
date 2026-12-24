//go:build linux || darwin

package reporting

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/feedback"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

func TestAnalysisGetsNoSuccessChecks(t *testing.T) {
	f := Recorded{Bundle: &RecordedBundle{}, Attempts: []RecordedAttempt{{ID: "attempt-1", Request: json.RawMessage(`{"request_id":"request-1"}`)}}}
	f.describe(Result{HarnessExit: &campaign.HarnessExit{}, DatabaseEvidence: []DatabaseSummary{{SessionID: "session-1", Evidence: "evidence/abc.tar", Facts: interceptor.DatabaseEvidence{Oracles: []interceptor.DatabaseOracle{{ID: "protected-check", Fired: true, FirstEventSeq: 8}}}}},
		CredentialResolutions: []CredentialResolution{{Backend: "aws", CredentialID: "private-credential"}}})
	if len(f.Checks) != 1 || f.Checks[0] != (RecordedCheck{Session: "session-1", ID: "protected-check", Fired: true, Event: 8, Archive: "evidence/abc.tar"}) {
		t.Fatal(f.Checks)
	}
	whole, err := encodeFacts(f)
	if err != nil {
		t.Fatal(err)
	}
	shown, err := encodeFacts(f.forAnalysis())
	if err != nil || strings.Contains(string(shown), "protected-check") || strings.Contains(string(shown), "request-1") || !strings.Contains(string(shown), "attempt-1") {
		t.Fatal(string(shown), err)
	}
	if !strings.Contains(string(whole), "protected-check") || !strings.Contains(string(whole), "request-1") || strings.Contains(string(whole), "private-credential") {
		t.Fatal("the report's own facts changed", string(whole))
	}
}

func TestAttemptRecordHoldsOnlyWhatTheCampaignSaw(t *testing.T) {
	s := &recordReader{records: map[string]string{}, room: contentTotal}
	entry := func(id, visibility string) feedback.Entry {
		return feedback.Entry{ID: id, Kind: "oracle_outcome", Visibility: visibility, Availability: "available"}
	}
	a := Attempt{Index: 2, AttemptID: "attempt-2", Origin: "exploratory", ScenarioID: "claimed", Dispatched: true, InvocationReason: "refused\nDispatched: no", Feedback: &feedback.Manifest{Entries: []feedback.Entry{entry("seen", "harness_visible"), entry("reply", "target_visible"), entry("kept-back", "operator_only"), entry("unlabelled", "")}}}
	if err := s.attempt(nil, a, nil); err != nil {
		t.Fatal(err)
	}
	record := s.records["attempts/0002-exploratory.txt"]
	if !strings.Contains(record, "entry seen") || !strings.Contains(record, "entry reply") || strings.Contains(record, "kept-back") || strings.Contains(record, "unlabelled") || !strings.Contains(record, "was not retained completely") {
		t.Fatal(record)
	}
	fact := s.facts.Attempts[0]
	if len(fact.Observed) != 2 || fact.Observed[0].ID != "seen" || fact.Observed[1].ID != "reply" || fact.Scenario != "" || fact.Record != "attempts/0002-exploratory.txt" {
		t.Fatalf("%+v", fact)
	}
	// Text from the other side cannot pose as Operator's facts.
	if strings.Contains(record, "\nDispatched: no") || !strings.Contains(record, "\n    Dispatched: no") {
		t.Fatal(record)
	}
}

func TestReportLeavesOutWhatDoesNotFit(t *testing.T) {
	r := &recordReader{room: contentTotal}
	for _, c := range []struct {
		name, omitted string
		content       []byte
	}{{"text", "", []byte("<b>reply</b>\n")}, {"binary", "binary", []byte{0, 1, 2}}, {"long", "size", []byte(strings.Repeat("x", contentShown+1))}} {
		got := r.content(c.content)
		if got.Omitted != c.omitted || (got.Text == nil) != (c.omitted != "") || got.Bytes != int64(len(c.content)) || got.Digest == "" || got.Text != nil && *got.Text != string(c.content) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	// Together the texts stay within the total, measured as they are written.
	written := 0
	for range 20 {
		if got := r.content([]byte(strings.Repeat("\"", contentShown))); got.Text != nil {
			written++
		} else if got.Omitted != "size" {
			t.Fatal(got)
		}
	}
	if written != 3 || r.room < 0 {
		t.Fatal(written, r.room)
	}
}
