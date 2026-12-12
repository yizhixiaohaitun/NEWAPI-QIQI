package operation_setting

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLiveModelProbeSettingsValidation(t *testing.T) {
	defaults, err := ParseLiveModelProbeSettings(`{}`)
	require.NoError(t, err)
	assert.Equal(t, LiveModelProbeSettings{
		Scope:                 "selected_channels",
		ThresholdPercent:      30,
		MinDeltaTokens:        200,
		NotifyCooldownMinutes: 15,
		SkipEnforceOnMedia:    true,
		DefaultAlertEnabled:   true,
		ChannelPolicies:       map[string]ChannelLiveProbePolicy{},
	}, defaults)
	for _, value := range []string{
		`{"threshold_percent":5,"min_delta_tokens":10,"notify_cooldown_minutes":1}`,
		`{"threshold_percent":500,"min_delta_tokens":100000,"notify_cooldown_minutes":1440}`,
	} {
		_, err := ParseLiveModelProbeSettings(value)
		assert.NoError(t, err, value)
	}
	for _, tc := range []struct {
		value string
		field string
	}{
		{`null`, "JSON object"},
		{`{} {}`, "JSON object"},
		{`{"scope":"another_scope"}`, "scope"},
		{`{"threshold_percent":4}`, "threshold_percent"},
		{`{"threshold_percent":501}`, "threshold_percent"},
		{`{"threshold_percent":5.5}`, "threshold_percent"},
		{`{"min_delta_tokens":9}`, "min_delta_tokens"},
		{`{"min_delta_tokens":100001}`, "min_delta_tokens"},
		{`{"notify_cooldown_minutes":0}`, "notify_cooldown_minutes"},
		{`{"notify_cooldown_minutes":1441}`, "notify_cooldown_minutes"},
		{`{"enabled":null}`, "enabled"},
		{`{"extra":true}`, "extra"},
		{`{"channel_policies":[]}`, "channel_policies"},
		{`{"channel_policies":{"0":{}}}`, "channel id"},
		{`{"channel_policies":{"0104":{}}}`, "channel id"},
		{`{"channel_policies":{"not-an-id":{}}}`, "channel id"},
		{`{"channel_policies":{"104":null}}`, "channel_policies"},
		{`{"channel_policies":{"104":{"enforce_enabled":"true"}}}`, "enforce_enabled"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			_, err := ParseLiveModelProbeSettings(tc.value)
			require.ErrorContains(t, err, tc.field)
		})
	}
}

func TestLiveModelProbeSettingsResolveAndReload(t *testing.T) {
	const key = LiveModelProbeSettingOption
	original := config.GlobalConfig.ExportAllConfigs()[key]
	require.NotEmpty(t, original)
	t.Cleanup(func() { require.NoError(t, SetLiveModelProbeSettings(original)) })

	require.NoError(t, SetLiveModelProbeSettings(`{"scope":"all_channels","default_enforce_enabled":true}`))
	_, _, enabled := ResolveLiveModelProbePolicy(104)
	assert.False(t, enabled, "global switch overrides any policy")

	require.NoError(t, SetLiveModelProbeSettings(`{"enabled":true,"channel_policies":{"104":{"enforce_enabled":true}}}`))
	settings, policy, enabled := ResolveLiveModelProbePolicy(104)
	assert.True(t, enabled)
	assert.Equal(t, ChannelLiveProbePolicy{EnforceEnabled: true}, policy)
	assert.Nil(t, settings.ChannelPolicies)
	_, _, enabled = ResolveLiveModelProbePolicy(105)
	assert.False(t, enabled, "selected scope must not use defaults on an unselected channel")

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		key:                              `{"enabled":true,"scope":"all_channels","channel_policies":{"105":{}}}`,
		key + ".default_enforce_enabled": "true", // Only the exact option key is loaded.
	}))
	settings, policy, enabled = ResolveLiveModelProbePolicy(104)
	assert.True(t, enabled)
	assert.Equal(t, ChannelLiveProbePolicy{AlertEnabled: true}, policy, "previous override must be removed by replacement")
	assert.Nil(t, settings.ChannelPolicies)
	_, policy, enabled = ResolveLiveModelProbePolicy(105)
	assert.False(t, enabled, "explicitly disabled policy overrides global defaults")
	assert.Equal(t, ChannelLiveProbePolicy{}, policy)

	snapshot := GetLiveModelProbeSettings()
	delete(snapshot.ChannelPolicies, "105")
	_, _, enabled = ResolveLiveModelProbePolicy(105)
	assert.False(t, enabled, "management snapshots must not expose the shared map")
	assert.Error(t, SetLiveModelProbeSettings(`{"threshold_percent":999}`))
	assert.Contains(t, GetLiveModelProbeSettings().ChannelPolicies, "105")

	saved := make(map[string]string)
	require.NoError(t, config.GlobalConfig.SaveToDB(func(k, value string) error {
		saved[k] = value
		return nil
	}))
	assert.NotContains(t, saved, key+".channel_policies")
	persisted, err := ParseLiveModelProbeSettings(saved[key])
	require.NoError(t, err)
	assert.Equal(t, GetLiveModelProbeSettings(), persisted)
}

func TestLiveModelProbeConcurrentSnapshots(t *testing.T) {
	original := config.GlobalConfig.ExportAllConfigs()[LiveModelProbeSettingOption]
	t.Cleanup(func() { require.NoError(t, SetLiveModelProbeSettings(original)) })
	const alert = `{"enabled":true,"threshold_percent":20,"channel_policies":{"104":{"alert_enabled":true}}}`
	const enforce = `{"enabled":true,"threshold_percent":40,"channel_policies":{"104":{"enforce_enabled":true}}}`
	require.NoError(t, SetLiveModelProbeSettings(alert))

	start := make(chan struct{})
	var writer sync.WaitGroup
	writer.Go(func() {
		<-start
		for range 32 {
			assert.NoError(t, SetLiveModelProbeSettings(enforce))
			assert.NoError(t, SetLiveModelProbeSettings(alert))
		}
	})
	close(start)
	for range 32 {
		settings, policy, enabled := ResolveLiveModelProbePolicy(104)
		assert.True(t, enabled)
		assert.Nil(t, settings.ChannelPolicies)
		switch settings.ThresholdPercent {
		case 20:
			assert.Equal(t, ChannelLiveProbePolicy{AlertEnabled: true}, policy)
		case 40:
			assert.Equal(t, ChannelLiveProbePolicy{EnforceEnabled: true}, policy)
		default:
			t.Errorf("unexpected threshold %d", settings.ThresholdPercent)
		}
	}
	writer.Wait()
}
