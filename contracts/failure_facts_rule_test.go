package contracts

import (
	"errors"
	"strings"
	"testing"
)

func TestRuntimeRuleCorrectionUsesProducerFacts(t *testing.T) {
	cause := errors.New("private producer detail")
	for _, limit := range []int{17, 29} {
		facts := FailureFacts{"maximum_bytes": limit, "requested_bytes": limit + 1}
		issue := ArgumentRuleFailure("target_input_size", "/json", facts, cause)
		if !errors.Is(issue, cause) || issue.FieldPath != "/json" || !strings.Contains(issue.Correction, (&facts).Text()) || !strings.Contains(issue.Correction, "Execution did not occur") {
			t.Fatalf("facts or effect lost: %#v", issue)
		}
		if strings.Contains(issue.DiagnosticMessage(), cause.Error()) {
			t.Fatal("private error was echoed")
		}
	}
	issue := ArgumentRuleFailure("policy_denied", "/operation_id", FailureFacts{"permitted_operations": "invoke", "unsafe": "https://secret.invalid/path"}, cause)
	if strings.Contains(issue.Correction, "secret.invalid") || !strings.Contains(issue.Correction, "omitted") || !strings.Contains(issue.Correction, "invoke") {
		t.Fatal(issue.Correction)
	}
}
