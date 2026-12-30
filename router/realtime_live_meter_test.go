package router

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	liveAttach  = rtcLiveSessions + "/live_fixture/attach"
	liveUpdated = `{"type":"session.usage.updated","event_id":"ev1","usage":{"seconds":60,"active_seconds":45,"paused_seconds":15}}`
	liveFinal   = `{"type":"session.closed","session":{"id":"live_fixture"},"usage":{"seconds":90,"active_seconds":60,"paused_seconds":30}}`
)

func liveRouting(t *testing.T) {
	t.Helper()
	old := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(old)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":4}`))
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "first").Update("model_mapping", `{"talk":"gpt-live-1.2"}`).Error)
}

// Serve both protocols on one origin, as on a provider supporting HTTPS and WSS.
func liveTLSGateway(t *testing.T, handler http.HandlerFunc, check ...func()) *httptest.Server {
	t.Helper()
	up := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Logf("provider %s ALPN=%s", r.Method, r.TLS.NegotiatedProtocol)
		if r.Method == http.MethodGet {
			assert.Equal(t, "http/1.1", r.TLS.NegotiatedProtocol)
		} else {
			assert.Equal(t, "h2", r.TLS.NegotiatedProtocol)
		}
		if r.Method != http.MethodHead {
			handler(w, r)
		}
	}))
	up.EnableHTTP2 = true
	up.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	up.StartTLS()
	t.Cleanup(up.Close)

	// Use the fixture's trusted CA, not InsecureSkipVerify. Restore the relay
	// transport after all detached listeners and refunds have drained.
	client := service.GetHttpClient()
	if client == nil {
		client = http.DefaultClient
	}
	old := client.Transport
	client.Transport = up.Client().Transport
	t.Cleanup(func() { client.Transport = old })
	t.Cleanup(func() {
		// Force a new TLS handshake: the sideband must not disable HTTP/2 for
		// other requests sharing the original transport.
		up.Client().CloseIdleConnections()
		resp, err := up.Client().Head(up.URL)
		require.NoError(t, err)
		resp.Body.Close()
		assert.Equal(t, 2, resp.ProtoMajor)
	})
	return rtcGatewayAt(t, up.URL, check...)
}

func liveGateway(t *testing.T, id string, attach http.HandlerFunc, check ...func()) *httptest.Server {
	return liveGatewayWithAnswer(t, id, rtcAnswer, attach, check...)
}

func liveGatewayWithAnswer(t *testing.T, id, answerSDP string, attach http.HandlerFunc, check ...func()) *httptest.Server {
	t.Helper()
	answer, err := common.Marshal(map[string]any{"session": map[string]string{"id": id}, "transport": map[string]string{"type": "webrtc", "sdp": answerSDP}})
	require.NoError(t, err)
	srv := liveTLSGateway(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
		for _, k := range []string{"OpenAI-Organization", "Origin", "Cookie"} {
			assert.Empty(t, r.Header.Get(k))
		}
		if r.Method == http.MethodGet {
			assert.Equal(t, liveAttach, r.URL.RequestURI())
			attach(w, r)
			return
		}
		assert.Equal(t, rtcLiveSessions, r.URL.RequestURI())
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		assert.Equal(t, "gpt-live-1.2", gjson.GetBytes(body, "session.model").String())
		assert.False(t, gjson.GetBytes(body, "session.type").Exists())
		allowed := gjson.GetBytes(body, "session.client.data_channel.allowed_client_events").Raw
		assert.Contains(t, allowed, "session.close")
		assert.NotContains(t, allowed, "session.update")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(answer)
	}, check...)
	liveRouting(t)
	return srv
}

func livePeers(t *testing.T) (*httptest.Server, <-chan *websocket.Conn) {
	t.Helper()
	peers := make(chan *websocket.Conn, 2)
	srv := liveGateway(t, "live_fixture", func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if assert.NoError(t, err) {
			peers <- ws
		}
	})
	body := rtcLiveRequestBody(t, rtcLiveConfig)
	result, _ := rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", body, http.StatusCreated)
	require.Equal(t, "live_fixture", gjson.Get(result, "session.id").String())
	sttBalanceCheck(t, 25000) // 15 seconds, not a posted connection fee
	return srv, peers
}

func livePeer(t *testing.T, peers <-chan *websocket.Conn) *websocket.Conn {
	t.Helper()
	select {
	case conn := <-peers:
		t.Cleanup(func() { conn.Close() })
		require.NoError(t, conn.SetReadDeadline(time.Now().Add(4*time.Second)))
		return conn
	case <-time.After(4 * time.Second):
		t.Fatal("missing provider attachment")
		return nil
	}
}

