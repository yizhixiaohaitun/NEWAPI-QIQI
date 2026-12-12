package dify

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
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDifyLiveModelProbeProtectsChatflowContext(t *testing.T) {
	streamingTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = streamingTimeout })
	service.InitHttpClient()
	defer service.GetHttpClient().CloseIdleConnections()
	const metadata = `,"metadata":{"usage":{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050}}`
	for _, tc := range []struct {
		name   string
		stream bool
		meta   string
		action string
	}{
		{name: "blocking real usage", meta: metadata, action: "media_alert_only"},
		{name: "SSE terminal-only real usage", stream: true, meta: metadata, action: "media_alert_only"},
		{name: "SSE local fallback is not evidence", stream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/chat-messages" {
					http.NotFound(w, r)
					return
				}
				if tc.stream {
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = io.WriteString(w, "data: {\"event\":\"message_end\""+tc.meta+"}\n\n")
				} else {
					_, _ = io.WriteString(w, `{"answer":"dify reply"`+tc.meta+`}`)
				}
			}))
			defer upstream.Close()

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			probe := &relaycommon.LiveModelProbeAttempt{Expected: 100, MinDelta: 10, ThresholdPercent: 30, EnforceEnabled: true, AlertEnabled: true}
			info := &relaycommon.RelayInfo{IsStream: tc.stream, LiveModelProbe: probe, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "dify-test", ChannelBaseUrl: upstream.URL}}
			info.SetEstimatePromptTokens(2000)
			a := new(Adaptor)
			a.Init(info)
			rawResp, err := a.DoRequest(c, info, strings.NewReader(`{"query":"test"}`))
			require.NoError(t, err)
			resp := rawResp.(*http.Response)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)

			raw, apiErr := a.DoResponse(c, resp, info)
			require.Nil(t, apiErr)
			usage := raw.(*dto.Usage)
			assert.Equal(t, 2000, usage.PromptTokens)
			assert.Equal(t, tc.action, probe.Action)
			if tc.meta != "" {
				assert.True(t, probe.Counted)
				assert.Equal(t, 2000, probe.Actual)
				assert.Equal(t, 2050, usage.TotalTokens)
			} else {
				assert.False(t, probe.Counted)
			}
			if tc.stream {
				assert.Contains(t, w.Body.String(), "[DONE]")
				assert.NotContains(t, w.Body.String(), `"prompt_tokens"`)
			} else {
				assert.Contains(t, w.Body.String(), "dify reply")
				var public dto.OpenAITextResponse
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &public))
				assert.Equal(t, 2000, public.Usage.PromptTokens)
				assert.Equal(t, 2050, public.Usage.TotalTokens)
			}
		})
	}
}
