package router

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	rtcCalls        = "/v1/realtime/calls"
	rtcSecrets      = "/v1/realtime/client_secrets"
	rtcLiveSessions = "/v1/live/sessions"
	rtcOffer        = "v=0\r\no=- 100 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=ice-ufrag:fixture-offer\r\na=setup:actpass\r\n"
	rtcAnswer       = "v=0\r\no=- 101 2 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=audio 9 UDP/TLS/RTP/SAVPF 111\r\na=ice-ufrag:fixture-answer\r\na=setup:active\r\n"
	rtcConfig       = `{"type":"realtime","model":"talk","audio":{"input":{"turn_detection":null},"output":{"voice":"marin"}},"output_modalities":["audio"],"max_output_tokens":"inf","instructions":"private instruction","tools":[]}`
	rtcIssue        = `{"expires_after":{"anchor":"created_at","seconds":60},"session":` + rtcConfig + `}`
	rtcLiveConfig   = `{"type":"live","model":"talk","audio":{"output":{"voice":"marin"}}}`
	rtcLiveIssue    = `{"expires_after":{"anchor":"created_at","seconds":60},"session":` + rtcLiveConfig + `}`
)

func rtcGateway(t *testing.T, handler http.HandlerFunc, check ...func()) *httptest.Server {
	t.Helper()
	up := httptest.NewServer(handler)
	t.Cleanup(up.Close)
	return rtcGatewayAt(t, up.URL, check...)
}

func rtcGatewayAt(t *testing.T, upstreamURL string, check ...func()) *httptest.Server {
	t.Helper()
	old := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(old)) })
	srv := newTranscriptionGateway(t, upstreamURL, check...)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"talk":0.01}`))
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "first").Updates(map[string]any{
		"settings": `{"realtime_webrtc":true}`, "model_mapping": `{"talk":"vendor-chat"}`,
	}).Error)
	return srv
}

func rtcPost(t *testing.T, srv *httptest.Server, path, key, kind, body string, want int) (string, http.Header) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(body))
	require.NoError(t, err)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	req.Header.Set("Content-Type", kind)
	req.Header.Set("Origin", "https://client.example")
	req.Header.Set("Cookie", "browser=private")
	req.Header.Set("OpenAI-Organization", "browser-org")
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, want, resp.StatusCode, "%s", b)
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	assert.NotContains(t, string(b), "fixtureprovider")
	if want >= 400 {
		assert.True(t, gjson.GetBytes(b, "error.message").Exists(), "%s", b)
	}
	return string(b), resp.Header
}

func rtcForm(t *testing.T, typed bool, session string) (string, string) {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, field := range []struct{ name, kind, text string }{{"session", "application/json", session}, {"sdp", "application/sdp", rtcOffer}} {
		if !typed {
			require.NoError(t, w.WriteField(field.name, field.text))
			continue
		}
		p, err := w.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="` + field.name + `"; filename="blob"`}, "Content-Type": {field.kind}})
		require.NoError(t, err)
		_, err = io.WriteString(p, field.text)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return w.FormDataContentType(), b.String()
}

