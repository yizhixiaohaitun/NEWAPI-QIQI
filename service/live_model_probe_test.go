package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLiveModelProbeThresholdAndReportedUsage(t *testing.T) {
	for _, tt := range []struct {
		name                 string
		expected, actual     int
		estimated, local     bool
		wantCheck, wantBlock bool
	}{
		{name: "just below the percentage threshold", expected: 1000, actual: 1299, wantCheck: true},
		{name: "exactly at the percentage threshold", expected: 1000, actual: 1300, wantCheck: true},
		{name: "just over the percentage threshold", expected: 1000, actual: 1301, wantCheck: true, wantBlock: true},
		{name: "just below the minimum difference", expected: 500, actual: 699, wantCheck: true},
		{name: "exactly at the minimum difference", expected: 500, actual: 700, wantCheck: true, wantBlock: true},
		{name: "over percentage but below minimum difference", expected: 400, actual: 590, wantCheck: true},
		{name: "under-reported input never triggers", expected: 1000, actual: 500, wantCheck: true},
		{name: "locally synthesized envelope", expected: 1000, actual: 2000, estimated: true},
		{name: "locally synthesized legacy input", expected: 1000, actual: 2000, local: true},
		{name: "output only usage", expected: 1000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{LiveModelProbe: &relaycommon.LiveModelProbeAttempt{
				Expected: tt.expected, MinDelta: 200, ThresholdPercent: 30, AlertEnabled: true, EnforceEnabled: true,
			}}
			usage := &dto.Usage{PromptTokens: tt.actual, CompletionTokens: 5, TotalTokens: tt.actual + 5}
			if tt.estimated {
				usage.BillingUsage = &dto.BillingUsage{Estimated: true}
			}
			common.SetContextKey(c, constant.ContextKeyLocalCountTokens, tt.local)
			before := LiveModelProbeTotalChecked()
			got := CheckLiveModelProbe(c, info, usage, "test-model")
			if tt.wantBlock {
				require.NotNil(t, got)
				assert.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, got.GetErrorCode())
				assert.Equal(t, http.StatusBadGateway, got.StatusCode)
				assert.Equal(t, liveProbeBlocked, info.LiveModelProbe.Action)
			} else {
				assert.Nil(t, got)
				assert.Empty(t, info.LiveModelProbe.Action)
			}
			if tt.wantCheck {
				assert.EqualValues(t, before+1, LiveModelProbeTotalChecked())
			} else {
				assert.Equal(t, before, LiveModelProbeTotalChecked())
			}
			_ = CheckLiveModelProbe(c, info, usage, "test-model")
			assert.Equal(t, tt.wantCheck, info.LiveModelProbe.Counted)
			assert.LessOrEqual(t, LiveModelProbeTotalChecked(), before+1)
		})
	}
}

func TestLiveModelProbeStreamUsageAfterModeration(t *testing.T) {
	const audit = "original audit metadata\n"
	const content = audit + "ordinary content\n"
	for _, tt := range []struct {
		name, delivered              string
		afterContent, nonStream      bool
		alertsOnly, uncertain, media bool
		want                         string
	}{
		{name: "regular check after audit only", delivered: audit, want: liveProbeAlertOnly},
		{name: "protected frame even after content", delivered: content, want: liveProbeAlertOnly},
		{name: "independent usage after normal content", delivered: content, afterContent: true, want: liveProbeStreamRewritten},
		{name: "no writer commitment", afterContent: true, want: liveProbeAlertOnly},
		{name: "non-stream stays protected", delivered: content, afterContent: true, nonStream: true, want: liveProbeAlertOnly},
		{name: "alert-only policy stays protected", delivered: content, afterContent: true, alertsOnly: true, want: liveProbeAlertOnly},
		{name: "uncertain input stays protected", delivered: content, afterContent: true, uncertain: true, want: liveProbeMediaAlertOnly},
		{name: "media stays protected", delivered: content, afterContent: true, media: true, want: liveProbeMediaAlertOnly},
	} {
		t.Run(tt.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Set("upstream_moderation_committed", true)
			if tt.delivered != "" {
				_, err := c.Writer.WriteString(tt.delivered)
				require.NoError(t, err)
			}
			info := &relaycommon.RelayInfo{
				IsStream: !tt.nonStream,
				LiveModelProbe: &relaycommon.LiveModelProbeAttempt{
					Expected: 1000, ThresholdPercent: 30, MinDelta: 200, AlertEnabled: true, EnforceEnabled: !tt.alertsOnly,
					Uncertain: tt.uncertain, HasMedia: tt.media, SkipMedia: true,
				},
			}
			upstream := &dto.Usage{PromptTokens: 1301, CompletionTokens: 7, TotalTokens: 1308}
			check := CheckLiveModelProbe
			if tt.afterContent {
				check = CheckLiveModelProbeStreamUsageAfterContent
			}
			err := check(c, info, upstream, "test-model")
			require.Nil(t, err, "already forwarded audit metadata must not cause a retry")
			require.Equal(t, tt.want, info.LiveModelProbe.Action)
			assert.Equal(t, 1301, info.LiveModelProbe.Actual, "keep upstream evidence for alerting")
			assert.Equal(t, tt.want == liveProbeStreamRewritten, LiveModelProbeRewritesInput(info))
			public := AdjustUsageForClient(info, upstream)
			if tt.want == liveProbeStreamRewritten {
				assert.Equal(t, 1000, public.PromptTokens)
				assert.Equal(t, 1007, public.TotalTokens)
			} else {
				assert.Same(t, upstream, public)
			}
			assert.Equal(t, 1301, upstream.PromptTokens, "never mutate the upstream usage snapshot")
			if tt.delivered != "" {
				assert.Equal(t, tt.delivered, recorder.Body.String(), "never write or change already delivered frames")
			} else {
				assert.False(t, c.Writer.Written())
			}
		})
	}
}

