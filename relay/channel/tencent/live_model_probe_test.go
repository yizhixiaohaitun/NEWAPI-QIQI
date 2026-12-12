package tencent_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/baidu"
	"github.com/QuantumNous/new-api/relay/channel/tencent"
	"github.com/QuantumNous/new-api/relay/channel/zhipu"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const legacyExpected = 40

type legacyProbeAdaptor interface {
	DoResponse(*gin.Context, *http.Response, *relaycommon.RelayInfo) (any, *types.NewAPIError)
}

type legacyProbeFixture struct {
	model               string
	adaptor             legacyProbeAdaptor
	usage, mediaUsage   string
	outputOnly, search  string
	delta               string
	single, tail        func(usage, extra string) string
	legacyBillingPrompt int
}

var legacyProbeFixtures = []legacyProbeFixture{
	{
		model: "ERNIE-4.0", adaptor: &baidu.Adaptor{}, legacyBillingPrompt: 2000,
		usage:      `"usage":{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050,"prompt_tokens_details":{"cached_tokens":1500}}`,
		mediaUsage: `"usage":{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050,"prompt_tokens_details":{"audio_tokens":25}}`,
		outputOnly: `"usage":{"completion_tokens":50,"total_tokens":50}`,
		search:     `"search_info":{"search_results":[{"url":"https://example.test"}]},`,
		delta:      `data: {"id":"a","result":"native answer"}`,
		single: func(usage, extra string) string {
			return `{"id":"a","result":"native answer",` + extra + usage + `}`
		},
		tail: func(usage, extra string) string {
			return `data: {"id":"a","is_end":true,` + extra + usage + `}`
		},
	},
	{
		model: "hunyuan-pro", adaptor: &tencent.Adaptor{}, legacyBillingPrompt: 99,
		usage:      `"Usage":{"PromptTokens":2000,"CompletionTokens":50,"TotalTokens":2050,"PromptTokensDetails":{"CachedTokens":"1500"}}`,
		mediaUsage: `"Usage":{"PromptTokens":2000,"CompletionTokens":50,"TotalTokens":2050,"PromptTokensDetails":{"ImageTokens":25}}`,
		outputOnly: `"Usage":{"CompletionTokens":50,"TotalTokens":50}`,
		search:     `"SearchInfo":{"SearchResults":[{"Url":"https://example.test"}]},`,
		delta:      `data: {"Id":"a","Choices":[{"Delta":{"Content":"native answer"}}]}`,
		single: func(usage, extra string) string {
			return `{"Response":{"Id":"a","Choices":[{"Message":{"Content":"native answer"},"FinishReason":"stop"}],` + extra + usage + `}}`
		},
		tail: func(usage, extra string) string {
			return `data: {"Id":"a","Choices":[{"FinishReason":"stop"}],` + extra + usage + `}`
		},
	},
	{
		model: "chatglm_std", adaptor: &zhipu.Adaptor{}, legacyBillingPrompt: 2000,
		usage:      `"usage":{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050,"prompt_tokens_details":{"cached_tokens":1500}}`,
		mediaUsage: `"usage":{"prompt_tokens":2000,"completion_tokens":50,"total_tokens":2050,"prompt_tokens_details":{"image_tokens":25}}`,
		outputOnly: `"usage":{"completion_tokens":50,"total_tokens":50}`,
		delta:      `data: native answer`,
		single: func(usage, extra string) string {
			return `{"success":true,"data":{"task_id":"a","choices":[{"role":"assistant","content":"native answer"}],` + extra + usage + `}}`
		},
		tail: func(usage, extra string) string {
			return `meta: {"request_id":"a","task_status":"SUCCESS",` + extra + usage + `}`
		},
	},
}

