package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeDecisions:
		err = relay.DecisionsHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	switch info.Request.(type) {
	case *dto.GeminiEmbeddingRequest, *dto.GeminiBatchEmbeddingRequest:
		return relay.GeminiEmbeddingHandler(c, info)
	default:
		return relay.GeminiHelper(c, info)
	}
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError *types.NewAPIError
		ws          *websocket.Conn
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			if !service.FastDenial(c) {
				logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			}
			if c.Writer.Written() || newAPIError.IsDownstreamWriteError() {
				return
			}
			// This is the single terminal HTTP/WS response boundary. Keep raw
			// provider errors available to retries, channel health and logs above.
			newAPIError = prepareFinalRelayError(newAPIError, requestId)
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			default:
				writeRelayHTTPError(c, relayFormat, newAPIError)
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else if relayconstant.Path2RelayMode(c.Request.URL.Path) == relayconstant.RelayModeDecisions {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest)
		}
		return
	}

	relayInfo, err := relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	needCountToken := constant.CountToken
	// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
	var meta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	if needSensitiveCheck && meta != nil {
		contains, words := service.CheckSensitiveText(meta.CombineText)
		if contains {
			logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
			newAPIError = types.NewError(err, types.ErrorCodeSensitiveWordsDetected)
			return
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)

	priceData, err := helper.ModelPriceHelper(c, relayInfo, tokens, meta)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
		return
	}

	// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

	defer model.HoldRegistrationReview(relayInfo.UserId)()
	if priceData.FreeModel {
		logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
	} else {
		newAPIError = service.PreConsumePricedRelay(c, priceData.QuotaToPreConsume, relayInfo)
		if newAPIError != nil {
			return
		}
	}

	defer func() {
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			if newAPIError.IsDownstreamWriteError() {
				if relayInfo.Billing != nil {
					relayInfo.Billing.Refund(c)
				}
				return
			}
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil
	retryLimit := common.RetryTimes
	hedgeDelayMS, hedgeSameChannelFirst, hedgeConfigured := operation_setting.GetChannelRetryStreamHedge(relayInfo.OriginModelName)
	// Preserve the legacy startup-only behavior until an admin supplies JSON.
	if !hedgeConfigured && dto.IsClaudeOpus55(relayInfo.OriginModelName) {
		hedgeDelayMS = constant.StreamHedgeDelayMS
	}

	// The token timeout is a deadline for the whole downstream request, not for
	// each selected channel. Keep it outside the retry loop so retries consume
	// the remaining budget instead of resetting the full timeout.
	requestUpstreamCtx, cancelRequestUpstream := newRelayRequestUpstreamContext(c.Request.Context(), relayInfo, relayFormat)
	defer cancelRequestUpstream()

	requestedStream := relayInfo.IsStream
	var fullProbeMeta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		fullProbeMeta = meta
	}
	var probeReports []*service.LiveModelProbeReport
	var successfulChannel int
	var probeRetryGranted bool
	defer func() {
		for _, report := range probeReports {
			report.Submit(successfulChannel)
		}
	}()

	for retryParam.GetRetry() <= retryLimit {
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			newAPIError = service.NewClientClosedRequestError(requestErr)
			break
		}
		if errors.Is(requestUpstreamCtx.Err(), context.DeadlineExceeded) {
			newAPIError = service.NewUpstreamTimeoutError()
			break
		}
		relayInfo.RetryIndex = retryParam.GetRetry()
		relayInfo.ResponsesStreamErrorBeforeCommit = false
		relayInfo.FirstByteWatch = nil
		relayInfo.StreamStatus = nil
		relayInfo.AdaptiveTransportDispatched = false
		c.Set("upstream_first_byte_timeout", false)
		c.Set("upstream_stream_error_before_commit", false)
		if retryParam.LiveProbeRetry {
			// A provider may have changed IsStream based on its response, not the request.
			relayInfo.IsStream = requestedStream
		}
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			if !isLiveTokenProbeMismatch(newAPIError) {
				newAPIError = channelErr
			}
			break
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)
		service.StartLiveModelProbeAttempt(c, relayInfo, channel.Id, channel.Name, fullProbeMeta)

		// Each channel attempt gets its own cancel handle, while inheriting the
		// single request-wide deadline above. Idle stream cutoffs can therefore
		// cancel the active real upstream without resetting the total budget.
		var attempt *streamRaceAttempt
		var racedBackups []*model.Channel
		if retryParam.GetRetry() == 0 && retryLimit > 0 && hedgeDelayMS > 0 {
			var raceProbeReports []*service.LiveModelProbeReport
			attempt, racedBackups, raceProbeReports = raceRelayStream(c, relayInfo, channel, requestUpstreamCtx, bodyStorage,
				time.Duration(hedgeDelayMS)*time.Millisecond, hedgeSameChannelFirst, retryLimit, fullProbeMeta)
			probeReports = append(probeReports, raceProbeReports...)
			for range racedBackups {
				// Each delayed attempt consumes a slot from the shared retry budget.
				retryParam.IncreaseRetry()
			}
		}
		var upstreamContextErr error
		var firstByteTimedOut bool
		if attempt != nil {
			channel, newAPIError = attempt.channel, attempt.err
			upstreamContextErr = attempt.contextErr
		} else {
			upstreamCtx, cancelUpstream := context.WithCancel(requestUpstreamCtx)
			relayInfo.UpstreamContext = upstreamCtx
			c.Set(string(constant.ContextKeyUpstreamCancel), context.CancelFunc(cancelUpstream))

			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				newAPIError = relay.WssHelper(c, relayInfo)
			case types.RelayFormatClaude:
				newAPIError = relay.ClaudeHelper(c, relayInfo)
			case types.RelayFormatGemini:
				newAPIError = geminiRelayHandler(c, relayInfo)
			default:
				newAPIError = relayHandler(c, relayInfo)
			}
			upstreamContextErr = upstreamCtx.Err()
			firstByteTimedOut = relayInfo.FirstByteWatch != nil && relayInfo.FirstByteWatch.Finish()
			cancelUpstream()
			if report := service.CollectLiveModelProbeReport(relayInfo); report != nil {
				probeReports = append(probeReports, report)
			}
		}
		if newAPIError.IsDownstreamWriteError() {
			// The failure is local even if canceling the upstream woke a timer.
			// Do not retry, blame the channel, or overwrite it with a timeout.
			c.Set(string(constant.ContextKeyUpstreamCancel), context.CancelFunc(nil))
			relayInfo.LastError = newAPIError
			break
		}
		requestContextErr := c.Request.Context().Err()
		if firstByteTimedOut && !isLiveTokenProbeMismatch(newAPIError) && requestContextErr == nil && requestUpstreamCtx.Err() == nil {
			newAPIError = types.NewErrorWithStatusCode(errors.New("upstream timed out before the first response byte"), types.ErrorCodeFirstByteTimeout, http.StatusGatewayTimeout)
			if !c.Writer.Written() {
				c.Set("upstream_first_byte_timeout", true)
				relayInfo.ResetFirstResponseTime()
				helper.ResetEventStreamHeaders(c)
			}
		}
		outcome := service.AdaptiveRelayOutcome(newAPIError, relayInfo.StreamStatus, requestContextErr, requestUpstreamCtx.Err(), firstByteTimedOut)
		if newAPIError != nil && newAPIError.GetErrorCode() == types.ErrorCodeDoRequestFailed && !relayInfo.AdaptiveTransportDispatched {
			outcome = service.AdaptiveRoutingIgnore
		}
		if outcome != service.AdaptiveRoutingIgnore {
			model.RecordAdaptiveRoutingOutcome(channel.Id, relayInfo.OriginModelName, outcome == service.AdaptiveRoutingSuccess)
		}
		c.Set(string(constant.ContextKeyUpstreamCancel), context.CancelFunc(nil))
		// A completed handler may finish billing after the client has read the
		// response and closed its connection. Do not turn success into a 499.
		if newAPIError == nil && !firstByteTimedOut {
			if len(probeReports) != 0 && relayInfo.LiveProbeStreamEnd != relaycommon.LiveProbeStreamUnconfirmed {
				stream := relayInfo.StreamStatus
				// A partial stream can still be delivered and billed. Do not claim it
				// was a successful replacement on the strength of HTTP 200 or EOF.
				if stream == nil || (stream.IsNormalEnd() && stream.EndError == nil &&
					!stream.HasErrors() && len(stream.UpstreamErrors()) == 0) {
					successfulChannel = channel.Id
				}
			}
			relayInfo.LastError = nil
			return
		}
		newAPIError = normalizeRelayContextError(newAPIError, requestContextErr, upstreamContextErr)
		if requestContextErr == nil && errors.Is(requestUpstreamCtx.Err(), context.DeadlineExceeded) {
			newAPIError = service.NewUpstreamTimeoutError()
		}

		if newAPIError == nil {
			relayInfo.LastError = nil
			return
		}

		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError
		retryLimit = retryLimitForRelayError(relayInfo, retryLimit)
		if c.GetBool("upstream_first_byte_timeout") && retryLimit < 1 {
			retryLimit = 1
		}
		probeMismatch := isLiveTokenProbeMismatch(newAPIError)
		if probeMismatch {
			// A usage discrepancy is channel-wide, not a bad key. Do not
			// rotate its next key or select it through an overlapping group.
			service.MarkChannelFailed(c, channel.Id)
			if !probeRetryGranted && retryLimit <= retryParam.GetRetry() && canRetryLiveTokenProbe(c) && retryParam.GetRetry() < int(^uint(0)>>1) {
				retryLimit = retryParam.GetRetry() + 1
				probeRetryGranted = true
			}
		}

		isMultiKey := channel.ChannelInfo.IsMultiKey
		if attempt != nil {
			isMultiKey = common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
		}
		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, isMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)

		if (attempt != nil && c.Writer.Written()) || !shouldRetry(c, newAPIError, retryLimit-retryParam.GetRetry()) {
			break
		}
		if probeMismatch {
			retryParam.LiveProbeRetry = true
			relayInfo.ResetFirstResponseTime()
			helper.ResetEventStreamHeaders(c)
		} else if !isMultiKey {
			service.MarkChannelFailed(c, channel.Id)
		}
		for _, backup := range racedBackups {
			if backup.Id != channel.Id {
				markChannelFailedForRetry(c, backup)
			}
		}
		if attempt != nil {
			// Buffered frames from a failed lane were never sent downstream.
			relayInfo.ResetFirstResponseTime()
		}
		if !retryParam.IncreaseRetry() {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if newAPIError != nil {
		gopool.Go(func() {
			perfmetrics.RecordRelaySample(relayInfo, false, 0)
		})
	}
}

