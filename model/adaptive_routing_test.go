package model

import (
	"container/list"
	"math"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAdaptiveHealthWindowAndExpiry(t *testing.T) {
	s := adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
	key := adaptiveKey{channel: 1, model: "original", stream: false}
	now := time.Unix(1000, 0)
	for i := 0; i < 4; i++ {
		s.record(key, false, now)
	}
	assert.EqualValues(t, 100, s.percent(key, now))
	s.record(key, false, now)
	assert.EqualValues(t, 5, s.percent(key, now))
	assert.EqualValues(t, 100, s.percent(adaptiveKey{channel: 1, model: "other", stream: false}, now))
	assert.EqualValues(t, 5, s.percent(key, now.Add(adaptiveExpiry-time.Second)))
	s.record(key, true, now.Add(time.Second))
	assert.EqualValues(t, 16, s.percent(key, now.Add(time.Second)))
	for i := 0; i < adaptiveWindow; i++ {
		s.record(key, true, now.Add(2*time.Second))
	}
	assert.EqualValues(t, 100, s.percent(key, now.Add(2*time.Second)))
	s.record(key, false, now.Add(3*time.Second))
	assert.EqualValues(t, 100, s.percent(key, now.Add(3*time.Second+adaptiveExpiry)))
}

func TestAdaptiveManualPreferenceAndOverflow(t *testing.T) {
	candidates := []adaptiveCandidate{{id: 1, weight: 1}, {id: 2, weight: 0}}
	plan := adaptiveRoutingPlan(candidates, nil, 0, false)
	assert.Equal(t, "300", plan.total.String())
	assert.Equal(t, 1, plan.channelForTicket(big.NewInt(199)))
	assert.Equal(t, 2, plan.channelForTicket(big.NewInt(200)), "zero preference still draws even in a mixed pool")
	candidates[0].weight, candidates[1].weight = math.MaxUint, math.MaxUint
	plan = adaptiveRoutingPlan(candidates, nil, 0, false)
	assert.True(t, plan.total.BitLen() > 64)
	assert.Equal(t, 2, plan.channelForTicket(new(big.Int).Sub(plan.total, big.NewInt(1))))
}

// Keep tests of uninstrumented attempt sources on the same observation rule.
func (s *adaptiveStore) record(key adaptiveKey, success bool, now time.Time, reasons ...AdaptiveFailureReason) {
	reason := AdaptiveFailureUnknown
	if len(reasons) != 0 {
		reason = reasons[0]
	}
	s.observe(key, adaptiveObservation(AdaptiveChannelObservation{Success: success, Reason: reason}), now)
}

func isolateAdaptiveRouting(t *testing.T) {
	t.Helper()
	old := adaptiveRouting
	adaptiveRouting = &adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
	t.Cleanup(func() { adaptiveRouting = old })
}

func TestAdaptiveRoutingBothSelectorsAndSwitch(t *testing.T) {
	isolateAdaptiveRouting(t)
	setting := operation_setting.GetAdaptiveRoutingSetting()
	oldEnabled := setting.Enabled
	oldDB, oldCache, oldDBType := DB, common.MemoryCacheEnabled, common.MainDatabaseType()
	oldGroups, oldChannels, oldConfigs := group2model2channels, channelsIDM, channel2advancedCustomConfig
	t.Cleanup(func() {
		setting.Enabled = oldEnabled
		DB = oldDB
		common.SetMainDatabaseType(oldDBType)
		initCol()
		common.MemoryCacheEnabled = oldCache
		group2model2channels = oldGroups
		channelsIDM = oldChannels
		channel2advancedCustomConfig = oldConfigs
	})
	setting.Enabled = false
	assert.Same(t, setting, config.GlobalConfig.Get("adaptive_routing_setting"))
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&Ability{}, &Channel{}))
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	initCol()
	p10, p5 := int64(10), int64(5)
	positive, zero := uint(100), uint(0)
	channels := []Channel{{Id: 901, Group: "adaptive", Models: "m", Status: common.ChannelStatusEnabled, Priority: &p10, Weight: &positive}, {Id: 902, Group: "adaptive", Models: "m", Status: common.ChannelStatusEnabled, Priority: &p10, Weight: &zero}, {Id: 903, Group: "adaptive", Models: "m", Status: common.ChannelStatusEnabled, Priority: &p5, Weight: &positive}}
	require.NoError(t, db.Create(&channels).Error)
	for i := range channels {
		require.NoError(t, channels[i].AddAbilities(nil))
	}
	common.MemoryCacheEnabled = true
	InitChannelCache()
	for i := 0; i < 5; i++ {
		RecordAdaptiveRoutingOutcome(901, "m", false)
	}
	assert.EqualValues(t, 100, adaptiveRouting.percent(adaptiveKey{channel: 901, model: "m", stream: false}, time.Now()))
	setting.Enabled = true
	for i := 0; i < 5; i++ {
		RecordAdaptiveRoutingOutcome(901, "m", false)
	}
	assert.EqualValues(t, 5, adaptiveRouting.percent(adaptiveKey{channel: 901, model: "m", stream: false}, time.Now()))
	for _, cache := range []bool{true, false} {
		common.MemoryCacheEnabled = cache
		// With an excluded ID the best remaining band wins outright, so this
		// exercises the actual draw deterministically (ordinary first draws also probe).
		c, e := GetRandomSatisfiedChannelExcluding("adaptive", "m", 0, "", map[int]bool{903: true})
		require.NoError(t, e)
		require.NotNil(t, c)
		assert.Equal(t, 902, c.Id, "neutral zero beats the failing high-weight channel")
		c, e = GetRandomSatisfiedChannel("adaptive", "m", 1, "")
		require.NoError(t, e)
		require.NotNil(t, c)
		assert.Equal(t, 903, c.Id)
		c, e = GetRandomSatisfiedChannelExcluding("adaptive", "m", 0, "", map[int]bool{901: true})
		require.NoError(t, e)
		require.NotNil(t, c)
		assert.Equal(t, 902, c.Id, "remaining all-zero tier retains legacy equal-pool behavior")
		setting.Enabled = false
		c, e = GetRandomSatisfiedChannelExcluding("adaptive", "m", 0, "", map[int]bool{901: true})
		require.NoError(t, e)
		require.NotNil(t, c)
		assert.Equal(t, 902, c.Id)
		setting.Enabled = true
	}
}

