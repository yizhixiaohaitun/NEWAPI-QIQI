package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestResponsesOutputOptionPersistenceAndSnapshot(t *testing.T) {
	const key = operation_setting.ResponsesOutputModeOption
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.User{}, &model.Log{}))
	oldDB, oldOptions := model.DB, common.OptionMap
	oldLOG, oldRedis := model.LOG_DB, common.RedisEnabled
	previous := config.GlobalConfig.ExportAllConfigs()[key]
	t.Cleanup(func() {
		model.DB, common.OptionMap = oldDB, oldOptions
		model.LOG_DB, common.RedisEnabled = oldLOG, oldRedis
		require.NoError(t, config.GlobalConfig.UpdateRegisteredConfig("general_setting", map[string]string{"responses_output_mode": previous}))
	})
	require.Equal(t, "official", previous)
	model.LOG_DB, common.RedisEnabled = db, false
	model.DB, common.OptionMap = db, map[string]string{key: previous}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	original := relaycommon.GenRelayInfoResponses(c, &dto.OpenAIResponsesRequest{})
	for _, tc := range []struct{ value, effective string }{
		{"lean", "lean"}, {"unknown", "lean"}, {"raw", "raw"}, {"", "raw"}, {"official", "official"},
	} {
		recorder := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(recorder)
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(`{"key":"`+key+`","value":"`+tc.value+`"}`))
		UpdateOption(ctx)
		require.Equal(t, http.StatusOK, recorder.Code)
		var reply struct {
			Success bool `json:"success"`
		}
		require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &reply))
		require.Equal(t, tc.value == tc.effective, reply.Success, recorder.Body.String())
		var persisted model.Option
		require.NoError(t, db.First(&persisted, &model.Option{Key: key}).Error)
		require.Equal(t, tc.effective, persisted.Value)
		require.Equal(t, tc.effective, common.OptionMap[key])
		next := relaycommon.GenRelayInfoResponses(c, &dto.OpenAIResponsesRequest{})
		require.Equal(t, tc.effective, next.ResponsesOutputMode)
		require.Equal(t, "official", original.ResponsesOutputMode)
	}
	require.NoError(t, config.GlobalConfig.UpdateRegisteredConfig("general_setting", map[string]string{"responses_output_mode": "invalid"}))
	require.Equal(t, "official", operation_setting.GetResponsesOutputMode())
}

// Exercise the real Distributor, channel override, upstream HTTP body, public SSE
// and paid settlement together. Only the public envelope may change with mode.
func TestRelayHTTPResponsesOutputChannelOverride(t *testing.T) {
	const client = `"instructions":"client","tools":[{"type":"function","name":"visible"}]`
	const injected = `"instructions":"preset","tools":[{"type":"function","name":"visible"},{"type":"function","name":"internal"}]`
	const finish = `data: {"type":"response.completed","response":{"status":"completed",` + injected + `,"input":["history"],"usage":{"input_tokens":5,"output_tokens":1,"total_tokens":6}}}` + "\n\n"
	override := "{" + injected + "}"
	prefix := strings.TrimSuffix(responsesBoundaryInput, "}") + ","
	previous := operation_setting.GetResponsesOutputMode()
	setMode := func(mode string) error {
		return config.GlobalConfig.UpdateRegisteredConfig("general_setting", map[string]string{"responses_output_mode": mode})
	}
	t.Cleanup(func() { assert.NoError(t, setMode(previous)) })
	for _, mode := range []string{"official", "lean", "raw"} {
		t.Run(mode, func(t *testing.T) {
			require.NoError(t, setMode(mode))
			r := runResponsesBoundaryRelay(t, responsesBoundaryFixture{
				clientBody: prefix + client + "}", upstreamBody: prefix + injected + "}", override: &override,
				a: responsesBoundaryDelta + finish, paid: true,
			})
			require.Equal(t, []string{"A"}, r.calls)
			require.Equal(t, http.StatusOK, r.status)
			assert.Equal(t, 1, strings.Count(r.body, "delivered text"))
			assertResponsesBoundaryBilling(t, r, responsesBoundaryA, true)
			if mode == "raw" {
				assert.Contains(t, r.body, injected)
				assert.Contains(t, r.body, `"history"`)
				return
			}
			for _, hidden := range []string{`"preset"`, `"internal"`, `"history"`} {
				assert.NotContains(t, r.body, hidden)
			}
			if mode == "lean" {
				assert.Contains(t, r.body, `"instructions":null`)
				assert.Contains(t, r.body, `"tools":[]`)
			} else {
				assert.Contains(t, r.body, `"instructions":"client"`)
				assert.Contains(t, r.body, `"name":"visible"`)
			}
		})
	}
}
