package dto

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

// DecisionsRequest is only used for validation and pricing, never as the wire body.
type DecisionsRequest struct {
	BaseRequest
	Model               string  `json:"model"`
	Input               *string `json:"input"`
	Questions           []any   `json:"questions"`
	MaxTokens           *uint   `json:"max_tokens,omitempty"`
	MaxOutputTokens     *uint   `json:"max_output_tokens,omitempty"`
	MaxCompletionTokens *uint   `json:"max_completion_tokens,omitempty"`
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
	meta := r.BaseRequest.GetTokenCountMeta()
	meta.MaxTokens = r.TokenLimit()
	questions, _ := common.Marshal(r.Questions)
	meta.CombineText = *r.Input + "\n" + string(questions)
	return meta
}
