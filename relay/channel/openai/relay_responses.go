package openai

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	}
	if oaiError := responsesResponse.GetOpenAIError(); oaiError != nil && oaiError.Type != "" {
		return nil, types.WithOpenAIError(*oaiError, resp.StatusCode)
	}

	if responsesResponse.HasImageGenerationCall() {
		c.Set("image_generation_call", true)
		c.Set("image_generation_call_quality", responsesResponse.GetQuality())
		c.Set("image_generation_call_size", responsesResponse.GetSize())
	}
	recordResponsesStateChannelAffinity(c, info, service.CollectOpenAIResponsesAffinityAliases(&responsesResponse))

	// compute usage before writing so the public response can use the same
	// deduction semantics while settlement retains this original value.
	usage := normalizedResponsesUsage(responsesResponse.Usage)
	responseBody = []byte(patchResponsesUsageForClient(string(responseBody), info, &usage, false))
	service.IOCopyBytesGracefully(c, resp, responseBody)
	if info == nil || info.ResponsesUsageInfo == nil || info.ResponsesUsageInfo.BuiltInTools == nil {
		return &usage, nil
	}
	// 解析 Tools 用量
	for _, tool := range responsesResponse.Tools {
		buildToolinfo, ok := info.ResponsesUsageInfo.BuiltInTools[common.Interface2String(tool["type"])]
		if !ok || buildToolinfo == nil {
			logger.LogError(c, fmt.Sprintf("BuiltInTools not found for tool type: %v", tool["type"]))
			continue
		}
		buildToolinfo.CallCount++
	}
	return &usage, nil
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var usage = &dto.Usage{}
	var responseTextBuilder strings.Builder
	var streamErr *types.NewAPIError
	partialFunctionCalls := make(responsesPartialFunctionCalls)
	retryEnabled := operation_setting.IsResponsesStreamErrorRetryEnabled()
	var retryWriter *upstreamStreamRetryWriter
	if retryEnabled {
		originalWriter := c.Writer
		retryWriter = newUpstreamStreamRetryWriter(originalWriter)
		c.Writer = retryWriter
		defer func() {
			c.Writer = originalWriter
		}()
	}
	var affinityAliases []string
	addAffinityAliases := func(values ...string) {
		affinityAliases = append(affinityAliases, values...)
	}
	addResponseAffinityAliases := func(response *dto.OpenAIResponsesResponse) {
		addAffinityAliases(service.CollectOpenAIResponsesAffinityAliases(response)...)
	}

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {

		// 检查当前数据是否包含 completed 状态和 usage 信息
		var streamResponse dto.ResponsesStreamResponse
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			logger.LogError(c, "failed to unmarshal stream response: "+err.Error())
			if retryWriter != nil && !retryWriter.committed {
				streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
				markResponsesStreamErrorBeforeCommit(c, info)
				sr.Stop(streamErr)
				return
			}
			sr.Error(err)
			return
		}
		// A compatible upstream may put the terminal kind on the SSE header
		// and send a flat error object as data. Do not let a contradictory
		// header replace a normal Responses event carrying actual output.
		kind := strings.ToLower(strings.TrimSpace(streamResponse.Type))
		if !strings.HasPrefix(kind, "response.") && kind != "error" && kind != "ping" && kind != "keepalive" {
			switch header := strings.ToLower(strings.TrimSpace(sr.EventName())); header {
			case "error", "response.error", "response.failed":
				streamResponse.Type = header
			}
		}
		bufferPartial := retryWriter != nil && !retryWriter.committed && partialFunctionCalls.bufferEvent(data)
		moderationFrame := streamDataContainsModerationMetadata(data) && !bufferPartial
		if moderationFrame {
			c.Set("upstream_moderation_committed", true)
			// Commit before error handling and forward the exact JSON. This frame
			// is meaningful output even when it has no visible text; it must not
			// be lost by a retry or rebuilt through a DTO.
			if retryWriter != nil && !retryWriter.committed {
				if err := retryWriter.Commit(); err != nil {
					streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
					sr.Stop(streamErr)
					return
				}
			}
			if err := helper.ResponseChunkData(c, streamResponse, data); err != nil {
				sr.Error(err)
				return
			}
		}

		upstreamStreamErr := responsesStreamEventError(&streamResponse, data)
		if upstreamStreamErr != nil {
			info.StreamStatus.RecordUpstreamError(upstreamStreamErr)
			if !retryEnabled {
				recordResponsesStreamRetryRecommendation(c)
			} else if retryWriter != nil && !retryWriter.committed {
				streamErr = upstreamStreamErr
				markResponsesStreamErrorBeforeCommit(c, info)
				sr.Stop(streamErr)
				return
			}
			if !moderationFrame {
				sendResponsesStreamData(c, info, streamResponse, data)
			}
			// The provider already ended the stream. Keep committed output and
			// its usage on this connection instead of replaying or waiting for EOF.
			sr.Stop(upstreamStreamErr)
			return
		}

		if retryWriter != nil && !retryWriter.committed && !bufferPartial && responsesStreamDataCommitsOutput(&streamResponse, data) {
			// Commit time is the real first byte; keep the scanner's received count.
			received := info.ReceivedResponseCount
			info.ResetFirstResponseTime()
			info.ReceivedResponseCount = received
			info.SetFirstResponseTime()
			if err := retryWriter.Commit(); err != nil {
				// Commit can fail after a partial downstream write. This is a local
				// delivery failure, not an upstream error that can be replayed.
				streamErr = types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponse, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
				sr.Stop(streamErr)
				return
			}
		}

		if !moderationFrame {
			sendResponsesStreamData(c, info, streamResponse, data)
		}
		addResponseAffinityAliases(streamResponse.Response)
		if streamResponse.Item != nil {
			addAffinityAliases(streamResponse.Item.ID)
		}
		if streamResponse.ItemID != "" {
			addAffinityAliases(streamResponse.ItemID)
		}
		switch streamResponse.Type {
		case "response.completed", "response.incomplete":
			if streamResponse.Response != nil {
				if streamResponse.Response.Usage != nil {
					normalized := normalizedResponsesUsage(streamResponse.Response.Usage)
					*usage = normalized
				}
				if streamResponse.Response.HasImageGenerationCall() {
					c.Set("image_generation_call", true)
					c.Set("image_generation_call_quality", streamResponse.Response.GetQuality())
					c.Set("image_generation_call_size", streamResponse.Response.GetSize())
				}
			}
		case "response.output_text.delta":
			// 处理输出文本
			responseTextBuilder.WriteString(streamResponse.Delta)
		case dto.ResponsesOutputTypeItemDone:
			// 函数调用处理
			if streamResponse.Item != nil {
				switch streamResponse.Item.Type {
				case dto.BuildInCallWebSearchCall:
					if info != nil && info.ResponsesUsageInfo != nil && info.ResponsesUsageInfo.BuiltInTools != nil {
						if webSearchTool, exists := info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview]; exists && webSearchTool != nil {
							webSearchTool.CallCount++
						}
					}
				}
			}
		}
	})
	if streamErr != nil {
		return nil, streamErr
	}
	if retryWriter != nil && !retryWriter.committed {
		streamErr = responsesStreamPrematureEndError(info)
		markResponsesStreamErrorBeforeCommit(c, info)
		return nil, streamErr
	}
	recordResponsesStateChannelAffinity(c, info, affinityAliases)

	if usage.CompletionTokens == 0 {
		// 计算输出文本的 token 数量
		tempStr := responseTextBuilder.String()
		if len(tempStr) > 0 {
			// 非正常结束，使用输出文本的 token 数量
			completionTokens := service.CountTextToken(tempStr, info.UpstreamModelName)
			usage.CompletionTokens = completionTokens
		}
	}

	if usage.PromptTokens == 0 && usage.CompletionTokens != 0 {
		usage.PromptTokens = info.GetEstimatePromptTokens()
	}

	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens

	return usage, nil
}

