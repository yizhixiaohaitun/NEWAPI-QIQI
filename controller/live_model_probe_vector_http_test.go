package controller

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	liveProbeEmbeddingPath = "/v1/embeddings"
	liveProbeRerankPath    = "/v1/rerank"
	liveProbeVectorText    = "hello probe"
	liveProbeEmbedding     = `{"model":"` + liveHTTPModel + `","input":"` + liveProbeVectorText + `"}`
	liveProbeRerank        = `{"model":"` + liveHTTPModel + `","query":"` + liveProbeVectorText + `","documents":["` + liveProbeVectorText + `","` + liveProbeVectorText + `"]}`
)

func liveProbeVectorUpstream(t *testing.T, path, reply string, wantFields map[string]string) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, path, r.URL.Path)
		if len(wantFields) != 0 {
			body, err := io.ReadAll(r.Body)
			if assert.NoError(t, err) {
				for field, want := range wantFields {
					assert.Equal(t, want, gjson.GetBytes(body, field).String(), field)
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, reply)
	}
}

func TestRelayLiveProbeVectorEmbeddingSwitchesBeforeWrite(t *testing.T) {
	testCases := []struct {
		name, path, badReply, goodReply string
		channelType                     int
	}{
		{"Ollama prompt_eval_count", "/api/embed", `{"model":"local-vector-bad","embeddings":[[0.99]],"prompt_eval_count":2000}`, `{"embeddings":[[0.25]],"prompt_eval_count":3}`, constant.ChannelTypeOllama},
		{"OpenAI input_tokens", liveProbeEmbeddingPath, `{"object":"list","model":"local-vector-bad","data":[{"object":"embedding","index":0,"embedding":[0.99]}],"usage":{"input_tokens":2000,"total_tokens":2000}}`, `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[0.25]}],"usage":{"prompt_tokens":3,"total_tokens":3}}`, constant.ChannelTypeOpenAI},
	}
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			want := map[string]string{"input": liveProbeVectorText}
			bad := f.addUpstream(101, tt.channelType, liveProbeVectorUpstream(t, tt.path, tt.badReply, want))
			good := f.addUpstream(102, tt.channelType, liveProbeVectorUpstream(t, tt.path, tt.goodReply, want))
			checked := service.LiveModelProbeTotalChecked()
			status, response := f.request(liveProbeEmbeddingPath, liveProbeEmbedding, "vector-retry", types.RelayFormatEmbedding)
			require.Equal(t, http.StatusOK, status, response)
			require.Equal(t, 0.25, gjson.Get(response, "data.0.embedding.0").Float(), response)
			assert.EqualValues(t, 3, gjson.Get(response, "usage.prompt_tokens").Int())
			assert.EqualValues(t, 1, bad.Load())
			assert.EqualValues(t, 1, good.Load())
			assert.Equal(t, checked+2, service.LiveModelProbeTotalChecked())
			report := f.report("vector-retry", "retried", 2000)
			assert.Equal(t, "local-vector-bad", report.ActualModel)
			assert.Equal(t, service.CountTextToken(liveProbeVectorText, liveHTTPModel), *report.ExpectedTokens)
			log := f.consumption("vector-retry")
			assert.Equal(t, 102, log.ChannelId)
			assert.Equal(t, 3, log.Quota)
			f.assertBalance(3)
		})
	}
}

func TestRelayLiveProbeVectorCohereBilledInputAlertsWithoutSwitch(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	upstream := f.addUpstream(101, constant.ChannelTypeCohere, liveProbeVectorUpstream(t, liveProbeRerankPath,
		`{"results":[{"index":1,"relevance_score":0.95}],"meta":{"billed_units":{"input_tokens":2000,"output_tokens":17}}}`,
		map[string]string{"query": liveProbeVectorText, "documents.0": liveProbeVectorText, "documents.1": liveProbeVectorText}))
	backup := f.addUpstream(102, constant.ChannelTypeCohere, liveProbeVectorUpstream(t, liveProbeRerankPath, `{}`, nil))
	checked := service.LiveModelProbeTotalChecked()
	status, response := f.request(liveProbeRerankPath, liveProbeRerank, "cohere-billed-input", types.RelayFormatRerank)
	require.Equal(t, http.StatusOK, status, response)
	assert.Equal(t, 0.95, gjson.Get(response, "results.0.relevance_score").Float())
	assert.EqualValues(t, 2000, gjson.Get(response, "usage.prompt_tokens").Int())
	assert.EqualValues(t, 2017, gjson.Get(response, "usage.total_tokens").Int())
	assert.EqualValues(t, 1, upstream.Load())
	assert.Zero(t, backup.Load())
	require.Equal(t, checked+1, service.LiveModelProbeTotalChecked())
	report := f.report("cohere-billed-input", "media_alert_only", 2000)
	assert.Equal(t, 3*service.CountTextToken(liveProbeVectorText, liveHTTPModel), *report.ExpectedTokens)
	assert.Nil(t, report.RewrittenTokens)
	log := f.consumption("cohere-billed-input")
	assert.Equal(t, 101, log.ChannelId)
	assert.Equal(t, 2000, log.PromptTokens)
	assert.Equal(t, 2000, log.Quota)
	f.assertBalance(2000)
}

