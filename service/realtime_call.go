package service

import (
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// SettleRealtimeCall bills an accepted SDP negotiation, not the number of
// subsequent turns. There is no token usage receipt on this transport.
func SettleRealtimeCall(c *gin.Context, info *relaycommon.RelayInfo) error {
	price := info.PriceData
	quota := price.QuotaToPreConsume
	if err := SettleBilling(c, info, quota); err != nil {
		return err
	}
	posted := model.UpdateUserUsedQuotaAndRequestCount(info.UserId, quota)
	model.UpdateChannelUsedQuota(info.ChannelId, quota)
	if model.VerifiedRegistrationReview() {
		receiptAfterPosting(info, posted)
	}
	other := GenerateTextOtherInfo(c, info, 0, price.GroupRatioInfo.GroupRatio, 0, 0, 0, price.ModelPrice, price.GroupRatioInfo.GroupSpecialRatio)
	other["realtime_transport"] = "webrtc"
	other["billing_unit"] = "call"
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId: info.ChannelId, ModelName: info.OriginModelName, TokenName: c.GetString("token_name"),
		Quota: quota, Content: "WebRTC: SDP answer (per call)", TokenId: info.TokenId,
		UseTimeSeconds: int(time.Since(info.StartTime).Seconds()), Group: info.UsingGroup, Other: other,
	})
	return nil
}
