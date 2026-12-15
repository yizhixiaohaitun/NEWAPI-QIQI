package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSpendReviewLedgerAndRecovery(t *testing.T) {
	setupAccountClosureTest(t)
	prev := RegistrationPolicy
	RegistrationPolicy = "spend72"
	t.Cleanup(func() { RegistrationPolicy = prev })
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	start := now.Add(-accountReviewWindow).Unix()
	add := func(id int, at int64) *User {
		u := newTrackedUser(t, id, at, 0)
		u.Quota = 500
		u.enrollAccountReview(DB)
		require.NoError(t, DB.Save(u).Error)
		return u
	}
	for i := 1; i <= 15; i++ {
		add(i, start)
	}
	newTrackedUser(t, 16, start, 0) // old balance cohort
	add(17, start+1)
	require.NoError(t, DB.Model(&User{}).Where("id=12").Update("created_by_admin", true).Error)
	require.NoError(t, DB.Model(&User{}).Where("id=13").Update("role", common.RoleAdminUser).Error)
	require.NoError(t, DB.Model(&User{}).Where("id=14").Update("used_quota", 200).Error)
	require.NoError(t, DB.Model(&User{}).Where("id=15").Update("last_login_at", now.Unix()).Error)
	log := func(id, kind, quota int, at int64) {
		require.NoError(t, DB.Create(&Log{UserId: id, Type: kind, Quota: quota, CreatedAt: at}).Error)
	}
	log(1, LogTypeConsume, 100, start)
	log(1, LogTypeConsume, 1, now.Unix())
	log(2, LogTypeConsume, 101, now.Unix()-1)
	log(2, LogTypeRefund, 1, now.Unix())
	log(3, LogTypeConsume, 101, start)
	log(3, LogTypeRefund, 1, start+1)
	for id, state := range map[int]string{4: common.TopUpStatusSuccess, 5: common.TopUpStatusPending, 6: "unknown", 7: common.TopUpStatusFailed} {
		require.NoError(t, DB.Create(&TopUp{UserId: id, TradeNo: fmt.Sprint(id), Status: state}).Error)
	}
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: 8, TradeNo: "paid", Status: common.TopUpStatusSuccess}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: 9, TradeNo: "pending", Status: common.TopUpStatusPending}).Error)
	require.NoError(t, DB.Create(&UserSubscription{UserId: 10, Status: "expired"}).Error)
	log(11, LogTypeTopup, 0, start)
	require.NoError(t, IncreaseUserQuota(15, 200, true))
	batch, err := ReviewRegistrations(ctx, now, 0, 100, true)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{1, 3, 7, 15}, batch.Suspensions)
	assert.Equal(t, 4, batch.Deferred)
	assert.Equal(t, 5, batch.Retained)
	status, err := GetActiveUserStatus(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusEnabled, status)
	batch, err = ReviewRegistrations(ctx, now, 0, 100, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{1, 3, 7, 15}, batch.Suspensions)
	for i := 1; i <= 17; i++ {
		var got User
		require.NoError(t, DB.Take(&got, i).Error)
		want := common.UserStatusEnabled
		if i == 1 || i == 3 || i == 7 || i == 15 {
			want = common.UserStatusDisabled
		}
		assert.Equal(t, want, got.Status, "id %d", i)
	}
	require.Error(t, (&TopUp{UserId: 1, TradeNo: "late", Status: common.TopUpStatusPending}).Insert())
	require.NoError(t, DB.Model(&User{}).Where("id=1").Update("status", common.UserStatusEnabled).Error)
	require.NoError(t, DB.Model(&TopUp{}).Where("user_id=5").Update("status", common.TopUpStatusSuccess).Error)
	batch, err = ReviewRegistrations(ctx, now.Add(time.Second), 0, 100, false)
	require.NoError(t, err)
	assert.Equal(t, []int{17}, batch.Suspensions)
	assert.Equal(t, 1, batch.Retained)
	status, err = GetActiveUserStatus(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusEnabled, status)
	RegistrationPolicy = prev
	ids, err := CloseExpiredAccounts(ctx, now, 100)
	require.NoError(t, err)
	assert.Equal(t, []int{16}, ids, "old worker must not delete new accounts on rollback")
}