func TestRelayLiveProbeVectorCompatibleRerankUsesExplicitInput(t *testing.T) {
	for _, field := range []string{"prompt_tokens", "input_tokens"} {
		t.Run(field, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			reply := fmt.Sprintf(`{"results":[{"index":0,"relevance_score":0.25}],"usage":{"%s":1200,"total_tokens":1500}}`, field)
			f.addUpstream(101, constant.ChannelTypeJina, liveProbeVectorUpstream(t, liveProbeRerankPath, reply, nil))
			status, response := f.request(liveProbeRerankPath, liveProbeRerank, "compatible-rerank", types.RelayFormatRerank)
			require.Equal(t, http.StatusOK, status, response)
			assert.EqualValues(t, 1500, gjson.Get(response, "usage.prompt_tokens").Int(), "legacy settlement still uses total_tokens")
			f.report("compatible-rerank", "media_alert_only", 1200)
			assert.Equal(t, 1500, f.consumption("compatible-rerank").Quota)
			f.assertBalance(1500)
		})
	}
}

func TestRelayLiveProbeVectorEmbeddingUncertainOnlyAlerts(t *testing.T) {
	textTokens := service.CountTextToken(liveProbeVectorText, liveHTTPModel)
	const prefix = `{"model":"` + liveHTTPModel + `","input":`
	for _, tt := range []struct {
		name, input, override, inputType string
		wantTokens                       int
	}{
		{"batch of texts", `["hello probe","hello probe"]`, "", "", 2 * textTokens},
		{"batch of token IDs", `[[11,22],[33,44]]`, "", "", 4},
		{"provider-specific body override", `"hello probe"`, `{"input_type":"search_query"}`, "search_query", textTokens},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			reply := `{"data":[{"object":"embedding","index":0,"embedding":[0.5]}],"usage":{"prompt_tokens":2000,"total_tokens":2000}}`
			wantInput := gjson.Parse(tt.input).String()
			first := f.addUpstream(101, constant.ChannelTypeOpenAI, liveProbeVectorUpstream(t, liveProbeEmbeddingPath, reply,
				map[string]string{"input": wantInput, "input_type": tt.inputType}))
			backup := f.addUpstream(102, constant.ChannelTypeOpenAI, liveProbeVectorUpstream(t, liveProbeEmbeddingPath, `{}`, nil))
			if tt.override != "" {
				require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Update("param_override", tt.override).Error)
			}
			status, response := f.request(liveProbeEmbeddingPath, prefix+tt.input+`}`, "embedding-uncertain", types.RelayFormatEmbedding)
			require.Equal(t, http.StatusOK, status, response)
			assert.Equal(t, 0.5, gjson.Get(response, "data.0.embedding.0").Float())
			assert.EqualValues(t, 2000, gjson.Get(response, "usage.prompt_tokens").Int())
			assert.EqualValues(t, 1, first.Load())
			assert.Zero(t, backup.Load())
			report := f.report("embedding-uncertain", "media_alert_only", 2000)
			assert.Equal(t, tt.wantTokens, *report.ExpectedTokens)
			assert.Nil(t, report.RewrittenTokens)
			assert.Equal(t, 2000, f.consumption("embedding-uncertain").Quota)
			f.assertBalance(2000)
		})
	}
}

