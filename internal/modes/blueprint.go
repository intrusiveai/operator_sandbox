//go:build linux || darwin

package modes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/interceptorcli"
	"github.com/intrusiveai/operator_sandbox/internal/pqc"
	"github.com/intrusiveai/operator_sandbox/internal/source"
)

const (
	blueprintFile      = "environment.yaml"
	dependenciesFile   = "dependencies.json"
	dependenciesSchema = "urn:operator:schema:blueprint-dependencies:v1alpha1"
	assetCount         = 64
	// Invented values shorter than this appear in any source by chance.
	distinctive = 8
)

const assetFolder = "assets/"

var assetName = regexp.MustCompile(`^` + assetFolder + `[a-z0-9][a-z0-9._-]{0,63}$`)

// Validator checks blueprints with the installed Interceptor.
type Validator struct {
	Program *interceptorcli.Program
	Version interceptorcli.Version
}

// NewValidator finds the program and has it check Operator's own example, so that
// one that cannot accept what the guides teach is reported before a model is used.
func NewValidator(ctx context.Context, executable string) (*Validator, error) {
	program, err := interceptorcli.New(executable)
	if err != nil {
		return nil, err
	}
	version, err := program.Version(ctx)
	if err != nil {
		return nil, err
	}
	v := &Validator{program, version}
	example := []File{}
	err = fs.WalkDir(material, "guides/blueprint", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := material.ReadFile(name)
		example = append(example, File{Name: strings.TrimPrefix(name, "guides/blueprint/"), Content: raw})
		return err
	})
	if err != nil {
		return nil, err
	}
	report, err := v.check(ctx, example)
	if err == nil && report.Problems != "" {
		err = diagnostictext.New(fmt.Sprintf("Interceptor %s does not accept this Operator's example blueprint. Install a newer Interceptor release. It says: %s", version.Product, report.Problems))
	}
	return v, err
}

// check has Interceptor read the files from a private directory that is removed again.
func (v *Validator) check(ctx context.Context, files []File) (report interceptorcli.Report, err error) {
	directory, err := os.MkdirTemp("", "operator-blueprint-")
	if err != nil {
		return report, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(directory)) }()
	if err = os.Mkdir(filepath.Join(directory, "assets"), 0700); err != nil {
		return report, err
	}
	for _, f := range files {
		if err = os.WriteFile(filepath.Join(directory, f.Name), f.Content, 0600); err != nil {
			return report, err
		}
	}
	return v.Program.Validate(ctx, directory)
}

// Image is what a local image says about how it is run.
type Image struct {
	Platform, Folder, User                     string
	Entrypoint, Command, HealthCheck, Settings []string
	Ports, Volumes                             []string
}

// ImageMaterial describes the application's image. Secret values are masked; where
// they were is returned for the receipt.
func ImageMaterial(reference string, image Image) (Material, []source.Masked, error) {
	mask := source.NewMask()
	list := func(place string, values []string) []string {
		out := []string{}
		for _, v := range values {
			out = append(out, mask.Setting("image "+place, v))
		}
		return out
	}
	settings := []string{}
	for _, v := range image.Settings {
		name, _, _ := strings.Cut(v, "=")
		settings = append(settings, mask.Setting("image setting "+name, v))
	}
	m, err := jsonMaterial("image", "The application's container image: platform, start command, folder, user, ports, volumes and settings", map[string]any{
		"reference": reference, "platform": image.Platform, "entrypoint": list("entrypoint", image.Entrypoint), "command": list("command", image.Command),
		"health_check": list("health check", image.HealthCheck), "folder": image.Folder, "user": image.User, "ports": list("port", image.Ports), "volumes": list("volume", image.Volumes), "settings": settings,
	})
	return m, mask.Masked(), err
}

type encryption struct {
	Default string   `yaml:"default"`
	Levels  []string `yaml:"levels"`
}

