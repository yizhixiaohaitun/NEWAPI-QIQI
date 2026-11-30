package model

import (
	"container/list"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

const (
	adaptiveWindow         = 20
	adaptiveMinimumSamples = 5
	adaptiveMaxEntries     = 10000
	adaptiveMaxModelBytes  = 255
	adaptiveExpiry         = 24 * time.Hour
)

// AdaptiveFailureReason is a bounded diagnostic category, never provider text.
type AdaptiveFailureReason uint8

const (
	AdaptiveFailureUnknown AdaptiveFailureReason = iota
	AdaptiveFailureFirstByteTimeout
	AdaptiveFailureRateLimited
	AdaptiveFailureUpstream5xx
	AdaptiveFailureTransport
	AdaptiveFailureResponseRead
	AdaptiveFailureStream
	AdaptiveFailureAssetRequest
)

func (r AdaptiveFailureReason) key() string {
	switch r {
	case AdaptiveFailureFirstByteTimeout:
		return "first_byte_timeout"
	case AdaptiveFailureRateLimited:
		return "rate_limited"
	case AdaptiveFailureUpstream5xx:
		return "upstream_5xx"
	case AdaptiveFailureTransport:
		return "transport"
	case AdaptiveFailureResponseRead:
		return "response_read"
	case AdaptiveFailureStream:
		return "stream"
	case AdaptiveFailureAssetRequest:
		return "asset_request"
	default:
		return "unknown"
	}
}

type adaptiveKey struct {
	channel int
	model   string
	stream  bool
}

// AdaptiveChannelObservation describes one attributable upstream attempt. Stream
// is the client's requested experience, not the provider's response MIME type.
// A zero wait means unobserved; on pre-output failure it may be dispatch-to-error.
// Retried requires an actual subsequent dispatch before any output was committed.
type AdaptiveChannelObservation struct {
	Stream, Success, Retried bool
	Reason                   AdaptiveFailureReason
	FirstWait, MaxGap        time.Duration
	Stalls                   int
}

// Count a stalling attempt once, regardless of its answer length or how many
// distinct gaps it had. Repeated gaps make that one attempt cost more.
type adaptiveSample struct {
	success, slowStart, stall, quickRetry, severeSlow bool
	reason                                            AdaptiveFailureReason
	loss                                              int
}

func adaptiveObservation(o AdaptiveChannelObservation) adaptiveSample {
	sample := adaptiveSample{success: o.Success, reason: o.Reason}
	unmeasuredFirstTimeout := !o.Success && o.Reason == AdaptiveFailureFirstByteTimeout && o.FirstWait <= 0
	sample.slowStart = o.FirstWait >= 3*time.Second || unmeasuredFirstTimeout
	sample.stall = o.MaxGap >= constant.AdaptiveStreamStallThreshold
	sample.severeSlow = o.FirstWait >= 8*time.Second || o.MaxGap >= 5*time.Second || o.Stalls >= 2
	sample.quickRetry = !o.Success && o.Retried && o.FirstWait > 0 && !sample.slowStart && !sample.stall && !sample.severeSlow
	switch {
	case sample.severeSlow || unmeasuredFirstTimeout || (!o.Success && !o.Retried):
		sample.loss = 100
	case sample.slowStart || sample.stall:
		sample.loss = 65
	case sample.quickRetry:
		sample.loss = 35
	case !o.Success: // no timing evidence for a quick retry
		sample.loss = 100
	}
	return sample
}

type adaptiveHealth struct {
	key                                                adaptiveKey
	samples                                            [adaptiveWindow]adaptiveSample
	count, next, successes, problems, severeSlow, loss int
	last                                               time.Time
}
type adaptiveStore struct {
	mu      sync.RWMutex
	entries map[adaptiveKey]*list.Element
	recent  list.List
}

var adaptiveRouting = &adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}