func TestRelayLiveProbeVectorNativeRerankUsesInputNotTotal(t *testing.T) {
	const results = `"results":[{"index":0,"relevance_score":0.4}]`
	for _, tt := range []struct {
		name, path, response string
		channel, quota       int
	}{
		{"DashScope", "/api/v1/services/rerank/text-rerank/text-rerank", `{"output":{` + results + `},"usage":{"input_tokens":2000,"total_tokens":2100}}`, constant.ChannelTypeAli, 2100},
		{"SiliconFlow", liveProbeRerankPath, `{` + results + `,"meta":{"tokens":{"input_tokens":2000,"output_tokens":100}}}`, constant.ChannelTypeSiliconFlow, 2000},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			f.addUpstream(101, tt.channel, liveProbeVectorUpstream(t, tt.path, tt.response, nil))
			const request = `{"model":"` + liveHTTPModel + `","query":"hello probe","documents":[{"text":"one document"}]}`
			status, response := f.request(liveProbeRerankPath, request, "native-rerank", types.RelayFormatRerank)
			require.Equal(t, http.StatusOK, status, response)
			assert.Equal(t, 0.4, gjson.Get(response, "results.0.relevance_score").Float())
			assert.EqualValues(t, 2100, gjson.Get(response, "usage.total_tokens").Int())
			report := f.report("native-rerank", "media_alert_only", 2000)
			assert.Equal(t, service.CountTextToken(liveProbeVectorText, liveHTTPModel)+service.CountTextToken("one document", liveHTTPModel), *report.ExpectedTokens)
			assert.Equal(t, tt.quota, f.consumption("native-rerank").Quota)
			f.assertBalance(tt.quota)
		})
	}
}

func TestRelayLiveProbeVectorSkipsWithoutEvidenceOrPolicy(t *testing.T) {
	localEmbedding := service.CountTextToken(liveProbeVectorText, liveHTTPModel)
	localRerank := service.CountTextToken(strings.Repeat(liveProbeVectorText+"\n", 2)+liveProbeVectorText, liveHTTPModel)
	const vectors = `"data":[{"index":0,"embedding":[0.5]}]`
	const ranks = `"results":[{"index":0,"relevance_score":0.5}]`
	for _, tt := range []struct {
		name, upstreamPath, response string
		channel, quota               int
		rerank, disabled             bool
	}{
		{"Ollama missing prompt_eval_count", "/api/embed", `{"embeddings":[[0.5]]}`, constant.ChannelTypeOllama, 0, false, false},
		{"OpenAI total and output only", liveProbeEmbeddingPath, `{` + vectors + `,"usage":{"total_tokens":2000,"completion_tokens":2000}}`, constant.ChannelTypeOpenAI, localEmbedding, false, false},
		{"OpenAI usage marked estimated", liveProbeEmbeddingPath, `{` + vectors + `,"usage":{"prompt_tokens":2000,"total_tokens":2000,"billing_usage":{"estimated":true}}}`, constant.ChannelTypeOpenAI, 2000, false, false},
		{"Cohere local estimate", liveProbeRerankPath, `{` + ranks + `,"meta":{"billed_units":{"output_tokens":2000,"search_units":1}}}`, constant.ChannelTypeCohere, localRerank, true, false},
		{"Xinference local estimate", liveProbeRerankPath, `{` + ranks + `}`, constant.ChannelTypeXinference, localRerank, true, false},
		{"Jina total only", liveProbeRerankPath, `{` + ranks + `,"usage":{"total_tokens":2000}}`, constant.ChannelTypeJina, 2000, true, false},
		{"DashScope total only", "/api/v1/services/rerank/text-rerank/text-rerank", `{"output":{` + ranks + `},"usage":{"total_tokens":2000}}`, constant.ChannelTypeAli, 2000, true, false},
		{"Ollama disabled", "/api/embed", `{"embeddings":[[0.5]],"prompt_eval_count":2000}`, constant.ChannelTypeOllama, 2000, false, true},
		{"Cohere disabled", liveProbeRerankPath, `{` + ranks + `,"meta":{"billed_units":{"input_tokens":2000}}}`, constant.ChannelTypeCohere, 2000, true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			constant.CountToken = true // exercise the real billing fallback, not an artificial zero
			if tt.disabled {
				require.NoError(t, operation_setting.SetLiveModelProbeSettings(`{"enabled":false}`))
			}
			first := f.addUpstream(101, tt.channel, liveProbeVectorUpstream(t, tt.upstreamPath, tt.response, nil))
			before := service.LiveModelProbeTotalChecked()
			path, request, format := liveProbeEmbeddingPath, liveProbeEmbedding, types.RelayFormat(types.RelayFormatEmbedding)
			if tt.rerank {
				path, request, format = liveProbeRerankPath, liveProbeRerank, types.RelayFormatRerank
			}
			status, response := f.request(path, request, "vector-unchecked", format)
			require.Equal(t, http.StatusOK, status, response)
			assert.EqualValues(t, 1, first.Load())
			assert.Equal(t, before, service.LiveModelProbeTotalChecked())
			var reports int64
			require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Where("request_id = ?", "vector-unchecked").Count(&reports).Error)
			assert.Zero(t, reports)
			assert.Zero(t, len(f.notifications))
			log := f.consumption("vector-unchecked")
			assert.Equal(t, tt.quota, log.PromptTokens)
			assert.Equal(t, tt.quota, log.Quota)
			f.assertBalance(tt.quota)
		})
	}
}

