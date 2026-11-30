package model

import (
	"container/list"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupRoutingWeightsTest(t *testing.T) *gorm.DB {
	t.Helper()
	oldDB, oldCache := DB, common.MemoryCacheEnabled
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	setting := operation_setting.GetAdaptiveRoutingSetting()
	oldAdaptive := setting.Enabled
	oldGroups, oldChannels, oldConfigs := group2model2channels, channelsIDM, channel2advancedCustomConfig
	t.Cleanup(func() {
		DB, common.MemoryCacheEnabled, setting.Enabled = oldDB, oldCache, oldAdaptive
		group2model2channels, channelsIDM, channel2advancedCustomConfig = oldGroups, oldChannels, oldConfigs
		common.SetDatabaseTypes(oldMain, oldLog)
		initCol()
	})
	var err error
	DB, err = gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	initCol()
	sqlDB, err := DB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, DB.AutoMigrate(&Ability{}, &Channel{}))
	common.MemoryCacheEnabled, setting.Enabled = false, true
	return DB
}

func createRoutingWeightTestChannel(t *testing.T, id, channelType int, groups, models string, priority int64, weight uint, status int) *Channel {
	t.Helper()
	ch := &Channel{Id: id, Type: channelType, Group: groups, Models: models, Name: fmt.Sprint("channel-", id), Key: "not part of inspector", Status: status, Priority: &priority, Weight: &weight}
	require.NoError(t, DB.Create(ch).Error)
	require.NoError(t, ch.AddAbilities(nil))
	return ch
}

func routingWeightRowsByID(snapshot RoutingWeightSnapshot) map[int]RoutingWeightRow {
	rows := map[int]RoutingWeightRow{}
	for _, row := range snapshot.Rows {
		rows[row.ID] = row
	}
	return rows
}

func TestRoutingWeightSnapshotMatchesDrawAndExclusions(t *testing.T) {
	db := setupRoutingWeightsTest(t)
	const group, name, path = "route-preview", "route-preview-test-model", "/v1/chat/completions"
	createRoutingWeightTestChannel(t, 11801, constant.ChannelTypeOpenAI, group, name, 4, 0, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, 11802, constant.ChannelTypeOpenAI, group, name, 4, 0, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, 11803, constant.ChannelTypeOpenAI, group, name, 3, 100, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, 11804, constant.ChannelTypeOpenAI, group, name, 9, 100, common.ChannelStatusManuallyDisabled)
	for i := 0; i < 5; i++ {
		RecordAdaptiveRoutingOutcome(11801, name, false, AdaptiveFailureUpstream5xx)
	}
	common.MemoryCacheEnabled = true
	InitChannelCache()
	for _, cache := range []bool{false, true} {
		t.Run(fmt.Sprint("cache=", cache), func(t *testing.T) {
			common.MemoryCacheEnabled = cache
			snapshot, err := GetRoutingWeightSnapshot(group, name, path, 0, nil)
			require.NoError(t, err)
			require.NotNil(t, snapshot.Priority)
			assert.Equal(t, "4", *snapshot.Priority)
			assert.Equal(t, "105", snapshot.TotalTickets)
			rows := routingWeightRowsByID(snapshot)
			assert.Equal(t, "5", rows[11801].Tickets)
			assert.Equal(t, "4.7619", *rows[11801].ChancePercent)
			assert.Equal(t, "50", *rows[11801].BaselineChancePercent)
			assert.Equal(t, "50", *rows[11802].BaselineChancePercent)
			assert.Equal(t, "100", rows[11802].Tickets)
			assert.Equal(t, "other_priority", rows[11803].Reason)
			assert.Nil(t, rows[11803].ChancePercent)
			assert.Equal(t, "disabled", rows[11804].Reason)
			assert.Equal(t, "reduced", rows[11801].Health.State)
			assert.Equal(t, map[string]int{"upstream_5xx": 5}, rows[11801].Health.FailureReasons)
			assert.Equal(t, "no_samples", rows[11802].Health.State)

			counts := map[int]int{}
			for i := int64(0); i < 105; i++ {
				id := selectAdaptiveCandidateWithDraw([]adaptiveCandidate{{11801, 0}, {11802, 0}}, name, time.Now(), func(total *big.Int) *big.Int {
					require.EqualValues(t, 105, total.Int64())
					return big.NewInt(i)
				})
				counts[id]++
			}
			assert.Equal(t, map[int]int{11801: 5, 11802: 100}, counts)
			snapshot, err = GetRoutingWeightSnapshot(group, name, path, 3, map[int]bool{11802: true})
			require.NoError(t, err)
			rows = routingWeightRowsByID(snapshot)
			assert.Equal(t, "5", snapshot.TotalTickets)
			assert.Equal(t, "single_candidate", rows[11801].Reason)
			assert.Equal(t, "100", *rows[11801].ChancePercent)
			assert.Equal(t, "excluded", rows[11802].Reason)
		})
	}
	_, fields, err := SaveChannelRoutingWeight(11802, 2, 4, 0, 4)
	require.NoError(t, err)
	assert.Equal(t, []string{"weight"}, fields)
	snapshot, err := GetRoutingWeightSnapshot(group, name, path, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, "200", snapshot.TotalTickets)
	assert.Equal(t, "no_tickets", routingWeightRowsByID(snapshot)[11801].Reason)
	options, err := GetRoutingWeightOptions(group)
	require.NoError(t, err)
	assert.Equal(t, []string{group}, options.Groups)
	assert.Equal(t, []string{name}, options.Models)

	// The node cache can lag a shared database without lying about the draw
	// or allowing a stale edit to overwrite someone else's values.
	require.NoError(t, db.Model(&Channel{}).Where("id = ?", 11802).Update("weight", 9).Error)
	snapshot, err = GetRoutingWeightSnapshot(group, name, path, 0, nil)
	require.NoError(t, err)
	row := routingWeightRowsByID(snapshot)[11802]
	assert.Equal(t, "9", row.ManualWeight)
	assert.Equal(t, "2", row.SourceWeight)
	assert.Equal(t, "200", row.Tickets)
}

