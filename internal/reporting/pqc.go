//go:build linux || darwin

package reporting

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/nativerecovery"
	"github.com/intrusiveai/operator_sandbox/internal/pqc"
)

// PQCReport sets the customer's requirements, the Harness's assessment and the
// verified handshakes side by side. Operator records and compares; it never
// gives a result of its own.
type PQCReport struct {
	AcceptedKeyExchanges []string        `json:"accepted_key_exchanges"`
	AcceptedCertificates []string        `json:"accepted_certificate_algorithms"`
	AcceptedSource       string          `json:"accepted_source"`
	ArchiveState         string          `json:"archive_state"`
	Interfaces           []PQCInterface  `json:"interfaces"`
	NotTested            []pqc.NotTested `json:"not_tested"`
}
type PQCInterface struct {
	ScenarioID         string                       `json:"scenario_id"`
	Interface          string                       `json:"interface"`
	Requirement        string                       `json:"requirement"`
	Levels             []string                     `json:"levels"`
	Assessment         *PQCAssessment               `json:"harness_assessment,omitempty"`
	RequirementMet     string                       `json:"requirement_met_by_assessment"`
	CertificatesMet    string                       `json:"certificate_requirement_met_by_assessment,omitempty"`
	ArchivedHandshakes []interceptor.HandshakeGroup `json:"archived_handshakes"`
	Conflicts          []string                     `json:"conflicts"`
}
type PQCAssessment struct {
	ScenarioID        string   `json:"scenario_id"`
	Result            string   `json:"result"`
	CertificateResult string   `json:"certificate_result,omitempty"`
	Summary           string   `json:"summary"`
	MissingLevels     []string `json:"missing_levels"`
}

// pqcFacts collects what the journal says about a post-quantum test.
type pqcFacts struct {
	plan     pqc.Plan
	criteria pqc.Criteria
	active   bool
	results  []PQCAssessment
}

func (f *pqcFacts) prepare(bundle, context json.RawMessage) error {
	var marker struct {
		PQC json.RawMessage `json:"pqc"`
	}
	if json.Unmarshal(bundle, &marker) != nil || marker.PQC == nil {
		return nil
	}
	var public struct {
		Target json.RawMessage `json:"target"`
	}
	if json.Unmarshal(context, &public) != nil {
		return campaign.ErrCorrupt
	}
	plan, err := pqc.ReadPlan(bundle)
	if err != nil {
		return err
	}
	environment, err := pqc.Read(public.Target)
	if err != nil {
		return err
	}
	f.plan, f.criteria, f.active = plan, environment.Criteria(plan), true
	return nil
}

func (f *pqcFacts) conclude(conclusion []byte) {
	var v struct {
		Results []PQCAssessment `json:"pqc_results"`
	}
	if f.active && json.Unmarshal(conclusion, &v) == nil {
		f.results = v.Results
	}
}

func requirementMet(requirement, result string) string {
	switch {
	case result == "" || result == "inconclusive":
		return "undetermined"
	case result == pqc.Enforced, result == requirement:
		return "yes"
	}
	return "no"
}

