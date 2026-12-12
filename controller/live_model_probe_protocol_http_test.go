package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayLiveProbeClaudeBlocksBeforeMessageStart(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	bad := f.addUpstream(101, constant.ChannelTypeAnthropic, liveProbeClaudeStream("discarded Claude text", 1400, 600, 0))
	good := f.addUpstream(102, constant.ChannelTypeAnthropic, liveProbeClaudeStream("delivered Claude text", 8, 0, 0))
	status, response := f.request("/v1/messages", "{"+liveHTTPPrompt+`,"stream":true,"max_tokens":128}`, "claude-start", types.RelayFormatClaude)
	require.Equal(t, http.StatusOK, status, response)
	assert.Contains(t, response, "delivered Claude text")
	assert.NotContains(t, response, "discarded Claude text")
	assert.NotContains(t, response, `"input_tokens":1400`)
	assert.EqualValues(t, 1, bad.Load())
	assert.EqualValues(t, 1, good.Load())
	assert.True(t, f.report("claude-start", "retried", 2000).IsStream)
	assert.Equal(t, 102, f.consumption("claude-start").ChannelId)
	f.assertBalance(8)
}

func TestRelayLiveProbeClaudeToChatReplacementResetsCompletion(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	bad := f.addUpstream(101, constant.ChannelTypeAnthropic, liveProbeClaudeStream("discarded Claude text", 1400, 600, 0))
	good := f.addUpstream(102, constant.ChannelTypeOpenAI, liveProbeUpstreamChatSSE(t, true,
		liveProbeChatChunk("chat-backup", `"choices":[{"index":0,"delta":{"role":"assistant"}}]`),
		liveProbeChatChunk("chat-backup", `"choices":[{"index":0,"delta":{"content":"delivered Chat replacement"}}]`),
		liveProbeChatChunk("chat-backup", `"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]`),
		liveProbeChatUsageChunk("chat-backup", 8, 50),
	))
	// The rejected native attempt never sees message_stop. The replacement
	// uses the existing Chat handler and must not inherit that missing stop.
	const requestID = "native-claude-to-chat-replacement"
	status, response := f.request("/v1/messages", "{"+liveHTTPPrompt+`,"stream":true,"max_tokens":128}`, requestID, types.RelayFormatClaude)
	require.Equal(t, http.StatusOK, status, response)
	assert.Contains(t, response, "delivered Chat replacement")
	assert.NotContains(t, response, "discarded Claude text")
	assert.EqualValues(t, 1, bad.Load())
	assert.EqualValues(t, 1, good.Load())
	f.report(requestID, "retried", 2000)
	assert.Equal(t, 102, f.consumption(requestID).ChannelId)
	f.assertBalance(8)
}

