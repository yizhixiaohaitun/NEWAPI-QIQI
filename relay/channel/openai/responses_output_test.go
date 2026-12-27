package openai

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesOutputJSON(t *testing.T) {
	const upstream = `{"id":"resp_1","previous_response_id":"prev","instructions":"channel\nclient","input":["history"],"tools":[{"type":"function","name":"f","description":"changed"},{"type":"function","name":"internal"}],"input_transformations":[],"metadata":{"input":false},"usage":{"input_tokens":20,"output_tokens":2,"total_tokens":22,"attribution":{"request_fields":{"instructions":5,"tools":4}}},"output":[{"type":"reasoning","encrypted_content":"opaque"},{"type":"function_call","arguments":"{}","call_id":"call_1","name":"f"}],"future":9007199254740993}`
	for _, mode := range []string{"official", "lean", "raw"} {
		t.Run(mode, func(t *testing.T) {
			c, recorder, resp, info := newResponsesStreamTestContext(t, upstream)
			resp.Header.Set("Content-Type", "application/json")
			resp.Header.Set("Content-Length", strconv.Itoa(len(upstream)))
			info.IsStream = false
			info.ResponsesOutputMode = mode
			request := &dto.OpenAIResponsesRequest{Instructions: json.RawMessage(`"client"`), Tools: json.RawMessage(`[{"type":"function","name":"f","description":"client tool"}]`)}
			info.Request = request
			info.ResponsesUsageInfo = &relaycommon.ResponsesUsageInfo{BuiltInTools: map[string]*relaycommon.BuildInToolInfo{"function": {}}}
			usage, apiErr := OaiResponsesHandler(c, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 22, usage.TotalTokens)
			assert.Equal(t, 2, info.BuiltInTools["function"].CallCount)
			assert.Equal(t, `"client"`, string(request.Instructions))
			body := recorder.Body.String()
			assert.Equal(t, strconv.Itoa(len(body)), recorder.Header().Get("Content-Length"))
			if mode == "raw" {
				require.Equal(t, upstream, body)
				return
			}
			var old, got map[string]json.RawMessage
			require.NoError(t, common.UnmarshalJsonStr(upstream, &old))
			require.NoError(t, common.UnmarshalJsonStr(body, &got))
			delete(old, "input")
			old["instructions"], old["tools"] = json.RawMessage(`null`), json.RawMessage(`[]`)
			if mode == "official" {
				old["instructions"], old["tools"] = request.Instructions, request.Tools
			}
			assert.Len(t, got, len(old))
			for k, field := range old {
				assert.JSONEq(t, string(field), string(got[k]), k)
			}
			assert.Equal(t, "9007199254740993", string(got["future"]))
		})
	}
}

func TestResponsesOutputOnlyClientDefinitions(t *testing.T) {
	client := &dto.OpenAIResponsesRequest{
		Instructions: json.RawMessage(`[{"role":"developer","content":"original"}]`),
		Tools:        json.RawMessage(`[{"type":"namespace","name":"N","tools":[{"type":"function","name":"f"}]},{"type":"mcp","server_label":"s","authorization":"private","headers":{"x-private":"value"}},{"type":"web_search"}]`),
	}
	info := &relaycommon.RelayInfo{Request: client, ResponsesOutputMode: "official"}
	got, err := formatResponsesOutput(info, `{"instructions":"overridden","tools":[{"type":"namespace","name":"N","tools":[{"type":"function","name":"f"},{"type":"function","name":"extra"}]},{"type":"mcp","server_label":"s","authorization":"hidden","headers":null}]}`, false)
	require.NoError(t, err)
	assert.JSONEq(t, `{"instructions":[{"role":"developer","content":"original"}],"tools":[{"type":"namespace","name":"N","tools":[{"type":"function","name":"f"}]},{"type":"mcp","server_label":"s"}]}`, got)
	for _, minimal := range []string{`{"status":"completed"}`, `{"instructions":null,"tools":[]}`} {
		got, err := formatResponsesOutput(info, minimal, false)
		require.NoError(t, err)
		assert.JSONEq(t, minimal, got)
	}
	info.Request = &dto.OpenAIResponsesRequest{}
	got, err = formatResponsesOutput(info, `{"instructions":"preset","tools":[{"type":"web_search"}],"input":"history"}`, false)
	require.NoError(t, err)
	assert.JSONEq(t, `{"instructions":null,"tools":[]}`, got)
}

