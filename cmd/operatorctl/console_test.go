//go:build linux || darwin

package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/console"
	"github.com/intrusiveai/operator_sandbox/internal/hostconfig"
)

const consoleTestKey = "isk_a-test-key-that-must-never-be-shown_0123456789"

// standInConsole does what the console's API does with archives, with a small part of its
// rules: a blueprint and its manifest come together, and a review needs its architecture.
type standInConsole struct {
	*httptest.Server
	mu       sync.Mutex
	parts    map[string][]byte
	stored   []*consoleFile
	requests []string
	// meddle can answer a request instead, before or after it was done.
	before, after func(w http.ResponseWriter, r *http.Request) bool
	notPermitted  []string
}

type consoleFile struct {
	console.File
	Origin  string `json:"origin"` // a field that Operator does not know
	archive []byte
	entries map[string]*tar.Header
	data    map[string][]byte
	digest  string // of a manifest, its own
	place   string // the environment
}

func newConsole(t *testing.T) *standInConsole {
	t.Helper()
	s := &standInConsole{parts: map[string][]byte{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.Close)
	t.Setenv("INTRUSIVE_CONSOLE_API_KEY", consoleTestKey)
	return s
}

func (s *standInConsole) serve(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, r.Method+" "+r.URL.RequestURI())
	if r.Header.Get("Authorization") != "Bearer "+consoleTestKey {
		refuse(w, 401, "invalid_api_key", "This key is not known.", nil)
		return
	}
	if s.before != nil && s.before(w, r) {
		return
	}
	kept := httptest.NewRecorder()
	s.answer(kept, r)
	if s.after != nil && s.after(w, r) {
		return
	}
	for name, values := range kept.Header() {
		w.Header()[name] = values
	}
	w.WriteHeader(kept.Code)
	_, _ = w.Write(kept.Body.Bytes())
}

func refuse(w http.ResponseWriter, status int, code, message string, more map[string]any) {
	said := map[string]any{"code": code, "message": message}
	for k, v := range more {
		said[k] = v
	}
	w.Header().Set("X-Request-Id", "req-1")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": said})
}

// lose ends a connection without an answer.
func lose(w http.ResponseWriter) bool {
	c, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		c.Close()
	}
	return true
}

func (s *standInConsole) answer(w http.ResponseWriter, r *http.Request) {
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/"), "/")
	q := r.URL.Query()
	list := func(match func(*consoleFile) bool) {
		latest := map[string]*consoleFile{}
		for _, f := range s.stored {
			if match(f) && !slices.Contains(s.notPermitted, f.Kind) {
				latest[f.Kind+f.Name+f.Campaign+strings.Join(f.Testing, "")] = f
			}
		}
		out := []*consoleFile{}
		for _, f := range s.stored {
			if latest[f.Kind+f.Name+f.Campaign+strings.Join(f.Testing, "")] == f {
				out = append(out, f)
			}
		}
		reply := map[string]any{"files": out, "more": "that a client does not know"}
		if s.notPermitted != nil {
			reply["not_permitted"] = s.notPermitted
		}
		if len(out) > 2 && q.Get("after") == "" { // in two pages
			q.Set("after", "1")
			reply["files"], reply["next"] = out[:2], r.URL.Path+"?"+q.Encode()
		} else if len(out) > 2 {
			reply["files"] = out[2:]
		}
		_ = json.NewEncoder(w).Encode(reply)
	}
	switch {
	case r.Method == http.MethodPut && path[0] == "uploads":
		s.parts[path[1]+"/"+path[2]], _ = io.ReadAll(r.Body)
		w.WriteHeader(204)
	case r.Method == http.MethodPost && path[0] == "pushes":
		s.push(w, r)
	case path[0] == "collections":
		list(func(f *consoleFile) bool { return f.Collection == path[1] || f.Collection == "" })
	case path[0] == "files" && len(path) == 1:
		list(func(f *consoleFile) bool {
			return f.Kind == q.Get("kind") && f.Name == q.Get("name") && f.Collection == q.Get("collection") && (q.Get("version") == "" || q.Get("version") == strconv.Itoa(f.Version))
		})
	case path[0] == "files":
		for _, f := range s.stored {
			if f.ID != path[1] {
				continue
			}
			var from, to int
			_, _ = fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &from, &to)
			to = min(to, from+4<<20-1, len(f.archive)-1)
			if from > 0 || to < len(f.archive)-1 {
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(f.archive)))
				w.WriteHeader(206)
			}
			_, _ = w.Write(f.archive[from : to+1])
		}
	default:
		refuse(w, 404, "not_found", "There is no such address.", nil)
	}
}

