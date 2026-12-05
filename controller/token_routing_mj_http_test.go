package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenRoutingHTTPMidjourney(t *testing.T) {
	const (
		originGroup  = "mj-origin"
		originID     = 9601
		otherID      = 9602
		parentID     = "fixture-mj-parent"
		childID      = "fixture-mj-child"
		originSecret = "fixture-origin-secret"
		changePath   = "/mj/submit/change"
		imaginePath  = "/mj/submit/imagine"
		swapPath     = "/mj/insight-face/swap"
		seedRoute    = "/mj/task/:id/image-seed"
		seedPath     = "/mj/task/" + parentID + "/image-seed"
	)
	for _, tc := range []struct {
		name                string
		wallet, key         int
		ordinary, denied    bool
		short, failed, swap bool
		seed                bool
		upstreamStatus      int
	}{
		{name: "origin_success", wallet: 8, key: 8},
		{name: "origin_outside_scope", wallet: 8, key: 8, denied: true},
		{name: "final_wallet_short", wallet: 2, key: 8, short: true},
		{name: "final_key_short", wallet: 8, key: 2, short: true},
		{name: "origin_business_rejection_refunds", wallet: 8, key: 8, failed: true},
		{name: "origin_http_failure_refunds", wallet: 8, key: 8, failed: true, upstreamStatus: http.StatusBadGateway},
		{name: "swap_success", wallet: 8, key: 8, swap: true},
		{name: "image_seed_origin_proxy_no_charge", wallet: 8, key: 8, seed: true},
		{name: "image_seed_origin_outside_scope", wallet: 8, key: 8, seed: true, denied: true},
		{name: "ordinary_key_is_direct", wallet: 8, key: 8, ordinary: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := setupTokenRoutingAttemptHTTP(t, "midjourney", model.TokenRoutePrice)
			require.NoError(t, db.AutoMigrate(&model.Midjourney{}))
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"routing-attempt":"Initial","mj-origin":"Origin"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"routing-attempt":1,"mj-origin":3}`))
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"mj_upscale":1,"mj_imagine":1,"swap_face":1}`))

			unit := common.QuotaFromFloat(common.QuotaPerUnit)
			var key model.Token
			require.NoError(t, db.Where("user_id = ?", 1).Take(&key).Error)
			routing := ""
			if !tc.ordinary {
				groups := []string{tokenRoutingAttemptGroup}
				if !tc.denied {
					groups = append(groups, originGroup)
				}
				data, err := common.Marshal(model.TokenRouting{Mode: model.TokenRouteModeAuto, Groups: groups, Strategy: model.TokenRoutePrice})
				require.NoError(t, err)
				routing = string(data)
			}
			require.NoError(t, db.Model(&key).Updates(map[string]any{"routing": routing, "remain_quota": tc.key * unit}).Error)
			require.NoError(t, db.Model(&model.User{}).Where("id = ?", 1).Update("quota", tc.wallet*unit).Error)

			path, payload, modelName, action, group, cost := changePath, `{"taskId":"`+parentID+`","action":"UPSCALE","index":1}`, "mj_upscale", "UPSCALE", originGroup, 3*unit
			hasParent := !tc.ordinary && !tc.swap
			method, result := http.MethodPost, childID
			if tc.seed {
				method, path, payload, cost, result = http.MethodGet, seedPath, "", 0, "fixture-mj-seed"
			}
			if tc.swap {
				path, payload, modelName, action = swapPath, `{"sourceBase64":"YQ==","targetBase64":"Yg=="}`, "swap_face", constant.MjActionSwapFace
			}
			if tc.ordinary {
				path, payload, modelName, action, group, cost = imaginePath, `{"prompt":"local fixture"}`, "mj_imagine", "IMAGINE", tokenRoutingAttemptGroup, unit
			}
			type dispatch struct {
				method, path, secret, proxy, authorization string
				wallet, key                                int
			}
			dispatches := make(chan dispatch, 8)
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var currentKey model.Token
				wallet, err := model.GetUserQuota(1, true)
				assert.NoError(t, err)
				assert.NoError(t, db.First(&currentKey, key.Id).Error)
				switch {
				case tc.seed:
					// Image seed is a GET bound to the URL task ID.
				case hasParent:
					var sent dto.MidjourneyRequest
					assert.NoError(t, common.DecodeJson(r.Body, &sent))
					assert.Equal(t, parentID, sent.TaskId)
					assert.Equal(t, action, sent.Action)
					assert.Equal(t, 1, sent.Index)
				case tc.swap:
					var sent dto.SwapFaceRequest
					assert.NoError(t, common.DecodeJson(r.Body, &sent))
					assert.Equal(t, dto.SwapFaceRequest{SourceBase64: "YQ==", TargetBase64: "Yg=="}, sent)
				default:
					var sent dto.MidjourneyRequest
					assert.NoError(t, common.DecodeJson(r.Body, &sent))
					assert.Equal(t, "local fixture", sent.Prompt)
				}
				dispatches <- dispatch{r.Method, r.URL.Path, r.Header.Get("mj-api-secret"), r.Header.Get("X-MJ-Fixture-Proxy"), r.Header.Get("Authorization"), wallet, currentKey.RemainQuota}
				w.Header().Set("Content-Type", "application/json")
				if tc.upstreamStatus != 0 {
					w.WriteHeader(tc.upstreamStatus)
				}
				if tc.failed {
					_, _ = io.WriteString(w, `{"code":4,"description":"fixture rejected"}`)
					return
				}
				_, _ = fmt.Fprintf(w, `{"code":1,"result":%q}`, result)
			}))
			t.Cleanup(origin.Close)
			target, err := url.Parse(origin.URL)
			require.NoError(t, err)
			var originProxyCalls, otherCalls atomic.Int64
			forward := httputil.NewSingleHostReverseProxy(target)
			forward.Transport = origin.Client().Transport
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originProxyCalls.Add(1)
				if r.URL.Scheme != target.Scheme || r.URL.Host != target.Host {
					t.Errorf("origin proxy got unexpected target %s", r.URL)
					http.Error(w, "unexpected target", http.StatusBadGateway)
					return
				}
				r.Header.Set("X-MJ-Fixture-Proxy", "origin")
				forward.ServeHTTP(w, r)
			}))
			t.Cleanup(proxy.Close)
			other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				otherCalls.Add(1)
				http.Error(w, "initial channel must never be called", http.StatusBadGateway)
			}))
			t.Cleanup(other.Close)

			addChannel := func(id int, group, secret, base, proxyURL string) {
				t.Helper()
				ch := model.Channel{Id: id, Type: constant.ChannelTypeMidjourneyPlus, Status: common.ChannelStatusEnabled,
					Key: secret, BaseURL: &base, Group: group, Models: modelName}
				ch.SetSetting(dto.ChannelSettings{Proxy: proxyURL})
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, db.Create(&model.Ability{Group: group, Model: modelName, ChannelId: id, Enabled: true}).Error)
			}
			addChannel(originID, group, originSecret, origin.URL, proxy.URL)
			if hasParent {
				addChannel(otherID, tokenRoutingAttemptGroup, "fixture-initial-secret", other.URL, other.URL)
				require.NoError(t, db.Create(&model.Midjourney{UserId: 1, MjId: parentID, Action: action, ChannelId: originID, Status: "SUCCESS", Prompt: "local parent"}).Error)
			}

			var initialChannel int
			engine := gin.New()
			engine.Use(middleware.RequestId(), middleware.BodyStorageCleanup())
			routePath := path
			if tc.seed {
				routePath = seedRoute
			}
			engine.Handle(method, routePath, middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
				initialChannel = common.GetContextKeyInt(c, constant.ContextKeyChannelId)
				RelayMidjourney(c)
			})
			req := httptest.NewRequest(method, path, strings.NewReader(payload))
			if method == http.MethodPost {
				req.Header.Set("Content-Type", "application/json")
			}
			req.Header.Set("Authorization", "Bearer sk-"+key.Key)
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)

			wantInitial := otherID
			if !hasParent {
				wantInitial = originID
			}
			if tc.seed {
				wantInitial = 0 // image seed has no initial channel selection
			}
			assert.Equal(t, wantInitial, initialChannel, w.Body.String())
			assert.Zero(t, otherCalls.Load(), "initial channel and its proxy must not be used")
			wantCalls, wantProxied, wantDebit := 1, int64(1), cost
			wantProxy, wantPreDebit := "origin", cost
			switch {
			case tc.denied:
				assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), "origin_channel_outside_token_routing_scope")
				wantCalls, wantProxied, wantDebit = 0, 0, 0
			case tc.short:
				assert.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), "quota_not_enough")
				wantCalls, wantProxied, wantDebit = 0, 0, 0
			case tc.failed:
				wantStatus := http.StatusOK
				if tc.upstreamStatus != 0 {
					wantStatus = tc.upstreamStatus
				}
				assert.Equal(t, wantStatus, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), `"code":4`)
				wantDebit = 0
			default:
				assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
				assert.Contains(t, w.Body.String(), result)
			}
			if tc.ordinary {
				wantProxy, wantProxied, wantPreDebit = "", 0, 0
			}
			assert.Equal(t, wantProxied, originProxyCalls.Load(), "actual requests to origin proxy")
			if assert.Len(t, dispatches, wantCalls, "actual requests to origin") && wantCalls > 0 {
				assert.Equal(t, dispatch{method, path, originSecret, wantProxy, "", tc.wallet*unit - wantPreDebit, tc.key*unit - wantPreDebit}, <-dispatches)
			}

			var tasks []model.Midjourney
			var logs []model.Log
			require.NoError(t, db.Where("user_id = ? AND mj_id <> ?", 1, parentID).Find(&tasks).Error)
			require.NoError(t, db.Where("user_id = ? AND type = ?", 1, model.LogTypeConsume).Find(&logs).Error)
			wantTasks := wantCalls
			if tc.seed {
				wantTasks = 0
			}
			if assert.Len(t, tasks, wantTasks) && wantTasks > 0 {
				assert.Equal(t, originID, tasks[0].ChannelId)
				assert.Equal(t, action, tasks[0].Action)
				assert.Equal(t, wantDebit, tasks[0].Quota)
				if tc.failed {
					assert.NotEmpty(t, tasks[0].FailReason)
				} else {
					assert.Equal(t, childID, tasks[0].MjId)
				}
			}
			if wantDebit == 0 {
				assert.Empty(t, logs)
			} else if assert.Len(t, logs, 1) {
				assert.Equal(t, group, logs[0].Group)
				assert.Equal(t, originID, logs[0].ChannelId)
				assert.Equal(t, modelName, logs[0].ModelName)
				assert.Equal(t, key.Id, logs[0].TokenId)
				assert.Equal(t, wantDebit, logs[0].Quota)
			}
			require.Eventually(t, func() bool {
				var user model.User
				var currentKey model.Token
				if db.First(&user, 1).Error != nil || db.First(&currentKey, key.Id).Error != nil {
					return false
				}
				return user.Quota == tc.wallet*unit-wantDebit && currentKey.RemainQuota == tc.key*unit-wantDebit && currentKey.UsedQuota == wantDebit
			}, time.Second, 10*time.Millisecond, "the wallet and key reflect one charge or the full refund")
		})
	}
}
