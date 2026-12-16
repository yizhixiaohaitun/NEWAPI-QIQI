package model

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"testing"
	"time"
)

func verifiedFixture(t *testing.T) time.Time {
	t.Helper()
	setupAccountClosureTest(t)
	prev := RegistrationPolicy
	RegistrationPolicy = VerifiedRegistrationPolicy
	common.QuotaPerUnit = verifiedUnit
	t.Cleanup(func() {
		RegistrationPolicy = prev
		DB.Exec("DELETE FROM subscription_pre_consume_records")
		DB.Exec("DELETE FROM redemptions")
	})
	require.NoError(t, DB.AutoMigrate(&SubscriptionPreConsumeRecord{}, &Redemption{}))
	return time.Now().Truncate(time.Second)
}
func proofUser(t *testing.T, id int, now time.Time, quota int) *User {
	t.Helper()
	u := newTrackedUser(t, id, now.Add(-72*time.Hour).Unix(), quota)
	require.NoError(t, DB.Model(u).Update("account_qualified_at", verifiedReady).Error)
	return u
}
func verifiedBatch(t *testing.T, now time.Time, preview bool) RegistrationBatch {
	t.Helper()
	b, err := reviewRegistrations(context.Background(), now, 0, 200, preview, 0)
	require.NoError(t, err)
	return b
}
func TestXingaiVerifiedBoundary(t *testing.T) {
	now := verifiedFixture(t)
	for id, tc := range []struct {
		quota, used int
		marker      int64
	}{
		{10, 49989, -10}, {0, 50000, -10}, {49999, 2, -10}, {0, 0, 0}, {0, 0, -1}, {0, 0, -2}, {0, 0, -3}, {0, 0, 1740000000}, {0, 0, -11}, {-1, 1, -10}, {1, -1, -10}, {0, 0, -10},
	} {
		u := proofUser(t, id+1, now, tc.quota)
		require.NoError(t, DB.Model(u).Updates(map[string]any{"used_quota": tc.used, "account_qualified_at": tc.marker}).Error)
	}
	require.Empty(t, verifiedBatch(t, now.Add(-time.Second), false).Suspensions)
	require.Equal(t, []int{1, 12}, verifiedBatch(t, now, true).Suspensions)
	require.Equal(t, []int{1, 12}, verifiedBatch(t, now, false).Suspensions)
	require.Empty(t, verifiedBatch(t, now, false).Suspensions)
	var u User
	require.NoError(t, DB.First(&u, 1).Error)
	require.Equal(t, common.UserStatusDisabled, u.Status)
	require.Equal(t, 10, u.Quota)
	require.Equal(t, 49989, u.UsedQuota)
	require.Equal(t, now.Unix()-259200, u.CreatedAt)
	require.False(t, u.DeletedAt.Valid)
	for _, policy := range []string{VerifiedRegistrationPolicy, "typo"} {
		RegistrationPolicy = policy
		ids, err := CloseExpiredAccounts(context.Background(), now, 200)
		require.NoError(t, err)
		require.Empty(t, ids)
	}
	var count int64
	require.NoError(t, DB.Model(&User{}).Count(&count).Error)
	require.Equal(t, int64(12), count)
}
func TestXingaiVerifiedRegistration(t *testing.T) {
	verifiedFixture(t)
	old := common.QuotaForNewUser
	common.QuotaForNewUser = 123
	t.Cleanup(func() { common.QuotaForNewUser = old })
	var ids []int
	for i, u := range []*User{{Username: "self"}, {Username: "oauth", Role: common.RoleCommonUser}, {Username: "admin", Role: common.RoleAdminUser}, {Username: "managed", Role: common.RoleCommonUser, CreatedByAdmin: true}, {Username: "imported", CreatedAt: 1}, {Username: "assigned", Id: 990109}} {
		if i == 1 {
			require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return u.InsertWithTx(tx, 0) }))
		} else {
			require.NoError(t, u.Insert(0))
		}
		if i < 2 {
			ids = append(ids, u.Id)
		}
		var stored User
		require.NoError(t, DB.Take(&stored, u.Id).Error)
		require.Equal(t, i < 2, stored.AccountQualifiedAt == verifiedReady)
		require.Positive(t, stored.CreatedAt)
	}
	require.Equal(t, ids, verifiedBatch(t, time.Now().Add(73*time.Hour), false).Suspensions)
}
func TestXingaiVerifiedProtections(t *testing.T) {
	now := verifiedFixture(t)
	for id := 1; id <= 18; id++ {
		proofUser(t, id, now, 100)
	}
	require.NoError(t, DB.Create(&TopUp{UserId: 1, Status: common.TopUpStatusSuccess, TradeNo: "paid"}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: 2, TradeNo: "sub", Status: common.TopUpStatusSuccess}).Error)
	require.NoError(t, DB.Create(&SubscriptionPreConsumeRecord{UserId: 3, RequestId: "old-sub"}).Error)
	require.NoError(t, DB.Create(&TopUp{UserId: 4, TradeNo: "open", PaymentProvider: PaymentProviderStripe, Status: common.TopUpStatusPending}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: 5, TradeNo: "hold", Status: "uncertain"}).Error)
	require.NoError(t, DB.Create(&Task{UserId: 6, TaskID: "terminal", Status: TaskStatusFailure}).Error)
	require.NoError(t, DB.Create(&Midjourney{UserId: 7, Progress: "100%"}).Error)
	require.NoError(t, DB.Create(&Log{UserId: 8, Type: LogTypeTopup}).Error)
	require.NoError(t, DB.Model(&User{}).Where("id = 9").Update("inviter_id", 10).Error)
	require.NoError(t, DB.Model(&User{}).Where("id = 10").Update("aff_quota", 1).Error)
	require.NoError(t, DB.Create(&InvitationSettlement{InviterId: 11, InviteeId: 12, InviterReward: 1, Status: InvitationSettlementStatusProcessing}).Error)
	require.NoError(t, DB.Model(&User{}).Where("id = 13").Update("role", common.RoleAdminUser).Error)
	require.NoError(t, DB.Model(&User{}).Where("id = 14").Update("created_by_admin", true).Error)
	code := &Redemption{Key: "verified-test-gift", Quota: 1}
	require.NoError(t, DB.Create(code).Error)
	_, err := Redeem(code.Key, 15)
	require.NoError(t, err)
	require.NoError(t, DB.Unscoped().Delete(code).Error)
	require.NoError(t, DB.Where("user_id=15").Delete(&Log{}).Error)
	// The SQLite fixture has one connection and the subscription clock reads DB.
	_, err = CreateUserSubscriptionFromPlanTx(DB, 16, &SubscriptionPlan{Id: 1, DurationUnit: "day", DurationValue: 1}, "admin")
	require.NoError(t, err)
	require.NoError(t, DB.Where("user_id=16").Delete(&UserSubscription{}).Error)
	archived := &Redemption{Key: "archived", UsedUserId: 17}
	require.NoError(t, DB.Create(archived).Error)
	require.NoError(t, DB.Delete(archived).Error)
	release := HoldRegistrationReview(18)
	require.Empty(t, verifiedBatch(t, now, false).Suspensions)
	release()
	require.NoError(t, DB.Model(&TopUp{}).Where("user_id = 4").Update("status", common.TopUpStatusExpired).Error)
	require.Equal(t, []int{4, 18}, verifiedBatch(t, now, false).Suspensions)
}
func TestXingaiVerifiedBillingReceipts(t *testing.T) {
	now := verifiedFixture(t)
	u := proofUser(t, 51, now, 40000)
	first, err := BeginVerifiedBilling(u.Id)
	require.NoError(t, err)
	require.NotNil(t, first)
	second, err := BeginVerifiedBilling(u.Id)
	require.NoError(t, err)
	require.NotNil(t, second)
	first()
	first()
	require.Empty(t, verifiedBatch(t, now.Add(90*24*time.Hour), false).Suspensions)
	second()
	require.Equal(t, []int{51}, verifiedBatch(t, now, false).Suspensions)
	_, err = BeginVerifiedBilling(51)
	require.Error(t, err)
	stale := *u
	stale.Status = common.UserStatusEnabled
	require.NoError(t, stale.Update(false))
	require.Equal(t, common.UserStatusDisabled, stale.Status)
	require.NoError(t, stale.EnableStatusOnly())
	require.Empty(t, verifiedBatch(t, now, false).Suspensions)
	u = proofUser(t, 52, now, 0)
	done, err := BeginVerifiedBilling(52)
	require.NoError(t, err)
	require.NoError(t, u.EnableStatusOnly())
	done()
	var after User
	require.NoError(t, DB.Take(&after, 52).Error)
	require.Equal(t, reviewRestored, after.AccountQualifiedAt)
	require.Empty(t, verifiedBatch(t, now, false).Suspensions)
}
func TestXingaiVerifiedFailClosed(t *testing.T) {
	now := verifiedFixture(t)
	proofUser(t, 53, now, 0)
	ctx := context.Background()
	common.QuotaPerUnit = 499999
	_, err := reviewRegistrations(ctx, now, 0, 100, false, 0)
	require.Error(t, err)
	common.QuotaPerUnit = verifiedUnit
	_, err = reviewRegistrations(ctx, now, 0, 201, false, 0)
	require.Error(t, err)
	common.BatchUpdateEnabled = true
	_, err = reviewRegistrations(ctx, now, 0, 100, false, 0)
	common.BatchUpdateEnabled = false
	require.Error(t, err)
	logs := LOG_DB
	LOG_DB = nil
	_, err = reviewRegistrations(ctx, now, 0, 100, false, 0)
	LOG_DB = logs
	require.Error(t, err)
	st, err := GetActiveUserStatus(ctx, 53)
	require.NoError(t, err)
	require.Equal(t, common.UserStatusEnabled, st)
}

