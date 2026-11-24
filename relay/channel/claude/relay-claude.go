package claude

import (
	"encoding/json"
	"errors"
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
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func stopReasonClaude2OpenAI(reason string) string {
	return relayconvert.StopReasonClaudeToOpenAI(reason)
}

func maybeMarkClaudeRefusal(c *gin.Context, stopReason string) {
	if c == nil {
		return
	}
	if strings.EqualFold(stopReason, "refusal") {
		common.SetContextKey(c, constant.ContextKeyAdminRejectReason, "claude_stop_reason=refusal")
	}
}

func StreamResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.ChatCompletionsStreamResponse {
	return relayconvert.StreamResponseClaude2OpenAI(claudeResponse)
}

func ResponseClaude2OpenAI(claudeResponse *dto.ClaudeResponse) *dto.OpenAITextResponse {
	return relayconvert.ResponseClaude2OpenAI(claudeResponse)
}

type ClaudeResponseInfo = relayconvert.ClaudeResponseInfo

func cacheCreationTokensForOpenAIUsage(usage *dto.Usage) int {
	if usage == nil {
		return 0
	}
	openAIUsage := relayconvert.UsageFromClaudeUsage(usage)
	if openAIUsage == nil {
		return 0
	}
	return openAIUsage.PromptTokens - usage.PromptTokens - usage.PromptTokensDetails.CachedTokens
}

func buildOpenAIStyleUsageFromClaudeUsage(usage *dto.Usage) dto.Usage {
	mapped := relayconvert.UsageFromClaudeUsage(usage)
	if mapped == nil {
		return dto.Usage{}
	}
	return *mapped
}

func buildMessageDeltaPatchUsage(claudeResponse *dto.ClaudeResponse, claudeInfo *ClaudeResponseInfo) *dto.ClaudeUsage {
	return relayconvert.BuildMessageDeltaPatchUsage(claudeResponse, claudeInfo)
}

func shouldSkipClaudeMessageDeltaUsagePatch(info *relaycommon.RelayInfo) bool {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return true
	}
	if info == nil {
		return false
	}
	return info.ChannelSetting.PassThroughBodyEnabled
}

func patchClaudeMessageDeltaUsageData(data string, usage *dto.ClaudeUsage) string {
	return relayconvert.PatchClaudeMessageDeltaUsageData(data, usage)
}

func patchClaudeUsageObjectForClient(raw map[string]json.RawMessage, adjusted *dto.ClaudeUsage) {
	if raw == nil || adjusted == nil {
		return
	}
	for key, value := range map[string]int{
		"input_tokens":                adjusted.InputTokens,
		"cache_read_input_tokens":     adjusted.CacheReadInputTokens,
		"cache_creation_input_tokens": adjusted.CacheCreationInputTokens,
		"output_tokens":               adjusted.OutputTokens,
	} {
		raw[key], _ = common.Marshal(value)
	}
	for key, value := range map[string]int{
		"claude_cache_creation_5_m_tokens": adjusted.ClaudeCacheCreation5mTokens,
		"claude_cache_creation_1_h_tokens": adjusted.ClaudeCacheCreation1hTokens,
	} {
		if _, exists := raw[key]; exists {
			raw[key], _ = common.Marshal(value)
		}
	}
	var creation map[string]json.RawMessage
	if common.Unmarshal(raw["cache_creation"], &creation) == nil && creation != nil {
		creation["ephemeral_5m_input_tokens"], _ = common.Marshal(adjusted.GetCacheCreation5mTokens())
		creation["ephemeral_1h_input_tokens"], _ = common.Marshal(adjusted.GetCacheCreation1hTokens())
		raw["cache_creation"], _ = common.Marshal(creation)
	}
	delete(raw, "billing_usage")
}

