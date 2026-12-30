package dto

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// SystemOneRequest contains the fields needed by NewAPI's relay pipeline.
// Raw JSON keeps the JEV contract extensible while the original body is
// forwarded separately so unknown fields are retained.
type SystemOneRequest struct {
	Model     string                     `json:"model"`
	State     json.RawMessage            `json:"state"`
	Questions map[string]json.RawMessage `json:"questions"`
}

func (r *SystemOneRequest) GetTokenCountMeta() *types.TokenCountMeta {
	texts := make([]string, 0, 1+len(r.Questions)*2)
	if state := systemOnePromptText(r.State); state != "" {
		texts = append(texts, state)
	}
	questionNames := make([]string, 0, len(r.Questions))
	for name := range r.Questions {
		questionNames = append(questionNames, name)
	}
	sort.Strings(questionNames)
	for _, name := range questionNames {
		texts = append(texts, name)
		if question := systemOnePromptText(r.Questions[name]); question != "" {
			texts = append(texts, question)
		}
	}
	return &types.TokenCountMeta{
		TokenType:   types.TokenTypeTokenizer,
		CombineText: strings.Join(texts, "\n"),
	}
}

func systemOnePromptText(value json.RawMessage) string {
	if len(value) == 0 || string(value) == "null" {
		return ""
	}
	var text string
	if err := common.Unmarshal(value, &text); err == nil {
		return text
	}
	return string(value)
}

func (r *SystemOneRequest) IsStream(*gin.Context) bool {
	return false
}

func (r *SystemOneRequest) SetModelName(modelName string) {
	if modelName != "" {
		r.Model = modelName
	}
}
