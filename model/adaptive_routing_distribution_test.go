package model

import (
	"container/list"
	"math"
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdaptiveDistributionFailureAndRecovery(t *testing.T) {
	s := adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
	now := time.Now()
	// The preferred line is initially faster and cheaper; its manual weight
	// should recover automatically, never be overwritten by the health window.
	key := adaptiveKey{channel: 701, model: "m", stream: true}
	candidates := []adaptiveCandidate{{id: 701, weight: 1}, {id: 702, weight: 0}}
	chance := func() *big.Rat {
		s.mu.RLock()
		g := s.liveHealthLocked(key, now).grade()
		s.mu.RUnlock()
		p := adaptiveRoutingPlan(candidates, map[int]adaptiveGrade{701: g, 702: {percent: 100}}, 0, false)
		require.NotNil(t, p.tickets[0])
		require.NotNil(t, p.tickets[1])
		assert.Equal(t, 701, p.channelForTicket(new(big.Int).Sub(p.tickets[0], big.NewInt(1))))
		assert.Equal(t, 702, p.channelForTicket(new(big.Int).Set(p.tickets[0])))
		return new(big.Rat).SetFrac(p.tickets[0], p.total)
	}
	require.Equal(t, "2/3", chance().RatString())
	for range adaptiveWindow {
		s.observe(key, adaptiveObservation(AdaptiveChannelObservation{Stream: true, Success: true, FirstWait: time.Second, MaxGap: 7 * time.Second}), now)
	}
	atWorst := chance()
	assert.Positive(t, atWorst.Sign(), "even a frequently stalling line earns live recovery probes")
	assert.Negative(t, atWorst.Cmp(big.NewRat(1, 20)))
	for range 10 {
		s.record(key, true, now)
	}
	halfway := chance()
	assert.Positive(t, halfway.Cmp(atWorst), "return starts within the window")
	for range 10 {
		s.record(key, true, now)
	}
	assert.Equal(t, "2/3", chance().RatString())
}

func TestAdaptiveObservedProblemFrequencyAndSeverity(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name                          string
		ok, canRetry                  bool
		wait, gap                     time.Duration
		reason                        AdaptiveFailureReason
		tier                          int
		multiplier                    float64
		problems, slow, stalls, quick int
	}{
		{"smooth", true, false, 300 * time.Millisecond, 150 * time.Millisecond, AdaptiveFailureUnknown, 0, 1, 0, 0, 0, 0},
		{"fast recoverable", false, true, 100 * time.Millisecond, 0, AdaptiveFailureUpstream5xx, 1, .65, 5, 0, 0, 5},
		{"fast terminal", false, false, 100 * time.Millisecond, 0, AdaptiveFailureUpstream5xx, 3, .05, 5, 0, 0, 0},
		{"slow successful start", true, false, 3 * time.Second, 0, AdaptiveFailureUnknown, 2, .35, 5, 5, 0, 0},
		{"stall despite prompt first token", true, false, 200 * time.Millisecond, 2 * time.Second, AdaptiveFailureUnknown, 2, .35, 5, 0, 5, 0},
		{"long wait then retry", false, true, 8 * time.Second, 0, AdaptiveFailureUpstream5xx, 3, .05, 5, 5, 0, 0},
		{"slow start and severe stall count only once", true, false, 3 * time.Second, 5 * time.Second, AdaptiveFailureUnknown, 3, .05, 5, 5, 5, 0},
		{"known first byte timeout without timing", false, true, 0, 0, AdaptiveFailureFirstByteTimeout, 3, .05, 5, 5, 0, 0},
		{"short first byte timeout with real replacement", false, true, time.Second, 0, AdaptiveFailureFirstByteTimeout, 1, .65, 5, 0, 0, 5},
		{"short first byte timeout without replacement", false, false, time.Second, 0, AdaptiveFailureFirstByteTimeout, 3, .05, 5, 0, 0, 0},
		{"long first byte timeout even with replacement", false, true, 8 * time.Second, 0, AdaptiveFailureFirstByteTimeout, 3, .05, 5, 5, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
			key := adaptiveKey{channel: 1, model: "m", stream: true}
			for range 5 {
				s.observe(key, adaptiveObservation(AdaptiveChannelObservation{Stream: true, Success: tc.ok, Reason: tc.reason, FirstWait: tc.wait, MaxGap: tc.gap, Retried: tc.canRetry}), now)
			}
			views, _, _ := s.routingWeightHealth([]int{1}, "m", true, true)
			v := views[1]
			assert.Equal(t, tc.tier, v.SmoothnessTier)
			assert.Equal(t, tc.multiplier, v.Multiplier)
			assert.Equal(t, tc.problems, v.ProblemCount)
			assert.EqualValues(t, tc.problems*20, v.ProblemPercent)
			assert.Equal(t, tc.slow, v.SlowStartCount)
			assert.Equal(t, tc.stalls, v.StallCount)
			assert.Equal(t, tc.quick, v.QuickRetryCount)
		})
	}
	s := adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
	key := adaptiveKey{channel: 1, model: "m", stream: true}
	for range 4 {
		s.record(key, true, now)
	}
	s.observe(key, adaptiveObservation(AdaptiveChannelObservation{Stream: true, Success: true, FirstWait: time.Second, MaxGap: 6 * time.Second}), now)
	v, _, _ := s.routingWeightHealth([]int{1}, "m", true, true)
	assert.Equal(t, 0, v[1].SmoothnessTier, "one unusual stall should not remove the preferred line from its tier")
	assert.Equal(t, 20.0, v[1].ProblemPercent)
	assert.Equal(t, .8, v[1].Multiplier)
}

