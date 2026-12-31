//go:build linux || darwin

package console

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

const (
	documentLimit = 32 << 20 // what the console reads of one document
	searchLimit   = 20000    // files and folders looked at
)

// Item is one file to send.
type Item struct {
	Kind Kind
	// Path is where it was found: its main file, or its folder when that is the file.
	Path string
	// Collection is the one that its receipt or the file itself names.
	Collection string
	// Environment is Interceptor's digest of the environment that a manifest describes,
	// or that a blueprint is.
	Environment string
	// Name is for a file that holds no name of its own.
	Name string

	created string
	digests []string // what other files name it by; the first is of its bytes
	receipt string   // the digest of its receipt
	entries []entry  // empty when the whole folder is sent
}

// Is reports whether another file means this one by a digest.
func (i *Item) Is(kind, digest string) bool {
	return i.Kind.ID == kind && (slices.Contains(i.digests, digest) || kind == Blueprint && digest != "" && i.Environment == digest)
}

// Folder is the folder that the file is in, or is.
func (i *Item) Folder() string {
	if i.Kind.Folder {
		return i.Path
	}
	return filepath.Dir(i.Path)
}

// Left is something that is not sent, and why.
type Left struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type finder struct {
	ctx   context.Context
	left  int // of the search limit
	items []*Item
	out   []Left
}

// Find recognises the files in what a person names: each a file, a folder that Operator
// wrote, or a folder that holds several of those.
func Find(ctx context.Context, paths ...string) ([]*Item, []Left, error) {
	return find(ctx, searchLimit, paths...)
}

// Near finds what is in a folder and just below it. It is a help and not an answer: it
// passes over what holds a lot, such as the application itself, or cannot be used.
func Near(ctx context.Context, folder string) []*Item {
	items := []*Item{}
	entries, _ := os.ReadDir(folder)
	for _, e := range entries[:min(len(entries), 200)] {
		if found, _, err := find(ctx, 200, filepath.Join(folder, e.Name())); err == nil {
			items = append(items, found...)
		}
	}
	return items
}

func find(ctx context.Context, limit int, paths ...string) ([]*Item, []Left, error) {
	f := &finder{ctx: ctx, left: limit}
	for _, name := range paths {
		name = filepath.Clean(name)
		info, err := os.Stat(name)
		if err == nil && info.IsDir() {
			err = f.folder(name)
		} else if err == nil {
			err = f.file(name)
		}
		if err != nil {
			return nil, nil, err
		}
	}
	f.once()
	slices.SortStableFunc(f.items, func(a, b *Item) int {
		place := func(i *Item) int { return slices.IndexFunc(Kinds, func(k Kind) bool { return k.ID == i.Kind.ID }) }
		// The console numbers versions in this order, so the last made is the latest.
		return cmp.Or(place(a)-place(b), strings.Compare(a.created, b.created), strings.Compare(a.Path, b.Path))
	})
	return f.items, f.out, nil
}

// once drops what was found twice, such as the copy of its bundle in a saved run. One with
// a receipt says more than one without, wherever it was found.
func (f *finder) once() {
	kept := []*Item{}
	for n, i := range f.items {
		var same *Item
		for m, o := range f.items {
			switch {
			case o == i || o.Kind.ID != i.Kind.ID:
			case i.Kind.Folder && o.Path == i.Path && m < n,
				!i.Kind.Folder && o.digests[0] == i.digests[0] && (o.receipt == i.receipt && m < n || o.receipt != "" && i.receipt == ""):
				same = o
			}
		}
		if same == nil {
			kept = append(kept, i)
		} else if same.Path != i.Path {
			f.out = append(f.out, Left{i.Path, "the same file as " + same.Path})
		}
	}
	f.items = kept
}

// file looks at one file that a person names.
func (f *finder) file(name string) error {
	if filepath.Base(name) == blueprintFile {
		return f.whole(Blueprint, filepath.Dir(name))
	}
	item, reason, err := f.document(name)
	if item != nil {
		f.items = append(f.items, item)
	} else if err == nil {
		f.out = append(f.out, Left{name, reason})
	}
	return err
}

