package relay

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func DecisionsHelper(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	info.InitChannelMeta(c)
	if info.ApiType != constant.APITypeOpenAI || info.ChannelType == constant.ChannelTypeAzure || info.ChannelType == constant.ChannelTypeCustom {
		return types.NewErrorWithStatusCode(errors.New("decisions requires an OpenAI compatible channel"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	adaptor := GetAdaptor(info.ApiType)
	adaptor.Init(info)
	result, err := adaptor.DoRequest(c, info, common.ReaderOnly(storage))
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	resp := result.(*http.Response)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeReadResponseBodyFailed, types.ErrOptionWithSkipRetry())
	}
	// Commit even an empty error response before returning to the controller for refund.
	c.Data(resp.StatusCode, resp.Header.Get("Content-Type"), raw)
	c.Writer.WriteHeaderNow()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return types.NewErrorWithStatusCode(errors.New(resp.Status), types.ErrorCodeBadResponseStatusCode, resp.StatusCode, types.ErrOptionWithSkipRetry())
	}
	var envelope struct {
		Usage *dto.Usage `json:"usage"`
	}
	if common.Unmarshal(raw, &envelope) != nil {
		envelope.Usage = nil
	}
	if usage := envelope.Usage; usage != nil {
		if usage.PromptTokens == 0 {
			usage.PromptTokens = usage.InputTokens
		}
		if usage.CompletionTokens == 0 {
			usage.CompletionTokens = usage.OutputTokens
		}
	}
	service.PostTextConsumeQuota(c, info, envelope.Usage, nil)
	return nil
}
