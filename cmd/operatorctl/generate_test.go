//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/modes"
	"github.com/intrusiveai/operator_sandbox/internal/source"
)

const applicationImage = "payments-api@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func standInInterceptor(t *testing.T) string {
	t.Helper()
	name, err := filepath.Abs("../../internal/interceptorcli/testdata/interceptor")
	if err != nil {
		t.Fatal(err)
	}
	return name
}

type blueprintFixture struct {
	*reviewFixture
	architecture string
	dockerCalls  string
}

// newBlueprint adds the programs the task uses and a summary of the same source.
func newBlueprint(t *testing.T) *blueprintFixture {
	t.Helper()
	b := &blueprintFixture{reviewFixture: newReview(t)}
	b.task = "environment-blueprint"
	dir := t.TempDir()
	b.architecture, b.dockerCalls = filepath.Join(dir, "architecture.json"), filepath.Join(dir, "calls")
	docker := filepath.Join(dir, "docker")
	script := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %q
case "$*" in *%s) ;; *) echo "Error: No such image: x" >&2; exit 1 ;; esac
echo '{"id": "sha256:%s", "os": "linux", "architecture": "arm64", "config": {"Env": ["PATH=/usr/bin", "DB_PASSWORD=correct-horse"], "Cmd": ["serve"], "WorkingDir": "/app"}}'
`, b.dockerCalls, applicationImage[len("payments-api@"):], strings.Repeat("a", 64))
	if err := os.WriteFile(docker, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	config := string(readFile(t, b.paths.ConfigFile))
	writeConfig(t, b.paths.ConfigFile, config+fmt.Sprintf("docker: {executable: %q}\ninterceptor: {executable: %q}\n", docker, standInInterceptor(t)))
	b.summarize(t, b.source)
	return b
}

func (b *blueprintFixture) summarize(t *testing.T, directory string) {
	t.Helper()
	copied, err := source.Freeze(context.Background(), directory, source.Options{})
	if err != nil {
		t.Fatal(err)
	}
	task, _ := modes.TaskOf("architecture")
	w := &modes.Work{Task: task, Source: copied}
	lines, err := copied.Read("f1", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	w.Reads.Add(lines)
	doc := map[string]any{"purpose": map[string]any{"description": "Pays.", "basis": "confirmed", "sources": []any{map[string]any{"file": "f1", "first_line": 1, "last_line": 1}}}}
	for _, name := range []string{"startup", "settings", "interfaces", "dependencies", "data", "models_and_tools", "identities", "trust_boundaries", "open_questions"} {
		doc[name] = []any{}
	}
	raw, _ := json.Marshal(doc)
	result, err := w.Finish(context.Background(), []modes.Output{{Name: "architecture.json", Content: raw}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(b.architecture, result.Files[0].Content, 0600); err != nil {
		t.Fatal(err)
	}
}

func (b *blueprintFixture) run(change ...string) (code int, receipt taskReceipt, stdout, stderr string) {
	args := map[string]string{"--architecture": b.architecture, "--source": b.source, "--image": applicationImage, "--output": b.output}
	for i := 0; i+1 < len(change); i += 2 {
		args[change[i]] = change[i+1]
	}
	list := []string{"environment-blueprint"}
	for name, value := range args {
		if value != "" {
			list = append(list, name, value)
		}
	}
	var out, diagnostic bytes.Buffer
	code = generateCommandWith(context.Background(), list, &out, &diagnostic, b.paths, b.deps)
	_ = json.Unmarshal(out.Bytes(), &receipt)
	return code, receipt, out.String(), diagnostic.String()
}

func TestGenerateBlueprintSaysWhatItWasMadeFrom(t *testing.T) {
	b := newBlueprint(t)
	b.outcome.Verification = "validated"
	b.outcome.Dependencies = []modes.Dependency{{ID: "db", Name: "Orders", Result: "unsupported", Effect: "No orders."}}
	code, receipt, stdout, stderr := b.run("--collection", "nightly")
	if code != 0 {
		t.Fatal(code, stderr)
	}
	if receipt.Mode != "artifact-generation" || receipt.Task != "environment-blueprint" || receipt.Verification != "validated" || receipt.Versions.Interceptor != "0.1.6" || len(receipt.Dependencies) != 1 || receipt.Dependencies[0].Result != "unsupported" {
		t.Fatal(stdout)
	}
	if in := receipt.Inputs; len(in) != 3 || in[0].Role != "source" || in[1].Role != "architecture" || in[2].Role != "image" || in[2].Name+"@"+in[2].Digest != applicationImage {
		t.Fatal(stdout)
	}
	if m := receipt.Masked; len(m) != 2 || m[0].Path != "app.py" || m[1].Path != "image setting DB_PASSWORD" || strings.Contains(stdout+stderr, "correct-horse") {
		t.Fatal(stdout)
	}
	if calls := string(readFile(t, b.dockerCalls)); strings.Count(calls, "\n") != 1 || !strings.Contains(calls, " image inspect ") {
		t.Fatal("Docker was asked for more than one inspection:", calls)
	}
	// Nothing kept with the campaign holds the image's secret.
	for _, name := range saved(t, b.paths.StateRoot) {
		if raw := readFile(t, filepath.Join(name, "material-image")); bytes.Contains(raw, []byte("correct-horse")) || !bytes.Contains(raw, []byte("[MASKED:password:")) {
			t.Fatal(string(raw))
		}
	}
}

func TestGenerateBlueprintRefusesInputsBeforeStarting(t *testing.T) {
	b := newBlueprint(t)
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "app.py"), []byte("changed = 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		change []string
		says   string
	}{
		"no summary":       {[]string{"--architecture", ""}, "usage: operatorctl generate environment-blueprint"},
		"no image":         {[]string{"--image", ""}, "usage: operatorctl generate environment-blueprint"},
		"summary missing":  {[]string{"--architecture", filepath.Join(other, "none.json")}, "none.json"},
		"another document": {[]string{"--architecture", b.paths.ConfigFile}, "cannot use the architecture summary"},
		"other source":     {[]string{"--source", other}, "the architecture summary was made from different source: it names sha256:"},
		"tag, not hash":    {[]string{"--image", "payments-api:latest"}, "NAME@sha256:HASH"},
		"image not local":  {[]string{"--image", strings.Replace(applicationImage, "0123", "9123", 1)}, "is not in the local Docker store"},
	} {
		code, _, stdout, stderr := b.run(c.change...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, c.says) {
			t.Fatal(name, code, stdout, stderr)
		}
	}
	config := string(readFile(t, b.paths.ConfigFile))
	writeConfig(t, b.paths.ConfigFile, strings.Replace(config, standInInterceptor(t), "/nonexistent/interceptor", 1))
	if code, _, _, stderr := b.run(); code != 2 || !strings.Contains(stderr, "set interceptor.executable in the Operator configuration") {
		t.Fatal(code, stderr)
	}
	if left := saved(t, b.paths.StateRoot); b.started != 0 || len(left) != 0 {
		t.Fatal(b.started, left)
	}
	if _, err := os.Stat(b.output); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := generateCommandWith(context.Background(), []string{"future"}, &stdout, &stderr, b.paths, b.deps); code != 2 || !strings.Contains(stderr.String(), "generate environment-blueprint") {
		t.Fatal(code, stderr.String())
	}
}