func TestSpendReviewMissingLedgerAndProgress(t *testing.T) {
	setupAccountClosureTest(t)
	prev, logs := RegistrationPolicy, common.LogConsumeEnabled
	RegistrationPolicy = "spend72"
	common.LogConsumeEnabled = false
	t.Cleanup(func() { RegistrationPolicy = prev; common.LogConsumeEnabled = logs })
	now := time.Now()
	ctx := context.Background()
	for _, id := range []int{21, 22} {
		u := newTrackedUser(t, id, now.Add(-accountReviewWindow).Unix(), 0)
		u.enrollAccountReview(DB)
		require.NoError(t, DB.Save(u).Error)
	}
	_, err := ReviewRegistrations(ctx, now, 0, 1, false)
	require.Error(t, err)
	common.LogConsumeEnabled = true
	require.NoError(t, DB.Create(&TopUp{UserId: 21, TradeNo: "wait", Status: common.TopUpStatusPending}).Error)
	b, err := ReviewRegistrations(ctx, now, 0, 1, false)
	require.NoError(t, err)
	assert.Empty(t, b.Suspensions)
	assert.Equal(t, 1, b.Deferred)
	b, err = ReviewRegistrations(ctx, now, b.NextID, 1, false)
	require.NoError(t, err)
	assert.Equal(t, []int{22}, b.Suspensions)
}

func TestSpendReviewNetRefundAndUnfinishedWork(t *testing.T) {
	setupAccountClosureTest(t)
	prev := RegistrationPolicy
	RegistrationPolicy = "spend72"
	t.Cleanup(func() { RegistrationPolicy = prev })
	now := time.Now()
	at := now.Add(-accountReviewWindow).Unix()
	ctx := context.Background()
	users := map[int]*User{}
	for i := 31; i <= 36; i++ {
		u := newTrackedUser(t, i, at, 0)
		u.enrollAccountReview(DB)
		require.NoError(t, DB.Save(u).Error)
		users[i] = u
	}
	for _, id := range []int{31, 32} {
		amount := 132 - id
		require.NoError(t, DB.Create(&Log{UserId: id, CreatedAt: at, Type: LogTypeConsume, Quota: amount}).Error)
		require.NoError(t, DB.Create(&Log{UserId: id, CreatedAt: at, Type: LogTypeConsume, Quota: 0}).Error)
		require.NoError(t, DB.Create(&Log{UserId: id, CreatedAt: at, Type: LogTypeRefund, Quota: 50, Other: `{"zero_reply_auto_refund":true,"refund_quota":50}`}).Error)
		require.NoError(t, DB.Model(&User{}).Where("id=?", id).Updates(map[string]any{"used_quota": amount + 50, "request_count": 2}).Error)
	}
	require.NoError(t, DB.Create(&Task{TaskID: "hold", UserId: 33, CreatedAt: at, Status: TaskStatusInProgress}).Error)
	require.NoError(t, DB.Create(&Log{UserId: 34, CreatedAt: at, Type: LogTypeRefund, Quota: 1, Other: "{"}).Error)
	require.NoError(t, DB.AutoMigrate(&Redemption{}))
	code := &Redemption{Key: "only-for-review-fixture", Quota: 10}
	require.NoError(t, DB.Create(code).Error)
	t.Cleanup(func() { DB.Unscoped().Delete(code) })
	_, err := Redeem(code.Key, 35)
	require.NoError(t, err)
	require.NoError(t, DB.Where("user_id=35").Delete(&Log{}).Error)
	b, err := ReviewRegistrations(ctx, now, 0, 100, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{32, 36}, b.Suspensions)
	assert.Equal(t, 2, b.Deferred)
	assert.Equal(t, 1, b.Retained)
	require.NoError(t, users[36].Update(false))
	status, err := GetActiveUserStatus(ctx, 36)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusDisabled, status)
	var restored User
	require.NoError(t, DB.Take(&restored, 36).Error)
	restored.Status = common.UserStatusEnabled
	require.NoError(t, restored.Update(false))
	b, err = ReviewRegistrations(ctx, now, 0, 100, false)
	require.NoError(t, err)
	assert.Empty(t, b.Suspensions)
	for _, id := range []int{31, 33, 34, 35, 36} {
		status, err = GetActiveUserStatus(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, common.UserStatusEnabled, status, "account %d", id)
	}
}
