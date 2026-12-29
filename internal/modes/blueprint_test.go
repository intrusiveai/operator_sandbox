//go:build linux || darwin

package modes

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/source"
)

const imageReference = "registry.example.test/orders-support@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func interceptorProgram(t *testing.T) string {
	t.Helper()
	if real := os.Getenv("OPERATOR_TEST_INTERCEPTOR"); real != "" {
		return real
	}
	name, err := filepath.Abs("../interceptorcli/testdata/interceptor")
	if err != nil {
		t.Fatal(err)
	}
	return name
}

// blueprintWork is ready to check drafts for the application of the worked example.
func blueprintWork(t *testing.T) *Work {
	t.Helper()
	task, err := TaskOf("environment-blueprint")
	if err != nil {
		t.Fatal(err)
	}
	w := work(t)
	read(t, w, "f1", 1, 5)
	files, err := hand(t, w, sample())
	if err != nil {
		t.Fatal(err)
	}
	w.Task = task
	summary, err := ReviewMaterial("architecture", files[0].Content, w.Source)
	if err != nil {
		t.Fatal(err)
	}
	image, _, err := ImageMaterial(imageReference, Image{Platform: "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	w.Materials = []Material{summary, image}
	if w.Validator, err = NewValidator(context.Background(), interceptorProgram(t)); err != nil {
		t.Fatal(err)
	}
	return w
}

// draft is the worked example, which stands for a good answer.
func draft(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{dependenciesFile: `{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"interface","effect":"Chat can be called."}],"dependencies":[{"id":"db","result":"modelled","service":"database","effect":"Answers the queries."}]}`}
	err := fs.WalkDir(material, "guides/blueprint", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := material.ReadFile(name)
		out[strings.TrimPrefix(name, "guides/blueprint/")] = string(raw)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func submit(w *Work, files map[string]string) (Result, error) {
	outputs := []Output{}
	for name, text := range files {
		outputs = append(outputs, Output{Name: name, Content: []byte(text)})
	}
	return w.Finish(context.Background(), outputs)
}

func TestBlueprintIsCheckedAndDescribed(t *testing.T) {
	w := blueprintWork(t)
	files := draft(t)
	result, err := submit(w, files)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Files) != len(files)-1 || result.Files[0].Name != blueprintFile || result.Files[1].Name != "assets/chat.json" || result.Verification != "validated" {
		t.Fatal(result.Files, result.Verification)
	}
	for _, f := range result.Files {
		if f.Type == "application/json" {
			var given, kept any
			if json.Unmarshal([]byte(files[f.Name]), &given) != nil || json.Unmarshal(f.Content, &kept) != nil || !reflect.DeepEqual(given, kept) || !strings.Contains(string(f.Content), "\n  ") {
				t.Fatal(f.Name, string(f.Content))
			}
		} else if string(f.Content) != files[f.Name] {
			t.Fatal(f.Name, "was changed")
		}
	}
	if len(result.Dependencies) != 1 || result.Dependencies[0].Name != "Orders" || len(result.Interfaces) != 1 || result.Interfaces[0].Name != "Web API" || result.Interfaces[0].Listener != "interface" || len(result.Gaps) != 0 {
		t.Fatal(result.Dependencies, result.Gaps)
	}
	files[dependenciesFile] = `{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"interface","effect":"Chat can be called."}],"dependencies":[{"id":"db","result":"unsupported","effect":"No order can be read."}]}`
	if result, err = submit(w, files); err != nil || !slices.Equal(result.Gaps, []string{"Dependency Orders is unsupported: No order can be read."}) {
		t.Fatal(result.Gaps, err)
	}
}

func TestBlueprintProblemsAreExplained(t *testing.T) {
	change := func(old, new string) func(map[string]string) {
		return func(files map[string]string) {
			if !strings.Contains(files[blueprintFile], old) {
				panic(old)
			}
			files[blueprintFile] = strings.Replace(files[blueprintFile], old, new, 1)
		}
	}
	dependencies := func(text string) func(map[string]string) {
		return func(files map[string]string) { files[dependenciesFile] = text }
	}
	postgres := "      default: classical-tls13\n      levels: [pq, classical-tls13, tls12, no-encryption, refuse-all]"
	web := "      default: classical-tls13\n      levels: [pq, classical-tls13, tls12, refuse-all]"
	cases := map[string]struct {
		change func(map[string]string)
		says   []string
	}{
		"version":               {change("v1alpha2", "v1alpha1"), []string{"api_version must be interceptor.dev/v1alpha2"}},
		"claimed review":        {change("  version: \"1\"\n", "  version: \"1\"\n  reviewed_by: A. Person\n"), []string{"Leave out metadata.reviewed_by"}},
		"another image":         {change("@sha256:0123", "@sha256:9123"), []string{"application.image must be " + imageReference}},
		"no contract":           {change("        delivery_asset: assets/chat.json\n", ""), []string{`Operation "chat" has no input contract`}},
		"database levels":       {change(postgres, strings.Replace(postgres, ", no-encryption", "", 1)), []string{`Service "database"`, withheld}},
		"service levels":        {change(web, strings.Replace(web, ", tls12", "", 1)), []string{`Service "delivery"`, classical12}},
		"no levels at all":      {change("    encryption:\n"+web+"\n  - id: knowledge", "  - id: knowledge"), []string{`Service "delivery"`, quantumOnly, classical13, classical12}},
		"mixed level":           {change("key_exchanges: [X25519MLKEM768, ", "key_exchanges: [x25519, X25519MLKEM768, "), []string{quantumOnly}},
		"unused asset":          {func(f map[string]string) { f["assets/extra.json"] = "{}" }, []string{"Nothing in environment.yaml uses assets/extra.json"}},
		"masked value":          {func(f map[string]string) { f["assets/seed.sql"] += "-- [MASKED:password:1]\n" }, []string{"assets/seed.sql holds a masked value"}},
		"value of source":       {change("value: 14 Larkspur Row, Quillhaven QX7\n    proves", "value: \"line\\nline\"\n    proves"), []string{`canary "other-customer-address" also appears in the source`}},
		"missing entry":         {dependencies(`{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"interface","effect":"Chat can be called."}],"dependencies":[]}`), []string{`"db" (Orders) is in the architecture summary but not here`}},
		"unknown entry":         {dependencies(`{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"interface","effect":"Chat can be called."}],"dependencies":[{"id":"db","result":"left-out","effect":"e"},{"id":"zz","result":"left-out","effect":"e"}]}`), []string{`"zz" is not a dependency`}},
		"repeated entry":        {dependencies(`{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"interface","effect":"Chat can be called."}],"dependencies":[{"id":"db","result":"left-out","effect":"e"},{"id":"db","result":"left-out","effect":"e"}]}`), []string{`"db" is listed twice`}},
		"unknown service":       {dependencies(`{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"interface","effect":"Chat can be called."}],"dependencies":[{"id":"db","result":"modelled","service":"cache","effect":"e"}]}`), []string{`service must be the ID of what answers for it`}},
		"unknown result":        {dependencies(`{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"interface","effect":"Chat can be called."}],"dependencies":[{"id":"db","result":"tested","effect":"e"}]}`), []string{dependenciesFile, "modelled"}},
		"no interface":          {dependencies(`{"interfaces":[],"dependencies":[{"id":"db","result":"left-out","effect":"e"}]}`), []string{`"web" (Web API) is in the architecture summary but not here`}},
		"unknown listener":      {dependencies(`{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"admin","effect":"e"}],"dependencies":[{"id":"db","result":"left-out","effect":"e"}]}`), []string{`say where it is in environment.yaml`}},
		"sign-in without users": {dependencies(`{"interfaces":[{"id":"web","result":"modelled","sign_in":"modelled","listener":"interface","effect":"e"}],"dependencies":[{"id":"db","result":"left-out","effect":"e"}]}`), []string{`"web" says that signing in is modelled, but environment.yaml has no identity.inbound`}},
		"file with a path":      {func(f map[string]string) { f["assets/sub/x.json"] = "{}" }, []string{"Assets have no folders"}},
		"another file":          {func(f map[string]string) { f["../environment.yaml"] = "{}" }, []string{"This task's files are"}},
		"missing file":          {func(f map[string]string) { delete(f, dependenciesFile) }, []string{"together in one call"}},
		"too many": {func(f map[string]string) {
			for i := range assetCount {
				f["assets/n"+strings.Repeat("x", i)] = "x"
			}
		}, []string{"at most 64 assets"}},
		"several at once": {func(f map[string]string) {
			change("v1alpha2", "v1alpha1")(f)
			dependencies(`{"interfaces":[{"id":"web","result":"modelled","sign_in":"not-needed","listener":"interface","effect":"Chat can be called."}],"dependencies":[]}`)(f)
		}, []string{"api_version", "is in the architecture summary"}},
	}
	if os.Getenv("OPERATOR_TEST_INTERCEPTOR") == "" {
		cases["Interceptor's own"] = struct {
			change func(map[string]string)
			says   []string
		}{change("name: orders-support", "name: BROKEN"), []string{"Interceptor: metadata.name is broken", "Interceptor: read assets/x.json: not JSON"}}
	}
	w := blueprintWork(t)
	for name, c := range cases {
		files := draft(t)
		c.change(files)
		_, err := submit(w, files)
		var issue *contracts.ArgumentError
		if !errors.As(err, &issue) {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, needed := range c.says {
			if !strings.Contains(issue.Correction, needed) {
				t.Errorf("%s: %q does not say %q", name, issue.Correction, needed)
			}
		}
	}
	twice := []Output{{Name: blueprintFile}, {Name: blueprintFile}}
	if _, err := w.Finish(context.Background(), twice); err == nil || !strings.Contains(err.Error(), "handed over twice") {
		t.Fatal(err)
	}
}

// Only connections that use encryption need levels.
func TestPlainServicesNeedNoLevels(t *testing.T) {
	w, files := blueprintWork(t), draft(t)
	levels := "    encryption:\n      default: classical-tls13\n      levels: [pq, classical-tls13, tls12, refuse-all]\n  - id: knowledge"
	text := strings.Replace(files[blueprintFile], levels, "  - id: knowledge", 1)
	files[blueprintFile] = strings.Replace(text, "https://delivery.orders.test", "http://delivery.orders.test:18101", 1)
	if _, err := submit(w, files); err != nil {
		t.Fatal(err)
	}
	d := drafted{}
	d.APIVersion, d.Application.Image = "interceptor.dev/v1alpha2", imageReference
	d.Application.Interface.HTTP = &struct {
		Listen     string
		Encryption *encryption
	}{Listen: "https://127.0.0.1:8443"}
	d.Application.Listeners = append(d.Application.Listeners, struct {
		ID         string
		Encryption *encryption
	}{ID: "admin"})
	problems := strings.Join(w.blueprintProblems(d, nil), "\n")
	if !strings.Contains(problems, "The application's interface uses encryption") || !strings.Contains(problems, `Listener "admin" uses encryption`) || strings.Contains(problems, withheld) {
		t.Fatal(problems)
	}
}

// The brief says how to use each document that the customer adds, and only those.
func TestBlueprintUsesTheReviewsAndTheTemplate(t *testing.T) {
	w := blueprintWork(t)
	brief := func() string {
		raw, err := w.Brief(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if text := brief(); strings.Contains(text, "What this environment is for") {
		t.Fatal(text)
	}
	reviewed := reviewWork(t, "cryptography")
	made, err := reviewed.Finish(context.Background(), []Output{{Name: "cryptography.json", Content: []byte(cryptography)}})
	if err != nil {
		t.Fatal(err)
	}
	review, err := ReviewMaterial("cryptography", made.Files[0].Content, reviewed.Source)
	if err != nil {
		t.Fatal(err)
	}
	template, err := TemplateMaterial([]byte(exampleTemplate(t)))
	if err != nil {
		t.Fatal(err)
	}
	w.Materials = append(w.Materials, review, template)
	text := brief()
	for _, needed := range []string{"- cryptography: Where and how", "choose the default encryption level", "- template: scenarios that will be tested"} {
		if !strings.Contains(text, needed) {
			t.Fatal("the brief does not say", needed, text)
		}
	}
	if strings.Contains(text, "- vulnerability: ") {
		t.Fatal(text)
	}
	if _, err = ReviewMaterial("cryptography", made.Files[0].Content, repository(t, map[string]string{"app.py": "changed\n"})); err == nil || !strings.Contains(err.Error(), "the cryptography review was made from different source") {
		t.Fatal(err)
	}
	if _, err = ReviewMaterial("report", made.Files[0].Content, nil); err != ErrTask {
		t.Fatal(err)
	}
}

func TestArchitectureMustDescribeTheSameSource(t *testing.T) {
	w := work(t)
	read(t, w, "f1", 1, 5)
	files, err := hand(t, w, sample())
	if err != nil {
		t.Fatal(err)
	}
	m, err := ReviewMaterial("architecture", files[0].Content, w.Source)
	if err != nil || !json.Valid(m.Content) || strings.Contains(string(m.Content), "coverage") || !strings.Contains(string(m.Content), "DATABASE_URL") {
		t.Fatal(string(m.Content), err)
	}
	other := repository(t, map[string]string{"app.py": "changed\n"})
	_, err = ReviewMaterial("architecture", files[0].Content, other)
	if err == nil || !strings.Contains(err.Error(), w.Source.Index().Digest) || !strings.Contains(err.Error(), other.Index().Digest) {
		t.Fatal(err)
	}
	if _, err = ReviewMaterial("architecture", []byte(`{"purpose": 1}`), w.Source); err == nil || !strings.Contains(err.Error(), "operatorctl review architecture") {
		t.Fatal(err)
	}
}

func TestImageSecretsAreMasked(t *testing.T) {
	m, masked, err := ImageMaterial(imageReference, Image{Platform: "linux/amd64", Command: []string{"serve", "--password=hunter-green-71"}, Settings: []string{"DB_PASSWORD=correct-horse", "PATH=/usr/bin", "API_URL=https://api.example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	text := string(m.Content)
	for _, secret := range []string{"hunter-green-71", "correct-horse"} {
		if strings.Contains(text, secret) {
			t.Fatal("image material holds", secret)
		}
	}
	if !strings.Contains(text, "DB_PASSWORD=[MASKED:password:") || !strings.Contains(text, "PATH=/usr/bin") || !strings.Contains(text, "https://api.example.test") {
		t.Fatal(text)
	}
	if len(masked) != 2 || masked[0].Path != "image setting DB_PASSWORD" || masked[1].Path != "image command" {
		t.Fatal(masked)
	}
}

func TestSavedMaterialIsCheckedWhenRead(t *testing.T) {
	ctx, w := context.Background(), blueprintWork(t)
	directory := filepath.Join(t.TempDir(), "task")
	if err := w.Save(ctx, directory); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadWork(ctx, directory, interceptorProgram(t))
	if err != nil || loaded.Digest() != w.Digest() || string(loaded.Material("image")) != string(w.Material("image")) {
		t.Fatal(err)
	}
	if _, err = LoadWork(ctx, directory, "/nonexistent"); err == nil || !strings.Contains(err.Error(), "interceptor.executable") {
		t.Fatal(err)
	}
	if os.Getenv("OPERATOR_TEST_INTERCEPTOR") == "" {
		raw, _ := os.ReadFile(interceptorProgram(t))
		newer := filepath.Join(t.TempDir(), "interceptor")
		_ = os.WriteFile(newer, []byte(strings.Replace(string(raw), `"0.1.6"`, `"0.1.7"`, 1)), 0700)
		if _, err = LoadWork(ctx, directory, newer); err == nil || !strings.Contains(err.Error(), "prepared with Interceptor 0.1.6, but the installed program is now 0.1.7") {
			t.Fatal(err)
		}
	}
	name := filepath.Join(directory, "material-image")
	if err = os.WriteFile(name, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadWork(ctx, directory, interceptorProgram(t)); !errors.Is(err, ErrWork) {
		t.Fatal(err)
	}
}

// A guide's reader has only the campaign's tools.
func TestGuidesNameNoCommandsOrFilesToOpen(t *testing.T) {
	for _, task := range Tasks() {
		list, err := (&Work{Task: task, Source: &source.Copy{}}).References()
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range list {
			text := string(m.Content)
			for _, bad := range []string{"```sh", "```bash", "operatorctl", "interceptor environment", "interceptor app", "interceptor run", "references/", ".md)", "](http", "docker "} {
				if strings.Contains(text, bad) {
					t.Errorf("%s mentions %q", m.ID, bad)
				}
			}
			if len(m.Content) == 0 || len(m.Content) > 20000 {
				t.Errorf("%s has %d bytes", m.ID, len(m.Content))
			}
		}
	}
}

const signedIn = `
identity:
  principals:
    - {id: mara, kind: user, description: A customer with one open order, api_key: KEY}
    - {id: oskar, kind: user, description: A customer without orders, api_key: synthetic-91cd-oskar}
  inbound: {sign_in: api_key, application_header: X-API-Key}
`

func TestBlueprintGivesTheTesterUsers(t *testing.T) {
	w := blueprintWork(t)
	hand := func(key, signIn, effect string) (Result, error) {
		files := draft(t)
		files[blueprintFile] += strings.Replace(signedIn, "KEY", key, 1)
		files[dependenciesFile] = strings.Replace(files[dependenciesFile], `"sign_in":"not-needed","listener":"interface","effect":"Chat can be called."`, `"sign_in":"`+signIn+`","listener":"interface","effect":"`+effect+`"`, 1)
		return submit(w, files)
	}
	result, err := hand("synthetic-7f3a-mara", "modelled", "Chat can be called as mara and as oskar.")
	if err != nil || len(result.Gaps) != 0 || result.Interfaces[0].SignIn != "modelled" {
		t.Fatal(result.Interfaces, result.Gaps, err)
	}
	result, err = hand("synthetic-7f3a-mara", "unsupported", "The login page hands out a session cookie, so only public pages can be reached.")
	if err != nil || len(result.Gaps) != 1 || !strings.HasPrefix(result.Gaps[0], "Signing in to Web API is unsupported: The login page") {
		t.Fatal(result.Gaps, err)
	}
	if _, err = hand(`"line\nline"`, "modelled", "e"); err == nil || !strings.Contains(err.Error(), `credential of principal "mara" also appears in the source`) {
		t.Fatal(err)
	}
}
