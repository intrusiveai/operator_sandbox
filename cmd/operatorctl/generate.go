//go:build linux || darwin

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/dockercontrol"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/source"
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
	templateUsage = "operatorctl generate scenario-template --intent FILE --output DIR [--collection ID] [--print] [--config PATH]"
	bundleUsage   = "operatorctl generate scenario-bundle --template FILE (--environment DIR | --capabilities FILE [--target-profile FILE]) --output DIR [--threat-model FILE] [--collection ID] [--print] [--config PATH]"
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

func generateBundle(ctx context.Context, task modes.Task, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	f := flag.NewFlagSet("generate "+task.ID, flag.ContinueOnError)
	f.SetOutput(stderr)
	var options taskFlags
	options.bind(f, defaults)
	var selection targetFlags
	selection.bind(f)
	template := f.String("template", "", "scenario-template.json")
	threats := f.String("threat-model", "", "threat-model.json written by operatorctl review threat-model")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || options.output == "" || options.config == "" || *template == "" || !selection.valid() || selection.environment == "" && selection.capabilities == "" {
		fmt.Fprintln(stderr, "usage:", bundleUsage)
		return 2
	}
	return runTask(ctx, options, stdout, stderr, defaults, deps, func(config hostconfig.Config) (preparedTask, error) {
		out := preparedTask{work: &modes.Work{Task: task}}
		add := func(role, option, file string, read func([]byte) (modes.Material, error)) error {
			raw, err := readInput(file)
			if err != nil {
				return fmt.Errorf("%s: %w", option, err)
			}
			m, err := read(raw)
			out.work.Materials = append(out.work.Materials, m)
			out.inputs = append(out.inputs, inputReceipt{Role: role, Digest: contracts.RawDigest(raw)})
			return err
		}
		if err := add("template", "--template", *template, modes.TemplateMaterial); err != nil {
			return out, err
		}
		if *threats != "" {
			if err := add("threat-model", "--threat-model", *threats, modes.ThreatModelMaterial); err != nil {
				return out, err
			}
		}
		_, export, err := selection.loadExport(ctx, config)
		if err != nil {
			return out, err
		}
		out.work.Materials = append(out.work.Materials, modes.CapabilityMaterial(export.PublicJSON(), export.NativeJSON())...)
		out.inputs = append(out.inputs, inputReceipt{Role: "capabilities", Name: export.TargetID(), Digest: contracts.RawDigest(export.PublicJSON())})
		return out, nil
	})
}

func generateBlueprint(ctx context.Context, task modes.Task, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	f := flag.NewFlagSet("generate "+task.ID, flag.ContinueOnError)
	f.SetOutput(stderr)
	var options taskFlags
	options.bind(f, defaults)
	options.bindSource(f)
	options.bindArchitecture(f)
	image := f.String("image", "", "the application's image in local Docker, as NAME@sha256:HASH")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || options.source == "" || options.output == "" || options.config == "" || options.architecture == "" || *image == "" {
		fmt.Fprintln(stderr, "usage: operatorctl generate environment-blueprint --architecture FILE --source DIR --image NAME@sha256:HASH --output DIR [--include PATTERN] [--exclude PATTERN] [--collection ID] [--print] [--config PATH]")
		return 2
	}
	return runTask(ctx, options, stdout, stderr, defaults, deps, func(config hostconfig.Config) (preparedTask, error) {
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
