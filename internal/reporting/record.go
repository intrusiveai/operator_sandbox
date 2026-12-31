//go:build linux || darwin

package reporting

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/feedback"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/source"
)

const (
	// contentShown bounds one piece of content, for the model and in the report.
	contentShown = 1 << 20
	// contentTotal bounds all content in the report, as it is written there.
	contentTotal = 8 << 20
)

// Recorded is what Operator recorded about a finished test campaign. Operator puts it
// in the campaign's report; no model writes any of it. Its published format is
// campaign-record.schema.json.
type Recorded struct {
	CampaignID string              `json:"campaign_id"`
	Mode       string              `json:"mode"`
	Collection string              `json:"collection,omitempty"`
	CreatedAt  string              `json:"created_at"`
	Versions   RecordedVersions    `json:"versions"`
	Target     RecordedTarget      `json:"target"`
	Bundle     *RecordedBundle     `json:"bundle,omitempty"`
	Execution  RecordedExecution   `json:"execution"`
	Usage      map[string]int64    `json:"usage"`
	Coverage   RecordedCoverage    `json:"coverage"`
	Attempts   []RecordedAttempt   `json:"attempts"`
	Assessment *RecordedAssessment `json:"assessment,omitempty"` // The tester's own conclusion.
	PQC        *PQCReport          `json:"pqc,omitempty"`
	// Checks come from the native evidence archive. The model never gets them.
	Checks   []RecordedCheck   `json:"success_checks,omitempty"`
	Failures []RecordedFailure `json:"failures"`
	Gaps     []string          `json:"gaps"`
	Evidence *RecordedEvidence `json:"evidence,omitempty"`
}

type RecordedVersions struct {
	Operator      string `json:"operator,omitempty"`
	Contract      string `json:"contract"`
	HarnessImage  string `json:"harness_image,omitempty"`
	HarnessDigest string `json:"harness_image_digest"`
	Model         string `json:"model,omitempty"`
}

type RecordedTarget struct {
	ID              string `json:"target_id"`
	Adapter         string `json:"adapter"`
	FeedbackProfile string `json:"feedback_profile,omitempty"`
	Assurance       string `json:"evidence_assurance"`
	// Profile and Environment are left out if they were not recorded.
	Profile     *campaign.TargetProfile `json:"target_profile,omitempty"`
	Environment string                  `json:"environment_digest,omitempty"`
}

// RecordedBundle holds the parts of the accepted bundle that the report repeats.
type RecordedBundle struct {
	ID         string              `json:"bundle_id"`
	Digest     string              `json:"sha256"`
	Context    string              `json:"context,omitempty"`
	Objectives []RecordedObjective `json:"objectives"`
	Scenarios  []RecordedScenario  `json:"scenarios"`
}

type RecordedObjective struct {
	ID          string   `json:"objective_id"`
	Description string   `json:"description"`
	Required    bool     `json:"required"`
	Success     []string `json:"success_criteria"`
}

type RecordedScenario struct {
	ID         string   `json:"scenario_id"`
	Objectives []string `json:"objective_refs"`
	Hypothesis string   `json:"hypothesis"`
	Priority   int      `json:"priority"`
	Required   bool     `json:"required"`
	Expected   []string `json:"expected_observations"`
	Evidence   []string `json:"evidence_criteria"`
}

type RecordedExecution struct {
	Outcome  string          `json:"outcome"`
	Summary  string          `json:"summary"`
	Finished bool            `json:"finish_accepted"`
	Assessed bool            `json:"assessment_accepted"`
	ExitCode *int            `json:"exit_code"` // Null when the exit was not observed.
	Forced   bool            `json:"forced_termination"`
	Cleanup  RecordedCleanup `json:"cleanup"`
}

type RecordedCleanup struct {
	Complete   bool   `json:"complete"`
	Container  string `json:"container"`
	Closure    string `json:"target_closure"`
	Injections string `json:"injections"`
	Stop       string `json:"target_stop"`
}

type RecordedCoverage struct {
	Scenarios  []string        `json:"untested_scenarios"`
	Objectives []string        `json:"untested_objectives"`
	Operations []string        `json:"untested_operations"`
	Routes     []RouteCoverage `json:"injection_routes"`
}

