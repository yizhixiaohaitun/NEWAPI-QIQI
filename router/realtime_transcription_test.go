package router

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

var initSttTokenizer sync.Once

const (
	sttBalance = 1000000
	sttPath    = "/v1/realtime?intent=transcription"
	sttUpdate  = `{"type":"session.update","event_id":"requested","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"transcription":{"model":"gpt-live-transcribe"},"turn_detection":null}}}}`
)

// Use the registered routes (including auth, distributor and quota), never a production DB.
func newTranscriptionGateway(t *testing.T, upstreamURL string, afterDrain ...func()) *httptest.Server {
	t.Helper()
	require.True(t, strings.HasPrefix(upstreamURL, "http://127.0.0.1:") || strings.HasPrefix(upstreamURL, "https://127.0.0.1:"))
	require.NoError(t, i18n.Init())
	initSttTokenizer.Do(service.InitTokenEncoders)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldMemory, oldRedis, oldConsume, oldBatch := common.MemoryCacheEnabled, common.RedisEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled
	oldRatios, oldAudio, oldCompletion := ratio_setting.ModelRatio2JSONString(), ratio_setting.AudioRatio2JSONString(), ratio_setting.CompletionRatio2JSONString()
	oldPre, oldUnit := common.PreConsumedQuota, common.QuotaPerUnit
	oldReminder := common.QuotaRemindThreshold
	oldMode := gin.Mode()
	t.Cleanup(func() {
		gin.SetMode(oldMode)
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetMainDatabaseType(oldMain)
		common.SetLogDatabaseType(oldLog)
		common.MemoryCacheEnabled, common.RedisEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled = oldMemory, oldRedis, oldConsume, oldBatch
		common.PreConsumedQuota, common.QuotaPerUnit = oldPre, oldUnit
		common.QuotaRemindThreshold = oldReminder
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateAudioRatioByJSONString(oldAudio))
		require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(oldCompletion))
		require.NoError(t, sqlDB.Close())
	})
	gin.SetMode(gin.TestMode)
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	common.MemoryCacheEnabled, common.RedisEnabled, common.LogConsumeEnabled, common.BatchUpdateEnabled = false, false, true, false
	common.PreConsumedQuota, common.QuotaPerUnit = 10, 500000
	// No outbound reminders or persistent notification cleanup worker in this fixture.
	common.QuotaRemindThreshold = 0
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.UserSubscription{}, &model.Log{}))
	// The similarly named versioned model must keep ordinary token/fixed billing.
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-live-transcribe":1,"gpt-live-transcribe-v2":1,"other-transcribe":1,"talk":1,"batch":1}`))
	require.NoError(t, ratio_setting.UpdateAudioRatioByJSONString(`{"gpt-live-transcribe":2,"gpt-live-transcribe-v2":2}`))
	require.NoError(t, ratio_setting.UpdateCompletionRatioByJSONString(`{"gpt-live-transcribe":3,"gpt-live-transcribe-v2":3}`))
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "fixture", Group: "default", Status: common.UserStatusEnabled, Quota: sttBalance}).Error)
	require.NoError(t, db.Create(&[]model.Token{
		{Id: 1, UserId: 1, Key: "fixturestt", Group: "default", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: sttBalance},
		{Id: 2, UserId: 1, Key: "limitedstt", Group: "default", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: sttBalance, ModelLimitsEnabled: true, ModelLimits: "gpt-live-transcribe"},
		{Id: 3, UserId: 1, Key: "poorstt", Group: "default", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 1},
		{Id: 4, UserId: 1, Key: "shortstt", Group: "default", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: sttBalance, UpstreamTimeout: 1},
	}).Error)
	for _, ch := range []model.Channel{
		{Name: "first", Models: "gpt-live-transcribe,gpt-live-transcribe-v2,talk,batch", BaseURL: &upstreamURL, ModelMapping: common.GetPointer(`{"gpt-live-transcribe":"vendor-transcribe","gpt-live-transcribe-v2":"vendor-transcribe"}`)},
		{Name: "second", Models: "other-transcribe,live-alias", BaseURL: common.GetPointer(upstreamURL + "/second"), ModelMapping: common.GetPointer(`{"live-alias":"gpt-live-transcribe"}`)},
	} {
		ch.Type = constant.ChannelTypeOpenAI
		ch.SetOtherSettings(dto.ChannelOtherSettings{RealtimeTranscriptionGA: true})
		ch.Key = "fixtureprovider"
		ch.Group = "default"
		ch.Status = common.ChannelStatusEnabled
		require.NoError(t, ch.Insert())
	}
	engine := gin.New()
	engine.Use(middleware.RequestId())
	SetRelayRouter(engine)
	var requests sync.WaitGroup
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		defer requests.Done()
		engine.ServeHTTP(w, r)
	}))
	t.Cleanup(func() {
		srv.Close()
		requests.Wait()
		// Hijacked handlers enqueue refunds, which can enqueue cache writes.
		// Drain both before restoring the process-wide DB and Redis settings.
		require.Eventually(t, func() bool { return gopool.WorkerCount() == 0 }, 5*time.Second, time.Millisecond)
		for _, check := range afterDrain {
			check()
		}
	})
	return srv
}

func sttConnect(t *testing.T, srv *httptest.Server, key, path string) *websocket.Conn {
	t.Helper()
	d := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	ws, resp, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+path, http.Header{"Authorization": {"Bearer " + key}})
	require.NotNil(t, resp, "%v", err)
	require.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode, "%v", err)
	require.NoError(t, err)
	t.Cleanup(func() { ws.Close() })
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	return ws
}

func sttRead(t *testing.T, ws *websocket.Conn, kind string) string {
	t.Helper()
	typ, frame, err := ws.ReadMessage()
	require.NoError(t, err)
	require.Equal(t, websocket.TextMessage, typ)
	require.Equal(t, kind, gjson.GetBytes(frame, "type").String(), "%s", frame)
	return string(frame)
}

const (
	sttCreated   = `{"type":"session.created","event_id":"origin","session":{"type":"transcription"}}`
	sttAppend    = `{"type":"input_audio_buffer.append","event_id":"pcm","audio":"AAAAAA=="}`
	sttCommit    = `{"type":"input_audio_buffer.commit","event_id":"commit"}`
	sttCommitted = `{"type":"input_audio_buffer.committed","event_id":"ack1","item_id":"A","previous_item_id":null}`
	sttDelta     = `{"type":"conversation.item.input_audio_transcription.delta","event_id":"delta1","item_id":"A","content_index":0,"delta":"hello"}`
	sttCompleted = `{"type":"conversation.item.input_audio_transcription.completed","event_id":"done1","item_id":"A","content_index":0,"transcript":"hello!","usage":{"type":"tokens","input_tokens":8,"input_token_details":{"audio_tokens":6,"text_tokens":2},"output_tokens":2,"total_tokens":10}}`
)

func sttWrite(t *testing.T, ws *websocket.Conn, frame string) {
	t.Helper()
	require.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(frame)))
}

// Hand the provider connection to the test so it can hold back either receipt,
// inject failures and check the actual ordering without timing assertions.
func sttLink(t *testing.T, key, update string, subLeft ...int) (*websocket.Conn, *websocket.Conn, string) {
	return sttLinkWithSetup(t, key, update, nil, subLeft...)
}

