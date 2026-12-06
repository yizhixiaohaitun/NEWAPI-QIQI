package controller

import (
	"context"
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
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// This fixture also compiles on the production baselines: it exercises only
// the ordinary API key path, with no dependency on fields added by key routing.
func TestOrdinaryKeyMultiKeyCompatibilityHTTP(t *testing.T) {
	const (
		groupName = "multikey-compat"
		modelName = "claude-multikey-compat"
		apiKey    = "multikeycompatfixture"
		answer    = "fixture-success"
	)
	for _, tc := range []struct {
		name  string
		want  []string
		hedge bool
	}{
		{name: "first_hop", want: []string{"local-a1"}},
		{name: "serial_excludes_first_channel_but_rotates_retry_channel", want: []string{"local-a1", "local-b1", "local-b2"}},
		{name: "hedge_reuses_first_credential_then_serial_rotates", want: []string{"local-a1", "local-a1", "local-a2"}, hedge: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oldDB, oldLogDB := model.DB, model.LOG_DB
			oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
			oldMemory, oldRedis, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled
			oldRetry, oldCount, oldFirstByte, oldStreamTimeout := common.RetryTimes, constant.CountToken, constant.FirstByteTimeout, constant.StreamingTimeout
			oldErrorLog, oldConsumeLog, oldTranslate := constant.ErrorLogEnabled, common.LogConsumeEnabled, common.TranslateMessage
			oldGroups, oldGroupRatio := setting.UserUsableGroups2JSONString(), ratio_setting.GroupRatio2JSONString()
			oldPrices, oldModelRatio := ratio_setting.ModelPrice2JSONString(), ratio_setting.ModelRatio2JSONString()
			oldStatuses, oldKeywords := operation_setting.AutomaticRetryStatusCodesToString(), operation_setting.AutomaticRetryKeywordsToString()
			adaptive, general, settings := operation_setting.GetAdaptiveRoutingSetting(), operation_setting.GetGeneralSetting(), model_setting.GetGlobalSettings()
			oldAdaptive, oldPing, oldSettings := adaptive.Enabled, general.PingIntervalEnabled, *settings
			t.Cleanup(func() {
				model.DB, model.LOG_DB = oldDB, oldLogDB
				common.SetDatabaseTypes(oldMain, oldLog)
				common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = oldMemory, oldRedis, oldBatch
				common.RetryTimes, constant.CountToken, constant.FirstByteTimeout, constant.StreamingTimeout = oldRetry, oldCount, oldFirstByte, oldStreamTimeout
				constant.ErrorLogEnabled, common.LogConsumeEnabled, common.TranslateMessage = oldErrorLog, oldConsumeLog, oldTranslate
				adaptive.Enabled, general.PingIntervalEnabled, *settings = oldAdaptive, oldPing, oldSettings
				operation_setting.AutomaticRetryKeywordsFromString(oldKeywords)
				require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString(oldStatuses))
				require.NoError(t, operation_setting.SetChannelRetryPolicy(operation_setting.DefaultChannelRetryPolicy))
				require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldGroups))
				require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroupRatio))
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
				require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldModelRatio))
			})
			require.NoError(t, i18n.Init())
			common.TranslateMessage = i18n.T
			common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
			common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, false
			common.RetryTimes, constant.CountToken, constant.FirstByteTimeout, constant.StreamingTimeout = 2, false, 0, 10
			constant.ErrorLogEnabled, common.LogConsumeEnabled = false, false
			adaptive.Enabled, general.PingIntervalEnabled = false, false
			settings.AutoChatToResponsesEnabled, settings.PassThroughRequestEnabled = false, false
			operation_setting.AutomaticRetryKeywordsFromString("")
			require.NoError(t, operation_setting.AutomaticRetryStatusCodesFromString("502"))
			policy := operation_setting.DefaultChannelRetryPolicy
			if tc.hedge {
				policy = fmt.Sprintf(`[{"stream_hedge":{"delay_ms":50,"retry_same_channel_first":true,"models":[%q]}}]`, modelName)
			}
			require.NoError(t, operation_setting.SetChannelRetryPolicy(policy))
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(fmt.Sprintf(`{%q:"Fixture"}`, groupName)))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(fmt.Sprintf(`{%q:1}`, groupName)))
			require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{}`))
			require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(fmt.Sprintf(`{%q:1}`, modelName)))
			db := openRequestCompatibilitySQLite(t, ":memory:")
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.User{}, &model.Channel{}, &model.Ability{}, &model.Log{}, &model.ChannelPurityGroup{}, &model.ChannelPurityMember{}))
			model.DB, model.LOG_DB = db, db
			require.NoError(t, db.Create(&model.User{Id: 1, Username: groupName, Group: groupName, Status: common.UserStatusEnabled, Quota: 1000000, Setting: `{"billing_preference":"wallet_only"}`}).Error)
			require.NoError(t, db.Create(&model.Token{UserId: 1, Key: apiKey, Group: groupName, Status: common.TokenStatusEnabled, RemainQuota: 1000000}).Error)
			service.InitHttpClient()
			t.Cleanup(service.GetHttpClient().CloseIdleConnections)

			var mu sync.Mutex
			var dispatched []string
			backupStarted := make(chan struct{})
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				credential := r.Header.Get("x-api-key")
				mu.Lock()
				dispatched = append(dispatched, credential)
				n := len(dispatched)
				mu.Unlock()
				if tc.hedge && n == 1 {
					// Keep the first lane in flight until the delayed lane reaches upstream.
					select {
					case <-backupStarted:
					case <-r.Context().Done():
						return
					}
				} else if tc.hedge && n == 2 {
					close(backupStarted)
				}
				if credential != tc.want[len(tc.want)-1] {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadGateway)
					_, _ = io.WriteString(w, `{"type":"error","error":{"type":"api_error","message":"fixture rejection"}}`)
					return
				}
				if !tc.hedge {
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"id":"msg_fixture","type":"message","role":"assistant","model":%q,"content":[{"type":"text","text":%q}],"stop_reason":"end_turn","usage":{"input_tokens":7,"output_tokens":3}}`, modelName, answer)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				for _, frame := range []string{
					fmt.Sprintf(`{"type":"message_start","message":{"id":"msg_fixture","model":%q,"content":[],"usage":{"input_tokens":7,"output_tokens":0}}}`, modelName),
					`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
					fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, answer),
					`{"type":"content_block_stop","index":0}`,
					`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`,
					`{"type":"message_stop"}`,
				} {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
				}
			}))
			t.Cleanup(upstream.Close)

			addChannel := func(id int, priority int64, name, keys string) {
				ch := model.Channel{Id: id, Name: name, Key: keys, Type: constant.ChannelTypeAnthropic, BaseURL: &upstream.URL, Status: common.ChannelStatusEnabled, Group: groupName, Models: modelName, Priority: &priority,
					ChannelInfo: model.ChannelInfo{IsMultiKey: true, MultiKeySize: 2, MultiKeyMode: constant.MultiKeyModePolling}}
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, db.Create(&model.Ability{Group: groupName, Model: modelName, ChannelId: id, Enabled: true, Priority: &priority}).Error)
			}
			addChannel(8701, 10, "primary", "local-a1\nlocal-a2")
			if tc.want[len(tc.want)-1] == "local-b2" {
				addChannel(8702, 0, "fallback", "local-b1\nlocal-b2")
			}

			router := gin.New()
			router.Use(middleware.RequestId(), middleware.BodyStorageCleanup())
			router.POST("/v1/messages", middleware.TokenAuth(), middleware.Distribute(), func(c *gin.Context) { Relay(c, types.RelayFormatClaude) })
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			payload := fmt.Sprintf(`{"model":%q,"stream":%t,"max_tokens":64,"messages":[{"role":"user","content":"fixture"}]}`, modelName, tc.hedge)
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(payload)).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-"+apiKey)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			mu.Lock()
			got := append([]string(nil), dispatched...)
			mu.Unlock()
			require.Equal(t, tc.want, got, response.Body.String())
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			require.Contains(t, response.Body.String(), answer)
			t.Logf("upstream credentials: %v; HTTP %d", got, response.Code)
		})
	}
}
