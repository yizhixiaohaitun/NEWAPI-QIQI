package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

const (
	liveHTTPModel    = "local-live-token-model"
	liveHTTPGroup    = "local-live-token-group"
	liveHTTPCredits  = 100000
	liveHTTPChatPath = "/v1/chat/completions"
	liveHTTPPrompt   = `"model":"` + liveHTTPModel + `","messages":[{"role":"user","content":"hello probe"}]`
)

type liveProbeHTTPFixture struct {
	t             *testing.T
	db            *gorm.DB
	notifications chan string
}

func newLiveProbeHTTPFixture(t *testing.T, enforce bool) *liveProbeHTTPFixture {
	t.Helper()
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldCache, oldBatch := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled
	oldLog, oldRetry, oldCount := common.LogConsumeEnabled, common.RetryTimes, constant.CountToken
	oldTimeout := constant.StreamingTimeout
	oldGlobal := *model_setting.GetGlobalSettings()
	oldPing := operation_setting.GetGeneralSetting().PingIntervalEnabled
	oldAdaptive := operation_setting.GetAdaptiveRoutingSetting().Enabled
	oldProbe, err := common.Marshal(operation_setting.GetLiveModelProbeSettings())
	require.NoError(t, err)
	oldGroup, oldPrices := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	oldModels, oldCompletions, oldCacheRatios := ratio_setting.ModelRatio2JSONString(), ratio_setting.CompletionRatio2JSONString(), ratio_setting.CacheRatio2JSONString()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = oldRedis, oldCache, oldBatch
		common.LogConsumeEnabled, common.RetryTimes, constant.CountToken = oldLog, oldRetry, oldCount
		constant.StreamingTimeout = oldTimeout
		*model_setting.GetGlobalSettings() = oldGlobal
		operation_setting.GetGeneralSetting().PingIntervalEnabled = oldPing
		operation_setting.GetAdaptiveRoutingSetting().Enabled = oldAdaptive
		require.NoError(t, operation_setting.SetLiveModelProbeSettings(string(oldProbe)))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroup))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldModels))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletions))
		require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(oldCacheRatios))
	})
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	db := openRequestCompatibilitySQLite(t, ":memory:")
	model.DB, model.LOG_DB = db, db
	common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = false, false, false
	common.LogConsumeEnabled, common.RetryTimes, constant.CountToken = true, 0, false
	constant.StreamingTimeout = 10
	model_setting.GetGlobalSettings().AutoChatToResponsesEnabled = false
	model_setting.GetGlobalSettings().ChatCompletionsToResponsesPolicy.Enabled = false
	model_setting.GetGlobalSettings().PassThroughRequestEnabled = false
	operation_setting.GetGeneralSetting().PingIntervalEnabled = false
	operation_setting.GetAdaptiveRoutingSetting().Enabled = false
	require.NoError(t, operation_setting.SetLiveModelProbeSettings(fmt.Sprintf(`{"enabled":true,"threshold_percent":30,"min_delta_tokens":10,"channel_policies":{"101":{"alert_enabled":true,"enforce_enabled":%t},"102":{"alert_enabled":true,"enforce_enabled":%t}}}`, enforce, enforce)))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"`+liveHTTPGroup+`":1}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+liveHTTPModel+`":1}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"`+liveHTTPModel+`":0}`))
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"`+liveHTTPModel+`":1}`))
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.ModelProbeResult{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "probe-wallet", Status: common.UserStatusEnabled, Quota: liveHTTPCredits}).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, Key: "probe-local-key", UserId: 1, Status: common.TokenStatusEnabled, RemainQuota: liveHTTPCredits}).Error)
	service.InitHttpClient()
	f := &liveProbeHTTPFixture{t: t, db: db, notifications: make(chan string, 16)}
	restore := service.SetModelProbeNotifierForTest(func(title, content string) error {
		f.notifications <- title + "：" + content
		return nil
	})
	t.Cleanup(func() {
		defer restore()
		f.drainReports()
	})
	return f
}

func (f *liveProbeHTTPFixture) addUpstream(id, channelType int, handler http.HandlerFunc) *atomic.Int32 {
	f.t.Helper()
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		handler(w, r)
	}))
	f.t.Cleanup(upstream.Close)
	priority := int64(200 - id)
	require.NoError(f.t, f.db.Create(&model.Channel{Id: id, Type: channelType, Name: fmt.Sprintf("probe-%d", id), BaseURL: &upstream.URL, Group: liveHTTPGroup, Models: liveHTTPModel, Key: "local-upstream-key", Status: common.ChannelStatusEnabled, Priority: &priority}).Error)
	require.NoError(f.t, f.db.Create(&model.Ability{Group: liveHTTPGroup, Model: liveHTTPModel, ChannelId: id, Enabled: true, Priority: &priority, Weight: 1}).Error)
	return &calls
}

func (f *liveProbeHTTPFixture) request(path, body, requestID string, format types.RelayFormat) (int, string) {
	f.t.Helper()
	router := gin.New()
	router.POST(path, func(c *gin.Context) {
		defer common.CleanupBodyStorage(c)
		c.Set(common.RequestIdKey, requestID)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, liveHTTPGroup)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, liveHTTPGroup)
		common.SetContextKey(c, constant.ContextKeyUserId, 1)
		common.SetContextKey(c, constant.ContextKeyUserQuota, liveHTTPCredits)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		common.SetContextKey(c, constant.ContextKeyTokenId, 2)
		common.SetContextKey(c, constant.ContextKeyTokenKey, "probe-local-key")
		c.Next()
	}, middleware.Distribute(), func(c *gin.Context) { Relay(c, format) })
	// Wait for the handler, not just the last SSE bytes; settlement and the
	// report enqueue may complete after the client reads the final frame.
	done := make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		router.ServeHTTP(w, r)
	}))
	defer gateway.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gateway.URL+path, strings.NewReader(body))
	require.NoError(f.t, err)
	req.Header.Set("Content-Type", "application/json")
	response, err := gateway.Client().Do(req)
	require.NoError(f.t, err)
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	require.NoError(f.t, err)
	select {
	case <-done:
	case <-ctx.Done():
		f.t.Fatal("relay handler did not finish")
	}
	f.drainReports()
	return response.StatusCode, string(data)
}

func (f *liveProbeHTTPFixture) drainReports() {
	f.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(f.t, service.WaitLiveModelProbeJobsForTest(ctx))
}

func (f *liveProbeHTTPFixture) report(requestID, action string, actual int) model.ModelProbeResult {
	f.t.Helper()
	var report model.ModelProbeResult
	require.NoError(f.t, f.db.Where("request_id = ?", requestID).Take(&report).Error)
	assert.Equal(f.t, "live", report.Source)
	assert.Equal(f.t, action, report.ActionTaken)
	assert.Equal(f.t, 101, report.ChannelId)
	require.NotNil(f.t, report.ActualTokens)
	assert.Equal(f.t, actual, *report.ActualTokens)
	require.NotNil(f.t, report.ExpectedTokens)
	assert.Positive(f.t, *report.ExpectedTokens, "COUNT_TOKEN=false must still estimate the real request")
	assert.True(f.t, report.Notified)
	select {
	case message := <-f.notifications:
		assert.Contains(f.t, message, fmt.Sprintf("渠道 #101 probe-101；模型 %s", liveHTTPModel))
		assert.Contains(f.t, message, fmt.Sprintf("本地预估输入 %d，渠道实报输入 %d", *report.ExpectedTokens, actual))
	case <-time.After(time.Second):
		f.t.Fatal("missing live probe notification")
	}
	return report
}

func (f *liveProbeHTTPFixture) consumption(requestID string) model.Log {
	f.t.Helper()
	var logs []model.Log
	require.NoError(f.t, f.db.Where("request_id = ? AND type = ?", requestID, model.LogTypeConsume).Find(&logs).Error)
	require.Len(f.t, logs, 1, "one and only one consumed channel")
	return logs[0]
}

func (f *liveProbeHTTPFixture) assertBalance(charged int) {
	f.t.Helper()
	var user model.User
	var token model.Token
	require.NoError(f.t, f.db.First(&user, 1).Error)
	require.NoError(f.t, f.db.First(&token, 2).Error)
	assert.Equal(f.t, liveHTTPCredits-charged, user.Quota)
	assert.Equal(f.t, liveHTTPCredits-charged, token.RemainQuota)
}

func liveProbeChatCompletion(content string, tokens int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-test","object":"chat.completion","model":%q,"created":1,"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":50,"total_tokens":%d}}`, liveHTTPModel, content, tokens, tokens+50)
	}
}

