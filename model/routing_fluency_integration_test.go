package model

import (
	"math/big"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdaptiveSmoothnessBeatsManualAcrossPathsAndSelectors(t *testing.T) {
	setupRoutingWeightsTest(t)
	const group, name, path = "smooth-pool", "smooth-model", "/v1/chat/completions"
	const slow, retryable, smooth, incompatible = 12101, 12102, 12103, 12104
	createRoutingWeightTestChannel(t, slow, constant.ChannelTypeOpenAI, group, name, 1000, 100000, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, retryable, constant.ChannelTypeOpenAI, group, name, 9, 1, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, smooth, constant.ChannelTypeOpenAI, group, name, -10, 0, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, incompatible, constant.ChannelTypeAdvancedCustom, group, name, 2000, 100, common.ChannelStatusEnabled)
	for range 5 {
		RecordAdaptiveChannelObservation(slow, name, AdaptiveChannelObservation{Stream: true, Success: true, FirstWait: time.Second, MaxGap: 6 * time.Second})
		RecordAdaptiveChannelObservation(retryable, name, AdaptiveChannelObservation{Stream: true, Reason: AdaptiveFailureRateLimited, FirstWait: 100 * time.Millisecond, Retried: true})
		RecordAdaptiveChannelObservation(smooth, name, AdaptiveChannelObservation{Stream: true, Success: true, FirstWait: 200 * time.Millisecond, MaxGap: 50 * time.Millisecond})
	}
	common.MemoryCacheEnabled = true
	InitChannelCache()
	for _, cache := range []bool{false, true} {
		common.MemoryCacheEnabled = cache
		preview, err := GetRoutingWeightSnapshotForExperience(group, name, path, 0, nil, true)
		require.NoError(t, err)
		require.Len(t, preview.Rows, 4)
		require.NotNil(t, preview.SmoothnessTier)
		assert.Equal(t, 0, *preview.SmoothnessTier)
		assert.Equal(t, "-10", *preview.Priority)
		assert.Equal(t, []int{smooth, retryable, slow, incompatible}, []int{preview.Rows[0].ID, preview.Rows[1].ID, preview.Rows[2].ID, preview.Rows[3].ID})
		rows := routingWeightRowsByID(preview)
		assert.Equal(t, "1000", rows[slow].ManualPriority)
		assert.Equal(t, "100000", rows[slow].ManualWeight)
		assert.Equal(t, "100", *rows[slow].BaselineChancePercent)
		assert.Equal(t, "0", *rows[smooth].BaselineChancePercent)
		assert.Equal(t, "recovery_probe", rows[slow].Reason)
		assert.Equal(t, "recovery_probe", rows[retryable].Reason)
		assert.Equal(t, "path_mismatch", rows[incompatible].Reason)
		assert.Nil(t, rows[incompatible].ChancePercent)
		assert.Equal(t, 100.0, rows[slow].Health.ProblemPercent)
		assert.Equal(t, 5, rows[slow].Health.StallCount)
		assert.Equal(t, 0, rows[slow].Health.Failures)
		assert.Equal(t, 5, rows[retryable].Health.QuickRetryCount)
		assert.Equal(t, 1, rows[retryable].Health.SmoothnessTier)
		// When the smoothest line was already tried, the cheap-to-retry line
		// outranks repeated long stalls. This is the production picker, not a preview.
		for _, q := range []struct {
			retry int
			omit  map[int]bool
			want  int
		}{
			{1, nil, retryable}, {2, nil, slow}, {9, map[int]bool{smooth: true}, retryable}, {8, map[int]bool{retryable: true}, smooth},
		} {
			ch, err := GetRandomSatisfiedChannelForExperience(group, name, q.retry, path, q.omit, true)
			require.NoError(t, err)
			require.NotNil(t, ch)
			assert.Equal(t, q.want, ch.Id)
			snap, err := GetRoutingWeightSnapshotForExperience(group, name, path, q.retry, q.omit, true)
			require.NoError(t, err)
			r := routingWeightRowsByID(snap)
			require.NotNil(t, r[q.want].ChancePercent)
			assert.Equal(t, "100", *r[q.want].ChancePercent)
			if q.retry == 1 && len(q.omit) == 0 {
				assert.Equal(t, "retry_skipped_smoothness", r[smooth].Reason)
				assert.Equal(t, "worse_smoothness", r[slow].Reason)
			}
		}
		// The identical group/model/path still follows manual preference in the
		// untouched nonstream window, both in the picker and the snapshot.
		nonstream, err := GetRoutingWeightSnapshotForExperience(group, name, path, 0, nil, false)
		require.NoError(t, err)
		assert.Equal(t, "nonstream", nonstream.Experience)
		nonstreamRows := routingWeightRowsByID(nonstream)
		assert.Equal(t, "no_samples", nonstreamRows[slow].Health.State)
		require.NotNil(t, nonstreamRows[slow].ChancePercent)
		assert.Equal(t, "100", *nonstreamRows[slow].ChancePercent)
		nonstreamChannel, err := GetRandomSatisfiedChannelForExperience(group, name, 0, path, nil, false)
		require.NoError(t, err)
		require.NotNil(t, nonstreamChannel)
		assert.Equal(t, slow, nonstreamChannel.Id)

		// Disabling the switch reinstates the original manual decision and never
		// writes the effective demotion into channels or ability rows.
		operation_setting.GetAdaptiveRoutingSetting().Enabled = false
		ch, err := GetRandomSatisfiedChannelForExperience(group, name, 0, path, map[int]bool{incompatible: true}, true)
		require.NoError(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, slow, ch.Id)
		operation_setting.GetAdaptiveRoutingSetting().Enabled = true
	}
}

func TestAdaptiveRecurringSevereSlowDoesNotKeepPrimary(t *testing.T) {
	setupRoutingWeightsTest(t)
	const group, name, path = "severe-slow", "m", "/v1/chat/completions"
	const slow, smooth = 12111, 12112
	createRoutingWeightTestChannel(t, slow, constant.ChannelTypeOpenAI, group, name, 100, 10000, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, smooth, constant.ChannelTypeOpenAI, group, name, 0, 0, common.ChannelStatusEnabled)
	for i := range 20 {
		gap := time.Second
		if i%5 == 0 {
			gap = 5 * time.Second
		}
		RecordAdaptiveChannelObservation(slow, name, AdaptiveChannelObservation{Stream: true, Success: true, FirstWait: time.Second, MaxGap: gap})
	}
	common.MemoryCacheEnabled = true
	InitChannelCache()
	for _, cache := range []bool{false, true} {
		common.MemoryCacheEnabled = cache
		preview, err := GetRoutingWeightSnapshotForExperience(group, name, path, 0, nil, true)
		require.NoError(t, err)
		rows := routingWeightRowsByID(preview)
		assert.Equal(t, 20.0, rows[slow].Health.ProblemPercent)
		assert.Equal(t, "recovery_probe", rows[slow].Reason, "cache=%v", cache)
		tickets, ok := new(big.Rat).SetString(rows[slow].Tickets + "/" + preview.TotalTickets)
		require.True(t, ok)
		assert.Positive(t, tickets.Sign())
		assert.Negative(t, tickets.Cmp(big.NewRat(1, 20)))
		ch, err := GetRandomSatisfiedChannelForExperience(group, name, 1, path, map[int]bool{999: true}, true)
		require.NoError(t, err)
		require.NotNil(t, ch)
		assert.Equal(t, smooth, ch.Id, "cache=%v", cache)
	}
}

func TestAdaptiveDuplicateConfiguredModelDoesNotMintTickets(t *testing.T) {
	setupRoutingWeightsTest(t)
	const group, name, path = "duplicate-model", "m", "/v1/chat/completions"
	createRoutingWeightTestChannel(t, 12121, constant.ChannelTypeOpenAI, group, name+","+name, 0, 0, common.ChannelStatusEnabled)
	createRoutingWeightTestChannel(t, 12122, constant.ChannelTypeOpenAI, group, name, 0, 0, common.ChannelStatusEnabled)
	common.MemoryCacheEnabled = true
	InitChannelCache()
	for _, cache := range []bool{false, true} {
		common.MemoryCacheEnabled = cache
		snap, err := GetRoutingWeightSnapshotForExperience(group, name, path, 0, nil, true)
		require.NoError(t, err)
		require.Len(t, snap.Rows, 2)
		for _, row := range snap.Rows {
			require.NotNil(t, row.ChancePercent)
			assert.Equal(t, "50", *row.ChancePercent, "adaptive cache=%v channel=%d", cache, row.ID)
		}
	}
	// Preserve the legacy cache draw (two A entries for one B entry) while off.
	operation_setting.GetAdaptiveRoutingSetting().Enabled = false
	snap, err := GetRoutingWeightSnapshotForExperience(group, name, path, 0, nil, true)
	require.NoError(t, err)
	row := routingWeightRowsByID(snap)[12121]
	require.NotNil(t, row.ChancePercent)
	assert.Equal(t, "66.6667", *row.ChancePercent)
}
