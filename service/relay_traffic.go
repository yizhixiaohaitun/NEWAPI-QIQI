package service

import (
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// Admission time and HTTP outcome time are deliberately distinct: a long
// stream may start and finish in different one-minute windows.
type RelayTraffic struct {
	Arrivals int64 `json:"arrivals"`
	Rejected int64 `json:"http_429"`
	Fast     int64 `json:"fast_429"`
}
type relaySecond struct {
	at int64
	RelayTraffic
}
type relayWindow struct {
	mu      sync.Mutex
	seconds [60]relaySecond
}

var relayTraffic relayWindow

func (w *relayWindow) record(now int64, rejected, fast bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	b := &w.seconds[now%60]
	if b.at != now {
		*b = relaySecond{at: now}
	}
	if !rejected {
		b.Arrivals++
		return
	}
	b.Rejected++
	if fast {
		b.Fast++
	}
}
func (w *relayWindow) snapshot(now int64) *RelayTraffic {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := &RelayTraffic{}
	for _, b := range w.seconds {
		if b.at <= now && now-b.at < 60 {
			out.Arrivals += b.Arrivals
			out.Rejected += b.Rejected
			out.Fast += b.Fast
		}
	}
	return out
}

// Mounted before authentication, including failed authentication and 429s.
// No IDs, headers, request text or IPs enter the system instance report.
func MeasureRelayTraffic(c *gin.Context) {
	path := c.Request.URL.Path
	if !model.RegistrationReviewEnabled() || !(strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v1beta/")) {
		c.Next()
		return
	}
	relayTraffic.record(time.Now().Unix(), false, false)
	c.Next()
	if c.Writer.Status() == http.StatusTooManyRequests {
		relayTraffic.record(time.Now().Unix(), true, FastDenial(c))
	}
}