func TestRoutingWeightSnapshotKeepsCacheAndDBPathOrder(t *testing.T) {
	setupRoutingWeightsTest(t)
	const group, name, path = "route-preview", "path-model", "/v1/responses"
	createRoutingWeightTestChannel(t, 11811, constant.ChannelTypeAdvancedCustom, group, name, 8, 1, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, 11812, constant.ChannelTypeOpenAI, group, name, 4, 1, common.ChannelStatusEnabled)
	cache := func(value bool) { common.MemoryCacheEnabled = value; InitChannelCache() }
	for _, useCache := range []bool{false, true} {
		cache(useCache)
		snapshot, err := GetRoutingWeightSnapshot(group, name, path, 0, nil)
		require.NoError(t, err)
		rows := routingWeightRowsByID(snapshot)
		assert.Equal(t, "path_mismatch", rows[11811].Reason)
		selected, err := GetRandomSatisfiedChannel(group, name, 0, path)
		require.NoError(t, err)
		if useCache {
			assert.Equal(t, "4", *snapshot.Priority)
			assert.Equal(t, "100", *rows[11812].ChancePercent)
			require.NotNil(t, selected)
			assert.Equal(t, 11812, selected.Id)
		} else {
			assert.Equal(t, "8", *snapshot.Priority)
			assert.Equal(t, "0", snapshot.TotalTickets)
			assert.Equal(t, "other_priority", rows[11812].Reason)
			assert.Nil(t, selected)
			snapshot, err = GetRoutingWeightSnapshot(group, name, path, 0, map[int]bool{11811: true})
			require.NoError(t, err)
			assert.Equal(t, "100", *routingWeightRowsByID(snapshot)[11812].ChancePercent)
		}
	}
}

func TestRoutingWeightSnapshotUsesOriginalModelHealthOnCacheFallback(t *testing.T) {
	setupRoutingWeightsTest(t)
	const group, original, normalized = "alias-preview", "gpt-4o-gizmo-demo", "gpt-4o-gizmo-*"
	const path = "/v1/chat/completions"
	createRoutingWeightTestChannel(t, 11813, constant.ChannelTypeOpenAI, group, normalized, 4, 1, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, 11814, constant.ChannelTypeOpenAI, group, normalized, 4, 1, common.ChannelStatusEnabled)
	for i := 0; i < 5; i++ {
		RecordAdaptiveRoutingOutcome(11813, original, false, AdaptiveFailureRateLimited)
	}
	common.MemoryCacheEnabled = true
	InitChannelCache()
	out, err := GetRoutingWeightSnapshot(group, original, path, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, normalized, out.MatchedModel)
	assert.Equal(t, "105", out.TotalTickets)
	assert.Equal(t, map[string]int{"rate_limited": 5}, routingWeightRowsByID(out)[11813].Health.FailureReasons)
	out, err = GetRoutingWeightSnapshot(group, normalized, path, 0, nil)
	require.NoError(t, err)
	assert.Equal(t, "200", out.TotalTickets)
	createRoutingWeightTestChannel(t, 11815, constant.ChannelTypeOpenAI, group, original, 4, 1, common.ChannelStatusEnabled)
	InitChannelCache()
	out, err = GetRoutingWeightSnapshot(group, original, path, 1, map[int]bool{11815: true})
	require.NoError(t, err)
	assert.Equal(t, original, out.MatchedModel)
	assert.Equal(t, "0", out.TotalTickets, "exclusions do not cause model fallback")
}

