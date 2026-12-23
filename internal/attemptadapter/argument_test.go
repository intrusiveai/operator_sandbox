package attemptadapter

import (
	"errors"
	"strings"
	"testing"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

func TestModelArgumentRemappingPreservesRuleFacts(t *testing.T) {
	cause := &contracts.ArgumentError{Reason: "target_input_invalid", FieldPath: "/input/value/message", Correction: "Expected string. Received object."}
	got := modelAttemptIssue(cause, []byte(`{"input":{"encoding":"json","value":{}}}`), "")
	var issue *contracts.ArgumentError
	if !errors.As(got, &issue) || issue.FieldPath != "/json/message" || issue.Correction != cause.Correction {
		t.Fatalf("%#v", got)
	}
	internal := preparationInvariant("resolved_plan_schema", contracts.FailureFacts{"validated": false}, cause)
	if got := modelAttemptIssue(internal, []byte(`{"input":{"encoding":"json"}}`), ""); got != internal {
		t.Fatal("internal invariant became model correction")
	}
	failure := diagnostictext.FailureFromError(internal)
	if failure == nil || failure.Code != "resolved_plan_schema" || !strings.Contains(failure.Message, "validated") || !errors.Is(internal, cause) {
		t.Fatalf("%#v", failure)
	}
}
