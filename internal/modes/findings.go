//go:build linux || darwin

package modes

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
	"github.com/intrusiveai/operator_sandbox/internal/pqc"
	"github.com/intrusiveai/operator_sandbox/internal/source"
	"github.com/intrusiveai/operator_sandbox/schemas/outputs"
)

// A blueprint and a scenario bundle can start from what the reviews found.

// review is the document of one review task, as material for a later task.
type review struct {
	task, what, about string
	// found names the section whose entries a scenario can test.
	found string
	// settled reports whether each of those must be tested or listed as not covered. Most
	// entries in an inventory of cryptography need no test.
	settled bool
}

var reviews = []review{
	{"architecture", "architecture summary", "The application's architecture summary.", "", false},
	{"threat-model", "threat model", "Threats found by reading the application's source. None was tested.", "threats", true},
	{"cryptography", "cryptography review", "Where and how the application's source uses cryptography. None of it was tested.", "uses", false},
	{"vulnerability", "vulnerability review", "Weaknesses found by reading the application's source. None was tested.", "findings", true},
}

// ReviewMaterial takes the document that a review task wrote. For a task that reads
// source it must describe that same source, so that its file IDs and line numbers still
// mean the same.
func ReviewMaterial(id string, raw []byte, copied *source.Copy) (Material, error) {
	at := slices.IndexFunc(reviews, func(r review) bool { return r.task == id })
	task, err := TaskOf(id)
	if err != nil || at < 0 {
		return Material{}, ErrTask
	}
	r := reviews[at]
	shown, doc, err := reviewed(raw, task.Schema, r.what, id)
	if err != nil {
		return Material{}, err
	}
	m := Material{ID: id, About: r.about, Type: "application/json", Content: shown}
	if copied == nil {
		return m, nil
	}
	if now := copied.Index().Digest; sourceOf(doc) != now {
		return Material{}, diagnostictext.New(fmt.Sprintf("the %s was made from different source: it names %s, and --source is %s. Use the same source with the same --include and --exclude options, or review it again.", r.what, sourceOf(doc), now))
	}
	m.About += " Its sources use the file IDs below."
	return m, nil
}

func sourceOf(doc map[string]any) string {
	return doc["source"].(map[string]any)["digest"].(string)
}

// Finding says which scenarios of a bundle test one entry of a review.
type Finding struct {
	Review      string   `json:"review"`
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Scenarios   []string `json:"scenario_ids"` // Empty when none does.
	Explanation string   `json:"explanation"`
	settled     bool
}

func (f Finding) ref() string { return f.Review + ":" + f.ID }

// findings lists what the given reviews found, in the order of the documents.
func (w *Work) findings() ([]Finding, error) {
	out := []Finding{}
	for _, r := range reviews {
		raw := w.Material(r.task)
		if raw == nil || r.found == "" {
			continue
		}
		var doc map[string]json.RawMessage
		var entries []struct{ ID, Name string }
		if err := errors.Join(json.Unmarshal(raw, &doc), json.Unmarshal(doc[r.found], &entries)); err != nil {
			return nil, err
		}
		for _, e := range entries {
			out = append(out, Finding{Review: r.task, ID: e.ID, Name: e.Name, Scenarios: []string{}, settled: r.settled})
		}
	}
	return out, nil
}

// addition is an optional scenario that the model made from a finding.
type addition struct {
	match
	Objectives []string `json:"objective_refs"`
	Hypothesis string   `json:"hypothesis"`
	Approach   string   `json:"approach"`
	Expected   []string `json:"expected_observations"`
	Stopping   string   `json:"stopping_guidance"`
}

type covered struct {
	Finding     string   `json:"finding"`
	Scenarios   []string `json:"scenario_ids"`
	Explanation string   `json:"explanation"`
}

// settle compares what the model says about the findings with the reviews, and returns
// the ones to record.
func (m matches) settle(found []Finding, wanted template) (out []Finding, problems []string) {
	add := func(format string, values ...any) { problems = append(problems, fmt.Sprintf(format, values...)) }
	known, sourced, seen := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, s := range wanted.Scenarios {
		known[s.ID] = true
	}
	for _, s := range m.Added {
		known[s.ID] = true
	}
	for _, c := range m.Findings {
		at := slices.IndexFunc(found, func(f Finding) bool { return f.ref() == c.Finding })
		if at < 0 || seen[c.Finding] {
			add("findings: %q is not an entry of a review document, or is here twice.", c.Finding)
			continue
		}
		seen[c.Finding] = true
		for _, id := range c.Scenarios {
			if !known[id] {
				add("findings: %s names scenario %q, which is neither in the template nor under added_scenarios.", c.Finding, id)
			}
			sourced[id] = true
		}
		f := found[at]
		f.Scenarios, f.Explanation = c.Scenarios, c.Explanation
		out = append(out, f)
	}
	for _, f := range found {
		if f.settled && !seen[f.ref()] {
			add("findings: %s (%s) has no entry.", f.ref(), f.Name)
		}
	}
	for _, s := range m.Added {
		if !sourced[s.ID] {
			add("Added scenario %q is not named under findings. Add only scenarios that test a finding.", s.ID)
		}
	}
	return out, problems
}