func TestRelayLiveProbeClaudeHedgeDiscardsUncommittedPreamble(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	common.RetryTimes = 1
	// The primary must finish in the private hedge writer, then the
	// controller can select a replacement before any output is published.
	require.NoError(t, operation_setting.SetChannelRetryPolicy(`[{"stream_hedge":{"delay_ms":10000}}]`))
	t.Cleanup(func() {
		require.NoError(t, operation_setting.SetChannelRetryPolicy(operation_setting.DefaultChannelRetryPolicy))
	})
	bad := f.addUpstream(101, constant.ChannelTypeAnthropic, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: "+`{"type":"message_start","message":{"id":"discard-this-preamble","model":%q,"role":"assistant","content":[],"type":"message","usage":{"input_tokens":5,"output_tokens":0}}}`+"\n\n", liveHTTPModel)
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "data: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":2000,"output_tokens":0}}`+"\n\n")
		_, _ = io.WriteString(w, "data: "+`{"type":"message_stop"}`+"\n\n")
	})
	good := f.addUpstream(102, constant.ChannelTypeAnthropic, liveProbeClaudeStream("visible replacement after private preamble", 8, 0, 0))
	const requestID = "live-probe-private-hedge-preamble"
	status, response := f.request("/v1/messages", "{"+liveHTTPPrompt+`,"stream":true,"max_tokens":128}`, requestID, types.RelayFormatClaude)
	require.Equal(t, http.StatusOK, status, response)
	assert.Contains(t, response, "visible replacement after private preamble")
	assert.NotContains(t, response, "discard-this-preamble")
	assert.EqualValues(t, 1, bad.Load())
	assert.EqualValues(t, 1, good.Load())
	f.report(requestID, "retried", 2000)
	assert.Equal(t, 102, f.consumption(requestID).ChannelId)
	f.assertBalance(8)
}

func TestRelayLiveProbeClaudeHedgeWinnerDoesNotReplay(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	common.RetryTimes = 1
	require.NoError(t, operation_setting.SetChannelRetryPolicy(`[{"stream_hedge":{"delay_ms":10}}]`))
	t.Cleanup(func() {
		require.NoError(t, operation_setting.SetChannelRetryPolicy(operation_setting.DefaultChannelRetryPolicy))
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	backupStarted := make(chan struct{})
	backupCanceled := make(chan struct{})
	good := f.addUpstream(101, constant.ChannelTypeAnthropic, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-backupStarted:
		case <-r.Context().Done():
			return
		case <-ctx.Done():
			return
		}
		liveProbeClaudeStream("visible hedge winner", 5, 0, 2000)(w, r)
	})
	backup := f.addUpstream(102, constant.ChannelTypeAnthropic, func(_ http.ResponseWriter, r *http.Request) {
		// With an unread HTTP/1 request body, net/http does not start its
		// background connection read that observes client cancellation.
		_, _ = io.Copy(io.Discard, r.Body)
		close(backupStarted)
		select {
		case <-r.Context().Done():
			close(backupCanceled)
		case <-ctx.Done():
		}
	})
	third := f.addUpstream(103, constant.ChannelTypeAnthropic, liveProbeClaudeStream("must not replay", 8, 0, 0))
	const requestID = "live-probe-committed-hedge"
	status, response := f.request("/v1/messages", "{"+liveHTTPPrompt+`,"stream":true,"max_tokens":128}`, requestID, types.RelayFormatClaude)
	require.Equal(t, http.StatusOK, status, response)
	assert.Contains(t, response, "visible hedge winner")
	assert.Contains(t, response, "event: message_stop")
	assert.NotContains(t, response, "must not replay")
	assert.EqualValues(t, 1, good.Load())
	assert.EqualValues(t, 1, backup.Load())
	assert.Zero(t, third.Load())
	select {
	case <-backupCanceled:
	case <-ctx.Done():
		t.Fatal("canceled hedge backup did not exit")
	}
	report := f.report(requestID, "stream_rewritten", 2000)
	usage := liveProbeSSEUsage(response, "usage")
	assert.EqualValues(t, *report.ExpectedTokens, usage.Get("input_tokens").Int())
	log := f.consumption(requestID)
	assert.Equal(t, 101, log.ChannelId)
	assert.Equal(t, *report.ExpectedTokens, log.PromptTokens)
	f.assertBalance(log.Quota)
}

func TestRelayLiveProbeClaudeMessageDeltaCapsSeparateBuckets(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	f.addUpstream(101, constant.ChannelTypeAnthropic, liveProbeClaudeStream("visible Claude text", 5, 0, 2000))
	status, response := f.request("/v1/messages", "{"+liveHTTPPrompt+`,"stream":true,"max_tokens":128}`, "claude-delta", types.RelayFormatClaude)
	require.Equal(t, http.StatusOK, status, response)
	assert.Contains(t, response, "visible Claude text")
	report := f.report("claude-delta", "stream_rewritten", 2000)
	usage := liveProbeSSEUsage(response, "usage")
	require.True(t, usage.Exists(), response)
	assert.EqualValues(t, *report.ExpectedTokens, usage.Get("input_tokens").Int()+usage.Get("cache_read_input_tokens").Int()+usage.Get("cache_creation_input_tokens").Int())
	assert.EqualValues(t, 50, usage.Get("output_tokens").Int())
	log := f.consumption("claude-delta")
	assert.Equal(t, *report.ExpectedTokens, log.PromptTokens)
	f.assertBalance(*report.ExpectedTokens)
}

func liveProbeClaudeStream(text string, startInput, startCache, finalInput int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: "+`{"type":"message_start","message":{"id":"msg_live","model":%q,"role":"assistant","content":[],"type":"message","usage":{"input_tokens":%d,"cache_read_input_tokens":%d,"output_tokens":0}}}`+"\n\n", liveHTTPModel, startInput, startCache)
		_, _ = io.WriteString(w, "data: "+`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`+"\n\n")
		_, _ = fmt.Fprintf(w, "data: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`+"\n\n", text)
		w.(http.Flusher).Flush()
		_, _ = io.WriteString(w, "data: "+`{"type":"content_block_stop","index":0}`+"\n\n")
		if finalInput > 0 {
			_, _ = fmt.Fprintf(w, "data: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":%d,"output_tokens":50}}`+"\n\n", finalInput)
		} else {
			_, _ = io.WriteString(w, "data: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":50}}`+"\n\n")
		}
		_, _ = io.WriteString(w, "data: "+`{"type":"message_stop"}`+"\n\n")
	}
}

func TestRelayLiveProbeResponsesAndConvertedChatCapFinalUsage(t *testing.T) {
	for _, tt := range []struct {
		name, path, body, usagePath, inputField string
		format                                  types.RelayFormat
	}{
		{"native responses", "/v1/responses", `{"model":"` + liveHTTPModel + `","input":"hello probe","stream":true}`, "response.usage", "input_tokens", types.RelayFormatOpenAIResponses},
		{"responses to chat", liveHTTPChatPath, "{" + liveHTTPPrompt + `,"stream":true,"stream_options":{"include_usage":true}}`, "usage", "prompt_tokens", types.RelayFormatOpenAI},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			model_setting.GetGlobalSettings().AutoChatToResponsesEnabled = true
			f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/responses" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: "+`{"type":"response.output_text.delta","item_id":"msg_live","output_index":0,"content_index":0,"delta":"visible Responses text"}`+"\n\n")
				w.(http.Flusher).Flush()
				_, _ = fmt.Fprintf(w, "data: "+`{"type":"response.completed","response":{"id":"resp_live","object":"response","model":%q,"status":"completed","output":[{"id":"msg_live","type":"message","role":"assistant","content":[{"type":"output_text","text":"visible Responses text"}]}],"usage":{"input_tokens":2000,"output_tokens":50,"total_tokens":2050,"input_tokens_details":{"cached_tokens":1600}}}}`+"\n\n", liveHTTPModel)
			})
			status, response := f.request(tt.path, tt.body, "responses-usage", tt.format)
			require.Equal(t, http.StatusOK, status, response)
			assert.Contains(t, response, "visible Responses text")
			report := f.report("responses-usage", "stream_rewritten", 2000)
			usage := liveProbeSSEUsage(response, tt.usagePath)
			require.True(t, usage.Exists(), response)
			expected := *report.ExpectedTokens
			assert.EqualValues(t, expected, usage.Get(tt.inputField).Int())
			assert.EqualValues(t, expected+50, usage.Get("total_tokens").Int())
			assert.Equal(t, expected, f.consumption("responses-usage").PromptTokens)
			f.assertBalance(expected)
		})
	}
}
