package controller

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type registrationRestoreCacheFault struct {
	key      string
	blockDel bool
	attempts int
}

func (h *registrationRestoreCacheFault) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	if cmd.Name() == "del" && len(cmd.Args()) == 2 && cmd.Args()[1] == h.key {
		h.attempts++
		if h.blockDel {
			return ctx, errors.New("fixture: cannot invalidate the user cache")
		}
	}
	return ctx, nil
}
func (*registrationRestoreCacheFault) AfterProcess(context.Context, redis.Cmder) error { return nil }
func (*registrationRestoreCacheFault) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*registrationRestoreCacheFault) AfterProcessPipeline(context.Context, []redis.Cmder) error {
	return nil
}

func TestXingaiVerifiedRedisAdminRestore(t *testing.T) {
	addr := os.Getenv("TEST_XINGAI_REDIS_ADDR")
	if addr == "" {
		t.Skip("set TEST_XINGAI_REDIS_ADDR to a dedicated local Redis test server")
	}
	host, _, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	require.True(t, net.ParseIP(host).IsLoopback(), "this fixture must not connect to shared Redis")
	f := newAutoTieredHTTPFixture(t, autoTieredLow, autoTieredHigh, 0)
	oldPolicy, oldRedis, oldRDB := model.RegistrationPolicy, common.RedisEnabled, common.RDB
	model.RegistrationPolicy = model.VerifiedRegistrationPolicy
	t.Cleanup(func() { model.RegistrationPolicy = oldPolicy })
	const cacheKey = "user:1"
	tokenKey := "token:" + common.GenerateHMAC(autoTieredKey)
	client := redis.NewClient(&redis.Options{Addr: addr, DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second})
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	ctx := context.Background()
	n, err := client.Exists(ctx, cacheKey, tokenKey).Result()
	require.NoError(t, err)
	require.Zero(t, n, "Redis fixture keys must be unused")
	fault := &registrationRestoreCacheFault{key: cacheKey}
	client.AddHook(fault)
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = oldRedis, oldRDB
		assert.NoError(t, client.Del(ctx, cacheKey, tokenKey).Err())
	})

	var u model.User
	require.NoError(t, f.db.First(&u, 1).Error)
	require.NoError(t, common.RedisHSetObj(cacheKey, u.ToBaseUser(), time.Minute))
	var token model.Token
	require.NoError(t, f.db.First(&token, 2).Error)
	require.NoError(t, token.Update()) // Use the normal, versioned token cache format.

	r := gin.New()
	r.GET("/fixture", middleware.TokenAuth(), func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/manage", func(c *gin.Context) {
		c.Set("id", 77)
		c.Set("role", common.RoleRootUser)
		ManageUser(c)
	})
	check := func() int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/fixture", nil)
		req.Header.Set("Authorization", "Bearer sk-"+autoTieredKey)
		r.ServeHTTP(w, req)
		return w.Code
	}
	require.Equal(t, http.StatusOK, check())
	// Simulate a previously stopped account. The preview itself cannot write.
	require.NoError(t, f.db.Model(&u).Updates(map[string]any{"status": common.UserStatusDisabled, "account_qualified_at": -2}).Error)
	require.Equal(t, http.StatusForbidden, check(), "an enabled stale cache cannot bypass a committed stop")
	require.NoError(t, client.HSet(ctx, cacheKey, "Status", common.UserStatusDisabled).Err())
	fault.blockDel = true
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/manage", strings.NewReader(`{"id":1,"action":"enable"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"success":true`, "a committed restore must not report a Redis fault as a failed restore")
	require.Equal(t, 1, fault.attempts)
	status, err := client.HGet(ctx, cacheKey, "Status").Int()
	require.NoError(t, err)
	require.Equal(t, common.UserStatusDisabled, status, "the next API call really encounters the stale cache")
	require.Equal(t, http.StatusOK, check())
	require.Equal(t, 2, fault.attempts, "a cache conflict reads SQL and retries invalidation")
	fault.blockDel = false
	require.Equal(t, http.StatusOK, check())
	require.ErrorIs(t, client.HGet(ctx, cacheKey, "Status").Err(), redis.Nil, "the next successful attempt clears the stale cache")
	var stored model.User
	require.NoError(t, f.db.Unscoped().Take(&stored, u.Id).Error)
	assert.Equal(t, common.UserStatusEnabled, stored.Status)
	assert.Equal(t, int64(-3), stored.AccountQualifiedAt)
	assert.Equal(t, u.Quota, stored.Quota)
	assert.Equal(t, u.UsedQuota, stored.UsedQuota)
	assert.False(t, stored.DeletedAt.Valid)

	require.NoError(t, f.db.Model(&u).Updates(map[string]any{"status": common.UserStatusDisabled, "account_qualified_at": -10, "role": common.RoleCommonUser}).Error)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/manage", strings.NewReader(`{"id":1,"action":"enable"}`)))
	require.Contains(t, w.Body.String(), `"success":true`)
	require.NoError(t, f.db.Take(&stored, u.Id).Error)
	require.Equal(t, int64(-3), stored.AccountQualifiedAt)
	require.Equal(t, common.UserStatusEnabled, stored.Status)
	require.NoError(t, client.Del(ctx, cacheKey).Err())
	require.NoError(t, client.HSet(ctx, cacheKey, "Quota", -123).Err())
	q, e := model.GetUserQuota(u.Id, false)
	require.NoError(t, e)
	require.Equal(t, stored.Quota, q)
	require.NoError(t, common.RedisHSetObj(cacheKey, stored.ToBaseUser(), time.Minute))
	require.NoError(t, client.HSet(ctx, cacheKey, "Quota", 0).Err())
	q, e = model.GetUserQuota(u.Id, false)
	require.NoError(t, e)
	require.Equal(t, stored.Quota, q)
	require.NoError(t, client.HSet(ctx, cacheKey, "Quota", stored.Quota+5000).Err())
	require.ErrorIs(t, model.ReserveWalletForBilling(u.Id, stored.Quota+1), model.ErrWalletReservation)
	q, e = model.GetUserQuota(u.Id, false)
	require.NoError(t, e)
	require.Equal(t, stored.Quota, q)
}
