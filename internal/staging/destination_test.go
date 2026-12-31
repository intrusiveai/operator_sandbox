//go:build linux || darwin

package staging

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func names(t *testing.T, directory string) []string {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestDeliverMovesFinishedFilesIntoPlace(t *testing.T) {
	existing := t.TempDir()
	for _, directory := range []string{filepath.Join(t.TempDir(), "new"), existing} {
		d, err := OpenDestination(directory)
		if err != nil {
			t.Fatal(err)
		}
		if found := names(t, directory); len(found) != 0 {
			t.Fatal("something appeared before delivery", found)
		}
		files := []NamedFile{{"environment.yaml", []byte("a")}, {"assets/one", []byte("b")}, {"assets/two", []byte("c")}, {"receipt.json", []byte("{}")}}
		if err = d.Deliver(context.Background(), files); err != nil {
			t.Fatal(err)
		}
		if found := names(t, directory); len(found) != 3 {
			t.Fatal(found)
		}
		for _, f := range files {
			if raw, err := os.ReadFile(filepath.Join(directory, f.Name)); err != nil || string(raw) != string(f.Content) {
				t.Fatal(f.Name, string(raw), err)
			}
		}
	}
}

func TestFailedDeliveryLeavesNothing(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "new")
	d, err := OpenDestination(directory)
	if err != nil {
		t.Fatal(err)
	}
	for _, files := range [][]NamedFile{
		{{"a", nil}, {"../escape", nil}},
		{{"a", nil}, {"a", nil}},
		{{"a", nil}, {"a/b", nil}},
	} {
		if err = d.Deliver(context.Background(), files); err == nil {
			t.Fatal("delivered", files)
		}
	}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if err = d.Deliver(stopped, []NamedFile{{"a", nil}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if found := names(t, directory); len(found) != 0 {
		t.Fatal(found)
	}
	if err = d.Abandon(); err != nil {
		t.Fatal(err)
	}
	if found := names(t, filepath.Dir(directory)); len(found) != 0 {
		t.Fatal(found)
	}
}

// A blueprint can hold folders that not even their owner may write to.
func TestFillKeepsReadOnlyFolders(t *testing.T) {
	failure := errors.New("the last file failed")
	for _, fails := range []error{nil, failure} {
		output := filepath.Join(t.TempDir(), "output")
		d, err := OpenDestination(output)
		if err != nil {
			t.Fatal(err)
		}
		err = d.Fill(func(directory string) ([]string, error) {
			inner := filepath.Join(directory, "folder", "inner")
			return []string{"folder"}, errors.Join(os.MkdirAll(inner, 0700), os.WriteFile(filepath.Join(inner, "a"), nil, 0400), os.Chmod(inner, 0500), os.Chmod(filepath.Dir(inner), 0555), fails)
		})
		if !errors.Is(err, fails) {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(output)
		if fails != nil {
			if err != nil || len(entries) != 0 {
				t.Fatal("something was left", entries, err)
			}
			continue
		}
		outer, _ := os.Stat(filepath.Join(output, "folder"))
		inner, _ := os.Stat(filepath.Join(output, "folder", "inner"))
		if len(entries) != 1 || outer.Mode().Perm() != 0555 || inner.Mode().Perm() != 0500 {
			t.Fatal(entries, outer.Mode(), inner.Mode())
		}
		if err = removeAll(output); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDestinationMustBeNewOrEmpty(t *testing.T) {
	directory := t.TempDir()
	d, err := OpenDestination(directory)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Abandon(); err != nil || len(names(t, directory)) != 0 {
		t.Fatal("a directory that was already there was removed", err)
	}
	kept := filepath.Join(directory, "kept")
	if err = os.WriteFile(kept, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err = d.Deliver(context.Background(), []NamedFile{{"kept", []byte("new")}}); !errors.Is(err, ErrDestination) {
		t.Fatal(err)
	}
	if _, err = OpenDestination(directory); !errors.Is(err, ErrDestination) {
		t.Fatal(err)
	}
	for _, unusable := range []string{kept, filepath.Join(directory, "missing", "new")} {
		if _, err = OpenDestination(unusable); err == nil {
			t.Fatal("accepted", unusable)
		}
	}
	if raw, err := os.ReadFile(kept); err != nil || len(raw) != 0 {
		t.Fatal("the customer's file changed", err)
	}
}
