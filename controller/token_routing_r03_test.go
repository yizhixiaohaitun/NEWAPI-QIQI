package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenRoutingR03ProvidersValidationAndModels(t *testing.T) {
	withSelfUseModeEnabled(t)

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldCache, oldRedis, oldBatch, oldErrorLog := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled
	oldGroups := setting.UserUsableGroups2JSONString()
	oldRatios := ratio_setting.GroupRatio2JSONString()
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = oldCache, oldRedis, oldBatch, oldErrorLog
		common.SetDatabaseTypes(oldMain, oldLog)
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldGroups))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
	})

	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	db := openRequestCompatibilitySQLite(t, ":memory:")
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.User{}, &model.Channel{}, &model.Ability{}, &model.Model{}, &model.Vendor{}))
	model.DB, model.LOG_DB = db, db
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled, constant.ErrorLogEnabled = false, false, false, false

	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"route-base":"Base","route-low":"Low","route-high":"High"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"route-base":1,"route-low":1,"route-high":2,"route-private":1}`))

	const (
		userID          = 3501
		managementToken = "r03-management-token"
	)
	require.NoError(t, db.Create(&model.User{
		Id:          userID,
		Username:    "route-r03-user",
		Group:       "route-base",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		AccessToken: common.GetPointer(managementToken),
		Quota:       1000000,
	}).Error)

	mapping := `{"model-alias":"model-hidden-target"}`
	lowPriority := int64(10)
	highPriority := int64(100)

	mappedChannel := model.Channel{
		Id:           3513,
		Type:         constant.ChannelTypeOpenAI,
		Key:          "local-mapped",
		Status:       common.ChannelStatusEnabled,
		Group:        "route-low",
		Models:       "model-alias,model-hidden-target",
		ModelMapping: &mapping,
		Tag:          common.GetPointer("provider:mapped"),
		Priority:     &lowPriority,
	}
	mappedChannel.SetOtherSettings(dto.ChannelOtherSettings{HideMappedModelTargets: true})

	channels := []model.Channel{
		{
			Id:       3511,
			Type:     constant.ChannelTypeOpenAI,
			Key:      "local-low",
			Status:   common.ChannelStatusEnabled,
			Group:    "route-low",
			Models:   "model-low,model-shared",
			Tag:      common.GetPointer("provider:low"),
			Priority: &lowPriority,
		},
		{
			Id:       3512,
			Type:     constant.ChannelTypeOpenAI,
			Key:      "local-untagged",
			Status:   common.ChannelStatusEnabled,
			Group:    "route-low",
			Models:   "model-untagged",
			Priority: &lowPriority,
		},
		mappedChannel,
		{
			Id:       3514,
			Type:     constant.ChannelTypeAnthropic,
			Key:      "local-high",
			Status:   common.ChannelStatusEnabled,
			Group:    "route-high",
			Models:   "model-high,model-shared,model-hidden-target",
			Tag:      common.GetPointer("provider:high"),
			Priority: &highPriority,
		},
		{
			Id:       3515,
			Type:     constant.ChannelTypeOpenAI,
			Key:      "local-private",
			Status:   common.ChannelStatusEnabled,
			Group:    "route-private",
			Models:   "model-private",
			Tag:      common.GetPointer("provider:private"),
			Priority: &highPriority,
		},
	}
	for _, ch := range channels {
		require.NoError(t, db.Create(&ch).Error)
		for _, m := range strings.Split(ch.Models, ",") {
			require.NoError(t, db.Create(&model.Ability{
				Group:     ch.Group,
				Model:     m,
				ChannelId: ch.Id,
				Enabled:   true,
				Priority:  ch.Priority,
			}).Error)
		}
	}

	engine := gin.New()
	engine.Use(sessions.Sessions("routing-r03-test", cookie.NewStore([]byte("routing-r03-secret"))))
	engine.GET("/api/token/routing/providers", middleware.UserAuth(), GetTokenRoutingProviders)
	engine.POST("/api/token/", middleware.UserAuth(), AddToken)
	engine.PUT("/api/token/", middleware.UserAuth(), UpdateToken)
	engine.GET("/v1/models", middleware.TokenAuth(), func(c *gin.Context) {
		ListModels(c, constant.ChannelTypeOpenAI)
	})

	manage := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+managementToken)
		r.Header.Set("New-Api-User", "3501")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		return w
	}

	queryProviders := func(query string) []string {
		path := "/api/token/routing/providers"
		if query != "" {
			path += "?" + query
		}
		res := manage(http.MethodGet, path, "")
		require.Equal(t, http.StatusOK, res.Code, res.Body.String())
		var payload struct {
			Success bool     `json:"success"`
			Data    []string `json:"data"`
		}
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &payload))
		require.True(t, payload.Success, res.Body.String())
		return payload.Data
	}

	// 1. Provider options follow selected groups and never leak unauthorized groups.
	assert.Equal(t, []string{"high", "low", "mapped"}, queryProviders(""))
	assert.Equal(t, []string{"low", "mapped"}, queryProviders("groups=route-low"))
	assert.Equal(t, []string{"high"}, queryProviders("groups=route-high"))
	assert.Equal(t, []string{"high", "low", "mapped"}, queryProviders("groups=route-low,route-high"))
	assert.Equal(t, []string{"high", "low", "mapped"}, queryProviders("group=route-low&group=route-high"))
	assert.Empty(t, queryProviders("groups=route-private"))
	assert.Equal(t, []string{"high"}, queryProviders("groups=route-high,route-private"))
	assert.Empty(t, queryProviders("groups="))
	assert.Equal(t, []string{"high", "low", "mapped"}, queryProviders("scope=auto"))
	assert.Equal(t, []string{"low", "mapped"}, queryProviders("scope=auto&excluded_groups=route-high&excluded_groups=route-private"))
	assert.Equal(t, []string{"high"}, queryProviders("scope=auto&groups=route-low,route-high&excluded_groups=route-low"))
	assert.Empty(t, queryProviders("scope=auto&excluded_groups=route-low,route-high"))

	// 2. Saving rejects specified providers outside selected groups and prioritized/excluded overlap.
	_, err := model.ParseTokenRouting(`{"mode":"specific","groups":["route-low"],"providers":["Low"],"ignored_providers":["low"]}`)
	require.Error(t, err)
	_, err = model.ParseTokenRouting(`{"mode":"auto","groups":["route-low"],"providers":["low"],"ignored_providers":["low"]}`)
	require.Error(t, err)

	postToken := func(name string, route *model.TokenRouting, modelLimits string) *httptest.ResponseRecorder {
		payload := map[string]any{
			"name":                 name,
			"unlimited_quota":      true,
			"model_limits_enabled": modelLimits != "",
			"model_limits":         modelLimits,
		}
		if route != nil {
			raw, err := common.Marshal(route)
			require.NoError(t, err)
			payload["routing"] = string(raw)
		}
		body, err := common.Marshal(payload)
		require.NoError(t, err)
		return manage(http.MethodPost, "/api/token/", string(body))
	}

	// Provider 'high' belongs to route-high, not route-low -> must be rejected when only route-low is selected.
	res := postToken("reject-outside-selected-group", &model.TokenRouting{
		Mode:      model.TokenRouteModeSpecific,
		Groups:    []string{"route-low"},
		Providers: []string{"high"},
		Strategy:  model.TokenRouteDefault,
	}, "")
	assert.Contains(t, res.Body.String(), `"success":false`)

	// Provider 'private' belongs to unauthorized group -> must be rejected.
	res = postToken("reject-private-provider", &model.TokenRouting{
		Mode:      model.TokenRouteModeSpecific,
		Groups:    []string{"route-low"},
		Providers: []string{"private"},
		Strategy:  model.TokenRouteDefault,
	}, "")
	assert.Contains(t, res.Body.String(), `"success":false`)

	// Overlap between providers and ignored_providers -> must be rejected.
	res = postToken("reject-overlap", &model.TokenRouting{
		Mode:             model.TokenRouteModeSpecific,
		Groups:           []string{"route-low"},
		Providers:        []string{"low"},
		IgnoredProviders: []string{"low"},
		Strategy:         model.TokenRouteDefault,
	}, "")
	assert.Contains(t, res.Body.String(), `"success":false`)

	// Valid multi-group specific routing key creation succeeds.
	res = postToken("valid-editable", &model.TokenRouting{
		Mode:      model.TokenRouteModeSpecific,
		Groups:    []string{"route-low", "route-high"},
		Providers: []string{"high"},
		Strategy:  model.TokenRouteDefault,
	}, "")
	require.Contains(t, res.Body.String(), `"success":true`)

	var editableToken model.Token
	require.NoError(t, db.Where("user_id = ? AND name = ?", userID, "valid-editable").Take(&editableToken).Error)

	putToken := func(tok model.Token, route *model.TokenRouting) *httptest.ResponseRecorder {
		rawRoute := ""
		if route != nil {
			encoded, err := common.Marshal(route)
			require.NoError(t, err)
			rawRoute = string(encoded)
		}
		body, err := common.Marshal(map[string]any{
			"id":                   tok.Id,
			"name":                 tok.Name,
			"unlimited_quota":      tok.UnlimitedQuota,
			"remain_quota":         tok.RemainQuota,
			"expired_time":         tok.ExpiredTime,
			"model_limits_enabled": tok.ModelLimitsEnabled,
			"model_limits":         tok.ModelLimits,
			"group":                tok.Group,
			"cross_group_retry":    tok.CrossGroupRetry,
			"routing":              rawRoute,
		})
		require.NoError(t, err)
		return manage(http.MethodPut, "/api/token/", string(body))
	}

	// Updating groups to only ["route-low"] while keeping provider ["high"] must be rejected.
	res = putToken(editableToken, &model.TokenRouting{
		Mode:      model.TokenRouteModeSpecific,
		Groups:    []string{"route-low"},
		Providers: []string{"high"},
		Strategy:  model.TokenRouteDefault,
	})
	assert.Contains(t, res.Body.String(), `"success":false`)

	// Updating ignored_providers to overlap with providers must be rejected.
	res = putToken(editableToken, &model.TokenRouting{
		Mode:             model.TokenRouteModeSpecific,
		Groups:           []string{"route-low", "route-high"},
		Providers:        []string{"high"},
		IgnoredProviders: []string{"high"},
		Strategy:         model.TokenRouteDefault,
	})
	assert.Contains(t, res.Body.String(), `"success":false`)

	// Verify stored routing was not corrupted by rejected updates.
	var storedAfterReject model.Token
	require.NoError(t, db.First(&storedAfterReject, editableToken.Id).Error)
	assert.Equal(t, editableToken.Routing, storedAfterReject.Routing)

	// 3. /v1/models reflects provider restrictions, ignored providers, owned_by, and preserves legacy behavior.
	fetchModels := func(tokenKey string) (map[string]dto.OpenAIModels, int) {
		r := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
		r.Header.Set("Authorization", "Bearer sk-"+tokenKey)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			return nil, w.Code
		}
		payload := decodeListModelsPayload(t, w)
		byID := make(map[string]dto.OpenAIModels, len(payload.Data))
		for _, item := range payload.Data {
			byID[item.Id] = item
		}
		return byID, w.Code
	}

	createAndFetch := func(name string, route *model.TokenRouting, modelLimits string) map[string]dto.OpenAIModels {
		res := postToken(name, route, modelLimits)
		require.Contains(t, res.Body.String(), `"success":true`, res.Body.String())
		var tok model.Token
		require.NoError(t, db.Where("user_id = ? AND name = ?", userID, name).Take(&tok).Error)
		models, code := fetchModels(tok.Key)
		require.Equal(t, http.StatusOK, code)
		return models
	}

	// (a) Auto mode with ignored provider "high":
	// - model-high is excluded
	// - model-shared remains visible and its owner falls back to "openai" (from provider:low) instead of ignored "anthropic" (from provider:high)
	// - model-hidden-target is hidden because its only remaining channel (provider:mapped) hides mapped targets
	// - model-untagged (channel without provider tag) remains visible in auto mode
	autoIgnoreHigh := createAndFetch("auto-ignore-high", &model.TokenRouting{
		Mode:             model.TokenRouteModeAuto,
		Groups:           []string{"route-low", "route-high"},
		Strategy:         model.TokenRouteDefault,
		IgnoredProviders: []string{"high"},
	}, "")
	assert.Contains(t, autoIgnoreHigh, "model-low")
	assert.Contains(t, autoIgnoreHigh, "model-shared")
	assert.Contains(t, autoIgnoreHigh, "model-untagged")
	assert.Contains(t, autoIgnoreHigh, "model-alias")
	assert.NotContains(t, autoIgnoreHigh, "model-high")
	assert.NotContains(t, autoIgnoreHigh, "model-hidden-target")
	assert.NotContains(t, autoIgnoreHigh, "model-private")
	assert.Equal(t, "openai", autoIgnoreHigh["model-shared"].OwnedBy)

	// (b) Specific mode with provider ["low"]:
	// - only models on provider:low ("model-low", "model-shared") are returned
	// - untagged channel ("model-untagged"), other providers ("model-alias", "model-high") are excluded
	specificLow := createAndFetch("specific-low", &model.TokenRouting{
		Mode:      model.TokenRouteModeSpecific,
		Groups:    []string{"route-low", "route-high"},
		Providers: []string{"low"},
		Strategy:  model.TokenRouteDefault,
	}, "")
	assert.Len(t, specificLow, 2)
	assert.Contains(t, specificLow, "model-low")
	assert.Contains(t, specificLow, "model-shared")
	assert.NotContains(t, specificLow, "model-untagged")
	assert.NotContains(t, specificLow, "model-alias")
	assert.NotContains(t, specificLow, "model-high")
	assert.Equal(t, "openai", specificLow["model-shared"].OwnedBy)

	// (c) Specific mode with provider order ["low", "high"] vs ["high", "low"]:
	// - both providers' models are visible, and model-shared owner follows the prioritized provider order
	specificLowFirst := createAndFetch("specific-low-first", &model.TokenRouting{
		Mode:      model.TokenRouteModeSpecific,
		Groups:    []string{"route-low", "route-high"},
		Providers: []string{"low", "high"},
		Strategy:  model.TokenRouteDefault,
	}, "")
	assert.Contains(t, specificLowFirst, "model-low")
	assert.Contains(t, specificLowFirst, "model-high")
	assert.Contains(t, specificLowFirst, "model-shared")
	assert.Equal(t, "openai", specificLowFirst["model-shared"].OwnedBy)

	specificHighFirst := createAndFetch("specific-high-first", &model.TokenRouting{
		Mode:      model.TokenRouteModeSpecific,
		Groups:    []string{"route-low", "route-high"},
		Providers: []string{"high", "low"},
		Strategy:  model.TokenRouteDefault,
	}, "")
	assert.Equal(t, "claude", specificHighFirst["model-shared"].OwnedBy)

	// (d) Custom routing combined with model_limits:
	// - model-high is in model_limits, but its provider "high" is ignored -> must not appear in /v1/models
	routedWithModelLimits := createAndFetch("routed-with-limits", &model.TokenRouting{
		Mode:             model.TokenRouteModeAuto,
		Groups:           []string{"route-low", "route-high"},
		Strategy:         model.TokenRouteDefault,
		IgnoredProviders: []string{"high"},
	}, "model-low,model-high")
	assert.Len(t, routedWithModelLimits, 1)
	assert.Contains(t, routedWithModelLimits, "model-low")
	assert.NotContains(t, routedWithModelLimits, "model-high")

	// (e) Legacy token without custom routing preserves existing single-group behavior.
	require.NoError(t, db.Create(&model.Token{
		UserId:         userID,
		Name:           "legacy-token",
		Key:            "legacykeyr03",
		Status:         common.TokenStatusEnabled,
		UnlimitedQuota: true,
		ExpiredTime:    -1,
		Group:          "route-low",
	}).Error)
	legacyModels, code := fetchModels("legacykeyr03")
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, legacyModels, "model-low")
	assert.Contains(t, legacyModels, "model-shared")
	assert.Contains(t, legacyModels, "model-untagged")
	assert.Contains(t, legacyModels, "model-alias")
	assert.NotContains(t, legacyModels, "model-hidden-target")
	assert.NotContains(t, legacyModels, "model-high")

	// A legacy client can edit this key without dropping its routing preferences.
	legacyEdit, err := common.Marshal(map[string]any{
		"id": editableToken.Id, "name": editableToken.Name, "unlimited_quota": true,
		"expired_time": editableToken.ExpiredTime, "group": "route-low", "cross_group_retry": true,
	})
	require.NoError(t, err)
	res = manage(http.MethodPut, "/api/token/", string(legacyEdit))
	require.Contains(t, res.Body.String(), `"success":true`, res.Body.String())
	var updated model.Token
	require.NoError(t, db.First(&updated, editableToken.Id).Error)
	assert.Equal(t, editableToken.Routing, updated.Routing)
	routedModels, code := fetchModels(updated.Key)
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, routedModels, "model-high")
	assert.NotContains(t, routedModels, "model-low")

	// Explicitly disabling custom routing restores the saved single group.
	res = putToken(updated, nil)
	require.Contains(t, res.Body.String(), `"success":true`, res.Body.String())
	require.NoError(t, db.First(&updated, editableToken.Id).Error)
	assert.Empty(t, updated.Routing)
	assert.Equal(t, "route-low", updated.Group)
	assert.True(t, updated.CrossGroupRetry)
	restoredModels, code := fetchModels(updated.Key)
	require.Equal(t, http.StatusOK, code)
	assert.Equal(t, legacyModels, restoredModels)

	// A one-click automatic route has no group allowlist, and exclusions survive editing.
	dynamicModels := createAndFetch("auto-current-groups", &model.TokenRouting{
		Mode:     model.TokenRouteModeAuto,
		Strategy: model.TokenRoutePrice,
	}, "")
	assert.Contains(t, dynamicModels, "model-low")
	assert.Contains(t, dynamicModels, "model-high")
	assert.NotContains(t, dynamicModels, "model-private")
	var dynamicKey, legacyAutoKey model.Token
	require.NoError(t, db.Where("user_id = ? AND name = ?", userID, "auto-current-groups").Take(&dynamicKey).Error)
	require.NoError(t, db.Where("user_id = ? AND name = ?", userID, "auto-ignore-high").Take(&legacyAutoKey).Error)
	res = putToken(dynamicKey, &model.TokenRouting{
		Mode:           model.TokenRouteModeAuto,
		Strategy:       model.TokenRoutePrice,
		ExcludedGroups: []string{"route-base", "route-high"},
	})
	require.Contains(t, res.Body.String(), `"success":true`, res.Body.String())
	dynamicModels, code = fetchModels(dynamicKey.Key)
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, dynamicModels, "model-low")
	assert.NotContains(t, dynamicModels, "model-high")
	assert.Equal(t, "openai", dynamicModels["model-shared"].OwnedBy)

	res = postToken("reject-all-exclusions", &model.TokenRouting{
		Mode:           model.TokenRouteModeAuto,
		ExcludedGroups: []string{"route-base", "route-low", "route-high"},
	}, "")
	assert.Contains(t, res.Body.String(), `"success":false`, res.Body.String())

	// Newly granted groups are picked up by the dynamic scope, not by an old allowlist.
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"route-base":"Base","route-low":"Low","route-high":"High","route-private":"Newly granted"}`))
	dynamicModels, code = fetchModels(dynamicKey.Key)
	require.Equal(t, http.StatusOK, code)
	assert.Contains(t, dynamicModels, "model-private")
	assert.NotContains(t, dynamicModels, "model-high")
	oldAutoModels, code := fetchModels(legacyAutoKey.Key)
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, oldAutoModels, "model-private")

	// If all remaining permitted groups are excluded, never fall back to them.
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"route-base":"Base","route-high":"High"}`))
	_, code = fetchModels(dynamicKey.Key)
	assert.Equal(t, http.StatusForbidden, code)
}
