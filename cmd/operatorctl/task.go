//go:build linux || darwin

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/hostrun"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
	"github.com/intrusiveai/operator_sandbox/internal/source"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
	"github.com/intrusiveai/operator_sandbox/internal/startrequest"
	"github.com/intrusiveai/operator_sandbox/internal/workerjob"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

const (
	receiptFile   = "receipt.json"
	receiptSchema = "urn:operator:schema:task-receipt:v1alpha1"
)

// taskReceipt describes one review, generation or report campaign and its files. It is
// written beside them and is all that standard output holds. Its published format is
// task-receipt.schema.json.
type taskReceipt struct {
	Version    string `json:"schema_version"`
	CampaignID string `json:"campaign_id"`
	Collection string `json:"collection,omitempty"`
	Mode       string `json:"mode"`
	Task       string `json:"task"`
	Status     string `json:"status"` // finished or failed
	// The time the campaign was created, which purge and reports use too.
	CreatedAt string           `json:"created_at"`
	Outputs   []outputReceipt  `json:"outputs"`
	Inputs    []inputReceipt   `json:"inputs"`
	Versions  versionsReceipt  `json:"versions"`
	Model     string           `json:"model,omitempty"`
	Masked    []source.Masked  `json:"masked"`
	Skipped   []source.Skipped `json:"skipped"`
	modes.Outcome
}

type outputReceipt struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Bytes  int64  `json:"size_bytes"`
	Digest string `json:"sha256"`
}

type inputReceipt struct {
	Role     string   `json:"role"`
	Name     string   `json:"name,omitempty"`
	Digest   string   `json:"sha256"`
	Commit   string   `json:"commit,omitempty"`
	Modified *bool    `json:"modified,omitempty"`
	Include  []string `json:"include,omitempty"`
	Exclude  []string `json:"exclude,omitempty"`
}

// The image reference names the Harness version; its digest identifies the bytes.
type versionsReceipt struct {
	Operator      string `json:"operator"`
	Contract      string `json:"contract,omitempty"`
	HarnessImage  string `json:"harness_image,omitempty"`
	HarnessDigest string `json:"harness_image_digest,omitempty"`
	Interceptor   string `json:"interceptor,omitempty"`
}

// preparedTask is a campaign's work with what its receipt says about the inputs.
type preparedTask struct {
	work   *modes.Work
	inputs []inputReceipt
	masked []source.Masked
}

func newTaskReceipt(prepared preparedTask, selection hostrun.Selection) taskReceipt {
	work := prepared.work
	r := taskReceipt{Version: outputs.Version(receiptSchema), CampaignID: selection.CampaignID, Collection: selection.Collection, Mode: work.Task.Mode, Task: work.Task.ID, Status: "failed", CreatedAt: time.Now().UTC().Truncate(time.Second).Format(time.RFC3339Nano), Outputs: []outputReceipt{}, Inputs: []inputReceipt{}, Versions: versionsReceipt{Operator: operatorVersion}, Masked: []source.Masked{}, Skipped: []source.Skipped{}, Outcome: modes.Outcome{Gaps: []string{}}}
	if work.Source != nil && !work.Task.Records {
		index := work.Source.Index()
		r.Inputs = append(r.Inputs, inputReceipt{Role: "source", Digest: index.Digest, Commit: index.Commit, Modified: index.Modified, Include: index.Include, Exclude: index.Exclude})
		r.Masked, r.Skipped = index.Masked, index.Skipped
	}
	r.Inputs, r.Masked = append(r.Inputs, prepared.inputs...), append(slices.Clip(r.Masked), prepared.masked...)
	if work.Validator != nil {
		r.Versions.Interceptor = work.Validator.Version.Product
	}
	return r
}

// record adds what the campaign's own records say.
func (r *taskReceipt) record(outcome reporting.TaskOutcome) {
	m := outcome.Manifest
	r.CreatedAt, r.Model, r.Outcome = m.CreatedAt, outcome.Model, outcome.Outcome
	r.Versions.Operator, r.Versions.Contract, r.Versions.HarnessImage, r.Versions.HarnessDigest = outcome.OperatorVersion, m.Contract.Version, outcome.HarnessImage, m.ImageDigest
	for _, f := range outcome.Files {
		r.Outputs = append(r.Outputs, outputReceipt{Name: f.Name, Type: f.Type, Bytes: f.Bytes, Digest: f.Digest})
	}
}