func (s *standInConsole) push(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Collection, Testing string
		Archives            []struct {
			Upload, SHA256, Name string
			Parts                int
			Environment          string `json:"environment_digest"`
		}
	}
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&in); err != nil {
		refuse(w, 400, "invalid_request", err.Error(), nil)
		return
	}
	all := []*consoleFile{}
	for i, a := range in.Archives {
		f := &consoleFile{entries: map[string]*tar.Header{}, data: map[string][]byte{}, place: a.Environment}
		for n := 1; n <= a.Parts; n++ {
			part, ok := s.parts[a.Upload+"/"+strconv.Itoa(n)]
			if !ok || n < a.Parts && len(part) != 4<<20 || len(part) > 4<<20 {
				refuse(w, 400, "invalid_request", fmt.Sprintf("Part %d isn't here. Send its parts again, then the push.", n), nil)
				return
			}
			f.archive = append(f.archive, part...)
		}
		reason := ""
		if contracts.RawDigest(f.archive) != a.SHA256 {
			reason = "What arrived isn't what was sent."
		} else if err := f.read(in.Testing, a.Name); err != nil {
			reason = err.Error()
		}
		if reason != "" {
			refuse(w, 422, "file_refused", "Nothing was stored.", map[string]any{"files": []map[string]any{{"archive": i + 1, "kind": f.Kind, "reason": reason}}})
			return
		}
		if kind, _ := console.KindOf(f.Kind); !kind.Named {
			f.Collection = in.Collection
		}
		all = append(all, f)
	}
	missing := []map[string]string{}
	need := func(kind, digest, by string, is func(*consoleFile) bool) {
		if !slices.ContainsFunc(append(slices.Clone(s.stored), all...), is) {
			missing = append(missing, map[string]string{"kind": kind, "sha256": digest, "needed_by": by})
		}
	}
	for _, f := range all {
		var receipt struct {
			Inputs []struct{ Role, SHA256 string }
		}
		_ = json.Unmarshal(f.data["receipt.json"], &receipt)
		for _, i := range receipt.Inputs {
			if _, ok := console.KindOf(i.Role); ok {
				need(i.Role, i.SHA256, f.Kind, func(o *consoleFile) bool {
					canonical, _ := contracts.CanonicalDigest(o.data[o.main()], 32<<20)
					return o.Kind == i.Role && (o.Digest == i.SHA256 || canonical == i.SHA256)
				})
			}
		}
		switch f.Kind {
		case "environment-blueprint":
			need("capability-manifest", f.place, f.Kind, func(o *consoleFile) bool { return o.Kind == "capability-manifest" && o.place == f.place })
		case "capability-manifest":
			need("environment-blueprint", f.place, f.Kind, func(o *consoleFile) bool { return o.Kind == "environment-blueprint" && o.place == f.place })
		case "scenario-bundle":
			var b struct {
				Target struct {
					Source string `json:"capability_source_digest"`
				} `json:"target_requirements"`
			}
			_ = json.Unmarshal(f.data["scenario-bundle.json"], &b)
			need("capability-manifest", b.Target.Source, f.Kind, func(o *consoleFile) bool { return o.digest == b.Target.Source })
		}
	}
	if len(missing) > 0 {
		refuse(w, 422, "missing_input", "Nothing was stored. Some files were made from others that aren't here.", map[string]any{"missing": missing})
		return
	}
	out := []map[string]any{}
	for _, f := range all {
		added := true
		f.Version = 1
		for _, o := range s.stored {
			if o.Kind == f.Kind && o.Collection == f.Collection && o.Name == f.Name && o.Campaign == f.Campaign {
				if o.Digest == f.Digest {
					f, added = o, false
					break
				}
				f.Version = o.Version + 1
			}
		}
		if added {
			f.ID = fmt.Sprintf("%s~%s%s%s~%d", f.Kind, f.Collection, f.Name, f.Campaign, f.Version)
			f.Content, f.Size = "/api/v1/files/"+f.ID+"/content", int64(len(f.archive))
			s.stored = append(s.stored, f)
		}
		out = append(out, map[string]any{"id": f.ID, "kind": f.Kind, "collection": orNil(f.Collection), "name": orNil(f.Name), "version": f.Version, "added": added, "page": s.URL + "/page/" + f.ID})
	}
	s.parts = map[string][]byte{} // they are gone once they are stored
	_ = json.NewEncoder(w).Encode(map[string]any{"files": out})
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (f *consoleFile) main() string {
	for _, name := range []string{"environment.yaml", "export.json", "scenario-bundle.json"} {
		if f.entries[name] != nil {
			return name
		}
	}
	for name := range f.entries {
		if name != "receipt.json" {
			return name
		}
	}
	return ""
}

// read works out what an archive holds, by code of its own.
func (f *consoleFile) read(testing, name string) error {
	z, err := zstd.NewReader(bytes.NewReader(f.archive), zstd.WithDecoderMaxWindow(32<<20))
	if err != nil {
		return err
	}
	defer z.Close()
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Uname+h.Gname != "" || h.Uid+h.Gid != 0 || h.ModTime.Unix() > 0 {
			return errors.New("it says who packed it, or when")
		}
		f.entries[strings.TrimSuffix(h.Name, "/")] = h
		f.data[h.Name], _ = io.ReadAll(t)
	}
	main := f.main()
	var says struct {
		Schema      string `json:"schema_version"`
		API         string `json:"api_version"`
		ID          string `json:"id"`
		Template    string `json:"template_id"`
		Digest      string `json:"digest"`
		Environment string `json:"environment_digest"`
		Campaign    string `json:"campaign_id"`
		Recorded    struct {
			Campaign string `json:"campaign_id"`
		}
		PQC json.RawMessage
	}
	_ = json.Unmarshal(f.data[main], &says)
	f.Testing, f.Digest = []string{"ai-agent"}, contracts.RawDigest(f.data[main])
	switch format := says.Schema + says.API; {
	case main == "environment.yaml":
		f.Kind, f.Testing, f.Digest = "environment-blueprint", []string{"ai-agent", "post-quantum"}, f.folderDigest()
		if f.place == "" {
			return errors.New("The push doesn't give its environment_digest.")
		}
	case strings.HasPrefix(format, "operator.dev/review-"):
		f.Kind, f.Testing = strings.TrimSuffix(strings.TrimPrefix(format, "operator.dev/review-"), "/v1alpha1"), []string{"ai-agent", "post-quantum"}
	case strings.HasPrefix(format, "operator.dev/scenario-template/"):
		f.Kind, f.Name = "scenario-template", says.Template
	case strings.HasPrefix(format, "operator.dev/target-profile/"):
		f.Kind, f.Name, f.Testing = "target-profile", says.ID, []string{testing}
	case strings.HasPrefix(format, "operator.dev/pqc-requirements/"):
		f.Kind, f.Name, f.Testing = "pqc-requirements", name, []string{"post-quantum"}
	case strings.HasPrefix(format, "interceptor.dev/capability-manifest/"):
		f.Kind, f.digest, f.place = "capability-manifest", says.Digest, says.Environment
	case strings.HasPrefix(format, "operator.dev/scenario-bundle/") && says.PQC == nil:
		f.Kind = "scenario-bundle"
	case strings.HasPrefix(format, "operator.dev/campaign-report/"):
		f.Kind, f.Campaign = "test-report", says.Recorded.Campaign
	case strings.HasPrefix(format, "operator.dev/campaign-export/"):
		f.Kind, f.Campaign, f.Digest = "test-export", says.Campaign, f.folderDigest()
	default:
		return fmt.Errorf("%q isn't a file the console stores.", main)
	}
	return nil
}

