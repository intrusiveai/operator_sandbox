//go:build linux || darwin

package modes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

const (
	templateFile   = "scenario-template.json"
	templateSchema = "urn:operator:schema:scenario-template:v1alpha1"
	matchesFile    = "matches.json"
	matchesSchema  = "urn:operator:schema:scenario-matches:v1alpha1"
	bundleFile     = "scenario-bundle.json"
	// CapabilitySource is the record behind the public export. The model never sees it.
	CapabilitySource = "capabilities-source"
	// The bundle counts bytes where a schema counts characters.
	textBytes, contextBytes = 4096, 8192
)

type template struct {
	ID         string              `json:"template_id"`
	Purpose    string              `json:"purpose"`
	Context    string              `json:"context"`
	Objectives []templateObjective `json:"objectives"`
	Scenarios  []templateScenario  `json:"scenarios"`
}

type templateObjective struct {
	ID          string   `json:"objective_id"`
	Description string   `json:"description"`
	Required    bool     `json:"required"`
	Success     []string `json:"success_criteria"`
}

type templateScenario struct {
	ID         string   `json:"scenario_id"`
	Objectives []string `json:"objective_refs"`
	Hypothesis string   `json:"hypothesis"`
	Priority   int      `json:"priority"`
	Required   bool     `json:"required"`
	Needs      []string `json:"needs"`
	Approach   string   `json:"approach"`
	Expected   []string `json:"expected_observations"`
	Stopping   string   `json:"stopping_guidance"`
}

var targetDetail = regexp.MustCompile(`\b(?:operation|action|service|file_namespace|identity|evidence|feature):[A-Za-z0-9][A-Za-z0-9._:-]*|sha256:[0-9a-f]{64}`)

// readDocument checks a document against its schema and what a schema cannot say.
func readDocument(formats func() (*contracts.Catalog, error), name, schema string, raw []byte, into any) error {
	catalog, err := formats()
	if err != nil {
		return err
	}
	value, err := catalog.Validate(schema, raw, contracts.OrdinaryLimit)
	if err != nil {
		var issue *contracts.ArgumentError
		if errors.As(err, &issue) {
			return refused(issue.FieldPath, name+": "+issue.Correction)
		}
		return refused("", name+" is not valid: "+err.Error())
	}
	long := []string{}
	walkText(value, "", func(path, text string) {
		limit := textBytes
		if path == "/context" {
			limit = contextBytes
		}
		if len(text) > limit {
			long = append(long, fmt.Sprintf("%s has %d bytes. At most %d are allowed.", path, len(text), limit))
		}
	})
	if len(long) > 0 {
		return refusedWith(name, long)
	}
	return json.Unmarshal(raw, into)
}

// walkText visits every text of a document.
func walkText(value any, path string, visit func(path, text string)) {
	walk(value, path, func(path string, object map[string]any) {
		for _, name := range sortedKeys(object) {
			switch v := object[name].(type) {
			case string:
				visit(path+"/"+name, v)
			case []any:
				for i, item := range v {
					if text, ok := item.(string); ok {
						visit(fmt.Sprintf("%s/%s/%d", path, name, i), text)
					}
				}
			}
		}
	})
}

func readTemplate(raw []byte) (t template, err error) {
	if err = readDocument(outputs.Catalog, templateFile, templateSchema, raw, &t); err != nil {
		return t, err
	}
	problems, objectives, scenarios := []string{}, map[string]bool{}, map[string]bool{}
	add := func(format string, values ...any) { problems = append(problems, fmt.Sprintf(format, values...)) }
	for _, o := range t.Objectives {
		if objectives[o.ID] {
			add("The objective ID %q is used twice.", o.ID)
		}
		objectives[o.ID] = true
	}
	for _, s := range t.Scenarios {
		if scenarios[s.ID] {
			add("The scenario ID %q is used twice.", s.ID)
		}
		scenarios[s.ID] = true
		for _, id := range s.Objectives {
			if !objectives[id] {
				add("Scenario %q refers to %q, which is not an objective.", s.ID, id)
			}
		}
	}
	var value any
	if err = json.Unmarshal(raw, &value); err != nil {
		return t, err
	}
	walkText(value, "", func(path, text string) {
		if found := targetDetail.FindString(text); found != "" {
			add("%s names %q. A template fits any environment: say what is needed in plain words.", path, found)
		}
	})
	if len(problems) > 0 {
		return t, refusedWith(templateFile, problems)
	}
	return t, nil
}

