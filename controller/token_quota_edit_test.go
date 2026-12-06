package controller

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestUpdateTokenRoutingAndQuotaDoNotOverwriteUsage(t *testing.T) {
	db, _ := setupRequestCompatibilityAPI(t)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "quota-edit-fixture", AffCode: "qe", Group: "default"}).Error)
	token := seedToken(t, db, 1, "quota-settings", "local-key-quota-settings")
	require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false, "model_limits": "keep-this", "model_limits_enabled": true}).Error)
	detailPath := "/api/token/" + strconv.Itoa(token.Id)
	ctx, recorder := newAuthenticatedContext(t, http.MethodGet, detailPath, nil, 1)
	ctx.Params = gin.Params{{Key: "id", Value: strconv.Itoa(token.Id)}}
	GetToken(ctx)
	opened := decodeAPIResponse(t, recorder)
	require.True(t, opened.Success, opened.Message)
	var snapshot model.Token
	require.NoError(t, common.Unmarshal(opened.Data, &snapshot))
	require.Equal(t, 100, snapshot.RemainQuota)
	require.False(t, snapshot.UnlimitedQuota)
	require.NoError(t, model.DecreaseTokenQuota(token.Id, token.Key, 30))

	save := func(user int, body map[string]any) tokenAPIResponse {
		t.Helper()
		body["id"] = token.Id
		ctx, recorder := newAuthenticatedContext(t, http.MethodPut, "/api/token/", body, user)
		UpdateToken(ctx)
		return decodeAPIResponse(t, recorder)
	}
	const price = `{"mode":"auto","strategy":"price"}`
	const speed = `{"mode":"auto","strategy":"latency"}`
	check := func(quota, used int, unlimited bool, strategy string, response ...tokenAPIResponse) {
		t.Helper()
		var stored model.Token
		require.NoError(t, db.First(&stored, token.Id).Error)
		require.Equal(t, quota, stored.RemainQuota)
		require.Equal(t, used, stored.UsedQuota)
		require.Equal(t, unlimited, stored.UnlimitedQuota)
		require.Equal(t, "keep-this", stored.ModelLimits)
		require.True(t, stored.ModelLimitsEnabled)
		routing, err := model.ParseTokenRouting(stored.Routing)
		require.NoError(t, err)
		require.NotNil(t, routing)
		require.Equal(t, strategy, routing.Strategy)
		if len(response) != 0 {
			var saved model.Token
			require.True(t, response[0].Success, response[0].Message)
			require.NoError(t, common.Unmarshal(response[0].Data, &saved))
			require.Equal(t, stored.RemainQuota, saved.RemainQuota)
			require.Equal(t, stored.UsedQuota, saved.UsedQuota)
		}
	}
	// Older cached forms include both top-level quota fields even for routing.
	result := save(1, map[string]any{"routing": price, "remain_quota": snapshot.RemainQuota, "unlimited_quota": true})
	check(70, 30, false, model.TokenRoutePrice, result)
	// A cached editor from before routing also sent the old balance when
	// changing unrelated settings; it must not restore already-used quota.
	result = save(1, map[string]any{"name": "legacy editor", "remain_quota": snapshot.RemainQuota, "unlimited_quota": snapshot.UnlimitedQuota})
	check(70, 30, false, model.TokenRoutePrice, result)
	var saved model.Token
	require.NoError(t, common.Unmarshal(result.Data, &saved))
	require.Equal(t, "legacy editor", saved.Name)
	// New forms do not send an unchanged value, even for ordinary saves.
	result = save(1, map[string]any{"name": "ordinary settings"})
	check(70, 30, false, model.TokenRoutePrice, result)

	quota := func(old int, unlimited bool, changes map[string]any) map[string]any {
		changes["expected_remain_quota"] = old
		changes["expected_unlimited_quota"] = unlimited
		return changes
	}
	result = save(1, map[string]any{"routing": speed, "quota_update": quota(100, false, map[string]any{"remain_quota": 120})})
	require.False(t, result.Success)
	require.Contains(t, result.Message, "额度已变动")
	check(70, 30, false, model.TokenRoutePrice)
	result = save(2, map[string]any{"routing": speed, "quota_update": quota(70, false, map[string]any{"remain_quota": 120})})
	require.False(t, result.Success)
	check(70, 30, false, model.TokenRoutePrice)

	result = save(1, map[string]any{"routing": speed, "quota_update": quota(70, false, map[string]any{"remain_quota": 120})})
	check(120, 30, false, model.TokenRouteLatency, result)
	result = save(1, map[string]any{"quota_update": quota(120, false, map[string]any{"unlimited_quota": true})})
	check(120, 30, true, model.TokenRouteLatency, result)
	result = save(1, map[string]any{"quota_update": quota(120, true, map[string]any{"unlimited_quota": false, "remain_quota": 0})})
	check(0, 30, false, model.TokenRouteLatency, result)
	// An explicit quota-only management call that predates routing is still supported.
	result = save(1, map[string]any{"remain_quota": 17})
	check(17, 30, false, model.TokenRouteLatency, result)
}
