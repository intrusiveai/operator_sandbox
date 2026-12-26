//go:build linux || darwin

// Package source keeps one frozen, masked copy of a repository for a campaign and
// answers questions about it. Nothing here builds, imports or runs the code, and
// the original is never opened again once the copy exists.
package source

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

const (
	Version      = "operator.dev/source-copy/v1alpha1"
	MaximumFiles = 20000
	MaximumBytes = 256 << 20
	MaximumFile  = 1 << 20
	indexLimit   = 8 << 20 // It must also fit the campaign's preparation record.
	indexName    = "index.json"
	contentName  = "content"
)

var maximumFiles = MaximumFiles // Lowered in tests.

var ErrCopy = diagnostictext.New("the frozen source copy is incomplete or was changed")

// File is one text file of the copy. Its ID is the only way to select it.
type File struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Language string `json:"language,omitempty"`
	Size     int64  `json:"size_bytes"`
	Lines    int    `json:"lines"`
	Digest   string `json:"digest"`
	offset   int64
}

type Folder struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// Masked says where a secret was and what kind it is, never its value.
type Masked struct {
	File   string `json:"file"`
	Path   string `json:"path"`
	Line   int    `json:"line"`
	Type   string `json:"type"`
	Number int    `json:"number"`
}

// Index describes the copy. Commit and Modified are facts about the original at
// the time it was copied.
type Index struct {
	APIVersion string    `json:"api_version"`
	Digest     string    `json:"source_digest"`
	Commit     string    `json:"commit,omitempty"`
	Modified   *bool     `json:"modified,omitempty"`
	Include    []string  `json:"include,omitempty"`
	Exclude    []string  `json:"exclude,omitempty"`
	Files      []File    `json:"files"`
	Folders    []Folder  `json:"folders"`
	Skipped    []Skipped `json:"skipped"`
	Masked     []Masked  `json:"masked"`
}

// Copy is an opened source copy. It is safe for one reader at a time.
type Copy struct {
	index   Index
	content []byte
	files   map[string]int
	folders map[string]string
	mask    *Mask
}

func (c *Copy) Index() Index { return c.index }

// Mask masks a text that goes with a copy just made: a value has the same number in
// both. A copy that was read back has forgotten the values and starts new numbers.
func (c *Copy) Mask() *Mask { return c.mask }

// File returns the file with this ID.
func (c *Copy) File(id string) (File, bool) {
	i, ok := c.files[id]
	if !ok {
		return File{}, false
	}
	return c.index.Files[i], true
}

func (c *Copy) text(f File) string { return string(c.content[f.offset : f.offset+f.Size]) }

func newCopy(index Index, content []byte) (*Copy, error) {
	c := &Copy{index: index, content: content, files: map[string]int{}, folders: map[string]string{}, mask: NewMask()}
	offset, digest := int64(0), newDigest()
	for i := range index.Files {
		f := &index.Files[i]
		f.offset = offset
		offset += f.Size
		if f.Size < 0 || offset > int64(len(content)) || contracts.RawDigest(content[f.offset:offset]) != f.Digest {
			return nil, ErrCopy
		}
		c.files[f.ID] = i
		digest.add(*f)
	}
	for _, f := range index.Folders {
		c.folders[f.ID] = f.Path
	}
	if index.APIVersion != Version || offset != int64(len(content)) || digest.sum() != index.Digest || len(c.files) != len(index.Files) || len(c.folders) != len(index.Folders) {
		return nil, ErrCopy
	}
	return c, nil
}

// The source digest covers every path and its masked text, and nothing else, so
// the same code gives the same digest in any checkout.
type sourceDigest struct{ entries [][2]string }

func newDigest() *sourceDigest     { return &sourceDigest{entries: [][2]string{}} }
func (d *sourceDigest) add(f File) { d.entries = append(d.entries, [2]string{f.Path, f.Digest}) }
func (d *sourceDigest) sum() string {
	raw, _ := json.Marshal(d.entries)
	return contracts.RawDigest(raw)
}

// Save writes the copy into a new private directory.
func (c *Copy) Save(ctx context.Context, directory string) error {
	raw, err := json.Marshal(c.index)
	if err != nil || len(raw) > indexLimit {
		return errors.Join(ErrCopy, err)
	}
	if err = os.Mkdir(directory, 0700); err != nil {
		return err
	}
	for _, file := range []struct {
		name string
		raw  []byte
	}{{contentName, c.content}, {indexName, raw}} {
		if err = ctx.Err(); err != nil {
			return err
		}
		f, err := os.OpenFile(filepath.Join(directory, file.name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		_, err = f.Write(file.raw)
		if err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
	return nil
}

// Open reads a saved copy and checks every file against the recorded digest.
func Open(directory, digest string) (*Copy, error) {
	raw, err := readPrivate(filepath.Join(directory, indexName), indexLimit)
	if err != nil {
		return nil, err
	}
	var index Index
	if err = json.Unmarshal(raw, &index); err != nil {
		return nil, errors.Join(ErrCopy, err)
	}
	if index.Digest != digest {
		return nil, ErrCopy
	}
	content, err := readPrivate(filepath.Join(directory, contentName), MaximumBytes)
	if err != nil {
		return nil, err
	}
	return newCopy(index, content)
}

func readPrivate(name string, limit int64) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return nil, ErrCopy
	}
	return os.ReadFile(name)
}

// number gives files and folders their short IDs, in path order.
func (i *Index) number() {
	slices.SortFunc(i.Files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	seen := map[string]bool{".": true}
	folders := []string{}
	for n := range i.Files {
		i.Files[n].ID = "f" + strconv.Itoa(n+1)
		for dir := path.Dir(i.Files[n].Path); !seen[dir]; dir = path.Dir(dir) {
			seen[dir] = true
			folders = append(folders, dir)
		}
	}
	slices.Sort(folders)
	i.Folders = []Folder{}
	for n, dir := range folders {
		i.Folders = append(i.Folders, Folder{ID: "d" + strconv.Itoa(n+1), Path: dir})
	}
}