func livePosting(t *testing.T, cost int) model.Log {
	t.Helper()
	var logs []model.Log
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error == nil && len(logs) > 0
	}, 3*time.Second, time.Millisecond)
	require.Len(t, logs, 1)
	entry := logs[0]
	assert.Equal(t, cost, entry.Quota)
	assert.Zero(t, entry.PromptTokens+entry.CompletionTokens)
	assert.Equal(t, "second", gjson.Get(entry.Other, "billing_unit").String())
	assert.Equal(t, "webrtc", gjson.Get(entry.Other, "realtime_transport").String())
	assert.Equal(t, 4., gjson.Get(entry.Other, "group_ratio").Float())
	assert.Equal(t, 0.05, gjson.Get(entry.Other, "price_per_minute").Float())
	assert.Equal(t, 0.02, gjson.Get(entry.Other, "standby_price_per_minute").Float())
	assert.NotContains(t, entry.Other, "fixtureprovider")
	assert.NotContains(t, entry.Other, "fixture-offer")
	sttBalanceCheck(t, cost)
	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	assert.Equal(t, cost, user.UsedQuota)
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, entry.ChannelId).Error)
	assert.EqualValues(t, cost, channel.UsedQuota)
	return entry
}

func TestRealtimeLiveMeterMixedFinal(t *testing.T) {
	_, peers := livePeers(t)
	conn := livePeer(t, peers)
	// A settings change during a call must not reprice it.
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	sttWrite(t, conn, `{"type":"session.started","session":{"id":"live_fixture"}}`)
	sttWrite(t, conn, liveUpdated)
	sttWrite(t, conn, liveUpdated)
	sttWrite(t, conn, `{"type":"session.usage.updated","usage":{"seconds":22}}`)
	sttWrite(t, conn, liveFinal)
	entry := livePosting(t, 120000) // ($0.05 + $0.02/2) * 4, one rounding
	assert.Equal(t, 90., gjson.Get(entry.Other, "seconds").Float())
	assert.Equal(t, 30., gjson.Get(entry.Other, "paused_seconds").Float())
	assert.False(t, gjson.Get(entry.Other, "usage_incomplete").Exists())
	assert.False(t, gjson.Get(entry.Other, "settlement_failed").Exists())
}

func TestRealtimeLiveMeterFractionalFinal(t *testing.T) {
	_, peers := livePeers(t)
	conn := livePeer(t, peers)
	sttWrite(t, conn, `{"type":"session.usage.updated","usage":{"seconds":60.5,"active_seconds":60.5,"paused_seconds":0}}`)
	sttWrite(t, conn, `{"type":"session.closed","session":{"id":"live_fixture"},"usage":{"seconds":90.75,"active_seconds":60.5,"paused_seconds":30.25}}`)
	entry := livePosting(t, 121000)
	assert.Equal(t, 90.75, gjson.Get(entry.Other, "seconds").Float())
	assert.Equal(t, 60.5, gjson.Get(entry.Other, "active_seconds").Float())
	assert.Equal(t, 30.25, gjson.Get(entry.Other, "paused_seconds").Float())
}

func TestRealtimeLiveMeterSameTotalReclassification(t *testing.T) {
	_, peers := livePeers(t)
	conn := livePeer(t, peers)
	sttWrite(t, conn, `{"type":"session.usage.updated","usage":{"seconds":60,"active_seconds":45,"paused_seconds":15}}`)
	sttWrite(t, conn, `{"type":"session.usage.updated","usage":{"seconds":60,"active_seconds":60,"paused_seconds":0}}`)
	sttWrite(t, conn, `{"type":"session.closed","session":{"id":"live_fixture"},"usage":{"seconds":60,"active_seconds":60,"paused_seconds":0}}`)
	entry := livePosting(t, 100000)
	assert.Equal(t, 60., gjson.Get(entry.Other, "seconds").Float())
	assert.Equal(t, 60., gjson.Get(entry.Other, "active_seconds").Float())
	assert.Equal(t, 0., gjson.Get(entry.Other, "paused_seconds").Float())
}

func TestRealtimeLiveMeterInvalidFinalIsIncomplete(t *testing.T) {
	_, peers := livePeers(t)
	conn := livePeer(t, peers)
	sttWrite(t, conn, `{"type":"session.closed","session":{"id":"live_fixture"},"usage":{"seconds":60,"active_seconds":45,"paused_seconds":30}}`)
	sttRead(t, conn, "session.close")
	require.NoError(t, conn.Close())
	retry := livePeer(t, peers)
	sttRead(t, retry, "session.close")
	require.NoError(t, retry.Close())
	entry := livePosting(t, 0)
	assert.True(t, gjson.Get(entry.Other, "usage_incomplete").Bool())
}

