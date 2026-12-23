package relay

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
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const toolPolicy = `{"enabled":true,"channel_ids":[71],"model_patterns":["^gpt-6[.]1-terra$","^gpt-5$"]}`
const toolFields = `,"parallel_tool_calls":false,"tools":[{"type":"function","function":{"name":"find","strict":false,"description":"search","parameters":{"type":"object"}}}],"tool_choice":{"type":"function","function":{"name":"find"}}`
const history = `,{"role":"assistant","content":null,"tool_calls":[{"type":"function","id":"call_a","function":{"name":"find","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_a","content":"found"}`

func TestChatToolBridgeRoute(t *testing.T) {
	service.InitHttpClient()
	s := model_setting.GetGlobalSettings()
	old := *s
	t.Cleanup(func() { *s = old })
	const chat = "/v1/chat/completions"
	const responses = "/v1/responses"
	for _, tc := range []struct{ name, model, extra, want string }{
		{"terra", "gpt-6.1-terra", toolFields, responses},
		{"mapped", "gpt-5", toolFields, responses},
		{"history", "gpt-5", "", responses},
		{"other", "other", toolFields, chat},
		{"disabled", "gpt-5", toolFields, chat},
		{"channel", "gpt-5", toolFields, chat},
		{"allChannels", "gpt-5", toolFields, chat},
		{"badFunction", "gpt-5", strings.Replace(toolFields, `"strict"`, `"unsupported"`, 1), chat},
		{"badHistory", "gpt-5", "", chat},
		{"override", "gpt-5", toolFields, chat},
		{"globalPass", "gpt-5", toolFields, chat},
		{"autoOff", "gpt-5", toolFields, chat},
		{"pass", "gpt-5", toolFields, chat},
		{"unknown", "gpt-5", toolFields + `,"extra":1`, chat},
		{"plain", "other", "", responses},
		{"forced", "gpt-5", toolFields, responses},
		{"native", "gpt-5", "", responses},
	} {
		t.Run(tc.name, func(t *testing.T) {
			*s = model_setting.GlobalSettings{AutoChatToResponsesEnabled: tc.name != "autoOff" && tc.name != "forced"}
			key := "auto_chat_tools_to_responses_policy"
			if tc.name == "forced" {
				key = "chat_completions_to_responses_policy"
			}
			if tc.name != "disabled" {
				require.NoError(t, config.UpdateConfigFromMap(s, map[string]string{key: toolPolicy}))
			}
			s.AutoChatToolsToResponsesPolicy.AllChannels = tc.name == "allChannels"
			s.PassThroughRequestEnabled = tc.name == "globalPass"
			var paths []string
			var sent []byte
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.Method+" "+r.URL.Path)
				sent, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(400)
				io.WriteString(w, `{"error":{"message":"local rejection","type":"invalid_request_error"}}`)
			}))
			defer server.Close()
			messages := `{"role":"user","content":"query"}`
			if tc.name == "history" {
				messages += history
			} else if tc.name == "badHistory" {
				messages += strings.Replace(history, `"id":"call_a"`, `"id":""`, 1)
			}
			body := `{"model":"` + tc.model + `","messages":[` + messages + `]` + tc.extra + `}`
			var req dto.Request = &dto.GeneralOpenAIRequest{}
			format := types.RelayFormatOpenAI
			path := chat
			if tc.name == "native" {
				path = responses
				format = types.RelayFormatOpenAIResponses
				req = &dto.OpenAIResponsesRequest{}
				body = `{"model":"gpt-5","input":"query"}`
			}
			require.NoError(t, common.UnmarshalJsonStr(body, req))
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", path, strings.NewReader(body))
			id := 71
			if tc.name == "channel" {
				id++
			}
			common.SetContextKey(c, constant.ContextKeyChannelId, id)
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, tc.model)
			if tc.name == "override" {
				common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"temperature": 0.5})
			}
			if tc.name == "pass" {
				common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{PassThroughBodyEnabled: true})
			}
			if tc.name == "mapped" {
				c.Set("model_mapping", `{"gpt-5":"upstream-5"}`)
			}
			info, err := relaycommon.GenRelayInfo(c, format, req, nil)
			require.NoError(t, err)
			var result *types.NewAPIError
			if path == chat {
				result = TextHelper(c, info)
			} else {
				result = ResponsesHelper(c, info)
			}
			require.NotNil(t, result)
			require.Equal(t, 400, result.StatusCode)
			require.Contains(t, result.Error(), "local rejection")
			require.Equal(t, []string{"POST " + tc.want}, paths)
			wire := gjson.ParseBytes(sent)
			if tc.name == "mapped" {
				require.Equal(t, "upstream-5", wire.Get("model").String())
			}
			if tc.name == "history" {
				require.Equal(t, "call_a", wire.Get(`input.#(type=="function_call").call_id`).String())
				require.Equal(t, "{}", wire.Get(`input.#(type=="function_call").arguments`).String())
				require.Equal(t, "call_a", wire.Get(`input.#(type=="function_call_output").call_id`).String())
				require.Equal(t, "found", wire.Get(`input.#(type=="function_call_output").output`).String())
			}
			if tc.want == responses && tc.extra != "" {
				for k, v := range map[string]string{"input.0.content": "query", "tools.0.name": "find", "tools.0.description": "search", "tools.0.parameters.type": "object", "tools.0.strict": "false", "tool_choice.name": "find", "parallel_tool_calls": "false"} {
					require.Equal(t, v, wire.Get(k).String(), k)
				}
			}
		})
	}
}

