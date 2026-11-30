package service

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
)

// AdaptiveRoutingOutcome is deliberately tri-state: uncertain or local outcomes
// must not change channel health.
type AdaptiveRoutingOutcome int

const (
	AdaptiveRoutingIgnore AdaptiveRoutingOutcome = iota
	AdaptiveRoutingSuccess
	AdaptiveRoutingFailure
)

func adaptiveRoutingRefusal(s string) bool {
	s = strings.ToLower(s)
	for _, term := range []string{"context_length", "context length", "context window", "maximum context", "prompt_blocked", "content_filter", "content filter", "content_policy", "safety", "moderation", "violat", "flagged", "refusal", "invalid_request", "invalid request"} {
		if strings.Contains(s, term) {
			return true
		}
	}
	return false
}

// AdaptiveRelayOutcome classifies one completed attempt, not the final request.
// Context errors refer to the client and request-wide budget before cancellation.
func AdaptiveRelayOutcome(err *types.NewAPIError, stream *relaycommon.StreamStatus, clientErr, budgetErr error, firstByteTimeout bool) AdaptiveRoutingOutcome {
	outcome, _ := AdaptiveRelayObservation(err, stream, clientErr, budgetErr, firstByteTimeout)
	return outcome
}

func AdaptiveRelayObservation(err *types.NewAPIError, stream *relaycommon.StreamStatus, clientErr, budgetErr error, firstByteTimeout bool) (AdaptiveRoutingOutcome, model.AdaptiveFailureReason) {
	if clientErr != nil || budgetErr != nil {
		return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
	}
	if firstByteTimeout {
		return AdaptiveRoutingFailure, model.AdaptiveFailureFirstByteTimeout
	}
	if err != nil {
		status := err.StatusCode
		if err.OriginalStatusCode != 0 {
			status = err.OriginalStatusCode
		}
		code := err.GetErrorCode()
		switch code {
		case types.ErrorCodeClientClosedRequest, types.ErrorCodeUpstreamTimeout, types.ErrorCodePromptBlocked, types.ErrorCodeInvalidRequest, types.ErrorCodeSensitiveWordsDetected, types.ErrorCodeInsufficientUserQuota, types.ErrorCodePreConsumeTokenQuotaFailed, types.ErrorCodeGetChannelFailed:
			return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || adaptiveRoutingRefusal(err.Error()+" "+string(code)) {
			return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
		}
		if code == types.ErrorCodeFirstByteTimeout {
			return AdaptiveRoutingFailure, model.AdaptiveFailureFirstByteTimeout
		}
		if code == types.ErrorCodeReadResponseBodyFailed {
			return AdaptiveRoutingFailure, model.AdaptiveFailureResponseRead
		}
		if code == types.ErrorCodeDoRequestFailed {
			// The controller additionally requires an actual transport dispatch;
			// this branch remains conservative for direct classifier callers.
			return AdaptiveRoutingFailure, model.AdaptiveFailureTransport
		}
		if (err.GetErrorType() != types.ErrorTypeNewAPIError || code == types.ErrorCodeBadResponseStatusCode) && adaptiveFailureStatus(status) {
			return AdaptiveRoutingFailure, adaptiveStatusReason(status)
		}
		return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
	}
	if stream != nil {
		providerErrors := stream.UpstreamErrors()
		if len(providerErrors) > 0 {
			for _, providerErr := range providerErrors {
				if outcome, reason := AdaptiveRelayObservation(providerErr, nil, nil, nil, false); outcome == AdaptiveRoutingFailure {
					return outcome, reason
				}
			}
			return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
		}
		switch stream.EndReason {
		case relaycommon.StreamEndReasonScannerErr:
			if errors.Is(stream.EndError, context.Canceled) || errors.Is(stream.EndError, context.DeadlineExceeded) {
				return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
			}
			return AdaptiveRoutingFailure, model.AdaptiveFailureStream
		case relaycommon.StreamEndReasonClientGone, relaycommon.StreamEndReasonPingFail, relaycommon.StreamEndReasonTimeout, relaycommon.StreamEndReasonPanic:
			return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
		}
		if stream.EndError != nil || stream.HasErrors() {
			return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
		}
	}
	return AdaptiveRoutingSuccess, model.AdaptiveFailureUnknown
}

// AdaptiveAssetOutcome classifies a completed synchronous asset fetch. Unlike
// task submission, a successful asset response is the actual upstream result.
func AdaptiveAssetOutcome(err *dto.TaskError, clientErr, budgetErr error) AdaptiveRoutingOutcome {
	outcome, _ := AdaptiveAssetObservation(err, clientErr, budgetErr)
	return outcome
}

func AdaptiveAssetObservation(err *dto.TaskError, clientErr, budgetErr error) (AdaptiveRoutingOutcome, model.AdaptiveFailureReason) {
	if err == nil {
		if clientErr != nil || budgetErr != nil {
			return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
		}
		return AdaptiveRoutingSuccess, model.AdaptiveFailureUnknown
	}
	if err.LocalError || clientErr != nil || budgetErr != nil {
		return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
	}
	detail := err.Code + " " + err.Message
	if err.Error != nil {
		detail += " " + err.Error.Error()
	}
	if adaptiveRoutingRefusal(detail) || errors.Is(err.Error, context.Canceled) || errors.Is(err.Error, context.DeadlineExceeded) {
		return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
	}
	if err.Code == "do_request_failed" {
		// Asset proxy/client initialization can also surface this code. Don't
		// label it a confirmed upstream network failure.
		return AdaptiveRoutingFailure, model.AdaptiveFailureAssetRequest
	}
	if (err.Code == "fail_to_fetch_task" || err.Code == "bad_response_status_code") && adaptiveFailureStatus(err.StatusCode) {
		return AdaptiveRoutingFailure, adaptiveStatusReason(err.StatusCode)
	}
	return AdaptiveRoutingIgnore, model.AdaptiveFailureUnknown
}

func adaptiveFailureStatus(status int) bool {
	return status == http.StatusTooManyRequests || status >= 500 && status <= 599
}

func adaptiveStatusReason(status int) model.AdaptiveFailureReason {
	if status == http.StatusTooManyRequests {
		return model.AdaptiveFailureRateLimited
	}
	return model.AdaptiveFailureUpstream5xx
}
