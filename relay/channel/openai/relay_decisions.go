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
	// array and only adjust public usage if the channel's billing policy requires it.
	usage := normalizedResponsesUsage(result.Usage)
	data := patchResponsesUsageForClient(string(raw), info, &usage, false)
	service.IOCopyBytesGracefully(c, resp, []byte(data))
	return &usage, nil
}
