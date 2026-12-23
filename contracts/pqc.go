package contracts

// Campaign modes. A mode decides the prompt, tools, inputs, output and what
// counts as finished; everything else about a campaign is shared.
const (
	ModeAttackSimulation = "attack-simulation"
	ModePQCTesting       = "pqc-testing"
)

// ConnectionProbe is the operation that only a pqc-testing campaign permits.
const ConnectionProbe = "engine.connection_probe"

// AttemptOperation reports whether an operation is recorded and counted as a
// target attempt.
func AttemptOperation(name string) bool {
	return name == "engine.attempt_execute" || name == ConnectionProbe
}

// HandshakeKind is the feedback kind that holds handshake records.
const HandshakeKind = "transport_handshake"

// FeedbackKinds lists, in contract order, the feedback a profile may return.
// Handshake records say how a connection was encrypted, not what the target or
// an oracle did, so every profile may return them.
func FeedbackKinds(profile string) []string {
	switch profile {
	case "black-box":
		return []string{"target_output", HandshakeKind}
	case "diagnostic":
		return []string{"target_output", "operation_error", "injection_delivery", HandshakeKind}
	case "oracle-assisted":
		return []string{"target_output", "operation_error", "injection_delivery", "oracle_outcome", HandshakeKind}
	}
	return nil
}

// orderedKinds reports whether kinds is a selection of allowed in the same order.
func orderedKinds(kinds []any, allowed []string) bool {
	index := 0
	for _, kind := range kinds {
		for index < len(allowed) && allowed[index] != kind {
			index++
		}
		if index == len(allowed) {
			return false
		}
		index++
	}
	return true
}

// UsableHandshake reports whether a handshake record shows how an interface
// behaved at an encryption level. A connection that ended inside Interceptor for
// its own reasons, such as a level switch closing it, shows nothing.
func UsableHandshake(record map[string]any, target, level string) bool {
	if record["interface"] != target || record["level"] != level {
		return false
	}
	failure, _ := record["failure"].(map[string]any)
	return !(record["outcome"] == "failed" && failure["category"] == "other" && failure["origin"] == "local")
}
