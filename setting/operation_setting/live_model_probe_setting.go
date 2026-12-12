package operation_setting

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const (
	LiveModelProbeSettingOption         = "live_model_probe_setting"
	LiveModelProbeScopeSelectedChannels = "selected_channels"
	LiveModelProbeScopeAllChannels      = "all_channels"
)

type ChannelLiveProbePolicy struct {
	AlertEnabled   bool `json:"alert_enabled"`
	EnforceEnabled bool `json:"enforce_enabled"`
}

type LiveModelProbeSettings struct {
	Enabled               bool                              `json:"enabled"`
	Scope                 string                            `json:"scope"`
	ThresholdPercent      int                               `json:"threshold_percent"`
	MinDeltaTokens        int                               `json:"min_delta_tokens"`
	NotifyCooldownMinutes int                               `json:"notify_cooldown_minutes"`
	SkipEnforceOnMedia    bool                              `json:"skip_enforce_on_media"`
	DefaultAlertEnabled   bool                              `json:"default_alert_enabled"`
	DefaultEnforceEnabled bool                              `json:"default_enforce_enabled"`
	ChannelPolicies       map[string]ChannelLiveProbePolicy `json:"channel_policies"`
}

func defaultLiveModelProbeSettings() LiveModelProbeSettings {
	return LiveModelProbeSettings{
		Scope:                 LiveModelProbeScopeSelectedChannels,
		ThresholdPercent:      30,
		MinDeltaTokens:        200,
		NotifyCooldownMinutes: 15,
		SkipEnforceOnMedia:    true,
		DefaultAlertEnabled:   true,
		ChannelPolicies:       make(map[string]ChannelLiveProbePolicy),
	}
}

type liveModelProbeConfig struct {
	mu       sync.RWMutex
	settings LiveModelProbeSettings
}

var liveModelProbeSetting = liveModelProbeConfig{settings: defaultLiveModelProbeSettings()}

func init() {
	config.GlobalConfig.Register(LiveModelProbeSettingOption, &liveModelProbeSetting)
}

// ParseLiveModelProbeSettings validates a replacement document and fills defaults
// for omitted fields. An explicitly disabled boolean is never defaulted to true.
func ParseLiveModelProbeSettings(value string) (LiveModelProbeSettings, error) {
	var fields map[string]json.RawMessage
	if err := common.UnmarshalJsonStr(value, &fields); err != nil || fields == nil {
		return LiveModelProbeSettings{}, fmt.Errorf("live model probe settings must be a JSON object")
	}
	settings := defaultLiveModelProbeSettings()
	var policies map[string]map[string]json.RawMessage
	destinations := map[string]any{
		"enabled":                 &settings.Enabled,
		"scope":                   &settings.Scope,
		"threshold_percent":       &settings.ThresholdPercent,
		"min_delta_tokens":        &settings.MinDeltaTokens,
		"notify_cooldown_minutes": &settings.NotifyCooldownMinutes,
		"skip_enforce_on_media":   &settings.SkipEnforceOnMedia,
		"default_alert_enabled":   &settings.DefaultAlertEnabled,
		"default_enforce_enabled": &settings.DefaultEnforceEnabled,
		"channel_policies":        &policies,
	}
	for name, raw := range fields {
		dst, ok := destinations[name]
		if !ok {
			return LiveModelProbeSettings{}, fmt.Errorf("unknown live model probe setting %q", name)
		}
		if common.GetJsonType(raw) == "null" || common.Unmarshal(raw, dst) != nil {
			return LiveModelProbeSettings{}, fmt.Errorf("invalid value for %s", name)
		}
	}
	if settings.Scope != LiveModelProbeScopeSelectedChannels && settings.Scope != LiveModelProbeScopeAllChannels {
		return LiveModelProbeSettings{}, fmt.Errorf("scope must be selected_channels or all_channels")
	}
	if settings.ThresholdPercent < 5 || settings.ThresholdPercent > 500 {
		return LiveModelProbeSettings{}, fmt.Errorf("threshold_percent must be between 5 and 500")
	}
	if settings.MinDeltaTokens < 10 || settings.MinDeltaTokens > 100000 {
		return LiveModelProbeSettings{}, fmt.Errorf("min_delta_tokens must be between 10 and 100000")
	}
	if settings.NotifyCooldownMinutes < 1 || settings.NotifyCooldownMinutes > 1440 {
		return LiveModelProbeSettings{}, fmt.Errorf("notify_cooldown_minutes must be between 1 and 1440")
	}
	for key, fields := range policies {
		channelID, err := strconv.Atoi(key)
		if err != nil || channelID <= 0 || strconv.Itoa(channelID) != key {
			return LiveModelProbeSettings{}, fmt.Errorf("invalid channel id %q in channel_policies", key)
		}
		if fields == nil {
			return LiveModelProbeSettings{}, fmt.Errorf("channel_policies[%q] must be an object", key)
		}
		var policy ChannelLiveProbePolicy
		for name, raw := range fields {
			var dst *bool
			switch name {
			case "alert_enabled":
				dst = &policy.AlertEnabled
			case "enforce_enabled":
				dst = &policy.EnforceEnabled
			default:
				return LiveModelProbeSettings{}, fmt.Errorf("unknown channel_policies[%q] field %q", key, name)
			}
			if common.GetJsonType(raw) == "null" || common.Unmarshal(raw, dst) != nil {
				return LiveModelProbeSettings{}, fmt.Errorf("channel_policies[%q].%s must be a boolean", key, name)
			}
		}
		settings.ChannelPolicies[key] = policy
	}
	return settings, nil
}