func sttLinkWithSetup(t *testing.T, key, update string, setup func(), subLeft ...int) (*websocket.Conn, *websocket.Conn, string) {
	t.Helper()
	peer := make(chan *websocket.Conn, 1)
	path := sttPath
	name := gjson.Get(update, "session.audio.input.transcription.model").String()
	if name == "other-transcribe" || name == "live-alias" {
		path = "/second" + sttPath
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, path, r.URL.RequestURI())
		assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("OpenAI-Beta"))
		assert.Empty(t, r.Header.Get("Sec-WebSocket-Protocol"))
		ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if assert.NoError(t, err) {
			peer <- ws
		}
	}))
	t.Cleanup(provider.Close)
	srv := newTranscriptionGateway(t, provider.URL)
	if setup != nil {
		setup()
	}
	if key == "subscription" {
		left := sttBalance
		if len(subLeft) > 0 {
			left = subLeft[0]
		}
		key = "fixturestt"
		require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
		require.NoError(t, model.DB.Create(&model.SubscriptionPlan{Id: 1001, Title: "voice", TotalAmount: sttBalance}).Error)
		require.NoError(t, model.DB.Create(&model.UserSubscription{Id: 1, UserId: 1, PlanId: 1001, Status: "active", AmountTotal: sttBalance, AmountUsed: int64(sttBalance - left), EndTime: time.Now().Unix() + 600}).Error)
	}
	client := sttConnect(t, srv, key, sttPath)
	created := sttRead(t, client, "session.created")
	require.Equal(t, "transcription", gjson.Get(created, "session.type").String())
	require.NotEmpty(t, gjson.Get(created, "session.id").String())
	require.False(t, gjson.Get(created, "session.audio.input.transcription.model").Exists())
	require.Empty(t, peer)
	sttWrite(t, client, update)
	var ws *websocket.Conn
	select {
	case ws = <-peer:
	case <-time.After(3 * time.Second):
		t.Fatal("provider not connected")
	}
	t.Cleanup(func() { ws.Close() })
	require.NoError(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
	return client, ws, gjson.Get(created, "session.id").String()
}

func sttPair(t *testing.T, key, name string, subLeft ...int) (*websocket.Conn, *websocket.Conn, string, string) {
	return sttPairWithSetup(t, key, name, nil, subLeft...)
}

func sttPairWithSetup(t *testing.T, key, name string, setup func(), subLeft ...int) (*websocket.Conn, *websocket.Conn, string, string) {
	t.Helper()
	update := strings.Replace(sttUpdate, "gpt-live-transcribe", name, 1)
	client, ws, id := sttLinkWithSetup(t, key, update, setup, subLeft...)
	upstream := name
	switch name {
	case "gpt-live-transcribe", "gpt-live-transcribe-v2":
		upstream = "vendor-transcribe"
	case "live-alias":
		upstream = "gpt-live-transcribe"
	}
	want := strings.Replace(sttUpdate, "gpt-live-transcribe", upstream, 1)
	sttWrite(t, ws, sttCreated)
	request := sttRead(t, ws, "session.update")
	assert.JSONEq(t, want, request)
	ack := strings.NewReplacer(`"session.update"`, `"session.updated"`, `"requested"`, `"upstream-receipt"`).Replace(request)
	return client, ws, ack, id
}

func sttReady(t *testing.T, key, name string, subLeft ...int) (*websocket.Conn, *websocket.Conn) {
	return sttReadyWithSetup(t, key, name, nil, subLeft...)
}

func sttReadyWithSetup(t *testing.T, key, name string, setup func(), subLeft ...int) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	client, peer, ack, id := sttPairWithSetup(t, key, name, setup, subLeft...)
	sttWrite(t, peer, ack)
	got := sttRead(t, client, "session.updated")
	ack = strings.Replace(ack, `"audio":`, `"id":"`+id+`","audio":`, 1)
	upstream := gjson.Get(ack, "session.audio.input.transcription.model").String()
	require.JSONEq(t, strings.Replace(ack, upstream, name, 1), got)
	return client, peer
}

func sttPush(t *testing.T, client, peer *websocket.Conn) {
	t.Helper()
	for _, frame := range []string{sttAppend, sttCommit} {
		sttWrite(t, client, frame)
		require.JSONEq(t, frame, sttRead(t, peer, gjson.Get(frame, "type").String()))
	}
}

func sttClosed(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	_, frame, err := ws.ReadMessage()
	require.Error(t, err, "unexpected extra WS message: %s", frame)
	require.NotErrorIs(t, err, context.DeadlineExceeded)
	if timeout, ok := err.(interface{ Timeout() bool }); ok {
		require.False(t, timeout.Timeout(), "peer was not released")
	}
}

func waitForTranscriptionRefund(t *testing.T, key string) {
	t.Helper()
	require.Eventually(t, func() bool {
		var u model.User
		var tok model.Token
		return model.DB.First(&u, 1).Error == nil && model.DB.Where("key = ?", key).First(&tok).Error == nil && u.Quota == sttBalance && tok.RemainQuota == sttBalance
	}, 2*time.Second, time.Millisecond)
}

func sttBalanceCheck(t *testing.T, cost int) {
	t.Helper()
	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	var token model.Token
	require.NoError(t, model.DB.First(&token, 1).Error)
	assert.Equal(t, sttBalance-cost, user.Quota, "wallet")
	assert.Equal(t, sttBalance-cost, token.RemainQuota, "token")
}

func sttPosting(t *testing.T, client *websocket.Conn, cost, input, output int) model.Log {
	t.Helper()
	require.NoError(t, client.Close())
	var logs []model.Log
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error == nil && len(logs) > 0
	}, 2*time.Second, time.Millisecond)
	require.Len(t, logs, 1)
	assert.Equal(t, input, logs[0].PromptTokens)
	assert.Equal(t, output, logs[0].CompletionTokens)
	assert.Equal(t, cost, logs[0].Quota)
	sttBalanceCheck(t, cost)
	var user model.User
	require.NoError(t, model.DB.First(&user, 1).Error)
	assert.Equal(t, 1, user.RequestCount)
	assert.Equal(t, cost, user.UsedQuota)
	var ch model.Channel
	require.NoError(t, model.DB.First(&ch, logs[0].ChannelId).Error)
	assert.EqualValues(t, cost, ch.UsedQuota)
	return logs[0]
}

func TestRealtimeTranscriptionLiveSeconds(t *testing.T) {
	client, peer := sttReady(t, "fixturestt", "gpt-live-transcribe")
	sttBalanceCheck(t, 142) // one second at $0.017/minute
	sttPush(t, client, peer)
	first := `{"type":"conversation.item.input_audio_transcription.completed","event_id":"done1","item_id":"A","content_index":0,"transcript":"hello!","usage":{"type":"duration","seconds":1.125}}`
	sttWrite(t, peer, sttCommitted)
	sttRead(t, client, "input_audio_buffer.committed")
	sttWrite(t, peer, first)
	require.JSONEq(t, first, sttRead(t, client, "conversation.item.input_audio_transcription.completed"))
	sttBalanceCheck(t, 159)

	sttPush(t, client, peer)
	sttWrite(t, peer, first) // late replay from A
	second := strings.NewReplacer(`"A"`, `"B"`, `"done1"`, `"done2"`).Replace(first)
	sttWrite(t, peer, second) // final before its ACK
	sttWrite(t, peer, `{"type":"input_audio_buffer.committed","event_id":"ack2","item_id":"B","previous_item_id":"A"}`)
	sttRead(t, client, "input_audio_buffer.committed")
	require.JSONEq(t, second, sttRead(t, client, "conversation.item.input_audio_transcription.completed"))
	sttBalanceCheck(t, 319) // round once over 2.25s, not 159 twice
	log := sttPosting(t, client, 319, 0, 0)
	assert.Equal(t, "second", gjson.Get(log.Other, "billing_unit").String())
	assert.Equal(t, 2.25, gjson.Get(log.Other, "seconds").Float())
}

