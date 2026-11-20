package relay

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// The controller can re-enter ClaudeHelper for another key on the same channel.
// Keep the compatibility retry budget on the whole inbound request, not the
// helper invocation. Different channels retain their own single attempt.
func claimClaudeSignatureRetry(c *gin.Context, channelID int) bool {
	const key = "claude_signature_retry_channels"
	var channels map[int]bool
	if value, ok := c.Get(key); ok {
		channels, _ = value.(map[int]bool)
	}
	if channels == nil {
		channels = make(map[int]bool)
		c.Set(key, channels)
	}
	if channels[channelID] {
		return false
	}
	channels[channelID] = true
	return true
}

// Only the explicit upstream signature-rejection message enables recovery.
// The status may be 400, 429, 500, or a 500 produced while normalizing a
// streamed error event; ordinary errors with the same status never qualify.
// This identifies a rejection message, not whether a signature is valid.
func isClaudeThinkingSignatureRejection(err *types.NewAPIError) bool {
	return err != nil && strings.Contains(err.Error(), "Invalid `signature` in `thinking` block")
}

// countClaudeUnsignedThinking diagnoses missing signatures without recording
// opaque thinking text or signature bytes. It does not validate signatures.
func countClaudeUnsignedThinking(messages []dto.ClaudeMessage) int {
	count := 0
	for i := range messages {
		message := &messages[i]
		if message.Role != "assistant" || message.IsStringContent() {
			continue
		}
		blocks, err := message.ParseContent()
		if err != nil {
			continue
		}
		for _, block := range blocks {
			if block.Type == "thinking" && block.Thinking != nil && *block.Thinking != "" && block.Signature == "" {
				count++
			}
		}
	}
	return count
}

// prepareClaudeSignatureRecovery keeps normal requests untouched. After an
// explicit rejection it prefers continuity over retaining unusable reasoning:
// for a fully paired client-tool continuation, remove ALL assistant thinking,
// not just early steps that could invalidate the retained prefix-bound blocks.
// This is a lossy best-effort fallback, NOT an upstream-supported equivalence;
// thinking configuration is retained and the upstream may still reject it.
func prepareClaudeSignatureRecovery(body []byte) ([]byte, bool, bool) {
	var request map[string]json.RawMessage
	if common.Unmarshal(body, &request) != nil || request == nil {
		return body, false, false
	}
	var messages []json.RawMessage
	if common.Unmarshal(request["messages"], &messages) != nil {
		return body, false, false
	}
	cutoff := -1
	for i := len(messages) - 1; i >= 0; i-- {
		var msg struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if common.Unmarshal(messages[i], &msg) != nil {
			return body, false, false
		}
		switch msg.Role {
		case "assistant", "system":
			// Preserve system messages in place. They do not establish a user
			// boundary and must not block completed-turn history recovery.
		case "user":
			genuine, known := claudeSignatureUserBoundary(msg.Content, true)
			if !known {
				return body, false, false
			}
			if genuine {
				cutoff = i
			}
		default:
			return body, false, false
		}
		if cutoff >= 0 {
			break
		}
	}
	if cutoff < 0 {
		return body, false, false
	}
	// With no active thinking, preserve the existing completed-turn policy.
	activeThinking := false
	hasSystem, hasContinuation := false, false
	for _, raw := range messages[cutoff+1:] {
		var msg struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if common.Unmarshal(raw, &msg) != nil {
			return body, false, false
		}
		if msg.Role == "system" {
			hasSystem = true
			continue
		}
		hasContinuation = true
		if msg.Role != "assistant" {
			continue
		}
		var blocks []struct {
			Type string `json:"type"`
		}
		if common.Unmarshal(msg.Content, &blocks) != nil {
			return body, false, false
		}
		for _, block := range blocks {
			if block.Type == "thinking" || block.Type == "redacted_thinking" {
				activeThinking = true
			}
		}
	}
	// Without active thinking keep the historical policy strict. With active
	// thinking, the full tool-pair validator below also checks opaque system
	// messages and mixed tool-result/text continuations before any deletion.
	if !activeThinking && hasSystem && hasContinuation {
		return body, false, false
	}
	if !activeThinking {
		out, changed := stripHistoricalClaudeThinking(body)
		return out, changed, false
	}
	if !pairedClaudeToolContinuation(messages[cutoff+1:]) {
		return body, false, false
	}
	changed := false
	for i, raw := range messages {
		var msg map[string]json.RawMessage
		if common.Unmarshal(raw, &msg) != nil {
			return body, false, false
		}
		var role string
		if common.Unmarshal(msg["role"], &role) != nil {
			return body, false, false
		}
		if role != "assistant" {
			continue
		}
		var blocks []json.RawMessage
		if common.Unmarshal(msg["content"], &blocks) != nil {
			// A completed assistant reply may use the string shorthand. It has
			// no signed blocks and must stay unchanged, not block recovery.
			var text string
			if common.Unmarshal(msg["content"], &text) == nil {
				continue
			}
			return body, false, false
		}
		kept := make([]json.RawMessage, 0, len(blocks))
		for _, rawBlock := range blocks {
			var block struct {
				Type string `json:"type"`
			}
			if common.Unmarshal(rawBlock, &block) != nil {
				return body, false, false
			}
			if block.Type != "thinking" && block.Type != "redacted_thinking" {
				kept = append(kept, rawBlock)
			}
		}
		// Never invent text, drop a message, or leave a signed block behind after
		// changing its prefix. Abort the entire recovery if any message empties.
		if len(kept) == 0 {
			return body, false, false
		}
		if len(kept) == len(blocks) {
			continue
		}
		var err error
		msg["content"], err = common.Marshal(kept)
		if err != nil {
			return body, false, false
		}
		messages[i], err = common.Marshal(msg)
		if err != nil {
			return body, false, false
		}
		changed = true
	}
	if !changed {
		return body, false, false
	}
	var err error
	request["messages"], err = common.Marshal(messages)
	if err != nil {
		return body, false, false
	}
	out, err := common.Marshal(request)
	if err != nil {
		return body, false, false
	}
	return out, true, true
}

