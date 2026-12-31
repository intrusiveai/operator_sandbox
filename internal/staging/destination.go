//go:build linux || darwin

package staging

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

var ErrDestination = diagnostictext.New("the output directory must be new or empty")

// Destination is a customer's output directory. Nothing appears in it before
// Deliver, so work that fails leaves no partial files.
type Destination struct {
	directory string
	created   bool
}

// NamedFile is one file to deliver. The name may hold one folder.
type NamedFile struct {
	Name    string
	Content []byte
}

// OpenDestination accepts a new or empty directory that can be written to.
func OpenDestination(directory string) (*Destination, error) {
	d := &Destination{directory: directory}
	err := os.Mkdir(directory, 0700)
	d.created = err == nil
	if err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	probe, err := d.temporary()
	if err != nil {
		return nil, errors.Join(err, d.Abandon())
	}
	return d, os.Remove(probe)
}

func (d *Destination) temporary() (string, error) {
	entries, err := os.ReadDir(d.directory)
	if err != nil {
		return "", err
	}
	if len(entries) > 0 {
		return "", ErrDestination
	}
	return os.MkdirTemp(d.directory, ".operator-")
}

// Deliver writes the files in a private temporary directory and then moves them
// into place. The last file is moved last and marks the output as complete.
func (d *Destination) Deliver(ctx context.Context, files []NamedFile) error {
	return d.Fill(func(directory string) ([]string, error) {
		root, err := os.OpenRoot(directory)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		entries := []string{}
		for _, f := range files {
			entry, _, nested := strings.Cut(f.Name, "/")
			if nested {
				if err = root.Mkdir(entry, 0700); err != nil && !errors.Is(err, os.ErrExist) {
					return nil, err
				}
			}
			if len(entries) == 0 || entries[len(entries)-1] != entry {
				entries = append(entries, entry)
			}
			if err = save(ctx, root, f.Name, f.Content); err != nil {
				return nil, err
			}
		}
		return entries, nil
	})
}

// Fill has work make files and folders in a private temporary directory, and then moves
// those that it names into place, in that order.
func (d *Destination) Fill(work func(directory string) ([]string, error)) (err error) {
	directory, err := d.temporary()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, removeAll(directory)) }()
	entries, err := work(directory)
	if err != nil {
		return err
	}
	for i, entry := range entries {
		if err = move(filepath.Join(directory, entry), filepath.Join(d.directory, entry)); err != nil {
			for _, moved := range entries[:i] {
				err = errors.Join(err, removeAll(filepath.Join(d.directory, moved)))
			}
			return err
		}
	}
	return nil
}

// move renames a file or folder. A system can refuse to move a folder that its owner may
// not write to, so such a folder gets its own mode again afterwards.
func move(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0200 != 0 {
		return errors.Join(err, os.Rename(from, to))
	}
	if err = os.Chmod(from, info.Mode().Perm()|0700); err != nil {
		return err
	}
	if err = os.Rename(from, to); err != nil {
		return err
	}
	return os.Chmod(to, info.Mode().Perm())
}

// removeAll also removes folders that their owner may not write to.
func removeAll(name string) error {
	err := filepath.WalkDir(name, func(path string, e fs.DirEntry, err error) error {
		if err == nil && e.IsDir() {
			err = os.Chmod(path, 0700)
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return errors.Join(err, os.RemoveAll(name))
}

// Abandon removes the directory again if it was made for this output. It never
// removes a directory that holds anything.
func (d *Destination) Abandon() error {
	if !d.created {
		return nil
	}
	return os.Remove(d.directory)
}