func responsesStreamEventError(streamResponse *dto.ResponsesStreamResponse, rawData string) *types.NewAPIError {
	eventType := strings.ToLower(strings.TrimSpace(streamResponse.Type))
	if eventType != "error" && eventType != "response.error" && eventType != "response.failed" &&
		streamResponse.Error == nil && (streamResponse.Response == nil || streamResponse.Response.Error == nil) {
		return nil
	}

	// Prefer response.error, then error. Decode only the error frame again
	// so numeric provider codes do not get rounded through float64.
	body := []byte(rawData)
	var envelope struct {
		Response struct {
			Error any `json:"error"`
		} `json:"response"`
		Error any `json:"error"`
	}
	if common.UnmarshalUseNumber(body, &envelope) == nil {
		for _, field := range []any{envelope.Response.Error, envelope.Error} {
			if providerError := dto.GetOpenAIError(field); providerError != nil &&
				(providerError.Type != "" || providerError.Message != "" || responsesStreamErrorHasCode(providerError.Code)) {
				return types.WithOpenAIError(*providerError, responsesStreamErrorStatus(providerError))
			}
		}
	}
	// Only classify flat fields once the frame is known to be an error.
	// A JSON type such as response.failed names the event, not an error detail.
	var direct types.OpenAIError
	if common.UnmarshalUseNumber(body, &direct) == nil && (direct.Message != "" || responsesStreamErrorHasCode(direct.Code)) {
		return types.WithOpenAIError(direct, responsesStreamErrorStatus(&direct))
	}
	return types.NewOpenAIError(
		fmt.Errorf("upstream Responses stream returned %s", streamResponse.Type),
		types.ErrorCodeBadResponse,
		http.StatusBadGateway,
	)
}

