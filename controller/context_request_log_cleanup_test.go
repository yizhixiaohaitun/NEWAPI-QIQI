package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestContextRequestLogCleanupHandlerDisabledAtZeroRetention(t *testing.T) {
	setting := operation_setting.GetQiqiSetting()
	original := *setting
	t.Cleanup(func() { *setting = original })

	setting.ContextRequestLogRetentionDays = 0
	handler := contextRequestLogCleanupHandler{}
	assert.False(t, handler.Enabled())
	assert.Equal(t, model.SystemTaskTypeContextLogCleanup, handler.Type())
	assert.Equal(t, 24*time.Hour, handler.Interval())
}

func TestContextRequestLogCleanupPayloadUsesRetentionThreshold(t *testing.T) {
	setting := operation_setting.GetQiqiSetting()
	original := *setting
	t.Cleanup(func() { *setting = original })

	setting.ContextRequestLogRetentionDays = 30
	handler := contextRequestLogCleanupHandler{}
	before := time.Now().Unix()
	payload := handler.NewPayload().(contextRequestLogCleanupPayload)
	after := time.Now().Unix()

	assert.True(t, handler.Enabled())
	assert.Equal(t, 30, payload.RetentionDays)
	assert.Equal(t, contextRequestLogCleanupBatchSize, payload.BatchSize)
	assert.GreaterOrEqual(t, payload.Cutoff, before-int64(30*24*time.Hour/time.Second))
	assert.LessOrEqual(t, payload.Cutoff, after-int64(30*24*time.Hour/time.Second))
}

func setupContextRequestLogCleanupTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	originalDB, originalLogDB := model.DB, model.LOG_DB
	originalMainType, originalLogType := common.MainDatabaseType(), common.LogDatabaseType()
	originalRedis, originalGinMode := common.RedisEnabled, gin.Mode()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = originalDB, originalLogDB
		common.SetDatabaseTypes(originalMainType, originalLogType)
		common.RedisEnabled = originalRedis
		gin.SetMode(originalGinMode)
	})

	db := openTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ContextRequestLog{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	return db
}

func runContextRequestLogCleanupTestTask(t *testing.T, ctx context.Context, payload contextRequestLogCleanupPayload) *model.SystemTask {
	t.Helper()
	handler := contextRequestLogCleanupHandler{}
	const runnerID = "context-log-cleanup-test"
	pending, err := model.CreateSystemTask(handler.Type(), payload, nil)
	require.NoError(t, err)
	task, claimed, err := model.ClaimSystemTask(pending.ID, pending.Type, runnerID, time.Now().Add(time.Minute).Unix())
	require.NoError(t, err)
	require.True(t, claimed)

	handler.Run(ctx, task, runnerID)

	finished, err := model.GetSystemTaskByTaskID(task.TaskID)
	require.NoError(t, err)
	require.NotNil(t, finished)
	assert.Nil(t, finished.ActiveKey, "the finished task must no longer block scheduling")
	var leases int64
	require.NoError(t, model.DB.Model(&model.SystemTaskLock{}).Where("task_id = ?", task.TaskID).Count(&leases).Error)
	assert.Zero(t, leases, "the finished task must release its lease")
	return finished
}

