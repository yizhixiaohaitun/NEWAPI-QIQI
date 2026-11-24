package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeResponseFormatBedrockSDK(t *testing.T) {
	setupSignatureBilling(t)
	service.InitHttpClient()
	common.OptionMapRWMutex.RLock()
	original := common.OptionMap[operation_setting.ClaudeResponseFormatGroupsOption]
	common.OptionMapRWMutex.RUnlock()
	if original == "" {
		original = operation_setting.DefaultClaudeResponseFormatGroups
	}
	t.Cleanup(func() { require.NoError(t, operation_setting.SetClaudeResponseFormatGroups(original)) })
	require.NoError(t, operation_setting.SetClaudeResponseFormatGroups(`["shape-enabled"]`))

	const id = "msg_bdrk_localformatfixture"
	const request = `{"model":"claude-opus-5-5","max_tokens":256,"messages":[{"role":"user","content":"Reply with exactly OK."}]}`
	const providerMessage = `{"type":"message","role":"assistant","id":"` + id + `","model":"claude-opus-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":18,"output_tokens":4},"safeguard_results":[]}`
	const providerStart = `{"type":"message","role":"assistant","id":"` + id + `","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":18,"output_tokens":0},"safeguard_results":[]}`
	const providerDelta = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`
	for _, tc := range []struct {
		group   string
		enabled bool
	}{
		{"shape-enabled", true},
		{"shape-control", false},
	} {
		t.Run(tc.group, func(t *testing.T) {
			var nonStreamCalls, streamCalls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/invoke"):
					nonStreamCalls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, providerMessage)
				case strings.HasSuffix(r.URL.Path, "/invoke-with-response-stream"):
					streamCalls.Add(1)
					w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
					enc := eventstream.NewEncoder()
					for _, event := range []string{
						`{"type":"message_start","message":` + providerStart + `}`,
						`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
						`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}`,
						`{"type":"content_block_stop","index":0}`,
						providerDelta,
						`{"type":"message_stop"}`,
					} {
						payload, err := common.Marshal(map[string][]byte{"bytes": []byte(event)})
						if !assert.NoError(t, err) || !assert.NoError(t, enc.Encode(w, eventstream.Message{Headers: eventstream.Headers{
							{Name: ":message-type", Value: eventstream.StringValue("event")},
							{Name: ":event-type", Value: eventstream.StringValue("chunk")},
							{Name: ":content-type", Value: eventstream.StringValue("application/json")},
						}, Payload: payload})) {
							return
						}
					}
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(upstream.Close)
			target, err := url.Parse(upstream.URL)
			require.NoError(t, err)
			client := service.GetHttpClient()
			transport := client.Transport
			client.Transport = signatureLoopbackTransport{target: target, base: upstream.Client().Transport}
			t.Cleanup(func() { client.Transport = transport })

			c, info, recorder := signatureTestContext(t, []byte(request), upstream.URL, true, false, false, true)
			info.UsingGroup = tc.group
			require.Nil(t, ClaudeHelper(c, info))
			require.Equal(t, http.StatusOK, recorder.Code)
			var body map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
			actualID := common.JsonRawMessageToString(body["id"])
			if tc.enabled {
				assert.Regexp(t, `^msg_01[0-9A-Za-z]{22}$`, actualID)
				assert.JSONEq(t, `{"type":"message","role":"assistant","id":"`+actualID+`","model":"claude-opus-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":{"input_tokens":18,"output_tokens":4,"inference_geo":null,"speed":null},"diagnostics":null}`, recorder.Body.String())
			} else {
				assert.Equal(t, providerMessage, recorder.Body.String())
			}

			c, info, recorder = signatureTestContext(t, []byte(request), upstream.URL, true, true, false, true)
			info.UsingGroup = tc.group
			require.Nil(t, ClaudeHelper(c, info))
			require.Equal(t, http.StatusOK, recorder.Code)
			var message json.RawMessage
			var finalDelta string
			for _, line := range strings.Split(recorder.Body.String(), "\n") {
				payload, ok := strings.CutPrefix(line, "data: ")
				if !ok || !strings.HasPrefix(payload, "{") {
					continue
				}
				var event struct {
					Type    string          `json:"type"`
					Message json.RawMessage `json:"message"`
				}
				require.NoError(t, common.UnmarshalJsonStr(payload, &event))
				if event.Type == "message_start" {
					require.Nil(t, message, "only one message_start should be sent")
					message = event.Message
				} else if event.Type == "message_delta" {
					require.Empty(t, finalDelta, "only one message_delta should be sent")
					finalDelta = payload
				}
			}
			require.NotEmpty(t, message)
			if tc.enabled {
				assert.JSONEq(t, `{"type":"message","role":"assistant","id":"`+actualID+`","model":"claude-opus-5-5","content":[],"stop_reason":null,"usage":{"input_tokens":18,"output_tokens":0,"inference_geo":null,"speed":null},"safeguard_results":[],"diagnostics":null}`, string(message))
			} else {
				assert.Equal(t, providerStart, string(message))
			}
			assert.Contains(t, recorder.Body.String(), `"text":"OK"`)
			// The existing Claude stream path fills input_tokens from message_start.
			// The result is the same with response format adaptation on or off.
			assert.JSONEq(t, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4,"input_tokens":18}}`, finalDelta)
			assert.EqualValues(t, 1, streamCalls.Load())
			assert.EqualValues(t, 1, nonStreamCalls.Load())
		})
	}
}
