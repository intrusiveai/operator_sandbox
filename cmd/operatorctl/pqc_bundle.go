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
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/contractstore"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/pqc"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
	"github.com/intrusiveai/operator_sandbox/internal/targetprofile"
)

const bundleFile = "scenario-bundle.json"

type pqcBundleReceipt struct {
	APIVersion   string          `json:"api_version"`
	BundleFile   string          `json:"bundle_file"`
	BundleDigest string          `json:"bundle_digest"`
	TargetID     string          `json:"target_id"`
	Tested       []string        `json:"tested"`
	NotTested    []pqc.NotTested `json:"not_tested"`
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
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || *config == "" || *requirements == "" || *output == "" || !selection.valid() || (selection.environment == "" && selection.capabilities == "") {
		fmt.Fprintln(stderr, "pqc-bundle create requires --requirements, --environment and --output")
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
	c := loaded.Config.Contract
	installed, err := contractstore.LoadRuntime(ctx, c.Directory, contracts.PackageIdentity{Version: c.Version, Digest: c.Digest})
	if err != nil {
		return fail("cannot verify installed contract", err)
	}
	profileFile, public, err := selection.resolve()
	if err != nil {
		return fail("invalid target selection", err)
	}
	if profileFile == "" {
		profileFile = loaded.Config.Target.ProfileFile
	}
	profile, err := targetprofile.LoadWithLimit(profileFile, loaded.Config.Target.MaxOperationTimeoutMS)
	if err != nil {
		return fail("cannot load target profile", err)
	}
	catalog := installed.Protocol().Catalog()
	export, err := capabilities.LoadExport(ctx, catalog, public, profile.Settings().TargetID)
	if err != nil {
		return fail("cannot load the environment's capability export", err)
	}
	raw, err := staging.Capture(ctx, source, contracts.ControlLimit)
	if err != nil {
		return fail("cannot read the requirements file", err)
	}
	wanted, err := pqc.ParseRequirements(raw)
	if err != nil {
		return fail("cannot create the scenario bundle", err)
	}
	bundle, notTested, err := pqc.Create(wanted, export.PublicJSON(), export.TargetID(), export.SourceDigest())
	if err != nil {
		return fail("cannot create the scenario bundle", err)
	}
	// The same checks as `operatorctl validate`, before anything is written.
	parsed, err := capabilities.ParseBundle(catalog, bundle)
	if err == nil {
		_, err = capabilities.CheckAuthoring(parsed, export)
	}
	if err != nil {
		return fail("cannot create the scenario bundle", err)
	}
	if err = staging.SaveDirectory(ctx, directory, nil, map[string][]byte{bundleFile: bundle}, bundleFile); err != nil {
		return fail("cannot write the output directory", err)
	}
	plan, err := pqc.ReadPlan(bundle)
	if err != nil {
		return fail("cannot read the scenario bundle", err)
	}
	receipt := pqcBundleReceipt{APIVersion: "operator.dev/pqc-bundle-receipt/v1alpha1", BundleFile: filepath.Join(directory, bundleFile), BundleDigest: contracts.RawDigest(bundle), TargetID: export.TargetID(), Tested: []string{}, NotTested: notTested}
	for _, scenario := range plan.Scenarios {
		receipt.Tested = append(receipt.Tested, scenario.Test.Interface)
	}
	if json.NewEncoder(stdout).Encode(receipt) != nil {
		return 1
	}
	return 0
}
