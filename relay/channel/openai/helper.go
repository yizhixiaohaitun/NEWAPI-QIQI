package openai

import (
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/types"

	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
)

// 辅助函数
func HandleStreamFormat(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool) error {
	return handleStreamFormat(c, info, data, forceFormat, thinkToContent, nil)
}

func handleStreamFormat(c *gin.Context, info *relaycommon.RelayInfo, data string, forceFormat bool, thinkToContent bool, reportedUsage *dto.Usage) error {
	info.SendResponseCount++

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		return sendStreamData(c, info, data, forceFormat, thinkToContent, reportedUsage)
	case types.RelayFormatClaude:
		return handleClaudeFormat(c, data, info)
	case types.RelayFormatGemini:
		return handleGeminiFormat(c, data, info)
	}
	return nil
}

func handleClaudeFormat(c *gin.Context, data string, info *relaycommon.RelayInfo) error {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(data), &streamResponse); err != nil {
		return err
	}

	if streamResponse.Usage != nil {
		info.ClaudeConvertInfo.Usage = streamResponse.Usage
		streamResponse.Usage = service.AdjustUsageForClient(info, streamResponse.Usage)
	}
	result, err := relayconvert.ConvertStreamResponse(c, info, types.RelayFormatClaude, &streamResponse)
	if err != nil {
		return err
	}
	claudeResponses, ok := result.Value.([]*dto.ClaudeResponse)
	if !ok {
		return fmt.Errorf("expected Claude stream responses, got %T", result.Value)
	}
	sendClaudeStreamResponses(c, info, claudeResponses)
	return nil
}

func sendClaudeStreamResponses(c *gin.Context, info *relaycommon.RelayInfo, responses []*dto.ClaudeResponse) {
	probedChat := info.LiveModelProbe != nil && info.GetFinalRequestRelayFormat() == types.RelayFormatOpenAI
	for _, response := range responses {
		if usage := response.Usage; probedChat && usage != nil && usage.BillingUsage != nil {
			if chat := usage.BillingUsage.OpenAIUsage; chat != nil && chat.UsageSemantic != dto.BillingUsageSemanticAnthropic {
				legacySeparateCaches := chat.UsageSource == "" && chat.UsageSemantic == "" &&
					(chat.ClaudeCacheCreation5mTokens > 0 || chat.ClaudeCacheCreation1hTokens > 0)
				if !legacySeparateCaches {
					// Chat's prompt total includes cached input. Claude clients
					// add the two cache fields to input_tokens themselves.
					withoutReads := max(0, max(0, chat.PromptTokens)-max(0, usage.CacheReadInputTokens))
					usage.InputTokens = max(0, withoutReads-max(0, usage.CacheCreationInputTokens))
				}
			}
		}
		_ = helper.ClaudeData(c, *response)
	}
}

func handleGeminiFormat(c *gin.Context, data string, info *relaycommon.RelayInfo) error {
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(data), &streamResponse); err != nil {
		logger.LogError(c, "failed to unmarshal stream response: "+err.Error())
		return err
	}

	var public *dto.Usage
	if service.LiveModelProbeRewritesInput(info) && streamResponse.Usage != nil {
		public = service.AdjustUsageForClient(info, streamResponse.Usage)
		streamResponse.Usage = public
	}
	result, err := relayconvert.ConvertStreamResponse(c, info, types.RelayFormatGemini, &streamResponse)
	if err != nil {
		return err
	}
	geminiResponse, ok := result.Value.(*dto.GeminiChatResponse)
	if !ok {
		return fmt.Errorf("expected Gemini stream response, got %T", result.Value)
	}

	if public != nil {
		geminiResponse = geminiLiveProbeUsage(geminiResponse, public)
	}
	// 如果返回 nil，表示没有实际内容，跳过发送
	if geminiResponse == nil {
		return nil
	}

	geminiResponseStr, err := common.Marshal(geminiResponse)
	if err != nil {
		logger.LogError(c, "failed to marshal gemini response: "+err.Error())
		return err
	}

	// send gemini format response
	c.Render(-1, common.CustomEvent{Data: "data: " + string(geminiResponseStr)})
	_ = helper.FlushWriter(c)
	return nil
}

