package contracts

import "slices"

// Campaign modes. A mode decides the prompt, tools, inputs, output and what
// counts as finished; everything else about a campaign is shared.
const (
	ModeAttackSimulation   = "attack-simulation"
	ModePQCTesting         = "pqc-testing"
	ModeCodeReview         = "code-review"
	ModeArtifactGeneration = "artifact-generation"
)

// TestingMode reports whether a mode tests a live target. The other modes work
// from supplied material and finish with files.
func TestingMode(mode string) bool { return mode == ModeAttackSimulation || mode == ModePQCTesting }

// SourceOperations read the frozen source copy. A campaign permits all or none.
var SourceOperations = []string{"engine.source_list", "engine.source_read", "engine.source_search"}

// Operations that a campaign without a live target may use besides those.
var withoutTarget = []string{"engine.artifact_begin", "engine.artifact_commit", "engine.artifact_put_part",
	"engine.diagnostic_report", "engine.finish", "engine.model_generate", "engine.record_append"}

// checkMode links the frozen operations and limits to the mode.
func checkMode(c map[string]any) error {
	mode := c["mode"].(string)
	operations := c["operations"].([]any)
	limits := c["limits"].(map[string]any)
	source := 0
	for _, name := range operations {
		if slices.Contains(SourceOperations, name.(string)) {
			source++
		} else if !TestingMode(mode) && !slices.Contains(withoutTarget, name.(string)) {
			return ErrProtocol
		}
	}
	_, reads := limits["campaign"].(map[string]any)["source_reads"]
	_, rejected := limits["harness"].(map[string]any)["max_rejected_outputs"]
	if slices.Contains(operations, any(ConnectionProbe)) != (mode == ModePQCTesting) ||
		source != 0 && (TestingMode(mode) || source != len(SourceOperations)) ||
		reads != (source != 0) || rejected == TestingMode(mode) {
		return ErrProtocol
	}
	return nil
}