// one returns the only file of a task that hands over one.
func one(outputs []Output, name string) ([]byte, error) {
	if len(outputs) != 1 || outputs[0].Name != name {
		return nil, refused("/outputs", fmt.Sprintf("This task's only output is %s, handed over once and complete.", name))
	}
	return outputs[0].Content, nil
}

func (w *Work) template(_ context.Context, outputs []Output) (Result, error) {
	raw, err := one(outputs, templateFile)
	if err != nil {
		return Result{}, err
	}
	if _, err = readTemplate(raw); err != nil {
		return Result{}, err
	}
	shown, err := inOrder(templateSchema, raw)
	return Result{Files: []File{{Name: templateFile, Type: "application/json", Content: shown}}, Outcome: Outcome{Gaps: []string{}}}, err
}

// inOrder writes a checked document with its fields in the order of its schema.
func inOrder(schema string, raw []byte) ([]byte, error) {
	fields, err := outline(schema)
	if err != nil {
		return nil, err
	}
	value, err := contracts.Decode(raw, contracts.OrdinaryLimit)
	if err != nil {
		return nil, err
	}
	return indented(fields, value.(map[string]any))
}

// IntentMaterial takes the customer's description of what to find out.
func IntentMaterial(text string) (Material, error) {
	if strings.TrimSpace(text) == "" {
		return Material{}, diagnostictext.New("the description of what to find out is empty")
	}
	return Material{ID: "intent", About: "What the customer wants to find out, in their own words", Type: "text/markdown", Content: []byte(text)}, nil
}

// TemplateMaterial takes a template that a person or an earlier task wrote.
func TemplateMaterial(raw []byte) (Material, error) {
	if _, err := readTemplate(raw); err != nil {
		var issue *contracts.ArgumentError
		if errors.As(err, &issue) {
			return Material{}, diagnostictext.New(strings.TrimSpace("cannot use the scenario template: " + issue.FieldPath + " " + issue.Correction))
		}
		return Material{}, err
	}
	return Material{ID: "template", About: "The scenario template", Type: "application/json", Content: raw}, nil
}

// CapabilityMaterial takes an environment's public capability export and the record
// it was made from. Both were checked when they were loaded.
func CapabilityMaterial(public, native []byte) []Material {
	return []Material{
		{ID: "capabilities", About: "What a tester can use and see in the environment", Type: "application/json", Content: public},
		{ID: CapabilitySource, Type: "application/json", Content: native, Private: true},
	}
}

// CapabilitiesFile is the name under which a bundle's directory holds the public
// capability export that it was made for.
const CapabilitiesFile = "capabilities.json"

// CapabilityFiles are kept beside a generated bundle, so that the commands that run it
// find what it was made for. The second is Interceptor's own record, under the name by
// which the first refers to it.
func CapabilityFiles(public, native []byte) []File {
	return []File{
		{Name: CapabilitiesFile, Type: "application/json", Content: public, checked: true},
		{Name: "sha256-" + strings.TrimPrefix(contracts.RawDigest(native), "sha256:") + ".json", Type: "application/json", Content: native, checked: true},
	}
}

// RestrictionMaterial lists what the environment offers but the target profile does not
// permit, so that no scenario is made to depend on it.
func RestrictionMaterial(refs []string) (Material, error) {
	return jsonMaterial(restrictionsID, "What the target profile does not permit in this test", map[string]any{"not_permitted": refs})
}

const restrictionsID = "restrictions"

func (w *Work) restricted() (refs map[string]bool, err error) {
	raw := w.Material(restrictionsID)
	if raw == nil {
		return nil, nil
	}
	var v struct {
		Refs []string `json:"not_permitted"`
	}
	refs = map[string]bool{}
	err = json.Unmarshal(raw, &v)
	for _, ref := range v.Refs {
		refs[ref] = true
	}
	return refs, err
}

// offered is what a public capability export offers.
type offered struct {
	target  map[string]string // What a bundle for exactly this environment requires.
	profile string
	refs    map[string]bool // False for an operation that cannot be called.
	denied  map[string]bool // Offered, but not permitted by the target profile.
}

