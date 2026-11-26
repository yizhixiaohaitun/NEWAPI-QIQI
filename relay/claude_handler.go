package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/reasoning"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func ClaudeHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {

	info.InitChannelMeta(c)
	info.ClaudeEmptyStreamReplaySafe = false
	checkEmptyStreamReplay := info.IsStream && info.RelayFormat == types.RelayFormatClaude &&
		info.ChannelType == constant.ChannelTypeAnthropic && c.Request.URL.Path == "/v1/messages" && !info.PurityDetectionRequest
	if info.RequireClaudeEmptyReplaySafe && !checkEmptyStreamReplay {
		return rejectClaudeEmptyReplayTarget()
	}

	claudeReq, ok := info.Request.(*dto.ClaudeRequest)

	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid request type, expected *dto.ClaudeRequest, got %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	request, err := common.DeepCopy(claudeReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to ClaudeRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	if request.MaxTokens == nil || *request.MaxTokens == 0 {
		defaultMaxTokens := uint(model_setting.GetClaudeSettings().GetDefaultMaxTokens(request.Model))
		request.MaxTokens = &defaultMaxTokens
	}

	// Decide raw passthrough before any collection rewrite, including model suffixes.
	rawPassThrough := model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled
	responseFormatGroup := info.UsingGroup
	if _, pinned := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId); pinned {
		responseFormatGroup = common.GetContextKeyString(c, constant.ContextKeySpecificChannelRoutingGroup)
	}
	info.AdaptClaudeResponseFormat = !rawPassThrough && !claudeReq.PreserveProviderResponseFormat &&
		c.Request.URL.Path == "/v1/messages" && operation_setting.ClaudeResponseFormatEnabledForGroup(responseFormatGroup)
	if !rawPassThrough && info.IsRequestCompatibilityEnabled() {
		if dto.ClaudeRequiresAdaptiveThinking(request.Model) {
			if err := dto.NormalizeClaudeAdaptiveThinking(request, ""); err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
			info.UpstreamModelName = request.Model
		} else {
			if baseModel, effortLevel, ok := reasoning.TrimEffortSuffix(request.Model); ok && effortLevel != "" &&
				(strings.HasPrefix(request.Model, "claude-opus-4-6") ||
					strings.HasPrefix(request.Model, "claude-opus-4-7") ||
					strings.HasPrefix(request.Model, "claude-opus-4-8")) {
				request.Model = baseModel
				request.Thinking = &dto.Thinking{
					Type: "adaptive",
				}
				request.OutputConfig = json.RawMessage(fmt.Sprintf(`{"effort":"%s"}`, effortLevel))
				if strings.HasPrefix(request.Model, "claude-opus-4-7") ||
					strings.HasPrefix(request.Model, "claude-opus-4-8") {
					// Opus 4.7/4.8 reject non-default temperature/top_p/top_k with 400
					// and defaults display to "omitted"; restore the 4.6 visible summary.
					request.Thinking.Display = "summarized"
					request.Temperature = nil
					request.TopP = nil
					request.TopK = nil
				} else {
					request.Temperature = common.GetPointer[float64](1.0)
				}
				info.UpstreamModelName = request.Model
			} else if model_setting.GetClaudeSettings().ThinkingAdapterEnabled &&
				strings.HasSuffix(request.Model, "-thinking") {
				if request.Thinking == nil {
					baseModel := strings.TrimSuffix(request.Model, "-thinking")
					if strings.HasPrefix(baseModel, "claude-opus-4-7") ||
						strings.HasPrefix(baseModel, "claude-opus-4-8") {
						// Opus 4.7/4.8 reject thinking.type="enabled"; use adaptive at high effort.
						request.Thinking = &dto.Thinking{Type: "adaptive", Display: "summarized"}
						request.OutputConfig = json.RawMessage(`{"effort":"high"}`)
						request.Temperature = nil
						request.TopP = nil
						request.TopK = nil
					} else {
						// 因为BudgetTokens 必须大于1024
						if request.MaxTokens == nil || *request.MaxTokens < 1280 {
							request.MaxTokens = common.GetPointer[uint](1280)
						}

						// BudgetTokens 为 max_tokens 的 80%
						request.Thinking = &dto.Thinking{
							Type:         "enabled",
							BudgetTokens: common.GetPointer[int](int(float64(*request.MaxTokens) * model_setting.GetClaudeSettings().ThinkingAdapterBudgetTokensPercentage)),
						}
						// TODO: 临时处理
						// https://docs.anthropic.com/en/docs/build-with-claude/extended-thinking#important-considerations-when-using-extended-thinking
						request.Temperature = common.GetPointer[float64](1.0)
					}
				}
				if !model_setting.ShouldPreserveThinkingSuffix(info.OriginModelName) {
					request.Model = strings.TrimSuffix(request.Model, "-thinking")
				}
				info.UpstreamModelName = request.Model
			}

		}

	}
	if info.ChannelSetting.SystemPrompt != "" {
		if request.System == nil {
			request.SetStringSystem(info.ChannelSetting.SystemPrompt)
		} else if info.ChannelSetting.SystemPromptOverride {
			common.SetContextKey(c, constant.ContextKeySystemPromptOverride, true)
			if request.IsStringSystem() {
				existing := strings.TrimSpace(request.GetStringSystem())
				if existing == "" {
					request.SetStringSystem(info.ChannelSetting.SystemPrompt)
				} else {
					request.SetStringSystem(info.ChannelSetting.SystemPrompt + "\n" + existing)
				}
			} else {
				systemContents := request.ParseSystem()
				newSystem := dto.ClaudeMediaMessage{Type: dto.ContentTypeText}
				newSystem.SetText(info.ChannelSetting.SystemPrompt)
				if len(systemContents) == 0 {
					request.System = []dto.ClaudeMediaMessage{newSystem}
				} else {
					request.System = append([]dto.ClaudeMediaMessage{newSystem}, systemContents...)
				}
			}
		}
	}

	if !rawPassThrough &&
		service.ShouldChatCompletionsUseResponsesGlobal(info.ChannelId, info.ChannelType, info.OriginModelName) {
		if info.RequireClaudeEmptyReplaySafe {
			return rejectClaudeEmptyReplayTarget()
		}
		result, convErr := service.ConvertRequest(c, info, types.RelayFormatOpenAI, request)
		if convErr != nil {
			return types.NewError(convErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		openAIRequest, ok := result.Value.(*dto.GeneralOpenAIRequest)
		if !ok {
			return types.NewError(fmt.Errorf("expected OpenAI chat completions request, got %T", result.Value), types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		usage, newApiErr := chatCompletionsViaResponses(c, info, adaptor, openAIRequest)
		if newApiErr != nil {
			return newApiErr
		}

		service.PostTextConsumeQuota(c, info, usage, nil)
		return nil
	}

	var requestBody io.Reader
	var retrySource []byte
	if rawPassThrough {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		info.UpstreamRequestBodySize = storage.Size()
		// Avoid materializing a disk-backed or large pass-through body just to
		// decide whether it can be retried. When in doubt do not replay it.
		if checkEmptyStreamReplay && !storage.IsDisk() && storage.Size() <= 1<<20 {
			if raw, readErr := storage.Bytes(); readErr == nil {
				info.ClaudeEmptyStreamReplaySafe = canReplayEmptyClaudeStream(raw)
			}
		}
		requestBody = common.ReaderOnly(storage)
	} else {
		convertedRequest, err := adaptor.ConvertClaudeRequest(c, info, request)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
		jsonData, err := common.Marshal(convertedRequest)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		// remove disabled fields for Claude API
		jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		// apply param override
		if len(info.ParamOverride) > 0 {
			jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
			if err != nil {
				return newAPIErrorFromParamOverride(err)
			}
		}

		jsonData, err = normalizeClaudeOutboundJSON(jsonData, info, convertedRequest)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		if info.AdaptClaudeResponseFormat {
			// An override can add these fields even when absent at ingress.
			outbound := gjson.ParseBytes(jsonData)
			info.AdaptClaudeResponseFormat = !outbound.Get("diagnostics").Exists() && !outbound.Get("safeguards").Exists()
		}
		if checkEmptyStreamReplay {
			info.ClaudeEmptyStreamReplaySafe = canReplayEmptyClaudeStream(jsonData)
		}
		if info.IsRequestCompatibilityEnabled() {
			retrySource = bytes.Clone(jsonData)
		}
		logger.LogDebug(c, "requestBody: %s", jsonData)
		body, size, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		defer closer.Close()
		jsonData = nil
		info.UpstreamRequestBodySize = size
		requestBody = body
	}

	if info.RequireClaudeEmptyReplaySafe && !info.ClaudeEmptyStreamReplaySafe {
		return rejectClaudeEmptyReplayTarget()
	}
	statusCodeMappingStr := c.GetString("status_code_mapping")
	var usage any
	toolThinkingRecovery := false
	// Bedrock prepares its SDK request in DoRequest but invokes upstream in
	// DoResponse. Keep both stages inside the same single-retry boundary.
	for attempt := 0; ; attempt++ {
		var httpResp *http.Response
		if attempt == 1 {
			event := service.NewRelayCompatibilityEvent(service.ClaudeHistoricalThinkingSignatureRetryRule, service.RelayCompatibilityEventTypeApplied)
			event.Action = "strip_historical_thinking_and_retry"
			if toolThinkingRecovery {
				event = service.NewRelayCompatibilityEvent(service.ClaudeToolThinkingSignatureRetryRule, service.RelayCompatibilityEventTypeApplied)
				event.Action = "strip_tool_turn_thinking_and_retry"
			}
			event.Outcome = "retry_started"
			event.Retried = true
			service.RecordRelayCompatibilityEvent(c, event)
		}
		resp, requestErr := adaptor.DoRequest(c, info, requestBody)
		if requestErr != nil {
			return types.NewOpenAIError(requestErr, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
		}
		if resp != nil {
			httpResp = resp.(*http.Response)
			info.IsStream = info.IsStream || strings.HasPrefix(httpResp.Header.Get("Content-Type"), "text/event-stream")
			if httpResp.StatusCode != http.StatusOK {
				newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			} else {
				usage, newAPIError = adaptor.DoResponse(c, httpResp, info)
			}
		} else {
			usage, newAPIError = adaptor.DoResponse(c, nil, info)
		}
		if newAPIError == nil {
			break
		}
		signatureRejected := attempt == 0 && isClaudeThinkingSignatureRejection(newAPIError)
		if signatureRejected && len(retrySource) > 0 {
			// Counts only: never log signed blocks or the history. This compares
			// ingress with the normalized payload before any SDK serialization.
			var outbound struct{ Messages []dto.ClaudeMessage }
			if common.Unmarshal(retrySource, &outbound) == nil && len(outbound.Messages) != 0 {
				logger.LogWarn(c, fmt.Sprintf("Claude thinking signature rejected: channel=%d status=%d unsigned_ingress=%d unsigned_pre_transport=%d",
					info.ChannelId, newAPIError.StatusCode, countClaudeUnsignedThinking(claudeReq.Messages), countClaudeUnsignedThinking(outbound.Messages)))
			}
		}
		// A race lane may already have private protocol frames after an HTTP 200,
		// even when Written() is false. Only an HTTP error before that stream
		// starts can be replayed in the race. Keep the existing serial policy.
		canRetrySignatureOnPath := info.ClaimStreamOutput == nil || (httpResp != nil && httpResp.StatusCode >= http.StatusBadRequest)
		if canRetrySignatureOnPath && signatureRejected && len(retrySource) > 0 && !c.Writer.Written() &&
			c.Request.Context().Err() == nil && (info.UpstreamContext == nil || info.UpstreamContext.Err() == nil) {
			if body, changed, toolRecovery := prepareClaudeSignatureRecovery(retrySource); changed &&
				(!info.RequireClaudeEmptyReplaySafe || canReplayEmptyClaudeStream(body)) && claimClaudeSignatureRetry(c, info) {
				toolThinkingRecovery = toolRecovery
				requestBody = bytes.NewReader(body)
				if checkEmptyStreamReplay {
					info.ClaudeEmptyStreamReplaySafe = canReplayEmptyClaudeStream(body)
				}
				info.UpstreamRequestBodySize = int64(len(body))
				// The retry may not return an upstream ID. Keep only its own ID.
				c.Set(common.UpstreamRequestIdKey, "")
				continue
			}
		}
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return newAPIError
	}

	if info.DeferStreamSettlement != nil {
		info.DeferStreamSettlement(func(winner *relaycommon.RelayInfo) { service.PostTextConsumeQuota(c, winner, usage.(*dto.Usage), nil) })
	} else {
		service.PostTextConsumeQuota(c, info, usage.(*dto.Usage), nil)
	}
	return nil
}

func rejectClaudeEmptyReplayTarget() *types.NewAPIError {
	return types.NewError(relaycommon.ErrClaudeEmptyReplayTargetUnsafe, types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
}
