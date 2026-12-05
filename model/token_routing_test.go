package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseTokenRoutingNormalizesRoutingPreferences(t *testing.T) {
	routing, err := ParseTokenRouting(`{"mode":"specific","groups":["default","default"],"providers":["openai","anthropic","openai"],"strategy":"latency","ignored_providers":["blocked","blocked"]}`)
	require.NoError(t, err)
	require.Equal(t, TokenRouteModeSpecific, routing.Mode)
	require.Equal(t, []string{"default"}, routing.Groups)
	require.Equal(t, []string{"openai", "anthropic"}, routing.Providers)
	require.Equal(t, []string{"blocked"}, routing.IgnoredProviders)
	require.Equal(t, TokenRouteLatency, routing.Strategy)
}

func TestParseTokenRoutingAcceptsAutomaticScopeAndExclusions(t *testing.T) {
	routing, err := ParseTokenRouting(`{"strategy":"latency","excluded_groups":["backup","economy","backup"]}`)
	require.NoError(t, err)
	require.Equal(t, TokenRouteModeAuto, routing.Mode)
	require.Equal(t, TokenRouteLatency, routing.Strategy)
	require.Empty(t, routing.Groups)
	require.Equal(t, []string{"backup", "economy"}, routing.ExcludedGroups)
}

func TestParseTokenRoutingRejectsInvalidConfiguration(t *testing.T) {
	tests := []string{
		`{"mode":"unknown","groups":["default"],"strategy":"latency"}`,
		`{"mode":"specific","groups":["default"],"providers":[],"strategy":"latency"}`,
		`{"mode":"specific","providers":["vendor-a"]}`,
		`{"mode":"specific","groups":["default"],"providers":["vendor-a"],"excluded_groups":["backup"]}`,
		`{"mode":"auto","groups":["auto"],"strategy":"price"}`,
		`{"mode":"auto","excluded_groups":["auto"]}`,
		`{"mode":"auto","groups":["default"],"strategy":"pretend"}`,
		`{"mode":"auto","groups":["default"],"ignored_providers":["../secret"]}`,
	}
	for _, input := range tests {
		t.Run(input, func(t *testing.T) {
			_, err := ParseTokenRouting(input)
			require.Error(t, err)
		})
	}
}

func TestTokenRoutingProviderRequiresExplicitProviderTag(t *testing.T) {
	provider := "provider:openai"
	ordinary := "internal-team"
	require.Equal(t, "openai", (&Channel{Tag: &provider}).TokenRoutingProvider())
	require.Empty(t, (&Channel{Tag: &ordinary}).TokenRoutingProvider())
	require.Empty(t, (&Channel{}).TokenRoutingProvider())
}
