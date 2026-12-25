package service

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// ReserveVoiceUsage grows the same funding and token hold, never a second debit.
func ReserveVoiceUsage(info *relaycommon.RelayInfo, active, paused float64) error {
	if info.PriceData.FreeModel {
		return nil
	}
	quota, clamp := info.PriceData.VoiceQuota(active, paused)
	noteQuotaClamp(info, clamp)
	return reserveRealtimeQuota(info, quota)
}

// SettleVoiceUsage posts the receipt once. Audio seconds are billable even
// with no text: token estimators and zero-reply refunds do not apply here.
func SettleVoiceUsage(c *gin.Context, info *relaycommon.RelayInfo, active, paused float64, incomplete bool, outcome string) {
	price := info.PriceData
	expected, clamp := price.VoiceQuota(active, paused)
	noteQuotaClamp(info, clamp)
	quota := 0
	var err error
	if info.Billing != nil {
		held := info.Billing.GetPreConsumedQuota()
		// A refused reservation must never become an unchecked final debit.
		quota = min(expected, held)
		err = SettleBilling(c, info, quota)
		if err != nil && info.Billing.NeedsRefund() {
			quota = held
		}
	}
	posted := quota == 0
	if active+paused > 0 {
		posted = model.UpdateUserUsedQuotaAndRequestCount(info.UserId, quota)
		model.UpdateChannelUsedQuota(info.ChannelId, quota)
	}
	if model.VerifiedRegistrationReview() {
		receiptAfterPosting(info, posted && !incomplete && err == nil && quota == expected)
	}
	other := GenerateTextOtherInfo(c, info, 0, price.GroupRatioInfo.GroupRatio, 0, 0, 0, -1, price.GroupRatioInfo.GroupSpecialRatio)
	for _, key := range []string{"model_price", "model_ratio", "completion_ratio", "cache_tokens", "cache_ratio"} {
		delete(other, key)
	}
	other["billing_unit"] = "second"
	other["seconds"] = active + paused
	other["active_seconds"] = active
	other["price_per_minute"] = price.Voice.PricePerMinute
	other["realtime_transport"] = "websocket"
	if price.Voice.StandbyPricePerMinute > 0 {
		other["realtime_transport"] = "webrtc"
		other["paused_seconds"] = paused
		other["standby_price_per_minute"] = price.Voice.StandbyPricePerMinute
		other["minimum_seconds"] = price.Voice.MinimumSeconds
	}
	if incomplete {
		other["usage_incomplete"] = true
		logger.LogWarn(c, "Live session ended without a final usage receipt")
	}
	if err != nil || quota != expected {
		other["settlement_failed"] = true
		other["expected_quota"] = expected
		other["unsettled_quota"] = max(0, expected-quota)
		if quota > expected {
			other["pending_refund_quota"] = quota - expected
		}
		logger.LogWarn(c, fmt.Sprintf("voice settlement incomplete: expected=%d charged=%d", expected, quota))
	}
	attachQuotaSaturation(c, info, other)
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId: info.ChannelId, ModelName: info.OriginModelName, TokenName: c.GetString("token_name"),
		Quota: quota, Content: fmt.Sprintf("%s: %gs", outcome, active+paused), TokenId: info.TokenId,
		UseTimeSeconds: int(time.Since(info.StartTime).Seconds()), IsStream: info.IsStream, Group: info.UsingGroup, Other: other,
	})
}
