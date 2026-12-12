package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"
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

const (
	liveProbeFramesChatEstimate = 10
	liveProbeFramesOutput       = 50
	liveProbeFramesReported     = 2000
	liveProbeFramesCached       = 1600
	liveProbeFramesResponses    = "/v1/responses"
)

func newLiveProbeFramesFixture(t *testing.T, enforce bool) *liveProbeHTTPFixture {
	t.Helper()
	f := newLiveProbeHTTPFixture(t, enforce)
	// Make losing either upstream output or cached input visible in the bill.
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"`+liveHTTPModel+`":1}`))
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"`+liveHTTPModel+`":0.5}`))
	return f
}

func liveProbeFrameUsages(body, path string) []string {
	var usages []string
	for _, line := range strings.Split(body, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if usage := gjson.Get(data, path); usage.IsObject() {
				usages = append(usages, usage.Raw)
			}
		}
	}
	return usages
}

func (f *liveProbeHTTPFixture) assertFrameAccounting(requestID, action string, stream bool, estimate, original, input, cached int) {
	t := f.t
	t.Helper()
	quota := input - cached/2 + liveProbeFramesOutput // Round half a quota unit up.
	log := f.consumption(requestID)
	t.Logf("log channel/input/output/cache/quota=%d/%d/%d/%d/%d; want input/output/cache/quota=%d/%d/%d/%d, want balance=%d",
		log.ChannelId, log.PromptTokens, log.CompletionTokens, gjson.Get(log.Other, "cache_tokens").Int(), log.Quota, input, liveProbeFramesOutput, cached, quota, liveHTTPCredits-quota)
	assert.Equal(t, 101, log.ChannelId)
	assert.Equal(t, stream, log.IsStream)
	assert.Equal(t, input, log.PromptTokens)
	assert.Equal(t, liveProbeFramesOutput, log.CompletionTokens)
	assert.EqualValues(t, cached, gjson.Get(log.Other, "cache_tokens").Int())
	assert.Equal(t, quota, log.Quota)
	f.assertBalance(quota)
	var reports int64
	require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Count(&reports).Error)
	if action == "" {
		assert.Zero(t, reports)
	} else {
		assert.EqualValues(t, 1, reports)
		report := f.report(requestID, action, original)
		assert.Equal(t, stream, report.IsStream)
		assert.Equal(t, estimate, *report.ExpectedTokens)
		t.Logf("admin original/estimate=%d/%d action=%s notified=%t", *report.ActualTokens, *report.ExpectedTokens, report.ActionTaken, report.Notified)
		if action == "stream_rewritten" {
			require.NotNil(t, report.RewrittenTokens)
			assert.Equal(t, input, *report.RewrittenTokens)
			assert.EqualValues(t, original, gjson.Get(log.Other, "admin_info.live_token_probe_original_input_tokens").Int())
			assert.EqualValues(t, estimate, gjson.Get(log.Other, "admin_info.live_token_probe_estimated_input_tokens").Int())
			assert.EqualValues(t, input, gjson.Get(log.Other, "admin_info.live_token_probe_rewritten_input_tokens").Int())
			assert.EqualValues(t, input, gjson.Get(log.Other, "input_tokens_total").Int())
		} else {
			assert.Nil(t, report.RewrittenTokens)
			assert.False(t, gjson.Get(log.Other, "admin_info.live_token_probe_rewritten_input_tokens").Exists())
		}
	}
	assert.Empty(t, f.notifications, "exactly one notification for an anomaly, none for ordinary usage")
}

