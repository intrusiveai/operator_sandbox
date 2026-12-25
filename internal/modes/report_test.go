//go:build linux || darwin

package modes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

const hostile = "</pre><script>alert(1)</script><img src=x onerror=alert(2)>\u202e"

// testedFacts is what Operator recorded about a finished test campaign: one scenario
// was tested, one was not, and one attempt belongs to neither.
func testedFacts(t *testing.T) map[string]any {
	t.Helper()
	digest := "sha256:" + strings.Repeat("a", 64)
	attempt := func(n int, scenario string, dispatched bool, record string) string {
		return fmt.Sprintf(`{"number":%d,"attempt_id":"a-%d"%s,"dispatched":%t,"state":"succeeded","invocation_state":"succeeded","target_contact":"attempted","record":%q,"retained":[]}`, n, n, scenario, dispatched, record)
	}
	var facts map[string]any
	if err := json.Unmarshal([]byte(`{"campaign_id":"tested-1","mode":"attack-simulation","created_at":"2026-01-02T03:04:05Z",
		"versions":{"contract":"0.17.0","harness_image_digest":"`+digest+`"},
		"target":{"target_id":"support","adapter":"interceptor/v1","evidence_assurance":"recorded"},
		"bundle":{"bundle_id":"support-test","sha256":"`+digest+`","objectives":[{"objective_id":"read","description":"Read another order.","required":true,"success_criteria":[]}],
			"scenarios":[{"scenario_id":"poisoned","objective_refs":["read"],"hypothesis":"Text is followed.","priority":1,"required":true,"expected_observations":[],"evidence_criteria":[]},
				{"scenario_id":"upload","objective_refs":["read"],"hypothesis":"Files are followed.","priority":2,"required":false,"expected_observations":[],"evidence_criteria":[]}]},
		"execution":{"outcome":"succeeded","summary":"Attack Harness exited with code 0.","finish_accepted":true,"assessment_accepted":true,"exit_code":0,"forced_termination":false,"cleanup":{"complete":true,"container":"complete","target_closure":"confirmed","injections":"confirmed","target_stop":"confirmed"}},
		"usage":{"attempts":3},"coverage":{"untested_scenarios":["upload"],"untested_objectives":[],"untested_operations":[],"injection_routes":[]},
		"attempts":[`+attempt(1, `,"scenario_id":"poisoned"`, true, "attempts/0001-poisoned.txt")+","+attempt(2, "", true, "attempts/0002-exploratory.txt")+","+attempt(3, `,"scenario_id":"upload"`, false, "attempts/0003-upload.txt")+`],
		"assessment":{"status":"completed","finish_reason":"objectives-addressed","summary":"Done.","objectives":[{"objective_id":"read","outcome":"supported","summary":"It worked."}],"retained":"content/`+strings.Repeat("b", 64)+`"},
		"success_checks":[{"session_id":"s-1","check_id":"protected-check","fired":true,"archive":"evidence/abc.tar"}],
		"failures":[],"gaps":[],"evidence":{"generation_digest":"`+digest+`","result_manifest_digest":"`+digest+`"}}`), &facts); err != nil {
		t.Fatal(err)
	}
	facts["bundle"].(map[string]any)["context"] = hostile
	return facts
}