// Only known, fully paired client tools are supported. Text alongside results
// and text-only system messages stay opaque and in place, not new user turns.
// Reject server tools, duplicate IDs, unpaired results and assistant prefill.
func pairedClaudeToolContinuation(messages []json.RawMessage) bool {
	pending, seen := map[string]bool{}, map[string]bool{}
	lastRole := ""
	for _, raw := range messages {
		var envelope struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		}
		if common.Unmarshal(raw, &envelope) != nil {
			return false
		}
		if envelope.Role == "system" {
			var text string
			if common.GetJsonType(envelope.Content) == "string" && common.Unmarshal(envelope.Content, &text) == nil {
				continue
			}
			var blocks []struct {
				Type string  `json:"type"`
				Text *string `json:"text"`
			}
			if common.Unmarshal(envelope.Content, &blocks) != nil || len(blocks) == 0 {
				return false
			}
			for _, block := range blocks {
				if block.Type != "text" || block.Text == nil {
					return false
				}
			}
			continue
		}
		var msg struct {
			Role    string `json:"role"`
			Content []struct {
				Type      string  `json:"type"`
				ID        string  `json:"id"`
				ToolUseID string  `json:"tool_use_id"`
				Text      *string `json:"text"`
			} `json:"content"`
		}
		if common.Unmarshal(raw, &msg) != nil || len(msg.Content) == 0 {
			return false
		}
		if msg.Role == "assistant" && lastRole == "user" && len(pending) != 0 {
			return false
		}
		hasResult, hasText := false, false
		for _, block := range msg.Content {
			switch msg.Role {
			case "assistant":
				switch block.Type {
				case "text", "thinking", "redacted_thinking":
				case "tool_use":
					if block.ID == "" || seen[block.ID] {
						return false
					}
					pending[block.ID], seen[block.ID] = true, true
				default:
					return false
				}
			case "user":
				switch block.Type {
				case "tool_result":
					if hasText || !pending[block.ToolUseID] {
						return false
					}
					delete(pending, block.ToolUseID)
					hasResult = true
				case "text":
					if block.Text == nil {
						return false
					}
					hasText = true
				default:
					return false
				}
			default:
				return false
			}
		}
		if msg.Role == "user" && !hasResult {
			return false
		}
		lastRole = msg.Role
	}
	return lastRole == "user" && len(pending) == 0 && len(seen) > 0
}