func TestRealtimeWebRTCOfficialClients(t *testing.T) {
	var calls atomic.Int32
	cost, err := common.QuotaFromFloatStrict(0.01 * common.QuotaPerUnit)
	require.NoError(t, err)
	srv := rtcGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, rtcCalls, r.URL.RequestURI())
		assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
		assert.Equal(t, "application/sdp", r.Header.Get("Accept"))
		for _, h := range []string{"OpenAI-Beta", "OpenAI-Organization", "Cookie", "Origin"} {
			assert.Empty(t, r.Header.Get(h))
		}
		mr, err := r.MultipartReader()
		if !assert.NoError(t, err) {
			return
		}
		data := map[string]string{}
		for {
			p, err := mr.NextPart()
			if err == io.EOF {
				break
			}
			if !assert.NoError(t, err) {
				return
			}
			assert.Equal(t, map[string]string{"session": "application/json", "sdp": "application/sdp"}[p.FormName()], p.Header.Get("Content-Type"))
			b, err := io.ReadAll(p)
			assert.NoError(t, err)
			data[p.FormName()] = string(b)
		}
		assert.Len(t, data, 2)
		assert.Equal(t, rtcOffer, data["sdp"])
		assert.JSONEq(t, strings.Replace(rtcConfig, `"talk"`, `"vendor-chat"`, 1), data["session"])
		w.Header().Set("Content-Type", "application/sdp; charset=utf-8")
		w.Header().Set("Location", "https://provider.example/v1/realtime/calls/rtc_ABC-123?private=true")
		w.Header().Set("Set-Cookie", "server=private")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, rtcAnswer)
	}, func() {
		sttBalanceCheck(t, cost*4)
		var logs []model.Log
		require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
		require.Len(t, logs, 4)
		for _, log := range logs {
			assert.Equal(t, "talk", log.ModelName)
			assert.Equal(t, cost, log.Quota)
			assert.Equal(t, 0, log.PromptTokens+log.CompletionTokens)
			assert.Equal(t, "call", gjson.Get(log.Other, "billing_unit").String())
			for _, value := range []string{"ice-ufrag", "private instruction", "ek_", "fixtureprovider"} {
				assert.NotContains(t, log.Other+log.Content, value)
			}
		}
		var user model.User
		require.NoError(t, model.DB.First(&user, 1).Error)
		assert.Equal(t, 4, user.RequestCount)
		assert.Equal(t, cost*4, user.UsedQuota)
		var ch model.Channel
		require.NoError(t, model.DB.First(&ch, 1).Error)
		assert.EqualValues(t, cost*4, ch.UsedQuota)
	})
	// Real browser preflight: Authorization is not covered by the wildcard.
	req, err := http.NewRequest(http.MethodOptions, srv.URL+rtcCalls, nil)
	require.NoError(t, err)
	req.Header.Set("Origin", "https://client.example")
	req.Header.Set("Access-Control-Request-Method", http.MethodPost)
	req.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	assert.Contains(t, strings.ToLower(resp.Header.Get("Access-Control-Allow-Headers")), "authorization")
	start := time.Now().Unix()
	issued, _ := rtcPost(t, srv, rtcSecrets, "sk-fixturestt", "application/json", rtcIssue, 200)
	secret := gjson.Get(issued, "value").String()
	require.True(t, strings.HasPrefix(secret, "ek_"))
	assert.NotContains(t, issued, "fixturestt")
	assert.NotContains(t, issued, "vendor-chat")
	assert.Equal(t, "talk", gjson.Get(issued, "session.model").String())
	assert.Equal(t, "realtime.session", gjson.Get(issued, "session.object").String())
	assert.NotEmpty(t, gjson.Get(issued, "session.id").String())
	assert.GreaterOrEqual(t, gjson.Get(issued, "expires_at").Int(), start+60)
	assert.LessOrEqual(t, gjson.Get(issued, "expires_at").Int(), time.Now().Unix()+60)
	require.Zero(t, calls.Load())
	sttBalanceCheck(t, 0)
	for _, typed := range []bool{true, false} {
		kind, form := rtcForm(t, typed, rtcConfig)
		answer, _ := rtcPost(t, srv, rtcCalls, "sk-fixturestt", kind, form, 201)
		assert.Equal(t, rtcAnswer, answer)
	}
	for range 2 { // reuse within the TTL, with a full independent charge
		answer, h := rtcPost(t, srv, rtcCalls, secret, "application/sdp", rtcOffer, 201)
		assert.Equal(t, rtcAnswer, answer)
		assert.Equal(t, "application/sdp", h.Get("Content-Type"))
		assert.Equal(t, rtcCalls+"/rtc_ABC-123", h.Get("Location"))
		assert.Contains(t, h.Get("Access-Control-Expose-Headers"), "Location")
		assert.Empty(t, h.Get("Set-Cookie"))
	}
	assert.EqualValues(t, 4, calls.Load())
}

func rtcLiveRequestBody(t *testing.T, session string) string {
	t.Helper()
	var config map[string]any
	require.NoError(t, common.Unmarshal([]byte(session), &config))
	body, err := common.Marshal(map[string]any{
		"session":   config,
		"transport": map[string]any{"type": "webrtc", "sdp": rtcOffer},
	})
	require.NoError(t, err)
	return string(body)
}