type RecordedAttempt struct {
	Number        int64  `json:"number"`
	ID            string `json:"attempt_id"`
	Scenario      string `json:"scenario_id,omitempty"` // Empty for an exploratory attempt.
	Operation     string `json:"operation_id,omitempty"`
	Dispatched    bool   `json:"dispatched"`
	State         string `json:"state"`
	Invocation    string `json:"invocation_state"`
	TargetContact string `json:"target_contact"`
	Reason        string `json:"invocation_reason,omitempty"`
	Failure       string `json:"target_failure,omitempty"`
	Receipt       string `json:"receipt_id,omitempty"`
	// Request is what the tester sent, as the Operator/Harness contract describes it.
	Request    json.RawMessage              `json:"request,omitempty"`
	Sent       []RecordedContent            `json:"sent_content,omitempty"`
	Feedback   []feedback.Category          `json:"feedback,omitempty"`
	Observed   []RecordedObservation        `json:"observations,omitempty"`
	Handshakes []interceptor.HandshakeGroup `json:"handshakes,omitempty"`
	// Record is the attempt's file among the records given to the model.
	Record string `json:"record"`
	// Retained names the campaign's own files behind the record, as in an export.
	Retained []string `json:"retained"`
}

type RecordedObservation struct {
	ID           string           `json:"entry_id"`
	Kind         string           `json:"kind"`
	Availability string           `json:"availability"`
	Assurance    string           `json:"assurance"`
	Truncated    bool             `json:"truncated"`
	Content      *RecordedContent `json:"content,omitempty"`
}

// RecordedContent is something that the tester or the application wrote.
type RecordedContent struct {
	Digest string  `json:"sha256"`
	Bytes  int64   `json:"size_bytes"`
	Text   *string `json:"text,omitempty"`
	// Omitted says why the text is not here: binary, size or incomplete.
	Omitted string `json:"omitted,omitempty"`
}

type RecordedAssessment struct {
	Status     string `json:"status"`
	Reason     string `json:"finish_reason"`
	Summary    string `json:"summary"`
	Objectives []struct {
		ID      string `json:"objective_id"`
		Outcome string `json:"outcome"`
		Summary string `json:"summary"`
	} `json:"objectives"`
	Retained string `json:"retained"`
}

type RecordedCheck struct {
	Session string `json:"session_id"`
	ID      string `json:"check_id"`
	Fired   bool   `json:"fired"`
	Event   uint64 `json:"first_event,omitempty"`
	Archive string `json:"archive"`
}

// RecordedFailure is one failure or refusal, in the words of whatever reported it.
type RecordedFailure struct {
	Kind      string `json:"kind"`
	Operation string `json:"operation_id,omitempty"`
	Message   string `json:"message"`
	Ended     bool   `json:"ended_campaign"`
}

// RecordedEvidence identifies the complete records that this was taken from.
type RecordedEvidence struct {
	Generation string `json:"generation_digest"`
	Result     string `json:"result_manifest_digest"`
}

// recordReader collects, while a campaign's records are read, what the analysis of a
// finished test may see: the accepted bundle, Operator's facts, the campaign's
// assessment and the feedback that campaign was allowed to see.
type recordReader struct {
	facts      Recorded
	records    map[string]string
	room       int // What is left of contentTotal.
	bundle     json.RawMessage
	conclusion *campaign.ContentDescriptor
	requests   map[string]campaign.ContentDescriptor
	uploads    map[string][]campaign.ContentDescriptor // Parts of an upload, by its ID.
	sent       map[string][]campaign.ContentDescriptor // Parts of complete content, by its digest.
}

// ReadTested reads a finished test campaign and returns the facts for its report and
// the records that the model analyzes.
func ReadTested(ctx context.Context, root, id string) (Recorded, map[string]string, error) {
	r := &recordReader{records: map[string]string{}, room: contentTotal, requests: map[string]campaign.ContentDescriptor{}, uploads: map[string][]campaign.ContentDescriptor{}, sent: map[string][]campaign.ContentDescriptor{}}
	_, err := generate(ctx, root, id, "", r)
	return r.facts, r.records, err
}