func TestAdaptiveRepeatedStallsCostMoreWithoutInflatingProblemRate(t *testing.T) {
	const channel = 1
	key := adaptiveKey{channel: channel, model: "m", stream: true}
	for _, tc := range []struct {
		name       string
		gaps       int
		multiplier float64
	}{
		{"single gap", 1, .35},
		{"repeated gaps of the same length", 2, .05},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
			now := time.Now()
			for range 5 {
				s.observe(key, adaptiveObservation(AdaptiveChannelObservation{
					Stream: true, Success: true, FirstWait: time.Second, MaxGap: 2 * time.Second, Stalls: tc.gaps,
				}), now)
			}
			views, _, _ := s.routingWeightHealth([]int{channel}, "m", true, true)
			view := views[channel]
			assert.Equal(t, tc.multiplier, view.Multiplier)
			assert.Equal(t, 5, view.ProblemCount)
			assert.Equal(t, 5, view.StallCount)
			assert.Equal(t, 100.0, view.ProblemPercent)
		})
	}
}

func TestAdaptiveRecoveryProbeManualPreferenceAtEqualExperience(t *testing.T) {
	candidates := []adaptiveCandidate{
		{id: 1, priority: math.MinInt64},
		{id: 2, priority: 0, weight: math.MaxUint},
		{id: 3, priority: 1},
		{id: 4, priority: 1, weight: 1},
		{id: 5, priority: 1, weight: math.MaxUint},
		{id: 6, priority: 2},
	}
	grades := map[int]adaptiveGrade{1: {percent: 100}}
	for _, c := range candidates[1:] {
		grades[c.id] = adaptiveGrade{percent: 35, tier: 2}
	}
	plan := adaptiveRoutingPlan(candidates, grades, 0, false)
	for _, n := range plan.tickets {
		require.NotNil(t, n)
		require.Positive(t, n.Sign())
	}
	assert.Positive(t, plan.tickets[2].Cmp(plan.tickets[1]), "weight must not bypass higher manual priority at equal experience")
	assert.Positive(t, plan.tickets[3].Cmp(plan.tickets[2]), "even with an extreme weight in the pool, one earns more than zero")
	assert.Positive(t, plan.tickets[4].Cmp(plan.tickets[3]), "larger manual weight still earns more")
	assert.Positive(t, plan.tickets[5].Cmp(plan.tickets[4]), "the top priority with zero weight must outrank the next priority with extreme weight")
	assert.Positive(t, new(big.Rat).SetFrac(plan.tickets[0], plan.total).Cmp(big.NewRat(95, 100)))
}

func TestAdaptiveProbesBoundedEvenWithManyPreferredDegradedLines(t *testing.T) {
	// No number of failing lines or extreme manual values can drown out the
	// smooth zero-preference channel, even at the lowest possible priority.
	candidates := []adaptiveCandidate{{id: 1, priority: math.MinInt64}}
	grades := map[int]adaptiveGrade{1: {percent: 100}}
	for i := 2; i <= 50; i++ {
		candidates = append(candidates, adaptiveCandidate{id: i, weight: math.MaxUint, priority: math.MaxInt64})
		grades[i] = adaptiveGrade{percent: 65, tier: 1}
	}
	plan := adaptiveRoutingPlan(candidates, grades, 0, false)
	assert.Equal(t, int64(math.MinInt64), plan.primary.priority)
	for _, n := range plan.tickets {
		require.NotNil(t, n)
		require.Positive(t, n.Sign())
	}
	assert.Positive(t, new(big.Rat).SetFrac(plan.tickets[0], plan.total).Cmp(big.NewRat(95, 100)))
	// A retry without exclusions walks to the next rank; a retry with exclusions
	// selects the best remaining rank and does not probe.
	plan = adaptiveRoutingPlan(candidates, grades, 1, false)
	assert.Nil(t, plan.tickets[0])
	assert.NotNil(t, plan.tickets[1])
	plan = adaptiveRoutingPlan(candidates, grades, 17, true)
	assert.Equal(t, 1, plan.channelForTicket(new(big.Int).Sub(plan.total, big.NewInt(1))))
}
