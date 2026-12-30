package controller

import (
	"bytes"
	"encoding/json"
	"slices"

	"github.com/QuantumNous/new-api/common"
)

// Live usage receipts meter audio seconds only. Video is allowed but does not
// add a separate charge, so only the media types supported by this transport
// are accepted.
func liveMediaSupported(sdp []byte) bool {
	for line := range bytes.Lines(sdp) {
		if !bytes.HasPrefix(line, []byte("m=")) {
			continue
		}
		media := bytes.Fields(line[2:])
		if len(media) == 0 {
			return false
		}
		switch string(media[0]) {
		case "audio", "video", "application":
		default:
			return false
		}
	}
	return true
}

// Paid Responses/Decisions do not belong to the voice receipt. Restrict the
// untrusted data channel at session creation, including later session.update.
// Preserve stricter caller permissions and all server event selectors.
func restrictMeteredLiveSession(session rtcSession) bool {
	var delegation *struct {
		Type string `json:"type"`
	}
	var triggers []json.RawMessage
	if raw := session["delegation"]; raw != nil && (common.Unmarshal(raw, &delegation) != nil || (delegation != nil && delegation.Type != "client")) {
		return false
	}
	if raw := session["triggers"]; raw != nil && (common.Unmarshal(raw, &triggers) != nil || len(triggers) != 0) {
		return false
	}
	client, channel := rtcSession{}, rtcSession{}
	if raw := session["client"]; raw != nil && (common.Unmarshal(raw, &client) != nil || client == nil) {
		return false
	}
	if raw := client["data_channel"]; raw != nil && (common.Unmarshal(raw, &channel) != nil || channel == nil) {
		return false
	}
	allowed := []string{"session.close", "session.input_audio.mute", "session.input_audio.unmute", "session.instructions.append", "session.thinking.append", "session.commentary.append"}
	if raw := channel["allowed_client_events"]; raw != nil && string(raw) != `"all"` {
		var events []string
		if common.Unmarshal(raw, &events) != nil || events == nil {
			return false
		}
		for _, event := range events {
			if !slices.Contains(allowed, event) {
				return false
			}
		}
		allowed = events
	}
	channel["allowed_client_events"], _ = common.Marshal(allowed)
	client["data_channel"], _ = common.Marshal(channel)
	session["client"], _ = common.Marshal(client)
	return true
}
