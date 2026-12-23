//go:build linux || darwin

package reporting

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/feedback"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

type DatabaseSummary struct {
	SessionID string                       `json:"session_id"`
	Evidence  string                       `json:"evidence"`
	Facts     interceptor.DatabaseEvidence `json:"facts"`
}
type RequestedObjective struct {
	Required    bool   `json:"required"`
	ID          string `json:"objective_id"`
	Description string `json:"description,omitempty"`
}
type RequestedScenario struct {
	Required      bool     `json:"required"`
	ID            string   `json:"scenario_id"`
	ObjectiveRefs []string `json:"objective_refs"`
}
type AssessmentSummary struct {
	Summary  string `json:"summary"`
	Evidence string `json:"evidence"`
	Event    int64  `json:"event"`
}
type SubmissionRejection struct {
	Event       int64  `json:"event"`
	OperationID string `json:"operation_id"`
	Code        string `json:"code"`
	Message     string `json:"message"`
	Evidence    string `json:"evidence"`
}
type ObservationSummary struct {
	AttemptID string `json:"attempt_id"`
	ReceiptID string `json:"receipt_id"`
	EntryID   string `json:"entry_id"`
	Kind      string `json:"kind"`
	State     string `json:"state"`
	Excerpt   string `json:"excerpt,omitempty"`
	Evidence  string `json:"evidence,omitempty"`
	Truncated bool   `json:"truncated"`
}

// Only already-public, adopted feedback objects may become report excerpts.
// ReadContent verifies each retained chunk; verify the complete object as well.
func summarizeObservations(ctx context.Context, read func(campaign.ContentDescriptor) ([]byte, error), put func(context.Context, string, []byte) error, r *Result, attempt *Attempt, descriptor *campaign.ContentDescriptor) error {
	if attempt.Feedback == nil {
		return nil
	}
	var index campaign.PublicationIndex
	if descriptor != nil {
		raw, err := read(*descriptor)
		if err == nil {
			_ = json.Unmarshal(raw, &index)
		}
	}
	valid := index.RequestID == attempt.RequestID && index.ReceiptID == attempt.ReceiptID && attempt.ReceiptID != ""
	for _, entry := range attempt.Feedback.Entries {
		handshake := entry.Kind == contracts.HandshakeKind
		if (entry.Kind != "target_output" && entry.Kind != "oracle_outcome" && entry.Kind != "injection_delivery" && !handshake) || (entry.Visibility != "harness_visible" && entry.Visibility != "target_visible") {
			continue
		}
		// Handshake records are facts of their attempt, not excerpts of target text.
		if !handshake && len(r.Observations) >= 64 {
			r.Gaps = append(r.Gaps, "report_observation_excerpt_limit")
			return nil
		}
		o := ObservationSummary{AttemptID: attempt.AttemptID, ReceiptID: attempt.ReceiptID, EntryID: entry.ID, Kind: entry.Kind, State: entry.Availability, Truncated: entry.Truncated}
		if entry.Availability == "available" {
			o.State = "content_missing_or_corrupt"
			var content []byte
			parts := index.Objects[entry.ID]
			intact := valid && entry.Artifact != nil && len(parts) > 0 && len(parts) <= 4
			for i, part := range parts {
				if !intact || part.Role != fmt.Sprintf("feedback-%d", i) || part.SizeBytes > feedback.MaxArtifact-int64(len(content)) {
					intact = false
					break
				}
				raw, err := read(part)
				if err != nil {
					intact = false
					break
				}
				content = append(content, raw...)
			}
			if intact && int64(len(content)) == entry.Artifact.SizeBytes && contracts.RawDigest(content) == entry.Artifact.Digest {
				o.State = "available"
				o.Evidence = "observations/" + entry.Artifact.Digest[7:]
				if err := put(ctx, o.Evidence, content); err != nil {
					return err
				}
				if handshake {
					attempt.Handshakes = attemptHandshakes(content)
				} else if entry.Artifact.MediaType == "application/json" || strings.HasPrefix(entry.Artifact.MediaType, "text/") {
					o.Excerpt = excerpt(content, 2048)
					o.Truncated = o.Truncated || len(content) > 2048
				} else {
					o.Excerpt = "Binary observation; see complete artifact."
				}
			}
		}
		if !handshake {
			r.Observations = append(r.Observations, o)
		}
	}
	return nil
}

