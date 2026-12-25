package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

// Resolve aliases in bulk only when refreshing the catalog. Never publish
// a single alias rate when different routes charge different prices.
func catalogVoiceRates(abilities []AbilityWithChannel) map[string]types.VoiceRate {
	var channels []Channel
	mappings := make(map[int]map[string]string)
	if err := DB.Select("id", "model_mapping").Where("type = ? AND model_mapping IS NOT NULL", constant.ChannelTypeOpenAI).Find(&channels).Error; err == nil {
		for _, ch := range channels {
			var m map[string]string
			if raw := ch.GetModelMapping(); raw != "" && common.UnmarshalJsonStr(raw, &m) == nil {
				mappings[ch.Id] = m
			}
		}
	}
	rates := make(map[string]types.VoiceRate)
	mixed := make(map[string]bool)
	for _, ability := range abilities {
		public := ability.Model
		rate, ok := types.VoiceRateFor(public)
		if !ok {
			m, target := mappings[ability.ChannelId], public
			for hops := 0; hops < len(m); hops++ {
				next := m[target]
				if next == "" || next == target {
					break
				}
				target = next
			}
			rate, ok = types.VoiceRateFor(target)
		}
		if prev, seen := rates[public]; !ok || (seen && prev != rate) {
			mixed[public] = true
			continue
		}
		rates[public] = rate
	}
	for name := range mixed {
		delete(rates, name)
	}
	return rates
}
