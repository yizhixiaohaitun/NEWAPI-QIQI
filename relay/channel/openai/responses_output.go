package openai

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// A vendor heartbeat is not a Responses event. Don't drop a frame carrying
// anything else (errors, moderation, future payloads) on the strength of its name.
func isCodexKeepalive(eventType, eventName, data string) bool {
	const heartbeat = "codex.client.keepalive"
	if eventType != heartbeat && (eventType != "" || eventName != heartbeat) {
		return false
	}
	var frame map[string]json.RawMessage
	if common.UnmarshalJsonStr(data, &frame) != nil || frame == nil {
		return false
	}
	if eventType == "" && frame["type"] != nil {
		return false
	}
	return emptyResponsesMarker(frame)
}

// Only the event type and an optional unsigned sequence number are framing.
func emptyResponsesMarker(frame map[string]json.RawMessage) bool {
	for key, value := range frame {
		switch key {
		case "type":
		case "sequence_number":
			var number *uint64
			if common.Unmarshal(value, &number) != nil || number == nil {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// Only change the public Response object, never the DTO used for billing,
// affinity and retries. The request here predates channel prompt/param overrides.
func formatResponsesOutput(info *relaycommon.RelayInfo, data string, stream bool) (string, error) {
	if info == nil || info.ResponsesOutputMode == operation_setting.ResponsesOutputRaw {
		return data, nil
	}
	var envelope map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(data, &envelope); err != nil {
		return "", err
	}
	response := envelope
	if stream {
		var ok bool
		response, ok = publicUsageObject(envelope["response"])
		if !ok {
			return data, nil
		}
	}
	if response["instructions"] == nil && response["tools"] == nil && response["input"] == nil {
		return data, nil
	}
	delete(response, "input")
	request, _ := info.Request.(*dto.OpenAIResponsesRequest)
	echo := request != nil && info.ResponsesOutputMode != operation_setting.ResponsesOutputLean
	if upstream := response["instructions"]; upstream != nil {
		response["instructions"] = json.RawMessage(`null`)
		if echo && string(upstream) != "null" {
			switch common.GetJsonType(request.Instructions) {
			case "string", "array":
				response["instructions"] = request.Instructions
			}
		}
	}
	if upstream := response["tools"]; upstream != nil {
		response["tools"] = json.RawMessage(`[]`)
		if echo {
			response["tools"] = clientResponseTools(request.Tools, upstream)
		}
	}
	if stream {
		encoded, err := common.Marshal(response)
		if err != nil {
			return "", err
		}
		envelope["response"] = encoded
	}
	encoded, err := common.Marshal(envelope)
	return string(encoded), err
}

type responseTool map[string]json.RawMessage

func (tool responseTool) identity() [3]string {
	var id [3]string
	for i, key := range []string{"type", "name", "server_label"} {
		if value := tool[key]; value != nil {
			if err := common.Unmarshal(value, &id[i]); err != nil {
				return [3]string{}
			}
		}
	}
	return id
}

// Only echo tool definitions present on both sides. Don't reflect request-only
// MCP credentials or expose schema changes and tools injected by a channel.
func clientResponseTools(client, upstream json.RawMessage) json.RawMessage {
	var declared, echoed []responseTool
	if common.Unmarshal(client, &declared) != nil || len(declared) == 0 || common.Unmarshal(upstream, &echoed) != nil {
		return json.RawMessage(`[]`)
	}
	byID := make(map[[3]string][]responseTool, len(declared))
	for _, tool := range declared {
		id := tool.identity()
		if id[0] != "" {
			byID[id] = append(byID[id], tool)
		}
	}
	result := make([]responseTool, 0, len(declared))
	for _, returned := range echoed {
		id := returned.identity()
		matches := byID[id]
		if len(matches) == 0 {
			continue
		}
		tool := matches[0]
		byID[id] = matches[1:]
		for key := range tool {
			if returned[key] == nil || key == "authorization" || key == "headers" {
				delete(tool, key)
			}
		}
		if id[0] == "namespace" && tool["tools"] != nil {
			tool["tools"] = clientResponseTools(tool["tools"], returned["tools"])
		}
		result = append(result, tool)
	}
	encoded, err := common.Marshal(result)
	if err != nil {
		return json.RawMessage(`[]`)
	}
	return encoded
}
