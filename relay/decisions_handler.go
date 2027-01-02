package relay

import (
	"bytes"
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/sjson"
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
	body := common.ReaderOnly(storage)
	info.UpstreamRequestBodySize = storage.Size()
	if err := helper.ModelMappedHelper(c, info, nil); err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if !model_setting.GetGlobalSettings().PassThroughRequestEnabled && !info.ChannelSetting.PassThroughBodyEnabled {
		// Patch the original JSON, not a Chat/Responses DTO: question and answer
		// values can be typed booleans, and providers may add their own fields.
		data, err := storage.Bytes()
		if err != nil {
			return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		if info.IsModelMapped {
			data, err = sjson.SetBytes(data, "model", info.UpstreamModelName)
			if err != nil {
				return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
			}
		}
		data, err = relaycommon.RemoveDisabledFields(data, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if len(info.ParamOverride) > 0 {
			data, err = relaycommon.ApplyParamOverrideWithRelayInfo(data, info)
			if err != nil {
				return newAPIErrorFromParamOverride(err)
			}
		}
		body = bytes.NewReader(data)
		info.UpstreamRequestBodySize = int64(len(data))
	}

	adaptor := GetAdaptor(info.ApiType)
	adaptor.Init(info)
	result, err := adaptor.DoRequest(c, info, body)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusBadGateway)
	}
	resp := result.(*http.Response)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		relayErr := service.RelayErrorHandler(c.Request.Context(), resp, false)
		service.ResetStatusCode(relayErr, c.GetString("status_code_mapping"))
		return relayErr
	}
	usage, relayErr := adaptor.DoResponse(c, resp, info)
	if relayErr != nil {
		service.ResetStatusCode(relayErr, c.GetString("status_code_mapping"))
		return relayErr
	}
	service.PostTextConsumeQuota(c, info, usage.(*dto.Usage), nil)
	return nil
}
