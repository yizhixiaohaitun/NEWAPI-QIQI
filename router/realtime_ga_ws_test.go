package router

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func gaPair(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	peers := make(chan *websocket.Conn, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/realtime?model=vendor-talk", r.URL.RequestURI())
		assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Values("OpenAI-Beta"))
		assert.Empty(t, r.Header.Values("Sec-WebSocket-Protocol"))
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if assert.NoError(t, err) {
			peers <- ws
		}
	}))
	t.Cleanup(provider.Close)
	srv := newTranscriptionGateway(t, provider.URL)
	var ch model.Channel
	ch.SetOtherSettings(dto.ChannelOtherSettings{RealtimeGA: true})
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "first").Updates(map[string]any{"settings": ch.OtherSettings, "model_mapping": `{"talk":"vendor-talk"}`}).Error)
	require.NoError(t, ratio_setting.UpdateAudioRatioByJSONString(`{"talk":2}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"talk":3}`))
	old := ratio_setting.ImageRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateImageRatioByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateImageRatioByJSONString(`{"talk":4}`))
	client := sttConnect(t, srv, "fixturestt", "/v1/realtime?model=talk")
	select {
	case peer := <-peers:
		t.Cleanup(func() { peer.Close() })
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
		return client, peer
	case <-time.After(3 * time.Second):
		t.Fatal("GA upstream not connected")
	}
	return nil, nil
}

func TestRealtimeGAWSConversation(t *testing.T) {
	client, peer := gaPair(t)
	created := `{"type":"session.created","session":{"type":"realtime","model":"vendor-talk"}}`
	sttWrite(t, peer, created)
	require.JSONEq(t, `{"type":"session.created","session":{"type":"realtime","model":"talk"}}`, sttRead(t, client, "session.created"))
	sttWrite(t, client, `{"type":"session.update","session":{"type":"realtime","model":"talk","max_output_tokens":"inf"}}`)
	require.JSONEq(t, `{"type":"session.update","session":{"type":"realtime","model":"vendor-talk","max_output_tokens":"inf"}}`, sttRead(t, peer, "session.update"))
	update := `{"type":"session.update","session":{"type":"realtime","output_modalities":["audio"],"audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"turn_detection":null},"output":{"voice":"marin"}},"tool_choice":{"type":"function","name":"test"}}}`
	sttWrite(t, client, update)
	require.JSONEq(t, update, sttRead(t, peer, "session.update"))
	item := `{"type":"conversation.item.create","item":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"},{"type":"input_image","image_url":"data:image/png;base64,AAAA","detail":"auto"}]}}`
	sttWrite(t, client, item)
	require.JSONEq(t, item, sttRead(t, peer, "conversation.item.create"))
	sttWrite(t, client, sttAppend)
	require.JSONEq(t, sttAppend, sttRead(t, peer, "input_audio_buffer.append"))
	sttWrite(t, client, `{"type":"response.create"}`)
	sttRead(t, peer, "response.create")
	audio := `{"type":"response.output_audio.delta","response_id":"r1","delta":"AAAA"}`
	sttWrite(t, peer, audio)
	require.JSONEq(t, audio, sttRead(t, client, "response.output_audio.delta"))
	done := `{"type":"response.done","response":{"id":"r1","usage":{"input_tokens":9,"output_tokens":3,"total_tokens":12,"input_token_details":{"audio_tokens":4,"image_tokens":3,"text_tokens":2},"output_token_details":{"audio_tokens":2,"text_tokens":1}}}}`
	for _, frame := range []string{done, `{"event_id":"another-delivery",` + done[1:]} {
		sttWrite(t, peer, frame)
		require.JSONEq(t, frame, sttRead(t, client, "response.done"))
	}
	sttBalanceCheck(t, 29)
	sttWrite(t, peer, `{"type":"response.done","response":{"id":"r2","usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}}`)
	sttRead(t, client, "response.done")
	sttPosting(t, client, 34, 11, 4)
}

func TestRealtimeGAWSCancelledAndZeroUsage(t *testing.T) {
	client, peer := gaPair(t)
	for _, frame := range []string{
		`{"type":"response.done","response":{"status":"cancelled","id":"r1","usage":null}}`,
		`{"type":"response.done","response":{"status":"failed","id":"r2","usage":{"total_tokens":0,"input_tokens":0,"output_tokens":0}}}`,
	} {
		sttWrite(t, peer, frame)
		require.JSONEq(t, frame, sttRead(t, client, "response.done"))
	}
	require.NoError(t, client.Close())
	sttClosed(t, peer)
	waitForTranscriptionRefund(t, "fixturestt")
}

