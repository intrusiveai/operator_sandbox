//go:build linux || darwin

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/pqc"
	"github.com/intrusiveai/operator_sandbox/internal/preparation"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
)

const bundleFile = "scenario-bundle.json"

type pqcBundleReceipt struct {
	APIVersion   string          `json:"api_version"`
	BundleFile   string          `json:"bundle_file"`
	BundleDigest string          `json:"bundle_digest"`
	TargetID     string          `json:"target_id"`
	Tested       []string        `json:"tested"`
	NotTested    []pqc.NotTested `json:"not_tested"`
	// Connections are those that the cryptography review lists.
	Connections []pqc.Connection `json:"connections,omitempty"`
}

// createPQCBundle writes the test plan for an environment without a model: the
// environment and the customer's requirements determine it completely.
func createPQCBundle(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	f := flag.NewFlagSet("pqc-bundle create", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", defaults.ConfigFile, "private installation configuration")
	requirements := f.String("requirements", "", "post-quantum requirements JSON")
	output := f.String("output", "", "new directory for the scenario bundle; parent must exist")
	var selection targetFlags
	selection.bind(f)
	selection.bindBlueprint(f)
	cryptography := f.String("cryptography", "", "cryptography.json written by operatorctl review cryptography; needs --blueprint with its receipt.json")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || *config == "" || *requirements == "" || *output == "" || !selection.valid() || !selection.named() {
		fmt.Fprintln(stderr, "pqc-bundle create requires --requirements, --output and one of --blueprint, --environment and --capabilities")
		return 2
	}
	if *cryptography != "" && selection.blueprint == "" {
		fmt.Fprintln(stderr, "--cryptography needs --blueprint, because the blueprint's receipt.json says what stands for each connection")
		return 2
	}
	fail := func(what string, err error) int {
		fmt.Fprintf(stderr, "%s: %v\n", what, err)
		return 1
	}
	source, err := filepath.Abs(*requirements)
	if err != nil {
		return fail("cannot read the requirements file", err)
	}
	directory, err := filepath.Abs(*output)
	if err != nil {
		return fail("cannot use the output directory", err)
	}
	loaded, err := hostconfig.Load(*config, defaults)
	if err != nil {
		return fail("cannot load host configuration", err)
	}
	catalog, profile, export, err := selection.loadTarget(ctx, loaded.Config)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	raw, err := staging.Capture(ctx, source, contracts.ControlLimit)
	if err != nil {
		return fail("cannot read the requirements file", err)
	}
	wanted, err := pqc.ParseRequirements(raw)
	if err != nil {
		return fail("cannot create the scenario bundle", err)
	}
	var connections []pqc.Connection
	if *cryptography != "" {
		if connections, err = reviewedConnections(*cryptography, selection.blueprint); err != nil {
			return fail("cannot use the cryptography review", err)
		}
	}
	bundle, notTested, err := pqc.Create(wanted, export.PublicJSON(), connections)
	if err != nil {
		return fail("cannot create the scenario bundle", err)
	}
	// The checks of a launch that need no running target, before anything is written.
	if err = preparation.CheckPlanned(catalog, profile, export, bundle); err != nil {
		return fail("cannot create the scenario bundle", err)
	}
	files := map[string][]byte{bundleFile: bundle}
	for _, f := range modes.CapabilityFiles(export.PublicJSON(), export.NativeJSON()) {
		files[f.Name] = f.Content
	}
	if err = staging.SaveDirectory(ctx, directory, nil, files, bundleFile); err != nil {
		return fail("cannot write the output directory", err)
	}
	plan, err := pqc.ReadPlan(bundle)
	if err != nil {
		return fail("cannot read the scenario bundle", err)
	}
	receipt := pqcBundleReceipt{APIVersion: "operator.dev/pqc-bundle-receipt/v1alpha1", BundleFile: filepath.Join(directory, bundleFile), BundleDigest: contracts.RawDigest(bundle), TargetID: export.TargetID(), Tested: []string{}, NotTested: notTested, Connections: connections}
	for _, scenario := range plan.Scenarios {
		receipt.Tested = append(receipt.Tested, scenario.Test.Interface)
	}
	if json.NewEncoder(stdout).Encode(receipt) != nil {
		return 1
	}
	return 0
}

// reviewedConnections matches the review's connections with the environment, by what the
// blueprint's receipt says about each.
func reviewedConnections(review, blueprint string) ([]pqc.Connection, error) {
	raw, err := readInput(review)
	if err != nil {
		return nil, err
	}
	receipt, err := readInput(filepath.Join(blueprint, receiptFile))
	if err != nil {
		return nil, fmt.Errorf("the blueprint's receipt: %w", err)
	}
	return modes.Connections(raw, receipt)
}
