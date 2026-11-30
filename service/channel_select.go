package service

import (
	"errors"
	"maps"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
)

type RetryParam struct {
	Ctx         *gin.Context
	TokenGroup  string
	ModelName   string
	RequestPath string
	Stream      bool
	Retry       *int

	// A selection preference for the first adaptive retry, not a hard exclusion.
	FirstFailedMultiKeyChannelID int
}

func (p *RetryParam) GetRetry() int {
	if p.Retry == nil {
		return 0
	}
	return *p.Retry
}

func (p *RetryParam) SetRetry(retry int) {
	p.Retry = &retry
}

// MarkChannelFailed prevents a request retry from selecting the same failed
// single-key upstream channel again, including through an overlapping auto group.
func MarkChannelFailed(c *gin.Context, channelID int) {
	if c == nil || channelID <= 0 {
		return
	}
	failed := make(map[int]bool)
	if value, exists := common.GetContextKey(c, constant.ContextKeyFailedChannels); exists {
		if existing, ok := value.(map[int]bool); ok {
			for id, isFailed := range existing {
				failed[id] = isFailed
			}
		}
	}
	failed[channelID] = true
	common.SetContextKey(c, constant.ContextKeyFailedChannels, failed)
}

func (p *RetryParam) IncreaseRetry() bool {
	if p.Retry == nil {
		p.Retry = new(int)
	}
	if *p.Retry == int(^uint(0)>>1) {
		return false
	}
	*p.Retry++
	return true
}

func (p *RetryParam) selectFromGroup(group string, priorityRetry int, failedChannels map[int]bool) (*model.Channel, error) {
	channel, err := model.GetRandomSatisfiedChannelForExperience(group, p.ModelName, priorityRetry, p.RequestPath, failedChannels, p.Stream)
	if err != nil || channel == nil || priorityRetry != 1 || channel.Id != p.FirstFailedMultiKeyChannelID ||
		!operation_setting.GetAdaptiveRoutingSetting().Enabled {
		return channel, err
	}

	// The first draw may have been a recovery probe. If advancing tiers picked
	// that same channel again, prefer the best remaining eligible candidate.
	// Do not persist the exclusion: without an alternative, rotate the key.
	preferUntried := maps.Clone(failedChannels)
	preferUntried[channel.Id] = true
	alternative, err := model.GetRandomSatisfiedChannelForExperience(group, p.ModelName, priorityRetry, p.RequestPath, preferUntried, p.Stream)
	if alternative != nil || err != nil {
		return alternative, err
	}
	return channel, nil
}

// CacheGetRandomSatisfiedChannel selects a channel for the requested group.
// For an auto group, the first selection follows the configured group order.
// With cross-group retry enabled, each later attempt starts at the next
// untried group and uses that group's normal first-choice priority. Groups with
// no matching channel are skipped without consuming another controller retry.
func CacheGetRandomSatisfiedChannel(param *RetryParam) (*model.Channel, string, error) {
	selectGroup := param.TokenGroup
	failedChannels := make(map[int]bool)
	if value, exists := common.GetContextKey(param.Ctx, constant.ContextKeyFailedChannels); exists {
		if failed, ok := value.(map[int]bool); ok {
			for channelID, isFailed := range failed {
				failedChannels[channelID] = isFailed
			}
		}
	}
	if param.TokenGroup != "auto" {
		channel, err := param.selectFromGroup(param.TokenGroup, param.GetRetry(), failedChannels)
		if err != nil {
			return nil, param.TokenGroup, err
		}
		return channel, selectGroup, nil
	}

	if len(setting.GetAutoGroups()) == 0 {
		return nil, selectGroup, errors.New("auto groups is not enabled")
	}
	userGroup := common.GetContextKeyString(param.Ctx, constant.ContextKeyUserGroup)
	autoGroups := GetUserAutoGroup(userGroup)
	startGroupIndex := 0
	if value, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex); exists {
		if index, ok := value.(int); ok && index >= 0 && index < len(autoGroups) {
			startGroupIndex = index
		}
	}

	crossGroupRetry := common.GetContextKeyBool(param.Ctx, constant.ContextKeyTokenCrossGroupRetry)
	visitedGroups := make(map[string]bool)
	if value, exists := common.GetContextKey(param.Ctx, constant.ContextKeyAutoGroupVisited); exists {
		if visited, ok := value.(map[string]bool); ok {
			for group, used := range visited {
				visitedGroups[group] = used
			}
		}
	}
	if crossGroupRetry && param.GetRetry() > 0 {
		// Retry from the configured head and skip every group already used by
		// this request. This also handles affinity starting in the middle or at
		// the end without omitting earlier configured groups.
		startGroupIndex = 0
	}

	for i := startGroupIndex; i < len(autoGroups); i++ {
		autoGroup := autoGroups[i]
		if crossGroupRetry && param.GetRetry() > 0 && visitedGroups[autoGroup] {
			continue
		}
		priorityRetry := param.GetRetry()
		if crossGroupRetry || i > startGroupIndex {
			priorityRetry = 0
		}
		logger.LogDebug(param.Ctx, "Auto selecting group: %s, priorityRetry: %d", autoGroup, priorityRetry)

		channel, _ := param.selectFromGroup(autoGroup, priorityRetry, failedChannels)
		if channel == nil {
			logger.LogDebug(param.Ctx, "No available channel in group %s for model %s, trying next group", autoGroup, param.ModelName)
			continue
		}

		visitedGroups[autoGroup] = true
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupVisited, visitedGroups)
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, i)
		common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroup, autoGroup)
		logger.LogDebug(param.Ctx, "Auto selected group: %s", autoGroup)
		return channel, autoGroup, nil
	}

	// Preserve the exhausted position so another call cannot wrap around and
	// hit a previously failed group.
	common.SetContextKey(param.Ctx, constant.ContextKeyAutoGroupIndex, len(autoGroups))
	return nil, selectGroup, nil
}
