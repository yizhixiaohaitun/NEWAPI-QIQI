package router

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLiveModelProbeManagementAPI(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	// Start with a pre-migration table: the new source column must be NULL
	// for the original manual probe, which can still be listed and removed.
	type legacyProbe struct {
		Id         int    `gorm:"primaryKey"`
		ChannelId  int    `gorm:"index"`
		Conclusion string `gorm:"type:varchar(24);index"`
	}
	legacy := legacyProbe{ChannelId: 81, Conclusion: "passed"}
	require.NoError(t, db.Table("model_probe_results").AutoMigrate(&legacy))
	require.NoError(t, db.Table("model_probe_results").Create(&legacy).Error)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Option{}, &model.ModelProbeResult{}, &model.CasbinRule{}, &model.AuthzRole{}))

	previousSettings, err := common.Marshal(operation_setting.GetLiveModelProbeSettings())
	require.NoError(t, err)
	oldDB, oldMaster := model.DB, common.IsMasterNode
	model.DB = db
	common.IsMasterNode = false
	common.OptionMapRWMutex.Lock()
	oldOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		model.DB, common.IsMasterNode = oldDB, oldMaster
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldOptions
		common.OptionMapRWMutex.Unlock()
		require.NoError(t, operation_setting.SetLiveModelProbeSettings(string(previousSettings)))
	})
	require.NoError(t, operation_setting.SetLiveModelProbeSettings(`{}`))
	require.NoError(t, authz.Init(db))
	common.IsMasterNode = oldMaster
	admin := model.User{Username: "probe-api-admin", Role: common.RoleAdminUser, Status: common.UserStatusEnabled}
	admin.SetAccessToken("model-probe-test-token")
	require.NoError(t, db.Create(&admin).Error)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(sessions.Sessions("model-probe-test", cookie.NewStore([]byte("model-probe-test-secret"))))
	// Keep the real auth and permission middleware; skip only unrelated async
	// audit writes, which otherwise outlive the in-memory database fixture.
	engine.Use(func(c *gin.Context) { common.SetContextKey(c, constant.ContextKeyAuditLogged, true) })
	registerChannelRoutes(engine.Group("/api"))

	const historyPath = "/api/channel/model_probe"
	const settingsPath = historyPath + "/settings"
	request := func(method, path, body string, authenticated bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if authenticated {
			req.Header.Set("Authorization", "Bearer "+admin.GetAccessToken())
			req.Header.Set("New-Api-User", strconv.Itoa(admin.Id))
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}

	t.Run("permissions", func(t *testing.T) {
		for _, route := range []struct {
			method string
			path   string
			action string
		}{
			{http.MethodGet, historyPath, authz.ActionRead},
			{http.MethodGet, settingsPath, authz.ActionRead},
			{http.MethodPut, settingsPath, authz.ActionWrite},
			{http.MethodDelete, historyPath + "?source=live", authz.ActionOperate},
		} {
			assert.Equal(t, http.StatusUnauthorized, request(route.method, route.path, `{}`, false).Code)
			for _, grant := range []string{authz.ActionRead, authz.ActionWrite, authz.ActionOperate} {
				require.NoError(t, authz.SetUserPermissions(admin.Id, authz.PermissionsMap{authz.ResourceChannel: {grant: true}}))
				want := http.StatusForbidden
				if route.action == grant {
					want = http.StatusOK
				}
				out := request(route.method, route.path, `{}`, true)
				assert.Equal(t, want, out.Code, "%s %s with %s: %s", route.method, route.path, grant, out.Body.String())
			}
		}
	})
	require.NoError(t, authz.SetUserPermissions(admin.Id, authz.PermissionsMap{authz.ResourceChannel: {
		authz.ActionRead: true, authz.ActionWrite: true, authz.ActionOperate: true,
	}}))

	t.Run("settings", func(t *testing.T) {
		before := decodeModelProbeAPI[operation_setting.LiveModelProbeSettings](t, request(http.MethodGet, settingsPath, "", true))
		assert.False(t, before.Enabled)
		assert.Equal(t, "selected_channels", before.Scope)
		assert.NotNil(t, before.ChannelPolicies)

		const payload = `{"enabled":true,"scope":"all_channels","threshold_percent":40,"skip_enforce_on_media":false,"default_alert_enabled":false,"channel_policies":{"81":{"enforce_enabled":true}}}`
		updated := decodeModelProbeAPI[operation_setting.LiveModelProbeSettings](t, request(http.MethodPut, settingsPath, payload, true))
		assert.Equal(t, operation_setting.LiveModelProbeSettings{
			Enabled: true, Scope: "all_channels", ThresholdPercent: 40, MinDeltaTokens: 200, NotifyCooldownMinutes: 15,
			ChannelPolicies: map[string]operation_setting.ChannelLiveProbePolicy{"81": {EnforceEnabled: true}},
		}, updated)

		var rows []model.Option
		require.NoError(t, db.Find(&rows).Error)
		require.Len(t, rows, 1)
		assert.Equal(t, operation_setting.LiveModelProbeSettingOption, rows[0].Key)
		stored, err := common.Marshal(updated)
		require.NoError(t, err)
		assert.JSONEq(t, string(stored), rows[0].Value)

		out := request(http.MethodPut, settingsPath, `{"min_delta_tokens":9}`, true)
		assert.Equal(t, http.StatusBadRequest, out.Code)
		assert.Contains(t, out.Body.String(), "min_delta_tokens")
		assert.Equal(t, updated, decodeModelProbeAPI[operation_setting.LiveModelProbeSettings](t, request(http.MethodGet, settingsPath, "", true)))

		// Simulate cold in-memory state and exercise the database startup loader.
		require.NoError(t, operation_setting.SetLiveModelProbeSettings(`{}`))
		model.InitOptionMap()
		assert.Equal(t, updated, decodeModelProbeAPI[operation_setting.LiveModelProbeSettings](t, request(http.MethodGet, settingsPath, "", true)))
		_, policy, enabled := operation_setting.ResolveLiveModelProbePolicy(81)
		assert.True(t, enabled)
		assert.True(t, policy.EnforceEnabled)
	})

	t.Run("history", func(t *testing.T) {
		expected := 25
		live := model.ModelProbeResult{ChannelId: 81, Source: "live", Conclusion: "suspicious", IsStream: true,
			RewrittenTokens: &expected, ActionTaken: "stream_rewritten", Notified: true, RequestId: "stream-request-1"}
		require.NoError(t, model.CreateModelProbeResult(&live))
		require.NoError(t, model.CreateModelProbeResult(&model.ModelProbeResult{ChannelId: 82, Source: "live", Conclusion: "suspicious"}))
		require.NoError(t, model.CreateModelProbeResult(&model.ModelProbeResult{ChannelId: 81, Source: "live", Conclusion: "failed"}))
		require.NoError(t, model.CreateModelProbeResult(&model.ModelProbeResult{ChannelId: 81, Source: "active", Conclusion: "suspicious"}))
		require.NoError(t, model.CreateModelProbeResult(&model.ModelProbeResult{ChannelId: 81, Conclusion: "passed"})) // legacy empty source

		all := decodeModelProbeAPI[modelProbeHistory](t, request(http.MethodGet, historyPath, "", true))
		require.Len(t, all.Results, 6)
		require.NotNil(t, all.Summary.TotalChecked)
		assert.Equal(t, service.LiveModelProbeTotalChecked(), *all.Summary.TotalChecked)
		limited := decodeModelProbeAPI[modelProbeHistory](t, request(http.MethodGet, historyPath+"?limit=1", "", true))
		assert.Len(t, limited.Results, 1)
		filtered := decodeModelProbeAPI[modelProbeHistory](t, request(http.MethodGet, historyPath+"?source=live&channel_id=81&conclusion=suspicious", "", true))
		require.Len(t, filtered.Results, 1)
		assert.Equal(t, live, filtered.Results[0])
		assert.Equal(t, all.Summary.TotalChecked, filtered.Summary.TotalChecked)
		active := decodeModelProbeAPI[modelProbeHistory](t, request(http.MethodGet, historyPath+"?source=active", "", true))
		require.Len(t, active.Results, 3)
		var activeIDs []int
		for _, row := range active.Results {
			assert.Equal(t, "active", row.Source)
			activeIDs = append(activeIDs, row.Id)
		}
		assert.Contains(t, activeIDs, legacy.Id)

		for _, query := range []string{"?source=typo", "?source=", "?source=all&source=live", "?source=%ZZ", "?source%5B%5D=live"} {
			assert.Equal(t, http.StatusBadRequest, request(http.MethodDelete, historyPath+query, "", true).Code, query)
		}
		deleted := decodeModelProbeAPI[map[string]int64](t, request(http.MethodDelete, historyPath+"?source=active", "", true))
		assert.Equal(t, int64(3), deleted["deleted"])
		remaining := decodeModelProbeAPI[modelProbeHistory](t, request(http.MethodGet, historyPath, "", true))
		require.Len(t, remaining.Results, 3)
		for _, row := range remaining.Results {
			assert.Equal(t, "live", row.Source)
		}
		deleted = decodeModelProbeAPI[map[string]int64](t, request(http.MethodDelete, historyPath+"?source=live", "", true))
		assert.Equal(t, int64(3), deleted["deleted"])
		require.NoError(t, model.CreateModelProbeResult(&model.ModelProbeResult{ChannelId: 81, Source: "active", Conclusion: "passed"}))
		deleted = decodeModelProbeAPI[map[string]int64](t, request(http.MethodDelete, historyPath+"?source=all", "", true))
		assert.Equal(t, int64(1), deleted["deleted"])
		empty := decodeModelProbeAPI[modelProbeHistory](t, request(http.MethodGet, historyPath, "", true))
		assert.Empty(t, empty.Results)
		assert.NotNil(t, empty.Results)
		assert.Equal(t, all.Summary.TotalChecked, empty.Summary.TotalChecked)
	})
}

type modelProbeHistory struct {
	Results []model.ModelProbeResult `json:"results"`
	Summary struct {
		TotalChecked *int64 `json:"total_checked"`
	} `json:"summary"`
}

func decodeModelProbeAPI[T any](t *testing.T, recorder *httptest.ResponseRecorder) T {
	t.Helper()
	require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
	var envelope struct {
		Success bool `json:"success"`
		Data    T    `json:"data"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &envelope))
	require.True(t, envelope.Success, recorder.Body.String())
	return envelope.Data
}
