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
