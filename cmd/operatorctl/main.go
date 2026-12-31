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
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/campaign"
	"github.com/intrusiveai/operator_sandbox/internal/contractstore"
	"github.com/intrusiveai/operator_sandbox/internal/credentials"
	"github.com/intrusiveai/operator_sandbox/internal/dockercontrol"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/internal/termination"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == credentials.OnePasswordChildCommand {
		os.Exit(credentials.ServeOnePasswordChild(context.Background(), os.Stdin, os.Stdout, "Operator Sandbox", operatorVersion))
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	cancel()
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	var home string
	if runtime.GOOS == "darwin" {
		home, _ = os.UserHomeDir()
	}
	// Unavailable host defaults fail when used, but must not prevent termination
	// with explicit recovery paths (for example a macOS process without HOME).
	defaults, _ := hostconfig.Defaults(runtime.GOOS, home)
	return runWithDefaults(ctx, args, stdout, stderr, defaults)
}

func runWithDefaults(ctx context.Context, args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	if len(args) > 0 && args[0] == "qualify" {
		return qualifyCommand(ctx, args[1:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "install" {
		return installCommand(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) >= 2 && args[0] == "release" {
		return releaseCommand(ctx, args[1], args[2:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "run" {
		return combinedRun(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "generate" {
		return generateCommand(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "review" {
		return reviewCommand(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "push" {
		return pushCommand(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "pull" {
		return pullCommand(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "doctor" {
		return doctor(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "inspect" {
		return observeCampaign(ctx, "status", args[1:], stdout, stderr, defaults)
	}
	if len(args) >= 2 && args[0] == "capabilities" && args[1] == "export" {
		return exportCapabilities(ctx, args[2:], stdout, stderr, defaults)
	}
	if len(args) >= 2 && args[0] == "pqc-bundle" && args[1] == "create" {
		return createPQCBundle(ctx, args[2:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "purge" {
		return purgeCampaign(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "report" {
		return reportCommand(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "export" {
		return exportCampaign(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) >= 3 && args[0] == "campaign" && args[1] == "evidence" && args[2] == "import" {
		return importCampaignEvidence(ctx, args[3:], stdout, stderr, defaults)
	}
	if len(args) >= 3 && args[0] == "campaign" && args[1] == "evidence" && args[2] == "collect" {
		return collectCampaignEvidence(ctx, args[3:], stdout, stderr, defaults)
	}
	if len(args) >= 2 && args[0] == "campaign" && (args[1] == "prepare" || args[1] == "start") {
		return startCampaign(ctx, args[1], args[2:], stdout, stderr, defaults)
	}
	if len(args) > 0 && args[0] == "_worker" {
		return workerCommand(ctx, args[1:], stdout, stderr)
	}
	if len(args) == 1 && args[0] == "version" {
		if json.NewEncoder(stdout).Encode(map[string]string{"api_version": "operator.dev/version/v1alpha1", "version": operatorVersion, "source_commit": releaseSourceCommit, "contract_version": contractstore.SupportedVersion, "contract_digest": contractstore.SupportedDigest, "interceptor_contract_version": interceptor.SupportedContractVersion, "interceptor_contract_sha256": interceptor.SupportedContractSHA256}) != nil {
			return 1
		}
		return 0
	}

	if len(args) >= 2 && args[0] == "campaign" && (args[1] == "status" || args[1] == "logs" || args[1] == "wait") {
		return observeCampaign(ctx, args[1], args[2:], stdout, stderr, defaults)
	}
	if len(args) >= 2 && args[0] == "contract" && args[1] == "build" {
		return buildContract(ctx, args[2:], stdout, stderr)
	}
	if len(args) > 0 && args[0] == "skill" {
		return skillCommand(ctx, args[1:], stdout, stderr, defaults)
	}
	if len(args) > 0 && (args[0] == "submit" || args[0] == "validate") {
		return submissionCommand(ctx, args, stdout, stderr, defaults)
	}
	if len(args) >= 2 && args[0] == "contract" && args[1] == "check" {
		return checkContract(ctx, args[2:], stdout, stderr)
	}
	if len(args) >= 2 && args[0] == "config" && args[1] == "check" {
		return checkConfig(args[2:], stdout, stderr, defaults)
	}
	if len(args) < 2 || args[0] != "campaign" || args[1] != "terminate" {
		fmt.Fprintln(stderr, "usage: operatorctl qualify --plan FILE [--live --output FILE]\n       operatorctl submit --bundle FILE [--capabilities FILE] [--artifacts DIR] --output DIR [--config PATH]\n       operatorctl validate --run DIR [--config PATH]\n       operatorctl config check [--config PATH]\n       operatorctl contract check --package-dir DIR --package-version VERSION --package-digest SHA256\n       operatorctl campaign terminate --campaign ID [--config PATH] [--state-root DIR] [--mode immediate] [--reason user-request] [--request-id HEX32] [--docker-bin PATH]")
		fmt.Fprintln(stderr, "       operatorctl purge (--campaign ID | --all) [--config PATH] [--state-root DIR] [--docker-bin PATH]")
		fmt.Fprintln(stderr, "       operatorctl campaign evidence collect --campaign ID [--config PATH] [--state-root DIR] [--docker-bin PATH]")
		fmt.Fprintln(stderr, "       operatorctl campaign evidence import --campaign ID --session ID --archive FILE [--max-archive-bytes N] [--state-root DIR]")
		fmt.Fprintln(stderr, "       operatorctl export (--run DIR | --campaign ID) --output DIR [--config PATH] [--state-root DIR]")
		fmt.Fprintln(stderr, "       operatorctl campaign status|logs|wait --campaign ID [--config PATH] [--state-root DIR]")
		fmt.Fprintln(stderr, "       operatorctl campaign prepare|start --run DIR [--collection ID] [--service] [--config PATH] [--new-campaign] [--skill DIGEST | --skill-set FILE] [--system-prompt FILE | --system-prompt-append FILE]")
		fmt.Fprintln(stderr, "       operatorctl skill build|import|check|set|remove [options]")
		fmt.Fprintln(stderr, "       operatorctl run --bundle FILE [--environment DIR | [--capabilities FILE] [--target-profile FILE]] --output DIR [--collection ID] [--service] [--wait]")
		fmt.Fprintln(stderr, "       operatorctl capabilities export (--native FILE | --environment DIR | --capabilities FILE) --output FILE [--target-profile FILE]")
		fmt.Fprintln(stderr, "       operatorctl pqc-bundle create --requirements FILE (--blueprint DIR [--target-profile FILE] | --environment DIR | --capabilities FILE [--target-profile FILE]) --output DIR [--cryptography FILE]")
		fmt.Fprintf(stderr, "       operatorctl review %s [--architecture FILE] --source DIR --output DIR [--include PATTERN] [--exclude PATTERN] [--collection ID] [--print]\n", taskNames(contracts.ModeCodeReview))
		fmt.Fprintln(stderr, "       "+blueprintUsage)
		fmt.Fprintf(stderr, "       %s\n       %s\n       %s\n", templateUsage, bundleUsage, reportUsage)
		fmt.Fprintf(stderr, "       %s\n       %s\n", pushUsage, pullUsage)
		fmt.Fprintln(stderr, "       operatorctl inspect --run DIR | --campaign ID [--state-root DIR]")
		fmt.Fprintln(stderr, "       operatorctl doctor [--config PATH] [--offline]")
		fmt.Fprintln(stderr, "       operatorctl contract build --source DIR --output DIR --package-version VERSION")
		return 2
	}
	flags := flag.NewFlagSet("campaign terminate", flag.ContinueOnError)
	flags.SetOutput(stderr)
	id := flags.String("campaign", "", "campaign ID")
	config := flags.String("config", "", "absolute administrator configuration path")
	root := flags.String("state-root", "", "installed private state root")
	mode := flags.String("mode", "immediate", "termination mode (immediate)")
	reason := flags.String("reason", "user-request", "bounded host reason identifier")
	request := flags.String("request-id", "", "optional 32-character lowercase hex request ID")
	executable := flags.String("docker-bin", "", "absolute Docker CLI executable; defaults to PATH lookup")
	if err := flags.Parse(args[2:]); err != nil {
		return 2
	}
	provided := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if *request == "" {
		*request = termination.NewRequestID()
	}
	if flags.NArg() != 0 || *id == "" || *mode != "immediate" || !campaign.ValidStopRequest(*request, *reason) ||
		(provided["config"] && *config == "") || (provided["state-root"] && *root == "") || (provided["docker-bin"] && *executable == "") {
		fmt.Fprintln(stderr, "invalid termination arguments")
		return 2
	}
	// Explicit recovery paths bypass a broken default configuration. An explicit
	// --config always means that exact file must load successfully.
	if *config != "" || *root == "" {
		name := *config
		if name == "" {
			name = defaults.ConfigFile
		}
		loaded, err := hostconfig.Load(name, defaults)
		if err != nil && (*config != "" || !errors.Is(err, os.ErrNotExist)) {
			fmt.Fprintln(stderr, "cannot load host configuration:", err)
			fmt.Fprintln(stderr, "for emergency recovery, omit --config and supply --state-root (and --docker-bin if needed)")
			return 2
		}
		if err == nil {
			if *root == "" {
				*root = loaded.Config.State.Root
			}
			if *executable == "" {
				*executable = loaded.Config.Docker.Executable
			}
		}
	}
	if *root == "" {
		*root = defaults.StateRoot
	}
	if !filepath.IsAbs(*root) {
		fmt.Fprintln(stderr, "state root must be absolute")
		return 2
	}
	docker, err := dockercontrol.New(*executable)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	receipt := termination.New(docker).Terminate(ctx, *root, *id, *request, *reason)
	if err := json.NewEncoder(stdout).Encode(receipt); err != nil {
		return 1
	}
	if !receipt.Successful() {
		return 1
	}
	return 0
}

func checkConfig(args []string, stdout, stderr io.Writer, defaults hostconfig.Paths) int {
	flags := flag.NewFlagSet("config check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	name := flags.String("config", defaults.ConfigFile, "absolute administrator configuration path")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 0 || *name == "" {
		fmt.Fprintln(stderr, "config check requires an installed configuration path and no positional arguments")
		return 2
	}
	loaded, err := hostconfig.Load(*name, defaults)
	if err != nil {
		fmt.Fprintln(stderr, "cannot load host configuration:", err)
		return 2
	}
	result := struct {
		APIVersion string `json:"api_version"`
		Status     string `json:"status"`
		hostconfig.Loaded
	}{"operator.dev/config-check/v1alpha1", "valid", loaded}
	if err := json.NewEncoder(stdout).Encode(result); err != nil {
		return 1
	}
	return 0
}
