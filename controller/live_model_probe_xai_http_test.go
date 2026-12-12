package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayLiveProbeXAIChatUsage(t *testing.T) {
	const (
		content    = "visible xAI text"
		input      = `{"prompt_tokens":2000,"total_tokens":2000,"prompt_tokens_details":{"cached_tokens":1600}}`
		output     = `{"completion_tokens":50}`
		full       = `{"prompt_tokens":2000,"completion_tokens":35,"total_tokens":2050,"prompt_tokens_details":{"cached_tokens":1600},"completion_tokens_details":{"reasoning_tokens":15}}`
		noPolicy   = `{"enabled":true,"scope":"selected_channels"}`
		globalOff  = `{"enabled":false,"channel_policies":{"101":{"alert_enabled":true,"enforce_enabled":true}}}`
		request    = "{" + liveHTTPPrompt + `,"stream":true,"stream_options":{"include_usage":true}}`
		legacyBill = 2100 // HEAD xAI SSE settlement bills all 2000 prompt tokens and 50 * 2 output tokens.
	)
	split := []string{input, input, output, output} // xAI snapshots, not token deltas.
	for _, tc := range []struct {
		name, settings, action string
		usages                 []string
		enforce, search        bool
		reasoning              int
	}{
		{name: "alert_only_split", usages: split, action: "alert_only"},
		{name: "rewrite_split", usages: split, enforce: true, action: "stream_rewritten"},
		{name: "rewrite_output_subtotal", usages: []string{
			`{"prompt_tokens":2000,"prompt_tokens_details":{"cached_tokens":1600}}`,
			`{"prompt_tokens":0,"completion_tokens":50,"total_tokens":50,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":15}}`,
		}, enforce: true, action: "stream_rewritten", reasoning: 15},
		{name: "search_protected_split", usages: split, enforce: true, search: true, action: "media_alert_only"},
		{name: "no_channel_policy", usages: []string{full}, settings: noPolicy, reasoning: 15},
		{name: "global_off", usages: []string{full}, settings: globalOff, reasoning: 15},
		{name: "global_off_split", usages: split, settings: globalOff},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, tc.enforce)
			if tc.settings != "" {
				require.NoError(t, operation_setting.SetLiveModelProbeSettings(tc.settings))
			}
			require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"`+liveHTTPModel+`":0.5}`))
			require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"`+liveHTTPModel+`":2}`))
			calls := f.addUpstream(101, constant.ChannelTypeXai, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != liveHTTPChatPath {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				search := ""
				if tc.search {
					search = `,"citations":["https://example.invalid/search-result"]`
				}
				_, _ = fmt.Fprintf(w, "data: "+`{"id":"xai-local","model":%q,"choices":[{"index":0,"delta":{"content":%q}}]%s}`+"\n\n", liveHTTPModel, content, search)
				w.(http.Flusher).Flush()
				for _, usage := range tc.usages {
					// Later usage frames need not repeat the model field either.
					_, _ = fmt.Fprintf(w, "data: "+`{"id":"xai-local","choices":[],"usage":%s}`+"\n\n", usage)
					w.(http.Flusher).Flush()
				}
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			})
			before := service.LiveModelProbeTotalChecked()
			status, body := f.request(liveHTTPChatPath, request, tc.name, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, body)
			assert.EqualValues(t, 1, calls.Load())
			assert.Contains(t, body, content)
			assert.Equal(t, 1, strings.Count(body, "data: [DONE]"))
			usage := liveProbeSSEUsage(body, "usage")
			require.True(t, usage.IsObject(), body)
			assert.Less(t, strings.Index(body, content), strings.Index(body, usage.Raw))
			assert.Less(t, strings.Index(body, usage.Raw), strings.Index(body, "data: [DONE]"))

			prompt, cached, billedCache, quota := 2000, 1600, 0, legacyBill
			path := "admin_info.live_token_probe_"
			log := f.consumption(tc.name)
			if tc.action != "" {
				report := f.report(tc.name, tc.action, 2000)
				assert.Equal(t, before+1, service.LiveModelProbeTotalChecked(), "one comparison per request even with repeated frames")
				assert.True(t, report.IsStream)
				assert.Equal(t, liveHTTPModel, report.ActualModel)
				if tc.action == "stream_rewritten" {
					prompt, cached, billedCache, quota = 10, 10, 10, 105 // expected prompt * 0.5 + 50 * 2
					assert.Equal(t, prompt, *report.ExpectedTokens)
					require.NotNil(t, report.RewrittenTokens)
					assert.Equal(t, prompt, *report.RewrittenTokens)
					assert.EqualValues(t, 2000, gjson.Get(log.Other, path+"original_input_tokens").Int())
					assert.EqualValues(t, prompt, gjson.Get(log.Other, path+"estimated_input_tokens").Int())
					assert.EqualValues(t, prompt, gjson.Get(log.Other, path+"rewritten_input_tokens").Int())
					assert.EqualValues(t, prompt, gjson.Get(log.Other, "input_tokens_total").Int())
					assert.NotContains(t, body, `"prompt_tokens":2000`)
					assert.NotContains(t, body, `"cached_tokens":1600`)
					assertXAIProbeLogVisibility(t, tc.name, log)
				}
			} else {
				assert.Equal(t, before, service.LiveModelProbeTotalChecked())
				var reports int64
				require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Count(&reports).Error)
				assert.Zero(t, reports)
				assert.Empty(t, f.notifications)
			}
			if tc.action != "stream_rewritten" {
				assert.False(t, gjson.Get(log.Other, path+"original_input_tokens").Exists(), "no rewrite audit on unchanged bills")
			}
			assert.EqualValues(t, prompt, usage.Get("prompt_tokens").Int())
			assert.EqualValues(t, cached, usage.Get("prompt_tokens_details.cached_tokens").Int())
			assert.EqualValues(t, 50, usage.Get("completion_tokens").Int())
			assert.EqualValues(t, prompt+50, usage.Get("total_tokens").Int())
			assert.EqualValues(t, tc.reasoning, usage.Get("completion_tokens_details.reasoning_tokens").Int())
			assert.Equal(t, 101, log.ChannelId)
			assert.True(t, log.IsStream)
			assert.Equal(t, prompt, log.PromptTokens)
			assert.Equal(t, 50, log.CompletionTokens)
			assert.Equal(t, quota, log.Quota)
			assert.EqualValues(t, billedCache, gjson.Get(log.Other, "cache_tokens").Int())
			assert.Equal(t, "upstream", gjson.Get(log.Other, "admin_info.usage_billing_path").String())
			f.assertBalance(quota)
			t.Logf("public prompt/cache/output/total=%d/%d/%d/%d; consumed prompt/cache/output=%d/%d/%d quota=%d wallet/key=%d; admin original=%s",
				usage.Get("prompt_tokens").Int(), usage.Get("prompt_tokens_details.cached_tokens").Int(), usage.Get("completion_tokens").Int(), usage.Get("total_tokens").Int(),
				log.PromptTokens, gjson.Get(log.Other, "cache_tokens").Int(), log.CompletionTokens, log.Quota, liveHTTPCredits-log.Quota,
				gjson.Get(log.Other, path+"original_input_tokens").Raw)
		})
	}
}

