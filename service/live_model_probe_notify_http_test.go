package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestLiveModelProbeNotifyHTTP(t *testing.T) {
	// NotifyUser starts a process-wide rate-limit cleanup goroutine once.
	// Run just this test in a child so that it and the DB, client, and cooldown
	// globals cannot leak into other service tests (including under -count).
	const childEnv = "NEWAPI_TEST_LIVE_MODEL_PROBE_NOTIFY_HTTP_CHILD"
	if os.Getenv(childEnv) != "1" {
		exe, err := os.Executable()
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestLiveModelProbeNotifyHTTP$", "-test.v", "-test.timeout=20s")
		cmd.Env = append(cmd.Environ(), childEnv+"=1")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "isolated webhook test:\n%s", out)
		t.Logf("isolated webhook test:\n%s", out)
		return
	}

	const (
		dialTarget    = "[3fff::1]:80" // RFC 9637 documentation address; never dialed
		webhookPath   = "/live-probe"
		webhookURL    = "http://" + dialTarget + webhookPath
		loopbackURL   = "http://127.0.0.1:80" + webhookPath
		webhookSecret = "probe-test-secret"
		channelName   = "probe-notify-fixture"
		requestModel  = "probe-alias"
		declaredModel = "probe-declared"
		actualModel   = "probe-reported"
	)
	// Keep the default fetch policy. Use port 80 to test the loopback IP
	// rejection independently of the ephemeral receiver port restrictions.
	require.NoError(t, ValidateSSRFProtectedFetchURL(webhookURL))
	require.ErrorContains(t, ValidateSSRFProtectedFetchURL(loopbackURL), "private IP address not allowed: 127.0.0.1")

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ModelProbeResult{}))
	model.DB = db
	common.RedisEnabled = false
	system_setting.WorkerUrl = ""
	// TestMain doesn't call common.InitEnv. Use the normal rate-limit defaults.
	constant.NotifyLimitCount, constant.NotificationLimitDurationMinute = 2, 10
	root := model.User{Username: "probe-test-root", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	settings := dto.UserSetting{NotifyType: dto.NotifyTypeWebhook, WebhookUrl: webhookURL, WebhookSecret: webhookSecret}
	root.SetSetting(settings)
	require.NoError(t, db.Create(&root).Error)

	type receipt struct {
		method, path, contentType, signature string
		body                                 []byte
		err                                  error
	}
	var receivedMu sync.Mutex
	var received []receipt
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		receivedMu.Lock()
		received = append(received, receipt{r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("X-Webhook-Signature"), body, err})
		receivedMu.Unlock()
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.Close)
	receiverAddr, ok := receiver.Listener.Addr().(*net.TCPAddr)
	require.True(t, ok && receiverAddr.IP.IsLoopback(), "receiver must be bound to loopback")
	var dialAttempts atomic.Int32
	dialer := &net.Dialer{}
	// Keep the real protected client, including URL, redirect, and dial-time
	// validation. Only the final socket dial is mapped to our HTTP receiver;
	// the proxy selector is explicitly direct, never read from the environment.
	client := newProtectedFetchHTTPClientWithProxy(nil, func(ctx context.Context, _, addr string) (net.Conn, error) {
		dialAttempts.Add(1)
		if addr != dialTarget {
			return nil, fmt.Errorf("unexpected webhook dial to %q", addr)
		}
		return dialer.DialContext(ctx, "tcp", receiverAddr.String())
	}, nil, func(*http.Request) (*url.URL, error) { return nil, nil })
	client.Timeout = 3 * time.Second
	ssrfProtectedHTTPClient = client
	t.Cleanup(client.CloseIdleConnections)

	drainReports := func(t *testing.T) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		require.NoError(t, WaitLiveModelProbeJobsForTest(ctx))
	}
	t.Cleanup(func() { drainReports(t) })

	cases := []struct {
		name, declared, action     string
		channel, successfulChannel int
		alert, loopback            bool
		wantNotified, wantReceipt  bool
	}{
		{name: "delivers_retried_anomaly", declared: declaredModel, action: "retried", channel: 101, successfulChannel: 102, alert: true, wantNotified: true, wantReceipt: true},
		{name: "suppresses_duplicate_normalized_model", declared: "openai/PROBE-DECLARED", action: "retried", channel: 101, successfulChannel: 102, alert: true},
		{name: "enforces_without_alert_on_fresh_channel", declared: declaredModel, action: "blocked", channel: 103},
		{name: "records_trigger_when_loopback_is_rejected", declared: declaredModel, action: "blocked", channel: 104, alert: true, loopback: true, wantNotified: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.loopback {
				settings.WebhookUrl = loopbackURL
				root.SetSetting(settings)
				require.NoError(t, db.Model(&root).Update("setting", root.Setting).Error)
			}
			info := &relaycommon.RelayInfo{
				RequestId: tc.name, OriginModelName: requestModel,
				ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: tc.declared},
				LiveModelProbe: &relaycommon.LiveModelProbeAttempt{
					ChannelID: tc.channel, ChannelName: channelName, Expected: 1000,
					ThresholdPercent: 30, MinDelta: 200, CooldownMinutes: 30,
					AlertEnabled: tc.alert, EnforceEnabled: true,
				},
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			probeErr := CheckLiveModelProbe(c, info, &dto.Usage{PromptTokens: 1301, CompletionTokens: 7, TotalTokens: 1308}, actualModel)
			require.NotNil(t, probeErr, "anomaly must be blocked even with alerting disabled")
			assert.Equal(t, types.ErrorCodeChannelLiveTokenProbeMismatch, probeErr.GetErrorCode())
			report := CollectLiveModelProbeReport(info)
			require.NotNil(t, report)
			dialsBefore := dialAttempts.Load()
			report.Submit(tc.successfulChannel)
			drainReports(t)

			var row model.ModelProbeResult
			require.NoError(t, db.Where("request_id = ?", tc.name).Take(&row).Error)
			assert.Equal(t, model.ModelProbeSourceLive, row.Source)
			assert.Equal(t, tc.channel, row.ChannelId)
			assert.Equal(t, channelName, row.ChannelName)
			assert.Equal(t, requestModel, row.RequestModel)
			assert.Equal(t, tc.declared, row.DeclaredModel)
			assert.Equal(t, actualModel, row.ActualModel)
			assert.Equal(t, ProbeStatusMismatch, row.IdStatus)
			assert.Equal(t, ProbeStatusMismatch, row.TokenStatus)
			assert.Equal(t, ProbeConclusionSuspicious, row.Conclusion)
			assert.Equal(t, common.GetPointer(1000), row.ExpectedTokens)
			assert.Equal(t, common.GetPointer(1301), row.ActualTokens)
			assert.Equal(t, common.GetPointer(301), row.TokenDelta)
			assert.Equal(t, 300, row.TokenTolerance)
			assert.Equal(t, tc.action, row.ActionTaken)
			assert.Equal(t, tc.wantNotified, row.Notified, "Notified records dispatch, not delivery")

			// The worker waits for HTTP and the receiver records before replying.
			// After the drain there is no async notification left to poll for.
			receivedMu.Lock()
			receipts := received
			received = nil
			receivedMu.Unlock()
			if !tc.wantReceipt {
				assert.Empty(t, receipts, "receiver must not see a request")
				assert.Equal(t, dialsBefore, dialAttempts.Load(), "must not reach the socket layer")
				return
			}
			require.Len(t, receipts, 1)
			got := receipts[0]
			require.NoError(t, got.err)
			assert.Equal(t, http.MethodPost, got.method)
			assert.Equal(t, webhookPath, got.path)
			assert.Equal(t, "application/json", got.contentType)
			mac := hmac.New(sha256.New, []byte(webhookSecret))
			_, _ = mac.Write(got.body)
			assert.Equal(t, hex.EncodeToString(mac.Sum(nil)), got.signature)
			var payload WebhookPayload
			require.NoError(t, common.Unmarshal(got.body, &payload))
			assert.Equal(t, dto.NotifyTypeChannelTest, payload.Type)
			assert.Equal(t, "真实请求输入 Token 异常", payload.Title)
			assert.Equal(t, "渠道 #101 probe-notify-fixture；模型 probe-declared；非流式；"+
				"本地预估输入 1000，渠道实报输入 1301，偏差 +301（30.10%）；已拦截并自动切换其他渠道重试成功。", payload.Content)
		})
	}
	var rowCount int64
	require.NoError(t, db.Model(&model.ModelProbeResult{}).Count(&rowCount).Error)
	assert.EqualValues(t, len(cases), rowCount, "each submitted report is persisted once")
}
