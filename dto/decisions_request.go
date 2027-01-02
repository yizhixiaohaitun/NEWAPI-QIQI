package dto

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

// DecisionsRequest is used for validation and pricing, never to rebuild the wire body.
type DecisionsRequest struct {
	BaseRequest
	Model               string           `json:"model"`
	Input               json.RawMessage  `json:"input"`
	Questions           []map[string]any `json:"questions"`
	Stream              *bool            `json:"stream,omitempty"`
	MaxTokens           *uint            `json:"max_tokens,omitempty"`
	MaxOutputTokens     *uint            `json:"max_output_tokens,omitempty"`
	MaxCompletionTokens *uint            `json:"max_completion_tokens,omitempty"`
}

func (r *DecisionsRequest) TokenLimit() int {
	var limit uint
	for _, v := range []*uint{r.MaxTokens, r.MaxOutputTokens, r.MaxCompletionTokens} {
		if v != nil && *v > limit {
			limit = *v
		}
	}
	return int(limit)
}

func (r *DecisionsRequest) GetTokenCountMeta() *types.TokenCountMeta {
	// Decisions uses the same message content blocks as Responses. Only share
	// the token estimator; the actual request stays on /v1/decisions.
	meta := (&OpenAIResponsesRequest{Input: r.Input}).GetTokenCountMeta()
	meta.MaxTokens = r.TokenLimit()
	// Count and scan the complete raw input. The Responses estimator extracts
	// common text and file blocks, but Decisions also accepts other ordered
	// input items (for example tool calls) that must not disappear from checks.
	var inputText string
	if common.GetJsonType(r.Input) == "string" && common.Unmarshal(r.Input, &inputText) == nil {
		meta.CombineText = inputText
	} else {
		meta.CombineText = string(r.Input)
	}
	questions, _ := common.Marshal(r.Questions)
	meta.CombineText += "\n" + string(questions)
	return meta
}
