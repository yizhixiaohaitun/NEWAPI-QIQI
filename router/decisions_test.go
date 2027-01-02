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
	service.InitTokenEncoders()
	settings := model_setting.GetGlobalSettings()
	oldAuto := settings.AutoChatToResponsesEnabled
	settings.AutoChatToResponsesEnabled = false
	t.Cleanup(func() { settings.AutoChatToResponsesEnabled = oldAuto })
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-6-luna":1,"other":1}`))

	key, channelKey := common.GetUUID(), common.GetUUID()
	const sample = `{"model":"gpt-6-luna","input":"Mochi is curled up in a sunny spot, purring softly and kneading a blanket. Her ears are relaxed and her eyes are half closed.","questions":[{"type":"predicate","instructions":"Mochi the cat is relaxed and comfortable."}]}`
	const typedInput = `{"model":"gpt-6-luna","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Choose the matching state."}]}],"questions":[{"type":"choice","instructions":"Choose true or false.","choices":[{"value":true},{"value":false}]}]}`
	other := strings.Replace(sample, "gpt-6-luna", "other", 1)
	const success = `{"answers":[{"type":"predicate","probability":0.98}],"model":"gpt-6-luna","usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}}`
	const typedSuccess = `{"answers":[{"type":"choice","choice":true,"confidence":0.98}],"model":"gpt-6-luna","usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`
	redirect := strings.Replace(sample, "Mochi the cat", "Redirect", 1)
	const failure = `{"error":{"message":"invalid choice","type":"invalid_request_error","code":"invalid_choice"}}`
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
		assert.Equal(t, "Bearer "+channelKey, r.Header.Get("Authorization"))
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		switch string(raw) {
		case redirect:
			w.Header().Set("Location", "/unexpected")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case other:
			w.WriteHeader(http.StatusUnprocessableEntity)
			io.WriteString(w, failure)
		case sample:
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, success)
		case typedInput:
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, typedSuccess)
		default:
			assert.Fail(t, "unexpected Decisions request body", string(raw))
			w.WriteHeader(http.StatusBadRequest)
		}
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
		{"sample exact input", sample, http.StatusCreated, ""},
		{"array input and boolean choice", typedInput, http.StatusCreated, typedSuccess},
		{"upstream error", other, http.StatusUnprocessableEntity, ""},
		{"redirect is not followed", redirect, http.StatusTemporaryRedirect, ""},
		{"bounded output token limit", strings.Replace(sample, `"questions":`, `"max_output_tokens":2147483648,"questions":`, 1), http.StatusBadRequest, ""},
		{"streaming unsupported", strings.Replace(sample, `"questions":`, `"stream":true,"questions":`, 1), http.StatusBadRequest, ""},
		{"missing questions", `{"model":"other","input":"x"}`, http.StatusBadRequest, ""},
		{"missing model", `{"input":"x","questions":[{"type":"predicate","instructions":"x"}]}`, http.StatusBadRequest, ""},
		{"invalid input type", `{"model":"other","input":null,"questions":[{"type":"predicate","instructions":"x"}]}`, http.StatusBadRequest, ""},
		{"unknown question type", `{"model":"other","input":"x","questions":[{"type":"unknown","instructions":"x"}]}`, http.StatusBadRequest, ""},
		{"choice requires two options", `{"model":"other","input":"x","questions":[{"type":"choice","instructions":"x","choices":[{"value":true}]}]}`, http.StatusBadRequest, ""},
		{"choice value type", `{"model":"other","input":"x","questions":[{"type":"choice","instructions":"x","choices":[{"value":"yes"},{"value":1}]}]}`, http.StatusBadRequest, ""},
		{"score requires levels", `{"model":"other","input":"x","questions":[{"type":"score","instructions":"x"}]}`, http.StatusBadRequest, ""},
		{"malformed", `{`, http.StatusBadRequest, ""},
		{"unauthorized", sample, http.StatusUnauthorized, ""},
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
			if tc.name == "sample exact input" {
				quota, err := model.GetUserQuota(1, true)
				require.NoError(t, err)
				assert.Less(t, quota, 1000000)

				const answer = `[{"type":"predicate","probability":0.98}]`
				wantOutputTokens := service.CountTextToken(answer, "gpt-6-luna")
				assert.Positive(t, wantOutputTokens)
				var publicResponse struct {
					Usage struct {
						InputTokens  int `json:"input_tokens"`
						OutputTokens int `json:"output_tokens"`
						TotalTokens  int `json:"total_tokens"`
					} `json:"usage"`
				}
				require.NoError(t, common.Unmarshal(w.Body.Bytes(), &publicResponse))
				assert.Equal(t, 10, publicResponse.Usage.InputTokens)
				assert.Equal(t, wantOutputTokens, publicResponse.Usage.OutputTokens)
				assert.Equal(t, 10+wantOutputTokens, publicResponse.Usage.TotalTokens)

				var consumeLogs []model.Log
				require.NoError(t, model.LOG_DB.Where("type = ? AND model_name = ?", model.LogTypeConsume, "gpt-6-luna").Order("id ASC").Find(&consumeLogs).Error)
				require.Len(t, consumeLogs, 1)
				assert.Equal(t, 10, consumeLogs[0].PromptTokens)
				assert.Equal(t, wantOutputTokens, consumeLogs[0].CompletionTokens)
				assert.Positive(t, consumeLogs[0].Quota)
			}
			if tc.response != "" {
				assert.Equal(t, tc.response, w.Body.String())
			}
			if tc.name == "upstream error" {
				assert.Contains(t, w.Body.String(), "invalid choice")
			}
		})
	}
	assert.Equal(t, int32(4), calls.Load())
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
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.id)
		})
	}
}
