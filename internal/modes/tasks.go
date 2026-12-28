//go:build linux || darwin

package modes

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/modelestimate"
	"github.com/intrusiveai/operator_sandbox/internal/source"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

//go:embed tasks/*.txt documents/*.json guides
var material embed.FS

type folder struct {
	files fs.FS
	name  string
}

func (f folder) Open(name string) (fs.File, error) { return f.files.Open(path.Join(f.name, name)) }

const (
	// BriefTokens bounds the first message, measured as model requests are.
	BriefTokens  = 8000
	listedInFull = 40
	// OutputLimit bounds everything handed over in one finish_outputs call.
	OutputLimit = 16 << 20
)

var ErrTask = diagnostictext.New("this Operator does not support the campaign's task")

// Task is one kind of work in a mode without a live target. The Harness shows its
// brief and hands back its files, so adding a task needs no contract change.
type Task struct {
	ID, Mode, Title string
	// Source reports whether the model reads a frozen copy of the source.
	Source bool
	// Records reports whether that copy holds the records of a finished test campaign.
	Records bool
	// Architecture reports whether the task starts from an architecture summary.
	Architecture bool
	// Schema describes the task's one document, named after the task. A task without
	// one has its own check.
	Schema string
	guides []guide
	// example is a guide that the brief shows in full.
	example string
	check   func(*Work, context.Context, []Output) (Result, error)
}

var tasks = []Task{
	{ID: "architecture", Mode: contracts.ModeCodeReview, Title: "Architecture summary", Source: true, Schema: architectureSchema},
	{ID: "threat-model", Mode: contracts.ModeCodeReview, Title: "Threat model", Source: true, Architecture: true, Schema: "urn:operator:schema:review-threat-model:v1alpha1"},
	{ID: "cryptography", Mode: contracts.ModeCodeReview, Title: "Cryptography review", Source: true, Architecture: true, Schema: cryptographySchema},
	{ID: "vulnerability", Mode: contracts.ModeCodeReview, Title: "Vulnerability review", Source: true, Architecture: true, Schema: "urn:operator:schema:review-vulnerability:v1alpha1"},
	{ID: "environment-blueprint", Mode: contracts.ModeArtifactGeneration, Title: "Environment blueprint", Source: true, Architecture: true, check: (*Work).blueprint, guides: []guide{
		{"guide:blueprint", "How to write a blueprint. Read this first.", "blueprint.md"},
		{"guide:blueprint-example", "A complete blueprint with its assets", "blueprint"},
		{"guide:blueprint-services", "Every kind of simulated service and the format of its assets", "blueprint-services.md"},
		{"guide:blueprint-encryption", "Encryption levels, trust and the application's own listeners", "blueprint-encryption.md"},
	}},
	{ID: "scenario-template", Mode: contracts.ModeArtifactGeneration, Title: "Scenario template", check: (*Work).template, example: "scenario-template.json"},
	{ID: "scenario-bundle", Mode: contracts.ModeArtifactGeneration, Title: "Scenario bundle", check: (*Work).bundle, guides: []guide{
		{"guide:capabilities", "How to read the capabilities document", "capabilities.md"},
	}},
	{ID: "report", Mode: contracts.ModeArtifactGeneration, Title: "Campaign report", Source: true, Records: true, Schema: analysisSchema, check: (*Work).report, guides: []guide{
		{"guide:evidence", "What each kind of record shows. Read this first.", "evidence.md"},
	}},
}

func Tasks() []Task { return slices.Clone(tasks) }

func TaskOf(id string) (Task, error) {
	at := slices.IndexFunc(tasks, func(t Task) bool { return t.ID == id })
	if at < 0 {
		return Task{}, ErrTask
	}
	return tasks[at], nil
}

// Allows narrows the mode's operations to what the task can use.
func (t Task) Allows(operation string) bool {
	mode, err := Of(t.Mode)
	return err == nil && mode.Allows(operation) && (t.Source || !slices.Contains(contracts.SourceOperations, operation))
}

func (t Task) output() string { return t.ID + ".json" }

// Work is one campaign's task with its material and what was read of it.
type Work struct {
	Task      Task
	Source    *source.Copy
	Materials []Material
	Validator *Validator
	// CheckBundle makes the checks of operatorctl validate.
	CheckBundle func(bundle []byte, targetID string) error
	Reads       source.Reads
}

// File is one finished output. Operator chose its name and checked its content.
type File struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content []byte `json:"-"`
	checked bool   // An input that was verified when it was loaded.
}

// Output is one file, or one part of it, that the model handed over.
type Output struct {
	Name    string
	Content []byte
}

