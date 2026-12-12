package xai

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestXAILiveModelProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 5
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	const upstreamUsage = `{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050,"prompt_tokens_details":{"cached_tokens":1950}}`
	const output = `{"model":"grok-test","choices":[{"index":0,"delta":{"content":"upstream text"}}]}`
	usageFrame := `{"model":"grok-test","choices":[],"usage":` + upstreamUsage + `}`
	for _, tc := range []struct {
		name, body, action string
		stream, alertOnly  bool
		publicPrompt       int
		publicCached       int
	}{
		{name: "nonstream blocks before write", body: `{"model":"grok-test","choices":[{"message":{"content":"bad upstream text"}}],"usage":` + upstreamUsage + `}`, action: "blocked"},
		{name: "first SSE usage blocks before write", body: usageFrame, stream: true, action: "blocked"},
		{name: "late SSE usage rewrites inclusive cache", body: output + "\n" + usageFrame, stream: true, action: "stream_rewritten", publicPrompt: 100, publicCached: 100},
		{name: "alert only keeps usage", body: output + "\n" + usageFrame, stream: true, alertOnly: true, action: "alert_only", publicPrompt: 2000, publicCached: 1950},
		{name: "response search sources exempt", body: `{"model":"grok-test","usage":` + strings.Replace(upstreamUsage, `"prompt_tokens":`, `"num_sources_used":3,"prompt_tokens":`, 1) + `}`, action: "media_alert_only", publicPrompt: 2000, publicCached: 1950},
		{name: "no SSE upstream usage uses local fallback without comparison", body: output, stream: true},
		{name: "no JSON upstream usage uses local fallback without comparison", body: `{"model":"grok-test","choices":[{"message":{"content":"upstream text"}}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if !tc.stream {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, tc.body)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, frame := range strings.Split(tc.body, "\n") {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
					w.(http.Flusher).Flush()
				}
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}))
			defer server.Close()
			resp, err := server.Client().Get(server.URL)
			require.NoError(t, err)
			defer resp.Body.Close()

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			p := &relaycommon.LiveModelProbeAttempt{Expected: 100, ThresholdPercent: 30, MinDelta: 10, EnforceEnabled: !tc.alertOnly, AlertEnabled: true}
			info := &relaycommon.RelayInfo{IsStream: tc.stream, LiveModelProbe: p, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "grok-test"}}
			info.SetEstimatePromptTokens(2000)
			result, apiErr := new(Adaptor).DoResponse(c, resp, info)
			if tc.action == "blocked" {
				require.NotNil(t, apiErr)
				require.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, apiErr.GetErrorCode())
				require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				require.False(t, c.Writer.Written())
				require.Empty(t, w.Body.String())
				require.Equal(t, tc.action, p.Action)
				return
			}
			require.Nil(t, apiErr)
			upstream := result.(*dto.Usage)
			require.NotNil(t, upstream)
			require.Equal(t, 2000, upstream.PromptTokens)
			require.Equal(t, tc.action, p.Action)
			if tc.action == "" {
				require.False(t, p.Counted)
				require.True(t, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
				require.Positive(t, upstream.CompletionTokens)
				require.Contains(t, w.Body.String(), "upstream text")
				return
			}
			require.Equal(t, 2000, p.Actual)
			if tc.stream && tc.alertOnly {
				// The adapter result is for settlement. Alert-only keeps the
				// pre-probe xAI SSE price; the public snapshot below still has
				// the full 1950 cached tokens.
				require.Zero(t, upstream.PromptTokensDetails.CachedTokens)
			} else {
				require.Equal(t, 1950, upstream.PromptTokensDetails.CachedTokens)
			}
			require.Equal(t, 50, upstream.CompletionTokens)
			require.Equal(t, 2050, upstream.TotalTokens)
			var public *dto.Usage
			if tc.stream {
				require.Contains(t, w.Body.String(), "upstream text")
				for _, line := range strings.Split(w.Body.String(), "\n") {
					if data, ok := strings.CutPrefix(line, "data: "); ok && data != "[DONE]" {
						var frame dto.ChatCompletionsStreamResponse
						require.NoError(t, common.UnmarshalJsonStr(data, &frame))
						if frame.Usage != nil {
							public = frame.Usage
						}
					}
				}
			} else {
				var parsed ChatCompletionResponse
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &parsed))
				public = parsed.Usage
			}
			require.NotNil(t, public)
			require.Equal(t, tc.publicPrompt, public.PromptTokens)
			require.Equal(t, tc.publicCached, public.PromptTokensDetails.CachedTokens)
			require.Equal(t, tc.publicPrompt+50, public.TotalTokens)
		})
	}
}

func TestXAISearchRequestProtectsLiveProbe(t *testing.T) {
	for _, tc := range []struct {
		model, search string
		protected     bool
	}{
		{model: "grok-search", protected: true},
		{model: "grok", search: `{"mode":"auto"}`, protected: true},
		{model: "grok", search: `{"mode":"off"}`},
	} {
		p := &relaycommon.LiveModelProbeAttempt{}
		info := &relaycommon.RelayInfo{LiveModelProbe: p, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: tc.model}}
		req := &dto.GeneralOpenAIRequest{Model: tc.model, SearchParameters: []byte(tc.search)}
		_, err := new(Adaptor).ConvertOpenAIRequest(nil, info, req)
		require.NoError(t, err)
		require.Equal(t, tc.protected, p.Uncertain, "model=%s search=%s", tc.model, tc.search)
	}
}
