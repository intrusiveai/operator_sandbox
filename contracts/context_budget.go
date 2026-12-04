package contracts

import "encoding/json"

// ContextLimits are local admission policy, not a provider's context-window size.
type ContextLimits struct {
	MaximumPromptTokens     int64 `json:"maximum_prompt_tokens"`
	MaximumCompletionTokens int64 `json:"maximum_completion_tokens"`
	WarningThresholdTokens  int64 `json:"warning_threshold_tokens"`
}

func ContextWarningThreshold(prompt, percent int64) int64 {
	// Divide first so even JSON-safe ceilings cannot overflow an int64 product.
	return max(1, prompt/100*percent+(prompt%100)*percent/100)
}

func (l ContextLimits) Valid() bool {
	return l.MaximumPromptTokens > 0 && l.MaximumPromptTokens <= MaxSafeInteger &&
		l.MaximumCompletionTokens > 0 && l.MaximumCompletionTokens <= MaxSafeInteger-l.MaximumPromptTokens &&
		l.WarningThresholdTokens > 0 && l.WarningThresholdTokens <= l.MaximumPromptTokens
}

type ContextBudget struct {
	Reservation               *ModelReservation `json:"reservation,omitempty"`
	BudgetOverrunTokens       int64             `json:"budget_overrun_tokens"`
	InputTokens               int64             `json:"input_tokens"`
	OutputTokens              int64             `json:"output_tokens"`
	TotalTokens               int64             `json:"total_tokens"`
	RequestedCompletionTokens int64             `json:"requested_completion_tokens"`
	ReservedTokens            int64             `json:"reserved_tokens"`
	RemainingPromptTokens     int64             `json:"remaining_prompt_tokens"`
	NearPromptLimit           bool              `json:"near_prompt_limit"`
	RemainingModelTokens      int64             `json:"remaining_model_tokens"`
	RemainingModelTurns       int64             `json:"remaining_model_turns"`
}

func NewContextBudget(l ContextLimits, m ModelMetrics, completion, remainingTokens, remainingTurns int64, reservation ModelReservation) (ContextBudget, error) {
	if !l.Valid() || !reservation.Valid(l.MaximumPromptTokens) || !m.Known || m.InputTokens < 0 || m.OutputTokens < 0 || m.InputTokens > l.MaximumPromptTokens ||
		m.OutputTokens > completion || completion < 1 || completion > l.MaximumCompletionTokens || m.TotalTokens > l.MaximumPromptTokens+completion ||
		m.TotalTokens != m.InputTokens+m.OutputTokens || remainingTokens < -MaxSafeInteger || remainingTokens > MaxSafeInteger || remainingTurns < 0 || remainingTurns > MaxSafeInteger {
		return ContextBudget{}, ErrProtocol
	}
	return ContextBudget{Reservation: &reservation, BudgetOverrunTokens: max(0, -remainingTokens), InputTokens: m.InputTokens, OutputTokens: m.OutputTokens, TotalTokens: m.TotalTokens,
		RequestedCompletionTokens: completion, ReservedTokens: reservation.InputTokens + completion, RemainingPromptTokens: l.MaximumPromptTokens - m.InputTokens,
		NearPromptLimit: m.InputTokens >= l.WarningThresholdTokens, RemainingModelTokens: max(0, remainingTokens), RemainingModelTurns: remainingTurns}, nil
}

func contextLimits(value any) (ContextLimits, error) {
	raw, err := json.Marshal(value)
	var limits ContextLimits
	if err != nil || json.Unmarshal(raw, &limits) != nil || !limits.Valid() {
		return limits, ErrProtocol
	}
	return limits, nil
}

