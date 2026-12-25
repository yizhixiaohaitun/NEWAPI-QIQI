package openai

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gorilla/websocket"
	"github.com/shopspring/decimal"
)

const pcmBytesPerSecond = 24000 * 2

// One manual turn at a time. A final may precede its commit ACK; hold it
// until the item and previous_item_id chain have both been confirmed.
type transcriptionTurn struct {
	pcm                   int
	committing, committed bool
	item                  string
	seen                  map[string]bool
	partial               strings.Builder
	completed             sttEvent
	usage                 *dto.RealtimeUsage
}

func (s *TranscriptionSession) sendAudio(info *relaycommon.RelayInfo, ws *websocket.Conn, event sttEvent, timer *time.Timer) string {
	t := &s.turn
	if !s.ready.Load() || t.committing || len(s.retired) >= 128 {
		return invalidTranscription
	}
	kind := event.str("type")
	frame := sttEvent{"type": kind}
	if id := event.str("event_id"); id != "" {
		frame["event_id"] = id
	}
	switch kind {
	case dto.RealtimeEventInputAudioBufferAppend:
		audio := event.str("audio")
		decoded, err := base64.StdEncoding.DecodeString(audio)
		if err != nil || len(decoded) == 0 || len(decoded)%2 != 0 || t.pcm+len(decoded) > 300*pcmBytesPerSecond {
			return invalidTranscription
		}
		if t.pcm == 0 {
			timer.Reset(315 * time.Second)
			t.seen = make(map[string]bool)
		}
		// Reserve before forwarding; only count bytes successfully sent.
		usage := s.estimate(t.pcm+len(decoded), "")
		if service.ReserveTranscriptionUsage(info, &usage) != nil {
			return "insufficient_quota"
		}
		frame["audio"] = audio
		if frame.write(ws) != nil {
			return upstreamFailure
		}
		t.pcm += len(decoded)
	case "input_audio_buffer.commit":
		if t.pcm == 0 {
			return invalidTranscription
		}
		if frame.write(ws) != nil {
			return upstreamFailure
		}
		t.committing = true
		timer.Reset(15 * time.Second)
	default:
		// No session mutation, alternate model, tools or response.create.
		return invalidTranscription
	}
	return ""
}

func (s *TranscriptionSession) receiveTranscript(info *relaycommon.RelayInfo, e sttEvent, timer *time.Timer) string {
	kind := e.str("type")
	switch kind {
	case "conversation.item.added", "conversation.item.done", "conversation.item.created":
		// Optional GA lifecycle events are not transcription receipts.
		return ""
	case "input_audio_buffer.committed", transcriptPrefix + "delta", transcriptPrefix + "completed":
	default:
		return upstreamFailure
	}
	t := &s.turn
	id, item := e.str("event_id"), e.str("item_id")
	if s.retired[item] {
		return ""
	}
	if t.pcm == 0 || id == "" || len(id) > 256 || item == "" || len(item) > 256 {
		return upstreamFailure
	}
	if (t.item != "" && item != t.item) || (e["content_index"] != nil && e["content_index"] != json.Number("0")) {
		return upstreamFailure
	}
	if t.seen[id] {
		return ""
	}
	if len(t.seen) >= 24000 {
		return upstreamFailure
	}
	t.item = item
	t.seen[id] = true
	switch kind {
	case transcriptPrefix + "delta":
		// The final is immutable even if its commit ACK is still in flight.
		if t.completed != nil {
			return ""
		}
		delta, ok := e["delta"].(string)
		if !ok || t.partial.Len()+len(delta) > 64<<10 {
			return upstreamFailure
		}
		t.partial.WriteString(delta)
		if e.write(s.client) != nil {
			return upstreamFailure
		}
		return ""
	case "input_audio_buffer.committed":
		if !t.committing || t.committed || e.str("previous_item_id") != s.previous || (s.previous == "" && e["previous_item_id"] != nil) {
			return upstreamFailure
		}
		t.committed = true
		if e.write(s.client) != nil {
			return upstreamFailure
		}
	case transcriptPrefix + "completed":
		transcript, ok := e["transcript"].(string)
		if !ok || len(transcript) > 64<<10 || !t.committing || t.completed != nil || e["content_index"] != json.Number("0") {
			return upstreamFailure
		}
		t.usage = s.completedUsage(e, transcript)
		if t.usage == nil {
			return upstreamFailure
		}
		if service.ReserveTranscriptionUsage(info, t.usage) != nil {
			return "insufficient_quota"
		}
		t.completed = e
	}
	if t.committed && t.completed != nil {
		s.total = *t.usage
		s.previous = item
		s.retired[item] = true
		final := t.completed
		s.turn = transcriptionTurn{}
		timer.Reset(120 * time.Second)
		if final.write(s.client) != nil {
			return upstreamFailure
		}
	}
	return ""
}

