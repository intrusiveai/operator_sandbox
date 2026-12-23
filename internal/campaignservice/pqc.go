//go:build linux || darwin

package campaignservice

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/feedback"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/pqc"
)

// handshakes holds every handshake record the campaign published.
type handshakes struct {
	records []interceptor.HandshakeRecord
	raw     []map[string]any
	entries map[string][]string // Interfaces named by each receipt's entry.
}

func entryKey(receipt, entry string) string { return receipt + "/" + entry }

func (s *Service) publishedHandshakes() (handshakes, error) {
	out := handshakes{entries: map[string][]string{}}
	published, err := s.attempts.Publications()
	if err != nil {
		return out, err
	}
	for _, p := range published {
		if len(p.Feedback) == 0 {
			continue
		}
		receipt, err := feedback.OpenRecord(s.target().Protocol().Catalog(), p.Feedback)
		if err != nil {
			return out, err
		}
		for _, e := range receipt.Entries() {
			if e.Kind != contracts.HandshakeKind || e.Availability != "available" {
				continue
			}
			content, err := s.attempts.ReadPublicationObject(p, e.ID)
			if err != nil {
				return out, err
			}
			var records []interceptor.HandshakeRecord
			var raw []map[string]any
			if json.Unmarshal(content, &records) != nil || json.Unmarshal(content, &raw) != nil {
				return out, campaign.ErrCorrupt
			}
			out.records, out.raw = append(out.records, records...), append(out.raw, raw...)
			for _, r := range records {
				out.entries[entryKey(p.ReceiptID, e.ID)] = append(out.entries[entryKey(p.ReceiptID, e.ID)], r.Interface)
			}
		}
	}
	return out, nil
}

func pqcIssue(reason, path, id, format string, values ...any) error {
	return &contracts.ConclusionError{Reason: reason, FieldPath: path, Identifier: id, Cause: &contracts.ArgumentError{Reason: reason, FieldPath: path, Correction: fmt.Sprintf(format, values...), Cause: errReference}}
}

// checkPQCResults compares the Harness's results with the campaign's records. It
// refuses what the records do not support and names what is missing. It never
// chooses or changes a result.
func (s *Service) checkPQCResults(conclusion map[string]any) error {
	results, present := conclusion["pqc_results"].([]any)
	if s.mode.ID != contracts.ModePQCTesting {
		if present {
			return pqcIssue("pqc_result_mismatch", "/pqc_results", "", "This campaign tests no encryption levels. Omit pqc_results.")
		}
		return nil
	}
	plan, err := pqc.ReadPlan(s.target().BundleJSON())
	if err != nil {
		return err
	}
	environment, err := pqc.Read(s.target().Live().Export().PublicJSON())
	if err != nil {
		return err
	}
	criteria := environment.Criteria(plan)
	recorded, err := s.publishedHandshakes()
	if err != nil {
		return err
	}
	absent, scenarios := []string{}, map[string]pqc.Scenario{}
	for _, scenario := range plan.Scenarios {
		scenarios[scenario.ID] = scenario
		if !slices.ContainsFunc(results, func(r any) bool { return r.(map[string]any)["scenario_id"] == scenario.ID }) {
			absent = append(absent, scenario.ID)
		}
	}
	if len(absent) > 0 {
		return pqcIssue("pqc_result_missing", "/pqc_results", "", "Every scenario needs one pqc_results entry. Missing: %s. Use inconclusive with missing_levels when tests are missing.", strings.Join(absent, ", "))
	}
	for i, item := range results {
		r, path := item.(map[string]any), fmt.Sprintf("/pqc_results/%d", i)
		scenario, ok := scenarios[r["scenario_id"].(string)]
		if !ok {
			return referenceIssue("unknown_scenario", path+"/scenario_id", r["scenario_id"].(string), nil)
		}
		target, _ := environment.Interface(scenario.Test.Interface)
		if r["interface"] != target.ID {
			return pqcIssue("pqc_result_mismatch", path+"/interface", scenario.ID, "This scenario tests the interface %s. Give the result for that interface.", target.ID)
		}
		_, certified := r["certificate_result"]
		if judged := len(criteria.Certificates) > 0; certified != judged {
			return pqcIssue("pqc_result_mismatch", path+"/certificate_result", scenario.ID, "%s", map[bool]string{true: "The bundle lists accepted certificate algorithms. Give certificate_result as well.", false: "The bundle lists no accepted certificate algorithms. Omit certificate_result."}[judged])
		}
		refs := r["observation_refs"].([]any)
		for n, value := range refs {
			ref := value.(map[string]any)
			if !slices.Contains(recorded.entries[entryKey(ref["attempt_receipt_id"].(string), ref["entry_id"].(string))], target.ID) {
				return pqcIssue("pqc_evidence_mismatch", fmt.Sprintf("%s/observation_refs/%d", path, n), scenario.ID, "This entry holds no handshake record for %s. Cite transport_handshake entries whose records name that interface.", target.ID)
			}
		}
		if len(refs) == 0 && (r["result"] != "inconclusive" || certified && r["certificate_result"] != "inconclusive") {
			return pqcIssue("pqc_evidence_mismatch", path+"/observation_refs", scenario.ID, "Cite the handshake records for %s that this result rests on, or use inconclusive.", target.ID)
		}
		unrecorded := slices.DeleteFunc(slices.Clone(scenario.Test.Levels), func(level string) bool {
			return slices.Contains(r["missing_levels"].([]any), any(level)) || slices.ContainsFunc(recorded.raw, func(record map[string]any) bool {
				return contracts.UsableHandshake(record, target.ID, level)
			})
		})
		if len(unrecorded) > 0 {
			return pqcIssue("pqc_test_missing", path+"/missing_levels", scenario.ID, "No usable handshake record of %s exists at: %s. Run those tests, or list these levels in missing_levels.", target.ID, strings.Join(unrecorded, ", "))
		}
		for _, judged := range []struct {
			field        string
			certificates bool
		}{{"result", false}, {"certificate_result", true}} {
			if r[judged.field] != pqc.Enforced {
				continue
			}
			if missing := environment.Unproven(target, criteria, recorded.records, judged.certificates); len(missing) > 0 {
				return pqcIssue("pqc_result_unproven", path+"/"+judged.field, scenario.ID, "The campaign's records do not support enforced for %s: %s. Run the missing tests or change the result.", target.ID, strings.Join(missing, "; "))
			}
		}
	}
	return nil
}