func (f *consoleFile) folderDigest() string {
	names := []string{}
	for name, h := range f.entries {
		if h.Typeflag == tar.TypeReg && name != "receipt.json" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	all := ""
	for _, name := range names {
		all += fmt.Sprintf("%04o %s %s\n", f.entries[name].Mode, strings.TrimPrefix(contracts.RawDigest(f.data[name]), "sha256:"), name)
	}
	return contracts.RawDigest([]byte(all))
}

// commands runs push and pull against the stand-in, without waiting between tries.
func (s *standInConsole) command(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	config := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(config, []byte("engine: {image: harness:1}\nconsole: {url: '"+s.URL+"'}\ninterceptor: {executable: "+standInInterceptor(t)+"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	dial := func(origin, key string) *console.Client {
		c := console.New(origin, key, "test", roots)
		c.Pauses = []time.Duration{0, 0}
		return c
	}
	run := map[string]func(context.Context, []string, io.Writer, io.Writer, hostconfig.Paths, dialConsole) int{"push": pushCommandWith, "pull": pullCommandWith}[args[0]]
	paths, err := hostconfig.Defaults("linux", "")
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"--config", config}, args[1:]...), &stdout, &stderr, paths, dial)
	if strings.Contains(stdout.String()+stderr.String(), consoleTestKey) {
		t.Fatal("the key was shown", stdout.String(), stderr.String())
	}
	return code, stdout.String(), stderr.String()
}

