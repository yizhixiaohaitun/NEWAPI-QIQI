package gemini

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	geminiProbeExpected = 40
	geminiProbeContents = `"candidates":[{"content":{"role":"model","parts":[{"text":"upstream answer"}]}}]`
	geminiProbeUsage    = `"usageMetadata":{"promptTokenCount":2000,"cachedContentTokenCount":1500,"candidatesTokenCount":44,"thoughtsTokenCount":6,"totalTokenCount":2050,"promptTokensDetails":[{"modality":"TEXT","tokenCount":2000,"futureDetail":true}],"cacheTokensDetails":[{"modality":"TEXT","tokenCount":1500}],"futureUsage":{"count":7}}`
	geminiProbeReply    = `{` + geminiProbeContents + `,` + geminiProbeUsage + `,"modelVersion":"gemini-test-002","futureTop":["keep"]}`
)

// Only the fake provider uses a real HTTP listener; no project server or database is started.
func newGeminiProbeHTTPResponse(t *testing.T, stream bool, frames ...string) *http.Response {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if !stream {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, frames[0])
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, frame := range frames {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
			w.(http.Flusher).Flush()
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(server.Close)
	resp, err := server.Client().Get(server.URL)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func newGeminiProbeContext(t *testing.T, format types.RelayFormat, stream bool) (*gin.Context, *httptest.ResponseRecorder, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	if stream {
		oldTimeout := constant.StreamingTimeout
		constant.StreamingTimeout = 300
		t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	}
	mode, path := relayconstant.RelayModeChatCompletions, "/v1/chat/completions"
	switch format {
	case types.RelayFormatGemini:
		mode, path = relayconstant.RelayModeGemini, "/v1beta/models/gemini-test:generateContent"
	case types.RelayFormatClaude:
		path = "/v1/messages"
	case types.RelayFormatOpenAIResponses:
		mode, path = relayconstant.RelayModeResponses, "/v1/responses"
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	info := &relaycommon.RelayInfo{
		RelayFormat:        format,
		RelayMode:          mode,
		RequestURLPath:     path,
		IsStream:           stream,
		ShouldIncludeUsage: true,
		DisablePing:        true,
		OriginModelName:    "gemini-test",
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-test",
		},
		LiveModelProbe: &relaycommon.LiveModelProbeAttempt{
			Expected:         geminiProbeExpected,
			AlertEnabled:     true,
			EnforceEnabled:   true,
			SkipMedia:        true,
			ThresholdPercent: 30,
			MinDelta:         10,
		},
	}
	info.SetEstimatePromptTokens(20)
	if format == types.RelayFormatClaude {
		info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{}
	}
	return c, recorder, info
}

var geminiProbeFormats = []types.RelayFormat{
	types.RelayFormatGemini, types.RelayFormatOpenAI, types.RelayFormatClaude, types.RelayFormatOpenAIResponses,
}

func TestGeminiLiveProbeBlocksBeforeWriting(t *testing.T) {
	for _, format := range geminiProbeFormats {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", format, stream), func(t *testing.T) {
				c, recorder, info := newGeminiProbeContext(t, format, stream)
				count := service.LiveModelProbeTotalChecked()
				usage, err := (&Adaptor{}).DoResponse(c, newGeminiProbeHTTPResponse(t, stream, geminiProbeReply), info)
				require.NotNil(t, err)
				require.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, err.GetErrorCode())
				require.Equal(t, http.StatusBadGateway, err.StatusCode)
				require.Nil(t, usage)
				require.False(t, c.Writer.Written())
				require.Empty(t, recorder.Body.String())
				require.Equal(t, "blocked", info.LiveModelProbe.Action)
				require.Equal(t, 2000, info.LiveModelProbe.Actual)
				require.Equal(t, "gemini-test-002", info.LiveModelProbe.ActualModel)
				require.Equal(t, count+1, service.LiveModelProbeTotalChecked())
			})
		}
	}
}

// Xingai does not buffer native Gemini content. An upstream SSE preamble
// with no data, unlike native content, must leave the response uncommitted.
func TestGeminiLiveProbeCanBlockAfterEmptySSEEvent(t *testing.T) {
	c, recorder, info := newGeminiProbeContext(t, types.RelayFormatGemini, true)
	usage, err := GeminiTextGenerationStreamHandler(c, info, newGeminiProbeHTTPResponse(t, true, "", geminiProbeReply))
	require.NotNil(t, err)
	require.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, err.GetErrorCode())
	require.Nil(t, usage)
	require.False(t, c.Writer.Written())
	require.Empty(t, recorder.Body.String())
}

