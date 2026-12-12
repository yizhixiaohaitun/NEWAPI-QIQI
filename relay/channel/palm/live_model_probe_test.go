package palm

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
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Gin's Stream also observes client disconnects. This test client stays connected.
type palmProbeRecorder struct{ *httptest.ResponseRecorder }

func (palmProbeRecorder) CloseNotify() <-chan bool { return nil }

func TestPaLMLiveModelProbeSkipsGenerateMessageWithoutUsage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stream bool
	}{{name: "nonstream"}, {name: "stream", stream: true}} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/v1beta2/models/chat-bison-001:generateMessage", r.URL.Path)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"candidates":[{"author":"1","content":"PaLM reply"}],"messages":[{"author":"0","content":"hello"}],"filters":[]}`)
			}))
			defer upstream.Close()
			probe := &relaycommon.LiveModelProbeAttempt{Expected: 100, MinDelta: 10, ThresholdPercent: 30, AlertEnabled: true, EnforceEnabled: true}
			info := &relaycommon.RelayInfo{
				IsStream: tc.stream, RelayMode: relayconstant.RelayModeChatCompletions, RelayFormat: types.RelayFormatOpenAI,
				ShouldIncludeUsage: true, LiveModelProbe: probe,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelBaseUrl: upstream.URL, UpstreamModelName: "PaLM-2"},
			}
			const localPrompt = 3000 // A large estimate must not look like an upstream overreport.
			info.SetEstimatePromptTokens(localPrompt)
			adaptor := new(Adaptor)
			u, err := adaptor.GetRequestURL(info)
			require.NoError(t, err)
			resp, err := upstream.Client().Post(u, "application/json", strings.NewReader(`{"prompt":{"messages":[{"author":"0","content":"hello"}]}}`))
			require.NoError(t, err)
			defer resp.Body.Close()

			w := palmProbeRecorder{httptest.NewRecorder()}
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			raw, apiErr := adaptor.DoResponse(c, resp, info)
			require.Nil(t, apiErr)
			usage, ok := raw.(*dto.Usage)
			require.True(t, ok)
			require.NotNil(t, usage)
			assert.Equal(t, localPrompt, usage.PromptTokens)
			assert.Positive(t, usage.CompletionTokens)
			assert.Equal(t, localPrompt+usage.CompletionTokens, usage.TotalTokens)
			assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
			assert.False(t, probe.Counted)
			assert.Empty(t, probe.Action)
			assert.Equal(t, http.StatusOK, w.Code)
			assert.Contains(t, w.Body.String(), "PaLM reply")
			if tc.stream {
				line, _, _ := strings.Cut(w.Body.String(), "\n")
				data, ok := strings.CutPrefix(line, "data: ")
				require.True(t, ok)
				var frame dto.ChatCompletionsStreamResponse
				require.NoError(t, common.UnmarshalJsonStr(data, &frame))
				assert.Nil(t, frame.Usage)
				assert.Contains(t, w.Body.String(), "data: [DONE]")
			} else {
				var response dto.OpenAITextResponse
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
				assert.Equal(t, *usage, response.Usage)
			}
		})
	}
}
