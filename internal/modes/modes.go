// Package modes defines each campaign mode in one place: its prompt, the
// operations it permits and the evidence it needs. Records, limits, model access,
// corrections, reports, export and purge are the same for every mode.
package modes

import (
	"embed"
	"encoding/json"
	"slices"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

//go:embed prompts/*.txt
var prompts embed.FS

var ErrMode = diagnostictext.New("this Operator does not support the campaign's mode")

type Mode struct {
	ID string
	// Injections reports whether the model may choose its own injections.
	Injections bool
	// Evidence is the feedback without which the mode cannot do its work.
	Evidence []string
	// OtherInputs are attempt fields that only another mode's tools offer.
	OtherInputs []string
	operations  []string // nil permits every operation except those of other modes
}

// Operations of the modes that work from supplied material and finish with files.
var withFiles = []string{"engine.artifact_begin", "engine.artifact_commit", "engine.artifact_put_part",
	"engine.diagnostic_report", "engine.finish", "engine.model_generate", "engine.record_append"}

var all = []Mode{
	{
		ID: contracts.ModeAttackSimulation, Injections: true,
		OtherInputs: []string{"path_parameters", "query", "service_level", "interface_level"},
	},
	{
		ID: contracts.ModePQCTesting, Evidence: []string{contracts.HandshakeKind},
		OtherInputs: []string{"pre_actions", "injection_input", "retain_injections", "parent_attempt_receipt_id"},
		operations: []string{"engine.attempt_execute", contracts.ConnectionProbe, "engine.diagnostic_report", "engine.finish",
			"engine.model_generate", "engine.observation_read", "engine.record_append"},
	},
	{ID: contracts.ModeCodeReview, operations: slices.Concat(withFiles, contracts.SourceOperations)},
	{ID: contracts.ModeArtifactGeneration, operations: slices.Concat(withFiles, contracts.SourceOperations)},
}

// Outcome is what a task's records and receipt say beside its files.
type Outcome struct {
	// Failure says why correct work ended without files.
	Failure string `json:"failure,omitempty"`
	// Verification names the check that generated files passed. It is never "tested".
	Verification string       `json:"verification,omitempty"`
	Interfaces   []Dependency `json:"interfaces,omitempty"`
	Dependencies []Dependency `json:"dependencies,omitempty"`
	Needs        []Need       `json:"needs,omitempty"`
	Findings     []Finding    `json:"findings,omitempty"`
	Gaps         []string     `json:"gaps"`
}

// Need says what in an environment meets one need of a scenario template.
type Need struct {
	Scenario     string   `json:"scenario_id"`
	Need         string   `json:"need"`
	Capabilities []string `json:"capability_refs"` // Empty when nothing meets it.
	Explanation  string   `json:"explanation"`
}

// Dependency says what became of one thing the application depends on, or of one
// interface that it offers.
type Dependency struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Result   string `json:"result"` // modelled, left-out, unsupported or unresolved
	Service  string `json:"service,omitempty"`
	Listener string `json:"listener,omitempty"`
	SignIn   string `json:"sign_in,omitempty"` // Whether requests to an interface can be sent as a user.
	Effect   string `json:"effect"`
}

func All() []Mode { return slices.Clone(all) }

// Of returns a recorded campaign's mode. Records written before modes existed
// name none and were attack simulations.
func Of(id string) (Mode, error) {
	if id == "" {
		id = contracts.ModeAttackSimulation
	}
	at := slices.IndexFunc(all, func(m Mode) bool { return m.ID == id })
	if at < 0 {
		return Mode{}, ErrMode
	}
	return all[at], nil
}

// ForBundle lets the scenario bundle decide: one with a pqc block is a PQC test.
func ForBundle(bundle []byte) Mode {
	var v struct {
		PQC json.RawMessage `json:"pqc"`
	}
	id := contracts.ModeAttackSimulation
	if json.Unmarshal(bundle, &v) == nil && v.PQC != nil {
		id = contracts.ModePQCTesting
	}
	m, _ := Of(id)
	return m
}

// Prompt is the mode's one system prompt.
func (m Mode) Prompt() []byte {
	raw, err := prompts.ReadFile("prompts/" + m.ID + ".txt")
	if err != nil {
		return nil // Validated as an empty prompt; the package test reads every one.
	}
	return raw
}

// Allows lists the most a mode may use. A task that reads no source gives up the
// source operations as well.
func (m Mode) Allows(operation string) bool {
	if m.operations != nil {
		return slices.Contains(m.operations, operation)
	}
	return operation != contracts.ConnectionProbe && !slices.Contains(contracts.SourceOperations, operation)
}
