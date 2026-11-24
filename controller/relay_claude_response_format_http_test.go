package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRelayClaudeResponseFormatUsesWinningGroupAndAdminSetting(t *testing.T) {
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	key := operation_setting.ClaudeResponseFormatGroupsOption
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMemory, oldRedis, oldCountToken, oldRetryTimes := common.MemoryCacheEnabled, common.RedisEnabled, constant.CountToken, common.RetryTimes
	oldAuto, oldUsable := setting.AutoGroups2JsonString(), setting.UserUsableGroups2JSONString()
	oldRatios, oldPrices := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
	oldFreeConsume := operation_setting.GetQuotaSetting().EnableFreeModelPreConsume
	common.OptionMapRWMutex.Lock()
	oldOptions := common.OptionMap
	oldFormat := oldOptions[key]
	common.OptionMap = map[string]string{key: operation_setting.DefaultClaudeResponseFormatGroups}
	common.OptionMapRWMutex.Unlock()
	if oldFormat == "" {
		oldFormat = operation_setting.DefaultClaudeResponseFormatGroups
	}
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.MemoryCacheEnabled, common.RedisEnabled, constant.CountToken, common.RetryTimes = oldMemory, oldRedis, oldCountToken, oldRetryTimes
		operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = oldFreeConsume
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
		require.NoError(t, operation_setting.SetClaudeResponseFormatGroups(oldFormat))
		require.NoError(t, setting.UpdateAutoGroupsByJsonString(oldAuto))
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldUsable))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
	})

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.Ability{}, &model.Channel{}, &model.User{}, &model.Log{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
	model.DB, model.LOG_DB = db, db
	common.MemoryCacheEnabled, common.RedisEnabled, constant.CountToken, common.RetryTimes = true, false, false, 3
	operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
	require.NoError(t, operation_setting.SetClaudeResponseFormatGroups(operation_setting.DefaultClaudeResponseFormatGroups))
	require.NoError(t, setting.UpdateAutoGroupsByJsonString(`["shape-first","shape-final"]`))
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"shape-first":"A","shape-final":"B"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"shape-first":0,"shape-final":0}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"claude-opus-5-5":0}`))

	const providerMessage = `{"model":"claude-opus-5-5","id":"msg_bdrk_3eg4sgtSAMPLE0000000000","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"container":null,"stop_reason":"end_turn","stop_sequence":null,"stop_details":null,"usage":{"input_tokens":18,"output_tokens":4,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens_details":{"thinking_tokens":0},"service_tier":"standard"},"safeguard_results":[]}`
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, `{"type":"error","error":{"type":"overloaded_error","message":"fixture overloaded"}}`)
	}))
	defer first.Close()
	var callsMu sync.Mutex
	var successfulRequests []string
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, readErr := io.ReadAll(r.Body)
		assert.NoError(t, readErr)
		assert.Equal(t, "/v1/messages", r.URL.Path)
		callsMu.Lock()
		successfulRequests = append(successfulRequests, string(body))
		callsMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Request-Id", "upstream-fixture-request")
		_, _ = io.WriteString(w, providerMessage)
	}))
	defer final.Close()

	priority, weight := int64(10), uint(1)
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "response-shape-user", Quota: 1000000, Status: common.UserStatusEnabled}).Error)
	require.NoError(t, db.Create(&[]model.Channel{
		{Id: 581, Name: "response-shape-first", Type: constant.ChannelTypeAnthropic, Key: "local-a", BaseURL: &first.URL, Group: "shape-first", Models: "claude-opus-5-5", Status: common.ChannelStatusEnabled, Priority: &priority, Weight: &weight},
		{Id: 582, Name: "response-shape-final", Type: constant.ChannelTypeAnthropic, Key: "local-b", BaseURL: &final.URL, Group: "shape-final", Models: "claude-opus-5-5", Status: common.ChannelStatusEnabled, Priority: &priority, Weight: &weight},
	}).Error)
	require.NoError(t, db.Create(&[]model.Ability{
		{Group: "shape-first", Model: "claude-opus-5-5", ChannelId: 581, Enabled: true, Priority: &priority, Weight: 1},
		{Group: "shape-final", Model: "claude-opus-5-5", ChannelId: 582, Enabled: true, Priority: &priority, Weight: 1},
	}).Error)
	model.InitChannelCache()
	service.InitHttpClient()

	var usedChannels []string
	router := gin.New()
	router.PUT("/api/option/", UpdateOption)
	router.POST("/v1/messages", func(c *gin.Context) {
		group := "auto"
		if pinnedGroup := c.GetHeader("X-Test-Pinned-Group"); pinnedGroup != "" {
			group = pinnedGroup
			common.SetContextKey(c, constant.ContextKeyTokenSpecificChannelId, "582")
		}
		common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
		common.SetContextKey(c, constant.ContextKeyTokenGroup, group)
		common.SetContextKey(c, constant.ContextKeyTokenCrossGroupRetry, true)
		common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{AcceptUnsetRatioModel: true})
		common.SetContextKey(c, constant.ContextKeyUserId, 1)
		common.SetContextKey(c, constant.ContextKeyUserQuota, 1000000)
		c.Set(common.RequestIdKey, "local-fixture-request")
		c.Header(common.RequestIdKey, "local-fixture-request")
		c.Next()
	}, middleware.Distribute(), func(c *gin.Context) {
		Relay(c, types.RelayFormatClaude)
		usedChannels = append([]string(nil), c.GetStringSlice("use_channel")...)
		common.CleanupBodyStorage(c)
	})

	save := func(value string, wantSuccess bool) {
		t.Helper()
		body, err := common.Marshal(map[string]string{"key": key, "value": value})
		require.NoError(t, err)
		request := httptest.NewRequest(http.MethodPut, "/api/option/", strings.NewReader(string(body)))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var result struct{ Success bool }
		require.NoError(t, common.Unmarshal(response.Body.Bytes(), &result))
		require.Equal(t, wantSuccess, result.Success, response.Body.String())
	}
	const prompt = `{"model":"claude-opus-5-5","max_tokens":256,"thinking":{"type":"adaptive"},"output_config":{"effort":"low"},"messages":[{"role":"user","content":"Reply with exactly OK."}]}`
	requestMessages := func(body, pinnedGroup string, wantChannelIDs ...string) string {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		if pinnedGroup != "" {
			request.Header.Set("X-Test-Pinned-Group", pinnedGroup)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.Equal(t, wantChannelIDs, usedChannels)
		assert.Equal(t, "upstream-fixture-request", response.Header().Get("Request-Id"))
		assert.Equal(t, "local-fixture-request", response.Header().Get(common.RequestIdKey))
		assert.Equal(t, strconv.Itoa(response.Body.Len()), response.Header().Get("Content-Length"))
		return response.Body.String()
	}

	messages := func(body string) string {
		t.Helper()
		return requestMessages(body, "", "581", "582")
	}

	assert.Equal(t, providerMessage, messages(prompt), "default off must keep the source bytes")
	save(`["shape-first"]`, true)
	assert.Equal(t, providerMessage, messages(prompt), "the losing group must not enable the format")
	save(`["shape-final"]`, true)
	save(`["auto"]`, false)
	var persisted model.Option
	require.NoError(t, db.First(&persisted, "key = ?", key).Error)
	assert.Equal(t, `["shape-final"]`, persisted.Value)
	adapted := messages(prompt)
	var public map[string]json.RawMessage
	require.NoError(t, common.UnmarshalJsonStr(adapted, &public))
	alias := common.JsonRawMessageToString(public["id"])
	assert.Regexp(t, `^msg_01[0-9A-Za-z]{22}$`, alias)
	assert.JSONEq(t, `{"model":"claude-opus-5-5","id":"`+alias+`","type":"message","role":"assistant","content":[{"type":"text","text":"OK"}],"container":null,"stop_reason":"end_turn","stop_sequence":null,"stop_details":null,"usage":{"input_tokens":18,"output_tokens":4,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens_details":{"thinking_tokens":0},"service_tier":"standard","inference_geo":null,"speed":null},"diagnostics":null}`, adapted)
	save(`[]`, true)
	assert.Equal(t, providerMessage, messages(prompt), "disabling the group must immediately restore the original response")
	callsMu.Lock()
	outbound := append([]string(nil), successfulRequests...)
	callsMu.Unlock()
	require.Len(t, outbound, 4)
	for _, request := range outbound[1:] {
		assert.JSONEq(t, outbound[0], request, "response format must not alter the outbound request")
	}

	save(`["shape-first"]`, true)
	assert.Equal(t, providerMessage, requestMessages(prompt, "shape-first", "582"),
		"a pinned channel outside the token group must not inherit that group's response format")
	save(`["shape-final"]`, true)
	assert.Equal(t, adapted, requestMessages(prompt, "shape-final", "582"),
		"a same-group pinned channel still uses that group's response format")
	assert.Equal(t, providerMessage, requestMessages(prompt, "auto", "582"),
		"a pinned auto request has not selected a concrete routing group")

	assert.Equal(t, providerMessage, messages(strings.TrimSuffix(prompt, "}")+`,"diagnostics":{"previous_message_id":null}}`),
		"the original message ID must survive a first diagnostics turn")
	assert.Equal(t, providerMessage, messages(strings.TrimSuffix(prompt, "}")+`,"safeguards":[]}`),
		"a safety evaluation request must retain the provider envelope")
	assert.Equal(t, adapted, messages(prompt), "a later ordinary call must still adapt")

	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 582).Update("param_override", `{"diagnostics":{"previous_message_id":null}}`).Error)
	model.InitChannelCache()
	assert.Equal(t, providerMessage, messages(prompt), "a diagnostic requested by an override must retain the original envelope")
	callsMu.Lock()
	overridden := successfulRequests[len(successfulRequests)-1]
	callsMu.Unlock()
	assert.Contains(t, overridden, `"diagnostics":{"previous_message_id":null}`)

	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", 582).Updates(map[string]any{
		"param_override": nil, "setting": `{"pass_through_body_enabled":true}`,
	}).Error)
	model.InitChannelCache()
	assert.Equal(t, providerMessage, messages(prompt), "raw passthrough must retain the original envelope")
	callsMu.Lock()
	raw := successfulRequests[len(successfulRequests)-1]
	callsMu.Unlock()
	assert.Equal(t, prompt, raw, "raw passthrough must retain the original request bytes")
}
