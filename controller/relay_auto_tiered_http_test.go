package controller

import (
	"encoding/base64"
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
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/billing_setting"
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
	autoTieredModel     = "auto-tiered-fixture"
	autoTieredKey       = "fixtureautotiered"
	autoTieredBalance   = 100_000
	autoTieredExpr      = `len <= 7 ? tier("short", p * 2 + c * 4) : tier("long", p * 6 + c * 8)`
	autoTieredChatPath  = "/v1/chat/completions"
	autoTieredRequestID = "auto-tiered-loopback"
)

type autoTieredGroup struct {
	name  string
	ratio int
}

var autoTieredLow = autoTieredGroup{"auto-tiered-low", 1}
var autoTieredHigh = autoTieredGroup{"auto-tiered-high", 3}

type autoTieredLedger struct {
	wallet, key, walletUsed, keyUsed, requests int
}

func readAutoTieredLedger(db *gorm.DB) (autoTieredLedger, error) {
	var user model.User
	var key model.Token
	if err := db.First(&user, 1).Error; err != nil {
		return autoTieredLedger{}, err
	}
	if err := db.First(&key, 2).Error; err != nil {
		return autoTieredLedger{}, err
	}
	return autoTieredLedger{user.Quota, key.RemainQuota, user.UsedQuota, key.UsedQuota, user.RequestCount}, nil
}

type autoTieredAttempt struct {
	channel int
	ledger  autoTieredLedger
	err     error
}

type autoTieredHTTPFixture struct {
	t        *testing.T
	db       *gorm.DB
	mu       sync.Mutex
	attempts []autoTieredAttempt
}

