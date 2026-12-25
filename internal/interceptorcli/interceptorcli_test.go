//go:build linux || darwin

package interceptorcli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func script(t *testing.T, body string) *Program {
	t.Helper()
	name := filepath.Join(t.TempDir(), "interceptor")
	if err := os.WriteFile(name, []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := New(name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProgramReportsWhatInterceptorSays(t *testing.T) {
	name, _ := filepath.Abs("testdata/interceptor")
	p, err := New(name)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := p.Version(context.Background()); err != nil || v.Product != "0.1.6" {
		t.Fatal(v, err)
	}
	directory := t.TempDir()
	_ = os.Mkdir(filepath.Join(directory, "assets"), 0700)
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("environment.yaml", "seed: assets/a.json")
	write("assets/a.json", "{}")
	write("assets/b.json", "{}")
	r, err := p.Validate(context.Background(), directory)
	if err != nil || r.Problems != "" || !slices.Contains(r.Assets, "assets/a.json") || slices.Contains(r.Assets, "assets/b.json") {
		t.Fatal(r, err)
	}
	write("environment.yaml", "BROKEN")
	r, err = p.Validate(context.Background(), directory)
	if err != nil || r.Problems != "metadata.name is broken\nread assets/x.json: not JSON" {
		t.Fatalf("%q %v", r.Problems, err)
	}
}

func TestProgramFailuresAreNotBlueprintProblems(t *testing.T) {
	for name, body := range map[string]string{
		"no explanation": "exit 3", "killed": "kill -9 $$", "no result": "echo '{}'", "not JSON": "echo hello",
		"endless": "yes problem",
	} {
		if r, err := script(t, body).Validate(context.Background(), t.TempDir()); !errors.Is(err, ErrProgram) || r.Problems != "" {
			t.Fatal(name, r, err)
		}
	}
	// Operator's own settings and secrets do not reach the program.
	t.Setenv("OPERATOR_SECRET_SETTING", "x")
	if r, err := script(t, `echo "error: [$OPERATOR_SECRET_SETTING$HOME]" >&2; exit 1`).Validate(context.Background(), t.TempDir()); err != nil || r.Problems != "[]" {
		t.Fatal(r, err)
	}
	if _, err := script(t, `echo '{"version": "0.1.5", "interceptor_contract_version": "0.5.0"}'`).Version(context.Background()); err == nil || !strings.Contains(err.Error(), "Interceptor 0.1.5 uses contract 0.5.0, but this Operator needs 0.6.0") {
		t.Fatal(err)
	}
	for _, missing := range []string{"/nonexistent/interceptor", "interceptor", t.TempDir()} {
		if _, err := New(missing); !errors.Is(err, ErrProgram) {
			t.Fatal(missing, err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := New(""); !errors.Is(err, ErrProgram) {
		t.Fatal(err)
	}
}
