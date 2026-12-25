//go:build linux || darwin

package staging

import (
	"context"
	"errors"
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
func (d *Destination) Deliver(ctx context.Context, files []NamedFile) (err error) {
	directory, err := d.temporary()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(directory)) }()
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	entries := []string{}
	for _, f := range files {
		entry, _, nested := strings.Cut(f.Name, "/")
		if nested {
			if err = root.Mkdir(entry, 0700); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
		}
		if len(entries) == 0 || entries[len(entries)-1] != entry {
			entries = append(entries, entry)
		}
		if err = save(ctx, root, f.Name, f.Content); err != nil {
			return err
		}
	}
	for i, entry := range entries {
		if err = os.Rename(filepath.Join(directory, entry), filepath.Join(d.directory, entry)); err != nil {
			for _, moved := range entries[:i] {
				err = errors.Join(err, os.RemoveAll(filepath.Join(d.directory, moved)))
			}
			return err
		}
	}
	return nil
}

// Abandon removes the directory again if it was made for this output. It never
// removes a directory that holds anything.
func (d *Destination) Abandon() error {
	if !d.created {
		return nil
	}
	return os.Remove(d.directory)
}
