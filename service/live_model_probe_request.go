package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/tidwall/gjson"
)

// The billing token metadata predates some conversation features. Fill its
// gaps only for monitored requests; don't change pricing or fetch any files.
type liveProbeRequestInput struct {
	texts            []string
	messages, tools  int
	pretokenized     int
	media, uncertain bool
}

func (in *liveProbeRequestInput) addRaw(value json.RawMessage) {
	if len(value) > 0 {
		in.texts = append(in.texts, string(value))
	}
}

func (in *liveProbeRequestInput) addJSON(value any) {
	if value != nil {
		if data, err := common.Marshal(value); err == nil {
			in.addRaw(data)
		}
	}
}

func liveProbeRequestSupplement(request dto.Request, hasMedia bool) (in liveProbeRequestInput) {
	in.media = hasMedia
	switch req := request.(type) {
	case *dto.GeneralOpenAIRequest:
		in.addRaw(req.Functions)
		in.addRaw(req.FunctionCall)
		if req.ResponseFormat != nil {
			in.addRaw(req.ResponseFormat.JsonSchema)
		}
		in.pretokenized = countPretokenizedPrompt(req.Prompt)
		// FIM sends separate text fields. Prompt is already in GetTokenCountMeta.
		if text, ok := req.Prefix.(string); ok && text != "" {
			in.texts = append(in.texts, text)
		}
		if text, ok := req.Suffix.(string); ok && text != "" {
			in.texts = append(in.texts, text)
		}
		in.uncertain = req.WebSearchOptions != nil || requestedSearch(req.EnableSearch) ||
			requestedSearch(req.WebSearch) || requestedSearch(req.SearchParameters) || requestedSearch(req.SearchMode)
		for _, tool := range req.Tools {
			in.uncertain = in.uncertain || LiveModelProbeServerTool(tool.Type)
			in.addRaw(tool.Custom)
		}
		for _, msg := range req.Messages {
			in.addRaw(msg.ToolCalls)
			if msg.ToolCallId != "" {
				in.texts = append(in.texts, msg.ToolCallId)
			}
			if !in.media && !msg.IsStringContent() {
				for _, part := range msg.ParseContent() {
					if probeMediaType(part.Type) {
						in.media = true
						break
					}
				}
			}
		}
	case *dto.OpenAIResponsesRequest:
		in.uncertain = req.PreviousResponseID != "" || presentProbeJSON(req.Conversation) || presentProbeJSON(req.Prompt)
		in.scanResponsesInput(gjson.ParseBytes(req.Input))
		for _, tool := range req.GetToolsMap() {
			in.tools++
			in.uncertain = in.uncertain || LiveModelProbeServerTool(common.Interface2String(tool["type"]))
		}
	case *dto.OpenAIResponsesCompactionRequest:
		in.uncertain = req.PreviousResponseID != ""
		in.scanResponsesInput(gjson.ParseBytes(req.Input))
		for _, tool := range (&dto.OpenAIResponsesRequest{Tools: req.Tools}).GetToolsMap() {
			if LiveModelProbeServerTool(common.Interface2String(tool["type"])) {
				in.uncertain = true
				break
			}
		}
	case *dto.ClaudeRequest:
		in.uncertain = presentProbeJSON(req.McpServers) || presentProbeJSON(req.Container)
		if tools, ok := req.Tools.([]any); ok {
			for _, item := range tools {
				if tool, ok := item.(map[string]any); ok && LiveModelProbeServerTool(common.Interface2String(tool["type"])) {
					in.uncertain = true
				}
			}
		}
		var checkBlock func(part dto.ClaudeMediaMessage)
		checkBlock = func(part dto.ClaudeMediaMessage) {
			in.media = in.media || probeMediaType(part.Type)
			if part.Type == "tool_result" && !part.IsStringContent() {
				for _, sub := range part.ParseMediaContent() {
					// Tool results may contain files or images as content blocks.
					in.media = in.media || probeMediaType(sub.Type)
				}
			}
		}
		if req.System != nil && !req.IsStringSystem() {
			for _, part := range req.ParseSystem() {
				checkBlock(part)
			}
		}
		for _, msg := range req.Messages {
			if !msg.IsStringContent() {
				parts, _ := msg.ParseContent()
				for _, part := range parts {
					checkBlock(part)
				}
			}
		}
	case *dto.GeminiChatRequest:
		in.uncertain = req.CachedContent != ""
		addContent := func(content *dto.GeminiChatContent, system bool) {
			in.messages++
			if content.Role != "" {
				in.texts = append(in.texts, content.Role)
			}
			for _, part := range content.Parts {
				if system && part.Text != "" {
					in.texts = append(in.texts, part.Text)
				}
				in.media = in.media || part.InlineData != nil || part.FileData != nil || len(part.VideoMetadata) > 0
				if part.FunctionCall != nil {
					in.addJSON(part.FunctionCall)
				}
				if part.FunctionResponse != nil {
					in.addJSON(part.FunctionResponse)
				}
				in.uncertain = in.uncertain || part.ExecutableCode != nil || part.CodeExecutionResult != nil
			}
		}
		if req.SystemInstructions != nil {
			addContent(req.SystemInstructions, true)
		}
		for i := range req.Contents {
			addContent(&req.Contents[i], false)
		}
		for _, tool := range req.GetTools() {
			if tool.GoogleSearch != nil || tool.GoogleSearchRetrieval != nil || tool.CodeExecution != nil || tool.URLContext != nil || tool.FunctionDeclarations == nil {
				in.uncertain = true
			}
			if tool.FunctionDeclarations != nil {
				in.addJSON(tool.FunctionDeclarations)
				in.tools++
			}
		}
		in.addJSON(req.GenerationConfig.ResponseSchema)
		in.addRaw(req.GenerationConfig.ResponseJsonSchema)
	}
	return in
}

