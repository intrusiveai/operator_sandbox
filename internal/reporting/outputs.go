//go:build linux || darwin

package reporting

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
)

// Output is one accepted file of a campaign without a live target.
type Output struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Bytes   int64  `json:"size_bytes"`
	Digest  string `json:"digest"`
	Path    string `json:"path"`
	Content []byte `json:"-"`
}

// taskFacts collects what the journal says about a campaign's files.
type taskFacts struct {
	files    []Output
	result   *campaign.TaskResult
	accepted bool // The finish that the files belong to was accepted.
}

func (t *taskFacts) event(a *campaign.NativeRecovery, event campaign.Event) error {
	switch event.Kind {
	case campaign.TaskOutputKind:
		return t.add(a, event)
	case campaign.TaskResultKind:
		if json.Unmarshal(event.Metadata, &t.result) != nil || t.result == nil || t.result.Files != len(t.files) {
			return campaign.ErrCorrupt
		}
	case "service.stop-accepted":
		t.accepted = t.result != nil
	}
	return nil
}

// add takes the next part of a file and checks each file once it is complete.
func (t *taskFacts) add(a *campaign.NativeRecovery, event campaign.Event) error {
	var part campaign.TaskOutput
	if json.Unmarshal(event.Metadata, &part) != nil || len(event.Content) != 1 {
		return campaign.ErrCorrupt
	}
	raw, err := a.ReadContent(event.Content[0])
	if err != nil {
		return err
	}
	if part.Index == 0 {
		t.files = append(t.files, Output{Name: part.Name, Type: part.Type, Bytes: part.Bytes, Digest: part.Digest, Path: "outputs/" + strings.ReplaceAll(part.Name, "/", "-")})
	}
	if len(t.files) == 0 || t.files[len(t.files)-1].Name != part.Name {
		return campaign.ErrCorrupt
	}
	file := &t.files[len(t.files)-1]
	file.Content = append(file.Content, raw...)
	if part.Index == part.Parts-1 && (int64(len(file.Content)) != file.Bytes || contracts.RawDigest(file.Content) != file.Digest) {
		return campaign.ErrCorrupt
	}
	return nil
}

// TaskOutcome is what a campaign without a live target left in its records.
type TaskOutcome struct {
	Manifest        campaign.RunManifest
	Model           string
	OperatorVersion string
	HarnessImage    string
	Files           []Output // Only accepted files.
	Gaps            []string
	Verification    string
	Dependencies    []modes.Dependency
	Stopped         string // Why there are no files, as far as the records say.
}

// ReadTask reads the outcome of an ended campaign and verifies its records.
func ReadTask(ctx context.Context, root, id string) (TaskOutcome, error) {
	out := TaskOutcome{Files: []Output{}, Gaps: []string{}}
	a, err := campaign.OpenNativeRecovery(root, id)
	if err != nil {
		return out, err
	}
	defer a.Close()
	var facts taskFacts
	unavailable := ""
	inspected, err := a.Inspect(ctx, func(event campaign.Event) error {
		var metadata struct {
			Operator    string          `json:"operator_version"`
			Harness     string          `json:"harness_image"`
			Diagnostic  json.RawMessage `json:"diagnostic"`
			Unavailable struct {
				Reason string `json:"reason"`
			} `json:"unavailable"`
		}
		switch event.Kind {
		case "campaign.installation-selected", "workflow.diagnostic", "service.stop-accepted":
			if json.Unmarshal(event.Metadata, &metadata) != nil {
				return campaign.ErrCorrupt
			}
		}
		switch event.Kind {
		case "campaign.prepared":
			raw, err := joined(a, event)
			if err != nil {
				return err
			}
			var preparation struct {
				Context struct {
					Model struct {
						ID string `json:"model_id"`
					} `json:"model"`
				} `json:"engine_context"`
			}
			if json.Unmarshal(raw, &preparation) != nil {
				return campaign.ErrCorrupt
			}
			out.Model = preparation.Context.Model.ID
		case "campaign.installation-selected":
			out.OperatorVersion, out.HarnessImage = metadata.Operator, metadata.Harness
		case "workflow.diagnostic":
			if d := campaign.DecodeWorkflowDiagnostic(metadata.Diagnostic); d != nil && d.Stopping != "" {
				out.Stopped = d.Message()
			}
		case "service.stop-accepted":
			unavailable = metadata.Unavailable.Reason
		}
		return facts.event(a, event)
	})
	if err != nil {
		return out, err
	}
	if !inspected.JournalIntact {
		return out, campaign.ErrCorrupt
	}
	out.Manifest = inspected.Manifest
	if facts.accepted {
		out.Files, out.Gaps = facts.files, facts.result.Gaps
		out.Verification, out.Dependencies = facts.result.Verification, facts.result.Dependencies
	} else if out.Stopped == "" && unavailable != "" {
		out.Stopped = "Harness ended the campaign without files: " + unavailable + "."
	}
	return out, nil
}

func joined(a *campaign.NativeRecovery, event campaign.Event) ([]byte, error) {
	var raw []byte
	for _, d := range event.Content {
		if len(raw)+int(d.SizeBytes) > campaign.DerivedManifestLimit {
			return nil, campaign.ErrCorrupt
		}
		part, err := a.ReadContent(d)
		if err != nil {
			return nil, err
		}
		raw = append(raw, part...)
	}
	return raw, nil
}

func writeOutputs(b *strings.Builder, r Result) {
	b.WriteString("## Files\n\n")
	if len(r.Outputs) == 0 {
		b.WriteString("No files were accepted.\n\n")
		return
	}
	for _, o := range r.Outputs {
		fmt.Fprintf(b, "- [%s](%s): %s, %d bytes, `%s`\n", o.Name, o.Path, o.Type, o.Bytes, o.Digest)
	}
	for _, gap := range r.OutputGaps {
		fmt.Fprintf(b, "\n%s\n", gap)
	}
	b.WriteString("\n")
}
