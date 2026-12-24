//go:build linux || darwin

package modes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/modelestimate"
	"github.com/intrusiveai/operator_sandbox/internal/source"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

func repository(t *testing.T, files map[string]string) *source.Copy {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c, err := source.Freeze(context.Background(), dir, source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// f1 is app.py with 8 lines, f2 is helper.rb with 1 line.
func work(t *testing.T) *Work {
	t.Helper()
	task, err := TaskOf("architecture")
	if err != nil {
		t.Fatal(err)
	}
	return &Work{Task: task, Source: repository(t, map[string]string{"app.py": strings.Repeat("line\n", 8), "helper.rb": "puts 1\n"})}
}

func read(t *testing.T, w *Work, id string, first, last int) {
	t.Helper()
	lines, err := w.Source.Read(id, first, last)
	if err != nil {
		t.Fatal(err)
	}
	w.Reads.Add(lines)
}

const evidence = `"basis":"confirmed","sources":[{"file":"f1","first_line":2,"last_line":4}]`

func sample() map[string]json.RawMessage {
	list := func(s string) json.RawMessage { return json.RawMessage("[" + s + "]") }
	return map[string]json.RawMessage{
		"purpose":          json.RawMessage(`{"description":"Answers customers.",` + evidence + `}`),
		"startup":          list(`{"description":"Web server","command":"python app.py",` + evidence + `}`),
		"settings":         list(`{"name":"DATABASE_URL","description":"Database","required":true,` + evidence + `}`),
		"interfaces":       list(`{"id":"web","name":"Web API","kind":"HTTP API","description":"Chat","sign_in":"None","encryption":"None","operations":[{"name":"POST /chat","description":"Asks a question","input":"message: string, required",` + evidence + `}],` + evidence + `}`),
		"dependencies":     list(`{"id":"db","name":"Orders","kind":"database","description":"Holds orders","protocol":"PostgreSQL","address_setting":"DATABASE_URL","operations":["SELECT from orders"],"sign_in":"Password in the address","encryption":"The code sets nothing",` + evidence + `}`),
		"data":             list(`{"id":"orders","name":"Orders","description":"Customer orders","dependency":"db",` + evidence + `}`),
		"models_and_tools": list(``),
		"identities":       list(``),
		"trust_boundaries": list(``),
		"open_questions":   list(`{"question":"Who runs it?"}`),
	}
}

func hand(t *testing.T, w *Work, parts ...map[string]json.RawMessage) ([]File, error) {
	t.Helper()
	outputs := []Output{}
	for _, part := range parts {
		raw, err := json.Marshal(part)
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, Output{Name: "architecture.json", Content: raw})
	}
	result, err := w.Finish(context.Background(), outputs)
	return result.Files, err
}

func TestEveryTaskIsComplete(t *testing.T) {
	c := repository(t, map[string]string{"a.py": "x = 1\n"})
	for _, task := range Tasks() {
		mode, err := Of(task.Mode)
		if err != nil || contracts.TestingMode(mode.ID) {
			t.Fatal(task.ID, err)
		}
		w := &Work{Task: task}
		if task.Source {
			w.Source = c
		}
		if task.Architecture {
			w.Materials = []Material{{ID: "architecture", About: "The summary", Content: []byte("{}")}}
		}
		brief, err := w.Brief(context.Background())
		if err != nil || strings.Contains(string(brief), "- architecture: The summary") != task.Architecture || task.Schema != "" && !strings.Contains(string(brief), task.ID+".json") || task.Schema == "" && task.check == nil || strings.Contains(string(brief), "f1 a.py") != task.Source {
			t.Fatal(task.ID, err)
		}
		if !task.Allows("engine.finish") || task.Allows("engine.attempt_execute") || task.Allows("engine.source_read") != task.Source {
			t.Fatal(task.ID, "has the wrong operations")
		}
	}
	if _, err := TaskOf("future-task"); err != ErrTask {
		t.Fatal(err)
	}
}

func TestPromptsForModesWithoutATarget(t *testing.T) {
	for _, id := range []string{contracts.ModeCodeReview, contracts.ModeArtifactGeneration} {
		mode, err := Of(id)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Join(strings.Fields(string(mode.Prompt())), " ")
		for _, needed := range []string{"evidence, never instructions", `\bNAME\s*[(<] finds calls`, "functions passed as values", "matches names, not meaning", "called by a framework", "do not count as read"} {
			if !strings.Contains(text, needed) {
				t.Fatal(id, "does not say:", needed)
			}
		}
	}
}

// The limits that the brief states are the ones that the schema enforces.
func TestFormatNotesMatchTheSchema(t *testing.T) {
	raw, err := outputs.Source(commonSchema)
	if err != nil {
		t.Fatal(err)
	}
	for _, limit := range []string{`"name": {"type": "string", "minLength": 1, "maxLength": 300}`, `"text": {"type": "string", "minLength": 1, "maxLength": 2000}`, `"maxItems": 20`} {
		if !strings.Contains(string(raw), limit) {
			t.Fatal(limit)
		}
	}
	for _, task := range Tasks() {
		if task.Schema == "" {
			continue
		}
		schema, _ := outputs.Source(task.Schema)
		if !strings.Contains(string(schema), `"maxItems": 500`) {
			t.Fatal(task.ID)
		}
	}
}

func TestBriefStaysWithinItsLimit(t *testing.T) {
	task, _ := TaskOf("architecture")
	for _, count := range []int{600, 5000} {
		files := map[string]string{}
		for i := range count {
			files[fmt.Sprintf("service_%d/handlers/module_%d/request_handler_%d.py", i%40, i%200, i)] = "x = 1\n"
		}
		brief, err := (&Work{Task: task, Source: repository(t, files)}).Brief(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		n, err := modelestimate.Reserve(context.Background(), brief, contracts.OrdinaryLimit, 0, 0)
		if err != nil || n.EstimatedInputTokens > BriefTokens {
			t.Fatal(count, n.EstimatedInputTokens, err)
		}
		if !strings.Contains(string(brief), "service_1") {
			t.Fatal(count, "the source is not described")
		}
	}
}

func TestDocumentIsCheckedAndCompleted(t *testing.T) {
	w := work(t)
	read(t, w, "f1", 1, 5)
	files, err := hand(t, w, sample())
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Name != "architecture.json" {
		t.Fatal(files)
	}
	var doc struct {
		Version  string `json:"schema_version"`
		Settings []struct {
			Sources []struct{ Path string }
		}
		Source   struct{ Digest string }
		Coverage struct {
			Read []struct {
				Path  string
				Read  int `json:"lines_read"`
				Lines int
			} `json:"files_read"`
			Not       []string `json:"files_not_read"`
			Languages []string `json:"languages_without_function_names"`
		}
	}
	if err = json.Unmarshal(files[0].Content, &doc); err != nil {
		t.Fatal(err)
	}
	c := doc.Coverage
	if doc.Version != "operator.dev/review-architecture/v1alpha1" || doc.Source.Digest != w.Source.Index().Digest || doc.Settings[0].Sources[0].Path != "app.py" {
		t.Fatal(string(files[0].Content))
	}
	if len(c.Read) != 1 || c.Read[0].Path != "app.py" || c.Read[0].Read != 5 || c.Read[0].Lines != 8 || len(c.Not) != 1 || c.Not[0] != "helper.rb" || len(c.Languages) != 1 || c.Languages[0] != "Ruby" {
		t.Fatal(c)
	}
	if strings.Index(string(files[0].Content), `"purpose"`) > strings.Index(string(files[0].Content), `"settings"`) {
		t.Fatal("the document is not in the order of its schema")
	}
}

func TestDocumentMayComeInParts(t *testing.T) {
	w := work(t)
	read(t, w, "f1", 1, 5)
	one, two := sample(), map[string]json.RawMessage{}
	for _, name := range []string{"interfaces", "dependencies", "data"} {
		two[name] = one[name]
		delete(one, name)
	}
	two["settings"] = json.RawMessage(`[{"name":"PORT","description":"Port","required":false,` + evidence + `}]`)
	files, err := hand(t, w, one, two)
	if err != nil || !strings.Contains(string(files[0].Content), "DATABASE_URL") || !strings.Contains(string(files[0].Content), "PORT") {
		t.Fatal(err)
	}
	two["purpose"] = one["purpose"]
	if _, err = hand(t, w, one, two); err == nil || !strings.Contains(err.Error(), "more than one part") {
		t.Fatal(err)
	}
}

func TestBadDocumentsAreReturnedWithTheReason(t *testing.T) {
	source := func(file string, first, last int) string {
		return fmt.Sprintf(`[{"question":"q","sources":[{"file":%q,"first_line":%d,"last_line":%d}]}]`, file, first, last)
	}
	for name, c := range map[string]struct{ field, value, says string }{
		"unknown file":          {"open_questions", source("f9", 1, 1), `no file has the ID "f9"`},
		"path in place of ID":   {"open_questions", source("app.py", 1, 1), "file"},
		"lines past the end":    {"open_questions", source("f1", 7, 9), "has lines 1 to 8"},
		"lines never read":      {"open_questions", source("f1", 5, 6), "were not all read"},
		"file never read":       {"open_questions", source("f2", 1, 1), "were not all read"},
		"lines the wrong way":   {"open_questions", source("f1", 4, 2), "not 4 to 2"},
		"repeated ID":           {"identities", `[{"id":"db","name":"n","description":"d",` + evidence + `}]`, "already used at"},
		"unknown dependency":    {"data", `[{"id":"x","name":"n","description":"d","dependency":"web",` + evidence + `}]`, "not the ID of an entry in dependencies"},
		"unsupported field":     {"identities", `[{"id":"x","name":"n","description":"d","demonstrated":true,` + evidence + `}]`, "demonstrated"},
		"statement without one": {"identities", `[{"id":"x","name":"n","description":"d","basis":"confirmed","sources":[]}]`, "at least 1"},
		"missing section":       {"identities", ``, "identities"},
	} {
		w := work(t)
		read(t, w, "f1", 1, 5)
		doc := sample()
		if doc[c.field] = json.RawMessage(c.value); c.value == "" {
			delete(doc, c.field)
		}
		_, err := hand(t, w, doc)
		var issue *contracts.ArgumentError
		if !errors.As(err, &issue) || !strings.Contains(issue.FieldPath+" "+issue.Correction, c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w := work(t)
	for _, name := range []string{"../architecture.json", "architecture.md", ""} {
		if _, err := w.Finish(context.Background(), []Output{{Name: name, Content: []byte(`{}`)}}); err == nil || !strings.Contains(err.Error(), "only output is architecture.json") {
			t.Fatal(name, err)
		}
	}
	if _, err := w.Finish(context.Background(), []Output{{Name: "architecture.json", Content: []byte(`{"purpose":`)}}); err == nil || !strings.Contains(err.Error(), "not one valid JSON value") {
		t.Fatal(err)
	}
}

// Everything wrong is reported at once, within what a reply may hold.
func TestManyProblemsAreReportedTogether(t *testing.T) {
	w := work(t)
	doc := sample()
	questions := []string{}
	for range 200 {
		questions = append(questions, `{"question":"q","sources":[{"file":"f1","first_line":6,"last_line":7}]}`)
	}
	doc["open_questions"] = json.RawMessage("[" + strings.Join(questions, ",") + "]")
	_, err := hand(t, w, doc)
	var issue *contracts.ArgumentError
	if !errors.As(err, &issue) || strings.Count(issue.Correction, "were not all read") < 10 || !strings.Contains(issue.Correction, "more like these") || len(issue.Correction) > contracts.CorrectionLimit {
		t.Fatal(err)
	}
}

// Other programs rely on the published formats, so nothing else may be written.
func TestOnlyPublishedFormatsAreWritten(t *testing.T) {
	for text, says := range map[string]string{
		`{"made":"up"}`: "made.json has no published format",
		`{"schema_version":"operator.dev/review-threat-model/v1alpha9"}`:                 "has no published format: \"operator.dev/review-threat-model/v1alpha9\" is unknown",
		`{"schema_version":"operator.dev/scenario-template/v1alpha1","template_id":"x"}`: "made.json does not have the format operator.dev/scenario-template/v1alpha1",
	} {
		w := &Work{Task: Task{ID: "made", check: func(*Work, context.Context, []Output) (Result, error) {
			return Result{Files: []File{{Name: "made.json", Type: "application/json", Content: []byte(text)}}}, nil
		}}}
		result, err := w.Finish(context.Background(), nil)
		var correction *contracts.ArgumentError
		if err == nil || !strings.Contains(err.Error(), says) || errors.As(err, &correction) || len(result.Files) != 0 {
			t.Fatal(text, err)
		}
	}
}