func TestRoutingWeightSnapshotPreservesLegacyTicketBoundaries(t *testing.T) {
	setupRoutingWeightsTest(t)
	operation_setting.GetAdaptiveRoutingSetting().Enabled = false
	const group, name, path = "legacy-preview", "legacy-preview-model", "/v1/chat/completions"
	createRoutingWeightTestChannel(t, 11821, constant.ChannelTypeOpenAI, group, name, 4, 8, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, 11822, constant.ChannelTypeOpenAI, group, name, 4, 0, common.ChannelStatusEnabled)
	for _, useCache := range []bool{false, true} {
		common.MemoryCacheEnabled = useCache
		InitChannelCache()
		snapshot, err := GetRoutingWeightSnapshot(group, name, path, 0, nil)
		require.NoError(t, err)
		rows := routingWeightRowsByID(snapshot)
		assert.Equal(t, "disabled", rows[11821].Health.State)
		if useCache {
			assert.Equal(t, "800", snapshot.TotalTickets)
			assert.Equal(t, "800", rows[11821].Tickets)
			assert.Equal(t, "0", rows[11822].Tickets)
		} else {
			assert.Equal(t, "28", snapshot.TotalTickets)
			assert.Equal(t, "19", rows[11821].Tickets)
			assert.Equal(t, "9", rows[11822].Tickets)
		}
	}
	common.MemoryCacheEnabled = false
	_, _, err := SaveChannelRoutingWeight(11821, 0, 4, 8, 4)
	require.NoError(t, err)
	snapshot, err := GetRoutingWeightSnapshot(group, name, path, 0, nil)
	require.NoError(t, err)
	rows := routingWeightRowsByID(snapshot)
	oldQuery, err := getChannelQuery(group, name, 0)
	require.NoError(t, err)
	var oldOrder []Ability
	require.NoError(t, oldQuery.Order("weight DESC").Find(&oldOrder).Error)
	require.Len(t, oldOrder, 2)
	assert.Equal(t, "11", rows[oldOrder[0].ChannelId].Tickets)
	assert.Equal(t, "9", rows[oldOrder[1].ChannelId].Tickets)
	assert.Nil(t, rows[11821].BaselineChancePercent)
	abilities := []Ability{{Weight: 8}, {Weight: 3}, {Weight: 0}}
	for draw := 0; draw < 41; draw++ {
		oldIndex, newIndex := -1, -1
		for i, n := 0, draw; i < len(abilities); i++ {
			n -= int(abilities[i].Weight + 10)
			if n <= 0 {
				oldIndex = i
				break
			}
		}
		for i, n := 0, draw; i < len(abilities); i++ {
			n -= int(legacyDBRoutingTickets(abilities, i))
			if n < 0 {
				newIndex = i
				break
			}
		}
		assert.Equal(t, oldIndex, newIndex)
	}
}

func TestRoutingChanceReadoutDoesNotRoundToImpossibleCertainty(t *testing.T) {
	total := big.NewInt(100000000)
	assert.Equal(t, "<0.0001", *routingChancePercent(big.NewInt(1), total))
	assert.Equal(t, ">99.9999", *routingChancePercent(big.NewInt(99999999), total))
	assert.Equal(t, "0", *routingChancePercent(big.NewInt(0), total))
	assert.Equal(t, "100", *routingChancePercent(total, total))
}

func TestRoutingWeightHealthWindowKeepsOnlyCurrentReasonCounts(t *testing.T) {
	store := adaptiveStore{entries: make(map[adaptiveKey]*list.Element)}
	now := time.Now()
	key := adaptiveKey{11830, "original"}
	store.record(key, false, now, AdaptiveFailureTransport)
	health, _, _ := store.routingWeightHealth([]int{11830}, "original", true)
	assert.Equal(t, "insufficient", health[11830].State)
	assert.Equal(t, 1.0, health[11830].Multiplier)
	for i := 0; i < 19; i++ {
		store.record(key, true, now)
	}
	store.record(key, false, now, AdaptiveFailureStream)
	health, _, _ = store.routingWeightHealth([]int{11830}, "original", true)
	assert.Equal(t, 19, health[11830].Successes)
	assert.Equal(t, 1, health[11830].Failures)
	assert.Equal(t, map[string]int{"stream": 1}, health[11830].FailureReasons)
	health, _, _ = store.routingWeightHealth([]int{11830}, "alias", true)
	assert.Equal(t, "no_samples", health[11830].State)
	store.record(adaptiveKey{11831, "original"}, false, now.Add(-adaptiveExpiry))
	health, _, _ = store.routingWeightHealth([]int{11830, 11831}, "original", false)
	assert.Equal(t, "disabled", health[11830].State)
	assert.Equal(t, 1.0, health[11830].Multiplier)
	assert.Equal(t, 1, health[11830].Failures)
	assert.Nil(t, health[11831].LastSampleAt)
	assert.Contains(t, store.entries, adaptiveKey{11831, "original"}, "snapshot does not evict")
}