func TestContextRequestLogCleanupHandlerRunDoesNotCountEveryBatch(t *testing.T) {
	db := setupContextRequestLogCleanupTestDB(t)
	payload := contextRequestLogCleanupPayload{RetentionDays: 30, Cutoff: 1_000, BatchSize: 2}
	require.NoError(t, db.Create(&[]model.ContextRequestLog{
		{RequestId: "old-1", CreatedAt: 100},
		{RequestId: "old-2", CreatedAt: 200},
		{RequestId: "old-3", CreatedAt: 300},
		{RequestId: "old-4", CreatedAt: 400},
		{RequestId: "old-5", CreatedAt: 500},
		{RequestId: "boundary", CreatedAt: payload.Cutoff},
		{RequestId: "new", CreatedAt: payload.Cutoff + 1},
	}).Error)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	require.NoError(t, db.Create(&model.Log{CreatedAt: 100, Content: "ordinary log"}).Error)

	// Simulate a short first delete despite more expired rows being queued:
	// SQLite excludes the paired row deleted by the trigger from RowsAffected.
	require.NoError(t, db.Exec(`CREATE TRIGGER delete_paired_context_log AFTER DELETE ON qiqi_context_request_logs
		WHEN OLD.request_id IN ('old-1', 'old-2')
		BEGIN
			DELETE FROM qiqi_context_request_logs WHERE request_id IN ('old-1', 'old-2') AND id <> OLD.id;
		END`).Error)
	countQueries := 0
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:count-context-log-counts", func(tx *gorm.DB) {
		if tx.Statement.Table == (model.ContextRequestLog{}).TableName() && strings.Contains(strings.ToUpper(tx.Statement.SQL.String()), "COUNT(") {
			countQueries++
		}
	}))

	finished := runContextRequestLogCleanupTestTask(t, t.Context(), payload)
	assert.Equal(t, model.SystemTaskStatusSucceeded, finished.Status)
	assert.Empty(t, finished.Error)
	var result contextRequestLogCleanupResult
	require.NoError(t, common.UnmarshalJsonStr(finished.Result, &result))
	assert.Equal(t, contextRequestLogCleanupResult{DeletedCount: 4, RetentionDays: payload.RetentionDays, Cutoff: payload.Cutoff}, result)
	assert.LessOrEqual(t, countQueries, 1, "cleanup must not count all expired rows for each batch")

	var remaining []string
	require.NoError(t, db.Model(&model.ContextRequestLog{}).Order("created_at").Pluck("request_id", &remaining).Error)
	assert.Equal(t, []string{"boundary", "new"}, remaining)
	var ordinaryLogs int64
	require.NoError(t, db.Model(&model.Log{}).Count(&ordinaryLogs).Error)
	assert.EqualValues(t, 1, ordinaryLogs)
}

func TestContextRequestLogCleanupHandlerRunFailsWhenDeletionStalls(t *testing.T) {
	db := setupContextRequestLogCleanupTestDB(t)
	payload := contextRequestLogCleanupPayload{RetentionDays: 30, Cutoff: 1_000, BatchSize: 2}
	require.NoError(t, db.Create(&model.ContextRequestLog{RequestId: "blocked", CreatedAt: 100}).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER block_context_log_delete BEFORE DELETE ON qiqi_context_request_logs
		BEGIN SELECT RAISE(IGNORE); END`).Error)

	finished := runContextRequestLogCleanupTestTask(t, t.Context(), payload)
	assert.Equal(t, model.SystemTaskStatusFailed, finished.Status)
	assert.Equal(t, "context log cleanup made no progress with 1 rows remaining", finished.Error)
	assert.Empty(t, finished.Result)

	var remaining []string
	require.NoError(t, db.Model(&model.ContextRequestLog{}).Pluck("request_id", &remaining).Error)
	assert.Equal(t, []string{"blocked"}, remaining)
}

func TestContextRequestLogCleanupHandlerRunCancelsBetweenBatches(t *testing.T) {
	db := setupContextRequestLogCleanupTestDB(t)
	payload := contextRequestLogCleanupPayload{RetentionDays: 30, Cutoff: 1_000, BatchSize: 1}
	require.NoError(t, db.Create(&[]model.ContextRequestLog{
		{RequestId: "old-1", CreatedAt: 100},
		{RequestId: "old-2", CreatedAt: 200},
	}).Error)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	require.NoError(t, db.Callback().Delete().After("gorm:commit_or_rollback_transaction").Register("test:cancel-context-log-cleanup", func(tx *gorm.DB) {
		if tx.Statement.Table == (model.ContextRequestLog{}).TableName() && tx.RowsAffected > 0 && tx.Error == nil {
			cancel()
		}
	}))

	finished := runContextRequestLogCleanupTestTask(t, ctx, payload)
	assert.Equal(t, model.SystemTaskStatusFailed, finished.Status)
	assert.Equal(t, context.Canceled.Error(), finished.Error)
	assert.Empty(t, finished.Result)

	var remaining []string
	require.NoError(t, db.Model(&model.ContextRequestLog{}).Pluck("request_id", &remaining).Error)
	assert.Equal(t, []string{"old-2"}, remaining)
}
