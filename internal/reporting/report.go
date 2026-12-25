//go:build linux || darwin

// Package reporting derives immutable local facts without contacting execution
// services. Native/harness data remain source observations or claims, not verdicts.
package reporting

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/feedback"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/modelprovider"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/nativerecovery"
)

const Version = "operator.dev/result-manifest/v1alpha1"

type Receipt struct {
	APIVersion       string `json:"api_version"`
	CampaignID       string `json:"campaign_id"`
	GenerationDigest string `json:"generation_digest"`
	ResultDigest     string `json:"result_manifest_digest"`
	Complete         bool   `json:"journal_intact"`
}
type Attempt struct {
	TargetFailure   *campaign.TargetFailure `json:"target_failure,omitempty"`
	RequestID       string                  `json:"request_id"`
	AttemptID       string                  `json:"attempt_id"`
	Index           int64                   `json:"attempt_index"`
	Revision        int64                   `json:"run_revision"`
	State           string                  `json:"state"`
	Dispatched      bool                    `json:"dispatched"`
	Origin          string                  `json:"origin,omitempty"`
	Operation       string                  `json:"operation_id,omitempty"`
	ReceiptID       string                  `json:"receipt_id,omitempty"`
	RequestEvidence string                  `json:"request_evidence,omitempty"`
	ResultEvidence  string                  `json:"result_evidence,omitempty"`
	ScenarioID      string                  `json:"scenario_id,omitempty"`
	ObjectiveIDs    []string                `json:"objective_ids"`
	TargetContact   string                  `json:"target_contact"`
	Invocation      string                  `json:"invocation_state"`
	Cleanup         string                  `json:"cleanup_state"`
	Feedback        *feedback.Manifest      `json:"feedback,omitempty"`
	// InvocationReason says why a finished attempt's invocation failed.
	InvocationReason string                       `json:"invocation_reason,omitempty"`
	Handshakes       []interceptor.HandshakeGroup `json:"handshakes,omitempty"`
}
type ModelRequestMeasurement struct {
	Reservation *contracts.ModelReservation `json:"reservation,omitempty"`
	Event       int64                       `json:"event"`
	OperationID string                      `json:"operation_id"`
	Sizes       contracts.ModelRequestSizes `json:"request_sizes"`
	Limits      *contracts.ContextLimits    `json:"context_limits,omitempty"`
}
type ModelContextUsage struct {
	Event       int64                   `json:"event"`
	OperationID string                  `json:"operation_id"`
	Budget      contracts.ContextBudget `json:"context_budget"`
}
type CleanupResolution struct {
	SessionID   string                           `json:"session_id"`
	Collection  string                           `json:"collection_state"`
	History     []campaign.EvidenceOutcome       `json:"collection_history"`
	Stop        *interceptor.SessionStopEvidence `json:"target_stop_evidence,omitempty"`
	StopArchive string                           `json:"target_stop_archive,omitempty"`
}
type Result struct {
	ModelRefusals         []ModelRefusal                  `json:"model_refusals,omitempty"`
	AssessmentUnavailable *UnavailableAssessment          `json:"assessment_unavailable,omitempty"`
	RecoveryFailures      []diagnostictext.Failure        `json:"recovery_failures,omitempty"`
	CleanupActions        campaign.CleanupDiagnostic      `json:"cleanup_actions,omitempty,omitzero"`
	FailureTrigger        *campaign.FailureTrigger        `json:"failure_trigger,omitempty"`
	CleanupResolutions    []CleanupResolution             `json:"cleanup_resolutions,omitempty"`
	ModelRequests         []ModelRequestMeasurement       `json:"model_request_sizes,omitempty"`
	ModelContexts         []ModelContextUsage             `json:"model_context_usage,omitempty"`
	DatabaseEvidence      []DatabaseSummary               `json:"database_evidence,omitempty"`
	RequestedObjectives   []RequestedObjective            `json:"requested_objectives"`
	RequestedScenarios    []RequestedScenario             `json:"requested_scenarios"`
	Observations          []ObservationSummary            `json:"observations"`
	Assessment            *AssessmentSummary              `json:"assessment,omitempty"`
	Rejections            []SubmissionRejection           `json:"submission_rejections"`
	ExitEvent             int64                           `json:"exit_event,omitempty"`
	FinishEvent           int64                           `json:"finish_event,omitempty"`
	CredentialResolutions []CredentialResolution          `json:"credential_resolutions"`
	HarnessExit           *campaign.HarnessExit           `json:"harness_exit,omitempty"`
	ConclusionRejections  []campaign.ConclusionDiagnostic `json:"conclusion_rejections,omitempty"`
	WorkflowDiagnostics   []campaign.WorkflowDiagnostic   `json:"workflow_diagnostics,omitempty"`
	ModelFailures         []modelprovider.Diagnostic      `json:"model_failures,omitempty"`
	RecoveredModelErrors  []modelprovider.Diagnostic      `json:"recovered_model_errors,omitempty"`
	APIVersion            string                          `json:"api_version"`
	CampaignID            string                          `json:"campaign_id"`
	Mode                  string                          `json:"mode"`
	Collection            string                          `json:"collection,omitempty"`
	Task                  string                          `json:"task,omitempty"`
	SourceDigest          string                          `json:"source_digest,omitempty"`
	Outputs               []Output                        `json:"outputs,omitempty"`
	OutputGaps            []string                        `json:"output_gaps,omitempty"`
	PQC                   *PQCReport                      `json:"pqc,omitempty"`
	ManifestDigest        string                          `json:"run_manifest_digest"`
	ExecutionBundleDigest string                          `json:"execution_bundle_digest"`
	EvidenceSetDigest     string                          `json:"target_evidence_set_digest"`
	JournalIntact         bool                            `json:"journal_intact"`
	VerifiedEvents        int64                           `json:"verified_events"`
	Execution             string                          `json:"execution_state"`
	ContainerCleanup      string                          `json:"container_cleanup"`
	TargetClosure         string                          `json:"target_closure"`
	InjectionCleanup      string                          `json:"injection_cleanup"`
	TargetStop            string                          `json:"target_stop"`
	TargetAdapter         string                          `json:"target_adapter"`
	NativeProfile         string                          `json:"native_feedback_profile"`
	Assurance             string                          `json:"evidence_assurance"`
	Attempts              []Attempt                       `json:"attempts"`
	UntestedScenarios     []string                        `json:"untested_scenarios"`
	UntestedObjectives    []string                        `json:"untested_objectives"`
	Coverage              string                          `json:"coverage_state"`
	Usage                 map[string]int64                `json:"cumulative_usage"`
	HarnessClaims         int64                           `json:"harness_claim_records"`
	OracleVerdict         string                          `json:"oracle_verdict"`
	Gaps                  []string                        `json:"gaps"`
	UnknownOperations     []string                        `json:"unknown_operations"`
	Termination           *campaign.TerminationOutcome    `json:"termination,omitempty"`
	RecoveryDigest        string                          `json:"cleanup_audit_digest,omitempty"`
	TerminationDigest     string                          `json:"termination_record_digest,omitempty"`
	UntestedOperations    []string                        `json:"untested_operation_ids"`
	Routes                []RouteCoverage                 `json:"injection_routes"`
}
type sourceContent struct {
	Role       string `json:"role"`
	Bytes      int64  `json:"size_bytes"`
	Digest     string `json:"digest"`
	Path       string `json:"path,omitempty"`
	Visibility string `json:"visibility"`
}
type sourceEvent struct {
	Sequence     int64           `json:"sequence"`
	Revision     int64           `json:"run_revision"`
	Kind         string          `json:"kind"`
	RecordedAt   string          `json:"recorded_at"`
	SourceDigest string          `json:"source_event_digest"`
	Metadata     json.RawMessage `json:"metadata"`
	Content      []sourceContent `json:"content"`
}

