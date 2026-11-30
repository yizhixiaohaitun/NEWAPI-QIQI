package controller

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
)

// Time interactive generation, not image jobs, realtime conversations (which
// wait for the user), embeddings or other batch/asset operations.
func isAdaptiveTextRelay(info *relaycommon.RelayInfo, format types.RelayFormat) bool {
	switch format {
	case types.RelayFormatClaude, types.RelayFormatOpenAIResponses:
		return true
	case types.RelayFormatGemini:
		path, _, _ := strings.Cut(info.RequestURLPath, "?")
		return strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")
	case types.RelayFormatOpenAI:
		return info.RelayMode == relayconstant.RelayModeChatCompletions || info.RelayMode == relayconstant.RelayModeCompletions
	}
	return false
}

type adaptiveAttemptSample struct {
	channel int
	model   string
	output  bool
	model.AdaptiveChannelObservation
}

func adaptiveAttemptObservation(channel int, stream bool, info *relaycommon.RelayInfo, err *types.NewAPIError, clientErr, budgetErr error, firstByteTimeout bool) *adaptiveAttemptSample {
	if !operation_setting.GetAdaptiveRoutingSetting().Enabled || clientErr != nil || budgetErr != nil {
		return nil
	}
	if err != nil && (err.IsDownstreamWriteError() || (err.GetErrorCode() == types.ErrorCodeDoRequestFailed && !info.AdaptiveTransportDispatched)) {
		return nil
	}
	outcome, reason := service.AdaptiveRelayObservation(err, info.StreamStatus, clientErr, budgetErr, firstByteTimeout)
	timing := info.AdaptiveTiming.Result(info.IsStream || info.StreamStatus != nil, outcome == service.AdaptiveRoutingSuccess)
	code := err.GetErrorCode()
	if info.AdaptiveTiming != nil && info.AdaptiveTransportDispatched {
		switch {
		case err == nil && info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonTimeout && timing.Idle && info.StreamStatus.EndError == nil && !info.StreamStatus.HasErrors() && len(info.StreamStatus.UpstreamErrors()) == 0:
			// The scanner expired in a real upstream read, not a client write.
			outcome, reason = service.AdaptiveRoutingFailure, model.AdaptiveFailureStream
		case err == nil && outcome == service.AdaptiveRoutingSuccess && info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF && info.AdaptiveTiming.Incomplete():
			outcome, reason = service.AdaptiveRoutingFailure, model.AdaptiveFailureStream
		case code == types.ErrorCodeDoRequestFailed && errors.Is(err, context.DeadlineExceeded) && timing.FirstWait > 0:
			// An HTTP client's own timeout is attributable while the request-wide
			// budget is still live. This does not grant permission to retry.
			outcome, reason = service.AdaptiveRoutingFailure, model.AdaptiveFailureTransport
		case code == types.ErrorCodeReadResponseBodyFailed && errors.Is(err, context.DeadlineExceeded) && timing.FirstWait > 0:
			outcome, reason = service.AdaptiveRoutingFailure, model.AdaptiveFailureResponseRead
		case err == nil && info.StreamStatus != nil && info.StreamStatus.EndReason == relaycommon.StreamEndReasonScannerErr && errors.Is(info.StreamStatus.EndError, context.DeadlineExceeded) && timing.FirstWait > 0:
			outcome, reason = service.AdaptiveRoutingFailure, model.AdaptiveFailureStream
		case code == types.ErrorCodeStreamOutputTimeout && !timing.Output && timing.FirstWait > 0:
			// Only the selected hedge result reaches here, never cancelled losers.
			outcome, reason = service.AdaptiveRoutingFailure, model.AdaptiveFailureStream
		case err != nil && errors.Is(err, relaycommon.ErrClaudeStreamEndedWithoutOutput):
			outcome, reason = service.AdaptiveRoutingFailure, model.AdaptiveFailureStream
		}
	}
	if outcome == service.AdaptiveRoutingIgnore {
		return nil
	}
	return &adaptiveAttemptSample{
		channel: channel, model: info.OriginModelName, output: timing.Output,
		AdaptiveChannelObservation: model.AdaptiveChannelObservation{
			Stream: stream, Success: outcome == service.AdaptiveRoutingSuccess, Reason: reason,
			FirstWait: timing.FirstWait, MaxGap: timing.MaxGap, Stalls: timing.Stalls,
		},
	}
}

func (s *adaptiveAttemptSample) record(retried bool) {
	if s != nil {
		s.Retried = retried
		model.RecordAdaptiveChannelObservation(s.channel, s.model, s.AdaptiveChannelObservation)
	}
}
