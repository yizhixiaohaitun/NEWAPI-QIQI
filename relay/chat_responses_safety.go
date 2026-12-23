package relay

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/gin-gonic/gin"
)

// Only automatically bridge requests whose complete wire representation is known
// to survive the conversion. Unknown fields and channel overrides keep the chat path.
func safeChatResponsesBridge(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if !headerOnlyOverrides(info.ParamOverride) || info.ChannelSetting.SystemPrompt != "" {
		return false
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return false
	}
	body, err := storage.Bytes()
	if err != nil {
		return false
	}
	var req map[string]json.RawMessage
	if common.Unmarshal(body, &req) != nil {
		return false
	}
	allowed := map[string]bool{"prompt_cache_key": true, "model": true, "messages": true, "stream": true, "stream_options": true, "temperature": true, "top_p": true, "max_tokens": true, "max_completion_tokens": true}
	policy := model_setting.GetGlobalSettings().AutoChatToolsToResponsesPolicy
	// Capability is opt-in per upstream, not implied by the OpenAI channel type.
	toolMode := !policy.AllChannels && len(policy.ChannelTypes) == 0 && service.ShouldChatCompletionsUseResponsesPolicy(policy, info.ChannelId, info.ChannelType, info.OriginModelName)
	if raw, ok := req["tools"]; toolMode && ok {
		if !safeFunctionList(raw, false) {
			return false
		}
		if choice, ok := req["tool_choice"]; ok && !safeFunctionChoice(choice) {
			return false
		}
		allowed["tools"] = true
		allowed["tool_choice"] = true
		allowed["parallel_tool_calls"] = true
	}
	for k := range req {
		if !allowed[k] {
			return false
		}
	}
	if _, a := req["max_tokens"]; a {
		if _, b := req["max_completion_tokens"]; b {
			return false
		}
	}
	if raw, ok := req["stream_options"]; ok && string(raw) != "null" {
		var opts map[string]json.RawMessage
		if common.Unmarshal(raw, &opts) != nil {
			return false
		}
		for k := range opts {
			if k != "include_usage" {
				return false
			}
		}
	}
	var messages []map[string]json.RawMessage
	if common.Unmarshal(req["messages"], &messages) != nil || len(messages) == 0 {
		return false
	}
	for i, msg := range messages {
		if toolMode && string(msg["role"]) == `"tool"` {
			if !onlyFields(msg, "role", "content", "tool_call_id") || !cleanFunctionField(msg["tool_call_id"]) || common.GetJsonType(msg["content"]) != "string" {
				return false
			}
			continue
		}
		if calls, ok := msg["tool_calls"]; toolMode && ok {
			if string(msg["role"]) != `"assistant"` || !onlyFields(msg, "role", "content", "tool_calls") || !safeFunctionList(calls, true) {
				return false
			}
			if v, ok := msg["content"]; ok && string(v) != "null" && common.GetJsonType(v) != "string" {
				return false
			}
			continue
		}
		for k := range msg {
			if k != "role" && k != "content" {
				return false
			}
		}
		var role, content string
		if common.Unmarshal(msg["role"], &role) != nil || (role != "user" && role != "assistant" && !(role == "system" && i == 0)) || common.Unmarshal(msg["content"], &content) != nil || string(msg["content"]) == "null" {
			return false
		}
		if role == "system" && (content == "" || strings.TrimSpace(content) != content) {
			return false
		}
	}
	return true
}

// Header-only passthrough templates cannot change the request body.
func headerOnlyOverrides(overrides map[string]interface{}) bool {
	if len(overrides) == 0 {
		return true
	}
	if len(overrides) != 1 {
		return false
	}
	raw, ok := overrides["operations"]
	if !ok {
		return false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return false
	}
	var ops []map[string]json.RawMessage
	if json.Unmarshal(b, &ops) != nil || len(ops) == 0 {
		return false
	}
	for _, op := range ops {
		var mode string
		if json.Unmarshal(op["mode"], &mode) != nil || mode != "pass_headers" {
			return false
		}
	}
	return true
}

func onlyFields(obj map[string]json.RawMessage, keys ...string) bool {
	for key := range obj {
		if !slices.Contains(keys, key) {
			return false
		}
	}
	return true
}

func cleanFunctionField(raw json.RawMessage) bool {
	var value string
	return common.Unmarshal(raw, &value) == nil && value != "" && strings.TrimSpace(value) == value
}

func safeFunctionChoice(raw json.RawMessage) bool {
	switch string(raw) {
	case `"auto"`, `"none"`, `"required"`:
		return true
	}
	var obj, fn map[string]json.RawMessage
	return common.Unmarshal(raw, &obj) == nil && onlyFields(obj, "type", "function") && string(obj["type"]) == `"function"` && common.Unmarshal(obj["function"], &fn) == nil && onlyFields(fn, "name") && cleanFunctionField(fn["name"])
}

func safeFunctionList(raw json.RawMessage, history bool) bool {
	var items []map[string]json.RawMessage
	if common.Unmarshal(raw, &items) != nil || len(items) == 0 {
		return false
	}
	for _, item := range items {
		var fn map[string]json.RawMessage
		if string(item["type"]) != `"function"` || common.Unmarshal(item["function"], &fn) != nil || !cleanFunctionField(fn["name"]) {
			return false
		}
		if history {
			if !onlyFields(item, "type", "id", "function") || !cleanFunctionField(item["id"]) || !onlyFields(fn, "name", "arguments") || common.GetJsonType(fn["arguments"]) != "string" {
				return false
			}
		} else if !onlyFields(item, "type", "function") || !onlyFields(fn, "name", "description", "parameters", "strict") {
			return false
		}
	}
	return true
}
