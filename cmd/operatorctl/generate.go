//go:build linux || darwin

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/dockercontrol"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/modes"
)

func generateCommand(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	return generateCommandWith(ctx, args, stdout, stderr, defaults, installedTask())
}

func generateCommandWith(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	if len(args) > 0 {
		if task, err := modes.TaskOf(args[0]); err == nil && task.ID == "environment-blueprint" {
			return generateBlueprint(ctx, task, args[1:], stdout, stderr, defaults, deps)
		}
	}
	fmt.Fprintf(stderr, "usage: operatorctl generate %s ...\n", taskNames(contracts.ModeArtifactGeneration))
	return 2
}

func generateBlueprint(ctx context.Context, task modes.Task, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths, deps taskDependencies) int {
	f := flag.NewFlagSet("generate "+task.ID, flag.ContinueOnError)
	f.SetOutput(stderr)
	var options taskFlags
	options.bind(f, defaults)
	options.bindSource(f)
	summary := f.String("architecture", "", "architecture.json written by operatorctl review architecture")
	image := f.String("image", "", "the application's image in local Docker, as NAME@sha256:HASH")
	if f.Parse(args) != nil {
		return 2
	}
	if f.NArg() != 0 || options.source == "" || options.output == "" || options.config == "" || *summary == "" || *image == "" {
		fmt.Fprintln(stderr, "usage: operatorctl generate environment-blueprint --architecture FILE --source DIR --image NAME@sha256:HASH --output DIR [--include PATTERN] [--exclude PATTERN] [--collection ID] [--print] [--config PATH]")
		return 2
	}
	return runTask(ctx, options, stdout, stderr, defaults, deps, func(config hostconfig.Config) (preparedTask, error) {
		none := preparedTask{}
		written, err := readInput(*summary)
		if err != nil {
			return none, fmt.Errorf("--architecture: %w", err)
		}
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
		copied, err := options.copySource(ctx, stderr)
		if err != nil {
			return none, err
		}
		architecture, err := modes.ArchitectureMaterial(written, copied)
		if err != nil {
			return none, err
		}
		name, digest, _ := strings.Cut(*image, "@")
		return preparedTask{
			work:   &modes.Work{Task: task, Source: copied, Validator: validator, Materials: []modes.Material{architecture, described}},
			inputs: []inputReceipt{{Role: "architecture", Digest: contracts.RawDigest(written)}, {Role: "image", Name: name, Digest: digest}},
			masked: masked,
		}, nil
	})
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
