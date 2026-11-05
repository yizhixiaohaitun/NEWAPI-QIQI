package openai

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
)

// responsesPartialFunctionCalls tracks only complete identities of not-yet-sent
// function calls. Their argument fragments cannot be executed as a tool call
// until the corresponding done event, so the retry writer can hold them.
// Unknown or mismatched events retain the conservative commit boundary.
type responsesPartialFunctionCalls map[string]int

func (pending responsesPartialFunctionCalls) bufferEvent(data string) bool {
	var raw map[string]json.RawMessage
	if common.UnmarshalJsonStr(data, &raw) != nil {
		return false
	}
	var eventType string
	_ = common.Unmarshal(raw["type"], &eventType)
	switch eventType {
	case "response.output_item.added":
		var item struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Arguments string `json:"arguments"`
		}
		var index *int
		if common.Unmarshal(raw["item"], &item) == nil && common.Unmarshal(raw["output_index"], &index) == nil &&
			item.Type == "function_call" && item.ID != "" && item.Arguments == "" && index != nil && *index >= 0 {
			pending[item.ID] = *index
		}
		// The normal classifier still decides whether the added item itself
		// contains anything that must be sent immediately.
		return false
	case "response.function_call_arguments.delta":
		if !responsesRawKeysAllowed(raw, "type", "sequence_number", "item_id", "output_index", "delta", "obfuscation") {
			return false
		}
		if value, present := raw["obfuscation"]; present {
			var padding string
			if common.Unmarshal(value, &padding) != nil {
				return false
			}
		}
		var id, delta string
		var index *int
		if common.Unmarshal(raw["item_id"], &id) != nil || common.Unmarshal(raw["output_index"], &index) != nil ||
			common.Unmarshal(raw["delta"], &delta) != nil || index == nil {
			return false
		}
		knownIndex, ok := pending[id]
		return ok && knownIndex == *index
	case "response.metadata":
		// This particular upstream emits a moderation metadata prelude after
		// its incomplete function arguments. Do not generalize to arbitrary
		// metadata events, which could include real output or tool results.
		if len(pending) == 0 || !responsesRawKeysAllowed(raw, "type", "sequence_number", "response_id", "metadata") {
			return false
		}
		var metadata map[string]json.RawMessage
		if common.Unmarshal(raw["metadata"], &metadata) != nil || len(metadata) != 1 {
			return false
		}
		var moderation map[string]json.RawMessage
		if common.Unmarshal(metadata["openai_chatgpt_moderation_metadata"], &moderation) != nil || moderation == nil ||
			!responsesRawKeysAllowed(moderation, "prompt", "generation", "tool_call", "tool_response") {
			return false
		}
		for _, key := range []string{"generation", "tool_call", "tool_response"} {
			var part map[string]json.RawMessage
			if common.Unmarshal(moderation[key], &part) != nil || part == nil || len(part) != 0 {
				return false
			}
		}
		var prompt map[string]json.RawMessage
		if common.Unmarshal(moderation["prompt"], &prompt) != nil || len(prompt) != 1 {
			return false
		}
		var omnimod map[string]json.RawMessage
		if common.Unmarshal(prompt["omnimod"], &omnimod) != nil || len(omnimod) != 2 ||
			!responsesRawKeysAllowed(omnimod, "outputs", "protection_type") {
			return false
		}
		var outputs []json.RawMessage
		var protectionType string
		return common.Unmarshal(omnimod["outputs"], &outputs) == nil && outputs != nil &&
			common.Unmarshal(omnimod["protection_type"], &protectionType) == nil && protectionType != ""
	default:
		return false
	}
}

func responsesRawKeysAllowed(raw map[string]json.RawMessage, allowed ...string) bool {
	for key := range raw {
		found := false
		for _, candidate := range allowed {
			if key == candidate {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
