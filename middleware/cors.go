package middleware

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
)

func CORS() gin.HandlerFunc {
	config := cors.DefaultConfig()
	config.AllowAllOrigins = true
	config.AllowCredentials = true
	config.AllowMethods = []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"}
	config.AllowHeaders = []string{"*"}
	standard := cors.New(config)
	// Fetch does not include Authorization in the wildcard for a preflight.
	// Explicitly allow it for browser SDP negotiation only.
	config.AllowHeaders = []string{"*", "Authorization", "Content-Type"}
	realtime := cors.New(config)
	return func(c *gin.Context) {
		if c.Request.URL.Path == "/v1/realtime/calls" || c.Request.URL.Path == "/v1/realtime/client_secrets" {
			realtime(c)
			return
		}
		standard(c)
	}
}

func Version() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-New-Api-Version", common.Version)
		c.Next()
	}
}
