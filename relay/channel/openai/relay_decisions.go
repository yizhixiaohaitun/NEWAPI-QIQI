package openai

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func OaiDecisionsHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusBadGateway)
	}
	var result struct {
		Answers []json.RawMessage `json:"answers"`
		Usage   *dto.Usage        `json:"usage"`
		Error   any               `json:"error"`
	}
	if err := common.Unmarshal(raw, &result); err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}
	if upstreamErr := dto.GetOpenAIError(result.Error); upstreamErr != nil {
		return nil, types.WithOpenAIError(*upstreamErr, http.StatusBadGateway)
	}
	if len(result.Answers) == 0 {
		return nil, types.NewOpenAIError(errors.New("missing decisions answers"), types.ErrorCodeBadResponseBody, http.StatusBadGateway)
	}

	// An individual refusal is a valid answer. Preserve the complete ordered
	// array. Some Decisions responses return output_tokens=0 despite containing
	// answers, so estimate the visible structured output unless the upstream gave
	// a positive output count. This lets the normal relay settlement apply the
	// model's completion-token price instead of treating the answer as free.
	usage := normalizedResponsesUsage(result.Usage)
	if usage.CompletionTokens == 0 {
		answers, err := common.Marshal(result.Answers)
		if err != nil {
			return nil, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway)
		}
		modelName := ""
		if info != nil {
			modelName = info.UpstreamModelName
		}
		if estimated := service.CountTextToken(string(answers), modelName); estimated > 0 {
			usage.CompletionTokens = estimated
			usage.OutputTokens = estimated
			usage.TotalTokens = usage.PromptTokens + estimated
			raw = patchDecisionsUsageForClient(raw, &usage)
		}
	}
	data := patchResponsesUsageForClient(string(raw), info, &usage, false)
	service.IOCopyBytesGracefully(c, resp, []byte(data))
	return &usage, nil
}

// Keep the public usage object consistent with the estimated count that relay
// settlement will charge, while preserving provider-specific answer fields.
func patchDecisionsUsageForClient(data []byte, usage *dto.Usage) []byte {
	var envelope map[string]json.RawMessage
	if err := common.Unmarshal(data, &envelope); err != nil {
		return data
	}
	publicUsage, ok := publicUsageObject(envelope["usage"])
	if !ok {
		return data
	}
	patchOpenAIUsageMapForClient(publicUsage, usage)
	setPublicUsageValue(envelope, "usage", publicUsage)
	patched, err := common.Marshal(envelope)
	if err != nil {
		return data
	}
	return patched
}
