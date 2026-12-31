//go:build linux || darwin

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/capabilities"
	"github.com/intrusiveai/operator_sandbox/internal/dockercontrol"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/source"
	"github.com/intrusiveai/operator_sandbox/internal/staging"
)

func generateCommand(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	return generateCommandWith(ctx, args, stdout, stderr, defaults, installedTask())
}

func generateCommandWith(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	if len(args) > 0 {
		if task, err := modes.TaskOf(args[0]); err == nil {
			switch args = args[1:]; task.ID {
			case "environment-blueprint":
				return generateBlueprint(ctx, task, args, stdout, stderr, defaults, deps)
			case "scenario-template":
				return generateTemplate(ctx, task, args, stdout, stderr, defaults, deps)
			case "scenario-bundle":
				return generateBundle(ctx, task, args, stdout, stderr, defaults, deps)
			}
		}
	}
	fmt.Fprintf(stderr, "usage: operatorctl generate %s ...\n", taskNames(contracts.ModeArtifactGeneration))
	return 2
}

const (
	blueprintUsage = "operatorctl generate environment-blueprint --architecture FILE --source DIR --image NAME@sha256:HASH --output DIR [--template FILE [--bundle-output DIR [--target-profile FILE]]] [--threat-model FILE] [--cryptography FILE] [--vulnerability FILE] [--include PATTERN] [--exclude PATTERN] [--collection ID] [--print] [--config PATH]"
	templateUsage  = "operatorctl generate scenario-template --intent FILE --output DIR [--collection ID] [--print] [--config PATH]"
	bundleUsage    = "operatorctl generate scenario-bundle --template FILE (--blueprint DIR [--target-profile FILE] | --environment DIR | --capabilities FILE [--target-profile FILE]) --output DIR [--architecture FILE] [--threat-model FILE] [--cryptography FILE] [--vulnerability FILE] [--collection ID] [--print] [--config PATH]"
)

func generateTemplate(ctx context.Context, task modes.Task, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	f := flag.NewFlagSet("generate "+task.ID, flag.ContinueOnError)
	f.SetOutput(stderr)
	var options taskFlags
	options.bind(f, defaults)
	intent := f.String("intent", "", "text file that says what to find out, in your own words")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || options.output == "" || options.config == "" || *intent == "" {
		fmt.Fprintln(stderr, "usage:", templateUsage)
		return 2
	}
	return runTask(ctx, options, stdout, stderr, defaults, deps, func(hostconfig.Config) (preparedTask, error) {
		raw, err := readText("--intent", *intent)
		if err != nil {
			return preparedTask{}, err
		}
		mask := source.NewMask()
		described, err := modes.IntentMaterial(mask.Prose("intent", string(raw)))
		return preparedTask{work: &modes.Work{Task: task, Materials: []modes.Material{described}}, inputs: []inputReceipt{{Role: "intent", Digest: contracts.RawDigest(raw)}}, masked: mask.Masked()}, err
	})
}

// bundleTask prepares the campaign that writes a scenario bundle.
type bundleTask struct {
	task    modes.Task
	options taskFlags
	target  targetFlags
}

// documents reads and checks the files that do not depend on the environment.
func (b *bundleTask) documents() (preparedTask, error) {
	out := preparedTask{work: &modes.Work{Task: b.task}}
	err := out.add("template", "--template", b.options.template, modes.TemplateMaterial)
	if err == nil {
		err = b.options.addReviews(&out)
	}
	return out, err
}

func (b *bundleTask) prepare(ctx context.Context) func(hostconfig.Config) (preparedTask, error) {
	return func(config hostconfig.Config) (preparedTask, error) {
		out, err := b.documents()
		if err != nil {
			return out, err
		}
		_, profile, export, err := b.target.loadTarget(ctx, config)
		if err != nil {
			return out, err
		}
		policy, err := profile.Resolve(capabilities.Planned(export))
		if err != nil {
			return out, err
		}
		out.work.Materials = append(out.work.Materials, modes.CapabilityMaterial(export.PublicJSON(), export.NativeJSON())...)
		if refs := export.Withheld(policy.CapabilityPolicy()); len(refs) > 0 {
			restrictions, err := modes.RestrictionMaterial(refs)
			if err != nil {
				return out, err
			}
			out.work.Materials = append(out.work.Materials, restrictions)
		}
		out.inputs = append(out.inputs, inputReceipt{Role: "capabilities", Name: export.TargetID(), Digest: contracts.RawDigest(export.PublicJSON())}, profileInput(profile))
		return out, nil
	}
}