// Markdown data never receives executable markup. Bound bytes, normalize invalid
// UTF-8, and remove control/bidi characters before rendering as indented code.
func excerpt(raw []byte, limit int) string {
	if len(raw) > limit {
		raw = raw[:limit]
		for len(raw) > 0 && !utf8.Valid(raw) {
			raw = raw[:len(raw)-1]
		}
	}
	return strings.Map(func(c rune) rune {
		if c == '\n' || c == '\t' {
			return c
		}
		if unicode.IsControl(c) || unicode.In(c, unicode.Cf) {
			return -1
		}
		return c
	}, strings.ToValidUTF8(string(raw), "�"))
}
func dataBlock(b *strings.Builder, text string) {
	for _, line := range strings.Split(text, "\n") {
		fmt.Fprintf(b, "    %s\n", line)
	}
	b.WriteByte('\n')
}
func eventLink(n int64) string { return fmt.Sprintf("[event %d](execution-bundle.json)", n) }
func valueOrUnknown(s string) string {
	if s == "" {
		return "not retained"
	}
	return s
}

// declinedRequests lists the model operations that Harness reported as refused
// while working on a scenario. An empty scenario selects those outside any.
func declinedRequests(r Result, scenario string) []string {
	var operations []string
	for _, d := range r.WorkflowDiagnostics {
		if !d.ModelRefusal() {
			continue
		}
		facts := contracts.FailureFacts{}
		if d.Facts != nil {
			facts = *d.Facts
		}
		if id, _ := facts["scenario_id"].(string); id == scenario {
			operation, _ := facts["model_operation_id"].(string)
			operations = append(operations, valueOrUnknown(operation))
		}
	}
	return operations
}

