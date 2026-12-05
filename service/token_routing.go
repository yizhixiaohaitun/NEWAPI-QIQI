package service

import (
	"maps"
	"slices"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
)

const tokenRoutingContext = "token_custom_routing"

func SetTokenRouting(c *gin.Context, routing *model.TokenRouting) {
	if c != nil {
		c.Set(tokenRoutingContext, routing)
	}
}
func GetTokenRouting(c *gin.Context) *model.TokenRouting {
	if c == nil {
		return nil
	}
	v, _ := c.Get(tokenRoutingContext)
	route, _ := v.(*model.TokenRouting)
	return route
}

// TokenRoutingGroups returns only concrete configured groups the user may use.
func TokenRoutingGroups(userGroup string, requested []string) []string {
	allowed := GetUserUsableGroups(userGroup)
	if requested == nil {
		requested = slices.Sorted(maps.Keys(allowed))
	}
	groups := make([]string, 0, len(requested))
	for _, group := range requested {
		if _, ok := allowed[group]; ok && group != "auto" && ratio_setting.ContainsGroupRatio(group) {
			groups = append(groups, group)
		}
	}
	return groups
}
func ResolveTokenRoutingGroups(userGroup string, route *model.TokenRouting) []string {
	requested := route.Groups
	if len(requested) == 0 {
		if route.Mode == model.TokenRouteModeSpecific {
			return nil
		}
		requested = nil
	}
	groups := TokenRoutingGroups(userGroup, requested)
	if len(route.ExcludedGroups) == 0 {
		return groups
	}
	return slices.DeleteFunc(groups, func(group string) bool { return slices.Contains(route.ExcludedGroups, group) })
}
func TokenRoutingAllowsChannel(route *model.TokenRouting, channel *model.Channel) bool {
	if route == nil || channel == nil {
		return false
	}
	return route.AllowsChannel(channel)
}

type tokenRoutingBucket struct {
	group         string
	providerIndex int
	price         float64
	channels      []*model.Channel
}

func rankTokenRoutingExperience(buckets []tokenRoutingBucket, modelName, strategy string, stream bool) []tokenRoutingBucket {
	if strategy != model.TokenRouteLatency && strategy != model.TokenRouteStability && strategy != model.TokenRouteThroughput {
		return buckets
	}
	type measured struct {
		bucket tokenRoutingBucket
		score  float64
		id     int
	}
	var ranked []measured
	seen := map[int]bool{}
	for _, b := range buckets {
		for _, ch := range b.channels {
			if seen[ch.Id] {
				continue
			}
			seen[ch.Id] = true
			if score, ok := model.TokenRoutingExperience(ch.Id, modelName, strategy, stream, time.Now()); ok {
				ranked = append(ranked, measured{tokenRoutingBucket{group: b.group, providerIndex: b.providerIndex, channels: []*model.Channel{ch}}, score, ch.Id})
			}
		}
	}
	if len(ranked) == 0 {
		return buckets
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].score > ranked[j].score })
	result := make([]tokenRoutingBucket, 0, len(ranked)+len(buckets))
	measuredIDs := map[int]bool{}
	for _, m := range ranked {
		measuredIDs[m.id] = true
		result = append(result, m.bucket)
	}
	for _, b := range buckets {
		remainder := slices.DeleteFunc(slices.Clone(b.channels), func(ch *model.Channel) bool { return measuredIDs[ch.Id] })
		if len(remainder) > 0 {
			b.channels = remainder
			result = append(result, b)
		}
	}
	return result
}

// MatchTokenRoutingChannel checks affinity/resource continuity against the same
// allowlist and currently usable groups as fresh custom-key selection.
func MatchTokenRoutingChannel(c *gin.Context, route *model.TokenRouting, channel *model.Channel, modelName string) string {
	if channel == nil || channel.Status != common.ChannelStatusEnabled || !TokenRoutingAllowsChannel(route, channel) {
		return ""
	}
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	return selectTokenRoutingGroup(
		ResolveTokenRoutingGroups(userGroup, route),
		route.Strategy,
		func(group string) bool { return model.IsChannelEnabledForGroupModel(group, modelName, channel.Id) },
		func(group string) float64 { return tokenRouteGroupPrice(userGroup, group) },
	)
}