func TestLiveModelProbeCompactAlertsOnUncertainInput(t *testing.T) {
	old, err := common.Marshal(operation_setting.GetLiveModelProbeSettings())
	require.NoError(t, err)
	global := model_setting.GetGlobalSettings()
	oldPassThrough := global.PassThroughRequestEnabled
	t.Cleanup(func() {
		global.PassThroughRequestEnabled = oldPassThrough
		require.NoError(t, operation_setting.SetLiveModelProbeSettings(string(old)))
	})
	global.PassThroughRequestEnabled = false
	require.NoError(t, operation_setting.SetLiveModelProbeSettings(`{"enabled":true,"channel_policies":{"9":{"alert_enabled":true,"enforce_enabled":true}}}`))

	for _, tt := range []struct {
		name, tools, extraInput string
		wantAlertOnly           bool
	}{
		{name: "web search tool", tools: `[{"type":"web_search_preview"}]`, wantAlertOnly: true},
		{name: "encrypted compaction item", extraInput: `,{"type":"compaction","encrypted_content":"opaque-context"}`, wantAlertOnly: true},
		{name: "plain text"},
		{name: "client-defined function", tools: `[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}}]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const modelName = "compact-probe-fixture"
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			info := &relaycommon.RelayInfo{
				Request: &dto.OpenAIResponsesCompactionRequest{
					Input: []byte(`[{"role":"user","content":[{"type":"input_text","text":"Summarize the conversation."}]}` + tt.extraInput + `]`),
					Tools: []byte(tt.tools),
				},
				OriginModelName: modelName,
				RelayMode:       relayconstant.RelayModeResponsesCompact,
				RelayFormat:     types.RelayFormatOpenAIResponsesCompaction,
			}
			StartLiveModelProbeAttempt(c, info, 9, "monitored", nil)
			probe := info.LiveModelProbe
			require.NotNil(t, probe)
			require.Positive(t, probe.Expected)
			usage := &dto.Usage{PromptTokens: probe.Expected + 1000}
			got := CheckLiveModelProbe(c, info, usage, modelName)
			if tt.wantAlertOnly {
				assert.Nil(t, got)
				assert.Equal(t, liveProbeMediaAlertOnly, probe.Action)
				assert.Equal(t, usage.PromptTokens, probe.Actual, "anomaly usage remains available for alerts")
			} else {
				require.NotNil(t, got)
				assert.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, got.GetErrorCode())
				assert.Equal(t, liveProbeBlocked, probe.Action)
			}
		})
	}
}

func TestLiveModelProbeRewritePreservesMediaAndNormalizesCaches(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	// Claude reports cache buckets outside its ordinary input; a cache-only
	// request still represents real upstream usage, not a prompt fallback.
	_, _ = c.Writer.WriteString("an earlier chunk")
	native := &dto.ClaudeUsage{
		CacheReadInputTokens: 220, CacheCreationInputTokens: 180, OutputTokens: 25,
		CacheCreation: &dto.ClaudeCacheCreationUsage{Ephemeral5mInputTokens: 110, Ephemeral1hInputTokens: 70},
	}
	info := &relaycommon.RelayInfo{IsStream: true, LiveModelProbe: &relaycommon.LiveModelProbeAttempt{Expected: 35, MinDelta: 10, ThresholdPercent: 30, EnforceEnabled: true}}
	require.Nil(t, CheckLiveClaudeModelProbe(c, info, native, "claude-test"))
	assert.Equal(t, 400, info.LiveModelProbe.Actual)
	public := AdjustClaudeUsageForClient(info, native)
	require.NotSame(t, native, public)
	assert.Equal(t, 0, public.InputTokens)
	assert.Equal(t, 0, public.CacheReadInputTokens)
	assert.Equal(t, 35, public.CacheCreationInputTokens)
	assert.Equal(t, 35, public.CacheCreation.Ephemeral1hInputTokens)
	assert.Equal(t, 180, native.CacheCreationInputTokens, "public usage must not mutate the billing snapshot")
	assert.Equal(t, native.OutputTokens, public.OutputTokens)
	assert.Same(t, public, AdjustClaudeUsageForClient(info, public), "applying the absolute ceiling twice is a no-op")

	info.LiveModelProbe = &relaycommon.LiveModelProbeAttempt{Expected: 40, MinDelta: 10, ThresholdPercent: 30, EnforceEnabled: true}
	inclusive := &dto.Usage{PromptTokens: 300, CompletionTokens: 10, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 250, AudioTokens: 10, ImageTokens: 20}}
	require.Nil(t, CheckLiveModelProbe(c, info, inclusive, "gpt-test"))
	assert.Equal(t, 270, info.LiveModelProbe.Actual, "audio/image are never compared as text; cached input is already included")
	adjusted := AdjustUsageForClient(info, inclusive)
	assert.Equal(t, 70, adjusted.PromptTokens)
	assert.Equal(t, 40, adjusted.PromptTokensDetails.CachedTokens)
	assert.Equal(t, 10, adjusted.PromptTokensDetails.AudioTokens)
	assert.Equal(t, 20, adjusted.PromptTokensDetails.ImageTokens)
	assert.Equal(t, 80, adjusted.TotalTokens)
	assert.Same(t, adjusted, AdjustUsageForClient(info, adjusted))
}

func TestLiveModelProbeEstimateIncludesGeminiSystemAndResetsAttempt(t *testing.T) {
	oldCount := constant.CountToken
	old, err := common.Marshal(operation_setting.GetLiveModelProbeSettings())
	require.NoError(t, err)
	t.Cleanup(func() {
		constant.CountToken = oldCount
		require.NoError(t, operation_setting.SetLiveModelProbeSettings(string(old)))
	})
	constant.CountToken = false
	require.NoError(t, operation_setting.SetLiveModelProbeSettings(`{"enabled":true,"channel_policies":{"9":{"enforce_enabled":true},"10":{"alert_enabled":true}}}`))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	request := new(dto.GeminiChatRequest)
	require.NoError(t, common.UnmarshalJsonStr(`{"systemInstruction":{"parts":[{"text":"An instruction supplied by the caller."}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`, request))
	info := &relaycommon.RelayInfo{Request: request, OriginModelName: "gemini-test", RelayMode: relayconstant.RelayModeGemini, RelayFormat: types.RelayFormatGemini}
	StartLiveModelProbeAttempt(c, info, 8, "disabled", nil)
	assert.Nil(t, info.LiveModelProbe)
	assert.Nil(t, info.LiveModelProbeEstimate, "unmonitored channels do not tokenize")
	StartLiveModelProbeAttempt(c, info, 9, "monitored", nil)
	require.NotNil(t, info.LiveModelProbe)
	base := info.LiveModelProbe.Expected
	assert.Greater(t, base, CountTextToken("hello", "gemini-test")+CountTextToken("An instruction supplied by the caller.", "gemini-test"))
	setting := dto.ChannelSettings{SystemPrompt: "Another system instruction supplied by the channel."}
	info.ChannelMeta = &relaycommon.ChannelMeta{ChannelSetting: setting}
	AddLiveModelProbeSystemPrompt(info, true)
	assert.Equal(t, base+CountTextToken(setting.SystemPrompt, "gemini-test")+4, info.LiveModelProbe.Expected)
	ProtectLiveModelProbeInput(info)
	StartLiveModelProbeAttempt(c, info, 10, "alert only", nil)
	require.NotNil(t, info.LiveModelProbe)
	assert.Equal(t, base, info.LiveModelProbe.Expected, "the rejected attempt's channel prompt must not carry over")
	assert.False(t, info.LiveModelProbe.Uncertain)
	assert.False(t, info.LiveModelProbe.EnforceEnabled)
	assert.True(t, info.LiveModelProbe.AlertEnabled)
}
