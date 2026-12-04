package modelestimate

import (
	"context"
	"errors"
	"github.com/intrusiveai/operator_sandbox/contracts"
	"strconv"
	"strings"
	"testing"
)

func TestReservationEstimate(t *testing.T) {
	raw := []byte(`{"system":"Instructions","tools":[{"name":"tool","description":"Help"}],"messages":[{"content":"hello 世界"}]}`)
	r, err := Reserve(context.Background(), raw, 100000, 20, 256)
	if err != nil || r.EstimatedInputTokens <= 0 || r.BufferTokens != 256 || r.InputTokens != r.EstimatedInputTokens+256 || !r.Valid(100000) {
		t.Fatal(r, err)
	}
	larger, err := Reserve(context.Background(), append(raw, []byte(strings.Repeat(" history", 1000))...), 100000, 20, 256)
	if err != nil || larger.InputTokens <= r.InputTokens {
		t.Fatal(larger, err)
	}
	clipped, err := Reserve(context.Background(), raw, 10, 20, 256)
	if err != nil || clipped.InputTokens != 10 || !clipped.Valid(10) {
		t.Fatal(clipped, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = Reserve(ctx, raw, 100000, 20, 256); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	fallback, err := reserve(context.Background(), raw, 100000, 20, 256, func(string) (int, error) { return 0, errors.New("synthetic private detail") })
	if err != nil || fallback.Method != "maximum-input-fallback" || fallback.FallbackReason != "counting_failed" || !fallback.Valid(100000) {
		t.Fatal(fallback, err)
	}
	if _, err = Reserve(context.Background(), make([]byte, contracts.OrdinaryLimit+1), 100000, 20, 256); err == nil {
		t.Fatal("unbounded input")
	}
}
func TestTokenizerChunkCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	_, err := reserve(ctx, []byte(strings.Repeat("x", 8192)), 100000, 20, 256, func(s string) (int, error) { calls++; cancel(); return len(s), nil })
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal(calls, err)
	}
}
func BenchmarkReserve(b *testing.B) {
	for _, size := range []int{4096, 256 << 10, 4 << 20} {
		b.Run(strconv.Itoa(size)+"B", func(b *testing.B) {
			raw := []byte(strings.Repeat("text JSON tools words 世界 ", size/27+1))
			raw = raw[:min(size, len(raw))]
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			for b.Loop() {
				if _, err := Reserve(context.Background(), raw, 1000000, 20, 256); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestTokenizerConcurrent(t *testing.T) {
	for i := range 8 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			for range 10 {
				r, err := Reserve(context.Background(), []byte(`{"messages":[{"content":"hello 世界"}]}`), 32768, 20, 256)
				if err != nil || r.EstimatedInputTokens < 1 || !r.Valid(32768) {
					t.Fatal(r, err)
				}
			}
		})
	}
}
