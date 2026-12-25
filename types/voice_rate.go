package types

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

// VoiceRate is the base USD rate, before group pricing and discounts. Keep
// the public catalog and metered routes on the same exact model allowlist.
type VoiceRate struct {
	PricePerMinute        float64 `json:"price_per_minute,omitempty"`
	StandbyPricePerMinute float64 `json:"standby_price_per_minute,omitempty"`
	MinimumSeconds        int     `json:"minimum_seconds,omitempty"`
}

const (
	LiveTranscribeModel = "gpt-live-transcribe"
	LiveVoiceModel      = "gpt-live-1.2"
)

func VoiceRateFor(model string) (VoiceRate, bool) {
	switch model {
	case LiveTranscribeModel:
		return VoiceRate{PricePerMinute: 0.017}, true
	case LiveVoiceModel:
		return VoiceRate{PricePerMinute: 0.05, StandbyPricePerMinute: 0.02, MinimumSeconds: 15}, true
	default:
		return VoiceRate{}, false
	}
}

// VoicePriceSnapshot freezes the quota conversion for the whole connection.
type VoicePriceSnapshot struct {
	VoiceRate
	QuotaPerUnit float64
}

// VoiceQuota takes validated, cumulative seconds (not per-event deltas).
// Combine rates before rounding, including fractional transcription seconds.
func (p *PriceData) VoiceQuota(active, paused float64) (int, *common.QuotaClamp) {
	if p.FreeModel || active+paused == 0 {
		return 0, nil
	}
	v := p.Voice
	amount := decimal.NewFromFloat(active).Mul(decimal.NewFromFloat(v.PricePerMinute)).
		Add(decimal.NewFromFloat(paused).Mul(decimal.NewFromFloat(v.StandbyPricePerMinute))).
		Mul(decimal.NewFromFloat(v.QuotaPerUnit)).
		Mul(decimal.NewFromFloat(p.GroupRatioInfo.GroupRatio)).
		Mul(decimal.NewFromFloat(p.ConsumptionDiscountMultiplier()))
	quota, clamp := common.QuotaFromDecimalChecked(amount.DivRound(decimal.NewFromInt(60), 0))
	if clamp != nil {
		return quota, clamp
	}
	return max(1, quota), nil
}