func TestRoutingWeightStatusUpdateDoesNotRestoreStaleConfiguration(t *testing.T) {
	db := setupRoutingWeightsTest(t)
	const id = 11910
	createRoutingWeightTestChannel(t, id, constant.ChannelTypeOpenAI, "status-preview,another", "m,n", 4, 2, common.ChannelStatusEnabled)
	// Change routing settings after UpdateChannelStatus reads its channel but
	// before it writes anything. The status operation must preserve the edit.
	var saveErr error
	var injected bool
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:routing_status_interleaving", func(tx *gorm.DB) {
		ch, ok := tx.Statement.Dest.(*Channel)
		if ok && !injected && ch.Id == id {
			injected = true
			_, _, saveErr = SaveChannelRoutingWeight(id, 3, 7, 2, 4)
		}
	}))
	require.True(t, UpdateChannelStatus(id, "", common.ChannelStatusAutoDisabled, "test status update"))
	require.True(t, injected)
	require.NoError(t, saveErr)
	var ch Channel
	require.NoError(t, db.First(&ch, id).Error)
	assert.Equal(t, common.ChannelStatusAutoDisabled, ch.Status)
	assert.Equal(t, "test status update", ch.GetOtherInfo()["status_reason"])
	assert.EqualValues(t, 3, ch.GetWeight())
	assert.EqualValues(t, 7, ch.GetPriority())
	var abilities []Ability
	require.NoError(t, db.Where("channel_id = ?", id).Find(&abilities).Error)
	require.Len(t, abilities, 4)
	for _, a := range abilities {
		assert.False(t, a.Enabled)
		assert.EqualValues(t, 3, a.Weight)
		assert.EqualValues(t, 7, *a.Priority)
	}
}

func TestRoutingWeightConcurrentSavesCannotPublishStaleCache(t *testing.T) {
	db := setupRoutingWeightsTest(t)
	const group, model, path = "cache-saves", "m", "/v1/chat/completions"
	const aID, bID = 11911, 11912
	createRoutingWeightTestChannel(t, aID, constant.ChannelTypeOpenAI, group, model, 4, 2, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, bID, constant.ChannelTypeOpenAI, group, model, 4, 2, common.ChannelStatusEnabled)
	common.MemoryCacheEnabled = true
	InitChannelCache()
	firstRead := make(chan struct{})
	unblock := make(chan struct{})
	var release sync.Once
	open := func() { release.Do(func() { close(unblock) }) }
	var workers sync.WaitGroup
	defer func() { open(); workers.Wait() }()
	var cacheReads atomic.Int32
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:pause_first_cache_rebuild", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]*Channel); ok && cacheReads.Add(1) == 1 {
			close(firstRead)
			<-unblock
		}
	}))
	save := func(id int, weight uint) <-chan error {
		done := make(chan error, 1)
		workers.Add(1)
		go func() {
			defer workers.Done()
			_, _, err := SaveChannelRoutingWeight(id, weight, 4, 2, 4)
			done <- err
		}()
		return done
	}
	first := save(aID, 3)
	select {
	case <-firstRead:
	case err := <-first:
		t.Fatalf("save returned before held cache read: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("first refresh never reached database")
	}
	second := save(bID, 7)
	require.Eventually(t, func() bool {
		var b Channel
		return db.First(&b, bID).Error == nil && b.GetWeight() == 7
	}, 3*time.Second, 10*time.Millisecond, "the second save commits while the first refresh has old rows")
	if channelRebuildLock.TryLock() {
		channelRebuildLock.Unlock()
		t.Fatal("the old snapshot must still hold the rebuild lock")
	}
	assert.EqualValues(t, 1, cacheReads.Load(), "no second refresh should read or publish yet")
	open()
	require.NoError(t, <-first)
	require.NoError(t, <-second)
	snapshot, err := GetRoutingWeightSnapshot(group, model, path, 0, nil)
	require.NoError(t, err)
	rows := routingWeightRowsByID(snapshot)
	assert.Equal(t, "3", rows[aID].SourceWeight)
	assert.Equal(t, "7", rows[bID].SourceWeight)
	assert.Equal(t, "70", *rows[bID].ChancePercent)
}
