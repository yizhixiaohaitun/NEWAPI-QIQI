package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenRoutingHTTPPaidFallback(t *testing.T) {
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldCache, oldRedis, oldBatch, oldErrorLog := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled
	oldRetry, oldCount := common.RetryTimes, constant.CountToken
	oldGroups := setting.UserUsableGroups2JSONString()
	oldRatios, oldPrices := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = oldCache, oldRedis, oldBatch, oldErrorLog
		common.RetryTimes, constant.CountToken = oldRetry, oldCount
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
	})

	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() { common.SetDatabaseTypes(oldMain, oldLog) })
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	db := openRequestCompatibilitySQLite(t, ":memory:")
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.User{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
	model.DB, model.LOG_DB = db, db
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = false, false, false, false
	common.RetryTimes, constant.CountToken = 1, false
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"route-base":"Base","route-low":"Low","route-high":"High"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"route-base":1,"route-low":1,"route-high":12,"route-private":0}`))
	const modelName = "token-route-http-model"
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"token-route-http-model":1}`))
	unit := common.QuotaFromFloat(common.QuotaPerUnit)
	const managementToken = "local-management-fixture"
	const userID = 3421
	const initialMultiplier = 13
	require.NoError(t, db.Create(&model.User{Id: userID, Username: "route-http", Group: "route-base", Role: common.RoleCommonUser,
		Status: common.UserStatusEnabled, AccessToken: common.GetPointer(managementToken), Quota: initialMultiplier * unit,
		Setting: `{"billing_preference":"wallet_only"}`}).Error)

	type dispatch struct {
		provider string
		quota    int
		err      error
	}
	dispatches := make(chan dispatch, 4)
	upstream := func(provider string, fail bool) *httptest.Server {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			quota, err := model.GetUserQuota(userID, true)
			dispatches <- dispatch{provider, quota, err}
			w.Header().Set("Content-Type", "application/json")
			if fail {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":{"message":"retry fixture","type":"upstream_error"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"chatcmpl-fixture","object":"chat.completion","model":"token-route-http-model","choices":[{"index":0,"message":{"role":"assistant","content":"fallback success"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
		}))
		t.Cleanup(s.Close)
		return s
	}
	low, high := upstream("low", true), upstream("high", false)
	for _, ch := range []model.Channel{
		{Id: 3421, Key: "local-low", BaseURL: &low.URL, Group: "route-low", Models: modelName, Tag: common.GetPointer("provider:low")},
		{Id: 3422, Key: "local-high", BaseURL: &high.URL, Group: "route-high", Models: modelName, Tag: common.GetPointer("provider:high")},
		{Id: 3423, Key: "invisible", Group: "route-private", Models: modelName, Tag: common.GetPointer("provider:private")},
	} {
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&model.Ability{Group: ch.Group, Model: modelName, ChannelId: ch.Id, Enabled: true}).Error)
	}
	service.InitHttpClient()
	engine := gin.New()
	engine.Use(middleware.RequestId(), sessions.Sessions("routing-test", cookie.NewStore([]byte("routing-test-secret"))))
	engine.POST("/api/token/", middleware.UserAuth(), AddToken)
	engine.GET("/api/token/routing/providers", middleware.UserAuth(), GetTokenRoutingProviders)
	engine.POST("/v1/chat/completions", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAI) })

	manage := func(method, path, body string, authenticated bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if authenticated {
			r.Header.Set("Authorization", "Bearer "+managementToken)
			r.Header.Set("New-Api-User", "3421")
		}
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	assert.Equal(t, http.StatusUnauthorized, manage(http.MethodGet, "/api/token/routing/providers", "", false).Code)
	var providers struct {
		Success bool     `json:"success"`
		Data    []string `json:"data"`
	}
	response := manage(http.MethodGet, "/api/token/routing/providers", "", true)
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &providers))
	require.True(t, providers.Success, response.Body.String())
	assert.Equal(t, []string{"high", "low"}, providers.Data)

	createKey := func(groups []string) *httptest.ResponseRecorder {
		route, err := common.Marshal(model.TokenRouting{Mode: "auto", Groups: groups, Strategy: "price"})
		require.NoError(t, err)
		body, err := common.Marshal(map[string]any{"name": "fixture", "remain_quota": initialMultiplier * unit, "routing": string(route)})
		require.NoError(t, err)
		return manage(http.MethodPost, "/api/token/", string(body), true)
	}
	assert.Contains(t, createKey([]string{"route-private"}).Body.String(), `"success":false`)
	response = createKey(nil)
	require.Contains(t, response.Body.String(), `"success":true`)
	var key model.Token
	require.NoError(t, db.Where("user_id = ?", userID).Take(&key).Error)
	call := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"token-route-http-model","messages":[{"role":"user","content":"hi"}]}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer sk-"+key.Key)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	response = call()
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), "fallback success")
	require.Len(t, dispatches, 2)
	assert.Equal(t, dispatch{"low", (initialMultiplier - 1) * unit, nil}, <-dispatches)
	assert.Equal(t, dispatch{"high", unit, nil}, <-dispatches)
	quota, err := model.GetUserQuota(userID, true)
	require.NoError(t, err)
	assert.Equal(t, unit, quota)
	updated, err := model.GetTokenByIds(key.Id, userID)
	require.NoError(t, err)
	assert.Equal(t, unit, updated.RemainQuota)

	var consumption model.Log
	require.NoError(t, db.Where("user_id = ? AND type = ?", userID, model.LogTypeConsume).Take(&consumption).Error)
	assert.Equal(t, 3422, consumption.ChannelId)
	assert.Equal(t, "route-high", consumption.Group)
	assert.Equal(t, 12*unit, consumption.Quota)

	for _, tc := range []struct {
		name      string
		wallet    int
		keyQuota  int
		unlimited bool
		batch     bool
	}{
		{"wallet_only_short_with_unlimited_key", unit, initialMultiplier * unit, true, false},
		{"wallet_only_short_with_funded_key", unit, initialMultiplier * unit, false, false},
		{"key_only_short", initialMultiplier * unit, unit, false, false},
		{"wallet_only_short_with_batching", unit, initialMultiplier * unit, false, true},
		{"key_only_short_with_batching", initialMultiplier * unit, unit, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			common.BatchUpdateEnabled = tc.batch
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", userID).Update("quota", tc.wallet).Error)
			require.NoError(t, db.Model(&model.Token{}).Where("id = ?", key.Id).Updates(map[string]any{
				"remain_quota": tc.keyQuota, "unlimited_quota": tc.unlimited,
			}).Error)
			response := call()
			assert.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
			count := len(dispatches)
			assert.Equal(t, 1, count, "unfunded fallback must not be sent upstream")
			for i := 0; i < count; i++ {
				attempt := <-dispatches
				if i == 0 {
					assert.Equal(t, dispatch{"low", tc.wallet - unit, nil}, attempt)
				}
			}
			assert.Eventually(t, func() bool {
				quota, err := model.GetUserQuota(userID, true)
				updated, tokenErr := model.GetTokenByIds(key.Id, userID)
				return err == nil && tokenErr == nil && quota == tc.wallet && updated.RemainQuota == tc.keyQuota
			}, time.Second, 10*time.Millisecond, "failed request refunds both original reservations")
		})
	}
	common.BatchUpdateEnabled = false

	resetBalances := func(t *testing.T, wallet, keyQuota int) {
		t.Helper()
		require.NoError(t, db.Model(&model.User{}).Where("id = ?", userID).Update("quota", wallet).Error)
		require.NoError(t, db.Model(&model.Token{}).Where("id = ?", key.Id).Updates(map[string]any{
			"remain_quota": keyQuota, "unlimited_quota": false, "used_quota": 0,
		}).Error)
	}
	assertBalance := func(t *testing.T, wallet, keyQuota int) {
		t.Helper()
		quota, err := model.GetUserQuota(userID, true)
		require.NoError(t, err)
		assert.Equal(t, wallet, quota)
		updated, err := model.GetTokenByIds(key.Id, userID)
		require.NoError(t, err)
		assert.Equal(t, keyQuota, updated.RemainQuota)
	}

	t.Run("free_to_paid_and_paid_to_free", func(t *testing.T) {
		quotaSetting := operation_setting.GetQuotaSetting()
		oldFree := quotaSetting.EnableFreeModelPreConsume
		quotaSetting.EnableFreeModelPreConsume = false
		t.Cleanup(func() { quotaSetting.EnableFreeModelPreConsume = oldFree })
		ratios := ratio_setting.GroupRatio2JSONString()
		t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratios)) })
		for _, tc := range []struct {
			name, ratios                 string
			beforeLow, beforeHigh, final int
		}{
			{"free_to_paid", `{"route-base":1,"route-low":0,"route-high":12}`, 13, 1, 1},
			{"paid_to_free", `{"route-base":1,"route-low":1,"route-high":0}`, 12, 12, 13},
		} {
			t.Run(tc.name, func(t *testing.T) {
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(tc.ratios))
				route, err := common.Marshal(model.TokenRouting{Mode: "auto", Groups: []string{"route-low", "route-high"}, Strategy: "default"})
				require.NoError(t, err)
				require.NoError(t, db.Model(&model.Token{}).Where("id = ?", key.Id).Update("routing", string(route)).Error)
				resetBalances(t, 13*unit, 13*unit)
				response := call()
				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				require.Len(t, dispatches, 2)
				assert.Equal(t, dispatch{"low", tc.beforeLow * unit, nil}, <-dispatches)
				assert.Equal(t, dispatch{"high", tc.beforeHigh * unit, nil}, <-dispatches)
				assertBalance(t, tc.final*unit, tc.final*unit)
			})
		}
	})

	t.Run("subscription_funds_fallback_without_using_wallet", func(t *testing.T) {
		require.NoError(t, db.AutoMigrate(&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
		plan := model.SubscriptionPlan{Title: "Routing test subscription"}
		require.NoError(t, db.Create(&plan).Error)
		sub := model.UserSubscription{UserId: userID, PlanId: plan.Id, Status: "active", EndTime: time.Now().Add(time.Hour).Unix(), AmountTotal: int64(unit)}
		require.NoError(t, db.Create(&sub).Error)
		require.NoError(t, db.Model(&model.User{}).Where("id = ?", userID).Update("setting", `{"billing_preference":"subscription_only"}`).Error)
		t.Cleanup(func() {
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", userID).Update("setting", `{"billing_preference":"wallet_only"}`).Error)
		})
		resetBalances(t, 13*unit, 13*unit)
		response := call()
		require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
		require.Len(t, dispatches, 1, "unfunded subscription fallback must not reach the upstream")
		assert.Equal(t, dispatch{"low", 13 * unit, nil}, <-dispatches)
		assert.Eventually(t, func() bool {
			var current model.UserSubscription
			if db.First(&current, sub.Id).Error != nil || current.AmountUsed != 0 {
				return false
			}
			updated, err := model.GetTokenByIds(key.Id, userID)
			return err == nil && updated.RemainQuota == 13*unit
		}, time.Second, 10*time.Millisecond, "failed fallback refunds the subscription and API Key reservations")
		assertBalance(t, 13*unit, 13*unit)
	})

	t.Run("expression_uses_winning_group", func(t *testing.T) {
		saved := map[string]string{}
		require.NoError(t, config.GlobalConfig.SaveToDB(func(k, v string) error { saved[k] = v; return nil }))
		t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
		require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
			"billing_setting.billing_mode": `{"token-route-http-model":"tiered_expr"}`,
			"billing_setting.billing_expr": `{"token-route-http-model":"tier(\"fixture\", 1000000)"}`,
		}))
		resetBalances(t, 13*unit, 13*unit)
		response := call()
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Len(t, dispatches, 2)
		assert.Equal(t, dispatch{"low", 12 * unit, nil}, <-dispatches)
		assert.Equal(t, dispatch{"high", unit, nil}, <-dispatches)
		assertBalance(t, unit, unit)
		var entry model.Log
		require.NoError(t, db.Where("user_id = ? AND type = ?", userID, model.LogTypeConsume).Last(&entry).Error)
		assert.Equal(t, "route-high", entry.Group)
		assert.Equal(t, 12*unit, entry.Quota)
	})
}