func liveProbeChatStream(content string, tokens, cached int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, "data: "+`{"id":"chatcmpl-test","object":"chat.completion.chunk","model":%q,"created":1,"choices":[{"index":0,"delta":{"content":%q}}]}`+"\n\n", liveHTTPModel, content)
		w.(http.Flusher).Flush()
		_, _ = fmt.Fprintf(w, "data: "+`{"id":"chatcmpl-test","object":"chat.completion.chunk","model":%q,"created":1,"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":50,"total_tokens":%d,"prompt_tokens_details":{"cached_tokens":%d}}}`+"\n\ndata: [DONE]\n\n", liveHTTPModel, tokens, tokens+50, cached)
	}
}

func liveProbeSSEUsage(body, path string) gjson.Result {
	var last gjson.Result
	for _, line := range strings.Split(body, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			if usage := gjson.Get(data, path); usage.Exists() {
				last = usage
			}
		}
	}
	return last
}

func TestRelayLiveProbeSwitchesChannelsWithZeroRetryBudget(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	bad := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatCompletion("private rejected response", 2000))
	good := f.addUpstream(102, constant.ChannelTypeOpenAI, liveProbeChatCompletion("replacement response", 8))
	checked := service.LiveModelProbeTotalChecked()
	status, response := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+"}", "retry-live", types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, status, response)
	assert.Contains(t, response, "replacement response")
	assert.NotContains(t, response, "private rejected response")
	assert.EqualValues(t, 8, gjson.Get(response, "usage.prompt_tokens").Int())
	assert.EqualValues(t, 1, bad.Load())
	assert.EqualValues(t, 1, good.Load())
	log := f.consumption("retry-live")
	assert.Equal(t, 102, log.ChannelId)
	assert.Equal(t, 8, log.PromptTokens)
	assert.Equal(t, 8, log.Quota)
	f.assertBalance(8)
	assert.False(t, f.report("retry-live", "retried", 2000).IsStream)
	assert.EqualValues(t, 2, service.LiveModelProbeTotalChecked()-checked)
}

