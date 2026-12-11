package oaichat

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaymedia "github.com/QuantumNous/new-api/service/relayconvert/internal/media"
	sharedclaude "github.com/QuantumNous/new-api/service/relayconvert/internal/shared/claude"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/reasoning"
	"github.com/gin-gonic/gin"
)

const (
	webSearchMaxUsesLow    = 1
	webSearchMaxUsesMedium = 5
	webSearchMaxUsesHigh   = 10
)

type openRouterRequestReasoning struct {
	Enabled   *bool  `json:"enabled"`
	Effort    string `json:"effort,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	Exclude   bool   `json:"exclude,omitempty"`
}

func OpenAIChatRequestToClaudeMessages(c *gin.Context, textRequest dto.GeneralOpenAIRequest) (*dto.ClaudeRequest, error) {
	claudeTools := make([]any, 0, len(textRequest.Tools))

	for _, tool := range textRequest.Tools {
		marker := tool.ClaudeCacheControl.ForClaude()
		if marker != nil && tool.Type == "function" && tool.Function.Name != "" && tool.Function.Parameters == nil {
			// A parameterless Chat function still has a real tool boundary.
			claudeTools = append(claudeTools, &dto.Tool{
				Name: tool.Function.Name, Description: tool.Function.Description,
				InputSchema: map[string]any{"type": "object", "properties": map[string]any{}}, CacheControl: marker,
			})
			continue
		}
		if params, ok := tool.Function.Parameters.(map[string]any); ok {
			claudeTool := dto.Tool{
				Name:         tool.Function.Name,
				Description:  tool.Function.Description,
				CacheControl: marker,
			}
			claudeTool.InputSchema = make(map[string]interface{})
			if params["type"] != nil {
				claudeTool.InputSchema["type"] = params["type"].(string)
			}
			claudeTool.InputSchema["properties"] = params["properties"]
			claudeTool.InputSchema["required"] = params["required"]
			for key, value := range params {
				if key == "type" || key == "properties" || key == "required" {
					continue
				}
				claudeTool.InputSchema[key] = value
			}
			claudeTools = append(claudeTools, &claudeTool)
		}
	}

	if textRequest.WebSearchOptions != nil {
		webSearchTool := dto.ClaudeWebSearchTool{
			Type: "web_search_20250305",
			Name: "web_search",
		}

		if textRequest.WebSearchOptions.UserLocation != nil {
			anthropicUserLocation := &dto.ClaudeWebSearchUserLocation{
				Type: "approximate",
			}

			var userLocationMap map[string]interface{}
			if err := common.Unmarshal(textRequest.WebSearchOptions.UserLocation, &userLocationMap); err == nil {
				if approximateData, ok := userLocationMap["approximate"].(map[string]interface{}); ok {
					if timezone, ok := approximateData["timezone"].(string); ok && timezone != "" {
						anthropicUserLocation.Timezone = timezone
					}
					if country, ok := approximateData["country"].(string); ok && country != "" {
						anthropicUserLocation.Country = country
					}
					if region, ok := approximateData["region"].(string); ok && region != "" {
						anthropicUserLocation.Region = region
					}
					if city, ok := approximateData["city"].(string); ok && city != "" {
						anthropicUserLocation.City = city
					}
				}
			}

			webSearchTool.UserLocation = anthropicUserLocation
		}

		switch textRequest.WebSearchOptions.SearchContextSize {
		case "low":
			webSearchTool.MaxUses = webSearchMaxUsesLow
		case "medium":
			webSearchTool.MaxUses = webSearchMaxUsesMedium
		case "high":
			webSearchTool.MaxUses = webSearchMaxUsesHigh
		}

		claudeTools = append(claudeTools, &webSearchTool)
	}

	claudeRequest := dto.ClaudeRequest{
		Model:         textRequest.Model,
		CacheControl:  textRequest.ClaudeCacheControl.ForClaude(),
		StopSequences: nil,
		Temperature:   textRequest.Temperature,
		Tools:         claudeTools,
	}
	if maxTokens := textRequest.GetMaxTokens(); maxTokens > 0 {
		claudeRequest.MaxTokens = common.GetPointer(maxTokens)
	}
	if textRequest.TopP != nil {
		claudeRequest.TopP = common.GetPointer(*textRequest.TopP)
	}
	if textRequest.TopK != nil {
		claudeRequest.TopK = common.GetPointer(*textRequest.TopK)
	}
	if textRequest.IsStream(nil) {
		claudeRequest.Stream = common.GetPointer(true)
	}

	if textRequest.ToolChoice != nil || textRequest.ParallelTooCalls != nil {
		claudeToolChoice := sharedclaude.MapOpenAIToolChoice(textRequest.ToolChoice, textRequest.ParallelTooCalls)
		if claudeToolChoice != nil {
			claudeRequest.ToolChoice = claudeToolChoice
		}
	}

	if claudeRequest.MaxTokens == nil || *claudeRequest.MaxTokens == 0 {
		defaultMaxTokens := uint(model_setting.GetClaudeSettings().GetDefaultMaxTokens(textRequest.Model))
		claudeRequest.MaxTokens = &defaultMaxTokens
	}

	compatibility := dto.RequestCompatibilityEnabled(c)
	if compatibility && dto.ClaudeRequiresAdaptiveThinking(textRequest.Model) {
		effort := textRequest.ReasoningEffort
		var cfg struct {
			Enabled   *bool  `json:"enabled"`
			Effort    string `json:"effort"`
			MaxTokens int    `json:"max_tokens"`
		}
		if len(textRequest.Reasoning) > 0 {
			if err := common.Unmarshal(textRequest.Reasoning, &cfg); err != nil {
				return nil, err
			}
		}
		if effort == "none" || (cfg.Enabled != nil && !*cfg.Enabled) {
			claudeRequest.Thinking = &dto.Thinking{Type: "disabled"}
		} else if cfg.MaxTokens > 0 {
			claudeRequest.Thinking = &dto.Thinking{Type: "enabled", BudgetTokens: &cfg.MaxTokens}
			if cfg.Effort != "" {
				effort = cfg.Effort
			}
		} else {
			if cfg.Effort != "" {
				effort = cfg.Effort
			}
			if effort != "" && effort != "none" {
				claudeRequest.Thinking = &dto.Thinking{Type: "adaptive"}
			}
			if effort == "none" {
				claudeRequest.Thinking = &dto.Thinking{Type: "disabled"}
			}
		}
		if err := dto.NormalizeClaudeAdaptiveThinking(&claudeRequest, effort); err != nil {
			return nil, err
		}
	} else {
		if baseModel, effortLevel, ok := reasoning.TrimEffortSuffix(textRequest.Model); compatibility && ok && effortLevel != "" &&
			(strings.HasPrefix(textRequest.Model, "claude-opus-4-6") ||
				strings.HasPrefix(textRequest.Model, "claude-opus-4-7") ||
				strings.HasPrefix(textRequest.Model, "claude-opus-4-8")) {
			claudeRequest.Model = baseModel
			claudeRequest.Thinking = &dto.Thinking{
				Type: "adaptive",
			}
			claudeRequest.OutputConfig = json.RawMessage(fmt.Sprintf(`{"effort":"%s"}`, effortLevel))
			if strings.HasPrefix(baseModel, "claude-opus-4-7") ||
				strings.HasPrefix(baseModel, "claude-opus-4-8") {
				claudeRequest.Thinking.Display = "summarized"
				claudeRequest.Temperature = nil
				claudeRequest.TopP = nil
				claudeRequest.TopK = nil
			} else {
				claudeRequest.TopP = nil
				claudeRequest.Temperature = common.GetPointer[float64](1.0)
			}
		} else if compatibility && model_setting.GetClaudeSettings().ThinkingAdapterEnabled &&
			strings.HasSuffix(textRequest.Model, "-thinking") {

			trimmedModel := strings.TrimSuffix(textRequest.Model, "-thinking")
			if strings.HasPrefix(trimmedModel, "claude-opus-4-7") ||
				strings.HasPrefix(trimmedModel, "claude-opus-4-8") {
				claudeRequest.Thinking = &dto.Thinking{Type: "adaptive", Display: "summarized"}
				claudeRequest.OutputConfig = json.RawMessage(`{"effort":"high"}`)
				claudeRequest.Temperature = nil
				claudeRequest.TopP = nil
				claudeRequest.TopK = nil
			} else {
				if claudeRequest.MaxTokens == nil || *claudeRequest.MaxTokens < 1280 {
					claudeRequest.MaxTokens = common.GetPointer[uint](1280)
				}

				claudeRequest.Thinking = &dto.Thinking{
					Type:         "enabled",
					BudgetTokens: common.GetPointer[int](int(float64(*claudeRequest.MaxTokens) * model_setting.GetClaudeSettings().ThinkingAdapterBudgetTokensPercentage)),
				}
				claudeRequest.TopP = nil
				claudeRequest.Temperature = common.GetPointer[float64](1.0)
			}
			if !model_setting.ShouldPreserveThinkingSuffix(textRequest.Model) {
				claudeRequest.Model = trimmedModel
			}
		}

		if textRequest.ReasoningEffort != "" {
			switch textRequest.ReasoningEffort {
			case "none":
				if dto.ClaudeRequiresAdaptiveThinking(textRequest.Model) {
					claudeRequest.Thinking = &dto.Thinking{Type: "disabled"}
				}
			case "low":
				claudeRequest.Thinking = &dto.Thinking{
					Type:         "enabled",
					BudgetTokens: common.GetPointer[int](1280),
				}
			case "medium":
				claudeRequest.Thinking = &dto.Thinking{
					Type:         "enabled",
					BudgetTokens: common.GetPointer[int](2048),
				}
			case "high":
				claudeRequest.Thinking = &dto.Thinking{
					Type:         "enabled",
					BudgetTokens: common.GetPointer[int](4096),
				}
			}
		}

		if textRequest.Reasoning != nil {
			var reasoningConfig openRouterRequestReasoning
			if err := common.Unmarshal(textRequest.Reasoning, &reasoningConfig); err != nil {
				return nil, err
			}

			budgetTokens := reasoningConfig.MaxTokens
			if dto.ClaudeRequiresAdaptiveThinking(textRequest.Model) &&
				((reasoningConfig.Enabled != nil && !*reasoningConfig.Enabled) || reasoningConfig.Effort == "none") {
				claudeRequest.Thinking = &dto.Thinking{Type: "disabled"}
			} else if budgetTokens > 0 {
				claudeRequest.Thinking = &dto.Thinking{
					Type:         "enabled",
					BudgetTokens: &budgetTokens,
				}
			}
		}

	}

	if textRequest.Stop != nil {
		switch stop := textRequest.Stop.(type) {
		case string:
			claudeRequest.StopSequences = []string{stop}
		case []interface{}:
			stopSequences := make([]string, 0)
			for _, item := range stop {
				stopSequences = append(stopSequences, item.(string))
			}
			claudeRequest.StopSequences = stopSequences
		}
	}

	formatMessages := make([]dto.Message, 0)
	lastMessage := dto.Message{
		Role: "tool",
	}
	for i, message := range textRequest.Messages {
		if message.Role == "" {
			textRequest.Messages[i].Role = "user"
		}
		fmtMessage := dto.Message{
			Role:    message.Role,
			Content: message.Content,
		}
		if message.Role == "tool" {
			fmtMessage.ToolCallId = message.ToolCallId
			fmtMessage.ClaudeCacheControl = message.ClaudeCacheControl
		}
		if message.Role == "assistant" && message.ToolCalls != nil {
			fmtMessage.ToolCalls = message.ToolCalls
		}
		// A message-level breakpoint on a single text string has exactly one
		// possible target. Materialize that block before adjacent strings merge.
		// Never guess a position in a multi-block message or mark a placeholder.
		if text, ok := message.Content.(string); ok && text != "" && message.ToolCalls == nil &&
			(message.Role == "system" || message.Role == "user" || message.Role == "assistant") {
			if marker := message.ClaudeCacheControl.ForClaude(); marker != nil {
				fmtMessage.SetMediaContent([]dto.MediaContent{{Type: dto.ContentTypeText, Text: text, CacheControl: marker}})
			}
		}
		if lastMessage.Role == message.Role && lastMessage.Role != "tool" {
			if lastMessage.IsStringContent() && fmtMessage.IsStringContent() && !hasMarkedToolCall(lastMessage) {
				fmtMessage.SetStringContent(strings.Trim(fmt.Sprintf("%s %s", lastMessage.StringContent(), message.StringContent()), "\""))
				formatMessages = formatMessages[:len(formatMessages)-1]
			}
		}
		if fmtMessage.Content == nil || (fmtMessage.IsStringContent() && fmtMessage.StringContent() == "") {
			fmtMessage.SetStringContent("...")
		}
		formatMessages = append(formatMessages, fmtMessage)
		lastMessage = fmtMessage
	}

	claudeMessages := make([]dto.ClaudeMessage, 0)
	isFirstMessage := true
	var systemMessages []dto.ClaudeMediaMessage

	for _, message := range formatMessages {
		if message.Role == "system" {
			if message.IsStringContent() {
				if text := message.StringContent(); text != "" {
					systemMessages = append(systemMessages, dto.ClaudeMediaMessage{
						Type: "text",
						Text: common.GetPointer[string](text),
					})
				}
			} else {
				for _, ctx := range message.ParseClaudeContent() {
					if ctx.Type == "text" && ctx.Text != "" {
						systemMessages = append(systemMessages, dto.ClaudeMediaMessage{
							Type:         "text",
							Text:         common.GetPointer[string](ctx.Text),
							CacheControl: ctx.CacheControl,
						})
					}
				}
			}
			continue
		}

		if isFirstMessage {
			isFirstMessage = false
			if message.Role != "user" {
				claudeMessage := dto.ClaudeMessage{
					Role: "user",
					Content: []dto.ClaudeMediaMessage{
						{
							Type: "text",
							Text: common.GetPointer[string]("..."),
						},
					},
				}
				claudeMessages = append(claudeMessages, claudeMessage)
			}
		}

		claudeMessage := dto.ClaudeMessage{
			Role: message.Role,
		}
		if message.Role == "tool" {
			result := dto.ClaudeMediaMessage{
				Type: "tool_result", ToolUseId: message.ToolCallId,
				Content: message.Content, CacheControl: message.ClaudeCacheControl.ForClaude(),
			}
			if len(claudeMessages) > 0 && claudeMessages[len(claudeMessages)-1].Role == "user" {
				lastClaudeMessage := claudeMessages[len(claudeMessages)-1]
				if content, ok := lastClaudeMessage.Content.(string); ok {
					lastClaudeMessage.Content = []dto.ClaudeMediaMessage{
						{
							Type: "text",
							Text: common.GetPointer[string](content),
						},
					}
				}
				lastClaudeMessage.Content = append(lastClaudeMessage.Content.([]dto.ClaudeMediaMessage), result)
				claudeMessages[len(claudeMessages)-1] = lastClaudeMessage
				continue
			}

			claudeMessage.Role = "user"
			claudeMessage.Content = []dto.ClaudeMediaMessage{result}
		} else if message.IsStringContent() && message.ToolCalls == nil {
			text := message.StringContent()
			if text == "" {
				text = "..."
			}
			claudeMessage.Content = text
		} else {
			claudeMediaMessages := make([]dto.ClaudeMediaMessage, 0)
			for _, mediaMessage := range message.ParseClaudeContent() {
				switch mediaMessage.Type {
				case "text":
					if mediaMessage.Text != "" {
						claudeMediaMessages = append(claudeMediaMessages, dto.ClaudeMediaMessage{
							Type:         "text",
							Text:         common.GetPointer[string](mediaMessage.Text),
							CacheControl: mediaMessage.CacheControl,
						})
					}
				default:
					source := mediaMessage.ToFileSource()
					if source == nil {
						continue
					}
					base64Data, mimeType, err := relaymedia.ResolveBase64Data(c, source, "formatting image for Claude")
					if err != nil {
						return nil, fmt.Errorf("get file data failed: %s", err.Error())
					}
					claudeMediaMessage := dto.ClaudeMediaMessage{
						CacheControl: mediaMessage.CacheControl,
						Source: &dto.ClaudeMessageSource{
							Type: "base64",
						},
					}
					if strings.HasPrefix(mimeType, "application/pdf") {
						claudeMediaMessage.Type = "document"
					} else {
						claudeMediaMessage.Type = "image"
					}

					claudeMediaMessage.Source.MediaType = mimeType
					claudeMediaMessage.Source.Data = base64Data
					claudeMediaMessages = append(claudeMediaMessages, claudeMediaMessage)
					continue
				}
			}

			if message.ToolCalls != nil {
				for _, toolCall := range message.ParseToolCalls() {
					inputObj := make(map[string]any)
					if args := toolCall.Function.Arguments; args != "" {
						if err := common.Unmarshal([]byte(args), &inputObj); err != nil {
							common.SysLog("tool call function arguments is not a map[string]any: " + fmt.Sprintf("%v", toolCall.Function.Arguments))
						}
					}
					claudeMediaMessages = append(claudeMediaMessages, dto.ClaudeMediaMessage{
						Type:         "tool_use",
						Id:           toolCall.ID,
						Name:         toolCall.Function.Name,
						CacheControl: toolCall.ClaudeCacheControl.ForClaude(),
						Input:        inputObj,
					})
				}
			}
			claudeMessage.Content = claudeMediaMessages
		}
		claudeMessages = append(claudeMessages, claudeMessage)
	}

	if len(systemMessages) > 0 {
		claudeRequest.System = systemMessages
	}

	claudeRequest.Prompt = ""
	claudeRequest.Messages = claudeMessages
	if compatibility {
		if err := dto.NormalizeClaudeAdaptiveThinking(&claudeRequest, ""); err != nil {
			return nil, err
		}
	}
	return &claudeRequest, nil
}

// Merging adjacent strings discards the previous message. Keep its boundary if
// it contains a tool_use that the caller explicitly marked.
func hasMarkedToolCall(message dto.Message) bool {
	for _, call := range message.ParseToolCalls() {
		if call.ClaudeCacheControl.ForClaude() != nil {
			return true
		}
	}
	return false
}
