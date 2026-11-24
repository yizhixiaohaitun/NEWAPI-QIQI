package claude

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeMessageFormatPreservesUpstreamValuesAndReferences(t *testing.T) {
	t.Run("untouched native response and live diagnostics", func(t *testing.T) {
		for _, raw := range []string{
			`{ "type":"message", "role":"assistant", "id":"msg_01native", "diagnostics":null, "usage":{"speed":"standard","inference_geo":"global"} }`,
			`{ "type":"message", "role":"assistant", "id":"msg_bdrk_source", "diagnostics":{"previous_message_id":"msg_bdrk_prior"}, "usage":{"input_tokens":1} }`,
			`{"type":"error","id":"msg_bdrk_source","error":{"type":"overloaded_error"}}`,
			`{"type":"message_start","message":null}`,
		} {
			assert.Equal(t, raw, adaptClaudeMessageFormat(raw, strings.Contains(raw, `"message_start"`)))
		}
	})
	t.Run("real metadata and precise values", func(t *testing.T) {
		raw := `{"type":"message","role":"assistant","id":"msg_bdrk_source","stop_reason":"refusal","stop_details":{"explanation":"unchanged"},"content":[{"type":"thinking","thinking":"a < b","signature":"sign+/="},{"type":"tool_use","id":"toolu_keep","name":"demo","input":{"n":9223372036854775807}}],"usage":{"input_tokens":18,"output_tokens":4,"inference_geo":"us","speed":"fast","provider_cost":0.000000123456789123456789},"safeguard_results":[{"action":"blocked"}]}`
		adapted := adaptClaudeMessageFormat(raw, false)
		var value map[string]json.RawMessage
		require.NoError(t, common.UnmarshalJsonStr(adapted, &value))
		alias := common.JsonRawMessageToString(value["id"])
		assert.Regexp(t, `^msg_01[0-9A-Za-z]{22}$`, alias)
		assert.NotEqual(t, alias, claudePublicMessageAlias("msg_bdrk_other"))
		assert.Equal(t, adapted, adaptClaudeMessageFormat(raw, false))
		assert.Equal(t, adapted, adaptClaudeMessageFormat(adapted, false), "an already adapted ID must not change")
		assert.JSONEq(t, strings.TrimSuffix(strings.Replace(raw, "msg_bdrk_source", alias, 1), "}")+`,"diagnostics":null}`, adapted)
		assert.Contains(t, adapted, "9223372036854775807")
		assert.Contains(t, adapted, "0.000000123456789123456789")
	})
}

func TestClaudeResponseFormatPreservesProtocolAndBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 5
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	require.NoError(t, operation_setting.SetClaudeResponseFormatGroups(`["format-enabled"]`))
	t.Cleanup(func() {
		require.NoError(t, operation_setting.SetClaudeResponseFormatGroups(operation_setting.DefaultClaudeResponseFormatGroups))
	})
	const id = "msg_bdrk_streamfixture"
	const raw = `{"type":"message","role":"assistant","id":"` + id + `","model":"claude-opus-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":18,"output_tokens":4},"safeguard_results":[]}`
	const start = `{"type":"message_start","safeguard_results":[],"message":{"type":"message","role":"assistant","id":"` + id + `","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":18,"output_tokens":1},"safeguard_results":[]}}`
	const blockStart = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`
	const delta = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}`
	const blockStop = `{"type":"content_block_stop","index":0}`
	const lastUsage = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":18,"output_tokens":4,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}}`
	const end = `{"type":"message_stop"}`
	testStream := func(group string) (string, *dto.Usage) {
		t.Helper()
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		var events strings.Builder
		for _, event := range []string{start, blockStart, delta, blockStop, lastUsage, end} {
			events.WriteString("data: " + event + "\n\n")
		}
		response := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(events.String()))}
		usage, relayErr := ClaudeStreamHandler(c, response, &relaycommon.RelayInfo{
			RelayFormat: types.RelayFormatClaude, UsingGroup: group, IsStream: true, ChannelMeta: &relaycommon.ChannelMeta{},
		})
		require.Nil(t, relayErr)
		return recorder.Body.String(), usage
	}
	original, billingBefore := testStream("format-off")
	adapted, billingAfter := testStream("format-enabled")
	assert.Contains(t, original, "data: "+start)
	assert.Equal(t, billingBefore, billingAfter)
	assert.Equal(t, 18, billingAfter.PromptTokens)
	assert.Equal(t, 4, billingAfter.CompletionTokens)
	originalLines, adaptedLines := strings.Split(original, "\n"), strings.Split(adapted, "\n")
	require.Len(t, adaptedLines, len(originalLines))
	var adaptedStart string
	for i, line := range originalLines {
		if line == "data: "+start {
			adaptedStart = strings.TrimPrefix(adaptedLines[i], "data: ")
			continue
		}
		assert.Equal(t, line, adaptedLines[i], "only message_start data may be adapted")
	}
	require.NotEmpty(t, adaptedStart)
	assert.JSONEq(t, `{"type":"message_start","safeguard_results":[],"message":{"type":"message","role":"assistant","id":"`+claudePublicMessageAlias(id)+`","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":18,"output_tokens":1,"inference_geo":null,"speed":null},"diagnostics":null,"safeguard_results":[]}}`, adaptedStart)

	for _, tc := range []struct {
		format types.RelayFormat
		status int
		shape  bool
	}{
		{types.RelayFormatClaude, http.StatusOK, true},
		{types.RelayFormatClaude, http.StatusBadGateway, false},
		{types.RelayFormatOpenAI, http.StatusOK, false},
	} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		// The SDK passes a nil http.Response; the HTTP adapter passes its status.
		var response *http.Response
		if !tc.shape {
			response = &http.Response{StatusCode: tc.status}
		}
		info := &relaycommon.RelayInfo{RelayFormat: tc.format, UsingGroup: "format-enabled", ChannelMeta: &relaycommon.ChannelMeta{}}
		originalUsage := &ClaudeResponseInfo{}
		require.Nil(t, HandleClaudeResponseData(c, info, originalUsage, response, []byte(raw)))
		assert.Equal(t, tc.status, recorder.Code)
		assert.Equal(t, 18, originalUsage.Usage.PromptTokens)
		assert.Equal(t, 4, originalUsage.Usage.CompletionTokens)
		if tc.shape {
			assert.Contains(t, recorder.Body.String(), claudePublicMessageAlias(id), "stream and JSON must agree on the alias")
		} else {
			assert.NotContains(t, recorder.Body.String(), `"diagnostics"`)
			assert.NotContains(t, recorder.Body.String(), claudePublicMessageAlias(id))
		}
	}
}