func responsesStreamErrorHasCode(code any) bool {
	switch value := code.(type) {
	case string:
		return strings.TrimSpace(value) != ""
	case float64, json.Number:
		return true
	default:
		return false
	}
}

func responsesStreamErrorStatus(openAIError *types.OpenAIError) int {
	if openAIError == nil {
		return http.StatusBadGateway
	}
	errorType := strings.ToLower(strings.TrimSpace(openAIError.Type))
	errorCode := strings.ToLower(strings.TrimSpace(fmt.Sprintf("%v", openAIError.Code)))
	if code, ok := openAIError.Code.(json.Number); ok {
		if numeric, err := code.Float64(); err == nil && numeric == http.StatusTooManyRequests {
			// Keep the original numeric spelling in the error, not the status mapping.
			errorCode = "429"
		}
	}
	switch {
	case errorType == "too_many_requests", errorType == "rate_limit_error", errorType == "rate_limit_exceeded",
		errorCode == "rate_limit_exceeded", errorCode == "429",
		strings.Contains(strings.ToLower(openAIError.Message), "exceeded token rate limit"),
		strings.Contains(strings.ToLower(openAIError.Message), "exceeded request rate limit"):

		return http.StatusTooManyRequests
	case errorType == "invalid_request", errorType == "invalid_request_error",
		errorCode == "context_length_exceeded", errorCode == "context_window_exceeded":
		return http.StatusBadRequest
	case errorType == "server_error", errorType == "model_error", errorCode == "server_error":
		return http.StatusInternalServerError
	default:
		return http.StatusBadGateway
	}
}

// Classify the original event JSON, not just the DTO: refusal, reasoning
// summaries, audio/image and future tool fields must never be silently dropped
// when deciding whether an already delivered result can be replayed.
func responsesStreamDataCommitsOutput(event *dto.ResponsesStreamResponse, data string) bool {
	var raw map[string]json.RawMessage
	if common.UnmarshalJsonStr(data, &raw) != nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(event.Type)) {
	case "response.created", "response.queued", "response.in_progress", "keepalive", "ping":
		return false
	case "response.output_item.added", "response.output_item.done":
		return responsesRawItemHasOutput(raw["item"], event.Type == "response.output_item.done")
	case "response.content_part.added", "response.content_part.done",
		"response.reasoning_summary_part.added", "response.reasoning_summary_part.done":
		return responsesRawPartHasOutput(raw["part"])
	case "response.output_text.delta", "response.reasoning_text.delta", "response.reasoning_summary_text.delta",
		"response.refusal.delta", "response.function_call_arguments.delta", "response.custom_tool_call_input.delta":
		return responsesRawValueHasOutput(raw["delta"])
	case "response.output_text.done", "response.reasoning_text.done", "response.reasoning_summary_text.done":
		return responsesRawValueHasOutput(raw["text"])
	case "response.refusal.done":
		return responsesRawValueHasOutput(raw["refusal"])
	case "response.function_call_arguments.done":
		// A complete tool call is actionable even with an empty argument string.
		return true
	case "response.custom_tool_call_input.done":
		return true
	case "response.completed", "response.incomplete":
		var response struct {
			Output []json.RawMessage `json:"output"`
		}
		if common.Unmarshal(raw["response"], &response) != nil {
			return true
		}
		for _, item := range response.Output {
			if responsesRawItemHasOutput(item, true) {
				return true
			}
		}
		return false
	default:
		// Unknown events may represent real tool/multimodal output. Preserve
		// the conservative no-replay boundary rather than guessing them empty.
		return true
	}
}