func selectTokenRoutingGroup(groups []string, strategy string, eligible func(string) bool, price func(string) float64) string {
	matched := make([]string, 0, len(groups))
	for _, group := range groups {
		if eligible(group) {
			matched = append(matched, group)
		}
	}
	if len(matched) == 0 {
		return ""
	}
	// Price routing chooses the cheapest group that can actually serve this
	// locked channel. Other strategies retain their configured candidate order.
	if strategy == model.TokenRoutePrice {
		best := matched[0]
		bestRatio := price(best)
		for _, group := range matched[1:] {
			if ratio := price(group); ratio < bestRatio {
				best, bestRatio = group, ratio
			}
		}
		return best
	}
	return matched[0]
}

func tokenRouteGroupPrice(userGroup, group string) float64 {
	if ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
		return ratio
	}
	return ratio_setting.GetGroupRatio(group)
}
func selectTokenRoute(p *RetryParam, route *model.TokenRouting, failed map[int]bool) (*model.Channel, string, error) {
	userGroup := common.GetContextKeyString(p.Ctx, constant.ContextKeyUserGroup)
	groups := ResolveTokenRoutingGroups(userGroup, route)
	allow := func(ch *model.Channel) bool { return !failed[ch.Id] && TokenRoutingAllowsChannel(route, ch) }
	var buckets []tokenRoutingBucket
	for _, group := range groups {
		pool, err := model.FilteredTokenRoutingPool(group, p.ModelName, p.RequestPath, allow)
		if err != nil {
			return nil, p.TokenGroup, err
		}
		byProvider := map[int][]*model.Channel{}
		for _, ch := range pool {
			index := 0
			if route.Mode == model.TokenRouteModeSpecific {
				index = slices.Index(route.Providers, ch.TokenRoutingProvider())
				if index < 0 {
					continue
				}
			}
			byProvider[index] = append(byProvider[index], ch)
		}
		indices := make([]int, 0, len(byProvider))
		for index := range byProvider {
			indices = append(indices, index)
		}
		sort.Ints(indices)
		for _, index := range indices {
			buckets = append(buckets, tokenRoutingBucket{group: group, providerIndex: index, price: tokenRouteGroupPrice(userGroup, group), channels: byProvider[index]})
		}
	}
	if route.Mode == model.TokenRouteModeSpecific {
		sort.SliceStable(buckets, func(i, j int) bool { return buckets[i].providerIndex < buckets[j].providerIndex })
	} else if route.Strategy == model.TokenRoutePrice {
		sort.SliceStable(buckets, func(i, j int) bool { return buckets[i].price < buckets[j].price })
	}
	if len(buckets) == 0 {
		return nil, p.TokenGroup, nil
	}
	attempts := []int{0}
	if p.GetRetry() == 1 && p.FirstFailedMultiKeyChannelID > 0 {
		attempts = []int{p.FirstFailedMultiKeyChannelID, 0}
	}
	for _, omit := range attempts {
		working := make([]tokenRoutingBucket, 0, len(buckets))
		for _, bucket := range buckets {
			if omit > 0 {
				bucket.channels = slices.DeleteFunc(slices.Clone(bucket.channels), func(ch *model.Channel) bool { return ch.Id == omit })
			}
			if len(bucket.channels) > 0 {
				working = append(working, bucket)
			}
		}
		if route.Mode == model.TokenRouteModeAuto {
			working = rankTokenRoutingExperience(working, p.ModelName, route.Strategy, p.Stream)
		}
		for _, bucket := range working {
			excluded := len(failed) > 0 || omit > 0 || bucket.group != common.GetContextKeyString(p.Ctx, constant.ContextKeyAutoGroup)
			retry := p.GetRetry()
			if excluded {
				retry = 0
			}
			channel := model.DrawTokenRoutingChannel(bucket.channels, retry)
			if channel != nil {
				common.SetContextKey(p.Ctx, constant.ContextKeyAutoGroup, bucket.group)
				return channel, bucket.group, nil
			}
		}
	}
	return nil, p.TokenGroup, nil
}