func TestResponsesOutputSSE(t *testing.T) {
	enableResponsesStreamRetryForTest(t)
	const heartbeat = `{"type":"codex.client.keepalive"}`
	const delta = `{"type":"response.function_call_arguments.delta","sequence_number":3,"delta":"{\"input\":1}","item_id":"fc_1"}`
	const fields = `"id":"resp_1","instructions":"channel","tools":[{"type":"function","name":"f"},{"type":"function","name":"extra"}],"input":"history"`
	body := "data: " + heartbeat + "\n\n"
	for i, event := range []string{"response.created", "response.queued", "response.in_progress"} {
		body += fmt.Sprintf("event: %s\ndata: {\"type\":%q,\"sequence_number\":%d,\"response\":{%s,\"usage\":null}}\n\n", event, event, i, fields)
	}
	body += "data: " + delta + "\n\n" + `data: {"type":"response.completed","sequence_number":4,"response":{` + fields + `,"status":"completed","output":[{"type":"reasoning","encrypted_content":"opaque"}],"usage":{"input_tokens":20,"output_tokens":2,"total_tokens":22}}}` + "\n\n"
	for _, mode := range []string{"official", "lean", "raw"} {
		t.Run(mode, func(t *testing.T) {
			c, recorder, resp, info := newResponsesStreamTestContext(t, body)
			info.ResponsesOutputMode = mode
			info.Request = &dto.OpenAIResponsesRequest{Instructions: json.RawMessage(`"client"`), Tools: json.RawMessage(`[{"type":"function","name":"f"}]`)}
			info.ChannelSetting.InputTokenDeduction = 5
			info.UsingGroup = "default"
			usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			assert.Equal(t, 20, usage.PromptTokens)
			output := recorder.Body.String()
			assert.Contains(t, output, `"input_tokens":15`)
			assert.Contains(t, output, delta)
			assert.Contains(t, output, `"encrypted_content":"opaque"`)
			last := -1
			for i := 0; i < 5; i++ {
				seq := fmt.Sprintf(`"sequence_number":%d`, i)
				assert.Equal(t, 1, strings.Count(output, seq))
				pos := strings.Index(output, seq)
				assert.Greater(t, pos, last, "event %d out of order", i)
				last = pos
			}
			if mode == "raw" {
				assert.Contains(t, output, heartbeat)
				assert.Contains(t, output, `"channel"`)
				return
			}
			for _, hidden := range []string{"codex.client.keepalive", "history", "channel", "extra"} {
				assert.NotContains(t, output, hidden)
			}
			if mode == "official" {
				assert.Equal(t, 4, strings.Count(output, `"instructions":"client"`))
				assert.Equal(t, 4, strings.Count(output, `"name":"f"`))
			} else {
				assert.Equal(t, 4, strings.Count(output, `"instructions":null`))
				assert.Equal(t, 4, strings.Count(output, `"tools":[]`))
			}
		})
	}
}

func TestResponsesOutputKeepaliveDoesNotCommitBeforeRetry(t *testing.T) {
	enableResponsesStreamRetryForTest(t)
	const rateLimit = `data: {"type":"error","error":{"type":"too_many_requests","code":"rate_limit_exceeded","message":"rate limited"}}` + "\n\n"
	for _, mode := range []string{"official", "lean"} {
		for _, heartbeat := range []string{
			`data: {"type":"codex.client.keepalive"}`,
			"event: codex.client.keepalive\ndata: {}",
			"event: codex.client.keepalive\n" + `data: {"sequence_number":0}`,
			`data: {"type":"codex.client.keepalive","sequence_number":18446744073709551615}`,
		} {
			c, recorder, resp, info := newResponsesStreamTestContext(t, heartbeat+"\n\n"+rateLimit)
			info.ResponsesOutputMode = mode
			_, apiErr := OaiResponsesStreamHandler(c, info, resp)
			require.NotNil(t, apiErr, "%s: %s", mode, heartbeat)
			assert.Equal(t, http.StatusTooManyRequests, apiErr.StatusCode)
			assert.True(t, info.ResponsesStreamErrorBeforeCommit)
			assert.Empty(t, recorder.Body.String())
		}
	}
}

func TestResponsesOutputPreservesNonMarkersAndExtensionObjects(t *testing.T) {
	enableResponsesStreamRetryForTest(t)
	const name = "codex.client.keepalive"
	for _, seq := range []string{`null`, `-1`, `1.5`, `"1"`, `18446744073709551616`, `[]`, `{"safeguards":[{"blocked":true}]}`} {
		assert.False(t, isCodexKeepalive(name, "", `{"type":"codex.client.keepalive","sequence_number":`+seq+`}`), seq)
	}
	assert.False(t, isCodexKeepalive(name, "", `{"type":"codex.client.keepalive","safeguards":[]}`))
	assert.False(t, isCodexKeepalive("", name, `{"type":null}`))
	assert.False(t, isCodexKeepalive("response.queued", name, `{"type":"response.queued"}`))
	const audit = `{"type":"codex.client.keepalive","sequence_number":{"safeguards":[{"blocked":true}]}}`
	const future = `{"type":"response.future_tool_event","response":{"object":"tool_result","input":"actual argument","tools":[{"type":"future_tool"}]}}`
	const finish = `{"type":"response.incomplete","response":{"status":"incomplete","instructions":"channel","tools":[],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`
	body := "data: " + audit + "\n\ndata: " + future + "\n\ndata: " + finish + "\n\n"
	for _, mode := range []string{"official", "lean"} {
		c, recorder, resp, info := newResponsesStreamTestContext(t, body)
		info.ResponsesOutputMode = mode
		_, apiErr := OaiResponsesStreamHandler(c, info, resp)
		require.Nil(t, apiErr)
		assert.True(t, c.GetBool("upstream_moderation_committed"))
		assert.Contains(t, recorder.Body.String(), audit)
		assert.Contains(t, recorder.Body.String(), future)
		assert.Contains(t, recorder.Body.String(), `"instructions":null`)
		assert.NotContains(t, recorder.Body.String(), `"channel"`)
	}
}
