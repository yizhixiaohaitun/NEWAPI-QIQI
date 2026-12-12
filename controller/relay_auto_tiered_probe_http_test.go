package controller

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayHTTPLiveProbeAutoTieredSettlement(t *testing.T) {
	for _, order := range []struct {
		name          string
		first, second autoTieredGroup
	}{
		{"low_to_high", autoTieredLow, autoTieredHigh},
		{"high_to_low", autoTieredHigh, autoTieredLow},
	} {
		for _, tc := range []struct {
			name, probe, action string
			replacementStatus   int
			checked             int64
		}{
			{"replacement_succeeds", `true`, "retried", http.StatusOK, 2},
			{"probe_disabled", `false`, "", http.StatusOK, 0},
			{"replacement_fails", `true`, "blocked", http.StatusServiceUnavailable, 1},
		} {
			t.Run(order.name+"/"+tc.name, func(t *testing.T) {
				// With no ordinary retry budget, only the probe can cause a switch.
				f := newAutoTieredHTTPFixture(t, order.first, order.second, 0)
				require.NoError(t, f.db.AutoMigrate(&model.ModelProbeResult{}))
				saved, err := common.Marshal(operation_setting.GetLiveModelProbeSettings())
				require.NoError(t, err)
				t.Cleanup(func() { assert.NoError(t, operation_setting.SetLiveModelProbeSettings(string(saved))) })
				require.NoError(t, operation_setting.SetLiveModelProbeSettings(`{"enabled":`+tc.probe+`,"threshold_percent":30,"min_delta_tokens":10,"channel_policies":{"101":{"alert_enabled":true,"enforce_enabled":true},"102":{"alert_enabled":true,"enforce_enabled":true}}}`))
				t.Cleanup(service.SetModelProbeNotifierForTest(func(string, string) error { return nil }))

				f.upstream(101, order.first, http.StatusOK, 2000, "outlier reply")
				f.upstream(102, order.second, tc.replacementStatus, 8, "replacement reply")
				before := service.LiveModelProbeTotalChecked()
				status, body := f.request()
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				require.NoError(t, service.WaitLiveModelProbeJobsForTest(ctx))
				assert.Equal(t, tc.checked, service.LiveModelProbeTotalChecked()-before)
				var reports []model.ModelProbeResult
				require.NoError(t, f.db.Find(&reports).Error)
				if tc.action == "" {
					assert.Empty(t, reports)
					t.Log("no probe checks or reports")
				} else {
					require.Len(t, reports, 1)
					report := reports[0]
					assert.Equal(t, autoTieredRequestID, report.RequestId)
					assert.Equal(t, "live", report.Source)
					assert.Equal(t, tc.action, report.ActionTaken)
					assert.Equal(t, 101, report.ChannelId)
					assert.Equal(t, order.first.name, report.ChannelName)
					assert.Equal(t, autoTieredModel, report.RequestModel)
					assert.False(t, report.IsStream)
					assert.True(t, report.Notified) // local notifier stub only
					require.NotNil(t, report.ActualTokens)
					require.NotNil(t, report.ExpectedTokens)
					require.NotNil(t, report.TokenDelta)
					assert.Equal(t, 2000, *report.ActualTokens)
					assert.Positive(t, *report.ExpectedTokens)
					assert.Equal(t, 2000-*report.ExpectedTokens, *report.TokenDelta)
					assert.Nil(t, report.RewrittenTokens)
					t.Logf("probe checks=%d report=%s channel=%d expected=%d reported=%d delta=%d", tc.checked, report.ActionTaken, report.ChannelId, *report.ExpectedTokens, *report.ActualTokens, *report.TokenDelta)
				}

				switch tc.action {
				case "retried":
					require.Equal(t, http.StatusOK, status, body)
					assert.NotContains(t, body, "outlier reply")
					assert.Equal(t, "replacement reply", gjson.Get(body, "choices.0.message.content").String())
					assert.EqualValues(t, 8, gjson.Get(body, "usage.prompt_tokens").Int())
					f.assertPreConsume(order.first, 101, 102)
					f.assertSettlement(102, order.second, 8, 40*order.second.ratio)
				case "blocked":
					require.Equal(t, http.StatusServiceUnavailable, status, body)
					assert.NotContains(t, body, "outlier reply")
					assert.NotContains(t, body, "live_token_probe")
					f.assertPreConsume(order.first, 101, 102)
					var consumes int64
					require.NoError(t, f.db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&consumes).Error)
					assert.Zero(t, consumes)
					// Failure refunds asynchronously. Wait for both DB balances, then
					// verify that no wallet/Key usage or paid request survived.
					require.Eventually(t, func() bool {
						ledger, err := readAutoTieredLedger(f.db)
						return err == nil && ledger.wallet == autoTieredBalance && ledger.key == autoTieredBalance
					}, 5*time.Second, 5*time.Millisecond)
					ledger, err := readAutoTieredLedger(f.db)
					require.NoError(t, err)
					assert.Equal(t, autoTieredLedger{autoTieredBalance, autoTieredBalance, 0, 0, 0}, ledger)
					t.Logf("HTTP %d; consume logs=%d; wallet=%d used=%d key=%d used=%d; refund=%d each", status, consumes, ledger.wallet, ledger.walletUsed, ledger.key, ledger.keyUsed, 32*order.first.ratio)
				default:
					require.Equal(t, http.StatusOK, status, body)
					assert.Equal(t, "outlier reply", gjson.Get(body, "choices.0.message.content").String())
					assert.EqualValues(t, 2000, gjson.Get(body, "usage.prompt_tokens").Int())
					f.assertPreConsume(order.first, 101)
					// Long tier, first response: (2000*6 + 4*8) * 500k/1M = 6016.
					f.assertSettlement(101, order.first, 2000, 6016*order.first.ratio)
				}
			})
		}
	}
}
