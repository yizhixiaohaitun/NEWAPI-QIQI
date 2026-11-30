package model

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
	Tag       *string `json:"tag" gorm:"index"`
}

type AbilityWithChannel struct {
	Ability
	ChannelType int `json:"channel_type"`
}

func GetAllEnableAbilityWithChannels() ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ?", true).
		Scan(&abilities).Error
	return abilities, err
}

func GetGroupEnabledModels(group string) []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where(commonGroupCol+" = ? and enabled = ?", group, true).Distinct("model").Pluck("model", &models)
	return models
}

func GetEnabledModels() []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where("enabled = ?", true).Distinct("model").Pluck("model", &models)
	return models
}

func GetGroupEnabledModelsExcludingHiddenMappedTargets(group string) []string {
	var abilities []Ability
	DB.Where(commonGroupCol+" = ? and enabled = ?", group, true).Find(&abilities)
	visibleModels, _ := enabledAbilityModelVisibility(abilities)
	return visibleModels
}

func GetHiddenMappedModelTargetsForGroups(groups []string) []string {
	if len(groups) == 0 {
		return []string{}
	}
	var abilities []Ability
	DB.Where(commonGroupCol+" IN ? and enabled = ?", groups, true).Find(&abilities)
	_, hiddenModels := enabledAbilityModelVisibility(abilities)
	return hiddenModels
}

func enabledAbilityModelVisibility(abilities []Ability) ([]string, []string) {
	if len(abilities) == 0 {
		return []string{}, []string{}
	}

	channelIDs := make([]int, 0, len(abilities))
	seenChannelIDs := make(map[int]struct{}, len(abilities))
	for _, ability := range abilities {
		if _, ok := seenChannelIDs[ability.ChannelId]; ok {
			continue
		}
		seenChannelIDs[ability.ChannelId] = struct{}{}
		channelIDs = append(channelIDs, ability.ChannelId)
	}

	var channels []Channel
	if err := DB.Select("id", "model_mapping", "settings").Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
		common.SysLog(fmt.Sprintf("failed to load channel model visibility settings: %v", err))
	}

	hiddenTargetsByChannel := make(map[int]map[string]struct{}, len(channels))
	hiddenTargetCandidates := make([]string, 0)
	seenHiddenTargetCandidates := make(map[string]struct{})
	for _, channel := range channels {
		if !channel.GetOtherSettings().HideMappedModelTargets || channel.ModelMapping == nil || *channel.ModelMapping == "" {
			continue
		}
		modelMapping := make(map[string]string)
		if err := common.UnmarshalJsonStr(*channel.ModelMapping, &modelMapping); err != nil {
			common.SysLog(fmt.Sprintf("failed to parse model mapping for list visibility: channel_id=%d, error=%v", channel.Id, err))
			continue
		}
		hiddenTargets := make(map[string]struct{}, len(modelMapping))
		for source, target := range modelMapping {
			if target != "" && source != target {
				hiddenTargets[target] = struct{}{}
				if _, seen := seenHiddenTargetCandidates[target]; !seen {
					seenHiddenTargetCandidates[target] = struct{}{}
					hiddenTargetCandidates = append(hiddenTargetCandidates, target)
				}
			}
		}
		hiddenTargetsByChannel[channel.Id] = hiddenTargets
	}

	visibleModels := make([]string, 0, len(abilities))
	seenVisibleModels := make(map[string]struct{}, len(abilities))
	for _, ability := range abilities {
		if hiddenTargets, ok := hiddenTargetsByChannel[ability.ChannelId]; ok {
			if _, hidden := hiddenTargets[ability.Model]; hidden {
				continue
			}
		}
		if _, seen := seenVisibleModels[ability.Model]; seen {
			continue
		}
		seenVisibleModels[ability.Model] = struct{}{}
		visibleModels = append(visibleModels, ability.Model)
	}

	hiddenModels := make([]string, 0, len(hiddenTargetCandidates))
	for _, modelName := range hiddenTargetCandidates {
		if _, visible := seenVisibleModels[modelName]; !visible {
			hiddenModels = append(hiddenModels, modelName)
		}
	}
	return visibleModels, hiddenModels
}