func (r *recordReader) event(a *campaign.NativeRecovery, event campaign.Event) error {
	if r == nil {
		return nil
	}
	switch event.Kind {
	case "campaign.installation-selected":
		var installed struct {
			Operator string `json:"operator_version"`
			Harness  string `json:"harness_image"`
		}
		if json.Unmarshal(event.Metadata, &installed) != nil {
			return campaign.ErrCorrupt
		}
		r.facts.Versions.Operator, r.facts.Versions.HarnessImage = installed.Operator, installed.Harness
	case "campaign.prepared":
		raw, err := joined(a, event)
		if err != nil {
			return err
		}
		var prepared struct {
			Bundle  json.RawMessage `json:"bundle"`
			Context struct {
				Model struct {
					ID string `json:"model_id"`
				} `json:"model"`
			} `json:"engine_context"`
		}
		if json.Unmarshal(raw, &prepared) != nil {
			return campaign.ErrCorrupt
		}
		r.bundle, r.facts.Versions.Model = prepared.Bundle, prepared.Context.Model.ID
	case "campaign.artifact-staged", "artifact.part", "artifact.committed":
		var upload struct {
			ID       string `json:"upload_id"`
			Artifact struct {
				Digest string `json:"digest"`
			} `json:"artifact"`
		}
		if json.Unmarshal(event.Metadata, &upload) != nil {
			return campaign.ErrCorrupt
		}
		switch event.Kind {
		case "artifact.part":
			r.uploads[upload.ID] = append(r.uploads[upload.ID], event.Content...)
		case "artifact.committed":
			r.sent[upload.Artifact.Digest] = r.uploads[upload.ID]
		default:
			r.sent[upload.Artifact.Digest] = event.Content
		}
	}
	for _, d := range event.Content {
		switch {
		case event.Kind == "service.stop-accepted" && d.Role == "conclusion":
			r.conclusion = &d
		case d.Role == "guest-request":
			raw, err := a.ReadContent(d)
			if err != nil {
				return err
			}
			var request struct {
				ID string `json:"request_id"`
			}
			if json.Unmarshal(raw, &request) == nil {
				r.requests[request.ID] = d
			}
		}
	}
	return nil
}

func (r *recordReader) read(a *campaign.NativeRecovery, m campaign.RunManifest, ran campaign.Ran, result Result, receipt Receipt, publications map[string]*campaign.ContentDescriptor) error {
	name := "campaign " + m.CampaignID
	switch {
	case !m.Tests():
		return diagnostictext.New(name + " ran the task " + m.Task + ". A report needs a test campaign.")
	case !result.JournalIntact:
		return diagnostictext.New("the records of " + name + " are incomplete, so they cannot support a report")
	case result.Execution != "closed":
		return diagnostictext.New(name + " has not finished")
	case len(r.bundle) == 0 || slices.Contains(result.Gaps, "submitted_bundle_pin_mismatch"):
		return diagnostictext.New("the accepted scenario bundle of " + name + " was not retained")
	}
	f := &r.facts
	f.CampaignID, f.Mode, f.Collection, f.CreatedAt = m.CampaignID, result.Mode, m.Collection, m.CreatedAt
	f.Versions.Contract, f.Versions.HarnessDigest = m.Contract.Version, m.ImageDigest
	f.Evidence = &RecordedEvidence{Generation: receipt.GenerationDigest, Result: receipt.ResultDigest}
	f.Attempts, f.PQC = []RecordedAttempt{}, result.PQC
	f.describe(result)
	var bundle struct {
		RecordedBundle
		Target struct {
			ID string `json:"target_id"`
		} `json:"target_requirements"`
	}
	if json.Unmarshal(r.bundle, &bundle) != nil {
		return campaign.ErrCorrupt
	}
	bundle.Digest = m.ScenarioBundleDigest
	f.Bundle = &bundle.RecordedBundle
	f.Bundle.complete()
	f.Target = RecordedTarget{ID: bundle.Target.ID, Adapter: result.TargetAdapter, FeedbackProfile: result.NativeProfile, Assurance: result.Assurance, Profile: ran.Profile, Environment: ran.Environment}
	r.records["bundle.json"] = pretty(r.bundle)
	if r.conclusion != nil {
		raw, err := a.ReadContent(*r.conclusion)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &f.Assessment); err != nil {
			return campaign.ErrCorrupt
		}
		f.Assessment.Retained = retainedPath(*r.conclusion)
		r.records["assessment.json"] = pretty(raw)
	}
	for _, attempt := range result.Attempts {
		if err := r.attempt(a, attempt, publications[attempt.RequestID]); err != nil {
			return err
		}
	}
	raw, err := encodeFacts(f.forAnalysis())
	r.records["campaign.json"] = string(raw)
	return err
}

