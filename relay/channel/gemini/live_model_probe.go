package gemini

import (
	"fmt"
	"strconv"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/relayconvert"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// The shared metadata estimates inline media. Gemini file references and
// function-response media can also be sent without an inline token estimate.
func protectGeminiLiveProbeRequest(info *relaycommon.RelayInfo) {
	probe := info.LiveModelProbe
	request, ok := info.Request.(*dto.GeminiChatRequest)
	if probe == nil || probe.HasMedia || !ok || request == nil {
		return
	}
	if request.SystemInstructions != nil && geminiPartsHaveInputMedia(request.SystemInstructions.Parts) {
		probe.HasMedia = true
		return
	}
	for _, content := range request.Contents {
		if geminiPartsHaveInputMedia(content.Parts) {
			probe.HasMedia = true
			return
		}
	}
}

func geminiPartsHaveInputMedia(parts []dto.GeminiPart) bool {
	for _, part := range parts {
		if part.InlineData != nil || part.FileData != nil || len(part.VideoMetadata) != 0 {
			return true
		}
		if response := part.FunctionResponse; response != nil && len(response.Parts) != 0 {
			if gjson.GetBytes(response.Parts, "0").Exists() {
				return true // function-response parts carry inline/file data
			}
		}
	}
	return false
}

func checkGeminiLiveProbe(c *gin.Context, info *relaycommon.RelayInfo, response *dto.GeminiChatResponse, data string, usage *dto.Usage) *types.NewAPIError {
	probe := info.LiveModelProbe
	if probe == nil {
		return nil
	}
	metadata := response.GetUsageMetadata()
	if !probe.Uncertain && geminiResponseUsesServerTool(response, data) {
		service.ProtectLiveModelProbeInput(info)
	}
	if metadata == nil {
		return nil
	}
	if metadata.ToolUsePromptTokenCount > 0 {
		service.ProtectLiveModelProbeInput(info)
	}
	for _, detail := range metadata.PromptTokensDetails {
		if detail.TokenCount <= 0 {
			continue
		}
		switch detail.Modality {
		case "TEXT":
		case "AUDIO", "IMAGE":
			probe.HasMedia = true // these have independent buckets in normalized usage
		default:
			// No independent bucket in shared billing for e.g. VIDEO or DOCUMENT.
			service.ProtectLiveModelProbeInput(info)
		}
	}
	if metadata.PromptTokenCount <= 0 || usage == nil {
		return nil // output-only metadata and a locally filled prompt are not evidence
	}
	actualModel := gjson.Get(data, "modelVersion").String()
	if actualModel == "" {
		actualModel = info.UpstreamModelName
	}
	return service.CheckLiveModelProbe(c, info, usage, actualModel)
}

func geminiResponseUsesServerTool(response *dto.GeminiChatResponse, data string) bool {
	for _, candidate := range response.Candidates {
		for _, part := range candidate.Content.Parts {
			if part.ExecutableCode != nil || part.CodeExecutionResult != nil {
				return true
			}
			for _, key := range [...]string{"toolCall", "toolResponse", "tool_call", "tool_response"} {
				if value := part.NativeFields[key]; len(value) != 0 && string(value) != "null" {
					return true
				}
			}
		}
	}
	// The shared DTO does not expose grounding/URL context metadata. Look for
	// those structured candidate fields, not for keywords in generated text.
	found := false
	gjson.Get(data, "candidates").ForEach(func(_, candidate gjson.Result) bool {
		candidate.ForEach(func(key, value gjson.Result) bool {
			switch key.String() {
			case "groundingMetadata", "groundingAttributions", "urlContextMetadata", "grounding_metadata", "grounding_attributions", "url_context_metadata":
				found = value.Type != gjson.Null
			}
			return !found
		})
		return !found
	})
	return found
}

// After a live rewrite has used a genuine input report, an output-only
// snapshot must not replace those real input buckets with a local estimate.
// This combines fields from two upstream frames; the probe never compares it.
func geminiUsageWithPreviousLivePrompt(current *dto.GeminiUsageMetadata, previous *dto.BillingUsage) *dto.GeminiUsageMetadata {
	if current.PromptTokenCount > 0 || previous == nil || previous.Estimated {
		return nil
	}
	prior := previous.GeminiUsageMetadata
	if prior == nil || prior.PromptTokenCount <= 0 {
		return nil
	}
	combined := *current
	combined.BillingUsage = nil
	combined.PromptTokenCount = prior.PromptTokenCount
	combined.CachedContentTokenCount = prior.CachedContentTokenCount
	combined.PromptTokensDetails = prior.PromptTokensDetails
	if output := combined.CandidatesTokenCount + combined.ThoughtsTokenCount; output > 0 {
		combined.TotalTokenCount = combined.PromptTokenCount + output
	} else if combined.TotalTokenCount > 0 && combined.TotalTokenCount < combined.PromptTokenCount {
		// This partial snapshot's total cannot include the earlier prompt.
		combined.CandidatesTokenCount = combined.TotalTokenCount
		combined.TotalTokenCount += combined.PromptTokenCount
	} else if combined.TotalTokenCount <= 0 {
		combined.TotalTokenCount = max(prior.TotalTokenCount, combined.PromptTokenCount)
	}
	return &combined
}

// Modify only the usage object in the original native frame. Serializing the
// response DTO would discard provider extensions, including unknown fields in
// candidates, metadata and token details.
func rewriteGeminiStreamUsage(data string, public *dto.Usage) (string, error) {
	metadata := gjson.Get(data, "usageMetadata").Raw
	var err error
	for _, field := range [...]struct {
		name  string
		count int
	}{
		{"promptTokenCount", public.PromptTokens},
		{"cachedContentTokenCount", public.PromptTokensDetails.CachedTokens},
		{"totalTokenCount", public.TotalTokens},
	} {
		metadata, err = sjson.Set(metadata, field.name, field.count)
		if err != nil {
			return "", err
		}
	}
	metadata, err = trimGeminiTextTokenDetails(metadata, "promptTokensDetails", public.PromptTokensDetails.TextTokens)
	if err != nil {
		return "", err
	}
	metadata, err = trimGeminiTextTokenDetails(metadata, "cacheTokensDetails", public.PromptTokensDetails.CachedTokens)
	if err != nil {
		return "", err
	}
	if gjson.Get(metadata, "billing_usage").Exists() {
		metadata, err = sjson.Delete(metadata, "billing_usage")
		if err != nil {
			return "", err
		}
	}
	return sjson.SetRaw(data, "usageMetadata", metadata)
}

func writeGeminiClaudeLiveFinalStream(c *gin.Context, info *relaycommon.RelayInfo, response *dto.ChatCompletionsStreamResponse) error {
	response.Usage = service.AdjustUsageForClient(info, response.Usage)
	result, err := relayconvert.ConvertStreamResponse(c, info, types.RelayFormatClaude, response)
	if err != nil {
		return err
	}
	events, ok := result.Value.([]*dto.ClaudeResponse)
	if !ok {
		return fmt.Errorf("expected Claude stream responses, got %T", result.Value)
	}
	for _, event := range events {
		if usage := event.Usage; usage != nil {
			// Gemini includes cache reads in promptTokenCount; Claude reports
			// them separately. Do not add those tokens a second time on the wire.
			usage.InputTokens = max(0, usage.InputTokens-usage.CacheReadInputTokens)
			usage.BillingUsage = nil
		}
		_ = helper.ClaudeData(c, *event)
	}
	return nil
}

func trimGeminiTextTokenDetails(metadata, field string, limit int) (string, error) {
	var err error
	if details := gjson.Get(metadata, field); details.IsArray() {
		details.ForEach(func(index, detail gjson.Result) bool {
			if detail.Get("modality").String() != "TEXT" {
				return true // unaffected modalities and their extension fields
			}
			count := detail.Get("tokenCount").Int()
			if count <= 0 {
				return true
			}
			kept := min(int64(limit), count)
			limit -= int(kept)
			if kept < count {
				path := fmt.Sprintf("%s.%s.tokenCount", field, strconv.FormatInt(index.Int(), 10))
				metadata, err = sjson.Set(metadata, path, kept)
			}
			return err == nil
		})
	}
	return metadata, err
}
