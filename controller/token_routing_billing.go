package controller

import (
	"net/http"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// Price the selected attempt (including the first), refreshing the full
// pricing snapshot before any dispatch. Keep a single session across retries.
func repriceTokenRoutingAttempt(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta) (types.PriceData, *types.NewAPIError) {
	price, err := helper.ModelPriceHelper(c, info, promptTokens, meta)
	if err != nil {
		return price, types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if price.FreeModel {
		return price, nil
	}
	return price, service.ReserveTokenRoutingBilling(c, info, price.QuotaToPreConsume)
}