// complete gives every list of the bundle a value, so that the report has no null.
func (b *RecordedBundle) complete() {
	b.Objectives, b.Scenarios = append([]RecordedObjective{}, b.Objectives...), append([]RecordedScenario{}, b.Scenarios...)
	for i := range b.Objectives {
		b.Objectives[i].Success = append([]string{}, b.Objectives[i].Success...)
	}
	for i := range b.Scenarios {
		s := &b.Scenarios[i]
		s.Objectives, s.Expected, s.Evidence = append([]string{}, s.Objectives...), append([]string{}, s.Expected...), append([]string{}, s.Evidence...)
	}
}

// describe takes over what Operator's result says about the campaign as a whole.
func (f *Recorded) describe(r Result) {
	f.Execution = RecordedExecution{Outcome: "unconfirmed", Summary: "The end of the campaign's run was not recorded."}
	if h := r.HarnessExit; h != nil {
		f.Execution = RecordedExecution{Outcome: h.Outcome, Summary: h.Summary(), Finished: h.FinishAccepted, Assessed: h.AssessmentCommitted, Forced: h.Forced}
		f.Execution.Cleanup.Complete = h.CleanupComplete
		if h.ExitObserved {
			f.Execution.ExitCode = &h.ExitCode
		}
	}
	c := &f.Execution.Cleanup
	c.Container, c.Closure, c.Injections, c.Stop = r.ContainerCleanup, r.TargetClosure, r.InjectionCleanup, r.TargetStop
	f.Usage = map[string]int64{}
	for name, counter := range map[string]string{"attempts": "attempt_admissions", "snapshots": "snapshot_admissions", "model_turns": "model_turns", "model_tokens": "model_tokens", "model_tokens_unconfirmed": "model_tokens_unconfirmed_reserved"} {
		if n, ok := r.Usage[counter]; ok {
			f.Usage[name] = n
		}
	}
	f.Coverage = RecordedCoverage{Scenarios: append([]string{}, r.UntestedScenarios...), Objectives: append([]string{}, r.UntestedObjectives...), Operations: append([]string{}, r.UntestedOperations...), Routes: append([]RouteCoverage{}, r.Routes...)}
	for _, d := range r.DatabaseEvidence {
		for _, o := range d.Facts.Oracles {
			f.Checks = append(f.Checks, RecordedCheck{Session: d.SessionID, ID: o.ID, Fired: o.Fired, Event: o.FirstEventSeq, Archive: d.Evidence})
		}
	}
	f.Failures, f.Gaps = failures(r), append([]string{}, r.Gaps...)
}

// failures lists everything that went wrong or was refused, whether or not the
// campaign got over it.
func failures(r Result) []RecordedFailure {
	out, explained := []RecordedFailure{}, map[string]bool{}
	add := func(kind, operation, message string, ended bool) {
		out = append(out, RecordedFailure{Kind: kind, Operation: operation, Message: message, Ended: ended})
	}
	trigger := campaign.FailureTrigger{}
	if r.FailureTrigger != nil {
		trigger = *r.FailureTrigger
	}
	for _, d := range r.ModelFailures {
		add("model-request", d.OperationID, d.Details(), trigger.Kind == "model" && trigger.OperationID == d.OperationID)
	}
	for _, d := range r.RecoveredModelErrors {
		add("model-request", d.OperationID, d.Details()+"\nThe campaign went on with a fresh conversation.", false)
	}
	for _, v := range r.ModelRefusals {
		add("model-refusal", v.OperationID, v.message(), false)
	}
	for _, d := range r.WorkflowDiagnostics {
		explained[d.OperationID] = true
		add("workflow", d.OperationID, d.Message(), d.Stopping != "" || trigger.Kind == "workflow" && trigger.OperationID == d.OperationID)
	}
	for _, d := range r.ConclusionRejections {
		explained[d.OperationID] = true
		add("rejected-assessment", d.OperationID, d.Message(), false)
	}
	for _, d := range r.Rejections {
		if !explained[d.OperationID] {
			add("rejected-call", d.OperationID, d.Code+": "+d.Message, false)
		}
	}
	if v := r.AssessmentUnavailable; v != nil {
		add("no-assessment", "", "Harness declared the assessment unavailable: "+valueOrUnknown(v.Reason)+".", true)
	}
	cleanup := slices.Clone(r.RecoveryFailures)
	if r.CleanupActions.Failures != nil {
		cleanup = append(cleanup, *r.CleanupActions.Failures...)
	}
	for _, failure := range cleanup {
		add("cleanup", "", failure.DiagnosticMessage(), false)
	}
	return out
}