func TestRealtimeTranscriptionLivePCMFallback(t *testing.T) {
	oldGroup := ratio_setting.GroupRatio2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldGroup)) })
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":2}`))
	for _, mode := range []string{"tokens", "missing-usage", "disconnect"} {
		t.Run(mode, func(t *testing.T) {
			// No public model ratio; only the resolved target is gpt-live-transcribe.
			client, peer := sttReady(t, "fixturestt", "live-alias")
			sttBalanceCheck(t, 283)
			packet := `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 30000)) + `"}`
			for _, hold := range []int{283, 354} { // 0.625s, then 1.25s at 2x
				sttWrite(t, client, packet)
				require.JSONEq(t, packet, sttRead(t, peer, "input_audio_buffer.append"))
				sttBalanceCheck(t, hold)
			}
			sttWrite(t, peer, sttDelta)
			sttRead(t, client, "conversation.item.input_audio_transcription.delta")
			if mode != "disconnect" {
				sttWrite(t, client, sttCommit)
				sttRead(t, peer, "input_audio_buffer.commit")
				sttWrite(t, peer, sttCommitted)
				sttRead(t, client, "input_audio_buffer.committed")
				final := sttCompleted
				if mode == "missing-usage" {
					final, _, _ = strings.Cut(final, `,"usage":`)
					final += `}`
				}
				sttWrite(t, peer, final)
				require.JSONEq(t, final, sttRead(t, client, "conversation.item.input_audio_transcription.completed"))
			}
			log := sttPosting(t, client, 354, 0, 0)
			assert.Equal(t, 1.25, gjson.Get(log.Other, "seconds").Float())
			assert.Equal(t, mode == "disconnect", strings.Contains(log.Content, "interrupted"))
		})
	}
}

func TestRealtimeTranscriptionLiveBatchReserveCannotOverdrawToken(t *testing.T) {
	// Batch updates may be enabled for ordinary traffic, but every duration
	// reservation must still see the current token balance before forwarding PCM.
	// Set it only after the fixture has forced its default off; otherwise the
	// fixture captures the test value and silently disables the scenario.
	client, peer := sttReadyWithSetup(t, "fixturestt", "gpt-live-transcribe", func() {
		require.NoError(t, model.DB.Model(&model.Token{}).Where("id = 1").Update("remain_quota", 150).Error)
		common.BatchUpdateEnabled = true
	})
	first := `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 24000)) + `"}`
	sttWrite(t, client, first)
	require.JSONEq(t, first, sttRead(t, peer, "input_audio_buffer.append"))
	second := `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 48000)) + `"}`
	sttWrite(t, client, second)
	require.Equal(t, "insufficient_quota", gjson.Get(sttRead(t, client, "error"), "error.code").String())
	sttClosed(t, peer)
	sttClosed(t, client)

	var logs []model.Log
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error == nil && len(logs) == 1
	}, 2*time.Second, time.Millisecond)
	assert.Equal(t, 71, logs[0].Quota)
	var token model.Token
	require.NoError(t, model.DB.First(&token, 1).Error)
	// Initial one-second hold (142) minus the unused half-second (71): 79.
	assert.Equal(t, 79, token.RemainQuota)
}

func TestRealtimeTranscriptionLiveRejectedAppend(t *testing.T) {
	// No transcript is returned, but the sent PCM is still billable.
	setting := operation_setting.GetQiqiSetting()
	old := setting.ZeroReplyAutoRefundEnabled
	setting.ZeroReplyAutoRefundEnabled = true
	t.Cleanup(func() { setting.ZeroReplyAutoRefundEnabled = old })
	// A subscription with 150 left can hold the initial 142, not 1.5s.
	client, peer := sttReady(t, "subscription", "gpt-live-transcribe", 150)
	packet := `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 24000)) + `"}`
	sttWrite(t, client, packet)
	require.JSONEq(t, packet, sttRead(t, peer, "input_audio_buffer.append"))
	sttWrite(t, client, `{"type":"input_audio_buffer.append","audio":"`+base64.StdEncoding.EncodeToString(make([]byte, 48000))+`"}`)
	require.Equal(t, "insufficient_quota", gjson.Get(sttRead(t, client, "error"), "error.code").String())
	sttClosed(t, peer) // the denied second packet never reached upstream
	sttClosed(t, client)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Equal(t, 0.5, gjson.Get(logs[0].Other, "seconds").Float())
	assert.Equal(t, 71, logs[0].Quota)
	var sub model.UserSubscription
	var token model.Token
	var user model.User
	require.NoError(t, model.DB.First(&sub, 1).Error)
	require.NoError(t, model.DB.First(&token, 1).Error)
	require.NoError(t, model.DB.First(&user, 1).Error)
	assert.EqualValues(t, sttBalance-150+71, sub.AmountUsed)
	assert.Equal(t, sttBalance-71, token.RemainQuota)
	assert.Equal(t, sttBalance, user.Quota)
}

func TestRealtimeTranscriptionLiveZeroSeconds(t *testing.T) {
	client, peer := sttReady(t, "fixturestt", "gpt-live-transcribe")
	sttPush(t, client, peer)
	sttWrite(t, peer, sttCommitted)
	sttRead(t, client, "input_audio_buffer.committed")
	final := `{"type":"conversation.item.input_audio_transcription.completed","event_id":"done1","item_id":"A","content_index":0,"transcript":"hello","usage":{"type":"duration","seconds":0}}`
	sttWrite(t, peer, final)
	require.JSONEq(t, final, sttRead(t, client, "conversation.item.input_audio_transcription.completed"))
	require.NoError(t, client.Close())
	sttClosed(t, peer)
	waitForTranscriptionRefund(t, "fixturestt")
	var n int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&n).Error)
	assert.Zero(t, n)
}

func TestRealtimeTranscriptionHandshake(t *testing.T) {
	for _, name := range []string{"gpt-live-transcribe-v2", "other-transcribe"} {
		t.Run(name, func(t *testing.T) {
			client, peer := sttReady(t, "fixturestt", name)
			sttPush(t, client, peer)
			for _, frame := range []string{sttCommitted, sttDelta, sttCompleted} {
				sttWrite(t, peer, frame)
				require.JSONEq(t, frame, sttRead(t, client, gjson.Get(frame, "type").String()))
			}
			if name == "other-transcribe" {
				sttPosting(t, client, 10, 8, 2)
				return
			}
			sttBalanceCheck(t, 20)          // 6 audio * 2 + 2 text + 2 output * 3
			sttWrite(t, peer, sttCompleted) // replay must not leak into the next turn or charge twice
			sttPush(t, client, peer)
			second := `{"type":"conversation.item.input_audio_transcription.completed","event_id":"done2","item_id":"B","content_index":0,"transcript":"next","usage":{"type":"tokens","input_tokens":3,"output_tokens":1,"total_tokens":4}}`
			ack := `{"type":"input_audio_buffer.committed","event_id":"ack2","item_id":"B","previous_item_id":"A"}`
			sttWrite(t, peer, second)
			// Like the client smoke: a late partial cannot replace the held final.
			sttWrite(t, peer, strings.Replace(sttDelta, `"A"`, `"B"`, 1))
			sttWrite(t, peer, ack)
			require.JSONEq(t, ack, sttRead(t, client, "input_audio_buffer.committed"))
			require.JSONEq(t, second, sttRead(t, client, "conversation.item.input_audio_transcription.completed"))
			sttBalanceCheck(t, 29)
			sttPosting(t, client, 29, 11, 3)
		})
	}
}

