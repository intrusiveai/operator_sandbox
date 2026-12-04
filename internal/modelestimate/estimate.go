// Package modelestimate reserves tokens using one local vocabulary for every
// provider. Counts are estimates of serialized requests, never provider usage.
package modelestimate

import (
	"context"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/intrusiveai/operator_sandbox/contracts"
	"github.com/tiktoken-go/tokenizer/codec"
)

const DefaultBufferPercent int64 = 20
const DefaultMinimumBuffer int64 = 256

var counter = sync.OnceValue(codec.NewCl100kBase)

// Reserve counts all assembled JSON, including tools, instructions and history.
// Small UTF-8 chunks bound individual BPE work and permit cancellation between
// chunks. The two-second local counting budget falls back to the prompt ceiling;
// cancellation of the caller never falls back to dispatching a request.
func Reserve(ctx context.Context, request []byte, maximum, percent, minimum int64) (contracts.ModelReservation, error) {
	return reserve(ctx, request, maximum, percent, minimum, counter().Count)
}
func reserve(ctx context.Context, request []byte, maximum, percent, minimum int64, count func(string) (int, error)) (contracts.ModelReservation, error) {
	if maximum < 1 || maximum > contracts.MaxSafeInteger/2 || percent < 0 || percent > 100 || minimum < 0 || minimum > contracts.MaxSafeInteger/2 || len(request) > contracts.OrdinaryLimit {
		return contracts.ModelReservation{}, contracts.ErrProtocol
	}
	until := time.Now().Add(2 * time.Second)
	var tokens int64
	for len(request) > 0 {
		if err := ctx.Err(); err != nil {
			return contracts.ModelReservation{}, err
		}
		if time.Now().After(until) {
			return contracts.MaximumReservation(maximum, "counting_timeout"), nil
		}
		n := min(len(request), 4096)
		for n > 0 && n < len(request) && !utf8.RuneStart(request[n]) {
			n--
		}
		if n == 0 {
			return contracts.MaximumReservation(maximum, "counting_failed"), nil
		}
		measured, err := count(string(request[:n]))
		if cancellation := ctx.Err(); cancellation != nil {
			return contracts.ModelReservation{}, cancellation
		}
		if err != nil || measured < 0 {
			return contracts.MaximumReservation(maximum, "counting_failed"), nil
		}
		tokens += int64(measured)
		request = request[n:]
	}
	if err := ctx.Err(); err != nil {
		return contracts.ModelReservation{}, err
	}
	if time.Now().After(until) {
		return contracts.MaximumReservation(maximum, "counting_timeout"), nil
	}
	buffer := max((tokens*percent+99)/100, minimum)
	return contracts.ModelReservation{Method: "cl100k-json-4k-v1", EstimatedInputTokens: tokens, BufferTokens: buffer, InputTokens: min(maximum, tokens+buffer)}, nil
}
