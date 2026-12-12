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
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRelayLiveProbeOverrideChat(t *testing.T) {
	const original = "hello probe"
	const answer = "answer from the selected channel"
	instruction := strings.Repeat("Check the shipping address before confirming the order. ", 100)
	setContent := fmt.Sprintf(`{"mode":"set","path":"messages.0.content","value":%q`, instruction)
	countInput := func(content string) int {
		return service.CountTextToken("user\n"+content, liveHTTPModel) + 6 // one Chat message
	}
	reported := countInput(instruction)
	for _, tt := range []struct {
		name, override, wantContent string
		stream, fromClaude          bool
		temperature                 float64
		maxTokens                   int64
	}{
		{"replaced_json", `{"operations":[` + setContent + `}]}`, instruction, false, false, 0, 0},
		{"replaced_sse", `{"operations":[` + setContent + `}]}`, instruction, true, false, 0, 0},
		{"replaced_after_claude_to_chat", `{"operations":[` + setContent + `}]}`, instruction, false, true, 0, 128},
		{"sampling_and_limit", `{"temperature":0.25,"max_tokens":128}`, original, false, false, 0.25, 128},
		{"condition_did_not_match", `{"operations":[` + setContent + `,"conditions":[{"path":"model","mode":"full","value":"other-model"}]}]}`, original, false, false, 0, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			calls := f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				chat := gjson.ParseBytes(body)
				content := chat.Get("messages.0.content").Str
				if err != nil || r.URL.Path != liveHTTPChatPath || chat.Get("messages.0.role").Str != "user" ||
					content != tt.wantContent || chat.Get("stream").Bool() != tt.stream || chat.Get("temperature").Float() != tt.temperature ||
					chat.Get("max_tokens").Int() != tt.maxTokens {
					http.Error(w, "unexpected outbound Chat request", http.StatusBadRequest)
					return
				}
				actual := reported // inflated on the unchanged-input controls only
				if content != original {
					actual = countInput(content)
				}
				if tt.stream {
					liveProbeChatStream(answer, actual, 0)(w, r)
				} else {
					liveProbeChatCompletion(answer, actual)(w, r)
				}
			})
			require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Update("param_override", tt.override).Error)
			path, format := liveHTTPChatPath, types.RelayFormatOpenAI
			request := "{" + liveHTTPPrompt + "}"
			if tt.stream {
				request = "{" + liveHTTPPrompt + `,"stream":true,"stream_options":{"include_usage":true}}`
			} else if tt.fromClaude {
				path, format = "/v1/messages", types.RelayFormatClaude
				request = "{" + liveHTTPPrompt + `,"max_tokens":128}`
			}
			requestID := "live-override-" + tt.name
			status, response := f.request(path, request, requestID, format)
			assert.EqualValues(t, 1, calls.Load())
			if tt.wantContent == original {
				require.Equal(t, http.StatusBadGateway, status, response)
				assert.NotContains(t, response, answer)
				f.report(requestID, "blocked", reported)
				f.assertBalance(0)
				return
			}
			require.Equal(t, http.StatusOK, status, response)
			assert.Contains(t, response, answer)
			usage := gjson.Get(response, "usage")
			if tt.stream {
				usage = liveProbeSSEUsage(response, "usage")
			}
			inputKey := "prompt_tokens"
			if tt.fromClaude {
				inputKey = "input_tokens"
			} else {
				assert.EqualValues(t, reported+50, usage.Get("total_tokens").Int())
			}
			clientInput := usage.Get(inputKey).Int()
			assert.EqualValues(t, reported, clientInput)
			report := f.report(requestID, "media_alert_only", reported)
			assert.Equal(t, tt.stream, report.IsStream)
			assert.Equal(t, countInput(original), *report.ExpectedTokens)
			assert.Nil(t, report.RewrittenTokens)
			log := f.consumption(requestID)
			assert.Equal(t, reported, log.PromptTokens)
			assert.Equal(t, reported, log.Quota)
			f.assertBalance(reported)
			t.Logf("input chars %d -> %d, expected=%d upstream=%d client=%d quota=%d action=%s", len(original), len(tt.wantContent), *report.ExpectedTokens, reported, clientInput, log.Quota, report.ActionTaken)
		})
	}
}

