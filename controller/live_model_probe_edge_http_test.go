package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	liveProbeEdgeChatTokens = 10 // The fixture's short chat prompt, including message framing.
	liveProbeEdgePrecharge  = 500
	liveProbeEdgeReported   = 2000
	liveProbeEdgeOutput     = 50
)

func TestRelayLiveProbeEdgeStreamWithFixedInputDeduction(t *testing.T) {
	const fixedDeduction = 3
	for _, countToken := range []bool{false, true} {
		t.Run(fmt.Sprintf("CountToken=%t", countToken), func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			f.trackEdgeQuotaMoves()
			constant.CountToken = countToken
			const content = "primary content before usage"
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatStream(content, liveProbeEdgeReported, 1600))
			replacement := f.addUpstream(102, constant.ChannelTypeOpenAI, liveProbeChatStream("unexpected replay", 8, 0))
			update := f.db.Model(&model.Channel{Id: 101}).Update("setting", fmt.Sprintf(`{"input_token_deduction":%d}`, fixedDeduction))
			require.NoError(t, update.Error)
			require.EqualValues(t, 1, update.RowsAffected)

			const requestID = "edge-fixed-stream"
			status, response := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+`,"stream":true,"stream_options":{"include_usage":true}}`, requestID, types.RelayFormatOpenAI)
			require.Equal(t, http.StatusOK, status, response)
			require.Contains(t, response, content)
			assert.NotContains(t, response, "unexpected replay")
			assert.EqualValues(t, 1, primary.Load())
			assert.Zero(t, replacement.Load())

			usage := liveProbeSSEUsage(response, "usage")
			require.True(t, usage.IsObject(), response)
			var usageFrames int
			for _, line := range strings.Split(response, "\n") {
				if data, ok := strings.CutPrefix(line, "data: "); ok && gjson.Get(data, "usage").IsObject() {
					usageFrames++
				}
			}
			assert.Equal(t, 1, usageFrames, response)
			assert.Less(t, strings.Index(response, content), strings.Index(response, usage.Raw), response)
			assert.Equal(t, 1, strings.Count(response, "data: [DONE]"), response)
			assert.Less(t, strings.Index(response, usage.Raw), strings.Index(response, "data: [DONE]"), response)
			assert.EqualValues(t, liveProbeEdgeChatTokens, usage.Get("prompt_tokens").Int())
			assert.EqualValues(t, liveProbeEdgeChatTokens, usage.Get("prompt_tokens_details.cached_tokens").Int())
			assert.EqualValues(t, liveProbeEdgeOutput, usage.Get("completion_tokens").Int())
			assert.EqualValues(t, liveProbeEdgeChatTokens+liveProbeEdgeOutput, usage.Get("total_tokens").Int())

			report := f.report(requestID, "stream_rewritten", liveProbeEdgeReported)
			assert.True(t, report.IsStream)
			assert.Equal(t, liveProbeEdgeChatTokens, *report.ExpectedTokens)
			require.NotNil(t, report.RewrittenTokens)
			assert.Equal(t, liveProbeEdgeChatTokens, *report.RewrittenTokens)
			log := f.consumption(requestID)
			assert.Equal(t, 101, log.ChannelId)
			assert.True(t, log.IsStream)
			assert.Equal(t, liveProbeEdgeChatTokens, log.PromptTokens)
			assert.Equal(t, liveProbeEdgeOutput, log.CompletionTokens)
			assert.Equal(t, liveProbeEdgeChatTokens, log.Quota)
			assert.EqualValues(t, liveProbeEdgeChatTokens, gjson.Get(log.Other, "input_tokens_total").Int())
			assert.EqualValues(t, liveProbeEdgeChatTokens, gjson.Get(log.Other, "cache_tokens").Int())
			assert.EqualValues(t, liveProbeEdgeReported, gjson.Get(log.Other, "admin_info.live_token_probe_original_input_tokens").Int())
			assert.EqualValues(t, liveProbeEdgeChatTokens, gjson.Get(log.Other, "admin_info.live_token_probe_rewritten_input_tokens").Int())
			assert.False(t, gjson.Get(log.Other, "admin_info.input_token_deduction_applied").Exists(), "fixed deduction must not stack with live correction")
			t.Logf("http=%d upstream=%d fixed=%d estimate=%d rewrite=%d client input/cached/output/total=%d/%d/%d/%d log input/quota=%d/%d calls=%d/%d",
				status, *report.ActualTokens, fixedDeduction, *report.ExpectedTokens, *report.RewrittenTokens, usage.Get("prompt_tokens").Int(), usage.Get("prompt_tokens_details.cached_tokens").Int(), usage.Get("completion_tokens").Int(), usage.Get("total_tokens").Int(), log.PromptTokens, log.Quota, primary.Load(), replacement.Load())
			f.assertEdgeSettlement(liveProbeEdgeChatTokens, 1, -liveProbeEdgePrecharge, liveProbeEdgePrecharge-liveProbeEdgeChatTokens)
		})
	}
}

