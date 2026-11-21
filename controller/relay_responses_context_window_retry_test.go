package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// HTTP 200 + SSE errors before real output use the stream retry budget, even
// with no keywords and with ordinary HTTP 400 excluded from retry policy.
func TestRelayHTTPResponsesContextWindowRetry(t *testing.T) {
	runRelayHTTPResponsesEarlyErrorRetry(t, "Your input exceeds the context window of this model. Please adjust your input and try again.", "invalid_request_error", "context_length_exceeded", http.StatusBadRequest)
}

// Replay the exact overload text in supported synthetic SSE envelopes. No raw
// event was supplied with the screenshot, so these are not a captured request.
func TestRelayHTTPResponsesOverloadedRetry(t *testing.T) {
	for _, tc := range []struct {
		name, errorType, errorCode string
		status                     int
	}{
		{"singular_capacity_code", "new_api_error", "server_is_overloaded", http.StatusBadGateway},
		{"plural_capacity_code", "new_api_error", "servers_is_overloaded", http.StatusBadGateway},
		{"server_error", "server_error", "server_error", http.StatusInternalServerError},
		{"overloaded_error", "overloaded_error", "overloaded_error", http.StatusBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runRelayHTTPResponsesEarlyErrorRetry(t, "Our servers are currently overloaded. Please try again later.", tc.errorType, tc.errorCode, tc.status)
		})
	}
}

// Replay the exact screenshot text in synthetic Responses SSE envelopes. The
// screenshot does not include the provider's raw SSE, so it is not a capture.
func TestRelayHTTPResponsesSafetyBlockRetry(t *testing.T) {
	runRelayHTTPResponsesEarlyErrorRetry(t, "This request was blocked by our safety systems. Reason: Potentially unintended activity.", "invalid_request_error", "safety_block", http.StatusBadRequest)
}

func TestRelayHTTPResponsesSSEErrorBoundary(t *testing.T) {
	runRelayHTTPResponsesEarlyErrorRetry(t, "provider says wait", "rate_limit_error", "rate_limit_exceeded", http.StatusTooManyRequests,
		"error_header_only", "code_only_budget_exhausted", "commit_write_failed")
}

const responsesTestCommitPrefix = "event: response."
const responsesTestCommitError = "simulated partial downstream write"

type responsesFailBufferedCommitWriter struct {
	gin.ResponseWriter
}

func (w *responsesFailBufferedCommitWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), `"id":"attempt-A"`) {
		// Send real bytes through Gin, then fail this buffered write without
		// also canceling the request (which independently prevents retry).
		n, err := w.ResponseWriter.Write(p[:len(responsesTestCommitPrefix)])
		if err != nil {
			return n, err
		}
		return n, fmt.Errorf(responsesTestCommitError)
	}
	return w.ResponseWriter.Write(p)
}