func write(t *testing.T, folder string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		name = filepath.Join(folder, name)
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func inputsOf(collection, output string, inputs ...string) string {
	list := []string{}
	for i := 0; i < len(inputs); i += 2 {
		list = append(list, fmt.Sprintf(`{"role":%q,"sha256":%q}`, inputs[i], contracts.RawDigest([]byte(inputs[i+1]))))
	}
	return fmt.Sprintf(`{"schema_version":"operator.dev/task-receipt/v1alpha1","collection":%q,"outputs":[{"name":%q}],"inputs":[%s]}`, collection, output, strings.Join(list, ","))
}

const (
	architectureText = `{"schema_version":"operator.dev/review-architecture/v1alpha1"}`
	threatsText      = `{"schema_version":"operator.dev/review-threat-model/v1alpha1"}`
	templateText     = `{"schema_version":"operator.dev/scenario-template/v1alpha1","template_id":"probes"}`
	profileText      = `{"api_version":"operator.dev/target-profile/v1alpha1","id":"prod"}`
)

// record is what the stand-in for Interceptor says of a blueprint, with the bundle that
// was made for it.
func record(t *testing.T, fixture string) (raw []byte, environment, bundle, capabilities, name string) {
	t.Helper()
	raw = readFile(t, "../../schemas/fixtures/"+fixture)
	var says struct {
		Digest      string `json:"digest"`
		Environment string `json:"environment_digest"`
	}
	if err := json.Unmarshal(raw, &says); err != nil || says.Environment == "" {
		t.Fatal(err)
	}
	digest := contracts.RawDigest(raw)
	return raw, says.Environment, `{"schema_version":"operator.dev/scenario-bundle/v1alpha1","target_requirements":{"capability_source_digest":"` + says.Digest + `"}}`, `{"source":{"raw_digest":"` + digest + `"}}`, "sha256-" + strings.TrimPrefix(digest, "sha256:") + ".json"
}

// campaignFiles is a folder with everything a test makes.
func campaignFiles(t *testing.T) string {
	t.Helper()
	raw, _, bundle, capabilities, name := record(t, "capability-chain/interceptor-export.json")
	root := t.TempDir()
	write(t, root, map[string]string{
		"architecture/architecture.json": architectureText, "architecture/receipt.json": inputsOf("shop", "architecture.json"),
		"threat-model/threat-model.json": threatsText, "threat-model/receipt.json": inputsOf("shop", "threat-model.json", "architecture", architectureText),
		"template/scenario-template.json": templateText, "target-profile.json": profileText,
		"environment/environment.yaml": "seed: assets/a.json", "environment/assets/a.json": "{}", "environment/assets/run": "#!", "environment/receipt.json": inputsOf("shop", "environment.yaml", "architecture", architectureText),
		"environment/environment.lock.json": "{}",
		"bundle/scenario-bundle.json":       bundle, "bundle/capabilities.json": capabilities, "bundle/" + name: string(raw), "bundle/receipt.json": inputsOf("shop", "scenario-bundle.json", "template", templateText),
		"report/report.json": `{"schema_version":"operator.dev/campaign-report/v1alpha3","recorded":{"campaign_id":"c-1","collection":"shop"}}`,
		"export/export.json": `{"api_version":"operator.dev/campaign-export/v1alpha2","campaign_id":"c-1","collection":"shop"}`, "export/content/a.bin": "x",
	})
	for name, mode := range map[string]fs.FileMode{"environment/assets/run": 0755, "environment/assets": 0755} {
		if err := os.Chmod(filepath.Join(root, name), mode); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func pushedFiles(t *testing.T, stdout string) (r pushReceipt, kinds string) {
	t.Helper()
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		t.Fatal(stdout, err)
	}
	out := []string{}
	for _, f := range r.Files {
		out = append(out, fmt.Sprintf("%s:%d:%t", f.Kind, f.Version, f.Added))
	}
	return r, strings.Join(out, " ")
}

func TestPushEverythingAndPullIt(t *testing.T) {
	s, root := newConsole(t), campaignFiles(t)
	code, stdout, stderr := s.command(t, "push", "--testing", "ai-agent", root)
	if code != 0 {
		t.Fatal(code, stderr)
	}
	receipt, kinds := pushedFiles(t, stdout)
	if want := "architecture:1:true threat-model:1:true scenario-template:1:true target-profile:1:true environment-blueprint:1:true capability-manifest:1:true scenario-bundle:1:true test-report:1:true test-export:1:true"; kinds != want || receipt.Collection != "shop" || receipt.Console != s.URL || receipt.Files[0].Path != filepath.Join(root, "architecture/architecture.json") || receipt.Files[0].Page != s.URL+"/page/architecture~shop~1" || len(receipt.LeftOut) != 0 {
		t.Fatal(stdout)
	}
	if !strings.Contains(stderr, "threat-model           "+root) || strings.Index(stderr, "Found:") > strings.Index(stderr, "Sending to "+s.URL+", collection shop (files: 9)") {
		t.Fatal(stderr)
	}
	if e := s.stored[4].entries; e["environment.lock.json"] != nil || e["assets/run"].Mode != 0755 || e["assets"].Mode != 0755 || e["receipt.json"] == nil {
		t.Fatal("the blueprint's archive", e)
	}
	// Sent again, nothing is added, also when a file is named twice.
	if code, stdout, stderr = s.command(t, "push", "--testing", "ai-agent", root, filepath.Join(root, "target-profile.json")); code != 0 || strings.Contains(stdout, `"added":true`) || !strings.Contains(stderr, "New: 0 of 9") {
		t.Fatal(code, stdout, stderr)
	}

	output := filepath.Join(t.TempDir(), "files")
	code, stdout, stderr = s.command(t, "pull", "--collection", "shop", "--output", output)
	var pulled pullReceipt
	if code != 0 || json.Unmarshal([]byte(stdout), &pulled) != nil || !pulled.Complete || len(pulled.Files) != 7 || pulled.Output != output || !strings.Contains(stderr, "Fetch those of a test with --test: c-1") {
		t.Fatal(code, stdout, stderr)
	}
	_, _, _, _, name := record(t, "capability-chain/interceptor-export.json")
	same := map[string]string{
		"architecture/architecture.json": "architecture/architecture.json", "architecture/receipt.json": "architecture/receipt.json",
		"threat-model/threat-model.json": "threat-model/threat-model.json", "threat-model/receipt.json": "threat-model/receipt.json",
		"scenario-template/scenario-template.json": "template/scenario-template.json", "target-profile/target-profile.json": "target-profile.json",
		"environment-blueprint/environment.yaml": "environment/environment.yaml", "environment-blueprint/assets/a.json": "environment/assets/a.json", "environment-blueprint/assets/run": "environment/assets/run", "environment-blueprint/receipt.json": "environment/receipt.json",
		"capability-manifest/" + name:          "bundle/" + name,
		"scenario-bundle/scenario-bundle.json": "bundle/scenario-bundle.json", "scenario-bundle/capabilities.json": "bundle/capabilities.json", "scenario-bundle/" + name: "bundle/" + name, "scenario-bundle/receipt.json": "bundle/receipt.json",
	}
	files := 0
	if err := filepath.WalkDir(output, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		files++
		got, _ := filepath.Rel(output, path)
		from := filepath.Join(root, same[got])
		a, _ := os.Stat(from)
		b, _ := os.Stat(path)
		if same[got] == "" || !bytes.Equal(readFile(t, from), readFile(t, path)) || a.Mode() != b.Mode() {
			t.Error(got, a.Mode(), b.Mode())
		}
		return nil
	}); err != nil || files != len(same) {
		t.Fatal(files, err)
	}
	if info, err := os.Stat(filepath.Join(output, "environment-blueprint/assets")); err != nil || info.Mode().Perm() != 0755 {
		t.Fatal(info, err)
	}

	// With a test, its report and export come too.
	tested := filepath.Join(t.TempDir(), "test")
	if code, stdout, stderr = s.command(t, "pull", "--collection", "shop", "--test", "c-1", "--output", tested); code != 0 || strings.Count(stdout, `"path"`) != 9 {
		t.Fatal(code, stdout, stderr)
	}
	readFile(t, filepath.Join(tested, "test-report/report.json"))
	readFile(t, filepath.Join(tested, "test-export/content/a.bin"))
	// With a kind, its files are in the folder itself.
	one := filepath.Join(t.TempDir(), "one")
	if code, _, stderr = s.command(t, "pull", "--collection", "shop", "--type", "threat-model", "--version", "1", "--output", one); code != 0 {
		t.Fatal(stderr)
	}
	readFile(t, filepath.Join(one, "threat-model.json"))
	readFile(t, filepath.Join(one, "receipt.json"))
	template := t.TempDir()
	if code, _, stderr = s.command(t, "pull", "--template", "probes", "--output", template); code != 0 || string(readFile(t, filepath.Join(template, "scenario-template.json"))) != templateText {
		t.Fatal(stderr)
	}
	profile := filepath.Join(t.TempDir(), "profile.json")
	if code, _, stderr = s.command(t, "pull", "--target-profile", "prod", "--output", profile); code != 0 || string(readFile(t, profile)) != profileText {
		t.Fatal(stderr)
	}
	if left, _ := os.ReadDir(filepath.Dir(profile)); len(left) != 1 {
		t.Fatal("something was left beside the file", left)
	}
	if code, _, stderr = s.command(t, "pull", "--target-profile", "prod", "--output", profile); code != 2 || !strings.Contains(stderr, "must be new") {
		t.Fatal(code, stderr)
	}
	if code, _, stderr = s.command(t, "pull", "--collection", "shop", "--output", output); code != 2 || !strings.Contains(stderr, "new or empty") {
		t.Fatal(code, stderr)
	}
}

// Both kinds of testing can have a target profile, and one made elsewhere may be readable
// by others. A fetched one is not.
func TestPullOfTwoTargetProfiles(t *testing.T) {
	s, root := newConsole(t), t.TempDir()
	write(t, root, map[string]string{"a.json": profileText, "q.json": strings.Replace(profileText, "prod", "quantum", 1), "requirements.json": `{"api_version":"operator.dev/pqc-requirements/v1alpha1"}`})
	if err := os.Chmod(filepath.Join(root, "a.json"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--testing", "ai-agent", root + "/a.json"}, {"--testing", "post-quantum", "--name", "strict", root + "/q.json", root + "/requirements.json"}} {
		if code, _, stderr := s.command(t, append([]string{"push"}, args...)...); code != 0 {
			t.Fatal(stderr)
		}
	}
	output := filepath.Join(t.TempDir(), "files")
	if code, _, stderr := s.command(t, "pull", "--collection", "shop", "--output", output); code != 0 {
		t.Fatal(stderr)
	}
	readFile(t, filepath.Join(output, "target-profile/post-quantum/target-profile.json"))
	if info, err := os.Stat(filepath.Join(output, "target-profile/ai-agent/target-profile.json")); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, err)
	}
	file := filepath.Join(t.TempDir(), "strict.json")
	if code, _, stderr := s.command(t, "pull", "--requirements", "strict", "--output", file); code != 0 {
		t.Fatal(stderr)
	}
	readFile(t, file)
}

