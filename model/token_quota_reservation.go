package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrInsufficientTokenQuota = errors.New("API Key 剩余额度不足")

// ReserveTokenQuota checks the current row and records the debit in one write.
// The unlimited flag is read by SQL rather than trusted from a cached token.
func ReserveTokenQuota(id int, key string, amount int) error {
	if amount < 0 {
		return fmt.Errorf("token reservation amount cannot be negative: %d", amount)
	}
	if amount == 0 {
		return nil
	}
	result := DB.Model(&Token{}).Where("id = ? AND (unlimited_quota = ? OR remain_quota >= ?)", id, true, amount).
		UpdateColumns(map[string]any{
			"remain_quota":  gorm.Expr("remain_quota - ?", amount),
			"used_quota":    gorm.Expr("used_quota + ?", amount),
			"accessed_time": common.GetTimestamp(),
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrInsufficientTokenQuota
	}
	invalidateTokenQuotaCache(key)
	return nil
}

// AdjustTokenReservation persists settlement deltas and refunds synchronously.
// Positive values credit the token; negative values account for actual usage.
// Unlike a pre-dispatch reservation, a debit here represents already incurred usage.
func AdjustTokenReservation(id int, key string, delta int) error {
	if delta == 0 {
		return nil
	}
	result := DB.Model(&Token{}).Where("id = ?", id).UpdateColumns(map[string]any{
		"remain_quota":  gorm.Expr("remain_quota + ?", delta),
		"used_quota":    gorm.Expr("used_quota - ?", delta),
		"accessed_time": common.GetTimestamp(),
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	invalidateTokenQuotaCache(key)
	return nil
}

func invalidateTokenQuotaCache(key string) {
	if !common.RedisEnabled {
		return
	}
	// Evict rather than applying a delta to a cache fill that may already
	// contain the just-committed SQL change. Wait out local read-through fills.
	tokenCacheMu.Lock()
	defer tokenCacheMu.Unlock()
	if err := cacheDeleteToken(key); err != nil {
		common.SysLog("failed to invalidate token quota cache: " + err.Error())
	}
}
