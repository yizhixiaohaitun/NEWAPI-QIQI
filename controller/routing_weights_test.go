package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestRoutingWeightHTTPGetSaveAndConflict(t *testing.T) {
	db, r := setupRequestCompatibilityAPI(t)
	oldCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = oldCache })
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Log{}, &model.User{}))
	p, w := int64(5), uint(2)
	ch := model.Channel{Id: 17, Type: constant.ChannelTypeOpenAI, Name: "preview", Key: "secret-not-in-preview", Group: "x,y", Models: "m,n", Priority: &p, Weight: &w, Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, ch.AddAbilities(nil))
	r.GET("/api/channel/routing_weights/options", GetRoutingWeightOptions)
	r.GET("/api/channel/routing_weights", GetRoutingWeights)
	r.PUT("/api/channel/routing_weights", UpdateRoutingWeights)
	const path = "/api/channel/routing_weights"
	const query = "?group=x&model=m&path=%2Fv1%2Fchat%2Fcompletions&retry=0"
	call := func(method, suffix, body string, status int) string {
		req := httptest.NewRequest(method, path+suffix, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		out := httptest.NewRecorder()
		r.ServeHTTP(out, req)
		require.Equal(t, status, out.Code, out.Body.String())
		return out.Body.String()
	}
	var result struct {
		Success bool
		Data    model.RoutingWeightSnapshot
	}
	preview := call(http.MethodGet, query, "", http.StatusOK)
	require.NotContains(t, preview, ch.Key)
	require.NoError(t, json.Unmarshal([]byte(preview), &result))
	require.True(t, result.Success)
	require.Len(t, result.Data.Rows, 1)
	require.Equal(t, "2", result.Data.Rows[0].ManualWeight)
	require.Equal(t, "100", *result.Data.Rows[0].ChancePercent)
	require.Equal(t, "nonstream", result.Data.Experience, "omitted experience follows both themes and the ordinary relay default")
	require.NoError(t, common.Unmarshal([]byte(call(http.MethodGet, query+"&experience=stream", "", http.StatusOK)), &result))
	require.Equal(t, "stream", result.Data.Experience)
	require.NoError(t, common.Unmarshal([]byte(call(http.MethodGet, query+"&experience=nonstream", "", http.StatusOK)), &result))
	require.Equal(t, "nonstream", result.Data.Experience)
	call(http.MethodGet, query+"&experience=other", "", http.StatusBadRequest)
	options := call(http.MethodGet, "/options?group=x", "", http.StatusOK)
	require.Contains(t, options, `"groups":["x","y"]`)
	require.Contains(t, options, `"models":["m","n"]`)
	call(http.MethodGet, query+"&excluded=0", "", http.StatusBadRequest)
	call(http.MethodGet, "?group=auto&model=m&path=/v1/chat/completions", "", http.StatusBadRequest)
	call(http.MethodPut, "", `{"id":17,"weight":"-1","priority":"5","expected_weight":"2","expected_priority":"5"}`, http.StatusBadRequest)
	call(http.MethodPut, "", `{"id":999,"weight":"3","priority":"5","expected_weight":"2","expected_priority":"5"}`, http.StatusNotFound)
	const save = `{"id":17,"weight":"0","priority":"9007199254740993","expected_weight":"2","expected_priority":"5","status":2,"key":"replace-key"}`
	body := call(http.MethodPut, "", save, http.StatusOK)
	require.Contains(t, body, `"priority":"9007199254740993"`)
	call(http.MethodPut, "", save, http.StatusConflict)
	var configured model.Channel
	require.NoError(t, db.First(&configured, ch.Id).Error)
	require.Equal(t, ch.Key, configured.Key)
	require.Equal(t, ch.Status, configured.Status)
	require.EqualValues(t, 0, *configured.Weight)
	var abilities []model.Ability
	require.NoError(t, db.Where("channel_id = ?", ch.Id).Find(&abilities).Error)
	require.Len(t, abilities, 4)
	for _, a := range abilities {
		require.EqualValues(t, 0, a.Weight)
		require.EqualValues(t, 9007199254740993, *a.Priority)
		require.True(t, a.Enabled)
	}
	require.NoError(t, json.Unmarshal([]byte(call(http.MethodGet, query, "", http.StatusOK)), &result))
	require.Equal(t, "0", result.Data.Rows[0].ManualWeight)
	require.Equal(t, "9007199254740993", result.Data.Rows[0].SourcePriority)
}

func TestRoutingWeightHTTPReadKeepsStoredSettingsUnchanged(t *testing.T) {
	db, r := setupRequestCompatibilityAPI(t)
	oldCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = false
	t.Cleanup(func() { common.MemoryCacheEnabled = oldCache })
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}))
	w := uint(10)
	priorities := []int64{9, 3, 9}
	channels := []model.Channel{
		{Type: constant.ChannelTypeAdvancedCustom, OtherSettings: `{"advanced_custom":`},
		{Type: constant.ChannelTypeAdvancedCustom, OtherSettings: `{"unrelated-bad-record"`},
		{Type: constant.ChannelTypeOpenAI, OtherSettings: `{"legacy":"retain"}`},
	}
	for i := range channels {
		ch := &channels[i]
		ch.Id = i + 20
		ch.Group, ch.Models, ch.Name, ch.Key = "x", "m", "read-only-test", "not-in-snapshot"
		ch.Status, ch.Priority, ch.Weight = common.ChannelStatusEnabled, &priorities[i], &w
		require.NoError(t, db.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(nil))
	}
	var before, after []model.Channel
	require.NoError(t, db.Order("id ASC").Find(&before).Error)
	r.GET("/api/channel/routing_weights", GetRoutingWeights)
	req := httptest.NewRequest(http.MethodGet, "/api/channel/routing_weights?group=x&model=m&path=%2Fv1%2Fchat%2Fcompletions", nil)
	out := httptest.NewRecorder()
	r.ServeHTTP(out, req)
	require.Equal(t, http.StatusOK, out.Code, out.Body.String())
	var result struct {
		Success bool
		Data    model.RoutingWeightSnapshot
	}
	require.NoError(t, json.Unmarshal(out.Body.Bytes(), &result))
	require.True(t, result.Success)
	require.Len(t, result.Data.Rows, len(channels))
	require.Equal(t, "path_mismatch", result.Data.Rows[1].Reason)
	require.Equal(t, "path_mismatch", result.Data.Rows[2].Reason)
	require.NoError(t, db.Order("id ASC").Find(&after).Error)
	require.Equal(t, before, after, "inspection must not write back malformed settings, even out of tier")
}

func TestCreatedChannelImmediatelySelectableInMemoryRoutingPool(t *testing.T) {
	db, r := setupRequestCompatibilityAPI(t)
	require.NoError(t, db.AutoMigrate(&model.Ability{}, &model.Channel{}, &model.Log{}, &model.User{}))
	old := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = old })
	model.InitChannelCache()
	r.POST("/api/channel/", AddChannel)
	req := httptest.NewRequest(http.MethodPost, "/api/channel/", strings.NewReader(`{"mode":"single","channel":{"name":"new lane","key":"test-only","type":1,"status":1,"models":"new-model","group":"default","weight":0,"priority":0}}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var reply struct{ Success bool }
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &reply))
	require.True(t, reply.Success, w.Body.String())
	ch, err := model.GetRandomSatisfiedChannelForExperience("default", "new-model", 0, "/v1/chat/completions", nil, false)
	require.NoError(t, err)
	require.NotNil(t, ch, "the create response must not precede publication to the local selector")
	require.Equal(t, "new lane", ch.Name)
}
