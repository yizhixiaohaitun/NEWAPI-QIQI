package common

import (
	"io"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/tidwall/gjson"
)

// AdaptiveTiming is owned by one attempt or hedge lane. Only the time spent
// waiting for this upstream's headers or reading its body advances the clock.
// In particular, a blocked downstream writer, local billing, and another
// channel's retry time cannot turn a smooth answer into a stalled one.
type AdaptiveTiming struct {
	mu                                                          sync.Mutex
	elapsed, first, last, gap, end                              time.Duration
	stalls                                                      int
	dispatched, output, finished, choiceFinished, reading, idle bool
}

func (t *AdaptiveTiming) HeadersAfter(wait time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.dispatched = true
	t.elapsed += wait
}

type adaptiveBody struct {
	io.ReadCloser
	timing *AdaptiveTiming
}

func (t *AdaptiveTiming) Wrap(r io.ReadCloser) io.ReadCloser {
	return &adaptiveBody{ReadCloser: r, timing: t}
}
func (r *adaptiveBody) Read(p []byte) (int, error) {
	t := r.timing
	t.mu.Lock()
	t.reading = true
	t.mu.Unlock()
	start := time.Now()
	n, err := r.ReadCloser.Read(p)
	wait := time.Since(start)
	t.mu.Lock()
	t.reading = false
	t.elapsed += wait
	t.mu.Unlock()
	return n, err
}

// A stream idle watchdog may also expire when the downstream writer is busy.
// Attribute it to the upstream only when the reader really was blocked there.
func (t *AdaptiveTiming) StreamIdleCutoff() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.idle = t.reading
}

// Never retain original content. Only semantic output advances the progress
// clock: connection headers, role frames, pings and usage cannot hide stalls.
func (t *AdaptiveTiming) StreamFrame(data, event string) {
	if t == nil {
		return
	}
	output, finish, choiceDone := false, data == "[DONE]", false
	if !finish {
		output, finish, choiceDone = adaptiveFrameProgress(data, event)
	}
	if !output && !finish && !choiceDone {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.finished {
		return
	}
	if output {
		if t.output {
			gap := t.elapsed - t.last
			t.gap = max(t.gap, gap)
			if gap >= constant.AdaptiveStreamStallThreshold {
				t.stalls++
			}
		} else {
			t.first = t.elapsed
		}
		t.output = true
		t.last = t.elapsed
		// A finish_reason for an earlier choice did not end the whole answer
		// if another choice just produced output.
		t.choiceFinished = false
	}
	if (finish || choiceDone) && !t.choiceFinished {
		t.end = t.elapsed
	}
	t.finished = finish
	t.choiceFinished = t.choiceFinished || choiceDone
}

func adaptiveFrameProgress(data, event string) (output, finish, choiceDone bool) {
	root := gjson.Parse(data)
	kind := root.Get("type").Str
	if kind == "" {
		kind = event
	}
	switch kind {
	case "response.output_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta", "response.function_call_arguments.delta", "response.refusal.delta", "response.audio_transcript.delta":
		return root.Get("delta").Str != "", false, false
	case "response.output_item.added":
		item := root.Get("item")
		return item.Get("type").Str == "function_call" && item.Get("name").Str != "", false, false
	case "content_block_delta":
		d := root.Get("delta")
		return d.Get("text").Str != "" || d.Get("thinking").Str != "" || d.Get("partial_json").Str != "", false, false
	case "content_block_start":
		b := root.Get("content_block")
		return b.Get("text").Str != "" || b.Get("thinking").Str != "" || (b.Get("type").Str == "tool_use" && b.Get("name").Str != ""), false, false
	case "message_stop", "response.completed", "response.done", "response.incomplete":
		return false, true, false
	}
	root.Get("choices").ForEach(func(_, c gjson.Result) bool {
		d := c.Get("delta")
		output = output || c.Get("text").Str != "" || d.Get("content").Str != "" || d.Get("reasoning_content").Str != "" || d.Get("refusal").Str != "" || d.Get("function_call.name").Str != "" || d.Get("function_call.arguments").Str != ""
		d.Get("tool_calls").ForEach(func(_, tool gjson.Result) bool {
			output = output || tool.Get("function.name").Str != "" || tool.Get("function.arguments").Str != ""
			return !output
		})
		choiceDone = choiceDone || c.Get("finish_reason").Str != ""
		return true
	})
	if output || choiceDone {
		return
	}
	root.Get("candidates").ForEach(func(_, c gjson.Result) bool {
		choiceDone = choiceDone || c.Get("finishReason").Str != ""
		c.Get("content.parts").ForEach(func(_, p gjson.Result) bool {
			output = output || p.Get("text").Str != "" || p.Get("functionCall.name").Str != ""
			return !output
		})
		return true
	})
	return
}

// Only call an EOF incomplete for a recognised, partially emitted protocol.
// Some compatible servers close normally after finish_reason, without [DONE].
func (t *AdaptiveTiming) Incomplete() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.output && !t.finished && !t.choiceFinished
}

type AdaptiveTimingResult struct {
	FirstWait, MaxGap time.Duration
	Stalls            int
	Output, Idle      bool
}

func (t *AdaptiveTiming) Result(stream, success bool) AdaptiveTimingResult {
	if t == nil {
		return AdaptiveTimingResult{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.dispatched {
		return AdaptiveTimingResult{}
	}
	result := AdaptiveTimingResult{Output: t.output, Idle: t.idle}
	if !stream || (!success && !t.output) {
		result.FirstWait = t.elapsed
		return result
	}
	if !t.output {
		return result
	}
	end := t.elapsed
	if t.finished || t.choiceFinished {
		end = t.end
	}
	tail := end - t.last
	result.FirstWait, result.MaxGap, result.Stalls = t.first, max(t.gap, tail), t.stalls
	if tail >= constant.AdaptiveStreamStallThreshold {
		result.Stalls++
	}
	return result
}
