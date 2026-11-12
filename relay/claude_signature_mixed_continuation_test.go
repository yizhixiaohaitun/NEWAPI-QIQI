package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func mixedSignatureFixture(t *testing.T) []byte {
	t.Helper()
	body := bytes.Replace([]byte(signatureToolRequest), []byte(`"tool_use_id":"b","content":"done"}`), []byte(`"tool_use_id":"b","content":"done"},{"type":"text","text":"client reminder","extension":900719925474099312345}`), 1)
	return body
}

func TestClaudeSignatureMixedContinuation(t *testing.T) {
	for _, mixed := range []bool{false, true} {
		for _, system := range []string{`"opaque system"`, `[{"type":"text","text":"keep","extension":900719925474099312345}]`} {
			for position := 0; position <= 4; position++ {
				t.Run(fmt.Sprintf("mixed=%t/position=%d/system=%s", mixed, position, system), func(t *testing.T) {
					body := []byte(signatureToolRequest)
					if mixed {
						body = mixedSignatureFixture(t)
					}
					var req map[string]json.RawMessage
					require.NoError(t, common.Unmarshal(body, &req))
					var msgs []json.RawMessage
					require.NoError(t, common.Unmarshal(req["messages"], &msgs))
					idx := position + 1
					msgs = append(msgs[:idx], append([]json.RawMessage{json.RawMessage(`{"role":"system","content":` + system + `}`)}, msgs[idx:]...)...)
					req["messages"], _ = common.Marshal(msgs)
					body, _ = common.Marshal(req)
					out, changed, lossy := prepareClaudeSignatureRecovery(body)
					require.True(t, changed)
					require.True(t, lossy)
					assertOnlyThinkingRemoved(t, body, out, 3)
				})
			}
		}
	}
	// The same mixed input is never eligible for the lossless historical policy.
	body := mixedSignatureFixture(t)
	out, changed := stripHistoricalClaudeThinking(body)
	require.False(t, changed)
	require.Equal(t, body, out)
}

