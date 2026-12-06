package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// APIKR-F03: an ordinary (routing disabled) finite Key must reconcile against
// the same funding source at dispatch, at successful settlement and after refund.
func TestOrdinaryKeyBillingCutoverHTTP(t *testing.T) {
	const batchEnv = "APIKR_F03_TEST_BATCH"
	batch := os.Getenv(batchEnv)
	if batch == "" {
		executable, err := os.Executable()
		require.NoError(t, err)
		for _, mode := range []string{"off", "on"} {
			t.Run("batch_"+mode, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
				defer cancel()
				// Batch-on intentionally leaves statistics queued. Give each run
				// its own queue so nothing can leak into another controller test.
				cmd := exec.CommandContext(ctx, executable, "-test.run=^TestOrdinaryKeyBillingCutoverHTTP$", "-test.v", "-test.timeout=30s")
				cmd.Env = []string{batchEnv + "=" + mode}
				output, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", output)
				t.Logf("%s", output)
			})
		}
		return
	}
	require.Contains(t, []string{"off", "on"}, batch)
	batchEnabled := batch == "on"
	gin.SetMode(gin.TestMode)
	const (
		group     = "f03-fixed"
		modelName = "fixture/f03-chat"
		chatPath  = "/v1/chat/completions"
		preCharge = 600 // 100 estimated tokens * model ratio 2 * group ratio 3
	)
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldCache, oldRedis, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	oldConsumeLog, oldErrorLog, oldExport := common.LogConsumeEnabled, constant.ErrorLogEnabled, common.DataExportEnabled
	oldRetry, oldPre, oldCount := common.RetryTimes, common.PreConsumedQuota, constant.CountToken
	oldSensitive := setting.CheckSensitiveOnPromptEnabled
	groupSettings := ratio_setting.GetGroupRatioSetting()
	oldDiscount := groupSettings.FestivalDiscountEnabled
	relaySettings := model_setting.GetGlobalSettings()
	oldRelaySettings := *relaySettings
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldCache, oldRedis, oldBatch
		common.LogConsumeEnabled, constant.ErrorLogEnabled, common.DataExportEnabled = oldConsumeLog, oldErrorLog, oldExport
		common.RetryTimes, common.PreConsumedQuota, constant.CountToken = oldRetry, oldPre, oldCount
		setting.CheckSensitiveOnPromptEnabled = oldSensitive
		groupSettings.FestivalDiscountEnabled = oldDiscount
		*relaySettings = oldRelaySettings
	})
	// No batch updater is started. With batching on, committed balances
	// must still change immediately while usage statistics stay queued.
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, batchEnabled
	common.LogConsumeEnabled, constant.ErrorLogEnabled, common.DataExportEnabled = true, false, false
	common.RetryTimes, common.PreConsumedQuota, constant.CountToken = 0, 100, false
	setting.CheckSensitiveOnPromptEnabled = false
	groupSettings.FestivalDiscountEnabled = false
	relaySettings.AutoChatToResponsesEnabled = false
	relaySettings.ChatCompletionsToResponsesPolicy.Enabled = false
	for _, entry := range []struct {
		save  func() string
		load  func(string) error
		value string
	}{
		{setting.UserUsableGroups2JSONString, setting.UpdateUserUsableGroupsByJSONString, `{"f03-fixed":"fixed"}`},
		{ratio_setting.GroupRatio2JSONString, ratio_setting.UpdateGroupRatioByJSONString, `{"f03-fixed":3}`},
		{ratio_setting.GroupGroupRatio2JSONString, ratio_setting.UpdateGroupGroupRatioByJSONString, `{}`},
		{ratio_setting.ModelPrice2JSONString, ratio_setting.UpdateModelPriceByJSONString, `{}`},
		{ratio_setting.ModelRatio2JSONString, ratio_setting.UpdateModelRatioByJSONString, `{"fixture/f03-chat":2}`},
		{ratio_setting.CompletionRatio2JSONString, ratio_setting.UpdateCompletionRatioByJSONString, `{"fixture/f03-chat":4}`},
	} {
		saved := entry.save()
		t.Cleanup(func() { assert.NoError(t, entry.load(saved)) })
		require.NoError(t, entry.load(entry.value))
	}

	db := openRequestCompatibilitySQLite(t, ":memory:")
	model.DB, model.LOG_DB = db, db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Log{},
		&model.ChannelPurityGroup{}, &model.ChannelPurityMember{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{}))
	plan := model.SubscriptionPlan{Title: "F03 loopback subscription"}
	require.NoError(t, db.Create(&plan).Error)
	service.InitHttpClient()
	t.Cleanup(service.GetHttpClient().CloseIdleConnections)

	for fundingIndex, pref := range []string{"wallet_only", "subscription_only"} {
		for caseIndex, tc := range []struct {
			name               string
			prompt, completion int
			wantCharge         int
			wantStatus         int
		}{
			{"settle_credit", 10, 5, 180, http.StatusOK}, // (10 + 5*4) * 2 * 3
			{"settle_debit", 80, 10, 720, http.StatusOK}, // (80 + 10*4) * 2 * 3
			{"upstream_failure", 0, 0, 0, http.StatusBadGateway},
		} {
			t.Run(pref+"/"+tc.name, func(t *testing.T) {
				fixtureID := fmt.Sprintf("f03%d%d", fundingIndex, caseIndex)
				user := model.User{Username: fixtureID, AffCode: fixtureID, Group: group, Role: common.RoleCommonUser,
					Status: common.UserStatusEnabled, Quota: 30000, UsedQuota: 800, RequestCount: 2,
					Setting: fmt.Sprintf(`{"billing_preference":%q,"quota_warning_threshold":1}`, pref)}
				require.NoError(t, db.Create(&user).Error)
				key := model.Token{UserId: user.Id, Key: "fixtureordinarykey" + fixtureID, Name: "F03 ordinary Key",
					Status: common.TokenStatusEnabled, Group: group, ExpiredTime: -1, RemainQuota: 20000, UsedQuota: 80, Routing: ""}
				require.NoError(t, db.Create(&key).Error)
				// Both accounts have an active subscription and usable wallet funds:
				// checking both balances detects an unintended funding-source switch.
				sub := model.UserSubscription{UserId: user.Id, PlanId: plan.Id, Status: "active",
					EndTime: time.Now().Add(time.Hour).Unix(), AmountTotal: 40000, AmountUsed: 40}
				require.NoError(t, db.Create(&sub).Error)

				type ledger struct {
					keyRemain, keyUsed, wallet, used, requests int
					subUsed, subTotal                          int64
					reservationCount                           int
					reservationAmount                          int64
					reservationStatus                          string
					reservationSub                             int
				}
				type snapshot struct {
					ledger
					reservationRequest string
					err                error
				}
				readLedger := func() snapshot {
					var u model.User
					var k model.Token
					var s model.UserSubscription
					var records []model.SubscriptionPreConsumeRecord
					for _, query := range []func() error{
						func() error { return db.Take(&u, user.Id).Error },
						func() error { return db.Take(&k, key.Id).Error },
						func() error { return db.Take(&s, sub.Id).Error },
						func() error { return db.Where("user_id = ?", user.Id).Find(&records).Error },
					} {
						if err := query(); err != nil {
							return snapshot{err: err}
						}
					}
					out := snapshot{ledger: ledger{keyRemain: k.RemainQuota, keyUsed: k.UsedQuota, wallet: u.Quota,
						used: u.UsedQuota, requests: u.RequestCount, subUsed: s.AmountUsed, subTotal: s.AmountTotal,
						reservationCount: len(records)}}
					if len(records) == 1 {
						out.reservationAmount, out.reservationStatus = records[0].PreConsumed, records[0].Status
						out.reservationSub, out.reservationRequest = records[0].UserSubscriptionId, records[0].RequestId
					}
					return out
				}
				want := func(charge int, usagePosted bool, status string) ledger {
					out := ledger{keyRemain: key.RemainQuota - charge, keyUsed: key.UsedQuota + charge,
						wallet: user.Quota, used: user.UsedQuota, requests: user.RequestCount, subUsed: sub.AmountUsed, subTotal: sub.AmountTotal}
					if pref == "subscription_only" {
						out.subUsed += int64(charge)
						if status != "" {
							out.reservationCount, out.reservationAmount, out.reservationStatus, out.reservationSub = 1, preCharge, status, sub.Id
						}
					} else {
						out.wallet -= charge
					}
					if usagePosted && !batchEnabled {
						out.used += charge
						out.requests++
					}
					return out
				}
				before := readLedger()
				require.NoError(t, before.err)
				require.Equal(t, want(0, false, ""), before.ledger)

				arrivals := make(chan snapshot, 2)
				upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					// Read committed SQL as soon as the upstream receives the
					// request, before it reads the body or sends any response.
					atDispatch := readLedger()
					var req struct {
						Model string `json:"model"`
					}
					if err := common.DecodeJson(r.Body, &req); err != nil || r.Method != http.MethodPost || r.URL.Path != chatPath || req.Model != modelName {
						http.Error(w, fmt.Sprintf("unexpected fixture request: method=%s path=%s model=%q decode_err=%v", r.Method, r.URL.Path, req.Model, err), http.StatusBadRequest)
						return
					}
					select {
					case arrivals <- atDispatch:
					default:
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if tc.wantStatus != http.StatusOK {
						w.WriteHeader(http.StatusBadGateway)
						_, _ = io.WriteString(w, `{"error":{"message":"F03 fixture failed upstream","type":"upstream_error"}}`)
						return
					}
					_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-f03","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":"F03 fixture success"},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d}}`,
						modelName, tc.prompt, tc.completion, tc.prompt+tc.completion)
				}))
				t.Cleanup(upstream.Close)
				channel := model.Channel{Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Group: group,
					Models: modelName, Key: "f03-local-upstream-fixture", BaseURL: &upstream.URL, AutoBan: common.GetPointer(0)}
				require.NoError(t, db.Create(&channel).Error)
				require.NoError(t, db.Create(&model.Ability{Group: group, Model: modelName, ChannelId: channel.Id, Enabled: true}).Error)
				t.Cleanup(func() { assert.NoError(t, db.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error) })

				engine := gin.New()
				engine.POST(chatPath, middleware.RequestId(), middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
					if service.GetTokenRouting(c) != nil {
						c.AbortWithStatus(http.StatusInternalServerError)
						return
					}
					Relay(c, types.RelayFormatOpenAI)
				})
				finished := make(chan struct{})
				gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer close(finished)
					engine.ServeHTTP(w, r)
				}))
				t.Cleanup(gateway.Close)
				client := gateway.Client()
				client.Timeout = 5 * time.Second
				req, err := http.NewRequest(http.MethodPost, gateway.URL+chatPath, strings.NewReader(`{"model":"fixture/f03-chat","messages":[{"role":"user","content":"loopback fixture"}]}`))
				require.NoError(t, err)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer sk-"+key.Key)
				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				// The relay may deliver the complete response body before settling.
				// Observe success after the handler, not merely after the last byte.
				select {
				case <-finished:
				case <-time.After(5 * time.Second):
					t.Fatal("relay handler did not finish")
				}
				require.Equal(t, tc.wantStatus, resp.StatusCode, string(body))
				requestID := resp.Header.Get(common.RequestIdKey)
				require.NotEmpty(t, requestID)
				require.Len(t, arrivals, 1, "exactly one dispatch to the local upstream")
				atUpstream := <-arrivals
				require.NoError(t, atUpstream.err)
				assert.Equal(t, want(preCharge, false, "consumed"), atUpstream.ledger, "committed pre-charge before the upstream responds")
				if pref == "subscription_only" {
					assert.Equal(t, requestID, atUpstream.reservationRequest)
				}

				success := tc.wantStatus == http.StatusOK
				if success {
					assert.Contains(t, string(body), "F03 fixture success")
					after := readLedger()
					require.NoError(t, after.err)
					assert.Equal(t, want(tc.wantCharge, true, "consumed"), after.ledger, "settle to actual usage, not the estimate")
				} else {
					assert.Contains(t, string(body), "F03 fixture failed upstream")
					// Failure refunds are asynchronous. Wait for the whole ledger,
					// including both Key counters and the subscription refund marker.
					require.EventuallyWithT(t, func(c *assert.CollectT) {
						after := readLedger()
						if assert.NoError(c, after.err) {
							assert.Equal(c, want(0, false, "refunded"), after.ledger)
						}
					}, 3*time.Second, 10*time.Millisecond)
				}
				if pref == "subscription_only" {
					assert.Equal(t, requestID, readLedger().reservationRequest)
				}

				var logs []model.Log
				require.NoError(t, db.Where("user_id = ? AND type = ?", user.Id, model.LogTypeConsume).Find(&logs).Error)
				if !success {
					assert.Empty(t, logs, "failed upstream request must not produce a consume charge")
					return
				}
				require.Len(t, logs, 1)
				assert.Equal(t, requestID, logs[0].RequestId)
				assert.Equal(t, key.Id, logs[0].TokenId)
				assert.Equal(t, channel.Id, logs[0].ChannelId)
				assert.Equal(t, group, logs[0].Group)
				assert.Equal(t, modelName, logs[0].ModelName)
				assert.Equal(t, tc.prompt, logs[0].PromptTokens)
				assert.Equal(t, tc.completion, logs[0].CompletionTokens)
				assert.Equal(t, tc.wantCharge, logs[0].Quota)
				var billingLog struct {
					Source                string `json:"billing_source"`
					SubscriptionID        int    `json:"subscription_id"`
					SubscriptionPreCharge int    `json:"subscription_pre_consumed"`
					SubscriptionDelta     int    `json:"subscription_post_delta"`
				}
				require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &billingLog))
				assert.Equal(t, strings.TrimSuffix(pref, "_only"), billingLog.Source)
				if pref == "subscription_only" {
					assert.Equal(t, sub.Id, billingLog.SubscriptionID)
					assert.Equal(t, preCharge, billingLog.SubscriptionPreCharge)
					assert.Equal(t, tc.wantCharge-preCharge, billingLog.SubscriptionDelta)
				}
			})
		}
	}
}