// Exercise the real adaptor and return conversion without invoking quota settlement.
func TestChatToolBridgeReply(t *testing.T) {
	service.InitHttpClient()
	old := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = old })
	const call = `{"type":"function_call","id":"fc_a","call_id":"call_a","name":"find","arguments":"{}"}`
	const message = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}`
	for _, mode := range []string{"json", "stream", "followup"} {
		t.Run(mode, func(t *testing.T) {
			stream := mode == "stream"
			item := call
			msgs := `{"role":"user","content":"query"}`
			if mode == "followup" {
				msgs += history
				item = message
			}
			reply := `{"id":"resp_a","model":"gpt-5","status":"completed","output":[` + item + `],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`
			kind := "application/json"
			if stream {
				kind = "text/event-stream"
				reply = strings.Join([]string{
					`data: {"type":"response.created","response":{"id":"resp_a","model":"gpt-5"}}`,
					`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_a","call_id":"call_a","name":"find"}}`,
					`data: {"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":"{"}`,
					`data: {"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":"}"}`,
					`data: {"type":"response.completed","response":` + reply + `}`, `data: [DONE]`, ""}, "\n\n")
			}
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				w.Header().Set("Content-Type", kind)
				io.WriteString(w, reply)
			}))
			defer server.Close()
			body := `{"model":"gpt-5","messages":[` + msgs + `]` + toolFields + `}`
			req := &dto.GeneralOpenAIRequest{}
			require.NoError(t, common.UnmarshalJsonStr(body, req))
			req.Stream = &stream
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(body))
			common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, req.Model)
			info, err := relaycommon.GenRelayInfo(c, types.RelayFormatOpenAI, req, nil)
			require.NoError(t, err)
			info.InitChannelMeta(c)
			info.ShouldIncludeUsage = true
			info.DisablePing = true
			adaptor := GetAdaptor(info.ApiType)
			adaptor.Init(info)
			usage, apiErr := chatCompletionsViaResponses(c, info, adaptor, req)
			require.Nil(t, apiErr)
			require.Equal(t, []string{"/v1/responses"}, paths)
			require.Equal(t, 5, usage.TotalTokens)
			out := rec.Body.String()
			require.Contains(t, out, `"role":"assistant"`)
			require.Contains(t, out, `"prompt_tokens":2`)
			require.Contains(t, out, `"completion_tokens":3`)
			if mode == "followup" {
				require.Contains(t, out, `"finish_reason":"stop"`)
				require.Contains(t, out, `"content":"ok"`)
				return
			}
			require.Contains(t, out, `"finish_reason":"tool_calls"`)
			require.Contains(t, out, `"id":"call_a"`)
			require.Contains(t, out, `"name":"find"`)
			if !stream {
				require.Equal(t, "chat.completion", gjson.Get(out, "object").String())
				require.Equal(t, "{}", gjson.Get(out, "choices.0.message.tool_calls.0.function.arguments").String())
				return
			}
			require.True(t, strings.HasSuffix(strings.TrimSpace(out), "data: [DONE]"))
			require.Equal(t, 1, strings.Count(out, "[DONE]"))
			var args string
			for _, line := range strings.Split(out, "\n") {
				if strings.HasPrefix(line, "data: {") {
					chunk := gjson.Parse(strings.TrimPrefix(line, "data: "))
					require.Equal(t, "chat.completion.chunk", chunk.Get("object").String())
					args += chunk.Get("choices.0.delta.tool_calls.0.function.arguments").String()
				}
			}
			require.Equal(t, "{}", args)
		})
	}
}
