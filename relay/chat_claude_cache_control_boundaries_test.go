package relay

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/aws"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestChatClaudeCacheControlHistoryBoundaries(t *testing.T) {
	const model = "claude-cache-wire"
	t.Run("single_text_and_tools", func(t *testing.T) {
		const input = `{"model":"claude-cache-wire","messages":[
			{"role":"system","content":"lead"},
			{"role":"system","content":"stable","cache_control":{"type":"ephemeral","ttl":"1h"}},
			{"role":"system","content":"tail"},
			{"role":"user","content":"go"},
			{"role":"assistant","content":"look up","tool_calls":[{"id":"tc1","type":"function","function":{"name":"lookup","arguments":"{}"},"cache_control":{"type":"ephemeral","ttl":"5m"}}]},
			{"role":"tool","tool_call_id":"tc1","content":"result","cache_control":{"type":"ephemeral"}}
		],"tools":[{"type":"function","function":{"name":"lookup"},"cache_control":{"type":"ephemeral","ttl":"1h"}}]}`
		wire := captureChatClaudeCacheControlWire(t, model, input)
		assert.JSONEq(t, `[{"type":"text","text":"lead"},{"type":"text","text":"stable","cache_control":{"type":"ephemeral","ttl":"1h"}},{"type":"text","text":"tail"}]`, gjson.GetBytes(wire, "system").Raw)
		assert.JSONEq(t, `[{"role":"user","content":"go"},{"role":"assistant","content":[{"type":"text","text":"look up"},{"type":"tool_use","id":"tc1","name":"lookup","input":{},"cache_control":{"type":"ephemeral","ttl":"5m"}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tc1","content":"result","cache_control":{"type":"ephemeral"}}]}]`, gjson.GetBytes(wire, "messages").Raw)
		assert.JSONEq(t, `[{"name":"lookup","input_schema":{"type":"object","properties":{}},"cache_control":{"type":"ephemeral","ttl":"1h"}}]`, gjson.GetBytes(wire, "tools").Raw)
		assert.False(t, gjson.GetBytes(wire, "cache_control").Exists())
	})
	t.Run("keep_assistant_block_not_nested_lookalikes", func(t *testing.T) {
		const input = `{"model":"claude-cache-wire","cache_control":null,"messages":[
			{"role":"user","content":"question"},
			{"role":"assistant","content":[{"type":"text","text":"answer","cache_control":{"type":"ephemeral","ttl":"1h"}},{"type":"text","text":"tail","metadata":{"cache_control":{"type":"ephemeral"}}}]},
			{"role":"user","content":[{"type":"text","text":"follow up","cache_control":null}]}
		],"tools":[{"type":"function","function":{"name":"inspect","parameters":{"type":"object","properties":{"cache_control":{"type":"string"}},"required":[]}}}]}`
		wire := captureChatClaudeCacheControlWire(t, model, input)
		assert.JSONEq(t, `[{"role":"user","content":"question"},{"role":"assistant","content":[{"type":"text","text":"answer","cache_control":{"type":"ephemeral","ttl":"1h"}},{"type":"text","text":"tail"}]},{"role":"user","content":[{"type":"text","text":"follow up"}]}]`, gjson.GetBytes(wire, "messages").Raw)
		assert.False(t, gjson.GetBytes(wire, "cache_control").Exists())
		assert.False(t, gjson.GetBytes(wire, "tools.0.cache_control").Exists())
		assert.Equal(t, "string", gjson.GetBytes(wire, "tools.0.input_schema.properties.cache_control.type").String())
	})
}

func TestChatClaudeCacheControlBedrockRuntime(t *testing.T) {
	const input = `{"model":"claude-cache-wire","cache_control":{"type":"ephemeral"},"messages":[{"role":"user","content":[{"type":"text","text":"prefix","cache_control":{"type":"ephemeral","ttl":"5m"}}]}]}`
	var req dto.GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(input, &req))
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, OriginModelName: req.Model, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: req.Model}}
	up, err := (&aws.Adaptor{}).ConvertOpenAIRequest(nil, info, &req)
	require.NoError(t, err)
	wire, err := common.Marshal(up)
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(wire, "cache_control").Exists(), "no automatic marker on traditional Bedrock Runtime")
	assert.JSONEq(t, `{"type":"ephemeral","ttl":"5m"}`, gjson.GetBytes(wire, "messages.0.content.0.cache_control").Raw)
}
