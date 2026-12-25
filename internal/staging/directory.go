//go:build linux || darwin

package staging

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// SaveDirectory claims a new directory exclusively and writes the given files into
// it. The last file is the completion marker, written after everything else is
// synced. An existing directory is never replaced; a failure leaves it visibly
// incomplete for inspection.
func SaveDirectory(ctx context.Context, directory string, folders []string, files map[string][]byte, last string) error {
	if !absolute(directory) || files[last] == nil {
		return ErrInputs
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range folders {
		if err := root.Mkdir(name, 0700); err != nil {
			return err
		}
	}
	names := []string{}
	for name := range files {
		if name != last {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if err := save(ctx, root, name, files[name]); err != nil {
			return err
		}
	}
	parents := slices.Clone(folders)
	slices.Reverse(parents)
	for _, name := range append(parents, ".") {
		if err := syncDir(root, name); err != nil {
			return err
		}
	}
	if err := save(ctx, root, last, files[last]); err != nil {
		return err
	}
	if err := syncDir(root, "."); err != nil {
		return err
	}
	parent, err := os.Open(filepath.Dir(directory))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func save(ctx context.Context, root *os.Root, name string, raw []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
