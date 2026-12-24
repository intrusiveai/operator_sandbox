//go:build linux || darwin

package reporting

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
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
		if (entry.Kind != "target_output" && entry.Kind != "oracle_outcome" && entry.Kind != "injection_delivery" && !handshake) || !harnessSaw(entry) {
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
			if content, ok := feedbackContent(read, index, entry); valid && ok {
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

// harnessSaw reports whether the campaign itself was allowed to see this feedback.
func harnessSaw(entry feedback.Entry) bool {
	return entry.Visibility == "harness_visible" || entry.Visibility == "target_visible"
}

// feedbackContent joins the retained parts of one feedback entry and checks the whole.
func feedbackContent(read func(campaign.ContentDescriptor) ([]byte, error), index campaign.PublicationIndex, entry feedback.Entry) ([]byte, bool) {
	parts := index.Objects[entry.ID]
	if entry.Artifact == nil || len(parts) == 0 || len(parts) > 4 {
		return nil, false
	}
	var content []byte
	for i, part := range parts {
		if part.Role != fmt.Sprintf("feedback-%d", i) || part.SizeBytes > feedback.MaxArtifact-int64(len(content)) {
			return nil, false
		}
		raw, err := read(part)
		if err != nil {
			return nil, false
		}
		content = append(content, raw...)
	}
	return content, int64(len(content)) == entry.Artifact.SizeBytes && contracts.RawDigest(content) == entry.Artifact.Digest
}

// excerpt bounds a preview, normalizes invalid UTF-8 and removes control and direction
// characters.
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
func scenarioLabel(a Attempt) string {
	if a.Origin == "exploratory" && a.ScenarioID == "" {
		return "none (exploratory)"
	}
	return valueOrUnknown(a.ScenarioID)
}

func valueOrUnknown(s string) string {
	if s == "" {
		return "not retained"
	}
	return s
}
