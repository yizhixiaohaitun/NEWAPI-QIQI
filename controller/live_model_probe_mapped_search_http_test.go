package controller

import (
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayLiveProbeMappedSearch(t *testing.T) {
	const textModel = "llama-3-sonar-small-32k-chat"
	const actual = 2000
	const answer = "answer from the mapped upstream"
	type attempt struct {
		model, action string // no action: the upstream returned an error without usage
	}
	for _, tt := range []struct {
		name, requestModel, via string
		channelType             int
		responses               bool
		fields, override        string
		wireField, wireValue    string
		attempts                []attempt
	}{
		{name: "chat_alias_to_sonar", requestModel: liveHTTPModel, via: "local-sonar-alias",
			attempts: []attempt{{"sonar-pro", "media_alert_only"}}},
		{name: "responses_alias_to_sonar", requestModel: liveHTTPModel, responses: true,
			attempts: []attempt{{"perplexity/sonar-reasoning-pro", "media_alert_only"}}},
		{name: "chat_alias_to_search_preview", requestModel: liveHTTPModel, channelType: constant.ChannelTypeOpenAI,
			attempts: []attempt{{"gpt-4o-mini-search-preview-2025-03-11", "media_alert_only"}}},
		{name: "sonar_to_text", requestModel: "sonar-pro",
			attempts: []attempt{{textModel, "blocked"}}},
		{name: "sonar_self_mapping", requestModel: "sonar-pro",
			attempts: []attempt{{"sonar-pro", "media_alert_only"}}},
		{name: "explicit_search_on_text", requestModel: "sonar-pro", fields: `,"search_mode":"web"`,
			wireField: "search_mode", wireValue: "web", attempts: []attempt{{textModel, "media_alert_only"}}},
		{name: "responses_history_on_text", requestModel: "sonar", responses: true, fields: `,"previous_response_id":"resp_prior"`,
			wireField: "previous_response_id", wireValue: "resp_prior", attempts: []attempt{{textModel, "media_alert_only"}}},
		{name: "override_input_on_text", requestModel: "sonar-pro",
			override:  `{"operations":[{"mode":"set","path":"messages.0.content","value":"channel-provided input"}]}`,
			wireField: "messages.0.content", wireValue: "channel-provided input", attempts: []attempt{{textModel, "media_alert_only"}}},
		{name: "text_then_search_after_probe_block", requestModel: "sonar-pro",
			attempts: []attempt{{textModel, "retried"}, {"sonar-reasoning-pro", "media_alert_only"}}},
		{name: "search_then_text_after_upstream_error", requestModel: liveHTTPModel,
			attempts: []attempt{{"sonar-pro", ""}, {textModel, "blocked"}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			if tt.attempts[0].action == "" {
				common.RetryTimes = 1 // ordinary provider failover, not a probe retry
			}
			channelType := tt.channelType
			if channelType == 0 {
				channelType = constant.ChannelTypePerplexity
			}
			path, upstreamPath, usageKey := liveHTTPChatPath, liveHTTPChatPath, "prompt_tokens"
			format := types.RelayFormatOpenAI
			body := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"hello probe"}]%s}`, tt.requestModel, tt.fields)
			if tt.responses {
				path, upstreamPath, usageKey = "/v1/responses", "/v1/responses", "input_tokens"
				format = types.RelayFormatOpenAIResponses
				body = fmt.Sprintf(`{"model":%q,"input":"hello probe"%s}`, tt.requestModel, tt.fields)
			} else if channelType == constant.ChannelTypePerplexity {
				upstreamPath = "/chat/completions"
			}
			var calls []*atomic.Int32
			wantReports := 0
			for i, lane := range tt.attempts {
				id := 101 + i
				calls = append(calls, f.addUpstream(id, channelType, func(w http.ResponseWriter, r *http.Request) {
					data, err := io.ReadAll(r.Body)
					assert.NoError(t, err)
					assert.Equal(t, upstreamPath, r.URL.Path)
					outbound := gjson.ParseBytes(data)
					wireModel := outbound.Get("model").Str
					assert.Equal(t, lane.model, wireModel)
					t.Logf("channel=%d request=%s wire=%s", id, tt.requestModel, wireModel)
					assert.False(t, outbound.Get("web_search_options").Exists())
					if tt.wireField != "search_mode" {
						assert.False(t, outbound.Get("search_mode").Exists())
					}
					if tt.wireField != "" {
						assert.Equal(t, tt.wireValue, outbound.Get(tt.wireField).Str)
					}
					w.Header().Set("Content-Type", "application/json")
					if lane.action == "" {
						w.WriteHeader(http.StatusServiceUnavailable)
						_, _ = io.WriteString(w, `{"error":{"message":"local overload","code":"server_is_overloaded"}}`)
						return
					}
					// The responses contain no citations, tools or other search markers.
					if tt.responses {
						_, _ = fmt.Fprintf(w, `{"id":"resp_mapped","object":"response","model":%q,"status":"completed","output":[],"usage":{"input_tokens":%d,"output_tokens":50,"total_tokens":%d}}`, lane.model, actual, actual+50)
						return
					}
					_, _ = fmt.Fprintf(w, `{"id":"chat_mapped","object":"chat.completion","model":%q,"choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],"usage":{"prompt_tokens":%d,"completion_tokens":50,"total_tokens":%d}}`, lane.model, answer, actual, actual+50)
				}))
				mapping := fmt.Sprintf(`{%q:%q}`, tt.requestModel, lane.model)
				if tt.via != "" {
					mapping = fmt.Sprintf(`{%q:%q,%q:%q}`, tt.requestModel, tt.via, tt.via, lane.model)
				}
				require.NoError(t, f.db.Model(&model.Channel{Id: id}).Updates(map[string]any{
					"model_mapping": mapping, "models": tt.requestModel,
					"param_override": tt.override,
				}).Error)
				require.NoError(t, f.db.Model(&model.Ability{}).Where("channel_id = ?", id).Update("model", tt.requestModel).Error)
				if lane.action != "" {
					wantReports++
				}
			}
			setLiveProbeContextRoutingModel(f, tt.requestModel)

			const requestID = "mapped-search"
			status, response := f.request(path, body, requestID, format)
			var reports []model.ModelProbeResult
			require.NoError(t, f.db.Where("request_id = ?", requestID).Order("channel_id").Find(&reports).Error)
			var logs []model.Log
			require.NoError(t, f.db.Where("request_id = ? AND type = ?", requestID, model.LogTypeConsume).Find(&logs).Error)
			var user model.User
			var token model.Token
			require.NoError(t, f.db.First(&user, 1).Error)
			require.NoError(t, f.db.First(&token, 2).Error)
			t.Logf("HTTP=%d consume_records=%d wallet=%d key=%d", status, len(logs), user.Quota, token.RemainQuota)
			for _, report := range reports {
				t.Logf("report channel=%d request=%s declared=%s actual=%s action=%s notified=%t", report.ChannelId, report.RequestModel, report.DeclaredModel, report.ActualModel, report.ActionTaken, report.Notified)
			}

			for i, count := range calls {
				assert.EqualValues(t, 1, count.Load(), "channel %d calls", 101+i)
			}
			assert.Len(t, reports, wantReports)
			reportIndex := 0
			for i, lane := range tt.attempts {
				if lane.action == "" {
					continue
				}
				if reportIndex == len(reports) {
					break // missing records already failed the length assertion
				}
				report := reports[reportIndex]
				reportIndex++
				assert.Equal(t, 101+i, report.ChannelId)
				assert.Equal(t, "live", report.Source)
				assert.Equal(t, tt.requestModel, report.RequestModel)
				assert.Equal(t, lane.model, report.DeclaredModel)
				assert.Equal(t, lane.model, report.ActualModel)
				assert.Equal(t, lane.action, report.ActionTaken)
				assert.True(t, report.Notified)
				assert.Nil(t, report.RewrittenTokens)
				require.NotNil(t, report.ExpectedTokens)
				assert.Positive(t, *report.ExpectedTokens)
				require.NotNil(t, report.ActualTokens)
				assert.Equal(t, actual, *report.ActualTokens)
			}

			last := tt.attempts[len(tt.attempts)-1]
			if last.action == "blocked" {
				assert.Equal(t, http.StatusBadGateway, status, response)
				assert.NotContains(t, response, answer)
				assert.Empty(t, logs)
				assert.Equal(t, liveHTTPCredits, user.Quota)
				assert.Equal(t, liveHTTPCredits, token.RemainQuota)
				return
			}
			assert.Equal(t, http.StatusOK, status, response)
			assert.EqualValues(t, actual, gjson.Get(response, "usage."+usageKey).Int())
			assert.EqualValues(t, actual+50, gjson.Get(response, "usage.total_tokens").Int())
			assert.Equal(t, liveHTTPCredits-actual, user.Quota)
			assert.Equal(t, liveHTTPCredits-actual, token.RemainQuota)
			require.Len(t, logs, 1)
			log := logs[0]
			assert.Equal(t, 100+len(tt.attempts), log.ChannelId)
			assert.Equal(t, tt.requestModel, log.ModelName)
			if tt.requestModel != last.model {
				assert.Equal(t, last.model, gjson.Get(log.Other, "upstream_model_name").Str)
			}
			assert.Equal(t, actual, log.PromptTokens)
			assert.Equal(t, actual, log.Quota)
		})
	}
}