func GetAllEnableAbilities() []Ability {
	var abilities []Ability
	DB.Find(&abilities, "enabled = ?", true)
	return abilities
}

var errRoutingPriorityMissing = errors.New("数据库一致性被破坏")

func getPriority(group string, model string, retry int) (int, error) {

	var priorities []int
	err := DB.Model(&Ability{}).
		Select("DISTINCT(priority)").
		Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true).
		Order("priority DESC").              // 按优先级降序排序
		Pluck("priority", &priorities).Error // Pluck用于将查询的结果直接扫描到一个切片中

	if err != nil {
		// 处理错误
		return 0, err
	}

	if len(priorities) == 0 {
		// 如果没有查询到优先级，则返回错误
		return 0, errRoutingPriorityMissing
	}

	// 确定要使用的优先级
	var priorityToUse int
	if retry >= len(priorities) {
		// 如果重试次数大于优先级数，则使用最小的优先级
		priorityToUse = priorities[len(priorities)-1]
	} else {
		priorityToUse = priorities[retry]
	}
	return priorityToUse, nil
}

func getChannelQuery(group string, model string, retry int) (*gorm.DB, error) {
	maxPrioritySubQuery := DB.Model(&Ability{}).Select("MAX(priority)").Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true)
	channelQuery := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = (?)", group, model, true, maxPrioritySubQuery)
	if retry != 0 {
		priority, err := getPriority(group, model, retry)
		if err != nil {
			return nil, err
		} else {
			channelQuery = DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = ?", group, model, true, priority)
		}
	}

	return channelQuery, nil
}

func GetChannel(group string, model string, retry int, requestPath string) (*Channel, error) {
	return GetChannelExcluding(group, model, retry, requestPath, nil)
}

// GetChannelExcluding is the database-backed equivalent of the cache selector
// with request-local failed channel filtering.
func GetChannelExcluding(group string, model string, retry int, requestPath string, excluded map[int]bool) (*Channel, error) {
	return getChannelForExperience(group, model, retry, requestPath, excluded, false, operation_setting.GetAdaptiveRoutingSetting().Enabled)
}

func getChannelForExperience(group string, model string, retry int, requestPath string, excluded map[int]bool, stream, adaptiveEnabled bool) (*Channel, error) {
	abilities, _, err := databaseRoutingPool(group, model, retry, requestPath, excluded, adaptiveEnabled)
	if err != nil || len(abilities) == 0 {
		return nil, err
	}
	var id int
	if adaptiveEnabled {
		id = selectAdaptiveCandidate(abilityRoutingCandidates(abilities), model, retry, len(excluded) != 0, stream)
	} else {
		var total uint
		for i := range abilities {
			total += legacyDBRoutingTickets(abilities, i)
		}
		draw := common.GetRandomInt(int(total))
		for i, ability := range abilities {
			draw -= int(legacyDBRoutingTickets(abilities, i))
			if draw < 0 {
				id = ability.ChannelId
				break
			}
		}
	}
	if id == 0 {
		return nil, nil
	}
	channel := Channel{Id: id}
	err = DB.First(&channel, "id = ?", id).Error
	return &channel, err
}

