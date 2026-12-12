package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const liveProbeChatStreamRequest = "{" + liveHTTPPrompt + `,"stream":true,"stream_options":{"include_usage":true}}`

func liveProbeChatChunk(id, payload string) string {
	return fmt.Sprintf(`{"id":%q,"object":"chat.completion.chunk","created":1,"model":%q,%s}`, id, liveHTTPModel, payload)
}

func liveProbeChatUsageChunk(id string, input, output int) string {
	return liveProbeChatChunk(id, fmt.Sprintf(`"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}`, input, output, input+output))
}

// Verify the outbound Chat request and honor include_usage as a Chat upstream would.
func liveProbeUpstreamChatSSE(t *testing.T, wantUsage bool, frames ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || r.URL.Path != liveHTTPChatPath ||
			!gjson.GetBytes(body, "stream").Bool() || gjson.GetBytes(body, "model").String() != liveHTTPModel ||
			gjson.GetBytes(body, "messages.0.content").String() != "hello probe" {
			http.Error(w, "expected converted streaming Chat request", http.StatusBadRequest)
			return
		}
		includeUsage := gjson.GetBytes(body, "stream_options.include_usage").Type == gjson.True
		assert.Equal(t, wantUsage, includeUsage, "outbound stream_options.include_usage")
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range frames {
			if !includeUsage && gjson.Get(frame, "usage").IsObject() {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
			w.(http.Flusher).Flush()
		}
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}
}