func TestRealtimeLiveMeterReconnect(t *testing.T) {
	_, peers := livePeers(t)
	first := livePeer(t, peers)
	sttWrite(t, first, liveUpdated)
	require.NoError(t, first.Close())
	retry := livePeer(t, peers)
	sttRead(t, retry, "session.close")
	sttWrite(t, retry, liveUpdated)
	sttWrite(t, retry, liveFinal)
	livePosting(t, 120000)
}

func TestRealtimeLiveMeterReplayedReclassification(t *testing.T) {
	const active = `{"type":"session.usage.updated","event_id":"ev2","usage":{"seconds":60,"active_seconds":60,"paused_seconds":0}}`
	const final = `{"type":"session.closed","event_id":"ev3","session":{"id":"live_fixture"},"usage":{"seconds":60,"active_seconds":45,"paused_seconds":15}}`
	for _, tc := range []struct {
		name, first, latest string
		withFinal           bool
		cost                int
	}{
		{"no_overcharge", active, liveUpdated, false, 85000},
		{"no_undercharge", liveUpdated, active, false, 100000},
		{"new_final_wins", liveUpdated, active, true, 85000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, peers := livePeers(t)
			first := livePeer(t, peers)
			sttWrite(t, first, tc.first)
			sttWrite(t, first, tc.latest)
			require.NoError(t, first.Close())
			retry := livePeer(t, peers)
			sttRead(t, retry, "session.close")
			sttWrite(t, retry, tc.first) // Replay can stop before the latest receipt.
			if tc.withFinal {
				sttWrite(t, retry, final)
			}
			require.NoError(t, retry.Close())
			entry := livePosting(t, tc.cost)
			assert.Equal(t, !tc.withFinal, gjson.Get(entry.Other, "usage_incomplete").Bool())
		})
	}
}

func TestRealtimeLiveMeterOversizedUpdateID(t *testing.T) {
	_, peers := livePeers(t)
	conn := livePeer(t, peers)
	sttWrite(t, conn, liveUpdated)
	sttWrite(t, conn, `{"type":"session.usage.updated","event_id":"`+strings.Repeat("x", 1025)+`","usage":{"seconds":600}}`)
	sttRead(t, conn, "session.close")
	sttWrite(t, conn, liveFinal)
	entry := livePosting(t, 120000)
	assert.False(t, gjson.Get(entry.Other, "usage_incomplete").Exists())
}

func TestRealtimeLiveMeterReattachDenied(t *testing.T) {
	var attempts atomic.Int32
	peers := make(chan *websocket.Conn, 1)
	srv := liveGateway(t, "live_fixture", func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) != 1 {
			http.Error(w, "private-reattach-error", http.StatusForbidden)
			return
		}
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if assert.NoError(t, err) {
			peers <- conn
		}
	})
	_, header := rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", rtcLiveRequestBody(t, rtcLiveConfig), http.StatusCreated)
	conn := livePeer(t, peers)
	sttWrite(t, conn, liveUpdated)
	require.NoError(t, conn.Close())
	entry := livePosting(t, 85000) // Only the last receipt, not the extra hold.
	assert.EqualValues(t, 2, attempts.Load())
	assert.True(t, gjson.Get(entry.Other, "usage_incomplete").Bool())
	assert.NotEmpty(t, header.Get(common.RequestIdKey))
	assert.Equal(t, header.Get(common.RequestIdKey), entry.RequestId)
	assert.NotContains(t, entry.Other+entry.Content, "private-reattach-error")
}

func TestRealtimeLiveMeterReplayWhileClosing(t *testing.T) {
	_, peers := livePeers(t)
	require.NoError(t, livePeer(t, peers).Close())
	retry := livePeer(t, peers)
	sttRead(t, retry, "session.close")
	sttWrite(t, retry, liveUpdated)
	sttWrite(t, retry, liveUpdated)
	require.NoError(t, retry.Close())
	entry := livePosting(t, 85000)
	assert.True(t, gjson.Get(entry.Other, "usage_incomplete").Bool())
	assert.False(t, gjson.Get(entry.Other, "settlement_failed").Exists())
}

func TestRealtimeLiveMeterMissingFinal(t *testing.T) {
	for _, haveUsage := range []bool{true, false} {
		t.Run(map[bool]string{true: "partial", false: "none"}[haveUsage], func(t *testing.T) {
			_, peers := livePeers(t)
			first := livePeer(t, peers)
			cost := 0
			if haveUsage {
				sttWrite(t, first, liveUpdated)
				cost = 85000
			}
			require.NoError(t, first.Close())
			retry := livePeer(t, peers)
			sttRead(t, retry, "session.close")
			require.NoError(t, retry.Close())
			entry := livePosting(t, cost)
			assert.True(t, gjson.Get(entry.Other, "usage_incomplete").Bool())
		})
	}
}