func patchClaudeResponseUsageForClient(data string, info *relaycommon.RelayInfo, usage *dto.ClaudeUsage, nestedMessage bool) string {
	adjusted := service.AdjustClaudeUsageForClient(info, usage)
	if adjusted == usage {
		return data
	}
	var envelope map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(data, &envelope); err != nil {
		return data
	}
	target := envelope
	if nestedMessage {
		var message map[string]json.RawMessage
		if err := common.Unmarshal(envelope["message"], &message); err != nil || message == nil {
			return data
		}
		target = message
	}
	var rawUsage map[string]json.RawMessage
	if err := common.Unmarshal(target["usage"], &rawUsage); err != nil || rawUsage == nil {
		return data
	}
	patchClaudeUsageObjectForClient(rawUsage, adjusted)
	target["usage"], _ = common.Marshal(rawUsage)
	if nestedMessage {
		envelope["message"], _ = common.Marshal(target)
	}
	encoded, err := common.Marshal(envelope)
	if err != nil {
		return data
	}
	return string(encoded)
}

func FormatClaudeResponseInfo(claudeResponse *dto.ClaudeResponse, oaiResponse *dto.ChatCompletionsStreamResponse, claudeInfo *ClaudeResponseInfo) bool {
	return relayconvert.FormatClaudeResponseInfo(claudeResponse, oaiResponse, claudeInfo)
}

func claudeStreamStillPrivate(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c.Writer.Written() || info.EffectiveStreamOutputClaimed || c.GetBool("upstream_moderation_committed") {
		return false
	}
	if writer := helper.GetBufferedStreamWriter(c); writer != nil {
		return !writer.Committed() && !writer.ResponseWriter.Written()
	}
	return info.ClaimStreamOutput != nil
}

