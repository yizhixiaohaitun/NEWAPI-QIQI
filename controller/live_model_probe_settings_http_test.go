package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestLiveModelProbeSettingsHTTP(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, false)
	require.NoError(t, f.db.AutoMigrate(&model.Option{}))
	common.OptionMapRWMutex.Lock()
	oldOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	oldExport := common.DataExportEnabled
	common.DataExportEnabled = false // Keep consumption in SQLite, not the process-wide export cache.
	t.Cleanup(func() {
		common.DataExportEnabled = oldExport
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
	})

	const (
		historyPath   = "/api/channel/model_probe"
		settingsPath  = historyPath + "/settings"
		promptMarker  = "local-probe-private-prompt-d45"
		replyMarker   = "local-probe-private-reply-c27"
		chatBody      = `{"model":"` + liveHTTPModel + `","messages":[{"role":"user","content":"` + promptMarker + `"}]}`
		upstreamUsage = 2000
	)
	upstream := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatCompletion(replyMarker, upstreamUsage))
	engine := gin.New()
	// The router tests authorization; keep both management and relay on one loopback listener.
	engine.PUT(settingsPath, UpdateModelProbeSettings)
	engine.GET(settingsPath, GetModelProbeSettings)
	engine.GET(historyPath, GetModelProbe)
	relayDone := make(chan struct{}, 1)
	engine.POST(liveHTTPChatPath, middleware.RequestId(), func(c *gin.Context) {
		defer func() { relayDone <- struct{}{} }()
		defer common.CleanupBodyStorage(c)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, liveHTTPGroup)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, liveHTTPGroup)
		common.SetContextKey(c, constant.ContextKeyUserId, 1)
		common.SetContextKey(c, constant.ContextKeyUserQuota, liveHTTPCredits)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
		common.SetContextKey(c, constant.ContextKeyTokenId, 2)
		common.SetContextKey(c, constant.ContextKeyTokenKey, "probe-local-key")
		c.Next()
	}, middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAI) })
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)

	request := func(method, path, body string, wantStatus int) (response, requestID string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, method, gateway.URL+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		res, err := gateway.Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.Equal(t, wantStatus, res.StatusCode, "%s %s: %s", method, path, data)
		if method == http.MethodPost {
			// Reading the response is not sufficient to prove settlement and enqueue are done.
			select {
			case <-relayDone:
			case <-ctx.Done():
				t.Fatal("relay handler did not finish")
			}
			f.drainReports()
		}
		return string(data), res.Header.Get(common.RequestIdKey)
	}
	history := func() (checked int64, rows []gjson.Result) {
		t.Helper()
		body, _ := request(http.MethodGet, historyPath+"?source=live&channel_id=101", "", http.StatusOK)
		require.Equal(t, "true", gjson.Get(body, "success").Raw, body)
		assert.NotContains(t, body, promptMarker)
		assert.NotContains(t, body, replyMarker)
		count := gjson.Get(body, "data.summary.total_checked")
		results := gjson.Get(body, "data.results")
		require.Equal(t, gjson.Number, count.Type, body)
		require.True(t, results.IsArray(), body)
		return count.Int(), results.Array()
	}

	checkedBefore, rowsBefore := history()
	require.Empty(t, rowsBefore)
	charged := 0
	for _, tc := range []struct {
		name                    string
		enabled, alert, enforce bool
		reject                  bool
		status                  int
		action                  string
	}{
		{name: "initially off", alert: true, enforce: true, status: http.StatusOK},
		{name: "alert only", enabled: true, alert: true, status: http.StatusOK, action: "alert_only"},
		{name: "enforce without alert", enabled: true, enforce: true, status: http.StatusBadGateway, action: "blocked"},
		{name: "enforce after rejected PUT", enabled: true, enforce: true, reject: true, status: http.StatusBadGateway, action: "blocked"},
		{name: "explicitly disable channel 101", enabled: true, status: http.StatusOK},
	} {
		t.Log(tc.name)
		scope := "selected_channels"
		if !tc.enabled {
			scope = "all_channels" // A listed, otherwise active channel is still gated by enabled=false.
		}
		wantSettings := fmt.Sprintf(`{
			"enabled":%t, "scope":%q, "threshold_percent":30, "min_delta_tokens":10,
			"notify_cooldown_minutes":15, "skip_enforce_on_media":true,
			"default_alert_enabled":true, "default_enforce_enabled":false,
			"channel_policies":{"101":{"alert_enabled":%t,"enforce_enabled":%t}}
		}`, tc.enabled, scope, tc.alert, tc.enforce)
		if tc.reject {
			body, _ := request(http.MethodPut, settingsPath, `{"enabled":false,"min_delta_tokens":9}`, http.StatusBadRequest)
			assert.Equal(t, "false", gjson.Get(body, "success").Raw)
			assert.Contains(t, gjson.Get(body, "message").String(), "min_delta_tokens")
		} else {
			body, _ := request(http.MethodPut, settingsPath, wantSettings, http.StatusOK)
			require.Equal(t, "true", gjson.Get(body, "success").Raw, body)
			assert.JSONEq(t, wantSettings, gjson.Get(body, "data").Raw)
		}
		body, _ := request(http.MethodGet, settingsPath, "", http.StatusOK)
		require.Equal(t, "true", gjson.Get(body, "success").Raw, body)
		assert.JSONEq(t, wantSettings, gjson.Get(body, "data").Raw)
		var option model.Option
		require.NoError(t, f.db.Take(&option, "key = ?", operation_setting.LiveModelProbeSettingOption).Error)
		assert.JSONEq(t, wantSettings, option.Value)

		callsBefore := upstream.Load()
		response, id := request(http.MethodPost, liveHTTPChatPath, chatBody, tc.status)
		require.NotEmpty(t, id)
		assert.EqualValues(t, 1, upstream.Load()-callsBefore)
		checkedAfter, rowsAfter := history()
		wantDelta, wantNotifications := 0, 0
		if tc.action != "" {
			wantDelta = 1
			if tc.alert {
				wantNotifications = 1
			}
		}
		assert.EqualValues(t, wantDelta, checkedAfter-checkedBefore)
		assert.Equal(t, wantDelta, len(rowsAfter)-len(rowsBefore))
		matched, action := 0, ""
		for _, row := range rowsAfter {
			if row.Get("request_id").String() != id {
				continue
			}
			matched++
			action = row.Get("action_taken").String()
			assert.Equal(t, "live", row.Get("source").String())
			assert.EqualValues(t, 101, row.Get("channel_id").Int())
			assert.Equal(t, "suspicious", row.Get("conclusion").String())
			assert.Positive(t, row.Get("expected_tokens").Int())
			assert.EqualValues(t, upstreamUsage, row.Get("actual_tokens").Int())
			assert.Equal(t, fmt.Sprint(wantNotifications == 1), row.Get("notified").Raw)
		}
		assert.Equal(t, wantDelta, matched)
		assert.Equal(t, tc.action, action)
		notifications := len(f.notifications)
		require.Equal(t, wantNotifications, notifications)
		if notifications == 1 {
			assert.Contains(t, <-f.notifications, "渠道 #101")
		}

		var logs []model.Log
		require.NoError(t, f.db.Where("request_id = ? AND type = ?", id, model.LogTypeConsume).Find(&logs).Error)
		quota := 0
		if tc.status == http.StatusOK {
			assert.Contains(t, response, replyMarker)
			assert.EqualValues(t, upstreamUsage, gjson.Get(response, "usage.prompt_tokens").Int())
			require.Len(t, logs, 1)
			assert.Equal(t, 101, logs[0].ChannelId)
			assert.Equal(t, upstreamUsage, logs[0].PromptTokens)
			quota = logs[0].Quota
			assert.Equal(t, upstreamUsage, quota)
			charged += upstreamUsage
		} else {
			assert.NotContains(t, response, replyMarker)
			assert.Empty(t, logs)
		}
		f.assertBalance(charged)
		t.Logf("%s: HTTP %d, checked +%d, history +%d (%q), notifications=%d, consume=%d, quota=%d",
			tc.name, tc.status, checkedAfter-checkedBefore, len(rowsAfter)-len(rowsBefore), action, notifications, len(logs), quota)
		checkedBefore, rowsBefore = checkedAfter, rowsAfter
	}

	// Check all stored columns as well, so hiding a body field in JSON is not enough.
	var stored []map[string]any
	require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Find(&stored).Error)
	raw, err := common.Marshal(stored)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), promptMarker)
	assert.NotContains(t, string(raw), replyMarker)
}