func TestRelayLiveProbeChatBridgeUsage(t *testing.T) {
	for _, client := range []struct {
		name, path, body, usagePath, inputKey, outputKey string
		format                                           types.RelayFormat
	}{
		{"Claude", "/v1/messages", "{" + liveHTTPPrompt + `,"stream":true,"max_tokens":128}`, "usage", "input_tokens", "output_tokens", types.RelayFormatClaude},
		{"Gemini", "/v1beta/models/" + liveHTTPModel + ":streamGenerateContent", `{"contents":[{"role":"user","parts":[{"text":"hello probe"}]}]}`, "usageMetadata", "promptTokenCount", "candidatesTokenCount", types.RelayFormatGemini},
	} {
		t.Run(client.name, func(t *testing.T) {
			for _, tt := range []struct {
				name, action string
				enforce      bool
				usageFirst   bool
			}{
				{"final_usage", "stream_rewritten", true, false},
				{"usage_only_first", "retried", true, true},
				{"alert_only", "alert_only", false, false},
			} {
				t.Run(tt.name, func(t *testing.T) {
					f := newLiveProbeHTTPFixture(t, tt.enforce)
					const primaryID, backupID, requestID = "chatcmpl-primary", "chatcmpl-backup", "chat-live-bridge"
					const reported, output, backupInput = 2000, 50, 8
					primaryFrames := []string{liveProbeChatUsageChunk(primaryID, reported, output)}
					const reportedCached = 1600
					if !tt.usageFirst {
						primaryFrames = []string{
							liveProbeChatChunk(primaryID, `"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}],"usage":null`),
							liveProbeChatChunk(primaryID, `"choices":[{"index":0,"delta":{"content":"primary text"},"finish_reason":null}],"usage":null`),
							liveProbeChatChunk(primaryID, `"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":null`),
							liveProbeChatChunk(primaryID, fmt.Sprintf(`"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d}}`, reported, output, reported+output, reportedCached)),
						}
					}
					primary := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeUpstreamChatSSE(t, true, primaryFrames...))
					backup := f.addUpstream(102, constant.ChannelTypeOpenAI, liveProbeUpstreamChatSSE(t, true,
						liveProbeChatChunk(backupID, `"choices":[{"index":0,"delta":{"role":"assistant"}}]`),
						liveProbeChatChunk(backupID, `"choices":[{"index":0,"delta":{"content":"backup text"}}]`),
						liveProbeChatChunk(backupID, `"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]`),
						liveProbeChatUsageChunk(backupID, backupInput, output),
					))

					checked := service.LiveModelProbeTotalChecked()
					status, response := f.request(client.path, client.body, requestID, client.format)
					require.Equal(t, http.StatusOK, status, response)
					usage := liveProbeSSEUsage(response, client.usagePath)
					log := f.consumption(requestID)
					t.Logf("http=%d calls=%d/%d checked=%d client=%s log channel/input/output/quota=%d/%d/%d/%d", status, primary.Load(), backup.Load(), service.LiveModelProbeTotalChecked()-checked, usage.Raw, log.ChannelId, log.PromptTokens, log.CompletionTokens, log.Quota)
					assert.EqualValues(t, 1, primary.Load())
					if tt.usageFirst {
						assert.EqualValues(t, 1, backup.Load())
						assert.Contains(t, response, "backup text")
						assert.NotContains(t, response, primaryID)
						assert.Equal(t, 102, log.ChannelId)
						assert.EqualValues(t, 2, service.LiveModelProbeTotalChecked()-checked)
					} else {
						assert.Zero(t, backup.Load())
						assert.Contains(t, response, "primary text")
						assert.Equal(t, 101, log.ChannelId)
						assert.EqualValues(t, 1, service.LiveModelProbeTotalChecked()-checked)
					}
					report := f.report(requestID, tt.action, reported)
					assert.True(t, report.IsStream)
					want := reported
					switch tt.action {
					case "retried":
						want = backupInput
					case "stream_rewritten":
						want = *report.ExpectedTokens
						require.NotNil(t, report.RewrittenTokens)
						assert.Equal(t, want, *report.RewrittenTokens)
					}
					require.True(t, usage.IsObject(), response)
					assert.EqualValues(t, output, usage.Get(client.outputKey).Int(), response)
					wantCached := 0
					if !tt.usageFirst {
						wantCached = min(want, reportedCached)
					}
					if client.format == types.RelayFormatClaude {
						// Claude's input field excludes both independently reported cache buckets.
						assert.EqualValues(t, wantCached, usage.Get("cache_read_input_tokens").Int(), response)
						totalInput := usage.Get(client.inputKey).Int() + usage.Get("cache_read_input_tokens").Int() + usage.Get("cache_creation_input_tokens").Int()
						assert.EqualValues(t, want, totalInput, response)
						assert.Equal(t, 1, strings.Count(response, "event: message_start\n"), response)
						assert.Equal(t, 1, strings.Count(response, "event: message_stop\n"), response)
					} else {
						assert.EqualValues(t, want, usage.Get(client.inputKey).Int(), response)
						assert.EqualValues(t, wantCached, usage.Get("cachedContentTokenCount").Int(), response)
						assert.EqualValues(t, want+output, usage.Get("totalTokenCount").Int(), response)
						assert.Equal(t, "STOP", liveProbeSSEUsage(response, "candidates.0.finishReason").String(), response)
					}
					assert.Equal(t, want, log.PromptTokens)
					assert.Equal(t, output, log.CompletionTokens)
					assert.Equal(t, want, log.Quota)
					f.assertBalance(want)
				})
			}
		})
	}
}

