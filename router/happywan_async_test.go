package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestHappyWanAsyncTaskLifecycle(t *testing.T) {
	t.Run("free-single-key", func(t *testing.T) { testHappyWanAsyncTaskLifecycle(t, false) })
	t.Run("positive-price-dual-key", func(t *testing.T) { testHappyWanAsyncTaskLifecycle(t, true) })
}

func testHappyWanAsyncTaskLifecycle(t *testing.T, multiKey bool) {
	gin.SetMode(gin.TestMode)
	const (
		ownerToken       = "happywanfixtureowner"
		viewerToken      = "happywanfixtureviewer"
		providerKey      = "mock-provider-used"
		otherProviderKey = "mock-provider-unused"
		upstreamID       = "wan/42"
		videoBytes       = "mock video bytes"
		initialQuota     = 1_000_000
	)
	var submissions, polls, downloads, wrongProviderAuth atomic.Int32
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/clip.mp4?fixture=1", r.URL.RequestURI())
		assert.Empty(t, r.Header.Get("Authorization"), "do not forward either credential to the CDN")
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = io.WriteString(w, videoBytes)
	}))
	t.Cleanup(cdn.Close)
	videoURL := cdn.URL + "/clip.mp4?fixture=1"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+providerKey {
			wrongProviderAuth.Add(1)
			http.Error(w, "unexpected fixture credential", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/gateway/v1/videos":
			submissions.Add(1)
			assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
			body, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			assert.JSONEq(t, `{"model":"seedance-2.0","prompt":"a river at dawn","size":"720P","seconds":"4"}`, string(body))
			w.WriteHeader(http.StatusAccepted)
			_, _ = io.WriteString(w, `{"task_id":"wan/42"}`)
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/gateway/v1/videos/wan%2F42":
			switch polls.Add(1) {
			case 1:
				_, _ = io.WriteString(w, `{"code":"success","id":"wan/42","status":"processing","progress":"63%"}`)
			case 2:
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = io.WriteString(w, `{"id":"wan/42","status":"failed","error":"temporary query failure"}`)
			default:
				_, _ = fmt.Fprintf(w, `{"id":"wan/42","status":"completed","data":[{"url":%q}],"usage":{"SR":123.4567890123456789,"output_video_duration":10}}`, videoURL)
			}
		default:
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.EscapedPath())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(upstream.Close)

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldCache, oldRedis, oldLog, oldRetries := common.MemoryCacheEnabled, common.RedisEnabled, common.LogConsumeEnabled, common.RetryTimes
	oldPrices := ratio_setting.ModelPrice2JSONString()
	oldFreePreConsume := operation_setting.GetQuotaSetting().EnableFreeModelPreConsume
	oldFactory := service.GetTaskAdaptorFunc
	oldTaskQueryLimit := constant.TaskQueryLimit
	fetchSetting := system_setting.GetFetchSetting()
	oldFetch := *fetchSetting
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.MemoryCacheEnabled, common.RedisEnabled, common.LogConsumeEnabled, common.RetryTimes = oldCache, oldRedis, oldLog, oldRetries
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrices))
		operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = oldFreePreConsume
		service.GetTaskAdaptorFunc = oldFactory
		constant.TaskQueryLimit = oldTaskQueryLimit
		*fetchSetting = oldFetch
	})
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.Ability{}, &model.Task{}, &model.UserSubscription{}))
	mainDBType, logDBType := common.MainDatabaseType(), common.LogDatabaseType()
	t.Cleanup(func() {
		common.SetMainDatabaseType(mainDBType)
		common.SetLogDatabaseType(logDBType)
	})
	model.DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB()) // Initialize SQL column quoting against the same isolated DB.
	common.MemoryCacheEnabled, common.RedisEnabled, common.LogConsumeEnabled, common.RetryTimes = false, false, false, 0
	operation_setting.GetQuotaSetting().EnableFreeModelPreConsume = false
	clipPrice := 0.0
	if multiKey {
		clipPrice = 0.01 // Positive fixture price; the only upstream is the loopback test server.
	}
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(fmt.Sprintf(`{"happywan":0,"happywan-720p-per-video":%g}`, clipPrice)))
	constant.TaskQueryLimit = 10
	service.GetTaskAdaptorFunc = func(platform constant.TaskPlatform) service.TaskPollingAdaptor {
		return relay.GetTaskAdaptor(platform)
	}
	cdnURL, err := url.Parse(cdn.URL)
	require.NoError(t, err)
	*fetchSetting = system_setting.FetchSetting{EnableSSRFProtection: true, AllowPrivateIp: true, AllowedPorts: []string{cdnURL.Port()}}
	service.InitHttpClient()

	require.NoError(t, db.Create(&[]model.User{
		{Id: 1, Username: "fixture-owner", AffCode: "wan1", Group: "default", Status: common.UserStatusEnabled, Quota: initialQuota},
		{Id: 2, Username: "fixture-viewer", AffCode: "wan2", Group: "default", Status: common.UserStatusEnabled, Quota: initialQuota},
	}).Error)
	require.NoError(t, db.Create(&[]model.Token{
		{UserId: 1, Key: ownerToken, Group: "default", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true},
		{UserId: 2, Key: viewerToken, Group: "default", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true},
	}).Error)
	ch := &model.Channel{
		Name: "fixture-provider", Type: constant.ChannelTypeOpenAI, Key: providerKey,
		Group: "default", Models: "happywan", Status: common.ChannelStatusEnabled,
		BaseURL:      common.GetPointer(upstream.URL + "/gateway/v1/videos/"),
		ModelMapping: common.GetPointer(`{"happywan":"seedance-2.0"}`),
	}
	if multiKey {
		ch.Key = otherProviderKey + "\n" + providerKey
		ch.ChannelInfo = model.ChannelInfo{
			IsMultiKey: true, MultiKeySize: 2,
			MultiKeyMode:       constant.MultiKeyModePolling,
			MultiKeyStatusList: map[int]int{0: common.ChannelStatusManuallyDisabled},
		}
	}
	require.NoError(t, ch.Insert())

	engine := gin.New()
	engine.Use(sessions.Sessions("test-session", cookie.NewStore([]byte("test session fixture only"))))
	SetVideoRouter(engine)
	do := func(method, path, token, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}
	type asyncResponse struct {
		Success bool `json:"success"`
		Data    struct {
			ID                  string          `json:"id"`
			TaskID              string          `json:"task_id"`
			Model               string          `json:"model"`
			Status              string          `json:"status"`
			Progress            int             `json:"progress"`
			VideoURL            string          `json:"video_url"`
			OutputVideoDuration json.RawMessage `json:"output_video_duration"`
			Usage               struct {
				SR                  json.RawMessage `json:"SR"`
				OutputVideoDuration json.RawMessage `json:"output_video_duration"`
			} `json:"usage"`
		} `json:"data"`
	}
	decode := func(out *httptest.ResponseRecorder) asyncResponse {
		t.Helper()
		require.Equal(t, http.StatusOK, out.Code, out.Body.String())
		assert.NotContains(t, out.Body.String(), upstreamID)
		assert.NotContains(t, out.Body.String(), providerKey)
		assert.NotContains(t, out.Body.String(), otherProviderKey)
		assert.NotContains(t, out.Body.String(), "happywan_key_fingerprint")
		var response asyncResponse
		require.NoError(t, common.Unmarshal(out.Body.Bytes(), &response))
		require.True(t, response.Success)
		return response
	}

	invalid := do(http.MethodPost, "/async/tasks", ownerToken, `{"model":"happywan","prompt":"dawn","size":"720P","input":{"generate_audio":false}}`)
	require.Equal(t, http.StatusBadRequest, invalid.Code, invalid.Body.String())
	assert.Contains(t, invalid.Body.String(), "input.generate_audio")
	assert.Zero(t, submissions.Load(), "unsupported modes must not reach upstream")

	created := decode(do(http.MethodPost, "/async/tasks", ownerToken, `{"model":"happywan","input":{"prompt":"a river at dawn","resolution":"720p","duration":4}}`)).Data
	require.True(t, strings.HasPrefix(created.TaskID, "task_"))
	assert.Equal(t, created.TaskID, created.ID)
	assert.Equal(t, "happywan", created.Model)
	assert.Equal(t, "queued", created.Status)
	assert.Empty(t, created.OutputVideoDuration, "requested seconds is not the measured duration")
	assert.EqualValues(t, 1, submissions.Load())

	queryPath := "/async/tasks/" + created.TaskID
	contentPath := "/v1/videos/" + created.TaskID + "/content"
	assert.Equal(t, "queued", decode(do(http.MethodGet, queryPath, ownerToken, "")).Data.Status)
	assert.Equal(t, http.StatusBadRequest, do(http.MethodGet, contentPath, ownerToken, "").Code)
	assert.Zero(t, downloads.Load())
	assert.Zero(t, polls.Load(), "client queries read the existing background poller's state")

	var stored model.Task
	require.NoError(t, db.Where("task_id = ?", created.TaskID).First(&stored).Error)
	assert.Equal(t, constant.TaskPlatform(constant.TaskPlatformHappyWan), stored.Platform)
	assert.Equal(t, upstreamID, stored.GetUpstreamTaskID())
	assert.Equal(t, model.HappyWanKeyFingerprint(providerKey), stored.PrivateData.HappyWanKeyFingerprint)
	assert.Empty(t, stored.PrivateData.Key, "HappyWan must not persist the plaintext provider credential")
	expectedCharge := int(clipPrice * common.QuotaPerUnit)
	if multiKey {
		require.Positive(t, expectedCharge)
	}
	require.Equal(t, expectedCharge, stored.Quota, "charge once for the selected clip tier, not seconds or upstream usage")
	checkCharge := func() {
		t.Helper()
		var owner model.User
		require.NoError(t, db.First(&owner, 1).Error)
		require.Equal(t, initialQuota-expectedCharge, owner.Quota)
	}
	checkCharge()
	// Changing the channel after submission must not switch existing tasks to another wire protocol.
	ch.SetSetting(dto.ChannelSettings{VideoUpstreamProtocol: dto.VideoUpstreamProtocolSeedanceDiscount})
	require.NoError(t, db.Model(ch).Updates(map[string]any{"setting": ch.Setting, "type": constant.ChannelTypeGemini}).Error)
	legacyQuery := do(http.MethodGet, "/v1/videos/"+created.TaskID, ownerToken, "")
	require.Equal(t, http.StatusOK, legacyQuery.Code, legacyQuery.Body.String())
	var publicVideo struct{ ID, Status string }
	require.NoError(t, common.Unmarshal(legacyQuery.Body.Bytes(), &publicVideo))
	assert.Equal(t, created.TaskID, publicVideo.ID)
	assert.Equal(t, "queued", publicVideo.Status)
	assert.Zero(t, polls.Load())
	poll := func() {
		t.Helper()
		summary := service.RunTaskPollingOnce(context.Background(), nil)
		require.Equal(t, 1, summary.UnfinishedTasks)
		require.Equal(t, 1, summary.PlatformsScanned)
	}
	poll()
	processing := decode(do(http.MethodGet, queryPath, ownerToken, "")).Data
	require.Equal(t, "in_progress", processing.Status, "poll must reach the fixture with the original submission key")
	assert.Equal(t, 63, processing.Progress)
	assert.Empty(t, processing.VideoURL)

	if multiKey {
		// Simulate removal and then reordering of keys in the isolated fixture.
		// Never poll the task through a different credential in the interim.
		require.NoError(t, db.Model(ch).Update("key", otherProviderKey).Error)
		poll()
		require.Zero(t, wrongProviderAuth.Load(), "do not use another credential if the selected one disappears")
		require.EqualValues(t, 1, polls.Load())
		assert.Equal(t, "in_progress", decode(do(http.MethodGet, queryPath, ownerToken, "")).Data.Status)
		checkCharge()
		require.NoError(t, db.Model(ch).Update("key", providerKey+"\n"+otherProviderKey).Error)
	}

	poll() // A non-200 query must leave the task pollable, not mark it failed.
	assert.Equal(t, "in_progress", decode(do(http.MethodGet, queryPath, ownerToken, "")).Data.Status)
	poll()
	completed := decode(do(http.MethodGet, queryPath, ownerToken, "")).Data
	assert.Equal(t, created.TaskID, completed.TaskID)
	assert.Equal(t, "completed", completed.Status)
	assert.Equal(t, 100, completed.Progress)
	assert.Equal(t, videoURL, completed.VideoURL)
	assert.Equal(t, "10", string(completed.OutputVideoDuration))
	assert.Equal(t, "10", string(completed.Usage.OutputVideoDuration))
	assert.Equal(t, "123.4567890123456789", string(completed.Usage.SR))
	assert.EqualValues(t, 3, polls.Load())
	assert.Zero(t, wrongProviderAuth.Load())
	checkCharge()

	assert.Equal(t, http.StatusUnauthorized, do(http.MethodGet, contentPath, "", "").Code)
	assert.Equal(t, http.StatusNotFound, do(http.MethodGet, contentPath, viewerToken, "").Code)
	assert.Equal(t, http.StatusBadRequest, do(http.MethodGet, queryPath, viewerToken, "").Code)
	assert.Zero(t, downloads.Load())
	content := do(http.MethodGet, contentPath, ownerToken, "")
	require.Equal(t, http.StatusOK, content.Code, content.Body.String())
	assert.Equal(t, "video/mp4", content.Header().Get("Content-Type"))
	assert.Equal(t, videoBytes, content.Body.String())
	assert.EqualValues(t, 1, downloads.Load())

	fetchSetting.AllowPrivateIp = false
	assert.Equal(t, http.StatusForbidden, do(http.MethodGet, contentPath, ownerToken, "").Code)
	assert.EqualValues(t, 1, downloads.Load(), "the normal proxy fetch policy still applies")
}