func TestClaudeSignatureMixedContinuationRejects(t *testing.T) {
	for _, tc := range []struct{ name, old, replacement string }{
		{"unmatched result", `"tool_use_id":"b"`, `"tool_use_id":"missing"`},
		{"duplicate result", `"tool_use_id":"b"`, `"tool_use_id":"a"`},
		{"duplicate call", `"id":"b"`, `"id":"a"`},
		{"text before result", `{"type":"tool_result","tool_use_id":"b","content":"done"}`, `{"type":"text","text":"before"},{"type":"tool_result","tool_use_id":"b","content":"done"}`},
		{"null text", `"text":"client reminder"`, `"text":null`},
		{"missing text", `"text":"client reminder"`, `"not_text":"unknown"`},
		{"media input", `"type":"text","text":"client reminder"`, `"type":"image","source":{}`},
		{"server tool", `"type":"tool_use","id":"b"`, `"type":"server_tool_use","id":"b"`},
		{"unknown content", `"type":"text","text":"client reminder"`, `"type":"future_input"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := bytes.Replace(mixedSignatureFixture(t), []byte(tc.old), []byte(tc.replacement), 1)
			out, changed, lossy := prepareClaudeSignatureRecovery(body)
			require.False(t, changed)
			require.False(t, lossy)
			require.Equal(t, body, out)
		})
	}
	for _, system := range []string{`null`, `[]`, `[{"type":"image"}]`, `[{"type":"text","text":null}]`, `{}`} {
		t.Run("invalid system="+system, func(t *testing.T) {
			body := mixedSignatureFixture(t)
			body = append(append([]byte{}, body[:len(body)-2]...), []byte(`,{"role":"system","content":`+system+`}]}`)...)
			out, changed, lossy := prepareClaudeSignatureRecovery(body)
			require.False(t, changed)
			require.False(t, lossy)
			require.Equal(t, body, out)
		})
	}
	// System must not hide an unmatched pair or an assistant prefill.
	for _, tail := range []string{`,{"role":"assistant","content":[{"type":"text","text":"prefill"}]}`, `,{"role":"assistant","content":[{"type":"tool_use","id":"pending"}]}`} {
		body := mixedSignatureFixture(t)
		body = append(append([]byte{}, body[:len(body)-2]...), []byte(tail+`,{"role":"system","content":"keep"}]}`)...)
		out, changed, lossy := prepareClaudeSignatureRecovery(body)
		require.False(t, changed)
		require.False(t, lossy)
		require.Equal(t, body, out)
	}
}

func TestClaudeSignatureMixedAttachmentReplay(t *testing.T) {
	path := os.Getenv("NEWAPI_CLAUDE_MIXED_SIGNATURE_ATTACHMENT")
	if path == "" {
		t.Skip("set private attachment path for localhost replay")
	}
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "0cce9eb1f0617de1c4d0f6c7edf0aace110c6fec7d65c562bc1bf4263bb9aac0", fmt.Sprintf("%x", sha256.Sum256(body)))
	var req map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(body, &req))
	var msgs []json.RawMessage
	require.NoError(t, common.Unmarshal(req["messages"], &msgs))
	require.Len(t, msgs, 5)
	out, changed, lossy := prepareClaudeSignatureRecovery(body)
	require.True(t, changed)
	require.True(t, lossy)
	assertOnlyThinkingRemoved(t, body, out, 1)
	runClaudeToolSignatureReplay(t, body, 1, true)
	runMixedSignatureHTTP(t, body, 1, true)
}

func TestClaudeSignatureMixedHTTP(t *testing.T) {
	runMixedSignatureHTTP(t, mixedSignatureFixture(t), 3, false)
}

func runMixedSignatureHTTP(t *testing.T, body []byte, removed int, compareInitial bool) {
	t.Helper()
	setupSignatureBilling(t)
	service.InitHttpClient()
	for _, tc := range []struct {
		name                                                                               string
		status                                                                             int
		sse, ordinary, disabled, raw, flush, start, canceled, repeat, secondOther, reentry bool
		want                                                                               int
	}{
		{name: "http400", status: 400, want: 2}, {name: "http429", status: 429, want: 2}, {name: "http500", status: 500, want: 2},
		{name: "sse error", status: 200, sse: true, want: 2}, {name: "success unchanged", status: 200, want: 1},
		{name: "ordinary500", status: 500, ordinary: true, want: 1}, {name: "compat off", status: 400, disabled: true, want: 1},
		{name: "raw", status: 400, raw: true, want: 1}, {name: "flushed", status: 400, flush: true, want: 1},
		{name: "stream started", status: 200, sse: true, start: true, want: 1},
		{name: "canceled", status: 400, canceled: true, want: 1},
		{name: "second error retained", status: 400, secondOther: true, want: 2},
		{name: "repeat stops", status: 400, repeat: true, want: 2}, {name: "same channel reentry", status: 400, repeat: true, reentry: true, want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var bodies [][]byte
			var mu sync.Mutex
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, e := io.ReadAll(r.Body)
				if e != nil {
					w.WriteHeader(500)
					return
				}
				mu.Lock()
				bodies = append(bodies, b)
				count := len(bodies)
				mu.Unlock()
				if !tc.sse && tc.status == 200 || count > 1 && !tc.repeat && !tc.secondOther {
					writeSignatureSuccess(w, false, true)
					return
				}
				if tc.canceled {
					defer cancel()
				}
				message := signatureValidationMessage
				if tc.secondOther && len(bodies) > 1 {
					message = "second different error"
				}
				if tc.ordinary {
					message = "ordinary internal error"
				}
				payload, _ := common.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": message}})
				if tc.sse {
					w.Header().Set("Content-Type", "text/event-stream")
					if tc.start {
						_, _ = io.WriteString(w, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"local\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-5-5\",\"content\":[],\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n")
					}
					_, _ = io.WriteString(w, "event: error\ndata: "+string(payload)+"\n\n")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write(payload)
			}))
			defer upstream.Close()
			c, info, recorder := signatureTestContext(t, body, upstream.URL, false, true, tc.raw, !tc.disabled)
			common.SetContextKey(c, constant.ContextKeyChannelId, 0)
			if tc.canceled {
				c.Request = c.Request.WithContext(ctx)
			}
			if tc.flush {
				c.Writer.Flush()
			}
			result := ClaudeHelper(c, info)
			if tc.want == 2 && !tc.repeat && !tc.secondOther || tc.status == 200 && !tc.sse {
				require.Nil(t, result)
				require.Contains(t, recorder.Body.String(), "hello")
			} else {
				require.NotNil(t, result)
			}
			if tc.secondOther {
				require.Contains(t, result.Error(), "second different error")
				require.NotContains(t, result.Error(), signatureValidationMessage)
			}
			mu.Lock()
			captured := append([][]byte(nil), bodies...)
			mu.Unlock()
			require.Len(t, captured, tc.want)
			var original, first map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(body, &original))
			require.NoError(t, common.Unmarshal(captured[0], &first))
			var want, got any
			require.NoError(t, common.UnmarshalUseNumber(original["messages"], &want))
			require.NoError(t, common.UnmarshalUseNumber(first["messages"], &got))
			if compareInitial {
				require.True(t, objectsEqualJSON(want, got), "first outbound messages changed")
			}
			admin := map[string]interface{}{}
			service.AppendRelayCompatibilityAdminInfo(c, admin)
			if tc.want == 2 {
				assertOnlyThinkingRemoved(t, captured[0], captured[1], removed)
				events := admin["compatibility_events"].([]service.RelayCompatibilityEvent)
				require.Len(t, events, 1)
				require.Equal(t, "QIQI-EC-006", events[0].RuleID)
			} else {
				require.NotContains(t, admin, "compatibility_events")
			}
			if tc.reentry {
				require.NotNil(t, ClaudeHelper(c, info))
				mu.Lock()
				require.Len(t, bodies, 3)
				mu.Unlock()
			}
		})
	}
}