func TestRelayLiveProbeOverrideChatHiddenContext(t *testing.T) {
	for _, tt := range []struct {
		name, override, wirePath, wireValue string
		channelType                         int
	}{
		{
			name: "Gemini-compatible cached content", channelType: constant.ChannelTypeOpenAI,
			override: `{"operations":[{"mode":"set","path":"extra_body.google.cached_content","value":"cachedContents/local"}]}`,
			wirePath: "extra_body.google.cached_content", wireValue: "cachedContents/local",
		},
		{
			name: "OpenRouter web plugin", channelType: constant.ChannelTypeOpenRouter,
			override: `{"plugins":[{"id":"web","max_results":3}]}`,
			wirePath: "plugins.0.id", wireValue: "web",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newLiveProbeHTTPFixture(t, true)
			const requestID = "live-override-chat-hidden-context"
			const reported = 1500
			const answer = "response with server-side context"
			calls := f.addUpstream(101, tt.channelType, func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				chat := gjson.ParseBytes(body)
				if err != nil || r.URL.Path != liveHTTPChatPath || chat.Get("messages.0.content").Str != "hello probe" || chat.Get(tt.wirePath).Str != tt.wireValue {
					http.Error(w, "expected the channel override to reach the upstream body", http.StatusBadRequest)
					return
				}
				// The upstream can use server-side context without echoing it in its response.
				liveProbeChatCompletion(answer, reported)(w, r)
			})
			require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Update("param_override", tt.override).Error)
			status, response := f.request(liveHTTPChatPath, "{"+liveHTTPPrompt+"}", requestID, types.RelayFormatOpenAI)
			assert.EqualValues(t, 1, calls.Load())
			require.Equal(t, http.StatusOK, status, response)
			assert.Contains(t, response, answer)
			assert.EqualValues(t, reported, gjson.Get(response, "usage.prompt_tokens").Int())
			report := f.report(requestID, "media_alert_only", reported)
			assert.Nil(t, report.RewrittenTokens)
			log := f.consumption(requestID)
			assert.Equal(t, reported, log.PromptTokens)
			assert.Equal(t, reported, log.Quota)
			f.assertBalance(reported)
			t.Logf("original message retained; %s=%s in outbound body, expected=%d upstream=%d quota=%d action=%s", tt.wirePath, tt.wireValue, *report.ExpectedTokens, reported, log.Quota, report.ActionTaken)
		})
	}
}

func TestRelayLiveProbeOverrideResponsesServerTool(t *testing.T) {
	f := newLiveProbeHTTPFixture(t, true)
	const reported = 2000
	const path = "/v1/responses"
	const requestID = "live-override-server-tool"
	calls := f.addUpstream(101, constant.ChannelTypeOpenAI, func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		request := gjson.ParseBytes(body)
		if err != nil || r.URL.Path != path || request.Get("input").Str != "hello probe" || request.Get("tools.0.type").Str != "file_search" {
			http.Error(w, "expected channel-added file_search in outbound Responses request", http.StatusBadRequest)
			return
		}
		// No tool events or echoes in the response: the probe must see the
		// boundary in the outgoing request, before evaluating usage.
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"resp_local","object":"response","model":%q,"status":"completed","output":[],"usage":{"input_tokens":%d,"output_tokens":50,"total_tokens":%d}}`, liveHTTPModel, reported, reported+50)
	})
	require.NoError(t, f.db.Model(&model.Channel{Id: 101}).Update("param_override", `{"tools":[{"type":"file_search","vector_store_ids":["vs_local_only"]}]}`).Error)
	status, response := f.request(path, `{"model":"`+liveHTTPModel+`","input":"hello probe"}`, requestID, types.RelayFormatOpenAIResponses)
	require.Equal(t, http.StatusOK, status, response)
	assert.EqualValues(t, 1, calls.Load())
	assert.EqualValues(t, reported, gjson.Get(response, "usage.input_tokens").Int())
	assert.Nil(t, f.report(requestID, "media_alert_only", reported).RewrittenTokens)
	assert.Equal(t, reported, f.consumption(requestID).PromptTokens)
	f.assertBalance(reported)
}
