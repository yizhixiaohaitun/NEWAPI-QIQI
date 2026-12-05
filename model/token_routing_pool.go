package model

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm/clause"
)

// TokenRoutingPool returns enabled, path-compatible channels without request-specific restrictions.
func TokenRoutingPool(group, modelName, path string) ([]*Channel, error) {
	return FilteredTokenRoutingPool(group, modelName, path, nil)
}

// FilteredTokenRoutingPool prefers eligible exact model matches, then retries with the
// normalized model name. The predicate must be read-only and must not mutate channels.
func FilteredTokenRoutingPool(group, modelName, path string, allow func(*Channel) bool) ([]*Channel, error) {
	load := dbTokenRoutingPool
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()
		load = cachedTokenRoutingPool
	}
	channels, err := load(group, modelName, modelName, path, allow)
	if err != nil || len(channels) > 0 {
		return channels, err
	}
	if normalized := ratio_setting.FormatMatchingModelName(modelName); normalized != modelName {
		return load(group, normalized, modelName, path, allow)
	}
	return channels, nil
}

func dbTokenRoutingPool(group, listedModel, modelName, path string, allow func(*Channel) bool) ([]*Channel, error) {
	ids := DB.Model(&Ability{}).Select("channel_id").Where(clause.Eq{Column: clause.Column{Name: "group"}, Value: group}).Where("model = ? AND enabled = ?", listedModel, true)
	var channels []*Channel
	if err := DB.Where("id IN (?) AND status = ?", ids, common.ChannelStatusEnabled).Order("id ASC").Find(&channels).Error; err != nil {
		return nil, err
	}
	eligible := channels[:0]
	for _, ch := range channels {
		if allow != nil && !allow(ch) {
			continue
		}
		if path != "" && ch.Type == constant.ChannelTypeAdvancedCustom {
			var settings dto.ChannelOtherSettings
			if json.Unmarshal([]byte(ch.OtherSettings), &settings) != nil || settings.AdvancedCustom == nil || !settings.AdvancedCustom.SupportsPathForModel(path, modelName) {
				continue
			}
		}
		eligible = append(eligible, ch)
	}
	return eligible, nil
}

// Caller holds channelSyncLock. Never invoke settings-repair getters while scanning.
func cachedTokenRoutingPool(group, listedModel, modelName, path string, allow func(*Channel) bool) ([]*Channel, error) {
	ids := group2model2channels[group][listedModel]
	eligible := make([]*Channel, 0, len(ids))
	seen := make(map[int]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		ch, ok := channelsIDM[id]
		if !ok {
			return nil, fmt.Errorf("数据库一致性错误，渠道# %d 不存在，请联系管理员修复", id)
		}
		if ch.Status != common.ChannelStatusEnabled || (allow != nil && !allow(ch)) {
			continue
		}
		if path != "" && ch.Type == constant.ChannelTypeAdvancedCustom {
			var settings dto.ChannelOtherSettings
			if json.Unmarshal([]byte(ch.OtherSettings), &settings) != nil || settings.AdvancedCustom == nil || !settings.AdvancedCustom.SupportsPathForModel(path, modelName) {
				continue
			}
		}
		eligible = append(eligible, ch)
	}
	return eligible, nil
}

// DrawTokenRoutingChannel keeps the legacy priority/weight behavior for a custom-route
// candidate set; it intentionally does not use global adaptive-routing policy.
func DrawTokenRoutingChannel(pool []*Channel, retry int) *Channel {
	if len(pool) == 0 {
		return nil
	}
	priorities := make([]int64, 0, len(pool))
	seen := make(map[int64]bool)
	for _, ch := range pool {
		p := ch.GetPriority()
		if !seen[p] {
			seen[p] = true
			priorities = append(priorities, p)
		}
	}
	sort.Slice(priorities, func(i, j int) bool { return priorities[i] > priorities[j] })
	if retry < 0 {
		retry = 0
	}
	if retry >= len(priorities) {
		retry = len(priorities) - 1
	}
	priority := priorities[retry]
	var eligible []*Channel
	total := 0
	for _, ch := range pool {
		if ch.GetPriority() == priority {
			eligible = append(eligible, ch)
			total += ch.GetWeight()
		}
	}
	factor, adjust := 1, 0
	if total == 0 {
		total = len(eligible) * 100
		adjust = 100
	} else if len(eligible) > 0 && total/len(eligible) < 10 {
		factor = 100
		total *= factor
	}
	if total <= 0 {
		return nil
	}
	draw := rand.Intn(total)
	for _, ch := range eligible {
		draw -= ch.GetWeight()*factor + adjust
		if draw < 0 {
			return ch
		}
	}
	return nil
}

// PublishedTokenRoutingProviders lists only explicit public provider slugs from
// enabled abilities; it never exposes channel names, endpoints or credentials.
func PublishedTokenRoutingProviders(groups []string) ([]string, error) {
	providers := make([]string, 0)
	if len(groups) == 0 {
		return providers, nil
	}
	values := make([]any, len(groups))
	for i, g := range groups {
		values[i] = g
	}
	ids := DB.Model(&Ability{}).Select("channel_id").Where(clause.IN{Column: clause.Column{Name: "group"}, Values: values}).Where("enabled = ?", true)
	var tags []string
	if err := DB.Model(&Channel{}).Where("id IN (?) AND status = ? AND tag IS NOT NULL", ids, common.ChannelStatusEnabled).Distinct("tag").Pluck("tag", &tags).Error; err != nil {
		return nil, err
	}
	seen := make(map[string]bool)
	for _, tag := range tags {
		if p := (&Channel{Tag: &tag}).TokenRoutingProvider(); p != "" && !seen[p] {
			seen[p] = true
			providers = append(providers, p)
		}
	}
	sort.Strings(providers)
	return providers, nil
}