func newAutoTieredHTTPFixture(t *testing.T, first, second autoTieredGroup, retries int) *autoTieredHTTPFixture {
	t.Helper()
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldMemory, oldBatch := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled
	oldConsume, oldExport, oldRetries := common.LogConsumeEnabled, common.DataExportEnabled, common.RetryTimes
	oldQuotaUnit, oldCount, oldSensitive := common.QuotaPerUnit, constant.CountToken, setting.CheckSensitiveOnPromptEnabled
	oldAuto, oldUsable := setting.AutoGroups2JsonString(), setting.UserUsableGroups2JSONString()
	oldRatio, oldSpecial := ratio_setting.GroupRatio2JSONString(), ratio_setting.GroupGroupRatio2JSONString()
	global := model_setting.GetGlobalSettings()
	oldGlobal := *global
	adaptive := operation_setting.GetAdaptiveRoutingSetting()
	oldAdaptive := adaptive.Enabled
	oldMode := gin.Mode()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = oldRedis, oldMemory, oldBatch
		common.LogConsumeEnabled, common.DataExportEnabled, common.RetryTimes = oldConsume, oldExport, oldRetries
		common.QuotaPerUnit, constant.CountToken, setting.CheckSensitiveOnPromptEnabled = oldQuotaUnit, oldCount, oldSensitive
		*global = oldGlobal
		adaptive.Enabled = oldAdaptive
		gin.SetMode(oldMode)
		assert.NoError(t, setting.UpdateAutoGroupsByJsonString(oldAuto))
		assert.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldUsable))
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatio))
		assert.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(oldSpecial))
	})

	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = false, false, false
	common.LogConsumeEnabled, common.DataExportEnabled, common.RetryTimes = true, false, retries
	common.QuotaPerUnit, constant.CountToken, setting.CheckSensitiveOnPromptEnabled = 500_000, false, false
	global.AutoChatToResponsesEnabled, global.ChatCompletionsToResponsesPolicy.Enabled, global.PassThroughRequestEnabled = false, false, false
	adaptive.Enabled = false
	gin.SetMode(gin.TestMode)
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(fmt.Sprintf(`[%q,%q]`, first.name, second.name)))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(fmt.Sprintf(`{"auto":"Auto",%q:"First",%q:"Second"}`, first.name, second.name)))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(fmt.Sprintf(`{%q:%d,%q:%d}`, first.name, first.ratio, second.name, second.ratio)))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{}`))
	withTieredBillingConfig(t, map[string]string{autoTieredModel: billing_setting.BillingModeTieredExpr}, map[string]string{autoTieredModel: autoTieredExpr})

	db := openRequestCompatibilitySQLite(t, ":memory:")
	model.DB, model.LOG_DB = db, db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
	user := model.User{Id: 1, Username: "auto-tiered-wallet", Group: "auto-tiered-user", Status: common.UserStatusEnabled, Quota: autoTieredBalance}
	user.SetSetting(dto.UserSetting{BillingPreference: "wallet_only", QuotaWarningThreshold: 1})
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.Token{Id: 2, UserId: user.Id, Key: autoTieredKey, Name: "auto-tiered-key", Status: common.TokenStatusEnabled,
		ExpiredTime: -1, RemainQuota: autoTieredBalance, Group: "auto", CrossGroupRetry: true}).Error)
	service.InitHttpClient()
	t.Cleanup(service.GetHttpClient().CloseIdleConnections)
	return &autoTieredHTTPFixture{t: t, db: db}
}

func (f *autoTieredHTTPFixture) upstream(id int, group autoTieredGroup, status, prompt int, answer string) {
	f.t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ledger, err := readAutoTieredLedger(f.db)
		f.mu.Lock()
		f.attempts = append(f.attempts, autoTieredAttempt{id, ledger, err})
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status != http.StatusOK {
			_, _ = io.WriteString(w, `{"error":{"message":"fixture upstream unavailable","type":"upstream_error","code":"fixture_unavailable"}}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-fixture","object":"chat.completion","created":1,"model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":4,"total_tokens":%d}}`, autoTieredModel, answer, prompt, prompt+4)
	}))
	f.t.Cleanup(server.Close)
	priority := common.GetPointer(int64(1))
	require.NoError(f.t, f.db.Create(&model.Channel{Id: id, Type: constant.ChannelTypeOpenAI, Name: group.name, Group: group.name,
		BaseURL: &server.URL, Key: "fixture-upstream", Models: autoTieredModel, Status: common.ChannelStatusEnabled, Priority: priority, AutoBan: common.GetPointer(0)}).Error)
	require.NoError(f.t, f.db.Create(&model.Ability{Group: group.name, Model: autoTieredModel, ChannelId: id, Enabled: true, Priority: priority, Weight: 1}).Error)
}

func (f *autoTieredHTTPFixture) request() (int, string) {
	f.t.Helper()
	router := gin.New()
	router.POST(autoTieredChatPath, func(c *gin.Context) {
		defer common.CleanupBodyStorage(c)
		c.Set(common.RequestIdKey, autoTieredRequestID)
		c.Next()
	}, middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatOpenAI) })
	server := httptest.NewServer(router)
	// Close waits for the HTTP handler to exit, including log writes and report enqueue.
	defer server.Close()
	client := server.Client()
	client.Timeout = 5 * time.Second
	req, err := http.NewRequest(http.MethodPost, server.URL+autoTieredChatPath, strings.NewReader(`{"model":"`+autoTieredModel+`","max_tokens":16,"messages":[{"role":"user","content":"hello probe"}]}`))
	require.NoError(f.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer sk-"+autoTieredKey)
	res, err := client.Do(req)
	require.NoError(f.t, err)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(f.t, err)
	return res.StatusCode, string(body)
}

func (f *autoTieredHTTPFixture) assertPreConsume(first autoTieredGroup, channels ...int) {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(f.t, f.attempts, len(channels))
	// No estimated prompt tokens; 16 estimated output tokens at the short rate of
	// $4/M give 32 quota before the first group's multiplier. Each dispatch sees
	// the same reservation, with no settlement of the rejected response.
	pre := 32 * first.ratio
	for i, attempt := range f.attempts {
		require.NoError(f.t, attempt.err)
		assert.Equal(f.t, channels[i], attempt.channel)
		assert.Equal(f.t, autoTieredLedger{autoTieredBalance - pre, autoTieredBalance - pre, 0, pre, 0}, attempt.ledger)
		f.t.Logf("dispatch channel=%d wallet=%d key=%d key_used=%d pre=%d", attempt.channel, attempt.ledger.wallet, attempt.ledger.key, attempt.ledger.keyUsed, autoTieredBalance-attempt.ledger.wallet)
	}
}

