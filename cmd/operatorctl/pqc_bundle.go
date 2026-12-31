//go:build linux || darwin

package main

import (
	"context"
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
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

const (
	bundleFile       = "scenario-bundle.json"
	pqcReceiptSchema = "urn:operator:schema:pqc-bundle-receipt:v1alpha2"
)

// pqcBundleReceipt is written beside the bundle and printed. Its published format is
// pqc-bundle-receipt.schema.json.
type pqcBundleReceipt struct {
	Version   string          `json:"schema_version"`
	Outputs   []outputReceipt `json:"outputs"`
	Inputs    []inputReceipt  `json:"inputs"`
	Versions  versionsReceipt `json:"versions"`
	TargetID  string          `json:"target_id"`
	Tested    []string        `json:"tested"`
	NotTested []pqc.NotTested `json:"not_tested"`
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
	inputs := []inputReceipt{{Role: "requirements", Digest: contracts.RawDigest(raw)}}
	var connections []pqc.Connection
	if *cryptography != "" {
		review, err := readInput(*cryptography)
		if err == nil {
			connections, err = reviewedConnections(review, selection.blueprint)
		}
		if err != nil {
			return fail("cannot use the cryptography review", err)
		}
		inputs = append(inputs, inputReceipt{Role: "cryptography", Digest: contracts.RawDigest(review)})
	}
	inputs = append(inputs, inputReceipt{Role: "capabilities", Name: export.TargetID(), Digest: contracts.RawDigest(export.PublicJSON())}, profileInput(profile))
	bundle, notTested, err := pqc.Create(wanted, export.PublicJSON(), connections)
	if err != nil {
		return fail("cannot create the scenario bundle", err)
	}
	// The checks of a launch that need no running target, before anything is written.
	if err = preparation.CheckPlanned(catalog, profile, export, bundle); err != nil {
		return fail("cannot create the scenario bundle", err)
	}
	plan, err := pqc.ReadPlan(bundle)
	if err != nil {
		return fail("cannot read the scenario bundle", err)
	}
	receipt := pqcBundleReceipt{Version: outputs.Version(pqcReceiptSchema), Outputs: []outputReceipt{}, Inputs: inputs, Versions: versionsReceipt{Operator: operatorVersion}, TargetID: export.TargetID(), Tested: []string{}, NotTested: notTested, Connections: connections}
	for _, scenario := range plan.Scenarios {
		receipt.Tested = append(receipt.Tested, scenario.Test.Interface)
	}
	files := map[string][]byte{}
	for _, f := range append([]modes.File{{Name: bundleFile, Type: "application/json", Content: bundle}}, modes.CapabilityFiles(export.PublicJSON(), export.NativeJSON())...) {
		files[f.Name] = f.Content
		receipt.Outputs = append(receipt.Outputs, outputReceipt{Name: f.Name, Type: f.Type, Bytes: int64(len(f.Content)), Digest: contracts.RawDigest(f.Content)})
	}
	if files[receiptFile], err = encodeReceipt(receipt); err != nil {
		return fail("cannot write the receipt", err)
	}
	if err = staging.SaveDirectory(ctx, directory, nil, files, bundleFile); err != nil {
		return fail("cannot write the output directory", err)
	}
	fmt.Fprintf(stderr, "Wrote %d files and %s to %s.\n", len(receipt.Outputs), receiptFile, directory)
	return writeReceipt(stdout, stderr, receipt, 0)
}

// reviewedConnections matches the review's connections with the environment, by what the
// blueprint's receipt says about each.
func reviewedConnections(review []byte, blueprint string) ([]pqc.Connection, error) {
	receipt, err := readInput(filepath.Join(blueprint, receiptFile))
	if err != nil {
		return nil, fmt.Errorf("the blueprint's receipt: %w", err)
	}
	return modes.Connections(review, receipt)
}
