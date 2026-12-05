package service

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// RecordTokenRoutingAttempt records one attributable upstream attempt only when
// this request carries custom key routing. Pass timing from this attempt (not
// request-total timing); mark client/local/uncertain outcomes with Ignore=true.
func RecordTokenRoutingAttempt(c *gin.Context, channelID int, modelName string, observation model.TokenRoutingObservation) {
	if GetTokenRouting(c) == nil {
		return
	}
	model.RecordTokenRoutingObservation(channelID, modelName, observation)
}
