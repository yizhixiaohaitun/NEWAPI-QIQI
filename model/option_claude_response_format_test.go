package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaudeResponseFormatDatabaseReload(t *testing.T) {
	const key = operation_setting.ClaudeResponseFormatGroupsOption
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&Option{}))
	oldDB := DB
	DB = db
	common.OptionMapRWMutex.Lock()
	oldOptions := common.OptionMap
	oldFormat := oldOptions[key]
	oldRetryPolicy := oldOptions[operation_setting.ChannelRetryPolicyOption]
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		DB = oldDB
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
		if oldFormat == "" {
			oldFormat = operation_setting.DefaultClaudeResponseFormatGroups
		}
		if oldRetryPolicy == "" {
			oldRetryPolicy = operation_setting.DefaultChannelRetryPolicy
		}
		require.NoError(t, operation_setting.SetClaudeResponseFormatGroups(oldFormat))
		require.NoError(t, operation_setting.SetChannelRetryPolicy(oldRetryPolicy))
	})

	const initial = `["group-a"]`
	require.NoError(t, UpdateOptionsBulk(map[string]string{key: initial}))
	assertFormat := func(want string, a, b bool) {
		t.Helper()
		common.OptionMapRWMutex.RLock()
		value := common.OptionMap[key]
		common.OptionMapRWMutex.RUnlock()
		require.Equal(t, want, value)
		require.Equal(t, a, operation_setting.ClaudeResponseFormatEnabledForGroup("group-a"))
		require.Equal(t, b, operation_setting.ClaudeResponseFormatEnabledForGroup("group-b"))
	}
	assertFormat(initial, true, false)
	require.Error(t, UpdateOptionsBulk(map[string]string{key: `["auto"]`, "UnrelatedTestOption": "untouched"}))
	var count int64
	require.NoError(t, db.Model(&Option{}).Where("key = ?", "UnrelatedTestOption").Count(&count).Error)
	require.Zero(t, count)
	loadOptionsFromDatabase()
	assertFormat(initial, true, false)

	const next = `["group-b"]`
	require.NoError(t, db.Save(&Option{Key: key, Value: next}).Error)
	loadOptionsFromDatabase()
	assertFormat(next, false, true)
	require.NoError(t, db.Save(&Option{Key: key, Value: `null`}).Error)
	loadOptionsFromDatabase()
	assertFormat(next, false, true)
	require.NoError(t, db.Delete(&Option{Key: key}).Error)
	loadOptionsFromDatabase()
	assertFormat(operation_setting.DefaultClaudeResponseFormatGroups, false, false)
}
