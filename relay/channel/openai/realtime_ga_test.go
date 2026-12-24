package openai

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRealtimeGAConversationHandshake(t *testing.T) {
	for _, tc := range []struct {
		name, base, want string
		optIn, beta      bool
	}{
		{"official default", "", "wss://api.openai.com/v1/realtime?model=gpt-realtime", false, false},
		{"official", "https://api.openai.com/", "wss://api.openai.com/v1/realtime?model=gpt-realtime", false, false},
		{"compatible", "https://compat.example", "wss://compat.example/v1/realtime?model=gpt-realtime", true, false},
		{"legacy", "https://compat.example", "wss://compat.example/v1/realtime?model=alias", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: tc.base, ApiKey: "fixture", UpstreamModelName: "gpt-realtime", ChannelOtherSettings: dto.ChannelOtherSettings{RealtimeGA: tc.optIn}},
				RelayMode:   relayconstant.RelayModeRealtime, OriginModelName: "alias", RequestURLPath: "/v1/realtime?model=alias",
			}
			a := &Adaptor{}
			endpoint, err := a.GetRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, tc.want, endpoint)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodGet, info.RequestURLPath, nil)
			h := http.Header{}
			require.NoError(t, a.SetupRequestHeader(c, &h, info))
			require.Equal(t, "Bearer fixture", h.Get("Authorization"))
			require.Equal(t, tc.beta, h.Get("OpenAI-Beta") == "realtime=v1")
		})
	}
}
