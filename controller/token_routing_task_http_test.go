package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenRoutingHTTPTaskPaidFallback(t *testing.T) {
	db, modelName := setupTokenRoutingAttemptHTTP(t, "video", model.TokenRoutePrice)
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
	plan := model.SubscriptionPlan{Title: "Video routing fixture"}
	require.NoError(t, db.Create(&plan).Error)
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"routing-attempt":"Fixture","video-low":"Low","video-high":"High"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"routing-attempt":1,"video-low":1,"video-high":3}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(fmt.Sprintf(`{%q:1}`, modelName)))
	route, err := common.Marshal(model.TokenRouting{Mode: model.TokenRouteModeAuto, Groups: []string{"video-high", "video-low"}, Strategy: model.TokenRoutePrice})
	require.NoError(t, err)
	var key model.Token
	require.NoError(t, db.Where("user_id = ?", 1).Take(&key).Error)
	require.NoError(t, db.Model(&key).Update("routing", string(route)).Error)

	const path = "/v1/videos"
	unit := common.QuotaFromFloat(common.QuotaPerUnit)
	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.BodyStorageCleanup())
	engine.POST(path, middleware.TokenAuth(), middleware.Distribute(), RelayTask)

	for _, tc := range []struct {
		name                      string
		wallet, key, subscription int
		fallbackCode, wantCode    int
		wantHigh                  bool
	}{
		{"higher_price_success", 8, 8, 0, http.StatusOK, http.StatusOK, true},
		{"wallet_short", 2, 8, 0, http.StatusOK, http.StatusForbidden, false},
		{"key_short", 8, 2, 0, http.StatusOK, http.StatusForbidden, false},
		{"both_upstreams_fail", 8, 8, 0, http.StatusBadGateway, http.StatusBadGateway, true},
		{"subscription_success", 8, 8, 8, http.StatusOK, http.StatusOK, true},
		{"subscription_short", 8, 8, 2, http.StatusOK, http.StatusForbidden, false},
		{"subscription_refunds_both_attempts", 8, 8, 8, http.StatusBadGateway, http.StatusBadGateway, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Where("user_id = ?", 1).Delete(&model.Task{}).Error)
			require.NoError(t, db.Where("user_id = ?", 1).Delete(&model.Log{}).Error)
			require.NoError(t, db.Where("model = ?", modelName).Delete(&model.Ability{}).Error)
			require.NoError(t, db.Where("id IN ?", []int{901, 902}).Delete(&model.Channel{}).Error)
			var sub model.UserSubscription
			preference, fundingSource := `{"billing_preference":"wallet_only"}`, "wallet"
			if tc.subscription > 0 {
				preference, fundingSource = `{"billing_preference":"subscription_only"}`, "subscription"
				require.NoError(t, db.Model(&model.UserSubscription{}).Where("user_id = ?", 1).Update("status", "cancelled").Error)
				sub = model.UserSubscription{UserId: 1, PlanId: plan.Id, Status: "active", EndTime: time.Now().Add(time.Hour).Unix(), AmountTotal: int64(tc.subscription * unit)}
				require.NoError(t, db.Create(&sub).Error)
			}
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Updates(map[string]any{"quota": tc.wallet * unit, "setting": preference}).Error)
			require.NoError(t, db.Model(&key).Updates(map[string]any{"remain_quota": tc.key * unit, "used_quota": 0}).Error)

			type requestSeen struct {
				group, method, path, model string
				wallet, key                int
				subscriptionUsed           int64
			}
			dispatches := make(chan requestSeen, 4)
			for _, upstream := range []struct {
				id, status int
				group      string
			}{{901, http.StatusBadGateway, "video-low"}, {902, tc.fallbackCode, "video-high"}} {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var payload struct{ Model string }
					var token model.Token
					wallet, err := model.GetUserQuota(1, true)
					assert.NoError(t, err)
					assert.NoError(t, db.First(&token, key.Id).Error)
					assert.NoError(t, common.DecodeJson(r.Body, &payload))
					var current model.UserSubscription
					if sub.Id != 0 {
						assert.NoError(t, db.First(&current, sub.Id).Error)
					}
					dispatches <- requestSeen{upstream.group, r.Method, r.URL.Path, payload.Model, wallet, token.RemainQuota, current.AmountUsed}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(upstream.status)
					if upstream.status == http.StatusOK {
						_, _ = w.Write([]byte(`{"id":"provider-video-id","status":"queued","seconds":"2"}`))
					} else {
						_, _ = w.Write([]byte(`{"error":{"message":"temporary provider failure"}}`))
					}
				}))
				t.Cleanup(server.Close)
				ch := model.Channel{Id: upstream.id, Type: constant.ChannelTypeSora, Status: common.ChannelStatusEnabled,
					Key: "local-fixture", BaseURL: &server.URL, Group: upstream.group, Models: modelName}
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, db.Create(&model.Ability{Group: ch.Group, Model: ch.Models, ChannelId: ch.Id, Enabled: true}).Error)
			}

			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(fmt.Sprintf(`{"model":%q,"prompt":"test landscape","duration":2}`, modelName)))
			r.Header.Set("Authorization", "Bearer sk-"+key.Key)
			r.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, r)
			assert.Equal(t, tc.wantCode, w.Code, w.Body.String())
			wantCount := 1
			if tc.wantHigh {
				wantCount = 2
			}
			if assert.Len(t, dispatches, wantCount) {
				for i, group := range []string{"video-low", "video-high"}[:wantCount] {
					debit := []int{2 * unit, 6 * unit}[i]
					want := requestSeen{group: group, method: http.MethodPost, path: path, model: modelName,
						wallet: tc.wallet*unit - debit, key: tc.key*unit - debit}
					if sub.Id != 0 {
						want.wallet = tc.wallet * unit
						want.subscriptionUsed = int64(debit)
					}
					assert.Equal(t, want, <-dispatches)
				}
			}
			var tasks []model.Task
			var logs []model.Log
			require.NoError(t, db.Where("user_id = ?", 1).Find(&tasks).Error)
			require.NoError(t, db.Where("user_id = ? AND type = ?", 1, model.LogTypeConsume).Find(&logs).Error)
			wantDebit := 0
			if tc.wantCode == http.StatusOK {
				wantDebit = 6 * unit
				if assert.Len(t, tasks, 1) {
					assert.Equal(t, "video-high", tasks[0].Group)
					assert.Equal(t, 902, tasks[0].ChannelId)
					assert.Equal(t, wantDebit, tasks[0].Quota)
					assert.Equal(t, fundingSource, tasks[0].PrivateData.BillingSource)
					assert.Equal(t, sub.Id, tasks[0].PrivateData.SubscriptionId)
					assert.Equal(t, "provider-video-id", tasks[0].GetUpstreamTaskID())
					assert.Contains(t, w.Body.String(), tasks[0].TaskID)
					assert.NotContains(t, w.Body.String(), "provider-video-id")
					if assert.NotNil(t, tasks[0].PrivateData.BillingContext) {
						assert.Equal(t, float64(3), tasks[0].PrivateData.BillingContext.GroupRatio)
					}
				}
				if assert.Len(t, logs, 1) {
					assert.Equal(t, "video-high", logs[0].Group)
					assert.Equal(t, 902, logs[0].ChannelId)
					assert.Equal(t, wantDebit, logs[0].Quota)
				}
			} else {
				assert.Empty(t, tasks)
				assert.Empty(t, logs)
			}
			wantWallet := tc.wallet*unit - wantDebit
			if sub.Id != 0 {
				wantWallet = tc.wallet * unit
			}
			require.Eventually(t, func() bool {
				wallet, err := model.GetUserQuota(1, true)
				var token model.Token
				if err != nil || db.First(&token, key.Id).Error != nil ||
					wallet != wantWallet || token.RemainQuota != tc.key*unit-wantDebit || token.UsedQuota != wantDebit {
					return false
				}
				if sub.Id != 0 {
					var current model.UserSubscription
					return db.First(&current, sub.Id).Error == nil && current.AmountUsed == int64(wantDebit)
				}
				return true
			}, time.Second, 10*time.Millisecond, "funding and API key balances reflect one winning task or the full refund")
		})
	}
}

