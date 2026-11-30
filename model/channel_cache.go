package model

import (
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

var group2model2channels map[string]map[string][]int // enabled channel
var channelsIDM map[int]*Channel                     // all channels include disabled
// channel2advancedCustomConfig caches parsed Advanced Custom (type 58) configs so
// path-aware selection avoids re-parsing JSON per request. Refreshed on full sync.
var channel2advancedCustomConfig map[int]*dto.AdvancedCustomConfig
var channelSyncLock sync.RWMutex

// Serialize the database read through publication, not just publication.
// A refresh started earlier must not overwrite a later refresh's values.
var channelRebuildLock sync.Mutex

func InitChannelCache() {
	if common.MemoryCacheEnabled && !rebuildChannelCache() {
		return
	}
	// Invalidation acquires updatePricingLock, which may nest channelSyncLock
	// via GetPricing. Do not hold any channel cache lock while invalidating.
	InvalidatePricingCache()
}

func rebuildChannelCache() bool {
	channelRebuildLock.Lock()
	defer channelRebuildLock.Unlock()
	newChannelId2channel := make(map[int]*Channel)
	newChannel2advancedCustomConfig := make(map[int]*dto.AdvancedCustomConfig)
	var channels []*Channel
	if err := DB.Find(&channels).Error; err != nil {
		common.SysLog(fmt.Sprintf("failed to load channels for cache: %v", err))
		return false
	}
	for _, channel := range channels {
		newChannelId2channel[channel.Id] = channel
		if channel.Type == constant.ChannelTypeAdvancedCustom {
			if config := channel.routingAdvancedCustomConfig(); config != nil {
				newChannel2advancedCustomConfig[channel.Id] = config
			}
		}
	}
	var abilities []*Ability
	if err := DB.Find(&abilities).Error; err != nil {
		common.SysLog(fmt.Sprintf("failed to load abilities for channel cache: %v", err))
		return false
	}
	groups := make(map[string]bool)
	for _, ability := range abilities {
		groups[ability.Group] = true
	}
	newGroup2model2channels := make(map[string]map[string][]int)
	for group := range groups {
		newGroup2model2channels[group] = make(map[string][]int)
	}
	for _, channel := range channels {
		if channel.Status != common.ChannelStatusEnabled {
			continue // skip disabled channels
		}
		groups := strings.Split(channel.Group, ",")
		for _, group := range groups {
			if newGroup2model2channels[group] == nil {
				newGroup2model2channels[group] = make(map[string][]int)
			}
			models := strings.Split(channel.Models, ",")
			for _, model := range models {
				if _, ok := newGroup2model2channels[group][model]; !ok {
					newGroup2model2channels[group][model] = make([]int, 0)
				}
				newGroup2model2channels[group][model] = append(newGroup2model2channels[group][model], channel.Id)
			}
		}
	}

	// sort by priority
	for group, model2channels := range newGroup2model2channels {
		for model, channels := range model2channels {
			sort.Slice(channels, func(i, j int) bool {
				return newChannelId2channel[channels[i]].GetPriority() > newChannelId2channel[channels[j]].GetPriority()
			})
			newGroup2model2channels[group][model] = channels
		}
	}

	channelSyncLock.Lock()
	group2model2channels = newGroup2model2channels
	//channelsIDM = newChannelId2channel
	for i, channel := range newChannelId2channel {
		if channel.ChannelInfo.IsMultiKey {
			channel.Keys = channel.GetKeys()
			if channel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
				if oldChannel, ok := channelsIDM[i]; ok {
					// 存在旧的渠道，如果是多key且轮询，保留轮询索引信息
					if oldChannel.ChannelInfo.IsMultiKey && oldChannel.ChannelInfo.MultiKeyMode == constant.MultiKeyModePolling {
						channel.ChannelInfo.MultiKeyPollingIndex = oldChannel.ChannelInfo.MultiKeyPollingIndex
					}
				}
			}
		}
	}
	channelsIDM = newChannelId2channel
	channel2advancedCustomConfig = newChannel2advancedCustomConfig
	channelSyncLock.Unlock()
	common.SysLog("channels synced from database")
	return true
}

func SyncChannelCache(frequency int) {
	for {
		time.Sleep(time.Duration(frequency) * time.Second)
		common.SysLog("syncing channels from database")
		InitChannelCache()
	}
}

func GetRandomSatisfiedChannel(group string, model string, retry int, requestPath string) (*Channel, error) {
	return GetRandomSatisfiedChannelExcluding(group, model, retry, requestPath, nil)
}