func TestRealtimeGAWSPendingResponseFinalReceiptAfterDisconnect(t *testing.T) {
	client, peer := gaPair(t)
	create := `{"type":"response.create","event_id":"create-1"}`
	sttWrite(t, client, create)
	require.JSONEq(t, create, sttRead(t, peer, "response.create"))
	// Disconnect after create was forwarded but before the provider exposes its response ID.
	require.NoError(t, client.Close())
	require.JSONEq(t, `{"type":"response.cancel"}`, sttRead(t, peer, "response.cancel"))
	// A general upstream error must not discard the unacknowledged response.
	sttWrite(t, peer, `{"type":"error","event_id":"provider-error","error":{"type":"server_error"}}`)
	sttWrite(t, peer, `{"type":"response.created","response":{"id":"pending-1"}}`)
	require.JSONEq(t, `{"type":"response.cancel","response_id":"pending-1"}`, sttRead(t, peer, "response.cancel"))
	done := `{"type":"response.done","response":{"id":"pending-1","status":"cancelled","usage":{"input_tokens":4,"output_tokens":1,"total_tokens":5}}}`
	sttWrite(t, peer, done)
	sttClosed(t, peer)
	var log model.Log
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("type = ?", model.LogTypeConsume).First(&log).Error == nil
	}, 2*time.Second, time.Millisecond)
	require.Equal(t, 7, log.Quota)
	sttBalanceCheck(t, 7)
}

func TestRealtimeGAWSFinalReceiptAfterDisconnect(t *testing.T) {
	client, peer := gaPair(t)
	sttWrite(t, peer, `{"type":"response.created","response":{"id":"r1"}}`)
	sttRead(t, client, "response.created")
	require.NoError(t, client.Close())
	require.JSONEq(t, `{"type":"response.cancel","response_id":"r1"}`, sttRead(t, peer, "response.cancel"))
	sttWrite(t, peer, `{"type":"response.done","response":{"id":"r1","status":"cancelled","usage":{"input_tokens":4,"output_tokens":1,"total_tokens":5}}}`)
	sttClosed(t, peer)
	var log model.Log
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("type = ?", model.LogTypeConsume).First(&log).Error == nil
	}, 2*time.Second, time.Millisecond)
	require.Equal(t, 7, log.Quota)
	sttBalanceCheck(t, 7)
}

func TestRealtimeGAWSInvalidConfig(t *testing.T) {
	for name, frame := range map[string]string{
		"other-model":  `{"type":"session.update","session":{"model":"batch"}}`,
		"limit":        `{"type":"response.create","response":{"max_output_tokens":18446744073709551615}}`,
		"session-type": `{"type":"session.update","session":{"type":"transcription"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			client, peer := gaPair(t)
			sttWrite(t, client, frame)
			require.Contains(t, sttRead(t, client, "error"), "invalid_request_error")
			sttClosed(t, peer)
			waitForTranscriptionRefund(t, "fixturestt")
		})
	}
}

func TestRealtimeGAWSCacheReceipt(t *testing.T) {
	old := ratio_setting.CacheRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(`{"talk":0.5}`))
	client, peer := gaPair(t)
	sttWrite(t, peer, `{"type":"response.done","response":{"id":"abc","usage":{"input_tokens":12,"output_tokens":1,"total_tokens":13,"input_token_details":{"text_tokens":4,"image_tokens":4,"audio_tokens":4,"cached_tokens":6,"cached_tokens_details":{"text_tokens":2,"image_tokens":2,"audio_tokens":2}},"output_token_details":{"text_tokens":1}}}}`)
	sttRead(t, client, "response.done")
	// (2 uncached + 2 half-price) * (text 1 + image 4 + audio 2) + output 3.
	sttPosting(t, client, 24, 12, 1)
}

func TestRealtimeGAWSReserveRefused(t *testing.T) {
	client, peer := gaPair(t)
	sttWrite(t, peer, `{"type":"response.done","response":{"id":"too-large","usage":{"input_tokens":1000001,"output_tokens":1,"total_tokens":1000002}}}`)
	require.Contains(t, sttRead(t, client, "error"), "insufficient_quota")
	sttClosed(t, peer)
	var log model.Log
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("type = ?", model.LogTypeConsume).First(&log).Error == nil
	}, 2*time.Second, time.Millisecond)
	assert.Equal(t, 1000001, log.PromptTokens)
	assert.Equal(t, 10, log.Quota)
	assert.Contains(t, log.Other, `"unsettled_quota":999994`)
	sttBalanceCheck(t, 10)
}
