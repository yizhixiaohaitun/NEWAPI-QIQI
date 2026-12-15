package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGuardHTTPChargeAfterAuthentication(t *testing.T) {
	f := newAutoTieredHTTPFixture(t, autoTieredLow, autoTieredHigh, 0)
	f.upstream(101, autoTieredLow, 200, 8, "only once")
	old := model.RegistrationPolicy
	model.RegistrationPolicy = "total72"
	t.Cleanup(func() { model.RegistrationPolicy = old })
	require.NoError(t, f.db.AutoMigrate(&model.TopUp{}, &model.SubscriptionOrder{}, &model.UserSubscription{}))
	require.NoError(t, model.SetUserQuota(1, 0))
	r := gin.New()
	credit := false
	r.POST(autoTieredChatPath, func(c *gin.Context) {
		defer common.CleanupBodyStorage(c)
		c.Set(common.RequestIdKey, autoTieredRequestID)
		c.Next()
	}, middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) {
		if credit {
			require.NoError(t, model.IncreaseUserQuota(1, autoTieredBalance, true))
			credit = false
		}
		Relay(c, types.RelayFormatOpenAI)
	})
	request := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, autoTieredChatPath, strings.NewReader(`{"model":"`+autoTieredModel+`","max_tokens":16,"messages":[{"role":"user","content":"fixture"}]}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-"+autoTieredKey)
		r.ServeHTTP(w, req)
		return w
	}
	first := request()
	require.Equal(t, 429, first.Code)
	assert.Empty(t, first.Header().Get("Retry-After"))
	second := request()
	require.Equal(t, 429, second.Code)
	assert.NotEmpty(t, second.Header().Get("Retry-After"))
	assert.NotContains(t, second.Body.String(), "????")
	assert.Empty(t, f.attempts)
	credit = true
	paid := request()
	require.Equal(t, 200, paid.Code)
	assert.Empty(t, paid.Header().Get("Retry-After"))
	f.assertPreConsume(autoTieredLow, 101)
	f.assertSettlement(101, autoTieredLow, 8, 40)
	require.NoError(t, f.db.Model(&model.User{}).Where("id=1").Update("status", common.UserStatusDisabled).Error)
	assert.Equal(t, 403, request().Code)
	assert.Len(t, f.attempts, 1)
}

func TestTotalReviewHTTPDisableAndAdminRestore(t *testing.T) {
	f := newAutoTieredHTTPFixture(t, autoTieredLow, autoTieredHigh, 0)
	old := model.RegistrationPolicy
	model.RegistrationPolicy = "total72"
	t.Cleanup(func() { model.RegistrationPolicy = old })
	require.NoError(t, f.db.AutoMigrate(&model.TopUp{}, &model.SubscriptionOrder{}, &model.UserSubscription{}, &model.Task{}, &model.Midjourney{}))
	now := time.Unix(1800000000, 0)
	require.NoError(t, f.db.Model(&model.User{}).Where("id=1").Updates(map[string]any{
		"role": common.RoleCommonUser, "created_at": now.Add(-72 * time.Hour).Unix(), "account_review_tracked": true,
		"account_qualified_at": -1, "quota": int(common.QuotaPerUnit),
	}).Error)
	r := gin.New()
	r.GET("/fixture", middleware.TokenAuth(), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/manage", func(c *gin.Context) { c.Set("role", common.RoleRootUser); ManageUser(c) })
	check := func() int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/fixture", nil)
		req.Header.Set("Authorization", "Bearer sk-"+autoTieredKey)
		r.ServeHTTP(w, req)
		return w.Code
	}
	require.Equal(t, http.StatusOK, check())
	batch, err := model.ReviewRegistrations(context.Background(), now, 0, 200, false)
	require.NoError(t, err)
	require.Equal(t, []int{1}, batch.Suspensions)
	require.Equal(t, http.StatusForbidden, check())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/manage", strings.NewReader(`{"id":1,"action":"enable"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"success":true`)
	batch, err = model.ReviewRegistrations(context.Background(), now.Add(time.Minute), 0, 200, false)
	require.NoError(t, err)
	assert.Empty(t, batch.Suspensions)
	assert.Equal(t, http.StatusOK, check())
}
