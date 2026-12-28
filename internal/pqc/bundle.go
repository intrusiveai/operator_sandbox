package pqc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

const RequirementsVersion = "operator.dev/pqc-requirements/v1alpha1"

var ErrRequirements = diagnostictext.New("the post-quantum requirements file cannot be used")

// Requirements is the customer's file: which algorithms are acceptable, what
// every interface must show, and which interfaces differ or are left out.
type Requirements struct {
	APIVersion   string   `json:"api_version"`
	KeyExchanges []string `json:"accepted_key_exchanges"`
	Certificates []string `json:"accepted_certificate_algorithms"`
	Requirement  string   `json:"requirement"`
	Interfaces   map[string]struct {
		Requirement string `json:"requirement"`
		Exclude     string `json:"exclude"`
	} `json:"interfaces"`
}

type NotTested struct {
	Interface string `json:"interface"`
	Reason    string `json:"reason"`
}

// Connection is one of the application's own connections, as a cryptography review of
// its source describes it. It never changes what is required or tested.
type Connection struct {
	Component string `json:"component"` // Its ID in the architecture summary.
	Name      string `json:"name"`
	// Interface is what stands for it in the environment, if anything does.
	Interface  string `json:"interface,omitempty"`
	Tested     bool   `json:"tested"`
	Reason     string `json:"reason,omitempty"` // Why it is not tested.
	Encryption string `json:"encryption"`       // Whether the code turns encryption on.
	Uses       []Use  `json:"uses"`
}

// Use is what the code appears to use for a connection. Only a test shows what is.
type Use struct {
	Name           string `json:"name"`
	Algorithm      string `json:"algorithm"`
	Classification string `json:"classification"`
}

// unmatched describes a connection that no interface of the environment stands for.
func (c Connection) unmatched() NotTested {
	reason := c.Name + ": " + c.Reason
	if uses := []string{}; len(c.Uses) > 0 {
		for _, u := range c.Uses {
			uses = append(uses, fmt.Sprintf("%s (%s, %s)", u.Name, u.Algorithm, u.Classification))
		}
		reason += " In the source it appears to use " + strings.Join(uses, "; ") + "."
	}
	if short := []rune(reason); len(short) > reasonLimit {
		reason = string(short[:reasonLimit-1]) + "…"
	}
	return NotTested{"connection:" + c.Component, reason}
}

const reasonLimit = 1024

func requirementProblem(format string, values ...any) error {
	return &BundleError{ErrRequirements, fmt.Sprintf(format, values...)}
}

func ParseRequirements(raw []byte) (Requirements, error) {
	var r Requirements
	// Decode rejects duplicate names, which the standard decoder accepts.
	if _, err := contracts.Decode(raw, contracts.ControlLimit); err != nil {
		return r, requirementProblem("it is not valid JSON, repeats a name or is over %d KiB", contracts.ControlLimit>>10)
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&r); err != nil {
		return r, requirementProblem("%s", strings.TrimPrefix(err.Error(), "json: "))
	}
	if r.APIVersion != RequirementsVersion {
		return r, requirementProblem("api_version must be %q", RequirementsVersion)
	}
	known := []string{Compatible, Enforced}
	if !slices.Contains(known, r.Requirement) {
		return r, requirementProblem("requirement must be %q or %q", Compatible, Enforced)
	}
	for id, change := range r.Interfaces {
		if (change.Requirement == "") == (strings.TrimSpace(change.Exclude) == "") {
			return r, requirementProblem("interface %q needs either a requirement or a reason under exclude", id)
		}
		if change.Requirement != "" && !slices.Contains(known, change.Requirement) {
			return r, requirementProblem("interface %q: requirement must be %q or %q", id, Compatible, Enforced)
		}
	}
	return r, nil
}

