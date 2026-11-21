package openai

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const responsesErrorTestPrelude = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"buffered\",\"status\":\"in_progress\"}}\n\n"

func TestOaiResponsesStreamHandlerPreservesExplicitErrorDetails(t *testing.T) {
	for _, tc := range []struct {
		name, frame, code, message string
		status                     int
	}{
		{"sse_header_only", "event: error\n: comment\ndata: {\"code\":\"rate_limit_exceeded\",\"message\":\"provider says wait\"}\n\n", "rate_limit_exceeded", "provider says wait", http.StatusTooManyRequests},
		{"sse_header_with_nested_provider_type_and_numeric_code", "event: response.error\r\ndata: {\"error\":{\"type\":\"rate_limit_error\",\"code\":429}}\r\n\r\n", "429", "", http.StatusTooManyRequests},
		{"sse_header_code_only", "event: response.failed\ndata: {\"code\":\"context_length_exceeded\"}\n\n", "context_length_exceeded", "", http.StatusBadRequest},
		{"nested_code_only", `data: {"type":"response.failed","response":{"error":{"code":"context_window_exceeded"}},"error":{"message":"wrapper failed"}}` + "\n", "context_window_exceeded", "", http.StatusBadRequest},
		{"empty_nested_error_does_not_mask_code", `data: {"type":"response.error","response":{"error":{}},"error":{"code":"rate_limit_exceeded"}}` + "\n", "rate_limit_exceeded", "", http.StatusTooManyRequests},
		{"numeric_code_is_not_rounded", `data: {"type":"response.failed","response":{"error":{"code":9007199254740993}}}` + "\n", "9007199254740993", "", http.StatusBadGateway},
		{"json_event_type_is_not_an_error_detail", `data: {"type":"response.failed","response":{"error":{"code":null}}}` + "\n", "bad_response", "upstream Responses stream returned response.failed", http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enableResponsesStreamRetryForTest(t)
			c, recorder, resp, info := newResponsesStreamTestContext(t, responsesErrorTestPrelude+tc.frame)
			usage, relayErr := OaiResponsesStreamHandler(c, info, resp)
			require.NotNil(t, relayErr)
			assert.Nil(t, usage)
			assert.Equal(t, tc.status, relayErr.StatusCode)
			assert.Equal(t, tc.code, string(relayErr.GetErrorCode()))
			assert.Equal(t, tc.message, relayErr.Error())
			assert.True(t, info.ResponsesStreamErrorBeforeCommit)
			assert.False(t, c.Writer.Written())
			assert.Empty(t, recorder.Body.String())
		})
	}
}

func TestOaiResponsesStreamHandlerDoesNotInferErrorOrEmptyOutputFromNotice(t *testing.T) {
	const notice = `data: {"code":"rate_limit_exceeded","message":"ordinary provider notice"}` + "\n"
	for name, prelude := range map[string]string{
		"non_terminal_header":       "event: response.in_progress\n",
		"orphan_header":             "event: error\n\n",
		"single_use_header":         "event: error\ndata: {\"type\":\"response.in_progress\"}\n",
		"empty_data_line":           "event: error\ndata:\n",
		"conflicting_provider_type": "event: response.error\ndata: {\"type\":\"rate_limit_error\",\"code\":429}\n",
	} {
		t.Run(name, func(t *testing.T) {
			enableResponsesStreamRetryForTest(t)
			body := prelude + notice + "\n" + `data: {"type":"response.failed","response":{"error":{"code":"rate_limit_exceeded"}}}` + "\n"
			c, recorder, resp, info := newResponsesStreamTestContext(t, body)
			usage, relayErr := OaiResponsesStreamHandler(c, info, resp)
			require.Nil(t, relayErr, "unknown notice retains the existing conservative commit boundary")
			require.NotNil(t, usage)
			assert.Contains(t, recorder.Body.String(), notice)
			assert.Contains(t, recorder.Body.String(), "event: response.failed\n")
			assert.False(t, info.ResponsesStreamErrorBeforeCommit)
			require.Len(t, info.StreamStatus.UpstreamErrors(), 1)
		})
	}
}

func TestOaiResponsesStreamHandlerStopsAfterDeliveringTerminalError(t *testing.T) {
	const partial = "event: error\n" + `data: {"type":"response.output_text.delta","delta":"partial answer"}` + "\n\n"
	const repeated = "event: response.failed\n" + `data: {"code":"server_error","message":"duplicate terminal frame"}` + "\n\n"
	for _, tc := range []struct {
		name, prelude, event, failure, expectedFrame, forbidden string
		disabled                                                bool
	}{
		{"after_text", partial, "error", `{"code":"rate_limit_exceeded","message":"provider says wait"}`, `{"code":"rate_limit_exceeded","message":"provider says wait"}`, "", false},
		{"same_frame_audit", "", "response.failed", `{"code":"rate_limit_exceeded","safeguard_results":[{"flag":"local-fixture"}]}`, `{"code":"rate_limit_exceeded","safeguard_results":[{"flag":"local-fixture"}]}`, "", false},
		{"retry_disabled", "", "response.error", `{"code":429}`, `{"code":429}`, "", true},
		{"group_privacy", partial, "error", `{"code":"permission_denied","message":"无权访问 streamed-secret 分组","metadata":{"group":"streamed-secret"}}`, `"code":"permission_denied"`, "streamed-secret", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enableResponsesStreamRetryForTest(t)
			operation_setting.GetQiqiSetting().ResponsesStreamErrorRetryEnabled = !tc.disabled
			c, recorder, resp, info := newResponsesStreamTestContext(t, "")
			// The upstream sends a terminal error and does not close its body. The
			// gateway must send one failure, finish, and close the upstream reader.
			ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
			t.Cleanup(cancel)
			c.Request = c.Request.WithContext(ctx)
			reader, writer := io.Pipe()
			t.Cleanup(func() { _ = writer.Close() })
			resp.Body = reader
			go func() {
				_, _ = io.WriteString(writer, tc.prelude+"event: "+tc.event+"\ndata: "+tc.failure+"\n\n"+repeated)
			}()

			usage, relayErr := OaiResponsesStreamHandler(c, info, resp)
			require.Nil(t, relayErr)
			require.NotNil(t, usage)
			require.NoError(t, ctx.Err(), "terminal error must not wait for upstream EOF or downstream cancellation")
			output := recorder.Body.String()
			assert.Equal(t, 1, strings.Count(output, "event: "+tc.event+"\n"))
			assert.Equal(t, 1, strings.Count(output, tc.expectedFrame))
			assert.NotContains(t, output, "duplicate terminal frame")
			if tc.prelude != "" {
				assert.Contains(t, output, "partial answer")
				assert.Positive(t, usage.CompletionTokens)
			}
			if tc.forbidden != "" {
				assert.NotContains(t, output, tc.forbidden)
			}
			assert.False(t, info.ResponsesStreamErrorBeforeCommit)
			require.Len(t, info.StreamStatus.UpstreamErrors(), 1)
		})
	}
}
