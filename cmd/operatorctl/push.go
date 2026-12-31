//go:build linux || darwin

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/console"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
)

const pushUsage = "operatorctl push [--collection NAME] [--testing ai-agent|post-quantum] [--name NAME] [--config PATH] PATH..."

// pushReceipt is all that standard output holds.
type pushReceipt struct {
	Version    string         `json:"api_version"`
	Console    string         `json:"console"`
	Collection string         `json:"collection,omitempty"`
	Files      []pushedFile   `json:"files"`
	LeftOut    []console.Left `json:"left_out"`
}

type pushedFile struct {
	Path string `json:"path,omitempty"` // none for a manifest that was made for the push
	console.Stored
}

type pushOptions struct{ config, collection, testing, name string }

func pushCommand(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	return pushCommandWith(ctx, args, stdout, stderr, defaults, installedConsole)
}

// pushCommandWith sends files to the console. Whatever goes wrong before the first of them
// is sent is an argument, a file or a setting to correct, and exits with 2.
func pushCommandWith(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, dial dialConsole) int {
	f := flag.NewFlagSet("push", flag.ContinueOnError)
	f.SetOutput(stderr)
	var o pushOptions
	f.StringVar(&o.config, "config", "", "private installation configuration")
	f.StringVar(&o.collection, "collection", "", "collection to put the files in; not needed when their receipts name one")
	f.StringVar(&o.testing, "testing", "", "ai-agent or post-quantum: what a target profile is for")
	f.StringVar(&o.name, "name", "", "name for post-quantum requirements, whose file holds none")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() == 0 || slices.ContainsFunc(f.Args(), func(p string) bool { return p == "" || strings.HasPrefix(p, "-") }) {
		fmt.Fprintln(stderr, "usage:", pushUsage, "\n       Options come before the files and folders.")
		return 2
	}
	stop := func(err error) int {
		fmt.Fprintf(stderr, "Nothing was sent: %v\n", err)
		return 2
	}
	items, left, err := console.Find(ctx, f.Args()...)
	if err != nil {
		return stop(err)
	}
	printFound(stderr, items, left)
	if err = o.settle(items); err != nil {
		return stop(err)
	}
	client, config, err := openConsole(ctx, o.config, defaults, dial)
	if err != nil {
		return stop(err)
	}
	defer client.Close()
	if items, err = addManifests(ctx, config, items, stderr); err != nil {
		return stop(err)
	}
	archives, err := console.Pack(ctx, items)
	if err != nil {
		return stop(err)
	}
	where := config.Console.URL
	if o.collection != "" {
		where += ", collection " + o.collection
	}
	fmt.Fprintf(stderr, "Sending to %s (files: %d)...\n", where, len(archives))
	stored, err := client.Push(ctx, o.collection, o.testing, archives)
	if err != nil {
		fmt.Fprintf(stderr, "The files were not stored: %v\n", err)
		var refusal *console.Refusal
		if errors.As(err, &refusal) {
			explainRefusal(ctx, stderr, config, refusal, items)
		}
		return 1
	}
	receipt, added := pushReceipt{Version: "operator.dev/console-push/v1alpha1", Console: config.Console.URL, Collection: o.collection, Files: []pushedFile{}, LeftOut: append([]console.Left{}, left...)}, 0
	for i, s := range stored {
		receipt.Files = append(receipt.Files, pushedFile{items[i].Path, s})
		if s.Added {
			added++
		}
	}
	fmt.Fprintf(stderr, "The console has them all. New: %d of %d.\n", added, len(stored))
	if json.NewEncoder(stdout).Encode(receipt) != nil {
		return 1
	}
	return 0
}

func printFound(stderr io.Writer, items []*console.Item, left []console.Left) {
	if len(items) > 0 {
		fmt.Fprintln(stderr, "Found:")
	}
	for _, i := range items {
		fmt.Fprintf(stderr, "  %-21s  %s\n", i.Kind.ID, i.Path)
	}
	if len(left) > 0 {
		fmt.Fprintln(stderr, "Left out:")
	}
	for _, l := range left {
		fmt.Fprintf(stderr, "  %s: %s\n", l.Path, l.Reason)
	}
}

