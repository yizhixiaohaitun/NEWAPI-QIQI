package openai

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func protectLiveChatToolUsage(info *relaycommon.RelayInfo, data string) {
	if info.LiveModelProbe == nil || info.LiveModelProbe.Uncertain {
		return
	}
	if strings.Contains(data, `"tool_use_prompt_tokens"`) && gjson.Get(data, "usage.tool_use_prompt_tokens").Int() > 0 ||
		strings.Contains(data, `"server_tool_use"`) && (gjson.Get(data, "usage.server_tool_use.web_search_requests").Int() > 0 ||
			gjson.Get(data, "usage.server_tool_use.file_search_requests").Int() > 0) {
		service.ProtectLiveModelProbeInput(info)
		return
	}
	if !strings.Contains(data, `"url_citation"`) && !strings.Contains(data, `"file_citation"`) &&
		!strings.Contains(data, `"web_search`) && !strings.Contains(data, `"file_search`) {
		return
	}
	gjson.Get(data, "choices").ForEach(func(_, choice gjson.Result) bool {
		for _, key := range []string{"message", "delta"} {
			message := choice.Get(key)
			for _, call := range message.Get("tool_calls").Array() {
				if service.LiveModelProbeServerTool(call.Get("type").Str) {
					service.ProtectLiveModelProbeInput(info)
					return false
				}
			}
			for _, annotation := range message.Get("annotations").Array() {
				if kind := annotation.Get("type").Str; kind == "url_citation" || kind == "file_citation" {
					service.ProtectLiveModelProbeInput(info)
					return false
				}
			}
		}
		return true
	})
}

// Inspect provider-native Responses before its output is registered, converted
// or sent. Item events can establish a hosted-tool boundary before the usage.
func checkLiveResponsesProbe(c *gin.Context, info *relaycommon.RelayInfo, response *dto.OpenAIResponsesResponse, item *dto.ResponsesOutput) *types.NewAPIError {
	if info == nil || info.LiveModelProbe == nil {
		return nil
	}
	if item != nil && service.LiveModelProbeServerTool(item.Type) {
		service.ProtectLiveModelProbeInput(info)
	}
	if response == nil {
		return nil
	}
	if prior := strings.TrimSpace(string(response.PreviousResponseID)); prior != "" && prior != "null" && prior != `""` {
		service.ProtectLiveModelProbeInput(info)
	}
	for _, tool := range response.Tools {
		if service.LiveModelProbeServerTool(common.Interface2String(tool["type"])) {
			service.ProtectLiveModelProbeInput(info)
			break
		}
	}
	for _, output := range response.Output {
		if service.LiveModelProbeServerTool(output.Type) {
			service.ProtectLiveModelProbeInput(info)
			break
		}
	}
	if response.Usage == nil {
		return nil
	}
	reported := normalizedResponsesUsage(response.Usage)
	return service.CheckLiveModelProbe(c, info, &reported, response.Model)
}

// A Gemini client needs the final metadata even when the source's last Chat
// frame has no candidate content. Do not emit the internal billing envelope.
func geminiLiveProbeUsage(response *dto.GeminiChatResponse, public *dto.Usage) *dto.GeminiChatResponse {
	if public == nil {
		return response
	}
	if response == nil {
		response = &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{}}
	}
	response.HasUsageMetadata = true
	response.UsageMetadata = dto.GeminiUsageMetadata{
		PromptTokenCount:        public.PromptTokens,
		CachedContentTokenCount: public.PromptTokensDetails.CachedTokens,
		CandidatesTokenCount:    public.CompletionTokens - public.CompletionTokenDetails.ReasoningTokens,
		ThoughtsTokenCount:      public.CompletionTokenDetails.ReasoningTokens,
		TotalTokenCount:         public.TotalTokens,
	}
	return response
}
