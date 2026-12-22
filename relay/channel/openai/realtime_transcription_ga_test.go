package openai

import (
	"net/url"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/stretchr/testify/require"
)

func TestRealtimeTranscriptionGAOutgoingURL(t *testing.T) {
	tests := []struct {
		name, base  string
		channelType int
		settings    dto.ChannelOtherSettings
		wantGA      bool
	}{
		{"official OpenAI", "https://api.openai.com", constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{}, true},
		{"unknown compatible default", "https://compat.example", constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{}, false},
		{"explicit compatible opt-in", "https://compat.example", constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{RealtimeTranscriptionGA: true}, true},
		{"Azure unchanged", "https://resource.openai.azure.com", constant.ChannelTypeAzure, dto.ChannelOtherSettings{RealtimeTranscriptionGA: true}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				ChannelMeta: &relaycommon.ChannelMeta{ChannelType: tc.channelType, ChannelBaseUrl: tc.base, ChannelOtherSettings: tc.settings},
				RelayMode:   relayconstant.RelayModeRealtime, RealtimeTranscription: true, OriginModelName: "route-model",
				RequestURLPath: "/v1/realtime?intent=transcription&model=route-model&trace=keep",
			}
			got, err := (&Adaptor{}).GetRequestURL(info)
			require.NoError(t, err)
			parsed, err := url.Parse(got)
			require.NoError(t, err)
			q := parsed.Query()
			if tc.channelType != constant.ChannelTypeAzure {
				require.Equal(t, "transcription", q.Get("intent"))
				require.Equal(t, "keep", q.Get("trace"))
			}
			if tc.wantGA {
				require.Empty(t, q.Get("model"))
			} else if tc.channelType != constant.ChannelTypeAzure {
				require.Equal(t, "route-model", q.Get("model"))
			}
			require.Equal(t, "route-model", info.OriginModelName, "URL shaping must not mutate routing/billing model")
		})
	}
}