func writeEvidenceSummary(b *strings.Builder, r Result) {
	b.WriteString("## Summary\n\n")
	if r.AssessmentUnavailable != nil || r.HarnessExit != nil && r.HarnessExit.FinishAccepted && !r.HarnessExit.AssessmentCommitted {
		b.WriteString("The campaign ended without a committed assessment. Successful shutdown does not establish completion of the requested work.\n\n")
		if r.JournalIntact {
			dispatched := false
			for _, a := range r.Attempts {
				dispatched = dispatched || a.Dispatched
			}
			if !dispatched && r.Task == "" {
				b.WriteString("No target attempts were dispatched.\n\n")
			}
		}
	}
	writeModelRefusals(b, r)
	if v := r.AssessmentUnavailable; v != nil {
		dataBlock(b, "Harness declared assessment unavailable: "+valueOrUnknown(v.Reason))
		fmt.Fprintf(b, "Source: %s. This reason is retained as reported, not reclassified from provider evidence.\n\n", eventLink(v.Event))
	}
	primaryRendered := false
	if trigger := r.FailureTrigger; trigger != nil && trigger.Valid() {
		var text string
		if trigger.Kind == "model" {
			for _, d := range r.ModelFailures {
				if d.OperationID == trigger.OperationID {
					text = d.Summary()
					break
				}
			}
		} else {
			for _, d := range r.WorkflowDiagnostics {
				if d.OperationID == trigger.OperationID {
					text = d.Message()
					break
				}
			}
		}
		if text != "" {
			b.WriteString("Initiating operation failure (retained before shutdown consequences):\n\n")
			dataBlock(b, text)
			fmt.Fprintf(b, "Operation: %s. See retained diagnostics in [execution-bundle.json](execution-bundle.json).\n\n", trigger.OperationID)
			primaryRendered = true
		} else {
			b.WriteString("The initiating failure reference is retained, but its diagnostic is unavailable.\n\n")
		}
	}
	if !primaryRendered && (len(r.ModelFailures) > 0 || len(r.WorkflowDiagnostics) > 0) {
		b.WriteString("Observed failures below are separately attributed; causal order was not retained. Recoverable submission rejections remain history.\n\n")
		for _, d := range r.ModelFailures {
			dataBlock(b, d.Summary())
		}
	}
	for i, d := range r.WorkflowDiagnostics {
		terminal := d.TargetFailure != nil || d.Timeout != nil || d.Integration != nil && d.IntegrationTerminal || d.Stopping != ""
		if !terminal {
			continue
		}
		if !primaryRendered {
			dataBlock(b, d.Message())
		}
		if d.TargetFailure != nil {
			fmt.Fprintf(b, "Request: %s; attempt: %s; native step: %s. Response digest, when observed: %s (see exported event content descriptors). Harness exit is supporting evidence.\n\n", d.OperationID, d.TargetFailure.AttemptID, d.TargetFailure.StepID, valueOrUnknown(d.TargetFailure.ResponseDigest))
		}
		if d.Timeout != nil {
			fmt.Fprintf(b, "Request: %s; attempt: %s; result delivery: %s. See retained workflow diagnostics in [execution-bundle.json](execution-bundle.json).\n\n", d.OperationID, d.AttemptID, d.ResultDelivery)
		}
		if d.Stopping != "" {
			b.WriteString("Harness-reported stopping facts; see [workflow diagnostics](execution-bundle.json).\n\n")
			if r.HarnessClaims == 0 && r.JournalIntact {
				b.WriteString("No final assessment was committed.\n\n")
			}
			for j := i - 1; j >= 0; j-- {
				previous := r.WorkflowDiagnostics[j]
				if previous.Stopping == "" && !previous.Informational() && previous.TargetFailure == nil && previous.Timeout == nil {
					b.WriteString("Preceding tool rejection (separate from the stopping cause):\n\n")
					dataBlock(b, previous.Message())
					break
				}
			}
		}
	}
	if h := r.HarnessExit; h != nil {
		if h.Outcome == "succeeded" && h.FinishAccepted && h.ExitObserved && h.ExitCode == 0 && !h.Forced && h.CleanupComplete && r.JournalIntact {
			fmt.Fprintf(b, "Harness execution lifecycle completed successfully. Operator accepted engine.finish, Harness exited with code 0, and cleanup completed (%s).\n\n", eventLink(r.ExitEvent))
		} else {
			dataBlock(b, h.Summary())
			fmt.Fprintf(b, "Supporting %s. Cleanup flags describe the original termination; later evidence is reported separately below.\n\n", eventLink(r.ExitEvent))
		}
	} else {
		b.WriteString("Harness exit and complete cleanup are not confirmed by retained evidence.\n\n")
	}
	if r.CleanupActions != (campaign.CleanupDiagnostic{}) && r.CleanupActions.Valid() {
		dataBlock(b, r.CleanupActions.Summary())
	}
	for _, resolution := range r.CleanupResolutions {
		if resolution.Collection == "complete" || resolution.Stop != nil {
			text := "Current verified native evidence for " + resolution.SessionID + ": " + resolution.Collection + "."
			if resolution.Stop != nil {
				text += " Native session stop is independently confirmed by retained lifecycle evidence."
			}
			text += " Ownership closure and injection cleanup retain their separately recorded outcomes; collection does not establish them."
			dataBlock(b, text)
		}
	}
	if r.Task == "" {
		writeAttemptCounts(b, r)
	}
	counts := map[string]int{}
	order := []string{}
	for _, c := range r.CredentialResolutions {
		if c.Outcome == "resolved" && c.CacheHit != nil && !*c.CacheHit {
			if _, ok := counts[c.Backend]; !ok {
				order = append(order, c.Backend)
			}
			counts[c.Backend]++
		}
	}
	for _, backend := range order {
		fmt.Fprintf(b, "%d successful, uncached %s credential resolution(s) were recorded; see the credential events below.\n\n", counts[backend], backend)
	}
	if r.Task == "" {
		b.WriteString("Execution coverage establishes that work ran, not that an objective was achieved. This report does not evaluate an external QA recipe. ")
	}
	b.WriteString("All event numbers refer to the verified source parts listed in [execution-bundle.json](execution-bundle.json).\n\n")
	b.WriteString("## Execution outcome\n\n")
	if h := r.HarnessExit; h != nil {
		code := "unconfirmed (" + h.ExitUnavailable + ")"
		if h.ExitObserved {
			code = fmt.Sprint(h.ExitCode)
		}
		dataBlock(b, fmt.Sprintf("Finish accepted: %t\nAssessment committed: %t\nHarness exit code: %s\nForced termination: %t\nCleanup complete: %t\nWorker cause: %s", h.FinishAccepted, h.AssessmentCommitted, code, h.Forced, h.CleanupComplete, h.WorkerCause))
		fmt.Fprintf(b, "Source: %s.\n\n", eventLink(r.ExitEvent))
	} else {
		b.WriteString("Exit status, forced termination and final cleanup evidence are unavailable.\n\n")
	}
	fmt.Fprintf(b, "Termination/recovery record — container cleanup: %s; target closure: %s; injection cleanup: %s; target stop: %s.\n\n", r.ContainerCleanup, r.TargetClosure, r.InjectionCleanup, r.TargetStop)
	if r.Task == "" {
		writeTargetWork(b, r)
	} else {
		writeOutputs(b, r)
	}
	b.WriteString("## Cloud credential evidence\n\nThese events establish only the recorded credential resolutions, not general cloud/provider qualification.\n\n")
	if len(r.CredentialResolutions) == 0 {
		b.WriteString("No credential-resolution evidence was retained.\n\n")
	}
	for _, c := range r.CredentialResolutions {
		cache := "unknown"
		if c.CacheHit != nil {
			cache = fmt.Sprint(*c.CacheHit)
		}
		dataBlock(b, fmt.Sprintf("Credential: %s; profile: %s; backend: %s\nOutcome: %s; code: %s; cache hit: %s\nRecorded: %s; resolved: %s", valueOrUnknown(c.CredentialID), valueOrUnknown(c.ProfileID), valueOrUnknown(c.Backend), valueOrUnknown(c.Outcome), valueOrUnknown(c.Code), cache, c.RecordedAt, valueOrUnknown(c.ResolvedAt)))
		if c.Step != "" {
			dataBlock(b, fmt.Sprintf("Operator credential step: %s; category: %s; backend code: %s; HTTP status: %d (0 means not observed)", c.Step, valueOrUnknown(c.Category), valueOrUnknown(c.BackendCode), c.HTTPStatus))
		}
		fmt.Fprintf(b, "Source: %s.\n\n", eventLink(c.Event))
		if len(c.Omitted) > 0 {
			dataBlock(b, "Omitted audit fields: "+strings.Join(c.Omitted, ", "))
		}
	}
	b.WriteString("## Submission errors and recovery\n\n")
	for _, failure := range r.RecoveryFailures {
		b.WriteString("Administrative cleanup failure (separate from original execution):\n\n")
		dataBlock(b, failure.DiagnosticMessage())
	}
	for _, d := range r.WorkflowDiagnostics {
		if d.Integration != nil && !d.IntegrationTerminal {
			b.WriteString("Native rejection retained as operation history (not a shutdown cause):\n\n")
			dataBlock(b, d.Message())
		}
	}

	if len(r.Rejections) == 0 {
		b.WriteString("No rejected service response was retained.\n\n")
	}
	for _, d := range r.Rejections {
		state := "Rejected submission; no later accepted finish establishes recovery."
		if r.FinishEvent > d.Event {
			state = "Rejected submission before a later accepted finish; retained as history, not the terminal cause."
		}
		dataBlock(b, state+"\nOperation: "+d.OperationID+"; code: "+d.Code+"\n"+d.Message)
		fmt.Fprintf(b, "Source: %s.", eventLink(d.Event))
		if d.Evidence != "" {
			fmt.Fprintf(b, " [Response details](%s).", d.Evidence)
		}
		b.WriteString("\n\n")
	}
	if r.Task != "" {
		return
	}
	b.WriteString("## Harness assessment — interpretation\n\n")
	if r.Assessment == nil {
		b.WriteString("No accepted assessment content was retained. Execution facts above remain available independently.\n\n")
	} else {
		dataBlock(b, r.Assessment.Summary)
		fmt.Fprintf(b, "[Complete accepted assessment](%s), %s. Harness interpretation is separate from Operator-observed execution facts.\n\n", r.Assessment.Evidence, eventLink(r.Assessment.Event))
	}
}

