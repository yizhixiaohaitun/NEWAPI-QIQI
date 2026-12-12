package cohere

import (
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/samber/lo"
)

func requestOpenAI2Cohere(textRequest dto.GeneralOpenAIRequest) *CohereRequest {
	cohereReq := CohereRequest{
		Model:       textRequest.Model,
		ChatHistory: []ChatHistory{},
		Message:     "",
		Stream:      lo.FromPtrOr(textRequest.Stream, false),
		MaxTokens:   textRequest.GetMaxTokens(),
	}
	if common.CohereSafetySetting != "NONE" {
		cohereReq.SafetyMode = common.CohereSafetySetting
	}
	if cohereReq.MaxTokens == 0 {
		cohereReq.MaxTokens = 4000
	}
	for _, msg := range textRequest.Messages {
		if msg.Role == "user" {
			cohereReq.Message = msg.StringContent()
		} else {
			var role string
			if msg.Role == "assistant" {
				role = "CHATBOT"
			} else if msg.Role == "system" {
				role = "SYSTEM"
			} else {
				role = "USER"
			}
			cohereReq.ChatHistory = append(cohereReq.ChatHistory, ChatHistory{
				Role:    role,
				Message: msg.StringContent(),
			})
		}
	}

	return &cohereReq
}

func requestConvertRerank2Cohere(rerankRequest dto.RerankRequest) *CohereRerankRequest {
	topN := lo.FromPtrOr(rerankRequest.TopN, 1)
	if topN <= 0 {
		topN = 1
	}
	cohereReq := CohereRerankRequest{
		Query:           rerankRequest.Query,
		Documents:       rerankRequest.Documents,
		Model:           rerankRequest.Model,
		TopN:            topN,
		ReturnDocuments: true,
	}
	return &cohereReq
}

func stopReasonCohere2OpenAI(reason string) string {
	switch reason {
	case "COMPLETE":
		return "stop"
	case "MAX_TOKENS":
		return "max_tokens"
	default:
		return reason
	}
}

func cohereStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	responseId := helper.GetResponseID(c)
	createdTime := common.GetTimestamp()
	usage := &dto.Usage{}
	var responseText strings.Builder
	scanner := helper.NewStreamScanner(resp.Body)
	probe := info.LiveModelProbe
	isFirst := true
	// Gin's c.Stream flushes even when the callback rejects a frame. Flush
	// only after rendering a real chunk so a rejected stream can still retry.
	for scanner.Scan() {
		if c.Request.Context().Err() != nil {
			break
		}
		var cohereResp CohereResponse
		if err := common.Unmarshal(scanner.Bytes(), &cohereResp); err != nil {
			common.SysLog("error unmarshalling stream response: " + err.Error())
			continue
		}
		var openaiResp dto.ChatCompletionsStreamResponse
		if cohereResp.IsFinished {
			if cohereResp.Response != nil {
				billed := cohereResp.Response.Meta.BilledUnits
				usage.PromptTokens = billed.InputTokens
				usage.CompletionTokens = billed.OutputTokens
				usage.TotalTokens = billed.InputTokens + billed.OutputTokens
				if probeErr := service.CheckLiveModelProbe(c, info, usage, info.UpstreamModelName); probeErr != nil {
					return nil, probeErr
				}
			}
			openaiResp = *helper.GenerateStopResponse(responseId, createdTime, info.UpstreamModelName, stopReasonCohere2OpenAI(cohereResp.FinishReason))
		} else {
			if cohereResp.Text == "" && probe.CanEnforce() && probe.Expected > 0 && !c.Writer.Written() {
				continue // stream-start carries no visible text
			}
			openaiResp = dto.ChatCompletionsStreamResponse{
				Id:      responseId,
				Created: createdTime,
				Object:  "chat.completion.chunk",
				Model:   info.UpstreamModelName,
				Choices: []dto.ChatCompletionsStreamResponseChoice{{
					Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
						Role:    "assistant",
						Content: &cohereResp.Text,
					},
				}},
			}
			responseText.WriteString(cohereResp.Text)
		}
		jsonStr, err := common.Marshal(openaiResp)
		if err != nil {
			common.SysLog("error marshalling stream response: " + err.Error())
			continue
		}
		if isFirst {
			isFirst = false
			info.FirstResponseTime = time.Now()
			helper.SetEventStreamHeaders(c)
		}
		c.Render(-1, common.CustomEvent{Data: "data: " + string(jsonStr)})
		c.Writer.Flush()
		if cohereResp.IsFinished {
			break
		}
	}
	if err := scanner.Err(); err != nil {
		common.SysLog("error reading stream: " + err.Error())
	}
	// This legacy stream ordinarily has no public usage frame. Only add one
	// for an enforced rewrite; settlement still receives the reported units.
	if service.LiveModelProbeRewritesInput(info) {
		publicUsage := service.AdjustUsageForClient(info, usage)
		if err := helper.ObjectData(c, helper.GenerateFinalUsageResponse(responseId, createdTime, info.UpstreamModelName, *publicUsage)); err != nil {
			common.SysLog("error writing stream usage: " + err.Error())
		}
	}
	if isFirst && c.Request.Context().Err() == nil {
		helper.SetEventStreamHeaders(c)
	}
	helper.Done(c)
	if usage.PromptTokens == 0 {
		usage = service.ResponseText2Usage(c, responseText.String(), info.UpstreamModelName, info.GetEstimatePromptTokens())
	}
	return usage, nil
}

func cohereHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	createdTime := common.GetTimestamp()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	service.CloseResponseBodyGracefully(resp)
	var cohereResp CohereResponseResult
	err = common.Unmarshal(responseBody, &cohereResp)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	usage := dto.Usage{}
	usage.PromptTokens = cohereResp.Meta.BilledUnits.InputTokens
	usage.CompletionTokens = cohereResp.Meta.BilledUnits.OutputTokens
	usage.TotalTokens = cohereResp.Meta.BilledUnits.InputTokens + cohereResp.Meta.BilledUnits.OutputTokens
	if probeErr := service.CheckLiveModelProbe(c, info, &usage, info.UpstreamModelName); probeErr != nil {
		return nil, probeErr
	}

	var openaiResp dto.TextResponse
	openaiResp.Id = cohereResp.ResponseId
	openaiResp.Created = createdTime
	openaiResp.Object = "chat.completion"
	openaiResp.Model = info.UpstreamModelName
	openaiResp.Usage = usage

	openaiResp.Choices = []dto.OpenAITextResponseChoice{
		{
			Index:        0,
			Message:      dto.Message{Content: cohereResp.Text, Role: "assistant"},
			FinishReason: stopReasonCohere2OpenAI(cohereResp.FinishReason),
		},
	}

	jsonResponse, err := common.Marshal(openaiResp)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	_, _ = c.Writer.Write(jsonResponse)
	return &usage, nil
}

func cohereRerankHandler(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*dto.Usage, *types.NewAPIError) {
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	service.CloseResponseBodyGracefully(resp)
	var cohereResp CohereRerankResponseResult
	err = common.Unmarshal(responseBody, &cohereResp)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	usage := dto.Usage{}
	if cohereResp.Meta.BilledUnits.InputTokens == 0 {
		usage.PromptTokens = info.GetEstimatePromptTokens()
		usage.CompletionTokens = 0
		usage.TotalTokens = info.GetEstimatePromptTokens()
	} else {
		usage.PromptTokens = cohereResp.Meta.BilledUnits.InputTokens
		usage.CompletionTokens = cohereResp.Meta.BilledUnits.OutputTokens
		usage.TotalTokens = cohereResp.Meta.BilledUnits.InputTokens + cohereResp.Meta.BilledUnits.OutputTokens
		if probeErr := service.CheckLiveModelProbeVectorUsage(c, info, &usage, ""); probeErr != nil {
			return nil, probeErr
		}
	}

	var rerankResp dto.RerankResponse
	rerankResp.Results = cohereResp.Results
	rerankResp.Usage = usage

	jsonResponse, err := common.Marshal(rerankResp)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeBadResponseBody)
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.WriteHeader(resp.StatusCode)
	_, err = c.Writer.Write(jsonResponse)
	return &usage, nil
}