func (f *finder) folder(folder string) error {
	list, err := os.ReadDir(folder)
	if err != nil {
		return err
	}
	if f.left -= len(list); f.left < 0 {
		return fmt.Errorf("there are more than %d files here: name the folders that Operator wrote", searchLimit)
	}
	if err = f.ctx.Err(); err != nil {
		return err
	}
	found, out := len(f.items), len(f.out)
	holds := func(name string) bool {
		return slices.ContainsFunc(list, func(e fs.DirEntry) bool { return e.Name() == name && e.Type().IsRegular() })
	}
	if holds(exportFile) {
		if item, _, err := f.document(filepath.Join(folder, exportFile)); err != nil || item != nil {
			if item != nil {
				f.items = append(f.items, item)
			}
			return err
		}
	}
	// A blueprint's other files go with it. Only documents of another kind that are kept
	// beside it, such as a target profile, are files of their own.
	blueprint := holds(blueprintFile)
	if blueprint {
		if err = f.whole(Blueprint, folder); err != nil {
			return err
		}
	}
	rest := []Left{}
	leave := func(name, reason string) {
		if !blueprint {
			rest = append(rest, Left{name, reason})
		}
	}
	for _, e := range list {
		name := filepath.Join(folder, e.Name())
		switch {
		case e.IsDir() && blueprint:
		case e.IsDir() && strings.HasPrefix(e.Name(), "."):
			leave(name+"/", "a hidden folder")
		case e.IsDir():
			if err = f.folder(name); err != nil {
				return err
			}
		case !e.Type().IsRegular():
			leave(name, "not an ordinary file")
		case e.Name() == receiptFile:
			leave(name, "the receipt of something that is not beside it")
		case filepath.Ext(name) != ".json":
			leave(name, notStored)
		default:
			item, reason, err := f.document(name)
			if err != nil {
				return err
			}
			if item == nil {
				leave(name, reason)
				continue
			}
			f.items = append(f.items, item)
		}
	}
	// What went into the archive of a file beside it was not left out.
	for _, l := range rest {
		if !slices.ContainsFunc(f.items[found:], func(i *Item) bool {
			return i.Folder() == folder && slices.ContainsFunc(i.entries, func(e entry) bool { return e.name == filepath.Base(l.Path) })
		}) {
			f.out = append(f.out, l)
		}
	}
	if len(f.items) == found {
		f.out = append(f.out[:out], Left{folder + "/", "holds no file that the console stores"})
	}
	return nil
}

const notStored = "not a file that the console stores"

// whole is a folder that is one file, with everything in it.
func (f *finder) whole(kind, folder string) error {
	k, _ := KindOf(kind)
	r, err := readReceipt(folder)
	if err != nil {
		return err
	}
	f.items = append(f.items, &Item{Kind: k, Path: folder, Collection: r.Collection, created: r.Created, receipt: r.digest})
	return nil
}

// document recognises a JSON file by the format that it says it has. A reason says why it
// is not one the console stores; an error means that it cannot be sent as it is.
func (f *finder) document(name string) (*Item, string, error) {
	raw, mode, err := readFile(name)
	if errors.Is(err, errTooLarge) {
		return nil, err.Error(), nil
	}
	if err != nil {
		return nil, "", err
	}
	return recognise(name, raw, mode)
}

// ManifestOf is the file for a capability manifest that Interceptor has just made.
func ManifestOf(raw []byte) (*Item, error) {
	item, _, err := recognise("", raw, 0600)
	if err == nil && (item == nil || item.Kind.ID != Manifest || item.Environment == "") {
		err = errors.New("Interceptor's record of the blueprint does not say which environment it describes")
	}
	return item, err
}