func TestRelayLiveProbeBlocksWithoutReplacementAndRedactsError(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	bad := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatCompletion("private rejected response", 2000))
	status, response := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+"}", "blocked-live", types.RelayFormatOpenAI)
	require.Equal(t, http.StatusBadGateway, status, response)
	assert.NotContains(t, response, "private rejected response")
	assert.NotContains(t, response, "live_token_probe")
	assert.NotContains(t, strings.ToLower(response), "input token")
	assert.EqualValues(t, 1, bad.Load())
	var calls int64
	require.NoError(t, f.db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&calls).Error)
	assert.Zero(t, calls)
	f.assertBalance(0)
	f.report("blocked-live", "blocked", 2000)
}

func TestRelayLiveProbeStreamCapsUsageAndWalletTogether(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatStream("visible stream text", 2000, 1600))
	status, response := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+`,"stream":true,"stream_options":{"include_usage":true}}`, "rewrite-live", types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, status, response)
	assert.Contains(t, response, "visible stream text")
	assert.Contains(t, response, "[DONE]")
	assert.NotContains(t, response, `"prompt_tokens":2000`)
	report := f.report("rewrite-live", "stream_rewritten", 2000)
	assert.True(t, report.IsStream)
	expected := *report.ExpectedTokens
	require.NotNil(t, report.RewrittenTokens)
	assert.Equal(t, expected, *report.RewrittenTokens)
	usage := liveProbeSSEUsage(response, "usage")
	require.True(t, usage.Exists(), response)
	assert.EqualValues(t, expected, usage.Get("prompt_tokens").Int())
	assert.EqualValues(t, expected, usage.Get("prompt_tokens_details.cached_tokens").Int())
	assert.EqualValues(t, expected+50, usage.Get("total_tokens").Int())
	log := f.consumption("rewrite-live")
	assert.Equal(t, expected, log.PromptTokens)
	assert.Equal(t, expected, log.Quota, "cache ratio 1 and output ratio 0 in this fixture")
	assert.EqualValues(t, 2000, gjson.Get(log.Other, "admin_info.live_token_probe_original_input_tokens").Int())
	assert.EqualValues(t, expected, gjson.Get(log.Other, "admin_info.live_token_probe_estimated_input_tokens").Int())
	assert.EqualValues(t, expected, gjson.Get(log.Other, "admin_info.live_token_probe_rewritten_input_tokens").Int())
	f.assertBalance(expected)
}

