//go:build linux || darwin

package campaignservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/attemptadapter"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/source"
)

// handleSource answers one question about the frozen source copy. The question and
// answer are recorded like every other tool call.
func (s *Service) handleSource(ctx context.Context, raw []byte, seq int64) ([]byte, error) {
	q, saved, err := s.observeTool(raw)
	if err != nil {
		return nil, err
	}
	if saved != nil {
		return s.stateEnvelope(raw, seq, *saved)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	reply, err := s.answerSource(q)
	if err != nil {
		return nil, err
	}
	response, err := s.stateEnvelope(raw, seq, reply)
	if err != nil {
		return nil, err
	}
	return response, s.attempts.Tools().Finish(q.ID, marshal(reply), 0)
}

func (s *Service) answerSource(q stateRequest) (stateReply, error) {
	if err := s.attempts.Tools().ChargeSource(q.ID); err != nil {
		var issue *contracts.ArgumentError
		if !errors.Is(err, campaign.ErrSourceBudget) || !errors.As(err, &issue) {
			return stateReply{}, err
		}
		return stateDenied("LIMIT_EXCEEDED", *issue), nil
	}
	var body struct {
		Folder, Pattern, Within, File string
		Page                          int
		First                         int `json:"first_line"`
		Last                          int `json:"last_line"`
	}
	if err := json.Unmarshal(q.Body, &body); err != nil {
		return stateReply{}, err
	}
	work := s.target().Work()
	var result any
	var err error
	switch q.Operation {
	case "engine.source_list":
		result, err = work.Source.List(body.Folder, body.Page)
	case "engine.source_search":
		result, err = work.Source.Search(body.Pattern, body.Within, body.Page)
	default:
		var lines source.Lines
		if lines, err = work.Source.Read(body.File, body.First, body.Last); err == nil {
			work.Reads.Add(lines)
		}
		result = lines
	}
	if err == nil {
		return stateReply{Result: result}, nil
	}
	diagnostic, message, path, err := s.recordArgumentRejection(q.ID, err)
	if err != nil {
		return stateReply{}, err
	}
	return stateReply{Error: &attemptadapter.Fault{Code: "INVALID_ARGUMENTS", Message: message, InstancePath: path, Diagnostic: diagnostic, Effect: "none", Disposition: "correct-and-resubmit"}}, nil
}

func outputIssue(path, correction string) error {
	return &contracts.ConclusionError{Reason: "output_invalid", FieldPath: path, Cause: &contracts.ArgumentError{Reason: "output_invalid", FieldPath: path, Correction: correction}}
}

// checkOutputs reads the files the model handed over and has the task check them.
// Only accepted files are recorded as the campaign's outputs.
func (s *Service) checkOutputs(ctx context.Context, raw json.RawMessage) (modes.Result, error) {
	var named []struct {
		Name    string `json:"name"`
		Receipt string `json:"artifact_receipt"`
	}
	if err := json.Unmarshal(raw, &named); err != nil {
		return modes.Result{}, err
	}
	uploads := map[string]*artifactUpload{}
	for _, u := range s.artifacts.uploads {
		if u.Receipt != "" && u.Commit != nil {
			uploads[u.Receipt] = u
		}
	}
	outputs, total := []modes.Output{}, int64(0)
	for i, n := range named {
		path := fmt.Sprintf("/outputs/%d/artifact_receipt", i)
		u := uploads[n.Receipt]
		if u == nil || u.Purpose == "payload" || u.Purpose == "carrier" {
			return modes.Result{}, outputIssue(path, "This is not a file published in this campaign. Publish it with artifact_publish, purpose supporting-data, and use the handle that returns.")
		}
		if total += u.Artifact.SizeBytes; total > modes.OutputLimit {
			return modes.Result{}, outputIssue(path, fmt.Sprintf("Together the files are larger than %d MiB. Hand over less.", modes.OutputLimit>>20))
		}
		content, err := s.readUpload(u)
		if err != nil {
			return modes.Result{}, err
		}
		if contracts.RawDigest(content) != u.Artifact.Digest {
			return modes.Result{}, campaign.ErrCorrupt
		}
		outputs = append(outputs, modes.Output{Name: n.Name, Content: content})
	}
	result, err := s.target().Work().Finish(ctx, outputs)
	var issue *contracts.ArgumentError
	if errors.As(err, &issue) {
		return modes.Result{}, &contracts.ConclusionError{Reason: "output_invalid", FieldPath: issue.FieldPath, Cause: err}
	}
	return result, err
}

func (s *Service) retainOutputs(revision int64, result modes.Result) error {
	for _, f := range result.Files {
		parts := max(1, (len(f.Content)+campaign.MaxContentBytes-1)/campaign.MaxContentBytes)
		for i := range parts {
			start := i * campaign.MaxContentBytes
			part := f.Content[start:min(len(f.Content), start+campaign.MaxContentBytes)]
			metadata := campaign.TaskOutput{Name: f.Name, Type: f.Type, Bytes: int64(len(f.Content)), Digest: contracts.RawDigest(f.Content), Index: i, Parts: parts}
			if _, err := s.writer.AppendStored(campaign.Entry{RunRevision: revision, Kind: campaign.TaskOutputKind, Metadata: marshal(metadata), Content: []campaign.Content{{Role: "output-part", MediaType: "application/octet-stream", Bytes: part}}}, "", false); err != nil {
				return err
			}
		}
	}
	_, err := s.writer.Append(campaign.Entry{RunRevision: revision, Kind: campaign.TaskResultKind, Metadata: marshal(campaign.TaskResult{Files: len(result.Files), Gaps: result.Gaps, Verification: result.Verification, Dependencies: result.Dependencies})})
	return err
}
