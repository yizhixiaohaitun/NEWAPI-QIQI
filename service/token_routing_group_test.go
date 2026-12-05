package service

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSelectTokenRoutingGroupForLockedChannel(t *testing.T) {
	groups := []string{"expensive", "cheap", "unavailable"}
	prices := map[string]float64{"expensive": 2, "cheap": 1, "unavailable": 0.5}
	eligible := func(group string) bool { return group != "unavailable" }
	price := func(group string) float64 { return prices[group] }

	require.Equal(t, "cheap", selectTokenRoutingGroup(groups, model.TokenRoutePrice, eligible, price), "price strategy should bill the lowest applicable group on the locked channel")
	require.Equal(t, "expensive", selectTokenRoutingGroup(groups, model.TokenRouteLatency, eligible, price), "non-price strategies must retain the configured candidate order")
	require.Empty(t, selectTokenRoutingGroup(groups, model.TokenRoutePrice, func(string) bool { return false }, price), "a channel outside every usable group must not be matched")
}

func TestMidjourneyRejectsInvalidLockedChannelProxyBeforeOutbound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	called := make(chan struct{}, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called <- struct{}{}
		w.Write([]byte(`{"code":1}`))
	}))
	defer upstream.Close()

	request := httptest.NewRequest(http.MethodPost, "/mj/submit/imagine", strings.NewReader(`{"prompt":"test"}`))
	request.Header.Set("Content-Type", "application/json")
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = request
	common.SetContextKey(ctx, constant.ContextKeyChannelSetting, dto.ChannelSettings{Proxy: "file://invalid-proxy"})

	_, _, err := DoMidjourneyHttpRequest(ctx, time.Second, upstream.URL)
	require.Error(t, err)
	select {
	case <-called:
		t.Fatal("invalid locked-channel proxy must be rejected before contacting the upstream")
	default:
	}
}
