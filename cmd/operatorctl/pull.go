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

	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/console"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
)

const pullUsage = `operatorctl pull --collection NAME [--test CAMPAIGN_ID] [--type KIND] [--version N] --output DIR [--config PATH]
       operatorctl pull --template NAME [--version N] --output DIR [--config PATH]
       operatorctl pull (--target-profile | --requirements) NAME [--version N] --output FILE [--config PATH]`

// pullReceipt is all that standard output holds.
type pullReceipt struct {
	Version    string       `json:"api_version"`
	Console    string       `json:"console"`
	Collection string       `json:"collection,omitempty"`
	Output     string       `json:"output"`
	Files      []pulledFile `json:"files"`
	// Complete is false when something that was asked for is not among the files.
	Complete     bool              `json:"complete"`
	NotPermitted []string          `json:"not_permitted"`
	Deleted      []console.Missing `json:"deleted"`
}

type pulledFile struct {
	Path     string `json:"path"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	Campaign string `json:"campaign_id,omitempty"`
	Number   int    `json:"version"`
	Digest   string `json:"sha256"`
}

type pullOptions struct {
	config, collection, test, kind, template, profile, requirements, output string
	version                                                                 int
}

func pullCommand(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	return pullCommandWith(ctx, args, stdout, stderr, defaults, installedConsole)
}

func pullCommandWith(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, dial dialConsole) int {
	f := flag.NewFlagSet("pull", flag.ContinueOnError)
	f.SetOutput(stderr)
	var o pullOptions
	f.StringVar(&o.config, "config", "", "private installation configuration")
	f.StringVar(&o.collection, "collection", "", "collection to fetch the latest files of")
	f.StringVar(&o.test, "test", "", "campaign ID of a test: fetch exactly what it used, its report and its export")
	f.StringVar(&o.kind, "type", "", "fetch only this kind of file")
	f.StringVar(&o.template, "template", "", "scenario template to fetch; intrusive/NAME is one of INTRUSIVE.AI's own")
	f.StringVar(&o.profile, "target-profile", "", "target profile to fetch")
	f.StringVar(&o.requirements, "requirements", "", "post-quantum requirements to fetch")
	f.IntVar(&o.version, "version", 0, "version to fetch instead of the latest")
	f.StringVar(&o.output, "output", "", "new or empty directory, or new file; parent must exist")
	if f.Parse(args) != nil {
		return 2
	}
	numbered := false
	f.Visit(func(g *flag.Flag) { numbered = numbered || g.Name == "version" })
	if err := o.check(numbered); err != nil || f.NArg() != 0 {
		if err != nil {
			fmt.Fprintln(stderr, err)
		}
		fmt.Fprintln(stderr, "usage:", pullUsage)
		return 2
	}
	stop := func(err error) int {
		fmt.Fprintln(stderr, err)
		return 2
	}
	client, config, err := openConsole(ctx, o.config, defaults, dial)
	if err != nil {
		return stop(err)
	}
	defer client.Close()
	output, err := filepath.Abs(o.output)
	if err != nil {
		return stop(fmt.Errorf("cannot use --output: %w", err))
	}
	var destination *staging.Destination
	if o.profile+o.requirements != "" {
		if _, err = os.Lstat(output); err == nil {
			err = errors.New("the output file must be new")
		} else if errors.Is(err, os.ErrNotExist) {
			_, err = os.Stat(filepath.Dir(output))
		}
	} else {
		destination, err = staging.OpenDestination(output)
	}
	if err != nil {
		return stop(fmt.Errorf("cannot use --output: %w", err))
	}
	receipt := pullReceipt{Version: "operator.dev/console-pull/v1alpha1", Console: config.Console.URL, Collection: o.collection, Output: output, Files: []pulledFile{}, NotPermitted: []string{}, Deleted: []console.Missing{}}
	if err = o.pull(ctx, client, destination, &receipt, stderr); err != nil {
		if destination != nil {
			err = errors.Join(err, destination.Abandon())
		}
		fmt.Fprintf(stderr, "Nothing was fetched: %v\n", err)
		return 1
	}
	fmt.Fprintf(stderr, "Wrote to %s (files: %d).\n", output, len(receipt.Files))
	if json.NewEncoder(stdout).Encode(receipt) != nil {
		return 1
	}
	return 0
}

func (o pullOptions) check(numbered bool) error {
	named, name := 0, o.collection
	for _, n := range []string{o.collection, strings.TrimPrefix(o.template, "intrusive/"), o.profile, o.requirements} {
		if n != "" {
			named, name = named+1, n
		}
	}
	kind, known := console.KindOf(o.kind)
	ids := []string{}
	for _, k := range console.Kinds {
		ids = append(ids, k.ID)
	}
	switch {
	case named != 1 || o.output == "":
		return errors.New("pull needs --output and one of --collection, --template, --target-profile and --requirements")
	case !campaign.ValidID(name):
		return errors.New("a name is up to 128 letters, digits and . _ : -, and starts with a letter or digit")
	case o.collection == "" && o.test+o.kind != "":
		return errors.New("--test and --type go with --collection")
	case o.test != "" && !campaign.ValidID(o.test):
		return errors.New("--test is a campaign ID")
	case o.kind != "" && !known:
		return fmt.Errorf("--type is one of %s", strings.Join(ids, ", "))
	case numbered && o.version < 1:
		return errors.New("--version is a number from 1")
	case numbered && o.collection != "" && (o.kind == "" || o.test != ""):
		return errors.New("each kind of file has versions of its own: use --version with --type, and without --test")
	case numbered && kind.Named:
		return fmt.Errorf("versions of a %s are its own, not the collection's: use --%s NAME --version N", kind.ID, map[string]string{console.Template: "template", console.Profile: "target-profile", console.Requirements: "requirements"}[kind.ID])
	}
	return nil
}

func (o pullOptions) find(ctx context.Context, client *console.Client) (console.Listing, error) {
	switch {
	case o.template != "":
		return client.Search(ctx, console.Template, "", o.template, o.version)
	case o.profile != "":
		return client.Search(ctx, console.Profile, "", o.profile, o.version)
	case o.requirements != "":
		return client.Search(ctx, console.Requirements, "", o.requirements, o.version)
	case o.version > 0:
		return client.Search(ctx, o.kind, o.collection, "", o.version)
	}
	return client.Collection(ctx, o.collection, o.test)
}

// wants reports whether a kind of file is among what was asked for. Reports and exports
// can be large, so they are fetched only when they are.
func (o pullOptions) wants(id string) bool {
	kind, _ := console.KindOf(id)
	if o.kind != "" {
		return o.kind == id
	}
	return o.test != "" || !kind.Test
}

// pull fetches everything into a private folder, checks it, and then moves it into place.
func (o pullOptions) pull(ctx context.Context, client *console.Client, destination *staging.Destination, receipt *pullReceipt, stderr io.Writer) error {
	found, err := o.find(ctx, client)
	if err != nil {
		return err
	}
	files, unknown, tests := []console.File{}, []string{}, []string{}
	for _, f := range found.Files {
		if _, known := console.KindOf(f.Kind); !known {
			unknown = append(unknown, f.Kind)
		} else if o.wants(f.Kind) {
			files = append(files, f)
		} else if o.kind == "" && !slices.Contains(tests, f.Campaign) {
			tests = append(tests, f.Campaign)
		}
	}
	for _, kind := range found.NotPermitted {
		if o.wants(kind) && !slices.Contains(receipt.NotPermitted, kind) {
			receipt.NotPermitted = append(receipt.NotPermitted, kind)
		}
	}
	for _, d := range found.Deleted {
		if o.wants(d.Kind) {
			receipt.Deleted = append(receipt.Deleted, d)
		}
	}
	receipt.Complete = len(receipt.NotPermitted)+len(receipt.Deleted)+len(unknown) == 0
	if !receipt.Complete {
		fmt.Fprintln(stderr, "This is not everything:")
		for _, kind := range receipt.NotPermitted {
			fmt.Fprintf(stderr, "  %s: the key may not read this kind\n", kind)
		}
		for _, d := range receipt.Deleted {
			fmt.Fprintf(stderr, "  %s %s: the test used it, and it was deleted\n", d.Kind, d.Digest)
		}
		for _, kind := range unknown {
			fmt.Fprintf(stderr, "  %q: this version of Operator does not know this kind\n", kind)
		}
	}
	if len(files) == 0 {
		return errors.New("the console has none of the files that were asked for, or the key may not read them")
	}
	if len(tests) > 0 {
		fmt.Fprintf(stderr, "Reports and exports are not included. Fetch those of a test with --test: %s\n", strings.Join(tests, ", "))
	}
	folders := console.Folders(files, o.collection == "" || o.kind != "")
	fetch := func(n int, folder string) (string, error) {
		f := files[n]
		fmt.Fprintf(stderr, "Fetching %s, version %d...\n", strings.TrimSpace(f.Kind+" "+f.Name), f.Version)
		receipt.Files = append(receipt.Files, pulledFile{Path: folders[n], ID: f.ID, Kind: f.Kind, Name: f.Name, Campaign: f.Campaign, Number: f.Version, Digest: f.Digest})
		return client.Fetch(ctx, f, folder)
	}
	if destination == nil {
		if len(files) != 1 {
			return fmt.Errorf("the console has %d files of that name", len(files))
		}
		return pullFile(receipt.Output, func(folder string) (string, error) { return fetch(0, folder) })
	}
	return destination.Fill(func(directory string) ([]string, error) {
		for n := range files {
			folder := filepath.Join(directory, folders[n])
			if !filepath.IsLocal(filepath.Join(".", folders[n])) {
				return nil, fmt.Errorf("the console names a file %q, which cannot be a folder", folders[n])
			}
			if err := os.MkdirAll(folder, 0700); err != nil {
				return nil, err
			}
			if entries, err := os.ReadDir(folder); err != nil || len(entries) > 0 {
				return nil, errors.Join(fmt.Errorf("the console has more than one file for the folder %q; ask for one with --type and --test", folders[n]), err)
			}
			if _, err := fetch(n, folder); err != nil {
				return nil, err
			}
		}
		entries, err := os.ReadDir(directory)
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names, err
	})
}

// pullFile keeps only the main file, under the name that was asked for.
func pullFile(output string, fetch func(folder string) (string, error)) (err error) {
	folder, err := os.MkdirTemp(filepath.Dir(output), ".operator-")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(folder)) }()
	main, err := fetch(folder)
	if err != nil {
		return err
	}
	return os.Link(filepath.Join(folder, main), output) // never replaces a file
}