type taskDependencies struct {
	freeze func(context.Context, string, hostconfig.Paths, hostrun.Selection) (startrequest.Request, error)
	run    func(context.Context, string, string, string) (workerjob.Result, error)
	read   func(context.Context, string, string) (reporting.TaskOutcome, error)
	tested func(context.Context, string, string) (reporting.Recorded, map[string]string, error)
}

func installedTask() taskDependencies {
	return taskDependencies{freeze: freezeStart, run: func(ctx context.Context, root, id, digest string) (workerjob.Result, error) {
		return workerjob.Run(ctx, root, id, digest, operatorVersion)
	}, read: reporting.ReadTask, tested: reporting.ReadTested}
}

func freezeStart(ctx context.Context, file string, paths hostconfig.Paths, selection hostrun.Selection) (startrequest.Request, error) {
	inputs, err := hostrun.LoadInputs(ctx, file, paths, selection)
	if err != nil {
		return startrequest.Request{}, err
	}
	return startrequest.New(inputs)
}

// taskFlags are the options that every review and generation command shares.
type taskFlags struct {
	config, output, collection, source, architecture, context, template string
	threats, cryptography, vulnerabilities                              string
	include, exclude                                                    stringsFlag
	print                                                               bool
}

func (t *taskFlags) bind(f *flag.FlagSet, defaults hostconfig.Paths) {
	f.StringVar(&t.config, "config", defaults.ConfigFile, "private installation configuration")
	f.StringVar(&t.output, "output", "", "new or empty directory for the files; parent must exist")
	f.StringVar(&t.collection, "collection", "", "your own ID for grouping related campaigns")
	f.BoolVar(&t.print, "print", false, "also show the files on standard error")
}

func (t *taskFlags) bindSource(f *flag.FlagSet) {
	f.StringVar(&t.source, "source", "", "directory of the application's source")
	f.Var(&t.include, "include", "only take files that match this pattern (repeatable)")
	f.Var(&t.exclude, "exclude", "leave out files that match this pattern (repeatable)")
}

func (t *taskFlags) bindArchitecture(f *flag.FlagSet) {
	f.StringVar(&t.architecture, "architecture", "", "architecture.json written by operatorctl review architecture")
}

// bindReviews adds the other reviews, which a generation task can take into account.
func (t *taskFlags) bindReviews(f *flag.FlagSet) {
	f.StringVar(&t.threats, "threat-model", "", "threat-model.json written by operatorctl review threat-model")
	f.StringVar(&t.cryptography, "cryptography", "", "cryptography.json written by operatorctl review cryptography")
	f.StringVar(&t.vulnerabilities, "vulnerability", "", "vulnerability.json written by operatorctl review vulnerability")
}

// addReviews gives the task the review documents that the customer names, each by the
// name of its review task.
func (t *taskFlags) addReviews(p *preparedTask) error {
	for _, r := range []struct{ task, file string }{{"architecture", t.architecture}, {"threat-model", t.threats}, {"cryptography", t.cryptography}, {"vulnerability", t.vulnerabilities}} {
		if r.file == "" || p.work.Material(r.task) != nil {
			continue
		}
		if err := p.add(r.task, "--"+r.task, r.file, func(raw []byte) (modes.Material, error) {
			return modes.ReviewMaterial(r.task, raw, p.work.Source)
		}); err != nil {
			return err
		}
	}
	return nil
}

func taskNames(mode string) string {
	names := []string{}
	for _, t := range modes.Tasks() {
		if t.Mode == mode && !t.Records {
			names = append(names, t.ID)
		}
	}
	return strings.Join(names, "|")
}

func reviewCommand(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	return reviewCommandWith(ctx, args, stdout, stderr, defaults, installedTask())
}

func reviewCommandWith(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	usage := func() int {
		fmt.Fprintf(stderr, "usage: operatorctl review %s --source DIR --output DIR [--context FILE] [--include PATTERN] [--exclude PATTERN] [--collection ID] [--print] [--config PATH]\n       Every task except architecture also needs --architecture FILE and accepts --template FILE.\n", taskNames(contracts.ModeCodeReview))
		return 2
	}
	if len(args) == 0 {
		return usage()
	}
	task, err := modes.TaskOf(args[0])
	if err != nil || task.Mode != contracts.ModeCodeReview {
		return usage()
	}
	f := flag.NewFlagSet("review "+task.ID, flag.ContinueOnError)
	f.SetOutput(stderr)
	var options taskFlags
	options.bind(f, defaults)
	options.bindSource(f)
	f.StringVar(&options.context, "context", "", "text file with what the reviewer should know, in your own words")
	if task.Architecture {
		options.bindArchitecture(f)
		f.StringVar(&options.template, "template", "", "scenario-template.json with scenarios that the review must also answer")
	}
	if f.Parse(args[1:]) != nil {
		return 2
	}
	if f.NArg() != 0 || options.source == "" || options.output == "" || options.config == "" || task.Architecture && options.architecture == "" {
		return usage()
	}
	return runTask(ctx, options, stdout, stderr, defaults, deps, func(hostconfig.Config) (preparedTask, error) {
		return options.readSource(ctx, task, stderr)
	})
}

