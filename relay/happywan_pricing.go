package relay

import (
	"fmt"
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// Resolution entries are prices per generated clip, not per second. Never
// apply a Seedance/Sora multiplier on top of an explicit fixed clip price.
func happyWanTaskPrice(c *gin.Context, info *relaycommon.RelayInfo) (types.PriceData, bool, error) {
	if !strings.EqualFold(info.OriginModelName, "happywan") {
		p, e := helper.ModelPriceHelperPerCall(c, info)
		return p, false, e
	}
	prices := ratio_setting.HappyWanClipPrices(info.OriginModelName)
	active := len(prices) > 0
	// Preserve existing pricing for the legacy endpoint until an operator opts
	// in. The new async route must never inherit another family's ratios.
	if !active && !strings.HasSuffix(strings.TrimRight(c.Request.URL.Path, "/"), "/async/tasks") {
		p, e := helper.ModelPriceHelperPerCall(c, info)
		return p, false, e
	}
	req, err := relaycommon.GetTaskRequest(c)
	if err != nil {
		return types.PriceData{}, false, err
	}
	if c.Request.URL.Path == "/v1/videos" && strings.TrimSpace(req.Size) == "" {
		return types.PriceData{}, false, fmt.Errorf("happywan /v1/videos requires size for tier pricing")
	}
	tier := ""
	for _, v := range []any{req.Size, req.Resolution, req.Input["resolution"], req.Input["size"], req.Metadata["resolution"], req.Metadata["size"]} {
		if v == nil {
			continue
		}
		s, ok := v.(string)
		if !ok {
			return types.PriceData{}, false, fmt.Errorf("happywan resolution must be a string")
		}
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		if s != "480p" && s != "720p" && s != "1080p" {
			return types.PriceData{}, false, fmt.Errorf("happywan resolution must be 480P, 720P or 1080P")
		}
		if tier != "" && tier != s {
			return types.PriceData{}, false, fmt.Errorf("conflicting happywan resolution fields")
		}
		tier = s
	}
	if tier == "" {
		return types.PriceData{}, false, fmt.Errorf("specify a happywan resolution for tier pricing")
	}
	price, ok := prices[strings.ToUpper(tier)]
	if !ok || price < 0 {
		return types.PriceData{}, false, fmt.Errorf("happywan %s per-video price is not configured", tier)
	}
	p, err := helper.TaskFixedPrice(c, info, price)
	return p, true, err
}