func TestRealtimeLiveMeterInvalidBreakdown(t *testing.T) {
	_, peers := livePeers(t)
	conn := livePeer(t, peers)
	sttWrite(t, conn, `{"type":"session.usage.updated","usage":{"seconds":45,"active_seconds":45,"paused_seconds":1}}`)
	sttRead(t, conn, "session.close")
	sttWrite(t, conn, `{"type":"session.closed","session":{"id":"live_fixture"},"usage":{"seconds":15}}`)
	livePosting(t, 25000)
}

func TestRealtimeLiveMeterInsufficientQuota(t *testing.T) {
	_, peers := livePeers(t)
	conn := livePeer(t, peers)
	// Only the initial hold fits. Refused reservations cannot post a negative balance.
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = 1").Update("remain_quota", 1).Error)
	sttWrite(t, conn, liveUpdated)
	sttRead(t, conn, "session.close")
	sttWrite(t, conn, liveFinal)
	var entry model.Log
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&entry).Error == nil && entry.Id > 0
	}, 3*time.Second, time.Millisecond)
	assert.Equal(t, 25000, entry.Quota)
	assert.Equal(t, int64(95000), gjson.Get(entry.Other, "unsettled_quota").Int())
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.NoError(t, model.DB.First(&token, 1).Error)
	assert.Equal(t, sttBalance-25000, user.Quota)
	assert.Equal(t, 1, token.RemainQuota)
}

func TestRealtimeLiveMeterRejectUnmetered(t *testing.T) {
	var gets atomic.Int32
	srv := liveGateway(t, "live_fixture", func(w http.ResponseWriter, r *http.Request) { gets.Add(1); w.WriteHeader(http.StatusForbidden) }, func() { sttBalanceCheck(t, 0) })
	body := rtcLiveRequestBody(t, rtcLiveConfig)
	for _, bad := range []string{
		strings.Replace(body, "m=audio", `m=unsupported 9 UDP/TLS/RTP/SAVPF 96\r\nm=audio`, 1),
		rtcLiveRequestBody(t, `{"type":"live","model":"talk","delegation":{"type":"responses"}}`),
		rtcLiveRequestBody(t, `{"type":"live","model":"talk","triggers":[{}]}`),
		rtcLiveRequestBody(t, `{"type":"live","model":"talk","client":{"data_channel":{"allowed_client_events":["session.update"]}}}`),
	} {
		rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", bad, http.StatusBadRequest)
	}
	rtcPost(t, srv, rtcLiveSessions, "poorstt", "application/json", body, http.StatusForbidden)
	assert.Zero(t, gets.Load())
	result, _ := rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", body, http.StatusBadGateway)
	assert.Equal(t, "live_meter_unavailable", gjson.Get(result, "error.code").String())
	assert.NotContains(t, result, "fixture-answer")
	assert.EqualValues(t, 1, gets.Load())
}

func TestRealtimeLiveMeterAllowsVideoOfferAndAnswer(t *testing.T) {
	peers := make(chan *websocket.Conn, 2)
	answerSDP := rtcAnswer + "m=video 9 UDP/TLS/RTP/SAVPF 96\r\n"
	srv := liveGatewayWithAnswer(t, "live_fixture", answerSDP, func(w http.ResponseWriter, r *http.Request) {
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if assert.NoError(t, err) {
			peers <- ws
		}
	})
	body := strings.Replace(rtcLiveRequestBody(t, rtcLiveConfig), "m=audio", `m=video 9 UDP/TLS/RTP/SAVPF 96\r\nm=audio`, 1)
	result, header := rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", body, http.StatusCreated)
	assert.Equal(t, "live_fixture", gjson.Get(result, "session.id").String())
	assert.Equal(t, answerSDP, gjson.Get(result, "transport.sdp").String())
	assert.NotEmpty(t, header.Get(common.RequestIdKey))
	sttBalanceCheck(t, 25000) // the video does not add a video-specific hold

	conn := livePeer(t, peers)
	sttWrite(t, conn, liveUpdated)
	sttWrite(t, conn, liveFinal)
	entry := livePosting(t, 120000) // unchanged audio active/standby price only
	assert.Equal(t, 90.0, gjson.Get(entry.Other, "seconds").Float())
	assert.False(t, gjson.Get(entry.Other, "video_seconds").Exists())
	assert.False(t, gjson.Get(entry.Other, "video_tokens").Exists())
}

func TestRealtimeLiveMeterRejectInvalidSessionID(t *testing.T) {
	srv := liveGateway(t, "invalid/id", func(w http.ResponseWriter, r *http.Request) { t.Error("unexpected attach") }, func() { sttBalanceCheck(t, 0) })
	rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", rtcLiveRequestBody(t, rtcLiveConfig), http.StatusBadGateway)
}
