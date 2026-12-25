package controller

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// RealtimeTranscription runs after the regular auth, audit and rate gates. Chat
// keeps its original distributor, upgrade and relay. A transcription client
// only supplies the routing model *after* receiving session.created.
func RealtimeTranscription(c *gin.Context) {
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	// A sideband connection needs a verified call owner and channel binding.
	if q.Has("call_id") {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "unsupported_call_id", "message": "Realtime sideband is not supported."}})
		return
	}
	if !q.Has("intent") && err == nil {
		return
	}
	invalidHint := len(q["model"]) > 1 || (q.Has("model") && q.Get("model") == "")
	if err != nil || len(q["intent"]) != 1 || q.Get("intent") != "transcription" || invalidHint {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if channel.RequestsRealtimeBeta(c.Request.Header) {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "unsupported_realtime_beta"}})
		return
	}
	defer c.Abort() // never fall through to the chat upgrade
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	session := openai.NewTranscriptionSession(ws, common.GetContextKeyInt(c, constant.ContextKeyTokenUpstreamTimeout))
	if code := session.Negotiate(q.Get("model")); code != "" {
		session.Reject(code)
		return
	}
	var code string
	status := middleware.DistributeTranscription(c, session.Model, func(c *gin.Context) {
		info := relaycommon.GenRelayInfoWs(c, ws)
		info.InitRequestConversionChain()
		info.InitChannelMeta(c)
		info.IsStream = true
		info.RealtimeTranscription = true
		// Retain all validated query parameters until the GA adaptor removes model.
		info.RequestURLPath = c.Request.URL.RequestURI()
		info.ChannelBaseUrl = strings.TrimRight(info.ChannelBaseUrl, "/")
		code = relayTranscription(c, info, session)
		if code != "" {
			c.Abort()
		}
	})
	switch status {
	case http.StatusForbidden:
		code = "permission_denied"
	case http.StatusServiceUnavailable:
		code = "model_not_found"
	case http.StatusBadRequest:
		code = "invalid_request_error"
	}
	if code != "" {
		session.Reject(code)
	}
}

func relayTranscription(c *gin.Context, info *relaycommon.RelayInfo, s *openai.TranscriptionSession) (failure string) {
	if !channel.UsesRealtimeTranscriptionGA(info) || info.ApiKey == "" || helper.ModelMappedHelper(c, info, nil) != nil {
		return "server_error"
	}
	addUsedChannel(c, info.ChannelId)
	ctx, cancel := newRelayRequestUpstreamContext(c.Request.Context(), info, types.RelayFormatOpenAIRealtime)
	defer cancel()
	info.UpstreamContext = ctx
	// Resolve once after channel mapping: pricing, metering and the upstream
	// handshake must all use the same Live model decision.
	s.Live = s.Model == types.LiveTranscribeModel || info.UpstreamModelName == types.LiveTranscribeModel
	if !s.Live && (s.Model == types.LiveVoiceModel || info.UpstreamModelName == types.LiveVoiceModel) {
		return "invalid_model"
	}
	var price types.PriceData
	var err error
	if s.Live {
		price, err = helper.VoicePrice(c, info)
	} else {
		price, err = helper.ModelPriceHelper(c, info, 0, &types.TokenCountMeta{})
	}
	if err != nil {
		return "invalid_model"
	}
	defer model.HoldRegistrationReview(info.UserId)()
	if !price.FreeModel {
		// A long-lived connection must be able to grow its initial reservation.
		info.ForcePreConsume = true
		if apiErr := service.PreConsumePricedRelay(c, price.QuotaToPreConsume, info); apiErr != nil {
			return "insufficient_quota"
		}
	}
	// Settle exactly once, including on cancellation. Per-turn reservations
	// belong to this BillingSession; PreWssConsumeQuota would debit independently.
	defer func() {
		usage, reserveErr := s.ClosingUsage(info)
		if reserveErr != nil && failure == "" {
			failure = "insufficient_quota"
		}
		if usage.TotalTokens == 0 && usage.DurationSeconds == 0 {
			if info.Billing != nil {
				info.Billing.Refund(c)
			}
			return
		}
		outcome := "transcription"
		if failure != "" {
			outcome += " (interrupted)"
		}
		service.PostWssConsumeQuota(c, info, info.OriginModelName, &usage, outcome)
	}()
	if time.Now().After(s.StartDeadline) {
		return "timeout"
	}
	return s.Relay(c, info)
}
