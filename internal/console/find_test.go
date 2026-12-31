//go:build linux || darwin

package console

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
)

// tree writes files, each with its folders, and returns their folder.
func tree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		name = filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func document(format string, more ...string) string {
	field := "schema_version"
	if strings.Contains(format, "profile") || strings.Contains(format, "requirements") || strings.Contains(format, "export") || strings.Contains(format, "manifest") {
		field = "api_version"
	}
	return "{" + strings.Join(append([]string{fmt.Sprintf("%q:%q", field, format)}, more...), ",") + "}"
}

func receiptOf(collection, created string, outputs ...string) string {
	list := []map[string]string{}
	for _, o := range outputs {
		list = append(list, map[string]string{"name": o})
	}
	raw, _ := json.Marshal(map[string]any{"schema_version": "operator.dev/task-receipt/v1alpha1", "collection": collection, "created_at": created, "outputs": list})
	return string(raw)
}

func nameOfRecord(record string) string {
	return "sha256-" + strings.TrimPrefix(contracts.RawDigest([]byte(record)), "sha256:") + ".json"
}

const environment = "sha256:e000000000000000000000000000000000000000000000000000000000000000"

func record(more string) string {
	return document("interceptor.dev/capability-manifest/v1alpha3", `"digest":"sha256:d`+more+`"`, `"environment_digest":"`+environment+`"`)
}

// bundled is a bundle's folder.
func bundled(folder, bundle, record string) map[string]string {
	return map[string]string{
		folder + "scenario-bundle.json": bundle,
		folder + "capabilities.json":    `{"schema_version":"operator.dev/target-capability-manifest/v1alpha1","source":{"raw_digest":"` + contracts.RawDigest([]byte(record)) + `"}}`,
		folder + nameOfRecord(record):   record,
	}
}

func merge(all ...map[string]string) map[string]string {
	out := map[string]string{}
	for _, m := range all {
		for name, text := range m {
			out[name] = text
		}
	}
	return out
}

func found(t *testing.T, root string, paths ...string) (kinds, left []string, items []*Item) {
	t.Helper()
	if len(paths) == 0 {
		paths = []string{""}
	}
	for i := range paths {
		paths[i] = filepath.Join(root, paths[i])
	}
	items, out, err := Find(context.Background(), paths...)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range items {
		name, _ := filepath.Rel(root, i.Path)
		kinds = append(kinds, i.Kind.ID+" "+name)
	}
	for _, l := range out {
		left = append(left, strings.TrimPrefix(l.Path, root+"/")+": "+l.Reason)
	}
	return kinds, left, items
}

func names(i *Item) string {
	out := []string{}
	for _, e := range i.entries {
		out = append(out, e.name)
	}
	return strings.Join(out, " ")
}