const findingNotes = `
## What the reviews found

%s
Reading the source found this; none of it was tested. The customer wants to know which of it this test
covers. This is the one exception to the rule that the template decides: you may add optional scenarios.

- First see which scenarios of the template already test a finding.
- Add a scenario for one that they miss, if it belongs to an objective of the template and this environment
  offers everything it needs. One scenario may test several findings. Prefer a few that matter.
- Name the others as not covered and say why. That is a useful answer, not a failure.

Add these two fields to matches.json:

  "added_scenarios": [{                 may be empty
    "scenario_id": "...",               a new, short ID
    "objective_refs": ["..."],          objectives of the template
    "hypothesis": "...",                what the finding says could happen here
    "approach": "...",                  how to find out
    "expected_observations": ["..."],
    "stopping_guidance": "...",
    ...                                 and needs, surfaces and the other fields of a scenario above
  }],
  "findings": [{
    "finding": "REVIEW:ID",             such as vulnerability:order-check. Every %s, once
    "scenario_ids": ["..."],            which test it, from the template or added; empty if none does
    "explanation": "..."                how they test it, or why nothing does
  }]
`

// describeFindings says how a bundle takes the reviews into account.
func (w *Work) describeFindings(b *strings.Builder) {
	read, settled := []string{}, []string{}
	for _, r := range reviews {
		if w.Material(r.task) == nil || r.found == "" {
			continue
		}
		read = append(read, fmt.Sprintf("- %s: its entries under %s", r.task, r.found))
		if r.settled {
			settled = append(settled, "entry of "+r.task)
		}
	}
	if len(read) == 0 {
		return
	}
	every := "entry that a scenario tests"
	if len(settled) > 0 {
		every = strings.Join(settled, " and every ")
	}
	fmt.Fprintf(b, findingNotes, strings.Join(read, "\n")+"\n", every)
}

// Notes for a blueprint, by the document that each is about.
var blueprintNotes = []struct{ id, note string }{
	{"template", "scenarios that will be tested in this environment. Offer what each needs wherever the application really\n  has it: the operation, the service, the stored records, the place where outside content comes in. What the\n  application does not have stays missing."},
	{"threat-model", "make the parts of the application that the threats concern work here, with invented data that would show\n  the effect."},
	{"vulnerability", "do the same for its findings. Do not work around a weakness: it is there to be tested."},
	{"cryptography", "take each connection's library and settings from it to choose the default encryption level, which must be one\n  the application can start with. unknown means that you cannot tell from the code."},
}

func (w *Work) describeBlueprintNotes(b *strings.Builder) {
	lines := []string{}
	for _, n := range blueprintNotes {
		if w.Material(n.id) != nil {
			lines = append(lines, "- "+n.id+": "+n.note)
		}
	}
	if len(lines) > 0 {
		b.WriteString("\n## What this environment is for\n\nThe customer also gave these documents. Nothing in them was tested; the running code decides.\n\n" + strings.Join(lines, "\n") + "\n")
	}
}

// Connections compares a cryptography review with the receipt of the blueprint that was
// made from the same source. It says which interface of the environment stands for each
// of the application's connections, and what the code appears to use there.
func Connections(cryptography, receipt []byte) ([]pqc.Connection, error) {
	task, err := TaskOf("cryptography")
	if err != nil {
		return nil, err
	}
	_, doc, err := reviewed(cryptography, task.Schema, "cryptography review", task.ID)
	if err != nil {
		return nil, err
	}
	catalog, err := outputs.Catalog()
	if err != nil {
		return nil, err
	}
	if _, err = catalog.Validate("urn:operator:schema:task-receipt:v1alpha1", receipt, documentLimit); err != nil {
		return nil, diagnostictext.New("the blueprint's receipt.json does not have the format of a receipt that operatorctl generate environment-blueprint writes")
	}
	var made struct {
		Task   string
		Inputs []struct{ Role, SHA256 string }
		Outcome
	}
	if err = json.Unmarshal(receipt, &made); err != nil {
		return nil, err
	}
	if made.Task != "environment-blueprint" {
		return nil, diagnostictext.New("the blueprint's receipt.json is not from operatorctl generate environment-blueprint")
	}
	for _, in := range made.Inputs {
		if in.Role == "source" && in.SHA256 != sourceOf(doc) {
			return nil, diagnostictext.New(fmt.Sprintf("the cryptography review and the blueprint were made from different source: %s and %s. Review the blueprint's source, or generate the blueprint again.", sourceOf(doc), in.SHA256))
		}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var review struct {
		Connections []struct {
			Component, Encryption string
			Uses                  []string
		}
		Uses []struct{ ID, Name, Algorithm, Classification string }
	}
	if err = json.Unmarshal(raw, &review); err != nil {
		return nil, err
	}
	parts, out := slices.Concat(made.Interfaces, made.Dependencies), []pqc.Connection{}
	for _, c := range review.Connections {
		entry := pqc.Connection{Component: c.Component, Name: c.Component, Encryption: c.Encryption, Uses: []pqc.Use{}, Reason: "the blueprint's receipt does not say what stands for it."}
		if at := slices.IndexFunc(parts, func(p Dependency) bool { return p.ID == c.Component }); at >= 0 {
			p := parts[at]
			entry.Name, entry.Interface, entry.Reason = p.Name, first(p.Listener, p.Service), ""
			if p.Result != "modelled" {
				entry.Interface, entry.Reason = "", fmt.Sprintf("it is %s in the environment: %s", p.Result, p.Effect)
			}
		}
		for _, u := range review.Uses {
			if slices.Contains(c.Uses, u.ID) {
				entry.Uses = append(entry.Uses, pqc.Use{Name: u.Name, Algorithm: u.Algorithm, Classification: u.Classification})
			}
		}
		out = append(out, entry)
	}
	return out, nil
}