func (in *liveProbeRequestInput) scanResponsesInput(input gjson.Result) {
	if !input.IsArray() {
		return // string input is covered by GetTokenCountMeta
	}
	input.ForEach(func(_, item gjson.Result) bool {
		kind := item.Get("type").Str
		if probeMediaType(kind) {
			in.media = true
		}
		role := item.Get("role").Str
		if role != "" {
			in.messages++
			in.texts = append(in.texts, role)
		}
		encryptedContext := (kind == "reasoning" || kind == "compaction") && item.Get("encrypted_content").Exists()
		if kind == "item_reference" || encryptedContext || LiveModelProbeServerTool(kind) {
			in.uncertain = true
		}
		if kind == "function_call" || kind == "function_call_output" || kind == "custom_tool_call" || kind == "custom_tool_call_output" {
			in.texts = append(in.texts, item.Raw)
		}
		assistantMessage := role == "assistant" && (kind == "message" || kind == "")
		item.Get("content").ForEach(func(_, part gjson.Result) bool {
			partKind := part.Get("type").Str
			in.media = in.media || probeMediaType(partKind)
			// The base metadata already covers input_text and string content.
			// An assistant's earlier output_text is also explicit input now.
			if assistantMessage && partKind == "output_text" {
				if text := part.Get("text").Str; text != "" {
					in.texts = append(in.texts, text)
				}
			}
			return true // media in another part doesn't hide later text
		})
		return true
	})
}

func probeMediaType(kind string) bool {
	switch kind {
	case "image", "image_url", "input_image", "audio", "input_audio", "video", "video_url", "input_video", "document", "file", "input_file":
		return true
	}
	return false
}

func presentProbeJSON(raw json.RawMessage) bool {
	return gjson.ParseBytes(raw).Exists() && string(raw) != "null"
}

// ProtectLiveModelProbeMappedSearch adds model-derived uncertainty only to the
// selected attempt. The shared input estimate must not depend on its route.
func ProtectLiveModelProbeMappedSearch(info *relaycommon.RelayInfo) {
	if info.LiveModelProbe == nil || info.LiveModelProbe.Uncertain {
		return
	}
	model := info.UpstreamModelName
	var defaultSearch bool
	switch info.Request.(type) {
	case *dto.GeneralOpenAIRequest:
		defaultSearch = strings.Contains(model, "search-preview") || liveProbeSonarSearchModel(model)
	case *dto.OpenAIResponsesRequest:
		defaultSearch = liveProbeSonarSearchModel(model)
	}
	if defaultSearch {
		ProtectLiveModelProbeInput(info)
	}
}

// Sonar can inject search context without a request flag or usage marker.
// Match known search model IDs, not every Perplexity model or "sonar" substring.
func liveProbeSonarSearchModel(model string) bool {
	switch strings.TrimPrefix(strings.ToLower(model), "perplexity/") {
	case "sonar", "sonar-pro", "sonar-reasoning", "sonar-reasoning-pro", "sonar-deep-research",
		"llama-3-sonar-small-32k-online", "llama-3-sonar-large-32k-online":
		return true
	default:
		return false
	}
}

func requestedSearch(raw json.RawMessage) bool {
	if !presentProbeJSON(raw) {
		return false
	}
	value := gjson.ParseBytes(raw)
	return value.Type != gjson.False && value.Str != "off" && value.Get("mode").Str != "off"
}

func countPretokenizedPrompt(value any) int {
	switch list := value.(type) {
	case []int:
		return len(list)
	case []any:
		count := 0
		for _, token := range list {
			switch token.(type) {
			case float64, int, json.Number:
				count++
			case []any, []int:
				count += countPretokenizedPrompt(token)
			}
		}
		return count
	}
	return 0
}