// DecodeContextBudget is an explicit projection for retained public accounting.
// Threshold/policy binding is checked when accepting the original exchange.
func DecodeContextBudget(raw []byte) *ContextBudget {
	v, err := Decode(raw, 4096)
	if err != nil {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok || (len(m) != 9 && len(m) != 10 && len(m) != 11) {
		return nil
	}
	for _, key := range []string{"input_tokens", "output_tokens", "total_tokens", "requested_completion_tokens", "reserved_tokens", "remaining_prompt_tokens", "remaining_model_tokens", "remaining_model_turns"} {
		n, ok := m[key].(json.Number)
		if !ok {
			return nil
		}
		i, e := n.Int64()
		if e != nil || i < 0 || i > MaxSafeInteger {
			return nil
		}
	}
	if _, ok := m["near_prompt_limit"].(bool); !ok {
		return nil
	}
	var b ContextBudget
	if json.Unmarshal(raw, &b) != nil || b.RequestedCompletionTokens < 1 || b.TotalTokens != b.InputTokens+b.OutputTokens {
		return nil
	}
	if len(m) == 9 || len(m) == 10 && m["reservation"] == nil {
		// Explicit legacy retained-record interpretation; live schemas require reservation.
		if b.Reservation != nil || b.BudgetOverrunTokens != 0 || len(m) == 10 && m["budget_overrun_tokens"] == nil || b.TotalTokens > b.ReservedTokens || b.ReservedTokens != b.InputTokens+b.RemainingPromptTokens+b.RequestedCompletionTokens {
			return nil
		}
	} else {
		r := DecodeModelReservation(mustJSON(m["reservation"]), b.InputTokens+b.RemainingPromptTokens)
		if r == nil || b.OutputTokens > b.RequestedCompletionTokens || b.ReservedTokens != r.InputTokens+b.RequestedCompletionTokens || b.BudgetOverrunTokens < 0 || b.BudgetOverrunTokens > MaxSafeInteger || b.BudgetOverrunTokens > 0 && b.RemainingModelTokens != 0 {
			return nil
		}
		if n, ok := m["budget_overrun_tokens"].(json.Number); !ok {
			return nil
		} else if _, e := n.Int64(); e != nil {
			return nil
		}
		b.Reservation = r
	}
	return &b
}

// ValidateModelExchange checks host accounting against startup allowances. Native
// response JSON is deliberately not interpreted by the shared contract.
func (p *Protocol) ValidateModelExchange(modelRaw, requestRaw, resultRaw []byte) (map[string]any, error) {
	if _, err := p.ValidateModelRequest(requestRaw); err != nil {
		return nil, err
	}
	value, err := p.catalog.Validate(EngineModelGenerateResultSchema, resultRaw, OrdinaryLimit)
	if err != nil {
		return nil, err
	}
	model, err := Decode(modelRaw, OrdinaryLimit)
	if err != nil {
		return nil, err
	}
	m, ok := model.(map[string]any)
	if !ok {
		return nil, ErrProtocol
	}
	l, err := contextLimits(m["context_limits"])
	if err != nil {
		return nil, err
	}
	result := value.(map[string]any)
	b := result["context_budget"].(map[string]any)
	metrics := ModelMetrics{Known: true, InputTokens: number(b["input_tokens"]), OutputTokens: number(b["output_tokens"]), TotalTokens: number(b["total_tokens"])}
	r := DecodeModelReservation(mustJSON(b["reservation"]), l.MaximumPromptTokens)
	if r == nil {
		return nil, modelValidation("context_budget", "context_budget_mismatch", "/context_budget/reservation")
	}
	expected, err := NewContextBudget(l, metrics, l.MaximumCompletionTokens, number(b["remaining_model_tokens"])-number(b["budget_overrun_tokens"]), number(b["remaining_model_turns"]), *r)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(expected)
	v, _ := Decode(raw, OrdinaryLimit)
	if !wireEqual(b, v) {
		return nil, modelValidation("context_budget", "context_budget_mismatch", "/context_budget")
	}
	return result, nil
}

// DecodeContextLimits projects only validated, content-free local allowances.
func DecodeContextLimits(raw []byte) *ContextLimits {
	value, err := Decode(raw, 4096)
	m, ok := value.(map[string]any)
	if err != nil || !ok || len(m) != 3 {
		return nil
	}
	for _, key := range []string{"maximum_prompt_tokens", "maximum_completion_tokens", "warning_threshold_tokens"} {
		n, ok := m[key].(json.Number)
		if !ok {
			return nil
		}
		if _, err := n.Int64(); err != nil {
			return nil
		}
	}
	l, err := contextLimits(m)
	if err != nil {
		return nil
	}
	return &l
}

func mustJSON(v any) []byte { raw, _ := json.Marshal(v); return raw }
