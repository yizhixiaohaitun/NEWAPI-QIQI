package xai

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

// Live Search adds provider-side context beyond the request body. Inspect the
// xAI-specific metadata without changing what the Chat handler serializes.
func protectXAIResponseSearch(info *relaycommon.RelayInfo, data []byte) {
	if p := info.LiveModelProbe; p == nil || p.Uncertain {
		return
	}
	if !bytes.Contains(data, []byte(`"num_sources_used"`)) && !bytes.Contains(data, []byte(`"citations"`)) {
		return
	}
	var search struct {
		Citations []json.RawMessage `json:"citations"`
		Usage     struct {
			NumSourcesUsed int `json:"num_sources_used"`
		} `json:"usage"`
	}
	if err := common.Unmarshal(data, &search); err == nil && (search.Usage.NumSourcesUsed > 0 || len(search.Citations) > 0) {
		service.ProtectLiveModelProbeInput(info)
	}
}

func normalizeXAICompletionTokens(usage *dto.Usage) {
	// xAI counts reasoning in the total. If no total was reported, keep the
	// explicit completion count instead of subtracting from zero.
	if usage.TotalTokens > 0 && usage.PromptTokens >= 0 && usage.TotalTokens >= usage.PromptTokens {
		usage.CompletionTokens = usage.TotalTokens - usage.PromptTokens
	}
}

// mergeXAIStreamUsage folds reported fields into a snapshot, not a sum of
// frames. A later output-only frame can omit input counts or send zeroes.
func mergeXAIStreamUsage(previous *dto.Usage, data json.RawMessage) (*dto.Usage, error) {
	var next dto.Usage
	if previous != nil {
		next = *previous
		if next.InputTokensDetails != nil {
			details := *next.InputTokensDetails
			next.InputTokensDetails = &details
		}
		next.BillingUsage = dto.CloneBillingUsage(next.BillingUsage)
	}
	// Decode other fields (including nested usage details) into the snapshot so
	// absent keys survive. Inspect the three counters separately: a subtotal
	// or a placeholder must not erase other frames' reported counts.
	frame := struct {
		*dto.Usage
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	}{Usage: &next}
	if err := common.Unmarshal(data, &frame); err != nil {
		return nil, err
	}
	if frame.PromptTokens > 0 {
		next.PromptTokens = frame.PromptTokens
	}
	if frame.CompletionTokens > 0 {
		next.CompletionTokens = frame.CompletionTokens
		if frame.PromptTokens == 0 && previous != nil && next.PromptTokens > 0 && next.PromptTokensDetails.CachedTokens == 0 {
			next.PromptTokensDetails.CachedTokens = previous.PromptTokensDetails.CachedTokens
		}
	}
	if frame.TotalTokens > 0 && frame.TotalTokens-next.PromptTokens >= next.CompletionTokens {
		next.TotalTokens = frame.TotalTokens
	}
	return &next, nil
}

func streamResponseXAI2OpenAI(xAIResp *dto.ChatCompletionsStreamResponse, usage *dto.Usage) *dto.ChatCompletionsStreamResponse {
	openAIResp := &dto.ChatCompletionsStreamResponse{
		Id:      xAIResp.Id,
		Object:  xAIResp.Object,
		Created: xAIResp.Created,
		Model:   xAIResp.Model,
		Choices: xAIResp.Choices,
		Usage:   usage,
	}

	return openAIResp
}

func xAIStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	var reportedUsage, usage *dto.Usage
	var reportedModel string
	var responseTextBuilder strings.Builder
	var toolCount int
	var probeErr *types.NewAPIError
	defer service.CloseResponseBodyGracefully(resp)

	helper.SetEventStreamHeaders(c)

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var xAIResp *struct {
			dto.ChatCompletionsStreamResponse
			RawUsage *json.RawMessage `json:"usage"`
		}
		if err := common.UnmarshalJsonStr(data, &xAIResp); err != nil {
			common.SysLog("error unmarshalling stream response: " + err.Error())
			sr.Error(err)
			return
		}

		if xAIResp == nil {
			return
		}
		if info.LiveModelProbe != nil {
			protectXAIResponseSearch(info, common.StringToByteSlice(data))
		}
		if xAIResp.Model != "" {
			reportedModel = xAIResp.Model
		}
		var publicUsage *dto.Usage
		if xAIResp.RawUsage != nil {
			next, err := mergeXAIStreamUsage(reportedUsage, *xAIResp.RawUsage)
			if err != nil {
				common.SysLog("error unmarshalling stream usage: " + err.Error())
				sr.Error(err)
				return
			}
			reportedUsage = next
			if probeErr = service.CheckLiveModelProbe(c, info, reportedUsage, reportedModel); probeErr != nil {
				sr.Stop(probeErr)
				return
			}

			// The total can include reasoning excluded from the explicit
			// completion count. An earlier input subtotal cannot replace it.
			normalized := *reportedUsage
			normalized.CompletionTokens = max(normalized.CompletionTokens, normalized.TotalTokens-normalized.PromptTokens)
			normalized.TotalTokens = normalized.PromptTokens + min(normalized.CompletionTokens, math.MaxInt-normalized.PromptTokens)
			usage = &normalized
			publicUsage = service.AdjustUsageForClient(info, usage)
		}

		openaiResponse := streamResponseXAI2OpenAI(&xAIResp.ChatCompletionsStreamResponse, publicUsage)
		_ = openai.ProcessStreamResponse(*openaiResponse, &responseTextBuilder, &toolCount)
		if err := helper.ObjectData(c, openaiResponse); err != nil {
			common.SysLog(err.Error())
			sr.Error(err)
		}
	})

	if probeErr != nil {
		return nil, probeErr
	}
	// 流异常结束且 0 上游数据：按失败处理，不走本地估算计费兜底
	if emptyErr := helper.StreamAbnormalEmptyError(c, info); emptyErr != nil {
		return nil, emptyErr
	}

	if usage == nil {
		usage = service.ResponseText2Usage(c, responseTextBuilder.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		usage.CompletionTokens += toolCount * 7
	} else if !service.LiveModelProbeRewritesInput(info) {
		// xAI Chat SSE historically settles only the three token counts.
		// Keep that pricing for no-policy and alert-only traffic even though
		// xAI's publicly reported usage also includes cache and other details.
		usage = &dto.Usage{PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens, TotalTokens: usage.TotalTokens}
	}

	helper.Done(c)
	return usage, nil
}

func xAIHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)

	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	var xaiResponse ChatCompletionResponse
	err = common.Unmarshal(responseBody, &xaiResponse)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	usage := xaiResponse.Usage
	protectXAIResponseSearch(info, responseBody)
	if probeErr := service.CheckLiveModelProbe(c, info, usage, xaiResponse.Model); probeErr != nil {
		return nil, probeErr
	}
	if usage != nil {
		normalizeXAICompletionTokens(usage)
		usage.CompletionTokenDetails.TextTokens = usage.CompletionTokens - usage.CompletionTokenDetails.ReasoningTokens
		xaiResponse.Usage = service.AdjustUsageForClient(info, usage)
	}

	// new body
	encodeJson, err := common.Marshal(xaiResponse)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}

	service.IOCopyBytesGracefully(c, resp, encodeJson)

	if usage == nil {
		// The compatible handler needs a usage value for settlement. This
		// local fallback runs only after the upstream-evidence check.
		var text strings.Builder
		for i := range xaiResponse.Choices {
			message := &xaiResponse.Choices[i].Message
			text.WriteString(message.StringContent())
			text.WriteString(message.GetReasoningContent())
		}
		usage = service.ResponseText2Usage(c, text.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
	}
	return usage, nil
}