func TestRealtimeWebRTCLiveSessionAPI(t *testing.T) {
	var calls atomic.Int32
	cost, err := common.QuotaFromFloatStrict(0.01 * common.QuotaPerUnit)
	require.NoError(t, err)
	liveResponse, err := common.Marshal(map[string]any{
		"session":   map[string]string{"id": "live_upstream_123"},
		"transport": map[string]string{"type": "webrtc", "sdp": rtcAnswer},
	})
	require.NoError(t, err)
	srv := rtcGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, rtcLiveSessions, r.URL.RequestURI())
		assert.Equal(t, "Bearer fixtureprovider", r.Header.Get("Authorization"))
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
		assert.Equal(t, "application/json", r.Header.Get("Accept"))
		for _, h := range []string{"Cookie", "Origin"} {
			assert.Empty(t, r.Header.Get(h))
		}
		body, readErr := io.ReadAll(r.Body)
		assert.NoError(t, readErr)
		assert.JSONEq(t, `{"model":"vendor-chat","audio":{"output":{"voice":"marin"}}}`, gjson.GetBytes(body, "session").Raw)
		assert.False(t, gjson.GetBytes(body, "session.type").Exists())
		assert.Equal(t, "webrtc", gjson.GetBytes(body, "transport.type").String())
		assert.Equal(t, rtcOffer, gjson.GetBytes(body, "transport.sdp").String())
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(liveResponse)
	}, func() {
		sttBalanceCheck(t, cost*2)
		var logs []model.Log
		require.NoError(t, model.LOG_DB.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
		require.Len(t, logs, 2)
		for _, log := range logs {
			assert.Equal(t, "talk", log.ModelName)
			assert.Equal(t, cost, log.Quota)
			assert.Equal(t, "call", gjson.Get(log.Other, "billing_unit").String())
		}
	})

	body := rtcLiveRequestBody(t, `{"model":"talk","audio":{"output":{"voice":"marin"}}}`)
	created, _ := rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", body, http.StatusCreated)
	assert.Equal(t, "live_upstream_123", gjson.Get(created, "session.id").String())
	assert.Equal(t, "webrtc", gjson.Get(created, "transport.type").String())
	assert.Equal(t, rtcAnswer, gjson.Get(created, "transport.sdp").String())

	issued, _ := rtcPost(t, srv, rtcSecrets, "fixturestt", "application/json", rtcLiveIssue, http.StatusOK)
	secret := gjson.Get(issued, "value").String()
	require.True(t, strings.HasPrefix(secret, "ek_"))
	assert.Equal(t, "live", gjson.Get(issued, "session.type").String())
	assert.Equal(t, "live.session", gjson.Get(issued, "session.object").String())
	created, _ = rtcPost(t, srv, rtcLiveSessions, secret, "application/json", rtcLiveRequestBody(t, `{"type":"live","model":"batch"}`), http.StatusCreated)
	assert.Equal(t, rtcAnswer, gjson.Get(created, "transport.sdp").String())
	assert.EqualValues(t, 2, calls.Load())
}