func assertXAIProbeLogVisibility(t *testing.T, requestID string, log model.Log) {
	t.Helper()
	router := gin.New()
	router.GET("/api/log/", GetAllLogs) // Test-only role boundary; no installed service or credentials.
	router.GET("/api/log/self", func(c *gin.Context) {
		c.Set("id", 1)
		GetUserLogs(c)
	})
	server := httptest.NewServer(router)
	defer server.Close()
	server.Client().Timeout = 5 * time.Second
	for _, path := range []string{"/api/log/", "/api/log/self"} {
		resp, err := server.Client().Get(fmt.Sprintf("%s%s?type=%d&request_id=%s", server.URL, path, model.LogTypeConsume, requestID))
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		assert.True(t, gjson.GetBytes(body, "success").Bool(), string(body))
		items := gjson.GetBytes(body, "data.items").Array()
		require.Len(t, items, 1, string(body))
		assert.EqualValues(t, log.PromptTokens, items[0].Get("prompt_tokens").Int())
		assert.EqualValues(t, log.Quota, items[0].Get("quota").Int())
		other := items[0].Get("other").String()
		if path == "/api/log/" {
			assert.EqualValues(t, 2000, gjson.Get(other, "admin_info.live_token_probe_original_input_tokens").Int())
		} else {
			assert.False(t, gjson.Get(other, "admin_info").Exists())
			assert.NotContains(t, string(body), "live_token_probe_original_input_tokens")
		}
	}
}

func TestRelayLiveProbeXAIChatMissingUsage(t *testing.T) {
	const content = "visible xAI text"
	for _, tc := range []struct {
		name, requestTail, upstreamBody string
		stream                          bool
	}{
		{"stream", `,"stream":true,"stream_options":{"include_usage":true}}`, fmt.Sprintf("data: "+`{"model":%q,"choices":[{"delta":{"content":%q}}]}`+"\n\ndata: [DONE]\n\n", liveHTTPModel, content), true},
		{"non_stream_global_off", "}", fmt.Sprintf(`{"model":%q,"choices":[{"message":{"content":%q}}]}`, liveHTTPModel, content), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			constant.CountToken = true
			if !tc.stream {
				require.NoError(t, operation_setting.SetLiveModelProbeSettings(`{"enabled":false}`))
			}
			require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"`+liveHTTPModel+`":2}`))
			f.addUpstream(101, constant.ChannelTypeXai, func(w http.ResponseWriter, _ *http.Request) {
				contentType := "application/json"
				if tc.stream {
					contentType = "text/event-stream"
				}
				w.Header().Set("Content-Type", contentType)
				_, _ = io.WriteString(w, tc.upstreamBody)
			})
			before := service.LiveModelProbeTotalChecked()
			status, body := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+tc.requestTail, tc.name, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, body)
			assert.Contains(t, body, content)
			if tc.stream {
				assert.Contains(t, body, "data: [DONE]")
				assert.False(t, liveProbeSSEUsage(body, "usage").IsObject(), body)
			} else {
				assert.False(t, gjson.Get(body, "usage").IsObject(), body)
			}
			assert.Equal(t, before, service.LiveModelProbeTotalChecked())
			var reports int64
			require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Count(&reports).Error)
			assert.Zero(t, reports)
			assert.Empty(t, f.notifications)
			log := f.consumption(tc.name)
			const prompt = 10
			output := service.EstimateTokenByModel(liveHTTPModel, content)
			require.Positive(t, output)
			quota := prompt + output*2
			assert.Equal(t, prompt, log.PromptTokens)
			assert.Equal(t, output, log.CompletionTokens)
			assert.Equal(t, quota, log.Quota)
			assert.Equal(t, "local", gjson.Get(log.Other, "admin_info.usage_billing_path").String())
			assert.False(t, gjson.Get(log.Other, "admin_info.live_token_probe_original_input_tokens").Exists())
			assert.NotContains(t, log.Content, "无法扣费")
			f.assertBalance(quota)
			t.Logf("missing public usage; local prompt/output=%d/%d, quota=%d wallet/key=%d, no probe report", log.PromptTokens, log.CompletionTokens, log.Quota, liveHTTPCredits-log.Quota)
		})
	}
}