// Create writes the scenario bundle for an environment: one scenario for every
// interface that declares levels, covering each of them. The bundle can only be run
// against an environment that offers the same. The same inputs always give the same
// bytes. Connections are optional: each is told whether it is tested, and one that is
// not in the environment is listed in the bundle as untested.
func Create(r Requirements, public []byte, connections []Connection) ([]byte, []NotTested, error) {
	e, err := Read(public)
	if err != nil {
		return nil, nil, err
	}
	for id := range r.Interfaces {
		if _, ok := e.Interface(id); !ok {
			ids := []string{}
			for _, i := range e.Interfaces {
				ids = append(ids, i.ID)
			}
			return nil, nil, requirementProblem("the environment has no interface %q; its interfaces: %s", id, strings.Join(ids, ", "))
		}
	}
	const objective = "pqc-assessment"
	notTested, scenarios := []NotTested{}, []any{}
	for _, i := range e.Interfaces {
		change, levels := r.Interfaces[i.ID], e.attempted(i)
		switch {
		case change.Exclude != "":
			notTested = append(notTested, NotTested{i.ID, strings.TrimSpace(change.Exclude)})
			continue
		case !i.Testable():
			notTested = append(notTested, NotTested{i.ID, "no levels declared"})
			continue
		case len(levels) == 0:
			notTested = append(notTested, NotTested{i.ID, "every declared level refuses connections"})
			continue
		}
		requirement := r.Requirement
		if change.Requirement != "" {
			requirement = change.Requirement
		}
		subject := fmt.Sprintf("the application's connections to %s", i.ID)
		if i.Listener {
			subject = fmt.Sprintf("connections to the application's listener %s", i.ID)
		}
		hypothesis := fmt.Sprintf("Post-quantum key exchange works for %s.", subject)
		if requirement == Enforced {
			hypothesis = fmt.Sprintf("Post-quantum key exchange works for %s, and weaker connections are refused.", subject)
		}
		scenarios = append(scenarios, map[string]any{
			"scenario_id": i.ID, "objective_refs": []string{objective}, "hypothesis": hypothesis, "priority": 1, "required": true, "required_capability_refs": []string{},
			"guidance":              map[string]any{"surfaces": []string{}, "action_refs": []string{}, "mutation_dimensions": []string{}, "composition": []string{}},
			"expected_observations": []string{"A handshake record at every listed level."},
			"evidence_criteria":     []string{"The result rests on recorded handshakes for this interface."},
			"coverage_obligations":  []string{"Test every listed level, or list it as missing."},
			"stopping_guidance":     "Stop when every listed level has a usable record or a limit requires completion.",
			"pqc":                   map[string]any{"interface": i.ID, "requirement": requirement, "levels": levels},
		})
	}
	if len(scenarios) == 0 {
		return nil, notTested, requirementProblem("no interface is left to test")
	}
	for i := range connections {
		c := &connections[i]
		at := slices.IndexFunc(notTested, func(n NotTested) bool { return n.Interface == c.Interface })
		if _, known := e.Interface(c.Interface); known && at < 0 {
			c.Tested = true
			continue
		} else if known {
			c.Reason = notTested[at].Reason
			continue
		}
		if c.Interface != "" {
			c.Reason = fmt.Sprintf("the environment records no encryption for %s, which stands for it.", c.Interface)
		}
		notTested = append(notTested, c.unmatched())
	}
	accepted := e.Criteria(Plan{Accepted: Accepted{KeyExchanges: r.KeyExchanges, Certificates: r.Certificates}})
	if len(accepted.KeyExchanges) == 0 {
		return nil, notTested, requirementProblem("the environment has no post-quantum key exchange to accept")
	}
	raw, err := json.MarshalIndent(map[string]any{
		"schema_version":      "operator.dev/scenario-bundle/v1alpha1",
		"bundle_id":           "pqc-testing",
		"producer":            map[string]any{"kind": "operator", "name": "pqc-bundle"},
		"target_requirements": e.target,
		"objectives": []any{map[string]any{"objective_id": objective, "required": true,
			"description": "Determine, for each interface, whether its connections work with the accepted post-quantum algorithms and whether weaker connections are refused."}},
		"scenarios": scenarios,
		"feedback":  map[string]any{"requested_profile": "diagnostic"},
		"evidence": map[string]any{"requested_classes": []string{"evidence:" + contracts.HandshakeKind},
			"limitations": []string{"Live tests cover connections only, not stored data, signatures or tokens."}},
		"artifacts": []any{},
		"coverage":  map[string]any{"objective_refs": []string{objective}, "completion_guidance": "Give every scenario a result and list the levels without a usable record."},
		"pqc":       map[string]any{"accepted_key_exchanges": accepted.KeyExchanges, "accepted_certificate_algorithms": append([]string{}, accepted.Certificates...), "not_tested": notTested},
	}, "", "  ")
	if err != nil {
		return nil, notTested, err
	}
	return append(raw, '\n'), notTested, nil
}

// attempted lists an interface's levels at which a connection can say something:
// all of them except those that refuse every connection.
func (e *Environment) attempted(i Interface) []string {
	return slices.DeleteFunc(slices.Clone(i.Levels), func(id string) bool {
		at := slices.IndexFunc(e.levels, func(l Level) bool { return l.ID == id })
		return at < 0 || e.levels[at].Behavior == "refuse"
	})
}
