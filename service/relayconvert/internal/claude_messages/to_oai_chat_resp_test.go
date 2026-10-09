package claudemessages

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponseClaude2OpenAIRefusalExplanation(t *testing.T) {
	const explanation = "Policy refusal:\nNo reverse engineering."
	for _, tc := range []struct {
		name        string
		response    dto.ClaudeResponse
		wantContent string
		wantRefusal *string
		wantFinish  string
	}{
		{
			name: "exact empty refusal stays empty",
			response: dto.ClaudeResponse{
				StopReason: "refusal",
			},
			wantFinish: "content_filter",
		},
		{
			name: "explanation is preserved verbatim",
			response: dto.ClaudeResponse{
				StopReason:  "refusal",
				StopDetails: &dto.ClaudeStopDetails{Type: "refusal", Explanation: explanation},
			},
			wantContent: explanation,
			wantRefusal: common.GetPointer(explanation),
			wantFinish:  "content_filter",
		},
		{
			name: "existing body is not overwritten",
			response: dto.ClaudeResponse{
				StopReason:  "refusal",
				StopDetails: &dto.ClaudeStopDetails{Type: "refusal", Explanation: explanation},
				Content:     []dto.ClaudeMediaMessage{{Type: "text", Text: common.GetPointer("Existing refusal body.")}},
			},
			wantContent: "Existing refusal body.",
			wantFinish:  "content_filter",
		},
		{
			name: "ordinary end turn is unchanged",
			response: dto.ClaudeResponse{
				StopReason:  "end_turn",
				StopDetails: &dto.ClaudeStopDetails{Explanation: explanation},
				Content:     []dto.ClaudeMediaMessage{{Type: "text", Text: common.GetPointer("Normal response.")}},
			},
			wantContent: "Normal response.",
			wantFinish:  "stop",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			converted := ResponseClaude2OpenAI(&tc.response)
			require.Len(t, converted.Choices, 1)
			choice := converted.Choices[0]
			assert.Equal(t, tc.wantContent, choice.Message.Content)
			assert.Equal(t, tc.wantRefusal, choice.Message.Refusal)
			assert.Equal(t, tc.wantFinish, choice.FinishReason)
		})
	}
}
