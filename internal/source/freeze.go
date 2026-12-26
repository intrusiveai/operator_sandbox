//go:build linux || darwin

package source

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unicode"
	"unicode/utf8"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

// Options narrow the files taken. A pattern without a slash matches a file or
// folder name anywhere; one with a slash matches from the top of the source.
type Options struct{ Include, Exclude []string }

// Folders that hold installed libraries rather than the application's own code.
// They are left out only where Git does not already say what belongs to it.
var dependencyFolders = []string{"node_modules", "bower_components", "vendor", ".venv", "venv", "site-packages", "__pycache__", ".tox", ".gradle", ".terraform", "Pods"}

type candidate struct {
	path string
	blob string // The content Git last recorded, when it tracks this file.
}

// Freeze copies the source once, masks it in memory and returns the copy. The
// unmasked text is never written anywhere.
func Freeze(ctx context.Context, directory string, options Options) (*Copy, error) {
	info, err := os.Stat(directory)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, diagnostictext.New("--source must be a directory.")
	}
	include, err := patterns(options.Include)
	if err != nil {
		return nil, err
	}
	exclude, err := patterns(options.Exclude)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	index := Index{APIVersion: Version, Include: options.Include, Exclude: options.Exclude, Files: []File{}, Folders: []Folder{}, Skipped: []Skipped{}, Masked: []Masked{}}
	repository, err := inRepository(directory)
	if err != nil {
		return nil, err
	}
	var candidates []candidate
	if repository {
		candidates, err = tracked(ctx, directory, &index)
	} else {
		candidates, err = walk(ctx, root, &index)
	}
	if err != nil {
		return nil, err
	}
	selected := func(name string) bool {
		return (len(include) == 0 || matches(include, name)) && !matches(exclude, name)
	}
	index.Skipped = slices.DeleteFunc(index.Skipped, func(s Skipped) bool { return !selected(s.Path) })
	texts, total := map[string]string{}, int64(0)
	for _, c := range candidates {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if !selected(c.path) {
			continue
		}
		if !printable(c.path) {
			index.Skipped = append(index.Skipped, Skipped{Path: strings.ToValidUTF8(c.path, "?"), Reason: "name with control characters"})
			continue
		}
		raw, reason, err := take(root, c.path)
		if err != nil {
			return nil, err
		}
		if index.Modified != nil && c.blob != "" && !*index.Modified {
			*index.Modified = reason == missing || reason == "" && !unchanged(raw, c.blob)
		}
		if reason != "" {
			index.Skipped = append(index.Skipped, Skipped{Path: c.path, Reason: reason})
			continue
		}
		total += int64(len(raw))
		if len(texts) == maximumFiles || total > MaximumBytes {
			return nil, diagnostictext.New(fmt.Sprintf("The source holds more than %d files or %d MiB. Use --include or --exclude to select the application's own code.", maximumFiles, MaximumBytes>>20))
		}
		texts[c.path] = string(raw)
		index.Files = append(index.Files, File{Path: c.path, Language: Language(c.path)})
	}
	if len(index.Files) == 0 && repository && len(candidates) == 0 {
		return nil, diagnostictext.New("Git tracks no files in this folder. Add the application's files to Git, or choose another --source folder.")
	}
	if len(index.Files) == 0 {
		return nil, diagnostictext.New("The source holds no text files to read. Check --source, --include and --exclude.")
	}
	slices.SortFunc(index.Skipped, func(a, b Skipped) int { return strings.Compare(a.Path, b.Path) })
	index.number()
	return masked(index, texts)
}

// masked learns every secret first, so that a value found in one file is masked in
// the others as well.
func masked(index Index, texts map[string]string) (*Copy, error) {
	m := &masker{numbers: map[string]int{}, known: map[string]string{}}
	finds := make([][]found, len(index.Files))
	if _, err := loadRules(); err != nil {
		return nil, err
	}
	var group sync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), 8) {
		group.Go(func() {
			for i := range next {
				finds[i] = secrets(index.Files[i].Path, texts[index.Files[i].Path])
			}
		})
	}
	for i := range index.Files {
		next <- i
	}
	close(next)
	group.Wait()
	for i, f := range index.Files {
		m.learn(texts[f.Path], finds[i])
	}
	var content bytes.Buffer
	digest := newDigest()
	for i := range index.Files {
		f := &index.Files[i]
		text, places := m.apply(texts[f.Path], finds[i])
		for _, p := range places {
			p.File, p.Path = f.ID, f.Path
			index.Masked = append(index.Masked, p)
		}
		f.Size, f.Lines, f.Digest = int64(len(text)), len(split(text)), contracts.RawDigest([]byte(text))
		digest.add(*f)
		content.WriteString(text)
	}
	index.Digest = digest.sum()
	if raw, err := json.Marshal(index); err != nil {
		return nil, err
	} else if len(raw) > indexLimit {
		return nil, diagnostictext.New("The list of source files is too long. Use --include or --exclude to select the application's own code.")
	}
	copied, err := newCopy(index, content.Bytes())
	if err == nil {
		copied.mask.masker = *m
	}
	return copied, err
}

const missing = "missing from the working folder"

// printable refuses names that could pose as separate lines where they are shown.
func printable(name string) bool {
	return utf8.ValidString(name) && strings.IndexFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) < 0
}

