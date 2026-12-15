package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

func lockPayableUser(tx *gorm.DB, id int) error {
	var user User
	if err := lockForUpdate(tx).Select("id", "status", "account_qualified_at").Take(&user, id).Error; err != nil {
		return err
	}
	if RegistrationReviewEnabled() && user.Status == common.UserStatusDisabled && user.AccountQualifiedAt == reviewSuspended {
		return errors.New("account requires reactivation before payment")
	}
	return nil
}

// createPayableOrder serializes order creation with automatic account closure.
// The closure worker locks the same user row before deleting, then rechecks
// pending orders, so a newly started payment cannot race into a deleted user.
func createPayableOrder(userID int, order any) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockPayableUser(tx, userID); err != nil {
			return err
		}
		return tx.Create(order).Error
	})
}