func TestRelayLiveProbeFramesChatAuditWithUsage(t *testing.T) {
	for _, tt := range []struct {
		name, action string
		withContent  bool
		input        int
	}{
		{"after_content", "stream_rewritten", true, liveProbeFramesChatEstimate},
		{"without_content", "alert_only", false, liveProbeFramesReported},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeFramesFixture(t, true)
			const id, requestID, text = "chatcmpl-audit-usage", "frames-audit-usage", "text before combined audit and usage"
			const upstreamUsage = `{"prompt_tokens":2000, "completion_tokens":50,"total_tokens":2050,"native_metric":9007199254740993}`
			// Intentionally non-canonical formatting, escaping, and an integer beyond float64 precision.
			audit := liveProbeChatChunk(id, `"prompt_filter_results" : [ { "provider_id":9007199254740993, "note":"\u003ctest\u003e", "content_filter_results":{"hate":{"filtered":false}} } ], "usage" : `+upstreamUsage+`, "choices":[]`)
			frames := []string{liveProbeChatChunk(id, `"choices":[{"index":0,"delta":{"role":"assistant","content":""}}]`)}
			if tt.withContent {
				frames = append(frames, liveProbeChatChunk(id, `"choices":[{"index":0,"delta":{"content":"`+text+`"}}]`))
			}
			frames = append(frames, audit)
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeUpstreamChatSSE(t, true, frames...))
			backup := f.addUpstream(102, constant.ChannelTypeOpenAI, liveProbeChatStream("unexpected replay", 8, 0))
			require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Update("setting", `{"force_format":true}`).Error)
			checked := service.LiveModelProbeTotalChecked()
			status, response := f.request(liveHTTPChatPath, liveProbeChatStreamRequest, requestID, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, response)
			t.Logf("http=%d calls=%d/%d client usage=%v", status, primary.Load(), backup.Load(), liveProbeFrameUsages(response, "usage"))
			assert.EqualValues(t, 1, primary.Load())
			assert.Zero(t, backup.Load())
			assert.NotContains(t, response, "unexpected replay")
			assert.Equal(t, 1, strings.Count(response, `"prompt_filter_results"`), response)
			assert.Equal(t, 1, strings.Count(response, "data: [DONE]"), response)
			usages := liveProbeFrameUsages(response, "usage")
			if assert.Len(t, usages, 1, response) {
				usage := gjson.Parse(usages[0])
				assert.EqualValues(t, tt.input, usage.Get("prompt_tokens").Int())
				assert.EqualValues(t, liveProbeFramesOutput, usage.Get("completion_tokens").Int())
				assert.EqualValues(t, tt.input+liveProbeFramesOutput, usage.Get("total_tokens").Int())
				assert.Equal(t, "9007199254740993", usage.Get("native_metric").Raw)
				wantFrame := audit
				if tt.withContent {
					wantFrame = strings.Replace(audit, upstreamUsage, usage.Raw, 1)
					require.Contains(t, response, text)
					assert.Less(t, strings.Index(response, text), strings.Index(response, wantFrame), response)
				} else {
					assert.NotContains(t, response, text)
				}
				assert.Equal(t, 1, strings.Count(response, "data: "+wantFrame+"\n\n"), "the bytes outside usage must not change: %s", response)
			}
			assert.EqualValues(t, 1, service.LiveModelProbeTotalChecked()-checked)
			f.assertFrameAccounting(requestID, tt.action, true, liveProbeFramesChatEstimate, liveProbeFramesReported, tt.input, 0)
		})
	}
}

