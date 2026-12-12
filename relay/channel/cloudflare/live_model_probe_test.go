package cloudflare

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cfProbeReply = "cloudflare reply"
	cfProbeModel = "@cf/meta/llama-3.3-70b-instruct-fp8-fast"
	cfProbeJSON  = `{"object":"chat.completion","model":"` + cfProbeModel + `","choices":[{"index":0,"message":{"role":"assistant","content":"` + cfProbeReply + `"},"finish_reason":"stop"}]`
	cfProbeUsage = `"usage":{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050}`
	cfProbeText  = `data: {"object":"chat.completion.chunk","model":"` + cfProbeModel + `","choices":[{"index":0,"delta":{"content":"` + cfProbeReply + `"}}]}` + "\n\n"
	cfProbeEnd   = `data: {"object":"chat.completion.chunk","model":"` + cfProbeModel + `","choices":[],` + cfProbeUsage + `}` + "\n\n"
	cfProbeDone  = "data: [DONE]\n\n"
)

func TestCloudflareChatLiveModelProbe(t *testing.T) {
	const reported = cfProbeJSON + "," + cfProbeUsage + "}"
	for _, tc := range []struct {
		name, body, action                     string
		stream, alertOnly, uncertain, hasMedia bool
		omitUsage, local                       bool
	}{
		{name: "nonstream_blocks_before_write", body: reported, action: "blocked"},
		{name: "stream_blocks_before_write", body: cfProbeEnd + cfProbeDone, action: "blocked", stream: true},
		{name: "stream_rewrites_after_text", body: cfProbeText + cfProbeEnd + cfProbeDone, action: "stream_rewritten", stream: true},
		{name: "stream_usage_opt_out_does_not_leak", body: cfProbeText + cfProbeEnd + cfProbeDone, action: "stream_rewritten", stream: true, omitUsage: true},
		{name: "alert_only_keeps_reported_usage", body: reported, action: "alert_only", alertOnly: true},
		{name: "uncertain_input_is_not_blocked", body: reported, action: "media_alert_only", uncertain: true},
		{name: "media_input_is_not_rewritten", body: cfProbeText + cfProbeEnd + cfProbeDone, action: "media_alert_only", stream: true, hasMedia: true},
		{name: "nonstream_missing_usage_is_not_evidence", body: cfProbeJSON + "}", local: true},
		{name: "stream_output_only_usage_is_not_evidence", body: cfProbeText + `data: {"choices":[],"usage":{"completion_tokens":50,"total_tokens":50}}` + "\n\n" + cfProbeDone, stream: true, local: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probe := &relaycommon.LiveModelProbeAttempt{
				Expected: 100, MinDelta: 10, ThresholdPercent: 30, AlertEnabled: true,
				EnforceEnabled: !tc.alertOnly, Uncertain: tc.uncertain, HasMedia: tc.hasMedia, SkipMedia: true,
			}
			info := &relaycommon.RelayInfo{
				IsStream: tc.stream, RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI,
				ShouldIncludeUsage: !tc.omitUsage, LiveModelProbe: probe,
				ChannelMeta: &relaycommon.ChannelMeta{ApiVersion: "loopback", UpstreamModelName: "mapped-model"},
			}
			const localPrompt = 3000 // Exceeds the threshold too, but is not upstream evidence.
			info.SetEstimatePromptTokens(localPrompt)
			resp := cloudflareProbeLoopback(t, info, "/client/v4/accounts/loopback/ai/v1/chat/completions", tc.body)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

			raw, apiErr := new(Adaptor).DoResponse(c, resp, info)
			assert.Equal(t, tc.action, probe.Action)
			assert.Equal(t, !tc.local, probe.Counted)
			assert.Equal(t, tc.local, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
			if !tc.local {
				assert.Equal(t, cfProbeModel, probe.ActualModel)
				assert.Equal(t, 2000, probe.Actual)
			}
			if tc.action == "blocked" {
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, apiErr.GetErrorCode())
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.False(t, c.Writer.Written())
				assert.Empty(t, w.Header().Get("Content-Type"))
				assert.Empty(t, w.Body.String())
				assert.Nil(t, raw)
				return
			}
			require.Nil(t, apiErr)
			usage, ok := raw.(*dto.Usage)
			require.True(t, ok)
			require.NotNil(t, usage)
			if tc.local {
				assert.Equal(t, localPrompt, usage.PromptTokens)
				assert.Positive(t, usage.CompletionTokens)
				assert.Equal(t, localPrompt+usage.CompletionTokens, usage.TotalTokens)
			} else {
				assert.Equal(t, 2000, usage.PromptTokens, "settlement must receive the original usage")
				assert.Equal(t, 50, usage.CompletionTokens)
				assert.Equal(t, 2050, usage.TotalTokens)
			}

			assert.Equal(t, http.StatusOK, w.Code)
			assert.Contains(t, w.Body.String(), cfProbeReply)
			var public *dto.Usage
			if tc.stream {
				assert.Contains(t, w.Body.String(), cfProbeDone)
				for _, line := range strings.Split(w.Body.String(), "\n") {
					if data, ok := strings.CutPrefix(line, "data: "); ok && data != "[DONE]" {
						var frame dto.ChatCompletionsStreamResponse
						require.NoError(t, common.UnmarshalJsonStr(data, &frame))
						if frame.Usage != nil {
							require.Nil(t, public, "the client must not get competing usage frames")
							public = frame.Usage
						}
					}
				}
			} else {
				var response dto.TextResponse
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
				public = &response.Usage
			}
			if tc.omitUsage {
				assert.Nil(t, public)
				return
			}
			require.NotNil(t, public)
			clientPrompt, clientTotal := usage.PromptTokens, usage.TotalTokens
			if tc.action == "stream_rewritten" {
				clientPrompt, clientTotal = probe.Expected, probe.Expected+50
			}
			assert.Equal(t, clientPrompt, public.PromptTokens)
			assert.Equal(t, usage.CompletionTokens, public.CompletionTokens)
			assert.Equal(t, clientTotal, public.TotalTokens)
		})
	}
}

