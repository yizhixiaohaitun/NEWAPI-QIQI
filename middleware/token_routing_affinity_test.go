package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	f5AffinityGroup = "f5-base"
	f5AffinityAlt   = "f5-alt"
	f5AffinityA     = 55101
	f5AffinityB     = 55102
)

func setupTokenRoutingAffinity(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })

	oldDB, oldMemory, oldRedis, oldRDB := model.DB, common.MemoryCacheEnabled, common.RedisEnabled, common.RDB
	model.DB, common.MemoryCacheEnabled, common.RedisEnabled, common.RDB = db, true, false, nil
	oldUsable, oldRatios := setting.UserUsableGroups2JSONString(), ratio_setting.GroupRatio2JSONString()
	affinity := operation_setting.GetChannelAffinitySetting()
	oldAffinity := *affinity
	qiqi := operation_setting.GetQiqiSetting()
	oldQiqi := *qiqi
	oldGinMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() {
		_, err := service.ClearChannelAffinityCacheByRuleName(t.Name())
		assert.NoError(t, err)
		*affinity, *qiqi = oldAffinity, oldQiqi
		assert.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldUsable))
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		model.DB, common.MemoryCacheEnabled, common.RedisEnabled, common.RDB = oldDB, oldMemory, oldRedis, oldRDB
		if oldMemory && oldDB != nil {
			model.InitChannelCache()
		}
		gin.SetMode(oldGinMode)
	})
	require.NoError(t, i18n.Init())
	qiqi.AzureResponsesResourceAffinityEnabled = true
	affinity.Enabled, affinity.KeepOnChannelDisabled, affinity.SwitchOnSuccess = true, false, true
	affinity.Rules = []operation_setting.ChannelAffinityRule{{
		Name: t.Name(), ModelRegex: []string{"^f5-model$"}, PathRegex: []string{"^/v1/responses$"},
		KeySources:            []operation_setting.ChannelAffinityKeySource{{Type: "gjson", Path: "prompt_cache_key"}},
		TTLSeconds:            300,
		IncludeRuleName:       true,
		IncludeUsingGroup:     true,
		SkipRetryOnFailure:    true,
		ParamOverrideTemplate: map[string]interface{}{"temperature": 0.3},
	}}
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"f5-base":"Base","f5-alt":"Alt"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"f5-base":1,"f5-alt":1}`))
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	channels := []model.Channel{
		{Id: f5AffinityA, Group: f5AffinityGroup, Type: constant.ChannelTypeAzure, Tag: common.GetPointer("provider:f5-a"), Priority: common.GetPointer(int64(20))},
		{Id: f5AffinityB, Group: f5AffinityGroup + "," + f5AffinityAlt, Type: constant.ChannelTypeAzure, Tag: common.GetPointer("provider:f5-b"), Priority: common.GetPointer(int64(10))},
	}
	for i := range channels {
		ch := &channels[i]
		ch.Models, ch.Status, ch.Key = "f5-model", common.ChannelStatusEnabled, "synthetic-not-an-upstream-key"
		require.NoError(t, db.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}
	model.InitChannelCache()
	return db
}

func setTokenRoutingAffinityBPriority(t *testing.T, db *gorm.DB, priority int) {
	t.Helper()
	require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", f5AffinityB).Update("priority", priority).Error)
	model.InitChannelCache()
}

func runTokenRoutingAffinityRequest(t *testing.T, route *model.TokenRouting, fields string, status int, alias string, wantStatus, wantChannel int, wantProtected bool) *gin.Context {
	t.Helper()
	const path = "/v1/responses"
	var selectedID int
	var ctx *gin.Context
	engine := gin.New()
	engine.POST(path, func(c *gin.Context) {
		ctx = c
		defer common.CleanupBodyStorage(c)
		common.SetContextKey(c, constant.ContextKeyUsingGroup, f5AffinityGroup)
		common.SetContextKey(c, constant.ContextKeyUserGroup, f5AffinityGroup)
		common.SetContextKey(c, constant.ContextKeyUserId, 1)
		service.SetTokenRouting(c, route)
	}, Distribute(), func(c *gin.Context) {
		selectedID = common.GetContextKeyInt(c, constant.ContextKeyChannelId)
		if alias != "" {
			group := common.GetContextKeyString(c, constant.ContextKeyAutoGroup)
			if group == "" {
				group = f5AffinityGroup
			}
			service.RecordResponsesStateChannelAffinity(c, selectedID, "f5-model", group, []string{alias})
			service.RecordTrustedResponsesStateChannelAffinity(c, selectedID, "f5-model", []string{alias})
		}
		c.Status(status)
	})
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"f5-model",`+fields+`}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	assert.Equal(t, wantStatus, w.Code, w.Body.String())
	assert.Equal(t, wantChannel, selectedID, "dispatched channel")
	assert.Equal(t, wantProtected, service.ShouldProtectResponsesStateAffinity(ctx), "hard state binding")
	return ctx
}

func TestTokenRoutingAffinityIsolatesOrdinarySession(t *testing.T) {
	db := setupTokenRoutingAffinity(t)
	preferredB := &model.TokenRouting{Mode: model.TokenRouteModeSpecific, Groups: []string{f5AffinityGroup}, Providers: []string{"f5-b", "f5-a"}}
	session := `"prompt_cache_key":"f5-shared-session"`
	fresh := `"prompt_cache_key":"f5-custom-only-session"`
	runTokenRoutingAffinityRequest(t, nil, session, 200, "", 200, f5AffinityA, false)
	require.Equal(t, 1, service.GetChannelAffinityCacheStats().ByRuleName[t.Name()])

	// Make B the ordinary fallback too: only an actual cache hit can still select A.
	setTokenRoutingAffinityBPriority(t, db, 30)
	for _, tc := range []struct {
		name   string
		status int
		fields string
	}{
		{"does_not_delete_on_failure", 502, session},
		{"does_not_rewrite_on_success", 200, session},
		{"does_not_create_on_success", 200, fresh},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := runTokenRoutingAffinityRequest(t, preferredB, tc.fields, tc.status, "", tc.status, f5AffinityB, false)
			_, hasStats := service.GetChannelAffinityStatsContext(ctx)
			assert.False(t, hasStats, "ordinary affinity must not supply custom-key context")
			assert.False(t, service.ShouldSkipRetryAfterChannelAffinityFailure(ctx))
			params, _ := common.GetContextKeyType[map[string]interface{}](ctx, constant.ContextKeyChannelParamOverride)
			assert.NotContains(t, params, "temperature", "ordinary affinity template must not affect custom-key requests")
			assert.Equal(t, 1, service.GetChannelAffinityCacheStats().ByRuleName["TestTokenRoutingAffinityIsolatesOrdinarySession"])
			runTokenRoutingAffinityRequest(t, nil, session, 200, "", 200, f5AffinityA, false)
		})
		// Re-establish A even after a failing baseline subtest so the next case tests independently.
		setTokenRoutingAffinityBPriority(t, db, 10)
		_, err := service.ClearChannelAffinityCacheByRuleName(t.Name())
		require.NoError(t, err)
		runTokenRoutingAffinityRequest(t, nil, session, 200, "", 200, f5AffinityA, false)
		setTokenRoutingAffinityBPriority(t, db, 30)
	}
}

func TestTokenRoutingAffinityKeepsResponsesStateInScope(t *testing.T) {
	setupTokenRoutingAffinity(t)
	preferB := &model.TokenRouting{Mode: model.TokenRouteModeSpecific, Groups: []string{f5AffinityGroup}, Providers: []string{"f5-b", "f5-a"}}
	const stateID = "resp_f5_origin"
	const softID = "resp_f5_soft_only"
	session := fmt.Sprintf(`"prompt_cache_key":%q`, softID)
	state := fmt.Sprintf(`"previous_response_id":%q`, stateID)
	runTokenRoutingAffinityRequest(t, nil, session, 200, stateID, 200, f5AffinityA, false)

	t.Run("actual_state_wins", func(t *testing.T) {
		runTokenRoutingAffinityRequest(t, preferB, state+","+session, 200, "", 200, f5AffinityA, true)
	})
	t.Run("scope_is_not_widened", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			route model.TokenRouting
		}{
			{"provider", model.TokenRouting{Mode: model.TokenRouteModeSpecific, Groups: []string{f5AffinityGroup}, Providers: []string{"f5-b"}}},
			{"excluded_group", model.TokenRouting{Mode: model.TokenRouteModeAuto, ExcludedGroups: []string{f5AffinityGroup}}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				runTokenRoutingAffinityRequest(t, &tc.route, state, 200, "", 503, 0, true)
			})
		}
		runTokenRoutingAffinityRequest(t, preferB, state, 200, "", 200, f5AffinityA, true)
	})
	t.Run("prompt_hint_cannot_resolve_missing_state", func(t *testing.T) {
		runTokenRoutingAffinityRequest(t, preferB, `"previous_response_id":"resp_f5_unknown",`+session, 200, "", 503, 0, true)
	})
	t.Run("same_literal_soft_key_is_not_state", func(t *testing.T) {
		runTokenRoutingAffinityRequest(t, preferB, fmt.Sprintf(`"previous_response_id":%q`, softID), 200, "", 503, 0, true)
	})
	t.Run("custom_state_alias_does_not_overwrite_soft_session", func(t *testing.T) {
		runTokenRoutingAffinityRequest(t, preferB, `"input":"new state"`, 200, softID, 200, f5AffinityB, false)
		runTokenRoutingAffinityRequest(t, nil, session, 200, "", 200, f5AffinityA, false)
		runTokenRoutingAffinityRequest(t, preferB, fmt.Sprintf(`"input":[{"type":"item_reference","id":%q}]`, softID), 200, "", 200, f5AffinityB, true)
	})
}