func legacyNativeHTTP(t *testing.T, fixture legacyProbeFixture, stream bool, frames ...string) (*gin.Context, *httptest.ResponseRecorder, *relaycommon.RelayInfo, *http.Response) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, frames[0])
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range frames {
			_, _ = fmt.Fprintf(w, "%s\n\n", frame)
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(upstream.Close)
	resp, err := upstream.Client().Get(upstream.URL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })

	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 300
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(legacyRecorder{recorder})
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI, IsStream: stream, ShouldIncludeUsage: true, DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: fixture.model},
		LiveModelProbe: &relaycommon.LiveModelProbeAttempt{
			Expected: legacyExpected, AlertEnabled: true, EnforceEnabled: true, SkipMedia: true,
			ThresholdPercent: 30, MinDelta: 10,
		},
	}
	// Tencent used this billing fallback before it read the native SSE usage.
	// Keep it distinct from the probe estimate so a fallback is detectable.
	info.SetEstimatePromptTokens(99)
	return c, recorder, info, resp
}

// The pre-probe Zhipu handler used gin.Context.Stream, which calls CloseNotify.
// Still supply it so the same tests can reproduce the original behavior.
type legacyRecorder struct{ *httptest.ResponseRecorder }

func (legacyRecorder) CloseNotify() <-chan bool { return nil }

func TestLegacyNativeLiveProbeBlocksBeforeWriting(t *testing.T) {
	for _, fixture := range legacyProbeFixtures {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", fixture.model, stream), func(t *testing.T) {
				body := fixture.single(fixture.usage, "")
				if stream {
					body = fixture.tail(fixture.usage, "")
				}
				c, recorder, info, resp := legacyNativeHTTP(t, fixture, stream, body)
				usage, relayErr := fixture.adaptor.DoResponse(c, resp, info)
				require.NotNil(t, relayErr)
				require.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, relayErr.GetErrorCode())
				require.Equal(t, http.StatusBadGateway, relayErr.StatusCode)
				require.Nil(t, usage)
				require.False(t, c.Writer.Written())
				require.Empty(t, recorder.Body.String())
				require.Equal(t, "blocked", info.LiveModelProbe.Action)
			})
		}
	}
}

func TestLegacyNativeLiveProbeRewritesAndKeepsRawBillingUsage(t *testing.T) {
	for _, fixture := range legacyProbeFixtures {
		t.Run(fixture.model, func(t *testing.T) {
			c, recorder, info, resp := legacyNativeHTTP(t, fixture, true, fixture.delta, fixture.tail(fixture.usage, ""))
			info.ShouldIncludeUsage = false // an enforced correction still needs a public final usage frame
			info.ChannelSetting.InputTokenDeduction = 12
			checked := service.LiveModelProbeTotalChecked()
			value, relayErr := fixture.adaptor.DoResponse(c, resp, info)
			require.Nil(t, relayErr)
			usage := value.(*dto.Usage)
			require.Equal(t, 2000, usage.PromptTokens)
			require.Equal(t, 1500, usage.PromptTokensDetails.CachedTokens)
			require.Equal(t, 2050, usage.TotalTokens)
			require.Equal(t, "stream_rewritten", info.LiveModelProbe.Action)
			require.Equal(t, 2000, info.LiveModelProbe.Actual)
			require.Equal(t, checked+1, service.LiveModelProbeTotalChecked())
			require.Contains(t, recorder.Body.String(), "native answer")
			frames := legacyUsageFrames(recorder.Body.String())
			require.Len(t, frames, 1)
			require.EqualValues(t, legacyExpected, frames[0].Get("prompt_tokens").Int())
			require.EqualValues(t, legacyExpected, frames[0].Get("prompt_tokens_details.cached_tokens").Int())
			require.EqualValues(t, 50, frames[0].Get("completion_tokens").Int())
			require.EqualValues(t, legacyExpected+50, frames[0].Get("total_tokens").Int())
			if fixture.model != "ERNIE-4.0" { // Baidu's original stream ends at EOF, not [DONE].
				require.True(t, strings.HasSuffix(strings.TrimSpace(recorder.Body.String()), "data: [DONE]"))
			}
		})
	}
}

// The native handlers can block after upstream keepalives, but cannot replay
// once native content has been delivered (covered by the rewrite test above).
func TestLegacyNativeLiveProbeCanBlockAfterUpstreamKeepalive(t *testing.T) {
	for _, fixture := range legacyProbeFixtures {
		t.Run(fixture.model, func(t *testing.T) {
			c, recorder, info, resp := legacyNativeHTTP(t, fixture, true, ": upstream keepalive", fixture.tail(fixture.usage, ""))
			value, relayErr := fixture.adaptor.DoResponse(c, resp, info)
			require.NotNil(t, relayErr)
			require.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, relayErr.GetErrorCode())
			require.Nil(t, value)
			require.False(t, c.Writer.Written())
			require.Empty(t, recorder.Body.String())
		})
	}
}