func TestCloudflareChatWithoutLiveModelProbeUsesLocalUsage(t *testing.T) {
	const localPrompt = 137
	legacyText := strings.TrimPrefix(cfProbeText, "data: ")
	noSpaceText := "data:" + strings.Replace(legacyText, cfProbeReply, "not counted by the legacy scanner", 1)
	for _, tc := range []struct {
		name, body           string
		stream, includeUsage bool
	}{
		{name: "nonstream", body: cfProbeJSON + "," + cfProbeUsage + "}"},
		{name: "stream_include_usage", body: cfProbeText + cfProbeEnd + cfProbeDone, stream: true, includeUsage: true},
		{name: "stream_omit_usage", body: cfProbeText + cfProbeEnd + cfProbeDone, stream: true},
		{name: "stream_legacy_framing", body: legacyText + noSpaceText + cfProbeEnd + cfProbeDone, stream: true, includeUsage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A disabled global switch or a channel without a policy leaves LiveModelProbe nil.
			info := &relaycommon.RelayInfo{
				IsStream: tc.stream, RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI,
				ShouldIncludeUsage: tc.includeUsage,
				ChannelMeta:        &relaycommon.ChannelMeta{ApiVersion: "loopback", UpstreamModelName: "mapped-model"},
			}
			info.SetEstimatePromptTokens(localPrompt)
			resp := cloudflareProbeLoopback(t, info, "/client/v4/accounts/loopback/ai/v1/chat/completions", tc.body)
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

			raw, apiErr := new(Adaptor).DoResponse(c, resp, info)
			require.Nil(t, apiErr)
			localCompletion := service.EstimateTokenByModel(info.UpstreamModelName, cfProbeReply)
			wantLocal := dto.Usage{PromptTokens: localPrompt, CompletionTokens: localCompletion, TotalTokens: localPrompt + localCompletion}
			assert.Equal(t, &wantLocal, raw, "settlement uses the legacy estimate")
			assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Contains(t, w.Body.String(), cfProbeReply)

			if !tc.stream {
				var response dto.TextResponse
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
				assert.Equal(t, wantLocal, response.Usage)
				return
			}
			assert.True(t, strings.HasSuffix(w.Body.String(), cfProbeDone))
			var gotFrames []dto.Usage
			for _, line := range strings.Split(w.Body.String(), "\n") {
				if data, ok := strings.CutPrefix(line, "data: "); ok && data != "[DONE]" {
					var frame dto.ChatCompletionsStreamResponse
					require.NoError(t, common.UnmarshalJsonStr(data, &frame))
					if frame.Usage != nil {
						gotFrames = append(gotFrames, *frame.Usage)
					}
				}
			}
			// HEAD forwarded upstream usage chunks regardless of include_usage, but only
			// generated the extra (locally estimated) final chunk on request.
			wantFrames := []dto.Usage{{PromptTokens: 2000, CompletionTokens: 50, TotalTokens: 2050}}
			if tc.includeUsage {
				wantFrames = append(wantFrames, wantLocal)
			}
			assert.Equal(t, wantFrames, gotFrames)
		})
	}
}

func TestCloudflareResponsesUsesSharedLiveModelProbe(t *testing.T) {
	probe := &relaycommon.LiveModelProbeAttempt{Expected: 100, MinDelta: 10, ThresholdPercent: 30, EnforceEnabled: true}
	info := &relaycommon.RelayInfo{
		RelayMode: relayconstant.RelayModeResponses, RelayFormat: types.RelayFormatOpenAIResponses, LiveModelProbe: probe,
		ChannelMeta: &relaycommon.ChannelMeta{ApiVersion: "loopback", UpstreamModelName: "@cf/openai/gpt-oss-120b"},
	}
	resp := cloudflareProbeLoopback(t, info, "/client/v4/accounts/loopback/ai/v1/responses",
		`{"id":"resp_loopback","object":"response","model":"@cf/openai/gpt-oss-120b","status":"completed","output":[],"usage":{"input_tokens":2000,"output_tokens":50,"total_tokens":2050}}`)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	raw, apiErr := new(Adaptor).DoResponse(c, resp, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, apiErr.GetErrorCode())
	assert.False(t, c.Writer.Written())
	assert.Empty(t, w.Body.String())
	assert.Nil(t, raw)
	assert.True(t, probe.Counted)
	assert.Equal(t, "blocked", probe.Action)
	assert.Equal(t, 2000, probe.Actual)
}

func cloudflareProbeLoopback(t *testing.T, info *relaycommon.RelayInfo, wantPath, body string) *http.Response {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, wantPath, r.URL.Path)
		if info.IsStream {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(upstream.Close)
	info.ChannelBaseUrl = upstream.URL
	u, err := new(Adaptor).GetRequestURL(info)
	require.NoError(t, err)
	resp, err := upstream.Client().Post(u, "application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}