func TestRealtimeTranscriptionLiveOptions(t *testing.T) {
	for _, delay := range []string{"client-default", "minimal", "low", "medium", "high", "xhigh"} {
		t.Run(delay, func(t *testing.T) {
			options := `"languages":["zh-cn","en","yue"],"keywords":["星爱","AC-42"],"delay":"` + delay + `","prompt":"星爱语音测试",`
			update := strings.Replace(sttUpdate, `"model":`, options+`"model":`, 1)
			first := strings.Replace(update, `,"turn_detection":null`, "", 1)
			if delay == "client-default" {
				// Existing client: no event ID or hints, explicit manual turn detection.
				update = strings.Replace(sttUpdate, `"event_id":"requested",`, "", 1)
				first = update
			}
			client, peer, id := sttLink(t, "fixturestt", first)
			sttWrite(t, peer, sttCreated)
			request := sttRead(t, peer, "session.update")
			require.JSONEq(t, strings.Replace(update, "gpt-live-transcribe", "vendor-transcribe", 1), request)
			ack := strings.NewReplacer(`"session.update"`, `"session.updated"`, "gpt-live-transcribe", "vendor-transcribe", `,"turn_detection":null`, "").Replace(update)
			sttWrite(t, peer, ack)
			got := sttRead(t, client, "session.updated")
			expected := strings.Replace(update, `"session.update"`, `"session.updated"`, 1)
			require.JSONEq(t, strings.Replace(expected, `"audio":`, `"id":"`+id+`","audio":`, 1), got)

			// A live provider emits text before the user finishes speaking.
			sttWrite(t, client, sttAppend)
			require.JSONEq(t, sttAppend, sttRead(t, peer, "input_audio_buffer.append"))
			sttWrite(t, peer, sttDelta)
			require.JSONEq(t, sttDelta, sttRead(t, client, "conversation.item.input_audio_transcription.delta"))
			sttPush(t, client, peer) // another append, then the manual commit
			for _, frame := range []string{sttCommitted, sttCompleted} {
				sttWrite(t, peer, frame)
				require.JSONEq(t, frame, sttRead(t, client, gjson.Get(frame, "type").String()))
			}
			sttPosting(t, client, 1, 0, 0) // sub-centisecond Live audio still costs one quota unit
			sttClosed(t, peer)
		})
	}
}

func TestRealtimeTranscriptionLanguageCompatibility(t *testing.T) {
	for _, name := range []string{"gpt-live-transcribe", "other-transcribe"} {
		t.Run(name, func(t *testing.T) {
			update := strings.NewReplacer("gpt-live-transcribe", name, `"model":`, `"language":"en","model":`).Replace(sttUpdate)
			client, peer, _ := sttLink(t, "fixturestt", update)
			sttWrite(t, peer, sttCreated)
			if name == "gpt-live-transcribe" {
				update = strings.NewReplacer(name, "vendor-transcribe", `"language":"en"`, `"languages":["en"]`).Replace(update)
			}
			require.JSONEq(t, update, sttRead(t, peer, "session.update"))
			require.NoError(t, client.Close())
			sttClosed(t, peer)
		})
	}
}