// Each kind is recognised by itself, in its own folder and inside a larger one, with and
// without a receipt.
func TestEveryKindIsRecognised(t *testing.T) {
	bundle := document("operator.dev/scenario-bundle/v1alpha1")
	documents := map[string]string{
		"architecture":      document("operator.dev/review-architecture/v1alpha1"),
		"threat-model":      document("operator.dev/review-threat-model/v1alpha1"),
		"vulnerability":     document("operator.dev/review-vulnerability/v1alpha1"),
		"cryptography":      document("operator.dev/review-cryptography/v1alpha1"),
		"scenario-template": document("operator.dev/scenario-template/v1alpha1"),
		"target-profile":    document("operator.dev/target-profile/v1alpha1"),
		"pqc-requirements":  document("operator.dev/pqc-requirements/v1alpha1"),
		"test-report":       document("operator.dev/campaign-report/v1alpha3", `"recorded":{"collection":"shop","created_at":"2026-12-01T00:00:00Z"}`),
	}
	everything := map[string]string{}
	for id, text := range documents {
		kind, _ := KindOf(id)
		for _, receipt := range []bool{true, false} {
			files := map[string]string{"x/" + kind.File: text}
			if receipt {
				files["x/receipt.json"] = receiptOf("shop", "2026-12-01T00:00:00Z", kind.File)
			}
			root := tree(t, files)
			for _, path := range []string{"", "x", "x/" + kind.File} {
				kinds, left, items := found(t, root, path)
				if !slices.Equal(kinds, []string{id + " x/" + kind.File}) || len(left) != 0 {
					t.Fatal(id, receipt, path, kinds, left)
				}
				if want := map[bool]string{true: kind.File + " receipt.json", false: kind.File}[receipt]; names(items[0]) != want {
					t.Error(id, receipt, path, names(items[0]))
				}
				if receipt && items[0].Collection != "shop" || !items[0].Is(id, contracts.RawDigest([]byte(text))) {
					t.Error(id, items[0])
				}
			}
			for name, content := range files {
				everything[id+strings.TrimPrefix(name, "x")] = content
			}
		}
	}
	for id, text := range map[string]string{"scenario-bundle": bundle, "pqc-bundle": document("operator.dev/scenario-bundle/v1alpha1", `"pqc":{}`)} {
		native := record(id)
		files := bundled(id+"/", text, native)
		root := tree(t, files)
		kinds, left, items := found(t, root)
		if !slices.Equal(kinds, []string{"capability-manifest " + id + "/" + nameOfRecord(native), id + " " + id + "/scenario-bundle.json"}) || len(left) != 0 {
			t.Fatal(id, kinds, left)
		}
		if names(items[0]) != nameOfRecord(native) || names(items[1]) != "scenario-bundle.json capabilities.json "+nameOfRecord(native) {
			t.Error(id, names(items[0]), names(items[1]))
		}
		if !items[0].Is(Manifest, "sha256:d"+id) || items[0].Environment != environment {
			t.Error("the manifest is not known by its own digest", items[0])
		}
		everything = merge(everything, files)
	}
	whole := map[string]string{
		"environment/environment.yaml": "x", "environment/receipt.json": receiptOf("shop", "", "environment.yaml"), "environment/assets/architecture.json": documents["architecture"],
		"export/export.json": document("operator.dev/campaign-export/v1alpha2", `"collection":"shop"`), "export/content/architecture.json": documents["architecture"],
	}
	root := tree(t, whole)
	for _, paths := range [][]string{{""}, {"environment", "export"}, {"environment/environment.yaml", "export/export.json"}, {"", "environment", "export"}} {
		kinds, left, items := found(t, root, paths...)
		if !slices.Equal(kinds, []string{"environment-blueprint environment", "test-export export"}) || len(left) != 0 || items[0].Collection != "shop" || items[1].Collection != "shop" {
			t.Fatal(paths, kinds, left)
		}
	}
	everything = merge(everything, whole)
	kinds, left, _ := found(t, tree(t, everything))
	order := []string{}
	for _, k := range kinds {
		order = append(order, strings.Fields(k)[0])
	}
	if want := "architecture threat-model vulnerability cryptography scenario-template target-profile pqc-requirements environment-blueprint capability-manifest capability-manifest scenario-bundle pqc-bundle test-report test-export"; strings.Join(order, " ") != want || len(left) != 0 {
		t.Fatal(kinds, left)
	}
}