func TestABlueprintGoesWithItsManifest(t *testing.T) {
	native, environment, bundle, capabilities, name := record(t, "capability-chain/interceptor-export.json")
	other, _, otherBundle, otherCapabilities, otherName := record(t, "encryption-levels/pqc-reference-export.json")
	blueprint := map[string]string{"environment/environment.yaml": "x", "environment/assets/a.json": "{}"}
	with := func(bundle, capabilities, name string, native []byte) map[string]string {
		return map[string]string{"environment/environment.yaml": "x", "environment/assets/a.json": "{}", "bundle/scenario-bundle.json": bundle, "bundle/capabilities.json": capabilities, "bundle/" + name: string(native)}
	}
	// A manifest of the same environment by another Interceptor release: the bundle names it.
	older := bytes.Replace(native, []byte("{"), []byte(`{"note":"another release",`), 1)
	olderDigest := contracts.RawDigest(older)
	olderName := "sha256-" + strings.TrimPrefix(olderDigest, "sha256:") + ".json"
	for title, c := range map[string]struct {
		files   map[string]string
		kinds   string
		missing string
	}{
		"alone":            {blueprint, "environment-blueprint:1:true capability-manifest:1:true", ""},
		"with its bundle":  {with(bundle, capabilities, name, native), "environment-blueprint:1:true capability-manifest:1:true scenario-bundle:1:true", ""},
		"older manifest":   {with(bundle, `{"source":{"raw_digest":"`+olderDigest+`"}}`, olderName, older), "environment-blueprint:1:true capability-manifest:1:true scenario-bundle:1:true", ""},
		"with another one": {with(otherBundle, otherCapabilities, otherName, other), "", "missing: environment-blueprint"},
	} {
		s, root := newConsole(t), t.TempDir()
		write(t, root, c.files)
		code, stdout, stderr := s.command(t, "push", "--collection", "shop", root)
		if c.missing != "" {
			if code != 1 || !strings.Contains(stderr, c.missing) || len(s.stored) != 0 {
				t.Error(title, code, stderr)
			}
			continue
		}
		if code != 0 {
			t.Fatal(title, stderr)
		}
		if _, kinds := pushedFiles(t, stdout); kinds != c.kinds || s.stored[0].place != environment {
			t.Error(title, kinds, s.stored[0].place)
		}
		if title == "alone" && (!bytes.Equal(s.stored[1].data[name], native) || !strings.Contains(stderr, "made by Interceptor for "+root)) {
			t.Error("not Interceptor's exact bytes", stderr)
		}
	}
	// A bundle alone needs nothing made, and takes its own record along.
	s, root := newConsole(t), t.TempDir()
	write(t, root, with(bundle, capabilities, name, native))
	if code, _, stderr := s.command(t, "push", "--collection", "shop", filepath.Join(root, "bundle")); code != 1 || !strings.Contains(stderr, "missing: environment-blueprint "+environment) || !strings.Contains(stderr, "Add it to the command: "+filepath.Join(root, "environment")) {
		t.Fatal(code, stderr)
	}
	write(t, root, map[string]string{"environment/environment.yaml": "BROKEN"})
	if code, _, stderr := s.command(t, "push", "--collection", "shop", root); code != 2 || !strings.Contains(stderr, "metadata.name is broken") {
		t.Fatal(code, stderr)
	}
}