func TestGeminiLiveProbeRewritesOnlyPublicStreamUsage(t *testing.T) {
	for _, format := range geminiProbeFormats {
		t.Run(string(format), func(t *testing.T) {
			c, recorder, info := newGeminiProbeContext(t, format, true)
			// A channel's fixed deduction must not be stacked on top of the live cap.
			info.ChannelSetting.InputTokenDeduction = 12
			count := service.LiveModelProbeTotalChecked()
			value, err := (&Adaptor{}).DoResponse(c, newGeminiProbeHTTPResponse(t, true, `{`+geminiProbeContents+`}`, geminiProbeReply), info)
			require.Nil(t, err)
			usage := value.(*dto.Usage)
			require.Equal(t, 2000, usage.PromptTokens)
			require.Equal(t, 1500, usage.PromptTokensDetails.CachedTokens)
			require.Equal(t, 2050, usage.TotalTokens)
			require.Equal(t, 2000, usage.BillingUsage.GeminiUsageMetadata.PromptTokenCount)
			require.Equal(t, "stream_rewritten", info.LiveModelProbe.Action)
			require.Equal(t, count+1, service.LiveModelProbeTotalChecked())
			require.Contains(t, recorder.Body.String(), "upstream answer")

			switch format {
			case types.RelayFormatGemini:
				frame := geminiProbeFrame(t, recorder.Body.String(), "usageMetadata")
				meta := frame.Get("usageMetadata")
				require.EqualValues(t, geminiProbeExpected, meta.Get("promptTokenCount").Int())
				require.EqualValues(t, geminiProbeExpected, meta.Get("cachedContentTokenCount").Int())
				require.EqualValues(t, geminiProbeExpected+50, meta.Get("totalTokenCount").Int())
				require.EqualValues(t, 44, meta.Get("candidatesTokenCount").Int())
				require.EqualValues(t, 6, meta.Get("thoughtsTokenCount").Int())
				require.EqualValues(t, geminiProbeExpected, meta.Get("promptTokensDetails.0.tokenCount").Int())
				require.EqualValues(t, geminiProbeExpected, meta.Get("cacheTokensDetails.0.tokenCount").Int())
				require.True(t, meta.Get("promptTokensDetails.0.futureDetail").Bool())
				require.EqualValues(t, 7, meta.Get("futureUsage.count").Int())
				require.Equal(t, "keep", frame.Get("futureTop.0").String())
			case types.RelayFormatOpenAI:
				meta := geminiProbeFrame(t, recorder.Body.String(), "usage.prompt_tokens").Get("usage")
				require.EqualValues(t, geminiProbeExpected, meta.Get("prompt_tokens").Int())
				require.EqualValues(t, geminiProbeExpected, meta.Get("prompt_tokens_details.cached_tokens").Int())
				require.EqualValues(t, geminiProbeExpected+50, meta.Get("total_tokens").Int())
				require.False(t, meta.Get("billing_usage").Exists())
			case types.RelayFormatClaude:
				meta := geminiProbeFrame(t, recorder.Body.String(), "usage.cache_read_input_tokens").Get("usage")
				require.EqualValues(t, 0, meta.Get("input_tokens").Int())
				require.EqualValues(t, geminiProbeExpected, meta.Get("cache_read_input_tokens").Int())
				require.EqualValues(t, 50, meta.Get("output_tokens").Int())
				require.False(t, meta.Get("billing_usage").Exists())
			case types.RelayFormatOpenAIResponses:
				frame := geminiProbeFrame(t, recorder.Body.String(), "response.usage.input_tokens")
				meta := frame.Get("response.usage")
				require.Equal(t, "response.completed", frame.Get("type").String())
				require.EqualValues(t, geminiProbeExpected, meta.Get("input_tokens").Int())
				require.EqualValues(t, geminiProbeExpected, meta.Get("input_tokens_details.cached_tokens").Int())
				require.EqualValues(t, geminiProbeExpected+50, meta.Get("total_tokens").Int())
			}
		})
	}
}

