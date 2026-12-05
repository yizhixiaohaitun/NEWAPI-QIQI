package model

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQuotaReservationDuringBatchFlush(t *testing.T) {
	truncateTables(t)
	oldBatch := common.BatchUpdateEnabled
	common.BatchUpdateEnabled = true
	t.Cleanup(func() { common.BatchUpdateEnabled = oldBatch })

	channel := Channel{Id: 141, Name: "quota-batch-fixture"}
	require.NoError(t, DB.Create(&channel).Error)
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	const callback = "test:pause_detached_quota_flush"
	require.NoError(t, DB.Callback().Update().Before("gorm:begin_transaction").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Table == "channels" {
			close(entered)
			<-release
		}
	}))
	t.Cleanup(func() { require.NoError(t, DB.Callback().Update().Remove(callback)) })

	// Use separate keys for mixed-wallet requests, and reuse a key to exercise
	// the legacy/strict limit when its routing settings change between requests.
	for i, name := range []string{"debit", "credit"} {
		user := User{Id: 141 + i, Username: "quota-batch-" + name, AffCode: "qb-" + name, Quota: 100}
		legacy := Token{Id: 141 + 2*i, UserId: user.Id, Key: "quota-batch-old-" + name, RemainQuota: 100, UsedQuota: 100}
		routed := Token{Id: legacy.Id + 1, UserId: user.Id, Key: "quota-batch-new-" + name, RemainQuota: 100}
		require.NoError(t, DB.Create(&user).Error)
		require.NoError(t, DB.Create(&legacy).Error)
		require.NoError(t, DB.Create(&routed).Error)
		if name == "debit" {
			require.NoError(t, DecreaseUserQuota(user.Id, 60, false))
			require.NoError(t, DecreaseTokenQuota(legacy.Id, legacy.Key, 60))
		} else {
			require.NoError(t, IncreaseUserQuota(user.Id, 60, false))
			require.NoError(t, IncreaseTokenQuota(legacy.Id, legacy.Key, 60))
		}
		var persisted Token
		require.NoError(t, DB.First(&persisted, legacy.Id).Error)
		assert.Equal(t, []int{40, 160}[i], persisted.RemainQuota, "legacy Key debits and refunds must be visible before any flush")
		UpdateUserUsedQuotaAndRequestCount(user.Id, 9)
	}
	UpdateChannelUsedQuota(channel.Id, 18)
	go func() {
		defer close(done)
		batchUpdate()
	}()
	finishFlush := sync.OnceFunc(func() {
		close(release)
		<-done
	})
	defer finishFlush()
	select {
	case <-entered:
	case <-done:
		t.Fatal("batch did not flush channel usage")
	}

	for i, tc := range []struct {
		name            string
		quota, used     int
		wantReservation error
	}{
		{"debit", 40, 160, ErrInsufficientWalletQuota},
		{"credit", 160, 40, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			userID, legacyID := 141+i, 141+2*i
			routedID := legacyID + 1
			wallet, err := WalletQuotaForReservation(userID)
			require.NoError(t, err)
			assert.Equal(t, tc.quota, wallet, "SQL must see the legacy operation even before batch SQL finishes")
			var user User
			require.NoError(t, DB.First(&user, userID).Error)
			assert.Zero(t, user.UsedQuota, "non-balance statistics remain deferred")
			assert.Zero(t, user.RequestCount)

			err = ReserveUserQuota(userID, 70)
			if tc.wantReservation != nil {
				require.ErrorIs(t, err, tc.wantReservation)
				require.ErrorIs(t, ReserveTokenQuota(legacyID, "quota-batch-old-"+tc.name, 70), ErrInsufficientTokenQuota)
			} else {
				require.NoError(t, err)
				require.NoError(t, ReserveTokenQuota(legacyID, "quota-batch-old-"+tc.name, 70))
			}
			require.NoError(t, ReserveTokenQuota(routedID, "quota-batch-new-"+tc.name, 30))
			require.NoError(t, ReserveUserQuota(userID, 30))
		})
	}

	// Finish the detached flush and run the updater once more. Neither may
	// replay a debit/refund already included in the strict reservation.
	finishFlush()
	batchUpdate()
	for i, name := range []string{"debit", "credit"} {
		t.Run(name+"_after_flush", func(t *testing.T) {
			var user User
			require.NoError(t, DB.First(&user, 141+i).Error)
			assert.Equal(t, []int{10, 60}[i], user.Quota)
			assert.Equal(t, 9, user.UsedQuota)
			assert.Equal(t, 1, user.RequestCount)
			var legacy, routed Token
			require.NoError(t, DB.First(&legacy, 141+2*i).Error)
			require.NoError(t, DB.First(&routed, 142+2*i).Error)
			assert.Equal(t, []int{40, 90}[i], legacy.RemainQuota)
			assert.Equal(t, []int{160, 110}[i], legacy.UsedQuota)
			assert.Equal(t, 70, routed.RemainQuota)
			assert.Equal(t, 30, routed.UsedQuota)
		})
	}
	require.NoError(t, DB.First(&channel, channel.Id).Error)
	assert.EqualValues(t, 18, channel.UsedQuota)
}
