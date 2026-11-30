package common

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdaptiveTimingOnlyUsefulUpstreamProgressResetsGap(t *testing.T) {
	const second = time.Second
	const delta = `{"choices":[{"delta":{"content":"a"}}]}`
	var timing AdaptiveTiming
	timing.HeadersAfter(second)
	timing.StreamFrame(`{"choices":[{"delta":{"role":"assistant"}}]}`, "")
	timing.elapsed += 2 * second // simulated upstream read waits; no wall clock sleeps
	timing.StreamFrame(delta, "")
	timing.elapsed += second
	timing.StreamFrame(`{"type":"ping"}`, "")
	timing.elapsed += second
	timing.StreamFrame(`{"choices":[{"delta":{}}]}`, "")
	timing.elapsed += second
	timing.StreamFrame(delta, "")
	require.True(t, timing.Incomplete())
	timing.StreamFrame(`{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "")
	require.False(t, timing.Incomplete(), "finish_reason followed by EOF is a valid compatible ending")
	timing.StreamFrame("[DONE]", "")
	result := timing.Result(true, true)
	assert.Equal(t, 3*second, result.FirstWait)
	assert.Equal(t, 3*second, result.MaxGap)
	assert.Equal(t, 1, result.Stalls)
	assert.True(t, result.Output)
	assert.False(t, result.Idle)
}

func TestAdaptiveTimingProgressAcrossTextAdapters(t *testing.T) {
	for _, tc := range []struct{ name, frame, event, end string }{
		{"responses", `{"delta":"x"}`, "response.output_text.delta", `{"type":"response.done"}`},
		{"reasoning", `{"type":"response.reasoning_summary_text.delta","delta":"x"}`, "", `{"type":"response.completed"}`},
		{"claude", `{"type":"content_block_delta","delta":{"text":"x"}}`, "", `{"type":"message_stop"}`},
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`, "", `{"candidates":[{"finishReason":"STOP"}]}`},
		{"tool", `{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{}"}}]}}]}`, "", "[DONE]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tm AdaptiveTiming
			tm.HeadersAfter(200 * time.Millisecond)
			for range 20 {
				tm.StreamFrame(tc.frame, tc.event)
				tm.elapsed += 500 * time.Millisecond
			}
			assert.True(t, tm.Incomplete())
			tm.StreamFrame(tc.end, "")
			assert.False(t, tm.Incomplete())
			result := tm.Result(true, true)
			assert.True(t, result.Output)
			assert.Equal(t, 200*time.Millisecond, result.FirstWait)
			assert.Equal(t, 500*time.Millisecond, result.MaxGap)
			assert.Zero(t, result.Stalls)
		})
	}
}

func TestAdaptiveTimingCountsSeparateStallsIncludingTerminalGap(t *testing.T) {
	const delta = `{"choices":[{"delta":{"content":"a"}}]}`
	for _, tc := range []struct {
		name string
		tail time.Duration
		want int
	}{
		{"single", time.Second, 1},
		{"repeated", 2 * time.Second, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var timing AdaptiveTiming
			timing.HeadersAfter(200 * time.Millisecond)
			timing.StreamFrame(delta, "")
			timing.elapsed += 2 * time.Second
			timing.StreamFrame(delta, "")
			timing.elapsed += tc.tail
			timing.StreamFrame(`{"choices":[{"finish_reason":"stop"}]}`, "")
			timing.elapsed += 10 * time.Second // time after semantic completion is not a stall
			timing.StreamFrame("[DONE]", "")
			result := timing.Result(true, true)
			assert.Equal(t, 200*time.Millisecond, result.FirstWait)
			assert.Equal(t, 2*time.Second, result.MaxGap)
			assert.Equal(t, tc.want, result.Stalls)
		})
	}
}

func TestAdaptiveTimingIdleCutoffRequiresBlockedRead(t *testing.T) {
	var tm AdaptiveTiming
	tm.HeadersAfter(4 * time.Second)
	tm.StreamIdleCutoff()
	result := tm.Result(true, false)
	assert.Equal(t, 4*time.Second, result.FirstWait)
	assert.False(t, result.Idle)
	tm.reading = true
	tm.StreamIdleCutoff()
	assert.True(t, tm.Result(true, false).Idle)
}
