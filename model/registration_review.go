package model

import (
	"context"
	"errors"
	"math"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Opt in only in the designated release image. Never derive policy from a Host header.
var RegistrationPolicy = "legacy"

func RegistrationReviewEnabled() bool {
	// An older build command must never send tracked users to the legacy deletion worker.
	return VerifiedRegistrationReview() || RegistrationPolicy == "total72" || RegistrationPolicy == "spend72"
}

// Wallet reservations change remaining quota before usage is posted. On this
// single-instance deployment, count overlapping relays and their async refunds
// so the worker will retry instead of making a terminal decision mid-settlement.
var activeBilling = struct {
	sync.Mutex
	users map[int]int
}{users: make(map[int]int)}

func HoldRegistrationReview(userID int) func() {
	if !RegistrationReviewEnabled() || userID <= 0 {
		return func() {}
	}
	activeBilling.Lock()
	activeBilling.users[userID]++
	activeBilling.Unlock()
	return func() {
		activeBilling.Lock()
		defer activeBilling.Unlock()
		if activeBilling.users[userID] <= 1 {
			delete(activeBilling.users, userID)
		} else {
			activeBilling.users[userID]--
		}
	}
}

// Zero is reserved for legacy balance review. Negative values cannot collide
// with registration timestamps or be deleted by the legacy worker on rollback.
const (
	reviewPending   int64 = -1
	reviewSuspended int64 = -2 // terminal, including after a manual re-enable
)

type RegistrationBatch struct {
	VerifiedSince      int64
	NextID             int
	Suspensions        []int
	Retained, Deferred int
}

func registrationsDue(tx *gorm.DB, now time.Time, since int64) *gorm.DB {
	pending := reviewPending
	if VerifiedRegistrationReview() {
		pending = verifiedReady
		tx = tx.Where("created_at > ?", since)
	}
	return tx.Model(&User{}).
		Where("account_review_tracked = ? AND account_qualified_at = ? AND created_by_admin = ?", true, pending, false).
		Where("role = ? AND status = ? AND created_at > 0 AND created_at <= ?", common.RoleCommonUser, common.UserStatusEnabled, now.Add(-accountReviewWindow).Unix())
}

// Use a bounded keyset scan: pending payments must not starve later registrations.
func ReviewRegistrations(ctx context.Context, now time.Time, after, limit int, preview bool) (RegistrationBatch, error) {
	since := int64(0)
	if VerifiedRegistrationReview() {
		if DB == nil {
			return RegistrationBatch{}, errors.New("verified review held: no database")
		}
		var err error
		since, err = checkVerifiedWriter(DB.WithContext(ctx), now.Unix())
		if err != nil {
			return RegistrationBatch{}, err
		}
	}
	return reviewRegistrations(ctx, now, after, limit, preview, since)
}

func reviewRegistrations(ctx context.Context, now time.Time, after, limit int, preview bool, since int64) (RegistrationBatch, error) {
	var out RegistrationBatch
	out.VerifiedSince = since
	if !RegistrationReviewEnabled() || limit <= 0 {
		return out, nil
	}
	common.OptionMapRWMutex.RLock()
	unit := common.QuotaPerUnit
	common.OptionMapRWMutex.RUnlock()
	if DB == nil || LOG_DB != DB || !(unit > 0) || math.IsInf(unit, 0) {
		return out, errors.New("registration review held: no reliable local payment audit or dollar conversion")
	}
	if VerifiedRegistrationReview() && (unit != verifiedUnit || common.BatchUpdateEnabled || after < 0 || limit > 200 || now.Unix() <= 0) {
		return out, errors.New("verified review held: unexpected accounting settings or page bounds")
	}
	db := DB.WithContext(ctx)
	var ids []int
	if err := registrationsDue(db, now, since).Where("id > ?", after).Order("id").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return out, err
	}
	// One bounded result set per page, not a full redemption scan per user.
	// Live redemptions serialize against the user lock and stamp protection in the same transaction.
	redeemed := map[int]bool{}
	if VerifiedRegistrationReview() && len(ids) > 0 {
		var used []int
		if err := db.Unscoped().Model(&Redemption{}).Distinct("used_user_id").Where("used_user_id IN ?", ids).Pluck("used_user_id", &used).Error; err != nil {
			return out, err
		}
		for _, id := range used {
			redeemed[id] = true
		}
	}
	for _, id := range ids {
		var decision int64
		err := db.Transaction(func(tx *gorm.DB) error {
			var user User
			q := registrationsDue(tx, now, since).
				Where("quota IS NOT NULL AND used_quota IS NOT NULL").
				Select("id", "quota", "used_quota")
			if VerifiedRegistrationReview() {
				q = q.Where("inviter_id >= 0 AND aff_quota = 0 AND request_count >= 0").Select("id", "quota", "used_quota", "inviter_id")
			}
			if !preview {
				q = lockForUpdate(q)
			}
			err := q.Take(&user, id).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			if redeemed[id] {
				decision = now.Unix()
			} else {
				decision, err = registrationDecision(tx, &user, now.Unix(), unit)
			}
			if err != nil || decision == reviewPending || preview {
				return err
			}
			fields := map[string]any{"account_qualified_at": decision}
			if decision == reviewSuspended {
				if VerifiedRegistrationReview() {
					common.OptionMapRWMutex.RLock()
					defer common.OptionMapRWMutex.RUnlock()
					if common.QuotaPerUnit != verifiedUnit || common.BatchUpdateEnabled || DB != LOG_DB {
						return errors.New("verified review held: settings changed")
					}
				}
				if since > 0 {
					active, err := checkVerifiedWriter(tx, time.Now().Unix())
					if err != nil || active != since {
						return errors.New("verified review held: writer changed during page")
					}
				}
				fields["status"] = common.UserStatusDisabled
			}
			target := registrationsDue(tx, now, since).Where("id = ?", id)
			if VerifiedRegistrationReview() {
				target = target.Where("quota = ? AND used_quota = ? AND aff_quota = 0 AND inviter_id = ? AND request_count >= 0", user.Quota, user.UsedQuota, user.InviterId)
			}
			result := target.Updates(fields)
			if result.RowsAffected != 1 {
				decision = 0
			}
			return result.Error
		})
		if err != nil {
			return out, err
		}
		out.NextID = id
		switch decision {
		case reviewSuspended:
			out.Suspensions = append(out.Suspensions, id)
			if !preview {
				if err := invalidateUserCache(id); err != nil {
					common.SysError("registration review cache invalidation: " + err.Error())
				}
			}
		case reviewPending:
			out.Deferred++
		case 0:
		default:
			out.Retained++
		}
	}
	if len(ids) < limit {
		out.NextID = 0
	}
	return out, nil
}

