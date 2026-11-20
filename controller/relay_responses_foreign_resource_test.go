package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRelayHTTPResponsesForeignAzureReasoning(t *testing.T) {
	const group = "responses-resource-test"
	const modelName = "gpt-resource-test"
	const mismatch = `{"error":{"type":"invalid_request_error","message":"The requested item was created under a different Azure OpenAI resource. Use the same resource that created the item to access it."}}`
	const user = `{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}`
	const history = user + `,{"type":"function_call","call_id":"call_demo","name":"lookup","arguments":"{}"},{"type":"function_call_output","call_id":"call_demo","output":"prior result"}`
	const encrypted = `,{"type":"reasoning","id":"rs_foreign","encrypted_content":"synthetic-ciphertext"}`
	const completion = `{"id":"resp_local_resource","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"continued"}]}],"usage":{"input_tokens":5,"output_tokens":1,"total_tokens":6}}`

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	oldMemory, oldRedis, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
	oldRetry, oldCount, oldLog := common.RetryTimes, constant.CountToken, common.LogConsumeEnabled
	oldErrorLog, oldTimeout := constant.ErrorLogEnabled, constant.StreamingTimeout
	oldPing := operation_setting.GetGeneralSetting().PingIntervalEnabled
	oldRatios, oldPrices := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	oldFree := operation_setting.GetQuotaSetting().EnableFreeModelPreConsume
	oldMode := gin.Mode()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldMemory, oldRedis, oldBatch
		common.RetryTimes, constant.CountToken, common.LogConsumeEnabled = oldRetry, oldCount, oldLog
		constant.ErrorLogEnabled, constant.StreamingTimeout = oldErrorLog, oldTimeout
		operation_setting.GetGeneralSetting().PingIntervalEnabled = oldPing
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = oldFree
		gin.SetMode(oldMode)
	})
	gin.SetMode(gin.TestMode)
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, false
	common.RetryTimes, constant.CountToken, common.LogConsumeEnabled = 2, false, false
	constant.ErrorLogEnabled, constant.StreamingTimeout = false, 30
	operation_setting.GetGeneralSetting().PingIntervalEnabled = false
	operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"`+group+`":1}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"`+modelName+`":0}`))
	service.InitHttpClient()
	service.InitTokenEncoders()

	for _, tc := range []struct {
		name     string
		stream   bool
		passBody bool
		fails    bool
	}{
		{name: "json"},
		{name: "stream_passthrough", stream: true, passBody: true},
		{name: "still_mismatched_no_failover", fails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldPath, oldMaster := common.SQLitePath, common.IsMasterNode
			common.SQLitePath, common.IsMasterNode = filepath.Join(t.TempDir(), "gateway.db"), false
			t.Cleanup(func() { common.SQLitePath, common.IsMasterNode = oldPath, oldMaster })
			t.Setenv("SQL_DSN", "")
			t.Setenv("LOG_SQL_DSN", "")
			// The real initializer sets the dialect-specific SQL column names.
			require.NoError(t, model.InitDB())
			db := model.DB
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqlDB.Close() })
			require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.User{}, &model.Token{}, &model.Log{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
			model.DB, model.LOG_DB = db, db
			require.NoError(t, db.Create(&model.User{Id: 911, Username: group, Quota: 1000000, Status: common.UserStatusEnabled}).Error)
			require.NoError(t, db.Create(&model.Token{Id: 912, UserId: 911, Key: "resource-test-key", RemainQuota: 1000000, Status: common.TokenStatusEnabled}).Error)

			var mu sync.Mutex
			var lanes, bodies []string
			upstream := func(name string) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					body, err := io.ReadAll(r.Body)
					assert.NoError(t, err)
					assert.Equal(t, "/v1/responses", r.URL.Path)
					mu.Lock()
					lanes = append(lanes, name)
					bodies = append(bodies, string(body))
					attempt := len(lanes)
					mu.Unlock()
					if attempt == 1 || tc.fails {
						w.Header().Set("Content-Type", "application/json")
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, mismatch)
					} else if tc.stream {
						w.Header().Set("Content-Type", "text/event-stream")
						_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","delta":"continued"}`+"\n\n")
						_, _ = io.WriteString(w, `data: {"type":"response.completed","response":`+completion+"}\n\n")
					} else {
						w.Header().Set("Content-Type", "application/json")
						_, _ = io.WriteString(w, completion)
					}
				}))
			}
			a, b := upstream("A"), upstream("B")
			defer a.Close()
			defer b.Close()
			high, low, weight := int64(10), int64(0), uint(1)
			setting := fmt.Sprintf(`{"pass_through_body_enabled":%t}`, tc.passBody)
			require.NoError(t, db.Create(&[]model.Channel{
				{Id: 913, Type: constant.ChannelTypeOpenAI, Name: "resource-a", Key: "synthetic-a", BaseURL: &a.URL, Group: group, Models: modelName, Status: common.ChannelStatusEnabled, Priority: &high, Weight: &weight, Setting: &setting},
				{Id: 914, Type: constant.ChannelTypeOpenAI, Name: "resource-b", Key: "synthetic-b", BaseURL: &b.URL, Group: group, Models: modelName, Status: common.ChannelStatusEnabled, Priority: &low, Weight: &weight},
			}).Error)
			require.NoError(t, db.Create(&[]model.Ability{
				{Group: group, Model: modelName, ChannelId: 913, Enabled: true, Priority: &high, Weight: 1},
				{Group: group, Model: modelName, ChannelId: 914, Enabled: true, Priority: &low, Weight: 1},
			}).Error)

			router := gin.New()
			router.POST("/v1/responses", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
				common.SetContextKey(c, constant.ContextKeyTokenGroup, group)
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only"})
				common.SetContextKey(c, constant.ContextKeyUserId, 911)
				common.SetContextKey(c, constant.ContextKeyUserQuota, 1000000)
				common.SetContextKey(c, constant.ContextKeyTokenId, 912)
				common.SetContextKey(c, constant.ContextKeyTokenKey, "resource-test-key")
				common.SetContextKey(c, common.RequestIdKey, "resource-http-local")
				c.Next()
			}, middleware.Distribute(), func(c *gin.Context) {
				Relay(c, types.RelayFormatOpenAIResponses)
			})
			prefix := fmt.Sprintf(`{"model":%q,"include":["reasoning.encrypted_content"],"stream":%t,"input":[`, modelName, tc.stream)
			request := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(prefix+history+encrypted+` ]}`))
			request.Header.Set("Content-Type", "application/json")
			result := httptest.NewRecorder()
			router.ServeHTTP(result, request)

			if tc.fails {
				assert.Equal(t, http.StatusBadRequest, result.Code, result.Body.String())
				assert.Contains(t, result.Body.String(), "different Azure OpenAI resource")
			} else {
				assert.Equal(t, http.StatusOK, result.Code, result.Body.String())
				assert.Contains(t, result.Body.String(), "continued")
				assert.NotContains(t, result.Body.String(), "different Azure OpenAI resource")
			}
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, []string{"A", "A"}, lanes, "only one retry, on the selected channel")
			assert.JSONEq(t, prefix+history+encrypted+`]}`, bodies[0])
			assert.JSONEq(t, prefix+history+`]}`, bodies[1])
		})
	}
}
