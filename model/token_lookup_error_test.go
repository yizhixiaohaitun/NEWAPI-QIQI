package model

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTokenLookupRedisFailureFallsBackToDatabase(t *testing.T) {
	oldDB, oldRedis, oldRDB, oldKeyCol := DB, common.RedisEnabled, common.RDB, commonKeyCol
	t.Cleanup(func() { DB = oldDB; common.RedisEnabled = oldRedis; common.RDB = oldRDB; commonKeyCol = oldKeyCol })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Token{}))
	DB = db
	commonKeyCol = "`key`"
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	require.NoError(t, listener.Close())
	common.RDB = redis.NewClient(&redis.Options{Addr: addr, MaxRetries: -1, DialTimeout: 50 * time.Millisecond, ReadTimeout: 50 * time.Millisecond, WriteTimeout: 50 * time.Millisecond})
	t.Cleanup(func() { _ = common.RDB.Close() })
	common.RedisEnabled = true
	// Real connection refusal falls back to the database. Missing/failed rows never enqueue cache writes.
	_, err = ValidateUserToken("test-owned-absent")
	assert.ErrorIs(t, err, ErrTokenInvalid)
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:db-failed", func(tx *gorm.DB) { tx.AddError(context.DeadlineExceeded) }))
	_, err = ValidateUserToken("test-owned-absent")
	assert.ErrorIs(t, err, ErrDatabase)
	assert.NotErrorIs(t, err, ErrTokenInvalid)
}
