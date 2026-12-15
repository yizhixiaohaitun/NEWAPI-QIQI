package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTotalReviewLedgerAndRecovery(t *testing.T) {
	setupAccountClosureTest(t)
	prev := RegistrationPolicy
	RegistrationPolicy = "total72"
	t.Cleanup(func() { RegistrationPolicy = prev })
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	start := now.Add(-accountReviewWindow).Unix()
	add := func(id int, at int64) *User {
		u := newTrackedUser(t, id, at, 0)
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
	require.NoError(t, DB.Model(&User{}).Where("id=14").Update("used_quota", 20).Error)
	require.NoError(t, DB.Model(&User{}).Where("id=1").Update("last_login_at", now.Unix()).Error)
	log := func(id, kind, quota int, at int64) {
		require.NoError(t, DB.Create(&Log{UserId: id, Type: kind, Quota: quota, CreatedAt: at}).Error)
	}
	for id, remaining := range map[int]int{1: 20, 2: 120, 3: 0} {
		used := 80
		if id == 3 {
			used = 100
		}
		require.NoError(t, DB.Model(&User{}).Where("id=?", id).Updates(map[string]any{"used_quota": used, "quota": remaining, "request_count": 1}).Error)
		log(id, LogTypeConsume, used, start)
	}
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
	assert.ElementsMatch(t, []int{1, 3, 7, 14}, batch.Suspensions)
	assert.Equal(t, 3, batch.Deferred)
	assert.Equal(t, 6, batch.Retained)
	status, err := GetActiveUserStatus(ctx, 1)
	require.NoError(t, err)
	assert.Equal(t, common.UserStatusEnabled, status)
	batch, err = ReviewRegistrations(ctx, now, 0, 100, false)
	require.NoError(t, err)
	assert.ElementsMatch(t, []int{1, 3, 7, 14}, batch.Suspensions)
	for i := 1; i <= 17; i++ {
		var got User
		require.NoError(t, DB.Take(&got, i).Error)
		want := common.UserStatusEnabled
		if i == 1 || i == 3 || i == 7 || i == 14 {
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

func TestTotalReviewRequiresPaymentAuditNotConsumeLogs(t *testing.T) {
	setupAccountClosureTest(t)
	prev, logs := RegistrationPolicy, common.LogConsumeEnabled
	RegistrationPolicy = "total72"
	common.LogConsumeEnabled = false
	t.Cleanup(func() { RegistrationPolicy = prev; common.LogConsumeEnabled = logs })
	now := time.Now()
	ctx := context.Background()
	for _, id := range []int{21, 22} {
		u := newTrackedUser(t, id, now.Add(-accountReviewWindow).Unix(), 0)
		u.enrollAccountReview(DB)
		require.NoError(t, DB.Save(u).Error)
	}
	before := LOG_DB
	LOG_DB = nil
	_, err := ReviewRegistrations(ctx, now, 0, 1, false)
	LOG_DB = before
	require.Error(t, err)
	// Purged or disabled consume logs must not block a total-quota decision.
	require.NoError(t, DB.Model(&User{}).Where("id=22").Updates(map[string]any{"request_count": 10, "used_quota": 100}).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: 21, TradeNo: "wait", Status: common.TopUpStatusPending}).Error)
	b, err := ReviewRegistrations(ctx, now, 0, 1, false)
	require.NoError(t, err)
	assert.Empty(t, b.Suspensions)
	assert.Equal(t, 1, b.Deferred)
	b, err = ReviewRegistrations(ctx, now, b.NextID, 1, false)
	require.NoError(t, err)
	assert.Equal(t, []int{22}, b.Suspensions)
}

func TestTotalReviewNetRefundAndUnfinishedWork(t *testing.T) {
	setupAccountClosureTest(t)
	prev := RegistrationPolicy
	RegistrationPolicy = "total72"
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
		amount := 82 - id // includes a separate gross 50-unit charge below
		require.NoError(t, DB.Create(&Log{UserId: id, CreatedAt: at, Type: LogTypeConsume, Quota: amount}).Error)
		require.NoError(t, DB.Create(&Log{UserId: id, CreatedAt: at, Type: LogTypeConsume, Quota: 0}).Error)
		require.NoError(t, DB.Create(&Log{UserId: id, CreatedAt: at, Type: LogTypeRefund, Quota: 50, Other: `{"zero_reply_auto_refund":true,"refund_quota":50}`}).Error)
		require.NoError(t, DB.Model(&User{}).Where("id=?", id).Updates(map[string]any{"used_quota": amount + 50, "request_count": 2}).Error)
	}
	require.NoError(t, DB.Create(&Task{TaskID: "hold", UserId: 33, CreatedAt: at, Status: TaskStatusInProgress}).Error)
	require.NoError(t, DB.Create(&Midjourney{UserId: 34, Progress: "62%", Quota: 10}).Error)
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

func TestTotalReviewUsesExactUserPageQuota(t *testing.T) {
	setupAccountClosureTest(t)
	prev := RegistrationPolicy
	RegistrationPolicy = "total72"
	t.Cleanup(func() { RegistrationPolicy = prev })
	common.QuotaPerUnit = 500000
	now := time.Unix(1800000000, 0)
	at := now.Add(-72 * time.Hour).Unix()
	cases := []struct {
		id, used, remaining int
		stop                bool
	}{
		{41, 0, 1000000, false},     // unused gift: $2
		{42, 400000, 600000, false}, // used $0.8, remaining $1.2
		{43, 400000, 100000, true},  // exactly $1
		{44, 400000, 100001, false}, // one raw unit over, even if rounded to $1 in the UI
		{45, 499999, 0, true},
		{46, 0, 500000, true},
		{47, 500001, -1, true}, // higher spend but total exactly $1
		{48, 0, 0, true},
		{49, 500001, 0, false},
	}
	for _, tc := range cases {
		u := newTrackedUser(t, tc.id, at, tc.remaining)
		u.UsedQuota = tc.used
		if tc.used > 0 {
			u.RequestCount = 1
			require.NoError(t, DB.Create(&Log{UserId: tc.id, Type: LogTypeConsume, CreatedAt: at, Quota: tc.used}).Error)
		}
		u.enrollAccountReview(DB)
		require.NoError(t, DB.Save(u).Error)
	}
	ctx := context.Background()
	b, err := ReviewRegistrations(ctx, now.Add(-time.Second), 0, 100, false)
	require.NoError(t, err)
	assert.Empty(t, b.Suspensions)
	assert.Zero(t, b.Retained)
	b, err = ReviewRegistrations(ctx, now, 0, 100, false)
	require.NoError(t, err)
	assert.Zero(t, b.Deferred)
	for _, tc := range cases {
		var u User
		require.NoError(t, DB.Take(&u, tc.id).Error)
		assert.Equal(t, tc.stop, u.Status == common.UserStatusDisabled, "id %d", tc.id)
		assert.Equal(t, tc.stop, u.AccountQualifiedAt == reviewSuspended, "id %d", tc.id)
		assert.Equal(t, tc.used, u.UsedQuota)
		assert.Equal(t, tc.remaining, u.Quota)
	}
}

func TestTotalReviewWaitsForOverlappingBilling(t *testing.T) {
	setupAccountClosureTest(t)
	prev := RegistrationPolicy
	RegistrationPolicy = "total72"
	t.Cleanup(func() { RegistrationPolicy = prev })
	common.BatchUpdateEnabled = true
	now := time.Unix(1800000000, 0)
	u := newTrackedUser(t, 51, now.Add(-72*time.Hour).Unix(), 101)
	u.enrollAccountReview(DB)
	require.NoError(t, DB.Save(u).Error)
	ctx := context.Background()
	finish, refunded := HoldRegistrationReview(u.Id), HoldRegistrationReview(u.Id)
	require.NoError(t, DecreaseUserQuota(u.Id, 50, false))
	require.NoError(t, DecreaseUserQuota(u.Id, 10, false))
	checkHeld := func() {
		t.Helper()
		b, err := ReviewRegistrations(ctx, now, 0, 100, false)
		require.NoError(t, err)
		assert.Empty(t, b.Suspensions)
		assert.Equal(t, 1, b.Deferred)
	}
	checkHeld()
	UpdateUserUsedQuotaAndRequestCount(u.Id, 50)
	require.NoError(t, DB.Create(&Log{UserId: u.Id, Type: LogTypeConsume, Quota: 50, CreatedAt: now.Unix()}).Error)
	finish()
	checkHeld()
	require.NoError(t, IncreaseUserQuota(u.Id, 10, false))
	refunded()
	b, err := ReviewRegistrations(ctx, now, 0, 100, false)
	require.NoError(t, err)
	assert.Empty(t, b.Suspensions)
	assert.Equal(t, 1, b.Retained)
	var got User
	require.NoError(t, DB.Take(&got, u.Id).Error)
	assert.Equal(t, 101, got.UsedQuota+got.Quota)
}

func TestTotalReviewEnrollsOnlyNewOrdinaryRegistrations(t *testing.T) {
	setupAccountClosureTest(t)
	old, grant := RegistrationPolicy, common.QuotaForNewUser
	RegistrationPolicy, common.QuotaForNewUser = "total72", 100
	t.Cleanup(func() { RegistrationPolicy, common.QuotaForNewUser = old, grant })
	ctx := context.Background()
	for i, u := range []*User{
		{Username: "signup"},
		{Username: "oauth", Role: common.RoleCommonUser},
		{Username: "managed", CreatedByAdmin: true, Role: common.RoleCommonUser},
		{Username: "admin", Role: common.RoleAdminUser},
	} {
		if i == 1 {
			require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return u.InsertWithTx(tx, 0) }))
		} else {
			require.NoError(t, u.Insert(0))
		}
		var stored User
		require.NoError(t, DB.Take(&stored, u.Id).Error)
		require.Positive(t, stored.CreatedAt)
		require.Equal(t, 100, stored.Quota)
		require.Equal(t, i < 2, stored.AccountReviewTracked)
		require.Equal(t, i < 2, stored.AccountQualifiedAt == reviewPending)
		now := time.Unix(stored.CreatedAt, 0).Add(72 * time.Hour)
		b, err := ReviewRegistrations(ctx, now, 0, 100, false)
		require.NoError(t, err)
		if i < 2 {
			assert.Equal(t, []int{u.Id}, b.Suspensions)
		} else {
			assert.Empty(t, b.Suspensions)
		}
	}
}

