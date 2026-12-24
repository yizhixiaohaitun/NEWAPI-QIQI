package openai

import (
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/tidwall/gjson"
)

// response.id is stable across redelivery with a fresh event_id. A provider
// may send null usage on a cancelled or failed response with no billable work.
func recordGAUsage(event gjson.Result, seen map[string]bool, sum *dto.RealtimeUsage) bool {
	r := event.Get("response")
	raw := r.Get("usage")
	if raw.Type == gjson.Null {
		switch r.Get("status").String() {
		case "cancelled", "failed", "incomplete":
			return true
		}
		return false
	}
	key := r.Get("id").String()
	if key == "" {
		key = event.Get("event_id").String()
		if key == "" {
			return false
		}
		key = "event:" + key
	}
	if seen[key] {
		return true
	}
	u, ok := gaUsage(raw)
	if !ok || !addGAUsage(sum, u) {
		return false
	}
	seen[key] = true
	return true
}

// Normalize only provider receipts. Totals include cache hits, not an extra
// category. Some compatible servers omit text counts or all breakdowns.
func gaUsage(raw gjson.Result) (u dto.RealtimeUsage, ok bool) {
	if !raw.IsObject() || common.UnmarshalJsonStr(raw.Raw, &u) != nil {
		return
	}
	in, out := &u.InputTokenDetails, &u.OutputTokenDetails
	cached := &u.CachedDetails
	split := raw.Get("input_token_details.cached_tokens_details")
	if split.Exists() && common.UnmarshalJsonStr(split.Raw, cached) != nil {
		return
	}
	for _, n := range []int{u.InputTokens, u.OutputTokens, u.TotalTokens, in.TextTokens, in.AudioTokens, in.ImageTokens, in.CachedTokens, out.TextTokens, out.AudioTokens, cached.TextTokens, cached.AudioTokens, cached.ImageTokens} {
		if n < 0 || n > math.MaxInt32 {
			return
		}
	}
	if out.ImageTokens != 0 {
		return
	}
	if !raw.Get("input_tokens").Exists() {
		u.InputTokens = in.TextTokens + in.AudioTokens + in.ImageTokens
	}
	if !raw.Get("output_tokens").Exists() {
		u.OutputTokens = out.TextTokens + out.AudioTokens
	}
	total := u.InputTokens + u.OutputTokens
	if (total == 0 && raw.Get("total_tokens").Raw != "0") || total > math.MaxInt32 || (raw.Get("total_tokens").Exists() && u.TotalTokens != total) {
		return
	}
	u.TotalTokens = total
	if in.TextTokens+in.AudioTokens+in.ImageTokens > u.InputTokens || out.TextTokens+out.AudioTokens > u.OutputTokens || in.CachedTokens > u.InputTokens {
		return
	}
	in.TextTokens = u.InputTokens - in.AudioTokens - in.ImageTokens
	out.TextTokens = u.OutputTokens - out.AudioTokens
	if !split.Exists() {
		cached.TextTokens = min(in.CachedTokens, in.TextTokens)
		cached.AudioTokens = min(in.CachedTokens-cached.TextTokens, in.AudioTokens)
		cached.ImageTokens = in.CachedTokens - cached.TextTokens - cached.AudioTokens
	}
	ok = cached.TextTokens <= in.TextTokens && cached.AudioTokens <= in.AudioTokens && cached.ImageTokens <= in.ImageTokens && cached.TextTokens+cached.AudioTokens+cached.ImageTokens == in.CachedTokens
	return
}

func addGAUsage(sum *dto.RealtimeUsage, u dto.RealtimeUsage) bool {
	if u.TotalTokens > math.MaxInt32-sum.TotalTokens {
		return false
	}
	sum.TotalTokens += u.TotalTokens
	sum.InputTokens += u.InputTokens
	sum.OutputTokens += u.OutputTokens
	sum.InputTokenDetails.TextTokens += u.InputTokenDetails.TextTokens
	sum.InputTokenDetails.AudioTokens += u.InputTokenDetails.AudioTokens
	sum.InputTokenDetails.ImageTokens += u.InputTokenDetails.ImageTokens
	sum.InputTokenDetails.CachedTokens += u.InputTokenDetails.CachedTokens
	sum.OutputTokenDetails.TextTokens += u.OutputTokenDetails.TextTokens
	sum.OutputTokenDetails.AudioTokens += u.OutputTokenDetails.AudioTokens
	sum.CachedDetails.TextTokens += u.CachedDetails.TextTokens
	sum.CachedDetails.AudioTokens += u.CachedDetails.AudioTokens
	sum.CachedDetails.ImageTokens += u.CachedDetails.ImageTokens
	return true
}