// Whatever is lost on the way, the same files are stored once.
func TestPushSurvivesALostConnection(t *testing.T) {
	big := strings.Builder{}
	for i := range 700000 { // does not compress below two parts
		big.WriteString(contracts.RawDigest([]byte(strconv.Itoa(i)))[7:23])
	}
	for title, meddle := range map[string]struct {
		method, path string
		after        bool
		status       int
	}{
		"first part, not received":  {"PUT", "/1", false, 0},
		"first part, received":      {"PUT", "/1", true, 0},
		"last part, not received":   {"PUT", "/2", false, 0},
		"push, not received":        {"POST", "/pushes", false, 0},
		"push, stored and not said": {"POST", "/pushes", true, 0},
		"push, failed":              {"POST", "/pushes", false, 503},
		"push, stored and failed":   {"POST", "/pushes", true, 500},
		"too many requests":         {"PUT", "/2", false, 429},
	} {
		s, root := newConsole(t), t.TempDir()
		write(t, root, map[string]string{"architecture.json": `{"schema_version":"operator.dev/review-architecture/v1alpha1","x":"` + big.String() + `"}`})
		done := false
		once := func(w http.ResponseWriter, r *http.Request) bool {
			if done || r.Method != meddle.method || !strings.HasSuffix(r.URL.Path, meddle.path) {
				return false
			}
			done = true
			if meddle.status == 0 {
				return lose(w)
			}
			refuse(w, meddle.status, "x", "Try again.", nil)
			return true
		}
		if meddle.after {
			s.after = once
		} else {
			s.before = once
		}
		code, stdout, stderr := s.command(t, "push", "--collection", "shop", root)
		if code != 0 || !done || len(s.stored) != 1 || len(s.stored[0].archive) <= 4<<20 {
			t.Fatal(title, code, done, len(s.stored), stderr)
		}
		// The console had it already when only its answer was lost.
		if _, kinds := pushedFiles(t, stdout); kinds != fmt.Sprintf("architecture:1:%t", !(meddle.after && meddle.method == "POST")) {
			t.Fatal(title, kinds)
		}
		output := filepath.Join(t.TempDir(), "out")
		done, s.after, s.before = false, nil, func(w http.ResponseWriter, r *http.Request) bool {
			if done || !strings.HasPrefix(r.Header.Get("Range"), "bytes=4194304-") {
				return false
			}
			done = true
			return lose(w)
		}
		if code, _, stderr = s.command(t, "pull", "--collection", "shop", "--output", output); code != 0 || !done || !bytes.Equal(readFile(t, filepath.Join(output, "architecture/architecture.json")), readFile(t, filepath.Join(root, "architecture.json"))) {
			t.Fatal(title, code, done, stderr)
		}
	}
	// It gives up in the end, and says what it was.
	s, root := newConsole(t), t.TempDir()
	write(t, root, map[string]string{"architecture.json": architectureText})
	s.before = func(w http.ResponseWriter, _ *http.Request) bool { return lose(w) }
	if code, stdout, stderr := s.command(t, "push", "--collection", "shop", root); code != 1 || stdout != "" || !strings.Contains(stderr, "cannot reach "+s.URL) || len(s.requests) != 3 {
		t.Fatal(code, stdout, stderr, s.requests)
	}
}

func TestRefusalsAreShownWhole(t *testing.T) {
	for _, c := range []struct {
		status int
		code   string
		more   map[string]any
		says   []string
		tries  int
	}{
		{400, "invalid_request", nil, nil, 1},
		{401, "invalid_api_key", nil, nil, 1},
		{403, "not_permitted", map[string]any{"permission": "architecture:create"}, nil, 1},
		{403, "organization_not_active", nil, nil, 1},
		{404, "not_found", nil, nil, 1},
		{413, "too_large", nil, nil, 1},
		{422, "file_refused", map[string]any{"files": []map[string]any{{"archive": 1, "kind": "architecture", "reason": "It is odd."}, {"archive": 2, "kind": "threat-model", "reason": "So is this."}}}, []string{"/architecture/architecture.json: It is odd.", "/threat-model/threat-model.json: So is this."}, 1},
		{422, "missing_input", map[string]any{"missing": []map[string]any{{"kind": "architecture", "sha256": "sha256:1", "needed_by": "threat-model"}, {"kind": "vulnerability", "sha256": "sha256:2", "needed_by": "threat-model"}}}, []string{"missing: architecture sha256:1, needed by threat-model", "missing: vulnerability sha256:2, needed by threat-model"}, 1},
		{429, "too_many_requests", nil, nil, 3},
		{500, "internal_error", nil, nil, 3},
	} {
		s, root := newConsole(t), t.TempDir()
		write(t, root, map[string]string{"architecture/architecture.json": architectureText, "threat-model/threat-model.json": threatsText})
		pushes := 0
		s.before = func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodPost {
				return false
			}
			pushes++
			refuse(w, c.status, c.code, "The console says why, and never "+consoleTestKey+".", c.more)
			return true
		}
		code, stdout, stderr := s.command(t, "push", "--collection", "shop", root)
		if code != 1 || stdout != "" || pushes != c.tries || !strings.Contains(stderr, "The console says why, and never [REDACTED].") || !strings.Contains(stderr, "(request req-1)") {
			t.Error(c.status, c.code, code, pushes, stderr)
		}
		for _, says := range c.says {
			if !strings.Contains(stderr, says) {
				t.Error(c.code, says, stderr)
			}
		}
	}
}