func runRelayHTTPResponsesEarlyErrorRetry(t *testing.T, errorMessage, errorType, errorCode string, errorStatus int, scenarios ...string) {
	t.Helper()
	service.InitTokenEncoders()
	if len(scenarios) == 0 {
		scenarios = []string{"before_output", "after_output", "after_tool", "after_reasoning", "after_refusal", "empty_delta_done", "empty_completed", "empty_eof", "malformed", "flat_error", "response_error", "response_failed", "repeated_error", "partial_tool_moderation_error", "unmatched_error", "budget_exhausted"}
	}
	for _, scenario := range scenarios {
		t.Run(scenario, func(t *testing.T) {
			oldMode := gin.Mode()
			gin.SetMode(gin.TestMode)
			oldDB, oldLogDB := model.DB, model.LOG_DB
			oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
			oldCache, oldRedis, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
			oldRetry, oldCount, oldLog := common.RetryTimes, constant.CountToken, common.LogConsumeEnabled
			oldErrorLog, oldTimeout := constant.ErrorLogEnabled, constant.StreamingTimeout
			oldRatios, oldPrices := ratio_setting.GroupRatio2JSONString(), ratio_setting.ModelPrice2JSONString()
			oldFree, oldPing := operation_setting.GetQuotaSetting().EnableFreeModelPreConsume, operation_setting.GetGeneralSetting().PingIntervalEnabled
			oldRanges, oldKeywords := operation_setting.AutomaticRetryStatusCodeRanges, operation_setting.AutomaticRetryKeywordsToString()
			qiqi := operation_setting.GetQiqiSetting()
			oldQiqi := *qiqi
			t.Cleanup(func() {
				gin.SetMode(oldMode)
				model.DB, model.LOG_DB = oldDB, oldLogDB
				common.SetDatabaseTypes(oldMainType, oldLogType)
				common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldCache, oldRedis, oldBatch
				common.RetryTimes, constant.CountToken, common.LogConsumeEnabled = oldRetry, oldCount, oldLog
				constant.ErrorLogEnabled, constant.StreamingTimeout = oldErrorLog, oldTimeout
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
				operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = oldFree
				operation_setting.GetGeneralSetting().PingIntervalEnabled = oldPing
				operation_setting.AutomaticRetryStatusCodeRanges = oldRanges
				operation_setting.AutomaticRetryKeywordsFromString(oldKeywords)
				*qiqi = oldQiqi
			})
			common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
			db := openRequestCompatibilitySQLite(t, ":memory:")
			require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.User{}, &model.Token{}, &model.Log{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
			model.DB, model.LOG_DB = db, db
			common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, false
			common.RetryTimes, constant.CountToken, common.LogConsumeEnabled = 0, false, false
			constant.ErrorLogEnabled, constant.StreamingTimeout = false, 30
			operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
			operation_setting.GetGeneralSetting().PingIntervalEnabled = false
			operation_setting.AutomaticRetryStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 429, End: 429}}
			operation_setting.AutomaticRetryKeywordsFromString("") // Stream failures must not depend on configured error text.
			if scenario == "commit_write_failed" {
				common.RetryTimes = 1
				operation_setting.AutomaticRetryKeywordsFromString(responsesTestCommitError)
			}
			qiqi.ResponsesStreamErrorRetryEnabled = true
			qiqi.ResponsesStreamErrorRetryTimes = 1
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"context-window-http":1}`))
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-6.1-terra":0}`))
			require.NoError(t, db.Create(&model.User{Id: 891, Username: "context-window-http-user", Quota: 1000000, Status: common.UserStatusEnabled}).Error)
			require.NoError(t, db.Create(&model.Token{Id: 892, UserId: 891, Key: "context-window-http-local-only", RemainQuota: 1000000, Status: common.TokenStatusEnabled}).Error)

			const requestBody = `{"model":"gpt-6.1-terra","stream":true,"input":"hi"}`
			var mu sync.Mutex
			var calls, bodies []string
			upstream := func(name string, fails bool) *httptest.Server {
				return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					b, readErr := io.ReadAll(r.Body)
					mu.Lock()
					calls = append(calls, name)
					bodies = append(bodies, string(b))
					mu.Unlock()
					assert.NoError(t, readErr)
					assert.NoError(t, r.Context().Err(), "retry must use a fresh live upstream context")
					assert.Equal(t, "/v1/responses", r.URL.Path)
					w.Header().Set("Content-Type", "text/event-stream")
					_, _ = fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"attempt-%s\",\"status\":\"in_progress\"}}\n\n", name)
					if fails {
						if scenario == "after_output" {
							_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"partial\"}\n\n")
						}
						switch scenario {
						case "error_header_only":
							_, _ = fmt.Fprintf(w, "event: error\ndata: {\"code\":%q,\"message\":%q}\n\n", errorCode, errorMessage)
							return
						case "code_only_budget_exhausted":
							_, _ = fmt.Fprintf(w, "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"code\":%q}}}\n\n", errorCode)
							return
						case "commit_write_failed":
							_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"primary-output\"}\n\n")
							return
						case "after_tool":
							_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"name\":\"lookup\",\"call_id\":\"call_1\",\"arguments\":\"{}\"}}\n\n")
						case "after_reasoning":
							_, _ = fmt.Fprint(w, "data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"thinking\"}\n\n")
						case "after_refusal":
							_, _ = fmt.Fprint(w, "data: {\"type\":\"response.refusal.delta\",\"delta\":\"refused\"}\n\n")
						case "partial_tool_moderation_error":
							// Synthetic sequence matching the real case's event shapes;
							// no production prompt, arguments or moderation values are used.
							_, _ = fmt.Fprint(w, `data: {"type":"response.in_progress","response":{"status":"in_progress"}}`+"\n\n")
							_, _ = fmt.Fprint(w, `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"failed_item","call_id":"failed_call","name":"run","arguments":""}}`+"\n\n")
							_, _ = fmt.Fprint(w, strings.Repeat(`data: {"type":"response.function_call_arguments.delta","item_id":"failed_item","output_index":0,"delta":"partial_args","obfuscation":"padding"}`+"\n\n", 6))
							_, _ = fmt.Fprint(w, `data: {"type":"response.metadata","response_id":"failed_response","sequence_number":9,"metadata":{"openai_chatgpt_moderation_metadata":{"generation":{},"prompt":{"omnimod":{"outputs":[{}],"protection_type":"example"}},"tool_call":{},"tool_response":{}}}}`+"\n\n")
							_, _ = fmt.Fprintf(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":%q,\"code\":%q,\"message\":%q}}\n\n", errorType, errorCode, errorMessage)
							_, _ = fmt.Fprintf(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"type\":%q,\"code\":%q,\"message\":%q}}}\n\n", errorType, errorCode, errorMessage)
							return
						case "empty_delta_done":
							_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"\"}\n\ndata: {\"type\":\"response.output_text.done\",\"text\":\"\"}\n\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"message\",\"content\":[]}}\n\n")
						case "empty_completed":
							_, _ = fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":0,\"output_tokens\":0}}}\n\n")
							return
						case "empty_eof":
							return
						case "malformed":
							_, _ = fmt.Fprint(w, "data: {invalid-json}\n\n")
							return
						case "flat_error":
							_, _ = fmt.Fprintf(w, "data: {\"type\":\"error\",\"code\":%q,\"message\":%q}\n\n", errorCode, errorMessage)
							return
						case "response_error":
							_, _ = fmt.Fprintf(w, "event: response.error\ndata: {\"type\":\"response.error\",\"error\":{\"type\":%q,\"code\":%q,\"message\":%q}}\n\n", errorType, errorCode, errorMessage)
							return
						case "response_failed":
							_, _ = fmt.Fprintf(w, "event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"type\":%q,\"code\":%q,\"message\":%q}}}\n\n", errorType, errorCode, errorMessage)
							return
						case "repeated_error":
							_, _ = fmt.Fprintf(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":%q,\"code\":%q,\"message\":%q}}\n\n", errorType, errorCode, errorMessage+"\n"+errorMessage)
							return
						case "unmatched_error":
							_, _ = fmt.Fprint(w, "data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"upstream could not produce output\"}}}\n\n")
							return
						}
						_, _ = fmt.Fprintf(w, "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":%q,\"code\":%q,\"message\":%q}}\n\n", errorType, errorCode, errorMessage)
					} else {
						_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
						_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"attempt-B\",\"status\":\"completed\",\"usage\":{\"input_tokens\":5,\"output_tokens\":1,\"total_tokens\":6}}}\n\n")
					}
					w.(http.Flusher).Flush()
				}))
			}
			a, b := upstream("A", true), upstream("B", scenario == "budget_exhausted" || scenario == "code_only_budget_exhausted")
			defer a.Close()
			defer b.Close()
			baseA, baseB := a.URL, b.URL
			high, low, weight := int64(10), int64(0), uint(1)
			require.NoError(t, db.Create(&[]model.Channel{
				{Id: 893, Type: constant.ChannelTypeOpenAI, Name: "context-a", Key: "local-a", BaseURL: &baseA, Group: "context-window-http", Models: "gpt-6.1-terra", Status: common.ChannelStatusEnabled, Priority: &high, Weight: &weight},
				{Id: 894, Type: constant.ChannelTypeOpenAI, Name: "context-b", Key: "local-b", BaseURL: &baseB, Group: "context-window-http", Models: "gpt-6.1-terra", Status: common.ChannelStatusEnabled, Priority: &low, Weight: &weight},
			}).Error)
			require.NoError(t, db.Create(&[]model.Ability{
				{Group: "context-window-http", Model: "gpt-6.1-terra", ChannelId: 893, Enabled: true, Priority: &high, Weight: 1},
				{Group: "context-window-http", Model: "gpt-6.1-terra", ChannelId: 894, Enabled: true, Priority: &low, Weight: 1},
			}).Error)
			service.InitHttpClient()
			finished := make(chan []string, 1)
			router := gin.New()
			router.POST("/v1/responses", func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyUsingGroup, "context-window-http")
				common.SetContextKey(c, constant.ContextKeyTokenGroup, "context-window-http")
				common.SetContextKey(c, constant.ContextKeyUserSetting, dto.UserSetting{BillingPreference: "wallet_only", AcceptUnsetRatioModel: true})
				common.SetContextKey(c, constant.ContextKeyUserId, 891)
				common.SetContextKey(c, constant.ContextKeyUserQuota, 1000000)
				common.SetContextKey(c, constant.ContextKeyTokenId, 892)
				common.SetContextKey(c, constant.ContextKeyTokenKey, "context-window-http-local-only")
				common.SetContextKey(c, common.RequestIdKey, "context-window-http")
				c.Next()
			}, middleware.Distribute(), func(c *gin.Context) {
				if scenario == "commit_write_failed" {
					c.Writer = &responsesFailBufferedCommitWriter{ResponseWriter: c.Writer}
				}
				defer func() { finished <- append([]string(nil), c.GetStringSlice("use_channel")...) }()
				Relay(c, types.RelayFormatOpenAIResponses)
			})
			gateway := httptest.NewServer(router)
			defer gateway.Close()
			client := gateway.Client()
			client.Timeout = 10 * time.Second
			// One client HTTP request encompasses both upstream attempts.
			response, err := client.Post(gateway.URL+"/v1/responses", "application/json", strings.NewReader(requestBody))
			require.NoError(t, err)
			defer response.Body.Close()
			output, err := io.ReadAll(response.Body)
			require.NoError(t, err, "no prematurely closed client stream")
			body := string(output)
			var used []string
			select {
			case used = <-finished:
			case <-time.After(10 * time.Second):
				t.Fatal("relay did not finish within the retry budget")
			}
			mu.Lock()
			actualCalls, actualBodies := append([]string(nil), calls...), append([]string(nil), bodies...)
			mu.Unlock()
			for _, actual := range actualBodies {
				assert.JSONEq(t, requestBody, actual, "failover must preserve the original input")
			}
			if scenario == "commit_write_failed" {
				assert.Equal(t, http.StatusOK, response.StatusCode)
				assert.Equal(t, responsesTestCommitPrefix, body, "do not append another response after partial delivery")
				assert.Equal(t, []string{"A"}, actualCalls)
				assert.Equal(t, []string{"893"}, used)
				return
			}
			if scenario == "after_output" || scenario == "after_tool" || scenario == "after_reasoning" || scenario == "after_refusal" {
				assert.Equal(t, http.StatusOK, response.StatusCode, body)
				assert.Equal(t, []string{"A"}, actualCalls)
				assert.Equal(t, []string{"893"}, used)
				switch scenario {
				case "after_output":
					assert.Contains(t, body, "partial")
				case "after_tool":
					assert.Contains(t, body, "call_1")
				case "after_reasoning":
					assert.Contains(t, body, "thinking")
				case "after_refusal":
					assert.Contains(t, body, "refused")
				}
				assert.Contains(t, body, errorMessage)
				assert.NotContains(t, body, "hello")
				return
			}
			assert.Equal(t, []string{"A", "B"}, actualCalls)
			assert.Equal(t, []string{"893", "894"}, used)
			assert.NotContains(t, body, "attempt-A", "failed attempt's buffered prelude must not leak")
			if scenario == "code_only_budget_exhausted" {
				assert.Equal(t, errorStatus, response.StatusCode, body)
				assert.Contains(t, body, fmt.Sprintf(`"code":%q`, errorCode))
				assert.NotContains(t, body, "hello")
				return
			}
			if scenario == "partial_tool_moderation_error" {
				assert.NotContains(t, body, "partial_args")
				assert.NotContains(t, body, "failed_response")
			}
			if scenario == "budget_exhausted" {
				assert.Equal(t, errorStatus, response.StatusCode, body)
				assert.Contains(t, body, errorMessage)
				assert.NotContains(t, body, "hello")
				return
			}
			assert.Equal(t, http.StatusOK, response.StatusCode, body)
			assert.Contains(t, response.Header.Get("Content-Type"), "text/event-stream")
			assert.Contains(t, body, `"delta":"hello"`)
			assert.Contains(t, body, "response.completed")
			assert.Contains(t, body, "attempt-B")
			assert.NotContains(t, body, errorMessage)
			assert.NotContains(t, body, `"error"`)
		})
	}
}