func recognise(name string, raw []byte, mode fs.FileMode) (*Item, string, error) {
	var is struct {
		Schema string `json:"schema_version"`
		API    string `json:"api_version"`
	}
	if json.Unmarshal(raw, &is) != nil {
		return nil, notStored, nil
	}
	format := cmp.Or(is.Schema, is.API)
	if slash := strings.LastIndex(format, "/"); slash >= 0 {
		format = format[:slash]
	}
	kind, ok := kindWhere(func(k Kind) bool { return slices.Contains(k.formats, format) })
	if !ok {
		return nil, notStored, nil
	}
	var says struct {
		Collection string          `json:"collection"`
		PQC        json.RawMessage `json:"pqc"`
		Digest     string          `json:"digest"`
		Recorded   struct {
			Collection string `json:"collection"`
			Created    string `json:"created_at"`
		} `json:"recorded"`
		Environment string `json:"environment_digest"`
	}
	// A field of another type than these is for the console to refuse, with its reason.
	var other *json.UnmarshalTypeError
	if err := json.Unmarshal(raw, &says); err != nil && !errors.As(err, &other) {
		return nil, "", fmt.Errorf("%s: %w", name, err)
	}
	folder := filepath.Dir(name)
	if kind.Folder {
		return &Item{Kind: kind, Path: folder, Collection: says.Collection}, "", nil
	}
	item := &Item{Kind: kind, Path: name, digests: []string{contracts.RawDigest(raw)}}
	main := kind.File
	switch kind.ID {
	case Manifest:
		main = "sha256-" + strings.TrimPrefix(item.digests[0], "sha256:") + ".json"
		item.Environment = says.Environment
		item.digests = append(item.digests, says.Digest)
	case "test-report":
		item.Collection, item.created = says.Recorded.Collection, says.Recorded.Created
	case bundle:
		if len(says.PQC) > 0 {
			item.Kind, _ = KindOf(pqcBundle)
		}
	}
	if canonical, err := contracts.CanonicalDigest(raw, documentLimit); err == nil {
		item.digests = append(item.digests, canonical)
	}
	// The archive uses the name that Operator gives such a file, whatever it is called
	// here, so that it is found by that name when it is fetched again.
	item.entries = []entry{{name: main, mode: mode, data: raw}}
	if main == "scenario-bundle.json" {
		if err := item.addCapabilities(folder); err != nil {
			return nil, "", fmt.Errorf("%s cannot be sent without the files that operatorctl run needs beside it: %w", name, err)
		}
	}
	if kind.ID != Manifest {
		r, err := readReceipt(folder)
		if err != nil {
			return nil, "", err
		}
		if slices.Contains(r.lists, main) {
			item.Collection, item.created = cmp.Or(item.Collection, r.Collection), cmp.Or(item.created, r.Created)
			item.receipt = r.digest
			item.entries = append(item.entries, entry{name: receiptFile, mode: r.mode, data: r.raw})
		}
	}
	return item, "", nil
}

// addCapabilities adds what is kept beside a bundle: what the environment offers, and
// Interceptor's own record of it, which the first names.
func (i *Item) addCapabilities(folder string) error {
	raw, mode, err := readFile(filepath.Join(folder, capabilitiesFile))
	if err != nil {
		return err
	}
	var public struct {
		Source struct {
			Digest string `json:"raw_digest"`
		} `json:"source"`
	}
	if err = json.Unmarshal(raw, &public); err != nil {
		return fmt.Errorf("%s: %w", capabilitiesFile, err)
	}
	native := "sha256-" + strings.TrimPrefix(public.Source.Digest, "sha256:") + ".json"
	if !filepath.IsLocal(native) || filepath.Base(native) != native {
		return fmt.Errorf("%s does not name Interceptor's record of the environment", capabilitiesFile)
	}
	record, recordMode, err := readFile(filepath.Join(folder, native))
	i.entries = append(i.entries, entry{name: capabilitiesFile, mode: mode, data: raw}, entry{name: native, mode: recordMode, data: record})
	return err
}

type foundReceipt struct {
	Collection string `json:"collection"`
	Created    string `json:"created_at"`
	Outputs    []struct {
		Name string `json:"name"`
	} `json:"outputs"`
	lists  []string
	digest string
	raw    []byte
	mode   fs.FileMode
}

// readReceipt reads the receipt in a folder. One that is not there, or that is not a
// receipt, lists nothing.
func readReceipt(folder string) (r foundReceipt, err error) {
	raw, mode, err := readFile(filepath.Join(folder, receiptFile))
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errTooLarge) {
		return r, nil
	}
	if err != nil || json.Unmarshal(raw, &r) != nil {
		return foundReceipt{}, err
	}
	for _, o := range r.Outputs {
		r.lists = append(r.lists, o.Name)
	}
	r.digest, r.raw, r.mode = contracts.RawDigest(raw), raw, mode
	return r, nil
}

var errTooLarge = fmt.Errorf("larger than %d MiB", documentLimit>>20)

func readFile(name string) ([]byte, fs.FileMode, error) {
	info, err := os.Stat(name)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%s is not a file", name)
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, documentLimit+1))
	if err == nil && len(raw) > documentLimit {
		err = errTooLarge
	}
	return raw, info.Mode().Perm(), err
}
