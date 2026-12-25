package helper

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// VoicePrice deliberately does not consult legacy per-call/token prices.
func VoicePrice(c *gin.Context, info *relaycommon.RelayInfo) (types.PriceData, error) {
	// A cross-mapped model must never apply WebRTC's startup fee to hearing.
	model := types.LiveVoiceModel
	if info.RealtimeTranscription {
		model = types.LiveTranscribeModel
	}
	if info.OriginModelName != model && (info.ChannelMeta == nil || info.UpstreamModelName != model) {
		return types.PriceData{}, errors.New("invalid model for voice transport")
	}
	rate, ok := types.VoiceRateFor(model)
	group := HandleGroupRatio(c, info)
	unit := common.QuotaPerUnit
	if !ok || unit <= 0 || math.IsNaN(unit) || math.IsInf(unit, 0) || group.GroupRatio < 0 || math.IsNaN(group.GroupRatio) || math.IsInf(group.GroupRatio, 0) {
		return types.PriceData{}, errors.New("invalid voice pricing")
	}
	enabled, factor := requestFestivalDiscount(info)
	price := types.PriceData{
		Voice:                   &types.VoicePriceSnapshot{VoiceRate: rate, QuotaPerUnit: unit},
		GroupRatioInfo:          group,
		FestivalDiscountEnabled: enabled, FestivalDiscountFactor: factor,
		FreeModel: group.GroupRatio == 0,
	}
	// This is a hold, not a separate connection fee.
	quota, clamp := price.VoiceQuota(float64(max(1, rate.MinimumSeconds)), 0)
	if clamp != nil {
		return types.PriceData{}, clamp
	}
	price.QuotaToPreConsume = quota
	info.PriceData = price
	return price, nil
}