// Legacy DB routing without exclusions chooses manual priority before filtering
// paths. Adaptive routing needs all eligible priorities to rank by smoothness.
func databaseRoutingPool(group, model string, retry int, requestPath string, excluded map[int]bool, adaptive bool) ([]Ability, *int64, error) {
	var abilities []Ability
	var err error
	var channelQuery *gorm.DB
	if adaptive || len(excluded) > 0 {
		excludedIDs := make([]int, 0, len(excluded))
		for channelID, isExcluded := range excluded {
			if isExcluded {
				excludedIDs = append(excludedIDs, channelID)
			}
		}
		// Path compatibility depends on channel configuration, so fetch every
		// unfailed ability first. The highest remaining compatible priority is
		// chosen after filterAbilitiesByRequestPathAndModel below.
		channelQuery = DB.Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true)
		if len(excludedIDs) > 0 {
			channelQuery = channelQuery.Where("channel_id NOT IN ?", excludedIDs)
		}
	} else {
		channelQuery, err = getChannelQuery(group, model, retry)
	}
	if err != nil {
		return nil, nil, err
	}
	// Keep the original query order: the legacy draw assigns its boundary
	// ticket according to the order returned by this statement.
	err = channelQuery.Order("weight DESC").Find(&abilities).Error
	if err != nil {
		return nil, nil, err
	}
	var priority *int64
	if !adaptive && len(abilities) > 0 && len(excluded) == 0 {
		value := routingAbilityPriority(abilities[0])
		priority = &value
	}
	abilities = filterAbilitiesByRequestPathAndModel(abilities, requestPath, model)
	if !adaptive && len(excluded) != 0 {
		for _, ability := range abilities {
			value := routingAbilityPriority(ability)
			if priority == nil || value > *priority {
				priority = &value
			}
		}
		pool := abilities[:0]
		for _, ability := range abilities {
			if routingAbilityPriority(ability) == *priority {
				pool = append(pool, ability)
			}
		}
		abilities = pool
	}
	return abilities, priority, nil
}

func routingAbilityPriority(ability Ability) int64 {
	if ability.Priority != nil {
		return *ability.Priority
	}
	return 0
}

func abilityRoutingCandidates(abilities []Ability) []adaptiveCandidate {
	candidates := make([]adaptiveCandidate, 0, len(abilities))
	for _, ability := range abilities {
		candidates = append(candidates, adaptiveCandidate{id: ability.ChannelId, weight: ability.Weight, priority: routingAbilityPriority(ability)})
	}
	return candidates
}

// The old DB draw starts at 0 and stopped at <= 0 after subtracting
// Weight+10. These tickets are equivalent for exactly that returned order:
// when there is more than one row, the first gets one from the last.
func legacyDBRoutingTickets(abilities []Ability, i int) uint {
	tickets := abilities[i].Weight + 10
	if len(abilities) > 1 {
		if i == 0 {
			tickets++
		} else if i == len(abilities)-1 {
			tickets--
		}
	}
	return tickets
}

// filterAbilitiesByRequestPathAndModel restricts candidates by request path and
// model for the DB (non-memory-cache) selection path. Only Advanced Custom
// (type 58) channels are path-checked: kept only when one of their routes matches
// requestPath and model; all other channel types always pass. When requestPath is
// empty, filtering is skipped.
func filterAbilitiesByRequestPathAndModel(abilities []Ability, requestPath string, model string) []Ability {
	if requestPath == "" || len(abilities) == 0 {
		return abilities
	}

	channelIds := make([]int, 0, len(abilities))
	seen := make(map[int]struct{}, len(abilities))
	for _, ability := range abilities {
		if _, ok := seen[ability.ChannelId]; ok {
			continue
		}
		seen[ability.ChannelId] = struct{}{}
		channelIds = append(channelIds, ability.ChannelId)
	}

	var channels []*Channel
	for offset := 0; offset < len(channelIds); offset += 500 {
		var batch []*Channel
		if err := DB.Select("id", "type", "settings").Where("id IN ?", channelIds[offset:min(offset+500, len(channelIds))]).Find(&batch).Error; err != nil {
			// Keep the pre-existing lookup-error fallback.
			return abilities
		}
		channels = append(channels, batch...)
	}

	advancedConfigs := make(map[int]*dto.AdvancedCustomConfig)
	for _, channel := range channels {
		if channel.Type == constant.ChannelTypeAdvancedCustom {
			advancedConfigs[channel.Id] = channel.routingAdvancedCustomConfig()
		}
	}

	filtered := make([]Ability, 0, len(abilities))
	for _, ability := range abilities {
		config, isAdvancedCustom := advancedConfigs[ability.ChannelId]
		if !isAdvancedCustom {
			filtered = append(filtered, ability)
			continue
		}
		if config != nil && config.SupportsPathForModel(requestPath, model) {
			filtered = append(filtered, ability)
		}
	}
	return filtered
}

