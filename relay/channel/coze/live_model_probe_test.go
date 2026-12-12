package coze

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCozeLiveModelProbeProtectsBotContext(t *testing.T) {
	service.InitHttpClient()
	defer service.GetHttpClient().CloseIdleConnections()
	for _, tc := range []struct {
		name   string
		stream bool
		usage  string
		action string
		input  int
	}{
		{name: "polling real usage", usage: `,"usage":{"token_count":2050,"input_count":2000,"output_count":50}`, action: "media_alert_only", input: 2000},
		{name: "SSE real usage", stream: true, usage: `,"usage":{"token_count":2050,"input_count":2000,"output_count":50}`, action: "media_alert_only", input: 2000},
		{name: "SSE missing usage", stream: true, input: 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "POST /v3/chat":
					if tc.stream {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, "event: conversation.message.delta\ndata: {\"content\":\"coze reply\"}\n\n")
						_, _ = io.WriteString(w, "event: conversation.chat.completed\ndata: {\"status\":\"completed\""+tc.usage+"}\n\n")
					} else {
						_, _ = io.WriteString(w, `{"code":0,"data":{"id":"chat","conversation_id":"conv"}}`)
					}
				case "GET /v3/chat/retrieve":
					_, _ = io.WriteString(w, `{"code":0,"data":{"status":"completed"`+tc.usage+`}}`)
				case "GET /v3/chat/message/list":
					_, _ = io.WriteString(w, `{"code":0,"data":[{"type":"answer","content":"coze reply"}]}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer upstream.Close()

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			probe := &relaycommon.LiveModelProbeAttempt{Expected: 100, MinDelta: 10, ThresholdPercent: 30, EnforceEnabled: true, AlertEnabled: true}
			info := &relaycommon.RelayInfo{IsStream: tc.stream, LiveModelProbe: probe, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "coze-test", ChannelBaseUrl: upstream.URL}}
			a := new(Adaptor)
			rawResp, err := a.DoRequest(c, info, strings.NewReader(`{"bot_id":"test-bot"}`))
			require.NoError(t, err)
			resp := rawResp.(*http.Response)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			// The request-only count (if used as a fallback) must not trigger a probe.
			if tc.usage == "" {
				c.Set("coze_input_count", tc.input)
			}

			raw, apiErr := a.DoResponse(c, resp, info)
			require.Nil(t, apiErr)
			usage := raw.(*dto.Usage)
			assert.Equal(t, tc.input, usage.PromptTokens)
			assert.Contains(t, w.Body.String(), "coze reply")
			if tc.usage != "" {
				assert.Equal(t, 2000, probe.Actual)
				assert.Equal(t, 2050, usage.TotalTokens)
				assert.True(t, probe.Counted)
			} else {
				assert.False(t, probe.Counted)
			}
			assert.Equal(t, tc.action, probe.Action)
			if tc.stream {
				assert.Contains(t, w.Body.String(), "[DONE]")
				assert.NotContains(t, w.Body.String(), `"prompt_tokens"`)
			} else {
				var public dto.TextResponse
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &public))
				assert.Equal(t, 2000, public.Usage.PromptTokens)
				assert.Equal(t, 2050, public.Usage.TotalTokens)
			}
		})
	}
}
