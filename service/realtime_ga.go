package service

import (
	"errors"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/shopspring/decimal"
)

// PrepareRealtimeGA runs after channel selection, including on a legacy -> GA
// retry. A trusted one-shot request must become reservable before dialing.
func PrepareRealtimeGA(info *relaycommon.RelayInfo) error {
	p := info.PriceData
	if p.UsePrice || info.TieredBillingSnapshot != nil || info.Billing == nil {
		return errors.New("realtime GA requires token billing and a billing session")
	}
	for _, r := range []float64{p.ModelRatio, p.GroupRatioInfo.GroupRatio, p.CompletionRatio, p.AudioRatio, p.AudioCompletionRatio, p.ImageRatio, p.CacheRatio} {
		if !(r > 0) || math.IsInf(r, 0) {
			return errors.New("realtime GA requires positive token ratios")
		}
	}
	if s, ok := info.Billing.(*BillingSession); ok {
		s.mu.Lock()
		s.trusted = false
		s.mu.Unlock()
	}
	return reserveRealtimeQuota(info, max(1, p.QuotaToPreConsume))
}

// ReserveRealtimeGA grows the original hold; it never debits through the
// legacy per-response PostConsumeQuota path.
func ReserveRealtimeGA(info *relaycommon.RelayInfo, usage *dto.RealtimeUsage) error {
	return reserveRealtimeQuota(info, realtimeGACharge(info, usage))
}

func realtimeGACharge(info *relaycommon.RelayInfo, u *dto.RealtimeUsage) int {
	p := info.PriceData
	in, out, cached := u.InputTokenDetails, u.OutputTokenDetails, u.CachedDetails
	// Cached tokens are included in the corresponding modality totals.
	price := decimal.NewFromFloat
	count := func(n int) decimal.Decimal { return decimal.NewFromInt(int64(n)) }
	input := func(n, hit int) decimal.Decimal {
		return count(n - hit).Add(count(hit).Mul(price(p.CacheRatio)))
	}
	cost := input(in.TextTokens, cached.TextTokens).
		Add(input(in.AudioTokens, cached.AudioTokens).Mul(price(p.AudioRatio))).
		Add(input(in.ImageTokens, cached.ImageTokens).Mul(price(p.ImageRatio))).
		Add(count(out.TextTokens).Mul(price(p.CompletionRatio))).
		Add(count(out.AudioTokens).Mul(price(p.AudioRatio)).Mul(price(p.AudioCompletionRatio)))
	cost = cost.Mul(price(p.ModelRatio)).Mul(price(p.GroupRatioInfo.GroupRatio)).Mul(price(p.ConsumptionDiscountMultiplier()))
	quota, clamp := common.QuotaFromDecimalChecked(cost)
	noteQuotaClamp(info, clamp)
	if u.TotalTokens > 0 {
		return max(1, quota)
	}
	return 0
}