// RecordAdaptiveRoutingOutcome is for nonstream paths without attempt timing.
func RecordAdaptiveRoutingOutcome(channelID int, modelName string, success bool, reasons ...AdaptiveFailureReason) {
	reason := AdaptiveFailureUnknown
	if len(reasons) != 0 {
		reason = reasons[0]
	}
	RecordAdaptiveChannelObservation(channelID, modelName, AdaptiveChannelObservation{Success: success, Reason: reason})
}

func RecordAdaptiveChannelObservation(channelID int, modelName string, observation AdaptiveChannelObservation) {
	if !operation_setting.GetAdaptiveRoutingSetting().Enabled || channelID <= 0 || len(modelName) == 0 || len(modelName) > adaptiveMaxModelBytes {
		return
	}
	key := adaptiveKey{channelID, modelName, observation.Stream}
	adaptiveRouting.observe(key, adaptiveObservation(observation), time.Now())
}

func AdaptiveRoutingMultiplier(channelID int, modelName string) float64 {
	if !operation_setting.GetAdaptiveRoutingSetting().Enabled {
		return 1
	}
	return float64(adaptiveRouting.percent(adaptiveKey{channelID, modelName, false}, time.Now())) / 100
}

func (s *adaptiveStore) observe(key adaptiveKey, sample adaptiveSample, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[key]
	if e != nil && now.Sub(e.Value.(*adaptiveHealth).last) >= adaptiveExpiry {
		s.recent.Remove(e)
		delete(s.entries, key)
		e = nil
	}
	if e == nil {
		if len(s.entries) >= adaptiveMaxEntries {
			oldest := s.recent.Back()
			delete(s.entries, oldest.Value.(*adaptiveHealth).key)
			s.recent.Remove(oldest)
		}
		e = s.recent.PushFront(&adaptiveHealth{key: key})
		s.entries[key] = e
	}
	h := e.Value.(*adaptiveHealth)
	if h.count == adaptiveWindow {
		old := h.samples[h.next]
		if old.success {
			h.successes--
		}
		if old.loss > 0 {
			h.problems--
		}
		if old.severeSlow {
			h.severeSlow--
		}
		h.loss -= old.loss
	} else {
		h.count++
	}
	h.samples[h.next] = sample
	if sample.success {
		h.successes++
	}
	if sample.loss > 0 {
		h.problems++
	}
	if sample.severeSlow {
		h.severeSlow++
	}
	h.loss += sample.loss
	h.next = (h.next + 1) % adaptiveWindow
	h.last = now
	s.recent.MoveToFront(e)
}

// Queries are read-only. Expired samples are cold, removed on the next write
// for that key or by the bounded LRU. Time alone never heals a live window.
func (s *adaptiveStore) liveHealthLocked(key adaptiveKey, now time.Time) *adaptiveHealth {
	if e := s.entries[key]; e != nil {
		h := e.Value.(*adaptiveHealth)
		if now.Sub(h.last) < adaptiveExpiry {
			return h
		}
	}
	return nil
}

type adaptiveGrade struct {
	percent int64
	tier    int
}

func (h *adaptiveHealth) grade() adaptiveGrade {
	if h == nil || h.count < adaptiveMinimumSamples {
		return adaptiveGrade{percent: 100}
	}
	percent := int64(max(5, (100*h.count-h.loss)/h.count))
	grade := adaptiveGrade{percent: percent}
	// Bands absorb occasional jitter. Repeated issues in at least half the
	// window still cost a priority level, even if every retry was cheap.
	switch {
	case percent < 35:
		grade.tier = 3
	case percent < 60:
		grade.tier = 2
	case percent < 80 || 2*h.problems >= h.count || (h.severeSlow >= 2 && 5*h.severeSlow >= h.count):
		// At least 20% severe slowdowns can round to exactly 80. Require
		// recurrence so a single unusual delay in five samples stays neutral.
		grade.tier = 1
	}
	return grade
}

func (s *adaptiveStore) percent(key adaptiveKey, now time.Time) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.liveHealthLocked(key, now).grade().percent
}
