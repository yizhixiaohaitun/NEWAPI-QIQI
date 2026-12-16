package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// GuardWallet is read only for repeat or linked candidates, at pricing time.
// Return the balance too so a recovered wallet needs no second balance read.
type GuardWallet struct {
	Status int
	Quota  int
	Empty  bool
}

func ReadGuardWallet(ctx context.Context, id int) (GuardWallet, error) {
	var row GuardWallet
	db := DB.WithContext(ctx)
	terminalUnpaid := []string{common.TopUpStatusFailed, common.TopUpStatusExpired}
	cash := db.Model(&TopUp{}).Select("1").Where("user_id = ? AND (status IS NULL OR status NOT IN ?)", id, terminalUnpaid)
	orders := db.Model(&SubscriptionOrder{}).Select("1").Where("user_id = ? AND (status IS NULL OR status NOT IN ?)", id, terminalUnpaid)
	subs := db.Model(&UserSubscription{}).Select("1").Where("user_id = ?", id)
	err := db.Model(&User{}).Select(`status, quota, CASE WHEN role = ? AND created_by_admin = ? AND (account_qualified_at IN (-1, 0) OR account_qualified_at <= -10) AND quota = 0
 AND NOT EXISTS (?) AND NOT EXISTS (?) AND NOT EXISTS (?) THEN 1 ELSE 0 END AS empty`, common.RoleCommonUser, false, cash, orders, subs).Where("id = ?", id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return GuardWallet{Status: common.UserStatusDisabled}, nil
	}
	return row, err
}
