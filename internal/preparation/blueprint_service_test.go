//go:build linux || darwin

package preparation_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
	"github.com/intrusiveai/operator_sandbox/internal/source"
)

const exampleImage = "registry.example.test/orders-support@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

// summarized is a copy of the reviewed application and its architecture summary.
func summarized(t *testing.T) (*source.Copy, modes.Material) {
	t.Helper()
	ctx := context.Background()
	copied, err := source.Freeze(ctx, reviewed(t), source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	review, err := modes.TaskOf("architecture")
	if err != nil {
		t.Fatal(err)
	}
	reviewing := &modes.Work{Task: review, Source: copied}
	lines, err := copied.Read("f1", 1, 7)
	if err != nil {
		t.Fatal(err)
	}
	reviewing.Reads.Add(lines)
	summary, err := reviewing.Finish(ctx, []modes.Output{{Name: "architecture.json", Content: architecture("f1")}})
	if err != nil {
		t.Fatal(err)
	}
	described, err := modes.ReviewMaterial("architecture", summary.Files[0].Content, copied)
	if err != nil {
		t.Fatal(err)
	}
	return copied, described
}

// savedBlueprint saves the task of writing a blueprint for the reviewed application.
func savedBlueprint(t *testing.T, root string) *modes.Work {
	t.Helper()
	copied, described := summarized(t)
	image, _, err := modes.ImageMaterial(exampleImage, modes.Image{Platform: "linux/amd64", Settings: []string{"API_KEY=" + hardCoded}})
	if err != nil {
		t.Fatal(err)
	}
	program := os.Getenv("OPERATOR_TEST_INTERCEPTOR")
	if program == "" {
		if program, err = filepath.Abs("../interceptorcli/testdata/interceptor"); err != nil {
			t.Fatal(err)
		}
	}
	validator, err := modes.NewValidator(context.Background(), program)
	if err != nil {
		t.Fatal(err)
	}
	task, err := modes.TaskOf("environment-blueprint")
	if err != nil {
		t.Fatal(err)
	}
	return saveWork(t, root, &modes.Work{Task: task, Source: copied, Validator: validator, Materials: []modes.Material{described, image}}, program)
}

// blueprintFiles is Operator's worked example with an account of the one dependency.
func blueprintFiles(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{"dependencies.json": `{"interfaces":[],"dependencies":[{"id":"orders","result":"unresolved","effect":"Its replies are not in the source."}]}`}
	root := os.DirFS("../modes/guides/blueprint")
	err := fs.WalkDir(root, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := fs.ReadFile(root, name)
		out[name] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func blueprintOutcome(t *testing.T, root string, files map[string]string) {
	t.Helper()
	outcome, err := reporting.ReadTask(context.Background(), root, "campaign-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(outcome.Files) != len(files)-1 || outcome.Files[0].Name != "environment.yaml" || outcome.Verification != "validated" || outcome.Stopped != "" {
		t.Fatal(outcome)
	}
	for _, f := range outcome.Files {
		if f.Type != "application/json" && string(f.Content) != files[f.Name] {
			t.Fatal(f.Name, "differs from what was handed over")
		}
	}
	if !slices.Equal(outcome.Dependencies, []modes.Dependency{{ID: "orders", Name: "Orders service", Result: "unresolved", Effect: "Its replies are not in the source."}}) || len(outcome.Gaps) != 1 {
		t.Fatal(outcome.Dependencies, outcome.Gaps)
	}
}

func TestBlueprintCampaignDeliversMaterialAndKeepsTheResult(t *testing.T) {
	c := startWork(t, savedBlueprint, `{}`)
	if m := c.launch.Manifest; m.Mode != contracts.ModeArtifactGeneration || m.Task != "environment-blueprint" {
		t.Fatal(m)
	}
	// Every document that the brief names is delivered under that ID, unchanged.
	type entry struct {
		ID   string `json:"entry_id"`
		Role string
		Path string
	}
	var tree struct{ Entries []entry }
	if err := json.Unmarshal(c.launch.Inputs.InputTree, &tree); err != nil {
		t.Fatal(err)
	}
	references, err := c.work.References()
	if err != nil || len(references) != 6 {
		t.Fatal(len(references), err)
	}
	brief := string(c.launch.Contents["input/task-brief.md"])
	for _, m := range references {
		at := slices.IndexFunc(tree.Entries, func(e entry) bool { return e.ID == m.ID && e.Role == "reference" })
		if at < 0 || !strings.Contains(brief, "- "+m.ID+": ") || !bytes.Equal(c.launch.Contents["input/"+tree.Entries[at].Path], m.Content) || bytes.Contains(m.Content, []byte(hardCoded)) {
			t.Fatal("not delivered as named:", m.ID)
		}
	}
	files := blueprintFiles(t)
	receipts := map[string]string{}
	for name, text := range files {
		receipts[name] = c.publish("supporting-data", []byte(text))
	}
	good := receipts["environment.yaml"]
	receipts["environment.yaml"] = c.publish("supporting-data", []byte(strings.Replace(files["environment.yaml"], "v1alpha2", "v1alpha1", 1)))
	if _, failure := c.finishAll(receipts); failure["code"] != "CONCLUSION_INVALID" || !strings.Contains(failure["message"].(string), "api_version") || c.service.StopAccepted() {
		t.Fatal(failure)
	}
	receipts["environment.yaml"] = good
	if accepted, failure := c.finishAll(receipts); failure != nil || accepted["assessment_state"] != "committed" {
		t.Fatal(accepted, failure)
	}
	if _, err = c.shutdown(); err != nil {
		t.Fatal(err)
	}
	c.writer.Close()
	blueprintOutcome(t, c.root, files)
}

// The real Harness reads the material and a guide, and corrects a refused blueprint.
func TestPythonWritesABlueprint(t *testing.T) {
	root := t.TempDir()
	_ = os.Chmod(root, 0700)
	work, files := savedBlueprint(t, root), blueprintFiles(t)
	publish := func(id, text string) any {
		return modelCall(id, "artifact_publish", map[string]any{"purpose": "supporting-data", "media_type": "text/plain", "text": text})
	}
	names := []string{}
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	handOver := func(q map[string]any, id, blueprint string) ([]byte, error) {
		outputs := []any{}
		for i, name := range names {
			from := fmt.Sprintf("file-%d", i)
			if name == "environment.yaml" {
				from = blueprint
			}
			v, err := modelToolResult(q, from)
			if err != nil {
				return nil, err
			}
			outputs = append(outputs, map[string]any{"name": name, "artifact": v["artifact"]})
		}
		return processResponse([]any{modelCall(id, "finish_outputs", map[string]any{"outputs": outputs})}), nil
	}
	r := newProcessRun(t, processCase{transport: "spool", prompt: "default", work: work, settings: installedLimits(t), reply: func(turn int, q map[string]any) ([]byte, error) {
		switch turn {
		case 1:
			return processResponse([]any{modelCall("summary", "reference_read", map[string]any{"reference": "architecture"}), modelCall("guide", "reference_read", map[string]any{"reference": "guide:blueprint"})}), nil
		case 2:
			summary, err := modelToolResult(q, "summary")
			guide, other := modelToolResult(q, "guide")
			if err != nil || other != nil || !strings.Contains(fmt.Sprint(summary), "Orders service") || !strings.Contains(fmt.Sprint(guide), "Writing an environment blueprint") {
				return nil, fmt.Errorf("the documents were not readable: %v %v", summary, guide)
			}
			calls := []any{publish("draft", strings.Replace(files["environment.yaml"], "v1alpha2", "v1alpha1", 1))}
			for i, name := range names {
				id := fmt.Sprintf("file-%d", i)
				if strings.HasSuffix(name, ".json") {
					calls = append(calls, modelCall(id, "artifact_publish", map[string]any{"purpose": "supporting-data", "media_type": "application/json", "json": json.RawMessage(files[name])}))
					continue
				}
				calls = append(calls, publish(id, files[name]))
			}
			return processResponse(calls), nil
		case 3:
			return handOver(q, "early", "draft")
		case 4:
			refused, err := modelToolResult(q, "early")
			if err != nil || !strings.Contains(fmt.Sprint(refused), "api_version must be interceptor.dev/v1alpha2") {
				return nil, fmt.Errorf("refusal without its cause: %v %w", refused, err)
			}
			return handOver(q, "finish", fmt.Sprintf("file-%d", slices.Index(names, "environment.yaml")))
		}
		return nil, fmt.Errorf("unexpected request %d", turn)
	}})
	r.finish(t)
	if !r.service.AssessmentCommitted() {
		t.Fatal("the files were not accepted", r.service.WorkflowFailure())
	}
	_ = r.writer.Close()
	blueprintOutcome(t, r.root, files)
}