// Serialized against payable order creation and subscription grants by the user lock.
// Paid accounts stay even if their provider did not populate a completion timestamp.
func registrationDecision(tx *gorm.DB, user *User, now int64, unit float64) (int64, error) {
	if user.UsedQuota < 0 || user.UsedQuota > math.MaxInt32 || user.Quota < math.MinInt32 || user.Quota > math.MaxInt32 {
		return reviewPending, nil
	}
	if VerifiedRegistrationReview() {
		// Debt or an incomplete posting is not proof of a low original grant.
		if user.Quota < 0 {
			return reviewPending, nil
		}
		if int64(user.UsedQuota)+int64(user.Quota) >= verifiedThreshold {
			return now, nil
		}
		if decision, err := verifiedHistory(tx, user, now); err != nil || decision != 0 {
			return decision, err
		}
	}
	var subscriptions int64
	if err := tx.Model(&UserSubscription{}).Where("user_id = ?", user.Id).Count(&subscriptions).Error; err != nil {
		return 0, err
	}
	if subscriptions > 0 {
		return now, nil
	}
	unresolved := false
	for _, source := range []any{&TopUp{}, &SubscriptionOrder{}} {
		var states []struct{ Status, PaymentProvider string }
		fields := "DISTINCT COALESCE(status,'') AS status"
		if VerifiedRegistrationReview() {
			fields += ", COALESCE(payment_provider,'') AS payment_provider"
		}
		if err := tx.Model(source).Select(fields).Where("user_id = ?", user.Id).Scan(&states).Error; err != nil {
			return 0, err
		}
		for _, row := range states {
			switch row.Status {
			case common.TopUpStatusSuccess:
				return now, nil
			case common.TopUpStatusExpired, common.TopUpStatusFailed:
				// A timeout, local failure, or unconfirmed expiry is not proof of nonpayment.
				// Only the signed Stripe expiry callback supplies this terminal state.
				if VerifiedRegistrationReview() && (row.Status != common.TopUpStatusExpired || row.PaymentProvider != PaymentProviderStripe) {
					unresolved = true
				}
			default:
				unresolved = true
			}
		}
	}
	if unresolved {
		return reviewPending, nil
	}
	// Unfinished asynchronous tasks and payment callbacks are not a negative
	// finding. The next batch will re-evaluate them under the same lock.
	var pending int64
	if err := tx.Model(&Task{}).Where("user_id = ? AND (status IS NULL OR status NOT IN ?)", user.Id, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).Limit(1).Select("1").Scan(&pending).Error; err != nil {
		return 0, err
	}
	if pending != 0 {
		return reviewPending, nil
	}
	if err := tx.Model(&Midjourney{}).Where("user_id = ? AND (progress IS NULL OR progress <> ?)", user.Id, "100%").Limit(1).Select("1").Scan(&pending).Error; err != nil {
		return 0, err
	}
	// Check after reading both task tables: a task can turn terminal while
	// its final credit is still waiting for us to release the user row lock.
	activeBilling.Lock()
	busy := activeBilling.users[user.Id] != 0
	activeBilling.Unlock()
	if pending != 0 || busy {
		return reviewPending, nil
	}
	// Same total as the Users page, in raw quota units. Widen both database
	// integers before adding. No rounding or second deduction for refunds.
	total := int64(user.UsedQuota) + int64(user.Quota)
	if !VerifiedRegistrationReview() && float64(total) > unit {
		return now, nil
	}
	// Preserve independent proof of payment. Consume logs may be disabled
	// or pruned; they do not define either field on the Users page.
	var paid int64
	if err := tx.Model(&Log{}).Where("user_id = ? AND type = ?", user.Id, LogTypeTopup).Limit(1).Select("1").Scan(&paid).Error; err != nil {
		return 0, err
	}
	if paid != 0 {
		return now, nil
	}
	return reviewSuspended, nil
}
