package model

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	TokenRouteModeAuto     = "auto"
	TokenRouteModeSpecific = "specific"

	TokenRouteDefault    = "default"
	TokenRoutePrice      = "price"
	TokenRouteLatency    = "latency"
	TokenRouteStability  = "stability"
	TokenRouteThroughput = "throughput"
)

type TokenRouting struct {
	Mode             string   `json:"mode"`
	Groups           []string `json:"groups,omitempty"` // empty in auto mode means all usable groups
	ExcludedGroups   []string `json:"excluded_groups,omitempty"`
	Providers        []string `json:"providers"`
	Strategy         string   `json:"strategy"`
	IgnoredProviders []string `json:"ignored_providers"`
}

var tokenProviderSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,47}$`)

func ParseTokenRouting(raw string) (*TokenRouting, error) {
	if strings.TrimSpace(raw) == "" || strings.TrimSpace(raw) == "null" {
		return nil, nil
	}
	var route TokenRouting
	if err := common.UnmarshalJsonStr(raw, &route); err != nil {
		return nil, fmt.Errorf("无效的 API Key 路由配置: %w", err)
	}
	if route.Mode == "" {
		route.Mode = TokenRouteModeAuto
	}
	if route.Mode != TokenRouteModeAuto && route.Mode != TokenRouteModeSpecific {
		return nil, fmt.Errorf("无效的 API Key 路由模式")
	}
	if route.Strategy == "" {
		route.Strategy = TokenRouteDefault
	}
	switch route.Strategy {
	case TokenRouteDefault, TokenRoutePrice, TokenRouteLatency, TokenRouteStability, TokenRouteThroughput:
	default:
		return nil, fmt.Errorf("无效的 API Key 路由策略")
	}
	if len(route.Groups) > 20 || len(route.Providers) > 50 || len(route.IgnoredProviders) > 50 {
		return nil, fmt.Errorf("路由配置中分组最多 20 个、提供商最多 50 个")
	}
	if len(route.ExcludedGroups) > 50 {
		return nil, fmt.Errorf("最多排除 50 个分组")
	}
	if route.Mode == TokenRouteModeSpecific {
		if len(route.Groups) == 0 {
			return nil, fmt.Errorf("至少选择一个可用分组")
		}
		if len(route.ExcludedGroups) != 0 {
			return nil, fmt.Errorf("仅自动路由可以排除分组")
		}
	}
	var err error
	route.Groups, err = cleanTokenRoutingGroups(route.Groups)
	if err != nil {
		return nil, err
	}
	route.ExcludedGroups, err = cleanTokenRoutingGroups(route.ExcludedGroups)
	if err != nil {
		return nil, err
	}
	route.Providers, err = cleanProviderList(route.Providers)
	if err != nil {
		return nil, err
	}
	route.IgnoredProviders, err = cleanProviderList(route.IgnoredProviders)
	if err != nil {
		return nil, err
	}
	if route.Mode == TokenRouteModeSpecific && len(route.Providers) == 0 {
		return nil, fmt.Errorf("指定提供商模式至少选择一个提供商")
	}
	for _, provider := range route.Providers {
		if slices.Contains(route.IgnoredProviders, provider) {
			return nil, fmt.Errorf("同一个提供商不能同时设为指定和忽略")
		}
	}
	return &route, nil
}

func (r *TokenRouting) AllowsChannel(ch *Channel) bool {
	if r == nil || ch == nil {
		return false
	}
	provider := ch.TokenRoutingProvider()
	return !slices.Contains(r.IgnoredProviders, provider) &&
		(r.Mode != TokenRouteModeSpecific || slices.Contains(r.Providers, provider))
}

func GetTokenRoutingModelVisibility(groups []string, route *TokenRouting) ([]string, []string) {
	if len(groups) == 0 || route == nil {
		return []string{}, []string{}
	}
	var abilities []Ability
	if err := DB.Where(commonGroupCol+" IN ? and enabled = ?", groups, true).Find(&abilities).Error; err != nil {
		common.SysLog(fmt.Sprintf("failed to load abilities for token routing model visibility: %v", err))
		return []string{}, []string{}
	}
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
	if err := DB.Select("id", "status", "tag", "model_mapping", "settings").Where("id IN ?", channelIDs).Find(&channels).Error; err != nil {
		common.SysLog(fmt.Sprintf("failed to load channel routing model visibility: %v", err))
		return []string{}, []string{}
	}

	allowedChannelIDs := make(map[int]struct{}, len(channels))
	for i := range channels {
		ch := &channels[i]
		if ch.Status == common.ChannelStatusEnabled && route.AllowsChannel(ch) {
			allowedChannelIDs[ch.Id] = struct{}{}
		}
	}
	if len(allowedChannelIDs) == 0 {
		return []string{}, []string{}
	}

	filteredAbilities := make([]Ability, 0, len(abilities))
	for _, ability := range abilities {
		if _, ok := allowedChannelIDs[ability.ChannelId]; ok {
			filteredAbilities = append(filteredAbilities, ability)
		}
	}
	return enabledAbilityModelVisibility(filteredAbilities)
}

func GetPreferredTokenRoutingModelOwnerChannelTypes(modelNames []string, groups []string, route *TokenRouting) (map[string]int, error) {
	result := make(map[string]int)
	modelNames = normalizeLookupValues(modelNames)
	groups = normalizeLookupValues(groups)
	if len(modelNames) == 0 || len(groups) == 0 || route == nil {
		return result, nil
	}

	type row struct {
		Model       string
		ChannelType int
		Tag         *string
	}
	var rows []row

	query := DB.Table("abilities").
		Select("abilities.model as model, channels.type as channel_type, channels.tag as tag").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.model IN ? AND abilities."+commonGroupCol+" IN ? AND abilities.enabled = ? AND channels.status = ?", modelNames, groups, true, common.ChannelStatusEnabled).
		Order("COALESCE(abilities.priority, 0) DESC").
		Order("abilities.weight DESC").
		Order("abilities.channel_id ASC")

	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}

	allowed := rows[:0]
	for _, r := range rows {
		if route.AllowsChannel(&Channel{Tag: r.Tag}) {
			allowed = append(allowed, r)
		}
	}
	if route.Mode == TokenRouteModeSpecific {
		sort.SliceStable(allowed, func(i, j int) bool {
			pi := slices.Index(route.Providers, (&Channel{Tag: allowed[i].Tag}).TokenRoutingProvider())
			pj := slices.Index(route.Providers, (&Channel{Tag: allowed[j].Tag}).TokenRoutingProvider())
			return pi < pj
		})
	}

	for _, r := range allowed {
		if _, ok := result[r.Model]; ok {
			continue
		}
		result[r.Model] = r.ChannelType
	}
	return result, nil
}

func cleanTokenRoutingGroups(input []string) ([]string, error) {
	seen := make(map[string]bool, len(input))
	groups := make([]string, 0, len(input))
	for _, group := range input {
		if group == "" || len(group) > 256 || group == "auto" || strings.TrimSpace(group) != group {
			return nil, fmt.Errorf("路由分组必须是具体的可用分组")
		}
		if !seen[group] {
			seen[group] = true
			groups = append(groups, group)
		}
	}
	return groups, nil
}

func cleanProviderList(input []string) ([]string, error) {
	seen := make(map[string]bool, len(input))
	clean := make([]string, 0, len(input))
	for _, provider := range input {
		provider = strings.ToLower(strings.TrimSpace(provider))
		if !tokenProviderSlug.MatchString(provider) {
			return nil, fmt.Errorf("无效的提供商标识")
		}
		if !seen[provider] {
			seen[provider] = true
			clean = append(clean, provider)
		}
	}
	return clean, nil
}

// Only an explicitly published tag is a provider identity. Do not expose
// channel names, API protocol types, endpoint addresses or ordinary admin tags.
func (ch *Channel) TokenRoutingProvider() string {
	slug, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(ch.GetTag())), "provider:")
	if ok && tokenProviderSlug.MatchString(slug) {
		return slug
	}
	return ""
}