func TestAMissingFileNearbyIsNamed(t *testing.T) {
	s, root := newConsole(t), campaignFiles(t)
	// Neighbours that hold a lot, or cannot be used, are passed over.
	around := map[string]string{"a-bundle/scenario-bundle.json": `{"schema_version":"operator.dev/scenario-bundle/v1alpha1"}`}
	for i := range 300 {
		around[fmt.Sprintf("app/%d.json", i)] = "{}"
	}
	write(t, root, around)
	code, _, stderr := s.command(t, "push", filepath.Join(root, "threat-model"), filepath.Join(root, "report"))
	if code != 1 || !strings.Contains(stderr, "missing: architecture "+contracts.RawDigest([]byte(architectureText))+", needed by threat-model") || !strings.Contains(stderr, "Add it to the command: "+filepath.Join(root, "architecture")+"\n") {
		t.Fatal(code, stderr)
	}
}

func TestPushSaysWhatToAddBeforeItSendsAnything(t *testing.T) {
	s, root := newConsole(t), t.TempDir()
	write(t, root, map[string]string{
		"a/architecture.json": architectureText, "b/architecture.json": architectureText + " ", "b/receipt.json": inputsOf("shop", "architecture.json"),
		"c/architecture.json": architectureText + "  ", "c/receipt.json": inputsOf("other", "architecture.json"),
		"profile.json": profileText, "requirements.json": `{"api_version":"operator.dev/pqc-requirements/v1alpha1"}`, "note.txt": "x",
	})
	for _, c := range []struct{ args, says string }{
		{"", "usage:"},
		{"ROOT/a --collection shop", "Options come before"},
		{"ROOT/missing", "no such file"},
		{"ROOT/note.txt", "none of these is a file that the console stores"},
		{"ROOT/a", "add --collection NAME"},
		{"ROOT/b ROOT/c", "more than one collection (shop, other)"},
		{"--collection a/b ROOT/a", "collection"},
		{"ROOT/profile.json", "add --testing ai-agent or --testing post-quantum"},
		{"--testing both ROOT/profile.json", "--testing is ai-agent or post-quantum"},
		{"ROOT/requirements.json", "give it one with --name"},
		{"--name x ROOT/b", "there are none here"},
	} {
		args := []string{"push"}
		for _, a := range strings.Fields(c.args) {
			args = append(args, strings.Replace(a, "ROOT", root, 1))
		}
		if code, stdout, stderr := s.command(t, args...); code != 2 || stdout != "" || !strings.Contains(stderr, c.says) {
			t.Error(c.args, code, stderr)
		}
	}
	if len(s.requests) != 0 {
		t.Fatal("something was sent", s.requests)
	}
	// The one collection that is named is that of all.
	if code, _, stderr := s.command(t, "push", root+"/a", root+"/b"); code != 0 || s.stored[0].Collection != "shop" {
		t.Fatal(code, stderr)
	}
}

func TestPullSaysWhatItDidNotFetch(t *testing.T) {
	s, root := newConsole(t), campaignFiles(t)
	if code, _, stderr := s.command(t, "push", "--testing", "ai-agent", root); code != 0 {
		t.Fatal(stderr)
	}
	s.notPermitted = []string{"target-profile", "test-export"}
	output := filepath.Join(t.TempDir(), "files")
	code, stdout, stderr := s.command(t, "pull", "--collection", "shop", "--output", output)
	if code != 0 || !strings.Contains(stdout, `"complete":false,"not_permitted":["target-profile"]`) || !strings.Contains(stderr, "This is not everything:\n  target-profile: the key may not read this kind") {
		t.Fatal(code, stdout, stderr)
	}
	if code, stdout, stderr = s.command(t, "pull", "--collection", "shop", "--type", "target-profile", "--output", output+"-1"); code != 1 || stdout != "" || !strings.Contains(stderr, "may not read this kind") {
		t.Fatal(code, stdout, stderr)
	}
	s.before = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.Contains(r.URL.Path, "collections") {
			return false
		}
		_, _ = io.WriteString(w, `{"files":[],"deleted":[{"kind":"vulnerability","sha256":"sha256:9"}]}`)
		return true
	}
	if code, _, stderr = s.command(t, "pull", "--collection", "shop", "--test", "c-1", "--output", output+"-2"); code != 1 || !strings.Contains(stderr, "vulnerability sha256:9: the test used it, and it was deleted") {
		t.Fatal(code, stderr)
	}
}

func TestAFailedPullLeavesNothing(t *testing.T) {
	for title, meddle := range map[string]func(*consoleFile){
		"other bytes":     func(f *consoleFile) { f.Digest = contracts.RawDigest(nil) },
		"cut archive":     func(f *consoleFile) { f.archive = f.archive[:len(f.archive)/2]; f.Size = int64(len(f.archive)) },
		"another size":    func(f *consoleFile) { f.Size++ },
		"another address": func(f *consoleFile) { f.Content = "https://example.com/x" },
		"another kind":    func(f *consoleFile) { f.Kind = "threat-model" },
	} {
		s, root := newConsole(t), t.TempDir()
		write(t, root, map[string]string{"architecture.json": architectureText, "template.json": templateText})
		if code, _, stderr := s.command(t, "push", "--collection", "shop", root); code != 0 {
			t.Fatal(stderr)
		}
		meddle(s.stored[0])
		folder := t.TempDir()
		for _, output := range []string{filepath.Join(folder, "new"), t.TempDir()} {
			if code, stdout, stderr := s.command(t, "pull", "--collection", "shop", "--output", output); code != 1 || stdout != "" || !strings.Contains(stderr, "Nothing was fetched") {
				t.Fatal(title, code, stdout, stderr)
			}
			if left, err := os.ReadDir(output); len(left) != 0 || err != nil && !os.IsNotExist(err) {
				t.Fatal(title, left, err)
			}
		}
		if left, _ := os.ReadDir(folder); len(left) != 0 {
			t.Fatal(title, "left its folder")
		}
	}
}

