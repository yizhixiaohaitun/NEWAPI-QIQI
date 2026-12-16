package model

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"sync"
	"time"
)

// This release belongs to exactly one PostgreSQL installation, database and site configuration.
// A copy restored into a different cluster, a missing privilege or changed setting is not a match.
var verifiedAnchor = "1ddd9630b6423d6ff2ffb30b867c75ab3a89bbd8bedbf9f1bd7762fcfc41f192"

const verifiedAnchorSQL = `encode(sha256(convert_to(concat_ws('|','verified-010',current_database(),(pg_control_system()).system_identifier,(SELECT oid FROM pg_database WHERE datname=current_database()),(SELECT value FROM options WHERE key='ServerAddress')),'UTF8')),'hex')`

func VerifiedSiteBound() bool {
	if DB == nil || !common.UsingMainDatabase(common.DatabaseTypePostgreSQL) || !VerifiedRegistrationReview() {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var matches bool
	return DB.WithContext(ctx).Raw("SELECT "+verifiedAnchorSQL+" = ?", verifiedAnchor).Scan(&matches).Error == nil && matches
}

// Do not trust a receipt across a restart, a writer change, or a missed observation window.
// This is a lower bound on evidence coverage, never a replacement registration date.
var reviewEpoch struct {
	sync.Mutex
	since, last int64
}

func checkVerifiedWriter(tx *gorm.DB, now int64) (int64, error) {
	reviewEpoch.Lock()
	defer reviewEpoch.Unlock()
	var ok bool
	if tx != nil && common.UsingMainDatabase(common.DatabaseTypePostgreSQL) && common.IsMasterNode && common.StartTime > 0 && now >= common.StartTime && common.Version != "" {
		err := tx.Raw(`SELECT `+verifiedAnchorSQL+` = ? AND NOT pg_is_in_recovery() AND inet_client_addr() IS NOT NULL
 AND abs(extract(epoch FROM clock_timestamp()) - ?) < 5
 AND NOT EXISTS (SELECT 1 FROM pg_stat_activity WHERE datname=current_database() AND usename=current_user AND backend_type='client backend' AND client_addr IS DISTINCT FROM inet_client_addr())
 AND (SELECT count(*)=1 AND count(*) FILTER (WHERE started_at=? AND info::jsonb->'runtime'->>'version'=? AND last_seen_at BETWEEN ? AND ?)=1 FROM system_instances WHERE last_seen_at >= ?)`, verifiedAnchor, now, common.StartTime, common.Version, now-65, now+5, now-120).Scan(&ok).Error
		ok = ok && err == nil
	}
	if !ok {
		reviewEpoch.since, reviewEpoch.last = 0, 0
		return 0, errors.New("verified review held: cannot attest to a single current writer")
	}
	if reviewEpoch.since == 0 || now < reviewEpoch.last || now-reviewEpoch.last > 110 || reviewEpoch.since < common.StartTime {
		reviewEpoch.since = now
	}
	reviewEpoch.last = now
	return reviewEpoch.since, nil
}
