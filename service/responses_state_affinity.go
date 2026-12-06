package service

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func responsesAffinityModel(model, path string) string {
	model = strings.TrimSpace(model)
	if strings.HasSuffix(path, "/responses/compact") {
		return strings.TrimSuffix(model, ratio_setting.CompactModelSuffix)
	}
	return model
}

func matchesResponsesStateRule(rule operation_setting.ChannelAffinityRule, model, path, agent string) bool {
	return shouldUseResponsesStateAffinityFallback(rule, path) &&
		(matchAnyRegexCached(rule.ModelRegex, model) || matchAnyRegexCached(rule.ModelRegex, responsesAffinityModel(model, path))) &&
		(len(rule.PathRegex) == 0 || matchAnyRegexCached(rule.PathRegex, path)) &&
		(len(rule.UserAgentInclude) == 0 || matchAnyIncludeFold(rule.UserAgentInclude, agent))
}

// The account and public model own the binding, not a Key or billing group.
// The caller still has to check the origin against the current Key's scope.
func responsesStateAffinityKey(rule operation_setting.ChannelAffinityRule, userID int, model, value string) string {
	return fmt.Sprintf("%s:state:%d:%x", rule.Name, userID, sha256.Sum256([]byte(model+"\x00"+value)))
}

func responsesAffinityTTL(setting *operation_setting.ChannelAffinitySetting, rule operation_setting.ChannelAffinityRule) int {
	if rule.TTLSeconds > 0 {
		return rule.TTLSeconds
	}
	if setting.DefaultTTLSeconds > 0 {
		return setting.DefaultTTLSeconds
	}
	return 3600
}

// A custom Key may only forward a stateful request if all its references agree.
func extractRoutedResponsesStateReferences(c *gin.Context) ([]string, string) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, ""
	}
	body, err := storage.Bytes()
	if err != nil || len(body) == 0 {
		return nil, ""
	}
	var values []string
	var firstPath string
	add := func(value, path string) {
		if value != "" {
			if firstPath == "" {
				firstPath = path
			}
			values = append(values, value)
		}
	}
	add(gjsonScalarString(gjson.GetBytes(body, "previous_response_id")), "previous_response_id")
	add(extractResponsesConversationAffinityValue(body), "conversation")
	input := gjson.GetBytes(body, "input")
	items := input.Array()
	if input.IsObject() {
		items = []gjson.Result{input}
	}
	for _, item := range items {
		itemType := item.Get("type")
		isReference := strings.EqualFold(strings.TrimSpace(itemType.String()), "item_reference")
		if itemType.Type == gjson.Null && item.IsObject() {
			// The reference discriminator is optional for an item containing only an ID.
			isReference = true
			item.ForEach(func(key, _ gjson.Result) bool {
				isReference = key.String() == "id" || key.String() == "type"
				return isReference
			})
		}
		if isReference {
			add(gjsonScalarString(item.Get("id")), "input.item_reference.id")
		}
	}
	return normalizeChannelAffinityValues(values), firstPath
}

func preferredTokenResponsesStateChannel(c *gin.Context, setting *operation_setting.ChannelAffinitySetting, model, usingGroup, path, agent string) (int, bool) {
	for _, rule := range setting.Rules {
		if !matchesResponsesStateRule(rule, model, path, agent) {
			continue
		}
		values, sourcePath := extractRoutedResponsesStateReferences(c)
		if len(values) == 0 {
			return 0, false
		}
		userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
		logicalModel := responsesAffinityModel(model, path)
		key := responsesStateAffinityKey(rule, userID, logicalModel, values[0])
		cache := getResponsesStateAffinityCache()
		setChannelAffinityContext(c, channelAffinityMeta{
			CacheKey: cache.FullKey(key), TTLSeconds: responsesAffinityTTL(setting, rule), RuleName: rule.Name,
			SkipRetry: true, ParamTemplate: cloneStringAnyMap(rule.ParamOverrideTemplate),
			KeySourceType: channelAffinityKeySourceResponsesState, KeySourcePath: sourcePath,
			KeyHint: buildChannelAffinityKeyHint(values[0]), KeyFingerprint: affinityFingerprint(values[0]),
			UsingGroup: usingGroup, ModelName: model, RequestPath: path,
		})
		c.Set(ginKeyResponsesStateUnresolved, true)
		if userID <= 0 || logicalModel == "" {
			return 0, false
		}
		var origin int
		for _, value := range values {
			if rule.ValueRegex != "" && !matchAnyRegexCached([]string{rule.ValueRegex}, value) {
				return 0, false
			}
			id, found, err := cache.Get(responsesStateAffinityKey(rule, userID, logicalModel, value))
			if err != nil {
				common.SysError(fmt.Sprintf("responses origin lookup failed: %v", err))
				return 0, false
			}
			if !found || id <= 0 || (origin != 0 && origin != id) {
				return 0, false
			}
			origin = id
		}
		c.Set(ginKeyResponsesStateUnresolved, false)
		return origin, true
	}
	return 0, false
}