func ProcessStreamResponse(streamResponse dto.ChatCompletionsStreamResponse, responseTextBuilder *strings.Builder, toolCount *int) error {
	for _, choice := range streamResponse.Choices {
		responseTextBuilder.WriteString(choice.Delta.GetContentString())
		responseTextBuilder.WriteString(choice.Delta.GetReasoningContent())
		if choice.Delta.ToolCalls != nil {
			if len(choice.Delta.ToolCalls) > *toolCount {
				*toolCount = len(choice.Delta.ToolCalls)
			}
			for _, tool := range choice.Delta.ToolCalls {
				responseTextBuilder.WriteString(tool.Function.Name)
				responseTextBuilder.WriteString(tool.Function.Arguments)
			}
		}
	}
	return nil
}

type chatStreamObservation struct {
	usage      *dto.Usage
	model      string
	hasContent bool
	usageOnly  bool
}

func processTokenData(info *relaycommon.RelayInfo, data string, responseTextBuilder *strings.Builder, toolCount *int) (chatStreamObservation, error) {
	before := responseTextBuilder.Len()
	if info.RelayMode == relayconstant.RelayModeCompletions {
		var streamResponse struct {
			dto.CompletionsStreamResponse
			Usage *dto.Usage `json:"usage"`
			Model string     `json:"model"`
		}
		if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
			return chatStreamObservation{}, err
		}
		processCompletionsStreamResponse(streamResponse.CompletionsStreamResponse, responseTextBuilder)
		return chatStreamObservation{streamResponse.Usage, streamResponse.Model, responseTextBuilder.Len() > before, len(streamResponse.Choices) == 0}, nil
	}

	// A Claude or Gemini ingress retains its original mode, but this adaptor
	// requested Chat Completions and must inspect the upstream Chat chunks.
	if info.RelayMode != relayconstant.RelayModeChatCompletions && info.RelayFormat != types.RelayFormatClaude && info.RelayFormat != types.RelayFormatGemini {
		return chatStreamObservation{}, nil
	}
	var streamResponse dto.ChatCompletionsStreamResponse
	if err := common.UnmarshalJsonStr(data, &streamResponse); err != nil {
		return chatStreamObservation{}, err
	}
	err := ProcessStreamResponse(streamResponse, responseTextBuilder, toolCount)
	return chatStreamObservation{streamResponse.Usage, streamResponse.Model, responseTextBuilder.Len() > before, len(streamResponse.Choices) == 0}, err
}

func processCompletionsStreamResponse(streamResponse dto.CompletionsStreamResponse, responseTextBuilder *strings.Builder) {
	for _, choice := range streamResponse.Choices {
		responseTextBuilder.WriteString(choice.Text)
	}
}

func handleLastResponse(lastStreamData string, responseId *string, createAt *int64,
	systemFingerprint *string, model *string, usage **dto.Usage,
	containStreamUsage *bool, info *relaycommon.RelayInfo,
	shouldSendLastResp *bool) error {

	var lastStreamResponse dto.ChatCompletionsStreamResponse
	if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &lastStreamResponse); err != nil {
		return err
	}

	*responseId = lastStreamResponse.Id
	*createAt = lastStreamResponse.Created
	*systemFingerprint = lastStreamResponse.GetSystemFingerprint()
	*model = lastStreamResponse.Model

	if reported := normalizedClientUsage(lastStreamResponse.Usage); service.ValidUsage(reported) {
		*containStreamUsage = true
		*usage = reported
		if !info.ShouldIncludeUsage {
			*shouldSendLastResp = lo.SomeBy(lastStreamResponse.Choices, func(choice dto.ChatCompletionsStreamResponseChoice) bool {
				return choice.Delta.GetContentString() != "" || choice.Delta.GetReasoningContent() != ""
			})
		}
	}

	return nil
}

