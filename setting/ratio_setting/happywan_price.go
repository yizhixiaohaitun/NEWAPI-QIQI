package ratio_setting

import "strings"

// HappyWanClipPrices returns only explicitly configured prices. A zero price
// is intentional and must not be confused with a missing tier.
func HappyWanClipPrices(model string) map[string]float64 {
	if !strings.EqualFold(strings.TrimSpace(model), "happywan") {
		return nil
	}
	all := modelPriceMap.ReadAll()
	var prices map[string]float64
	for _, t := range []string{"480p", "720p", "1080p"} {
		if p, ok := all["happywan-"+t+"-per-video"]; ok {
			if prices == nil {
				prices = make(map[string]float64, 3)
			}
			prices[strings.ToUpper(t)] = p
		}
	}
	return prices
}
