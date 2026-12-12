package controller

import (
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayLiveProbeEmbeddingsWithoutReportedInputSafelySkip(t *testing.T) {
	const geminiModel = "text-embedding-004"
	testCases := []struct {
		name, path, request, upstreamPath, reply string
		format                                   types.RelayFormat
		channel                                  int
		fields                                   map[string]string
		responseEmbeddingPath                    string
	}{
		{
			name:    "Cloudflare OpenAI embeddings",
			path:    liveProbeEmbeddingPath,
			request: `{"model":"` + liveHTTPModel + `","input":"` + liveProbeVectorText + `"}`,
			format:  types.RelayFormatEmbedding, channel: constant.ChannelCloudflare,
			upstreamPath: "/client/v4/accounts/local-cloudflare-account/ai/v1/embeddings",
			// Deliberately no usage: offline evidence only; this fixture does not
			// claim a Cloudflare response contract or a billable usage field.
			reply:  `{}`,
			fields: map[string]string{"model": "@cf/baai/bge-base-en-v1.5", "input": liveProbeVectorText},
		},
		{
			name:    "Gemini OpenAI-compatible embeddings",
			path:    liveProbeEmbeddingPath,
			request: `{"model":"` + liveHTTPModel + `","input":"` + liveProbeVectorText + `"}`,
			format:  types.RelayFormatEmbedding, channel: constant.ChannelTypeGemini,
			upstreamPath:          "/v1beta/models/" + geminiModel + ":batchEmbedContents",
			reply:                 `{"embeddings":[{"values":[0.25]}]}`,
			fields:                map[string]string{"requests.0.model": "models/" + geminiModel, "requests.0.content.parts.0.text": liveProbeVectorText},
			responseEmbeddingPath: "data.0.embedding.0",
		},
		{
			name:    "Gemini native embedContent",
			path:    "/v1beta/models/" + liveHTTPModel + ":embedContent",
			request: `{"content":{"parts":[{"text":"` + liveProbeVectorText + `"}]}}`,
			format:  types.RelayFormatGemini, channel: constant.ChannelTypeGemini,
			upstreamPath:          "/v1beta/models/" + geminiModel + ":embedContent",
			reply:                 `{"embedding":{"values":[0.25]}}`,
			fields:                map[string]string{"model": "models/" + geminiModel, "content.parts.0.text": liveProbeVectorText},
			responseEmbeddingPath: "embedding.values.0",
		},
		{
			name:    "Gemini native batchEmbedContents",
			path:    "/v1beta/models/" + liveHTTPModel + ":batchEmbedContents",
			request: `{"requests":[{"model":"models/` + liveHTTPModel + `","content":{"parts":[{"text":"` + liveProbeVectorText + `"}]}}]}`,
			format:  types.RelayFormatGemini, channel: constant.ChannelTypeGemini,
			upstreamPath:          "/v1beta/models/" + geminiModel + ":batchEmbedContents",
			reply:                 `{"embeddings":[{"values":[0.25]}]}`,
			fields:                map[string]string{"requests.0.model": "models/" + geminiModel, "requests.0.content.parts.0.text": liveProbeVectorText},
			responseEmbeddingPath: "embeddings.0.values.0",
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			constant.CountToken = true
			expectedTokens := service.CountTextToken(liveProbeVectorText, liveHTTPModel)
			upstream := f.addUpstream(101, tt.channel, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, tt.upstreamPath, r.URL.Path)
				if tt.channel == constant.ChannelCloudflare {
					assert.Equal(t, "Bearer local-upstream-key", r.Header.Get("Authorization"))
				} else {
					assert.Equal(t, "local-upstream-key", r.Header.Get("x-goog-api-key"))
					assert.Empty(t, r.Header.Get("Authorization"))
				}
				body, err := io.ReadAll(r.Body)
				if assert.NoError(t, err) {
					for field, want := range tt.fields {
						assert.Equal(t, want, gjson.GetBytes(body, field).String(), field)
					}
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tt.reply)
			})

			updates := map[string]any{
				"model_mapping": fmt.Sprintf(`{%q:%q}`, liveHTTPModel, map[int]string{
					constant.ChannelCloudflare: "@cf/baai/bge-base-en-v1.5",
					constant.ChannelTypeGemini: geminiModel,
				}[tt.channel]),
			}
			if tt.channel == constant.ChannelCloudflare {
				// Cloudflare's adaptor uses api_version as the account ID segment.
				updates["other"] = "local-cloudflare-account"
			}
			require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Updates(updates).Error)

			before := service.LiveModelProbeTotalChecked()
			status, response := f.request(tt.path, tt.request, "native-embedding-missing-usage", tt.format)
			require.Equal(t, http.StatusOK, status, response)
			assert.EqualValues(t, 1, upstream.Load())
			assert.Equal(t, before, service.LiveModelProbeTotalChecked(), "no provider-reported input means no probe check")
			if tt.responseEmbeddingPath != "" {
				assert.Equal(t, 0.25, gjson.Get(response, tt.responseEmbeddingPath).Float(), response)
			} else {
				// This deliberately tests missing usage only, not Cloudflare's vector
				// response schema, which could not be verified while offline.
				assert.EqualValues(t, expectedTokens, gjson.Get(response, "usage.prompt_tokens").Int(), response)
			}

			var reports int64
			require.NoError(t, f.db.Model(&model.ModelProbeResult{}).Where("request_id = ?", "native-embedding-missing-usage").Count(&reports).Error)
			assert.Zero(t, reports, "a local estimate or a missing usage field is not evidence")
			assert.Empty(t, f.notifications)
			log := f.consumption("native-embedding-missing-usage")
			assert.Equal(t, expectedTokens, log.PromptTokens)
			assert.Equal(t, expectedTokens, log.Quota, "skipping the probe leaves normal local-estimate billing intact")
			f.assertBalance(expectedTokens)
		})
	}
}