// drafted holds what Operator itself checks. Interceptor checks everything else.
type drafted struct {
	APIVersion string `yaml:"api_version"`
	Metadata   struct {
		ReviewedBy any `yaml:"reviewed_by"`
		ReviewedAt any `yaml:"reviewed_at"`
	}
	Application struct {
		Image  string
		Launch struct {
			Environment map[string]string
		}
		Interface struct {
			HTTP *struct {
				Listen     string
				Encryption *encryption
			}
			Operations []struct {
				ID       string
				Delivery any
				Asset    string `yaml:"delivery_asset"`
			}
		}
		Listeners []struct {
			ID         string
			Encryption *encryption
		}
	}
	Network struct {
		TLS struct {
			Enabled bool
			Levels  []struct {
				ID, Behavior string
				Min          string   `yaml:"min_version"`
				Max          string   `yaml:"max_version"`
				Exchanges    []string `yaml:"key_exchanges"`
			} `yaml:"encryption_levels"`
		}
		Seams []struct{ ID string } `yaml:"https_seams"`
	}
	Services []struct {
		ID, Kind   string
		Hostnames  []string
		Options    map[string]any
		Encryption *encryption
	}
	Identity struct {
		Issuers []struct {
			ID         string
			URL        string `yaml:"issuer_url"`
			Encryption *encryption
		}
		Principals []struct {
			ID, Kind, Password string
			Key                string `yaml:"api_key"`
			Secret             string `yaml:"client_secret"`
		}
		Inbound any
	}
	Credentials []struct{ ID, Value string }
	Canaries    []struct{ ID, Value string }
}

// blueprint checks a draft with Interceptor and with Operator's own rules, and
// reports everything wrong at once.
func (w *Work) blueprint(ctx context.Context, outputs []Output) (Result, error) {
	files, dependencies := []File{}, []byte(nil)
	names := map[string]bool{}
	for i, o := range outputs {
		at := fmt.Sprintf("/outputs/%d/name", i)
		if names[o.Name] {
			return Result{}, refused(at, fmt.Sprintf("%s is handed over twice. Each file of a blueprint is handed over once, complete.", o.Name))
		}
		names[o.Name] = true
		switch {
		case o.Name == dependenciesFile:
			dependencies = o.Content
			continue
		case o.Name != blueprintFile && !assetName.MatchString(o.Name):
			return Result{}, refused(at, "This task's files are environment.yaml, dependencies.json, and assets named assets/ followed by up to 64 lower-case letters, digits, dots, hyphens and underscores, starting with a letter or digit. Assets have no folders.")
		case !utf8.Valid(o.Content):
			return Result{}, refused(at, o.Name+" is not UTF-8 text.")
		}
		f := File{Name: o.Name, Type: outputType(o.Name), Content: o.Content}
		if f.Type == "application/json" { // The Harness hands JSON over on one line.
			var readable bytes.Buffer
			if json.Indent(&readable, o.Content, "", "  ") == nil {
				f.Content = append(bytes.TrimSpace(readable.Bytes()), '\n')
			}
		}
		files = append(files, f)
	}
	if !names[blueprintFile] || !names[dependenciesFile] {
		return Result{}, refused("/outputs", "Hand over environment.yaml, dependencies.json and every asset together in one call, also those that did not change.")
	}
	if len(files) > assetCount+1 {
		return Result{}, refused("/outputs", fmt.Sprintf("A blueprint has at most %d assets.", assetCount))
	}
	slices.SortFunc(files, func(a, b File) int {
		if (a.Name == blueprintFile) != (b.Name == blueprintFile) {
			return map[bool]int{true: -1, false: 1}[a.Name == blueprintFile]
		}
		return strings.Compare(a.Name, b.Name)
	})
	report, err := w.Validator.check(ctx, files)
	if err != nil {
		return Result{}, err
	}
	problems := []string{}
	for line := range strings.Lines(report.Problems) {
		if line = strings.TrimSpace(line); line != "" {
			problems = append(problems, "Interceptor: "+line)
		}
	}
	var draft drafted
	if err = yaml.Unmarshal(files[0].Content, &draft); err != nil && report.Problems == "" {
		return Result{}, fmt.Errorf("Interceptor accepted a blueprint that Operator cannot read: %w", err)
	} else if err == nil {
		problems = append(problems, w.blueprintProblems(draft, files)...)
	}
	if report.Problems == "" {
		for _, f := range files[1:] {
			if !slices.Contains(report.Assets, f.Name) {
				problems = append(problems, fmt.Sprintf("Nothing in environment.yaml uses %s. Refer to it or leave it out.", f.Name))
			}
		}
	}
	interfaces, listed, wrong, err := w.accounted(dependencies, draft)
	if err != nil {
		return Result{}, err
	}
	if problems = append(problems, wrong...); len(problems) > 0 {
		return Result{}, refusedWith("The blueprint", problems)
	}
	result := Result{Files: files, Outcome: Outcome{Gaps: []string{}, Verification: "validated", Interfaces: interfaces, Dependencies: listed}}
	for _, list := range []struct {
		what    string
		entries []Dependency
	}{{"Interface", interfaces}, {"Dependency", listed}} {
		for _, d := range list.entries {
			if d.Result != "modelled" {
				result.Gaps = append(result.Gaps, fmt.Sprintf("%s %s is %s: %s", list.what, d.Name, d.Result, d.Effect))
			} else if d.SignIn != "" && d.SignIn != "modelled" && d.SignIn != "not-needed" {
				result.Gaps = append(result.Gaps, fmt.Sprintf("Signing in to %s is %s: %s", d.Name, d.SignIn, d.Effect))
			}
		}
	}
	for _, warning := range report.Warnings {
		result.Gaps = append(result.Gaps, "Interceptor warns: "+warning)
	}
	return result, nil
}