// Generate takes the campaign lock until reporting/export ends. The manifest is
// the publication marker. Export to an existing directory is always refused.
func Generate(ctx context.Context, root, id, output string) (Receipt, error) {
	var receipt Receipt
	if output != "" {
		var e error
		output, e = filepath.Abs(output)
		if e != nil {
			return receipt, e
		}
		state, e := filepath.EvalSymlinks(root)
		if e != nil {
			return receipt, e
		}
		parent, e := filepath.EvalSymlinks(filepath.Dir(output))
		if e != nil {
			return receipt, e
		}
		output = filepath.Join(parent, filepath.Base(output))
		rel, e := filepath.Rel(state, output)
		if e != nil || rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..") {
			return receipt, campaign.ErrInvalid
		}
		if _, e = os.Lstat(output); !errors.Is(e, os.ErrNotExist) {
			return receipt, campaign.ErrInvalid
		}
	}
	a, e := campaign.OpenNativeRecovery(root, id)
	if e != nil {
		return receipt, e
	}
	defer a.Close()
	files, e := a.NewDerived()
	if e != nil {
		return receipt, e
	}
	defer files.Close()
	result := Result{APIVersion: Version, CampaignID: id, Execution: "unknown", ContainerCleanup: "unconfirmed", TargetClosure: "unconfirmed", InjectionCleanup: "unconfirmed", TargetStop: "unconfirmed", Assurance: "retained-observations-only", Attempts: []Attempt{}, UntestedObjectives: []string{}, Coverage: "unknown", Usage: map[string]int64{}, OracleVerdict: "unknown", Gaps: []string{}}
	attempts := map[string]Attempt{}
	publications := map[string]*campaign.ContentDescriptor{}
	objectives := map[string]bool{}
	scenarios := map[string][]string{}
	scenarioTested := map[string]bool{}
	bundleRetained := false
	var bundleDigest string
	var routeFacts routeCoverage
	var pqcEvidence pqcFacts
	var task taskFacts
	launchInputsRetained := false
	tested := map[string]bool{}
	var batch bytes.Buffer
	parts := []campaign.DerivedFile{}
	var writeErr error
	flush := func() error {
		if batch.Len() == 0 {
			return nil
		}
		raw := batch.Bytes()
		name := fmt.Sprintf("events/%06d.jsonl", len(parts)+1)
		if e := files.Put(ctx, name, raw); e != nil {
			return e
		}
		parts = append(parts, campaign.DerivedFile{Path: name, Bytes: int64(len(raw)), Digest: contracts.RawDigest(raw)})
		batch.Reset()
		return nil
	}
	modelReservations := map[string]int64{}
	var legacyModel modelInteraction
	inspect, scanErr := a.Inspect(ctx, func(event campaign.Event) (projectionErr error) {
		defer func() {
			if projectionErr != nil {
				writeErr = projectionErr
			}
		}()
		if event.Sequence > 100000 {
			writeErr = campaign.ErrQuota
			return writeErr
		}
		raw, _ := json.Marshal(event)
		sourceDigest, e := contracts.CanonicalDigest(raw, campaign.MaxEventBytes)
		if e != nil {
			return e
		}
		projected := sourceEvent{Sequence: event.Sequence, Revision: event.RunRevision, Kind: event.Kind, RecordedAt: event.RecordedAt, SourceDigest: sourceDigest, Metadata: json.RawMessage(`{}`), Content: []sourceContent{}}
		metadata := map[string]json.RawMessage{}
		_ = json.Unmarshal(event.Metadata, &metadata)
		if event.Kind == "campaign.launch-inputs-retained" {
			launchInputsRetained = true
		}
		if event.Kind == "http.dispatch-intent" {
			var id string
			if json.Unmarshal(metadata["operation_id"], &id) != nil || routeFacts.operations == nil {
				return campaign.ErrCorrupt
			}
			routeFacts.operations[id] = true
		}
		if _, ok := metadata["native_step"]; ok {
			if e := routeFacts.step(a, event); e != nil {
				return e
			}
		}
		keep := map[string]json.RawMessage{}
		for _, key := range []string{"operation_id", "attempt_index_high_watermark", "attempt_admissions", "snapshot_admissions", "snapshot_bytes", "model_turns", "model_tokens", "actual_tokens", "finish_reason", "conclusion_state", "assessment_state", "unavailable", "finalization_status", "assertion_origin", "record_kind", "receipt_id", "part_index", "parts", "digest", "size_bytes"} {
			if value, ok := metadata[key]; ok {
				keep[key] = value
			}
		}
		if event.Kind == "evidence.collection-result" {
			var v campaign.EvidenceOutcome
			if json.Unmarshal(event.Metadata, &v) == nil && v.ValidDiagnostic() {
				for _, key := range []string{"session_id", "state", "reason", "native_http_status", "native_code", "native_detail_omission", "failure", "cleanup_failure", "archive_digest", "local_max_bytes", "native_max_bytes", "recorded"} {
					if value, ok := metadata[key]; ok {
						keep[key] = value
					}
				}
			}
		}
		if event.Kind == "interceptor.compatibility" {
			var expected, actual, at string
			if json.Unmarshal(metadata["expected"], &expected) == nil && json.Unmarshal(metadata["actual"], &actual) == nil && interceptor.ValidContractVersion(expected) && actual == expected && json.Unmarshal(metadata["checked_at"], &at) == nil {
				if _, err := time.Parse(time.RFC3339Nano, at); err == nil {
					for _, key := range []string{"expected", "actual", "checked_at"} {
						keep[key] = metadata[key]
					}
					var wantHash, gotHash string
					if json.Unmarshal(metadata["expected_sha256"], &wantHash) == nil && json.Unmarshal(metadata["actual_sha256"], &gotHash) == nil && interceptor.ValidContractSHA256(wantHash) && gotHash == wantHash {
						keep["expected_sha256"], keep["actual_sha256"] = metadata["expected_sha256"], metadata["actual_sha256"]
					}
				}
			}
		}
		if event.Kind == "model.exchange" || event.Kind == "workflow.diagnostic" || event.Kind == "launch.terminal" {
			var trigger campaign.FailureTrigger
			if json.Unmarshal(metadata["failure_trigger"], &trigger) == nil && trigger.Valid() {
				keep["failure_trigger"], _ = json.Marshal(trigger)
				if result.FailureTrigger == nil {
					result.FailureTrigger = &trigger
				}
			}
		}
		if event.Kind == "credential.resolution" {
			audit, fields := projectCredential(event.Sequence, event.RecordedAt, metadata)
			result.CredentialResolutions = append(result.CredentialResolutions, audit)
			keep = fields
		}
		if event.Kind == "launch.exit" {
			var h campaign.HarnessExit
			if json.Unmarshal(event.Metadata, &h) == nil && h.Valid() {
				result.HarnessExit = &h
				result.ExitEvent = event.Sequence
				keep["harness_exit"], _ = json.Marshal(h)
			}
		}
		if event.Kind == "launch.terminal" {
			var cleanup campaign.CleanupDiagnostic
			if json.Unmarshal(metadata["cleanup_actions"], &cleanup) == nil && cleanup.Valid() {
				keep["cleanup_actions"], _ = json.Marshal(cleanup)
				result.CleanupActions = cleanup
			}
			var h campaign.HarnessExit
			if json.Unmarshal(metadata["harness_exit"], &h) == nil && h.Valid() {
				result.HarnessExit = &h
				result.ExitEvent = event.Sequence
				keep["harness_exit"], _ = json.Marshal(h)
			}
		}
		if event.Kind == "workflow.diagnostic" {
			if selections := campaign.DecodeObservationSelections(metadata["observation_selections"]); len(selections) > 0 {
				keep["observation_selections"], _ = json.Marshal(selections)
			}
			if d := campaign.DecodeWorkflowDiagnostic(metadata["diagnostic"]); d != nil {
				keep["diagnostic"], _ = json.Marshal(d)
				if d.Reason != "observation_selection" {
					result.WorkflowDiagnostics = append(result.WorkflowDiagnostics, *d)
				}
				if d.Stage == "arguments" && d.Stopping == "" && len(result.Rejections) < 128 {
					result.Rejections = append(result.Rejections, SubmissionRejection{Event: event.Sequence, OperationID: d.OperationID, Code: "INVALID_ARGUMENTS", Message: d.Message()})
				}
			}
		}
		if event.Kind == "conclusion.rejected" || (event.Kind == "launch.terminal" && len(result.ConclusionRejections) == 0) {
			if d := campaign.DecodeConclusionDiagnostic(metadata["diagnostic"]); d != nil {
				keep["diagnostic"], _ = json.Marshal(d)
				result.ConclusionRejections = append(result.ConclusionRejections, *d)
			}
		}
		if event.Kind == "model.intent" || event.Kind == "model.exchange" || event.Kind == "model.usage" {
			if sizes := contracts.DecodeModelRequestSizes(metadata["request_sizes"]); sizes != nil {
				var op string
				if json.Unmarshal(metadata["operation_id"], &op) == nil && safeContextOperation(op) {
					keep["request_sizes"], _ = json.Marshal(sizes)
					limits := contracts.DecodeContextLimits(metadata["context_limits"])
					if limits != nil {
						keep["context_limits"], _ = json.Marshal(limits)
					}
					var reservation *contracts.ModelReservation
					if limits != nil {
						reservation = contracts.DecodeModelReservation(metadata["reservation"], limits.MaximumPromptTokens)
					}
					result.ModelRequests = append(result.ModelRequests, ModelRequestMeasurement{Reservation: reservation, Event: event.Sequence, OperationID: op, Sizes: *sizes, Limits: limits})
				}
			}
			if limits := contracts.DecodeContextLimits(metadata["context_limits"]); limits != nil {
				if reservation := contracts.DecodeModelReservation(metadata["reservation"], limits.MaximumPromptTokens); reservation != nil {
					keep["reservation"], _ = json.Marshal(reservation)
					keep["context_limits"], _ = json.Marshal(limits)
				}
			}
			if budget := contracts.DecodeContextBudget(metadata["context_budget"]); budget != nil {
				var op string
				if json.Unmarshal(metadata["operation_id"], &op) == nil && safeContextOperation(op) {
					keep["context_budget"], _ = json.Marshal(budget)
					result.ModelContexts = append(result.ModelContexts, ModelContextUsage{event.Sequence, op, *budget})
				}
			}
			var usage contracts.ModelMetrics
			if json.Unmarshal(metadata["validated_usage"], &usage) == nil && usage.Known && usage.InputTokens >= 0 && usage.OutputTokens >= 0 && usage.OutputTokens <= contracts.MaxSafeInteger && usage.InputTokens <= contracts.MaxSafeInteger-usage.OutputTokens && usage.TotalTokens == usage.InputTokens+usage.OutputTokens {
				keep["validated_usage"], _ = json.Marshal(map[string]int64{"input_tokens": usage.InputTokens, "output_tokens": usage.OutputTokens, "total_tokens": usage.TotalTokens})
			}
			for _, key := range []string{"reserved_tokens", "elapsed_ms", "actual_tokens", "budget_overrun_tokens", "reservation_exceeded_tokens"} {
				var n int64
				if json.Unmarshal(metadata[key], &n) == nil && n >= 0 && n <= contracts.MaxSafeInteger {
					keep[key] = metadata[key]
				}
			}
			var outcome string
			if json.Unmarshal(metadata["outcome"], &outcome) == nil {
				switch outcome {
				case "response", "unknown", "invalid-response", "http-rejected":
					keep["outcome"] = metadata["outcome"]
				}
			}
			if d := modelprovider.DecodeDiagnostic(metadata["diagnostic"]); d != nil {
				keep["diagnostic"], _ = json.Marshal(d)
				result.ModelFailures = append(result.ModelFailures, *d)
			}
			if d := modelprovider.DecodeDiagnostic(metadata["recovered_diagnostic"]); d != nil {
				keep["recovered_diagnostic"], _ = json.Marshal(d)
				result.RecoveredModelErrors = append(result.RecoveredModelErrors, *d)
			}
			var op string
			_ = json.Unmarshal(metadata["operation_id"], &op)
			var charge int64
			if json.Unmarshal(metadata["model_tokens"], &charge) == nil && charge >= 0 && charge <= contracts.MaxSafeInteger {
				result.Usage["model_tokens_budget_charged"] = charge
				keep["model_tokens_budget_charged"] = metadata["model_tokens"]
			}
			delete(keep, "model_tokens") // This value includes reservations, not consumption.
			if event.Kind == "model.intent" {
				var n int64
				if json.Unmarshal(metadata["reserved_tokens"], &n) == nil && n >= 0 && n <= contracts.MaxSafeInteger {
					modelReservations[op] = n
				}
			}
			if event.Kind == "model.usage" {
				var n int64
				if json.Unmarshal(metadata["actual_tokens"], &n) == nil && n >= 0 && n <= contracts.MaxSafeInteger-result.Usage["model_tokens"] {
					result.Usage["model_tokens"] += n
					delete(modelReservations, op)
				}
			}
		}
		projected.Metadata, _ = json.Marshal(keep)
		if event.Kind == "campaign.launch-input" {
			var inputPath string
			if json.Unmarshal(metadata["path"], &inputPath) == nil && filepath.IsLocal(inputPath) {
				keep["input_path"] = metadata["path"]
				projected.Metadata, _ = json.Marshal(keep)
			}
		}
		for _, key := range []string{"attempt_index_high_watermark", "attempt_admissions", "snapshot_admissions", "snapshot_bytes", "model_turns"} {
			var n int64
			if json.Unmarshal(metadata[key], &n) == nil && n >= 0 {
				result.Usage[key] = max(result.Usage[key], n)
			}
		}
		if value, ok := metadata["attempt"]; ok {
			var saved campaign.SavedAttempt
			if json.Unmarshal(value, &saved) != nil {
				return campaign.ErrCorrupt
			}
			publications[saved.RequestID] = saved.Publication
			old := attempts[saved.RequestID]
			old.RequestID, old.AttemptID, old.Index, old.Revision, old.State, old.Dispatched = saved.RequestID, saved.AttemptID, saved.Index, saved.SubmittedRevision, saved.State, saved.Dispatched
			if old.ObjectiveIDs == nil {
				old.ObjectiveIDs = []string{}
			}
			if old.TargetContact == "" {
				old.TargetContact = "unknown"
				old.Invocation = "unknown"
				old.Cleanup = "unknown"
			}
			attempts[saved.RequestID] = old
		}

		if event.Kind == "campaign.prepared" {
			saved, e := joined(a, event)
			if e != nil {
				return e
			}
			var preparation struct {
				Bundle     json.RawMessage `json:"bundle"`
				HostPolicy json.RawMessage `json:"host_policy"`
				Context    json.RawMessage `json:"engine_context"`
				Source     json.RawMessage `json:"source"`
			}
			if json.Unmarshal(saved, &preparation) != nil {
				return campaign.ErrCorrupt
			}
			if e := routeFacts.prepare(preparation.HostPolicy); e != nil {
				return e
			}
			if len(preparation.Source) > 0 {
				if e := files.Put(ctx, "input/source-index.json", preparation.Source); e != nil {
					writeErr = e
					return e
				}
			}
			if len(preparation.Bundle) > 0 {
				bundleDigest, e = contracts.CanonicalDigest(preparation.Bundle, campaign.DerivedManifestLimit)
				if e != nil {
					return e
				}
				if e := readObjectives(preparation.Bundle, objectives, scenarios); e != nil {
					return e
				}
				if e := pqcEvidence.prepare(preparation.Bundle, preparation.Context); e != nil {
					return e
				}
				if e := files.Put(ctx, "input/scenario-bundle.json", preparation.Bundle); e != nil {
					writeErr = e
					return e
				}
				bundleRetained = true
				var work struct {
					Objectives []RequestedObjective `json:"objectives"`
					Scenarios  []RequestedScenario  `json:"scenarios"`
				}
				if json.Unmarshal(preparation.Bundle, &work) != nil {
					return campaign.ErrCorrupt
				}
				result.RequestedObjectives, result.RequestedScenarios = work.Objectives, work.Scenarios
			}
		}
		if event.Kind == "service.stop-accepted" {
			result.FinishEvent = event.Sequence
			if string(metadata["assessment_state"]) == `"unavailable"` {
				var unavailable struct {
					Reason string `json:"reason"`
				}
				_ = json.Unmarshal(metadata["unavailable"], &unavailable)
				reason, _ := modelprovider.SafeDiagnosticText(unavailable.Reason, 128)
				result.AssessmentUnavailable = &UnavailableAssessment{Reason: reason, Event: event.Sequence}
			}
		}
		if event.Kind == "assessment.record" || event.Kind == "service.stop-accepted" && string(metadata["assessment_state"]) == `"committed"` {
			result.HarnessClaims++
		}
		if e := task.event(a, event); e != nil {
			return e
		}
		for _, desc := range event.Content {
			item := sourceContent{Role: desc.Role, Bytes: desc.SizeBytes, Digest: desc.Digest, Visibility: "host-only-omitted"}
			raw, e := a.ReadContent(desc)
			if e != nil {
				return e
			}
			if publicContent(event.Kind, desc.Role) {
				item.Path = "content/" + desc.Digest[7:]
				item.Visibility = "administrator-evidence"
				if e = files.Put(ctx, item.Path, raw); e != nil {
					writeErr = e
					return e
				}
			}
			projected.Content = append(projected.Content, item)
			if event.Kind == "campaign.launch-input" && desc.Role == "input-part" && string(metadata["path"]) == `"input/run-context.json"` && string(metadata["parts"]) == "1" && string(metadata["part_index"]) == "0" {
				var context struct {
					Model struct {
						Codec string `json:"codec_id"`
						ID    string `json:"model_id"`
					} `json:"model"`
				}
				if json.Unmarshal(raw, &context) == nil {
					legacyModel = modelInteraction{Interaction: "attack-harness-model", Codec: context.Model.Codec, Model: context.Model.ID}
				}
			}
			if event.Kind == "model.exchange" && desc.Role == "provider-response" && string(metadata["outcome"]) == `"response"` {
				if refusal := summarizeRefusal(metadata, raw, event.Sequence, item.Path, legacyModel); refusal != nil {
					if len(result.ModelRefusals) < 64 {
						result.ModelRefusals = append(result.ModelRefusals, *refusal)
						keep["model_refusal"], _ = json.Marshal(refusal)
						projected.Metadata, _ = json.Marshal(keep)
					} else {
						result.Gaps = append(result.Gaps, "model_refusal_summary_limit")
					}
				}
			}

			if desc.Role == "guest-request" {
				var request struct {
					RequestID  string `json:"request_id"`
					Origin     string `json:"origin"`
					Invocation struct {
						Operation string `json:"operation_id"`
					} `json:"invocation"`
					ScenarioID string `json:"scenario_id"`
					Probe      *struct {
						Listener string `json:"listener"`
					} `json:"probe"`
				}
				if json.Unmarshal(raw, &request) == nil {
					if request.Probe != nil {
						request.Invocation.Operation = "probe of listener " + request.Probe.Listener
					}
					if old, ok := attempts[request.RequestID]; ok {
						old.ScenarioID = request.ScenarioID
						old.Origin, old.Operation, old.RequestEvidence = request.Origin, request.Invocation.Operation, item.Path
						old.ObjectiveIDs = []string{}
						if request.Origin == "scenario" {
							old.ObjectiveIDs = append(old.ObjectiveIDs, scenarios[request.ScenarioID]...)
						}
						attempts[request.RequestID] = old
					}
				}
			}
			if desc.Role == "guest-result" {
				var r struct {
					ReceiptID     string             `json:"receipt_id"`
					RequestID     string             `json:"request_id"`
					TargetContact string             `json:"target_contact"`
					Invocation    string             `json:"invocation_state"`
					Cleanup       string             `json:"cleanup_state"`
					Feedback      *feedback.Manifest `json:"feedback"`
				}
				if json.Unmarshal(raw, &r) == nil {
					if old, ok := attempts[r.RequestID]; ok {
						old.TargetContact, old.Invocation, old.Cleanup = r.TargetContact, r.Invocation, r.Cleanup
						old.Feedback = r.Feedback
						old.ReceiptID, old.ResultEvidence = r.ReceiptID, item.Path
						attempts[r.RequestID] = old
					}
				}
			}
			if event.Kind == "service.stop-accepted" {
				result.FinishEvent = event.Sequence
				if desc.Role == "conclusion" {
					pqcEvidence.conclude(raw)
					var assessment struct {
						Summary string `json:"summary"`
					}
					if json.Unmarshal(raw, &assessment) == nil {
						result.Assessment = &AssessmentSummary{Summary: excerpt([]byte(assessment.Summary), 2048), Evidence: item.Path, Event: event.Sequence}
					}
				}
			}
			if event.Kind == "service.response" && desc.Role == "response" {
				var response struct {
					OperationID string `json:"operation_id"`
					Error       *struct {
						Code       string          `json:"code"`
						Message    string          `json:"message"`
						Diagnostic json.RawMessage `json:"diagnostic"`
					} `json:"error"`
				}
				if json.Unmarshal(raw, &response) == nil && response.Error != nil && len(result.Rejections) < 128 {
					seen := false
					for _, rejection := range result.Rejections {
						seen = seen || rejection.OperationID == response.OperationID
					}
					if !seen {
						message := excerpt([]byte(response.Error.Message), 512)
						if d := campaign.WorkflowFromWire(response.OperationID, response.Error.Diagnostic); d != nil {
							message = d.Message()
						}
						result.Rejections = append(result.Rejections, SubmissionRejection{Event: event.Sequence, OperationID: response.OperationID, Code: response.Error.Code, Message: message, Evidence: item.Path})
					}
				}
			}
			if event.Kind == "service.terminal-result" && desc.Role == "response" {
				var r struct {
					Failures   *[]diagnostictext.Failure `json:"failures"`
					Diagnostic json.RawMessage           `json:"conclusion_diagnostic"`
					Workflow   json.RawMessage           `json:"workflow_diagnostic"`
					Closure    string                    `json:"closure"`
					Cleanup    string                    `json:"cleanup_state"`
					Stop       string                    `json:"target_stop"`
				}
				if json.Unmarshal(raw, &r) == nil {
					result.TargetClosure, result.InjectionCleanup, result.TargetStop = r.Closure, r.Cleanup, r.Stop
					actions := campaign.CleanupDiagnostic{Closure: r.Closure, Injections: r.Cleanup, TargetStop: r.Stop, Failures: r.Failures}
					if actions.Valid() {
						result.CleanupActions = actions
						keep["cleanup_actions"], _ = json.Marshal(actions)
						projected.Metadata, _ = json.Marshal(keep)
					}
					if len(result.WorkflowDiagnostics) == 0 {
						if d := campaign.DecodeWorkflowDiagnostic(r.Workflow); d != nil {
							result.WorkflowDiagnostics = append(result.WorkflowDiagnostics, *d)
						}
					}
					if len(result.ConclusionRejections) == 0 {
						if d := campaign.DecodeConclusionDiagnostic(r.Diagnostic); d != nil {
							result.ConclusionRejections = append(result.ConclusionRejections, *d)
						}
					}
				}
			}
			if event.Kind == "launch.terminal" && desc.Role == "launch-result" {
				var r struct {
					FailureTrigger *campaign.FailureTrigger `json:"failure_trigger"`
					HarnessExit    *campaign.HarnessExit    `json:"harness_exit"`
					Cleanup        string                   `json:"container_cleanup"`
					Workflow       json.RawMessage          `json:"workflow_diagnostic"`
				}
				var actions struct {
					Container string `json:"container_cleanup"`
					Transport string `json:"transport_cleanup"`
					Inputs    string `json:"input_cleanup"`
					Terminal  struct {
						Failures   *[]diagnostictext.Failure `json:"failures"`
						Closure    string
						Injections string `json:"cleanup_state"`
						TargetStop string `json:"target_stop"`
					} `json:"terminal"`
				}
				if json.Unmarshal(raw, &actions) == nil {
					d := campaign.CleanupDiagnostic{Failures: actions.Terminal.Failures, Container: actions.Container, Transport: actions.Transport, Inputs: actions.Inputs, Closure: actions.Terminal.Closure, Injections: actions.Terminal.Injections, TargetStop: actions.Terminal.TargetStop}
					if d.Valid() {
						result.CleanupActions = d
					}
				}
				if json.Unmarshal(raw, &r) == nil {
					result.Execution = "closed"
					if r.FailureTrigger != nil && r.FailureTrigger.Valid() {
						result.FailureTrigger = r.FailureTrigger
					}
					result.ContainerCleanup = r.Cleanup
					if r.HarnessExit != nil && r.HarnessExit.Valid() {
						result.HarnessExit = r.HarnessExit
						result.ExitEvent = event.Sequence
					}
					if len(result.WorkflowDiagnostics) == 0 {
						if d := campaign.DecodeWorkflowDiagnostic(r.Workflow); d != nil {
							result.WorkflowDiagnostics = append(result.WorkflowDiagnostics, *d)
						}
					}
				}
			}

		}
		raw, e = json.Marshal(projected)
		if e != nil {
			return e
		}
		if batch.Len()+len(raw)+1 > campaign.MaxContentBytes {
			if e = flush(); e != nil {
				writeErr = e
				return e
			}
		}
		batch.Write(raw)
		batch.WriteByte('\n')
		return nil
	})
	for _, n := range modelReservations {
		if n > contracts.MaxSafeInteger-result.Usage["model_tokens_unconfirmed_reserved"] {
			return receipt, campaign.ErrCorrupt
		}
		result.Usage["model_tokens_unconfirmed_reserved"] += n
	}
	if _, ok := result.Usage["model_tokens_budget_charged"]; ok {
		if _, exists := result.Usage["model_tokens"]; !exists {
			result.Usage["model_tokens"] = 0
		}
	}

	if writeErr != nil {
		return receipt, writeErr
	}
	if e = ctx.Err(); e != nil {
		return receipt, e
	}
	if inspect.ManifestDigest == "" {
		return receipt, campaign.ErrCorrupt
	}
	if e = flush(); e != nil {
		return receipt, e
	}
	result.ManifestDigest = inspect.ManifestDigest
	mode, e := modes.Of(inspect.Manifest.Mode)
	if e != nil {
		return receipt, e
	}
	result.Mode, result.Collection = mode.ID, inspect.Manifest.Collection
	result.Task, result.SourceDigest = inspect.Manifest.Task, inspect.Manifest.SourceDigest
	result.VerifiedEvents = inspect.VerifiedEvents
	result.JournalIntact = scanErr == nil && inspect.JournalIntact
	result.TargetAdapter = inspect.Manifest.Target.Adapter
	result.NativeProfile = inspect.Manifest.Target.NativeFeedbackProfile
	if result.TargetAdapter == "http/v1" {
		result.Assurance = "declared-observer"
		result.NativeProfile = ""
		result.TargetClosure = "not-applicable"
		result.InjectionCleanup = "not-needed"
		result.TargetStop = "not-applicable"
	}
	if !inspect.Manifest.Tests() {
		result.TargetClosure, result.InjectionCleanup, result.TargetStop = "not-applicable", "not-needed", "not-applicable"
		if task.accepted {
			result.Outputs, result.OutputGaps = task.files, task.result.Gaps
			if task.result.Failure != "" {
				result.OutputGaps = append(result.OutputGaps, task.result.Failure)
			}
			for _, f := range task.files {
				if e := files.Put(ctx, f.Path, f.Content); e != nil {
					return receipt, e
				}
			}
		}
	}
	result.UntestedOperations, result.Routes = routeFacts.summarize()
	if !launchInputsRetained {
		result.Gaps = append(result.Gaps, "launch_inputs_incomplete")
	}
	result.UnknownOperations = []string{}
	for _, operation := range inspect.Operations {
		if operation.Outcome == campaign.Unknown {
			result.UnknownOperations = append(result.UnknownOperations, operation.OperationID)
		}
	}
	if bundleRetained && bundleDigest != inspect.Manifest.ScenarioBundleDigest {
		bundleRetained = false
		result.Gaps = append(result.Gaps, "submitted_bundle_pin_mismatch")
	}
	if !result.JournalIntact {
		result.Gaps = append(result.Gaps, "journal_incomplete")
		result.Execution = "unknown"
	}
	for _, v := range attempts {
		if v.Dispatched && v.Origin == "scenario" {
			scenarioTested[v.ScenarioID] = true
			for _, id := range v.ObjectiveIDs {
				tested[id] = true
			}
		}
		result.Attempts = append(result.Attempts, v)
	}
	sort.Slice(result.Attempts, func(i, j int) bool { return result.Attempts[i].Index < result.Attempts[j].Index })
	for i := range result.Attempts {
		if err := summarizeObservations(ctx, a.ReadContent, files.Put, &result, &result.Attempts[i], publications[result.Attempts[i].RequestID]); err != nil {
			return receipt, err
		}
	}
	result.UntestedScenarios = []string{}
	for id := range scenarios {
		if !scenarioTested[id] {
			result.UntestedScenarios = append(result.UntestedScenarios, id)
		}
	}
	sort.Strings(result.UntestedScenarios)
	if bundleRetained {
		result.Coverage = "recorded-attempts-only"
		for id := range objectives {
			if !tested[id] {
				result.UntestedObjectives = append(result.UntestedObjectives, id)
			}
		}
		sort.Strings(result.UntestedObjectives)
	} else if !inspect.Manifest.Tests() {
		result.Coverage = "not-applicable"
	} else {
		result.Gaps = append(result.Gaps, "objective_coverage_unavailable")
	}
	sessions, e := nativerecovery.RetainedEvidence(ctx, a)
	if e != nil {
		sessions = []nativerecovery.RetainedSession{}
		result.Gaps = append(result.Gaps, "native_evidence_unavailable")
	}
	archives := []campaign.NativeEvidence{}
	for i := range sessions {
		resolution := CleanupResolution{SessionID: sessions[i].Identity.SessionID, Collection: "unconfirmed"}
		complete := false
		for j := range sessions[i].Archives {
			archive := &sessions[i].Archives[j]
			if archive.Verified {
				archives = append(archives, archive.Record)
				if resolution.Collection != "complete" {
					resolution.Collection = archive.Record.Provenance.State
				}
				if stop := archive.Record.Provenance.SessionStopped; stop != nil && (resolution.Stop == nil || stop.ObservedAt.After(resolution.Stop.ObservedAt)) {
					resolution.Stop, resolution.StopArchive = stop, "evidence/"+archive.Record.Provenance.Transfer.SHA256[7:]+".tar"
				}
				if d := archive.Record.Provenance.Database; d != nil {
					result.DatabaseEvidence = append(result.DatabaseEvidence, DatabaseSummary{sessions[i].Identity.SessionID, "evidence/" + archive.Record.Provenance.Transfer.SHA256[7:] + ".tar", *d})
				}
				if archive.Record.Provenance.State == "complete" {
					complete = true
				}
			}
			archive.Record.Path = "evidence/" + archive.Record.Provenance.Transfer.SHA256[7:] + ".tar"
		}
		if !complete {
			result.Gaps = append(result.Gaps, "session_evidence_incomplete:"+sessions[i].Identity.SessionID)
		}
		for j := range sessions[i].Outcomes {
			v := &sessions[i].Outcomes[j]
			if v.ArchiveDigest != "" {
				v.ArchivePath = "evidence/" + v.ArchiveDigest[7:] + ".tar"
			}
		}
		resolution.History = sessions[i].Outcomes
		result.CleanupResolutions = append(result.CleanupResolutions, resolution)
	}
	for i := range result.Attempts {
		for _, d := range result.WorkflowDiagnostics {
			if d.TargetFailure != nil && d.OperationID == result.Attempts[i].RequestID {
				result.Attempts[i].TargetFailure = d.TargetFailure
			}
		}
		result.Attempts[i].InvocationReason = invocationReason(result.Attempts[i], routeFacts.turnErrors[result.Attempts[i].RequestID])
	}
	result.PQC = pqcEvidence.report(sessions)
	recovery, e := a.RecoveryResult()
	if e != nil {
		result.Gaps = append(result.Gaps, "cleanup_audit_unverified")
	} else if len(recovery) > 0 {
		result.RecoveryDigest = contracts.RawDigest(recovery)
		var v nativerecovery.Outcome
		if json.Unmarshal(recovery, &v) != nil || v.ManifestDigest != inspect.ManifestDigest || v.CampaignID != id {
			result.Gaps = append(result.Gaps, "cleanup_audit_unverified")
		} else {
			result.TargetClosure, result.InjectionCleanup, result.TargetStop = v.Closure, v.Cleanup, v.TargetStop
			if len(v.Failures) > 16 {
				result.Gaps = append(result.Gaps, "cleanup_failures_unverified")
			} else {
				for _, failure := range v.Failures {
					if failure.Valid() {
						result.RecoveryFailures = append(result.RecoveryFailures, failure)
					} else {
						result.Gaps = append(result.Gaps, "cleanup_failures_unverified")
					}
				}
			}
		}
	}
	termination, e := campaign.ReadTerminationResult(root, id)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		result.Gaps = append(result.Gaps, "termination_audit_unverified")
	}
	if e == nil && termination != nil {
		result.Termination = termination.Outcome
		if raw, e := canonical(termination); e == nil {
			result.TerminationDigest = contracts.RawDigest(raw)
		}
	}
	evidenceRaw, e := canonical(map[string]any{"api_version": "operator.dev/target-evidence-set/v1alpha1", "campaign_id": id, "visibility": "administrator-native-evidence", "sessions": sessions})
	if e != nil {
		return receipt, e
	}
	result.EvidenceSetDigest = contracts.RawDigest(evidenceRaw)
	bundleRaw, e := canonical(map[string]any{"api_version": "operator.dev/campaign-execution-bundle/v1alpha1", "campaign_id": id, "run_manifest": inspect.Manifest, "mode": result.Mode, "collection": result.Collection, "journal_intact": result.JournalIntact, "verified_events": inspect.VerifiedEvents, "source_parts": parts, "visibility": "administrator-evidence; host control records omitted", "claims_authority": "harness assertions are non-authoritative"})
	if e != nil {
		return receipt, e
	}
	result.ExecutionBundleDigest = contracts.RawDigest(bundleRaw)
	raw, e := canonical(result)
	if e != nil {
		return receipt, e
	}
	resultDigest := contracts.RawDigest(raw)
	reportRaw, e := canonical(map[string]any{"api_version": "operator.dev/campaign-report/v1alpha1", "result_manifest_digest": resultDigest, "summary": result})
	if e != nil {
		return receipt, e
	}
	for _, file := range []struct {
		name string
		raw  []byte
	}{{"result-manifest.json", raw}, {"execution-bundle.json", bundleRaw}, {"target-evidence-set.json", evidenceRaw}, {"report.json", reportRaw}, {"report.md", markdown(result, resultDigest)}} {
		if e = files.Put(ctx, file.name, file.raw); e != nil {
			return receipt, e
		}
	}
	generation, digest, e := files.Commit(ctx)
	if e != nil {
		return receipt, e
	}
	receipt = Receipt{"operator.dev/report-receipt/v1alpha1", id, digest, resultDigest, result.JournalIntact}
	if output != "" {
		e = a.ExportDerived(ctx, generation, digest, output, archives)
	}
	return receipt, e
}
func canonical(v any) ([]byte, error) {
	raw, e := json.Marshal(v)
	if e != nil {
		return nil, e
	}
	return contracts.Canonicalize(raw, campaign.DerivedManifestLimit)
}
func publicContent(kind, role string) bool {
	if kind == "campaign.launch-input" || kind == "campaign.artifact-staged" || kind == "campaign.reference-staged" || kind == "assessment.record" || kind == "model.intent" || kind == "model.exchange" || kind == campaign.TaskOutputKind {
		return true
	}
	if kind == "service.stop-accepted" && role == "conclusion" {
		return true
	}
	if kind == "service.request" || kind == "service.response" || kind == "artifact.part" {
		return true
	}
	return role == "guest-request" || role == "guest-result" || role == "tool-body" || role == "tool-result" || role == "publication-index" || strings.HasPrefix(role, "feedback-")
}
func readObjectives(raw []byte, objectives map[string]bool, scenarios map[string][]string) error {
	var v struct {
		Objectives []struct {
			ID string `json:"objective_id"`
		} `json:"objectives"`
		Scenarios []struct {
			ID   string   `json:"scenario_id"`
			Refs []string `json:"objective_refs"`
		} `json:"scenarios"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return campaign.ErrCorrupt
	}
	for _, o := range v.Objectives {
		objectives[o.ID] = true
	}
	for _, s := range v.Scenarios {
		scenarios[s.ID] = s.Refs
	}
	return nil
}

func markdown(r Result, digest string) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# Campaign report\n\nCampaign: `%s`\n\nMode: `%s`\n\n", r.CampaignID, r.Mode)
	if r.Collection != "" {
		fmt.Fprintf(&b, "Collection: `%s`\n\n", r.Collection)
	}
	if r.Task != "" {
		fmt.Fprintf(&b, "Task: `%s`\n\n", r.Task)
	}
	fmt.Fprintf(&b, "Result: `%s`\n\n", digest)
	writeEvidenceSummary(&b, r)
	fmt.Fprintf(&b, "| Recorded fact | Value |\n| --- | --- |\n| Journal intact | %t |\n| Verified events | %d |\n| Execution | %s |\n| Container cleanup | %s |\n| Target closure (termination/recovery record) | %s |\n| Injection cleanup (termination/recovery record) | %s |\n| Target stop (termination/recovery record) | %s |\n", r.JournalIntact, r.VerifiedEvents, r.Execution, r.ContainerCleanup, r.TargetClosure, r.InjectionCleanup, r.TargetStop)
	if r.Task != "" {
		b.WriteString("\nThe files are the model's work. Operator checked their form and that each citation points at lines the model read, not that the analysis is right.\n")
	} else {
		fmt.Fprintf(&b, "| Attempts | %d |\n| Harness claim records | %d |\n", len(r.Attempts), r.HarnessClaims)
		b.WriteString("\nAttempt completion is not proof of exploitation. Delivery, target responses and scoped oracle observations remain source evidence. Harness conclusions are claims; missing oracle evidence is unknown. No model interpretation is performed.\n")
	}
	if len(r.ModelRequests) > 0 {
		b.WriteString("\n## Model request size\n\nNative JSON bytes before transport adaptation; these are not token counts. Other includes framing and remaining settings.\n\n| Event | Operation | Instructions | Tools | Conversation | Other | Total |\n| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, m := range r.ModelRequests {
			s := m.Sizes
			fmt.Fprintf(&b, "| %d | `%s` | %d | %d | %d | %d | %d |\n", m.Event, m.OperationID, s.Instructions, s.Tools, s.Conversation, s.Other, s.Total)
		}
	}
	for _, m := range r.ModelRequests {
		if m.Limits != nil {
			fmt.Fprintf(&b, "\nLocal allowances (event %d): prompt %d, completion %d, warning threshold %d tokens.\n", m.Event, m.Limits.MaximumPromptTokens, m.Limits.MaximumCompletionTokens, m.Limits.WarningThresholdTokens)
			break
		}
	}
	for _, m := range r.ModelRequests {
		if e := m.Reservation; e != nil {
			fmt.Fprintf(&b, "\nEvent %d: reservation method %s; input estimate %d; buffer %d; reserved input %d tokens.", m.Event, e.Method, e.EstimatedInputTokens, e.BufferTokens, e.InputTokens)
			if e.FallbackReason != "" {
				fmt.Fprintf(&b, " Estimate unavailable: %s; prompt ceiling reserved.", e.FallbackReason)
			}
			b.WriteString("\n")
		}
	}
	if len(r.ModelContexts) > 0 {
		b.WriteString("\n## Model context usage\n\nCounts describe completed calls, not guaranteed headroom for the next request. Reservations are not consumption.\n\n| Event | Operation | Input | Output | Total | Remaining prompt | Warning | Reserved | Remaining campaign tokens / turns |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, c := range r.ModelContexts {
			u := c.Budget
			fmt.Fprintf(&b, "| %d | `%s` | %d | %d | %d | %d | %t | %d | %d / %d |\n", c.Event, c.OperationID, u.InputTokens, u.OutputTokens, u.TotalTokens, u.RemainingPromptTokens, u.NearPromptLimit, u.ReservedTokens, u.RemainingModelTokens, u.RemainingModelTurns)
		}
	}
	for _, c := range r.ModelContexts {
		u := c.Budget
		if u.Reservation != nil {
			fmt.Fprintf(&b, "\nEvent %d: requested output allowance %d.", c.Event, u.RequestedCompletionTokens)
			if u.TotalTokens > u.ReservedTokens {
				fmt.Fprintf(&b, " Actual usage exceeded the estimate-based reservation by %d tokens; the validated response was retained.", u.TotalTokens-u.ReservedTokens)
			}
			if u.BudgetOverrunTokens > 0 {
				fmt.Fprintf(&b, " Campaign model-token budget overrun: %d. Remaining tokens: 0; no further model generation is admitted.", u.BudgetOverrunTokens)
			}
			b.WriteString("\n")
		}
	}
	if len(r.RecoveredModelErrors) > 0 {
		b.WriteString("\n## Model requests refused as too long\n\nThe conversation was too long for the model. The model did no work, so no tokens were charged, and the campaign was allowed to continue with a fresh conversation. Set maximum_prompt_tokens in the model profile lower to avoid this.\n\n")
		writeModelErrors(&b, r.RecoveredModelErrors)
	}
	if len(r.ModelFailures) > 0 {
		b.WriteString("\n## Model request failure\n\n")
		writeModelErrors(&b, r.ModelFailures)
		b.WriteString("\nReserved tokens are an allowance held against the budget, not confirmed consumption. See cumulative_usage in result-manifest.json.\n")
		b.WriteString("\nFor a local usage rejection, usage_allowance retains validated provider counts. Validated usage is charged even when a response is rejected by a local allowance. Calls without validated usage retain their estimated reservation as uncertain exposure, not consumption.\n")
	}
	if r.HarnessExit != nil {
		fmt.Fprintf(&b, "\n## Harness exit\n\n    %s\n\nWorker cause: %s. Details: %s. Cleanup complete: %t.\n", r.HarnessExit.Summary(), r.HarnessExit.WorkerCause, r.HarnessExit.Details, r.HarnessExit.CleanupComplete)
	}
	if len(r.WorkflowDiagnostics) > 0 {
		b.WriteString("\n## Workflow diagnostics\n\n")
		for _, d := range r.WorkflowDiagnostics {
			dataBlock(&b, fmt.Sprintf("%s (%s; operation %s)", d.Message(), d.Source, d.OperationID))
		}
	}
	if len(r.ConclusionRejections) > 0 {
		b.WriteString("\n## Conclusion rejections\n\nRejected submissions remain history even if a corrected conclusion was later accepted.\n\n")
		for _, d := range r.ConclusionRejections {
			fmt.Fprintf(&b, "Operation %s; rule %s:\n\n    %s\n\n", d.OperationID, d.Reason, d.Message())
		}
	}
	if len(r.Gaps) > 0 {
		b.WriteString("\n## Evidence gaps\n\n")
		for _, gap := range r.Gaps {
			fmt.Fprintf(&b, "- `%s`\n", gap)
		}
	}
	return []byte(b.String())
}

func writeModelErrors(b *strings.Builder, failures []modelprovider.Diagnostic) {
	for _, d := range failures {
		fmt.Fprintf(b, "Operation `%s`; category `%s`:\n\n", d.OperationID, d.Category)
		// Indented code keeps provider text from creating Markdown links/HTML.
		for _, line := range strings.Split(d.Summary()+"\n"+d.ValidationDetailsText()+"\n"+d.UsageDetailsText()+"\n"+d.ProviderDetailsText(), "\n") {
			fmt.Fprintf(b, "    %s\n", line)
		}
		if d.RequestID != "" {
			fmt.Fprintf(b, "  Request ID: `%s`.\n", d.RequestID)
		}
	}
}

func safeContextOperation(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' || r == ':') {
			return false
		}
	}
	return true
}
