package router

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestDecisionsRelay(t *testing.T) {
	oldMode := gin.Mode()
	t.Cleanup(func() { gin.SetMode(oldMode) })
	gin.SetMode(gin.TestMode)
	require.NoError(t, i18n.Init())
	oldDB, oldLog := model.DB, model.LOG_DB
	oldRedis, oldCache := common.RedisEnabled, common.MemoryCacheEnabled
	oldRatio := ratio_setting.ModelRatio2JSONString()
	db, err := gorm.Open(sqlite.Open("file:decisions?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLog
		common.RedisEnabled, common.MemoryCacheEnabled = oldRedis, oldCache
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(oldRatio))
		require.NoError(t, sqlDB.Close())
	})
	common.RedisEnabled, common.MemoryCacheEnabled = false, false
	model.DB = db
	t.Setenv("LOG_SQL_DSN", "")
	require.NoError(t, model.InitLogDB())
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.User{}, &model.Channel{}, &model.Ability{}, &model.UserSubscription{}, &model.Log{}))
	service.InitHttpClient()
	// Exercise the native Chat pipeline independently from automatic Responses conversion.
	settings := model_setting.GetGlobalSettings()
	oldAuto := settings.AutoChatToResponsesEnabled
	settings.AutoChatToResponsesEnabled = false
	t.Cleanup(func() { settings.AutoChatToResponsesEnabled = oldAuto })
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-6-luna":1,"other":1}`))
	key, channelKey := common.GetUUID(), common.GetUUID()
	const sample = `{"model":"gpt-6-luna","input":"打开画图,然后...","questions":[{"type":"predicate","instructions":"用户有了指示","name":"Decision 1"},{"type":"choice","instructions":"","choices":[{"value":""},{"value":""}],"name":"Decision 2"}]}`
	other := strings.Replace(sample, "gpt-6-luna", "other", 1)
	const success = `{"decisions":[{"value":""}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`
	redirect := strings.Replace(sample, "Decision 1", "Redirect", 1)
	const failure = `{"reason":"invalid choice"}`
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.RequestURI {
		case "/v1/responses":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"resp_local","object":"response","output":[],"usage":{"input_tokens":1,"output_tokens":2,"total_tokens":3}}`)
			return
		case "/v1/chat/completions":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"id":"chat_local","object":"chat.completion","choices":[{"message":{"role":"assistant","content":"yes"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":2,"total_tokens":3}}`)
			return
		}
		calls.Add(1)
		assert.Equal(t, "POST", r.Method)
		assert.Equal(t, "/v1/decisions", r.RequestURI)
		assert.True(t, r.Header.Get("Authorization") == "Bearer "+channelKey)
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		if string(raw) == redirect {
			w.Header().Set("Location", "/unexpected")
			w.WriteHeader(307)
			return
		}
		if string(raw) == other {
			w.WriteHeader(422)
			io.WriteString(w, failure)
			return
		}
		assert.Equal(t, sample, string(raw))
		w.WriteHeader(201)
		io.WriteString(w, success)
	}))
	defer up.Close()
	require.NoError(t, db.Create(&model.User{Id: 1, Username: "decisions", Group: "default", Status: common.UserStatusEnabled, Quota: 1000000}).Error)
	require.NoError(t, db.Create(&model.Token{UserId: 1, Key: key, Status: common.TokenStatusEnabled, UnlimitedQuota: true}).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 1, Name: "local", Type: constant.ChannelTypeOpenAI, Key: channelKey, BaseURL: &up.URL, Status: common.ChannelStatusEnabled, Group: "default", Models: "gpt-6-luna,other"}).Error)
	for _, name := range []string{"gpt-6-luna", "other"} {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: name, ChannelId: 1, Enabled: true}).Error)
	}
	router := gin.New()
	SetRelayRouter(router)
	for _, tc := range []struct {
		name, body string
		status     int
		response   string
	}{
		{"sample", sample, 201, success},
		{"upstream error", other, 422, failure},
		{"redirect", redirect, 307, ""},
		{"excessive limit", strings.Replace(sample, `"questions":`, `"max_output_tokens":2147483648,"questions":`, 1), 400, ""},
		{"missing questions", `{"model":"other","input":"x"}`, 400, ""},
		{"missing model", `{"input":"x"}`, 400, ""},
		{"malformed", `{`, 400, ""},
		{"unauthorized", sample, 401, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			if tc.name != "unauthorized" {
				req.Header.Set("Authorization", "Bearer sk-"+key)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.name == "sample" {
				quota, err := model.GetUserQuota(1, true)
				require.NoError(t, err)
				assert.Less(t, quota, 1000000)
			}
			if tc.response != "" {
				assert.Equal(t, tc.response, w.Body.String())
			}
		})
	}
	assert.Equal(t, int32(3), calls.Load())
	for _, tc := range []struct{ path, body, id string }{
		{"/v1/responses", `{"model":"other","input":"test"}`, "resp_local"},
		{"/v1/chat/completions", `{"model":"other","messages":[{"role":"user","content":"test"}]}`, "chat_local"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-"+key)
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			require.Equal(t, 200, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.id)
		})
	}

}
