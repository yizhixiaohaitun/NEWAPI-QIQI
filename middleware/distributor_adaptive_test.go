package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDistributorAdaptiveExperienceMatchesRelayRequest(t *testing.T) {
	setting := operation_setting.GetAdaptiveRoutingSetting()
	old := setting.Enabled
	setting.Enabled = true
	t.Cleanup(func() { setting.Enabled = old })
	const geminiBody = `{"contents":[{"role":"user","parts":[{"text":"hi"}]}]}`
	for _, tc := range []struct {
		name, path, body string
		format           types.RelayFormat
		stream           bool
	}{
		{"chat stream", "/v1/chat/completions?experience=nonstream", `{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`, types.RelayFormatOpenAI, true},
		{"chat nonstream", "/v1/chat/completions?stream=true&experience=stream", `{"model":"m","messages":[{"role":"user","content":"hi"}]}`, types.RelayFormatOpenAI, false},
		{"playground", "/pg/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"hi"}]}`, types.RelayFormatOpenAI, true},
		{"Claude", "/v1/messages", `{"model":"m","max_tokens":12,"STREAM":true,"messages":[{"role":"user","content":"hi"}]}`, types.RelayFormatClaude, true},
		{"Responses", "/v1/responses", `{"model":"m","stream":true,"input":"hi"}`, types.RelayFormatOpenAIResponses, true},
		{"Responses compact", "/v1/responses/compact", `{"model":"m","stream":true,"input":"hi"}`, types.RelayFormatOpenAIResponsesCompaction, false},
		{"Gemini action", "/v1beta/models/m:streamGenerateContent?experience=nonstream", geminiBody, types.RelayFormatGemini, true},
		{"Gemini SSE option", "/v1beta/models/m:generateContent?alt=sse", geminiBody, types.RelayFormatGemini, true},
		{"Gemini nonstream", "/v1beta/models/m:generateContent?experience=stream", geminiBody, types.RelayFormatGemini, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			t.Cleanup(func() { common.CleanupBodyStorage(c) })
			routing, selectChannel, err := getModelRequest(c)
			require.NoError(t, err)
			require.True(t, selectChannel)
			relay, err := helper.GetAndValidateRequest(c, tc.format)
			require.NoError(t, err)
			require.Equal(t, tc.stream, relay.IsStream(c))
			assert.Equal(t, relay.IsStream(c), routing.Stream)
		})
	}
}