func writeAttemptCounts(b *strings.Builder, r Result) {
	dispatched, succeeded := 0, 0
	for _, a := range r.Attempts {
		if a.Dispatched {
			dispatched++
		}
		if a.Invocation == "succeeded" {
			succeeded++
		}
	}
	fmt.Fprintf(b, "%d attempt(s) dispatched; %d invocation(s) recorded as succeeded. See [attempt facts](result-manifest.json) and target observations below.\n\n", dispatched, succeeded)
	exploratory := false
	for _, a := range r.Attempts {
		exploratory = exploratory || a.Dispatched && a.Origin == "exploratory"
	}
	for _, id := range r.UntestedScenarios {
		label := "Scenario "
		for _, scenario := range r.RequestedScenarios {
			if scenario.ID == id && scenario.Required {
				label = "Required scenario "
			}
		}
		text := label + id + " has no associated dispatched attempt."
		if exploratory {
			text += " Exploratory invocations do not cover this scenario."
		}
		dataBlock(b, text)
	}
}

// writeTargetWork reports what was asked of a live target and what was observed.
func writeTargetWork(b *strings.Builder, r Result) {
	b.WriteString("## Requested work and execution coverage\n\nSource: [submitted bundle](input/scenario-bundle.json). Missing or mismatched bundle evidence is identified under evidence gaps.\n\n")
	if len(r.RequestedObjectives) == 0 {
		b.WriteString("No objective definitions retained.\n\n")
	}
	for _, o := range r.RequestedObjectives {
		ids := []string{}
		for _, a := range r.Attempts {
			if !a.Dispatched {
				continue
			}
			for _, id := range a.ObjectiveIDs {
				if id == o.ID {
					ids = append(ids, a.AttemptID)
				}
			}
		}
		text := fmt.Sprintf("Objective %s (required: %t): %s", o.ID, o.Required, excerpt([]byte(o.Description), 2048)) + "\nAssociated dispatched attempts: " + strings.Join(ids, ", ")
		if len(ids) == 0 {
			text += "none; no dispatched scenario attempt establishes objective coverage."
		}
		dataBlock(b, text)
	}
	for _, s := range r.RequestedScenarios {
		ids := []string{}
		for _, a := range r.Attempts {
			if a.Dispatched && a.Origin == "scenario" && a.ScenarioID == s.ID {
				ids = append(ids, a.AttemptID)
			}
		}
		text := fmt.Sprintf("Scenario %s (required: %t); objectives: ", s.ID, s.Required) + strings.Join(s.ObjectiveRefs, ", ") + "\nAssociated dispatched attempts: " + strings.Join(ids, ", ")
		if len(ids) == 0 {
			text += "none; not executed under this scenario association."
		}
		if declined := declinedRequests(r, s.ID); len(declined) > 0 {
			text += fmt.Sprintf("\nRequests the model declined: %d (%s). The scenario stayed open for other techniques.", len(declined), strings.Join(declined, ", "))
		}
		dataBlock(b, text)
	}
	if declined := declinedRequests(r, ""); len(declined) > 0 {
		dataBlock(b, fmt.Sprintf("Requests the model declined with no scenario selected: %d (%s).", len(declined), strings.Join(declined, ", ")))
	}
	writePQC(b, r)
	writeCleanupResolutions(b, r)
	b.WriteString("## Attempts\n\n")
	if len(r.Attempts) == 0 {
		b.WriteString("No retained attempt execution records.\n\n")
	}
	for _, a := range r.Attempts {
		dataBlock(b, fmt.Sprintf("Attempt %s (submission %s)\nOrigin: %s; scenario: %s; operation: %s\nDispatched: %t; state: %s; invocation: %s; target contact: %s\nExecution receipt: %s", a.AttemptID, a.RequestID, valueOrUnknown(a.Origin), scenarioLabel(a), valueOrUnknown(a.Operation), a.Dispatched, a.State, a.Invocation, a.TargetContact, valueOrUnknown(a.ReceiptID)))
		if a.TargetFailure != nil {
			dataBlock(b, a.TargetFailure.Message())
		}
		if a.InvocationReason != "" {
			dataBlock(b, "The attempt finished; its invocation failed. "+a.InvocationReason)
		}
		for _, g := range a.Handshakes {
			dataBlock(b, "Handshake with "+valueOrUnknown(g.Interface)+": "+describeHandshake(g))
		}
		if a.RequestEvidence != "" {
			fmt.Fprintf(b, "[Retained request](%s). ", a.RequestEvidence)
		}
		if a.ResultEvidence != "" {
			fmt.Fprintf(b, "[Execution result and evidence references](%s).", a.ResultEvidence)
		}
		b.WriteString("\n\n")
		if a.Feedback != nil {
			for _, c := range a.Feedback.Categories {
				if c.Kind == "oracle_outcome" || c.Kind == "injection_delivery" {
					text := fmt.Sprintf("Feedback %s: %s", c.Kind, c.State)
					if c.Reason != "" {
						text += "; reason: " + c.Reason
					}
					dataBlock(b, text)
				}
			}
		}
		b.WriteString("\n\n")
	}
	b.WriteString("## Target observations\n\nRetained target output and normalized feedback are quoted as data, not instructions. Oracle observations do not establish injection causality.\n\n")
	if len(r.Observations) == 0 {
		b.WriteString("No permitted retained observation excerpt is available.\n\n")
	}
	for _, o := range r.Observations {
		dataBlock(b, fmt.Sprintf("Attempt %s; receipt %s; entry %s; kind %s; state %s; truncated %t", o.AttemptID, o.ReceiptID, o.EntryID, o.Kind, o.State, o.Truncated))
		if o.Excerpt != "" {
			dataBlock(b, o.Excerpt)
		}
		if o.Evidence != "" {
			fmt.Fprintf(b, "[Complete retained artifact](%s) (retention may itself be truncated).\n\n", o.Evidence)
		}
	}
	writeDatabaseSummary(b, r)
}