func outputType(name string) string {
	switch filepath.Ext(name) {
	case ".json":
		return "application/json"
	case ".yaml", ".yml":
		return "application/yaml"
	}
	return "text/plain"
}

func (w *Work) blueprintProblems(d drafted, files []File) []string {
	out := []string{}
	add := func(format string, values ...any) { out = append(out, fmt.Sprintf(format, values...)) }
	if d.APIVersion != "interceptor.dev/v1alpha2" {
		add("api_version must be interceptor.dev/v1alpha2.")
	}
	if d.Metadata.ReviewedBy != nil || d.Metadata.ReviewedAt != nil {
		add("Leave out metadata.reviewed_by and metadata.reviewed_at. They are for a person who reviewed the file.")
	}
	var image struct{ Reference string }
	if json.Unmarshal(w.Material("image"), &image) != nil || d.Application.Image != image.Reference {
		add("application.image must be %s, the image this task is for.", image.Reference)
	}
	for _, op := range d.Application.Interface.Operations {
		if op.Delivery == nil && op.Asset == "" {
			add("Operation %q has no input contract, so it could not be called. Add delivery or delivery_asset.", op.ID)
		}
	}

	levels := map[string]string{} // Level ID to what it shows.
	for _, l := range d.Network.TLS.Levels {
		quantum := func(name string) bool { return strings.Contains(strings.ToUpper(name), "MLKEM") }
		switch only13 := l.Min == "TLS1.3" && l.Max == "TLS1.3" && len(l.Exchanges) > 0; {
		case l.Behavior == "withhold":
			levels[l.ID] = withheld
		case l.Behavior == "refuse":
		case only13 && !slices.ContainsFunc(l.Exchanges, func(n string) bool { return !quantum(n) }):
			levels[l.ID] = quantumOnly
		case only13 && !slices.ContainsFunc(l.Exchanges, quantum):
			levels[l.ID] = classical13
		case l.Min == "TLS1.2" && l.Max == "TLS1.2":
			levels[l.ID] = classical12
		}
	}
	covers := func(what string, e *encryption, needed ...string) {
		missing := []string{}
		for _, kind := range needed {
			if e == nil || !slices.ContainsFunc(e.Levels, func(id string) bool { return levels[id] == kind }) {
				missing = append(missing, kind)
			}
		}
		if len(missing) > 0 {
			add("%s uses encryption, but its encryption.levels have no level for: %s.", what, strings.Join(missing, "; "))
		}
	}
	always := []string{quantumOnly, classical13, classical12}
	if h := d.Application.Interface.HTTP; h != nil && strings.HasPrefix(h.Listen, "https:") {
		covers("The application's interface", h.Encryption, always...)
	}
	for _, l := range d.Application.Listeners {
		covers(fmt.Sprintf("Listener %q", l.ID), l.Encryption, always...)
	}
	plain := func(hostnames []string) bool {
		return !d.Network.TLS.Enabled || slices.ContainsFunc(hostnames, func(host string) bool {
			for _, value := range d.Application.Launch.Environment {
				if strings.Contains(value, "http://"+host) {
					return true
				}
			}
			return false
		})
	}
	for _, s := range d.Services {
		what, web := fmt.Sprintf("Service %q", s.ID), slices.Contains([]string{"fixture_http", "stateful_http", "mcp_http"}, s.Kind)
		switch {
		case s.Kind == "postgresql" || s.Kind == "mysql" || s.Kind == "ldap" && s.Options["mode"] == "starttls":
			covers(what, s.Encryption, append(always, withheld)...)
		case !web || !plain(s.Hostnames):
			covers(what, s.Encryption, always...)
		}
	}
	for _, i := range d.Identity.Issuers {
		if strings.HasPrefix(i.URL, "https:") {
			covers(fmt.Sprintf("Identity issuer %q", i.ID), i.Encryption, always...)
		}
	}

	invented := func(what, id, value string) {
		if len(value) >= distinctive && w.Source.Contains(value) {
			add("The value of %s %q also appears in the source. Invent another one.", what, id)
		}
	}
	for _, c := range d.Credentials {
		invented("credential", c.ID, c.Value)
	}
	for _, c := range d.Canaries {
		invented("canary", c.ID, c.Value)
	}
	for _, p := range d.Identity.Principals {
		for _, value := range []string{p.Key, p.Password, p.Secret} {
			invented("credential of principal", p.ID, value)
		}
	}
	for _, f := range files {
		if strings.Contains(string(f.Content), "[MASKED:") {
			add("%s holds a masked value ([MASKED:...]). Invent a value instead.", f.Name)
		}
	}
	return out
}

