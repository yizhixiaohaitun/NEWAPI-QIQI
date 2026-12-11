package advancedcustom

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdvancedCustomChatCacheControlRegression(t *testing.T) {
	const chatPath = "/v1/chat/completions"
	const messagesPath = "/v1/messages"
	const chat = `{
		"model":"cache-regression-test", "max_tokens":128,
		"cache_control":{"type":"ephemeral","ttl":"5m"},
		"messages":[
			{"role":"system","content":[
				{"type":"text","text":"system cached","cache_control":{"type":"ephemeral","ttl":"1h"}},
				{"type":"text","text":"system tail"}
			]},
			{"role":"user","content":[
				{"type":"text","text":"user lead"},
				{"type":"text","text":"user cached","cache_control":{"type":"ephemeral","ttl":"5m"}},
				{"type":"text","text":"user tail"}
			]}
		],
		"tools":[
			{"type":"function","function":{"name":"plain_tool","parameters":{"type":"object","properties":{},"required":[]}}},
			{"type":"function","cache_control":{"type":"ephemeral","ttl":"1h"},
			 "function":{"name":"cached_tool","parameters":{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}}}
		]
	}`
	const messages = `{
		"model":"cache-regression-test", "max_tokens":128,
		"cache_control":{"type":"ephemeral","ttl":"5m"},
		"system":[
			{"type":"text","text":"system cached","cache_control":{"type":"ephemeral","ttl":"1h"}},
			{"type":"text","text":"system tail"}
		],
		"messages":[{"role":"user","content":[
			{"type":"text","text":"user lead"},
			{"type":"text","text":"user cached","cache_control":{"type":"ephemeral","ttl":"5m"}},
			{"type":"text","text":"user tail"}
		]}],
		"tools":[
			{"name":"plain_tool","input_schema":{"type":"object","properties":{},"required":[]}},
			{"name":"cached_tool","input_schema":{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]},
			 "cache_control":{"type":"ephemeral","ttl":"1h"}}
		]
	}`
	var wantMessages map[string]any
	require.NoError(t, common.UnmarshalJsonStr(messages, &wantMessages))

	for _, tc := range []struct {
		name, path, converter, body string
		format                      types.RelayFormat
	}{
		{"chat_to_messages", chatPath, relayconvert.ConverterOpenAIChatToClaudeMessages, chat, types.RelayFormatOpenAI},
		{"native_messages", messagesPath, relayconvert.ConverterNone, messages, types.RelayFormatClaude},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := advancedCustomCacheControlWireBody(t, tc.format, tc.path, messagesPath, tc.converter, tc.body)
			// Compare complete arrays so markers cannot move to a neighbor or be added to an unmarked entry.
			for _, field := range []string{"cache_control", "system", "messages", "tools"} {
				assert.Equal(t, wantMessages[field], got[field], "upstream JSON field %q", field)
			}
		})
	}

	t.Run("chat_to_chat", func(t *testing.T) {
		got := advancedCustomCacheControlWireBody(t, types.RelayFormatOpenAI, chatPath, chatPath, relayconvert.ConverterNone, chat)
		assert.NotContains(t, got, "cache_control", "Chat JSON root")
		tools, ok := got["tools"].([]any)
		require.True(t, ok, "Chat tools must be an array")
		require.Len(t, tools, 2)
		for i, name := range []string{"plain_tool", "cached_tool"} {
			tool, ok := tools[i].(map[string]any)
			require.True(t, ok, "tools[%d] must be an object", i)
			assert.NotContains(t, tool, "cache_control", "tools[%d]", i)
			function, ok := tool["function"].(map[string]any)
			require.True(t, ok, "tools[%d].function must be an object", i)
			assert.Equal(t, name, function["name"], "tools[%d].function.name", i)
			assert.NotContains(t, function, "cache_control", "tools[%d].function", i)
		}
	})

	t.Run("chat_to_messages_unmarked", func(t *testing.T) {
		const unmarked = `{"model":"cache-regression-test","max_tokens":128,"messages":[{"role":"user","content":"plain request"}]}`
		got := advancedCustomCacheControlWireBody(t, types.RelayFormatOpenAI, chatPath, messagesPath, relayconvert.ConverterOpenAIChatToClaudeMessages, unmarked)
		assert.NotContains(t, got, "cache_control", "do not enable automatic caching on an unmarked request")
		assert.Equal(t, []any{map[string]any{"role": "user", "content": "plain request"}}, got["messages"])
	})
}

func advancedCustomCacheControlWireBody(t *testing.T, format types.RelayFormat, incomingPath, upstreamPath, converter, body string) map[string]any {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, incomingPath, strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	t.Cleanup(func() { common.CleanupBodyStorage(c) })
	parsed, err := helper.GetAndValidateRequest(c, format)
	require.NoError(t, err)

	info := &relaycommon.RelayInfo{
		Request:         parsed,
		RelayFormat:     format,
		RelayMode:       relayconstant.Path2RelayMode(incomingPath),
		RequestURLPath:  incomingPath,
		OriginModelName: "cache-regression-test",
		ChannelMeta: &relaycommon.ChannelMeta{
			ChannelType:       constant.ChannelTypeAdvancedCustom,
			UpstreamModelName: "cache-regression-test",
			ChannelOtherSettings: dto.ChannelOtherSettings{
				AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
					IncomingPath: incomingPath,
					UpstreamPath: upstreamPath,
					Converter:    converter,
					Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeNone},
				}}},
			},
		},
	}
	adaptor := &Adaptor{}
	adaptor.Init(info)

	// Keep the parsed ingress request on info; handler cloning is outside this adaptor test.
	var converted any
	switch req := parsed.(type) {
	case *dto.GeneralOpenAIRequest:
		working := *req
		converted, err = adaptor.ConvertOpenAIRequest(c, info, &working)
	case *dto.ClaudeRequest:
		working := *req
		converted, err = adaptor.ConvertClaudeRequest(c, info, &working)
	default:
		t.Fatalf("unexpected parsed request type %T", parsed)
	}
	require.NoError(t, err)
	wire, err := common.Marshal(converted)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, common.Unmarshal(wire, &got))
	require.NotNil(t, got, "upstream request must serialize to a JSON object")
	return got
}
