package operation_setting

import (
	"errors"
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
)

const (
	ClaudeResponseFormatGroupsOption  = "ClaudeResponseFormatGroups"
	DefaultClaudeResponseFormatGroups = "[]"
)

// Readers use a complete immutable snapshot, never a partially updated list.
var claudeResponseFormatGroups atomic.Pointer[map[string]struct{}]

func parseClaudeResponseFormatGroups(value string) (map[string]struct{}, error) {
	var groups []string
	if common.GetJsonType([]byte(value)) != "array" || common.UnmarshalJsonStr(value, &groups) != nil {
		return nil, errors.New("Claude response format groups must be a JSON array of group names")
	}
	configured := make(map[string]struct{}, len(groups))
	for _, group := range groups {
		if group == "" || group != strings.TrimSpace(group) || group == "auto" {
			return nil, errors.New("Claude response format groups must use exact routing group names, not empty names or auto")
		}
		configured[group] = struct{}{}
	}
	return configured, nil
}

func ValidateClaudeResponseFormatGroups(value string) error {
	_, err := parseClaudeResponseFormatGroups(value)
	return err
}

func SetClaudeResponseFormatGroups(value string) error {
	groups, err := parseClaudeResponseFormatGroups(value)
	if err != nil {
		return err
	}
	claudeResponseFormatGroups.Store(&groups)
	return nil
}

func ClaudeResponseFormatEnabledForGroup(group string) bool {
	configured := claudeResponseFormatGroups.Load()
	if configured == nil {
		return false
	}
	_, enabled := (*configured)[group]
	return enabled
}