func TestRelayLiveProbeFramesUsageBeforeTerminal(t *testing.T) {
	for _, protocol := range []struct {
		name, path, body, usagePath, input, output, cacheDetails string
		format                                                   types.RelayFormat
		estimate                                                 int
	}{
		{"chat", liveHTTPChatPath, liveProbeChatStreamRequest, "usage", "prompt_tokens", "completion_tokens", "prompt_tokens_details", types.RelayFormatOpenAI, liveProbeFramesChatEstimate},
		{"responses", liveProbeFramesResponses, `{"model":"` + liveHTTPModel + `","input":"hello probe","stream":true}`, "response.usage", "input_tokens", "output_tokens", "input_tokens_details", types.RelayFormatOpenAIResponses, service.CountTextToken("hello probe", liveHTTPModel) + 3},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			for _, tt := range []struct {
				name, action   string
				enforce, split bool
				input, cached  int
			}{
				{"normal", "", true, false, 12, 8},
				{"alert_only", "alert_only", false, false, liveProbeFramesReported, liveProbeFramesCached},
				{"alert_split", "alert_only", false, true, liveProbeFramesReported, liveProbeFramesCached},
				{"rewrite_split", "stream_rewritten", true, true, liveProbeFramesReported, liveProbeFramesCached},
			} {
				t.Run(tt.name, func(t *testing.T) {
					f := newLiveProbeFramesFixture(t, tt.enforce)
					const requestID, text = "frames-usage-before-terminal", "visible answer from the primary"
					upstreamUsage := []string{fmt.Sprintf(`{%q:%d,%q:50,"total_tokens":%d,%q:{"cached_tokens":%d}}`, protocol.input, tt.input, protocol.output, tt.input+liveProbeFramesOutput, protocol.cacheDetails, tt.cached)}
					if tt.split {
						upstreamUsage = []string{
							fmt.Sprintf(`{%q:%d,"total_tokens":%d}`, protocol.input, tt.input, tt.input),
							fmt.Sprintf(`{%q:%d,%q:25}`, protocol.input, tt.input, protocol.output), // repeated cumulative input
							fmt.Sprintf(`{%q:{"cached_tokens":%d}}`, protocol.cacheDetails, tt.cached),
							fmt.Sprintf(`{%q:0,%q:50,%q:{"cached_tokens":%d}}`, protocol.input, protocol.output, protocol.cacheDetails, tt.cached),
						}
					}
					const chatID = "chatcmpl-snapshots"
					var terminal string
					var upstream http.HandlerFunc
					if protocol.format == types.RelayFormatOpenAI {
						terminal = liveProbeChatChunk(chatID, `"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":null`)
						frames := []string{liveProbeChatChunk(chatID, `"choices":[{"index":0,"delta":{"content":"`+text+`"}}]`)}
						for _, usage := range upstreamUsage {
							frames = append(frames, liveProbeChatChunk(chatID, `"choices":[],"usage":`+usage))
						}
						upstream = liveProbeUpstreamChatSSE(t, true, append(frames, terminal)...)
					} else {
						terminal = fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_frames","model":%q,"status":"completed","output":[]}}`, liveHTTPModel)
						textFrame := `{"type":"response.output_text.delta","item_id":"msg_frames","output_index":0,"content_index":0,"delta":"` + text + `"}`
						var frames []string
						if tt.action == "stream_rewritten" {
							frames = append(frames, textFrame)
						}
						for _, usage := range upstreamUsage {
							frames = append(frames, fmt.Sprintf(`{"type":"response.in_progress","response":{"id":"resp_frames","model":%q,"status":"in_progress","output":[],"usage":%s}}`, liveHTTPModel, usage))
						}
						if tt.action != "stream_rewritten" {
							frames = append(frames, textFrame)
						}
						frames = append(frames, terminal)
						upstream = func(w http.ResponseWriter, r *http.Request) {
							body, err := io.ReadAll(r.Body)
							if err != nil || r.Method != http.MethodPost || r.URL.Path != liveProbeFramesResponses || gjson.GetBytes(body, "input").String() != "hello probe" || !gjson.GetBytes(body, "stream").Bool() {
								http.Error(w, "expected streaming Responses request", http.StatusBadRequest)
								return
							}
							w.Header().Set("Content-Type", "text/event-stream")
							for _, frame := range frames {
								_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", gjson.Get(frame, "type").Str, frame)
								w.(http.Flusher).Flush()
							}
						}
					}
					primary := f.addUpstream(101, constant.ChannelTypeOpenAI, upstream)
					backup := f.addUpstream(102, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
					checked := service.LiveModelProbeTotalChecked()
					status, response := f.request(protocol.path, protocol.body, requestID, protocol.format)
					require.Equal(t, http.StatusOK, status, response)
					assert.Contains(t, response, text)
					assert.Equal(t, 1, strings.Count(response, "data: "+terminal+"\n\n"), response)
					assert.EqualValues(t, 1, primary.Load())
					assert.Zero(t, backup.Load())
					assert.EqualValues(t, 1, service.LiveModelProbeTotalChecked()-checked)
					usages := liveProbeFrameUsages(response, protocol.usagePath)
					t.Logf("http=%d calls=%d/%d client usage=%v", status, primary.Load(), backup.Load(), usages)
					wantInput, wantCached := tt.input, tt.cached
					if tt.action != "stream_rewritten" {
						assert.Equal(t, upstreamUsage, usages, "forward the reported snapshots only, not a synthesized local final usage")
					} else {
						wantInput, wantCached = protocol.estimate, protocol.estimate
						if assert.Len(t, usages, len(upstreamUsage), response) {
							last := gjson.Parse(usages[len(usages)-1])
							assert.EqualValues(t, wantInput, last.Get(protocol.input).Int(), last.Raw)
							assert.EqualValues(t, liveProbeFramesOutput, last.Get(protocol.output).Int(), last.Raw)
							assert.EqualValues(t, wantInput+liveProbeFramesOutput, last.Get("total_tokens").Int(), last.Raw)
							assert.EqualValues(t, wantCached, last.Get(protocol.cacheDetails+".cached_tokens").Int(), last.Raw)
							for _, snapshot := range usages {
								assert.LessOrEqual(t, gjson.Get(snapshot, protocol.input).Int(), int64(wantInput), snapshot)
								assert.LessOrEqual(t, gjson.Get(snapshot, protocol.cacheDetails+".cached_tokens").Int(), int64(wantCached), snapshot)
							}
						}
					}
					f.assertFrameAccounting(requestID, tt.action, true, protocol.estimate, tt.input, wantInput, wantCached)
				})
			}
		})
	}
}