func TestRealtimeWebRTCLiveInvalidAnswerRefunds(t *testing.T) {
	var calls atomic.Int32
	srv := rtcGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"session":{"id":"live_upstream_123"},"transport":{"type":"webrtc","sdp":"invalid"}}`)
	}, func() { sttBalanceCheck(t, 0) })

	rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", rtcLiveRequestBody(t, rtcLiveConfig), http.StatusBadGateway)
	assert.EqualValues(t, 1, calls.Load())
	waitForTranscriptionRefund(t, "fixturestt")
	var count int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&count).Error)
	assert.Zero(t, count)
}

func TestRealtimeWebRTCDoesNotRequireChannelOptIn(t *testing.T) {
	var calls atomic.Int32
	srv := rtcGateway(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, rtcCalls, r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/sdp")
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, rtcAnswer)
	})
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "first").Update("settings", `{}`).Error)
	issued, _ := rtcPost(t, srv, rtcSecrets, "fixturestt", "application/json", rtcIssue, 200)
	secret := gjson.Get(issued, "value").String()
	answer, _ := rtcPost(t, srv, rtcCalls, secret, "application/sdp", rtcOffer, 201)
	assert.Equal(t, rtcAnswer, answer)
	assert.EqualValues(t, 1, calls.Load())
}

func TestRealtimeWebRTCGates(t *testing.T) {
	srv := rtcGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected upstream call") }, func() { sttBalanceCheck(t, 0) })
	for _, tc := range []struct {
		key, path, body string
		status          int
	}{
		{"", rtcSecrets, rtcIssue, 401}, {"limitedstt", rtcSecrets, rtcIssue, 403},
		{"fixturestt", rtcSecrets, `{"session":{"type":"transcription","model":"talk"}}`, 400},
		{"fixturestt", rtcSecrets, `{"session":{"model":"talk","max_output_tokens":2147483648}}`, 400},
		{"fixturestt", rtcSecrets, `{"session":{"model":"talk","max_output_tokens":0}}`, 400},
		{"fixturestt", rtcSecrets, `{"session":{"model":"talk","max_output_tokens":null}}`, 400},
		{"fixturestt", rtcSecrets, `{"session":{"model":"talk"},"expires_after":{"seconds":9}}`, 400},
		{"fixturestt", rtcSecrets, `{"session":{"model":"talk"},"expires_after":{"seconds":7201}}`, 400},
		{"fixturestt", rtcSecrets, `{"session":{"model":"talk"},"expires_after":{"anchor":"other"}}`, 400},
		{"fixturestt", rtcSecrets, `{"session":{"model":"batch"}}`, 503},
		{"fixturestt", rtcSecrets + "?model=batch", rtcIssue, 400},
	} {
		rtcPost(t, srv, tc.path, tc.key, "application/json", tc.body, tc.status)
	}
	for _, tc := range []struct {
		path, key, body string
		status          int
	}{
		{rtcCalls, "fixturestt", rtcOffer, 400}, {rtcCalls + "?model=talk", "poorstt", rtcOffer, 403},
		{rtcCalls + "?model=talk", "limitedstt", rtcOffer, 403}, {rtcCalls + "?model=talk", "fixturestt", "not SDP", 400},
		{rtcCalls + "?model=talk", "fixturestt", strings.Repeat("x", 400<<10), 413},
		{rtcCalls + "?model=talk&model=batch", "fixturestt", rtcOffer, 400},
	} {
		rtcPost(t, srv, tc.path, tc.key, "application/sdp", tc.body, tc.status)
	}
	issued, _ := rtcPost(t, srv, rtcSecrets, "fixturestt", "application/json", rtcIssue, 200)
	secret := gjson.Get(issued, "value").String()
	rtcPost(t, srv, rtcSecrets, secret, "application/json", rtcIssue, 401)
	rtcPost(t, srv, rtcCalls+"?model=batch", secret, "application/sdp", rtcOffer, 400)
	kind, form := rtcForm(t, false, `{"type":"realtime","model":"batch"}`)
	rtcPost(t, srv, rtcCalls, secret, kind, form, 400)
	kind, form = rtcForm(t, false, rtcLiveConfig)
	rtcPost(t, srv, rtcCalls, "fixturestt", kind, form, 400)
	rtcPost(t, srv, rtcLiveSessions, "fixturestt", "application/json", rtcLiveRequestBody(t, rtcConfig), 400)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"talk":0}`))
	rtcPost(t, srv, rtcCalls, secret, "application/sdp", rtcOffer, 503)
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"talk":0.01}`))
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("name = ?", "first").Update("settings", `{}`).Error)
	token := model.DB.Model(&model.Token{}).Where("id = ?", 1)
	require.NoError(t, token.Update("allow_ips", "192.0.2.1").Error)
	rtcPost(t, srv, rtcCalls, secret, "application/sdp", rtcOffer, 403)
	require.NoError(t, token.Updates(map[string]any{"allow_ips": "", "status": common.TokenStatusDisabled}).Error)
	rtcPost(t, srv, rtcCalls, secret, "application/sdp", rtcOffer, 401)
	require.NoError(t, token.Updates(map[string]any{"status": common.TokenStatusEnabled, "model_limits_enabled": true, "model_limits": "batch"}).Error)
	rtcPost(t, srv, rtcCalls, secret, "application/sdp", rtcOffer, 403)
	require.NoError(t, token.Updates(map[string]any{"model_limits_enabled": false, "expired_time": time.Now().Unix() - 1}).Error)
	rtcPost(t, srv, rtcCalls, secret, "application/sdp", rtcOffer, 401)
	require.NoError(t, token.Updates(map[string]any{"expired_time": -1, "key": "rotatedfixture"}).Error)
	rtcPost(t, srv, rtcCalls, secret, "application/sdp", rtcOffer, 401)
}

func TestRealtimeWebRTCFailedAnswerRefund(t *testing.T) {
	for _, tc := range []struct {
		name       string
		upstream   int
		kind, body string
		status     int
	}{
		{"rejected", 400, "application/json", `{"error":"fixtureprovider"}`, 400},
		{"redirect", 307, "application/sdp", rtcAnswer, 502},
		{"not SDP", 200, "application/json", `{"value":"fixtureprovider"}`, 502},
		{"malformed", 201, "application/sdp", "error", 502},
		{"echoed offer", 201, "application/sdp", rtcOffer, 502},
		{"rejected media", 201, "application/sdp", strings.Replace(rtcAnswer, "m=audio 9", "m=audio 0", 1), 502},
		{"oversize", 201, "application/sdp", rtcAnswer + strings.Repeat("x", 128<<10), 502},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := rtcGateway(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var user model.User
				assert.NoError(t, model.DB.First(&user, 1).Error)
				assert.Less(t, user.Quota, sttBalance)
				w.Header().Set("Content-Type", tc.kind)
				w.Header().Set("Location", "/other")
				w.WriteHeader(tc.upstream)
				_, _ = io.WriteString(w, tc.body)
			})
			_, h := rtcPost(t, srv, rtcCalls+"?model=talk", "fixturestt", "application/sdp", rtcOffer, tc.status)
			assert.Empty(t, h.Get("Location"))
			assert.EqualValues(t, 1, calls.Load())
			waitForTranscriptionRefund(t, "fixturestt")
			var n int64
			require.NoError(t, model.LOG_DB.Model(&model.Log{}).Where("type = ?", model.LogTypeConsume).Count(&n).Error)
			assert.Zero(t, n)
		})
	}
}

func TestRealtimeWebRTCSubscription(t *testing.T) {
	cost, err := common.QuotaFromFloatStrict(0.01 * common.QuotaPerUnit)
	require.NoError(t, err)
	var count atomic.Int32
	srv := rtcGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if count.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/sdp")
		_, _ = io.WriteString(w, rtcAnswer)
	}, func() {
		var sub model.UserSubscription
		var token model.Token
		var user model.User
		require.NoError(t, model.DB.First(&sub, 1).Error)
		require.NoError(t, model.DB.First(&token, 1).Error)
		require.NoError(t, model.DB.First(&user, 1).Error)
		assert.EqualValues(t, cost, sub.AmountUsed)
		assert.Equal(t, sttBalance-cost, token.RemainQuota)
		assert.Equal(t, sttBalance, user.Quota)
		assert.Equal(t, 1, user.RequestCount)
	})
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.SubscriptionPreConsumeRecord{}))
	require.NoError(t, model.DB.Create(&model.SubscriptionPlan{Id: 1001, Title: "rtc", TotalAmount: sttBalance}).Error)
	require.NoError(t, model.DB.Create(&model.UserSubscription{Id: 1, UserId: 1, PlanId: 1001, Status: "active", AmountTotal: sttBalance, EndTime: time.Now().Unix() + 600}).Error)
	rtcPost(t, srv, rtcCalls+"?model=talk", "fixturestt", "application/sdp", rtcOffer, 502)
	require.Eventually(t, func() bool {
		var sub model.UserSubscription
		var token model.Token
		return model.DB.First(&sub, 1).Error == nil && sub.AmountUsed == 0 && model.DB.First(&token, 1).Error == nil && token.RemainQuota == sttBalance
	}, 2*time.Second, time.Millisecond)
	answer, _ := rtcPost(t, srv, rtcCalls+"?model=talk", "fixturestt", "application/sdp", rtcOffer, 200)
	assert.Equal(t, rtcAnswer, answer)
}

func TestRealtimeWebRTCNoSidebandOrSecretReuseOnOtherRoutes(t *testing.T) {
	srv := rtcGateway(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected upstream call") })
	issued, _ := rtcPost(t, srv, rtcSecrets, "fixturestt", "application/json", rtcIssue, 200)
	secret := gjson.Get(issued, "value").String()
	for _, tc := range []struct {
		path, key string
		want      int
	}{
		{"/v1/realtime?call_id=rtc_local&model=talk", "fixturestt", 400},
		{"/v1/realtime?model=talk", secret, 401},
		{"/v1/models", secret, 401},
	} {
		req, err := http.NewRequest(http.MethodGet, srv.URL+tc.path, nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+tc.key)
		res, err := srv.Client().Do(req)
		require.NoError(t, err)
		res.Body.Close()
		assert.Equal(t, tc.want, res.StatusCode, tc.path)
	}
}
