package openai

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRealtimeTranscriptionLiveInterruptedTurn(t *testing.T) {
	// A previous turn billed 0.7s. On disconnect, only a validated final
	// can replace the 0.5s of PCM already sent for this turn, even before ACK.
	for _, tc := range []struct {
		name, usage string
		invalid     bool
		seconds     float64
	}{
		{"duration", `{"type":"duration","seconds":0.2}`, false, 0.9},
		{"no-usage", `null`, false, 1.2},
		{"oversized", `{"type":"duration","seconds":300.01}`, true, 1.2},
		{"negative", `{"type":"duration","seconds":-0.1}`, true, 1.2},
		{"wrong-type", `{"type":"duration","seconds":"1"}`, true, 1.2},
		{"inconsistent-tokens", `{"type":"tokens","input_tokens":2,"output_tokens":1,"total_tokens":1}`, true, 1.2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &TranscriptionSession{Live: true, total: dto.RealtimeUsage{DurationSeconds: 0.7}}
			s.turn = transcriptionTurn{committing: true, pcm: 24000, seen: make(map[string]bool)}
			s.turn.partial.WriteString("partial")
			var e sttEvent
			require.NoError(t, common.UnmarshalUseNumber([]byte(`{"type":"conversation.item.input_audio_transcription.completed","event_id":"final","item_id":"B","content_index":0,"transcript":"hello","usage":`+tc.usage+`}`), &e))
			info := &relaycommon.RelayInfo{RealtimeTranscription: true}
			code := s.receiveTranscript(info, e, nil)
			if tc.invalid {
				assert.Equal(t, "server_error", code)
			} else {
				assert.Empty(t, code)
			}
			usage, err := s.ClosingUsage(info)
			require.NoError(t, err)
			assert.Equal(t, dto.RealtimeUsage{DurationSeconds: tc.seconds}, usage)
		})
	}
}