func TestTotalReviewCannotSuspendBetweenTerminalTaskAndRefund(t *testing.T) {
	setupAccountClosureTest(t)
	old := RegistrationPolicy
	RegistrationPolicy = "total72"
	t.Cleanup(func() { RegistrationPolicy = old })
	ctx := context.Background()
	now := time.Unix(1800000000, 0)
	for id := 61; id <= 62; id++ {
		u := newTrackedUser(t, id, now.Add(-72*time.Hour).Unix(), 85)
		u.UsedQuota = 10
		u.enrollAccountReview(DB)
		require.NoError(t, DB.Save(u).Error)
	}
	task := &Task{UserId: 61, TaskID: "timeout", Status: TaskStatusInProgress, Quota: 10}
	mj := &Midjourney{UserId: 62, Progress: "80%", Status: "IN_PROGRESS", Quota: 10}
	require.NoError(t, DB.Create(task).Error)
	require.NoError(t, DB.Create(mj).Error)
	checkHeld := func() {
		t.Helper()
		b, err := ReviewRegistrations(ctx, now, 0, 100, false)
		require.NoError(t, err)
		require.Equal(t, 2, b.Deferred)
		require.Empty(t, b.Suspensions)
	}
	checkHeld()
	releaseTask, releaseMJ := HoldRegistrationReview(61), HoldRegistrationReview(62)
	task.Status = TaskStatusFailure
	mj.Progress, mj.Status = "100%", "FAILURE"
	ok, err := task.UpdateWithStatus(TaskStatusInProgress)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = mj.UpdateWithStatus("IN_PROGRESS")
	require.NoError(t, err)
	require.True(t, ok)
	checkHeld()
	require.NoError(t, IncreaseUserQuota(61, 10, true))
	require.NoError(t, IncreaseUserQuota(62, 10, true))
	releaseTask()
	releaseMJ()
	b, err := ReviewRegistrations(ctx, now, 0, 100, false)
	require.NoError(t, err)
	assert.Equal(t, 2, b.Retained)
	assert.Empty(t, b.Suspensions)
}
