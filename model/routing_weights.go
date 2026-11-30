package model

import (
	"errors"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
)

type RoutingWeightOptions struct {
	Groups []string `json:"groups"`
	Models []string `json:"models"`
}

func GetRoutingWeightOptions(group string) (RoutingWeightOptions, error) {
	options := RoutingWeightOptions{Groups: []string{}, Models: []string{}}
	abilities := DB.Model(&Ability{}).Where(commonGroupCol+" NOT IN ?", []string{"", "auto"})
	if err := abilities.Session(&gorm.Session{}).Distinct(commonGroupCol).Order(commonGroupCol).Pluck(commonGroupCol, &options.Groups).Error; err != nil {
		return options, err
	}
	if group == "" {
		return options, nil
	}
	q := abilities.Where(commonGroupCol+" = ?", group).Distinct("model").Order("model")
	return options, q.Pluck("model", &options.Models).Error
}

type RoutingWeightSnapshot struct {
	Node           string             `json:"node"`
	NodeStartedAt  int64              `json:"node_started_at"`
	ObservedAt     int64              `json:"observed_at"`
	MemoryCache    bool               `json:"memory_cache"`
	Adaptive       bool               `json:"adaptive_enabled"`
	Experience     string             `json:"experience"`
	WindowSize     int                `json:"window_size"`
	MinimumSamples int                `json:"minimum_samples"`
	MatchedModel   string             `json:"matched_model"`
	Priority       *string            `json:"priority"` // selected manual priority within the primary smoothness band
	SmoothnessTier *int               `json:"smoothness_tier"`
	TotalTickets   string             `json:"total_tickets"`
	Rows           []RoutingWeightRow `json:"rows"`
}

type RoutingWeightRow struct {
	ID                    int                 `json:"id"`
	Name                  string              `json:"name"`
	ManualWeight          string              `json:"manual_weight"`
	ManualPriority        string              `json:"manual_priority"`
	SourceWeight          string              `json:"source_weight"`
	SourcePriority        string              `json:"source_priority"`
	InPool                bool                `json:"in_pool"`
	Reason                string              `json:"reason"`
	Tickets               string              `json:"tickets"`
	ChancePercent         *string             `json:"chance_percent"`
	BaselineChancePercent *string             `json:"baseline_chance_percent"`
	Health                RoutingWeightHealth `json:"health"`
}

type RoutingWeightHealth struct {
	State           string         `json:"state"`
	Multiplier      float64        `json:"multiplier"`
	Successes       int            `json:"successes"`
	Failures        int            `json:"failures"`
	LastSampleAt    *int64         `json:"last_sample_at"`
	FailureReasons  map[string]int `json:"failure_reasons"`
	ProblemCount    int            `json:"problem_count"`
	ProblemPercent  float64        `json:"problem_percent"`
	SlowStartCount  int            `json:"slow_start_count"`
	StallCount      int            `json:"stall_count"`
	QuickRetryCount int            `json:"quick_retry_count"`
	SmoothnessTier  int            `json:"smoothness_tier"`
}

type checkedRoutingRow struct {
	RoutingWeightRow
	sourcePriority int64
}

type inspectedRoutingPool struct {
	matchedModel string
	priority     *int64
	rows         map[int]checkedRoutingRow
	candidates   []adaptiveCandidate
	// Legacy tickets use the exact selector order; adaptive tickets use health.
	legacy []*big.Int
}

func GetRoutingWeightSnapshot(group, model, path string, retry int, excluded map[int]bool) (RoutingWeightSnapshot, error) {
	return GetRoutingWeightSnapshotForExperience(group, model, path, retry, excluded, false)
}