func (f *autoTieredHTTPFixture) assertSettlement(channel int, group autoTieredGroup, prompt, quota int) {
	f.t.Helper()
	ledger, err := readAutoTieredLedger(f.db)
	require.NoError(f.t, err)
	assert.Equal(f.t, autoTieredBalance-quota, ledger.wallet, "wallet remaining")
	assert.Equal(f.t, autoTieredBalance-quota, ledger.key, "Key remaining")
	assert.Equal(f.t, quota, ledger.walletUsed, "wallet used")
	assert.Equal(f.t, quota, ledger.keyUsed, "Key used")
	assert.Equal(f.t, 1, ledger.requests)
	var logs []model.Log
	require.NoError(f.t, f.db.Where("request_id = ? AND type = ?", autoTieredRequestID, model.LogTypeConsume).Find(&logs).Error)
	require.Len(f.t, logs, 1)
	log := logs[0]
	assert.Equal(f.t, channel, log.ChannelId)
	assert.Equal(f.t, group.name, log.Group)
	assert.Equal(f.t, 2, log.TokenId)
	assert.Equal(f.t, autoTieredModel, log.ModelName)
	assert.Equal(f.t, prompt, log.PromptTokens)
	assert.Equal(f.t, 4, log.CompletionTokens)
	assert.Equal(f.t, quota, log.Quota)
	other := gjson.Parse(log.Other)
	assert.Equal(f.t, float64(group.ratio), other.Get("group_ratio").Value())
	assert.Equal(f.t, billing_setting.BillingModeTieredExpr, other.Get("billing_mode").String())
	assert.Equal(f.t, "long", other.Get("matched_tier").String())
	assert.Equal(f.t, base64.StdEncoding.EncodeToString([]byte(autoTieredExpr)), other.Get("expr_b64").String())
	f.mu.Lock()
	pre := autoTieredBalance - f.attempts[0].ledger.wallet
	f.mu.Unlock()
	f.t.Logf("consume channel=%d group=%s ratio=%g tier=%s tokens=%d/%d quota=%d; wallet=%d used=%d key=%d used=%d; settle delta=%+d (wanted %+d)",
		log.ChannelId, log.Group, other.Get("group_ratio").Float(), other.Get("matched_tier").String(), log.PromptTokens, log.CompletionTokens, log.Quota,
		ledger.wallet, ledger.walletUsed, ledger.key, ledger.keyUsed, autoTieredBalance-ledger.wallet-pre, quota-pre)
}

func TestRelayHTTPAutoTieredSettlementUsesWinningGroup(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, winner autoTieredGroup
	}{
		{"low_to_high", autoTieredLow, autoTieredHigh},
		{"high_to_low", autoTieredHigh, autoTieredLow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newAutoTieredHTTPFixture(t, tc.first, tc.winner, 1)
			// A normal retry covers the same group switch on releases without live probes.
			f.upstream(101, tc.first, http.StatusServiceUnavailable, 0, "")
			f.upstream(102, tc.winner, http.StatusOK, 8, "replacement reply")
			status, body := f.request()
			require.Equal(t, http.StatusOK, status, body)
			assert.Equal(t, "replacement reply", gjson.Get(body, "choices.0.message.content").String())
			f.assertPreConsume(tc.first, 101, 102)
			// Long tier: (8*6 + 4*8) * 500k/1M = 40 quota before group.
			f.assertSettlement(102, tc.winner, 8, 40*tc.winner.ratio)
		})
	}
}