// GetRandomSatisfiedChannelExcluding selects normally while omitting channels
// that already failed earlier in the same request.
func GetRandomSatisfiedChannelExcluding(group string, model string, retry int, requestPath string, excluded map[int]bool) (*Channel, error) {
	return GetRandomSatisfiedChannelForExperience(group, model, retry, requestPath, excluded, false)
}

// GetRandomSatisfiedChannelForExperience uses the same stream/nonstream window
// for normal selection and retries. The flag does not change legacy routing.
func GetRandomSatisfiedChannelForExperience(group string, model string, retry int, requestPath string, excluded map[int]bool, stream bool) (*Channel, error) {
	adaptiveEnabled := operation_setting.GetAdaptiveRoutingSetting().Enabled
	if !common.MemoryCacheEnabled {
		return getChannelForExperience(group, model, retry, requestPath, excluded, stream, adaptiveEnabled)
	}

	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	targetChannels, _, err := cachedRoutingPool(group, model, retry, requestPath, excluded, adaptiveEnabled)
	if err != nil || len(targetChannels) == 0 {
		return nil, err
	}
	if adaptiveEnabled {
		id := selectAdaptiveCandidate(cacheRoutingCandidates(targetChannels), model, retry, len(excluded) != 0, stream)
		if id == 0 {
			return nil, nil
		}
		return channelsIDM[id], nil
	}
	if len(targetChannels) == 1 {
		return targetChannels[0], nil
	}
	factor, adjustment, total := legacyCacheRoutingWeights(targetChannels)
	draw := rand.Intn(total)
	for _, channel := range targetChannels {
		draw -= channel.GetWeight()*factor + adjustment
		if draw < 0 {
			return channel, nil
		}
	}
	return nil, errors.New("channel not found")
}

// cachedRoutingPool is used by both the actual draw and the inspector. Caller
// holds channelSyncLock. Model fallback is decided before request exclusions.
func cachedRoutingPool(group, model string, retry int, requestPath string, excluded map[int]bool, adaptive bool) ([]*Channel, string, error) {
	matchedModel := model
	channels := filterChannelsByRequestPathAndModel(group2model2channels[group][model], requestPath, model)
	if len(channels) == 0 {
		normalized := ratio_setting.FormatMatchingModelName(model)
		if normalized != model {
			channels = filterChannelsByRequestPathAndModel(group2model2channels[group][normalized], requestPath, model)
			if len(channels) > 0 {
				matchedModel = normalized
			}
		}
	}
	if len(excluded) > 0 {
		candidates := make([]int, 0, len(channels))
		for _, id := range channels {
			if !excluded[id] {
				candidates = append(candidates, id)
			}
		}
		channels = candidates
		retry = 0
	}
	if len(channels) == 0 {
		return nil, matchedModel, nil
	}
	if adaptive || len(channels) == 1 {
		eligible := make([]*Channel, 0, len(channels))
		// Adaptive routing gives each channel one entry, just like its DB
		// ability. Repeated models/groups in a channel are not extra votes.
		seen := make(map[int]bool, len(channels))
		for _, id := range channels {
			if seen[id] {
				continue
			}
			seen[id] = true
			ch, ok := channelsIDM[id]
			if !ok {
				return nil, matchedModel, fmt.Errorf("数据库一致性错误，渠道# %d 不存在，请联系管理员修复", id)
			}
			eligible = append(eligible, ch)
		}
		return eligible, matchedModel, nil
	}
	uniquePriorities := make(map[int64]bool)
	priorities := make([]int64, 0)
	for _, id := range channels {
		ch, ok := channelsIDM[id]
		if !ok {
			return nil, matchedModel, fmt.Errorf("数据库一致性错误，渠道# %d 不存在，请联系管理员修复", id)
		}
		if priority := ch.GetPriority(); !uniquePriorities[priority] {
			uniquePriorities[priority] = true
			priorities = append(priorities, priority)
		}
	}
	sort.Slice(priorities, func(i, j int) bool { return priorities[i] > priorities[j] })
	targetPriority := priorities[min(retry, len(priorities)-1)]
	var targetChannels []*Channel
	for _, id := range channels {
		if ch := channelsIDM[id]; ch.GetPriority() == targetPriority {
			targetChannels = append(targetChannels, ch)
		}
	}
	return targetChannels, matchedModel, nil
}

func cacheRoutingCandidates(channels []*Channel) []adaptiveCandidate {
	candidates := make([]adaptiveCandidate, 0, len(channels))
	for _, ch := range channels {
		var weight uint
		if ch.Weight != nil {
			weight = *ch.Weight
		}
		candidates = append(candidates, adaptiveCandidate{id: ch.Id, weight: weight, priority: ch.GetPriority()})
	}
	return candidates
}