func TestRelayLiveProbeChatAuditThenUsage(t *testing.T) {
	for _, withContent := range []bool{true, false} {
		t.Run(fmt.Sprintf("content=%t", withContent), func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			const audit = `{"choices":[], "prompt_filter_results":[{"prompt_index":0,"content_filter_results":{"hate":{"filtered":false,"severity":"safe"}},"provider_id":9007199254740993}]}`
			const id, requestID, text = "chatcmpl-audit", "audit-chat-usage", "text after audit"
			frames := []string{audit, liveProbeChatChunk(id, `"choices":[{"index":0,"delta":{"role":"assistant","content":""}}]`)}
			if withContent {
				frames = append(frames, liveProbeChatChunk(id, `"choices":[{"index":0,"delta":{"content":"`+text+`"}}]`))
			}
			const reported = 2000
			frames = append(frames, liveProbeChatUsageChunk(id, reported, 50))
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeUpstreamChatSSE(t, true, frames...))
			backup := f.addUpstream(102, constant.ChannelTypeOpenAI, liveProbeChatStream("unexpected replay", 8, 0))
			require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Update("setting", `{"force_format":true}`).Error)
			status, response := f.request(liveHTTPChatPath, liveProbeChatStreamRequest, requestID, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, response)
			assert.Equal(t, 1, strings.Count(response, "data: "+audit+"\n\n"), response)
			assert.Equal(t, 1, strings.Count(response, `"prompt_filter_results"`), response)
			assert.EqualValues(t, 1, primary.Load())
			assert.Zero(t, backup.Load())
			assert.Equal(t, 1, strings.Count(response, "data: [DONE]"), response)
			if withContent {
				require.Contains(t, response, text)
				assert.Less(t, strings.Index(response, audit), strings.Index(response, text), response)
			} else {
				assert.NotContains(t, response, text)
			}
			usage := liveProbeSSEUsage(response, "usage")
			require.True(t, usage.IsObject(), response)
			log := f.consumption(requestID)
			t.Logf("http=%d audit=unchanged calls=%d/%d client input=%d log input/quota=%d/%d", status, primary.Load(), backup.Load(), usage.Get("prompt_tokens").Int(), log.PromptTokens, log.Quota)
			action, want := "alert_only", reported
			if withContent {
				action = "stream_rewritten"
			}
			report := f.report(requestID, action, reported)
			if withContent {
				want = *report.ExpectedTokens
				require.NotNil(t, report.RewrittenTokens)
				assert.Equal(t, want, *report.RewrittenTokens)
				assert.Less(t, strings.Index(response, text), strings.Index(response, usage.Raw), response)
			} else {
				assert.Nil(t, report.RewrittenTokens)
			}
			assert.EqualValues(t, want, usage.Get("prompt_tokens").Int())
			assert.EqualValues(t, 50, usage.Get("completion_tokens").Int())
			assert.EqualValues(t, want+50, usage.Get("total_tokens").Int())
			assert.Equal(t, want, log.PromptTokens)
			assert.Equal(t, want, log.Quota)
			f.assertBalance(want)
		})
	}
}

func TestRelayLiveProbeChatJSONAliasUsage(t *testing.T) {
	for _, enforce := range []bool{true, false} {
		t.Run(fmt.Sprintf("enforce=%t", enforce), func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, enforce)
			require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"`+liveHTTPModel+`":1}`))
			const requestID = "chat-usage-alias"
			const upstreamUsage = `{"input_tokens":120,"output_tokens":30}`
			const responseBody = `{"id":"chatcmpl-alias","object":"chat.completion","model":"` + liveHTTPModel + `","choices":[{"index":0,"message":{"role":"assistant","content":"alias usage answer"},"finish_reason":"stop"}],"usage":` + upstreamUsage + `}`
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, responseBody)
			})
			request := "{" + liveHTTPPrompt + "}"
			if enforce {
				// A long prompt makes 120 input tokens unexceptional even with enforcement on.
				request = fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":%q}]}`, liveHTTPModel, strings.Repeat("word ", 120))
			}
			before := service.LiveModelProbeTotalChecked()
			status, response := f.request(liveHTTPChatPath, request, requestID, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, response)
			log := f.consumption(requestID)
			t.Logf("http=%d client usage=%s log input/output/quota=%d/%d/%d", status, gjson.Get(response, "usage").Raw, log.PromptTokens, log.CompletionTokens, log.Quota)
			assert.EqualValues(t, 1, primary.Load())
			assert.EqualValues(t, 1, service.LiveModelProbeTotalChecked()-before)
			assert.Equal(t, responseBody, response, "unchanged upstream payload for normal and alert-only usage")
			assert.Equal(t, 120, log.PromptTokens)
			assert.Equal(t, 30, log.CompletionTokens)
			assert.Equal(t, 150, log.Quota)
			f.assertBalance(150)
			if enforce {
				var reports int64
				require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Count(&reports).Error)
				assert.Zero(t, reports)
			} else {
				assert.False(t, f.report(requestID, "alert_only", 120).IsStream)
			}
		})
	}
}

