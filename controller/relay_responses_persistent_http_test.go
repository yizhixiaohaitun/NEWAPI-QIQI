package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
)

func TestResponsesPersistentExpiredToolResultDoesNotRetry(t *testing.T) {
	const expired = `{"error":{"code":"reasoning_deadline_exceeded","message":"turn expired","type":"invalid_request_error"}}`
	for _, status := range []int{http.StatusBadRequest, http.StatusServiceUnavailable} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		err := service.RelayErrorHandler(t.Context(), &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(expired))}, false)
		require.NotNil(t, err)
		assert.Equal(t, "reasoning_deadline_exceeded", err.ToOpenAIError().Code)
		assert.False(t, shouldRetry(c, err, 1), "expired tool output cannot be replayed even with an upstream status of %d", status)
	}
}

func TestRelayHTTPResponsesPersistentDeadlineStopsBeforeRetry(t *testing.T) {
	for _, tc := range []struct {
		name, frame string
		status      int
	}{
		{"empty incomplete", `{"type":"response.incomplete","response":{"status":"incomplete","incomplete_details":{"reason":"reasoning_deadline_exceeded"},"output":[]}}`, http.StatusOK},
		{"expired continuation", `{"type":"response.failed","response":{"error":{"code":"reasoning_deadline_exceeded","message":"turn expired"}}}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Keep A open. A terminal deadline must not wait for EOF or consume the spare channel.
			result := runResponsesBoundaryRelay(t, responsesBoundaryFixture{a: "data: " + tc.frame + "\n\n", holdA: true, streamRetries: 1})
			assert.Equal(t, []string{"A"}, result.calls)
			assert.Equal(t, tc.status, result.status, result.body)
			assert.Contains(t, result.body, "reasoning_deadline_exceeded")
		})
	}
}

func TestRelayHTTPResponsesPersistentClock(t *testing.T) {
	const (
		path          = "/v1/responses"
		group         = "persistent-clock-http"
		clientModel   = "astra-clock-alias"
		upstreamModel = "gpt-6.3-astra"
		quota         = 1000000
		include       = `["reasoning.encrypted_content"]`
		reasoning     = `{"experimental":{"persistent":{"deadline":"24h"}}}`
		tools         = `[{"type":"clock"},{"type":"function","name":"lookup_slot","parameters":{"type":"object","properties":{"slot":{"type":"string"}},"required":["slot"],"additionalProperties":false}}]`
		prompt        = `{"type":"message","role":"user","content":[{"type":"input_text","text":"Check whether 14:30 UTC is available."}]}`
		toolResult    = `{"type":"function_call_output","call_id":"call_slot","output":"available"}`
		firstOutput   = `[
			{"type":"reasoning_deadline","id":"rd_1","deadline":"2026-12-08T14:00:00Z","reason":"activated"},
			{"type":"current_time_reminder","id":"ctr_1","current_time":"2026-12-07T14:00:00Z"},
			{"type":"clock_call","id":"cc_1","call_id":"call_clock"},
			{"type":"clock_call_output","id":"cco_1","call_id":"call_clock","output":"2026-12-07T14:20:00Z"},
			{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"synthetic-ciphertext"},
			{"type":"message","id":"msg_check","role":"assistant","phase":"commentary","status":"completed","content":[{"type":"output_text","text":"Checking the slot.","annotations":[]}]},
			{"type":"function_call","id":"fc_1","call_id":"call_slot","name":"lookup_slot","arguments":"{\"slot\":\"14:30 UTC\"}","status":"completed"}
		]`
		secondOutput = `[{"type":"message","id":"msg_done","role":"assistant","phase":"final_answer","status":"completed","content":[{"type":"output_text","text":"The slot is available.","annotations":[]}]}]`
	)

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldCache, oldRedis, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	oldRetry, oldCount, oldLog, oldErrorLog := common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled
	oldRatios, oldPrices, oldMode := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString(), gin.Mode()
	global, quotaSetting := model_setting.GetGlobalSettings(), operation_setting.GetQuotaSetting()
	oldPass, oldFree := global.PassThroughRequestEnabled, quotaSetting.EnableFreeModelPreConsume
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLogType)
		common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldCache, oldRedis, oldBatch
		common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled = oldRetry, oldCount, oldLog, oldErrorLog
		global.PassThroughRequestEnabled, quotaSetting.EnableFreeModelPreConsume = oldPass, oldFree
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		assert.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		gin.SetMode(oldMode)
	})
	gin.SetMode(gin.TestMode)
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, false
	common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled = 0, false, false, false
	global.PassThroughRequestEnabled, quotaSetting.EnableFreeModelPreConsume = false, false
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"`+group+`":1}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"`+clientModel+`":0}`))
	db := openRequestCompatibilitySQLite(t, ":memory:")
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
	user := model.User{Username: "clock-http", Group: group, Quota: quota, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "persistent-clock-local", RemainQuota: quota, Status: common.TokenStatusEnabled}
	require.NoError(t, db.Create(&token).Error)
	service.InitHttpClient()
	t.Cleanup(service.GetHttpClient().CloseIdleConnections)

	var mu sync.Mutex
	var bodies []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, path, r.URL.Path)
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		mu.Lock()
		bodies = append(bodies, string(body))
		call := len(bodies)
		mu.Unlock()
		output := secondOutput
		if call == 1 {
			output = firstOutput
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"resp_%d","object":"response","model":%q,"status":"completed","output":%s,"usage":{"input_tokens":6,"output_tokens":4,"total_tokens":10}}`, call, upstreamModel, output)
	}))
	t.Cleanup(upstream.Close)
	channel := model.Channel{
		Type: constant.ChannelTypeOpenAI, Name: "clock-loopback", Key: "local-only", BaseURL: &upstream.URL,
		Group: group, Models: clientModel, Status: common.ChannelStatusEnabled,
		Setting:      common.GetPointer(`{"pass_through_body_enabled":false}`),
		ModelMapping: common.GetPointer(`{"` + clientModel + `":"` + upstreamModel + `"}`),
	}
	require.NoError(t, channel.Insert())
	router := gin.New()
	router.Use(middleware.BodyStorageCleanup())
	router.POST(path, func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, group)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		common.SetContextKey(c, constant.ContextKeyUserId, user.Id)
		common.SetContextKey(c, constant.ContextKeyUserQuota, quota)
		common.SetContextKey(c, constant.ContextKeyTokenId, token.Id)
		common.SetContextKey(c, constant.ContextKeyTokenKey, token.Key)
		c.Next()
	}, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })

	post := func(input string) json.RawMessage {
		body := `{"model":"` + clientModel + `","service_tier":"fast","store":false,"include":` + include + `,"reasoning":` + reasoning + `,"tools":` + tools + `,"input":` + input + `}`
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		result := httptest.NewRecorder()
		router.ServeHTTP(result, request)
		require.Equal(t, http.StatusOK, result.Code, result.Body.String())
		var response struct {
			Status string          `json:"status"`
			Output json.RawMessage `json:"output"`
		}
		require.NoError(t, common.Unmarshal(result.Body.Bytes(), &response))
		require.Equal(t, "completed", response.Status)
		return response.Output
	}

	firstInput := `[` + prompt + `]`
	output := post(firstInput)
	require.JSONEq(t, firstOutput, string(output), "keep clock, reasoning and tool history in order")
	// Replay the actual response output; only the ordinary function needs a client result.
	var history []json.RawMessage
	require.NoError(t, common.Unmarshal(output, &history))
	replay := append([]json.RawMessage{json.RawMessage(prompt)}, history...)
	replay = append(replay, json.RawMessage(toolResult))
	continuation, err := common.Marshal(replay)
	require.NoError(t, err)
	assert.JSONEq(t, secondOutput, string(post(string(continuation))), "tool continuation has no new reasoning_deadline")

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, bodies, 2, "exactly one upstream POST per turn")
	for i, turn := range []struct{ name, input string }{{"first turn", firstInput}, {"tool continuation", string(continuation)}} {
		var got map[string]json.RawMessage
		require.NoError(t, common.UnmarshalJsonStr(bodies[i], &got))
		assert.JSONEq(t, `"`+upstreamModel+`"`, string(got["model"]), "%s: model mapping proves this is not raw passthrough", turn.name)
		assert.JSONEq(t, `"fast"`, string(got["service_tier"]), turn.name)
		assert.JSONEq(t, `false`, string(got["store"]), turn.name)
		assert.JSONEq(t, include, string(got["include"]), turn.name)
		assert.JSONEq(t, tools, string(got["tools"]), turn.name)
		assert.JSONEq(t, reasoning, string(got["reasoning"]), "%s: retain the 24h setting without effort; upstream reasoning=%s", turn.name, got["reasoning"])
		assert.NotContains(t, got, "previous_response_id", turn.name)
		assert.JSONEq(t, turn.input, string(got["input"]), "%s: preserve ordered input without adding configuration_update", turn.name)
	}
}

func TestResponsesPersistentCodeOnlyExpiry(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	err := service.RelayErrorHandler(t.Context(), &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(`{"error":{"code":"reasoning_deadline_exceeded"}}`))}, false)
	require.NotNil(t, err)
	assert.Equal(t, "reasoning_deadline_exceeded", err.ToOpenAIError().Code)
	assert.False(t, shouldRetry(c, err, 1))
}
