package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestGuardTrafficSeparatesAdmissionAndOutcome(t *testing.T) {
	var w relayWindow
	w.record(100, false, false)
	w.record(101, true, false)
	w.record(102, false, false)
	w.record(103, true, true)
	assert.Equal(t, &RelayTraffic{Arrivals: 2, Rejected: 2, Fast: 1}, w.snapshot(159))
	w.record(160, false, false)
	assert.Equal(t, &RelayTraffic{Arrivals: 2, Rejected: 2, Fast: 1}, w.snapshot(160))
	assert.Equal(t, &RelayTraffic{Arrivals: 1, Rejected: 1, Fast: 1}, w.snapshot(162))
	assert.Equal(t, &RelayTraffic{Arrivals: 1}, w.snapshot(163))
	assert.Equal(t, &RelayTraffic{}, w.snapshot(220))
}

func TestGuardTrafficMeasureHTTP(t *testing.T) {
	setupGuard(t)
	r := gin.New()
	r.Use(MeasureRelayTraffic)
	r.POST("/v1/chat/completions", func(c *gin.Context) { c.Set(fastDenialKey, true); c.AbortWithStatus(http.StatusTooManyRequests) })
	r.GET("/v1beta/models", func(c *gin.Context) { c.AbortWithStatus(http.StatusUnauthorized) })
	r.GET("/api/status", func(c *gin.Context) { c.Status(http.StatusOK) })
	before := relayTraffic.snapshot(time.Now().Unix())
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/chat/completions", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/v1beta/models", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/api/status", nil))
	after := relayTraffic.snapshot(time.Now().Unix())
	assert.Equal(t, before.Arrivals+2, after.Arrivals)
	assert.Equal(t, before.Rejected+1, after.Rejected)
	assert.Equal(t, before.Fast+1, after.Fast)
}
