//go:build linux || darwin

package console

import (
	"archive/tar"
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func state(t *testing.T, folder string) string {
	t.Helper()
	var out strings.Builder
	if err := walk(folder, func(root *os.Root, name string, info fs.FileInfo) error {
		text := ""
		if info.Mode().IsRegular() {
			raw, err := root.ReadFile(name)
			if err != nil {
				return err
			}
			text = string(raw)
		} else if info.Mode()&fs.ModeSymlink != 0 {
			text, _ = root.Readlink(name)
			out.WriteString("link " + name + " " + text + "\n")
			return nil
		}
		out.WriteString(info.Mode().String() + " " + name + " " + text + "\n")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// A blueprint comes back with the same bytes, links and modes, whatever the umask, since
// all of them are part of Interceptor's digest of it.
func TestABlueprintComesBackExactly(t *testing.T) {
	root := tree(t, map[string]string{"environment.yaml": "x", "receipt.json": "{}", "assets/tools/run": "#!", "assets/a.json": "{}", "assets.txt": "sorts between", "assets/locked/file": "y"})
	for name, mode := range map[string]fs.FileMode{"environment.yaml": 0640, "assets/tools/run": 0755, "assets/a.json": 0444, "assets/tools": 0751, "assets": 0777, "assets/locked": 0555} {
		if err := os.Chmod(filepath.Join(root, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	defer os.Chmod(filepath.Join(root, "assets/locked"), 0700)
	if err := os.Symlink("tools/run", filepath.Join(root, "assets/link")); err != nil {
		t.Fatal(err)
	}
	want := state(t, root)
	kind, _ := KindOf(Blueprint)
	digest, err := fingerprint(kind, root, "")
	if err != nil {
		t.Fatal(err)
	}
	// Interceptor's lock is made again wherever the blueprint is used.
	if err := os.WriteFile(filepath.Join(root, lockFile), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	archives, err := Pack(context.Background(), []*Item{{Kind: kind, Path: root}})
	if err != nil {
		t.Fatal(err)
	}
	old := syscall.Umask(0077)
	defer syscall.Umask(old)
	to := t.TempDir()
	defer os.Chmod(filepath.Join(to, "assets/locked"), 0700)
	if err = unpack(context.Background(), archives[0].Data, to); err != nil {
		t.Fatal(err)
	}
	if got := state(t, to); got != want {
		t.Fatalf("got\n%swant\n%s", got, want)
	}
	if got, err := fingerprint(kind, to, ""); err != nil || got != digest {
		t.Fatal(got, digest, err)
	}
	if err = os.Chmod(filepath.Join(to, "environment.yaml"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, _ := fingerprint(kind, to, ""); got == digest {
		t.Fatal("another mode has the same digest")
	}
}

func archive(t *testing.T, headers ...tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	z, _ := zstd.NewWriter(&out)
	w := tar.NewWriter(z)
	for _, h := range headers {
		text := []byte(nil)
		if h.Typeflag == 0 {
			h.Typeflag, text = tar.TypeReg, []byte("text")
		}
		h.Size = int64(len(text))
		if err := w.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(text); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestAnArchiveStaysInItsFolder(t *testing.T) {
	link := func(name, to string) tar.Header {
		return tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: to, Mode: 0777}
	}
	folder := func(name string) tar.Header { return tar.Header{Typeflag: tar.TypeDir, Name: name, Mode: 0700} }
	file := func(name string) tar.Header { return tar.Header{Name: name, Mode: 0600} }
	for name, headers := range map[string][]tar.Header{
		"absolute":            {file("/etc/x")},
		"above":               {file("../x")},
		"above through":       {file("a/../../x")},
		"backslash":           {file(`a\..\x`)},
		"twice":               {file("a"), file("a")},
		"link above":          {link("a", "../x")},
		"absolute link":       {link("a", "/etc")},
		"link through a link": {folder("p"), folder("p/q"), link("p/q/up", "../.."), link("out", "p/q/up/..")},
		"file through a link": {folder("real"), link("a", "real"), file("a/x")},
		"file in a file":      {file("a"), file("a/x")},
		"device":              {{Typeflag: tar.TypeChar, Name: "a"}},
		"hard link":           {file("a"), {Typeflag: tar.TypeLink, Name: "b", Linkname: "a"}},
		"set-user-ID":         {{Name: "a", Mode: 04755}},
	} {
		to := filepath.Join(t.TempDir(), "in", "to")
		if err := os.MkdirAll(to, 0700); err != nil {
			t.Fatal(err)
		}
		if err := unpack(context.Background(), archive(t, headers...), to); err == nil {
			t.Error("accepted", name)
		}
		if outside, _ := os.ReadDir(filepath.Dir(to)); len(outside) != 1 {
			t.Error(name, "wrote outside its folder")
		}
	}
	fine := archive(t, folder("a/"), file("a/x"), link("b", "a/x"), link("later", "a/missing"))
	if err := unpack(context.Background(), fine, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := unpackWithin(context.Background(), fine, t.TempDir(), unpackedLimit, 3); err == nil || !strings.Contains(err.Error(), "more than 3 files") {
		t.Fatal(err)
	}
	if err := unpackWithin(context.Background(), fine, t.TempDir(), 600, entryLimit); err == nil {
		t.Fatal("unpacked more than its limit")
	}
	for _, sizes := range [][]string{{"20000"}, {"6000", "6000"}} {
		folder := t.TempDir()
		if err := unpackWithin(context.Background(), sparse(t, sizes...), folder, 10000, entryLimit); err == nil || !strings.Contains(err.Error(), "holds more than") {
			t.Fatalf("sparse files of %v bytes, over the limit: %v", sizes, err)
		}
		if made, _ := os.ReadDir(folder); len(made) != len(sizes)-1 {
			t.Fatal("made the file that passes the limit", made)
		}
	}
	if err := unpackWithin(context.Background(), sparse(t, "9000"), t.TempDir(), 10000, entryLimit); err != nil {
		t.Fatal("a sparse file within the limit:", err)
	}
	if err := unpack(context.Background(), fine[:len(fine)/2], t.TempDir()); err == nil {
		t.Fatal("accepted half an archive")
	}
}

func TestFilesOfOneKindGetFoldersThatTellThemApart(t *testing.T) {
	agent, quantum, both := []string{"ai-agent"}, []string{"post-quantum"}, []string{"ai-agent", "post-quantum"}
	place := func(oneKind bool, files ...File) string { return strings.Join(Folders(files, oneKind), " ") }
	for _, c := range []struct{ got, want string }{
		{place(false, File{Kind: "architecture", Testing: both}, File{Kind: Profile, Testing: agent}), "architecture target-profile"},
		{place(false, File{Kind: Profile, Testing: agent}, File{Kind: Profile, Testing: quantum}), "target-profile/ai-agent target-profile/post-quantum"},
		{place(true, File{Kind: Profile, Testing: agent}, File{Kind: Profile, Testing: quantum}), "ai-agent post-quantum"},
		{place(false, File{Kind: Template, Testing: agent, Name: "intrusive/a"}, File{Kind: Template, Testing: agent, Name: "a"}), "scenario-template/intrusive/a scenario-template/a"},
		{place(false, File{Kind: Template, Testing: agent, Name: "a", Version: 1}, File{Kind: Template, Testing: agent, Name: "a", Version: 3}), "scenario-template/version-1 scenario-template/version-3"},
		{place(true, File{Kind: "architecture", Testing: both}), ""},
	} {
		if c.got != c.want {
			t.Errorf("%q, not %q", c.got, c.want)
		}
	}
}

// sparse is an archive of a few hundred bytes with files that come to these sizes when they
// are written. tar.Writer makes no sparse files, so the records are renamed afterwards.
func sparse(t *testing.T, sizes ...string) []byte {
	t.Helper()
	var raw bytes.Buffer
	w := tar.NewWriter(&raw)
	for i, size := range sizes {
		name := string(rune('a' + i))
		if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0600, Format: tar.FormatPAX, PAXRecords: map[string]string{
			"GNX.sparse.major": "0", "GNX.sparse.minor": "1", "GNX.sparse.name": name,
			"GNX.sparse.size": size, "GNX.sparse.numblocks": "1", "GNX.sparse.map": size + ",0"}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	z, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	return z.EncodeAll(bytes.ReplaceAll(raw.Bytes(), []byte("GNX.sparse"), []byte("GNU.sparse")), nil)
}
