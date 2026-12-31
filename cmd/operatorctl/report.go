//go:build linux || darwin

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/reporting"
	"github.com/intrusiveai/operator_sandbox/internal/startrequest"
)

const reportUsage = "operatorctl report (--run DIR | --campaign ID) --output DIR [--collection ID] [--print] [--config PATH]"

func reportCommand(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	return reportCommandWith(ctx, args, stdout, stderr, defaults, installedTask())
}

// reportCommandWith has Attack Harness analyze a finished test campaign, and writes the
// recorded evidence and that analysis as one JSON report.
func reportCommandWith(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	task, err := modes.TaskOf("report")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	f := flag.NewFlagSet(task.ID, flag.ContinueOnError)
	f.SetOutput(stderr)
	var options taskFlags
	options.bind(f, defaults)
	run := f.String("run", "", "run directory of a finished test campaign; its configuration is used unless --config names another")
	id := f.String("campaign", "", "ID of a finished test campaign")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || options.output == "" || options.config == "" || (*run == "") == (*id == "") {
		fmt.Fprintln(stderr, "usage:", reportUsage)
		return 2
	}
	root, tested := "", *id
	if *run != "" {
		directory, err := filepath.Abs(*run)
		if err != nil {
			fmt.Fprintln(stderr, "cannot use --run:", err)
			return 2
		}
		link, saved, err := startrequest.ObserveLink(ctx, directory)
		if err != nil {
			fmt.Fprintf(stderr, "cannot use --run: %s has no started campaign: %v\n", *run, err)
			return 2
		}
		root, tested = link.StateRoot, link.CampaignID
		named := false
		f.Visit(func(given *flag.Flag) { named = named || given.Name == "config" })
		if !named {
			defaults = saved.Request.Defaults()
			options.config = defaults.ConfigFile
		}
	}
	return runTask(ctx, options, stdout, stderr, defaults, deps, func(config hostconfig.Config) (preparedTask, error) {
		if root == "" {
			root = config.State.Root
		}
		facts, records, err := deps.tested(ctx, root, tested)
		if err != nil {
			return preparedTask{}, fmt.Errorf("cannot read campaign %s: %w", tested, err)
		}
		for _, said := range reporting.Unrecorded(facts.Gaps) {
			fmt.Fprintln(stderr, said)
		}
		work, err := modes.ReportWork(task, facts, records)
		return preparedTask{work: work, inputs: []inputReceipt{{Role: "campaign", Name: tested, Digest: facts.Evidence.Result}}}, err
	})
}
