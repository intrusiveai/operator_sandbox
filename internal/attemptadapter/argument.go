package attemptadapter

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/intrusiveai/operator_sandbox/internal/diagnostictext"
)

// Invariants concern Operator's retained/translated state, not model arguments.
// Retain the failed rule and producer facts without inventing a model correction.
func preparationInvariant(rule string, facts contracts.FailureFacts, cause error) error {
	retained, omitted := contracts.SanitizeFailureFacts(&facts)
	message, _ := diagnostictext.FromError(cause)
	message += retained.Text()
	failure := diagnostictext.Failure{Component: "Operator", Operation: "attempt.prepare", Category: "internal_validation", Code: rule, Message: message}
	if omitted {
		failure.Omissions = "facts:unsafe_or_oversized;"
	}
	return diagnostictext.WithFailure(cause, failure)
}

// Remap only known translation paths. Keep arbitrary payload-member paths as
// data and never parse, repair or infer the submitted value's intended encoding.
func modelAttemptIssue(cause error, raw []byte, mode string) error {
	if diagnostictext.FailureFromError(cause) != nil {
		return cause
	}
	var issue *contracts.ArgumentError
	if !errors.As(cause, &issue) {
		return cause
	}
	var body map[string]any
	if json.Unmarshal(raw, &body) != nil {
		return cause
	}
	paths := map[string]string{"/parent_attempt_receipt_id": "/parent", "/observation_selection": "/observations", "/observation_selection/kinds": "/observations"}
	direct := "" // attempt_execute takes its content at the top level; connection_test takes it in input.
	if mode == contracts.ModePQCTesting {
		direct = "/input"
	}
	for host, model := range map[string]string{"input": direct, "injection_input": "/injection"} {
		input, _ := body[host].(map[string]any)
		if _, ok := input["artifact_receipt"]; ok {
			paths["/"+host+"/value"] = model + "/artifact"
			paths["/"+host+"/artifact_receipt"] = model + "/artifact"
		} else {
			field := map[string]string{"json": "json", "utf8": "text", "base64": "base64"}[fmt.Sprint(input["encoding"])]
			if field != "" {
				for _, key := range []string{"value", "text", "data"} {
					paths["/"+host+"/"+key] = model + "/" + field
				}
			}
		}
		paths["/"+host+"/media_type"] = model + "/media_type"
	}
	if setup, ok := body["pre_actions"].([]any); ok {
		for i := range setup {
			paths[fmt.Sprintf("/pre_actions/%d/parameters", i)] = fmt.Sprintf("/setup/%d", i)
		}
	}
	copy := *issue
	copy.FieldPath = contracts.RemapToolPath(paths, issue.FieldPath)
	if issue.FieldPath != "" {
		copy.Correction = strings.ReplaceAll(copy.Correction, issue.FieldPath, copy.FieldPath)
	}
	return &copy
}
