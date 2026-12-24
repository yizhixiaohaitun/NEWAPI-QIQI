package openai

import (
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Keep ordinary content frames byte-for-byte, including GA tool choice objects,
// null turn detection and image URLs. Only map a model if one was supplied.
func gaClientEvent(data []byte, info *relaycommon.RelayInfo) ([]byte, bool) {
	if !gjson.ValidBytes(data) {
		return nil, false
	}
	e := gjson.ParseBytes(data)
	var config gjson.Result
	switch e.Get("type").String() {
	case "session.update":
		config = e.Get("session")
		if typ := config.Get("type"); typ.Exists() && typ.String() != "realtime" {
			return nil, false
		}
	case "response.create":
		config = e.Get("response")
		if config.Get("model").Exists() {
			return nil, false
		}
	case "", "transcription_session.update":
		return nil, false
	default:
		return data, true
	}
	if !uniqueConfig(e, 0) {
		return nil, false
	}
	if limit := config.Get("max_output_tokens"); limit.Exists() && !helper.ValidRealtimeMaxTokens(limit.Raw) {
		return nil, false
	}
	if model := config.Get("model"); model.Exists() {
		if model.Type != gjson.String || model.String() != info.OriginModelName {
			return nil, false
		}
		if info.IsModelMapped {
			b, err := sjson.SetBytes(data, "session.model", info.UpstreamModelName)
			return b, err == nil
		}
	}
	return data, true
}

// Both read pumps are bounded and have no access to gin, the ledger or the
// other socket. A single event loop owns all writes and all accounting.
func RelayRealtimeGA(c *gin.Context, info *relaycommon.RelayInfo) {
	client, up := info.ClientWs, info.TargetWs
	var usage dto.RealtimeUsage
	defer func() {
		if usage.TotalTokens > 0 {
			service.PostWssConsumeQuota(c, info, info.OriginModelName, &usage, "OpenAI Realtime GA")
		} else if info.Billing != nil {
			info.Billing.Refund(c)
		}
	}()
	if client == nil || up == nil {
		return
	}
	type frame struct {
		client bool
		data   []byte
		err    error
	}
	frames := make(chan frame)
	stop := make(chan struct{})
	var readers sync.WaitGroup
	read := func(ws *websocket.Conn, fromClient bool) {
		defer readers.Done()
		ws.SetReadLimit(24 << 20) // accommodates the documented 15 MiB audio append, base64 encoded
		for {
			kind, b, err := ws.ReadMessage()
			if kind != websocket.TextMessage {
				b = nil
			}
			select {
			case frames <- frame{fromClient, b, err}:
			case <-stop:
				return
			}
			if err != nil {
				return
			}
		}
	}
	readers.Add(2)
	go read(client, true)
	go read(up, false)
	defer func() {
		close(stop)
		for _, ws := range []*websocket.Conn{client, up} {
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
			_ = ws.Close() // interrupt ReadMessage even if the peer ignores Close
		}
		readers.Wait()
	}()
	reject := func(code, message string) {
		_ = sttEvent{"type": "error", "event_id": "evt_" + common.GetUUID(), "error": sttEvent{"type": code, "code": code, "message": message}}.write(client)
	}
	seen := make(map[string]bool)
	active := make(map[string]bool)
	// A response.create is billable work before response.created arrives. Keep
	// its event ID until a response begins, completes, or returns an error.
	var pending []string
	removePending := func(id string) bool {
		for i, pendingID := range pending {
			if id == "" || (pendingID != "" && pendingID == id) {
				pending = append(pending[:i], pending[i+1:]...)
				return true
			}
		}
		return false
	}
	var draining <-chan time.Time
	// Request cancellation must not spin while waiting for a final receipt.
	canceled := c.Request.Context().Done()
	disconnect := func() bool {
		if len(active) == 0 && len(pending) == 0 {
			return false
		}
		canceled = nil
		draining = time.After(2 * time.Second)
		for id := range active {
			if (sttEvent{"type": "response.cancel", "response_id": id}).write(up) != nil {
				return false
			}
		}
		// The upstream may be creating a response whose ID was not delivered
		// yet. Cancel the current response without guessing its future ID.
		if len(pending) > 0 && len(active) == 0 {
			if (sttEvent{"type": "response.cancel"}).write(up) != nil {
				return false
			}
		}
		return true
	}
	for {
		select {
		case <-canceled:
			if !disconnect() {
				return
			}
		case <-draining:
			return
		case f := <-frames:
			if f.client {
				if draining != nil {
					continue
				}
				if f.err != nil {
					if disconnect() {
						continue
					}
					return
				}
				b, ok := gaClientEvent(f.data, info)
				if !ok {
					reject("invalid_request_error", "Invalid Realtime event, model or max_output_tokens.")
					return
				}
				_ = up.SetWriteDeadline(time.Now().Add(10 * time.Second))
				if up.WriteMessage(websocket.TextMessage, b) != nil {
					return
				}
				if gjson.GetBytes(b, "type").String() == "response.create" {
					pending = append(pending, gjson.GetBytes(b, "event_id").String())
				}
				continue
			}
			if f.err != nil {
				return
			}
			if !gjson.ValidBytes(f.data) {
				reject("server_error", "Invalid Realtime event from provider.")
				return
			}
			event := gjson.ParseBytes(f.data)
			switch event.Get("type").String() {
			case "session.created", "session.updated":
				if info.IsModelMapped && event.Get("session.model").Exists() {
					f.data, _ = sjson.SetBytes(f.data, "session.model", info.OriginModelName)
				}
			case "response.created":
				if id := event.Get("response.id").String(); id != "" {
					active[id] = true
				} else {
					reject("server_error", "Realtime response.created is missing response.id.")
					return
				}
				removePending("")
				if draining != nil {
					if (sttEvent{"type": "response.cancel", "response_id": event.Get("response.id").String()}).write(up) != nil {
						return
					}
				}
			case "error":
				if id := event.Get("error.event_id").String(); id != "" {
					removePending(id)
				}
				if draining != nil && len(active) == 0 && len(pending) == 0 {
					return
				}
			case dto.RealtimeEventTypeResponseDone:
				responseID := event.Get("response.id").String()
				if !active[responseID] {
					removePending("")
				}
				delete(active, responseID)
				if !recordGAUsage(event, seen, &usage) {
					reject("server_error", "Invalid Realtime usage receipt.")
					return
				}
				// Keep the full receipt even if the hold cannot be extended. Final
				// settlement is capped at the successful hold and audits the rest.
				if usage.TotalTokens > 0 && service.ReserveRealtimeGA(info, &usage) != nil {
					reject("insufficient_quota", "Unable to reserve further Realtime usage.")
					return
				}
			}
			if draining != nil {
				if len(active) == 0 && len(pending) == 0 {
					return
				}
				continue
			}
			_ = client.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if helper.WssPublicString(c, client, string(f.data)) != nil && !disconnect() {
				return
			}
		}
	}
}
