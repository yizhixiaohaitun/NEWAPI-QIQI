package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTokenLookupErrorContract(t *testing.T) {
	require.NoError(t, i18n.Init())
	oldDB, oldRedis := model.DB, common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { model.DB = oldDB; common.RedisEnabled = oldRedis })
	for _, fault := range []error{nil, context.DeadlineExceeded, errors.New("connection pool exhausted"), errors.New("database connection lost")} {
		db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
		require.NoError(t, db.AutoMigrate(&model.Token{}))
		queryErr := fault
		if queryErr == nil {
			queryErr = gorm.ErrRecordNotFound
		}
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:lookup-failure", func(tx *gorm.DB) { tx.AddError(queryErr) }))
		model.DB = db
		for _, readOnly := range []bool{false, true} {
			for _, lang := range []string{"en", "zh-CN", "zh-TW"} {
				label := "missing-token"
				if fault != nil {
					label = fault.Error()
				}
				t.Run(label+"/"+map[bool]string{false: "model", true: "readonly"}[readOnly]+"/"+lang, func(t *testing.T) {
					w := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(w)
					c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
					c.Request.Header.Set("Authorization", "Bearer sk-test-owned-missing-key")
					c.Request.Header.Set("Accept-Language", lang)
					c.Set(common.RequestIdKey, "test-token-lookup")
					if readOnly {
						TokenAuthReadOnly()(c)
					} else {
						TokenAuth()(c)
					}
					assert.True(t, c.IsAborted())
					if fault == nil {
						assert.Equal(t, http.StatusUnauthorized, w.Code)
						return
					}
					assert.Equal(t, http.StatusServiceUnavailable, w.Code)
					var body map[string]interface{}
					require.NoError(t, common.Unmarshal(w.Body.Bytes(), &body))
					code := body["code"]
					if !readOnly {
						code = body["error"].(map[string]interface{})["code"]
					}
					assert.Equal(t, "token_lookup_failed", code)
					assert.Equal(t, "1", w.Header().Get("Retry-After"))
					assert.NotContains(t, w.Body.String(), "Invalid token")
					assert.NotContains(t, w.Body.String(), "无效")
					assert.NotContains(t, w.Body.String(), "無效")
					assert.NotContains(t, w.Body.String(), "test-owned-missing-key")
					assert.NotContains(t, w.Body.String(), fault.Error())
				})
			}
		}
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
	}
}