func HandleFinalResponse(c *gin.Context, info *relaycommon.RelayInfo, lastStreamData string,
	responseId string, createAt int64, model string, systemFingerprint string,
	usage *dto.Usage, containStreamUsage bool) {

	switch info.RelayFormat {
	case types.RelayFormatOpenAI:
		if info.ShouldIncludeUsage && !containStreamUsage {
			publicUsage := service.AdjustUsageForClient(info, usage)
			response := helper.GenerateFinalUsageResponse(responseId, createAt, model, *publicUsage)
			response.SetSystemFingerprint(systemFingerprint)
			helper.ObjectData(c, response)
		}
		helper.Done(c)

	case types.RelayFormatClaude:
		var streamResponse dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &streamResponse); err != nil {
			common.SysLog("error unmarshalling stream response: " + err.Error())
			return
		}

		info.ClaudeConvertInfo.Usage = service.AdjustUsageForClient(info, usage)
		if service.LiveModelProbeRewritesInput(info) || (info.LiveModelProbe != nil && containStreamUsage) {
			// Use the same normalized reported snapshot as settlement, including cache aliases.
			streamResponse.Usage = info.ClaudeConvertInfo.Usage
		}

		result, err := relayconvert.ConvertStreamResponse(c, info, types.RelayFormatClaude, &streamResponse)
		info.ClaudeConvertInfo.Usage = usage
		if err != nil {
			common.SysLog("error converting Claude stream response: " + err.Error())
			return
		}
		claudeResponses, ok := result.Value.([]*dto.ClaudeResponse)
		if !ok {
			common.SysLog(fmt.Sprintf("expected Claude stream responses, got %T", result.Value))
			return
		}
		sendClaudeStreamResponses(c, info, claudeResponses)
		info.ClaudeConvertInfo.Done = true

	case types.RelayFormatGemini:
		var streamResponse dto.ChatCompletionsStreamResponse
		if err := common.Unmarshal(common.StringToByteSlice(lastStreamData), &streamResponse); err != nil {
			common.SysLog("error unmarshalling stream response: " + err.Error())
			return
		}

		// 这里处理的是 openai 最后一个流响应，其 delta 为空，有 finish_reason 字段
		// 因此相比较于 google 官方的流响应，由 openai 转换而来会多一个 parts 为空，finishReason 为 STOP 的响应
		// 而包含最后一段文本输出的响应（倒数第二个）的 finishReason 为 null
		// 暂不知是否有程序会不兼容。

		var public *dto.Usage
		if service.LiveModelProbeRewritesInput(info) || (info.LiveModelProbe != nil && containStreamUsage) {
			// Chat often ends with an independent usage frame. The Gemini
			// converter skips empty choices; still publish real usage, even
			// when the probe permits it unchanged.
			public = service.AdjustUsageForClient(info, usage)
			streamResponse.Usage = public
		}
		result, err := relayconvert.ConvertStreamResponse(c, info, types.RelayFormatGemini, &streamResponse)
		if err != nil {
			common.SysLog("error converting Gemini stream response: " + err.Error())
			return
		}
		geminiResponse, ok := result.Value.(*dto.GeminiChatResponse)
		if !ok {
			common.SysLog(fmt.Sprintf("expected Gemini stream response, got %T", result.Value))
			return
		}

		if public != nil {
			geminiResponse = geminiLiveProbeUsage(geminiResponse, public)
		}
		// openai 流响应开头的空数据
		if geminiResponse == nil {
			return
		}

		geminiResponseStr, err := common.Marshal(geminiResponse)
		if err != nil {
			common.SysLog("error marshalling gemini response: " + err.Error())
			return
		}

		// 发送最终的 Gemini 响应
		c.Render(-1, common.CustomEvent{Data: "data: " + string(geminiResponseStr)})
		_ = helper.FlushWriter(c)
	}
}
