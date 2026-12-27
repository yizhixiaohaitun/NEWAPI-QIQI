//go:build rtc_browser

package router

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Local WebRTC peer with a real data channel, no microphone or provider access.
func TestRealtimeWebRTCChrome(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 45*time.Second)
	offers := make(chan string, 1)
	answers := make(chan string, 1)
	defer stop()
	srv := rtcGateway(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
		assert.Equal(t, rtcCalls, r.URL.Path)
		if !assert.NoError(t, r.ParseMultipartForm(256<<10)) {
			return
		}
		assert.Equal(t, "vendor-chat", gjson.Get(r.FormValue("session"), "model").String())
		offers <- r.FormValue("sdp")
		select {
		case a := <-answers:
			w.Header().Set("Location", "/v1/realtime/calls/rtc_local")
			w.Header().Set("Content-Type", "application/sdp")
			w.WriteHeader(201)
			io.WriteString(w, a)
		case <-ctx.Done():
			w.WriteHeader(504)
		case <-r.Context().Done():
			return
		}
	})
	issued, _ := rtcPost(t, srv, rtcSecrets, "sk-fixturestt", "application/json", rtcIssue, 200)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, "<title>Local RTC</title>")
		case "/token":
			w.Header().Set("Cache-Control", "no-store")
			io.WriteString(w, gjson.Get(issued, "value").String())
		case "/pending":
			select {
			case s := <-offers:
				io.WriteString(w, s)
			case <-ctx.Done():
				w.WriteHeader(504)
			case <-r.Context().Done():
				return
			}
		case "/reply":
			b, _ := io.ReadAll(io.LimitReader(r.Body, 128<<10))
			answers <- string(b)
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	defer site.Close()
	out, err := exec.CommandContext(ctx, "python", "-B", "testdata/realtime/peer.py", site.URL, srv.URL+rtcCalls).CombinedOutput()
	t.Log(string(out))
	require.NoError(t, err)
	cost, err := common.QuotaFromFloatStrict(0.01 * common.QuotaPerUnit)
	require.NoError(t, err)
	sttBalanceCheck(t, cost)
}

func TestRealtimeWebRTCLiveChrome(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 45*time.Second)
	offers := make(chan string, 1)
	answers := make(chan string, 1)
	defer stop()
	peers := make(chan *websocket.Conn, 1)
	srv := liveTLSGateway(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
		if r.URL.Path == rtcLiveSessions+"/live_rtc_local/attach" {
			conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if assert.NoError(t, err) {
				peers <- conn
			}
			return
		}
		assert.Equal(t, rtcLiveSessions, r.URL.Path)
		body, err := io.ReadAll(io.LimitReader(r.Body, 256<<10))
		require.NoError(t, err)
		assert.Equal(t, "gpt-live-1.2", gjson.GetBytes(body, "session.model").String())
		assert.False(t, gjson.GetBytes(body, "session.type").Exists())
		assert.Equal(t, "webrtc", gjson.GetBytes(body, "transport.type").String())
		offers <- gjson.GetBytes(body, "transport.sdp").String()
		select {
		case a := <-answers:
			body, err := common.Marshal(map[string]any{
				"session":   map[string]string{"id": "live_rtc_local"},
				"transport": map[string]string{"type": "webrtc", "sdp": a},
			})
			require.NoError(t, err)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write(body)
		case <-ctx.Done():
			w.WriteHeader(http.StatusGatewayTimeout)
		case <-r.Context().Done():
			return
		}
	})
	liveRouting(t)
	issued, _ := rtcPost(t, srv, rtcSecrets, "sk-fixturestt", "application/json", rtcLiveIssue, http.StatusOK)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<title>Local Live RTC</title>")
		case "/token":
			w.Header().Set("Cache-Control", "no-store")
			_, _ = io.WriteString(w, gjson.Get(issued, "value").String())
		case "/pending":
			select {
			case s := <-offers:
				_, _ = io.WriteString(w, s)
			case <-ctx.Done():
				w.WriteHeader(http.StatusGatewayTimeout)
			case <-r.Context().Done():
				return
			}
		case "/reply":
			b, _ := io.ReadAll(io.LimitReader(r.Body, 128<<10))
			answers <- string(b)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer site.Close()
	out, err := exec.CommandContext(ctx, "python", "-B", "testdata/realtime/peer.py", site.URL, srv.URL+rtcLiveSessions, "live").CombinedOutput()
	t.Log(string(out))
	require.NoError(t, err)
	// Browser closure is not a billing receipt. Only this separate provider
	// event authorizes settlement and it includes the 15s WebRTC startup.
	peer := livePeer(t, peers)
	sttBalanceCheck(t, 25000)
	sttWrite(t, peer, `{"type":"session.closed","session":{"id":"live_rtc_local"},"usage":{"seconds":18}}`)
	livePosting(t, 30000)
}