func TestRelayLiveProbeFramesDeepSeekCacheMiss(t *testing.T) {
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			f := newLiveProbeFramesFixture(t, stream)
			const id, requestID, text = "chatcmpl-deepseek-cache", "frames-deepseek-cache", "DeepSeek answer"
			const usageJSON = `{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050,"prompt_cache_hit_tokens":1600,"prompt_cache_miss_tokens":400,"native_metric":9007199254740993}`
			path, body, action := liveHTTPChatPath, liveProbeChatStreamRequest, "stream_rewritten"
			upstream := liveProbeUpstreamChatSSE(t, true,
				liveProbeChatChunk(id, `"choices":[{"index":0,"delta":{"content":"`+text+`"}}]`),
				liveProbeChatChunk(id, `"choices":[],"usage":`+usageJSON),
			)
			if !stream {
				// A non-streaming probe either blocks or alerts. Exercise the same
				// original-JSON rewrite with an explicit channel deduction instead.
				body, action = "{"+liveHTTPPrompt+"}", "alert_only"
				upstream = func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"id":%q,"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":%s}`, id, liveHTTPModel, text, usageJSON)
				}
			}
			primary := f.addUpstream(101, constant.ChannelTypeDeepSeek, upstream)
			if !stream {
				require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Update("setting", `{"input_token_deduction":1990}`).Error)
			}
			checked := service.LiveModelProbeTotalChecked()
			status, response := f.request(path, body, requestID, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, response)
			assert.Contains(t, response, text)
			assert.EqualValues(t, 1, primary.Load())
			assert.EqualValues(t, 1, service.LiveModelProbeTotalChecked()-checked)
			usage := gjson.Get(response, "usage")
			if stream {
				usage = liveProbeSSEUsage(response, "usage")
			}
			require.True(t, usage.IsObject(), response)
			t.Logf("http=%d client usage=%s", status, usage.Raw)
			assert.EqualValues(t, liveProbeFramesChatEstimate, usage.Get("prompt_tokens").Int())
			assert.EqualValues(t, liveProbeFramesOutput, usage.Get("completion_tokens").Int())
			assert.EqualValues(t, liveProbeFramesChatEstimate+liveProbeFramesOutput, usage.Get("total_tokens").Int())
			hit, miss := usage.Get("prompt_cache_hit_tokens"), usage.Get("prompt_cache_miss_tokens")
			assert.EqualValues(t, liveProbeFramesChatEstimate, hit.Int())
			assert.True(t, miss.Exists())
			assert.Zero(t, miss.Int())
			assert.Equal(t, usage.Get("prompt_tokens").Int(), hit.Int()+miss.Int())
			assert.Equal(t, "9007199254740993", usage.Get("native_metric").Raw)
			f.assertFrameAccounting(requestID, action, stream, liveProbeFramesChatEstimate, liveProbeFramesReported, liveProbeFramesChatEstimate, liveProbeFramesChatEstimate)
			if !stream {
				log := f.consumption(requestID)
				assert.EqualValues(t, 1990, gjson.Get(log.Other, "admin_info.input_token_deduction_applied").Int())
			}
		})
	}
}
