//go:build linux || darwin

// Package interceptorcli runs the installed Interceptor program to check an
// environment blueprint and to describe what it offers. It starts no session and
// calls no Interceptor API.
package interceptorcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/interceptor"
)

const (
	outputLimit = 4 << 20 // The report lists every asset.
	timeLimit   = 30 * time.Second
)

var ErrProgram = diagnostictext.New("cannot use the Interceptor program; set interceptor.executable in the Operator configuration to its absolute path")

// Version is what the program says about itself.
type Version struct {
	Product  string `json:"version"`
	Contract string `json:"interceptor_contract_version"`
}

type Program struct{ executable string }

// New finds the program. An empty path means the one on the service's PATH.
func New(executable string) (*Program, error) {
	if executable == "" {
		var err error
		if executable, err = exec.LookPath("interceptor"); err != nil {
			return nil, ErrProgram
		}
	}
	info, err := os.Stat(executable)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProgram, err)
	}
	if !filepath.IsAbs(executable) || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return nil, fmt.Errorf("%w: %s is not an executable file with an absolute path", ErrProgram, executable)
	}
	return &Program{executable}, nil
}

// limited does not embed its buffer: exec would use the buffer's ReadFrom, which
// has no limit.
type limited struct {
	buffer bytes.Buffer
	over   bool
}

// Write fails at the limit, which closes the pipe and so ends the program.
func (l *limited) Write(p []byte) (int, error) {
	if l.over = l.buffer.Len()+len(p) > outputLimit; l.over {
		return 0, ErrProgram
	}
	return l.buffer.Write(p)
}

// run returns what the program printed. It gets none of Operator's environment.
func (p *Program) run(ctx context.Context, args ...string) (stdout, stderr string, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.executable, args...)
	cmd.Env, cmd.WaitDelay = []string{"LC_ALL=C"}, 100*time.Millisecond
	var out, problems limited
	cmd.Stdout, cmd.Stderr = &out, &problems
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}
	if out.over || problems.over {
		return "", "", fmt.Errorf("%w: it printed more than %d MiB", ErrProgram, outputLimit>>20)
	}
	return out.buffer.String(), problems.buffer.String(), err
}

// Version reads the program's version and checks that it uses the contract this
// Operator, and therefore its guides, was made for.
func (p *Program) Version(ctx context.Context) (Version, error) {
	var v Version
	out, _, err := p.run(ctx, "version", "--json")
	if err != nil || json.Unmarshal([]byte(out), &v) != nil || v.Product == "" {
		return v, errors.Join(ErrProgram, err)
	}
	if pinned := interceptor.SupportedContractVersion; v.Contract != pinned {
		return v, diagnostictext.New(fmt.Sprintf("Interceptor %s uses contract %s, but this Operator needs %s. Install a matching Interceptor release.", v.Product, v.Contract, pinned))
	}
	return v, nil
}

// Report is the outcome of a check. Problems is Interceptor's own text, empty when
// the blueprint is valid.
type Report struct {
	Problems string
	Assets   []string // Every path the blueprint uses, folders included.
	Warnings []string
}

// Manifest returns the capability manifest of the blueprint in a directory.
// Interceptor describes only a sealed environment, so a private copy is sealed and
// the directory stays as it is.
func (p *Program) Manifest(ctx context.Context, directory string) (manifest []byte, err error) {
	report, err := p.Validate(ctx, directory)
	if err != nil {
		return nil, err
	}
	if report.Problems != "" {
		return nil, fmt.Errorf("Interceptor does not accept the blueprint: %s", report.Problems)
	}
	sealed, err := os.MkdirTemp("", "operator-manifest-")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(sealed)) }()
	for _, name := range append([]string{blueprintFile}, report.Assets...) {
		if err = copyAsset(directory, sealed, name); err != nil {
			return nil, err
		}
	}
	if _, problems, err := p.run(ctx, "environment", "seal", sealed); err != nil {
		return nil, fmt.Errorf("%w: it could not seal a copy of the blueprint: %w: %s", ErrProgram, err, strings.TrimSpace(problems))
	}
	out, problems, err := p.run(ctx, "capabilities", "--environment", sealed)
	if err != nil {
		return nil, fmt.Errorf("%w: it could not describe the blueprint: %w: %s", ErrProgram, err, strings.TrimSpace(problems))
	}
	return []byte(out), nil
}

const blueprintFile = "environment.yaml"

// copyAsset copies one file, folder or link, with the permissions that Interceptor
// seals. A folder's content is listed separately.
func copyAsset(from, to, name string) error {
	source, target := filepath.Join(from, name), filepath.Join(to, name)
	if !filepath.IsLocal(name) {
		return fmt.Errorf("%w: it names an asset outside the blueprint", ErrProgram)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	switch mode := info.Mode(); {
	case mode.IsDir():
		if err = os.MkdirAll(target, 0700); err != nil {
			return err
		}
		return os.Chmod(target, mode.Perm()|0700)
	case mode&os.ModeSymlink != 0:
		link, err := os.Readlink(source)
		if err != nil {
			return err
		}
		return os.Symlink(link, target)
	}
	raw, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	if err = os.WriteFile(target, raw, 0600); err != nil {
		return err
	}
	return os.Chmod(target, info.Mode().Perm())
}

// Validate checks the blueprint in a directory.
func (p *Program) Validate(ctx context.Context, directory string) (Report, error) {
	out, problems, err := p.run(ctx, "environment", "validate", directory, "--json")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.Exited() {
		text := strings.TrimPrefix(strings.TrimSpace(problems), "error: ")
		if text == "" {
			return Report{}, fmt.Errorf("%w: its check ended with exit code %d and no explanation", ErrProgram, exit.ExitCode())
		}
		// The reader of these problems never sees the folder.
		if real, err := filepath.EvalSymlinks(directory); err == nil {
			text = strings.ReplaceAll(text, real+"/", "")
		}
		return Report{Problems: strings.ReplaceAll(text, directory+"/", "")}, nil
	}
	if err != nil {
		return Report{}, errors.Join(ErrProgram, err)
	}
	var v struct {
		Valid    bool
		Warnings []string
		Assets   []struct{ Path string }
	}
	if err = json.Unmarshal([]byte(out), &v); err != nil || !v.Valid {
		return Report{}, fmt.Errorf("%w: its check returned no result this Operator understands", ErrProgram)
	}
	r := Report{Assets: []string{}, Warnings: v.Warnings}
	for _, a := range v.Assets {
		r.Assets = append(r.Assets, a.Path)
	}
	return r, nil
}