// Call only for state returned by the successful upstream, never with a request hint.
func RecordTrustedResponsesStateChannelAffinity(c *gin.Context, channelID int, model string, aliases []string) {
	if c == nil || c.Request == nil || c.Request.URL == nil || channelID <= 0 || len(aliases) == 0 || !operation_setting.IsAzureResponsesResourceAffinityEnabled() {
		return
	}
	setting := operation_setting.GetChannelAffinitySetting()
	userID := common.GetContextKeyInt(c, constant.ContextKeyUserId)
	if setting == nil || !setting.Enabled || userID <= 0 {
		return
	}
	path := c.Request.URL.Path
	if original := common.GetContextKeyString(c, constant.ContextKeyOriginalModel); original != "" {
		model = original
	}
	logicalModel := responsesAffinityModel(model, path)
	if logicalModel == "" {
		return
	}
	aliases = normalizeChannelAffinityValues(aliases)
	for _, rule := range setting.Rules {
		if !matchesResponsesStateRule(rule, model, path, c.Request.UserAgent()) {
			continue
		}
		cache := getResponsesStateAffinityCache()
		ttl := time.Duration(responsesAffinityTTL(setting, rule)) * time.Second
		for _, alias := range aliases {
			if rule.ValueRegex != "" && !matchAnyRegexCached([]string{rule.ValueRegex}, alias) {
				continue
			}
			// A non-positive entry is unresolved, never a usable channel. Keep
			// that marker until expiry rather than guessing from the first writer.
			const conflictedOrigin = -1
			if err := cache.RecordUniqueWithTTL(responsesStateAffinityKey(rule, userID, logicalModel, alias), channelID, conflictedOrigin, ttl); err != nil {
				common.SysError(fmt.Sprintf("responses origin write failed: %v", err))
				return
			}
		}
	}
}

func responsesConversationID(raw json.RawMessage) string {
	var conversation struct {
		ID string `json:"id"`
	}
	if len(raw) != 0 && common.Unmarshal(raw, &conversation) == nil {
		return conversation.ID
	}
	return ""
}

func CollectTrustedOpenAIResponsesAffinityAliases(resp *dto.OpenAIResponsesResponse) []string {
	if resp == nil {
		return nil
	}
	return append(CollectOpenAIResponsesAffinityAliases(resp), responsesConversationID(resp.Conversation))
}

func IsCompletedResponsesState(resp *dto.OpenAIResponsesResponse) bool {
	if resp == nil || resp.Error != nil {
		return false
	}
	// Compatible providers can omit status on an otherwise successful response.
	var status string
	if len(resp.Status) != 0 && common.Unmarshal(resp.Status, &status) != nil {
		return false
	}
	return status == "" || status == "completed" || status == "incomplete"
}

func CollectTrustedResponsesCompactionAffinityAliases(c *gin.Context, resp *dto.OpenAIResponsesCompactionResponse) []string {
	if resp == nil || resp.Error != nil {
		return nil
	}
	aliases := []string{resp.ID, responsesConversationID(resp.Conversation)}
	// Compact can return the caller's input verbatim. Do not bind those items as newly generated state.
	storage, err := common.GetBodyStorage(c)
	if err == nil {
		if body, err := storage.Bytes(); err == nil {
			inputIDs := make(map[string]struct{})
			for _, item := range gjson.GetBytes(body, "input").Array() {
				if id := strings.TrimSpace(item.Get("id").String()); id != "" {
					inputIDs[id] = struct{}{}
				}
			}
			for _, id := range collectResponsesOutputRawAffinityAliases(resp.Output) {
				if _, echoed := inputIDs[strings.TrimSpace(id)]; !echoed {
					aliases = append(aliases, id)
				}
			}
		}
	}
	return aliases
}
