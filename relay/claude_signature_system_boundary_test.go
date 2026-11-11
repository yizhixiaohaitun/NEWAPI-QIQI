package relay

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

// System messages remain opaque, in place, and are not a new user boundary.
func TestClaudeSignatureSystemBoundary(t *testing.T) {
	for _, system := range []string{
		`{"role":"system","content":"keep system verbatim"}`,
		`{"role":"system","content":[{"type":"text","text":"keep blocks","extension":900719925474099312345}]}`,
	} {
		for _, position := range []string{"before user", "after user", "both"} {
			t.Run(position+"/"+system[:20], func(t *testing.T) {
				body := []byte(signatureHistoryRequest)
				if position != "after user" {
					body = bytes.Replace(body, []byte(`{"role":"user","content":"next"}`), []byte(system+`,{"role":"user","content":"next"}`), 1)
				}
				if position != "before user" {
					body = append(append([]byte{}, body[:len(body)-2]...), []byte(","+system+"]}")...)
				}
				out, changed, lossy := prepareClaudeSignatureRecovery(body)
				require.True(t, changed)
				require.False(t, lossy)
				assertOnlyThinkingRemoved(t, body, out, 2)
			})
		}
	}
	for _, tc := range []struct{ name, body string }{
		{"unknown trailing role", signatureHistoryRequest[:len(signatureHistoryRequest)-2] + `,{"role":"developer","content":"unknown"}]}`},
		{"active tool with system", signatureToolRequest[:len(signatureToolRequest)-2] + `,{"role":"system","content":"do not reinterpret active turn"}]}`},
		{"active thinking after system", `{"messages":[{"role":"user","content":"start"},{"role":"system","content":"keep"},{"role":"assistant","content":[{"type":"thinking","signature":"s"},{"type":"tool_use","id":"a"}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"a"}]}]}`},
		{"unknown user content", `{"messages":[{"role":"assistant","content":[{"type":"thinking"},{"type":"text","text":"old"}]},{"role":"user","content":[{"type":"unknown"}]},{"role":"system","content":"keep"}]}`},
		{"atomic thinking only", `{"messages":[{"role":"assistant","content":[{"type":"thinking"},{"type":"text","text":"old"}]},{"role":"assistant","content":[{"type":"thinking"}]},{"role":"user","content":"next"},{"role":"system","content":"keep"}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, changed, lossy := prepareClaudeSignatureRecovery([]byte(tc.body))
			require.False(t, changed)
			require.False(t, lossy)
			require.Equal(t, []byte(tc.body), out)
		})
	}
}

func TestClaudeSignatureSystemUnsignedToolBoundary(t *testing.T) {
	for _, system := range []string{
		`{"role":"system","content":"keep"}`,
		`{"role":"system","content":[{"type":"text","text":"keep"}]}`,
	} {
		for position := 0; position < 3; position++ {
			t.Run(fmt.Sprintf("position=%d/system=%s", position, system), func(t *testing.T) {
				// Completed historical thinking exists, but this active tool pair
				// has none. It must not bypass the system/continuation boundary.
				tail := []string{
					`{"role":"assistant","content":[{"type":"tool_use","id":"a","name":"local","input":{}}]}`,
					`{"role":"user","content":[{"type":"tool_result","tool_use_id":"a","content":"done"}]}`,
				}
				parts := append([]string{}, tail[:position]...)
				parts = append(parts, system)
				parts = append(parts, tail[position:]...)
				body := append([]byte{}, []byte(signatureHistoryRequest)[:len(signatureHistoryRequest)-2]...)
				for _, part := range parts {
					body = append(body, []byte(","+part)...)
				}
				body = append(body, []byte("]}")...)
				out, changed, lossy := prepareClaudeSignatureRecovery(body)
				require.False(t, changed)
				require.False(t, lossy)
				require.Equal(t, body, out)
			})
		}
	}
}

func TestClaudeSignatureSystemBoundaryHTTP(t *testing.T) {
	body := append(append([]byte{}, []byte(signatureHistoryRequest)[:len(signatureHistoryRequest)-2]...), []byte(`,{"role":"system","content":"keep trailing system"}]}`)...)
	runClaudeSystemBoundaryHTTP(t, body, 2, false)
}

// This fixture is private and never embedded in the repository or test logs.
func TestClaudeSignatureSystemAttachmentReplay(t *testing.T) {
	path := os.Getenv("NEWAPI_CLAUDE_SYSTEM_SIGNATURE_ATTACHMENT")
	if path == "" {
		t.Skip("set NEWAPI_CLAUDE_SYSTEM_SIGNATURE_ATTACHMENT for localhost-only replay")
	}
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, "21c5ebfd63ceb962e24470037bed69996178dd3b10cd11f79f65e804c7bcb24c", fmt.Sprintf("%x", sha256.Sum256(body)))
	var request map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(body, &request))
	var messages []json.RawMessage
	require.NoError(t, common.Unmarshal(request["messages"], &messages))
	require.Len(t, messages, 39)
	out, changed, lossy := prepareClaudeSignatureRecovery(body)
	require.True(t, changed)
	require.False(t, lossy)
	assertOnlyThinkingRemoved(t, body, out, 14)
	runClaudeSystemBoundaryHTTP(t, body, 14, true)
}

func runClaudeSystemBoundaryHTTP(t *testing.T, body []byte, removed int, exact bool) {
	t.Helper()
	setupSignatureBilling(t)
	service.InitHttpClient()
	for _, aws := range []bool{false, true} {
		for _, stream := range []bool{false, true} {
			for _, tc := range []struct {
				name                                    string
				status                                  int
				ordinary, disabled, raw, output, repeat bool
				wantCalls                               int
			}{
				{name: "http400 recovers", status: 400, wantCalls: 2},
				{name: "http429 recovers", status: 429, wantCalls: 2},
				{name: "success unchanged", status: 200, wantCalls: 1},
				{name: "ordinary429", status: 429, ordinary: true, wantCalls: 1},
				{name: "compatibility disabled", status: 400, disabled: true, wantCalls: 1},
				{name: "raw", status: 400, raw: true, wantCalls: 1},
				{name: "already output", status: 400, output: true, wantCalls: 1},
				{name: "repeat rejection stops", status: 400, repeat: true, wantCalls: 2},
			} {
				t.Run(fmt.Sprintf("aws=%t/stream=%t/%s", aws, stream, tc.name), func(t *testing.T) {
					var mu sync.Mutex
					var bodies [][]byte
					upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						b, err := io.ReadAll(r.Body)
						if err != nil {
							w.WriteHeader(500)
							return
						}
						mu.Lock()
						defer mu.Unlock()
						bodies = append(bodies, b)
						if tc.status != 200 && (len(bodies) == 1 || tc.repeat) {
							message := signatureValidationMessage
							if tc.ordinary {
								message = "rate limit exceeded"
							}
							w.Header().Set("Content-Type", "application/json")
							w.Header().Set("X-Amzn-Errortype", "ValidationException")
							w.WriteHeader(tc.status)
							payload := map[string]any{"error": map[string]string{"type": "invalid_request_error", "message": message}}
							if aws {
								payload = map[string]any{"message": message}
							}
							encoded, _ := common.Marshal(payload)
							_, _ = w.Write(encoded)
							return
						}
						writeSignatureSuccess(w, aws, stream)
					}))
					defer upstream.Close()
					target, err := url.Parse(upstream.URL)
					require.NoError(t, err)
					client := service.GetHttpClient()
					saved := client.Transport
					client.Transport = signatureLoopbackTransport{target: target, base: http.DefaultTransport}
					defer func() { client.Transport = saved }()
					c, info, recorder := signatureTestContext(t, body, upstream.URL, aws, stream, tc.raw, !tc.disabled)
					if tc.output {
						_, err = c.Writer.WriteString("already-sent")
						require.NoError(t, err)
					}
					result := ClaudeHelper(c, info)
					if tc.status == 200 || tc.wantCalls == 2 && !tc.repeat {
						require.Nil(t, result)
						require.Contains(t, recorder.Body.String(), "hello")
					} else {
						require.NotNil(t, result)
						require.Equal(t, tc.status, result.StatusCode)
					}
					mu.Lock()
					captured := append([][]byte(nil), bodies...)
					mu.Unlock()
					require.Len(t, captured, tc.wantCalls)
					if exact && !tc.raw {
						var original, first map[string]json.RawMessage
						require.NoError(t, common.Unmarshal(body, &original))
						require.NoError(t, common.Unmarshal(captured[0], &first))
						var want, got any
						require.NoError(t, common.UnmarshalUseNumber(original["messages"], &want))
						require.NoError(t, common.UnmarshalUseNumber(first["messages"], &got))
						require.True(t, objectsEqualJSON(want, got), "first transmission changed attachment messages")
					}
					admin := map[string]interface{}{}
					service.AppendRelayCompatibilityAdminInfo(c, admin)
					if tc.wantCalls == 2 {
						assertOnlyThinkingRemoved(t, captured[0], captured[1], removed)
						events, ok := admin["compatibility_events"].([]service.RelayCompatibilityEvent)
						require.True(t, ok)
						require.Len(t, events, 1)
						require.Equal(t, "QIQI-EC-005", events[0].RuleID)
					} else {
						require.NotContains(t, admin, "compatibility_events")
					}
				})
			}
		}
	}
}