func TestLegacyNativeLiveProbeAlertAndBoundaryKeepActual(t *testing.T) {
	for _, fixture := range legacyProbeFixtures {
		for _, test := range []struct {
			name, usage, extra, action string
			actual                     int
		}{
			{"alert only", fixture.usage, "", "alert_only", 2000},
			{"media", fixture.mediaUsage, "", "media_alert_only", 1975},
			{"server search", fixture.usage, fixture.search, "media_alert_only", 2000},
		} {
			if test.name == "server search" && test.extra == "" {
				continue // the Zhipu v3 text protocol does not expose a search signal
			}
			for _, stream := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/stream=%t", fixture.model, test.name, stream), func(t *testing.T) {
					body := fixture.single(test.usage, test.extra)
					if stream {
						body = fixture.tail(test.usage, test.extra)
					}
					c, recorder, info, resp := legacyNativeHTTP(t, fixture, stream, body)
					info.LiveModelProbe.EnforceEnabled = test.name != "alert only"
					value, relayErr := fixture.adaptor.DoResponse(c, resp, info)
					require.Nil(t, relayErr)
					require.Equal(t, test.action, info.LiveModelProbe.Action)
					require.Equal(t, test.actual, info.LiveModelProbe.Actual)
					// These native responses do not attest the model ID. The configured
					// UpstreamModelName must not be recorded as a verified ID.
					require.Empty(t, info.LiveModelProbe.ActualModel)
					wantBillingPrompt := 2000
					if stream {
						wantBillingPrompt = fixture.legacyBillingPrompt
					}
					require.Equal(t, wantBillingPrompt, value.(*dto.Usage).PromptTokens, "a non-enforcing probe must not change how the request is billed")
					if stream {
						frames := legacyUsageFrames(recorder.Body.String())
						require.Len(t, frames, 1)
						require.EqualValues(t, 2000, frames[0].Get("prompt_tokens").Int())
					} else {
						require.EqualValues(t, 2000, gjson.Get(recorder.Body.String(), "usage.prompt_tokens").Int())
					}
				})
			}
		}
	}
}

func TestLegacyNativeLiveProbeSkipsMissingPromptAndOff(t *testing.T) {
	for _, fixture := range legacyProbeFixtures {
		t.Run(fixture.model+"/no prompt", func(t *testing.T) {
			c, recorder, info, resp := legacyNativeHTTP(t, fixture, true, fixture.delta, fixture.tail(fixture.outputOnly, ""))
			checked := service.LiveModelProbeTotalChecked()
			_, relayErr := fixture.adaptor.DoResponse(c, resp, info)
			require.Nil(t, relayErr)
			require.Empty(t, info.LiveModelProbe.Action)
			require.Equal(t, checked, service.LiveModelProbeTotalChecked())
			require.Empty(t, legacyUsageFrames(recorder.Body.String()))
		})
		t.Run(fixture.model+"/policy off", func(t *testing.T) {
			c, recorder, info, resp := legacyNativeHTTP(t, fixture, true, fixture.delta, fixture.tail(fixture.usage, ""))
			info.LiveModelProbe = nil
			value, relayErr := fixture.adaptor.DoResponse(c, resp, info)
			require.Nil(t, relayErr)
			require.Equal(t, fixture.legacyBillingPrompt, value.(*dto.Usage).PromptTokens)
			require.Contains(t, recorder.Body.String(), "native answer")
			require.Empty(t, legacyUsageFrames(recorder.Body.String()))
		})
	}
}

func legacyUsageFrames(body string) []gjson.Result {
	var frames []gjson.Result
	for _, line := range strings.Split(body, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if usage := gjson.Get(data, "usage"); usage.IsObject() {
				frames = append(frames, usage)
			}
		}
	}
	return frames
}
