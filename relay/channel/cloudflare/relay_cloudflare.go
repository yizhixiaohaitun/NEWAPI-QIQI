package cloudflare

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
)

func convertCf2CompletionsRequest(textRequest dto.GeneralOpenAIRequest) *CfRequest {
	p, _ := textRequest.Prompt.(string)
	return &CfRequest{
		Prompt:      p,
		MaxTokens:   textRequest.GetMaxTokens(),
		Stream:      lo.FromPtrOr(textRequest.Stream, false),
		Temperature: textRequest.Temperature,
	}
}

// Workers AI Chat Completions reports input as usage.prompt_tokens. An
// output-only frame or an internal billing envelope is not this evidence.
func cfHasReportedChatInput(usage *dto.Usage) bool {
	return usage != nil && usage.PromptTokens > 0 && usage.BillingUsage == nil
}

func cfStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage) {
	defer service.CloseResponseBodyGracefully(resp)
	scanner := helper.NewStreamScanner(resp.Body)
	scanner.Split(bufio.ScanLines)

	id := helper.GetResponseID(c)
	var responseText strings.Builder
	var usage *dto.Usage
	isFirst := true
	probeChatUsage := info.LiveModelProbe != nil && info.RelayMode == constant.RelayModeChatCompletions

	for scanner.Scan() {
		data := scanner.Text()
		if probeChatUsage {
			payload, ok := strings.CutPrefix(data, "data:")
			if !ok {
				continue
			}
			data = strings.TrimSpace(payload)
			if data == "" {
				continue
			}
		} else {
			// Keep the legacy framing rules for the text used in local billing.
			if len(data) < len("data: ") {
				continue
			}
			data = strings.TrimSuffix(strings.TrimPrefix(data, "data: "), "\r")
		}
		if data == "[DONE]" {
			break
		}

		var response dto.ChatCompletionsStreamResponse
		if err := common.UnmarshalJsonStr(data, &response); err != nil {
			logger.LogError(c, "error_unmarshalling_stream_response: "+err.Error())
			continue
		}
		if probeChatUsage && response.Usage != nil {
			if cfHasReportedChatInput(response.Usage) {
				if probeErr := service.CheckLiveModelProbe(c, info, response.Usage, response.Model); probeErr != nil {
					return probeErr, nil
				}
				usage = response.Usage // Settlement receives the unmodified upstream snapshot.
			}
			// Send usage only once, in the final frame, honoring the client's option.
			response.Usage = nil
			if len(response.Choices) == 0 {
				continue
			}
		}
		for _, choice := range response.Choices {
			choice.Delta.Role = "assistant"
			responseText.WriteString(choice.Delta.GetContentString())
		}
		response.Id = id
		response.Model = info.UpstreamModelName
		helper.SetEventStreamHeaders(c)
		err := helper.ObjectData(c, response)
		if isFirst {
			isFirst = false
			info.FirstResponseTime = time.Now()
		}
		if err != nil {
			logger.LogError(c, "error_rendering_stream_response: "+err.Error())
		}
	}

	if err := scanner.Err(); err != nil {
		logger.LogError(c, "error_scanning_stream_response: "+err.Error())
	}
	if usage == nil {
		usage = service.ResponseText2Usage(c, responseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
	}
	helper.SetEventStreamHeaders(c)
	if info.ShouldIncludeUsage {
		publicUsage := usage
		if service.LiveModelProbeRewritesInput(info) {
			publicUsage = service.AdjustUsageForClient(info, usage)
		}
		response := helper.GenerateFinalUsageResponse(id, info.StartTime.Unix(), info.UpstreamModelName, *publicUsage)
		if err := helper.ObjectData(c, response); err != nil {
			logger.LogError(c, "error_rendering_final_usage_response: "+err.Error())
		} else if isFirst {
			info.FirstResponseTime = time.Now()
		}
	}
	helper.Done(c)
	return nil, usage
}

func cfHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage) {
	defer service.CloseResponseBodyGracefully(resp)
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	var response dto.TextResponse
	if err = common.Unmarshal(responseBody, &response); err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	usage := &response.Usage
	if info.LiveModelProbe != nil && info.RelayMode == constant.RelayModeChatCompletions && cfHasReportedChatInput(usage) {
		if probeErr := service.CheckLiveModelProbe(c, info, usage, response.Model); probeErr != nil {
			return probeErr, nil
		}
	} else {
		var responseText strings.Builder
		for _, choice := range response.Choices {
			responseText.WriteString(choice.Message.StringContent())
		}
		usage = service.ResponseText2Usage(c, responseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
		response.Usage = *usage
	}
	response.Model = info.UpstreamModelName
	response.Id = helper.GetResponseID(c)
	jsonResponse, err := common.Marshal(response)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	_, _ = c.Writer.Write(jsonResponse)
	return nil, usage
}

func cfSTTHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*types.NewAPIError, *dto.Usage) {
	var cfResp CfAudioResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	service.CloseResponseBodyGracefully(resp)
	err = json.Unmarshal(responseBody, &cfResp)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}

	audioResp := &dto.AudioResponse{
		Text: cfResp.Result.Text,
	}

	jsonResponse, err := json.Marshal(audioResp)
	if err != nil {
		return types.NewError(err, types.ErrorCodeBadResponseBody), nil
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	_, _ = c.Writer.Write(jsonResponse)

	usage := service.ResponseText2Usage(c, cfResp.Result.Text, info.UpstreamModelName, info.GetEstimatePromptTokens())
	return nil, usage
}
