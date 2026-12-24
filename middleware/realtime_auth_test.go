package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealtimeSecretExpiration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		issuer, _ := gin.CreateTestContext(httptest.NewRecorder())
		issuer.Set("id", 1)
		issuer.Set("token_id", 1)
		issuer.Set("token_key", "test-parent")
		expires := time.Now().Add(10 * time.Second)
		secret, ok := IssueRealtimeSecret(issuer, `{"type":"realtime","model":"talk"}`, expires.Unix())
		require.True(t, ok)
		// Advance virtual time exactly to the boundary; no wall-clock wait.
		<-time.After(time.Until(expires))
		engine := gin.New()
		engine.POST("/v1/realtime/calls", RealtimeTokenAuth, func(*gin.Context) { t.Error("expired grant reached the handler") })
		req := httptest.NewRequest(http.MethodPost, "/v1/realtime/calls", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		res := httptest.NewRecorder()
		engine.ServeHTTP(res, req)
		assert.Equal(t, http.StatusUnauthorized, res.Code)
		assert.Equal(t, "no-store", res.Header().Get("Cache-Control"))
		assert.NotContains(t, res.Body.String(), secret)
	})
}
