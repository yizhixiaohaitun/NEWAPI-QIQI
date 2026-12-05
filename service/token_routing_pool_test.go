package service

import (
	"net/http/httptest"
	"testing"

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

func TestTokenRoutingPoolDBAndCache(t *testing.T) {
	const (
		group          = "routing-pool"
		name           = "gpt-4o-gizmo-routing-pool"
		wildcard       = "gpt-4o-gizmo-*"
		chatPath       = "/v1/chat/completions"
		auditModel     = "routing-pool-no-write"
		badJSON        = `{"advanced_custom":`
		badLegacyField = `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/chat/completions"}]},"openrouter_enterprise":"not-a-bool"}`
		exactID        = 43201
		wildcardID     = 43202
		badJSONID      = 43203
		badLegacyID    = 43204
		validID        = 43205
	)
	for _, backend := range []struct {
		name  string
		cache bool
	}{{"db", false}, {"cache", true}} {
		t.Run(backend.name, func(t *testing.T) {
			oldDB, oldCache := model.DB, common.MemoryCacheEnabled
			oldUsable, oldRatios := setting.UserUsableGroups2JSONString(), ratio_setting.GroupRatio2JSONString()
			db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			sqlDB.SetMaxOpenConns(1)
			t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })
			t.Cleanup(func() {
				model.DB, common.MemoryCacheEnabled = oldDB, oldCache
				if oldCache && oldDB != nil {
					model.InitChannelCache()
				}
				assert.NoError(t, setting.UpdateUserUsableGroupsByJSONString(oldUsable))
				assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatios))
			})
			model.DB, common.MemoryCacheEnabled = db, backend.cache
			require.NoError(t, setting.UpdateUserUsableGroupsByJSONString(`{"routing-pool":"Routing pool"}`))
			require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"routing-pool":1}`))
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}))
			channels := []model.Channel{
				{Id: exactID, Models: name + "," + wildcard, Tag: common.GetPointer("provider:exact"), Type: constant.ChannelTypeAdvancedCustom,
					OtherSettings: `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/chat/completions"}]}}`},
				{Id: wildcardID, Models: wildcard, Tag: common.GetPointer("provider:wildcard"), Type: constant.ChannelTypeAdvancedCustom,
					OtherSettings: `{"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/chat/completions","models":["gpt-4o-gizmo-routing-pool"]},{"incoming_path":"/v1/messages","models":["gpt-4o-gizmo-routing-pool"]}]}}`},
				{Id: badJSONID, Models: auditModel, Tag: common.GetPointer("provider:broken"), Type: constant.ChannelTypeAdvancedCustom, OtherSettings: badJSON},
				{Id: badLegacyID, Models: auditModel, Tag: common.GetPointer("provider:legacy"), Type: constant.ChannelTypeAdvancedCustom, OtherSettings: badLegacyField},
				{Id: validID, Models: auditModel, Tag: common.GetPointer("provider:valid"), Type: constant.ChannelTypeOpenAI},
			}
			for i := range channels {
				channels[i].Group = group
				channels[i].Status = common.ChannelStatusEnabled
			}
			require.NoError(t, db.Create(&channels).Error)
			for i := range channels {
				require.NoError(t, channels[i].AddAbilities(db))
			}
			model.InitChannelCache()
			// Cache initialization predates custom routing and may normalize malformed rows;
			// restore the fixture afterward so the routing scan itself sees raw malformed data.
			for id, raw := range map[int]string{badJSONID: badJSON, badLegacyID: badLegacyField} {
				require.NoError(t, db.Model(&model.Channel{}).Where("id = ?", id).Update("settings", raw).Error)
				if backend.cache {
					cached, err := model.CacheGetChannel(id)
					require.NoError(t, err)
					cached.OtherSettings = raw
				}
			}

			newRequest := func(modelName, path, mode string, providers, ignored []string) *RetryParam {
				ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
				common.SetContextKey(ctx, constant.ContextKeyUserGroup, group)
				SetTokenRouting(ctx, &model.TokenRouting{Mode: mode, Groups: []string{group}, Providers: providers, IgnoredProviders: ignored})
				return &RetryParam{Ctx: ctx, TokenGroup: group, ModelName: modelName, RequestPath: path}
			}
			for _, tc := range []struct {
				name, path, mode   string
				providers, ignored []string
				wantID             int
			}{
				{"eligible exact takes precedence", chatPath, model.TokenRouteModeSpecific, []string{"wildcard", "exact"}, nil, exactID},
				{"exact not allowed", chatPath, model.TokenRouteModeSpecific, []string{"wildcard"}, nil, wildcardID},
				{"exact ignored", chatPath, model.TokenRouteModeAuto, nil, []string{"exact"}, wildcardID},
				{"exact path incompatible", "/v1/messages", model.TokenRouteModeAuto, nil, nil, wildcardID},
				{"wildcard must also be allowed", chatPath, model.TokenRouteModeSpecific, []string{"missing"}, nil, 0},
			} {
				t.Run(tc.name, func(t *testing.T) {
					p := newRequest(name, tc.path, tc.mode, tc.providers, tc.ignored)
					ch, selectedGroup, err := CacheGetRandomSatisfiedChannel(p)
					require.NoError(t, err)
					assert.Equal(t, group, selectedGroup)
					if tc.wantID == 0 {
						assert.Nil(t, ch)
						return
					}
					require.NotNil(t, ch)
					assert.Equal(t, tc.wantID, ch.Id)
				})
			}

			t.Run("request failure falls back without recycling failed IDs", func(t *testing.T) {
				p := newRequest(name, chatPath, model.TokenRouteModeAuto, nil, nil)
				for _, wantID := range []int{exactID, wildcardID} {
					ch, selectedGroup, err := CacheGetRandomSatisfiedChannel(p)
					require.NoError(t, err)
					require.NotNil(t, ch)
					require.Equal(t, wantID, ch.Id)
					assert.Equal(t, group, selectedGroup)
					MarkChannelFailed(p.Ctx, ch.Id)
					require.True(t, p.IncreaseRetry())
				}
				ch, _, err := CacheGetRandomSatisfiedChannel(p)
				require.NoError(t, err)
				assert.Nil(t, ch)
			})

			t.Run("scanning candidates never rewrites settings", func(t *testing.T) {
				// InitChannelCache's legacy repair pass happens before this snapshot.
				before := make(map[int]string)
				cachedBefore := make(map[int]string)
				for _, id := range []int{badJSONID, badLegacyID, validID} {
					var stored model.Channel
					require.NoError(t, db.First(&stored, id).Error)
					before[id] = stored.OtherSettings
					if backend.cache {
						cached, err := model.CacheGetChannel(id)
						require.NoError(t, err)
						cachedBefore[id] = cached.OtherSettings
					}
				}
				p := newRequest(auditModel, chatPath, model.TokenRouteModeSpecific, []string{"broken", "valid", "legacy"}, nil)
				ch, _, err := CacheGetRandomSatisfiedChannel(p)
				require.NoError(t, err)
				require.NotNil(t, ch)
				assert.Equal(t, validID, ch.Id, "malformed Advanced Custom config cannot serve the path")
				for _, id := range []int{badJSONID, badLegacyID, validID} {
					var stored model.Channel
					require.NoError(t, db.First(&stored, id).Error)
					assert.Equal(t, before[id], stored.OtherSettings, "route scan changed channel settings %d", id)
					if backend.cache {
						cached, err := model.CacheGetChannel(id)
						require.NoError(t, err)
						assert.Equal(t, cachedBefore[id], cached.OtherSettings, "route scan changed cached channel settings %d", id)
					}
				}
			})
		})
	}
}