type liveProbeVectorTransport func(*http.Request) (*http.Response, error)

func (f liveProbeVectorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRelayLiveProbeVectorNativeEmbeddingBlocksAndRefunds(t *testing.T) {
	for _, tt := range []struct {
		name, path, mappedModel, wireInput string
		channel                            int
	}{
		{"Baidu", "/rpc/2.0/ai_custom/v1/wenxinworkshop/embeddings/embedding-v1", "Embedding-V1", "input.0", constant.ChannelTypeBaidu},
		{"MokaAI", "/embeddings", "m3e-base", "input", constant.ChannelTypeMokaAI},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			upstream := f.addUpstream(101, tt.channel, liveProbeVectorUpstream(t, tt.path,
				`{"data":[{"index":0,"embedding":[0.5]}],"usage":{"input_tokens":2000,"total_tokens":2000}}`,
				map[string]string{tt.wireInput: liveProbeVectorText}))
			updates := map[string]any{"model_mapping": fmt.Sprintf(`{%q:%q}`, liveHTTPModel, tt.mappedModel)}
			if tt.channel == constant.ChannelTypeBaidu {
				updates["key"] = "local-probe-client|local-probe-secret"
				// Baidu's OAuth URL is fixed. Return a fixture from the transport,
				// never a real OAuth request. The embedding POST still uses TCP.
				client := service.GetHttpClient()
				transport := client.Transport
				client.Transport = liveProbeVectorTransport(func(r *http.Request) (*http.Response, error) {
					if r.URL.Host == "aip.baidubce.com" && r.URL.Path == "/oauth/2.0/token" {
						return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"access_token":"loopback-token","expires_in":86400}`))}, nil
					}
					if r.URL.Hostname() != "127.0.0.1" && r.URL.Hostname() != "::1" {
						return nil, fmt.Errorf("unexpected non-loopback request: %s", r.URL.Host)
					}
					return transport.RoundTrip(r)
				})
				t.Cleanup(func() { client.Transport = transport })
			}
			require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Updates(updates).Error)
			status, response := f.request(liveProbeEmbeddingPath, liveProbeEmbedding, "native-embedding-block", types.RelayFormatEmbedding)
			require.Equal(t, http.StatusBadGateway, status, response)
			assert.Equal(t, "bad_response", gjson.Get(response, "error.code").String(), "the client-facing error does not expose the probe")
			assert.False(t, gjson.Get(response, "data").Exists())
			assert.EqualValues(t, 1, upstream.Load())
			var report model.ModelProbeResult
			require.NoError(t, f.db.Where("request_id = ?", "native-embedding-block").Take(&report).Error)
			assert.Equal(t, "blocked", report.ActionTaken)
			assert.Equal(t, tt.mappedModel, report.DeclaredModel)
			require.NotNil(t, report.ActualTokens)
			assert.Equal(t, 2000, *report.ActualTokens)
			var consumed int64
			require.NoError(t, f.db.Model(&model.Log{}).Where("request_id = ? AND type = ?", "native-embedding-block", model.LogTypeConsume).Count(&consumed).Error)
			assert.Zero(t, consumed)
			f.assertBalance(0)
		})
	}
}