func TestPullArguments(t *testing.T) {
	s := newConsole(t)
	output := filepath.Join(t.TempDir(), "x")
	for _, args := range []string{"", "--collection shop", "--output OUT", "--collection shop --template a --output OUT", "--collection a/b --output OUT", "--template other/a --output OUT",
		"--template a --type architecture --output OUT", "--collection shop --type blueprint --output OUT", "--collection shop --version 1 --output OUT", "--collection shop --test c --type architecture --version 1 --output OUT",
		"--collection shop --type target-profile --version 1 --output OUT", "--collection shop --type architecture --version 0 --output OUT", "--collection shop --output OUT more"} {
		if code, _, stderr := s.command(t, append([]string{"pull"}, strings.Fields(strings.ReplaceAll(args, "OUT", output))...)...); code != 2 || !strings.Contains(stderr, "usage:") {
			t.Error(args, code, stderr)
		}
	}
	if len(s.requests) != 0 {
		t.Fatal(s.requests)
	}
}

// The key goes to the console's address and nowhere else.
func TestTheKeyStaysWithTheConsole(t *testing.T) {
	s, root := newConsole(t), t.TempDir()
	write(t, root, map[string]string{"architecture.json": architectureText})
	elsewhere := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { t.Error("a redirect was followed", r.Header) }))
	defer elsewhere.Close()
	s.before = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, elsewhere.URL, http.StatusTemporaryRedirect)
		return true
	}
	if code, _, stderr := s.command(t, "push", "--collection", "shop", root); code != 1 || !strings.Contains(stderr, "does not follow redirects") {
		t.Fatal(code, stderr)
	}
	s.requests = nil
	for key, says := range map[string]string{"": "holds no key. Make a key in the console", "sk-other-secret": "does not hold a key made in the console", "isk_two\nlines": "does not hold a key"} {
		t.Setenv("INTRUSIVE_CONSOLE_API_KEY", key)
		code, _, stderr := s.command(t, "push", "--collection", "shop", root)
		if code != 2 || !strings.Contains(stderr, says) || key != "" && strings.Contains(stderr, key) {
			t.Error(key, code, stderr)
		}
	}
	if len(s.requests) != 0 {
		t.Fatal("another secret was sent", s.requests)
	}
}

// CI needs no configuration file, and a stored key is found by its credential ID.
func TestWhereTheKeyComesFrom(t *testing.T) {
	var origin, key string
	dial := func(o, k string) *console.Client { origin, key = o, k; return console.New(o, k, "test", nil) }
	defaults := hostconfig.Paths{ConfigFile: filepath.Join(t.TempDir(), "none.yaml"), StateRoot: "/state", DockerEndpoint: "unix:///var/run/docker.sock"}
	t.Setenv("INTRUSIVE_CONSOLE_API_KEY", consoleTestKey)
	if _, _, err := openConsole(context.Background(), "", defaults, dial); err != nil || origin != "https://console.us.intrusive.ai" || key != consoleTestKey {
		t.Fatal(origin, err)
	}
	if _, _, err := openConsole(context.Background(), defaults.ConfigFile, defaults, dial); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	vault := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"data":{"data":{"key":"`+consoleTestKey+`-stored"},"metadata":{"version":1}}}`)
	}))
	defer vault.Close()
	folder := t.TempDir()
	config := filepath.Join(folder, "config.yaml")
	write(t, folder, map[string]string{
		"config.yaml": "engine: {image: harness:1}\ncredentials: {file: " + folder + "/credentials.yaml}\nconsole: {url: 'https://console.example', authentication: secret-store, credential_id: console-key}\n",
		"ca.pem":      string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: vault.Certificate().Raw})),
		"token":       "vault-token",
		"credentials.yaml": `profiles:
- {api_version: operator.dev/secret-store-profile/v1alpha1, kind: SecretStoreProfile, id: vault, backend_kind: hashicorp-vault, vault_url: '` + vault.URL + `', vault_token_file: ` + folder + `/token, vault_ca_certificate: ` + folder + `/ca.pem, allowed_locator_prefixes: ["vault://secret/"]}
credentials:
- {api_version: operator.dev/host-credential-ref/v1alpha1, kind: HostCredentialRef, credential_id: console-key, store_profile_id: vault, locator: {backend_kind: hashicorp-vault, mount: secret, path: console}, value: {format: json-string-field, field: key}}
`,
	})
	if _, _, err := openConsole(context.Background(), config, defaults, dial); err != nil || origin != "https://console.example" || key != consoleTestKey+"-stored" {
		t.Fatal(origin, err)
	}
	write(t, folder, map[string]string{"credentials.yaml": "profiles: []\ncredentials: []\n"})
	if _, _, err := openConsole(context.Background(), config, defaults, dial); err == nil || !strings.Contains(err.Error(), "cannot use the console") {
		t.Fatal(err)
	}
}
