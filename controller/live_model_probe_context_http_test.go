package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayLiveProbeContextExplicitText(t *testing.T) {
	user := strings.Repeat(" Note from the user about the migration plan.", 60)
	history := strings.Repeat(" Earlier analysis: this section explains the proposed migration and its tradeoffs.", 90)
	followup := strings.Repeat(" This is another block from the assistant's earlier answer.", 100)
	prompt := strings.Repeat("// Keep the existing input and add the missing line.\n", 35)
	prefix := strings.Repeat("// Context before the cursor.\n", 115)
	suffix := strings.Repeat("    return parsedResult, nil\n", 140)
	responsesBody := fmt.Sprintf(`{"model":%q,"input":[
		{"role":"user","content":[{"type":"input_text","text":%q}]},
		{"id":"msg_history","type":"message","status":"completed","role":"assistant","content":[
			{"type":"output_text","text":%q,"annotations":[]},
			{"type":"output_text","text":%q,"annotations":[]}
		]}
	]}`, liveHTTPModel, user, history, followup)
	responseFields := map[string]string{
		"input.0.content.0.text": user,
		"input.1.content.0.text": history,
		"input.1.content.1.text": followup,
	}

	for _, tt := range []struct {
		name, path, upstreamPath, body, usageKey string
		channelType                              int
		format                                   types.RelayFormat
		wireText                                 map[string]string
	}{
		{"responses", "/v1/responses", "/v1/responses", responsesBody, "input_tokens", constant.ChannelTypeOpenAI, types.RelayFormatOpenAIResponses, responseFields},
		{"compact", "/v1/responses/compact", "/v1/responses/compact", responsesBody, "input_tokens", constant.ChannelTypeOpenAI, types.RelayFormatOpenAIResponsesCompaction, responseFields},
		{"deepseek_completions", "/v1/completions", "/beta/completions", fmt.Sprintf(`{"model":%q,"prompt":%q,"suffix":%q}`, liveHTTPModel, prompt, suffix), "prompt_tokens", constant.ChannelTypeDeepSeek, types.RelayFormatOpenAI, map[string]string{"prompt": prompt, "suffix": suffix}},
		{"siliconflow_chat", liveHTTPChatPath, liveHTTPChatPath, fmt.Sprintf(`{"model":%q,"prefix":%q,"suffix":%q}`, liveHTTPModel, prefix, suffix), "prompt_tokens", constant.ChannelTypeSiliconFlow, types.RelayFormatOpenAI, map[string]string{"prefix": prefix, "suffix": suffix}},
	} {
		for _, countToken := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/CountToken=%t", tt.name, countToken), func(t *testing.T) {
				f := newLiveProbeHTTPFixture(t, true)
				constant.CountToken = countToken
				// The upstream's honest usage includes each explicit text field once.
				var honest int
				for _, text := range tt.wireText {
					honest += service.CountTextToken(text, liveHTTPModel)
				}
				var reported atomic.Int32
				reported.Store(int32(honest))
				calls := f.addUpstream(101, tt.channelType, func(w http.ResponseWriter, r *http.Request) {
					data, err := io.ReadAll(r.Body)
					if !assert.NoError(t, err) || !assert.Equal(t, tt.upstreamPath, r.URL.Path) {
						http.Error(w, "unexpected upstream request", http.StatusBadRequest)
						return
					}
					for path, want := range tt.wireText {
						assert.Equal(t, want, gjson.GetBytes(data, path).Str, "wire field %s", path)
					}
					if tt.channelType == constant.ChannelTypeSiliconFlow {
						assert.Equal(t, "user", gjson.GetBytes(data, "messages.0.role").Str)
						assert.Equal(t, `""`, gjson.GetBytes(data, "messages.0.content").Raw)
					}
					usage := int(reported.Load())
					w.Header().Set("Content-Type", "application/json")
					switch tt.format {
					case types.RelayFormatOpenAIResponses:
						_, _ = fmt.Fprintf(w, `{"id":"resp_context","object":"response","model":%q,"status":"completed","output":[],"usage":{"input_tokens":%d,"output_tokens":50,"total_tokens":%d}}`, liveHTTPModel, usage, usage+50)
					case types.RelayFormatOpenAIResponsesCompaction:
						_, _ = fmt.Fprintf(w, `{"id":"cmp_context","object":"response.compaction","output":[],"usage":{"input_tokens":%d,"output_tokens":50,"total_tokens":%d}}`, usage, usage+50)
					default:
						if tt.channelType == constant.ChannelTypeDeepSeek {
							_, _ = fmt.Fprintf(w, `{"id":"cmpl_context","object":"text_completion","model":%q,"choices":[{"index":0,"text":"fill","finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":50,"total_tokens":%d}}`, liveHTTPModel, usage, usage+50)
							return
						}
						liveProbeChatCompletion("fill", usage)(w, r)
					}
				})
				if tt.format == types.RelayFormatOpenAIResponsesCompaction {
					setLiveProbeContextRoutingModel(f, ratio_setting.WithCompactModelSuffix(liveHTTPModel))
				}

				checked := service.LiveModelProbeTotalChecked()
				status, response := f.request(tt.path, tt.body, "explicit-honest", tt.format)
				assert.Equal(t, http.StatusOK, status, "honest input=%d: %s", honest, response)
				if status == http.StatusOK {
					assert.EqualValues(t, honest, gjson.Get(response, "usage."+tt.usageKey).Int())
					log := f.consumption("explicit-honest")
					assert.Equal(t, honest, log.PromptTokens)
					assert.Equal(t, honest, log.Quota)
					f.assertBalance(honest)
				}
				var rows int64
				require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Where("request_id = ?", "explicit-honest").Count(&rows).Error)
				assert.Zero(t, rows, "explicit text is not a probe anomaly")

				high := honest * 2
				reported.Store(int32(high))
				status, response = f.request(tt.path, tt.body, "explicit-overreported", tt.format)
				require.Equal(t, http.StatusBadGateway, status, "overreported input=%d: %s", high, response)
				var report model.ModelProbeResult
				require.NoError(t, f.db.Where("request_id = ?", "explicit-overreported").Take(&report).Error)
				assert.Equal(t, "blocked", report.ActionTaken)
				require.NotNil(t, report.ExpectedTokens)
				assert.InDelta(t, honest, *report.ExpectedTokens, 32, "count visible text once, with room for framing")
				require.NotNil(t, report.ActualTokens)
				assert.Equal(t, high, *report.ActualTokens)
				assert.EqualValues(t, 2, calls.Load())
				assert.EqualValues(t, 2, service.LiveModelProbeTotalChecked()-checked)
				t.Logf("honest HTTP usage=%d, overreported=%d, probe estimate=%d action=%s", honest, high, *report.ExpectedTokens, report.ActionTaken)
			})
		}
	}
}

