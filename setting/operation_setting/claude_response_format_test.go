package operation_setting

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeResponseFormatGroupSettingsReplaceOnlyOnValidInput(t *testing.T) {
	previous := claudeResponseFormatGroups.Load()
	t.Cleanup(func() { claudeResponseFormatGroups.Store(previous) })
	require.NoError(t, SetClaudeResponseFormatGroups(DefaultClaudeResponseFormatGroups))
	assert.False(t, ClaudeResponseFormatEnabledForGroup("lab"))
	require.NoError(t, SetClaudeResponseFormatGroups(`["lab","内部组"]`))
	assert.True(t, ClaudeResponseFormatEnabledForGroup("lab"))
	assert.True(t, ClaudeResponseFormatEnabledForGroup("内部组"))
	assert.False(t, ClaudeResponseFormatEnabledForGroup("Lab"))
	assert.False(t, ClaudeResponseFormatEnabledForGroup("auto"))
	for _, invalid := range []string{`null`, `{"lab":true}`, `[null]`, `[false]`, `["lab", ""]`, `[" lab"]`, `["auto"]`} {
		assert.Error(t, SetClaudeResponseFormatGroups(invalid))
		assert.True(t, ClaudeResponseFormatEnabledForGroup("lab"), "an invalid list must not take effect")
	}
	require.NoError(t, SetClaudeResponseFormatGroups(`["another"]`))
	assert.False(t, ClaudeResponseFormatEnabledForGroup("lab"))
	assert.True(t, ClaudeResponseFormatEnabledForGroup("another"))
}