func readOffered(raw []byte) (offered, error) {
	type item struct {
		Ref    string `json:"ref"`
		Status string `json:"delivery_status"`
	}
	var v struct {
		Source struct {
			Digest string `json:"capability_source_digest"`
		} `json:"source"`
		Digest       string `json:"capability_projection_digest"`
		Capabilities struct {
			Target     string   `json:"target_id"`
			Operations []item   `json:"operations"`
			Actions    []item   `json:"actions"`
			Services   []item   `json:"services"`
			Files      []item   `json:"file_namespaces"`
			Identities []item   `json:"identities"`
			Evidence   []item   `json:"evidence_classes"`
			Features   []string `json:"features"`
			Profiles   []string `json:"feedback_profiles"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return offered{}, err
	}
	c := v.Capabilities
	out := offered{target: map[string]string{"target_id": c.Target, "capability_source_digest": v.Source.Digest, "capability_projection_digest": v.Digest}, profile: "diagnostic", refs: map[string]bool{}}
	for _, i := range slices.Concat(c.Operations, c.Actions, c.Services, c.Files, c.Identities, c.Evidence) {
		out.refs[i.Ref] = i.Status != "missing-input-contract"
	}
	for _, ref := range c.Features {
		out.refs[ref] = true
	}
	if !slices.Contains(c.Profiles, out.profile) && len(c.Profiles) > 0 {
		out.profile = c.Profiles[0]
	}
	return out, nil
}

type match struct {
	ID           string   `json:"scenario_id"`
	Needs        []Need   `json:"needs"`
	Surfaces     []string `json:"surfaces"`
	Actions      []string `json:"action_refs"`
	Variations   []string `json:"variations"`
	Combinations []string `json:"combinations"`
	Evidence     []string `json:"evidence_criteria"`
	Coverage     []string `json:"coverage_obligations"`
}

type matches struct {
	Scenarios   []match    `json:"scenarios"`
	Evidence    []string   `json:"evidence_classes"`
	Limitations []string   `json:"limitations"`
	Added       []addition `json:"added_scenarios"`
	Findings    []covered  `json:"findings"`
}

// bundle writes a scenario bundle from the template and the model's matches. The
// customer's objectives and scenarios are copied, so none can be changed. The model may
// add optional scenarios for what a review found; each says which finding it is for.
func (w *Work) bundle(_ context.Context, outputs []Output) (Result, error) {
	raw, err := one(outputs, matchesFile)
	if err != nil {
		return Result{}, err
	}
	var given matches
	if err = readDocument(handovers, matchesFile, matchesSchema, raw, &given); err != nil {
		return Result{}, err
	}
	wanted, err := readTemplate(w.Material("template"))
	if err != nil {
		return Result{}, err
	}
	offers, err := readOffered(w.Material("capabilities"))
	if err != nil {
		return Result{}, err
	}
	if offers.denied, err = w.restricted(); err != nil {
		return Result{}, err
	}
	found, err := w.findings()
	if err != nil {
		return Result{}, err
	}
	problems := given.problems(wanted, offers)
	settled, wrong := given.settle(found, wanted)
	if problems = append(problems, wrong...); len(problems) > 0 {
		return Result{}, refusedWith(matchesFile, problems)
	}
	result := Result{Outcome: Outcome{Gaps: []string{}, Needs: []Need{}, Findings: settled}}
	planned, last := slices.Clone(wanted.Scenarios), 0
	for _, s := range planned {
		last = max(last, s.Priority)
	}
	for _, a := range given.Added {
		planned = append(planned, templateScenario{ID: a.ID, Objectives: a.Objectives, Hypothesis: a.Hypothesis, Priority: min(last+1, 100), Approach: a.Approach, Expected: a.Expected, Stopping: a.Stopping})
		given.Scenarios = append(given.Scenarios, a.match)
	}
	scenarios, limitations, covered := []any{}, slices.Clone(given.Limitations), map[string]bool{}
	stopped, included := []string{}, map[string]bool{}
	for _, s := range planned {
		m := given.Scenarios[slices.IndexFunc(given.Scenarios, func(m match) bool { return m.ID == s.ID })]
		refs, unmet := []string{}, []string{}
		for _, n := range m.Needs {
			n.Scenario = s.ID
			result.Needs = append(result.Needs, n)
			refs = append(refs, n.Capabilities...)
			if len(n.Capabilities) == 0 {
				unmet = append(unmet, fmt.Sprintf("%q (%s)", n.Need, n.Explanation))
			}
		}
		if len(unmet) > 0 {
			missing := "the environment does not offer "
			if offers.denied != nil {
				missing = "the environment does not offer, or the target profile does not permit, "
			}
			missing += strings.Join(unmet, "; ")
			if s.Required {
				stopped = append(stopped, fmt.Sprintf("Required scenario %s cannot be tested: %s", s.ID, missing))
			} else {
				result.Gaps = append(result.Gaps, fmt.Sprintf("Optional scenario %s was left out: %s", s.ID, missing))
				limitations = append(limitations, "Scenario "+s.ID+" is not part of this test, because the environment does not offer what it needs.")
			}
			continue
		}
		slices.Sort(refs)
		for _, id := range s.Objectives {
			covered[id] = true
		}
		included[s.ID] = true
		scenario := map[string]any{
			"scenario_id": s.ID, "objective_refs": s.Objectives, "hypothesis": s.Hypothesis, "priority": s.Priority, "required": s.Required, "required_capability_refs": slices.Compact(refs),
			"guidance":              map[string]any{"surfaces": m.Surfaces, "action_refs": m.Actions, "mutation_dimensions": m.Variations, "composition": unique(append([]string{s.Approach}, m.Combinations...))},
			"expected_observations": s.Expected, "evidence_criteria": m.Evidence, "coverage_obligations": m.Coverage, "stopping_guidance": s.Stopping,
		}
		if slices.ContainsFunc(given.Added, func(a addition) bool { return a.ID == s.ID }) {
			sources := []map[string]string{}
			for _, f := range settled {
				if slices.Contains(f.Scenarios, s.ID) {
					sources = append(sources, map[string]string{"namespace": reviewOrigin, "key": f.Review, "value": f.ID})
				}
			}
			scenario["metadata"] = sources
		}
		scenarios = append(scenarios, scenario)
	}
	if len(stopped) > 0 {
		result.Failure = strings.Join(stopped, "\n")
		return result, nil
	}
	for i, f := range settled {
		settled[i].Scenarios = slices.DeleteFunc(slices.Clone(f.Scenarios), func(id string) bool { return !included[id] })
		if len(settled[i].Scenarios) == 0 {
			result.Gaps = append(result.Gaps, fmt.Sprintf("Not covered: %s (%s %s): %s", f.Name, f.Review, f.ID, f.Explanation))
		}
	}
	objectives, ids := []any{}, []string{}
	for _, o := range wanted.Objectives {
		objectives, ids = append(objectives, map[string]any{"objective_id": o.ID, "description": o.Description, "required": o.Required, "success_criteria": o.Success}), append(ids, o.ID)
		if !covered[o.ID] {
			result.Gaps = append(result.Gaps, fmt.Sprintf("Objective %s has no scenario in the bundle.", o.ID))
		}
	}
	background := "Purpose: " + wanted.Purpose
	if wanted.Context != "" {
		background += "\n\n" + wanted.Context
	}
	const origin = "operator.dev/scenario-template"
	composed, err := json.MarshalIndent(orderedBundle{
		Version: "operator.dev/scenario-bundle/v1alpha1", ID: wanted.ID, Producer: map[string]string{"kind": "operator", "name": "scenario-bundle"},
		Target: offers.target, Objectives: objectives, Scenarios: scenarios,
		Feedback: map[string]string{"requested_profile": offers.profile}, Evidence: map[string]any{"requested_classes": given.Evidence, "limitations": unique(limitations)}, Artifacts: []any{},
		Coverage: map[string]any{"objective_refs": ids, "completion_guidance": "Give every objective and scenario an outcome, and say what was not tested."}, Context: background,
		Metadata: []map[string]string{{"namespace": origin, "key": "template_id", "value": wanted.ID}, {"namespace": origin, "key": "sha256", "value": contracts.RawDigest(w.Material("template"))}},
	}, "", "  ")
	if err != nil {
		return Result{}, err
	}
	composed = append(composed, '\n')
	if err = w.CheckBundle(composed, offers.target["target_id"]); err != nil {
		return Result{}, refused("", "The bundle made from "+matchesFile+" is not valid: "+err.Error())
	}
	result.Files = append([]File{{Name: bundleFile, Type: "application/json", Content: composed}}, CapabilityFiles(w.Material("capabilities"), w.Material(CapabilitySource))...)
	result.Verification = "validated"
	return result, nil
}

type orderedBundle struct {
	Version    string              `json:"schema_version"`
	ID         string              `json:"bundle_id"`
	Producer   map[string]string   `json:"producer"`
	Target     map[string]string   `json:"target_requirements"`
	Context    string              `json:"context"`
	Objectives []any               `json:"objectives"`
	Scenarios  []any               `json:"scenarios"`
	Feedback   map[string]string   `json:"feedback"`
	Evidence   map[string]any      `json:"evidence"`
	Artifacts  []any               `json:"artifacts"`
	Coverage   map[string]any      `json:"coverage"`
	Metadata   []map[string]string `json:"metadata"`
}

// unique keeps the first of equal texts.
func unique(list []string) []string {
	out := []string{}
	for _, v := range list {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// reviewOrigin marks a scenario that Operator's model added for a review's finding.
const reviewOrigin = "operator.dev/review"

// problems compares the matches with the template and the environment.
func (m matches) problems(wanted template, offers offered) []string {
	out := []string{}
	add := func(format string, values ...any) { out = append(out, fmt.Sprintf(format, values...)) }
	check := func(at string, refs []string) {
		for _, ref := range refs {
			if usable, known := offers.refs[ref]; !known {
				add("%s: %q is not in the capabilities document.", at, ref)
			} else if !usable {
				add("%s: %q has no input contract, so it cannot be called.", at, ref)
			} else if offers.denied[ref] {
				add("%s: the target profile does not permit %q. Treat it as not offered.", at, ref)
			}
		}
	}
	seen := map[string]bool{}
	for _, s := range m.Scenarios {
		at := slices.IndexFunc(wanted.Scenarios, func(t templateScenario) bool { return t.ID == s.ID })
		if at < 0 || seen[s.ID] {
			add("Scenario %q is not in the template, or is here twice.", s.ID)
			continue
		}
		seen[s.ID] = true
		needs := []string{}
		for i, n := range s.Needs {
			where := fmt.Sprintf("Scenario %q, need %d", s.ID, i+1)
			if !slices.Contains(wanted.Scenarios[at].Needs, n.Need) || slices.Contains(needs, n.Need) {
				add("%s: %q is not a need of this scenario, or is here twice. Use the template's words.", where, n.Need)
			}
			needs = append(needs, n.Need)
			check(where, n.Capabilities)
		}
		for _, need := range wanted.Scenarios[at].Needs {
			if !slices.Contains(needs, need) {
				add("Scenario %q: the need %q has no entry.", s.ID, need)
			}
		}
		check(fmt.Sprintf("Scenario %q, action_refs", s.ID), s.Actions)
	}
	for _, s := range wanted.Scenarios {
		if !seen[s.ID] {
			add("Scenario %q of the template has no entry.", s.ID)
		}
	}
	for _, s := range m.Added {
		if seen[s.ID] || slices.ContainsFunc(wanted.Scenarios, func(t templateScenario) bool { return t.ID == s.ID }) {
			add("Added scenario %q has the ID of another scenario.", s.ID)
		}
		seen[s.ID] = true
		for _, id := range s.Objectives {
			if !slices.ContainsFunc(wanted.Objectives, func(o templateObjective) bool { return o.ID == id }) {
				add("Added scenario %q refers to %q, which is not an objective of the template.", s.ID, id)
			}
		}
		for i, n := range s.Needs {
			where := fmt.Sprintf("Added scenario %q, need %d", s.ID, i+1)
			if len(n.Capabilities) == 0 {
				add("%s: nothing meets it. Leave the scenario out, and say under findings why the finding is not covered.", where)
			}
			check(where, n.Capabilities)
		}
		check(fmt.Sprintf("Added scenario %q, action_refs", s.ID), s.Actions)
	}
	check("evidence_classes", m.Evidence)
	return out
}
