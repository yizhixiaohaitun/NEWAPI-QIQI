package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A version-3 Redis hash was valid on both production baselines. It can have a
// first-byte timeout but no Routing, even when the new value is already in SQL.
func TestTokenRoutingUpgradeFromProductionCache(t *testing.T) {
	db, client, token, cacheKey := requestCompatibilityCacheFixture(t)
	const route = `{"mode":"auto","strategy":"price","excluded_groups":["backup"]}`
	token.Routing = route
	token.FirstByteTimeout = common.GetPointer(12)
	require.NoError(t, db.Model(token).Updates(map[string]any{"routing": route, "first_byte_timeout": 12}).Error)
	require.NoError(t, cacheSetToken(*token))
	ctx := context.Background()
	require.NoError(t, client.HSet(ctx, cacheKey, "CacheVersion", "3").Err())
	require.NoError(t, client.HDel(ctx, cacheKey, "Routing").Err())
	queries := 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:routing-upgrade", func(*gorm.DB) { queries++ }))
	for i := 0; i < 2; i++ {
		loaded, err := GetTokenByKey(token.Key, false)
		require.NoError(t, err)
		require.Equal(t, route, loaded.Routing)
		require.Equal(t, token.FirstByteTimeout, loaded.FirstByteTimeout)
		require.Equal(t, 1, queries)
	}
}

func TestTokenRoutingUpgradePreservesExistingTokens(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	// Construct the prior shape and seed an ordinary key before adding routing.
	require.NoError(t, db.AutoMigrate(&Token{}))
	require.NoError(t, db.Exec("ALTER TABLE tokens DROP COLUMN routing").Error)
	require.NoError(t, db.Exec("INSERT INTO tokens (user_id, key, name, `group`, first_byte_timeout, remain_quota) VALUES (?, ?, ?, ?, ?, ?)", 81, "local-migration-key", "existing", "team", 12, 420).Error)
	const route = `{"mode":"auto","strategy":"latency"}`
	for i := 0; i < 2; i++ {
		require.NoError(t, db.AutoMigrate(&Token{}))
		var loaded Token
		require.NoError(t, db.Where("user_id = ?", 81).First(&loaded).Error)
		require.Equal(t, "existing", loaded.Name)
		require.Equal(t, "team", loaded.Group)
		require.Equal(t, 420, loaded.RemainQuota)
		require.Equal(t, common.GetPointer(12), loaded.FirstByteTimeout)
		if i == 0 {
			require.Empty(t, loaded.Routing)
			require.NoError(t, db.Model(&loaded).UpdateColumn("routing", route).Error)
		} else {
			require.Equal(t, route, loaded.Routing)
		}
	}
}