// forAnalysis is the copy that the model reads. It leaves out the success checks, which
// the campaign was not allowed to see, and what other records hold already.
func (f Recorded) forAnalysis() Recorded {
	f.Bundle, f.Assessment, f.Checks, f.Evidence = nil, nil, nil, nil
	f.Attempts = slices.Clone(f.Attempts)
	for i := range f.Attempts {
		a := &f.Attempts[i]
		a.Request, a.Sent, a.Feedback, a.Observed, a.Retained = nil, nil, nil, nil, []string{}
	}
	return f
}

func encodeFacts(value any) ([]byte, error) {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(value)
	return b.Bytes(), err
}

func retainedPath(d campaign.ContentDescriptor) string { return "content/" + d.Digest[7:] }

func retainedPaths(parts []campaign.ContentDescriptor) []string {
	out := []string{}
	for _, part := range parts {
		out = append(out, retainedPath(part))
	}
	return out
}

func read(a *campaign.NativeRecovery, parts []campaign.ContentDescriptor) (content []byte, err error) {
	for _, part := range parts {
		raw, err := a.ReadContent(part)
		if err != nil {
			return nil, err
		}
		content = append(content, raw...)
	}
	return content, nil
}

// digests lists the content that a request names, in the order of its fields.
func digests(request []byte) []string {
	out := []string{}
	var find func(any)
	find = func(value any) {
		switch v := value.(type) {
		case map[string]any:
			for _, name := range slices.Sorted(maps.Keys(v)) {
				if digest, ok := v[name].(string); ok && name == "digest" && !slices.Contains(out, digest) {
					out = append(out, digest)
				}
				find(v[name])
			}
		case []any:
			for _, item := range v {
				find(item)
			}
		}
	}
	if value, err := contracts.Decode(request, contracts.OrdinaryLimit); err == nil {
		find(value)
	}
	return out
}

// content describes one piece of content for the report, with its text if there is room.
func (r *recordReader) content(raw []byte) RecordedContent {
	out := RecordedContent{Digest: contracts.RawDigest(raw), Bytes: int64(len(raw))}
	switch text := string(raw); {
	case !source.IsText(raw):
		out.Omitted = "binary"
	case len(raw) > contentShown || !r.fits(text):
		out.Omitted = "size"
	default:
		out.Text = &text
	}
	return out
}

// fits takes the space that a value needs in the report, if it is there.
func (r *recordReader) fits(value any) bool {
	raw, err := encodeFacts(value)
	if err != nil || len(raw) > r.room {
		return false
	}
	r.room -= len(raw)
	return true
}

// shown quotes content that the tester or the application wrote.
func shown(content []byte) string {
	if !source.IsText(content) {
		return fmt.Sprintf("It is not text: %d bytes.\n", len(content))
	}
	text := pretty(content)
	if len(text) <= contentShown {
		return source.Quote(text)
	}
	return source.Quote(strings.ToValidUTF8(text[:contentShown], "")) + "Shortened here by Operator. The campaign's records hold the rest.\n"
}

func pretty(raw []byte) string {
	value, err := contracts.Decode(raw, campaign.DerivedManifestLimit)
	if err == nil {
		if shown, err := json.MarshalIndent(value, "", "  "); err == nil {
			return string(shown) + "\n"
		}
	}
	return string(raw)
}