// report compares every scenario with the most complete verified archive of the
// campaign's session.
func (f *pqcFacts) report(sessions []nativerecovery.RetainedSession) *PQCReport {
	if !f.active {
		return nil
	}
	out := &PQCReport{AcceptedKeyExchanges: f.criteria.KeyExchanges, AcceptedCertificates: append([]string{}, f.criteria.Certificates...), AcceptedSource: "scenario-bundle", ArchiveState: "missing", Interfaces: []PQCInterface{}, NotTested: append([]pqc.NotTested{}, f.plan.Accepted.NotTested...)}
	if len(f.plan.Accepted.KeyExchanges) == 0 {
		out.AcceptedSource = "scenario-bundle default: every algorithm the environment classes as pq or pq_hybrid"
	}
	var archive *interceptor.ProvenanceReceipt
	for i := range sessions {
		for j := range sessions[i].Archives {
			a := &sessions[i].Archives[j]
			if !a.Verified {
				if archive == nil {
					out.ArchiveState = "not-verified"
				}
				continue
			}
			if p := &a.Record.Provenance; archive == nil || p.EventCount > archive.EventCount {
				archive = p
			}
		}
	}
	transport := &interceptor.TransportEvidence{}
	if archive != nil {
		out.ArchiveState = "verified"
		if slices.ContainsFunc([]string{"evaluation_unavailable", "host-interruption", "transport-failure"}, func(gap string) bool { return slices.Contains(archive.Gaps, gap) }) {
			out.ArchiveState = "verified-incomplete"
		}
		if archive.Transport != nil {
			transport = archive.Transport
		}
	}
	for _, s := range f.plan.Scenarios {
		item := PQCInterface{ScenarioID: s.ID, Interface: s.Test.Interface, Requirement: s.Test.Requirement, Levels: s.Test.Levels, ArchivedHandshakes: []interceptor.HandshakeGroup{}, Conflicts: []string{}}
		for _, g := range transport.Handshakes {
			if g.Interface == s.Test.Interface {
				item.ArchivedHandshakes = append(item.ArchivedHandshakes, g)
			}
		}
		result := PQCAssessment{}
		if at := slices.IndexFunc(f.results, func(r PQCAssessment) bool { return r.ScenarioID == s.ID }); at >= 0 {
			result = f.results[at]
			result.Summary = excerpt([]byte(result.Summary), 2048)
			result.MissingLevels = append([]string{}, result.MissingLevels...)
			item.Assessment = &result
		}
		item.RequirementMet = requirementMet(s.Test.Requirement, result.Result)
		if len(f.criteria.Certificates) > 0 {
			item.CertificatesMet = requirementMet(s.Test.Requirement, result.CertificateResult)
		}
		for _, judged := range []struct {
			result, name string
			certificates bool
		}{{result.Result, "key exchange", false}, {result.CertificateResult, "certificate", true}} {
			if judged.result != pqc.Enforced {
				continue
			}
			for _, g := range item.ArchivedHandshakes {
				if _, weak := f.criteria.Strength(g.HandshakeFacts, judged.certificates); weak {
					item.Conflicts = append(item.Conflicts, fmt.Sprintf("The archive holds a weak connection (%s): %s, first at event %d.", judged.name, describeHandshake(g), g.FirstEventSeq))
				}
			}
		}
		if result.Result == pqc.Enforced || result.CertificateResult == pqc.Enforced {
			switch out.ArchiveState {
			case "missing":
				item.Conflicts = append(item.Conflicts, "No evidence archive was retained, so connections outside the tested invocations are unknown.")
			case "not-verified":
				item.Conflicts = append(item.Conflicts, "The evidence archive could not be verified, so connections outside the tested invocations are unknown.")
			case "verified-incomplete":
				item.Conflicts = append(item.Conflicts, "The evidence archive is incomplete, so it may leave out later connections.")
			}
			if transport.CoverageGap {
				item.Conflicts = append(item.Conflicts, "Interceptor stopped recording handshakes at its limit, so later connections are unknown.")
			}
			if transport.Truncated {
				item.Conflicts = append(item.Conflicts, "The handshake summary is incomplete; consult the complete archive.")
			}
		}
		out.Interfaces = append(out.Interfaces, item)
	}
	return out
}

func describeHandshake(g interceptor.HandshakeGroup) string {
	text := g.Outcome
	if g.Level != "" {
		text = "level " + g.Level + ", " + text
	}
	for _, fact := range []struct{ name, value string }{{"", g.Version}, {"key exchange ", g.KeyExchange}, {"certificate ", g.Certificate}, {"failure ", g.FailureCategory}, {"ended by the ", map[string]string{"local": "Interceptor side", "remote": "application side"}[g.FailureOrigin]}} {
		if fact.value != "" {
			text += ", " + fact.name + fact.value
		}
	}
	return fmt.Sprintf("%s (%d connection(s))", text, g.Count)
}

// attemptHandshakes groups the records one attempt published.
func attemptHandshakes(raw []byte) []interceptor.HandshakeGroup {
	var records []interceptor.HandshakeRecord
	out := []interceptor.HandshakeGroup{}
	if json.Unmarshal(raw, &records) != nil {
		return out
	}
	for _, r := range records {
		facts := r.Facts()
		if at := slices.IndexFunc(out, func(g interceptor.HandshakeGroup) bool { return g.HandshakeFacts == facts }); at >= 0 {
			out[at].Count++
		} else if len(out) < 64 {
			out = append(out, interceptor.HandshakeGroup{HandshakeFacts: facts, Count: 1})
		}
	}
	return out
}

// invocationReason says why a finished attempt's invocation failed. The attempt
// itself succeeded: a refused connection is what it was meant to find out.
func invocationReason(a Attempt, turnError string) string {
	if a.Invocation != "failed" || a.TargetFailure != nil || a.State != "succeeded" {
		return ""
	}
	for _, g := range a.Handshakes {
		if g.Outcome != "completed" {
			return "The connection to " + valueOrUnknown(g.Interface) + " did not complete: " + describeHandshake(g) + "."
		}
	}
	if turnError != "" {
		return "The application reported an error: " + turnError
	}
	return "The application reported an error; no handshake record explains it."
}