// add gives the task a document that the customer names on the command line.
func (p *preparedTask) add(role, option, file string, read func([]byte) (modes.Material, error)) error {
	raw, err := readInput(file)
	if err != nil {
		return fmt.Errorf("%s: %w", option, err)
	}
	m, err := read(raw)
	p.work.Materials = append(p.work.Materials, m)
	p.inputs = append(p.inputs, inputReceipt{Role: role, Digest: contracts.RawDigest(raw)})
	return err
}

// readSource prepares a task that works from source, from what the customer adds to it
// and, where the task needs one, from the architecture summary of that same source.
func (t *taskFlags) readSource(ctx context.Context, task modes.Task, stderr io.Writer) (preparedTask, error) {
	var summary []byte
	if task.Architecture {
		var err error
		if summary, err = readInput(t.architecture); err != nil {
			return preparedTask{}, fmt.Errorf("--architecture: %w", err)
		}
	}
	copied, err := t.copySource(ctx, stderr)
	if err != nil {
		return preparedTask{}, err
	}
	out := preparedTask{work: &modes.Work{Task: task, Source: copied}}
	if t.context != "" {
		raw, err := readText("--context", t.context)
		if err != nil {
			return preparedTask{}, err
		}
		mask := copied.Mask()
		said, err := modes.ContextMaterial(mask.Prose("context", string(raw)))
		if err != nil {
			return preparedTask{}, fmt.Errorf("--context: %w", err)
		}
		out.work.Materials = append(out.work.Materials, said)
		out.inputs = append(out.inputs, inputReceipt{Role: "context", Digest: contracts.RawDigest(raw)})
		out.masked = mask.Masked()
	}
	if task.Architecture {
		described, err := modes.ReviewMaterial("architecture", summary, copied)
		if err != nil {
			return preparedTask{}, err
		}
		out.work.Materials = append(out.work.Materials, described)
		out.inputs = append(out.inputs, inputReceipt{Role: "architecture", Digest: contracts.RawDigest(summary)})
	}
	if t.template != "" {
		if err := out.add("template", "--template", t.template, modes.TemplateMaterial); err != nil {
			return preparedTask{}, err
		}
	}
	if err := t.addReviews(&out); err != nil {
		return preparedTask{}, err
	}
	return out, nil
}

// copySource takes the one copy of the source that the campaign works from.
func (t *taskFlags) copySource(ctx context.Context, stderr io.Writer) (*source.Copy, error) {
	fmt.Fprintln(stderr, "Copying the source and masking secrets...")
	copied, err := source.Freeze(ctx, t.source, source.Options{Include: t.include, Exclude: t.exclude})
	if err != nil {
		return nil, err
	}
	index := copied.Index()
	fmt.Fprintf(stderr, "Copied %d files; masked %d secrets; skipped %d files.\n", len(index.Files), len(index.Masked), len(index.Skipped))
	return copied, nil
}

