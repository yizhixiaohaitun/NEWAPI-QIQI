package openai

import (
	"cmp"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func patchOpenAIUsageMapForClient(raw map[string]json.RawMessage, adjusted *dto.Usage) {
	if raw == nil || adjusted == nil {
		return
	}
	setPublicUsageValue(raw, "prompt_tokens", adjusted.PromptTokens)
	setPublicUsageValue(raw, "completion_tokens", adjusted.CompletionTokens)
	setPublicUsageValue(raw, "total_tokens", adjusted.TotalTokens)
	if _, ok := raw["input_tokens"]; ok || adjusted.InputTokens != 0 {
		setPublicUsageValue(raw, "input_tokens", adjusted.InputTokens)
	}
	if _, ok := raw["output_tokens"]; ok || adjusted.OutputTokens != 0 {
		setPublicUsageValue(raw, "output_tokens", adjusted.OutputTokens)
	}
	if _, exists := raw["prompt_cache_hit_tokens"]; exists {
		setPublicUsageValue(raw, "prompt_cache_hit_tokens", adjusted.PromptTokensDetails.CachedTokens)
	}
	if _, exists := raw["prompt_cache_miss_tokens"]; exists {
		// DeepSeek's cache hit and miss partition its inclusive prompt total.
		miss := max(0, max(0, adjusted.PromptTokens)-max(0, adjusted.PromptTokensDetails.CachedTokens))
		setPublicUsageValue(raw, "prompt_cache_miss_tokens", miss)
	}
	if _, exists := raw["claude_cache_creation_5_m_tokens"]; exists {
		setPublicUsageValue(raw, "claude_cache_creation_5_m_tokens", adjusted.ClaudeCacheCreation5mTokens)
	}
	if _, exists := raw["claude_cache_creation_1_h_tokens"]; exists {
		setPublicUsageValue(raw, "claude_cache_creation_1_h_tokens", adjusted.ClaudeCacheCreation1hTokens)
	}
	patchOpenAIInputTokenDetailsForClient(raw, "prompt_tokens_details", adjusted.PromptTokensDetails)
	inputDetails := adjusted.PromptTokensDetails
	if adjusted.InputTokensDetails != nil {
		inputDetails = *adjusted.InputTokensDetails
	}
	patchOpenAIInputTokenDetailsForClient(raw, "input_tokens_details", inputDetails)
	for key, value := range map[string]int{
		"cached_tokens":          adjusted.PromptTokensDetails.CachedTokens,
		"cache_write_tokens":     adjusted.PromptTokensDetails.CacheWriteTokens,
		"cached_creation_tokens": adjusted.PromptTokensDetails.CachedCreationTokens,
	} {
		if _, exists := raw[key]; exists {
			setPublicUsageValue(raw, key, value)
		}
	}
	delete(raw, "billing_usage")
}

// RawMessage preserves unrelated provider fields, including integers larger than
// float64's exact range. Only recognized usage counters are replaced.
func setPublicUsageValue(raw map[string]json.RawMessage, key string, value any) {
	encoded, err := common.Marshal(value)
	if err == nil {
		raw[key] = encoded
	}
}

func publicUsageObject(data json.RawMessage) (map[string]json.RawMessage, bool) {
	var object map[string]json.RawMessage
	if err := common.Unmarshal(data, &object); err != nil || object == nil {
		return nil, false
	}
	return object, true
}

func patchOpenAIInputTokenDetailsForClient(parent map[string]json.RawMessage, key string, adjusted dto.InputTokenDetails) {
	details, ok := publicUsageObject(parent[key])
	if !ok {
		return
	}
	setPublicUsageValue(details, "cached_tokens", adjusted.CachedTokens)
	for name, value := range map[string]int{
		"cache_write_tokens":     adjusted.CacheWriteTokens,
		"cached_creation_tokens": adjusted.CachedCreationTokens,
		"text_tokens":            adjusted.TextTokens,
	} {
		if _, exists := details[name]; exists {
			setPublicUsageValue(details, name, value)
		}
	}
	setPublicUsageValue(parent, key, details)
}

// These non-standard counters are already supported for settlement. Synchronize
// their public copies too, without modifying any other choice or timing field.
func patchProviderCacheAliasesForClient(envelope map[string]json.RawMessage, cached int) {
	if timings, ok := publicUsageObject(envelope["timings"]); ok {
		if _, exists := timings["cache_n"]; exists {
			setPublicUsageValue(timings, "cache_n", cached)
			setPublicUsageValue(envelope, "timings", timings)
		}
	}
	var choices []map[string]json.RawMessage
	if err := common.Unmarshal(envelope["choices"], &choices); err != nil {
		return
	}
	changed := false
	for _, choice := range choices {
		if usage, ok := publicUsageObject(choice["usage"]); ok {
			if _, exists := usage["cached_tokens"]; exists {
				setPublicUsageValue(usage, "cached_tokens", cached)
				setPublicUsageValue(choice, "usage", usage)
				changed = true
			}
		}
	}
	if changed {
		setPublicUsageValue(envelope, "choices", choices)
	}
}

func normalizedResponsesUsage(usage *dto.Usage) dto.Usage {
	if usage == nil {
		return dto.Usage{}
	}
	clone := *usage
	if usage.InputTokensDetails != nil {
		details := *usage.InputTokensDetails
		clone.InputTokensDetails = &details
	}
	return *normalizedClientUsage(&clone)
}

func normalizedClientUsage(usage *dto.Usage) *dto.Usage {
	if usage == nil {
		return nil
	}
	useInputAlias := usage.PromptTokens == 0 && usage.InputTokens != 0
	useOutputAlias := usage.CompletionTokens == 0 && usage.OutputTokens != 0
	if !useInputAlias && !useOutputAlias {
		return usage
	}
	clone := *usage
	if useInputAlias {
		clone.PromptTokens = usage.InputTokens
		if usage.InputTokensDetails != nil {
			clone.PromptTokensDetails = *usage.InputTokensDetails
		}
	}
	if useOutputAlias {
		clone.CompletionTokens = usage.OutputTokens
	}
	if clone.TotalTokens == 0 {
		clone.TotalTokens = clone.PromptTokens + clone.CompletionTokens
	}
	return &clone
}

// mergeLiveTextStreamUsage keeps the latest reported value of each cumulative
// counter. Compatible upstreams can report input, output and caches on separate
// frames, with zero placeholders for the counters they are not reporting yet.
// Keep these snapshots upstream-original; client and billing each apply the cap.
func mergeLiveTextStreamUsage(previous, current *dto.Usage) *dto.Usage {
	snapshot := *current
	if current.InputTokensDetails != nil {
		snapshot.PromptTokensDetails = mergeStreamInputDetails(*current.InputTokensDetails, snapshot.PromptTokensDetails)
	}
	if previous != nil {
		snapshot.PromptTokens = cmp.Or(current.PromptTokens, previous.PromptTokens)
		snapshot.CompletionTokens = cmp.Or(current.CompletionTokens, previous.CompletionTokens)
		snapshot.InputTokens = cmp.Or(current.InputTokens, previous.InputTokens)
		snapshot.OutputTokens = cmp.Or(current.OutputTokens, previous.OutputTokens)
		snapshot.PromptCacheHitTokens = cmp.Or(current.PromptCacheHitTokens, previous.PromptCacheHitTokens)
		snapshot.ClaudeCacheCreation5mTokens = cmp.Or(current.ClaudeCacheCreation5mTokens, previous.ClaudeCacheCreation5mTokens)
		snapshot.ClaudeCacheCreation1hTokens = cmp.Or(current.ClaudeCacheCreation1hTokens, previous.ClaudeCacheCreation1hTokens)
		snapshot.PromptTokensDetails = mergeStreamInputDetails(previous.PromptTokensDetails, snapshot.PromptTokensDetails)
		output, prior := current.CompletionTokenDetails, previous.CompletionTokenDetails
		snapshot.CompletionTokenDetails = dto.OutputTokenDetails{
			TextTokens:      cmp.Or(output.TextTokens, prior.TextTokens),
			AudioTokens:     cmp.Or(output.AudioTokens, prior.AudioTokens),
			ImageTokens:     cmp.Or(output.ImageTokens, prior.ImageTokens),
			ReasoningTokens: cmp.Or(output.ReasoningTokens, prior.ReasoningTokens),
		}
		snapshot.UsageSemantic = cmp.Or(current.UsageSemantic, previous.UsageSemantic)
		snapshot.UsageSource = cmp.Or(current.UsageSource, previous.UsageSource)
		snapshot.Cost = cmp.Or(current.Cost, previous.Cost)
	}
	if current.InputTokensDetails != nil || previous != nil && previous.InputTokensDetails != nil {
		details := snapshot.PromptTokensDetails
		snapshot.InputTokensDetails = &details
	}
	if snapshot.TotalTokens == 0 || snapshot.PromptTokens != current.PromptTokens || snapshot.CompletionTokens != current.CompletionTokens {
		snapshot.TotalTokens = common.QuotaFromFloat(float64(snapshot.PromptTokens) + float64(snapshot.CompletionTokens))
	}
	return &snapshot
}

func mergeStreamInputDetails(previous, current dto.InputTokenDetails) dto.InputTokenDetails {
	return dto.InputTokenDetails{
		CachedTokens:         cmp.Or(current.CachedTokens, previous.CachedTokens),
		CachedCreationTokens: cmp.Or(current.CachedCreationTokens, previous.CachedCreationTokens),
		CacheWriteTokens:     cmp.Or(current.CacheWriteTokens, previous.CacheWriteTokens),
		TextTokens:           cmp.Or(current.TextTokens, previous.TextTokens),
		AudioTokens:          cmp.Or(current.AudioTokens, previous.AudioTokens),
		ImageTokens:          cmp.Or(current.ImageTokens, previous.ImageTokens),
	}
}

// An audit frame must bypass reconstruction, including force_format and
// provider-alias patches outside usage. Replace only the existing usage object.
func patchChatAuditUsageForClient(data string, info *relaycommon.RelayInfo, usage *dto.Usage) string {
	adjusted := service.AdjustUsageForClient(info, usage)
	if adjusted == usage {
		return data
	}
	rawUsage, ok := publicUsageObject(common.StringToByteSlice(gjson.Get(data, "usage").Raw))
	if !ok {
		return data
	}
	patchOpenAIUsageMapForClient(rawUsage, adjusted)
	encoded, err := common.Marshal(rawUsage)
	if err != nil {
		return data
	}
	patched, err := sjson.SetRaw(data, "usage", string(encoded))
	if err != nil {
		return data
	}
	return patched
}

func patchOpenAIResponseUsageForClient(data string, info *relaycommon.RelayInfo, usage *dto.Usage) string {
	normalized := normalizedClientUsage(usage)
	if normalized != nil && service.LiveModelProbeRewritesInput(info) {
		// The raw frame may use provider-specific cache aliases rather than
		// prompt_tokens_details; use the same buckets as the billing snapshot.
		cloned := *normalized
		normalized = &cloned
		applyUsagePostProcessing(info, normalized, common.StringToByteSlice(data))
	}
	adjusted := service.AdjustUsageForClient(info, normalized)
	if adjusted == normalized {
		return data
	}
	var envelope map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(data, &envelope); err != nil {
		return data
	}
	rawUsage, ok := publicUsageObject(envelope["usage"])
	if !ok {
		return data
	}
	patchOpenAIUsageMapForClient(rawUsage, adjusted)
	setPublicUsageValue(envelope, "usage", rawUsage)
	patchProviderCacheAliasesForClient(envelope, adjusted.PromptTokensDetails.CachedTokens)
	encoded, err := common.Marshal(envelope)
	if err != nil {
		return data
	}
	return string(encoded)
}

func patchResponsesUsageForClient(data string, info *relaycommon.RelayInfo, usage *dto.Usage, nestedResponse bool) string {
	normalized := normalizedClientUsage(usage)
	adjusted := service.AdjustUsageForClient(info, normalized)
	if adjusted == normalized || adjusted == nil {
		return data
	}
	var envelope map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(data, &envelope); err != nil {
		return data
	}
	target := envelope
	if nestedResponse {
		response, ok := publicUsageObject(envelope["response"])
		if !ok {
			return data
		}
		target = response
	}
	rawUsage, ok := publicUsageObject(target["usage"])
	if !ok {
		return data
	}
	patchOpenAIUsageMapForClient(rawUsage, adjusted)
	// Responses names its aggregate fields input_tokens/output_tokens. Keep the
	// compatibility aliases coherent when an upstream also emits them.
	setPublicUsageValue(rawUsage, "input_tokens", adjusted.PromptTokens)
	setPublicUsageValue(rawUsage, "output_tokens", adjusted.CompletionTokens)
	patchOpenAIInputTokenDetailsForClient(rawUsage, "input_tokens_details", adjusted.PromptTokensDetails)
	setPublicUsageValue(target, "usage", rawUsage)
	patchProviderCacheAliasesForClient(target, adjusted.PromptTokensDetails.CachedTokens)
	if nestedResponse {
		setPublicUsageValue(envelope, "response", target)
	}
	encoded, err := common.Marshal(envelope)
	if err != nil {
		return data
	}
	return string(encoded)
}

func applyUsagePostProcessing(info *relaycommon.RelayInfo, usage *dto.Usage, responseBody []byte) {
	if info == nil || usage == nil {
		return
	}

	switch info.ChannelType {
	case constant.ChannelTypeDeepSeek:
		if usage.PromptTokensDetails.CachedTokens == 0 && usage.PromptCacheHitTokens != 0 {
			usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
		}
	case constant.ChannelTypeZhipu_v4:
		// 智普的cached_tokens在标准位置: usage.prompt_tokens_details.cached_tokens
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.InputTokensDetails.CachedTokens
			} else if cachedTokens, ok := extractCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if usage.PromptCacheHitTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
			}
		}
	case constant.ChannelTypeMoonshot:
		// Moonshot的cached_tokens在非标准位置: choices[].usage.cached_tokens
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if usage.InputTokensDetails != nil && usage.InputTokensDetails.CachedTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.InputTokensDetails.CachedTokens
			} else if cachedTokens, ok := extractMoonshotCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if cachedTokens, ok := extractCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			} else if usage.PromptCacheHitTokens > 0 {
				usage.PromptTokensDetails.CachedTokens = usage.PromptCacheHitTokens
			}
		}
	case constant.ChannelTypeOpenAI:
		if usage.PromptTokensDetails.CachedTokens == 0 {
			if cachedTokens, ok := extractLlamaCachedTokensFromBody(responseBody); ok {
				usage.PromptTokensDetails.CachedTokens = cachedTokens
			}
		}
	}
}

func extractCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Usage struct {
			PromptTokensDetails struct {
				CachedTokens *int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
			CachedTokens         *int `json:"cached_tokens"`
			PromptCacheHitTokens *int `json:"prompt_cache_hit_tokens"`
		} `json:"usage"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	if payload.Usage.PromptTokensDetails.CachedTokens != nil {
		return *payload.Usage.PromptTokensDetails.CachedTokens, true
	}
	if payload.Usage.CachedTokens != nil {
		return *payload.Usage.CachedTokens, true
	}
	if payload.Usage.PromptCacheHitTokens != nil {
		return *payload.Usage.PromptCacheHitTokens, true
	}
	return 0, false
}

// extractMoonshotCachedTokensFromBody 从Moonshot的非标准位置提取cached_tokens
// Moonshot的流式响应格式: {"choices":[{"usage":{"cached_tokens":111}}]}
func extractMoonshotCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Choices []struct {
			Usage struct {
				CachedTokens *int `json:"cached_tokens"`
			} `json:"usage"`
		} `json:"choices"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	// 遍历choices查找cached_tokens
	for _, choice := range payload.Choices {
		if choice.Usage.CachedTokens != nil && *choice.Usage.CachedTokens > 0 {
			return *choice.Usage.CachedTokens, true
		}
	}

	return 0, false
}

// extractLlamaCachedTokensFromBody 从llama.cpp的非标准位置提取cache_n
func extractLlamaCachedTokensFromBody(body []byte) (int, bool) {
	if len(body) == 0 {
		return 0, false
	}

	var payload struct {
		Timings struct {
			CachedTokens *int `json:"cache_n"`
		} `json:"timings"`
	}

	if err := common.Unmarshal(body, &payload); err != nil {
		return 0, false
	}

	if payload.Timings.CachedTokens == nil {
		return 0, false
	}
	return *payload.Timings.CachedTokens, true
}
