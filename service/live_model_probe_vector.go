package service

import (
	"strings"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func estimateLiveModelProbeVector(request dto.Request, model string) *relaycommon.LiveModelProbeEstimate {
	var estimate relaycommon.LiveModelProbeEstimate
	switch req := request.(type) {
	case *dto.EmbeddingRequest:
		texts := req.ParseInput()
		for _, text := range texts {
			estimate.Tokens += CountTextToken(text, model)
		}
		// A single text (including a singleton string array) is comparable.
		// For a batch, count each text separately, without chat framing or
		// an invented separator. Token ID arrays are telemetry only: some
		// providers handle or convert them differently from plain text.
		estimate.Tokens += countPretokenizedPrompt(req.Input)
		estimate.UncertainBoundary = len(texts) != 1 || strings.TrimSpace(texts[0]) == ""
		if batch, ok := req.Input.([]any); ok && len(batch) != 1 {
			estimate.UncertainBoundary = true
		}
	case *dto.RerankRequest:
		// Count the submitted text once. Even a single document can be
		// chunked and paired with the query more than once by the provider.
		estimate.UncertainBoundary = true
		estimate.Tokens = CountTextToken(req.Query, model)
		for _, document := range req.Documents {
			switch doc := document.(type) {
			case string:
				estimate.Tokens += CountTextToken(doc, model)
			case map[string]any:
				if text, ok := doc["text"].(string); ok {
					estimate.Tokens += CountTextToken(text, model)
				}
			}
		}
	default:
		return nil
	}
	return &estimate
}

// CheckLiveModelProbeVectorUsage checks the provider's explicit input before
// legacy settlement code fills missing usage or repurposes total_tokens.
// The snapshot is only for the probe; neither public usage nor quota is changed.
func CheckLiveModelProbeVectorUsage(c *gin.Context, info *relaycommon.RelayInfo, reported *dto.Usage, actualModel string) *types.NewAPIError {
	if info == nil || info.LiveModelProbe == nil || reported == nil || (reported.BillingUsage != nil && reported.BillingUsage.Estimated) {
		return nil
	}
	input, details := reported.PromptTokens, reported.PromptTokensDetails
	if input == 0 {
		input = reported.InputTokens
		if reported.InputTokensDetails != nil {
			details = *reported.InputTokensDetails
		}
	}
	if input <= 0 {
		return nil
	}
	return CheckLiveModelProbe(c, info, &dto.Usage{PromptTokens: input, PromptTokensDetails: details}, actualModel)
}