const (
	quantumOnly = "post-quantum only (TLS 1.3 with only ML-KEM key exchanges)"
	classical13 = "classical TLS 1.3 (only x25519 and secp key exchanges)"
	classical12 = "TLS 1.2 only"
	withheld    = "no encryption (behavior: withhold)"
)

// accounted checks that the model says what became of everything through which the
// application is reached, and of everything it depends on.
func (w *Work) accounted(raw []byte, d drafted) (interfaces, dependencies []Dependency, problems []string, err error) {
	catalog, err := handovers()
	if err != nil {
		return nil, nil, nil, err
	}
	if _, err = catalog.Validate(dependenciesSchema, raw, contracts.OrdinaryLimit); err != nil {
		var issue *contracts.ArgumentError
		if !errors.As(err, &issue) {
			return nil, nil, nil, refused("", dependenciesFile+" is not valid: "+err.Error())
		}
		return nil, nil, nil, refused(issue.FieldPath, dependenciesFile+": "+issue.Correction)
	}
	var given struct{ Interfaces, Dependencies []Dependency }
	var summary struct{ Interfaces, Dependencies []struct{ ID, Name string } }
	if err = errors.Join(json.Unmarshal(raw, &given), json.Unmarshal(w.Material("architecture"), &summary)); err != nil {
		return nil, nil, nil, err
	}
	services, listeners := []string{"model-proxy"}, []string{}
	if d.Application.Interface.HTTP != nil {
		listeners = append(listeners, pqc.MainInterface)
	}
	for _, l := range d.Application.Listeners {
		listeners = append(listeners, l.ID)
	}
	for _, s := range d.Services {
		services = append(services, s.ID)
	}
	for _, i := range d.Identity.Issuers {
		services = append(services, i.ID)
	}
	for _, s := range d.Network.Seams {
		services = append(services, s.ID)
	}
	add := func(format string, values ...any) {
		problems = append(problems, dependenciesFile+": "+fmt.Sprintf(format, values...))
	}
	compare := func(what string, given []Dependency, wanted []struct{ ID, Name string }, check func(Dependency)) []Dependency {
		out, seen := []Dependency{}, map[string]bool{}
		for _, known := range wanted {
			at := slices.IndexFunc(given, func(g Dependency) bool { return g.ID == known.ID })
			if at < 0 {
				add("%q (%s) is in the architecture summary but not here.", known.ID, known.Name)
				continue
			}
			g := given[at]
			if g.Result == "modelled" {
				check(g)
			}
			seen[g.ID], g.Name = true, known.Name
			out = append(out, g)
		}
		for i, g := range given {
			if !seen[g.ID] {
				add("%q is not %s in the architecture summary.", g.ID, what)
			} else if slices.IndexFunc(given, func(o Dependency) bool { return o.ID == g.ID }) != i {
				add("%q is listed twice.", g.ID)
			}
		}
		return out
	}
	users := 0
	for _, p := range d.Identity.Principals {
		if p.Kind == "user" {
			users++
		}
	}
	interfaces = compare("an interface", given.Interfaces, summary.Interfaces, func(g Dependency) {
		if g.SignIn == "modelled" && (d.Identity.Inbound == nil || users == 0) {
			add("%q says that signing in is modelled, but environment.yaml has no identity.inbound with a principal of kind user.", g.ID)
		}
		if !slices.Contains(listeners, g.Listener) && !slices.Contains(services, g.Service) {
			add("%q is modelled, so say where it is in environment.yaml: listener is %s for application.interface.http or the ID of an application listener; service is the ID of the service that it reads from.", g.ID, pqc.MainInterface)
		}
	})
	dependencies = compare("a dependency", given.Dependencies, summary.Dependencies, func(g Dependency) {
		if !slices.Contains(services, g.Service) {
			add("%q is modelled, so service must be the ID of what answers for it in environment.yaml: a service, an identity issuer, or model-proxy.", g.ID)
		}
	})
	return interfaces, dependencies, problems, nil
}