// settle works out what the files do not say themselves, or says what to add.
func (o *pushOptions) settle(items []*console.Item) error {
	if len(items) == 0 {
		return errors.New("none of these is a file that the console stores")
	}
	if o.testing != "" && o.testing != "ai-agent" && o.testing != "post-quantum" {
		return errors.New("--testing is ai-agent or post-quantum")
	}
	needed, names, unnamed := false, []string{}, []*console.Item{}
	for _, i := range items {
		switch i.Kind.ID {
		case console.Profile:
			if o.testing == "" {
				return fmt.Errorf("%s does not say which kind of testing it is for: add --testing ai-agent or --testing post-quantum", i.Path)
			}
		case console.Requirements:
			unnamed = append(unnamed, i)
		}
		if !i.Kind.Named {
			needed = true
			if i.Collection != "" && !slices.Contains(names, i.Collection) {
				names = append(names, i.Collection)
			}
		}
	}
	switch {
	case len(unnamed) == 1 && !campaign.ValidID(o.name):
		return fmt.Errorf("%s holds no name: give it one with --name, of up to 128 letters, digits and . _ : -", unnamed[0].Path)
	case len(unnamed) > 1:
		return fmt.Errorf("--name can name one requirements file, and there are %d: send each by itself", len(unnamed))
	case len(unnamed) == 0 && o.name != "":
		return errors.New("--name is for post-quantum requirements, and there are none here")
	case len(unnamed) == 1:
		unnamed[0].Name = o.name
	}
	if o.collection == "" && needed {
		switch len(names) {
		case 0:
			return errors.New("the files do not say which collection they belong to: add --collection NAME")
		case 1:
			o.collection = names[0]
		default:
			return fmt.Errorf("the files name more than one collection (%s): say which with --collection, or send them separately", strings.Join(names, ", "))
		}
	}
	if o.collection != "" && !campaign.ValidID(o.collection) {
		return errors.New(invalidCollection)
	}
	return nil
}

// addManifests gives each blueprint Interceptor's record of it, without which the console
// does not take it. A record that is already there, as beside a bundle, is used if it
// describes this same environment.
func addManifests(ctx context.Context, config hostconfig.Config, items []*console.Item, stderr io.Writer) ([]*console.Item, error) {
	for _, b := range slices.Clone(items) {
		if b.Kind.ID != console.Blueprint {
			continue
		}
		made, err := manifestOf(ctx, config, b)
		if err != nil {
			return nil, fmt.Errorf("the console takes the blueprint %s only with its capability manifest, which Interceptor makes: %w", b.Path, err)
		}
		if !slices.ContainsFunc(items, func(i *console.Item) bool {
			return i.Kind.ID == console.Manifest && i.Environment == b.Environment
		}) {
			items = append(items, made)
			fmt.Fprintf(stderr, "Added:\n  %-21s  made by Interceptor for %s\n", made.Kind.ID, b.Path)
		}
	}
	return items, nil
}

// manifestOf also learns from the manifest which environment the blueprint is.
func manifestOf(ctx context.Context, config hostconfig.Config, blueprint *console.Item) (*console.Item, error) {
	raw, err := nativeManifest(ctx, config, blueprint.Path)
	if err != nil {
		return nil, err
	}
	made, err := console.ManifestOf(raw)
	if err == nil {
		blueprint.Environment = made.Environment
	}
	return made, err
}

// explainRefusal shows each file that the console refused or misses, and where a missing
// one is if it is near the file that needs it.
func explainRefusal(ctx context.Context, stderr io.Writer, config hostconfig.Config, refusal *console.Refusal, items []*console.Item) {
	for _, r := range refusal.Files {
		what := strings.TrimSpace(r.Kind + " " + r.Name)
		if r.Archive > 0 && r.Archive <= len(items) && items[r.Archive-1].Path != "" {
			what = items[r.Archive-1].Path
		}
		fmt.Fprintf(stderr, "  %s: %s\n", what, r.Reason)
	}
	near := map[string][]*console.Item{}
	for _, m := range refusal.Missing {
		fmt.Fprintf(stderr, "  missing: %s %s, needed by %s\n", m.Kind, m.Digest, m.NeededBy)
		for _, i := range items {
			if i.Kind.ID != m.NeededBy || i.Path == "" {
				continue
			}
			folder, err := filepath.Abs(i.Folder())
			if err != nil {
				continue
			}
			folder = filepath.Dir(folder)
			if near[folder] == nil {
				near[folder] = console.Near(ctx, folder)
			}
			if there := slices.IndexFunc(near[folder], func(o *console.Item) bool {
				if o.Kind.ID == console.Blueprint && m.Kind == console.Blueprint && o.Environment == "" {
					_, _ = manifestOf(ctx, config, o) // Without it, this is not known to be the one.
				}
				return o.Is(m.Kind, m.Digest)
			}); there >= 0 {
				found := near[folder][there]
				add := found.Folder()
				if found.Kind.Named {
					add = found.Path
				}
				fmt.Fprintf(stderr, "    It is here. Add it to the command: %s\n", add)
				break
			}
		}
	}
}