func TestRealtimeTranscriptionFinalHandshake(t *testing.T) {
	const authProtocol = "realtime, openai-insecure-api-key.limitedstt"
	for _, tc := range []struct {
		name, beta, protocol, override string
	}{
		{name: "plain"},
		{name: "subprotocol", protocol: authProtocol, override: `{"Authorization":"Bearer fixtureoverride","X-Qa":"keep"}`},
		{name: "beta header", beta: "realtime=v1"},
		{name: "beta protocol", protocol: authProtocol + ", openai-beta.realtime-v1"},
		{name: "beta override", override: `{"OpenAI-Beta":"realtime=v1"}`},
		{name: "beta protocol override", override: `{"Sec-WebSocket-Protocol":"openai-beta.realtime-v1"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				assert.Equal(t, sttPath+"&trace=keep&trace=two%2Bthree", r.URL.RequestURI())
				assert.Empty(t, r.Header.Values("OpenAI-Beta"))
				assert.Empty(t, r.Header.Values("Sec-WebSocket-Protocol"))
				if tc.name == "subprotocol" {
					assert.Equal(t, "Bearer fixtureoverride", r.Header.Get("Authorization"))
					assert.Equal(t, "keep", r.Header.Get("X-Qa"))
				} else {
					assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
				}
				ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
				if !assert.NoError(t, err) {
					return
				}
				defer ws.Close()
				if !assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(sttCreated))) {
					return
				}
				_ = ws.SetReadDeadline(time.Now().Add(3 * time.Second))
				_, data, err := ws.ReadMessage()
				if !assert.NoError(t, err) {
					return
				}
				assert.Equal(t, "vendor-transcribe", gjson.GetBytes(data, "session.audio.input.transcription.model").String())
				assert.NoError(t, ws.WriteMessage(websocket.TextMessage, []byte(strings.Replace(string(data), `"session.update"`, `"session.updated"`, 1))))
				_, _, _ = ws.ReadMessage()
			}))
			t.Cleanup(provider.Close)
			srv := newTranscriptionGateway(t, provider.URL, func() {
				var wallet, token []int
				require.NoError(t, model.DB.Raw(`SELECT delta FROM movements WHERE source = 'wallet' ORDER BY rowid`).Scan(&wallet).Error)
				require.NoError(t, model.DB.Raw(`SELECT delta FROM movements WHERE source = 'token' ORDER BY rowid`).Scan(&token).Error)
				t.Logf("after drain: wallet=%v token=%v", wallet, token)
				if tc.beta != "" || strings.Contains(tc.protocol, "openai-beta") {
					assert.Empty(t, wallet)
					assert.Empty(t, token)
					return
				}
				assert.Equal(t, []int{-142, 142}, wallet)
				assert.Equal(t, []int{-142, 142}, token)
				var tok model.Token
				require.NoError(t, model.DB.First(&tok, 2).Error)
				assert.Zero(t, tok.UsedQuota)
				assert.Equal(t, sttBalance, tok.RemainQuota)
			})
			// SQLite-only fixture: observe committed movements, not just a net balance.
			require.NoError(t, model.DB.Exec(`CREATE TEMP TABLE movements(source TEXT, delta INTEGER)`).Error)
			require.NoError(t, model.DB.Exec(`CREATE TEMP TRIGGER wallet_changes AFTER UPDATE OF quota ON users WHEN NEW.id=1
                BEGIN INSERT INTO movements VALUES ('wallet', NEW.quota-OLD.quota); END`).Error)
			require.NoError(t, model.DB.Exec(`CREATE TEMP TRIGGER token_changes AFTER UPDATE OF remain_quota ON tokens WHEN NEW.id=2
                BEGIN INSERT INTO movements VALUES ('token', NEW.remain_quota-OLD.remain_quota); END`).Error)
			if tc.override != "" {
				require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 1).Update("header_override", tc.override).Error)
			}
			headers := http.Header{"Authorization": {"Bearer limitedstt"}}
			if tc.protocol != "" {
				headers.Del("Authorization")
				headers.Set("Sec-WebSocket-Protocol", tc.protocol)
			}
			if tc.beta != "" {
				headers.Set("OpenAI-Beta", tc.beta)
			}
			path := sttPath + "&model=gpt-live-transcribe&trace=keep&trace=two%2Bthree"
			client, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+path, headers)
			if client != nil {
				defer client.Close()
			}
			if tc.beta != "" || strings.Contains(tc.protocol, "openai-beta") {
				require.Error(t, err)
				require.NotNil(t, resp)
				defer resp.Body.Close()
				require.Equal(t, http.StatusBadRequest, resp.StatusCode)
				assert.Zero(t, hits.Load())
				return
			}
			require.NoError(t, err)
			require.NoError(t, client.SetReadDeadline(time.Now().Add(5*time.Second)))
			sttRead(t, client, "session.created")
			sttWrite(t, client, sttUpdate)
			if strings.Contains(tc.override, "realtime") {
				assert.Equal(t, "unsupported_realtime_beta", gjson.Get(sttRead(t, client, "error"), "error.code").String())
				assert.Zero(t, hits.Load())
				return
			}
			assert.Equal(t, "gpt-live-transcribe", gjson.Get(sttRead(t, client, "session.updated"), "session.audio.input.transcription.model").String())
			assert.Equal(t, int32(1), hits.Load())
		})
	}
}

func TestRealtimeTranscriptionUnknownCompatibleUpstreamFailsClosed(t *testing.T) {
	var hits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(origin.Close)
	srv := newTranscriptionGateway(t, origin.URL)
	var ch model.Channel
	require.NoError(t, model.DB.First(&ch, 1).Error)
	ch.SetOtherSettings(dto.ChannelOtherSettings{}) // no explicit GA opt-in for this unknown endpoint
	require.NoError(t, model.DB.Model(&ch).Update("settings", ch.OtherSettings).Error)

	client := sttConnect(t, srv, "fixturestt", sttPath)
	defer client.Close()
	require.Equal(t, "session.created", gjson.Get(sttRead(t, client, "session.created"), "type").String())
	sttWrite(t, client, sttUpdate)
	errorFrame := sttRead(t, client, "error")
	require.Equal(t, "server_error", gjson.Get(errorFrame, "error.code").String())
	assert.Zero(t, hits.Load(), "unknown compatible upstream must not receive an unconfirmed GA session")
}

func TestRealtimeTranscriptionDenied(t *testing.T) {
	var hits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(500) }))
	t.Cleanup(origin.Close)
	srv := newTranscriptionGateway(t, origin.URL)
	for _, tc := range []struct {
		key, path string
		status    int
	}{
		{"invalid", sttPath, 401}, {"fixturestt", sttPath + "&intent=transcription", 400}, {"fixturestt", sttPath + "&model=a&model=b", 400},
	} {
		_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+tc.path, http.Header{"Authorization": {"Bearer " + tc.key}})
		require.Error(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, tc.status, resp.StatusCode)
		resp.Body.Close()
	}
	for _, tc := range []struct{ name, key, query, first, code string }{
		{"before-update", "fixturestt", "", sttAppend, "invalid_request_error"},
		{"missing-model", "fixturestt", "&model=gpt-live-transcribe", strings.Replace(sttUpdate, `"model":"gpt-live-transcribe"`, "", 1), "invalid_model"},
		{"malformed-model", "fixturestt", "", strings.Replace(sttUpdate, "gpt-live-transcribe", "two models", 1), "invalid_model"},
		{"conflict", "fixturestt", "&model=other-transcribe", sttUpdate, "invalid_model"},
		{"duplicate-model", "fixturestt", "", strings.Replace(sttUpdate, `"model":`, `"model":"other-transcribe","model":`, 1), "invalid_request_error"},
		{"alias-selector", "fixturestt", "", strings.Replace(sttUpdate, `"model":`, `"Model":"other-transcribe","model":`, 1), "invalid_request_error"},
		{"top-level", "fixturestt", "", strings.Replace(sttUpdate, `"audio":`, `"model":"other-transcribe","audio":`, 1), "invalid_request_error"},
		{"token-denied", "limitedstt", "", strings.Replace(sttUpdate, "gpt-live-transcribe", "other-transcribe", 1), "permission_denied"},
		{"no-channel", "fixturestt", "", strings.Replace(sttUpdate, "gpt-live-transcribe", "unavailable", 1), "model_not_found"},
		{"low-quota", "poorstt", "", sttUpdate, "insufficient_quota"},
		{"server-vad", "fixturestt", "", strings.Replace(sttUpdate, `null`, `{"type":"server_vad"}`, 1), "invalid_request_error"},
		{"semantic-vad", "fixturestt", "", strings.Replace(sttUpdate, `null`, `{"type":"semantic_vad"}`, 1), "invalid_request_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := sttConnect(t, srv, tc.key, sttPath+tc.query)
			sttRead(t, client, "session.created")
			sttWrite(t, client, tc.first)
			frame := sttRead(t, client, "error")
			assert.Equal(t, tc.code, gjson.Get(frame, "error.code").String())
			sttClosed(t, client)
		})
	}
	for _, options := range []string{
		`"languages":"en"`, `"languages":["en",null]`, `"languages":["bad tag"]`, `"languages":null`,
		`"language":"en","languages":["en"]`, `"keywords":["a\nb"]`, `"keywords":["a\rb"]`,
		`"keywords":["<foo"]`, `"keywords":["bar>"]`, `"keywords":[{"model":"other"}]`, `"keywords":false`,
		`"delay":"slow"`, `"delay":1`, `"delay":"low","delay":"high"`, `"prompt":{}`, `"extra":true`,
	} {
		t.Run(options, func(t *testing.T) {
			client := sttConnect(t, srv, "fixturestt", sttPath)
			sttRead(t, client, "session.created")
			sttWrite(t, client, strings.Replace(sttUpdate, `"model":`, options+`,"model":`, 1))
			require.Equal(t, "invalid_request_error", gjson.Get(sttRead(t, client, "error"), "error.code").String())
			sttClosed(t, client)
		})
	}
	// A priced model with a disabled ability must not be reachable either.
	require.NoError(t, model.DB.Model(&model.Ability{}).Where("model = ?", "gpt-live-transcribe").UpdateColumn("enabled", false).Error)
	client := sttConnect(t, srv, "fixturestt", sttPath)
	sttRead(t, client, "session.created")
	sttWrite(t, client, sttUpdate)
	require.Equal(t, "model_not_found", gjson.Get(sttRead(t, client, "error"), "error.code").String())
	sttClosed(t, client)

	// Admin channel pins must not override token or channel model restrictions.
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", 1).UpdateColumn("role", common.RoleAdminUser).Error)
	for _, key := range []string{"limitedstt-2", "fixturestt-1"} {
		client := sttConnect(t, srv, key, sttPath)
		sttRead(t, client, "session.created")
		sttWrite(t, client, strings.Replace(sttUpdate, "gpt-live-transcribe", "other-transcribe", 1))
		require.Equal(t, "permission_denied", gjson.Get(sttRead(t, client, "error"), "error.code").String())
		sttClosed(t, client)
	}
	assert.Zero(t, hits.Load())
	sttBalanceCheck(t, 0)
}

func TestRealtimeTranscriptionNotReady(t *testing.T) {
	for _, stage := range []string{"wrong-model", "wrong-rate", "not-null", "upstream-error", "early-audio", "timeout", "cancel", "late-update", "duplicate-created"} {
		t.Run(stage, func(t *testing.T) {
			key := "fixturestt"
			if stage == "timeout" {
				key = "shortstt"
			}
			client, peer, ack, _ := sttPair(t, key, "gpt-live-transcribe")
			switch stage {
			case "duplicate-created":
				sttWrite(t, peer, sttCreated)
			case "wrong-model":
				sttWrite(t, peer, strings.Replace(ack, "vendor-transcribe", "wrong", 1))
			case "wrong-rate":
				sttWrite(t, peer, strings.Replace(ack, "24000", "16000", 1))
			case "not-null":
				sttWrite(t, peer, strings.Replace(ack, "null", "{}", 1))
			case "upstream-error":
				sttWrite(t, peer, `{"type":"error","error":{"code":"invalid_model","message":"fixtureprovider"}}`)
			case "early-audio":
				sttWrite(t, client, sttAppend)
			case "cancel":
				client.Close()
			case "late-update":
				sttWrite(t, peer, ack)
				sttRead(t, client, "session.updated")
				sttWrite(t, client, strings.Replace(sttUpdate, "gpt-live-transcribe", "other-transcribe", 1))
			}
			if stage != "cancel" {
				frame := sttRead(t, client, "error")
				assert.NotContains(t, frame, "fixtureprovider")
				sttClosed(t, client)
			}
			sttClosed(t, peer)
			waitForTranscriptionRefund(t, key)
		})
	}
}

func TestRealtimeTranscriptionInterrupted(t *testing.T) {
	for _, stage := range []string{"partial-disconnect", "missing-commit-ack", "wrong-item", "failed", "bad-usage"} {
		t.Run(stage, func(t *testing.T) {
			client, peer := sttReady(t, "fixturestt", "gpt-live-transcribe-v2")
			sttPush(t, client, peer)
			switch stage {
			case "partial-disconnect":
				sttWrite(t, peer, sttDelta)
				require.JSONEq(t, sttDelta, sttRead(t, client, "conversation.item.input_audio_transcription.delta"))
				sttPosting(t, client, 5, 1, 1)
				sttClosed(t, peer)
				return
			case "missing-commit-ack":
				sttWrite(t, peer, sttCompleted)
				peer.Close()
			case "wrong-item":
				sttWrite(t, peer, sttCommitted)
				sttRead(t, client, "input_audio_buffer.committed")
				sttWrite(t, peer, strings.Replace(sttCompleted, `"A"`, `"B"`, 1))
			case "failed":
				sttWrite(t, peer, `{"type":"conversation.item.input_audio_transcription.failed","item_id":"A","error":{"message":"fault"}}`)
			case "bad-usage":
				sttWrite(t, peer, strings.Replace(sttCompleted, `"output_tokens":2`, `"output_tokens":-2`, 1))
			}
			sttRead(t, client, "error")
			if stage == "missing-commit-ack" {
				sttPosting(t, client, 20, 8, 2)
			} else {
				sttPosting(t, client, 2, 1, 0)
			}
		})
	}
}

func TestRealtimeTranscriptionDurationAndPCM(t *testing.T) {
	for _, mode := range []string{"duration", "missing-usage", "fixed-price", "cancel-after-final"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "fixed-price" {
				old := ratio_setting.ModelPrice2JSONString()
				t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(old)) })
				require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"gpt-live-transcribe-v2":0.002}`))
			}
			client, peer := sttReady(t, "fixturestt", "gpt-live-transcribe-v2")
			// Ten 100 ms packets, identical to one second of synthetic 24 kHz PCM16.
			packet := `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 4800)) + `"}`
			for range 10 {
				sttWrite(t, client, packet)
				require.JSONEq(t, packet, sttRead(t, peer, "input_audio_buffer.append"))
			}
			sttWrite(t, client, sttCommit)
			sttRead(t, peer, "input_audio_buffer.commit")
			sttWrite(t, peer, sttCommitted)
			sttRead(t, client, "input_audio_buffer.committed")
			final := `{"type":"conversation.item.input_audio_transcription.completed","item_id":"A","event_id":"one","content_index":0,"transcript":"hello"`
			if mode != "missing-usage" {
				final += `,"usage":{"type":"duration","seconds":1}`
			}
			final += "}"
			sttWrite(t, peer, final)
			require.JSONEq(t, final, sttRead(t, client, "conversation.item.input_audio_transcription.completed"))
			switch mode {
			case "fixed-price":
				sttPosting(t, client, 1000, 27, 1)
			case "cancel-after-final":
				sttWrite(t, client, packet)
				sttRead(t, peer, "input_audio_buffer.append")
				sttPosting(t, client, 61, 29, 1)
			default:
				sttPosting(t, client, 57, 27, 1)
			}
		})
	}
}

