package common

import (
	"bytes"
	"encoding/json"
	"strings"

	rootcommon "github.com/QuantumNous/new-api/common"
)

func RemoveMissingResponsesReasoningItems(data []byte, itemID string) ([]byte, int, error) {
	itemID = strings.TrimSpace(itemID)
	if len(data) == 0 || itemID == "" {
		return data, 0, nil
	}

	var payload map[string]any
	if err := rootcommon.Unmarshal(data, &payload); err != nil {
		return data, 0, err
	}
	input, ok := payload["input"].([]any)
	if !ok || len(input) == 0 {
		return data, 0, nil
	}

	reportedItemFound := false
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if ok && isEmptyMissingResponsesReasoningItem(item, itemID) {
			reportedItemFound = true
			break
		}
	}
	if !reportedItemFound {
		return data, 0, nil
	}

	filtered := make([]any, 0, len(input))
	removed := 0
	for _, rawItem := range input {
		item, ok := rawItem.(map[string]any)
		if ok && isEmptyResponsesReasoningReference(item) {
			removed++
			continue
		}
		filtered = append(filtered, rawItem)
	}
	payload["input"] = filtered
	normalized, err := rootcommon.Marshal(payload)
	if err != nil {
		return data, 0, err
	}
	return normalized, removed, nil
}

// RemoveUndecryptableResponsesReasoningItems drops only reasoning items that carry
// encrypted state. User messages, tool calls, and plaintext reasoning are preserved.
func RemoveUndecryptableResponsesReasoningItems(data []byte) ([]byte, int, error) {
	return removeEncryptedResponsesReasoningItems(data, false)
}

// RemoveForeignResponsesReasoningItems only downgrades inline history: a
// state-dependent request must keep its original resource and context.
func RemoveForeignResponsesReasoningItems(data []byte) ([]byte, int, error) {
	return removeEncryptedResponsesReasoningItems(data, true)
}

func removeEncryptedResponsesReasoningItems(data []byte, requireInlineHistory bool) ([]byte, int, error) {
	if len(data) == 0 {
		return data, 0, nil
	}

	var payload map[string]json.RawMessage
	if err := rootcommon.Unmarshal(data, &payload); err != nil {
		return data, 0, err
	}
	if requireInlineHistory {
		for _, field := range []string{"previous_response_id", "conversation"} {
			value := bytes.TrimSpace(payload[field])
			if len(value) != 0 && !bytes.Equal(value, []byte(`null`)) && !bytes.Equal(value, []byte(`""`)) {
				return data, 0, nil
			}
		}
	}
	var input []json.RawMessage
	if rootcommon.Unmarshal(payload["input"], &input) != nil || len(input) == 0 {
		return data, 0, nil
	}

	filtered := make([]json.RawMessage, 0, len(input))
	removed := 0
	hasUserInput := false
	for _, rawItem := range input {
		var item map[string]any
		if rootcommon.Unmarshal(rawItem, &item) == nil && item != nil {
			if isEncryptedResponsesReasoningItem(item) {
				removed++
				continue
			}
			if requireInlineHistory {
				itemType := strings.ToLower(strings.TrimSpace(rootcommon.Interface2String(item["type"])))
				switch itemType {
				case "item_reference", "compaction", "compaction_summary":
					return data, 0, nil
				case "reasoning":
					if isEmptyResponsesReasoningReference(item) {
						return data, 0, nil
					}
				case "", "message":
					hasUserInput = hasUserInput || (item["role"] == "user" && !isEmptyResponsesReasoningValue(item["content"]))
				}
			}
		} else if requireInlineHistory {
			return data, 0, nil
		}
		filtered = append(filtered, rawItem)
	}
	if removed == 0 || (requireInlineHistory && !hasUserInput) {
		return data, 0, nil
	}

	filteredInput, err := rootcommon.Marshal(filtered)
	if err != nil {
		return data, 0, err
	}
	payload["input"] = filteredInput
	normalized, err := rootcommon.Marshal(payload)
	if err != nil {
		return data, 0, err
	}
	return normalized, removed, nil
}

func isEncryptedResponsesReasoningItem(item map[string]any) bool {
	if !strings.EqualFold(strings.TrimSpace(rootcommon.Interface2String(item["type"])), "reasoning") {
		return false
	}
	encryptedContent, exists := item["encrypted_content"]
	return exists && strings.TrimSpace(rootcommon.Interface2String(encryptedContent)) != ""
}

func isEmptyMissingResponsesReasoningItem(item map[string]any, itemID string) bool {
	return strings.TrimSpace(rootcommon.Interface2String(item["id"])) == itemID &&
		isEmptyResponsesReasoningReference(item)
}

func isEmptyResponsesReasoningReference(item map[string]any) bool {
	if !strings.EqualFold(strings.TrimSpace(rootcommon.Interface2String(item["type"])), "reasoning") {
		return false
	}
	if !strings.HasPrefix(strings.TrimSpace(rootcommon.Interface2String(item["id"])), "rs_") {
		return false
	}
	if _, exists := item["encrypted_content"]; exists {
		return false
	}
	if !isEmptyResponsesReasoningValue(item["summary"]) || !isEmptyResponsesReasoningValue(item["content"]) {
		return false
	}

	for key, value := range item {
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "type", "id", "status", "summary", "content":
			continue
		default:
			if !isEmptyResponsesReasoningValue(value) {
				return false
			}
		}
	}
	return true
}

func isEmptyResponsesReasoningValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}
