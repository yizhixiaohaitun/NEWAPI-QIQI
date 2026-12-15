package service

import (
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupGuard(t *testing.T) *denialGuard {
	t.Helper()
	old, g := model.RegistrationPolicy, denials
	t.Cleanup(func() { model.RegistrationPolicy, denials = old, g })
	model.RegistrationPolicy = "spend72"
	denials = newDenialGuard()
	denials.ingress.local = []netip.Addr{netip.MustParseAddr("8.8.4.4")}
	return denials
}
func guardRequest(id int) *gin.Context {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	c.Request.RemoteAddr = "1.1.1.1:8765"
	c.Set("id", id)
	c.Set("token_id", id+100)
	return c
}
func TestGuardDirectSourceOnly(t *testing.T) {
	g := setupGuard(t)
	r := guardRequest(1).Request
	r.Header.Set("X-Forwarded-For", "8.8.8.8")
	r.Header.Set("X-Real-IP", "8.8.8.8")
	assert.Equal(t, netip.MustParseAddr("1.1.1.1"), g.ingress.source(r))
	for _, peer := range []string{"127.0.0.1:1", "172.17.0.1:1", "8.8.4.4:65535", "[::ffff:8.8.4.4]:123", "[::1]:1", "100.64.12.1:2", "unknown"} {
		r.RemoteAddr = peer
		assert.False(t, g.ingress.source(r).IsValid(), peer)
	}
	r.RemoteAddr = "1.1.1.1:8765"
	assert.False(t, (guardIngress{}).source(r).IsValid())
}
func TestGuardNetworkRequiresDistinctLinkedAccounts(t *testing.T) {
	g := setupGuard(t)
	src := netip.MustParseAddr("1.1.1.1")
	now := common.GetTimestamp()
	for id := 1; id <= 10; id++ {
		c := guardRequest(id)
		ObserveRegistration(c, &model.User{Id: id, Role: common.RoleCommonUser, CreatedAt: now})
		ObserveLogin(c, id)
		if id == 10 {
			c.Request.RemoteAddr = "1.0.0.1:3456"
		}
		ObserveManualKey(c, &model.Token{Id: id + 100, UserId: id, CreatedTime: now})
	}
	for id := 1; id <= 7; id++ {
		g.rejected(denialKey{id, id + 100}, src, now)
	}
	g.rejected(denialKey{1, 101}, src, now+1)
	g.rejected(denialKey{10, 110}, src, now+1)
	target := denialKey{9, 109}
	assert.Zero(t, g.candidate(target, src, now+1))
	g.rejected(denialKey{8, 108}, src, now+2)
	assert.Equal(t, now+302, g.candidate(target, src, now+2))
	assert.Zero(t, g.candidate(denialKey{11, 111}, src, now+3))
	assert.Zero(t, g.candidate(denialKey{9, 110}, src, now+3))
	assert.Zero(t, g.candidate(target, netip.MustParseAddr("1.0.0.1"), now+3))
	assert.Zero(t, g.candidate(target, src, now+302))
}
func TestGuardOnlyLocalEmptyWalletAndRecovery(t *testing.T) {
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	for _, table := range []any{&model.SubscriptionOrder{}, &model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}} {
		if !model.DB.Migrator().HasTable(table) {
			require.NoError(t, model.DB.AutoMigrate(table))
		}
	}
	for _, scenario := range []string{"topup", "subscription", "restored balance", "disabled", "pending", "lower price"} {
		t.Run(scenario, func(t *testing.T) {
			setupGuard(t)
			truncate(t)
			seedUser(t, 1, 0)
			seedToken(t, 101, 1, "local-guard-test", 1000)

			t.Cleanup(func() {
				for _, s := range []string{"subscription_orders", "subscription_plans", "subscription_pre_consume_records"} {
					model.DB.Exec("DELETE FROM " + s)
				}
			})
			info := &relaycommon.RelayInfo{UserId: 1, TokenId: 101, TokenKey: "local-guard-test", RequestId: "guard-unique", OriginModelName: "test", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1}}
			if scenario == "lower price" {
				require.NoError(t, model.SetUserQuota(1, 25))
			}
			first := guardRequest(1)
			e := PreConsumePricedRelay(first, 50, info)
			require.NotNil(t, e)
			assert.Equal(t, types.ErrorCodeInsufficientUserQuota, e.GetErrorCode())
			assert.False(t, FastDenial(first))
			if scenario != "lower price" {
				c := guardRequest(1)
				e = PreConsumePricedRelay(c, 50, info)
				require.NotNil(t, e)
				assert.True(t, FastDenial(c))
				assert.NotEmpty(t, c.Writer.Header().Get("Retry-After"))
				assert.Equal(t, 429, e.StatusCode)
				assert.Equal(t, 1000, getTokenRemain(t, 101))
			}
			next := guardRequest(1)
			switch scenario {
			case "pending":
				require.NoError(t, (&model.TopUp{UserId: 1, TradeNo: "await", Status: common.TopUpStatusPending}).Insert())
			case "disabled":
				require.NoError(t, model.DB.Model(&model.User{}).Where("id=1").Update("status", common.UserStatusDisabled).Error)
			case "topup":
				require.NoError(t, (&model.TopUp{UserId: 1, TradeNo: "paid", Status: common.TopUpStatusSuccess}).Insert())
				require.NoError(t, model.IncreaseUserQuota(1, 100, true))
			case "subscription":
				require.NoError(t, model.DB.Create(&model.SubscriptionPlan{Id: 791, Title: "test", Enabled: true, TotalAmount: 500}).Error)
				require.NoError(t, model.DB.Create(&model.UserSubscription{UserId: 1, PlanId: 791, Status: "active", AmountTotal: 500, StartTime: time.Now().Unix(), EndTime: time.Now().Unix() + 600}).Error)
			case "restored balance":
				require.NoError(t, model.IncreaseUserQuota(1, 100, true))
			}
			e = PreConsumePricedRelay(next, 10, info)
			assert.False(t, FastDenial(next))
			assert.Empty(t, next.Writer.Header().Get("Retry-After"))
			if scenario == "pending" || scenario == "disabled" {
				require.NotNil(t, e)
				if scenario == "disabled" {
					assert.Equal(t, 403, e.StatusCode)
				}
				assert.Equal(t, 1000, getTokenRemain(t, 101))
				return
			}
			require.Nil(t, e)
			require.NotNil(t, info.Billing)
			assert.Equal(t, 990, getTokenRemain(t, 101))
			if scenario == "subscription" {
				var sub model.UserSubscription
				require.NoError(t, model.DB.Take(&sub).Error)
				assert.Equal(t, int64(10), sub.AmountUsed)
				assert.Zero(t, getQuota(t, 1))
			} else if scenario == "lower price" {
				assert.Equal(t, 15, getQuota(t, 1))
			} else {
				assert.Equal(t, 90, getQuota(t, 1))
			}
		})
	}
}