func TestXingaiVerifiedSafePosting(t *testing.T) {
	now := verifiedFixture(t)
	ctx := context.Background()
	require.False(t, VerifiedSiteBound())
	_, err := ReviewRegistrations(ctx, now, 0, 1, false)
	require.Error(t, err)
	require.NoError(t, DB.AutoMigrate(&Checkin{}, &Token{}))
	t.Cleanup(func() {
		DB.Where("user_id=?", 64).Delete(&Checkin{})
		DB.Unscoped().Where("user_id=?", 64).Delete(&Token{})
	})
	for id := 60; id <= 65; id++ {
		proofUser(t, id, now, 49999)
	}
	require.NoError(t, DB.Create(&TopUp{UserId: 60, TradeNo: "timeout", Status: common.TopUpStatusFailed, PaymentProvider: "waffo"}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: 61, TradeNo: "local-expired", Status: common.TopUpStatusExpired, PaymentProvider: PaymentProviderEpay}).Error)
	require.NoError(t, DB.Model(&User{}).Where("id=62").Update("status", common.UserStatusDisabled).Error)
	done, e := BeginVerifiedBilling(62)
	require.NoError(t, e)
	require.NotNil(t, done)
	done()
	b, e := reviewRegistrations(ctx, now, 0, 200, false, now.Unix()-259200)
	require.NoError(t, e)
	require.Empty(t, b.Suspensions)
	tok := &Token{UserId: 64, Key: "fixture-64", RemainQuota: 123}
	require.NoError(t, DB.Create(tok).Error)
	require.NoError(t, DecreaseTokenQuota(tok.Id, tok.Key, 4))
	require.NoError(t, DB.Delete(tok).Error)
	require.ErrorIs(t, IncreaseTokenQuota(tok.Id, tok.Key, 4), gorm.ErrRecordNotFound)
	require.ErrorIs(t, DecreaseTokenQuota(tok.Id, tok.Key, 1), gorm.ErrRecordNotFound)
	_, e = userCheckinWithTransaction(&Checkin{UserId: 64, CheckinDate: "2026-01-01", QuotaAwarded: 1}, 64, 1)
	require.NoError(t, e)
	require.Equal(t, []int{63, 65}, verifiedBatch(t, now, false).Suspensions)
	_, e = userCheckinWithTransaction(&Checkin{UserId: 63, CheckinDate: "2026-01-01", QuotaAwarded: 1}, 63, 1)
	require.Error(t, e)
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error { return createInvitationSettlementWithTx(tx, 63, 62, 1, 1) }))
	var u User
	require.NoError(t, DB.Take(&u, 63).Error)
	require.Equal(t, 49999, u.Quota)
	require.Equal(t, common.UserStatusDisabled, u.Status)
}

