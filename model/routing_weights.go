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
	WindowSize     int                `json:"window_size"`
	MinimumSamples int                `json:"minimum_samples"`
	MatchedModel   string             `json:"matched_model"`
	Priority       *string            `json:"priority"`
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
	State          string         `json:"state"`
	Multiplier     float64        `json:"multiplier"`
	Successes      int            `json:"successes"`
	Failures       int            `json:"failures"`
	LastSampleAt   *int64         `json:"last_sample_at"`
	FailureReasons map[string]int `json:"failure_reasons"`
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
	out := RoutingWeightSnapshot{
		Node: common.GetNodeIdentity().Name, NodeStartedAt: common.StartTime,
		MemoryCache: common.MemoryCacheEnabled, Adaptive: operation_setting.GetAdaptiveRoutingSetting().Enabled,
		WindowSize: adaptiveWindow, MinimumSamples: adaptiveMinimumSamples,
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
	sort.Slice(ids, func(i, j int) bool {
		a, b := pool.rows[ids[i]], pool.rows[ids[j]]
		if a.InPool != b.InPool {
			return a.InPool
		}
		if a.sourcePriority != b.sourcePriority {
			return a.sourcePriority > b.sourcePriority
		}
		return a.ID < b.ID
	})

	health, percentages, now := adaptiveRouting.routingWeightHealth(ids, model, out.Adaptive)
	out.ObservedAt = now.Unix()
	tickets := pool.legacy
	total := new(big.Int)
	var baseline map[int]*big.Int
	var baselineTotal *big.Int
	if out.Adaptive {
		tickets, total = adaptiveRoutingTickets(pool.candidates, func(id int) int64 { return percentages[id] })
		var baselineTickets []*big.Int
		baselineTickets, baselineTotal = adaptiveRoutingTickets(pool.candidates, func(int) int64 { return 100 })
		baseline = routingTicketsByChannel(pool.candidates, baselineTickets)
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
	for _, id := range ids {
		row := pool.rows[id].RoutingWeightRow
		row.Health = health[id]
		if n := byID[id]; n != nil {
			row.Tickets = n.String()
			row.ChancePercent = routingChancePercent(n, total)
			if unadjusted := baseline[id]; unadjusted != nil {
				row.BaselineChancePercent = routingChancePercent(unadjusted, baselineTotal)
			}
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
	target, matched, err := cachedRoutingPool(group, model, retry, path, excluded)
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
	target, priority, err := databaseRoutingPool(group, model, retry, path, excluded)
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

func (s *adaptiveStore) routingWeightHealth(ids []int, model string, enabled bool) (map[int]RoutingWeightHealth, map[int]int64, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	presentation := make(map[int]RoutingWeightHealth, len(ids))
	percentages := make(map[int]int64, len(ids))
	for _, id := range ids {
		view := RoutingWeightHealth{State: "no_samples", Multiplier: 1, FailureReasons: make(map[string]int)}
		percent := int64(100)
		if e := s.entries[adaptiveKey{id, model}]; e != nil {
			h := e.Value.(*adaptiveHealth)
			if now.Sub(h.last) < adaptiveExpiry {
				last := h.last.Unix()
				view.Successes, view.Failures, view.LastSampleAt = h.successes, h.count-h.successes, &last
				for i := 0; i < h.count; i++ {
					if !h.outcomes[i] {
						view.FailureReasons[h.reasons[i].key()]++
					}
				}
				switch {
				case h.count < adaptiveMinimumSamples:
					view.State = "insufficient"
				case h.percent() < 100:
					view.State = "reduced"
				default:
					view.State = "full"
				}
				percent = h.percent()
			}
		}
		if !enabled {
			view.State, percent = "disabled", 100
		}
		view.Multiplier = float64(percent) / 100
		presentation[id], percentages[id] = view, percent
	}
	return presentation, percentages, now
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