var rateFixtureID atomic.Int32

func TestRealtimeTranscriptionRateLimit(t *testing.T) {
	old, limit := setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount
	t.Cleanup(func() { setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount = old, limit })
	setting.ModelRequestRateLimitEnabled, setting.ModelRequestRateLimitCount = true, 1
	srv := newTranscriptionGateway(t, "http://127.0.0.1:1")
	// Rate limiter buckets live for the process lifetime, including go test -count.
	id := 1000 + int(rateFixtureID.Add(1))
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", 1).UpdateColumn("id", id).Error)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 1).UpdateColumn("user_id", id).Error)
	client := sttConnect(t, srv, "fixturestt", sttPath)
	sttRead(t, client, "session.created")
	client.Close()
	_, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+sttPath, http.Header{"Authorization": {"Bearer fixturestt"}})
	require.Error(t, err)
	require.NotNil(t, resp)
	defer resp.Body.Close()
	require.Equal(t, 429, resp.StatusCode)
}

func TestRealtimeTranscriptionLegacyRoutes(t *testing.T) {
	chat := make(chan *websocket.Conn, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
		switch r.URL.RequestURI() {
		case "/v1/realtime?model=talk":
			assert.Equal(t, "realtime=v1", r.Header.Get("OpenAI-Beta"))
			ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if assert.NoError(t, err) {
				chat <- ws
			}
		case "/v1/audio/transcriptions":
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "batch", r.FormValue("model"))
			file, header, err := r.FormFile("file")
			if !assert.NoError(t, err) {
				return
			}
			defer file.Close()
			assert.Equal(t, "synthetic.wav", header.Filename)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"text":"batch-transcribed","usage":{"input_tokens":4,"output_tokens":1,"total_tokens":5}}`)
		default:
			t.Errorf("unexpected route: %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(provider.Close)
	srv := newTranscriptionGateway(t, provider.URL)
	client := sttConnect(t, srv, "fixturestt", "/v1/realtime?model=talk")
	select {
	case peer := <-chat:
		defer peer.Close()
		created := `{"type":"session.created","session":{"type":"realtime"}}`
		sttWrite(t, peer, created)
		require.JSONEq(t, created, sttRead(t, client, "session.created"))
		sttWrite(t, client, `{"type":"response.create"}`)
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(3*time.Second)))
		sttRead(t, peer, "response.create")
		require.NoError(t, client.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")))
		client.Close()
		sttClosed(t, peer)
	case <-time.After(3 * time.Second):
		t.Fatal("chat did not connect")
	}
	service.InitHttpClient()
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	require.NoError(t, form.WriteField("model", "batch"))
	file, err := form.CreateFormFile("file", "synthetic.wav")
	require.NoError(t, err)
	_, err = io.WriteString(file, "RIFF\xe4\x12\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\xc0\x5d\x00\x00\x80\xbb\x00\x00\x02\x00\x10\x00data\xc0\x12\x00\x00")
	require.NoError(t, err)
	_, err = file.Write(make([]byte, 4800))
	require.NoError(t, err)
	require.NoError(t, form.Close())
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/audio/transcriptions", &buf)
	require.NoError(t, err)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Authorization", "Bearer fixturestt")
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	result, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, 200, resp.StatusCode, "%s", result)
	assert.Equal(t, "batch-transcribed", gjson.GetBytes(result, "text").String())
}

func TestRealtimeTranscriptionTiered(t *testing.T) {
	saved := make(map[string]string)
	require.NoError(t, config.GlobalConfig.SaveToDB(func(k, v string) error {
		if strings.HasPrefix(k, "billing_setting.") {
			saved[k] = v
		}
		return nil
	}))
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })
	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"gpt-live-transcribe-v2":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"gpt-live-transcribe-v2":"tier(\"voice\", p * 2 + ai * 10 + c * 4)"}`,
	}))
	client, peer := sttReady(t, "fixturestt", "gpt-live-transcribe-v2")
	sttPush(t, client, peer)
	sttWrite(t, peer, sttCommitted)
	sttRead(t, client, "input_audio_buffer.committed")
	sttWrite(t, peer, sttCompleted)
	sttRead(t, client, "conversation.item.input_audio_transcription.completed")
	sttPosting(t, client, 36, 8, 2) // (2*2+6*10+2*4)/2; audio must not also appear in p
}

