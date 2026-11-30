package controller

import (
	"context"
	"fmt"
	"io"
	"math/rand"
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
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayHTTPAdaptiveRecoveryProbeRetry(t *testing.T) {
	const group, name, path = "recovery-probe-http", "claude-recovery-probe-http", "/v1/messages"
	const probeID, smoothID = 17201, 17202
	adaptive := operation_setting.GetAdaptiveRoutingSetting()
	oldAdaptive := adaptive.Enabled
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldCache, oldRedis, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	oldRetry, oldCount, oldConsume, oldError := common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled
	oldAutoDisable := common.AutomaticDisableChannelEnabled
	oldStreamingTimeout := constant.StreamingTimeout
	oldRatios, oldPrices := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	oldFree := operation_setting.GetQuotaSetting().EnableFreeModelPreConsume
	oldRetryPolicy := common.OptionMap[operation_setting.ChannelRetryPolicyOption]
	if oldRetryPolicy == "" {
		oldRetryPolicy = operation_setting.DefaultChannelRetryPolicy
	}
	t.Cleanup(func() {
		adaptive.Enabled = oldAdaptive
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldCache, oldRedis, oldBatch
		common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled = oldRetry, oldCount, oldConsume, oldError
		common.AutomaticDisableChannelEnabled = oldAutoDisable
		constant.StreamingTimeout = oldStreamingTimeout
		operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = oldFree
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		require.NoError(t, operation_setting.SetChannelRetryPolicy(oldRetryPolicy))
	})
	adaptive.Enabled = true
	constant.StreamingTimeout = 10
	db := openRequestCompatibilitySQLite(t, ":memory:")
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.User{}, &model.Log{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
	model.DB, model.LOG_DB = db, db
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, false
	common.RetryTimes, constant.CountToken, common.LogConsumeEnabled, constant.ErrorLogEnabled = 1, false, false, false
	common.AutomaticDisableChannelEnabled = false
	operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"`+group+`":1}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"`+name+`":0}`))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "probe-http-user", Quota: 1000000, Status: common.UserStatusEnabled}).Error)
	// The native stream starts in the race runner, but the retry deadline is far
	// shorter than its backup delay. No backup can consume the retry being tested.
	require.NoError(t, operation_setting.SetChannelRetryPolicy(`[{"stream_hedge":{"delay_ms":300000}},{"status":503,"action":"retry"}]`))

	var mu sync.Mutex
	var calls []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-api-key")
		mu.Lock()
		calls = append(calls, key)
		mu.Unlock()
		if key == "probe-1" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"local probe failed"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintf(w, `event: message_start
data: {"type":"message_start","message":{"id":"msg_local","type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":1,"output_tokens":0}}}

event: content_block_start
data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}

event: content_block_delta
data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}

event: content_block_stop
data: {"type":"content_block_stop","index":0}

event: message_delta
data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}

event: message_stop
data: {"type":"message_stop"}

`, name, key)
	}))
	defer upstream.Close()

	probePriority, smoothPriority, probeWeight, smoothWeight := int64(0), int64(10), uint(0), uint(1)
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: probeID, Type: constant.ChannelTypeAnthropic, Name: "probe", Key: "probe-1\nprobe-2", BaseURL: &upstream.URL, Group: group, Models: name, Status: common.ChannelStatusEnabled, Priority: &probePriority, Weight: &probeWeight, ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling}},
		{Id: smoothID, Type: constant.ChannelTypeAnthropic, Name: "smooth", Key: "smooth", BaseURL: &upstream.URL, Group: group, Models: name, Status: common.ChannelStatusEnabled, Priority: &smoothPriority, Weight: &smoothWeight},
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: group, Model: name, ChannelId: probeID, Enabled: true, Priority: &probePriority, Weight: probeWeight},
		{Group: group, Model: name, ChannelId: smoothID, Enabled: true, Priority: &smoothPriority, Weight: smoothWeight},
	}).Error)
	for range 20 {
		model.RecordAdaptiveChannelObservation(probeID, name, model.AdaptiveChannelObservation{Stream: true, Reason: model.AdaptiveFailureUpstream5xx})
	}
	service.InitHttpClient()

	router := gin.New()
	router.POST(path, func(c *gin.Context) {
		defer common.CleanupBodyStorage(c)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, group)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{AcceptUnsetRatioModel: true})
		common.SetContextKey(c, constant.ContextKeyUserId, 1)
		common.SetContextKey(c, constant.ContextKeyUserQuota, 1000000)
		c.Next()
	}, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatClaude) })

	checkRetry := func(t *testing.T, wantKey string) {
		t.Helper()
		mu.Lock()
		calls = nil
		mu.Unlock()
		// One deterministic draw through the real distributor, without
		// waiting for a probe to occur by chance.
		t.Setenv("GODEBUG", "randseednop=0")
		rand.Seed(33)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, path, strings.NewReader(`{"model":"`+name+`","max_tokens":16,"stream":true,"messages":[{"role":"user","content":"hi"}]}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)

		mu.Lock()
		actualCalls := append([]string(nil), calls...)
		mu.Unlock()
		require.NotEmpty(t, actualCalls, response.Body.String())
		require.Equal(t, "probe-1", actualCalls[0], "fixture must hit the probe channel first")
		assert.Equal(t, []string{"probe-1", wantKey}, actualCalls)
		assert.Equal(t, http.StatusOK, response.Code, response.Body.String())
		assert.Contains(t, response.Body.String(), fmt.Sprintf(`"text":%q`, wantKey))
	}
	t.Run("retry uses untried smooth channel", func(t *testing.T) {
		checkRetry(t, "smooth")
	})
	t.Run("no eligible alternative keeps key rotation", func(t *testing.T) {
		// The smooth channel still exists, but it is not a candidate for this model.
		require.NoError(t, db.Model(&model.Ability{}).Where("channel_id = ?", smoothID).Update("enabled", false).Error)
		probe, err := model.GetChannelById(probeID, true)
		require.NoError(t, err)
		probe.ChannelInfo.MultiKeyPollingIndex = 0
		require.NoError(t, probe.SaveChannelInfo())
		checkRetry(t, "probe-2")
	})
}
