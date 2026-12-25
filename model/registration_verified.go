package model

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"sync"
)

const (
	VerifiedRegistrationPolicy       = "xingai-verified010"
	verifiedUnit                     = 500000
	verifiedThreshold                = verifiedUnit / 10
	reviewRestored             int64 = -3
	// Only minted at ordinary self-registration. No historical backfill.
	// Each open wallet operation decrements this durable proof by one;
	// a missing receipt (including a crash) can never age out.
	verifiedReady int64 = -10
)

func VerifiedRegistrationReview() bool { return RegistrationPolicy == VerifiedRegistrationPolicy }

// Protect even when the subscription or redemption is archived afterwards.
func protectRegistrationTx(tx *gorm.DB, id int) error {
	q := tx.Model(&User{}).Where("id = ?", id)
	if VerifiedRegistrationReview() {
		q = q.Where("(account_qualified_at <= ? OR account_qualified_at = ?)", verifiedReady, reviewPending)
	} else {
		q = q.Where("account_qualified_at = ?", reviewPending)
	}
	return q.Update("account_qualified_at", tx.NowFunc().Unix()).Error
}

// A wallet session must obtain a durable hold before touching tokens or funds.
// The compare-and-swap serializes with suspension and concurrent settlements.
// A closed, paid or manually restored account can never be enrolled by a callback.
func BeginVerifiedBilling(id int) (func(), error) {
	if !VerifiedRegistrationReview() {
		return nil, nil
	}
	var state User
	if err := DB.Select("id", "status", "account_qualified_at").Take(&state, id).Error; err != nil {
		return nil, err
	}
	if state.Status == common.UserStatusDisabled && state.AccountQualifiedAt == reviewSuspended {
		return nil, errors.New("billing account is not enabled")
	}
	if state.AccountQualifiedAt > verifiedReady {
		return nil, nil
	}
	result := DB.Model(&User{}).Where("id = ? AND account_qualified_at <= ?", id, verifiedReady).UpdateColumn("account_qualified_at", gorm.Expr("account_qualified_at - 1"))
	if result.Error != nil {
		return nil, result.Error
	}
	if result.RowsAffected != 1 {
		if err := DB.Select("status", "account_qualified_at").Take(&state, id).Error; err != nil {
			return nil, err
		}
		if state.Status == common.UserStatusEnabled && (state.AccountQualifiedAt > 0 || state.AccountQualifiedAt == reviewRestored) {
			return nil, nil
		}
		return nil, errors.New("billing account state changed")
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			if common.BatchUpdateEnabled {
				return
			}
			if err := DB.Model(&User{}).Where("id = ? AND account_qualified_at < ?", id, verifiedReady).UpdateColumn("account_qualified_at", gorm.Expr("account_qualified_at + 1")).Error; err != nil {
				common.SysError("registration review held: could not commit a settlement receipt")
			}
		})
	}, nil
}

// A terminal task status is not itself a refund receipt. Ambiguous work stays held.
func verifiedHistory(tx *gorm.DB, u *User, now int64) (int64, error) {
	for _, source := range []any{&SubscriptionPreConsumeRecord{}, &Task{}, &Midjourney{}} {
		var found int
		if err := tx.Unscoped().Model(source).Where("user_id = ?", u.Id).Limit(1).Select("1").Scan(&found).Error; err != nil {
			return 0, err
		}
		if found != 0 {
			if _, ok := source.(*SubscriptionPreConsumeRecord); ok {
				return now, nil
			}
			return reviewPending, nil
		}
	}
	var pending int
	if err := tx.Model(&InvitationSettlement{}).Where("(inviter_id = ? OR invitee_id = ?) AND (status IS NULL OR status <> ? OR settled_at IS NULL OR settled_at <= 0)", u.Id, u.Id, InvitationSettlementStatusSettled).Limit(1).Select("1").Scan(&pending).Error; err != nil {
		return 0, err
	}
	if pending != 0 {
		return reviewPending, nil
	}
	if u.InviterId > 0 {
		var linked int
		if err := tx.Model(&InvitationSettlement{}).Where("invitee_id = ? AND inviter_id = ?", u.Id, u.InviterId).Limit(1).Select("1").Scan(&linked).Error; err != nil {
			return 0, err
		}
		if linked == 0 {
			return reviewPending, nil
		}
	}
	return 0, nil
}

// A remote task can be accepted before its row or eventual wallet debit exists.
// Enter a durable hold before dispatch; we have no final task refund receipt.
// This is not a second debit or a change to the upstream payment contract.
func HoldVerifiedDispatch(id int) error {
	if !VerifiedRegistrationReview() {
		return nil
	}
	_, err := BeginVerifiedBilling(id)
	return err
}

var ErrWalletReservation = errors.New("wallet no longer eligible for the requested reservation")

// Reserve only at admission. A committed task's settlement/refund still goes through
// the original adjustment functions, even after a manual status change.
func ReserveWalletForBilling(id, amount int) error {
	if !VerifiedRegistrationReview() {
		return DecreaseUserQuota(id, amount, false)
	}
	return ReserveWalletImmediate(id, amount)
}

// ReserveWalletImmediate checks and debits the same DB balance atomically.
// A growing voice hold cannot wait for a batch flush, even outside verified mode.
func ReserveWalletImmediate(id, amount int) error {
	if amount <= 0 {
		return ErrWalletReservation
	}
	result := DB.Model(&User{}).Where("id=? AND status=? AND quota >= ?", id, common.UserStatusEnabled, amount).UpdateColumn("quota", gorm.Expr("quota - ?", amount))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrWalletReservation
	}
	if common.RedisEnabled {
		if err := cacheDecrUserQuota(id, int64(amount)); err != nil {
			common.SysError("wallet reservation committed; cache refresh pending")
		}
	}
	return nil
}