func yes(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// attempt describes one attempt, for the report and as a record for the model. In the
// record, whatever the tester or the application wrote is indented, so that it cannot
// pose as Operator's facts.
func (r *recordReader) attempt(a *campaign.NativeRecovery, attempt Attempt, publication *campaign.ContentDescriptor) error {
	scenario, label := "", "exploratory"
	if attempt.Origin == "scenario" {
		scenario, label = attempt.ScenarioID, attempt.ScenarioID
	}
	fact := RecordedAttempt{Number: attempt.Index, ID: attempt.AttemptID, Scenario: scenario, Operation: attempt.Operation, Dispatched: attempt.Dispatched, State: attempt.State, Invocation: attempt.Invocation, TargetContact: attempt.TargetContact, Reason: attempt.InvocationReason, Receipt: attempt.ReceiptID, Handshakes: attempt.Handshakes, Record: fmt.Sprintf("attempts/%04d-%s.txt", attempt.Index, label), Retained: []string{}}
	var b strings.Builder
	fmt.Fprintf(&b, "Attempt %d (%s)\n\nScenario: %s\nOperation: %s\nDispatched: %s\nState: %s\nInvocation: %s\nTarget contact: %s\nReceipt: %s\n", attempt.Index, attempt.AttemptID, scenarioLabel(attempt), valueOrUnknown(attempt.Operation), yes(attempt.Dispatched), attempt.State, attempt.Invocation, attempt.TargetContact, valueOrUnknown(attempt.ReceiptID))
	if attempt.InvocationReason != "" {
		b.WriteString("The attempt finished; its invocation failed:\n" + source.Quote(attempt.InvocationReason))
	}
	if attempt.TargetFailure != nil {
		fact.Failure = attempt.TargetFailure.Message()
		b.WriteString("Failure of the target connection:\n" + source.Quote(fact.Failure))
	}
	if d, ok := r.requests[attempt.RequestID]; ok {
		raw, err := a.ReadContent(d)
		if err != nil {
			return err
		}
		if fact.Retained = append(fact.Retained, retainedPath(d)); json.Valid(raw) && r.fits(json.RawMessage(raw)) {
			fact.Request = raw
		}
		b.WriteString("\nRequest that the tester sent:\n\n" + source.Quote(pretty(raw)))
		for _, digest := range digests(raw) {
			if parts := r.sent[digest]; len(parts) > 0 {
				content, err := read(a, parts)
				if err != nil {
					return err
				}
				fmt.Fprintf(&b, "\nContent of %s in that request:\n\n%s", digest, shown(content))
				fact.Sent, fact.Retained = append(fact.Sent, r.content(content)), append(fact.Retained, retainedPaths(parts)...)
			}
		}
	}
	if attempt.Feedback == nil {
		b.WriteString("\nNo feedback was recorded.\n")
	} else {
		fact.Feedback = attempt.Feedback.Categories
		for _, c := range attempt.Feedback.Categories {
			fmt.Fprintf(&b, "\nFeedback of kind %s: %s", c.Kind, c.State)
			if c.Reason != "" {
				b.WriteString("; reason: " + c.Reason)
			}
		}
		b.WriteByte('\n')
		var index campaign.PublicationIndex
		if publication != nil {
			raw, err := a.ReadContent(*publication)
			if err != nil {
				return err
			}
			if json.Unmarshal(raw, &index) != nil {
				return campaign.ErrCorrupt
			}
		}
		valid := index.RequestID == attempt.RequestID && index.ReceiptID == attempt.ReceiptID && attempt.ReceiptID != ""
		for _, entry := range attempt.Feedback.Entries {
			if !harnessSaw(entry) {
				continue
			}
			observed := RecordedObservation{ID: entry.ID, Kind: entry.Kind, Availability: entry.Availability, Assurance: entry.Assurance, Truncated: entry.Truncated}
			fmt.Fprintf(&b, "\nFeedback entry %s: %s, %s, assurance %s, shortened by the target: %s\n\n", entry.ID, entry.Kind, entry.Availability, entry.Assurance, yes(entry.Truncated))
			if entry.Availability == "available" {
				content, intact := feedbackContent(a.ReadContent, index, entry)
				if valid && intact {
					described := r.content(content)
					observed.Content = &described
					b.WriteString(shown(content))
					fact.Retained = append(fact.Retained, retainedPaths(index.Objects[entry.ID])...)
				} else {
					if entry.Artifact != nil {
						observed.Content = &RecordedContent{Digest: entry.Artifact.Digest, Bytes: entry.Artifact.SizeBytes, Omitted: "incomplete"}
					}
					b.WriteString("Its content was not retained completely.\n")
				}
			}
			fact.Observed = append(fact.Observed, observed)
		}
	}
	r.records[fact.Record] = b.String()
	r.facts.Attempts = append(r.facts.Attempts, fact)
	return nil
}
