package model

import (
	"container/list"
	"math"
	"sort"
	"sync"
	"time"
)

const (
	tokenRoutingObservationWindow = 24
	tokenRoutingObservationMin    = 3
	tokenRoutingObservationLimit  = 4096
	tokenRoutingObservationTTL    = 24 * time.Hour
	tokenRoutingMaxModelBytes     = 255
)

type tokenRoutingObservationKey struct {
	channel int
	model   string
	stream  bool
}
type tokenRoutingObservation struct {
	key                             tokenRoutingObservationKey
	latency                         [tokenRoutingObservationWindow]float64
	throughput                      [tokenRoutingObservationWindow]float64
	success                         [tokenRoutingObservationWindow]bool
	count, next, successes          int
	latencyCount, latencyNext       int
	throughputCount, throughputNext int
	last                            time.Time
}
type tokenRoutingObservationStore struct {
	mu      sync.Mutex
	entries map[tokenRoutingObservationKey]*list.Element
	recent  list.List
}

var tokenRoutingObservations = tokenRoutingObservationStore{entries: make(map[tokenRoutingObservationKey]*list.Element)}

// TokenRoutingObservation contains metrics from exactly one upstream attempt.
// Ignore is for client/local/unattributable outcomes; otherwise Success classifies upstream success.
type TokenRoutingObservation struct {
	Stream                bool
	Success               bool
	Ignore                bool
	FirstWait             time.Duration
	OutputTokensPerSecond float64
}

// RecordTokenRoutingObservation stores bounded in-memory samples only for custom key routing.
// It deliberately does not call or modify the legacy global adaptive router.
func RecordTokenRoutingObservation(channelID int, modelName string, observation TokenRoutingObservation) {
	if channelID <= 0 || modelName == "" || len(modelName) > tokenRoutingMaxModelBytes || observation.Ignore {
		return
	}
	latency := observation.FirstWait.Seconds()
	throughput := observation.OutputTokensPerSecond
	if math.IsNaN(latency) || math.IsInf(latency, 0) || latency < 0 {
		latency = 0
	}
	if math.IsNaN(throughput) || math.IsInf(throughput, 0) || throughput < 0 {
		throughput = 0
	}
	key, now := tokenRoutingObservationKey{channelID, modelName, observation.Stream}, time.Now()
	s := &tokenRoutingObservations
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[key]
	if e != nil && now.Sub(e.Value.(*tokenRoutingObservation).last) >= tokenRoutingObservationTTL {
		s.recent.Remove(e)
		delete(s.entries, key)
		e = nil
	}
	if e == nil {
		if len(s.entries) >= tokenRoutingObservationLimit {
			oldest := s.recent.Back()
			if oldest != nil {
				delete(s.entries, oldest.Value.(*tokenRoutingObservation).key)
				s.recent.Remove(oldest)
			}
		}
		e = s.recent.PushFront(&tokenRoutingObservation{key: key})
		s.entries[key] = e
	}
	o := e.Value.(*tokenRoutingObservation)
	if o.count == tokenRoutingObservationWindow {
		if o.success[o.next] {
			o.successes--
		}
	} else {
		o.count++
	}
	o.success[o.next] = observation.Success
	if observation.Success {
		o.successes++
	}
	o.next = (o.next + 1) % tokenRoutingObservationWindow
	if observation.Success && latency > 0 {
		o.latency[o.latencyNext] = latency
		if o.latencyCount < tokenRoutingObservationWindow {
			o.latencyCount++
		}
		o.latencyNext = (o.latencyNext + 1) % tokenRoutingObservationWindow
	}
	if observation.Success && throughput > 0 {
		o.throughput[o.throughputNext] = throughput
		if o.throughputCount < tokenRoutingObservationWindow {
			o.throughputCount++
		}
		o.throughputNext = (o.throughputNext + 1) % tokenRoutingObservationWindow
	}
	o.last = now
	s.recent.MoveToFront(e)
}

// TokenRoutingExperience returns a higher-is-better score for the requested strategy.
// Cold or expired channels return unavailable so configured ordering remains the fallback.
func TokenRoutingExperience(channelID int, modelName, strategy string, stream bool, now time.Time) (float64, bool) {
	key := tokenRoutingObservationKey{channelID, modelName, stream}
	s := &tokenRoutingObservations
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.entries[key]
	if e == nil {
		return 0, false
	}
	o := e.Value.(*tokenRoutingObservation)
	if now.Sub(o.last) >= tokenRoutingObservationTTL {
		delete(s.entries, key)
		s.recent.Remove(e)
		return 0, false
	}
	if o.count < tokenRoutingObservationMin {
		return 0, false
	}
	s.recent.MoveToFront(e)
	switch strategy {
	case TokenRouteLatency:
		if o.latencyCount < tokenRoutingObservationMin {
			return 0, false
		}
		values := append([]float64(nil), o.latency[:o.latencyCount]...)
		sort.Float64s(values)
		return 1 / (1 + values[len(values)/2]), true
	case TokenRouteStability:
		return float64(o.successes) / float64(o.count), true
	case TokenRouteThroughput:
		if o.throughputCount < tokenRoutingObservationMin {
			return 0, false
		}
		values := append([]float64(nil), o.throughput[:o.throughputCount]...)
		sort.Float64s(values)
		return values[len(values)/2], true
	default:
		return 0, false
	}
}
