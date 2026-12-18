//go:build linux || darwin

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/gatewayrelease"
	"github.com/intrusiveai/operator_sandbox/internal/hostrelease"
	"github.com/intrusiveai/operator_sandbox/internal/imagerelease"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
	"github.com/intrusiveai/operator_sandbox/schemas"
)

// releaseCommand operates on explicit administrator-selected distribution files.
// It never fetches releases or treats packaging as native runtime qualification.
func releaseCommand(ctx context.Context, action string, args []string, stdout, stderr io.Writer) int {
	if action == "gateway-compatibility" || action == "gateway-sample" || action == "gateway-campaign-sample" {
		return gatewayRelease(action, args, stdout, stderr)
	}
	f := flag.NewFlagSet("release "+action, flag.ContinueOnError)
	f.SetOutput(stderr)
	directory := f.String("directory", "", "release directory")
	output := f.String("output", "", "new output archive")
	archive := f.String("archive", "", "local archive to inspect")
	version := f.String("version", "", "host release version")
	platform := f.String("platform", "", "host OS/architecture")
	commit := f.String("source-commit", "", "source Git commit")
	contractVersion := f.String("contract-version", "", "approved contract version")
	contractDigest := f.String("contract-digest", "", "approved contract digest")
	if f.Parse(args) != nil || f.NArg() != 0 || (*directory == "" && (action != "check" || *archive == "")) || (*directory != "" && *archive != "") {
		return 2
	}
	dir, err := filepath.Abs(*directory)
	if err != nil {
		return 2
	}
	if *archive != "" {
		temp, e := os.MkdirTemp("", "operator-release-check-")
		if e != nil {
			return 1
		}
		defer os.RemoveAll(temp)
		dir = filepath.Join(temp, "content")
		if err = hostrelease.Extract(ctx, *archive, dir); err != nil {
			fmt.Fprintln(stderr, "invalid release archive:", err)
			return 1
		}
	}
	var result any
	switch action {
	case "manifest":
		files, e := hostrelease.Inventory(ctx, dir)
		err = e
		m := hostrelease.Manifest{APIVersion: hostrelease.ManifestVersion, Version: *version, Platform: *platform, SourceCommit: *commit, GoToolchain: "go1.26.5", Contract: contracts.PackageIdentity{Version: *contractVersion, Digest: *contractDigest}, Files: files, InterceptorContractVersion: interceptor.SupportedContractVersion, InterceptorContractSHA256: interceptor.SupportedContractSHA256}
		if err == nil {
			err = hostrelease.CheckContents(ctx, dir, m)
		}
		if err == nil {
			var raw []byte
			raw, err = json.MarshalIndent(m, "", "  ")
			if err == nil {
				var file *os.File
				file, err = os.OpenFile(filepath.Join(dir, "release.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
				if err == nil {
					_, err = file.Write(append(raw, '\n'))
					if e = file.Sync(); err == nil {
						err = e
					}
					if e = file.Close(); err == nil {
						err = e
					}
				}
			}
		}
		result = m
	case "check":
		result, err = hostrelease.VerifyDirectory(ctx, dir)
	case "archive":
		if *output == "" {
			return 2
		}
		err = hostrelease.Archive(ctx, dir, *output)
		result = map[string]string{"status": "archived", "output": *output}
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, "release operation failed:", err)
		return 1
	}
	if json.NewEncoder(stdout).Encode(result) != nil {
		return 1
	}
	return 0
}

// gatewayRelease writes the INTRUSIVE.AI model gateway's files for this
// release from this binary's own contract and request-building code.
func gatewayRelease(action string, args []string, stdout, stderr io.Writer) int {
	f := flag.NewFlagSet("release "+action, flag.ContinueOnError)
	f.SetOutput(stderr)
	output := f.String("output", "", "new output file")
	prompt := f.String("harness-prompt", "", "Attack Harness system prompt file, as shipped in its image at "+imagerelease.PromptPath)
	harness := f.String("harness-version", "", "Attack Harness release version, such as v0.1.6-candidate.1.1")
	campaign := action == "gateway-campaign-sample"
	if f.Parse(args) != nil || f.NArg() != 0 || *output == "" || campaign != (*prompt != "") || campaign != (*harness != "") {
		fmt.Fprintln(stderr, "usage: operatorctl release gateway-compatibility --output FILE\n       operatorctl release gateway-sample --output FILE\n       operatorctl release gateway-campaign-sample --harness-prompt FILE --harness-version VERSION --output FILE")
		return 2
	}
	p, err := contracts.LoadProtocol(schemas.Files)
	var raw []byte
	switch {
	case err != nil:
	case action == "gateway-compatibility":
		raw, err = gatewayrelease.Compatibility(p)
	case action == "gateway-sample":
		raw, err = gatewayrelease.Sample()
	default:
		var text []byte
		text, err = os.ReadFile(*prompt)
		if err == nil {
			raw, err = gatewayrelease.CampaignSample(p, "v"+operatorVersion, *harness, text)
		}
	}
	if err == nil {
		err = writeNew(*output, raw)
	}
	if err != nil {
		fmt.Fprintln(stderr, "release "+action+" failed:", err)
		return 1
	}
	sum := sha256.Sum256(raw)
	if json.NewEncoder(stdout).Encode(map[string]string{"status": "written", "output": *output, "sha256": hex.EncodeToString(sum[:])}) != nil {
		return 1
	}
	return 0
}

// writeNew creates a file that must not already exist.
func writeNew(name string, raw []byte) error {
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = file.Write(raw)
	if e := file.Sync(); err == nil {
		err = e
	}
	if e := file.Close(); err == nil {
		err = e
	}
	return err
}
