package common

import (
	"bytes"
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/tidwall/gjson"
)

// Compare the successful override's net effect, not its configured paths.
// The inbound estimate cannot account for newly introduced prompt content or
// server-owned context, but its evidence is still useful for alerting.
func liveModelProbeOverrideChangesInput(before, after []byte, channelType int) bool {
	if bytes.Equal(before, after) {
		return false
	}
	original := liveModelProbeOverrideInput(gjson.ParseBytes(before), channelType)
	changed := liveModelProbeOverrideInput(gjson.ParseBytes(after), channelType)
	if len(original) != len(changed) {
		return true
	}
	for path, old := range original {
		next, ok := changed[path]
		if !ok {
			return true
		}
		if old != next {
			// Re-serializing identical messages or schemas may change whitespace,
			// escaping or key order. Don't weaken enforcement for that alone.
			var oldValue, nextValue any
			if common.UnmarshalUseNumber([]byte(old), &oldValue) != nil ||
				common.UnmarshalUseNumber([]byte(next), &nextValue) != nil || !reflect.DeepEqual(oldValue, nextValue) {
				return true
			}
		}
	}
	return false
}

// Use the wire fields: overrides can run on the converted body or on Chat
// JSON before the Chat-to-Responses conversion, including private adaptor DTOs.
func liveModelProbeOverrideInput(body gjson.Result, channelType int) map[string]string {
	fields := make(map[string]string)
	body.ForEach(func(key, value gjson.Result) bool {
		if value.Type == gjson.Null {
			return true
		}
		switch key.Str {
		case "messages", "prompt", "input", "instructions", "instruction", "prefix", "suffix",
			"system", "contents", "systemInstruction", "system_instruction",
			"tool_choice", "function_call", "container",
			"conversation", "previous_response_id", "cachedContent", "cached_content", "context_management", "truncation",
			"response_format", "output_format",
			// Vendor request shapes such as Tencent, Cohere, Dify, Coze and Ollama.
			"Messages", "chat_history", "message", "preamble", "documents", "connectors", "query", "inputs", "files",
			"additional_messages", "custom_variables", "conversation_id", "images", "format":
			fields[key.Str] = value.Raw
		case "tools", "functions", "mcp_servers":
			// An empty list declares no tools, just like an omitted list.
			if value.IsArray() && len(value.Raw) >= 2 && strings.TrimSpace(value.Raw[1:len(value.Raw)-1]) == "" {
				return true
			}
			fields[key.Str] = value.Raw
		case "web_search_options", "enable_search", "web_search", "search_parameters", "search_mode":
			if value.Type != gjson.False && value.Str != "off" && value.Get("mode").Str != "off" {
				fields[key.Str] = value.Raw
			}
		case "model":
			// Search can be enabled by the model name without a tool field.
			if strings.Contains(value.Str, "search-preview") ||
				channelType == constant.ChannelTypeOpenRouter && strings.HasSuffix(value.Str, ":online") {
				fields[key.Str] = value.Raw
			}
		case "plugins":
			if channelType == constant.ChannelTypeOpenRouter {
				if web := value.Get(`#(id=="web")`); web.Exists() && web.Get("enabled").Type != gjson.False {
					fields[key.Str] = web.Raw
				}
			}
		case "extra_body":
			// Gemini's OpenAI-compatible API can load cached input from this extension.
			if cache := value.Get("google.cached_content"); cache.Str != "" {
				fields["extra_body.google.cached_content"] = cache.Raw
			}
		default:
			// Only the input-bearing parts of mixed configuration objects.
			// E.g. Gemini response schemas count, generationConfig.temperature doesn't.
			var inputPaths []string
			switch key.Str {
			case "generationConfig", "generation_config":
				inputPaths = []string{"responseSchema", "responseJsonSchema", "response_schema", "response_json_schema"}
			case "text", "output_config":
				inputPaths = []string{"format"}
			}
			for _, path := range inputPaths {
				if part := value.Get(path); part.Type != gjson.Null {
					fields[key.Str+"."+path] = part.Raw
				}
			}
		}
		return true
	})
	return fields
}
