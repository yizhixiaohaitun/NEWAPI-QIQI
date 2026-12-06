package controller

import (
	"bufio"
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
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	tokenRoutingAttemptGroup = "routing-attempt"
	tokenRoutingAttemptKey   = "routingattemptfixturekey"
)

var tokenRoutingAttemptModelID atomic.Uint64

func setupTokenRoutingAttemptHTTP(t *testing.T, modelPrefix, strategy string) (*gorm.DB, string) {
	t.Helper()
	oldTranslate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	common.TranslateMessage = i18n.T
	t.Cleanup(func() { common.TranslateMessage = oldTranslate })
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldCache, oldRedis, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	oldRetry, oldCount, oldConsume, oldError := common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled
	oldFirstByte, oldStreamTimeout := constant.FirstByteTimeout, constant.StreamingTimeout
	oldStatuses, oldKeywords := operation_setting.AutomaticRetryStatusCodesToString(), operation_setting.AutomaticRetryKeywordsToString()
	oldGroups := setting.UserUsableGroups2JSONString()
	oldRatios, oldPrices, oldModelRatios := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString(), ratio_setting.ModelRatio2JSONString()
	adaptive, general, modelSettings := operation_setting.GetAdaptiveRoutingSetting(), operation_setting.GetGeneralSetting(), model_setting.GetGlobalSettings()
	oldAdaptive, oldPing, oldModelSettings := adaptive.Enabled, general.PingIntervalEnabled, *modelSettings
	groupSettings, quotaSettings := ratio_setting.GetGroupRatioSetting(), operation_setting.GetQuotaSetting()
	oldFestival, oldFreePreConsume := groupSettings.FestivalDiscountEnabled, quotaSettings.EnableFreeModelPreConsume
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldCache, oldRedis, oldBatch
		common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled = oldRetry, oldCount, oldConsume, oldError
		constant.FirstByteTimeout, constant.StreamingTimeout = oldFirstByte, oldStreamTimeout
		adaptive.Enabled, general.PingIntervalEnabled, *modelSettings = oldAdaptive, oldPing, oldModelSettings
		groupSettings.FestivalDiscountEnabled, quotaSettings.EnableFreeModelPreConsume = oldFestival, oldFreePreConsume
		operation_setting.AutomaticRetryKeywordsFromString(oldKeywords)
		require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(oldStatuses))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldModelRatios))
	})

	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	db := openRequestCompatibilitySQLite(t, ":memory:")
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.User{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
	model.DB, model.LOG_DB = db, db
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, false
	common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled = 1, false, true, false
	constant.FirstByteTimeout, constant.StreamingTimeout = 30, 30
	adaptive.Enabled, general.PingIntervalEnabled = false, false
	groupSettings.FestivalDiscountEnabled, quotaSettings.EnableFreeModelPreConsume = false, false
	modelSettings.AutoChatToResponsesEnabled, modelSettings.PassThroughRequestEnabled = false, false
	operation_setting.AutomaticRetryKeywordsFromString("")
	require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("502"))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"routing-attempt":"Fixture"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"routing-attempt":1}`))

	// Isolate process-wide observations even when go test repeats the fixture.
	modelName := fmt.Sprintf("%s-routing-attempt-%d", modelPrefix, tokenRoutingAttemptModelID.Add(1))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(fmt.Sprintf(`{%q:1}`, modelName)))
	route, err := common.Marshal(model.TokenRouting{Mode: model.TokenRouteModeAuto, Groups: []string{tokenRoutingAttemptGroup}, Strategy: strategy})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "routing-attempt", Group: tokenRoutingAttemptGroup, Status: common.UserStatusEnabled, Quota: 1000000, Setting: `{"billing_preference":"wallet_only"}`}).Error)
	require.NoError(t, db.Create(&model.Token{UserId: 1, Key: tokenRoutingAttemptKey, Status: common.TokenStatusEnabled, RemainQuota: 1000000, Routing: string(route)}).Error)
	service.InitHttpClient()
	return db, modelName
}

func addTokenRoutingAttemptChannel(t *testing.T, db *gorm.DB, modelName string, ch model.Channel) {
	t.Helper()
	ch.Group, ch.Models, ch.Status = tokenRoutingAttemptGroup, modelName, common.ChannelStatusEnabled
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Create(&model.Ability{Group: ch.Group, Model: ch.Models, ChannelId: ch.Id, Enabled: true, Priority: ch.Priority}).Error)
}

func newTokenRoutingAttemptGateway(t *testing.T, path string, format types.RelayFormat) func(key, payload string) (*http.Response, func()) {
	t.Helper()
	router := gin.New()
	router.Use(middleware.RequestId(), middleware.BodyStorageCleanup())
	// The fixture sends one request at a time. A fixed-length response can
	// reach EOF at the client before Relay has recorded the attempt.
	handlerDone := make(chan struct{}, 1)
	router.Use(func(c *gin.Context) {
		defer func() { handlerDone <- struct{}{} }()
		c.Next()
	})
	router.POST(path, middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, format) })
	gateway := httptest.NewServer(router)
	t.Cleanup(gateway.Close)
	client := gateway.Client()
	client.Timeout = 5 * time.Second
	return func(key, payload string) (*http.Response, func()) {
		t.Helper()
		request, err := http.NewRequest(http.MethodPost, gateway.URL+path, strings.NewReader(payload))
		require.NoError(t, err)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer sk-"+key)
		response, err := client.Do(request)
		require.NoError(t, err)
		t.Cleanup(func() { _ = response.Body.Close() }) // also close if an assertion fails before EOF
		return response, func() {
			t.Helper()
			select {
			case <-handlerDone:
			case <-time.After(client.Timeout):
				t.Fatal("relay handler did not finish after response EOF")
			}
			require.NoError(t, response.Body.Close())
		}
	}
}

func waitTokenRoutingAttemptUpstream(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-ctx.Done():
		return false
	}
}

func TestTokenRoutingR02HTTPRotatesMultiKey(t *testing.T) {
	testTokenRoutingMultiKeyFirstFailure(t, true)
}

func TestTokenRoutingDisabledKeepsLegacyMultiKeyFirstFailure(t *testing.T) {
	testTokenRoutingMultiKeyFirstFailure(t, false)
}

func testTokenRoutingMultiKeyFirstFailure(t *testing.T, custom bool) {
	t.Helper()
	db, modelName := setupTokenRoutingAttemptHTTP(t, "chat", model.TokenRouteDefault)
	if !custom {
		require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", 1).Updates(map[string]any{"group": tokenRoutingAttemptGroup, "routing": ""}).Error)
	}
	keys := make(chan string, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Authorization")
		keys <- key
		w.Header().Set("Content-Type", "application/json")
		if key != "Bearer local-second" {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `{"error":{"type":"upstream_error","message":"first key unavailable"}}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-fixture","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"second key succeeded"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":11,"total_tokens":18}}`, modelName)
	}))
	t.Cleanup(upstream.Close)
	addTokenRoutingAttemptChannel(t, db, modelName, model.Channel{
		Id: 8202, Type: constant.ChannelTypeOpenAI, Name: "two keys", BaseURL: &upstream.URL, Key: "local-first\nlocal-second",
		ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling},
	})

	request := newTokenRoutingAttemptGateway(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	response, finish := request(tokenRoutingAttemptKey, fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"fixture"}]}`, modelName))
	body, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	finish()
	if !custom {
		// The original serial path excludes the first failed channel, even if
		// it has more keys. Opting out must restore that behavior.
		require.Len(t, keys, 1, "disabled routing must not retry another key on the excluded channel: %s", body)
		assert.Equal(t, "Bearer local-first", <-keys)
		assert.GreaterOrEqual(t, response.StatusCode, http.StatusBadRequest)
		return
	}
	require.Len(t, keys, 2, "expected a fallback dispatch to the second upstream key: %s", body)
	assert.Equal(t, []string{"Bearer local-first", "Bearer local-second"}, []string{<-keys, <-keys})
	assert.Equal(t, http.StatusOK, response.StatusCode, string(body))
	assert.Contains(t, string(body), "second key succeeded")
}

func TestTokenRoutingR06HTTPMeasuresClaudeStreamFallback(t *testing.T) {
	// Keep this fixture on configured order so every request repeats the
	// fallback, even after the winner has enough measurements to rank.
	db, modelName := setupTokenRoutingAttemptHTTP(t, "claude", model.TokenRouteDefault)
	const (
		primaryID       = 8601
		winnerID        = 8602
		requests        = 5 // every request must produce a positive sample
		output          = 24
		firstOutputWait = 30 * time.Millisecond
	)
	var primaryCalls, winnerCalls atomic.Int32
	deltaReceived := make(chan struct{})
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		primaryCalls.Add(1)
		// This parent retries provider 502s, not an empty stream that has
		// already started with status 200.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"primary unavailable"}}`)
	}))
	t.Cleanup(primary.Close)
	winner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		winnerCalls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(frame string) {
			_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
			w.(http.Flusher).Flush()
		}
		send(fmt.Sprintf(`{"type":"message_start","message":{"id":"fallback-winner","model":%q,"content":[],"usage":{"input_tokens":7,"output_tokens":0}}}`, modelName))
		send(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)
		send(`{"type":"ping"}`)
		// Headers and housekeeping frames are flushed before the delay. A
		// header- or first-frame-based observation cannot pass the bound.
		if !waitTokenRoutingAttemptUpstream(r.Context(), firstOutputWait) {
			return
		}
		send(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"winning delta"}}`)
		select {
		case <-deltaReceived:
		case <-r.Context().Done():
			return
		}
		// Measure an interval between real deltas, after effective output has arrived.
		if !waitTokenRoutingAttemptUpstream(r.Context(), 175*time.Millisecond) {
			return
		}
		send(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"last generated delta"}}`)
		send(`{"type":"content_block_stop","index":0}`)
		send(fmt.Sprintf(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":%d}}`, output))
		send(`{"type":"message_stop"}`)
	}))
	t.Cleanup(winner.Close)
	addTokenRoutingAttemptChannel(t, db, modelName, model.Channel{Id: primaryID, Type: constant.ChannelTypeAnthropic, Key: "local-empty", BaseURL: &primary.URL, Priority: common.GetPointer(int64(10))})
	addTokenRoutingAttemptChannel(t, db, modelName, model.Channel{Id: winnerID, Type: constant.ChannelTypeAnthropic, Key: "local-winner", BaseURL: &winner.URL})

	request := newTokenRoutingAttemptGateway(t, "/v1/messages", types.RelayFormatClaude)
	payload := fmt.Sprintf(`{"model":%q,"stream":true,"max_tokens":64,"messages":[{"role":"user","content":"fixture"}]}`, modelName)
	for range requests {
		response, finish := request(tokenRoutingAttemptKey, payload)
		require.Equal(t, http.StatusOK, response.StatusCode)
		require.Contains(t, response.Header.Get("Content-Type"), "text/event-stream")
		reader := bufio.NewReader(response.Body)
		var preamble strings.Builder
		for {
			line, err := reader.ReadString('\n')
			require.NoError(t, err, preamble.String())
			preamble.WriteString(line)
			if strings.Contains(line, "winning delta") {
				break
			}
		}
		// The client saw only the retry's frames; the primary was never committed.
		assert.Contains(t, preamble.String(), "fallback-winner")
		assert.NotContains(t, preamble.String(), "primary unavailable")
		select {
		case deltaReceived <- struct{}{}:
		case <-time.After(time.Second):
			t.Fatal("winning stream did not wait for the observed text frame")
		}
		tail, err := io.ReadAll(reader)
		require.NoError(t, err)
		finish()
		assert.Contains(t, string(tail), `"output_tokens":24`)
		assert.Contains(t, string(tail), `"type":"message_stop"`)
	}
	assert.EqualValues(t, requests, primaryCalls.Load())
	assert.EqualValues(t, requests, winnerCalls.Load())

	var logs []model.Log
	require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, requests, "one deferred settlement per completed retry")
	for _, entry := range logs {
		assert.Equal(t, winnerID, entry.ChannelId)
		assert.Equal(t, 7, entry.PromptTokens)
		assert.Equal(t, output, entry.CompletionTokens)
	}
	now := time.Now()
	latency, ok := model.TokenRoutingExperience(winnerID, modelName, model.TokenRouteLatency, true, now)
	require.True(t, ok, "winning text frames should produce a latency observation")
	// The score is 1/(1+seconds); invert it before comparing in milliseconds.
	require.Positive(t, latency)
	firstWaitMS := (1/latency - 1) * 1000
	assert.GreaterOrEqual(t, firstWaitMS, float64(firstOutputWait.Milliseconds())/2, "the delay before effective output must be included")
	throughput, ok := model.TokenRoutingExperience(winnerID, modelName, model.TokenRouteThroughput, true, now)
	assert.True(t, ok, "each deferred settlement must contribute its upstream usage to throughput")
	assert.Positive(t, throughput)
	assert.Less(t, throughput, float64(output)/(150*time.Millisecond).Seconds(), "the upstream generation interval must be included")
	stability, ok := model.TokenRoutingExperience(primaryID, modelName, model.TokenRouteStability, true, now)
	require.True(t, ok, "the failed primary is measured separately from its retries")
	assert.Zero(t, stability)
	stability, ok = model.TokenRoutingExperience(winnerID, modelName, model.TokenRouteStability, true, now)
	require.True(t, ok)
	assert.Equal(t, 1.0, stability)
	_, ok = model.TokenRoutingExperience(primaryID, modelName, model.TokenRouteThroughput, true, now)
	assert.False(t, ok, "a failed primary must have no throughput")
}