func TestGeminiLiveProbeExemptAndMissingPrompt(t *testing.T) {
	for _, tt := range []struct {
		name       string
		body       string
		configure  func(*relaycommon.RelayInfo)
		wantAction string
		wantActual int
	}{
		{"alert only", geminiProbeReply, func(info *relaycommon.RelayInfo) { info.LiveModelProbe.EnforceEnabled = false }, "alert_only", 2000},
		{"grounding", `{"candidates":[{"groundingMetadata":{"webSearchQueries":["remote"]}}],` + geminiProbeUsage + `}`, nil, "media_alert_only", 2000},
		{"server tool usage", strings.Replace(geminiProbeReply, `"promptTokenCount":2000`, `"promptTokenCount":2000,"toolUsePromptTokenCount":123`, 1), nil, "media_alert_only", 2123},
		{"input modalities", strings.Replace(geminiProbeReply, `"tokenCount":2000,"futureDetail":true}`, `"tokenCount":1800},{"modality":"IMAGE","tokenCount":120},{"modality":"AUDIO","tokenCount":80}`, 1), nil, "media_alert_only", 1800},
		{"native fileData", geminiProbeReply, func(info *relaycommon.RelayInfo) {
			info.Request = &dto.GeminiChatRequest{Contents: []dto.GeminiChatContent{{Parts: []dto.GeminiPart{{FileData: &dto.GeminiFileData{FileUri: "gs://test/video"}}}}}}
		}, "media_alert_only", 2000},
		{"missing real prompt", strings.Replace(geminiProbeReply, `"promptTokenCount":2000,`, "", 1), func(info *relaycommon.RelayInfo) { info.SetEstimatePromptTokens(2000) }, "", 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, recorder, info := newGeminiProbeContext(t, types.RelayFormatGemini, false)
			if tt.configure != nil {
				tt.configure(info)
			}
			usage, err := GeminiTextGenerationHandler(c, info, newGeminiProbeHTTPResponse(t, false, tt.body))
			require.Nil(t, err)
			require.NotNil(t, usage)
			require.JSONEq(t, tt.body, recorder.Body.String())
			require.Equal(t, tt.wantAction, info.LiveModelProbe.Action)
			require.Equal(t, tt.wantActual, info.LiveModelProbe.Actual)
			require.Equal(t, tt.wantAction != "", info.LiveModelProbe.Counted)
		})
	}
}

func TestGeminiLiveProbeAlertOnlyKeepsExistingUsage(t *testing.T) {
	for _, tt := range []struct {
		format types.RelayFormat
		stream bool
		key    string
	}{
		{types.RelayFormatOpenAI, false, "usage.prompt_tokens"},
		{types.RelayFormatOpenAIResponses, false, "usage.input_tokens"},
		{types.RelayFormatOpenAIResponses, true, "response.usage.input_tokens"},
	} {
		t.Run(fmt.Sprintf("%s/stream=%t", tt.format, tt.stream), func(t *testing.T) {
			c, recorder, info := newGeminiProbeContext(t, tt.format, tt.stream)
			info.LiveModelProbe.EnforceEnabled = false
			info.ChannelSetting.InputTokenDeduction = 12
			value, err := (&Adaptor{}).DoResponse(c, newGeminiProbeHTTPResponse(t, tt.stream, geminiProbeReply), info)
			require.Nil(t, err)
			require.Equal(t, "alert_only", info.LiveModelProbe.Action)
			require.Equal(t, 2000, value.(*dto.Usage).PromptTokens)
			frame := gjson.Parse(recorder.Body.String())
			if tt.stream {
				frame = geminiProbeFrame(t, recorder.Body.String(), tt.key)
			}
			require.EqualValues(t, 2000, frame.Get(tt.key).Int())
		})
	}
}

func TestGeminiLiveProbeNativeTailWithOnlyTotalKeepsOutputUsage(t *testing.T) {
	c, recorder, info := newGeminiProbeContext(t, types.RelayFormatGemini, true)
	prompt := `{"usageMetadata":{"promptTokenCount":2000,"cachedContentTokenCount":1500,"totalTokenCount":2000}}`
	tail := `{"usageMetadata":{"totalTokenCount":50,"tailMarker":true}}`
	usage, err := GeminiTextGenerationStreamHandler(c, info, newGeminiProbeHTTPResponse(t, true, `{`+geminiProbeContents+`}`, prompt, tail))
	require.Nil(t, err)
	require.Equal(t, 2000, usage.PromptTokens)
	require.Equal(t, 50, usage.CompletionTokens)
	require.Equal(t, 2050, usage.TotalTokens)
	require.False(t, usage.BillingUsage.Estimated)
	meta := geminiProbeFrame(t, recorder.Body.String(), "usageMetadata.tailMarker").Get("usageMetadata")
	require.EqualValues(t, geminiProbeExpected, meta.Get("promptTokenCount").Int())
	require.EqualValues(t, geminiProbeExpected+50, meta.Get("totalTokenCount").Int())
}

