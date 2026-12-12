package controller

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayLiveProbeChatStreamPricing(t *testing.T) {
	const (
		reportedPrompt = 2_000
		reportedCache  = 1_600
		output         = 50 // liveProbeChatStream's upstream completion_tokens
		estimated      = 10 // liveHTTPPrompt with the fixture's local text estimate
		modelRatio     = 1.0
		groupRatio     = 1.0
		outputRatio    = 2.0
		cacheRatio     = 0.5
		quotaPerUnit   = 500_000.0
		fixedUSD       = 0.00125
		tierBoundary   = 1_000 // tests len rather than the uncached p (400 before correction)
	)
	const shortP, shortCR, shortC = 6, 2, 8 // dollars per million tokens
	const longP, longCR, longC = 12, 4, 16
	const rewrite, alertOnly = "stream_rewritten", "alert_only"
	const answer = "visible paid stream"

	savedQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = quotaPerUnit
	t.Cleanup(func() { common.QuotaPerUnit = savedQuotaPerUnit })

	cases := []struct {
		name, price, action    string
		probe, alert, enforce  bool
		wantPrompt, wantCached int
	}{
		{"ratio_rewrite", "ratio", rewrite, true, true, true, estimated, estimated},
		{"ratio_alert_only", "ratio", alertOnly, true, true, false, reportedPrompt, reportedCache},
		{"ratio_global_off", "ratio", "", false, true, true, reportedPrompt, reportedCache},
		{"ratio_channel_off", "ratio", "", true, false, false, reportedPrompt, reportedCache},
		{"fixed_rewrite", "fixed", rewrite, true, true, true, estimated, estimated},
		{"fixed_alert_only", "fixed", alertOnly, true, true, false, reportedPrompt, reportedCache},
		{"tiered_rewrite", "tiered", rewrite, true, true, true, estimated, estimated},
		{"tiered_alert_only", "tiered", alertOnly, true, true, false, reportedPrompt, reportedCache},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, tc.enforce)
			require.NoError(t, operation_setting.SetLiveModelProbeSettings(fmt.Sprintf(
				`{"enabled":%t,"threshold_percent":30,"min_delta_tokens":10,"channel_policies":{"101":{"alert_enabled":%t,"enforce_enabled":%t}}}`,
				tc.probe, tc.alert, tc.enforce)))
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(fmt.Sprintf(`{%q:%g}`, liveHTTPModel, modelRatio)))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(fmt.Sprintf(`{%q:%g}`, liveHTTPGroup, groupRatio)))
			require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(fmt.Sprintf(`{%q:%g}`, liveHTTPModel, outputRatio)))
			require.NoError(t, ratio_setting.UpdateCacheRatioByJSONString(fmt.Sprintf(`{%q:%g}`, liveHTTPModel, cacheRatio)))

			// Compute the oracle from the fixture's prices and expected public buckets,
			// never from the returned usage, report, logs or a production pricing helper.
			uncached := tc.wantPrompt - tc.wantCached
			var units float64
			mode, wantTier := billing_setting.BillingModeRatio, ""
			exprs := map[string]string{}
			switch tc.price {
			case "ratio":
				units = (float64(uncached) + float64(tc.wantCached)*cacheRatio + output*outputRatio) * modelRatio * groupRatio
			case "fixed":
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(fmt.Sprintf(`{%q:%g}`, liveHTTPModel, fixedUSD)))
				units = fixedUSD * quotaPerUnit * groupRatio
			case "tiered":
				mode = billing_setting.BillingModeTieredExpr
				exprs[liveHTTPModel] = fmt.Sprintf(`len <= %d ? tier("short", p * %d + cr * %d + c * %d) : tier("long", p * %d + cr * %d + c * %d)`,
					tierBoundary, shortP, shortCR, shortC, longP, longCR, longC)
				p, cr, c := shortP, shortCR, shortC
				wantTier = "short"
				if tc.wantPrompt > tierBoundary {
					p, cr, c = longP, longCR, longC
					wantTier = "long"
				}
				units = float64(uncached*p+tc.wantCached*cr+output*c) * quotaPerUnit * groupRatio / 1_000_000
			}
			wantQuota := int(math.Round(units))
			require.Positive(t, wantQuota, "every fixture must have a nonzero charge")
			withTieredBillingConfig(t, map[string]string{liveHTTPModel: mode}, exprs)

			calls := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatStream(answer, reportedPrompt, reportedCache))
			requestID := "live-price-" + tc.name
			checked := service.LiveModelProbeTotalChecked()
			status, response := f.request(liveHTTPChatPath,
				"{"+liveHTTPPrompt+`,"max_tokens":64,"stream":true,"stream_options":{"include_usage":true}}`, requestID, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, response)
			assert.EqualValues(t, 1, calls.Load())
			assert.Contains(t, response, answer)
			assert.True(t, strings.HasSuffix(strings.TrimSpace(response), "data: [DONE]"), response)
			assert.NotContains(t, response, `"billing_usage"`)
			assert.NotContains(t, response, "live_token_probe_")
			var usageFrames []gjson.Result
			for _, line := range strings.Split(response, "\n") {
				if frame, ok := strings.CutPrefix(line, "data: "); ok {
					if usage := gjson.Get(frame, "usage"); usage.IsObject() {
						usageFrames = append(usageFrames, usage)
					}
				}
			}
			require.Len(t, usageFrames, 1, response) // inspect every frame, not just the last one
			usage := usageFrames[0]
			assert.Equal(t, float64(tc.wantPrompt), usage.Get("prompt_tokens").Value())
			assert.Equal(t, float64(output), usage.Get("completion_tokens").Value())
			assert.Equal(t, float64(tc.wantPrompt+output), usage.Get("total_tokens").Value())
			assert.Equal(t, float64(tc.wantCached), usage.Get("prompt_tokens_details.cached_tokens").Value())
			if alias := usage.Get("input_tokens"); alias.Exists() {
				assert.Equal(t, float64(tc.wantPrompt), alias.Value())
			}

			if tc.action == "" {
				assert.EqualValues(t, 0, service.LiveModelProbeTotalChecked()-checked)
				var reports int64
				require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Count(&reports).Error)
				assert.Zero(t, reports)
			} else {
				assert.EqualValues(t, 1, service.LiveModelProbeTotalChecked()-checked)
				report := f.report(requestID, tc.action, reportedPrompt)
				assert.True(t, report.IsStream)
				assert.Equal(t, estimated, *report.ExpectedTokens)
				if tc.action == rewrite {
					require.NotNil(t, report.RewrittenTokens)
					assert.Equal(t, estimated, *report.RewrittenTokens)
				} else {
					assert.Nil(t, report.RewrittenTokens)
				}
			}
			assert.Empty(t, f.notifications)

			// Real log handlers, with the fixture user injected at the same context
			// boundary as the relay. Read the admin view after the user view.
			logs := gin.New()
			logs.GET("/api/log/self", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUserId, 1)
			}, GetUserLogs)
			logs.GET("/api/log/", GetAllLogs)
			logServer := httptest.NewServer(logs)
			defer logServer.Close()
			stored := f.consumption(requestID)
			self := readLiveProbePricingLog(t, logServer, "/api/log/self", requestID)
			admin := readLiveProbePricingLog(t, logServer, "/api/log/", requestID)
			for _, view := range []struct {
				name string
				row  model.Log
			}{{"stored", stored}, {"self", self}, {"admin", admin}} {
				assert.Equal(t, requestID, view.row.RequestId, view.name)
				assert.Equal(t, tc.wantPrompt, view.row.PromptTokens, view.name)
				assert.Equal(t, output, view.row.CompletionTokens, view.name)
				assert.Equal(t, wantQuota, view.row.Quota, view.name)
				other := gjson.Parse(view.row.Other)
				inputTotal := other.Get("input_tokens_total")
				if tc.action == rewrite {
					assert.Equal(t, float64(tc.wantPrompt), inputTotal.Value(), view.name)
				} else {
					// Classic Chat upstream reports prompt_tokens, not an explicit
					// normalized input total. Only the rewrite publishes that alias.
					assert.False(t, inputTotal.Exists(), view.name)
				}
				assert.Equal(t, float64(tc.wantCached), other.Get("cache_tokens").Value(), view.name)
				assert.Equal(t, groupRatio, other.Get("group_ratio").Value(), view.name)
				switch tc.price {
				case "ratio":
					assert.Equal(t, modelRatio, other.Get("model_ratio").Value(), view.name)
					assert.Equal(t, outputRatio, other.Get("completion_ratio").Value(), view.name)
					assert.Equal(t, cacheRatio, other.Get("cache_ratio").Value(), view.name)
				case "fixed":
					assert.Equal(t, fixedUSD, other.Get("model_price").Value(), view.name)
				case "tiered":
					assert.Equal(t, mode, other.Get("billing_mode").Value(), view.name)
					assert.Equal(t, wantTier, other.Get("matched_tier").Value(), view.name)
				}
				if view.name == "self" {
					assert.False(t, other.Get("admin_info").Exists(), view.row.Other)
				}
				if view.name != "self" && tc.action == rewrite {
					assert.Equal(t, float64(reportedPrompt), other.Get("admin_info.live_token_probe_original_input_tokens").Value(), view.name)
					assert.Equal(t, float64(estimated), other.Get("admin_info.live_token_probe_estimated_input_tokens").Value(), view.name)
					assert.Equal(t, float64(estimated), other.Get("admin_info.live_token_probe_rewritten_input_tokens").Value(), view.name)
				} else {
					assert.NotContains(t, view.row.Other, "live_token_probe_", view.name)
				}
			}

			var user model.User
			var token model.Token
			require.NoError(t, f.db.First(&user, 1).Error)
			require.NoError(t, f.db.First(&token, 2).Error)
			userNet, tokenNet := liveHTTPCredits-user.Quota, liveHTTPCredits-token.RemainQuota
			assert.Equal(t, wantQuota, userNet, "wallet net debit")
			assert.Equal(t, wantQuota, tokenNet, "token net debit")
			assert.Equal(t, wantQuota, user.UsedQuota)
			assert.Equal(t, wantQuota, token.UsedQuota)
			t.Logf("client prompt/output/total=%d/%d/%d cache=%d; consume quota db/self/admin=%d/%d/%d; user net=%d (remaining=%d), token net=%d (remaining=%d); tier=%q",
				usage.Get("prompt_tokens").Int(), usage.Get("completion_tokens").Int(), usage.Get("total_tokens").Int(), usage.Get("prompt_tokens_details.cached_tokens").Int(),
				stored.Quota, self.Quota, admin.Quota, userNet, user.Quota, tokenNet, token.RemainQuota, gjson.Get(self.Other, "matched_tier").String())
		})
	}
}

func readLiveProbePricingLog(t *testing.T, server *httptest.Server, path, requestID string) model.Log {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	query := url.Values{"request_id": {requestID}, "type": {fmt.Sprint(model.LogTypeConsume)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+path+"?"+query.Encode(), nil)
	require.NoError(t, err)
	res, err := server.Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	require.Equal(t, http.StatusOK, res.StatusCode, path)
	var page struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
		Data    struct {
			Total int         `json:"total"`
			Items []model.Log `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, common.DecodeJson(res.Body, &page), path)
	require.True(t, page.Success, "%s: %s", path, page.Message)
	require.Equal(t, 1, page.Data.Total, path)
	require.Len(t, page.Data.Items, 1, path)
	return page.Data.Items[0]
}