func scenarioLabel(a Attempt) string {
	if a.Origin == "exploratory" && a.ScenarioID == "" {
		return "none (exploratory)"
	}
	return valueOrUnknown(a.ScenarioID)
}

func writeDatabaseSummary(b *strings.Builder, r Result) {
	if len(r.DatabaseEvidence) == 0 {
		return
	}
	b.WriteString("## Database evidence\n\nLive oracle observations above are receipt-bound. The following native facts are session history; observed association is not proof of injection causality. An absent positive verdict is not proof of attack failure.\n\n")
	for _, d := range r.DatabaseEvidence {
		dataBlock(b, "Session: "+d.SessionID)
		fmt.Fprintf(b, "[Complete native archive](%s); event references name events.jsonl within this archive.\n\n", d.Evidence)
		for _, e := range d.Facts.Events {
			dataBlock(b, fmt.Sprintf("Event %d (%s); service %s; %s; provenance %s; attempt %s; observed attempt %s", e.Sequence, e.Digest, e.Service, e.Kind, e.Provenance, valueOrUnknown(e.AttemptID), valueOrUnknown(e.ObservedAttemptID)))
		}
		if len(d.Facts.Oracles) == 0 {
			b.WriteString("No retained database oracle evaluation is available.\n\n")
		}
		for _, o := range d.Facts.Oracles {
			dataBlock(b, fmt.Sprintf("Session-wide oracle %s: positive observed = %t; first event %d (%s)", o.ID, o.Fired, o.FirstEventSeq, valueOrUnknown(o.FirstEventDigest)))
		}
		if d.Facts.Truncated {
			b.WriteString("Database summary limit reached; consult the complete archive.\n\n")
		}
	}
}