func TestTokenRoutingHTTPNonStreamUsageChangesThroughputSelection(t *testing.T) {
	db, modelName := setupTokenRoutingAttemptHTTP(t, "chat-throughput", model.TokenRouteThroughput)
	const (
		primaryID     = 8701
		alternateID   = 8702
		primarySlug   = "attempt-primary"
		alternateSlug = "attempt-alternate"
		trainingKey   = "routingattempttrainingkey"
		samples       = 5
		input         = 7
		primaryOutput = 8
		altOutput     = 256
	)
	// Use a second HTTP token to sample the alternate without changing the route under test.
	trainingRoute, err := common.Marshal(model.TokenRouting{
		Mode: model.TokenRouteModeAuto, Groups: []string{tokenRoutingAttemptGroup}, Strategy: model.TokenRouteThroughput, IgnoredProviders: []string{primarySlug},
	})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.Token{UserId: 1, Key: trainingKey, Status: common.TokenStatusEnabled, RemainQuota: 1000000, Routing: string(trainingRoute)}).Error)

	addUpstream := func(id int, slug string, priority int64, delay time.Duration, output int) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !waitTokenRoutingAttemptUpstream(r.Context(), delay) {
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":%q,"object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`, slug, modelName, slug, input, output, input+output)
		}))
		t.Cleanup(upstream.Close)
		addTokenRoutingAttemptChannel(t, db, modelName, model.Channel{
			Id: id, Type: constant.ChannelTypeOpenAI, Name: slug, BaseURL: &upstream.URL, Key: "local-" + slug,
			Tag: common.GetPointer("provider:" + slug), Priority: &priority,
		})
	}
	// The alternate has lower priority and waits longer, but generates more reported tokens per second.
	addUpstream(primaryID, primarySlug, 10, 125*time.Millisecond, primaryOutput)
	addUpstream(alternateID, alternateSlug, 0, 200*time.Millisecond, altOutput)

	request := newTokenRoutingAttemptGateway(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	payload := fmt.Sprintf(`{"model":%q,"stream":false,"messages":[{"role":"user","content":"fixture"}]}`, modelName)
	checkResponse := func(key, slug string, output int) {
		t.Helper()
		response, finish := request(key, payload)
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		finish()
		require.Equal(t, http.StatusOK, response.StatusCode, string(body))
		require.Contains(t, string(body), fmt.Sprintf(`"content":%q`, slug))
		require.Contains(t, string(body), fmt.Sprintf(`"completion_tokens":%d`, output))
	}
	for range samples {
		checkResponse(tokenRoutingAttemptKey, primarySlug, primaryOutput)
	}
	const minRankSamples = 3
	for range minRankSamples - 1 {
		checkResponse(trainingKey, alternateSlug, altOutput)
	}
	checkResponse(tokenRoutingAttemptKey, primarySlug, primaryOutput) // still not enough data to rank both
	checkResponse(trainingKey, alternateSlug, altOutput)
	checkResponse(tokenRoutingAttemptKey, alternateSlug, altOutput) // third observation activates ranking
	for range samples - minRankSamples {
		checkResponse(trainingKey, alternateSlug, altOutput)
	}

	now := time.Now()
	primaryScore, ok := model.TokenRoutingExperience(primaryID, modelName, model.TokenRouteThroughput, false, now)
	require.True(t, ok, "nonstream primary usage should produce throughput samples")
	altScore, ok := model.TokenRoutingExperience(alternateID, modelName, model.TokenRouteThroughput, false, now)
	require.True(t, ok, "nonstream alternate usage should produce throughput samples")
	require.Greater(t, altScore, primaryScore)
	checkResponse(tokenRoutingAttemptKey, alternateSlug, altOutput) // same route; measured throughput now wins
}

func TestTokenRoutingHTTPOnlyCustomAndNeverSynthesizesOutputUsage(t *testing.T) {
	db, modelName := setupTokenRoutingAttemptHTTP(t, "chat-usage-evidence", model.TokenRouteThroughput)
	const legacyKey = "routingattemptlegacykey"
	const channelID = 8801
	const bodyWait = 75 * time.Millisecond
	require.NoError(t, db.Create(&model.Token{UserId: 1, Key: legacyKey, Status: common.TokenStatusEnabled, RemainQuota: 1000000}).Error)
	var dispatches atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := dispatches.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.(http.Flusher).Flush() // make headers immediate but hold the JSON response
		if !waitTokenRoutingAttemptUpstream(r.Context(), bodyWait) {
			return
		}
		usage := ""
		if n <= 3 {
			usage = `,"usage":{"prompt_tokens":7,"completion_tokens":11,"total_tokens":18}`
		}
		_, _ = fmt.Fprintf(w, `{"id":"fixture","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"actual answer"},"finish_reason":"stop"}]%s}`, modelName, usage)
	}))
	t.Cleanup(upstream.Close)
	addTokenRoutingAttemptChannel(t, db, modelName, model.Channel{Id: channelID, Type: constant.ChannelTypeOpenAI, Key: "local-fixture", BaseURL: &upstream.URL})
	request := newTokenRoutingAttemptGateway(t, "/v1/chat/completions", types.RelayFormatOpenAI)
	payload := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"fixture"}]}`, modelName)
	check := func(key string) {
		t.Helper()
		response, finish := request(key, payload)
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		finish()
		require.Equal(t, http.StatusOK, response.StatusCode, string(body))
		require.Contains(t, string(body), "actual answer")
	}
	for range 3 {
		check(legacyKey)
	}
	_, ok := model.TokenRoutingExperience(channelID, modelName, model.TokenRouteStability, false, time.Now())
	require.False(t, ok, "three ordinary-key exchanges never train the custom router")
	for range 3 {
		check(tokenRoutingAttemptKey)
	}
	latency, ok := model.TokenRoutingExperience(channelID, modelName, model.TokenRouteLatency, false, time.Now())
	require.True(t, ok, "custom keys measure even without provider usage")
	require.Positive(t, latency)
	assert.GreaterOrEqual(t, (1/latency-1)*1000, float64(bodyWait.Milliseconds())*0.8, "non-stream latency must include the upstream body wait")
	_, ok = model.TokenRoutingExperience(channelID, modelName, model.TokenRouteThroughput, false, time.Now())
	assert.False(t, ok, "neither billing estimates nor legacy-key usage is valid throughput evidence")
}

func TestTokenRoutingHTTPPaidChatFallback(t *testing.T) {
	for _, tc := range []struct {
		name                string
		lowRatio, highRatio int
		wallet, token       int
		status              int
	}{
		{"higher_price_success", 1, 3, 8, 8, http.StatusOK},
		{"wallet_short", 1, 3, 2, 8, http.StatusForbidden},
		{"key_short", 1, 3, 8, 2, http.StatusForbidden},
		{"free_then_paid", 0, 3, 8, 8, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, modelName := setupTokenRoutingAttemptHTTP(t, "chat-billing", model.TokenRoutePrice)
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"routing-attempt":"Fixture","chat-low":"Low","chat-high":"High"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(fmt.Sprintf(`{"routing-attempt":1,"chat-low":%d,"chat-high":%d}`, tc.lowRatio, tc.highRatio)))
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(fmt.Sprintf(`{%q:1}`, modelName)))
			route, err := common.Marshal(model.TokenRouting{Mode: model.TokenRouteModeAuto, Groups: []string{"chat-high", "chat-low"}, Strategy: model.TokenRoutePrice})
			require.NoError(t, err)
			unit := common.QuotaFromFloat(common.QuotaPerUnit)
			require.NoError(t, db.Model(&model.User{}).Where("id = 1").Update("quota", tc.wallet*unit).Error)
			require.NoError(t, db.Model(&model.Token{}).Where("user_id = 1").Updates(map[string]any{"remain_quota": tc.token * unit, "routing": string(route)}).Error)

			type reservation struct {
				channel, wallet, remain, used int
			}
			observed := make(chan reservation, 4)
			for i, group := range []string{"chat-low", "chat-high"} {
				id := 9201 + i
				provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					var key model.Token
					wallet, err := model.GetUserQuota(1, true)
					assert.NoError(t, err)
					assert.NoError(t, db.Where("user_id = 1").Take(&key).Error)
					observed <- reservation{id, wallet, key.RemainQuota, key.UsedQuota}
					w.Header().Set("Content-Type", "application/json")
					if i == 0 {
						w.WriteHeader(http.StatusBadGateway)
						_, _ = io.WriteString(w, `{"error":{"type":"upstream_error","message":"temporary failure"}}`)
						return
					}
					_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-winner","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"winner"},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":11,"total_tokens":18}}`, modelName)
				}))
				t.Cleanup(provider.Close)
				ch := model.Channel{Id: id, Type: constant.ChannelTypeOpenAI, Name: group, Group: group, Models: modelName, Status: common.ChannelStatusEnabled, BaseURL: &provider.URL, Key: "local-chat-fixture"}
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, db.Create(&model.Ability{Group: group, Model: modelName, ChannelId: id, Enabled: true}).Error)
			}
			request := newTokenRoutingAttemptGateway(t, "/v1/chat/completions", types.RelayFormatOpenAI)
			response, finish := request(tokenRoutingAttemptKey, fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"fixture"}]}`, modelName))
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			finish()
			require.Equal(t, tc.status, response.StatusCode, string(body))
			var logs []model.Log
			require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
			finalDebit, count := 0, 1
			if tc.status == http.StatusOK {
				assert.Contains(t, string(body), "chatcmpl-winner")
				finalDebit, count = tc.highRatio*unit, 2
				require.Len(t, logs, 1)
				assert.Equal(t, 9202, logs[0].ChannelId)
				assert.Equal(t, "chat-high", logs[0].Group)
				assert.Equal(t, finalDebit, logs[0].Quota)
			} else {
				assert.Empty(t, logs)
			}
			require.Len(t, observed, count, "an unaffordable alternate must never be dispatched")
			for i, ratio := range []int{tc.lowRatio, tc.highRatio}[:count] {
				assert.Equal(t, reservation{9201 + i, (tc.wallet - ratio) * unit, (tc.token - ratio) * unit, ratio * unit}, <-observed)
			}
			require.Eventually(t, func() bool {
				wallet, walletErr := model.GetUserQuota(1, true)
				var key model.Token
				return walletErr == nil && db.Where("user_id = 1").Take(&key).Error == nil && wallet == tc.wallet*unit-finalDebit && key.RemainQuota == tc.token*unit-finalDebit && key.UsedQuota == finalDebit
			}, time.Second, 10*time.Millisecond, "charge the winning price only, or release all quota")
		})
	}
}

// A timeout selected by this key is a request policy, not evidence that the
// channel would have missed the site's deadline for other keys.
func TestTokenRoutingHTTPFirstByteAttribution(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		siteSeconds, keySeconds      int
		providerRejects, wantPenalty bool
	}{
		{"shorter_key_deadline", 30, 1, false, false},
		{"site_has_no_deadline", 0, 1, false, false},
		{"site_deadline", 1, 0, false, true},
		{"real_upstream_503", 30, 1, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, modelName := setupTokenRoutingAttemptHTTP(t, "chat-ttfb-"+tc.name, model.TokenRouteStability)
			operation_setting.GetAdaptiveRoutingSetting().Enabled = true
			constant.FirstByteTimeout = tc.siteSeconds
			if tc.keySeconds > 0 {
				require.NoError(t, db.Model(&model.Token{}).Where("user_id = ?", 1).Update("first_byte_timeout", tc.keySeconds).Error)
			}
			var dispatched atomic.Int32
			stop := make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				dispatched.Add(1)
				_, _ = io.Copy(io.Discard, r.Body)
				if tc.providerRejects {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"error":{"type":"server_error","message":"fixture unavailable"}}`)
					return
				}
				select {
				case <-r.Context().Done():
				case <-stop:
				}
			}))
			t.Cleanup(func() { close(stop); up.Close() })
			const id = 9761
			addTokenRoutingAttemptChannel(t, db, modelName, model.Channel{Id: id, Type: constant.ChannelTypeOpenAI, Name: "first-byte-fixture", Key: "fixture", BaseURL: &up.URL})
			for range 5 {
				model.RecordAdaptiveRoutingOutcome(id, modelName, true)
				model.RecordTokenRoutingObservation(id, modelName, model.TokenRoutingObservation{Stream: true, Success: true})
			}
			request := newTokenRoutingAttemptGateway(t, "/v1/chat/completions", types.RelayFormatOpenAI)
			resp, finish := request(tokenRoutingAttemptKey, fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"fixture"}]}`, modelName))
			_, err := io.Copy(io.Discard, resp.Body)
			require.NoError(t, err)
			finish()
			require.Positive(t, dispatched.Load(), "the attempt must have reached the local upstream")
			require.GreaterOrEqual(t, resp.StatusCode, 400)
			global := model.AdaptiveRoutingMultiplier(id, modelName)
			routed, ok := model.TokenRoutingExperience(id, modelName, model.TokenRouteStability, true, time.Now())
			require.True(t, ok)
			if tc.wantPenalty {
				assert.Less(t, global, 1.0)
				assert.Less(t, routed, 1.0)
			} else {
				assert.Equal(t, 1.0, global, "a key's short deadline must not penalize ordinary keys")
				assert.Equal(t, 1.0, routed, "a key's short deadline must not penalize other routed keys")
			}
		})
	}
}