func TestAdaptiveConcurrentRecording(t *testing.T) {
	s := adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
	now := time.Unix(1000, 0)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				s.record(adaptiveKey{channel: i, model: "m", stream: false}, j%2 == 0, now)
				s.percent(adaptiveKey{channel: i, model: "m", stream: false}, now)
			}
		}(i)
	}
	wg.Wait()
	for i := 0; i < 8; i++ {
		assert.EqualValues(t, 50, s.percent(adaptiveKey{channel: i, model: "m", stream: false}, now))
	}
}

func TestAdaptiveBoundedStore(t *testing.T) {
	s := adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
	now := time.Unix(1000, 0)
	for i := 0; i < adaptiveMaxEntries; i++ {
		s.record(adaptiveKey{channel: i, model: "m", stream: false}, false, now)
	}
	for i := 0; i < 5; i++ {
		s.record(adaptiveKey{channel: 0, model: "m", stream: false}, false, now)
	}
	s.record(adaptiveKey{channel: adaptiveMaxEntries, model: "m", stream: false}, false, now)
	assert.Len(t, s.entries, adaptiveMaxEntries)
	assert.EqualValues(t, 5, s.percent(adaptiveKey{channel: 0, model: "m", stream: false}, now))
	_, ok := s.entries[adaptiveKey{channel: 1, model: "m", stream: false}]
	assert.False(t, ok)
}
