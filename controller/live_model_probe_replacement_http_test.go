package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayLiveProbeReplacementResponsesStream(t *testing.T) {
	const (
		path      = "/v1/responses"
		requestID = "replacement-responses"
		rejected  = "blocked primary text"
		visible   = "visible replacement text"
		reported  = 2000
		input     = 8
		output    = 4
		delta     = "event: response.output_text.delta\ndata: " +
			`{"type":"response.output_text.delta","item_id":"msg_local","output_index":0,"content_index":0,"delta":"` + visible + `"}` + "\n\n"
		failed = "event: response.failed\ndata: " +
			`{"type":"response.failed","response":{"id":"resp_backup","object":"response","status":"failed",` +
			`"error":{"type":"server_error","code":"server_error","message":"local replacement failed"}}}` + "\n\n"
	)
	completed := func(id, text string, tokens int) string {
		return fmt.Sprintf("event: response.completed\ndata: "+
			`{"type":"response.completed","response":{"id":%q,"object":"response","model":%q,"status":"completed",`+
			`"output":[{"id":"msg_local","type":"message","role":"assistant","content":[{"type":"output_text","text":%q}]}],`+
			`"usage":{"input_tokens":%d,"output_tokens":%d,"total_tokens":%d}}}`+"\n\n", id, liveHTTPModel, text, tokens, output, tokens+output)
	}
	for _, tt := range []struct {
		name, tail, terminal, action string
		shortBody                    bool
	}{
		{name: "failed_after_delta", tail: failed, terminal: "response.failed", action: "blocked"},
		{name: "eof_without_terminal_event", action: "blocked"},
		{name: "done_sentinel_without_responses_completion", tail: "data: [DONE]\n\n", action: "blocked"},
		{name: "incomplete_with_explicit_reason", tail: "event: response.incomplete\ndata: " +
			`{"type":"response.incomplete","response":{"id":"resp_backup","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}` + "\n\n",
			terminal: "response.incomplete", action: "blocked"},
		{name: "done_with_failed_status", tail: "event: response.done\ndata: " +
			`{"type":"response.done","response":{"id":"resp_backup","status":"failed"}}` + "\n\n",
			terminal: "response.done", action: "blocked"},
		{name: "truncated_http_body", shortBody: true, action: "blocked"},
		{name: "completed_then_eof", tail: completed("resp_backup", visible, input), terminal: "response.completed", action: "retried"},
		{name: "legacy_done_then_eof", tail: strings.ReplaceAll(completed("resp_backup", visible, input), "response.completed", "response.done"),
			terminal: "response.done", action: "retried"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				// Report anomalous usage before committing any primary output.
				_, _ = io.WriteString(w, completed("resp_primary", rejected, reported))
			})
			backup := f.addUpstream(102, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				if tt.shortBody {
					w.Header().Set("Content-Length", fmt.Sprint(len(delta)+1))
				}
				_, _ = io.WriteString(w, delta)
				w.(http.Flusher).Flush()
				_, _ = io.WriteString(w, tt.tail)
			})

			body := fmt.Sprintf(`{"model":%q,"input":"hello probe","stream":true}`, liveHTTPModel)
			status, response := f.request(path, body, requestID, types.RelayFormatOpenAIResponses)
			require.Equal(t, http.StatusOK, status, response)
			assert.Contains(t, response, visible)
			assert.NotContains(t, response, rejected)
			deltaIndex := strings.Index(response, "event: response.output_text.delta")
			require.NotEqual(t, -1, deltaIndex, response)
			if tt.terminal != "" {
				assert.Greater(t, strings.Index(response, "event: "+tt.terminal), deltaIndex, response)
			} else {
				assert.NotContains(t, response, "event: response.completed")
				assert.NotContains(t, response, "event: response.failed")
			}
			assert.EqualValues(t, 1, primary.Load())
			assert.EqualValues(t, 1, backup.Load())

			var reports []model.ModelProbeResult
			require.NoError(t, f.db.Where("request_id = ?", requestID).Find(&reports).Error)
			require.Len(t, reports, 1)
			report := reports[0]
			assert.Equal(t, "live", report.Source)
			assert.Equal(t, 101, report.ChannelId)
			assert.True(t, report.IsStream)
			assert.Equal(t, tt.action, report.ActionTaken)
			require.NotNil(t, report.ExpectedTokens)
			assert.Positive(t, *report.ExpectedTokens)
			require.NotNil(t, report.ActualTokens)
			assert.Equal(t, reported, *report.ActualTokens)
			assert.True(t, report.Notified)
			require.Len(t, f.notifications, 1)
			message := <-f.notifications
			if tt.action == "retried" {
				assert.Contains(t, message, "已拦截并自动切换其他渠道重试成功")
			} else {
				assert.Contains(t, message, "本次未从其他渠道取得成功响应")
				assert.NotContains(t, message, "重试成功")
			}

			log := f.consumption(requestID)
			assert.Equal(t, 102, log.ChannelId)
			assert.True(t, log.IsStream)
			if tt.action == "retried" {
				assert.EqualValues(t, input, liveProbeSSEUsage(response, "response.usage").Get("input_tokens").Int())
				assert.Equal(t, input, log.PromptTokens)
				assert.Equal(t, output, log.CompletionTokens)
				assert.Equal(t, input, log.Quota)
			} else {
				assert.Positive(t, log.CompletionTokens, "delivered partial output still settles")
			}
			f.assertBalance(log.Quota)
			t.Logf("http=%d action=%s notified=%t calls=%d/%d reports=%d estimate/reported=%d/%d billed input/output/quota=%d/%d/%d",
				status, report.ActionTaken, report.Notified, primary.Load(), backup.Load(), len(reports), *report.ExpectedTokens, *report.ActualTokens,
				log.PromptTokens, log.CompletionTokens, log.Quota)
		})
	}
}