func TestXingaiVerifiedAsyncDispatch(t *testing.T) {
	now := verifiedFixture(t)
	for id := 71; id <= 73; id++ {
		proofUser(t, id, now, 49999)
	}
	require.NoError(t, HoldVerifiedDispatch(71))
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: 73, TradeNo: "first", Status: common.TopUpStatusPending, PaymentProvider: PaymentProviderStripe}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{UserId: 73, TradeNo: "second", Status: common.TopUpStatusPending, PaymentProvider: PaymentProviderStripe}).Error)
	require.Equal(t, []int{72}, verifiedBatch(t, now, false).Suspensions)
	require.Error(t, HoldVerifiedDispatch(72))
	require.ErrorIs(t, ReserveWalletForBilling(72, 1), ErrWalletReservation)
	require.NoError(t, ReserveWalletForBilling(71, 49999))
	require.ErrorIs(t, ReserveWalletForBilling(71, 1), ErrWalletReservation)
	q, e := GetUserQuota(71, false)
	require.NoError(t, e)
	require.Zero(t, q)
	q, e = GetUserQuota(72, false)
	require.NoError(t, e)
	require.Equal(t, 49999, q)
	require.NoError(t, DB.Model(&SubscriptionOrder{}).Where("trade_no=?", "first").Update("status", common.TopUpStatusSuccess).Error)
	require.Empty(t, verifiedBatch(t, now.Add(100*time.Hour), false).Suspensions)
}
