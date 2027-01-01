//go:build linux || darwin

package console

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/klauspost/compress/zstd"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

// The console's limits on one push, which also bound what a fetched archive may hold.
const (
	archiveLimit  = 100 << 20 // compressed
	unpackedLimit = 1 << 30
	entryLimit    = 20000
	windowLimit   = 32 << 20
)

// entry is one file of an archive that was read to recognise it.
type entry struct {
	name string
	mode fs.FileMode
	data []byte
}

// pack writes the archive of a file: a tar compressed with zstd, with paths relative to
// its folder and the modes of files and folders. Times and owners are left out.
func (i *Item) pack(ctx context.Context, out io.Writer) error {
	z, err := zstd.NewWriter(out, zstd.WithWindowSize(8<<20), zstd.WithEncoderConcurrency(1))
	if err != nil {
		return err
	}
	t := tar.NewWriter(z)
	if i.Kind.Folder {
		err = packFolder(ctx, t, i.Path)
	} else {
		for _, e := range i.entries {
			if err = errors.Join(err, t.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: e.name, Mode: int64(e.mode), Size: int64(len(e.data)), Format: tar.FormatPAX})); err == nil {
				_, err = t.Write(e.data)
			}
		}
	}
	if err == nil {
		err = t.Close()
	}
	return errors.Join(err, z.Close())
}

func packFolder(ctx context.Context, t *tar.Writer, folder string) error {
	return walk(folder, func(root *os.Root, name string, info fs.FileInfo) error {
		if err := ctx.Err(); err != nil || name == lockFile {
			return err
		}
		h := &tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: int64(info.Mode().Perm()), Format: tar.FormatPAX}
		switch {
		case info.IsDir():
			h.Typeflag, h.Name = tar.TypeDir, name+"/"
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := root.Readlink(name)
			if err != nil {
				return err
			}
			h.Typeflag, h.Linkname = tar.TypeSymlink, link
		case info.Mode().IsRegular():
			h.Size = info.Size()
		default:
			return fmt.Errorf("%s is neither a file, a folder nor a link", filepath.Join(folder, name))
		}
		if err := t.WriteHeader(h); err != nil || h.Typeflag != tar.TypeReg {
			return err
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		// The archive refuses more or fewer bytes than its header says.
		if _, err = io.Copy(t, f); err == nil {
			err = t.Flush()
		}
		if err != nil {
			return fmt.Errorf("%s changed while it was read: %w", filepath.Join(folder, name), err)
		}
		return nil
	})
}

// walk visits everything in a folder, without following links.
func walk(folder string, visit func(root *os.Root, name string, info fs.FileInfo) error) error {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		return visit(root, name, info)
	})
}

// fingerprint is the console's digest of a file, taken from what is on disk: of the bytes
// of its main file, or for a folder of the modes, digests and paths of everything in it
// but the receipt.
func fingerprint(kind Kind, folder, main string) (string, error) {
	if !kind.Folder {
		raw, _, err := readFile(filepath.Join(folder, main))
		return contracts.RawDigest(raw), err
	}
	lines := map[string]string{}
	err := walk(folder, func(root *os.Root, name string, info fs.FileInfo) error {
		mode, digest := fmt.Sprintf("%04o", info.Mode().Perm()), ""
		switch {
		case info.IsDir() || name == receiptFile:
			return nil
		case info.Mode()&fs.ModeSymlink != 0:
			link, err := root.Readlink(name)
			if err != nil {
				return err
			}
			mode, digest = "link", contracts.RawDigest([]byte(link))
		default:
			raw, err := root.ReadFile(name)
			if err != nil {
				return err
			}
			digest = contracts.RawDigest(raw)
		}
		lines[name] = mode + " " + strings.TrimPrefix(digest, "sha256:") + " " + name + "\n"
		return nil
	})
	names := make([]string, 0, len(lines))
	for name := range lines {
		names = append(names, name)
	}
	slices.Sort(names)
	var all strings.Builder
	for _, name := range names {
		all.WriteString(lines[name])
	}
	return contracts.RawDigest([]byte(all.String())), err
}

var errUnpacked = fmt.Errorf("it holds more than %d MiB", unpackedLimit>>20)

// metered ends a stream that holds more than its limit.
type metered struct {
	from io.Reader
	left int64
}

func (m *metered) Read(p []byte) (int, error) {
	n, err := m.from.Read(p)
	if m.left -= int64(n); m.left < 0 {
		return 0, errUnpacked
	}
	return n, err
}

// unpack writes an archive into an empty folder, with the modes that it gives. Nothing is
// written outside the folder, and no link in it leads out of it.
func unpack(ctx context.Context, archive []byte, folder string) error {
	return unpackWithin(ctx, archive, folder, unpackedLimit, entryLimit)
}

func unpackWithin(ctx context.Context, archive []byte, folder string, size int64, count int) error {
	z, err := zstd.NewReader(bytes.NewReader(archive), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(windowLimit))
	if err != nil {
		return err
	}
	defer z.Close()
	root, err := os.OpenRoot(folder)
	if err != nil {
		return err
	}
	defer root.Close()
	seen, folders, links := map[string]byte{}, []*tar.Header{}, []string{}
	left := size
	for t := tar.NewReader(&metered{z, size}); ; {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		name := path.Clean(h.Name)
		if name == "." && h.Typeflag == tar.TypeDir {
			continue
		}
		if !filepath.IsLocal(h.Name) || name == "." || strings.ContainsAny(h.Name, "\\\x00") {
			return fmt.Errorf("it holds the path %q, which is not one inside its folder", h.Name)
		}
		if h.Mode&^0777 != 0 {
			return fmt.Errorf("%q has special permissions", name)
		}
		if _, twice := seen[name]; twice {
			return fmt.Errorf("it holds %q twice", name)
		}
		if seen[name] = h.Typeflag; len(seen) > count {
			return fmt.Errorf("it holds more than %d files", count)
		}
		for up := path.Dir(name); up != "."; up = path.Dir(up) {
			if kind, ok := seen[up]; ok && kind != tar.TypeDir {
				return fmt.Errorf("%q is inside something that is not a folder", name)
			}
		}
		if err = root.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			folders = append(folders, h)
			err = root.MkdirAll(name, 0700)
		case tar.TypeSymlink:
			links = append(links, name)
			err = root.Symlink(h.Linkname, name)
		case tar.TypeReg:
			// A sparse file comes to more bytes than the archive holds of it.
			if left -= h.Size; left < 0 {
				return errUnpacked
			}
			err = unpackFile(root, name, fs.FileMode(h.Mode), t)
		default:
			err = fmt.Errorf("%q is neither a file, a folder nor a link", name)
		}
		if err != nil {
			return err
		}
	}
	// Following each link shows where it really leads, also through other links.
	for _, name := range links {
		if _, err = root.Stat(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("the link %q cannot be used: %w", name, err)
		}
	}
	// A folder may not let its owner write, so it gets its mode when it is full.
	slices.SortFunc(folders, func(a, b *tar.Header) int { return strings.Compare(b.Name, a.Name) })
	for _, h := range folders {
		if err = root.Chmod(path.Clean(h.Name), fs.FileMode(h.Mode)); err != nil {
			return err
		}
	}
	return nil
}

func unpackFile(root *os.Root, name string, mode fs.FileMode, from io.Reader) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, from)
	if err == nil {
		err = f.Chmod(mode) // whatever the umask
	}
	return errors.Join(err, f.Close())
}
