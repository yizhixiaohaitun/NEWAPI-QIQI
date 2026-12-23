package openai

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/tidwall/gjson"
)

const (
	invalidTranscription = "invalid_request_error"
	upstreamFailure      = "server_error"
	transcriptPrefix     = "conversation.item.input_audio_transcription."
)

var transcriptionModel = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._+:/@-]{0,159}$`)

// The gateway session is real but initially unconfigured. It is not a claim
// that a provider has been selected or that audio can be sent yet.
type TranscriptionSession struct {
	Model         string
	StartDeadline time.Time
	client        *websocket.Conn
	id            string
	update        sttEvent
	ready         atomic.Bool
	previous      string
	retired       map[string]bool
	turn          transcriptionTurn
	total         dto.RealtimeUsage
}

func NewTranscriptionSession(client *websocket.Conn, tokenTimeout int) *TranscriptionSession {
	timeout := 8 * time.Second
	if tokenTimeout > 0 && tokenTimeout < 8 {
		timeout = time.Duration(tokenTimeout) * time.Second
	}
	return &TranscriptionSession{
		client: client, id: "sess_" + common.GetUUID(),
		StartDeadline: time.Now().Add(timeout), retired: make(map[string]bool),
	}
}

// Retain optional GA fields, explicit nulls, identifiers and numeric usage.
// Re-encode the same parsed object that was validated, never raw client JSON.
type sttEvent map[string]any

func (e sttEvent) child(key string) sttEvent {
	v, _ := e[key].(map[string]any)
	return v
}

func (e sttEvent) str(key string) string {
	v, _ := e[key].(string)
	return v
}

func (e sttEvent) only(allowed ...string) bool {
	for key := range e {
		if !slices.Contains(allowed, key) {
			return false
		}
	}
	return true
}

func (e sttEvent) write(ws *websocket.Conn) error {
	b, err := common.Marshal(e)
	if err != nil {
		return err
	}
	_ = ws.SetWriteDeadline(time.Now().Add(4 * time.Second))
	return ws.WriteMessage(websocket.TextMessage, b)
}

func (s *TranscriptionSession) Reject(code string) {
	_ = sttEvent{"type": "error", "event_id": "evt_" + common.GetUUID(), "error": sttEvent{"type": code, "code": code, "message": "Realtime transcription could not continue"}}.write(s.client)
}

// Ambiguous duplicate fields could otherwise be interpreted differently at
// the distribution and provider boundaries. Only inspect the bounded config.
func uniqueConfig(obj gjson.Result, depth int) bool {
	if depth > 12 {
		return false
	}
	if !obj.IsObject() {
		return true
	}
	seen := make(map[string]bool)
	ok := true
	obj.ForEach(func(key, v gjson.Result) bool {
		name := key.String()
		ok = !seen[name] && uniqueConfig(v, depth+1)
		seen[name] = true
		return ok
	})
	return ok
}

// Check the shape of language hints locally; the provider decides which
// ISO codes and regional variants are supported by the selected model.
var transcriptionLanguage = regexp.MustCompile(`^[a-zA-Z]{2,3}(-[a-zA-Z]{2})?$`)

func (config sttEvent) validTranscriptionOptions() bool {
	if config == nil || !config.only("model", "language", "languages", "prompt", "keywords", "delay") {
		return false
	}
	if prompt, present := config["prompt"]; present {
		if _, ok := prompt.(string); !ok {
			return false
		}
	}
	if _, singular := config["language"]; singular {
		if _, plural := config["languages"]; plural || !transcriptionLanguage.MatchString(config.str("language")) {
			return false
		}
	}
	if _, present := config["delay"]; present {
		switch config.str("delay") {
		case "minimal", "low", "medium", "high", "xhigh":
		default:
			return false
		}
	}
	for _, key := range []string{"languages", "keywords"} {
		raw, present := config[key]
		if !present {
			continue
		}
		values, ok := raw.([]any)
		if !ok {
			return false
		}
		for _, value := range values {
			text, ok := value.(string)
			if !ok || strings.TrimSpace(text) == "" || strings.ContainsAny(text, "<>\r\n") {
				return false
			}
			if key == "languages" && !transcriptionLanguage.MatchString(text) {
				return false
			}
		}
	}
	return true
}

func (e sttEvent) config() sttEvent {
	session := e.child("session")
	input := session.child("audio").child("input")
	format := input.child("format")
	if session["type"] != "transcription" || input["turn_detection"] != nil || format["type"] != "audio/pcm" || format["rate"] != json.Number("24000") {
		return nil
	}
	return input.child("transcription")
}

func (s *TranscriptionSession) Negotiate(queryModel string) string {
	s.client.SetReadLimit(64 << 10)
	_ = s.client.SetReadDeadline(s.StartDeadline)
	created := sttEvent{"type": "session.created", "event_id": "evt_" + common.GetUUID(), "session": sttEvent{"id": s.id, "type": "transcription"}}
	if created.write(s.client) != nil {
		return upstreamFailure
	}
	kind, frame, err := s.client.ReadMessage()
	if time.Now().After(s.StartDeadline) {
		return "timeout"
	}
	if err != nil || kind != websocket.TextMessage || common.UnmarshalUseNumber(frame, &s.update) != nil {
		return invalidTranscription
	}
	if s.update["type"] != "session.update" || !uniqueConfig(gjson.ParseBytes(frame), 0) {
		return invalidTranscription
	}
	// Permit only GA configuration at this boundary. A second model selector,
	// beta schema or an embedded audio payload cannot ride on the first update.
	session := s.update.child("session")
	audio := session.child("audio")
	input := audio.child("input")
	config := s.update.config()
	if !s.update.only("type", "event_id", "session") || !session.only("type", "audio", "include") || !audio.only("input") ||
		!input.only("format", "noise_reduction", "transcription", "turn_detection") || !input.child("format").only("type", "rate") ||
		!config.validTranscriptionOptions() {
		return invalidTranscription
	}
	s.Model = config.str("model")
	if !transcriptionModel.MatchString(s.Model) || strings.HasPrefix(strings.ToLower(s.Model), "sk-") || (queryModel != "" && s.Model != queryModel) {
		return "invalid_model"
	}
	// Omission is allowed, but never let a provider default turn on VAD.
	input["turn_detection"] = nil
	_ = s.client.SetReadDeadline(time.Time{})
	return ""
}

type sttFrame struct {
	fromClient bool
	data       []byte
}

// Readers never touch Gin, quota or turn state. A single loop owns all writes,
// transitions and accounting. No audio queue exists before upstream readiness.
func (s *TranscriptionSession) Relay(c *gin.Context, info *relaycommon.RelayInfo) string {
	ctx, cancel := context.WithCancelCause(info.UpstreamContext)
	defer cancel(nil)
	info.UpstreamContext = ctx
	timer := time.AfterFunc(time.Until(s.StartDeadline), func() { cancel(context.DeadlineExceeded) })
	defer timer.Stop()
	events := make(chan sttFrame)
	early := errors.New("unexpected frame before session.updated")
	read := func(ws *websocket.Conn, client bool) {
		ws.SetReadLimit(256 << 10)
		for {
			kind, data, err := ws.ReadMessage()
			if err != nil {
				cancel(err)
				return
			}
			if kind != websocket.TextMessage || (client && !s.ready.Load()) {
				cancel(early)
				return
			}
			select {
			case events <- sttFrame{client, data}:
			case <-ctx.Done():
				return
			}
		}
	}
	go read(s.client, true)
	adaptor := &Adaptor{}
	adaptor.Init(info)
	ws, err := channel.DoWssRequest(adaptor, c, info, nil)
	if err == channel.ErrRealtimeBeta {
		return "unsupported_realtime_beta"
	}
	if err != nil {
		switch context.Cause(ctx) {
		case context.DeadlineExceeded:
			return "timeout"
		case early:
			return invalidTranscription
		}
		return upstreamFailure
	}
	defer ws.Close()
	go read(ws, false)
	live := s.Model == "gpt-live-transcribe" || info.UpstreamModelName == "gpt-live-transcribe"
	var upstreamID string
	sentUpdate := false
	for {
		select {
		case <-ctx.Done():
			switch cause := context.Cause(ctx); cause {
			case early:
				return invalidTranscription
			case context.DeadlineExceeded:
				return "timeout"
			default:
				if s.previous != "" && s.turn.pcm == 0 {
					return ""
				}
				return upstreamFailure
			}
		case f := <-events:
			var event sttEvent
			if common.UnmarshalUseNumber(f.data, &event) != nil || event.str("type") == "" {
				return invalidTranscription
			}
			if f.fromClient {
				if code := s.sendAudio(info, ws, event, timer); code != "" {
					return code
				}
				continue
			}
			kind := event.str("type")
			if kind == "error" || kind == transcriptPrefix+"failed" || event["error"] != nil {
				// Do not expose provider messages, authorization hints or internal names.
				switch code := event.child("error").str("code"); code {
				case "invalid_model", "model_not_found", "rate_limit_exceeded", "insufficient_quota", invalidTranscription:
					return code
				}
				return upstreamFailure
			}
			if kind == "rate_limits.updated" {
				continue
			}
			if !sentUpdate {
				if kind != "session.created" || event.child("session")["type"] != "transcription" {
					return upstreamFailure
				}
				upstreamID = event.child("session").str("id")
				config := s.update.config()
				config["model"] = info.UpstreamModelName
				// Older clients send one language. Live only accepts the plural form.
				if language, ok := config["language"].(string); live && ok {
					config["languages"] = []string{language}
					delete(config, "language")
				}
				if s.update.write(ws) != nil {
					return upstreamFailure
				}
				sentUpdate = true
				continue // consume upstream created; the client already has one session
			}
			if !s.ready.Load() {
				session := event.child("session")
				config := event.config()
				wrongSession := upstreamID != "" && session.str("id") != "" && session.str("id") != upstreamID
				if kind != "session.updated" || config["model"] != info.UpstreamModelName || wrongSession || ctx.Err() != nil || !uniqueConfig(gjson.ParseBytes(f.data), 0) {
					return upstreamFailure
				}
				input := session.child("audio").child("input")
				if _, explicit := input["turn_detection"]; !explicit && !live {
					return upstreamFailure
				}
				// Keep the client-facing handshake stable even when Live omits nulls or the ID.
				input["turn_detection"] = nil
				config["model"] = s.Model
				delete(session, "client_secret")
				session["id"] = s.id
				info.SetFirstResponseTime()
				timer.Reset(120 * time.Second)
				s.ready.Store(true)
				if event.write(s.client) != nil {
					return upstreamFailure
				}
				continue
			}
			if code := s.receiveTranscript(info, event, timer); code != "" {
				return code
			}
		}
	}
}
