package common

import (
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTokenRoutingTimingStreamSeparatesOutputFromUsageAndLocalWait(t *testing.T) {
	timing := &TokenRoutingTiming{}
	timing.HeadersAfter(5 * time.Millisecond)
	timing.ObserveStreamFrame(`{"choices":[{"delta":{"role":"assistant"}}]}`, "")
	timing.ObserveStreamFrame(`{"type":"ping"}`, "")
	require.False(t, timing.Result(true).Output)

	// Advance only the transport clock. An SSE event header may supply the
	// type even when the JSON has no type field.
	timing.elapsed += 25 * time.Millisecond
	timing.ObserveStreamFrame(`{"delta":{"text":"first"}}`, "content_block_delta")
	time.Sleep(20 * time.Millisecond) // local delay while no upstream read is active
	timing.elapsed += 100 * time.Millisecond
	timing.ObserveStreamFrame(`{"type":"content_block_delta","delta":{"partial_json":"{}"}}`, "")
	timing.elapsed += 50 * time.Millisecond // trailing usage is not generation
	timing.ObserveStreamFrame(`{"type":"message_delta","usage":{"output_tokens":20}}`, "")
	timing.ObserveStreamFrame(`{"type":"message_stop"}`, "")

	sample := timing.Result(true)
	require.True(t, sample.Dispatched && sample.Output && sample.Terminal)
	require.Equal(t, 30*time.Millisecond, sample.FirstWait)
	require.InDelta(t, 200, sample.OutputTokensPerSecond, 0.001)
}

func TestTokenRoutingTimingNonStreamBoundsRawUsageWithoutChangingBody(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		wantTokenRate float64
	}{
		{"upstream usage", `{"usage":{"input_tokens":200,"output_tokens":20}}`, 200},
		{"incomplete JSON", `{"usage":{"output_tokens":20}`, 0},
		{"prompt only", `{"usage":{"prompt_tokens":20}}`, 0},
		{"oversized", `{"usage":{"completion_tokens":20},"content":"` + strings.Repeat("x", tokenRoutingUsageBodyLimit) + `"}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			timing := &TokenRoutingTiming{}
			timing.HeadersAfter(100 * time.Millisecond)
			body := timing.Wrap(io.NopCloser(strings.NewReader(tc.payload)), true)
			actual, err := io.ReadAll(body)
			require.NoError(t, err)
			require.NoError(t, body.Close())
			require.Equal(t, tc.payload, string(actual))
			// Use the same measured response interval rather than assuming
			// that reading from the fixture body always takes zero time.
			sample := timing.Result(false)
			require.InDelta(t, tc.wantTokenRate*0.1, sample.OutputTokensPerSecond*sample.FirstWait.Seconds(), 0.001)
		})
	}
}