func TestRelayLiveProbeEdgeDeclaredServerToolsOnlyWarn(t *testing.T) {
	const path = "/v1/responses"
	const content = "answer without a tool call"
	// Deliberately do not echo the tools or emit a tool-use event. The request
	// declaration alone must protect the usage even with enforcement enabled.
	completed := fmt.Sprintf(`{"id":"resp_edge","object":"response","model":%q,"status":"completed","output":[{"id":"msg_edge","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q,"annotations":[]}]}],"usage":{"input_tokens":%d,"output_tokens":%d,"total_tokens":%d}}`, liveHTTPModel, content, liveProbeEdgeReported, liveProbeEdgeOutput, liveProbeEdgeReported+liveProbeEdgeOutput)
	for _, tt := range []struct {
		name string
		tool string
		sse  bool
	}{
		{"web_search_json", `{"type":"web_search"}`, false},
		{"web_search_sse", `{"type":"web_search"}`, true},
		{"file_search_json", `{"type":"file_search","vector_store_ids":["vs_local_only"]}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			f.trackEdgeQuotaMoves()
			toolType := gjson.Get(tt.tool, "type").String()
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil || r.URL.Path != path || gjson.GetBytes(body, "tools.0.type").String() != toolType || gjson.GetBytes(body, "stream").Bool() != tt.sse {
					http.Error(w, "expected the declared server tool on the loopback upstream", http.StatusBadRequest)
					return
				}
				if !tt.sse {
					w.Header().Set("Content-Type", "application/json")
					_, _ = io.WriteString(w, completed)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "event: response.output_text.delta\ndata: "+`{"type":"response.output_text.delta","item_id":"msg_edge","output_index":0,"content_index":0,"delta":%q}`+"\n\n", content)
				w.(http.Flusher).Flush()
				_, _ = fmt.Fprintf(w, "event: response.completed\ndata: "+`{"type":"response.completed","response":%s}`+"\n\n", completed)
			})

			const requestID = "edge-declared-tool"
			body := fmt.Sprintf(`{"model":%q,"input":"hello probe","tools":[%s],"stream":%t}`, liveHTTPModel, tt.tool, tt.sse)
			status, response := f.request(path, body, requestID, types.RelayFormatOpenAIResponses)
			require.Equal(t, http.StatusOK, status, response)
			assert.Contains(t, response, content)
			assert.EqualValues(t, 1, primary.Load())
			usage := gjson.Get(response, "usage")
			if tt.sse {
				usage = liveProbeSSEUsage(response, "response.usage")
			}
			require.True(t, usage.IsObject(), response)
			assert.EqualValues(t, liveProbeEdgeReported, usage.Get("input_tokens").Int())
			assert.EqualValues(t, liveProbeEdgeOutput, usage.Get("output_tokens").Int())
			assert.EqualValues(t, liveProbeEdgeReported+liveProbeEdgeOutput, usage.Get("total_tokens").Int())
			report := f.report(requestID, "media_alert_only", liveProbeEdgeReported)
			assert.Equal(t, tt.sse, report.IsStream)
			assert.Nil(t, report.RewrittenTokens)
			log := f.consumption(requestID)
			assert.Equal(t, 101, log.ChannelId)
			assert.Equal(t, tt.sse, log.IsStream)
			assert.Equal(t, liveProbeEdgeReported, log.PromptTokens)
			assert.Equal(t, liveProbeEdgeOutput, log.CompletionTokens)
			assert.Equal(t, liveProbeEdgeReported, log.Quota)
			t.Logf("http=%d tool=%s stream=%t action=%s notified=%t estimate=%d upstream=%d client input/output/total=%d/%d/%d log input/quota=%d/%d",
				status, toolType, tt.sse, report.ActionTaken, report.Notified, *report.ExpectedTokens, *report.ActualTokens, usage.Get("input_tokens").Int(), usage.Get("output_tokens").Int(), usage.Get("total_tokens").Int(), log.PromptTokens, log.Quota)
			f.assertEdgeSettlement(liveProbeEdgeReported, 1, -liveProbeEdgePrecharge, liveProbeEdgePrecharge-liveProbeEdgeReported)
		})
	}
}

func TestRelayLiveProbeEdgeBlockedWithoutSuccessfulReplacement(t *testing.T) {
	for _, tt := range []struct {
		name, requestID string
		alert, backup   bool
		status          int
	}{
		{"enforce_with_alert_off", "edge-silent-block", false, false, http.StatusBadGateway},
		{"replacement_returns_503", "edge-failed-replacement", true, true, http.StatusServiceUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			f.trackEdgeQuotaMoves()
			require.False(t, constant.CountToken, "exercise the probe independently of ordinary token counting")
			if !tt.alert {
				settings := operation_setting.GetLiveModelProbeSettings()
				settings.ChannelPolicies["101"] = operation_setting.ChannelLiveProbePolicy{AlertEnabled: false, EnforceEnabled: true}
				encoded, err := common.Marshal(settings)
				require.NoError(t, err)
				require.NoError(t, operation_setting.SetLiveModelProbeSettings(string(encoded)))
			}
			const rejected = "primary response must not reach the client"
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeChatCompletion(rejected, liveProbeEdgeReported))
			var replacement *atomic.Int32
			if tt.backup {
				replacement = f.addUpstream(102, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusServiceUnavailable)
					_, _ = io.WriteString(w, `{"error":{"message":"replacement unavailable","type":"server_error"}}`)
				})
			}

			status, response := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+"}", tt.requestID, types.RelayFormatOpenAI)
			require.Equal(t, tt.status, status, response)
			assert.NotEmpty(t, gjson.Get(response, "error.message").String(), response)
			assert.NotContains(t, response, rejected)
			assert.NotContains(t, response, "live_token_probe")
			assert.False(t, gjson.Get(response, "usage").Exists(), response)
			assert.EqualValues(t, 1, primary.Load())
			var replacementCalls int32
			if replacement != nil {
				replacementCalls = replacement.Load()
				assert.EqualValues(t, 1, replacementCalls)
			}

			var reports []model.ModelProbeResult
			require.NoError(t, f.db.Where("request_id = ?", tt.requestID).Find(&reports).Error)
			require.Len(t, reports, 1)
			report := reports[0]
			assert.Equal(t, "live", report.Source)
			assert.Equal(t, 101, report.ChannelId)
			assert.Equal(t, "blocked", report.ActionTaken)
			assert.Equal(t, tt.alert, report.Notified)
			assert.Nil(t, report.RewrittenTokens)
			require.NotNil(t, report.ExpectedTokens)
			require.NotNil(t, report.ActualTokens)
			assert.Equal(t, liveProbeEdgeChatTokens, *report.ExpectedTokens)
			assert.Equal(t, liveProbeEdgeReported, *report.ActualTokens)
			if tt.alert {
				require.Len(t, f.notifications, 1)
				message := <-f.notifications
				assert.Contains(t, message, "本次未从其他渠道取得成功响应")
				assert.NotContains(t, message, "重试成功")
			} else {
				assert.Empty(t, f.notifications)
			}
			t.Logf("http=%d action=%s notified=%t estimate=%d upstream=%d calls=%d/%d",
				status, report.ActionTaken, report.Notified, *report.ExpectedTokens, *report.ActualTokens, primary.Load(), replacementCalls)
			f.assertEdgeSettlement(0, 0, -liveProbeEdgePrecharge, liveProbeEdgePrecharge)
		})
	}
}

// The loopback fixture uses SQLite; record actual balance updates so an extra
// debit hidden by a compensating credit cannot pass a net-balance-only check.
func (f *liveProbeHTTPFixture) trackEdgeQuotaMoves() {
	f.t.Helper()
	previous := common.PreConsumedQuota
	common.PreConsumedQuota = liveProbeEdgePrecharge
	f.t.Cleanup(func() { common.PreConsumedQuota = previous })
	require.NoError(f.t, f.db.Exec(`CREATE TABLE live_probe_edge_quota_moves (account TEXT NOT NULL, delta INTEGER NOT NULL)`).Error)
	for _, a := range []struct{ name, table, column string }{{"wallet", "users", "quota"}, {"token", "tokens", "remain_quota"}} {
		trigger := fmt.Sprintf(`CREATE TRIGGER edge_%[1]s_move AFTER UPDATE OF %[3]s ON %[2]s
			WHEN NEW.%[3]s <> OLD.%[3]s BEGIN
				INSERT INTO live_probe_edge_quota_moves VALUES ('%[1]s', NEW.%[3]s - OLD.%[3]s);
			END`, a.name, a.table, a.column)
		require.NoError(f.t, f.db.Exec(trigger).Error)
	}
}

func (f *liveProbeHTTPFixture) assertEdgeSettlement(charged, requests int, wantMoves ...int) {
	t := f.t
	t.Helper()
	if requests == 0 {
		// The handler schedules refunds asynchronously even after the report drains.
		require.Eventually(t, func() bool {
			var refunds int64
			err := f.db.Table("live_probe_edge_quota_moves").Where("delta > 0").Count(&refunds).Error
			return err == nil && refunds >= 2
		}, 2*time.Second, 10*time.Millisecond, "wait for both wallet and token refunds")
	}
	for _, account := range []string{"wallet", "token"} {
		var moves []int
		require.NoError(t, f.db.Table("live_probe_edge_quota_moves").Where("account = ?", account).Order("rowid").Pluck("delta", &moves).Error)
		assert.Equal(t, wantMoves, moves, account)
		t.Logf("%s balance movements=%v", account, moves)
	}
	var user model.User
	var token model.Token
	var consumeRows int64
	require.NoError(t, f.db.First(&user, 1).Error)
	require.NoError(t, f.db.First(&token, 2).Error)
	require.NoError(t, f.db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&consumeRows).Error)
	assert.Equal(t, liveHTTPCredits-charged, user.Quota)
	assert.Equal(t, charged, user.UsedQuota)
	assert.Equal(t, requests, user.RequestCount)
	assert.Equal(t, liveHTTPCredits-charged, token.RemainQuota)
	assert.Equal(t, charged, token.UsedQuota)
	assert.EqualValues(t, requests, consumeRows)
	t.Logf("consume rows=%d wallet balance/used/requests=%d/%d/%d token remaining/used=%d/%d", consumeRows, user.Quota, user.UsedQuota, user.RequestCount, token.RemainQuota, token.UsedQuota)
}

func TestRelayLiveProbePersistentTerminal(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%t", stream), func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			const path = "/v1/responses"
			const requestID = "persistent-deadline"
			const answer = `{"id":"resp_deadline","object":"response","status":"incomplete","incomplete_details":{"reason":"reasoning_deadline_exceeded"},"output":[],"usage":{"input_tokens":2000,"output_tokens":0,"total_tokens":2000}}`
			primary := f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, r *http.Request) {
				if stream {
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprintf(w, "data: "+`{"type":"response.incomplete","response":%s}`+"\n\n", answer)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, answer)
			})
			spare := f.addUpstream(102, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "unexpected replay", 400) })
			body := fmt.Sprintf(`{"model":%q,"input":"plan","tools":[{"type":"clock"}],"reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"stream":%t}`, liveHTTPModel, stream)
			status, out := f.request(path, body, requestID, types.RelayFormatOpenAIResponses)
			assert.EqualValues(t, 1, primary.Load())
			assert.Zero(t, spare.Load())
			require.Equal(t, 200, status, out)
			assert.Contains(t, out, "reasoning_deadline_exceeded")
			report := f.report(requestID, "media_alert_only", 2000)
			assert.Nil(t, report.RewrittenTokens)
		})
	}
}
