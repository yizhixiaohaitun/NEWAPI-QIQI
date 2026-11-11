package relay

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

// Exercise the actual helper, including streamed errors normalized to 500.
// The mock is localhost-only and the ordinary-error controls contain signatures
// only in the request, never in the upstream rejection message.
func TestClaudeSignatureKeywordRecovery(t *testing.T) {
	setupSignatureBilling(t)
	service.InitHttpClient()
	for _, tc := range []struct {
		name                                                                                           string
		sse, active, ordinary, disabled, raw, written, start, canceled, repeated, secondOther, reentry bool
		want                                                                                           int
	}{
		{name: "HTTP500 history", want: 2},
		{name: "HTTP500 active tools", active: true, want: 2},
		{name: "ordinary HTTP500", ordinary: true, want: 1},
		{name: "HTTP500 disabled", disabled: true, want: 1},
		{name: "HTTP500 raw", raw: true, want: 1},
		{name: "HTTP500 already flushed", written: true, want: 1},
		{name: "HTTP500 canceled", canceled: true, want: 1},
		{name: "HTTP500 repeated rejection", repeated: true, want: 2},
		{name: "HTTP500 second error retained", secondOther: true, want: 2},
		{name: "HTTP500 same channel reentry", repeated: true, reentry: true, want: 2},
		{name: "SSE history", sse: true, want: 2},
		{name: "SSE active tools", sse: true, active: true, want: 2},
		{name: "ordinary SSE error", sse: true, ordinary: true, want: 1},
		{name: "SSE disabled", sse: true, disabled: true, want: 1},
		{name: "SSE raw", sse: true, raw: true, want: 1},
		{name: "SSE after message start", sse: true, start: true, want: 1},
		{name: "SSE already flushed", sse: true, written: true, want: 1},
		{name: "SSE canceled", sse: true, canceled: true, want: 1},
		{name: "SSE repeated rejection", sse: true, repeated: true, want: 2},
		{name: "SSE same channel reentry", sse: true, repeated: true, reentry: true, want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var bodies [][]byte
			var cancel context.CancelFunc
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, err := io.ReadAll(r.Body)
				if err != nil {
					w.WriteHeader(500)
					return
				}
				mu.Lock()
				defer mu.Unlock()
				bodies = append(bodies, b)
				if len(bodies) > 1 && !tc.repeated && !tc.secondOther {
					writeSignatureSuccess(w, false, tc.sse)
					return
				}
				msg := "messages.3.content.0: " + signatureValidationMessage + " (request id: local-only)"
				if tc.ordinary {
					msg = "upstream internal error"
				}
				if tc.secondOther && len(bodies) > 1 {
					msg = "second upstream rejection"
				}
				payload, _ := common.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": "invalid_request_error", "message": msg}})
				if tc.sse {
					w.Header().Set("Content-Type", "text/event-stream")
					if tc.start {
						_, _ = io.WriteString(w, "data: {\"type\":\"message_start\",\"message\":{\"id\":\"local\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-opus-5-5\",\"content\":[],\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n")
					}
					_, _ = io.WriteString(w, "event: error\ndata: "+string(payload)+"\n\n")
				} else {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(500)
					_, _ = w.Write(payload)
				}
				if cancel != nil {
					cancel()
				}
			}))
			defer upstream.Close()
			body := []byte(signatureHistoryRequest)
			removed := 2
			if tc.active {
				body = []byte(signatureToolRequest)
				removed = 3
			}
			c, info, recorder := signatureTestContext(t, body, upstream.URL, false, tc.sse, tc.raw, !tc.disabled)
			common.SetContextKey(c, constant.ContextKeyChannelId, 101)
			if tc.canceled {
				ctx, fn := context.WithCancel(c.Request.Context())
				cancel = fn
				defer fn()
				c.Request = c.Request.WithContext(ctx)
			}
			if tc.written {
				c.Writer.Flush()
			}
			result := ClaudeHelper(c, info)
			if tc.want == 2 && !tc.repeated && !tc.secondOther {
				require.Nil(t, result)
				require.Contains(t, recorder.Body.String(), "hello")
				require.NotContains(t, recorder.Body.String(), signatureValidationMessage)
			} else {
				require.NotNil(t, result)
				if tc.secondOther {
					require.Contains(t, result.Error(), "second upstream rejection")
					require.NotContains(t, result.Error(), signatureValidationMessage)
				}
			}
			mu.Lock()
			require.Len(t, bodies, tc.want)
			if tc.want == 2 {
				assertOnlyThinkingRemoved(t, bodies[0], bodies[1], removed)
			} else if tc.raw {
				require.True(t, bytes.Equal(body, bodies[0]))
			}
			mu.Unlock()
			admin := map[string]interface{}{}
			service.AppendRelayCompatibilityAdminInfo(c, admin)
			if tc.want == 2 {
				events, ok := admin["compatibility_events"].([]service.RelayCompatibilityEvent)
				require.True(t, ok)
				require.Len(t, events, 1)
				if tc.active {
					require.Equal(t, "QIQI-EC-006", events[0].RuleID)
				} else {
					require.Equal(t, "QIQI-EC-005", events[0].RuleID)
				}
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