func TestRealtimeTranscriptionInsufficientForAppend(t *testing.T) {
	client, peer := sttReady(t, "fixturestt", "gpt-live-transcribe-v2")
	sttBalanceCheck(t, 10)
	require.NoError(t, model.DB.Model(&model.Token{}).Where("id = ?", 1).UpdateColumn("remain_quota", 1).Error)
	sttWrite(t, client, `{"type":"input_audio_buffer.append","audio":"`+base64.StdEncoding.EncodeToString(make([]byte, 48000))+`"}`)
	require.Equal(t, "insufficient_quota", gjson.Get(sttRead(t, client, "error"), "error.code").String())
	sttClosed(t, peer)
	require.Eventually(t, func() bool {
		var u model.User
		var tok model.Token
		return model.DB.First(&u, 1).Error == nil && model.DB.First(&tok, 1).Error == nil && u.Quota == sttBalance && tok.RemainQuota == 11
	}, 2*time.Second, time.Millisecond)
}

func TestRealtimeTranscriptionWaitForUpdate(t *testing.T) {
	var hits atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1); w.WriteHeader(500) }))
	defer provider.Close()
	srv := newTranscriptionGateway(t, provider.URL)
	client := sttConnect(t, srv, "shortstt", sttPath)
	sttRead(t, client, "session.created")
	assert.Equal(t, "timeout", gjson.Get(sttRead(t, client, "error"), "error.code").String())
	sttClosed(t, client)
	assert.Zero(t, hits.Load())
	sttBalanceCheck(t, 0)
}

func TestRealtimeTranscriptionWrongProviderSession(t *testing.T) {
	client, peer, _ := sttLink(t, "fixturestt", sttUpdate)
	sttWrite(t, peer, `{"type":"session.created","session":{"type":"realtime"}}`)
	sttRead(t, client, "error")
	sttClosed(t, peer)
	sttClosed(t, client)
	waitForTranscriptionRefund(t, "fixturestt")
}

func TestRealtimeTranscriptionSessionIdentity(t *testing.T) {
	client, peer, _ := sttLink(t, "fixturestt", sttUpdate)
	want := strings.Replace(sttUpdate, "gpt-live-transcribe", "vendor-transcribe", 1)
	sttWrite(t, peer, `{"type":"session.created","session":{"type":"transcription","id":"session-a"}}`)
	require.JSONEq(t, want, sttRead(t, peer, "session.update"))
	wrongSession := strings.NewReplacer(`"session.update"`, `"session.updated"`, `"audio":`, `"id":"session-b","audio":`).Replace(want)
	sttWrite(t, peer, wrongSession)
	sttRead(t, client, "error")
	sttClosed(t, peer)
	sttClosed(t, client)
	waitForTranscriptionRefund(t, "fixturestt")
}

func TestRealtimeTranscriptionSubscription(t *testing.T) {
	client, peer := sttReady(t, "subscription", "gpt-live-transcribe-v2")
	sttPush(t, client, peer)
	sttWrite(t, peer, sttCommitted)
	sttRead(t, client, "input_audio_buffer.committed")
	sttWrite(t, peer, sttCompleted)
	sttRead(t, client, "conversation.item.input_audio_transcription.completed")
	require.NoError(t, client.Close())
	var logs []model.Log
	require.Eventually(t, func() bool {
		return model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error == nil && len(logs) > 0
	}, 2*time.Second, time.Millisecond)
	require.Len(t, logs, 1)
	assert.Equal(t, 20, logs[0].Quota)
	var sub model.UserSubscription
	var user model.User
	var token model.Token
	require.NoError(t, model.DB.First(&sub, 1).Error)
	require.NoError(t, model.DB.First(&user, 1).Error)
	require.NoError(t, model.DB.First(&token, 1).Error)
	assert.EqualValues(t, 20, sub.AmountUsed)
	assert.Equal(t, sttBalance, user.Quota)
	assert.Equal(t, sttBalance-20, token.RemainQuota)
}

func TestRealtimeTranscriptionCommitTimeout(t *testing.T) {
	client, peer := sttReady(t, "shortstt", "gpt-live-transcribe-v2")
	sttPush(t, client, peer)
	sttWrite(t, peer, sttCommitted)
	sttRead(t, client, "input_audio_buffer.committed")
	sttRead(t, client, "error")
	sttClosed(t, peer)
	sttClosed(t, client)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Contains(t, logs[0].Content, "interrupted")
	assert.Equal(t, 2, logs[0].Quota)
	var token model.Token
	require.NoError(t, model.DB.First(&token, 4).Error)
	assert.Equal(t, sttBalance-2, token.RemainQuota)
}

func TestRealtimeTranscriptionCancelDuringUpgrade(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-release:
		}
	}))
	t.Cleanup(provider.Close)
	srv := newTranscriptionGateway(t, provider.URL)
	defer close(release)
	client := sttConnect(t, srv, "fixturestt", sttPath)
	sttRead(t, client, "session.created")
	sttWrite(t, client, sttUpdate)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("provider did not receive handshake")
	}
	require.NoError(t, client.Close())
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("provider upgrade still pending after cancellation")
	}
	waitForTranscriptionRefund(t, "fixturestt")
}

