package openai

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesPartialFunctionCallRetryBoundary(t *testing.T) {
	const added = `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"item_1","call_id":"call_1","name":"run","arguments":""}}` + "\n\n"
	const delta = `data: {"type":"response.function_call_arguments.delta","item_id":"item_1","output_index":0,"delta":"partial_arguments","obfuscation":"padding"}` + "\n\n"
	const metadata = `data: {"type":"response.metadata","response_id":"resp_1","sequence_number":5,"metadata":{"openai_chatgpt_moderation_metadata":{"generation":{},"prompt":{"omnimod":{"outputs":[{}],"protection_type":"example"}},"tool_call":{},"tool_response":{}}}}` + "\n\n"
	const done = `data: {"type":"response.function_call_arguments.done","item_id":"item_1","output_index":0,"arguments":"partial_arguments"}` + "\n\n"
	const failure = `data: {"type":"error","message":"upstream failure"}` + "\n\n"
	for _, tc := range []struct {
		name      string
		body      string
		retryable bool
		contains  []string
	}{
		{"partial_error", added + delta + metadata + failure, true, nil},
		{"complete_success", added + delta + metadata + done, false, []string{"partial_arguments", "openai_chatgpt_moderation_metadata", "response.function_call_arguments.done"}},
		{"complete_then_error", added + delta + done + failure, false, []string{"partial_arguments", "upstream failure"}},
		{"mismatched_item", added + strings.Replace(delta, `"item_id":"item_1"`, `"item_id":"other"`, 1) + failure, false, []string{"partial_arguments", "upstream failure"}},
		{"unknown_metadata", added + delta + `data: {"type":"response.metadata","metadata":{"unknown":"visible"}}` + "\n\n" + failure, false, []string{"partial_arguments", "visible", "upstream failure"}},
		{"real_text_first", `data: {"type":"response.output_text.delta","delta":"visible_text"}` + "\n\n" + added + delta + metadata + failure, false, []string{"visible_text", "partial_arguments", "upstream failure"}},
		{"buffer_limit", added + strings.Replace(delta, "partial_arguments", strings.Repeat("x", upstreamStreamRetryBufferLimit), 1) + failure, false, []string{"upstream failure"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enableResponsesStreamRetryForTest(t)
			c, recorder, resp, info := newResponsesStreamTestContext(t, tc.body)
			_, err := OaiResponsesStreamHandler(c, info, resp)
			if tc.retryable {
				require.NotNil(t, err)
				assert.Equal(t, "upstream failure", err.ToOpenAIError().Message)
				assert.True(t, info.ResponsesStreamErrorBeforeCommit)
				assert.Empty(t, recorder.Body.String())
				return
			}
			require.Nil(t, err)
			assert.False(t, info.ResponsesStreamErrorBeforeCommit)
			for _, want := range tc.contains {
				assert.Contains(t, recorder.Body.String(), want)
			}
		})
	}
}
