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
	"syscall"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/contractstore"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/interceptorcli"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
	"github.com/intrusiveai/operator_sandbox/internal/targetprofile"
)

// targetFlags name the environment. Only commands that generate a bundle take a
// blueprint; the others work with the export that was stored beside the bundle.
type targetFlags struct{ environment, profile, capabilities, blueprint string }

func (s *targetFlags) bind(f *flag.FlagSet) {
	f.StringVar(&s.environment, "environment", "", "administrator environment directory")
	f.StringVar(&s.profile, "target-profile", "", "private TargetProfile file")
	f.StringVar(&s.capabilities, "capabilities", "", "public capability export with source companion")
}
func (s *targetFlags) bindBlueprint(f *flag.FlagSet) {
	f.StringVar(&s.blueprint, "blueprint", "", "directory of the environment blueprint; Operator gets its capabilities from the installed Interceptor program")
}
func (s targetFlags) valid() bool {
	return (s.environment == "" || (s.profile == "" && s.capabilities == "")) && (s.blueprint == "" || (s.environment == "" && s.capabilities == ""))
}

// named reports whether the command line says which environment is meant.
func (s targetFlags) named() bool { return s.environment+s.capabilities+s.blueprint != "" }

// Selection is explicit CLI input. Nothing in a scenario chooses a host path.
func (s targetFlags) resolve() (profile, public string, err error) {
	if !s.valid() {
		return "", "", errors.New("environment and explicit target selectors are exclusive")
	}
	if s.environment != "" {
		dir, e := filepath.Abs(s.environment)
		if e != nil {
			return "", "", e
		}
		info, e := os.Lstat(dir)
		if e != nil {
			return "", "", e
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || !info.IsDir() || info.Mode().Perm()&0022 != 0 || (st.Uid != 0 && st.Uid != uint32(os.Geteuid())) {
			return "", "", hostconfig.ErrPrivate
		}
		return filepath.Join(dir, "target-profile.json"), filepath.Join(dir, "capabilities.json"), nil
	}
	if s.profile != "" {
		profile, err = filepath.Abs(s.profile)
		if err != nil {
			return "", "", err
		}
	}
	if s.capabilities != "" {
		public, err = filepath.Abs(s.capabilities)
	}
	return
}

// loadProfile reads the selected target profile, or else the installed one.
func (s targetFlags) loadProfile(config hostconfig.Config) (*targetprofile.Profile, error) {
	file, _, err := s.resolve()
	if err != nil {
		return nil, fmt.Errorf("invalid target selection: %w", err)
	}
	if file == "" {
		file = config.Target.ProfileFile
	}
	if file == "" {
		return nil, errors.New("cannot load target profile: name one with --target-profile, or set target.profile_file in the Operator configuration")
	}
	profile, err := targetprofile.LoadWithLimit(file, config.Target.MaxOperationTimeoutMS)
	if err != nil {
		return nil, fmt.Errorf("cannot load target profile: %w", err)
	}
	return profile, nil
}

// profileInput names the target profile in the receipt of a bundle.
func profileInput(p *targetprofile.Profile) inputReceipt {
	return inputReceipt{Role: "target-profile", Name: p.Settings().ID, Digest: p.Digest()}
}

// loadTarget returns what the selected environment offers, verified against the
// installed contract, and the target profile that restricts its use.
func (s targetFlags) loadTarget(ctx context.Context, config hostconfig.Config) (*contracts.Catalog, *targetprofile.Profile, *capabilities.Export, error) {
	installed, err := contractstore.LoadRuntime(ctx, config.Contract.Directory, contracts.PackageIdentity{Version: config.Contract.Version, Digest: config.Contract.Digest})
	if err != nil {
		return nil, nil, nil, fmt.Errorf("cannot verify installed contract: %w", err)
	}
	profile, err := s.loadProfile(config)
	if err != nil {
		return nil, nil, nil, err
	}
	catalog, id := installed.Protocol().Catalog(), profile.Settings().TargetID
	var export *capabilities.Export
	if s.blueprint != "" {
		export, err = describe(ctx, catalog, config, profile, s.blueprint)
	} else if _, public, e := s.resolve(); e != nil {
		err = e
	} else {
		export, err = capabilities.LoadExport(ctx, catalog, public, id)
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("cannot load the environment's capabilities: %w", err)
	}
	return catalog, profile, export, nil
}

// describe has the installed Interceptor program say what a blueprint offers.
func describe(ctx context.Context, catalog *contracts.Catalog, config hostconfig.Config, profile *targetprofile.Profile, blueprint string) (*capabilities.Export, error) {
	if profile.HTTP() != nil {
		return nil, errors.New("--blueprint needs a target profile for Interceptor; the selected one describes a direct HTTP target")
	}
	native, err := nativeManifest(ctx, config, blueprint)
	if err != nil {
		return nil, err
	}
	return capabilities.FromNative(catalog, native, profile.Settings().TargetID)
}

// nativeManifest is Interceptor's own record of what a blueprint offers.
func nativeManifest(ctx context.Context, config hostconfig.Config, blueprint string) ([]byte, error) {
	directory, err := filepath.Abs(blueprint)
	if err != nil {
		return nil, err
	}
	program, err := interceptorcli.New(config.Interceptor.Executable)
	if err != nil {
		return nil, err
	}
	if _, err = program.Version(ctx); err != nil {
		return nil, err
	}
	return program.Manifest(ctx, directory)
}

func exportCapabilities(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	f := flag.NewFlagSet("capabilities export", flag.ContinueOnError)
	f.SetOutput(stderr)
	config := f.String("config", defaults.ConfigFile, "private installation configuration")
	output := f.String("output", "", "new public JSON file; parent must exist")
	native := f.String("native", "", "offline Interceptor capability JSON to project")
	var selection targetFlags
	selection.bind(f)
	if f.Parse(args) != nil || f.NArg() != 0 || *output == "" || *config == "" || !selection.valid() || (*native != "" && (selection.environment != "" || selection.capabilities != "")) {
		return 2
	}
	loaded, err := hostconfig.Load(*config, defaults)
	if err != nil {
		fmt.Fprintln(stderr, "cannot load configuration")
		return 1
	}
	c := loaded.Config.Contract
	installed, err := contractstore.LoadRuntime(ctx, c.Directory, contracts.PackageIdentity{Version: c.Version, Digest: c.Digest})
	if err != nil {
		fmt.Fprintln(stderr, "cannot verify installed contract")
		return 1
	}
	profileFile, public, err := selection.resolve()
	if err != nil {
		fmt.Fprintln(stderr, "invalid target selection")
		return 1
	}
	if profileFile == "" {
		profileFile = loaded.Config.Target.ProfileFile
	}
	profile, err := targetprofile.LoadWithLimit(profileFile, loaded.Config.Target.MaxOperationTimeoutMS)
	if err != nil {
		fmt.Fprintln(stderr, "cannot load private target profile")
		return 1
	}
	var exported *capabilities.Export
	if *native != "" && profile.HTTP() != nil {
		fmt.Fprintln(stderr, "HTTP capabilities are derived from the target profile")
		return 2
	}
	if *native != "" {
		name, e := filepath.Abs(*native)
		if e != nil {
			return 2
		}
		raw, e := staging.Capture(ctx, name, contracts.OrdinaryLimit)
		if e != nil {
			fmt.Fprintln(stderr, "cannot read native capability export")
			return 1
		}
		exported, err = capabilities.FromNative(installed.Protocol().Catalog(), raw, profile.Settings().TargetID)
	} else if public != "" {
		exported, err = capabilities.LoadExport(ctx, installed.Protocol().Catalog(), public, profile.Settings().TargetID)
	} else if profile.HTTP() != nil {
		exported, err = capabilities.FromHTTP(installed.Protocol().Catalog(), profile.HTTP(), profile.Settings().TargetID)
	} else {
		fmt.Fprintln(stderr, "capability export requires --native, --capabilities or --environment")
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "capability verification failed")
		return 1
	}
	destination, err := filepath.Abs(*output)
	if err != nil {
		return 2
	}
	if err = exported.Save(ctx, destination); err != nil {
		fmt.Fprintln(stderr, "cannot publish capability export")
		return 1
	}
	if json.NewEncoder(stdout).Encode(map[string]string{"api_version": "operator.dev/capability-export-receipt/v1alpha1", "target_id": exported.TargetID(), "capability_source_digest": exported.SourceDigest(), "capability_projection_digest": exported.ProjectionDigest(), "public_digest": contracts.RawDigest(exported.PublicJSON()), "native_digest": contracts.RawDigest(exported.NativeJSON())}) != nil {
		return 1
	}
	return 0
}