func TestWhatIsLeftOutIsSaid(t *testing.T) {
	bundle, native := document("operator.dev/scenario-bundle/v1alpha1"), record("1")
	architecture := document("operator.dev/review-architecture/v1alpha1")
	root := tree(t, merge(map[string]string{
		"architecture/architecture.json": architecture, "architecture/receipt.json": receiptOf("shop", "", "architecture.json"),
		"copy/architecture.json": architecture,
		"notes/a.txt":            "x", "notes/deep/b.json": "{}",
		"profiles/prod.json": document("operator.dev/target-profile/v1alpha1"), "profiles/receipt.json": receiptOf("shop", "", "architecture.json"), "profiles/other.json": "{}", "profiles/readme.md": "x",
		"interceptor.log": "x",
		".git/config":     "x",
	}, bundled("bundle/", bundle, native), bundled("run/input/", bundle, native), map[string]string{"run/run.json": "{}", "bundle/receipt.json": receiptOf("shop", "", "scenario-bundle.json", "capabilities.json", nameOfRecord(native))}))
	if err := os.Symlink("architecture", filepath.Join(root, "latest")); err != nil {
		t.Fatal(err)
	}
	kinds, left, items := found(t, root)
	if want := []string{"architecture architecture/architecture.json", "target-profile profiles/prod.json", "capability-manifest bundle/" + nameOfRecord(native), "scenario-bundle bundle/scenario-bundle.json"}; !slices.Equal(kinds, want) {
		t.Fatal(kinds)
	}
	want := []string{
		"notes/: holds no file that the console stores",
		"profiles/other.json: not a file that the console stores", "profiles/readme.md: not a file that the console stores",
		"profiles/receipt.json: the receipt of something that is not beside it",
		"run/run.json: not a file that the console stores",
		".git/: a hidden folder", "interceptor.log: not a file that the console stores", "latest: not an ordinary file",
		"copy/architecture.json: the same file as " + root + "/architecture/architecture.json",
		"run/input/" + nameOfRecord(native) + ": the same file as " + root + "/bundle/" + nameOfRecord(native),
		"run/input/scenario-bundle.json: the same file as " + root + "/bundle/scenario-bundle.json",
	}
	slices.Sort(left)
	slices.Sort(want)
	if !slices.Equal(left, want) {
		t.Fatalf("%q", left)
	}
	// It is sent under the name that Operator gives such a file.
	if names(items[1]) != "target-profile.json" {
		t.Fatal(names(items[1]))
	}
	if kinds, left, _ = found(t, root, "notes"); len(kinds) != 0 || !slices.Equal(left, []string{"notes/: holds no file that the console stores"}) {
		t.Fatal(kinds, left)
	}
}

// The copy with a receipt is the one that is sent, wherever it is found.
func TestACopyWithoutItsReceiptIsNotSent(t *testing.T) {
	text := document("operator.dev/review-architecture/v1alpha1")
	root := tree(t, map[string]string{"a/architecture.json": text, "b/architecture.json": text, "b/receipt.json": receiptOf("shop", "", "architecture.json"), "c/architecture.json": text})
	if kinds, left, _ := found(t, root); !slices.Equal(kinds, []string{"architecture b/architecture.json"}) || len(left) != 2 {
		t.Fatal(kinds, left)
	}
}

func TestLaterFilesOfAKindComeLast(t *testing.T) {
	text := func(n string) string { return document("operator.dev/review-architecture/v1alpha1", `"n":`+n) }
	root := tree(t, map[string]string{
		"a/architecture.json": text("2"), "a/receipt.json": receiptOf("", "2026-12-02T00:00:00Z", "architecture.json"),
		"b/architecture.json": text("1"), "b/receipt.json": receiptOf("", "2026-12-01T00:00:00Z", "architecture.json"),
	})
	if kinds, _, _ := found(t, root); !slices.Equal(kinds, []string{"architecture b/architecture.json", "architecture a/architecture.json"}) {
		t.Fatal(kinds)
	}
}

func TestFilesThatCannotBeSentStopThePush(t *testing.T) {
	bundle, native := document("operator.dev/scenario-bundle/v1alpha1"), record("1")
	alone := bundled("", bundle, native)
	delete(alone, "capabilities.json")
	without := bundled("", bundle, native)
	delete(without, nameOfRecord(native))
	many := map[string]string{}
	for i := range 30 {
		many[fmt.Sprint(i)] = ""
	}
	for name, c := range map[string]struct {
		files map[string]string
		limit int
		says  string
	}{
		"no capabilities": {alone, searchLimit, "capabilities.json"},
		"no record":       {without, searchLimit, nameOfRecord(native)},
		"another name":    {map[string]string{"scenario-bundle.json": bundle, "capabilities.json": `{"source":{"raw_digest":"../../x"}}`}, searchLimit, "does not name"},
		"too much":        {many, 20, "name the folders that Operator wrote"},
	} {
		if _, _, err := find(context.Background(), c.limit, tree(t, c.files)); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Error(name, err)
		}
	}
	if _, _, err := Find(context.Background(), filepath.Join(t.TempDir(), "missing")); !os.IsNotExist(err) {
		t.Error(err)
	}
}
