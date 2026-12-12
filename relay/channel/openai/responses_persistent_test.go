package openai

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesPersistentOverridesModelEffortSuffix(t *testing.T) {
	const body = `{
		"model":"gpt-6.3-astra-high", "previous_response_id":"resp_1",
		"input":[
			{"type":"function_call_output","call_id":"a","output":"ok"},
			{"type":"configuration_update","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}}
		],
		"tools":[{"type":"clock"}], "reasoning":{"experimental":{"persistent":{"deadline":"24h"}}}
	}`
	var req dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(body, &req))
	info := &relaycommon.RelayInfo{}
	converted, err := (&Adaptor{}).ConvertOpenAIResponsesRequest(nil, info, req)
	require.NoError(t, err)
	wire, err := common.Marshal(converted)
	require.NoError(t, err)
	assert.JSONEq(t, strings.Replace(body, "gpt-6.3-astra-high", "gpt-6.3-astra", 1), string(wire))
	assert.Empty(t, info.ReasoningEffort)
}

func TestResponsesPersistentEmptyDeadlineIsTerminal(t *testing.T) {
	enableResponsesStreamRetryForTest(t)
	const frame = `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"reasoning_deadline_exceeded"},"output":[],"usage":{"input_tokens":12,"output_tokens":0,"total_tokens":12}}}`
	c, recorder, resp, info := newResponsesStreamTestContext(t, "event: response.incomplete\ndata: "+frame+"\n\n")
	usage, err := OaiResponsesStreamHandler(c, info, resp)
	require.Nil(t, err)
	require.NotNil(t, usage)
	assert.Equal(t, 12, usage.PromptTokens)
	assert.Contains(t, recorder.Body.String(), `"reason":"reasoning_deadline_exceeded"`)
	assert.False(t, info.ResponsesStreamErrorBeforeCommit)
}
