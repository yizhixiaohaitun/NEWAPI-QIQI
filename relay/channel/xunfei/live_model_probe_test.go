package xunfei

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestXunfeiLiveModelProbe(t *testing.T) {
	const delta = `{"header":{"status":1},"payload":{"choices":{"status":1,"text":[{"content":"spark reply"}]}}}`
	const prelude = `{"header":{"status":0},"payload":{"choices":{"status":0,"text":[{"content":""}]}}}`
	const billedEnd = `{"header":{"status":2},"payload":{"choices":{"status":2},"usage":{"text":{"question_tokens":20,"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050}}}}`
	const normalEnd = `{"header":{"status":2},"payload":{"choices":{"status":2},"usage":{"text":{"question_tokens":20,"prompt_tokens":120,"completion_tokens":50,"total_tokens":170}}}}`
	const missingEnd = `{"header":{"status":2},"payload":{"choices":{"status":2}}}`

	for _, tc := range []struct {
		name, action        string
		frames              []string
		stream              bool
		rawPrompt, rawTotal int
	}{
		{name: "nonstream blocks before writing", frames: []string{delta, billedEnd}, action: "blocked"},
		{name: "stream blocks before text", stream: true, frames: []string{prelude, billedEnd}, action: "blocked"},
		{name: "stream rewrites after text", stream: true, frames: []string{delta, billedEnd}, action: "stream_rewritten", rawPrompt: 2000, rawTotal: 2050},
		{name: "normal nonstream keeps terminal-only usage for billing", frames: []string{delta, normalEnd}, rawPrompt: 120, rawTotal: 170},
		{name: "stream no evidence without reported usage", stream: true, frames: []string{delta, missingEnd}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstreamErr := make(chan error, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				upgrader := websocket.Upgrader{}
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					upstreamErr <- err
					return
				}
				defer conn.Close()
				if _, _, err := conn.ReadMessage(); err != nil {
					upstreamErr <- err
					return
				}
				for _, frame := range tc.frames {
					if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
						upstreamErr <- err
						return
					}
				}
				upstreamErr <- nil
			}))
			defer upstream.Close()

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/chat/completions", nil)
			probe := &relaycommon.LiveModelProbeAttempt{Expected: 100, MinDelta: 10, ThresholdPercent: 30, EnforceEnabled: true, AlertEnabled: true}
			info := &relaycommon.RelayInfo{IsStream: tc.stream, LiveModelProbe: probe, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "SparkDesk-v3.5"}}
			url := "ws" + strings.TrimPrefix(upstream.URL, "http")
			var raw *dto.Usage
			var apiErr *types.NewAPIError
			if tc.stream {
				raw, apiErr = xunfeiStreamHandler(c, info, dto.GeneralOpenAIRequest{}, "generalv3.5", url, "test-app")
			} else {
				raw, apiErr = xunfeiHandler(c, info, dto.GeneralOpenAIRequest{}, "generalv3.5", url, "test-app")
			}
			select {
			case err := <-upstreamErr:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("loopback upstream did not send its frames")
			}
			assert.Equal(t, tc.action, probe.Action)
			assert.Equal(t, tc.action != "" || tc.rawPrompt > 0, probe.Counted)
			if tc.action == "blocked" {
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, apiErr.GetErrorCode())
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.False(t, c.Writer.Written())
				assert.Empty(t, c.Writer.Header().Get("Content-Type"))
				assert.Empty(t, w.Body.String())
				return
			}
			require.Nil(t, apiErr)
			assert.Equal(t, tc.rawPrompt, raw.PromptTokens)
			assert.Equal(t, tc.rawTotal, raw.TotalTokens)
			body := w.Body.String()
			assert.Contains(t, body, "spark reply")
			if !tc.stream {
				var public dto.OpenAITextResponse
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &public))
				assert.Equal(t, tc.rawPrompt, public.Usage.PromptTokens)
				assert.Equal(t, tc.rawTotal, public.Usage.TotalTokens)
				return
			}
			assert.Contains(t, body, "data: [DONE]")
			var public *dto.Usage
			for _, line := range strings.Split(body, "\n") {
				if data, ok := strings.CutPrefix(line, "data: "); ok && data != "[DONE]" {
					var frame dto.ChatCompletionsStreamResponse
					require.NoError(t, common.UnmarshalJsonStr(data, &frame))
					if frame.Usage != nil {
						public = frame.Usage
					}
				}
			}
			if tc.action == "stream_rewritten" {
				require.NotNil(t, public)
				assert.Equal(t, 100, public.PromptTokens)
				assert.Equal(t, 50, public.CompletionTokens)
				assert.Equal(t, 150, public.TotalTokens)
				assert.NotContains(t, body, `"prompt_tokens":2000`)
			} else {
				assert.Nil(t, public)
			}
		})
	}
}