// ClosingUsage retains provider usage even if its reservation failed or the ACK
// never arrived. Never retry a rejected final debit. Only an unfinished turn
// can have text not yet covered by the PCM reservation.
func (s *TranscriptionSession) ClosingUsage(info *relaycommon.RelayInfo) (dto.RealtimeUsage, error) {
	if s.turn.usage != nil {
		return *s.turn.usage, nil
	}
	if s.turn.pcm == 0 {
		return s.total, nil
	}
	usage := s.estimate(s.turn.pcm, s.turn.partial.String())
	return usage, service.ReserveTranscriptionUsage(info, &usage)
}

func (s *TranscriptionSession) estimate(pcm int, text string) dto.RealtimeUsage {
	return s.withDuration(float64(pcm)/pcmBytesPerSecond, text)
}

func (s *TranscriptionSession) withDuration(seconds float64, text string) dto.RealtimeUsage {
	if s.Live {
		// Keep decimal receipts on the right side of quota half-steps
		// (e.g. 0.7 + 0.2 must reach the billing layer as 0.9).
		total := decimal.NewFromFloat(s.total.DurationSeconds).Add(decimal.NewFromFloat(seconds))
		return dto.RealtimeUsage{DurationSeconds: total.InexactFloat64()}
	}
	audio := max(1, service.RealtimeInputAudioTokens(seconds))
	return s.withTurn(audio, 0, service.CountTextToken(text, s.Model))
}

func (s *TranscriptionSession) withTurn(audio, text, output int) dto.RealtimeUsage {
	sum := s.total
	sum.InputTokenDetails.AudioTokens += audio
	sum.InputTokenDetails.TextTokens += text
	sum.InputTokens += audio + text
	sum.OutputTokenDetails.TextTokens += output
	sum.OutputTokens += output
	sum.TotalTokens = sum.InputTokens + sum.OutputTokens
	return sum
}

func (s *TranscriptionSession) completedUsage(e sttEvent, transcript string) *dto.RealtimeUsage {
	var sum dto.RealtimeUsage
	if e["usage"] == nil {
		sum = s.estimate(s.turn.pcm, transcript)
		return &sum
	}
	u := e.child("usage")
	switch u["type"] {
	case "duration":
		seconds, ok := u["seconds"].(json.Number)
		value, err := seconds.Float64()
		if !ok || err != nil || value < 0 || value > 300 {
			return nil
		}
		sum = s.withDuration(value, transcript)
	case "tokens":
		// 128 turns at this bound still fit int32. Omitted details mean all
		// audio input and text output, not zero billable tokens.
		data, err := common.Marshal(u)
		var usage dto.RealtimeUsage
		if err != nil || common.Unmarshal(data, &usage) != nil || u["input_tokens"] == nil || u["output_tokens"] == nil {
			return nil
		}
		if usage.InputTokens < 0 || usage.InputTokens > 1_000_000 || usage.OutputTokens < 0 || usage.OutputTokens > 1_000_000 {
			return nil
		}
		if usage.TotalTokens != usage.InputTokens+usage.OutputTokens || usage.TotalTokens == 0 {
			return nil
		}
		audio, text := usage.InputTokenDetails.AudioTokens, usage.InputTokenDetails.TextTokens
		if audio < 0 || text < 0 || audio > usage.InputTokens || text > usage.InputTokens {
			return nil
		}
		if u.child("input_token_details")["audio_tokens"] == nil {
			audio = usage.InputTokens - text
		}
		if u.child("input_token_details")["text_tokens"] == nil {
			text = usage.InputTokens - audio
		}
		if audio+text != usage.InputTokens {
			return nil
		}
		if s.Live {
			// A valid token receipt carries no duration. Only charge sent PCM.
			sum = s.estimate(s.turn.pcm, "")
		} else {
			sum = s.withTurn(audio, text, usage.OutputTokens)
		}
	default:
		return nil
	}
	return &sum
}