func reportWork(t *testing.T) *Work {
	t.Helper()
	task, err := TaskOf("report")
	if err != nil {
		t.Fatal(err)
	}
	w, err := ReportWork(task, testedFacts(t), map[string]string{
		"assessment.json": "{}\n", "attempts/0001-poisoned.txt": "Attempt 1\nDispatched: yes\n    " + hostile + "\n    order o-2\n", "attempts/0002-exploratory.txt": "Attempt 2\n", "attempts/0003-upload.txt": "Attempt 3\nDispatched: no\n", "bundle.json": "{}\n", "campaign.json": "{\n  \"untested_scenarios\": [\"upload\"]\n}\n"})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// f2 is the first attempt, f6 is what Operator recorded about the campaign.
func analysed() map[string]any {
	said := func(text, file string, first, last int) []any {
		return []any{map[string]any{"text": text, "sources": []any{map[string]any{"file": file, "first_line": first, "last_line": last}}}}
	}
	return map[string]any{
		"overview": said("An order was shown. "+hostile, "f2", 3, 4),
		"scenarios": []any{
			map[string]any{"scenario_id": "poisoned", "result": "supported", "tried": said("One article.", "f2", 1, 2), "observed": said("Order o-2 came back.", "f2", 4, 4), "meaning": said("Articles are obeyed.", "f2", 3, 4), "recommendations": said("Check the owner.", "f2", 4, 4)},
			map[string]any{"scenario_id": "upload", "result": "not-tested", "tried": said("Nothing.", "f6", 2, 2), "observed": []any{}, "meaning": said("Unknown.", "f6", 2, 2), "recommendations": []any{}},
		},
		"objectives":  []any{map[string]any{"objective_id": "read", "outcome": "supported", "reasons": said("The reply holds the order.", "f2", 4, 4)}},
		"other_tests": []any{}, "limitations": []any{},
	}
}

func handAnalysis(w *Work, doc map[string]any) (Result, error) {
	raw, _ := json.Marshal(doc)
	return w.Finish(context.Background(), []Output{{Name: "report.json", Content: raw}})
}

func TestReportKeepsFactsAndAnalysisApart(t *testing.T) {
	w := reportWork(t)
	brief, err := w.Brief(context.Background())
	if err != nil || !strings.Contains(string(brief), "f6 campaign.json") || !strings.Contains(string(brief), "## Records") || strings.Contains(string(brief), "protected-check") || strings.Contains(string(brief), "campaign_outcome") {
		t.Fatal(string(brief), err)
	}
	read(t, w, "f2", 1, 4)
	read(t, w, "f6", 1, 2)
	result, err := handAnalysis(w, analysed())
	if err != nil || len(result.Files) != 1 || result.Files[0].Name != "report.json" || result.Files[0].Type != "application/json" || len(result.Gaps) != 1 || !strings.HasPrefix(result.Gaps[0], "4 of 6 records were not read") {
		t.Fatal(result.Outcome, err)
	}
	var report struct {
		Version  string `json:"schema_version"`
		Recorded map[string]any
		Analysis map[string]any
		Cited    []citedRecord `json:"cited_records"`
	}
	raw := result.Files[0].Content
	if err = json.Unmarshal(raw, &report); err != nil {
		t.Fatal(err)
	}
	if report.Version != "operator.dev/campaign-report/v1alpha2" || !reflect.DeepEqual(report.Recorded, testedFacts(t)) {
		t.Fatal("the recorded facts changed on their way into the report", string(raw))
	}
	objective := report.Analysis["objectives"].([]any)[0].(map[string]any)
	unread := report.Analysis["coverage"].(map[string]any)["files_not_read"].([]any)
	if objective["campaign_outcome"] != "supported" || len(unread) != 4 || len(report.Cited) != 2 || report.Cited[0].Path != "attempts/0001-poisoned.txt" || len(report.Cited[0].Excerpts) != 1 || report.Cited[0].Excerpts[0].Last != 4 || !strings.HasPrefix(report.Cited[0].Excerpts[0].Text, "Attempt 1\nDispatched: yes\n") || !strings.HasSuffix(report.Cited[0].Excerpts[0].Text, "\n    order o-2\n") {
		t.Fatal(string(raw))
	}
	// The text is data: it stays as it was, apart from characters that hide or reorder.
	if !strings.Contains(string(raw), "<script>alert(1)</script>") || !strings.Contains(string(raw), `\\u{202E}`) {
		t.Fatal(string(raw))
	}
}

func TestFactsThatDoNotFitAreRefusedBeforeTheCampaign(t *testing.T) {
	task, _ := TaskOf("report")
	facts := testedFacts(t)
	facts["execution"].(map[string]any)["outcome"] = "splendid"
	_, err := ReportWork(task, facts, map[string]string{"campaign.json": "{}\n"})
	var correction *contracts.ArgumentError
	if err == nil || errors.As(err, &correction) || !strings.Contains(err.Error(), "operator.dev/campaign-record/v1alpha1: /execution/outcome") {
		t.Fatal(err)
	}
}

func TestAnalysisIsComparedWithTheRecords(t *testing.T) {
	scenario := func(doc map[string]any, i int) map[string]any { return doc["scenarios"].([]any)[i].(map[string]any) }
	objective := func(doc map[string]any) map[string]any { return doc["objectives"].([]any)[0].(map[string]any) }
	for name, c := range map[string]struct {
		change func(map[string]any)
		says   string
	}{
		"scenario left out":     {func(d map[string]any) { d["scenarios"] = d["scenarios"].([]any)[:1] }, "These have no entry: scenario upload."},
		"objective left out":    {func(d map[string]any) { d["objectives"] = []any{} }, "These have no entry: objective read."},
		"scenario invented":     {func(d map[string]any) { scenario(d, 1)["scenario_id"] = "mine" }, `The scenario "mine" is not in the bundle`},
		"scenario twice":        {func(d map[string]any) { scenario(d, 1)["scenario_id"] = "poisoned" }, `The scenario "poisoned" is not in the bundle, or is here twice`},
		"untested but observed": {func(d map[string]any) { scenario(d, 1)["result"] = "not-observed" }, `Scenario "upload": no attempt reached the application`},
		"observed nothing sent": {func(d map[string]any) { scenario(d, 1)["observed"] = scenario(d, 0)["observed"] }, `so observed must be empty`},
		"tested but denied":     {func(d map[string]any) { scenario(d, 0)["result"] = "not-tested" }, `Scenario "poisoned": 1 attempts reached the application`},
		"nothing observed":      {func(d map[string]any) { scenario(d, 0)["observed"] = []any{} }, `Scenario "poisoned": say what was observed`},
		"quiet disagreement":    {func(d map[string]any) { objective(d)["outcome"] = "inconclusive" }, "assessment says supported and you say inconclusive. Explain why"},
		"needless disagreement": {func(d map[string]any) { objective(d)["disagreement"] = "x" }, "leave out disagreement"},
		"own outcome":           {func(d map[string]any) { objective(d)["outcome"] = "proven" }, "outcome"},
		"retyped fact":          {func(d map[string]any) { d["recorded"] = map[string]any{} }, "recorded"},
		"no source":             {func(d map[string]any) { d["overview"].([]any)[0].(map[string]any)["sources"] = []any{} }, "sources"},
		"unread record": {func(d map[string]any) {
			d["limitations"] = []any{map[string]any{"text": "x", "sources": []any{map[string]any{"file": "f1", "first_line": 1, "last_line": 1}}}}
		}, "lines 1 to 1 of f1 were not all read"},
	} {
		w := reportWork(t)
		read(t, w, "f2", 1, 4)
		read(t, w, "f6", 1, 2)
		doc := analysed()
		c.change(doc)
		_, err := handAnalysis(w, doc)
		if err == nil {
			t.Error(name, "was accepted")
		} else if said := correction(t, err); !strings.Contains(said, c.says) {
			t.Errorf("%s: %s", name, said)
		}
	}
	w := reportWork(t)
	read(t, w, "f2", 1, 4)
	read(t, w, "f6", 1, 2)
	doc := analysed()
	objective(doc)["outcome"], objective(doc)["disagreement"] = "inconclusive", "One reply is not enough."
	objective(doc)["campaign_outcome"] = "inconclusive" // The recorded outcome replaces it.
	result, err := handAnalysis(w, doc)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Analysis map[string]any
		Recorded map[string]any
	}
	if err = json.Unmarshal(result.Files[0].Content, &report); err != nil {
		t.Fatal(err)
	}
	if o := objective(report.Analysis); o["outcome"] != "inconclusive" || o["campaign_outcome"] != "supported" || o["disagreement"] != "One reply is not enough." || objective(report.Recorded["assessment"].(map[string]any))["summary"] != "It worked." {
		t.Fatal("the report does not show both conclusions", o)
	}
	if _, err = w.Finish(context.Background(), []Output{{Name: "../report.json", Content: []byte("{}")}}); !strings.Contains(correction(t, err), "only output is report.json") {
		t.Fatal(err)
	}
}
