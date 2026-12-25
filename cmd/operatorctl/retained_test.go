//go:build linux || darwin

package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
)

func TestRetainedCommandArgumentsAndSafeDiagnostics(t *testing.T) {
	for _, args := range [][]string{{"export"}, {"export", "--campaign", "id"}, {"export", "--campaign", "id", "--run", "/run", "--output", "x"}, {"campaign", "evidence", "import", "--campaign", "id"}, {"campaign", "evidence", "import", "--campaign", "id", "--session", "s", "--archive", "a", "--max-archive-bytes", "-1"}, {"export", "--campaign", "id", "--output", "x", "--state-root", "relative"}} {
		var out, err bytes.Buffer
		if code := runWithDefaults(context.Background(), args, &out, &err, hostconfig.Paths{}); code != 2 {
			t.Fatal(args, code, err.String())
		}
	}
	root := t.TempDir()
	var out, err bytes.Buffer
	code := runWithDefaults(context.Background(), []string{"export", "--campaign", "missing", "--state-root", root, "--output", filepath.Join(t.TempDir(), "export")}, &out, &err, hostconfig.Paths{})
	if code != 1 || strings.Contains(err.String(), root) || out.Len() != 0 {
		t.Fatal(code, out.String(), err.String())
	}
}
