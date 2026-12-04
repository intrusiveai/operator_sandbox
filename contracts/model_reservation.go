package contracts

import "encoding/json"

// ModelReservation is host-estimated exposure, not usage or a provider quota.
// Fallback reserves the configured prompt ceiling when counting is unavailable.
type ModelReservation struct {
	Method               string `json:"method"`
	EstimatedInputTokens int64  `json:"estimated_input_tokens"`
	BufferTokens         int64  `json:"buffer_tokens"`
	InputTokens          int64  `json:"input_tokens"`
	FallbackReason       string `json:"fallback_reason,omitempty"`
}

func MaximumReservation(maximum int64, reason string) ModelReservation {
	return ModelReservation{Method: "maximum-input-fallback", InputTokens: maximum, FallbackReason: reason}
}
func (r ModelReservation) Valid(maximum int64) bool {
	if maximum < 1 || maximum > MaxSafeInteger || r.InputTokens < 0 || r.InputTokens > maximum || r.EstimatedInputTokens < 0 || r.EstimatedInputTokens > MaxSafeInteger || r.BufferTokens < 0 || r.BufferTokens > MaxSafeInteger-r.EstimatedInputTokens {
		return false
	}
	switch r.Method {
	case "cl100k-json-4k-v1":
		return r.FallbackReason == "" && r.InputTokens == min(maximum, r.EstimatedInputTokens+r.BufferTokens)
	case "maximum-input-fallback":
		return r.InputTokens == maximum && r.EstimatedInputTokens == 0 && r.BufferTokens == 0 && (r.FallbackReason == "counting_failed" || r.FallbackReason == "counting_timeout")
	}
	return false
}

// DecodeModelReservation projects bounded accounting fields only.
func DecodeModelReservation(raw []byte, maximum int64) *ModelReservation {
	v, err := Decode(raw, 4096)
	if err != nil {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok || (len(m) != 4 && len(m) != 5) {
		return nil
	}
	for k := range m {
		switch k {
		case "method", "estimated_input_tokens", "buffer_tokens", "input_tokens", "fallback_reason":
		default:
			return nil
		}
	}
	for _, key := range []string{"estimated_input_tokens", "buffer_tokens", "input_tokens"} {
		n, ok := m[key].(json.Number)
		if !ok {
			return nil
		}
		if _, err := n.Int64(); err != nil {
			return nil
		}
	}
	if m["method"] == "cl100k-json-4k-v1" && len(m) != 4 {
		return nil
	}
	var r ModelReservation
	if json.Unmarshal(raw, &r) != nil || !r.Valid(maximum) {
		return nil
	}
	return &r
}