func GetRoutingWeightSnapshotForExperience(group, model, path string, retry int, excluded map[int]bool, stream bool) (RoutingWeightSnapshot, error) {
	experience := "nonstream"
	if stream {
		experience = "stream"
	}
	out := RoutingWeightSnapshot{
		Node: common.GetNodeIdentity().Name, NodeStartedAt: common.StartTime,
		MemoryCache: common.MemoryCacheEnabled, Adaptive: operation_setting.GetAdaptiveRoutingSetting().Enabled,
		Experience: experience, WindowSize: adaptiveWindow, MinimumSamples: adaptiveMinimumSamples,
		Rows: []RoutingWeightRow{},
	}
	var pool inspectedRoutingPool
	var err error
	if out.MemoryCache {
		pool, err = inspectCacheRoutingPool(group, model, path, retry, excluded, out.Adaptive)
	} else {
		pool, err = inspectDBRoutingPool(group, model, path, retry, excluded, out.Adaptive)
	}
	if err != nil {
		return out, err
	}
	out.MatchedModel = pool.matchedModel
	if pool.priority != nil {
		v := strconv.FormatInt(*pool.priority, 10)
		out.Priority = &v
	}

	ids := make([]int, 0, len(pool.rows))
	for id := range pool.rows {
		ids = append(ids, id)
	}
	// The selector's node cache can lag the database. Read the editable
	// values separately so the dashboard and its compare-and-set use the DB.
	if out.MemoryCache && len(ids) != 0 {
		channels, err := routingWeightChannels(ids)
		if err != nil {
			return out, err
		}
		for id, row := range pool.rows {
			if ch, ok := channels[id]; ok {
				row.ManualWeight = strconv.FormatUint(uint64(channelManualRoutingWeight(&ch)), 10)
				row.ManualPriority = strconv.FormatInt(ch.GetPriority(), 10)
			} else {
				row.Reason = "missing_channel"
			}
			pool.rows[id] = row
		}
	}
	health, grades, now := adaptiveRouting.routingWeightHealth(ids, model, out.Adaptive, stream)
	out.ObservedAt = now.Unix()
	tickets := pool.legacy
	total := new(big.Int)
	var baseline map[int]*big.Int
	var baselineTotal *big.Int
	eligible := make(map[int]bool, len(pool.candidates))
	if out.Adaptive {
		plan := adaptiveRoutingPlan(pool.candidates, grades, retry, len(excluded) != 0)
		if plan.primary != nil {
			v := strconv.FormatInt(plan.primary.priority, 10)
			out.Priority, out.SmoothnessTier = &v, &plan.primary.smoothness
		}
		tickets, total = plan.tickets, plan.total
		manual := adaptiveRoutingPlan(pool.candidates, nil, retry, len(excluded) != 0)
		baseline, baselineTotal = routingTicketsByChannel(pool.candidates, manual.tickets), manual.total
		for i, c := range pool.candidates {
			eligible[c.id] = true
			row := pool.rows[c.id]
			row.InPool = tickets[i] != nil
			if row.Reason != "missing_channel" {
				switch {
				case row.InPool && grades[c.id].tier > plan.primary.smoothness:
					row.Reason = "recovery_probe"
				case !row.InPool && grades[c.id].tier > plan.primary.smoothness:
					row.Reason = "worse_smoothness"
				case !row.InPool && grades[c.id].tier < plan.primary.smoothness:
					row.Reason = "retry_skipped_smoothness"
				case !row.InPool:
					row.Reason = "other_priority"
				}
			}
			pool.rows[c.id] = row
		}
	} else {
		for _, n := range tickets {
			if n.Sign() < 0 {
				return out, errInvalidLegacyTickets
			}
			total.Add(total, n)
		}
		if !total.IsInt64() || total.Int64() > int64(int(^uint(0)>>1)) {
			return out, errInvalidLegacyTickets
		}
	}
	out.TotalTickets = total.String()
	byID := routingTicketsByChannel(pool.candidates, tickets)
	var withTickets int
	for _, n := range byID {
		if n.Sign() > 0 {
			withTickets++
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := pool.rows[ids[i]], pool.rows[ids[j]]
		if eligible[a.ID] != eligible[b.ID] {
			return eligible[a.ID]
		}
		if eligible[a.ID] && grades[a.ID].tier != grades[b.ID].tier {
			return grades[a.ID].tier < grades[b.ID].tier
		}
		if a.InPool != b.InPool {
			return a.InPool
		}
		if eligible[a.ID] && grades[a.ID].percent != grades[b.ID].percent {
			return grades[a.ID].percent > grades[b.ID].percent
		}
		if a.sourcePriority != b.sourcePriority {
			return a.sourcePriority > b.sourcePriority
		}
		return a.ID < b.ID
	})
	for _, id := range ids {
		row := pool.rows[id].RoutingWeightRow
		row.Health = health[id]
		if eligible[id] {
			unadjusted := baseline[id]
			if unadjusted == nil {
				unadjusted = new(big.Int)
			}
			row.BaselineChancePercent = routingChancePercent(unadjusted, baselineTotal)
		}
		if n := byID[id]; n != nil {
			row.Tickets = n.String()
			row.ChancePercent = routingChancePercent(n, total)
			if row.Reason == "in_pool" {
				if n.Sign() == 0 {
					row.Reason = "no_tickets"
				} else if withTickets == 1 {
					row.Reason = "single_candidate"
				}
			}
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

func newCheckedRoutingRow(id int, ch *Channel, weight uint, priority int64) checkedRoutingRow {
	row := checkedRoutingRow{sourcePriority: priority, RoutingWeightRow: RoutingWeightRow{
		ID: id, Reason: "not_matched", Tickets: "0",
		SourceWeight: strconv.FormatUint(uint64(weight), 10), SourcePriority: strconv.FormatInt(priority, 10),
	}}
	if ch == nil {
		row.Reason = "missing_channel"
		return row
	}
	row.Name = ch.Name
	row.ManualWeight = strconv.FormatUint(uint64(channelManualRoutingWeight(ch)), 10)
	row.ManualPriority = strconv.FormatInt(ch.GetPriority(), 10)
	return row
}

func channelManualRoutingWeight(ch *Channel) uint {
	if ch.Weight != nil {
		return *ch.Weight
	}
	return 0
}

func routingWeightChannels(ids []int) (map[int]Channel, error) {
	selected := make(map[int]Channel, len(ids))
	// Stay under the SQLite parameter limit even for large channel lists.
	for offset := 0; offset < len(ids); offset += 500 {
		var channels []Channel
		if err := DB.Select("id", "name", "status", "weight", "priority").Where("id IN ?", ids[offset:min(offset+500, len(ids))]).Find(&channels).Error; err != nil {
			return nil, err
		}
		for _, ch := range channels {
			selected[ch.Id] = ch
		}
	}
	return selected, nil
}

func inspectCacheRoutingPool(group, model, path string, retry int, excluded map[int]bool, adaptive bool) (inspectedRoutingPool, error) {
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()
	target, matched, err := cachedRoutingPool(group, model, retry, path, excluded, adaptive)
	pool := inspectedRoutingPool{matchedModel: matched, rows: make(map[int]checkedRoutingRow)}
	if err != nil {
		return pool, err
	}
	if len(target) > 0 {
		priority := target[0].GetPriority()
		pool.priority = &priority
		pool.candidates = cacheRoutingCandidates(target)
		if !adaptive {
			factor, adjustment, _ := legacyCacheRoutingWeights(target)
			pool.legacy = make([]*big.Int, 0, len(target))
			for _, ch := range target {
				pool.legacy = append(pool.legacy, big.NewInt(int64(ch.GetWeight()*factor+adjustment)))
			}
		}
	}
	originalIDs := routingIDSet(group2model2channels[group][model])
	normalized := ratio_setting.FormatMatchingModelName(model)
	normalizedIDs := routingIDSet(group2model2channels[group][normalized])
	selectedIDs := originalIDs
	if matched != model {
		selectedIDs = normalizedIDs
	}
	inPool := make(map[int]bool, len(target))
	for _, ch := range target {
		inPool[ch.Id] = true
	}
	for id, ch := range channelsIDM {
		configured := routingListHas(ch.Group, group) && (routingListHas(ch.Models, model) || routingListHas(ch.Models, normalized))
		if !originalIDs[id] && !normalizedIDs[id] && !configured {
			continue
		}
		row := newCheckedRoutingRow(id, ch, channelManualRoutingWeight(ch), ch.GetPriority())
		row.InPool = inPool[id]
		switch {
		case row.InPool:
			row.Reason = "in_pool"
		case ch.Status != common.ChannelStatusEnabled && !selectedIDs[id]:
			row.Reason = "disabled"
		case (originalIDs[id] || normalizedIDs[id]) && !cachedChannelSupportsRouting(id, path, model):
			row.Reason = "path_mismatch"
		case !selectedIDs[id]:
			row.Reason = "not_matched"
		case excluded[id]:
			row.Reason = "excluded"
		default:
			row.Reason = "other_priority"
		}
		pool.rows[id] = row
	}
	return pool, nil
}

func routingIDSet(ids []int) map[int]bool {
	set := make(map[int]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func routingListHas(list, value string) bool {
	for part := range strings.SplitSeq(list, ",") {
		if part == value {
			return true
		}
	}
	return false
}

func inspectDBRoutingPool(group, model, path string, retry int, excluded map[int]bool, adaptive bool) (inspectedRoutingPool, error) {
	pool := inspectedRoutingPool{matchedModel: model, rows: make(map[int]checkedRoutingRow)}
	target, priority, err := databaseRoutingPool(group, model, retry, path, excluded, adaptive)
	if err != nil && !errors.Is(err, errRoutingPriorityMissing) {
		return pool, err
	}
	pool.priority = priority
	pool.candidates = abilityRoutingCandidates(target)
	if !adaptive {
		for i := range target {
			pool.legacy = append(pool.legacy, new(big.Int).SetUint64(uint64(legacyDBRoutingTickets(target, i))))
		}
	}
	scope := make(map[int]Ability)
	var abilities []Ability
	if err := DB.Where(commonGroupCol+" = ? AND model = ?", group, model).Find(&abilities).Error; err != nil {
		return pool, err
	}
	for _, a := range abilities {
		scope[a.ChannelId] = a
	}
	inPool := make(map[int]bool, len(target))
	for _, a := range target {
		inPool[a.ChannelId] = true
		scope[a.ChannelId] = a
	}
	ids := make([]int, 0, len(scope))
	for id := range scope {
		ids = append(ids, id)
	}
	channels, err := routingWeightChannels(ids)
	if err != nil {
		return pool, err
	}
	pathMatches := make(map[int]bool)
	for offset := 0; offset < len(abilities); offset += 500 {
		for _, a := range filterAbilitiesByRequestPathAndModel(abilities[offset:min(offset+500, len(abilities))], path, model) {
			pathMatches[a.ChannelId] = true
		}
	}
	for id, a := range scope {
		var ch *Channel
		if found, ok := channels[id]; ok {
			ch = &found
		}
		row := newCheckedRoutingRow(id, ch, a.Weight, routingAbilityPriority(a))
		row.InPool = inPool[id]
		switch {
		case ch == nil: // The DB selector may draw a stale ability before channel lookup fails.
		case row.InPool:
			row.Reason = "in_pool"
		case !a.Enabled:
			row.Reason = "disabled"
		case excluded[id]:
			row.Reason = "excluded"
		case !pathMatches[id]:
			row.Reason = "path_mismatch"
		default:
			row.Reason = "other_priority"
		}
		pool.rows[id] = row
	}
	return pool, nil
}

// A repeated channel in cache data can win via any of its tickets.
func routingTicketsByChannel(candidates []adaptiveCandidate, tickets []*big.Int) map[int]*big.Int {
	byID := make(map[int]*big.Int, len(candidates))
	for i, c := range candidates {
		if tickets[i] == nil {
			continue
		}
		if prev := byID[c.id]; prev != nil {
			prev.Add(prev, tickets[i])
		} else {
			byID[c.id] = new(big.Int).Set(tickets[i])
		}
	}
	return byID
}

var errInvalidLegacyTickets = errors.New("旧路由规则下的票数超出范围，请检查渠道权重")

func routingChancePercent(n, total *big.Int) *string {
	if total.Sign() <= 0 {
		return nil
	}
	percent := new(big.Rat).SetFrac(n, total)
	percent.Mul(percent, big.NewRat(100, 1))
	value := strings.TrimRight(strings.TrimRight(percent.FloatString(4), "0"), ".")
	if n.Sign() > 0 && percent.Cmp(big.NewRat(1, 10000)) < 0 {
		value = "<0.0001"
	} else if n.Cmp(total) < 0 && percent.Cmp(big.NewRat(999999, 10000)) > 0 {
		value = ">99.9999"
	}
	return &value
}

func (s *adaptiveStore) routingWeightHealth(ids []int, model string, enabled, stream bool) (map[int]RoutingWeightHealth, map[int]adaptiveGrade, time.Time) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now()
	presentation := make(map[int]RoutingWeightHealth, len(ids))
	grades := make(map[int]adaptiveGrade, len(ids))
	for _, id := range ids {
		view := RoutingWeightHealth{State: "no_samples", FailureReasons: make(map[string]int)}
		h := s.liveHealthLocked(adaptiveKey{id, model, stream}, now)
		grade := h.grade()
		if h != nil {
			last := h.last.Unix()
			view.Successes, view.Failures, view.LastSampleAt = h.successes, h.count-h.successes, &last
			view.ProblemCount, view.ProblemPercent = h.problems, 100*float64(h.problems)/float64(h.count)
			for _, sample := range h.samples[:h.count] {
				if !sample.success {
					view.FailureReasons[sample.reason.key()]++
				}
				if sample.slowStart {
					view.SlowStartCount++
				}
				if sample.stall {
					view.StallCount++
				}
				if sample.quickRetry {
					view.QuickRetryCount++
				}
			}
			switch {
			case h.count < adaptiveMinimumSamples:
				view.State = "insufficient"
			case grade.percent < 100:
				view.State = "reduced"
			default:
				view.State = "full"
			}
		}
		if !enabled {
			view.State, grade = "disabled", adaptiveGrade{percent: 100}
		}
		view.Multiplier, view.SmoothnessTier = float64(grade.percent)/100, grade.tier
		presentation[id], grades[id] = view, grade
	}
	return presentation, grades, now
}

var ErrRoutingWeightConflict = errors.New("渠道权重或优先级已变更，请刷新后重试")

// SaveChannelRoutingWeight edits exactly these two fields, including every
// existing ability for the channel, without touching keys, status, or health.
func SaveChannelRoutingWeight(id int, weight uint, priority int64, expectedWeight uint, expectedPriority int64) (string, []string, error) {
	var name string
	fields := make([]string, 0, 2)
	err := DB.Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := lockForUpdate(tx).Select("id", "name", "weight", "priority").First(&ch, id).Error; err != nil {
			return err
		}
		name = ch.Name
		if channelManualRoutingWeight(&ch) != expectedWeight || ch.GetPriority() != expectedPriority {
			return ErrRoutingWeightConflict
		}
		if expectedWeight != weight {
			fields = append(fields, "weight")
		}
		if expectedPriority != priority {
			fields = append(fields, "priority")
		}
		if len(fields) == 0 {
			return nil
		}
		values := map[string]any{"weight": weight, "priority": priority}
		if err := tx.Model(&Channel{}).Where("id = ?", id).Updates(values).Error; err != nil {
			return err
		}
		return tx.Model(&Ability{}).Where("channel_id = ?", id).Updates(values).Error
	})
	if err != nil {
		return "", nil, err
	}
	if len(fields) != 0 {
		InitChannelCache()
	}
	return name, fields, nil
}