func TestGeminiLiveProbeCarriesRealPromptIntoOutputOnlyTail(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatGemini, types.RelayFormatOpenAI} {
		t.Run(string(format), func(t *testing.T) {
			c, recorder, info := newGeminiProbeContext(t, format, true)
			count := service.LiveModelProbeTotalChecked()
			prompt := `{"usageMetadata":{"promptTokenCount":2000,"cachedContentTokenCount":1500,"totalTokenCount":2000}}`
			tail := `{"usageMetadata":{"candidatesTokenCount":50,"totalTokenCount":50,"tailMarker":true}}`
			value, err := (&Adaptor{}).DoResponse(c, newGeminiProbeHTTPResponse(t, true, `{`+geminiProbeContents+`}`, prompt, tail), info)
			require.Nil(t, err)
			usage := value.(*dto.Usage)
			require.Equal(t, 2000, usage.PromptTokens)
			require.Equal(t, 1500, usage.BillingUsage.GeminiUsageMetadata.CachedContentTokenCount)
			require.Equal(t, 50, usage.CompletionTokens)
			require.Equal(t, 2050, usage.TotalTokens)
			require.Equal(t, count+1, service.LiveModelProbeTotalChecked())
			if format == types.RelayFormatGemini {
				meta := geminiProbeFrame(t, recorder.Body.String(), "usageMetadata.tailMarker").Get("usageMetadata")
				require.EqualValues(t, geminiProbeExpected, meta.Get("promptTokenCount").Int())
				require.EqualValues(t, geminiProbeExpected, meta.Get("cachedContentTokenCount").Int())
				require.EqualValues(t, geminiProbeExpected+50, meta.Get("totalTokenCount").Int())
			} else {
				meta := geminiProbeFrame(t, recorder.Body.String(), "usage.prompt_tokens").Get("usage")
				require.EqualValues(t, geminiProbeExpected, meta.Get("prompt_tokens").Int())
				require.EqualValues(t, geminiProbeExpected+50, meta.Get("total_tokens").Int())
			}
		})
	}
}

func TestGeminiLiveProbeCompletionFallbackKeepsReportedCache(t *testing.T) {
	c, recorder, info := newGeminiProbeContext(t, types.RelayFormatOpenAI, true)
	promptOnly := `{"usageMetadata":{"promptTokenCount":2000,"cachedContentTokenCount":1500,"totalTokenCount":2000}}`
	usage, err := GeminiChatStreamHandler(c, info, newGeminiProbeHTTPResponse(t, true, `{`+geminiProbeContents+`}`, promptOnly))
	require.Nil(t, err)
	require.Equal(t, "stream_rewritten", info.LiveModelProbe.Action)
	require.Equal(t, 2000, usage.PromptTokens)
	require.Equal(t, 1500, usage.BillingUsage.GeminiUsageMetadata.CachedContentTokenCount)
	require.True(t, usage.BillingUsage.Estimated)
	require.Positive(t, usage.CompletionTokens)
	meta := geminiProbeFrame(t, recorder.Body.String(), "usage.prompt_tokens").Get("usage")
	require.EqualValues(t, geminiProbeExpected, meta.Get("prompt_tokens").Int())
	require.EqualValues(t, geminiProbeExpected, meta.Get("prompt_tokens_details.cached_tokens").Int())
	require.EqualValues(t, geminiProbeExpected+usage.CompletionTokens, meta.Get("total_tokens").Int())
}

func TestGeminiLiveProbeGroundingBeforeUsageProtectsTail(t *testing.T) {
	c, recorder, info := newGeminiProbeContext(t, types.RelayFormatGemini, true)
	grounding := `{"candidates":[{"urlContextMetadata":{"urlMetadata":[{"retrievedUrl":"http://example.test"}]}}]}`
	usage, err := GeminiTextGenerationStreamHandler(c, info, newGeminiProbeHTTPResponse(t, true, grounding, geminiProbeReply))
	require.Nil(t, err)
	require.Equal(t, "media_alert_only", info.LiveModelProbe.Action)
	require.True(t, info.LiveModelProbe.Uncertain)
	require.Equal(t, 2000, usage.PromptTokens)
	meta := geminiProbeFrame(t, recorder.Body.String(), "usageMetadata").Get("usageMetadata")
	require.EqualValues(t, 2000, meta.Get("promptTokenCount").Int())
	require.EqualValues(t, 2050, meta.Get("totalTokenCount").Int())
}

func geminiProbeFrame(t *testing.T, stream, key string) gjson.Result {
	t.Helper()
	for _, line := range strings.Split(stream, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			frame := gjson.Parse(data)
			if frame.Get(key).Exists() {
				return frame
			}
		}
	}
	t.Fatalf("No SSE frame with %s in:\n%s", key, stream)
	return gjson.Result{}
}
