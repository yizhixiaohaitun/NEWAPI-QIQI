package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskClientClosedUsageLog(t *testing.T) {
	local := service.TaskErrorFromAPIError(service.NewClientClosedRequestError(context.Canceled))
	upstream := service.TaskErrorWrapper(errors.New("context canceled"), "client_closed_request", 499)
	assert.False(t, types.IsRecordErrorLog(taskChannelError(local, context.Canceled)))
	assert.True(t, types.IsRecordErrorLog(taskChannelError(upstream, nil)))
}

func TestClientClosedUsageLogs(t *testing.T) {
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldErrorLog := common.RedisEnabled, constant.ErrorLogEnabled
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		common.RedisEnabled, constant.ErrorLogEnabled = oldRedis, oldErrorLog
	})
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Log{}))
	require.NoError(t, db.Create(&model.User{Id: 42, Username: "log-user"}).Error)
	constant.ErrorLogEnabled = true
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set("id", 42)
	c.Set("token_id", 8)
	c.Set(common.RequestIdKey, "paired")
	// A request can be canceled after its normal consumption has already been recorded.
	require.NoError(t, db.Create(&model.Log{Type: model.LogTypeConsume, UserId: 42, TokenId: 8, RequestId: "paired", Quota: 42, PromptTokens: 8, CompletionTokens: 2}).Error)
	processChannelError(c, types.ChannelError{}, normalizeRelayContextError(nil, context.Canceled, nil))
	processChannelError(c, types.ChannelError{}, normalizeRelayContextError(nil, context.DeadlineExceeded, nil))
	var count int64
	require.NoError(t, db.Model(&model.Log{}).Count(&count).Error)
	assert.Equal(t, int64(1), count, "canceled requests must not insert usage errors")

	// Another gateway can return the very same status, error code and message.
	c.Set(common.RequestIdKey, "provider")
	provider := types.NewOpenAIError(errors.New("context canceled"), types.ErrorCodeClientClosedRequest, 499)
	processChannelError(c, types.ChannelError{}, provider)
	c.Set(common.RequestIdKey, "timeout")
	processChannelError(c, types.ChannelError{}, service.NewUpstreamTimeoutError())
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		err := service.NewClientClosedRequestError(cause)
		other := common.MapToJsonStr(map[string]interface{}{
			"error_type": err.GetErrorType(), "error_code": err.GetErrorCode(), "status_code": err.StatusCode,
		})
		require.NoError(t, db.Create(&model.Log{Type: model.LogTypeError, UserId: 42, TokenId: 8, RequestId: "paired", Content: service.PublicRelayErrorLogContent(err), Other: other}).Error)
	}
	for _, tc := range []struct {
		path      string
		handler   gin.HandlerFunc
		wantTotal int
		wantIDs   []string
	}{
		{"/api/log/?page_size=2", GetAllLogs, 3, []string{"timeout", "provider"}},
		{"/api/log/?type=5", GetAllLogs, 2, []string{"timeout", "provider"}},
		{"/api/log/self?p=2&page_size=2", GetUserLogs, 3, []string{"paired"}},
		{"/api/log/self?type=5", GetUserLogs, 2, []string{"timeout", "provider"}},
		{"/api/log/self?request_id=paired", GetUserLogs, 1, []string{"paired"}},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(w)
			ctx.Set("id", 42)
			ctx.Set("role", common.RoleAdminUser)
			ctx.Request = httptest.NewRequest(http.MethodGet, tc.path, nil)
			tc.handler(ctx)
			var response struct {
				Success bool `json:"success"`
				Data    struct {
					Total int         `json:"total"`
					Items []model.Log `json:"items"`
				} `json:"data"`
			}
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
			require.True(t, response.Success, w.Body.String())
			assert.Equal(t, tc.wantTotal, response.Data.Total)
			var ids []string
			for _, item := range response.Data.Items {
				ids = append(ids, item.RequestId)
				if item.RequestId == "paired" {
					assert.Equal(t, model.LogTypeConsume, item.Type)
					assert.Equal(t, 42, item.Quota)
				}
			}
			assert.Equal(t, tc.wantIDs, ids)
		})
	}
	logs, err := model.GetLogByTokenId(8)
	require.NoError(t, err)
	require.Len(t, logs, 3)
	assert.Equal(t, "provider", logs[1].RequestId)
	assert.Equal(t, "status_code=499, context canceled", logs[1].Content)
	require.NoError(t, db.Model(&model.Log{}).Count(&count).Error)
	assert.Equal(t, int64(5), count, "historical rows must remain in storage")
}
