package openai

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relay/channel/openrouter"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func sendStreamData(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool, reportedUsage *dto.Usage) error {
	if data == "" {
		return nil
	}

	if reportedUsage != nil && service.LiveModelProbeRewritesInput(info) {
		data = patchOpenAIResponseUsageForClient(data, info, reportedUsage)
	} else {
		var usageEnvelope struct {
			Usage *dto.Usage `json:"usage"`
		}
		if common.UnmarshalJsonStr(data, &usageEnvelope) == nil && usageEnvelope.Usage != nil {
			data = patchOpenAIResponseUsageForClient(data, info, usageEnvelope.Usage)
		}
	}

	if !forceFormat && !thinkToContent {
		return helper.StringData(c, data)
	}

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &lastStreamResponse); err != nil {
		return err
	}

	if !thinkToContent {
		return helper.ObjectData(c, lastStreamResponse)
	}

	hasThinkingContent := false
	hasContent := false
	var thinkingContent strings.Builder
	for _, choice := range lastStreamResponse.Choices {
		if len(choice.Delta.GetReasoningContent()) > 0 {
			hasThinkingContent = true
			thinkingContent.WriteString(choice.Delta.GetReasoningContent())
		}
		if len(choice.Delta.GetContentString()) > 0 {
			hasContent = true
		}
	}

	// Handle think to content conversion
	if info.ThinkingContentInfo.IsFirstThinkingContent {
		if hasThinkingContent {
			response := lastStreamResponse.Copy()
			for i := range response.Choices {
				// send `think` tag with thinking content
				response.Choices[i].Delta.SetContentString("<think>\n" + thinkingContent.String())
				response.Choices[i].Delta.ReasoningContent = nil
				response.Choices[i].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.IsFirstThinkingContent = false
			info.ThinkingContentInfo.HasSentThinkingContent = true
			return helper.ObjectData(c, response)
		}
	}

	if lastStreamResponse.Choices == nil || len(lastStreamResponse.Choices) == 0 {
		return helper.ObjectData(c, lastStreamResponse)
	}

	// Process each choice
	for i, choice := range lastStreamResponse.Choices {
		// Handle transition from thinking to content
		// only send `</think>` tag when previous thinking content has been sent
		if hasContent && !info.ThinkingContentInfo.SendLastThinkingContent && info.ThinkingContentInfo.HasSentThinkingContent {
			response := lastStreamResponse.Copy()
			for j := range response.Choices {
				response.Choices[j].Delta.SetContentString("\n</think>\n")
				response.Choices[j].Delta.ReasoningContent = nil
				response.Choices[j].Delta.Reasoning = nil
			}
			info.ThinkingContentInfo.SendLastThinkingContent = true
			helper.ObjectData(c, response)
		}

		// Convert reasoning content to regular content if any
		if len(choice.Delta.GetReasoningContent()) > 0 {
			lastStreamResponse.Choices[i].Delta.SetContentString(choice.Delta.GetReasoningContent())
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		} else if !hasThinkingContent && !hasContent {
			// flush thinking content
			lastStreamResponse.Choices[i].Delta.ReasoningContent = nil
			lastStreamResponse.Choices[i].Delta.Reasoning = nil
		}
	}

	return helper.ObjectData(c, lastStreamResponse)
}

func OaiStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewOpenAIError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse, http.StatusInternalServerError)
	}

	defer service.CloseResponseBodyGracefully(resp)

	// The live probe also needs to hold role/empty preambles until output.
	// Sharing the buffer must not enable generic SSE error retry.
	retryStreamErrors := operation_setting.IsResponsesStreamErrorRetryEnabled()
	var retryWriter *upstreamStreamRetryWriter
	if retryStreamErrors || info.LiveModelProbe.CanEnforce() {
		originalWriter := c.Writer
		retryWriter = newUpstreamStreamRetryWriter(originalWriter)
		c.Writer = retryWriter
		defer func() { c.Writer = originalWriter }()
	}
	var streamErr *types.NewAPIError

	model := info.UpstreamModelName
	var responseId string
	var createAt int64 = 0
	var systemFingerprint string
	var containStreamUsage bool
	var responseTextBuilder strings.Builder
	var toolCount int
	var usage = &dto.Usage{}
	var reportedUsage, pendingUsage *dto.Usage
	var lastStreamData string
	var secondLastStreamData string // 存储倒数第二个stream data，用于音频模型

	// 检查是否为音频模型
	isAudioModel := strings.Contains(strings.ToLower(model), "audio")

	var pendingContent, sentContent bool
	flushPending := func(sr *helper.StreamResult) {
		if lastStreamData == "" {
			return
		}
		size, errorCount := c.Writer.Size(), len(c.Errors)
		if err := handleStreamFormat(c, info, lastStreamData, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent, pendingUsage); err != nil {
			sr.Error(err)
		} else if pendingContent && len(c.Errors) == errorCount && c.Writer.Written() && c.Writer.Size() > size {
			sentContent = true
		}
		if isAudioModel {
			secondLastStreamData = lastStreamData
		}
		lastStreamData = ""
		pendingUsage = nil
	}

	observeUsage := func(data string, upstream *dto.Usage, model string, afterAuditContent bool) *types.NewAPIError {
		reported := *normalizedClientUsage(upstream)
		applyUsagePostProcessing(info, &reported, common.StringToByteSlice(data))
		reportedUsage = mergeLiveTextStreamUsage(reportedUsage, &reported)
		// Only the current upstream frame is new probe evidence. The cumulative
		// snapshot is for settlement and usage presentation, not a new report.
		if afterAuditContent {
			return service.CheckLiveModelProbeStreamUsageAfterContent(c, info, &reported, model)
		}
		return service.CheckLiveModelProbe(c, info, &reported, model)
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		if streamDataContainsModerationMetadata(data) {
			flushPending(sr)
			c.Set("upstream_moderation_committed", true)
			// Moderation metadata is meaningful upstream output even without
			// visible choices. Commit buffered preamble first, then forward the
			// exact JSON before a later error can trigger a channel retry or force
			// format reconstruction.
			if retryWriter != nil && !retryWriter.committed {
				if err := retryWriter.Commit(); err != nil {
					streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
					sr.Stop(streamErr)
					return
				}
			}
			if info.LiveModelProbe != nil {
				protectLiveChatToolUsage(info, data)
				var auditFrame struct {
					dto.GeneralErrorResponse
					Usage *dto.Usage `json:"usage"`
					Model string     `json:"model"`
				}
				if common.UnmarshalJsonStr(data, &auditFrame) == nil && auditFrame.Usage != nil {
					// Judge only the isolated usage object. An audit frame or
					// committed headers alone are not delivered ordinary content.
					afterContent := sentContent && auditFrame.Error == nil
					streamErr = observeUsage(data, auditFrame.Usage, auditFrame.Model, afterContent)
					if streamErr != nil {
						sr.Stop(streamErr)
						return
					}
					if afterContent && service.LiveModelProbeRewritesInput(info) {
						data = patchChatAuditUsageForClient(data, info, reportedUsage)
					}
				}
			}
			if err := helper.StringData(c, data); err != nil {
				sr.Error(err)
			}
			return
		}
		var envelope dto.GeneralErrorResponse
		if common.UnmarshalJsonStr(data, &envelope) == nil {
			if upstreamError := envelope.TryToOpenAIError(); upstreamError != nil {
				info.StreamStatus.RecordUpstreamError(types.WithOpenAIError(*upstreamError, responsesStreamErrorStatus(upstreamError)))
				if retryStreamErrors && !retryWriter.committed {
					streamErr = types.WithOpenAIError(*upstreamError, responsesStreamErrorStatus(upstreamError))
					markResponsesStreamErrorBeforeCommit(c, info)
					sr.Stop(streamErr)
					return
				}
				// Keep the original partial stream when generic retry is disabled
				// or output has already been committed.
				sr.Error(types.WithOpenAIError(*upstreamError, responsesStreamErrorStatus(upstreamError)))
			}
		}
		frame, parseErr := processTokenData(info, data, &responseTextBuilder, &toolCount)
		if parseErr != nil {
			logger.LogError(c, "error processing stream token data: "+parseErr.Error())
			sr.Error(parseErr)
		}
		var frameUsage *dto.Usage
		if info.LiveModelProbe != nil {
			protectLiveChatToolUsage(info, data)
			if frame.usage != nil {
				// Flush the preceding frame before judging this usage. An empty
				// role still stays buffered; ordinary content must not be replayed.
				flushPending(sr)
				afterAuditContent := sentContent && frame.usageOnly && envelope.Error == nil && c.GetBool("upstream_moderation_committed")
				streamErr = observeUsage(data, frame.usage, frame.model, afterAuditContent)
				if streamErr != nil {
					sr.Stop(streamErr)
					return
				}
				frameUsage = reportedUsage
			}
		}
		if retryWriter != nil && !retryWriter.committed && (envelope.Error != nil || chatStreamDataCommitsOutput(data)) {
			// Commit time is the real first byte; keep the scanner's received count.
			received := info.ReceivedResponseCount
			info.ResetFirstResponseTime()
			info.ReceivedResponseCount = received
			info.SetFirstResponseTime()
			if err := retryWriter.Commit(); err != nil {
				streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				sr.Stop(streamErr)
				return
			}
		}
		flushPending(sr)
		lastStreamData = data
		pendingUsage = frameUsage
		pendingContent = frame.hasContent && envelope.Error == nil
	})

	if streamErr != nil {
		return nil, streamErr
	}

	// 流异常结束且 0 上游数据：按失败处理，不走本地估算计费兜底
	if emptyErr := helper.StreamAbnormalEmptyError(c, info); emptyErr != nil {
		return nil, emptyErr
	}

	// 对音频模型，从倒数第二个stream data中提取usage信息
	if isAudioModel && secondLastStreamData != "" {
		var streamResp struct {
			Usage *dto.Usage `json:"usage"`
		}
		err := common.Unmarshal([]byte(secondLastStreamData), &streamResp)
		if err == nil && streamResp.Usage != nil && service.ValidUsage(streamResp.Usage) {
			usage = streamResp.Usage
			containStreamUsage = true

			if common.DebugEnabled {
				logger.LogDebug(c, "Audio model usage extracted from second last SSE: PromptTokens=%d, CompletionTokens=%d, TotalTokens=%d, InputTokens=%d, OutputTokens=%d",
					usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens,
					usage.InputTokens, usage.OutputTokens)
			}
		}
	}

	// 处理最后的响应
	shouldSendLastResp := true
	if lastStreamData != "" {
		if err := handleLastResponse(lastStreamData, &responseId, &createAt, &systemFingerprint, &model, &usage,
			&containStreamUsage, info, &shouldSendLastResp); err != nil {
			logger.LogError(c, fmt.Sprintf("error handling last response: %s, lastStreamData: [%s]", err.Error(), lastStreamData))
		}
	}

	if service.ValidUsage(reportedUsage) {
		usage = reportedUsage
		containStreamUsage = true
	}

	if info.RelayFormat == types.RelayFormatOpenAI {
		if shouldSendLastResp {
			_ = sendStreamData(c, info, lastStreamData, info.ChannelSetting.ForceFormat, info.ChannelSetting.ThinkingToContent, pendingUsage)
		}
	}

	if !containStreamUsage {
		usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		usage.CompletionTokens += toolCount * 7
	}

	applyUsagePostProcessing(info, usage, common.StringToByteSlice(lastStreamData))

	HandleFinalResponse(c, info, lastStreamData, responseId, createAt, model, systemFingerprint, usage, containStreamUsage)

	if retryWriter != nil {
		if err := retryWriter.Commit(); err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
	}
	return usage, nil
}

func OpenaiHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	var simpleResponse dto.OpenAITextResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	logger.LogDebug(c, "upstream response body: %s", responseBody)
	// Unmarshal to simpleResponse
	if info.ChannelType == constant.ChannelTypeOpenRouter && info.ChannelOtherSettings.IsOpenRouterEnterprise() {
		// 尝试解析为 openrouter enterprise
		var enterpriseResponse openrouter.OpenRouterEnterpriseResponse
		err = common.Unmarshal(responseBody, &enterpriseResponse)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
		if enterpriseResponse.Success {
			responseBody = enterpriseResponse.Data
		} else {
			logger.LogError(c, fmt.Sprintf("openrouter enterprise response success=false, data: %s", enterpriseResponse.Data))
			return nil, types.NewOpenAIError(fmt.Errorf("openrouter response success=false"), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
		}
	}

	err = common.Unmarshal(responseBody, &simpleResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}

	if oaiError := simpleResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	for _, choice := range simpleResponse.Choices {
		if choice.FinishReason == constant.FinishReasonContentFilter {
			common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "openai_finish_reason=content_filter")
			break
		}
	}

	forceFormat := false
	if info.ChannelSetting.ForceFormat {
		forceFormat = true
	}

	// Use one normalized reported snapshot for both the probe and settlement.
	// Aliases are real usage, not a reason to replace the upstream counts.
	simpleResponse.Usage = *normalizedClientUsage(&simpleResponse.Usage)
	applyUsagePostProcessing(info, &simpleResponse.Usage, responseBody)
	if info.LiveModelProbe != nil {
		protectLiveChatToolUsage(info, string(responseBody))
		if probeErr := service.CheckLiveModelProbe(c, info, &simpleResponse.Usage, simpleResponse.Model); probeErr != nil {
			return nil, probeErr
		}
	}
	usageModified := false
	if simpleResponse.Usage.PromptTokens == 0 {
		completionTokens := simpleResponse.Usage.CompletionTokens
		if completionTokens == 0 {
			for _, choice := range simpleResponse.Choices {
				ctkm := service.CountTextToken(choice.Message.StringContent()+choice.Message.GetReasoningContent(), info.UpstreamModelName)
				completionTokens += ctkm
			}
		}
		simpleResponse.Usage = dto.Usage{
			PromptTokens:     info.GetEstimatePromptTokens(),
			CompletionTokens: completionTokens,
			TotalTokens:      info.GetEstimatePromptTokens() + completionTokens,
		}
		applyUsagePostProcessing(info, &simpleResponse.Usage, responseBody)
		usageModified = true
	}

	settlementUsage := simpleResponse.Usage
	publicUsage := service.AdjustUsageForClient(info, &simpleResponse.Usage)
	if publicUsage != &simpleResponse.Usage {
		simpleResponse.Usage = *publicUsage
	}

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if usageModified {
			var bodyMap map[string]interface{}
			err = common.Unmarshal(responseBody, &bodyMap)
			if err != nil {
				return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
			}
			bodyMap["usage"] = simpleResponse.Usage
			responseBody, _ = common.Marshal(bodyMap)
		}
		responseBody = []byte(patchOpenAIResponseUsageForClient(string(responseBody), info, &settlementUsage))
		if forceFormat {
			responseBody, err = common.Marshal(simpleResponse)
			if err != nil {
				return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
			}
		} else {
			break
		}
	case types.RelayFormatClaude:
		convertResult, err := relayconvert.ConvertResponse(c, info, types.RelayFormatClaude, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		claudeRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = claudeRespStr
	case types.RelayFormatGemini:
		convertResult, err := relayconvert.ConvertResponse(c, info, types.RelayFormatGemini, &simpleResponse)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		geminiRespStr, err := common.Marshal(convertResult.Value)
		if err != nil {
			return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
		}
		responseBody = geminiRespStr
	}

	service.IOCopyBytesGracefully(c, resp, responseBody)

	return &settlementUsage, nil
}
