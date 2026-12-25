//go:build linux || darwin

package preparation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/campaignlimits"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
)

// installedLimits selects the defaults of an installation, which name the limits of tasks.
func installedLimits(t *testing.T) func(*preparation.LaunchConfig) {
	return func(cfg *preparation.LaunchConfig) {
		var err error
		if cfg.Limits, err = campaignlimits.ParseHost([]byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
}

// The real Harness reads the source, has a file refused, corrects it and finishes.
func TestPythonReviewCorrectsARefusedFile(t *testing.T) {
	for _, transport := range []string{"fifo", "spool"} {
		t.Run(transport, func(t *testing.T) {
			root := t.TempDir()
			_ = os.Chmod(root, 0700)
			work := savedReview(t, root)
			brief, err := work.Brief(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			var app string
			result := func(q map[string]any, id, field string) (any, error) {
				v, err := modelToolResult(q, id)
				if err == nil && v[field] == nil {
					err = fmt.Errorf("%s has no %s: %v", id, field, v)
				}
				return v[field], err
			}
			publish := func(id string, value any) any {
				return modelCall(id, "artifact_publish", map[string]any{"purpose": "supporting-data", "media_type": "application/json", "json": value})
			}
			handOver := func(q map[string]any, id, published string) ([]byte, error) {
				artifact, err := result(q, published, "artifact")
				return processResponse([]any{modelCall(id, "finish_outputs", map[string]any{"outputs": []any{map[string]any{"name": "architecture.json", "artifact": artifact}}})}), err
			}
			document := func() any {
				var value any
				_ = json.Unmarshal(architecture(app), &value)
				return value
			}
			r := newProcessRun(t, processCase{transport: transport, prompt: "default", work: work, settings: installedLimits(t), reply: func(turn int, q map[string]any) ([]byte, error) {
				switch turn {
				case 1:
					if first := q["messages"].([]any)[1].(map[string]any)["content"]; first != string(brief) {
						return nil, fmt.Errorf("the first message is not the brief: %v", first)
					}
					return processResponse([]any{modelCall("find", "source_search", map[string]any{"pattern": "def orders"})}), nil
				case 2:
					matches, err := result(q, "find", "matches")
					if err != nil {
						return nil, err
					}
					app = matches.([]any)[0].(map[string]any)["file"].(string)
					return processResponse([]any{publish("draft", document()), modelCall("note", "record_progress", map[string]any{"summary": "orders is in app.py."})}), nil
				case 3:
					// Nothing it cites was read yet.
					return handOver(q, "early", "draft")
				case 4:
					diagnostic, err := result(q, "early", "diagnostic")
					if err != nil || !strings.Contains(diagnostic.(map[string]any)["message"].(string), "source_read") {
						return nil, fmt.Errorf("refusal without its cause: %v %w", diagnostic, err)
					}
					return processResponse([]any{modelCall("read", "source_read", map[string]any{"file": app}), publish("final", document())}), nil
				case 5:
					text, err := result(q, "read", "text")
					if err != nil || !strings.Contains(text.(string), "[MASKED:") {
						return nil, fmt.Errorf("source not masked: %v %w", text, err)
					}
					return handOver(q, "finish", "final")
				}
				return nil, fmt.Errorf("unexpected request %d", turn)
			}})
			r.finish(t)
			if !r.service.AssessmentCommitted() {
				t.Fatal("the files were not accepted", r.service.WorkflowFailure())
			}
			for _, request := range r.provider.requests {
				for _, private := range []string{hardCoded, outside, "release-7"} {
					if bytes.Contains(request, []byte(private)) {
						t.Fatal("a model request holds", private)
					}
				}
			}
			_ = r.writer.Close()
			outcome, err := reporting.ReadTask(context.Background(), r.root, "campaign-1")
			if err != nil || len(outcome.Files) != 1 || outcome.Stopped != "" {
				t.Fatal(outcome, err)
			}
		})
	}
}

// The limit that ended a review and the last refusal are named on the Operator side.
func TestPythonReviewStopsAfterTooManyRefusedFiles(t *testing.T) {
	root := t.TempDir()
	_ = os.Chmod(root, 0700)
	r := newProcessRun(t, processCase{transport: "spool", prompt: "default", work: savedReview(t, root), settings: installedLimits(t), reply: func(turn int, q map[string]any) ([]byte, error) {
		id := fmt.Sprintf("draft-%d", (turn+1)/2)
		if turn%2 == 1 {
			return processResponse([]any{modelCall(id, "artifact_publish", map[string]any{"purpose": "supporting-data", "media_type": "application/json", "json": map[string]any{"attempt": turn}})}), nil
		}
		v, err := modelToolResult(q, id)
		return processResponse([]any{modelCall("finish-"+id, "finish_outputs", map[string]any{"outputs": []any{map[string]any{"name": "architecture.json", "artifact": v["artifact"]}}})}), err
	}})
	r.finish(t)
	if len(r.provider.requests) != 20 {
		t.Fatal("refused files allowed:", len(r.provider.requests)/2)
	}
	_ = r.writer.Close()
	outcome, err := reporting.ReadTask(context.Background(), r.root, "campaign-1")
	if err != nil || len(outcome.Files) != 0 || !strings.Contains(outcome.Stopped, "10 refused versions of its files (configured limit 10)") {
		t.Fatal(outcome, err)
	}
}
