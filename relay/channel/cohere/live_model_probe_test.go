package cohere

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCohereLiveModelProbe(t *testing.T) {
	const delta = `{"event_type":"text-generation","text":"cohere reply"}` + "\n"
	const billedEnd = `{"event_type":"stream-end","is_finished":true,"finish_reason":"COMPLETE","response":{"meta":{"billed_units":{"input_tokens":2000,"output_tokens":50}}}}` + "\n"
	const overreported = `{"text":"cohere reply","finish_reason":"COMPLETE","meta":{"billed_units":{"input_tokens":2000,"output_tokens":50}}}`

	for _, tc := range []struct {
		name, body, action  string
		stream, alertOnly   bool
		rawPrompt, rawTotal int
		counted             bool
	}{
		{name: "nonstream_blocks", body: overreported, action: "blocked", counted: true},
		{name: "stream_blocks_before_text", body: `{"event_type":"stream-start"}` + "\n" + billedEnd, action: "blocked", stream: true, counted: true},
		{name: "stream_rewrites_after_text", body: delta + billedEnd, action: "stream_rewritten", stream: true, counted: true, rawPrompt: 2000, rawTotal: 2050},
		{name: "alert_keeps_reported_tokens", body: overreported, action: "alert_only", alertOnly: true, counted: true, rawPrompt: 2000, rawTotal: 2050},
		{name: "fallback_is_not_evidence", body: delta + `{"is_finished":true,"finish_reason":"COMPLETE"}`, stream: true, rawPrompt: 2000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, tc.body)
			}))
			defer upstream.Close()
			resp, err := upstream.Client().Get(upstream.URL)
			require.NoError(t, err)
			defer resp.Body.Close()

			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			probe := &relaycommon.LiveModelProbeAttempt{Expected: 100, MinDelta: 10, ThresholdPercent: 30, EnforceEnabled: !tc.alertOnly, AlertEnabled: true}
			info := &relaycommon.RelayInfo{IsStream: tc.stream, LiveModelProbe: probe, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "command-test"}}
			info.SetEstimatePromptTokens(2000) // Deliberately larger than the probe ceiling; local fallback is not evidence.
			raw, apiErr := new(Adaptor).DoResponse(c, resp, info)
			if tc.action == "blocked" {
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, apiErr.GetErrorCode())
				assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
				assert.False(t, c.Writer.Written())
				assert.Empty(t, c.Writer.Header().Get("Content-Type"))
				assert.Empty(t, w.Body.String())
			} else {
				require.Nil(t, apiErr)
				usage := raw.(*dto.Usage)
				assert.Equal(t, tc.rawPrompt, usage.PromptTokens)
				if tc.rawTotal > 0 {
					assert.Equal(t, tc.rawTotal, usage.TotalTokens)
				}
				body := w.Body.String()
				assert.Contains(t, body, "cohere reply")
				if tc.stream {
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
				} else {
					var public dto.TextResponse
					require.NoError(t, common.Unmarshal(w.Body.Bytes(), &public))
					assert.Equal(t, tc.rawPrompt, public.Usage.PromptTokens)
				}
			}
			assert.Equal(t, tc.action, probe.Action)
			assert.Equal(t, tc.counted, probe.Counted)
		})
	}
}
