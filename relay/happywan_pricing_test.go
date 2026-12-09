package relay

import (
	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http/httptest"
	"testing"
)

func TestHappyWanResolutionPrices(t *testing.T) {
	old := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(old)) })
	apply := func(s string) { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(s)) }
	info := &relaycommon.RelayInfo{OriginModelName: "happywan", UsingGroup: "default", UserGroup: "default"}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/async/tasks", nil)
	apply(`{"happywan":0.2,"happywan-480p-per-video":0.41,"happywan-720p-per-video":0.72,"happywan-1080p-per-video":1.08}`)
	for _, v := range []struct {
		name  string
		price float64
	}{{"480P", 0.41}, {"720p", 0.72}, {"1080P", 1.08}} {
		for _, seconds := range []int{4, 10} {
			c.Set("task_request", relaycommon.TaskSubmitReq{Input: map[string]any{"resolution": v.name, "duration": seconds}})
			p, f, e := happyWanTaskPrice(c, info)
			require.NoError(t, e)
			require.True(t, f)
			require.True(t, p.UsePrice)
			require.Equal(t, v.price, p.ModelPrice)
			require.Equal(t, int(v.price*common.QuotaPerUnit*p.GroupRatioInfo.GroupRatio), p.Quota)
		}
	}
	c.Set("task_request", relaycommon.TaskSubmitReq{Size: "1080P", Resolution: "480P"})
	_, _, e := happyWanTaskPrice(c, info)
	require.Error(t, e)
	apply(`{"happywan":0.2,"happywan-480p-per-video":0.41}`)
	c.Set("task_request", relaycommon.TaskSubmitReq{Size: "1080P"})
	_, _, e = happyWanTaskPrice(c, info)
	require.ErrorContains(t, e, "not configured")
	apply(`{"happywan":0.2}`)
	_, _, e = happyWanTaskPrice(c, info)
	require.Error(t, e)
	c.Request = httptest.NewRequest("POST", "/v1/videos", nil)
	p, f, e := happyWanTaskPrice(c, info)
	require.NoError(t, e)
	require.False(t, f)
	require.Equal(t, 0.2, p.ModelPrice)
}
