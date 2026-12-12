package ollama

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOllamaLiveModelProbe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const badChat = `{"model":"llama-test","message":{"role":"assistant","content":"untrusted"},"done":true,"prompt_eval_count":2000,"eval_count":50}`
	const badDone = `{"model":"llama-test","done":true,"prompt_eval_count":2000,"eval_count":50}`
	const generateDelta = `{"model":"llama-test","response":"generated text","done":false}`
	for _, tc := range []struct {
		name, body, action string
		stream, media      bool
		rawPrompt, public  int
	}{
		{name: "chat blocks pre-write", body: badChat, action: "blocked"},
		{name: "terminal-only stream blocks before synthetic prelude", body: badDone, action: "blocked", stream: true},
		{name: "empty prelude does not commit before terminal usage", body: `{"model":"llama-test","message":{"role":"assistant","content":"","thinking":""},"done":false}` + "\n" + badDone, action: "blocked", stream: true},
		{name: "generate SSE rewrites final usage", body: generateDelta + "\n" + badDone, action: "stream_rewritten", stream: true, rawPrompt: 2000, public: 100},
		{name: "media keeps upstream usage", body: badChat, action: "media_alert_only", media: true, rawPrompt: 2000, public: 2000},
		{name: "no real prompt usage", body: generateDelta + "\n" + `{"model":"llama-test","done":true,"eval_count":50}`, stream: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				for _, line := range strings.Split(tc.body, "\n") {
					_, _ = io.WriteString(w, line+"\n")
					w.(http.Flusher).Flush()
				}
			}))
			defer server.Close()
			resp, err := server.Client().Get(server.URL)
			require.NoError(t, err)
			defer resp.Body.Close()

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			path := "/v1/chat/completions"
			mode := relayconstant.RelayModeChatCompletions
			if tc.stream {
				path = "/v1/completions"
				mode = relayconstant.RelayModeCompletions
			}
			c.Request = httptest.NewRequest(http.MethodPost, path, nil)
			p := &relaycommon.LiveModelProbeAttempt{Expected: 100, ThresholdPercent: 30, MinDelta: 10, EnforceEnabled: true, AlertEnabled: true, SkipMedia: true, HasMedia: tc.media}
			info := &relaycommon.RelayInfo{IsStream: tc.stream, RelayMode: mode, LiveModelProbe: p, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "llama-test"}}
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
			require.Equal(t, tc.rawPrompt, upstream.PromptTokens)
			require.Equal(t, tc.rawPrompt+50, upstream.TotalTokens)
			require.Equal(t, tc.action, p.Action)
			require.Equal(t, tc.rawPrompt > 0, p.Counted)
			var public *dto.Usage
			if tc.stream {
				require.Contains(t, w.Body.String(), "generated text")
				require.Contains(t, w.Body.String(), "[DONE]")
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
				var parsed dto.OpenAITextResponse
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &parsed))
				public = &parsed.Usage
			}
			require.NotNil(t, public)
			require.Equal(t, tc.public, public.PromptTokens)
			require.Equal(t, tc.public+50, public.TotalTokens)
		})
	}
}