// Brief is the campaign's first message: the task, its format and the source.
func (w *Work) Brief(ctx context.Context) ([]byte, error) {
	instructions, err := material.ReadFile("tasks/" + w.Task.ID + ".txt")
	if err != nil {
		return nil, ErrTask
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Task: %s\n\n%s", w.Task.Title, instructions)
	if w.Task.Schema != "" {
		if err = w.describeDocument(&b); err != nil {
			return nil, err
		}
	}
	if w.Task.example != "" {
		example, err := guideText(w.Task.example)
		if err != nil {
			return nil, err
		}
		b.WriteString("\n")
		b.Write(example)
	}
	w.describeReferences(&b)
	w.describeAdditions(&b)
	if w.Source != nil {
		if w.Task.Records {
			b.WriteString("\n## Records\n\nThe source tools list, search and read them. Cite their lines as sources.\n\n")
		} else {
			w.describeSource(&b)
		}
		fits := func(text string) bool {
			n, err := modelestimate.Reserve(ctx, []byte(b.String()+text), contracts.OrdinaryLimit, 0, 0)
			return err == nil && n.Method != "" && n.EstimatedInputTokens > 0 && n.EstimatedInputTokens <= BriefTokens
		}
		b.WriteString(w.Source.Overview(fits))
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

func (w *Work) describeDocument(b *strings.Builder) error {
	fields, err := outline(w.Task.Schema)
	if err != nil {
		return err
	}
	b.WriteString("\n## What to hand over\n\n")
	fmt.Fprintf(b, "One JSON document. Publish it with artifact_publish, purpose supporting-data, as json, then call\nfinish_outputs with the name %s. A long document can be handed over in parts: publish several\nJSON objects that each hold some of the fields, and name every part %s in one finish_outputs\ncall. A list may continue in another part. Operator adds file paths, source details and coverage.\n\n", w.Task.output(), w.Task.output())
	b.WriteString(format(w.asked(fields)))
	return nil
}

func (w *Work) describeSource(b *strings.Builder) {
	index := w.Source.Index()
	b.WriteString("\n## Source\n\n")
	if index.Commit != "" {
		fmt.Fprintf(b, "Commit %s", index.Commit)
		if index.Modified != nil && *index.Modified {
			b.WriteString(", with uncommitted changes")
		}
		b.WriteString(".\n")
	}
	if names := w.Source.Unlabelled(); len(names) > 0 {
		fmt.Fprintf(b, "Search results in these languages name no function: %s.\n", strings.Join(names, ", "))
	}
	masked, skipped := []string{}, []string{}
	for _, m := range index.Masked {
		masked = append(masked, fmt.Sprintf("%s line %d %s %d", m.File, m.Line, m.Type, m.Number))
	}
	for _, s := range index.Skipped {
		skipped = append(skipped, fmt.Sprintf("%s (%s)", s.Path, s.Reason))
	}
	if len(masked) > listedInFull {
		fmt.Fprintf(b, "Masked secrets: %d places. Search for \\[MASKED: to see each file, line and type.\n", len(masked))
	} else if len(masked) > 0 {
		fmt.Fprintf(b, "Masked secrets: %s.\n", strings.Join(masked, "; "))
	}
	if len(skipped) > listedInFull {
		fmt.Fprintf(b, "Not included: %d files, such as %s.\n", len(skipped), strings.Join(skipped[:5], "; "))
	} else if len(skipped) > 0 {
		fmt.Fprintf(b, "Not included: %s.\n", strings.Join(skipped, "; "))
	}
	b.WriteByte('\n')
}

// Result is accepted work: the files to write, and what it leaves open.
type Result struct {
	Files []File
	Outcome
}

// Finish checks what the model handed over and returns the files to write. The
// error says what to correct.
func (w *Work) Finish(ctx context.Context, given []Output) (Result, error) {
	check := w.Task.check
	if check == nil {
		check = (*Work).review
	}
	result, err := check(w, ctx, given)
	if err != nil {
		return Result{}, err
	}
	for _, f := range result.Files {
		// A blueprint's assets are the application's data, in the form that it uses.
		if f.Type == "application/json" && !f.checked && !strings.HasPrefix(f.Name, assetFolder) {
			if err = outputs.Check(f.Name, f.Content); err != nil {
				return Result{}, err
			}
		}
	}
	return result, nil
}

func (w *Work) review(_ context.Context, given []Output) (Result, error) {
	doc, err := w.handedOver(given)
	if err != nil {
		return Result{}, err
	}
	fields, err := outline(w.Task.Schema)
	if err != nil {
		return Result{}, err
	}
	raw, err := indented(fields, doc)
	if err != nil {
		return Result{}, err
	}
	return Result{Files: []File{{Name: w.Task.output(), Type: "application/json", Content: raw}}, Outcome: Outcome{Gaps: append(w.gaps(), unsettled(doc)...)}}, nil
}

// handedOver joins and checks the parts of the task's one document.
func (w *Work) handedOver(outputs []Output) (map[string]any, error) {
	name, parts := w.Task.output(), [][]byte{}
	for i, o := range outputs {
		if o.Name != name {
			return nil, refused(fmt.Sprintf("/outputs/%d/name", i), fmt.Sprintf("This task's only output is %s. Hand over the document, or each of its parts, under that name.", name))
		}
		parts = append(parts, o.Content)
	}
	if len(parts) == 0 {
		return nil, refused("/outputs", "Hand over "+name+".")
	}
	return w.document(name, w.Task.Schema, parts)
}

// gaps says how much of the source the work rests on.
func (w *Work) gaps() []string {
	gaps, files, unread := []string{}, w.Source.Index().Files, 0
	for _, f := range files {
		if !w.Reads.Opened(f.ID) {
			unread++
		}
	}
	if unread > 0 {
		gaps = append(gaps, fmt.Sprintf("%d of %d source files were not read; the coverage section lists them.", unread, len(files)))
	}
	if names := w.Source.Unlabelled(); len(names) > 0 {
		gaps = append(gaps, "Search results in these languages named no function: "+strings.Join(names, ", ")+".")
	}
	return gaps
}
