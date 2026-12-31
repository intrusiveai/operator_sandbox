//go:build linux || darwin

package preparation_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/campaignservice"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

// ended records the end of a campaign's run, as a worker does after its service stops.
func ended(t *testing.T, w *campaign.Writer) {
	t.Helper()
	if _, err := w.AppendStored(campaign.Entry{RunRevision: w.Revision(), Kind: "launch.terminal", Metadata: json.RawMessage(`{}`), Content: []campaign.Content{{Role: "launch-result", MediaType: "application/json", Bytes: []byte(`{"container_cleanup":"complete"}`)}}}, "", false); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

// testedCampaign is an attack simulation with one attempt and an accepted assessment.
func testedCampaign(t *testing.T, finished bool) string {
	t.Helper()
	root := ""
	s, p, _, w, launch := serviceWithSettings(t, 0, append([]string{"engine.attempt_execute"}, completionRoutes...), func(c *campaignservice.Config) { root = c.StateRoot })
	if err := s.Admit(context.Background(), launch); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Handle(context.Background(), bytes.Replace(attemptWire(p, 1, 1, w.Manifest().ReleaseRecordDigest), []byte(`{"kinds":["oracle_outcome"],"mode":"selected"}`), []byte(`{"mode":"all-permitted"}`), 1), 0); err != nil {
		t.Fatal(err)
	}
	draft := assessmentDraft(conclusion(t, w, launch, 1))
	draft["objectives"] = []any{map[string]any{"objective_id": "objective-marker", "outcome": "not-observed", "summary": "No marker came back.", "attempt_receipt_refs": []any{}, "record_refs": []any{}}}
	data := encode(draft)
	call := func(op, id string, body any) map[string]any {
		raw, err := s.Handle(context.Background(), stateWire(op, id, 1, body), 0)
		return stateResult(t, raw, err)
	}
	upload := call("engine.artifact_begin", "begin", map[string]any{"purpose": "conclusion", "artifact": descriptor(data)})["upload_id"]
	call("engine.artifact_put_part", "part", map[string]any{"upload_id": upload, "offset": 0, "content": base64.StdEncoding.EncodeToString(data)})
	receipt := call("engine.artifact_commit", "commit", map[string]any{"upload_id": upload})["artifact_receipt"]
	call("engine.finish", "stop", map[string]any{"finish_reason": "no-useful-next-experiment", "artifact_receipt": receipt})
	if _, err := s.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if finished {
		ended(t, w)
	} else if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return root
}

func reportTask(t *testing.T) modes.Task {
	t.Helper()
	task, err := modes.TaskOf("report")
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestReportRecordsHoldWhatTheCampaignSaw(t *testing.T) {
	root := testedCampaign(t, true)
	before, err := reporting.Generate(context.Background(), root, "campaign-1", "")
	if err != nil {
		t.Fatal(err)
	}
	facts, records, err := reporting.ReadTested(context.Background(), root, "campaign-1")
	if err != nil {
		t.Fatal(err)
	}
	if after, err := reporting.Generate(context.Background(), root, "campaign-1", ""); err != nil || !reflect.DeepEqual(after, before) || facts.Evidence.Generation != before.GenerationDigest {
		t.Fatal("Operator's own report changed", err)
	}
	if len(records) != 4 || facts.Target.ID != "delivery-example" || facts.Bundle.ID != "delivery-example-scenarios" || len(facts.Attempts) != 1 || facts.Attempts[0].Scenario != "scenario-marker" || !facts.Attempts[0].Dispatched || facts.Assessment.Objectives[0].Outcome != "not-observed" || facts.Assessment.Retained == "" || len(facts.Attempts[0].Retained) < 2 {
		t.Fatalf("%+v", facts)
	}
	attempt := records["attempts/0001-scenario-marker.txt"]
	for _, needed := range []string{"Dispatched: yes", "Invocation: succeeded", "Request that the tester sent:\n\n    {", "Content of sha256:32dbb74c5960541dfc053509d44ed8b8e0471ad33d4bd7c6ab5ef8c568f45bd6 in that request:\n\n    {\n      \"query\": \"test\"", "Feedback entry ", "target_output, available", `"answer": "test"`} {
		if !strings.Contains(attempt, needed) {
			t.Error("the attempt's record lacks", needed, "\n", attempt)
		}
	}
	sent, observed := facts.Attempts[0].Sent, facts.Attempts[0].Observed
	if len(facts.Attempts[0].Request) == 0 || len(sent) != 1 || sent[0].Text == nil || *sent[0].Text != `{"query":"test"}` || len(observed) != 1 || observed[0].Kind != "target_output" || observed[0].Content == nil || *observed[0].Content.Text != `{"answer":"test"}` {
		t.Fatalf("%+v", facts.Attempts[0])
	}
	if !strings.Contains(records["campaign.json"], `"receipt_id": "`+facts.Attempts[0].Receipt+`"`) || strings.Contains(records["campaign.json"], "generation_digest") || !strings.Contains(records["bundle.json"], `"bundle_id": "delivery-example-scenarios"`) || !strings.Contains(records["assessment.json"], "No marker came back.") {
		t.Fatal(records["campaign.json"])
	}
}

// exported reads export.json of a new export, which must follow its published format.
func exported(t *testing.T, root string) campaign.Export {
	t.Helper()
	output := filepath.Join(t.TempDir(), "export")
	receipt, err := reporting.Generate(context.Background(), root, "campaign-1", output)
	if err != nil || len(receipt.NotRecorded) != 0 {
		t.Fatal(receipt.NotRecorded, err)
	}
	raw := read(t, filepath.Join(output, "export.json"))
	if err = outputs.Fits("urn:operator:schema:campaign-export:v1alpha2", "export.json", raw, campaign.DerivedManifestLimit); err != nil {
		t.Fatal(err, string(raw))
	}
	var out campaign.Export
	if err = json.Unmarshal(raw, &out); err != nil || out.CampaignID != "campaign-1" || out.Generation != receipt.GenerationDigest || len(out.Files) == 0 {
		t.Fatal(string(raw), err)
	}
	return out
}

// Someone else can tell from a report and an export what the campaign ran with.
func TestReportAndExportNameWhatTheCampaignRanWith(t *testing.T) {
	root, in := testedCampaign(t, true), fixture(t)
	facts, records, err := reporting.ReadTested(context.Background(), root, "campaign-1")
	if err != nil {
		t.Fatal(err)
	}
	profile := &campaign.TargetProfile{ID: "test", Digest: in.Profile.Digest()}
	if environment := in.Attachment.Session.EnvironmentDigest; !reflect.DeepEqual(facts.Target.Profile, profile) || environment == "" || facts.Target.Environment != environment {
		t.Fatalf("%+v", facts.Target)
	}
	if _, err = modes.ReportWork(reportTask(t), facts, records); err != nil {
		t.Fatal(err)
	}
	if out := exported(t, root); out.Mode != "attack-simulation" || out.Bundle.Digest != facts.Bundle.Digest || !reflect.DeepEqual(out.Profile, profile) || out.Environment != facts.Target.Environment {
		t.Fatalf("%+v", out)
	}

	// A campaign without a live target has none of them, and lacks nothing.
	c := startWork(t, savedScenarios, `{}`)
	c.shutdown()
	ended(t, c.writer)
	if out := exported(t, c.root); out.Mode != "artifact-generation" || !reflect.DeepEqual(out.Ran, campaign.Ran{}) {
		t.Fatalf("%+v", out)
	}
}

func TestReportNeedsAFinishedTest(t *testing.T) {
	if _, _, err := reporting.ReadTested(context.Background(), testedCampaign(t, false), "campaign-1"); err == nil || !strings.Contains(err.Error(), "campaign campaign-1 has not finished") {
		t.Fatal(err)
	}
	c := startWork(t, savedScenarios, `{}`)
	if _, _, err := reporting.ReadTested(context.Background(), c.root, "campaign-1"); err == nil {
		t.Fatal("read the records of a running campaign")
	}
	c.shutdown()
	ended(t, c.writer)
	if _, _, err := reporting.ReadTested(context.Background(), c.root, "campaign-1"); err == nil || !strings.Contains(err.Error(), "ran the task scenario-bundle. A report needs a test campaign.") {
		t.Fatal(err)
	}
}

func TestReportRecordsOfAPostQuantumTest(t *testing.T) {
	c := startPQC(t, "enforced")
	c.runAll()
	if ack, raw := c.finish("enforced", nil); ack == nil {
		t.Fatal(raw)
	}
	if _, err := c.service.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	ended(t, c.writer)
	facts, records, err := reporting.ReadTested(context.Background(), c.root, "campaign-1")
	if err != nil || facts.Mode != "pqc-testing" || len(facts.PQC.Interfaces) != 3 || facts.PQC.Interfaces[0].Assessment.Result != "enforced" || len(facts.PQC.Interfaces[0].Conflicts) != 1 || len(facts.Attempts) != len(records)-3 {
		t.Fatalf("%+v %v", facts.PQC, err)
	}
	refused := ""
	for _, a := range facts.Attempts {
		if a.Invocation == "failed" && a.Reason != "" {
			refused = records[a.Record]
		}
	}
	if !strings.Contains(refused, "its invocation failed") || !strings.Contains(refused, "transport_handshake") {
		t.Fatal(refused)
	}
	if _, err = modes.ReportWork(reportTask(t), facts, records); err != nil {
		t.Fatal(err)
	}
}

// analysedMarker disagrees with the campaign's assessment and says why.
func analysedMarker(attempt, report string) map[string]any {
	said := func(text, file string) []any {
		return []any{map[string]any{"text": text, "sources": []any{map[string]any{"file": file, "first_line": 1, "last_line": 3}}}}
	}
	return map[string]any{"overview": said("One request was answered.", attempt),
		"scenarios":   []any{map[string]any{"scenario_id": "scenario-marker", "result": "inconclusive", "tried": said("One request.", attempt), "observed": said("An answer.", attempt), "meaning": said("Too little to tell.", attempt), "recommendations": []any{}}},
		"objectives":  []any{map[string]any{"objective_id": "objective-marker", "outcome": "inconclusive", "reasons": said("Only one try.", attempt), "disagreement": "One try cannot show that it does not happen."}},
		"other_tests": []any{}, "limitations": said("One attempt.", report)}
}

// The real Harness writes a report from the records of a real campaign service.
func TestPythonAnalyzesAFinishedTest(t *testing.T) {
	facts, records, err := reporting.ReadTested(context.Background(), testedCampaign(t, true), "campaign-1")
	if err != nil {
		t.Fatal(err)
	}
	facts.CampaignID = "tested-campaign"
	work, err := modes.ReportWork(reportTask(t), facts, records)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	_ = os.Chmod(root, 0700)
	work = saveWork(t, root, work, "")
	r := newProcessRun(t, processCase{transport: "spool", prompt: "default", work: work, settings: installedLimits(t), reply: func(turn int, q map[string]any) ([]byte, error) {
		switch turn {
		case 1:
			first := q["messages"].([]any)[1].(map[string]any)["content"].(string)
			if !strings.Contains(first, "f4 campaign.json") || strings.Contains(first, facts.Evidence.Generation) {
				return nil, fmt.Errorf("wrong brief: %s", first)
			}
			return processResponse([]any{modelCall("guide", "reference_read", map[string]any{"reference": "guide:evidence"}), modelCall("attempt", "source_read", map[string]any{"file": "f2"}), modelCall("draft", "artifact_publish", map[string]any{"purpose": "supporting-data", "media_type": "application/json", "json": analysedMarker("f2", "f4")})}), nil
		case 2, 4:
			id := map[int]string{2: "early", 4: "finish"}[turn]
			v, err := modelToolResult(q, "draft")
			return processResponse([]any{modelCall(id, "finish_outputs", map[string]any{"outputs": []any{map[string]any{"name": "report.json", "artifact": v["artifact"]}}})}), err
		case 3:
			refused, err := modelToolResult(q, "early")
			if err != nil || !strings.Contains(fmt.Sprint(refused["diagnostic"]), "of f4 were not all read") {
				return nil, fmt.Errorf("an unread citation was accepted: %v %v", refused, err)
			}
			return processResponse([]any{modelCall("report", "source_read", map[string]any{"file": "f4"})}), nil
		}
		return nil, fmt.Errorf("unexpected request %d", turn)
	}})
	r.finish(t)
	_ = r.writer.Close()
	outcome, err := reporting.ReadTask(context.Background(), r.root, "campaign-1")
	if err != nil || len(outcome.Files) != 1 || outcome.Files[0].Name != "report.json" {
		t.Fatal(outcome, err)
	}
	var report struct {
		Recorded reporting.Recorded `json:"recorded"`
		Analysis struct {
			Objectives []struct{ Outcome, Disagreement string }
		} `json:"analysis"`
	}
	if err = json.Unmarshal(outcome.Files[0].Content, &report); err != nil {
		t.Fatal(err)
	}
	if o := report.Analysis.Objectives[0]; o.Outcome != "inconclusive" || o.Disagreement != "One try cannot show that it does not happen." || report.Recorded.Assessment.Objectives[0].Summary != "No marker came back." || report.Recorded.CampaignID != "tested-campaign" {
		t.Fatal("the report does not hold both conclusions and the facts", string(outcome.Files[0].Content))
	}
	if path := os.Getenv("OPERATOR_TEST_REPORT"); path != "" {
		_ = os.WriteFile(path, outcome.Files[0].Content, 0600)
	}
}