func TestRelayLiveProbeContextSonarDefaultSearch(t *testing.T) {
	for _, tt := range []struct {
		name, model, action string
		status              int
		stream, responses   bool
	}{
		{name: "chat", model: "sonar-pro", action: "media_alert_only", status: http.StatusOK},
		{name: "chat_stream", model: "sonar-pro", stream: true, action: "media_alert_only", status: http.StatusOK},
		{name: "responses", model: "sonar", responses: true, action: "media_alert_only", status: http.StatusOK},
		// This older model name contains "sonar", but is the non-search Chat model.
		{name: "legacy_text_chat", model: "llama-3-sonar-small-32k-chat", action: "blocked", status: http.StatusBadGateway},
	} {
		for _, countToken := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/CountToken=%t", tt.name, countToken), func(t *testing.T) {
				f := newLiveProbeHTTPFixture(t, true)
				constant.CountToken = countToken
				const actual = 2000
				path, upstreamPath, usageKey := liveHTTPChatPath, "/chat/completions", "prompt_tokens"
				format := types.RelayFormatOpenAI
				body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello probe"}],"stream":%t}`, tt.model, tt.stream)
				if tt.responses {
					path, upstreamPath, usageKey = "/v1/responses", "/v1/responses", "input_tokens"
					format = types.RelayFormatOpenAIResponses
					body = fmt.Sprintf(`{"model":%q,"input":"hello probe"}`, tt.model)
				}
				calls := f.addUpstream(101, constant.ChannelTypePerplexity, func(w http.ResponseWriter, r *http.Request) {
					data, err := io.ReadAll(r.Body)
					assert.NoError(t, err)
					assert.Equal(t, upstreamPath, r.URL.Path)
					assert.Equal(t, tt.model, gjson.GetBytes(data, "model").Str)
					assert.False(t, gjson.GetBytes(data, "web_search_options").Exists())
					assert.False(t, gjson.GetBytes(data, "search_mode").Exists())
					// No citation or other server-tool marker in this usage response.
					if tt.stream {
						assert.True(t, gjson.GetBytes(data, "stream").Bool())
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = fmt.Fprintf(w, "data: "+`{"id":"chat_context","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"content":"answer"}}]}`+"\n\n", tt.model)
						w.(http.Flusher).Flush()
						_, _ = fmt.Fprintf(w, "data: "+`{"id":"chat_context","object":"chat.completion.chunk","model":%q,"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":50,"total_tokens":%d}}`+"\n\ndata: [DONE]\n\n", tt.model, actual, actual+50)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if tt.responses {
						_, _ = fmt.Fprintf(w, `{"id":"resp_context","object":"response","model":%q,"status":"completed","output":[],"usage":{"input_tokens":%d,"output_tokens":50,"total_tokens":%d}}`, tt.model, actual, actual+50)
						return
					}
					_, _ = fmt.Fprintf(w, `{"id":"chat_context","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":50,"total_tokens":%d}}`, tt.model, actual, actual+50)
				})
				setLiveProbeContextRoutingModel(f, tt.model)

				const requestID = "default-search"
				status, response := f.request(path, body, requestID, format)
				assert.Equal(t, tt.status, status, response)
				var report model.ModelProbeResult
				require.NoError(t, f.db.Where("request_id = ?", requestID).Take(&report).Error)
				assert.Equal(t, tt.action, report.ActionTaken)
				require.NotNil(t, report.ActualTokens)
				assert.Equal(t, actual, *report.ActualTokens)
				assert.Nil(t, report.RewrittenTokens)
				assert.True(t, report.Notified)
				assert.Equal(t, tt.stream, report.IsStream)
				assert.EqualValues(t, 1, calls.Load())
				if tt.status == http.StatusOK && status == http.StatusOK {
					usage := gjson.Get(response, "usage")
					if tt.stream {
						assert.Contains(t, response, "answer")
						usage = liveProbeSSEUsage(response, "usage")
					}
					assert.EqualValues(t, actual, usage.Get(usageKey).Int())
					assert.EqualValues(t, actual+50, usage.Get("total_tokens").Int())
					log := f.consumption(requestID)
					assert.Equal(t, actual, log.PromptTokens)
					assert.Equal(t, actual, log.Quota)
					f.assertBalance(actual)
				}
				t.Logf("model=%s status=%d actual=%d action=%s notified=%t", tt.model, status, *report.ActualTokens, report.ActionTaken, report.Notified)
			})
		}
	}
}

func setLiveProbeContextRoutingModel(f *liveProbeHTTPFixture, modelName string) {
	f.t.Helper()
	require.NoError(f.t, f.db.Model(&model.Channel{Id: 101}).Update("models", modelName).Error)
	require.NoError(f.t, f.db.Model(&model.Ability{}).Where("channel_id = ?", 101).Update("model", modelName).Error)
	require.NoError(f.t, ratio_setting.UpdateModelRatioByJSONString(fmt.Sprintf(`{%q:1}`, modelName)))
	require.NoError(f.t, ratio_setting.UpdateCompletionRatioByJSONString(fmt.Sprintf(`{%q:0}`, modelName)))
}
