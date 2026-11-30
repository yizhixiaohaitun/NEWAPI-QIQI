package model

import (
	"math/big"
	"math/rand"
	"sort"
	"time"
)

type adaptiveCandidate struct {
	id       int
	weight   uint
	priority int64
}

// Compare the quality band first; even MaxInt64 manual priority cannot lift a
// repeatedly stalling channel above a smoother one. No subtraction can overflow.
type adaptiveTier struct {
	smoothness int
	priority   int64
}

func (a adaptiveTier) before(b adaptiveTier) bool {
	if a.smoothness != b.smoothness {
		return a.smoothness < b.smoothness
	}
	return a.priority > b.priority
}

// Both draw paths and the diagnostics consume this exact plan. A nil ticket
// means outside this draw, not a channel whose configured weight was zero.
type adaptivePlan struct {
	primary    *adaptiveTier
	candidates []adaptiveCandidate
	tickets    []*big.Int
	total      *big.Int
}

func selectAdaptiveCandidate(candidates []adaptiveCandidate, model string, retry int, hasExclusions, stream bool) int {
	grades := make(map[int]adaptiveGrade, len(candidates))
	adaptiveRouting.mu.RLock()
	now := time.Now()
	for _, c := range candidates {
		grades[c.id] = adaptiveRouting.liveHealthLocked(adaptiveKey{c.id, model, stream}, now).grade()
	}
	adaptiveRouting.mu.RUnlock()
	plan := adaptiveRoutingPlan(candidates, grades, retry, hasExclusions)
	if plan.total.Sign() == 0 {
		return 0
	}
	draw := new(big.Int).Rand(rand.New(rand.NewSource(rand.Int63())), plan.total)
	return plan.channelForTicket(draw)
}

func (p adaptivePlan) channelForTicket(draw *big.Int) int {
	for i, n := range p.tickets {
		if n == nil {
			continue
		}
		if draw.Cmp(n) < 0 {
			return p.candidates[i].id
		}
		draw.Sub(draw, n)
	}
	return 0
}

// nil grades gives the within-policy baseline: what the same available pool
// would do if all channels had equal smoothness. No health or DB writes.
func adaptiveRoutingPlan(candidates []adaptiveCandidate, grades map[int]adaptiveGrade, retry int, hasExclusions bool) adaptivePlan {
	p := adaptivePlan{candidates: candidates, tickets: make([]*big.Int, len(candidates)), total: new(big.Int)}
	if len(candidates) == 0 {
		return p
	}
	if hasExclusions || retry < 0 {
		retry = 0
	}
	primary := adaptiveTier{grades[candidates[0].id].tier, candidates[0].priority}
	// Retry without an explicit exclusion walks ordered distinct tiers. With
	// exclusions, restart from the best *remaining* eligible tier.
	if retry == 0 {
		for _, c := range candidates[1:] {
			t := adaptiveTier{grades[c.id].tier, c.priority}
			if t.before(primary) {
				primary = t
			}
		}
	} else {
		seen := make(map[adaptiveTier]bool)
		var tiers []adaptiveTier
		for _, c := range candidates {
			t := adaptiveTier{grades[c.id].tier, c.priority}
			if !seen[t] {
				seen[t] = true
				tiers = append(tiers, t)
			}
		}
		sort.Slice(tiers, func(i, j int) bool { return tiers[i].before(tiers[j]) })
		primary = tiers[min(retry, len(tiers)-1)]
	}
	p.primary = &primary
	var probeGroups map[adaptiveGrade][]int
	var probeCount int64
	const probeScale = 2000 // at most 100 / (2000 + 100) of first draws, collectively
	for i, c := range candidates {
		g, ok := grades[c.id]
		if !ok {
			g = adaptiveGrade{percent: 100}
		}
		if (adaptiveTier{g.tier, c.priority}) == primary {
			// Zero = no manual preference, one = twice the neutral base.
			// Add in arbitrary precision (weights may already be MaxUint).
			n := new(big.Int).SetUint64(uint64(c.weight))
			n.Add(n, big.NewInt(1)).Mul(n, big.NewInt(g.percent))
			p.tickets[i] = n
			p.total.Add(p.total, n)
		} else if retry == 0 && !hasExclusions && g.tier > primary.smoothness {
			if probeGroups == nil {
				probeGroups = make(map[adaptiveGrade][]int)
			}
			probeGroups[g] = append(probeGroups[g], i)
			probeCount++
		}
	}
	if probeCount == 0 {
		return p
	}
	preferenceScale := int64(1)
	if probeCount > 1 {
		preferenceScale = 8 * probeCount
	}
	primaryScale := new(big.Int).Mul(big.NewInt(probeCount), big.NewInt(probeScale))
	primaryScale.Mul(primaryScale, big.NewInt(preferenceScale))
	probeBase := new(big.Int).Set(p.total)
	factor := new(big.Int).GCD(nil, nil, primaryScale, probeBase)
	primaryScale.Quo(primaryScale, factor)
	probeBase.Quo(probeBase, factor)
	p.total.Mul(p.total, primaryScale)
	for _, n := range p.tickets {
		if n != nil {
			n.Mul(n, primaryScale)
		}
	}
	// Rank manual preference only among equally degraded lines. Use positions
	// rather than magnitudes: even extreme weights cannot erase zero vs one or
	// override higher priority. Each probe retains 1/8 to 1 of its base tickets.
	for g, indices := range probeGroups {
		var step int64
		if len(indices) > 1 {
			sort.Slice(indices, func(i, j int) bool {
				a, b := candidates[indices[i]], candidates[indices[j]]
				if a.priority != b.priority {
					return a.priority > b.priority
				}
				return a.weight > b.weight
			})
			step = (preferenceScale - preferenceScale/8) / int64(len(indices)-1)
		}
		base := new(big.Int).Mul(probeBase, big.NewInt(20+4*g.percent/5))
		preference := preferenceScale
		for i, index := range indices {
			if i > 0 {
				a, b := candidates[indices[i-1]], candidates[index]
				if a.priority != b.priority || a.weight != b.weight {
					preference -= step
				}
			}
			n := new(big.Int).Mul(base, big.NewInt(preference))
			p.tickets[index] = n
			p.total.Add(p.total, n)
		}
	}
	return p
}
