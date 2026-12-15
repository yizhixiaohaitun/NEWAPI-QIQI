package model

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Opt in only in the designated release image. Never derive policy from a Host header.
var RegistrationPolicy = "legacy"

func SpendReviewEnabled() bool { return RegistrationPolicy == "spend72" }

// Zero is reserved for legacy balance review. Negative values cannot collide
// with registration timestamps or be deleted by the legacy worker on rollback.
const (
	reviewPending   int64 = -1
	reviewSuspended int64 = -2 // terminal, including after a manual re-enable
)

type RegistrationBatch struct {
	NextID             int
	Suspensions        []int
	Retained, Deferred int
}

func registrationsDue(tx *gorm.DB, now time.Time) *gorm.DB {
	return tx.Model(&User{}).
		Where("account_review_tracked = ? AND account_qualified_at = ? AND created_by_admin = ?", true, reviewPending, false).
		Where("role = ? AND status = ? AND created_at > 0 AND created_at <= ?", common.RoleCommonUser, common.UserStatusEnabled, now.Add(-accountReviewWindow).Unix())
}

// Use a bounded keyset scan: pending payments must not starve later registrations.
func ReviewRegistrations(ctx context.Context, now time.Time, after, limit int, preview bool) (RegistrationBatch, error) {
	var out RegistrationBatch
	if !SpendReviewEnabled() || limit <= 0 {
		return out, nil
	}
	if !common.LogConsumeEnabled || LOG_DB != DB || !(common.QuotaPerUnit > 0) || math.IsInf(common.QuotaPerUnit, 0) {
		return out, errors.New("registration review held: no reliable local consumption ledger or dollar conversion")
	}
	db := DB.WithContext(ctx)
	var ids []int
	if err := registrationsDue(db, now).Where("id > ?", after).Order("id").Limit(limit).Pluck("id", &ids).Error; err != nil {
		return out, err
	}
	for _, id := range ids {
		var decision int64
		err := db.Transaction(func(tx *gorm.DB) error {
			var user User
			q := registrationsDue(tx, now).Select("id", "created_at", "used_quota", "request_count")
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
			decision, err = registrationDecision(tx, &user, now.Unix())
			if err != nil || decision == reviewPending || preview {
				return err
			}
			fields := map[string]any{"account_qualified_at": decision}
			if decision == reviewSuspended {
				fields["status"] = common.UserStatusDisabled
			}
			result := registrationsDue(tx, now).Where("id = ?", id).Updates(fields)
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
func registrationDecision(tx *gorm.DB, user *User, now int64) (int64, error) {
	var subscriptions int64
	if err := tx.Model(&UserSubscription{}).Where("user_id = ?", user.Id).Count(&subscriptions).Error; err != nil {
		return 0, err
	}
	if subscriptions > 0 {
		return now, nil
	}
	unresolved := false
	for _, source := range []any{&TopUp{}, &SubscriptionOrder{}} {
		var states []struct{ Status string }
		if err := tx.Model(source).Select("DISTINCT COALESCE(status,'') AS status").Where("user_id = ?", user.Id).Scan(&states).Error; err != nil {
			return 0, err
		}
		for _, row := range states {
			switch row.Status {
			case common.TopUpStatusSuccess:
				return now, nil
			case common.TopUpStatusExpired, common.TopUpStatusFailed:
			default:
				unresolved = true
			}
		}
	}
	if unresolved {
		return reviewPending, nil
	}
	end := user.CreatedAt + int64(accountReviewWindow/time.Second)
	// Unfinished asynchronous tasks and payment callbacks are not a negative
	// finding. The next batch will re-evaluate them under the same lock.
	var pending int64
	if err := tx.Model(&Task{}).Where("user_id = ? AND created_at < ? AND (status IS NULL OR status NOT IN ?)", user.Id, end, []TaskStatus{TaskStatusSuccess, TaskStatusFailure}).Limit(1).Select("1").Scan(&pending).Error; err != nil {
		return 0, err
	}
	if pending != 0 {
		return reviewPending, nil
	}
	// Counters are lifetime integrity checks, never the amount being reviewed.
	var usage struct{ Charged, Total, Calls, Paid, Invalid, Refunds int64 }
	err := tx.Model(&Log{}).Where("user_id = ? AND type IN ?", user.Id, []int{LogTypeConsume, LogTypeRefund, LogTypeTopup}).Select(`
 COALESCE(SUM(CASE WHEN type = ? AND created_at >= ? AND created_at < ? THEN quota ELSE 0 END),0) AS charged,
 COALESCE(SUM(CASE WHEN type = ? THEN quota ELSE 0 END),0) AS total,
 COUNT(CASE WHEN type = ? THEN 1 END) AS calls,
 COUNT(CASE WHEN type = ? THEN 1 END) AS paid,
 COUNT(CASE WHEN type = ? THEN 1 END) AS refunds,
 COUNT(CASE WHEN quota IS NULL OR quota < 0 OR created_at IS NULL OR created_at < ? OR created_at > ? THEN 1 END) AS invalid`,
		LogTypeConsume, user.CreatedAt, end, LogTypeConsume, LogTypeConsume, LogTypeTopup, LogTypeRefund, user.CreatedAt, now).Scan(&usage).Error
	if err != nil {
		return 0, err
	}
	if usage.Paid > 0 {
		return now, nil
	}
	if usage.Invalid != 0 || user.UsedQuota < 0 || user.RequestCount < 0 || int64(user.RequestCount) > usage.Calls || usage.Refunds > 256 {
		return reviewPending, nil
	}
	var refunded, alreadyNet int64
	if usage.Refunds > 0 {
		var refunds []Log
		if err := tx.Select("created_at", "quota", "other").Where("user_id = ? AND type = ?", user.Id, LogTypeRefund).Limit(257).Find(&refunds).Error; err != nil {
			return 0, err
		}
		if int64(len(refunds)) != usage.Refunds {
			return reviewPending, nil
		}
		for _, row := range refunds {
			// Zero-reply consumes were already persisted at zero. Their refund is
			// audit-only; gross usage counters can still include the original debit.
			var meta struct {
				ZeroReply bool `json:"zero_reply_auto_refund"`
				Amount    int  `json:"refund_quota"`
			}
			if row.Other != "" && common.UnmarshalJsonStr(row.Other, &meta) != nil {
				return reviewPending, nil
			}
			amount := int64(row.Quota)
			if amount < 0 || amount > math.MaxInt32 || row.CreatedAt < user.CreatedAt || row.CreatedAt > now {
				return reviewPending, nil
			}
			if meta.ZeroReply {
				if meta.Amount != row.Quota {
					return reviewPending, nil
				}
				alreadyNet += amount
			} else if row.CreatedAt < end {
				refunded += amount
			}
		}
	}
	if int64(user.UsedQuota)-alreadyNet > usage.Total || refunded > usage.Charged {
		return reviewPending, nil
	}
	if float64(usage.Charged-refunded) > common.QuotaPerUnit {
		return now, nil
	}
	return reviewSuspended, nil
}
