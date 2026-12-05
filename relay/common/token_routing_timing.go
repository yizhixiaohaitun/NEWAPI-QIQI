package common

import (
	"io"
	"sync"
	"time"

	"github.com/tidwall/gjson"
)

// TokenRoutingTiming belongs to one upstream HTTP exchange of a custom Key.
// Its clock advances only inside client.Do and upstream body reads, never
// while the scanner is blocked delivering a frame or while billing runs.
type TokenRoutingTiming struct {
	mu                                       sync.Mutex
	dispatched, output, terminal, choiceDone bool
	elapsed, first, last                     time.Duration
	outputTokens                             int
	bodyJSON                                 []byte
	bodyOverLimit                            bool
}

func (t *TokenRoutingTiming) HeadersAfter(wait time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.dispatched = true
	t.elapsed = wait
}

// Bound the optional raw usage sample. Large or non-JSON bodies still get
// latency/stability without a guessed throughput, and their bytes are relayed unchanged.
const tokenRoutingUsageBodyLimit = 256 << 10

type tokenRoutingBody struct {
	io.ReadCloser
	timing      *TokenRoutingTiming
	captureJSON bool
}

func (t *TokenRoutingTiming) Wrap(body io.ReadCloser, captureJSON bool) io.ReadCloser {
	return &tokenRoutingBody{ReadCloser: body, timing: t, captureJSON: captureJSON}
}

func (b *tokenRoutingBody) Read(p []byte) (int, error) {
	start := time.Now()
	n, err := b.ReadCloser.Read(p)
	wait := time.Since(start)
	t := b.timing
	t.mu.Lock()
	defer t.mu.Unlock()
	t.elapsed += wait
	if b.captureJSON && !t.bodyOverLimit && n > 0 {
		if len(t.bodyJSON)+n > tokenRoutingUsageBodyLimit {
			t.bodyJSON, t.bodyOverLimit = nil, true
		} else {
			t.bodyJSON = append(t.bodyJSON, p[:n]...)
		}
	}
	return n, err
}

// These fields are provider-reported output counts, not the estimate used by
// settlement when a provider omits usage. Streaming counts are cumulative.
func tokenRoutingOutputTokens(frame gjson.Result) int {
	for _, path := range [...]string{
		"usage.completion_tokens", "usage.output_tokens", "response.usage.output_tokens",
		"message.usage.output_tokens", "usageMetadata.candidatesTokenCount",
	} {
		if v := frame.Get(path); v.Type == gjson.Number && v.Int() > 0 {
			return int(v.Int())
		}
	}
	return 0
}

// ObserveStreamFrame runs on the upstream reader, before downstream delivery.
// A header, role, heartbeat, usage update or terminal marker is not output.
func (t *TokenRoutingTiming) ObserveStreamFrame(data, event string) {
	if t == nil {
		return
	}
	frame := gjson.Parse(data)
	output, terminal, choiceDone := tokenRoutingFrameProgress(frame, event)
	terminal = terminal || data == "[DONE]"
	tokens := tokenRoutingOutputTokens(frame)
	if !output && !terminal && !choiceDone && tokens == 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if tokens > t.outputTokens {
		t.outputTokens = tokens
	}
	if output && !t.terminal {
		if !t.output {
			t.first = t.elapsed
		}
		t.last, t.output, t.choiceDone = t.elapsed, true, false
	}
	t.terminal = t.terminal || terminal
	t.choiceDone = t.choiceDone || choiceDone
}

func tokenRoutingFrameProgress(root gjson.Result, event string) (output, terminal, choiceDone bool) {
	kind := root.Get("type").Str
	if kind == "" {
		kind = event
	}
	switch kind {
	case "response.output_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta",
		"response.function_call_arguments.delta", "response.refusal.delta", "response.audio_transcript.delta", "response.audio.delta":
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
		output = output || c.Get("text").Str != "" || d.Get("content").Str != "" || d.Get("reasoning_content").Str != "" ||
			d.Get("reasoning").Str != "" || d.Get("refusal").Str != "" || d.Get("audio.data").Str != "" ||
			d.Get("function_call.name").Str != "" || d.Get("function_call.arguments").Str != ""
		d.Get("tool_calls").ForEach(func(_, tool gjson.Result) bool {
			output = output || tool.Get("function.name").Str != "" || tool.Get("function.arguments").Str != ""
			return !output
		})
		choiceDone = choiceDone || c.Get("finish_reason").Str != ""
		return true
	})
	root.Get("candidates").ForEach(func(_, c gjson.Result) bool {
		choiceDone = choiceDone || c.Get("finishReason").Str != ""
		c.Get("content.parts").ForEach(func(_, p gjson.Result) bool {
			output = output || p.Get("text").Str != "" || p.Get("functionCall.name").Str != "" || p.Get("inlineData.data").Str != ""
			return !output
		})
		return true
	})
	return
}

type TokenRoutingTimingResult struct {
	Dispatched, Output, Terminal bool
	FirstWait                    time.Duration
	OutputTokensPerSecond        float64
}

func (t *TokenRoutingTiming) Result(stream bool) TokenRoutingTimingResult {
	if t == nil {
		return TokenRoutingTimingResult{}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	r := TokenRoutingTimingResult{Dispatched: t.dispatched, Output: t.output, Terminal: t.terminal || t.choiceDone}
	if !t.dispatched {
		return r
	}
	var generation time.Duration
	var tokens int
	if stream {
		if !t.output {
			return r
		}
		r.FirstWait, generation, tokens = t.first, t.last-t.first, t.outputTokens
	} else {
		r.FirstWait, generation = t.elapsed, t.elapsed
		if gjson.ValidBytes(t.bodyJSON) {
			tokens = tokenRoutingOutputTokens(gjson.ParseBytes(t.bodyJSON))
		}
	}
	// A burst buffered into one read does not reliably measure generation speed.
	if generation >= time.Millisecond && tokens > 0 {
		r.OutputTokensPerSecond = float64(tokens) / generation.Seconds()
	}
	return r
}