func legacyCacheRoutingWeights(channels []*Channel) (factor, adjustment, total int) {
	if len(channels) == 1 {
		return 0, 1, 1 // the single legacy cache candidate skips the draw
	}
	var sum int
	for _, channel := range channels {
		sum += channel.GetWeight()
	}
	if sum == 0 {
		return 1, 100, len(channels) * 100
	}
	if sum/len(channels) < 10 {
		return 100, 0, sum * 100
	}
	return 1, 0, sum
}

// filterChannelsByRequestPathAndModel restricts candidates by request path and
// model. Only Advanced Custom (type 58) channels are path-checked: they are kept
// only when one of their configured routes matches requestPath and model. All
// other channel types always pass. When requestPath is empty, filtering is skipped.
// Caller must hold channelSyncLock (read lock). The cached slice is never mutated.
func filterChannelsByRequestPathAndModel(channels []int, requestPath string, model string) []int {
	if requestPath == "" || len(channels) == 0 {
		return channels
	}
	filtered := make([]int, 0, len(channels))
	for _, channelId := range channels {
		if cachedChannelSupportsRouting(channelId, requestPath, model) {
			filtered = append(filtered, channelId)
		}
	}
	return filtered
}

func cachedChannelSupportsRouting(id int, path, model string) bool {
	channel, ok := channelsIDM[id]
	if path == "" || !ok || channel.Type != constant.ChannelTypeAdvancedCustom {
		// Keep missing rows so the existing downstream consistency error is raised.
		return true
	}
	config := channel2advancedCustomConfig[id]
	return config != nil && config.SupportsPathForModel(path, model)
}

func CacheGetChannel(id int) (*Channel, error) {
	if !common.MemoryCacheEnabled {
		return GetChannelById(id, true)
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	c, ok := channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("渠道# %d，已不存在", id)
	}
	return c, nil
}

func CacheGetChannelInfo(id int) (*ChannelInfo, error) {
	if !common.MemoryCacheEnabled {
		channel, err := GetChannelById(id, true)
		if err != nil {
			return nil, err
		}
		return &channel.ChannelInfo, nil
	}
	channelSyncLock.RLock()
	defer channelSyncLock.RUnlock()

	c, ok := channelsIDM[id]
	if !ok {
		return nil, fmt.Errorf("渠道# %d，已不存在", id)
	}
	return &c.ChannelInfo, nil
}

func CacheUpdateChannelStatus(id int, status int) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	defer channelSyncLock.Unlock()
	if channel, ok := channelsIDM[id]; ok {
		channel.Status = status
	}
	if status != common.ChannelStatusEnabled {
		// delete the channel from group2model2channels
		for group, model2channels := range group2model2channels {
			for model, channels := range model2channels {
				for i, channelId := range channels {
					if channelId == id {
						// remove the channel from the slice
						group2model2channels[group][model] = append(channels[:i], channels[i+1:]...)
						break
					}
				}
			}
		}
	}
}

func CacheUpdateChannel(channel *Channel) {
	if !common.MemoryCacheEnabled {
		return
	}
	channelSyncLock.Lock()
	if channel == nil {
		channelSyncLock.Unlock()
		return
	}

	if channelsIDM == nil {
		channelsIDM = make(map[int]*Channel)
	}
	if oldChannel, ok := channelsIDM[channel.Id]; ok {
		logger.LogDebug(nil, "CacheUpdateChannel before: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, oldChannel.ChannelInfo.MultiKeyPollingIndex)
	}
	channelsIDM[channel.Id] = channel
	if channel2advancedCustomConfig == nil {
		channel2advancedCustomConfig = make(map[int]*dto.AdvancedCustomConfig)
	}
	delete(channel2advancedCustomConfig, channel.Id)
	if channel.Type == constant.ChannelTypeAdvancedCustom {
		if config := channel.routingAdvancedCustomConfig(); config != nil {
			channel2advancedCustomConfig[channel.Id] = config
		}
	}
	logger.LogDebug(nil, "CacheUpdateChannel after: id=%d, name=%s, status=%d, polling_index=%d", channel.Id, channel.Name, channel.Status, channel.ChannelInfo.MultiKeyPollingIndex)
	// Lock ordering: do NOT hold channelSyncLock while calling
	// InvalidatePricingCache. GetPricing acquires updatePricingLock first and then
	// channelSyncLock.RLock (via loadPricingAdvancedCustomConfigs); acquiring
	// updatePricingLock while holding channelSyncLock would be an AB-BA deadlock.
	channelSyncLock.Unlock()
	InvalidatePricingCache()
}