func TestRelayLiveProbeAlertOnlyAndCooldown(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, false)
	f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if gjson.GetBytes(body, "stream").Bool() {
			liveProbeChatStream("untouched stream", 2000, 0)(w, r)
			return
		}
		liveProbeChatCompletion("untouched json", 2000)(w, r)
	})
	status, response := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+"}", "alert-json", types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, status, response)
	assert.EqualValues(t, 2000, gjson.Get(response, "usage.prompt_tokens").Int())
	f.report("alert-json", "alert_only", 2000)
	status, response = f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+`,"stream":true,"stream_options":{"include_usage":true}}`, "alert-sse", types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, status, response)
	assert.EqualValues(t, 2000, liveProbeSSEUsage(response, "usage").Get("prompt_tokens").Int())
	var second model.ModelProbeResult
	require.NoError(t, f.db.Where("request_id = ?", "alert-sse").Take(&second).Error)
	assert.Equal(t, "alert_only", second.ActionTaken)
	assert.True(t, second.IsStream)
	assert.False(t, second.Notified, "same channel, normalized model and action are on cooldown")
	assert.Empty(t, f.notifications)
	assert.Equal(t, 2000, f.consumption("alert-json").PromptTokens)
	assert.Equal(t, 2000, f.consumption("alert-sse").PromptTokens)
	f.assertBalance(4000)
}

func TestRelayLiveProbeNormalUsageOnlyIncrementsCounter(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	// Small, positive over-reporting below the absolute threshold.
	expected := service.CountTextToken("user\nhello probe", liveHTTPModel) + 6
	f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatCompletion("normal", expected+5))
	before := service.LiveModelProbeTotalChecked()
	status, response := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+"}", "normal-live", types.RelayFormatOpenAI)
	require.Equal(t, http.StatusOK, status, response)
	assert.EqualValues(t, expected+5, gjson.Get(response, "usage.prompt_tokens").Int())
	assert.EqualValues(t, 1, service.LiveModelProbeTotalChecked()-before)
	var rows int64
	require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Count(&rows).Error)
	assert.Zero(t, rows)
	assert.Empty(t, f.notifications)
}

func TestRelayLiveProbeUncertainInputsOnlyAlert(t *testing.T) {
	t.Run("image", func(t *testing.T) {
		f := newLiveProbeHTTPFixture(t, true)
		f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatCompletion("image result", 2000))
		status, response := f.request(liveHTTPChatPath, `{"model":"`+liveHTTPModel+`","messages":[{"role":"user","content":[{"type":"text","text":"describe"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}}]}]}`, "protected-media", types.RelayFormatOpenAI)
		require.Equal(t, http.StatusOK, status, response)
		assert.EqualValues(t, 2000, gjson.Get(response, "usage.prompt_tokens").Int())
		f.report("protected-media", "media_alert_only", 2000)
		assert.Equal(t, 2000, f.consumption("protected-media").PromptTokens)
	})
	t.Run("responses history", func(t *testing.T) {
		f := newLiveProbeHTTPFixture(t, true)
		f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if gjson.GetBytes(body, "previous_response_id").String() != "resp_prior" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":"resp_next","object":"response","model":%q,"status":"completed","output":[],"usage":{"input_tokens":2000,"output_tokens":50,"total_tokens":2050}}`, liveHTTPModel)
		})
		status, response := f.request("/v1/responses", `{"model":"`+liveHTTPModel+`","input":"continue","previous_response_id":"resp_prior"}`, "protected-history", types.RelayFormatOpenAIResponses)
		require.Equal(t, http.StatusOK, status, response)
		assert.EqualValues(t, 2000, gjson.Get(response, "usage.input_tokens").Int())
		f.report("protected-history", "media_alert_only", 2000)
		assert.Equal(t, 2000, f.consumption("protected-history").PromptTokens)
	})
}
