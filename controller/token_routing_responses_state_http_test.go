package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenRoutingHTTPResponsesStateOriginAndBilling(t *testing.T) {
	db, publicModel := setupTokenRoutingAttemptHTTP(t, "gpt-state", model.TokenRoutePrice)
	service.InitTokenEncoders()
	compactModel := ratio_setting.WithCompactModelSuffix(publicModel)
	secondModel := publicModel + "-separate"
	const from, to = "state-origin", "state-current"
	const originID, otherID = 9831, 9832
	const resumeKey, limitedKey, secondAccountKey = "stateresumekey", "statelimitedkey", "statesecondaccountkey"
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"routing-attempt":"Fixture","state-origin":"Origin","state-current":"Current"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"routing-attempt":1,"state-origin":1,"state-current":5}`))
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(fmt.Sprintf(`{%q:0.001,%q:0.001,%q:0.001}`, publicModel, compactModel, secondModel)))
	qiqi := operation_setting.GetQiqiSetting()
	oldProtection := qiqi.AzureResponsesResourceAffinityEnabled
	affinity := operation_setting.GetChannelAffinitySetting()
	oldAffinity := *affinity
	t.Cleanup(func() {
		qiqi.AzureResponsesResourceAffinityEnabled = oldProtection
		*affinity = oldAffinity
	})
	qiqi.AzureResponsesResourceAffinityEnabled = true
	affinity.Enabled = true
	affinity.Rules = []operation_setting.ChannelAffinityRule{{
		Name: t.Name(), ModelRegex: []string{"^" + publicModel + "(?:-separate)?$"}, PathRegex: []string{"^/v1/responses(?:/compact)?$"},
		KeySources: []operation_setting.ChannelAffinityKeySource{{Type: "gjson", Path: "prompt_cache_key"}},
		TTLSeconds: 60, IncludeRuleName: true, IncludeUsingGroup: true,
	}}
	route := func(group string, providers ...string) string {
		bytes, err := common.Marshal(model.TokenRouting{Mode: model.TokenRouteModeSpecific, Groups: []string{group}, Providers: providers})
		require.NoError(t, err)
		return string(bytes)
	}
	require.NoError(t, db.Model(&model.Token{}).Where("user_id = 1").Update("routing", route(from, "origin")).Error)
	require.NoError(t, db.Create(&model.User{Id: 2, Username: "state-second-account", AffCode: "state2", Group: tokenRoutingAttemptGroup, Status: common.UserStatusEnabled, Quota: 1000000, Setting: `{"billing_preference":"wallet_only"}`}).Error)
	for _, entry := range []struct {
		user         int
		key, routing string
	}{
		{1, resumeKey, route(to, "other", "origin")},
		{1, limitedKey, route(to, "other")},
		{2, secondAccountKey, route(to, "other", "origin")},
	} {
		require.NoError(t, db.Create(&model.Token{UserId: entry.user, Key: entry.key, Routing: entry.routing, Status: common.TokenStatusEnabled, RemainQuota: 1000000, ExpiredTime: -1}).Error)
	}

	type hit struct {
		channel int
		path    string
		body    map[string]any
	}
	hits := make(chan hit, 20)
	for _, cfg := range []struct {
		id, priority     int
		groups, provider string
	}{
		{originID, 10, from + "," + to, "origin"}, {otherID, 20, to, "other"},
	} {
		provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			if err := common.DecodeJson(r.Body, &body); err != nil {
				http.Error(w, "fixture expected a JSON body", http.StatusBadRequest)
				return
			}
			hits <- hit{cfg.id, r.URL.Path, body}
			w.Header().Set("Content-Type", "application/json")
			const usage = `"usage":{"input_tokens":7,"output_tokens":11,"total_tokens":18}`
			if r.URL.Path == "/v1/responses/compact" {
				output := `{"type":"compaction","id":"item_compaction_origin"}`
				if input, ok := body["input"].([]any); ok {
					for _, value := range input {
						if item, ok := value.(map[string]any); ok && item["id"] == "item_input_only" {
							output = `{"type":"message","id":"item_input_only"},` + output
							break
						}
					}
				}
				_, _ = fmt.Fprintf(w, `{"id":"resp_compact_origin","object":"response.compaction","conversation":{"id":"conv_compact_origin"},"output":[%s],%s}`, output, usage)
				return
			}
			if body["stream"] == true {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream_fixture\",\"conversation\":{\"id\":\"conv_stream_fixture\"}}}\n\n")
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"fixture\"}\n\n")
				if body["input"] == "partial" {
					_, _ = fmt.Fprint(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_partial_fixture\",\"conversation\":{\"id\":\"conv_partial_fixture\"}}}\n\n")
					return
				}
				_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"id\":\"item_stream_fixture\",\"type\":\"message\"}}\n\n")
				_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_stream_fixture\",\"status\":\"completed\",%s}}\n\ndata: [DONE]\n\n", usage)
				return
			}
			if body["input"] == "separate origin" {
				_, _ = fmt.Fprintf(w, `{"id":"resp_other_origin","object":"response","status":"completed","output":[{"type":"message","id":"item_other_origin"}],%s}`, usage)
				return
			}
			// Independent providers deliberately return the same aliases.
			_, _ = fmt.Fprintf(w, `{"id":"resp_json_fixture","object":"response","status":"completed","conversation":{"id":"conv_json_fixture"},"output":[{"type":"message","id":"item_json_fixture"}],%s}`, usage)
		}))
		t.Cleanup(provider.Close)
		ch := model.Channel{Id: cfg.id, Type: constant.ChannelTypeOpenAI, Name: cfg.provider, Group: cfg.groups, Models: publicModel + "," + compactModel + "," + secondModel,
			Tag: common.GetPointer("provider:" + cfg.provider), Priority: common.GetPointer(int64(cfg.priority)), BaseURL: &provider.URL, Key: "local-state-fixture", Status: common.ChannelStatusEnabled}
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, ch.AddAbilities(db))
	}

	normal := newTokenRoutingAttemptGateway(t, "/v1/responses", types.RelayFormatOpenAIResponses)
	compact := newTokenRoutingAttemptGateway(t, "/v1/responses/compact", types.RelayFormatOpenAIResponsesCompaction)
	run := func(key, fields string, compactRoute bool, wantChannel int, wantGroup string, modelOverride ...string) hit {
		t.Helper()
		request, wantPath := normal, "/v1/responses"
		if compactRoute {
			request, wantPath = compact, "/v1/responses/compact"
		}
		requestedModel := publicModel
		if len(modelOverride) != 0 {
			requestedModel = modelOverride[0]
		}
		response, finish := request(key, fmt.Sprintf(`{"model":%q,%s}`, requestedModel, fields))
		data, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		finish()
		if wantChannel == 0 {
			require.Equal(t, http.StatusServiceUnavailable, response.StatusCode, string(data))
			require.Empty(t, hits, "an unresolved state should never start an upstream request")
			return hit{}
		}
		require.Equal(t, http.StatusOK, response.StatusCode, string(data))
		require.Len(t, hits, 1)
		actual := <-hits
		assert.Equal(t, wantChannel, actual.channel)
		assert.Equal(t, wantPath, actual.path)
		// Billing must use the allowed current group, not the saved origin group or the account's default.
		var last model.Log
		require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Order("id DESC").First(&last).Error)
		assert.Equal(t, wantChannel, last.ChannelId)
		assert.Equal(t, wantGroup, last.Group)
		if wantGroup == to {
			assert.Equal(t, common.QuotaFromFloat(0.005*common.QuotaPerUnit), last.Quota)
		}
		return actual
	}

	run(tokenRoutingAttemptKey, `"input":"first"`, false, originID, from)
	switched := run(resumeKey, `"conversation":{"id":"conv_json_fixture"},"input":"next"`, false, originID, to)
	assert.Equal(t, map[string]any{"id": "conv_json_fixture"}, switched.body["conversation"])
	run(resumeKey, `"previous_response_id":"resp_json_fixture","input":"next"`, false, originID, to)
	run(limitedKey, `"conversation":"conv_json_fixture","input":"next"`, false, 0, "")
	run(secondAccountKey, `"conversation":"conv_json_fixture","input":"next"`, false, 0, "")
	run(resumeKey, `"conversation":"conv_json_fixture","input":"next"`, false, 0, "", secondModel)
	run(limitedKey, `"input":"separate origin"`, false, otherID, to)
	run(resumeKey, `"conversation":"conv_json_fixture","input":[{"id":"item_json_fixture"}]`, false, originID, to)
	run(resumeKey, `"previous_response_id":"resp_json_fixture","input":[{"type":"item_reference","id":"item_other_origin"}]`, false, 0, "")
	run(resumeKey, `"input":[{"type":"item_reference","id":"item_json_fixture"},{"type":"item_reference","id":"item_missing_fixture"}]`, false, 0, "")
	switched = run(resumeKey, `"conversation":"conv_json_fixture","input":"next"`, true, originID, to)
	assert.Equal(t, "conv_json_fixture", switched.body["conversation"])

	// After the second provider returns the same resource IDs, neither
	// provider is a safe target, even if the current Key could use both.
	for _, obs := range []struct {
		key     string
		channel int
		group   string
	}{{limitedKey, otherID, to}, {tokenRoutingAttemptKey, originID, from}} {
		run(obs.key, `"input":"another first"`, false, obs.channel, obs.group)
		run(resumeKey, `"previous_response_id":"resp_json_fixture","input":"next"`, false, 0, "")
		run(resumeKey, `"conversation":"conv_json_fixture","input":"next"`, true, 0, "")
		run(resumeKey, `"input":[{"type":"item_reference","id":"item_json_fixture"}]`, false, 0, "")
	}
	run(resumeKey, `"previous_response_id":"resp_other_origin","input":"separate origin"`, false, otherID, to)

	run(tokenRoutingAttemptKey, `"stream":true,"input":"sse"`, false, originID, from)
	run(resumeKey, `"conversation":"conv_stream_fixture","input":"next"`, false, originID, to)
	run(resumeKey, `"input":[{"type":"item_reference","id":"item_stream_fixture"}]`, false, originID, to)
	run(tokenRoutingAttemptKey, `"stream":true,"input":"partial"`, false, originID, from)
	run(resumeKey, `"conversation":"conv_partial_fixture","input":"next"`, false, 0, "")

	compactWithInput := run(tokenRoutingAttemptKey, `"input":[{"type":"message","id":"item_input_only","role":"user","content":"fixture"}]`, true, originID, from)
	echoedInput, ok := compactWithInput.body["input"].([]any)
	require.True(t, ok)
	require.Len(t, echoedInput, 1)
	echoedItem, ok := echoedInput[0].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "item_input_only", echoedItem["id"])
	run(resumeKey, `"conversation":"conv_compact_origin","input":"next"`, false, originID, to)
	run(resumeKey, `"input":[{"type":"item_reference","id":"item_compaction_origin"}]`, false, originID, to)
	run(resumeKey, `"input":[{"type":"item_reference","id":"item_input_only"}]`, false, 0, "")
	// A second completed stream and compaction can each create a collision.
	run(limitedKey, `"stream":true,"input":"sse"`, false, otherID, to)
	run(resumeKey, `"conversation":"conv_stream_fixture","input":"next"`, false, 0, "")
	run(resumeKey, `"input":[{"type":"item_reference","id":"item_stream_fixture"}]`, true, 0, "")
	run(limitedKey, `"input":"another compact"`, true, otherID, to)
	run(resumeKey, `"previous_response_id":"resp_compact_origin","input":"next"`, false, 0, "")
	run(resumeKey, `"input":[{"type":"item_reference","id":"item_compaction_origin"}]`, true, 0, "")

	// A conflict is scoped to the account and public model. The same ID can
	// still be independently written and resolved outside that scope.
	run(secondAccountKey, `"input":"new account"`, false, otherID, to)
	run(secondAccountKey, `"previous_response_id":"resp_json_fixture","input":"next"`, false, otherID, to)
	run(tokenRoutingAttemptKey, `"input":"new model"`, false, originID, from, secondModel)
	run(resumeKey, `"previous_response_id":"resp_json_fixture","input":"next"`, false, originID, to, secondModel)
	run(resumeKey, `"previous_response_id":"resp_json_fixture","input":"next"`, false, 0, "")
}