func (channel *Channel) AddAbilities(tx *gorm.DB) error {
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range groups_ {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}
	if len(abilities) == 0 {
		return nil
	}
	// choose DB or provided tx
	useDB := DB
	if tx != nil {
		useDB = tx
	}
	for _, chunk := range lo.Chunk(abilities, 50) {
		err := useDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (channel *Channel) DeleteAbilities() error {
	return DB.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
}

// UpdateAbilities updates abilities of this channel.
// Make sure the channel is completed before calling this function.
func (channel *Channel) UpdateAbilities(tx *gorm.DB) error {
	isNewTx := false
	// 如果没有传入事务，创建新的事务
	if tx == nil {
		tx = DB.Begin()
		if tx.Error != nil {
			return tx.Error
		}
		isNewTx = true
		defer func() {
			if r := recover(); r != nil {
				tx.Rollback()
			}
		}()
	}

	// First delete all abilities of this channel
	err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	if err != nil {
		if isNewTx {
			tx.Rollback()
		}
		return err
	}

	// Then add new abilities
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range groups_ {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}

	if len(abilities) > 0 {
		for _, chunk := range lo.Chunk(abilities, 50) {
			err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
			if err != nil {
				if isNewTx {
					tx.Rollback()
				}
				return err
			}
		}
	}

	// 如果是新创建的事务，需要提交
	if isNewTx {
		return tx.Commit().Error
	}

	return nil
}

func UpdateAbilityStatus(channelId int, status bool) error {
	return DB.Model(&Ability{}).Where("channel_id = ?", channelId).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityStatusByTag(tag string, status bool) error {
	return DB.Model(&Ability{}).Where("tag = ?", tag).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityByTag(tag string, newTag *string, priority *int64, weight *uint) error {
	ability := Ability{}
	if newTag != nil {
		ability.Tag = newTag
	}
	if priority != nil {
		ability.Priority = priority
	}
	if weight != nil {
		ability.Weight = *weight
	}
	return DB.Model(&Ability{}).Where("tag = ?", tag).Updates(ability).Error
}

var fixLock = sync.Mutex{}

func FixAbility() (int, int, error) {
	lock := fixLock.TryLock()
	if !lock {
		return 0, 0, errors.New("已经有一个修复任务在运行中，请稍后再试")
	}
	defer fixLock.Unlock()

	// truncate abilities table
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		err := DB.Exec("DELETE FROM abilities").Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Delete abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	} else {
		err := DB.Exec("TRUNCATE TABLE abilities").Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Truncate abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	}
	var channels []*Channel
	// Find all channels
	err := DB.Model(&Channel{}).Find(&channels).Error
	if err != nil {
		return 0, 0, err
	}
	if len(channels) == 0 {
		return 0, 0, nil
	}
	successCount := 0
	failCount := 0
	for _, chunk := range lo.Chunk(channels, 50) {
		ids := lo.Map(chunk, func(c *Channel, _ int) int { return c.Id })
		// Delete all abilities of this channel
		err = DB.Where("channel_id IN ?", ids).Delete(&Ability{}).Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Delete abilities failed: %s", err.Error()))
			failCount += len(chunk)
			continue
		}
		// Then add new abilities
		for _, channel := range chunk {
			err = channel.AddAbilities(nil)
			if err != nil {
				common.SysLog(fmt.Sprintf("Add abilities for channel %d failed: %s", channel.Id, err.Error()))
				failCount++
			} else {
				successCount++
			}
		}
	}
	InitChannelCache()
	return successCount, failCount, nil
}
