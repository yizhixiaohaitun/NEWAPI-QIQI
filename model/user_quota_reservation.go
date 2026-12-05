package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrInsufficientWalletQuota = errors.New("钱包剩余额度不足")

// WalletQuotaForReservation reads the authoritative starting balance without
// writing a potentially stale snapshot back over newer Redis quota updates.
func WalletQuotaForReservation(userID int) (int, error) {
	var user User
	err := DB.Select("quota").Take(&user, userID).Error
	return user.Quota, err
}

// ReserveUserQuota reserves spendable wallet quota before an upstream call.
// Compare and debit in a single SQL write, without consulting Redis or deferring
// the reservation to the batch updater. A debit cannot qualify an account for
// the top-up threshold, so this path does not need the balance credit hook.
func ReserveUserQuota(userID, amount int) error {
	if amount < 0 {
		return fmt.Errorf("wallet reservation amount cannot be negative: %d", amount)
	}
	if amount == 0 {
		return nil
	}
	write := DB.Model(&User{}).Where("id = ? AND quota >= ?", userID, amount).
		UpdateColumn("quota", gorm.Expr("quota - ?", amount))
	if write.Error != nil {
		return write.Error
	}
	if write.RowsAffected == 0 {
		return ErrInsufficientWalletQuota
	}
	invalidateWalletQuotaCache(userID)
	return nil
}

func invalidateWalletQuotaCache(userID int) {
	// Do not add a delta to a cache fill that may already include this write.
	if err := invalidateUserCache(userID); err != nil {
		common.SysLog("failed to invalidate wallet quota cache: " + err.Error())
	}
}