// take reads one regular text file without following links. The reason says why a
// file is skipped.
func take(root *os.Root, name string) ([]byte, string, error) {
	before, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, missing, nil
	}
	if err != nil {
		return nil, "", err
	}
	for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
		if parent, err := root.Lstat(dir); err != nil || !parent.IsDir() {
			return nil, "inside a linked folder", err
		}
	}
	switch {
	case before.Mode()&os.ModeSymlink != 0:
		return nil, "link", nil
	case !before.Mode().IsRegular():
		return nil, "not a regular file", nil
	case before.Size() > MaximumFile:
		return nil, "larger than 1 MiB", nil
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return nil, "not readable", nil
		}
		return nil, "", err
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil {
		return nil, "", err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return nil, "changed while it was copied", nil
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaximumFile+1))
	if err != nil {
		return nil, "", err
	}
	if len(raw) > MaximumFile {
		return nil, "larger than 1 MiB", nil
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, "binary", nil
	}
	return raw, "", nil
}

func walk(ctx context.Context, root *os.Root, index *Index) ([]candidate, error) {
	list := []candidate{}
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				index.Skipped = append(index.Skipped, Skipped{Path: name, Reason: "not readable"})
				return fs.SkipDir
			}
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" {
				return fs.SkipDir
			}
			if slices.Contains(dependencyFolders, entry.Name()) {
				index.Skipped = append(index.Skipped, Skipped{Path: name, Reason: "dependency folder"})
				return fs.SkipDir
			}
			return nil
		}
		if len(list) > 50*MaximumFiles {
			return diagnostictext.New("The source folder holds too many files to list. Choose a smaller --source folder.")
		}
		list = append(list, candidate{path: name})
		return nil
	})
	return list, err
}

// inRepository looks for Git's own folder here or above, without running Git.
func inRepository(directory string) (bool, error) {
	dir, err := filepath.Abs(directory)
	if err != nil {
		return false, err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return false, err
	}
	for {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return true, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false, nil
		}
		dir = parent
	}
}

// git runs one read-only command with everything a repository could make it run
// turned off: hooks, file monitors, and fetching of missing objects.
func git(ctx context.Context, directory string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false", "-C", directory, "--no-pager"}, args...)...)
	command.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C")
	var out, problem bytes.Buffer
	command.Stdout, command.Stderr = &out, &problem
	if err := command.Run(); err != nil {
		text, _ := diagnostictext.Safe(strings.TrimSpace(problem.String()), 1024)
		if text == "" {
			text = err.Error()
		}
		return nil, fmt.Errorf("%w: %w", diagnostictext.New("Git could not list the source files: "+text), err)
	}
	return out.Bytes(), nil
}

func tracked(ctx context.Context, directory string, index *Index) ([]candidate, error) {
	// "git status" would run filters that the repository defines, so what changed is
	// found by comparing contents with what Git recorded.
	out, err := git(ctx, directory, "ls-files", "-z", "--stage")
	if err != nil {
		return nil, err
	}
	modified := false
	index.Modified = &modified
	if head, err := git(ctx, directory, "rev-parse", "--verify", "HEAD"); err == nil {
		index.Commit = strings.TrimSpace(string(head))
		staged, err := git(ctx, directory, "diff-index", "--cached", "--name-only", "--no-ext-diff", "--no-textconv", "HEAD", "--", ".")
		if err != nil {
			return nil, err
		}
		modified = len(staged) > 0
	} else {
		modified = true // nothing was committed yet
	}
	list, previous := []candidate{}, ""
	for _, entry := range strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		facts, name, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(facts)
		if !ok || len(fields) != 3 || name == previous { // a conflict lists a file up to three times
			continue
		}
		previous = name
		switch fields[0] {
		case "160000":
			index.Skipped = append(index.Skipped, Skipped{Path: name, Reason: "submodule"})
		case "120000":
			index.Skipped = append(index.Skipped, Skipped{Path: name, Reason: "link"})
		default:
			list = append(list, candidate{path: name, blob: fields[1]})
		}
	}
	return list, nil
}

// unchanged compares a file with Git's record of it. Git may store line endings
// differently from the working copy.
func unchanged(raw []byte, blob string) bool {
	for _, content := range [][]byte{raw, bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))} {
		object := append(fmt.Appendf(nil, "blob %d\x00", len(content)), content...)
		if len(blob) == sha256.Size*2 {
			if sum := sha256.Sum256(object); hex.EncodeToString(sum[:]) == blob {
				return true
			}
		} else if sum := sha1.Sum(object); hex.EncodeToString(sum[:]) == blob {
			return true
		}
	}
	return false
}

func patterns(list []string) ([]*regexp.Regexp, error) {
	out := []*regexp.Regexp{}
	for _, text := range list {
		trimmed := strings.TrimSuffix(strings.TrimPrefix(text, "./"), "/")
		if trimmed == "" || strings.HasPrefix(trimmed, "/") {
			return nil, diagnostictext.New("--include and --exclude need a pattern inside the source, such as src or **/*.py.")
		}
		var b strings.Builder
		b.WriteString("^")
		if !strings.Contains(trimmed, "/") {
			b.WriteString("(?:.*/)?")
		}
		for i := 0; i < len(trimmed); i++ {
			switch {
			case strings.HasPrefix(trimmed[i:], "**/"):
				b.WriteString("(?:.*/)?")
				i += 2
			case strings.HasPrefix(trimmed[i:], "**"):
				b.WriteString(".*")
				i++
			case trimmed[i] == '*':
				b.WriteString("[^/]*")
			case trimmed[i] == '?':
				b.WriteString("[^/]")
			default:
				b.WriteString(regexp.QuoteMeta(trimmed[i : i+1]))
			}
		}
		p, err := regexp.Compile(b.String() + "(?:/.*)?$")
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func matches(list []*regexp.Regexp, name string) bool {
	return slices.ContainsFunc(list, func(p *regexp.Regexp) bool { return p.MatchString(name) })
}