func TestRelayLiveProbeChatWithGenericStreamRetryDisabled(t *testing.T) {
	for _, tt := range []struct{ name, delta, marker string }{
		{name: "role_then_usage"},
		{name: "text_then_usage", delta: `{"content":"real content"}`, marker: "real content"},
		{name: "tool_then_usage", delta: `{"tool_calls":[{"index":0,"id":"call_local","type":"function","function":{"name":"count_inventory","arguments":"{}"}}]}`, marker: "count_inventory"},
		{name: "ordinary_sse_error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			qiqi := operation_setting.GetQiqiSetting()
			old := qiqi.ResponsesStreamErrorRetryEnabled
			qiqi.ResponsesStreamErrorRetryEnabled = false
			t.Cleanup(func() { qiqi.ResponsesStreamErrorRetryEnabled = old })
			const id, requestID, reported = "chatcmpl-role-first", "chat-buffer-without-generic-retry", 2000
			role := liveProbeChatChunk(id, `"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]`)
			frames := []string{role}
			if tt.delta != "" {
				frames = append(frames, liveProbeChatChunk(id, `"choices":[{"index":0,"delta":`+tt.delta+`,"finish_reason":null}]`))
			}
			if tt.name == "ordinary_sse_error" {
				common.RetryTimes = 1 // A mistakenly re-enabled generic retry would call the backup.
				frames = append(frames, `{"error":{"code":"429","type":"rate_limit_error","message":"local ordinary SSE failure"}}`)
			} else {
				frames = append(frames, liveProbeChatUsageChunk(id, reported, 50))
			}
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeUpstreamChatSSE(t, true, frames...))
			backup := f.addUpstream(102, constant.ChannelTypeOpenAI, liveProbeChatStream("probe-selected backup", 8, 0))
			status, response := f.request(liveHTTPChatPath, liveProbeChatStreamRequest, requestID, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, response)
			assert.EqualValues(t, 1, primary.Load())
			t.Logf("http=%d calls=%d/%d body=%s", status, primary.Load(), backup.Load(), response)
			if tt.name == "ordinary_sse_error" {
				assert.Zero(t, backup.Load())
				assert.Contains(t, response, role)
				assert.Contains(t, response, "local ordinary SSE failure")
				var reports int64
				require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Count(&reports).Error)
				assert.Zero(t, reports)
				return
			}
			var want, channel int
			if tt.marker == "" {
				assert.EqualValues(t, 1, backup.Load())
				assert.Contains(t, response, "probe-selected backup")
				assert.NotContains(t, response, id)
				f.report(requestID, "retried", reported)
				want, channel = 8, 102
			} else {
				assert.Zero(t, backup.Load())
				assert.Contains(t, response, tt.marker)
				assert.Equal(t, 1, strings.Count(response, "data: "+role+"\n\n"), response)
				assert.Less(t, strings.Index(response, role), strings.Index(response, tt.marker), response)
				report := f.report(requestID, "stream_rewritten", reported)
				want, channel = *report.ExpectedTokens, 101
			}
			assert.EqualValues(t, want, liveProbeSSEUsage(response, "usage.prompt_tokens").Int())
			log := f.consumption(requestID)
			assert.Equal(t, channel, log.ChannelId)
			assert.Equal(t, want, log.PromptTokens)
			assert.Equal(t, want, log.Quota)
			f.assertBalance(want)
		})
	}
}