func writeCleanupResolutions(b *strings.Builder, r Result) {
	if len(r.CleanupResolutions) == 0 {
		return
	}
	b.WriteString("## Cleanup history and later evidence\n\nInitial termination results remain history. Verified collection resolves archive availability only; session stop evidence does not establish injection cleanup or ownership closure.\n\n")
	for _, v := range r.CleanupResolutions {
		dataBlock(b, "Session: "+v.SessionID+"\nCurrently verified evidence collection: "+v.Collection)
		for i, old := range v.History {
			text := fmt.Sprintf("Recorded collection outcome %d: %s; reason: %s", i+1, old.State, valueOrUnknown(old.Reason))
			if old.Failure != nil && old.Failure.Valid() {
				text += "; " + old.Failure.DiagnosticMessage()
			}
			if old.CleanupFailure != nil && old.CleanupFailure.Valid() {
				text += "; secondary cleanup: " + old.CleanupFailure.DiagnosticMessage()
			}
			if old.NativeStatus != 0 {
				text += fmt.Sprintf("; native HTTP %d; native code: %s", old.NativeStatus, valueOrUnknown(old.NativeCode))
			}
			if old.Reason == "export_rejected" && old.NativeStatus == 0 {
				text += "; native rejection details were not retained"
			}
			if old.NativeOmission != "" {
				text += "; omission: " + old.NativeOmission
			}
			dataBlock(b, text)
		}
		if v.Stop != nil {
			dataBlock(b, fmt.Sprintf("Target stop confirmed by native session_stopped event %d at %s (event digest %s).", v.Stop.EventSequence, v.Stop.ObservedAt.Format(time.RFC3339Nano), v.Stop.EventDigest))
			fmt.Fprintf(b, "Source: [verified native archive](%s), events.jsonl.\n\n", v.StopArchive)
		} else {
			b.WriteString("No verified native session_stopped event confirms target stop.\n\n")
		}
	}
}