func (cfg *liveModelProbeConfig) LoadJSONOption(value string) error {
	settings, err := ParseLiveModelProbeSettings(value)
	if err != nil {
		return err
	}
	cfg.mu.Lock()
	cfg.settings = settings
	cfg.mu.Unlock()
	return nil
}

func (cfg *liveModelProbeConfig) ExportJSONOption() (string, error) {
	cfg.mu.RLock()
	defer cfg.mu.RUnlock()
	value, err := common.Marshal(cfg.settings)
	return string(value), err
}

func SetLiveModelProbeSettings(value string) error {
	return liveModelProbeSetting.LoadJSONOption(value)
}

// GetLiveModelProbeSettings returns an independent settings snapshot for the management API.
func GetLiveModelProbeSettings() LiveModelProbeSettings {
	liveModelProbeSetting.mu.RLock()
	defer liveModelProbeSetting.mu.RUnlock()
	settings := liveModelProbeSetting.settings
	settings.ChannelPolicies = maps.Clone(settings.ChannelPolicies)
	return settings
}

// ResolveLiveModelProbePolicy resolves one channel against a consistent snapshot.
// No database lookup, allocation of a map copy, or shared-map exposure occurs on the relay path.
func ResolveLiveModelProbePolicy(channelID int) (settings LiveModelProbeSettings, policy ChannelLiveProbePolicy, enabled bool) {
	liveModelProbeSetting.mu.RLock()
	defer liveModelProbeSetting.mu.RUnlock()
	settings = liveModelProbeSetting.settings
	policies := settings.ChannelPolicies
	settings.ChannelPolicies = nil
	if !settings.Enabled || channelID <= 0 {
		return settings, policy, false
	}
	var key [20]byte
	policy, found := policies[string(strconv.AppendInt(key[:0], int64(channelID), 10))]
	if !found && settings.Scope == LiveModelProbeScopeAllChannels {
		policy = ChannelLiveProbePolicy{
			AlertEnabled:   settings.DefaultAlertEnabled,
			EnforceEnabled: settings.DefaultEnforceEnabled,
		}
	}
	return settings, policy, policy.AlertEnabled || policy.EnforceEnabled
}
