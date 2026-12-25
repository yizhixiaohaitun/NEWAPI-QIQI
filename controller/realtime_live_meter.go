package controller

import (
	"context"
	"math"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

var liveID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
var liveMeters = struct {
	sync.Mutex
	workers sync.WaitGroup
	stop    chan struct{}
}{stop: make(chan struct{})}

// ShutdownLiveMeters drains detached peer-to-peer calls before the DB closes.
func ShutdownLiveMeters(ctx context.Context) error {
	liveMeters.Lock()
	select {
	case <-liveMeters.stop:
	default:
		close(liveMeters.stop)
	}
	liveMeters.Unlock()
	done := make(chan struct{})
	go func() { liveMeters.workers.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type liveSideband struct {
	dialer   websocket.Dialer
	endpoint string
	header   http.Header
	id       string
}

func (s *liveSideband) connect(ctx context.Context) *websocket.Conn {
	conn, resp, err := s.dialer.DialContext(ctx, s.endpoint, s.header)
	if err != nil {
		if resp != nil {
			resp.Body.Close()
		}
		return nil
	}
	conn.SetReadLimit(2 << 20)
	return conn
}

func startLiveMeter(c *gin.Context, info *relaycommon.RelayInfo, client *http.Client, id string, release func()) bool {
	if !liveID.MatchString(id) {
		return false
	}
	endpoint := rtcURLForPath(info, rtcLiveSessionPath+"/"+id+"/attach")
	if endpoint == "" {
		return false
	}
	side := liveSideband{
		id: id, endpoint: "ws" + strings.TrimPrefix(endpoint, "http"),
		dialer: websocket.Dialer{HandshakeTimeout: 5 * time.Second, Proxy: http.ProxyFromEnvironment},
		header: http.Header{"Authorization": {"Bearer " + info.ApiKey}},
	}
	if info.Organization != "" {
		side.header.Set("OpenAI-Organization", info.Organization)
	}
	if tr, ok := client.Transport.(*http.Transport); ok {
		side.dialer.Proxy, side.dialer.NetDialContext = tr.Proxy, tr.DialContext
		side.dialer.TLSClientConfig = tr.TLSClientConfig
	}
	conn := side.connect(info.UpstreamContext)
	if conn == nil {
		return false
	}
	liveMeters.Lock()
	select {
	case <-liveMeters.stop:
		liveMeters.Unlock()
		conn.Close()
		return false
	default:
		liveMeters.workers.Add(1)
	}
	liveMeters.Unlock()
	// The HTTP context is canceled and pooled immediately after SDP delivery.
	// Keep only a private request copy; never read credentials from the client.
	detached := c.Copy()
	detached.Request = c.Request.Clone(context.Background())
	detached.Request.Body, detached.Request.GetBody = http.NoBody, nil
	detached.Request.Header.Del("Authorization")
	detached.Request.Header.Del("Cookie")
	info.UpstreamContext = context.Background()
	gopool.Go(func() {
		defer liveMeters.workers.Done()
		defer release()
		meter := liveMeter{info: info}
		defer func() {
			service.SettleVoiceUsage(detached, info, meter.active, meter.paused, !meter.final, "Live WebRTC")
		}()
		if meter.listen(conn, id, false, liveMeters.stop) {
			return
		}
		// Losing a sideband socket does not hang up WebRTC. Reattach once to
		// request closure and drain any replay/final, not to start another call.
		if retry := side.connect(context.Background()); retry != nil {
			meter.listen(retry, id, true, liveMeters.stop)
		}
	})
	return true
}

type liveReceipt struct {
	Seconds *float64 `json:"seconds"`
	Active  *float64 `json:"active_seconds"`
	Paused  *float64 `json:"paused_seconds"`
}

// SessionUsage.seconds is cumulative and already includes unused startup
// credit. A total-only receipt denotes the ordinary active-audio rate.
func (u liveReceipt) split() (active, paused float64, valid bool) {
	if u.Seconds == nil || math.IsNaN(*u.Seconds) || math.IsInf(*u.Seconds, 0) || *u.Seconds < 0 || *u.Seconds > 24*60*60 {
		return
	}
	total := *u.Seconds
	if u.Paused != nil {
		paused = *u.Paused
	}
	if paused < 0 || paused > total || math.IsNaN(paused) || math.IsInf(paused, 0) {
		return 0, 0, false
	}
	active = total - paused
	if u.Active != nil {
		if *u.Active < 0 || *u.Active > total || math.IsNaN(*u.Active) || math.IsInf(*u.Active, 0) || (u.Paused != nil && active != *u.Active) {
			return 0, 0, false
		}
		active = *u.Active
		paused = total - active
	}
	return active, paused, true
}

type liveMeterEvent struct {
	Type    string `json:"type"`
	Session struct {
		ID string `json:"id"`
	} `json:"session"`
	Usage liveReceipt `json:"usage"`
}

func readLiveReceipts(conn *websocket.Conn, events chan<- liveMeterEvent, done <-chan struct{}) {
	defer close(events)
	for {
		kind, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.TextMessage {
			continue
		}
		var event liveMeterEvent
		if common.Unmarshal(raw, &event) != nil {
			return
		}
		switch event.Type {
		case "session.started", "session.updated", "session.usage.updated", "session.closed", "error":
			select {
			case events <- event:
			case <-done:
				return
			}
		}
	}
}

type liveMeter struct {
	info           *relaycommon.RelayInfo
	active, paused float64
	final          bool
}

// listen owns every reservation. Timeouts initiate a close, never a charge.
// Duplicate receipts, audio, transcripts and stale replays cannot extend them.
func (m *liveMeter) listen(conn *websocket.Conn, id string, reconnect bool, stop <-chan struct{}) bool {
	defer conn.Close()
	done := make(chan struct{})
	defer close(done)
	events := make(chan liveMeterEvent)
	go readLiveReceipts(conn, events, done)
	const receiptTimeout = 60 * time.Second
	timer := time.NewTimer(receiptTimeout)
	defer timer.Stop()
	closing := false
	requestClose := reconnect
	for {
		if requestClose && !closing {
			closing = true
			stop = nil
			_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			// A failed close write can race a replayed terminal event. Drain the
			// read half until EOF or the close deadline even on a write error.
			_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"session.close"}`))
			timer.Reset(5 * time.Second)
		}
		select {
		case <-stop:
			requestClose = true
		case <-timer.C:
			if closing {
				return false
			}
			requestClose = true
		case event, ok := <-events:
			if !ok {
				return false
			}
			if event.Session.ID != "" && event.Session.ID != id {
				requestClose = true
				continue
			}
			switch event.Type {
			case "session.started", "session.updated":
				continue
			case "error":
				requestClose = true
				continue
			}
			final := event.Type == "session.closed"
			active, paused, valid := event.Usage.split()
			if !valid || (final && event.Session.ID != id) {
				requestClose = true
				continue
			}
			previousActive, previousPaused := m.active, m.paused
			total, previous := active+paused, previousActive+previousPaused
			if total < previous {
				requestClose = true
				continue
			}
			if !final && total == previous && active == previousActive && paused == previousPaused {
				continue
			}
			// Replace the entire breakdown, not just its delta: prepaid active
			// time can be reclassified as paused. A valid final wins.
			m.active, m.paused = active, paused
			if final || closing {
				// Replayed receipts while closing still represent billable usage.
				// Only reserve the trusted amount, without another lookahead.
				_ = service.ReserveVoiceUsage(m.info, active, paused)
				if final {
					m.final = true
					return true
				}
				continue
			}
			if total > previous || active != previousActive || paused != previousPaused {
				timer.Reset(receiptTimeout)
			}
			// Reserve one short window ahead at the higher audio rate. On
			// refusal, try only the trusted amount and end the call promptly.
			lookahead := m.info.PriceData.Voice.MinimumSeconds
			if err := service.ReserveVoiceUsage(m.info, active+float64(lookahead), paused); err != nil {
				_ = service.ReserveVoiceUsage(m.info, active, paused)
				requestClose = true
			}
		}
	}
}
