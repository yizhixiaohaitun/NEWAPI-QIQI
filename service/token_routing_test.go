package service

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTokenRoutingSelectionAndFallback(t *testing.T) {
	oldDB, oldCache := model.DB, common.MemoryCacheEnabled
	oldUsable, oldRatios := setting.UserUsableGroups2JSONString(), ratio_setting.GroupRatio2JSONString()
	oldSpecial := ratio_setting.GroupGroupRatio2JSONString()
	t.Cleanup(func() {
		model.DB, common.MemoryCacheEnabled = oldDB, oldCache
		require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldUsable))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
		require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(oldSpecial))
	})
	require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"fast":"Fast","cheap":"Cheap"}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"fast":1,"cheap":2,"private":0}`))
	require.NoError(t, ratio_setting.UpdateGroupGroupRatioByJSONString(`{"fast":{"cheap":0.25}}`))
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
	const name = "token-route-test-model"
	channels := []model.Channel{
		{Id: 43101, Group: "fast", Models: name, Tag: common.GetPointer("provider:fast"), Status: common.ChannelStatusEnabled},
		{Id: 43102, Group: "cheap", Models: name, Tag: common.GetPointer("provider:cheap"), Status: common.ChannelStatusEnabled},
		{Id: 43103, Group: "private", Models: name, Tag: common.GetPointer("provider:private"), Status: common.ChannelStatusEnabled},
		{Id: 43104, Group: "cheap", Models: name, Tag: common.GetPointer("provider:disabled"), Status: common.ChannelStatusManuallyDisabled},
	}
	require.NoError(t, db.Create(&channels).Error)
	for _, ch := range channels {
		require.NoError(t, db.Create(&model.Ability{Group: ch.Group, Model: name, ChannelId: ch.Id, Enabled: true}).Error)
	}
	// Price is the effective user multiplier, not the global cheap group's multiplier.
	published, err := model.PublishedTokenRoutingProviders(TokenRoutingGroups("fast", nil))
	require.NoError(t, err)
	assert.Equal(t, []string{"cheap", "fast"}, published)
	for i := 0; i < 10; i++ {
		model.RecordTokenRoutingObservation(43101, name, model.TokenRoutingObservation{Stream: true, Success: true, FirstWait: 200 * time.Millisecond, OutputTokensPerSecond: 50})
		model.RecordTokenRoutingObservation(43102, name, model.TokenRoutingObservation{Stream: true, Success: i < 6, FirstWait: time.Second, OutputTokensPerSecond: 100})
	}
	common.MemoryCacheEnabled = true
	model.InitChannelCache()
	for _, mode := range []struct {
		name  string
		cache bool
	}{{"db", false}, {"cache", true}} {
		t.Run(mode.name, func(t *testing.T) {
			common.MemoryCacheEnabled = mode.cache
			for _, test := range []struct {
				name, mode, strategy        string
				providers, ignore, excluded []string
				wantID                      int
				wantGroup                   string
			}{
				{"price", "auto", "price", nil, nil, nil, 43102, "cheap"},
				{"latency", "auto", "latency", nil, nil, nil, 43101, "fast"},
				{"stability", "auto", "stability", nil, nil, nil, 43101, "fast"},
				{"throughput", "auto", "throughput", nil, nil, nil, 43102, "cheap"},
				{"exclude cheaper group", "auto", "price", nil, nil, []string{"cheap"}, 43101, "fast"},
				{"ordered providers", "specific", "price", []string{"fast", "cheap"}, nil, nil, 43101, "fast"},
				{"provider exclusion", "specific", "default", []string{"fast", "cheap"}, []string{"fast"}, nil, 43102, "cheap"},
				{"no fallback outside selected providers", "specific", "default", []string{"missing"}, nil, nil, 0, "fast"},
			} {
				t.Run(test.name, func(t *testing.T) {
					ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
					common.SetContextKey(ctx, constant.ContextKeyUserGroup, "fast")
					route := &model.TokenRouting{Mode: test.mode, Strategy: test.strategy, Providers: test.providers, IgnoredProviders: test.ignore, ExcludedGroups: test.excluded}
					if test.mode == model.TokenRouteModeSpecific {
						route.Groups = []string{"fast", "cheap", "private"}
					}
					SetTokenRouting(ctx, route)
					p := &RetryParam{Ctx: ctx, TokenGroup: "fast", ModelName: name, Stream: true}
					channel, group, err := CacheGetRandomSatisfiedChannel(p)
					require.NoError(t, err)
					assert.Equal(t, test.wantGroup, group)
					if test.wantID == 0 {
						assert.Nil(t, channel)
						return
					}
					require.NotNil(t, channel)
					assert.Equal(t, test.wantID, channel.Id)
					assert.Equal(t, group, common.GetContextKeyString(ctx, constant.ContextKeyAutoGroup))
					if test.name == "price" {
						MarkChannelFailed(ctx, channel.Id)
						p.SetRetry(1)
						fallback, group, err := CacheGetRandomSatisfiedChannel(p)
						require.NoError(t, err)
						require.NotNil(t, fallback)
						assert.Equal(t, 43101, fallback.Id)
						assert.Equal(t, "fast", group)
					}
					if test.name == "exclude cheaper group" {
						MarkChannelFailed(ctx, channel.Id)
						p.SetRetry(1)
						fallback, _, err := CacheGetRandomSatisfiedChannel(p)
						require.NoError(t, err)
						assert.Nil(t, fallback, "retries must not use an excluded group")
					}
				})
			}
		})
	}
}