func TestTokenRoutingHTTPTaskRemixKeepsOriginChannel(t *testing.T) {
	db, modelName := setupTokenRoutingAttemptHTTP(t, "video-remix", model.TokenRoutePrice)
	require.NoError(t, db.AutoMigrate(&model.Task{}))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"routing-attempt":"Fixture","remix-origin":"Origin","remix-other":"Other"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"routing-attempt":1,"remix-origin":2,"remix-other":1}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(fmt.Sprintf(`{%q:0.1}`, modelName)))
	var key model.Token
	require.NoError(t, db.Where("user_id = 1").Take(&key).Error)

	const publicID, upstreamID = "task_fixture_parent", "provider-parent"
	const originChannel, otherChannel = 9401, 9402
	const path = "/v1/videos/" + publicID + "/remix"
	type dispatch struct{ group, path string }
	observed := make(chan dispatch, 4)
	for i, group := range []string{"remix-origin", "remix-other"} {
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			observed <- dispatch{group, r.URL.Path}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"id":"provider-child","status":"queued"}`)
		}))
		t.Cleanup(provider.Close)
		ch := model.Channel{Id: originChannel + i, Type: constant.ChannelTypeSora, Status: common.ChannelStatusEnabled,
			Key: "local-remix-fixture", BaseURL: &provider.URL, Group: group, Models: modelName}
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&model.Ability{Group: group, Model: modelName, ChannelId: ch.Id, Enabled: true}).Error)
	}
	require.NoError(t, db.Create(&model.Task{TaskID: publicID, UserId: 1, ChannelId: originChannel,
		Properties: model.Properties{OriginModelName: modelName}, PrivateData: model.TaskPrivateData{
			UpstreamTaskID: upstreamID, BillingContext: &model.TaskBillingContext{OtherRatios: map[string]float64{"seconds": 2}},
		},
	}).Error)

	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.BodyStorageCleanup())
	engine.POST("/v1/videos/:video_id/remix", middleware.TokenAuth(), middleware.Distribute(), RelayTask)
	submit := func(groups ...string) *httptest.ResponseRecorder {
		t.Helper()
		route, err := common.Marshal(model.TokenRouting{Mode: model.TokenRouteModeAuto, Groups: groups, Strategy: model.TokenRoutePrice})
		require.NoError(t, err)
		require.NoError(t, db.Model(&key).Update("routing", string(route)).Error)
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"prompt":"fixture continuation"}`))
		r.Header.Set("Authorization", "Bearer sk-"+key.Key)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}
	denied := submit("remix-other")
	require.Equal(t, http.StatusForbidden, denied.Code, denied.Body.String())
	assert.Contains(t, denied.Body.String(), "task_channel_not_allowed")
	assert.Empty(t, observed)
	wallet, err := model.GetUserQuota(1, true)
	require.NoError(t, err)
	assert.Equal(t, 1000000, wallet)
	allowed := submit("remix-other", "remix-origin")
	require.Equal(t, http.StatusOK, allowed.Code, allowed.Body.String())
	require.Len(t, observed, 1)
	assert.Equal(t, dispatch{"remix-origin", "/v1/videos/" + upstreamID + "/remix"}, <-observed)
	var task model.Task
	require.NoError(t, db.Where("task_id <> ?", publicID).Take(&task).Error)
	assert.Equal(t, originChannel, task.ChannelId)
	assert.NotEqual(t, otherChannel, task.ChannelId)
	assert.Equal(t, "remix-origin", task.Group)
	assert.Equal(t, common.QuotaFromFloat(0.4*common.QuotaPerUnit), task.Quota)
	wallet, err = model.GetUserQuota(1, true)
	require.NoError(t, err)
	assert.Equal(t, 1000000-task.Quota, wallet)
}