func claudeEmptyStreamError() *types.NewAPIError {
	return types.NewErrorWithStatusCode(relaycommon.ErrClaudeStreamEndedWithoutOutput, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
}

// claimClaudeStreamFrame commits both layers when a race also owns the writer.
// Committing the inner first-output buffer alone does not choose a winner.
func claimClaudeStreamFrame(c *gin.Context, info *relaycommon.RelayInfo, unsafe bool) *types.NewAPIError {
	if unsafe {
		c.Set("upstream_moderation_committed", true)
	}
	if info.ClaimStreamOutput != nil && !info.EffectiveStreamOutputClaimed {
		if !info.ClaimStreamOutput() {
			return types.NewError(relaycommon.ErrStreamRaceLost, types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
		}
		// Claude's scanner already records the first upstream frame time.
		info.EffectiveStreamOutputClaimed = true
	}
	if err := helper.CommitBufferedStream(c); err != nil {
		return types.NewDownstreamWriteError(err)
	}
	return nil
}

// A provider can report hosted-tool work inside usage without emitting a tool
// block. Unknown counter shapes are protected too; an all-zero record is not work.
func claudeFrameHasProtectedSignal(value any) bool {
	switch node := value.(type) {
	case map[string]any:
		for key, child := range node {
			switch key {
			case "safeguards", "safeguard_results", "prompt_filter_results", "content_filter_results", "safety_ratings":
				return true
			case "stop_details":
				if child != nil {
					return true
				}
			case "server_tool_use":
				if child == nil {
					continue
				}
				counters, ok := child.(map[string]any)
				if !ok {
					return true
				}
				for _, count := range counters {
					if n, ok := count.(float64); !ok || n != 0 {
						return true
					}
				}
			}
			if claudeFrameHasProtectedSignal(child) {
				return true
			}
		}
	case []any:
		for _, child := range node {
			if claudeFrameHasProtectedSignal(child) {
				return true
			}
		}
	}
	return false
}

func claudeStreamFrameUnsafe(response *dto.ClaudeResponse, data string) bool {
	var raw any
	if response == nil || common.UnmarshalJsonStr(data, &raw) != nil || claudeFrameHasProtectedSignal(raw) {
		return true
	}
	for _, block := range []*dto.ClaudeMediaMessage{response.ContentBlock, response.Delta} {
		if block != nil && (block.Type == "server_tool_use" || block.Type == "tool_use") && (block.Id == "" || block.Name == "") {
			// An incomplete tool frame doesn't prove that no tool started.
			return true
		}
	}
	switch response.Type {
	case "message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop", "ping", "error":
		return false
	default:
		return true
	}
}

func preserveClaudeStreamError(c *gin.Context, info *relaycommon.RelayInfo, response dto.ClaudeResponse, data string) {
	if !info.EffectiveStreamOutputClaimed &&
		!c.GetBool("upstream_moderation_committed") && (!info.ClaudeEmptyStreamReplaySafe || !c.Writer.Written()) {
		return
	}
	if err := helper.CommitBufferedStream(c); err != nil {
		return
	}
	c.Set("upstream_moderation_committed", true)
	if info.RelayFormat == types.RelayFormatClaude {
		helper.ClaudeChunkData(c, response, data)
	}
}

func HandleStreamResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, data string) *types.NewAPIError {
	managedStream := info.ClaudeEmptyStreamReplaySafe || info.ClaimStreamOutput != nil
	var claudeResponse dto.ClaudeResponse
	err := common.UnmarshalJsonStr(data, &claudeResponse)
	if err != nil {
		common.SysLog("error unmarshalling stream response: " + err.Error())
		if managedStream {
			return types.NewError(err, types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
		}
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	unsafeFrame := managedStream && claudeStreamFrameUnsafe(&claudeResponse, data)
	if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
		status := types.ClaudeErrorStatus(claudeError.Type)
		// Keep existing provider errors on the usual error path before commit.
		// An error carrying audit data must stay visible.
		if !managedStream || !unsafeFrame && claudeStreamStillPrivate(c, info) {
			// Buffering is only for local empty completions. Once a provider
			// sends its own error, don't discard a serial preamble that the old
			// path would have sent or let signature recovery replay that stream.
			if writer := helper.GetBufferedStreamWriter(c); writer != nil && !writer.Committed() && writer.Size() > 0 {
				if err := writer.Commit(); err != nil {
					return types.NewDownstreamWriteError(err)
				}
				return types.WithClaudeError(*claudeError, status, types.ErrOptionWithSkipRetry())
			}
			return types.WithClaudeError(*claudeError, status)
		}
		if unsafeFrame && managedStream {
			if claimErr := claimClaudeStreamFrame(c, info, true); claimErr != nil {
				return claimErr
			}
		}
		preserveClaudeStreamError(c, info, claudeResponse, data)
		return types.WithClaudeError(*claudeError, status, types.ErrOptionWithSkipRetry())
	}
	if managedStream && claudeResponse.Type == "error" && !unsafeFrame && claudeStreamStillPrivate(c, info) {
		return types.NewErrorWithStatusCode(errors.New("invalid upstream stream error frame"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	switch {
	case managedStream && (unsafeFrame || claudeStreamHasOutput(&claudeResponse) || claudeStreamHasHiddenThinkingProgress(&claudeResponse, data)):
		if !info.EffectiveStreamOutputClaimed || unsafeFrame {
			if claimErr := claimClaudeStreamFrame(c, info, unsafeFrame); claimErr != nil {
				return claimErr
			}
		}
	}
	if claudeResponse.StopReason != "" {
		maybeMarkClaudeRefusal(c, claudeResponse.StopReason)
	}
	if claudeResponse.Delta != nil && claudeResponse.Delta.StopReason != nil {
		maybeMarkClaudeRefusal(c, *claudeResponse.Delta.StopReason)
	}
	if managedStream && claudeResponse.Type == "message_stop" && claudeStreamStillPrivate(c, info) {
		if info.ClaudeEmptyStreamReplaySafe {
			return claudeEmptyStreamError()
		}
		return types.NewErrorWithStatusCode(errors.New(relaycommon.ErrClaudeStreamEndedWithoutOutput.Error()), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if info.RelayFormat == types.RelayFormatClaude {
		FormatClaudeResponseInfo(&claudeResponse, nil, claudeInfo)

		if claudeResponse.Type == "message_start" {
			// message_start, 获取usage
			if claudeResponse.Message != nil {
				info.UpstreamModelName = claudeResponse.Message.Model
			}
		} else if claudeResponse.Type == "message_delta" {
			// 确保 message_delta 的 usage 包含完整的 input_tokens 和 cache 相关字段
			// 解决 AWS Bedrock 等上游返回的 message_delta 缺少这些字段的问题
			if !shouldSkipClaudeMessageDeltaUsagePatch(info) {
				data = patchClaudeMessageDeltaUsageData(data, buildMessageDeltaPatchUsage(&claudeResponse, claudeInfo))
			}
		}
		// Settlement keeps the original accumulated usage. Only the public event
		// receives the configured deduction, so retries and final billing cannot
		// apply it twice.
		switch claudeResponse.Type {
		case "message_start":
			if claudeResponse.Message != nil && claudeResponse.Message.Usage != nil {
				data = patchClaudeResponseUsageForClient(data, info, claudeResponse.Message.Usage, true)
			}
		case "message_delta":
			data = patchClaudeResponseUsageForClient(data, info, buildMessageDeltaPatchUsage(&claudeResponse, claudeInfo), false)
		default:
			if claudeResponse.Usage != nil {
				data = patchClaudeResponseUsageForClient(data, info, claudeResponse.Usage, false)
			}
		}
		if claudeResponse.Type == "message_start" && info.AdaptClaudeResponseFormat {
			data = adaptClaudeMessageFormat(data, true)
		}
		helper.ClaudeChunkData(c, claudeResponse, data)
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		response := StreamResponseClaude2OpenAI(&claudeResponse)

		if !FormatClaudeResponseInfo(&claudeResponse, response, claudeInfo) {
			return nil
		}

		err = helper.ObjectData(c, response)
		if err != nil {
			logger.LogError(c, "send_stream_response_failed: "+err.Error())
		}
	}
	return nil
}

// Usage, structural frames and signatures alone cannot win. Preserve refusal
// and new block/delta types conservatively rather than silently replaying them.
func claudeStreamHasOutput(event *dto.ClaudeResponse) bool {
	if event.Completion != "" || len(event.Content) != 0 || event.StopDetails != nil || meaningfulClaudeStop(event.StopReason) {
		return true
	}
	for _, part := range []*dto.ClaudeMediaMessage{event.Delta, event.Message} {
		if part != nil && part.StopReason != nil && meaningfulClaudeStop(*part.StopReason) {
			return true
		}
	}
	if event.Message != nil {
		switch content := event.Message.Content.(type) {
		case nil:
		case []any:
			if len(content) != 0 {
				return true
			}
		case string:
			if content != "" {
				return true
			}
		default:
			return true
		}
	}
	var block *dto.ClaudeMediaMessage
	switch event.Type {
	case "content_block_start":
		block = event.ContentBlock
	case "content_block_delta":
		block = event.Delta
	default:
		return false
	}
	if block == nil {
		return false
	}
	switch block.Type {
	case "text", "text_delta":
		return block.GetText() != ""
	case "thinking", "thinking_delta":
		return block.Thinking != nil && *block.Thinking != ""
	case "input_json_delta":
		return block.PartialJson != nil && *block.PartialJson != ""
	case "tool_use", "server_tool_use":
		return block.Id != "" && block.Name != ""
	case "signature_delta":
		return false
	default:
		return block.Type != ""
	}
}

func claudeStreamHasHiddenThinkingProgress(event *dto.ClaudeResponse, data string) bool {
	if event.Type != "content_block_delta" || event.Delta == nil || event.Delta.Type != "thinking_delta" {
		return false
	}
	// A provider can report token progress with thinking.display=omitted.
	// Do not mistake that for a run which generated nothing.
	var progress struct {
		Delta struct {
			EstimatedTokens int64 `json:"estimated_tokens"`
		} `json:"delta"`
	}
	return common.UnmarshalJsonStr(data, &progress) == nil && progress.Delta.EstimatedTokens > 0
}

func meaningfulClaudeStop(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "", "end_turn":
		return false
	default:
		// Preserve explicit length/stop boundaries, refusal, tools and new reasons.
		return true
	}
}

// Settlement prefers the provider-shaped usage over the flat counters. Keep the
// token fallback in both, without replacing reported cache and provider fields.
func syncClaudeBillingUsage(claudeInfo *ClaudeResponseInfo, estimated bool) {
	usage := claudeInfo.Usage
	if billing := usage.BillingUsage; billing != nil && billing.ClaudeUsage != nil {
		billing.ClaudeUsage.InputTokens = usage.PromptTokens
		billing.ClaudeUsage.OutputTokens = usage.CompletionTokens
		billing.Estimated = billing.Estimated || estimated
		return
	}
	providerUsage := buildMessageDeltaPatchUsage(nil, claudeInfo)
	providerUsage.OutputTokens = usage.CompletionTokens
	if billing := dto.NewClaudeMessagesBillingUsage(providerUsage); billing != nil {
		billing.Estimated = estimated
		usage.BillingUsage = billing
	}
}

func HandleStreamFinalResponse(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo) {
	usage := claudeInfo.Usage
	estimated := false
	if usage.CompletionTokens == 0 || !claudeInfo.Done {
		if common.DebugEnabled {
			common.SysLog("claude response usage is not complete, maybe upstream error")
		}
		fallback := service.ResponseText2Usage(c, claudeInfo.ResponseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		if fallback.CompletionTokens > usage.CompletionTokens {
			usage.CompletionTokens = fallback.CompletionTokens
			estimated = true
		}
		hasReportedInput := usage.PromptTokensDetails.CachedTokens > 0 ||
			usage.PromptTokensDetails.CachedCreationTokens > 0 ||
			usage.ClaudeCacheCreation5mTokens > 0 ||
			usage.ClaudeCacheCreation1hTokens > 0
		if usage.PromptTokens == 0 && !hasReportedInput && fallback.PromptTokens > 0 {
			usage.PromptTokens = fallback.PromptTokens
			estimated = true
		}
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}
	usage.UsageSemantic = dto.BillingUsageSemanticAnthropic
	if estimated || usage.BillingUsage == nil {
		syncClaudeBillingUsage(claudeInfo, estimated)
	}

	if info.RelayFormat == types.RelayFormatClaude {
		//
	} else if info.RelayFormat == types.RelayFormatOpenAI {
		if info.ShouldIncludeUsage {
			publicUsage := service.AdjustUsageForClient(info, claudeInfo.Usage)
			openAIUsage := buildOpenAIStyleUsageFromClaudeUsage(publicUsage)
			response := helper.GenerateFinalUsageResponse(claudeInfo.ResponseId, claudeInfo.Created, info.UpstreamModelName, openAIUsage)
			err := helper.ObjectData(c, response)
			if err != nil {
				common.SysLog("send final response failed: " + err.Error())
			}
		}
		helper.Done(c)
	}
}

func ClaudeStreamHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	if info.ClaudeEmptyStreamReplaySafe && info.ClaimStreamOutput == nil && !c.Writer.Written() {
		originalWriter := c.Writer
		bufferedWriter := helper.NewBufferedStreamWriter(originalWriter)
		c.Writer = bufferedWriter
		defer func() {
			if !bufferedWriter.Committed() {
				bufferedWriter.Discard()
				helper.ResetEventStreamHeaders(c)
			}
			c.Writer = originalWriter
		}()
	}

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	var err *types.NewAPIError
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		err = HandleStreamResponseData(c, info, claudeInfo, data)
		if err != nil {
			sr.Stop(err)
		}
	})
	if err != nil {
		return nil, err
	}
	// 流异常结束（timeout/client_gone/scanner_error 等）且未收到任何上游数据时，
	// 按失败返回错误、不进入计费兜底（避免用本地估算 prompt tokens 对 0 数据请求扣费），
	// 让上层 shouldRetry/换渠道逻辑接管。
	if emptyErr := helper.StreamAbnormalEmptyError(c, info); emptyErr != nil {
		return nil, emptyErr
	}
	if info.ClaudeEmptyStreamReplaySafe && claudeStreamStillPrivate(c, info) {
		if info.UpstreamContext != nil && info.UpstreamContext.Err() != nil {
			return nil, types.NewErrorWithStatusCode(info.UpstreamContext.Err(), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		// Only a clean EOF after actual (non-effective) protocol frames is
		// equivalent to an empty message_stop. A zero-data transport loss
		// already took the non-retryable path above.
		if info.ReceivedResponseCount > 0 && info.StreamStatus != nil &&
			info.StreamStatus.EndReason == relaycommon.StreamEndReasonEOF && !info.StreamStatus.HasErrors() {
			return nil, claudeEmptyStreamError()
		}
	}
	if err := helper.CommitBufferedStream(c); err != nil {
		return nil, types.NewDownstreamWriteError(err)
	}

	HandleStreamFinalResponse(c, info, claudeInfo)
	return claudeInfo.Usage, nil
}

func HandleClaudeResponseData(c *gin.Context, info *relaycommon.RelayInfo, claudeInfo *ClaudeResponseInfo, httpResp *http.Response, data []byte) *types.NewAPIError {
	var claudeResponse dto.ClaudeResponse
	err := common.Unmarshal(data, &claudeResponse)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	if claudeError := claudeResponse.GetClaudeError(); claudeError != nil && claudeError.Type != "" {
		status := types.ClaudeErrorStatus(claudeError.Type)
		if httpResp != nil && httpResp.StatusCode >= 400 && httpResp.StatusCode <= 599 {
			status = httpResp.StatusCode
		}
		return types.WithClaudeError(*claudeError, status)
	}
	maybeMarkClaudeRefusal(c, claudeResponse.StopReason)
	if claudeInfo.Usage == nil {
		claudeInfo.Usage = &dto.Usage{}
	}
	if claudeResponse.Usage != nil {
		claudeInfo.Usage.PromptTokens = claudeResponse.Usage.InputTokens
		claudeInfo.Usage.CompletionTokens = claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.TotalTokens = claudeResponse.Usage.InputTokens + claudeResponse.Usage.OutputTokens
		claudeInfo.Usage.UsageSemantic = "anthropic"
		claudeInfo.Usage.BillingUsage = dto.NewClaudeMessagesBillingUsage(claudeResponse.Usage)
		claudeInfo.Usage.PromptTokensDetails.CachedTokens = claudeResponse.Usage.CacheReadInputTokens
		claudeInfo.Usage.PromptTokensDetails.CachedCreationTokens = claudeResponse.Usage.CacheCreationInputTokens
		claudeInfo.Usage.ClaudeCacheCreation5mTokens = claudeResponse.Usage.GetCacheCreation5mTokens()
		claudeInfo.Usage.ClaudeCacheCreation1hTokens = claudeResponse.Usage.GetCacheCreation1hTokens()
	}
	var responseData []byte
	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		openaiResponse := ResponseClaude2OpenAI(&claudeResponse)
		publicUsage := service.AdjustUsageForClient(info, claudeInfo.Usage)
		openaiResponse.Usage = buildOpenAIStyleUsageFromClaudeUsage(publicUsage)
		responseData, err = common.Marshal(openaiResponse)
		if err != nil {
			return types.NewError(err, types.ErrorCodeBadResponseBody)
		}
	case types.RelayFormatClaude:
		publicResponse := patchClaudeResponseUsageForClient(string(data), info, claudeResponse.Usage, false)
		if claudeResponse.Type == "message" && (httpResp == nil || httpResp.StatusCode == http.StatusOK) &&
			info.AdaptClaudeResponseFormat {
			publicResponse = adaptClaudeMessageFormat(publicResponse, false)
		}
		responseData = []byte(publicResponse)
	}

	if claudeResponse.Usage != nil && claudeResponse.Usage.ServerToolUse != nil && claudeResponse.Usage.ServerToolUse.WebSearchRequests > 0 {
		c.Set("claude_web_search_requests", claudeResponse.Usage.ServerToolUse.WebSearchRequests)
	}

	service.IOCopyBytesGracefully(c, httpResp, responseData)
	return nil
}

func ClaudeHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	claudeInfo := &ClaudeResponseInfo{
		ResponseId:   helper.GetResponseID(c),
		Created:      common.GetTimestamp(),
		Model:        info.UpstreamModelName,
		ResponseText: strings.Builder{},
		Usage:        &dto.Usage{},
	}
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	logger.LogDebug(c, "responseBody: %s", responseBody)
	handleErr := HandleClaudeResponseData(c, info, claudeInfo, resp, responseBody)
	if handleErr != nil {
		return nil, handleErr
	}
	return claudeInfo.Usage, nil
}
