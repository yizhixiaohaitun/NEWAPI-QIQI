package controller

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdaptiveAttemptKeepsTimingAndAttributionSeparate(t *testing.T) {
	setting := operation_setting.GetAdaptiveRoutingSetting()
	old := setting.Enabled
	setting.Enabled = true
	t.Cleanup(func() { setting.Enabled = old })
	tm := new(relaycommon.AdaptiveTiming)
	tm.HeadersAfter(9 * time.Second)
	info := &relaycommon.RelayInfo{OriginModelName: "model-a", AdaptiveTransportDispatched: true, AdaptiveTiming: tm, IsStream: true, StreamStatus: relaycommon.NewStreamStatus()}
	timeout := types.NewErrorWithStatusCode(context.DeadlineExceeded, types.ErrorCodeDoRequestFailed, 502)
	s := adaptiveAttemptObservation(10, true, info, timeout, nil, nil, false)
	require.NotNil(t, s)
	assert.False(t, s.Success)
	assert.False(t, s.output)
	assert.Equal(t, model.AdaptiveFailureTransport, s.Reason)
	assert.Equal(t, 9*time.Second, s.FirstWait)
	assert.Nil(t, adaptiveAttemptObservation(10, true, info, timeout, nil, context.DeadlineExceeded, false), "request budget is not a channel timeout")
	assert.Nil(t, adaptiveAttemptObservation(10, true, info, timeout, context.Canceled, nil, false))
	info.AdaptiveTransportDispatched = false
	assert.Nil(t, adaptiveAttemptObservation(10, true, info, timeout, nil, nil, false))
	info.AdaptiveTransportDispatched = true
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonClientGone, errors.New("downstream closed"))
	assert.Nil(t, adaptiveAttemptObservation(10, true, info, nil, nil, nil, true))
	info.StreamStatus = relaycommon.NewStreamStatus()
	tm.StreamFrame(`{"choices":[{"delta":{"content":"partial"}}]}`, "")
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	s = adaptiveAttemptObservation(10, true, info, nil, nil, nil, false)
	require.NotNil(t, s)
	assert.False(t, s.Success)
	assert.True(t, s.output)
	assert.Equal(t, model.AdaptiveFailureStream, s.Reason)
	tm.StreamFrame("[DONE]", "")
	s = adaptiveAttemptObservation(10, true, info, nil, nil, nil, false)
	require.NotNil(t, s)
	assert.True(t, s.Success)
}

func TestAdaptiveTimingScopedToInteractiveText(t *testing.T) {
	info := &relaycommon.RelayInfo{RelayMode: relayconstant.RelayModeChatCompletions}
	assert.True(t, isAdaptiveTextRelay(info, types.RelayFormatOpenAI))
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAIImage, types.RelayFormatOpenAIRealtime, types.RelayFormatEmbedding, types.RelayFormatTask} {
		assert.False(t, isAdaptiveTextRelay(info, format))
	}
	info.RequestURLPath = "/v1beta/models/g:streamGenerateContent?alt=sse"
	assert.True(t, isAdaptiveTextRelay(info, types.RelayFormatGemini))
	info.RequestURLPath = "/v1beta/models/g:embedContent"
	assert.False(t, isAdaptiveTextRelay(info, types.RelayFormatGemini))
}