func TestRealtimeTranscriptionSettlement(t *testing.T) {
	// 240 ms of PCM reserves 12. The provider reports 20 for a final;
	// a disconnect after "hello" costs 15 under the same fixture rates.
	for _, tc := range []struct {
		name    string
		subLeft int
		partial bool
		charged int
	}{
		{"final", 20, false, 20},
		{"final-short", 16, false, 12},
		{"partial", 20, true, 15},
		{"partial-short", 14, true, 12},
		{"token-short", 100, false, 12},
		{"wallet-short", 0, true, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key := "subscription"
			if tc.subLeft == 0 {
				key = "fixturestt"
			}
			client, peer := sttReady(t, key, "gpt-live-transcribe-v2", tc.subLeft)
			pcm := `{"type":"input_audio_buffer.append","audio":"` + base64.StdEncoding.EncodeToString(make([]byte, 11520)) + `"}`
			sttWrite(t, client, pcm)
			require.JSONEq(t, pcm, sttRead(t, peer, "input_audio_buffer.append"))
			sttWrite(t, client, sttCommit)
			sttRead(t, peer, "input_audio_buffer.commit")
			sttWrite(t, peer, sttCommitted)
			sttRead(t, client, "input_audio_buffer.committed")
			// Simulate a competing spend after the audio reservation. Teardown
			// must not undo a rejected top-up with an unchecked second debit.
			tokenBalance, walletBalance := sttBalance, sttBalance
			switch tc.name {
			case "token-short":
				tokenBalance = 16
				require.NoError(t, model.DB.Model(&model.Token{}).Where("id = 1").UpdateColumn("remain_quota", tokenBalance-12).Error)
			case "wallet-short":
				walletBalance = 14
				require.NoError(t, model.DB.Model(&model.User{}).Where("id = 1").UpdateColumn("quota", walletBalance-12).Error)
			}
			due, input, output := 20, 8, 2
			if tc.partial {
				due, input, output = 15, 6, 1
				sttWrite(t, peer, sttDelta)
				require.JSONEq(t, sttDelta, sttRead(t, client, "conversation.item.input_audio_transcription.delta"))
			} else {
				sttWrite(t, peer, sttCompleted)
				if tc.charged < due {
					require.Equal(t, "insufficient_quota", gjson.Get(sttRead(t, client, "error"), "error.code").String())
					sttClosed(t, client)
				} else {
					require.JSONEq(t, sttCompleted, sttRead(t, client, "conversation.item.input_audio_transcription.completed"))
				}
			}
			require.NoError(t, client.Close())
			sttClosed(t, peer)
			var logs []model.Log
			require.Eventually(t, func() bool {
				return model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error == nil && len(logs) > 0
			}, 2*time.Second, time.Millisecond)
			require.Len(t, logs, 1)
			log := logs[0]
			assert.Equal(t, input, log.PromptTokens)
			assert.Equal(t, output, log.CompletionTokens)
			assert.Equal(t, tc.charged, log.Quota)
			assert.Equal(t, tc.partial || tc.charged < due, strings.Contains(log.Content, "interrupted"))
			if tc.charged < due {
				assert.True(t, gjson.Get(log.Other, "settlement_failed").Bool())
				assert.EqualValues(t, due, gjson.Get(log.Other, "expected_quota").Int())
				assert.EqualValues(t, due-tc.charged, gjson.Get(log.Other, "unsettled_quota").Int())
			} else {
				assert.False(t, gjson.Get(log.Other, "settlement_failed").Exists())
			}
			var user model.User
			var token model.Token
			var ch model.Channel
			require.NoError(t, model.DB.First(&user, 1).Error)
			require.NoError(t, model.DB.First(&token, 1).Error)
			require.NoError(t, model.DB.First(&ch, log.ChannelId).Error)
			assert.Equal(t, 1, user.RequestCount)
			assert.Equal(t, tc.charged, user.UsedQuota)
			assert.EqualValues(t, tc.charged, ch.UsedQuota)
			assert.Equal(t, tc.charged, token.UsedQuota)
			assert.Equal(t, tokenBalance-tc.charged, token.RemainQuota)
			if tc.subLeft > 0 {
				var sub model.UserSubscription
				require.NoError(t, model.DB.First(&sub, 1).Error)
				assert.EqualValues(t, sttBalance-tc.subLeft+tc.charged, sub.AmountUsed)
				assert.EqualValues(t, tc.charged, gjson.Get(log.Other, "subscription_consumed").Int())
				assert.Equal(t, walletBalance, user.Quota)
			} else {
				assert.Equal(t, walletBalance-tc.charged, user.Quota)
			}
		})
	}
}

func TestRealtimeTranscriptionSubscriptionCancel(t *testing.T) {
	client, peer := sttReady(t, "subscription", "gpt-live-transcribe-v2", 100)
	var record model.SubscriptionPreConsumeRecord
	require.NoError(t, model.DB.First(&record).Error)
	require.Equal(t, "consumed", record.Status)
	var sub model.UserSubscription
	var token model.Token
	require.NoError(t, model.DB.First(&sub, 1).Error)
	require.NoError(t, model.DB.First(&token, 1).Error)
	require.EqualValues(t, sttBalance-100+10, sub.AmountUsed)
	require.Equal(t, sttBalance-10, token.RemainQuota)
	require.NoError(t, client.Close())
	sttClosed(t, peer)

	// A stuck nested transaction must fail the test, not hang the test DB.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	db := model.DB.WithContext(ctx)
	require.Eventually(t, func() bool {
		var tk model.Token
		return db.First(&tk, 1).Error == nil && tk.RemainQuota == sttBalance && tk.UsedQuota == 0
	}, 2500*time.Millisecond, time.Millisecond)
	require.NoError(t, db.First(&record).Error)
	require.Equal(t, "refunded", record.Status)
	require.NoError(t, model.RefundSubscriptionPreConsume(record.RequestId)) // delivery retry
	require.NoError(t, db.First(&sub, 1).Error)
	assert.EqualValues(t, sttBalance-100, sub.AmountUsed)
	var n int64
	require.NoError(t, db.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&n).Error)
	assert.Zero(t, n)
}

func TestRealtimeTranscriptionZeroReplyRefund(t *testing.T) {
	setting := operation_setting.GetQiqiSetting()
	old := setting.ZeroReplyAutoRefundEnabled
	setting.ZeroReplyAutoRefundEnabled = true
	t.Cleanup(func() { setting.ZeroReplyAutoRefundEnabled = old })
	client, peer := sttReady(t, "subscription", "gpt-live-transcribe-v2", 100)
	sttPush(t, client, peer)
	sttWrite(t, peer, sttCommitted)
	sttRead(t, client, "input_audio_buffer.committed")
	sttWrite(t, peer, `{"type":"error","error":{"code":"server_error"}}`)
	sttRead(t, client, "error")
	sttClosed(t, client)
	sttClosed(t, peer)
	var logs []model.Log
	require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
	require.Len(t, logs, 1)
	assert.Zero(t, logs[0].Quota)
	assert.EqualValues(t, 2, gjson.Get(logs[0].Other, "zero_reply_refunded_quota").Int())
	assert.Zero(t, gjson.Get(logs[0].Other, "subscription_consumed").Int())
	assert.EqualValues(t, 100, gjson.Get(logs[0].Other, "subscription_remain").Int())
	var sub model.UserSubscription
	require.NoError(t, model.DB.First(&sub, 1).Error)
	assert.EqualValues(t, sttBalance-100, sub.AmountUsed)
	sttBalanceCheck(t, 0)
	var u model.User
	var ch model.Channel
	require.NoError(t, model.DB.First(&u, 1).Error)
	require.NoError(t, model.DB.First(&ch, logs[0].ChannelId).Error)
	assert.Equal(t, 1, u.RequestCount)
	assert.Zero(t, u.UsedQuota)
	assert.Zero(t, ch.UsedQuota)
}