func responsesRawValueHasOutput(raw json.RawMessage) bool {
	value := strings.TrimSpace(string(raw))
	return value != "" && value != "null" && value != `""` && value != "[]"
}

func responsesRawPartHasOutput(raw json.RawMessage) bool {
	var part map[string]json.RawMessage
	if common.Unmarshal(raw, &part) != nil || part == nil {
		return true
	}
	for key, value := range part {
		switch key {
		case "type", "annotations":
			continue
		default:
			if responsesRawValueHasOutput(value) {
				return true
			}
		}
	}
	return false
}

func responsesRawItemHasOutput(raw json.RawMessage, done bool) bool {
	var item map[string]json.RawMessage
	if common.Unmarshal(raw, &item) != nil || item == nil {
		return true
	}
	var kind string
	_ = common.Unmarshal(item["type"], &kind)
	switch kind {
	case "message", "reasoning":
		for _, key := range []string{"content", "summary"} {
			var parts []json.RawMessage
			if value := item[key]; len(value) > 0 && string(value) != "null" {
				if common.Unmarshal(value, &parts) != nil {
					return true
				}
				for _, part := range parts {
					if responsesRawPartHasOutput(part) {
						return true
					}
				}
			}
		}
		return responsesRawValueHasOutput(item["encrypted_content"])
	case "function_call", "custom_tool_call":
		return done || responsesRawValueHasOutput(item["arguments"]) || responsesRawValueHasOutput(item["input"])
	default:
		return true
	}
}

func responsesStreamPrematureEndError(info *relaycommon.RelayInfo) *types.NewAPIError {
	if info != nil && info.StreamStatus != nil {
		switch info.StreamStatus.EndReason {
		case relaycommon.StreamEndReasonClientGone:
			return types.NewOpenAIError(
				fmt.Errorf("client disconnected before the Responses stream produced output"),
				types.ErrorCodeBadResponse,
				499,
				types.ErrOptionWithSkipRetry(),
			)
		case relaycommon.StreamEndReasonTimeout:
			return types.NewOpenAIError(
				fmt.Errorf("upstream Responses stream timed out before producing output"),
				types.ErrorCodeBadResponse,
				http.StatusGatewayTimeout,
			)
		}
	}
	return types.NewOpenAIError(
		fmt.Errorf("upstream Responses stream ended before completion or output"),
		types.ErrorCodeBadResponse,
		http.StatusBadGateway,
	)
}

func markResponsesStreamErrorBeforeCommit(c *gin.Context, info *relaycommon.RelayInfo) {
	c.Set("upstream_stream_error_before_commit", true)
	if info != nil {
		info.ResponsesStreamErrorBeforeCommit = true
		info.ResetFirstResponseTime()
	}
	helper.ResetEventStreamHeaders(c)
	event := service.NewRelayCompatibilityEvent(
		service.ResponsesStreamErrorRetryRule,
		service.RelayCompatibilityEventTypeApplied,
	)
	event.Action = "retry_early_responses_stream_error_before_downstream_commit"
	event.Outcome = "accepted"
	event.Retried = true
	service.RecordRelayCompatibilityEvent(c, event)
}

func recordResponsesStreamRetryRecommendation(c *gin.Context) {
	event := service.NewRelayCompatibilityEvent(
		service.ResponsesStreamErrorRetryRule,
		service.RelayCompatibilityEventTypeRecommendation,
	)
	event.Action = "recommend_enable_rule"
	event.Outcome = "disabled"
	service.RecordRelayCompatibilityEvent(c, event)
}

func recordResponsesStateChannelAffinity(c *gin.Context, info *relaycommon.RelayInfo, aliases []string) {
	if info == nil {
		return
	}
	service.RecordResponsesStateChannelAffinity(c, info.ChannelId, info.OriginModelName, info.UsingGroup, aliases)
}