// runTask runs one campaign without a live target, from its inputs to the files in
// the customer's directory. It never asks a question or waits for approval.
func runTask(ctx context.Context, options taskFlags, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies, prepare func(hostconfig.Config) (preparedTask, error)) int {
	if options.collection != "" && !campaign.ValidID(options.collection) {
		fmt.Fprintln(stderr, invalidCollection)
		return 2
	}
	loaded, err := hostconfig.Load(options.config, defaults)
	if err != nil {
		fmt.Fprintln(stderr, "cannot load host configuration:", err)
		return 2
	}
	directory, err := filepath.Abs(options.output)
	if err != nil {
		fmt.Fprintln(stderr, "cannot use --output:", err)
		return 2
	}
	destination, err := staging.OpenDestination(directory)
	if err != nil {
		fmt.Fprintln(stderr, "cannot use --output:", err)
		return 2
	}
	delivered := false
	defer func() {
		if !delivered {
			if err := destination.Abandon(); err != nil {
				fmt.Fprintln(stderr, "cannot remove the unused output directory:", err)
			}
		}
	}()
	prepared, err := prepare(loaded.Config)
	if err != nil {
		fmt.Fprintln(stderr, "cannot use the inputs:", err)
		return 2
	}
	work := prepared.work
	root := loaded.Config.State.Root
	selection := hostrun.NewSelection("")
	selection.RunDirectory = modes.TaskDirectory(root, selection.CampaignID)
	selection.Task, selection.Collection = work.Task.ID, options.collection
	request, code := saveTask(ctx, options.config, defaults, root, work, selection, stderr, deps)
	if code != 0 {
		return code
	}
	fmt.Fprintf(stderr, "Campaign %s started: %s, %s.\n", selection.CampaignID, work.Task.Mode, work.Task.ID)
	result, runErr := deps.run(ctx, root, selection.StartRequestID, request.Digest)

	// What follows belongs to a campaign that has ended, so an interrupt must not
	// lose its files.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	receipt := newTaskReceipt(prepared, selection)
	outcome, err := deps.read(ctx, root, selection.CampaignID)
	if err == nil {
		receipt.record(outcome)
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(stderr, "cannot read the campaign's records:", err)
	}
	if runErr != nil {
		printWorkerFailure(stderr, result.Code, result.Diagnostic, result.CompletionRecording)
	}
	if len(outcome.Files) == 0 {
		receipt.Failure = outcome.Stopped
		if receipt.Failure == "" && result.Diagnostic != nil {
			receipt.Failure = result.Diagnostic.Message
		}
		if receipt.Failure == "" {
			receipt.Failure = "The campaign ended without accepted files."
		}
		fmt.Fprintf(stderr, "No files were written. %s\nSee: operatorctl inspect --campaign %s\n", receipt.Failure, selection.CampaignID)
		return writeReceipt(stdout, stderr, receipt, 1)
	}
	receipt.Status = "finished"
	files := []staging.NamedFile{}
	for _, f := range outcome.Files {
		files = append(files, staging.NamedFile{Name: f.Name, Content: f.Content})
	}
	raw, err := encodeReceipt(receipt)
	if err == nil {
		err = destination.Deliver(ctx, append(files, staging.NamedFile{Name: receiptFile, Content: raw}))
	}
	if err != nil {
		receipt.Status, receipt.Failure = "failed", "The files could not be written to the output directory: "+err.Error()
		fmt.Fprintf(stderr, "%s\nThe campaign kept them. Copy them with: operatorctl export --campaign %s --output DIR\n", receipt.Failure, selection.CampaignID)
		return writeReceipt(stdout, stderr, receipt, 1)
	}
	delivered = true
	if options.print {
		for _, f := range outcome.Files {
			fmt.Fprintf(stderr, "\n--- %s ---\n%s\n", f.Name, f.Content)
		}
	}
	fmt.Fprintf(stderr, "Wrote %d files and %s to %s.\n", len(outcome.Files), receiptFile, directory)
	return writeReceipt(stdout, stderr, receipt, 0)
}

// saveTask keeps the inputs and the start with the campaign. A failure removes
// the inputs again; once the start is saved they belong to the campaign.
func saveTask(ctx context.Context, config string, defaults hostconfig.Paths, root string, work *modes.Work, selection hostrun.Selection, stderr io.Writer, deps taskDependencies) (snapshot startrequest.Snapshot, code int) {
	err := modes.CreateTaskFolder(root)
	if err == nil {
		defer func() {
			if code != 0 {
				if err := os.RemoveAll(selection.RunDirectory); err != nil {
					fmt.Fprintln(stderr, "cannot remove the unused source copy:", err)
				}
			}
		}()
		err = work.Save(ctx, selection.RunDirectory)
	}
	if err != nil {
		fmt.Fprintln(stderr, "cannot save the campaign's inputs:", err)
		return snapshot, 1
	}
	request, err := deps.freeze(ctx, config, defaults, selection)
	if err != nil {
		fmt.Fprintln(stderr, "campaign input validation failed:", err)
		return snapshot, 2
	}
	request.ExecutionMode = "foreground"
	if snapshot, err = startrequest.Save(ctx, request); err != nil {
		fmt.Fprintln(stderr, "cannot save campaign start:", err)
		return snapshot, 1
	}
	return snapshot, 0
}

func encodeReceipt(r taskReceipt) ([]byte, error) {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), outputs.Check(receiptFile, raw)
}

func writeReceipt(stdout, stderr io.Writer, r taskReceipt, code int) int {
	raw, err := encodeReceipt(r)
	if err == nil {
		_, err = stdout.Write(raw)
	}
	if err != nil {
		fmt.Fprintln(stderr, "cannot write the receipt:", err)
		return 1
	}
	return code
}
