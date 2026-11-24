package claude

import (
	"crypto/sha256"
	"encoding/json"
	"math/big"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// claudePublicMessageAlias changes only the recognized Bedrock-style message ID.
// It is a stable gateway-issued ID, not an Anthropic diagnostic reference.
func claudePublicMessageAlias(id string) string {
	suffix, ok := strings.CutPrefix(id, "msg_bdrk_")
	if !ok || suffix == "" {
		return id
	}
	for _, c := range suffix {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return id
		}
	}
	digest := sha256.Sum256([]byte("claude-message-format/v1:" + id))
	encoded := new(big.Int).SetBytes(digest[:16]).Text(62)
	return "msg_01" + strings.Repeat("0", 22-len(encoded)) + encoded
}

// adaptClaudeMessageFormat touches only a complete Messages object, at the root
// of a successful JSON response or inside a message_start event. All other SSE
// frames and all existing values outside this small public schema stay intact.
func adaptClaudeMessageFormat(data string, streamStart bool) string {
	var envelope map[string]json.RawMessage
	if common.UnmarshalJsonStr(data, &envelope) != nil || envelope == nil {
		return data
	}
	message := envelope
	if streamStart {
		message = nil
		if common.JsonRawMessageToString(envelope["type"]) != "message_start" || common.Unmarshal(envelope["message"], &message) != nil {
			return data
		}
	}
	if common.JsonRawMessageToString(message["type"]) != "message" || common.JsonRawMessageToString(message["role"]) != "assistant" {
		return data
	}

	changed := false
	const null = `null`
	if diagnostics, exists := message["diagnostics"]; !exists {
		message["diagnostics"] = json.RawMessage(null)
		changed = true
	} else if common.GetJsonType(diagnostics) != "null" {
		// A live diagnostics result belongs to its original upstream ID.
		return data
	}
	if common.GetJsonType(message["id"]) == "string" {
		id := common.JsonRawMessageToString(message["id"])
		if alias := claudePublicMessageAlias(id); alias != id {
			message["id"], _ = common.Marshal(alias)
			changed = true
		}
	}
	// Do not infer data residency or generation speed from a message ID. Existing
	// values (including explicit nulls) win; absence only receives a null placeholder.
	var usage map[string]json.RawMessage
	if common.Unmarshal(message["usage"], &usage) == nil && usage != nil {
		usageChanged := false
		for _, field := range []string{"inference_geo", "speed"} {
			if _, exists := usage[field]; !exists {
				usage[field] = json.RawMessage(null)
				usageChanged = true
			}
		}
		if usageChanged {
			message["usage"], _ = common.Marshal(usage)
			changed = true
		}
	}
	// Match the sampled JSON response's omitted empty array. SSE safety fields
	// can delimit a meaningful stream frame even when empty, so retain them all.
	if !streamStart && common.GetJsonType(message["safeguard_results"]) == "array" {
		var results []json.RawMessage
		if common.Unmarshal(message["safeguard_results"], &results) == nil && len(results) == 0 {
			delete(message, "safeguard_results")
			changed = true
		}
	}
	if !changed {
		return data
	}
	if streamStart {
		encoded, err := common.Marshal(message)
		if err != nil {
			return data
		}
		envelope["message"] = encoded
	}
	encoded, err := common.Marshal(envelope)
	if err != nil {
		return data
	}
	return string(encoded)
}