func normalizeRelayContextError(relayErr *types.NewAPIError, requestContextErr, upstreamContextErr error) *types.NewAPIError {
	if requestContextErr != nil {
		return service.NewClientClosedRequestError(requestContextErr)
	}
	if errors.Is(upstreamContextErr, context.DeadlineExceeded) {
		return service.NewUpstreamTimeoutError()
	}
	return relayErr
}

func newRelayRequestUpstreamContext(parent context.Context, relayInfo *relaycommon.RelayInfo, relayFormat types.RelayFormat) (context.Context, context.CancelFunc) {
	isStreamingTransport := relayInfo.IsStream || relayFormat == types.RelayFormatOpenAIRealtime
	timeoutSeconds := service.TokenRequestTimeoutSeconds(relayInfo.UpstreamTimeout, relayInfo.NonStreamUpstreamTimeout, isStreamingTransport)
	return service.NewUpstreamRequestContext(parent, timeoutSeconds)
}

func retryLimitForRelayError(relayInfo *relaycommon.RelayInfo, currentLimit int) int {
	if relayInfo == nil || !relayInfo.ResponsesStreamErrorBeforeCommit || !operation_setting.IsResponsesStreamErrorRetryEnabled() {
		return currentLimit
	}
	return operation_setting.GetResponsesStreamErrorRetryTimes()
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func markChannelFailedForRetry(c *gin.Context, channel *model.Channel) {
	if channel == nil || channel.ChannelInfo.IsMultiKey {
		return
	}
	service.MarkChannelFailed(c, channel.Id)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.DecisionsRequest:
		meta.MaxTokens = r.TokenLimit()
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	if err != nil {
		logger.LogError(c, fmt.Sprintf("Channel selection failed (retry): group=%q model=%q: %v", selectGroup, info.OriginModelName, err))
		return nil, types.NewError(fmt.Errorf("Failed to get available channel for model %s (retry)", info.OriginModelName), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		logger.LogError(c, fmt.Sprintf("No available channel (retry): group=%q model=%q", selectGroup, info.OriginModelName))
		return nil, types.NewError(fmt.Errorf("No available channel for model %s (retry)", info.OriginModelName), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func isLiveTokenProbeMismatch(err *types.NewAPIError) bool {
	return err != nil && err.GetErrorCode() == types.ErrorCodeChannelLiveTokenProbeMismatch
}

func canRetryLiveTokenProbe(c *gin.Context) bool {
	if c == nil || c.Writer == nil || c.Writer.Written() || c.GetBool("upstream_moderation_committed") ||
		c.Request == nil || c.Request.Context().Err() != nil || service.ShouldProtectResponsesStateAffinity(c) ||
		service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if _, pinned := c.Get("specific_channel_id"); pinned {
		return false
	}
	_, pinned := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId)
	return !pinned
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if openaiErr == nil {
		return false
	}
	if openaiErr.GetErrorCode() == types.ErrorCodeClientClosedRequest || openaiErr.GetErrorCode() == types.ErrorCodeUpstreamTimeout {
		return false
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return false
	}
	if isLiveTokenProbeMismatch(openaiErr) {
		return retryTimes > 0 && canRetryLiveTokenProbe(c)
	}
	if service.IsResponsesStateResourceMismatchError(openaiErr) && service.ShouldProtectResponsesStateAffinity(c) {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if types.IsSkipRetryError(openaiErr) || retryTimes <= 0 {
		return false
	}
	if c != nil {
		if _, ok := c.Get("specific_channel_id"); ok {
			return false
		}
	}
	if openaiErr.GetErrorCode() == types.ErrorCodeFirstByteTimeout {
		// A positive per-token timeout is an explicit hard cutoff: do not
		// switch channels or replay the request. Nil/legacy keeps retry behavior.
		if c != nil {
			if timeout, ok := common.GetContextKeyType[*int](c, constant.ContextKeyTokenFirstByteTimeout); ok && timeout != nil {
				return false
			}
		}
		return c != nil && c.GetBool("upstream_first_byte_timeout") && c.Writer != nil && !c.Writer.Written()
	}
	// A local no-output cutoff only cancels one hedge lane. A provider's
	// ordinary HTTP 504 still follows the configured status-code policy.
	if openaiErr.GetErrorCode() == types.ErrorCodeStreamOutputTimeout {
		return c != nil && c.Writer != nil && !c.Writer.Written()
	}
	// A stream failure caught before any downstream output is safe to retry
	// under the dedicated switch/budget, regardless of provider status/text.
	// All cancellation, affinity, explicit-channel and budget stops above win.
	if c != nil && c.GetBool("upstream_stream_error_before_commit") &&
		operation_setting.IsResponsesStreamErrorRetryEnabled() && c.Writer != nil && !c.Writer.Written() {
		return true
	}
	if c != nil && c.GetBool("upstream_moderation_committed") {
		return false
	}
	// Some compatible providers use a singular or plural capacity error code
	// with a generic message. Recognize the code independently of admin text
	// and status ranges, but never replay committed output or client errors.
	switch strings.ToLower(strings.TrimSpace(string(openaiErr.GetErrorCode()))) {
	case "server_is_overloaded", "servers_is_overloaded":
		if c != nil && c.Writer != nil && c.Writer.Written() {
			return false
		}
		if openaiErr.StatusCode == http.StatusTooManyRequests || (openaiErr.StatusCode >= 500 && openaiErr.StatusCode <= 599) {
			return true
		}
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	// JSON policy overrides only ordinary error rules, never the dedicated
	// timeout/stream/channel paths above or a response already sent downstream.
	if c != nil && c.Writer != nil && !c.Writer.Written() &&
		!operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) &&
		!operation_setting.IsAlwaysSkipRetryStatusCode(openaiErr.StatusCode) {
		if retry, matched := operation_setting.MatchChannelRetryPolicy(
			common.GetContextKeyInt(c, constant.ContextKeyChannelId), openaiErr.StatusCode,
			string(openaiErr.GetErrorCode()), openaiErr.Error(),
		); matched {
			return retry
		}
	}
	// Admin-configured error text (e.g. the intermittent 400 "prompt was
	// flagged") retries on another channel regardless of status code rules.
	if operation_setting.ShouldRetryByErrorMessage(openaiErr.Error(), openaiErr.ToOpenAIError().Message) {
		return true
	}
	// Upstream NEWAPI-compatible services can report their own pre-consume
	// exhaustion as HTTP 403. Retry the marked provider resource failure while
	// leaving ordinary 403 errors under the configured status-code policy.
	if openaiErr.GetErrorCode() == types.ErrorCodeUpstreamResourceInsufficient {
		return retryTimes > 0
	}
	if service.IsResponsesStateResourceMismatchError(openaiErr) {
		return true
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	if service.ClearChannelAffinityOnResponsesStateMismatch(c, err) {
		logger.LogWarn(c, "cleared channel affinity cache after Azure Responses state resource mismatch")
	}
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	if service.ShouldDisableChannel(err) && channelError.AutoBan {
		gopool.Go(func() {
			service.DisableChannel(channelError, err.ErrorWithStatusCode())
		})
	}

	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		// 保存错误日志到mysql中
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		channelId := c.GetInt("channel_id")
		other := make(map[string]interface{})
		if c.Request != nil && c.Request.URL != nil {
			other["request_path"] = c.Request.URL.Path
		}
		publicErr := service.SanitizeFinalRelayError(err)
		other["error_type"] = publicErr.GetErrorType()
		other["error_code"] = publicErr.GetErrorCode()
		other["status_code"] = publicErr.StatusCode
		other["channel_id"] = channelId
		other["channel_name"] = c.GetString("channel_name")
		other["channel_type"] = c.GetInt("channel_type")
		adminInfo := make(map[string]interface{})
		adminInfo["use_channel"] = c.GetStringSlice("use_channel")
		isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
		if isMultiKey {
			adminInfo["is_multi_key"] = true
			adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
		}
		service.AppendChannelAffinityAdminInfo(c, adminInfo)
		service.AppendRelayCompatibilityAdminInfo(c, adminInfo)
		other["admin_info"] = adminInfo
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		// Keep the original error above for retry and channel-health decisions, but
		// never persist provider balances or request IDs in user-visible error logs.
		model.RecordErrorLog(c, userId, channelId, modelName, tokenName, publicErr.MaskSensitiveErrorWithStatusCode(), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
	}

}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	defer model.HoldRegistrationReview(relayInfo.UserId)()
	upstreamCtx, cancelUpstream := service.NewUpstreamRequestContext(c.Request.Context(), relayInfo.UpstreamTimeout)
	defer cancelUpstream()
	c.Request = c.Request.WithContext(upstreamCtx)

	var mjErr *dto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	if errors.Is(upstreamCtx.Err(), context.DeadlineExceeded) {
		if !c.Writer.Written() {
			c.JSON(http.StatusInternalServerError, gin.H{
				"description": "上游请求超时",
				"type":        "upstream_error",
				"code":        string(types.ErrorCodeUpstreamTimeout),
			})
		}
		return
	}
	log.Println(mjErr)
	if mjErr != nil {
		rawDescription := fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)
		statusCode, publicDescription := publicMidjourneyError(mjErr)
		c.JSON(statusCode, gin.H{
			"description": publicDescription,
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, rawDescription))
	}
}

func publicMidjourneyError(mjErr *dto.MidjourneyResponse) (int, string) {
	if mjErr.Code == 30 {
		return http.StatusTooManyRequests, "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
	}
	description := fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)
	if message, ok := types.PublicGroupErrorMessage(description); ok {
		description = message
	}
	return http.StatusBadRequest, description
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}

	defer model.HoldRegistrationReview(relayInfo.UserId)()
	var result *relay.TaskSubmitResult
	var taskErr *dto.TaskError
	defer func() {
		if taskErr != nil && relayInfo.Billing != nil {
			relayInfo.Billing.Refund(c)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	retryLimit := common.RetryTimes

	// Async task submission uses upstream_timeout as one request-wide budget,
	// matching streaming/realtime semantics instead of granting it per channel.
	requestUpstreamCtx, cancelRequestUpstream := service.NewUpstreamRequestContext(c.Request.Context(), relayInfo.UpstreamTimeout)
	defer cancelRequestUpstream()

	for retryParam.GetRetry() <= retryLimit {
		if requestErr := c.Request.Context().Err(); requestErr != nil {
			taskErr = service.TaskErrorFromAPIError(service.NewClientClosedRequestError(requestErr))
			break
		}
		if errors.Is(requestUpstreamCtx.Err(), context.DeadlineExceeded) {
			taskErr = service.TaskErrorFromAPIError(service.NewUpstreamTimeoutError())
			break
		}
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				break
			}
		}

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		upstreamCtx, cancelUpstream := context.WithCancel(requestUpstreamCtx)
		relayInfo.UpstreamContext = upstreamCtx
		result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		requestContextErr := c.Request.Context().Err()
		upstreamContextErr := upstreamCtx.Err()
		cancelUpstream()
		if requestContextErr != nil {
			taskErr = service.TaskErrorFromAPIError(service.NewClientClosedRequestError(requestContextErr))
		} else if errors.Is(upstreamContextErr, context.DeadlineExceeded) {
			taskErr = service.TaskErrorFromAPIError(service.NewUpstreamTimeoutError())
		}
		if taskErr == nil {
			break
		}

		if !taskErr.LocalError {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode))
		}

		if !shouldRetryTaskRelay(c, channel.Id, taskErr, retryLimit-retryParam.GetRetry()) {
			break
		}
		markChannelFailedForRetry(c, channel)
		if !retryParam.IncreaseRetry() {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功：结算 + 日志 + 插入任务 ──
	if taskErr == nil {
		if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
			common.SysError("settle task billing error: " + settleErr.Error())
		}
		service.LogTaskConsumption(c, relayInfo)

		task := model.InitTask(result.Platform, relayInfo)
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.NodeName = common.NodeName
		task.PrivateData.BillingContext = &model.TaskBillingContext{
			BillingSnapshotCaptured: true,
			ModelPrice:              relayInfo.PriceData.ModelPrice,
			GroupRatio:              relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			FestivalDiscountEnabled: relayInfo.PriceData.FestivalDiscountEnabled,
			FestivalDiscountFactor:  relayInfo.PriceData.FestivalDiscountFactor,
			ModelRatio:              relayInfo.PriceData.ModelRatio,
			OtherRatios:             relayInfo.PriceData.OtherRatios(),
			OriginModelName:         relayInfo.OriginModelName,
			PerCallBilling:          common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		}
		task.Quota = result.Quota
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if insertErr := task.Insert(); insertErr != nil {
			common.SysError("insert task error: " + insertErr.Error())
		}
	}

	if taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

// respondTaskError 统一输出 Task 错误响应。用户自身额度不足保留原始提示；
// 只有上游限流类 429 才改写为负载饱和。
func respondTaskError(c *gin.Context, taskErr *dto.TaskError) {
	publicTaskErr := *taskErr
	diagnostic := taskErr.Message
	if taskErr.Error != nil {
		diagnostic += " " + taskErr.Error.Error()
	}
	publicMessage, groupFailure := types.PublicGroupErrorMessage(diagnostic)
	if taskErr.Data != nil {
		if rawData, err := common.Marshal(taskErr.Data); err == nil {
			if dataMessage, ok := types.PublicGroupErrorMessage(string(rawData)); ok {
				if !groupFailure {
					publicMessage = dataMessage
				}
				groupFailure = true
			}
			if !groupFailure {
				sanitizedData := model.SanitizeTaskPublicErrorJSON(rawData)
				if !bytes.Equal(rawData, sanitizedData) {
					groupFailure = true
					publicMessage = "无权访问请求的上游分组"
				}
			}
		}
	}
	if groupFailure {
		publicTaskErr.Data = nil
	}
	if taskErr.StatusCode == http.StatusTooManyRequests &&
		taskErr.Code != string(types.ErrorCodeInsufficientUserQuota) &&
		taskErr.Code != string(types.ErrorCodePreConsumeTokenQuotaFailed) {
		publicTaskErr.Message = "当前分组上游负载已饱和，请稍后再试"
	} else if groupFailure {
		publicTaskErr.Message = publicMessage
	}
	c.JSON(publicTaskErr.StatusCode, &publicTaskErr)
}

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *dto.TaskError, retryTimes int) bool {
	if taskErr == nil {
		return false
	}
	if taskErr.Code == string(types.ErrorCodeClientClosedRequest) ||
		taskErr.Code == string(types.ErrorCodeUpstreamTimeout) ||
		taskErr.Code == string(types.ErrorCodeModelPriceError) {
		return false
	}
	if c != nil && c.Request != nil && c.Request.Context().Err() != nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	taskErrText := ""
	if taskErr.Error != nil {
		taskErrText = taskErr.Error.Error()
	}
	if operation_setting.ShouldRetryByErrorMessage(taskErr.Message, taskErrText) {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest || taskErr.StatusCode == http.StatusUnprocessableEntity {
		return false
	}
	if taskErr.StatusCode == http.StatusRequestTimeout {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}
