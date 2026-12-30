package relay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"mime"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const maxSystemOneUsageBodyBytes = 1 << 20

// systemOneHelper forwards the JEV systemone payload and response without
// converting either side to the OpenAI chat-completions schema.
func systemOneHelper(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	request, ok := info.Request.(*dto.SystemOneRequest)
	if !ok {
		return types.NewErrorWithStatusCode(fmt.Errorf("invalid systemone request type: %T", info.Request), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	if err := helper.ModelMappedHelper(c, info, request); err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)

	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	bodyBytes, err := storage.Bytes()
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	forwardBody, err := buildSystemOneForwardBody(bodyBytes, request.Model)
	if err != nil {
		return types.NewError(err, types.ErrorCodeJsonMarshalFailed, types.ErrOptionWithSkipRetry())
	}
	requestBody, bodySize, closer, err := relaycommon.NewOutboundJSONBody(forwardBody)
	if err != nil {
		return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer closer.Close()
	info.UpstreamRequestBodySize = bodySize

	response, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}
	upstream, ok := response.(*http.Response)
	if !ok || upstream == nil {
		return types.NewError(fmt.Errorf("invalid systemone upstream response: %T", response), types.ErrorCodeDoRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer service.CloseResponseBodyGracefully(upstream)

	info.IsStream = info.IsStream || isEventStream(upstream.Header.Get("Content-Type"))
	fallbackPromptTokens := info.GetEstimatePromptTokens()
	if !constant.CountToken && fallbackPromptTokens == 0 {
		// JEV may omit response usage. Keep a settlement fallback even when the
		// global pre-count switch is off; provider usage still takes precedence.
		meta := request.GetTokenCountMeta()
		fallbackPromptTokens = service.CountTextToken(meta.CombineText, info.OriginModelName)
		info.SetEstimatePromptTokens(fallbackPromptTokens)
	}
	usage, copyErr := writeSystemOneResponse(c, upstream, fallbackPromptTokens)
	if copyErr != nil {
		logger.LogError(c, fmt.Sprintf("systemone response copy failed: %s", copyErr.Error()))
		return types.NewErrorWithStatusCode(fmt.Errorf("systemone response copy failed: %w", copyErr), types.ErrorCodeDoRequestFailed, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}

	if upstream.StatusCode < http.StatusOK || upstream.StatusCode >= http.StatusMultipleChoices {
		return types.NewErrorWithStatusCode(fmt.Errorf("systemone upstream returned status code %d", upstream.StatusCode), types.ErrorCodeBadResponseStatusCode, upstream.StatusCode, types.ErrOptionWithSkipRetry())
	}

	if usage == nil {
		promptTokens := info.GetEstimatePromptTokens()
		usage = &dto.Usage{
			PromptTokens: promptTokens,
			TotalTokens:  promptTokens,
		}
	}
	service.PostTextConsumeQuota(c, info, usage, nil)
	return nil
}

func buildSystemOneForwardBody(body []byte, mappedModel string) ([]byte, error) {
	var payload map[string]json.RawMessage
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, err
	}
	if payload == nil {
		return nil, fmt.Errorf("systemone request must be a JSON object")
	}
	modelJSON, err := common.Marshal(mappedModel)
	if err != nil {
		return nil, err
	}
	payload["model"] = modelJSON
	return common.Marshal(payload)
}

func writeSystemOneResponse(c *gin.Context, upstream *http.Response, fallbackPromptTokens int) (*dto.Usage, error) {
	for name, values := range upstream.Header {
		if !service.ShouldCopyUpstreamHeader(c, name, values) {
			continue
		}
		for _, value := range values {
			c.Writer.Header().Add(name, value)
		}
	}
	c.Writer.WriteHeader(upstream.StatusCode)

	if isEventStream(upstream.Header.Get("Content-Type")) {
		flusher, canFlush := c.Writer.(http.Flusher)
		if canFlush {
			flusher.Flush()
		}
		buffer := make([]byte, 32*1024)
		for {
			n, readErr := upstream.Body.Read(buffer)
			if n > 0 {
				if _, writeErr := c.Writer.Write(buffer[:n]); writeErr != nil {
					return nil, writeErr
				}
				if canFlush {
					flusher.Flush()
				}
			}
			if readErr == io.EOF {
				return nil, nil
			}
			if readErr != nil {
				return nil, readErr
			}
		}
	}

	if !isJSONContentType(upstream.Header.Get("Content-Type")) {
		_, err := io.Copy(c.Writer, upstream.Body)
		return nil, err
	}
	capture := &systemOneResponseCapture{limit: maxSystemOneUsageBodyBytes}
	_, err := io.Copy(io.MultiWriter(c.Writer, capture), upstream.Body)
	if err != nil {
		return nil, err
	}
	if capture.exceeded {
		return nil, nil
	}
	return parseSystemOneResponseUsage(capture.buffer.Bytes(), fallbackPromptTokens), nil
}

type systemOneResponseCapture struct {
	buffer   bytes.Buffer
	limit    int
	exceeded bool
}

func (capture *systemOneResponseCapture) Write(data []byte) (int, error) {
	if capture.exceeded {
		return len(data), nil
	}
	remaining := capture.limit - capture.buffer.Len()
	if len(data) > remaining {
		if remaining > 0 {
			if _, err := capture.buffer.Write(data[:remaining]); err != nil {
				return 0, err
			}
		}
		capture.exceeded = true
		return len(data), nil
	}
	return capture.buffer.Write(data)
}

type systemOneResponseUsage struct {
	Usage *struct {
		InputTokens  *int64 `json:"input_tokens"`
		OutputTokens *int64 `json:"output_tokens"`
	} `json:"usage"`
}

func parseSystemOneResponseUsage(body []byte, fallbackPromptTokens int) *dto.Usage {
	var response systemOneResponseUsage
	if err := common.Unmarshal(body, &response); err != nil || response.Usage == nil {
		return nil
	}
	input := response.Usage.InputTokens
	output := response.Usage.OutputTokens
	if input == nil && output == nil {
		return nil
	}
	if input != nil && (*input < 0 || *input > math.MaxInt32) {
		return nil
	}
	if output != nil && (*output < 0 || *output > math.MaxInt32) {
		return nil
	}

	usage := &dto.Usage{PromptTokens: fallbackPromptTokens}
	if input != nil {
		usage.PromptTokens = int(*input)
	}
	if output != nil {
		usage.CompletionTokens = int(*output)
	}
	usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	return usage
}

func isJSONContentType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}

func isEventStream(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(contentType), "text/event-stream")
}
