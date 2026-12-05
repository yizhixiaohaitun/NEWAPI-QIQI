package service

import (
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func mixedQuotaSession(t *testing.T, tokenID int, key string, strict bool) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	if strict {
		SetTokenRouting(c, &model.TokenRouting{Mode: model.TokenRouteModeAuto})
	}
	return c, &relaycommon.RelayInfo{
		UserId: 1, TokenId: tokenID, TokenKey: key, ForcePreConsume: true,
		UserSetting: dto.UserSetting{BillingPreference: "wallet_only"},
	}
}

func TestMixedKeyBillingQuotaSettlement(t *testing.T) {
	truncate(t)
	oldBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
	seedUser(t, 1, 100)
	seedToken(t, 10, 1, "ordinary-quota", 100)
	seedToken(t, 11, 1, "routed-quota", 100)
	ordinary, info := mixedQuotaSession(t, 10, "ordinary-quota", false)
	legacy, apiErr := NewBillingSession(ordinary, info, 70)
	require.Nil(t, apiErr)
	require.NoError(t, legacy.Settle(45)) // 25 returned, available to the very next Key.

	routed, info := mixedQuotaSession(t, 11, "routed-quota", true)
	strict, apiErr := NewBillingSession(routed, info, 55)
	require.Nil(t, apiErr)
	require.NoError(t, strict.Settle(40))
	wallet, err := model.WalletQuotaForReservation(1)
	require.NoError(t, err)
	assert.Equal(t, 15, wallet)
	for _, want := range []struct{ id, charged int }{{10, 45}, {11, 40}} {
		key, err := model.GetTokenById(want.id)
		require.NoError(t, err)
		assert.Equal(t, 100-want.charged, key.RemainQuota)
		assert.Equal(t, want.charged, key.UsedQuota)
	}
}

func TestMixedKeyBillingQuotaCompetition(t *testing.T) {
	for _, tc := range []struct {
		name, pauseTable string
		wallet, keyID    int
		limit            types.ErrorCode
		wantWallet       int
	}{
		{"shared_wallet", "users", 100, 11, types.ErrorCodeInsufficientUserQuota, 30},
		{"same_key_after_routing_change", "tokens", 200, 10, types.ErrorCodePreConsumeTokenQuotaFailed, 130},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			oldBatch := common.BatchUpdateEnabled
			common.BatchUpdateEnabled = true
			t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })
			seedUser(t, 1, tc.wallet)
			seedToken(t, 10, 1, "competing-ordinary", 100)
			seedToken(t, 11, 1, "competing-routed", 100)
			ordinary, ordinaryInfo := mixedQuotaSession(t, 10, "competing-ordinary", false)
			routedKey := "competing-routed"
			if tc.keyID == 10 {
				routedKey = "competing-ordinary"
			}
			routed, routedInfo := mixedQuotaSession(t, tc.keyID, routedKey, true)

			entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var paused atomic.Bool
			const callback = "test:pause_ordinary_reservation"
			require.NoError(t, model.DB.Callback().Update().Before("gorm:begin_transaction").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Table == tc.pauseTable && paused.CompareAndSwap(false, true) {
					close(entered)
					<-release
				}
			}))
			t.Cleanup(func() { require.NoError(t, model.DB.Callback().Update().Remove(callback)) })
			var legacySession *BillingSession
			var legacyErr *types.NewAPIError
			go func() {
				defer close(finished)
				legacySession, legacyErr = NewBillingSession(ordinary, ordinaryInfo, 70)
			}()
			finishReservation := sync.OnceFunc(func() {
				close(release)
				<-finished
			})
			defer finishReservation()
			select {
			case <-entered:
			case <-finished:
				t.Fatal("ordinary Key must reserve before dispatch even with batching enabled")
			}
			strict, apiErr := NewBillingSession(routed, routedInfo, 70)
			require.Nil(t, apiErr)
			finishReservation()
			require.NoError(t, strict.Settle(70))
			require.Nil(t, legacySession)
			require.NotNil(t, legacyErr)
			assert.Equal(t, tc.limit, legacyErr.GetErrorCode())
			wallet, err := model.WalletQuotaForReservation(1)
			require.NoError(t, err)
			assert.Equal(t, tc.wantWallet, wallet)
			for _, id := range []int{10, 11} {
				key, err := model.GetTokenById(id)
				require.NoError(t, err)
				charged := 0
				if id == tc.keyID {
					charged = 70
				}
				assert.Equal(t, 100-charged, key.RemainQuota)
				assert.Equal(t, charged, key.UsedQuota, "a refused ordinary request must not leave its Key debit behind")
			}
		})
	}
}
