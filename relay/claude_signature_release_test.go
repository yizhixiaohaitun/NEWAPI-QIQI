package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

// Exercise Xingai's supported paired client-tool continuation. The system
// instruction is a native Messages field; unlike the development branch,
// Xingai does not recover mixed tool results or in-band system turns.
func TestClaudeSignatureReleaseGate(t *testing.T) {
	body := []byte(`{"model":"claude-opus-5-5","max_tokens":512,"stream":true,"system":"local release fixture","thinking":{"type":"adaptive"},"output_config":{"effort":"medium"},"messages":[{"role":"user","content":"previous request"},{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"opaque-completed"},{"type":"text","text":"previous answer"}]},{"role":"user","content":"continue using tools"},{"role":"assistant","content":[{"type":"thinking","thinking":"partly recorded","signature":""},{"type":"tool_use","id":"tool-a","name":"local","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-a","content":"result a"}]},{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"opaque-active"},{"type":"tool_use","id":"tool-b","name":"local","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"tool-b","content":"result b"}]}]}`)
	// Anthropic HTTP and Bedrock SDK, stream and non-stream: compare the
	// actual retry to the first outbound body and assert only thinking was
	// removed, exactly once, with the correct recovery audit event.
	runClaudeToolSignatureReplay(t, body, 3, true)
}

// Rebuild a tool continuation using only the client-visible frames, then
// verify the actual second outbound HTTP body. These strings are synthetic
// opaque values, not provider signatures or session data.
func TestClaudeSignatureNativeToolRoundTrip(t *testing.T) {
	setupSignatureBilling(t)
	service.InitHttpClient()
	initial := []byte(`{"model":"claude-opus-5-5","max_tokens":512,"stream":true,"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"begin"}]}`)
	frames := []string{
		`{"type":"message_start","message":{"id":"synthetic-message","type":"message","role":"assistant","model":"claude-opus-5-5","content":[],"usage":{"input_tokens":1,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"opaque-signature-one+/="}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"thinking_delta","thinking":"work"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"signature_delta","signature":"opaque-signature-two+/="}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"tool-a","name":"local","input":{}}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":1,"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	}
	var mu sync.Mutex
	var requests [][]byte
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		mu.Lock()
		requests = append(requests, body)
		first := len(requests) == 1
		mu.Unlock()
		if !first {
			writeSignatureSuccess(w, false, true)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range frames {
			_, _ = io.WriteString(w, "data: "+frame+"\n\n")
		}
	}))
	defer upstream.Close()

	c, info, first := signatureTestContext(t, initial, upstream.URL, false, true, false, true)
	common.SetContextKey(c, constant.ContextKeyChannelId, 0)
	require.Nil(t, ClaudeHelper(c, info))

	var blocks []map[string]any
	var delivered []string
	for _, line := range strings.Split(first.Body.String(), "\n") {
		data, ok := strings.CutPrefix(line, "data: ")
		if !ok {
			continue
		}
		delivered = append(delivered, data)
		var frame struct {
			Type  string
			Index int
			Block map[string]any `json:"content_block"`
			Delta map[string]any
		}
		require.NoError(t, common.UnmarshalJsonStr(data, &frame))
		switch frame.Type {
		case "content_block_start":
			require.Len(t, blocks, frame.Index)
			blocks = append(blocks, frame.Block)
		case "content_block_delta":
			require.GreaterOrEqual(t, frame.Index, 0)
			require.Less(t, frame.Index, len(blocks))
			switch frame.Delta["type"] {
			case "thinking_delta":
				blocks[frame.Index]["thinking"] = frame.Delta["thinking"]
			case "signature_delta":
				blocks[frame.Index]["signature"] = frame.Delta["signature"]
			}
		}
	}
	require.Len(t, delivered, len(frames))
	for i := range frames {
		require.JSONEq(t, frames[i], delivered[i], "native frame %d changed", i)
	}
	require.Len(t, blocks, 3)

	var request map[string]any
	require.NoError(t, common.Unmarshal(initial, &request))
	messages := []any{
		request["messages"].([]any)[0],
		map[string]any{"role": "assistant", "content": blocks},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "tool-a", "content": "ok"}}},
	}
	request["messages"] = messages
	continued, err := common.Marshal(request)
	require.NoError(t, err)
	c, info, reply := signatureTestContext(t, continued, upstream.URL, false, true, false, true)
	common.SetContextKey(c, constant.ContextKeyChannelId, 0)
	require.Nil(t, ClaudeHelper(c, info))
	require.Contains(t, reply.Body.String(), "hello")

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, requests, 2)
	var sent struct{ Messages json.RawMessage }
	require.NoError(t, common.Unmarshal(requests[1], &sent))
	want, err := common.Marshal(messages)
	require.NoError(t, err)
	require.JSONEq(t, string(want), string(sent.Messages))
}