// check finds, before a blueprint campaign that a bundle follows, what would stop the
// bundle whatever the blueprint turns out to be.
func (b *bundleTask) check(defaults hostconfig.Paths) error {
	if _, err := b.documents(); err != nil {
		return err
	}
	loaded, err := hostconfig.Load(b.options.config, defaults)
	if err != nil {
		return err
	}
	if _, err = b.target.loadProfile(loaded.Config); err != nil {
		return err
	}
	directory, err := filepath.Abs(b.options.output)
	if err != nil {
		return err
	}
	blueprint, err := filepath.Abs(b.target.blueprint)
	if err != nil {
		return err
	}
	if inside, err := filepath.Rel(directory, blueprint); err != nil || filepath.IsLocal(inside) {
		return errors.New("--bundle-output must be another directory than --output, and not hold it")
	}
	destination, err := staging.OpenDestination(directory)
	if err != nil {
		return fmt.Errorf("--bundle-output: %w", err)
	}
	return destination.Abandon()
}

func generateBundle(ctx context.Context, task modes.Task, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	f := flag.NewFlagSet("generate "+task.ID, flag.ContinueOnError)
	f.SetOutput(stderr)
	b := bundleTask{task: task}
	b.options.bind(f, defaults)
	b.options.bindArchitecture(f)
	b.options.bindReviews(f)
	b.target.bind(f)
	b.target.bindBlueprint(f)
	f.StringVar(&b.options.template, "template", "", "scenario-template.json")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || b.options.output == "" || b.options.config == "" || b.options.template == "" || !b.target.valid() || !b.target.named() {
		fmt.Fprintln(stderr, "usage:", bundleUsage)
		return 2
	}
	return runTask(ctx, b.options, stdout, stderr, defaults, deps, b.prepare(ctx))
}

func generateBlueprint(ctx context.Context, task modes.Task, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	f := flag.NewFlagSet("generate "+task.ID, flag.ContinueOnError)
	f.SetOutput(stderr)
	var options taskFlags
	options.bind(f, defaults)
	options.bindSource(f)
	options.bindArchitecture(f)
	options.bindReviews(f)
	f.StringVar(&options.template, "template", "", "scenario-template.json with scenarios to test in the environment")
	image := f.String("image", "", "the application's image in local Docker, as NAME@sha256:HASH")
	bundleOutput := f.String("bundle-output", "", "also create the scenario bundle, in this new or empty directory; needs --template")
	profile := f.String("target-profile", "", "private TargetProfile file for the bundle")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || options.source == "" || options.output == "" || options.config == "" || options.architecture == "" || *image == "" || *bundleOutput != "" && options.template == "" || *bundleOutput == "" && *profile != "" {
		fmt.Fprintln(stderr, "usage:", blueprintUsage)
		return 2
	}
	then, err := modes.TaskOf("scenario-bundle")
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	bundle := bundleTask{task: then, options: options, target: targetFlags{blueprint: options.output, profile: *profile}}
	bundle.options.output = *bundleOutput
	if *bundleOutput != "" {
		if err := bundle.check(defaults); err != nil {
			fmt.Fprintln(stderr, "cannot use the inputs for the scenario bundle:", err)
			return 2
		}
	}
	code := runTask(ctx, options, stdout, stderr, defaults, deps, func(config hostconfig.Config) (preparedTask, error) {
		none := preparedTask{}
		validator, err := modes.NewValidator(ctx, config.Interceptor.Executable)
		if err != nil {
			return none, err
		}
		docker, err := dockercontrol.New(config.Docker.Executable)
		if err != nil {
			return none, err
		}
		inspected, err := docker.InspectApplication(ctx, config.Docker.Endpoint, *image)
		if err != nil {
			return none, err
		}
		described, masked, err := modes.ImageMaterial(*image, inspected)
		if err != nil {
			return none, err
		}
		prepared, err := options.readSource(ctx, task, stderr)
		if err != nil {
			return none, err
		}
		name, digest, _ := strings.Cut(*image, "@")
		prepared.work.Validator, prepared.work.Materials = validator, append(prepared.work.Materials, described)
		prepared.inputs, prepared.masked = append(prepared.inputs, inputReceipt{Role: "image", Name: name, Digest: digest}), masked
		return prepared, nil
	})
	if code != 0 || *bundleOutput == "" {
		return code
	}
	// A second campaign of the same mode, with its own receipt.
	if code = runTask(ctx, bundle.options, stdout, stderr, defaults, deps, bundle.prepare(ctx)); code != 0 {
		fmt.Fprintf(stderr, "The blueprint is finished and stays in %s. To create only the bundle, use operatorctl generate scenario-bundle with --blueprint and that directory.\n", options.output)
	}
	return code
}

// readText reads a file that the customer wrote in their own words.
func readText(option, name string) ([]byte, error) {
	raw, err := readInput(name)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", option, err)
	}
	if !utf8.Valid(raw) {
		return nil, fmt.Errorf("%s: %s is not UTF-8 text", option, name)
	}
	return raw, nil
}

const inputLimit = 32 << 20

// readInput reads one document that the customer names on the command line.
func readInput(name string) ([]byte, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil {
		return nil, err
	} else if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", name)
	}
	raw, err := io.ReadAll(io.LimitReader(file, inputLimit+1))
	if err == nil && len(raw) > inputLimit {
		err = fmt.Errorf("%s is larger than %d MiB", name, inputLimit>>20)
	}
	return raw, err
}
