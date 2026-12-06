package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

func buildMaskedTokenResponse(token *model.Token) *model.Token {
	if token == nil {
		return nil
	}
	maskedToken := *token
	maskedToken.Key = token.GetMaskedKey()
	maskedToken.RequestCompatibilityEnabled = common.GetPointer(token.IsRequestCompatibilityEnabled())
	return &maskedToken
}

func buildMaskedTokenResponses(tokens []*model.Token) []*model.Token {
	maskedTokens := make([]*model.Token, 0, len(tokens))
	for _, token := range tokens {
		maskedTokens = append(maskedTokens, buildMaskedTokenResponse(token))
	}
	return maskedTokens
}

func GetAllTokens(c *gin.Context) {
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	tokens, err := model.GetAllUserTokens(userId, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	total, _ := model.CountUserTokens(userId)
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func SearchTokens(c *gin.Context) {
	userId := c.GetInt("id")
	keyword := c.Query("keyword")
	token := c.Query("token")

	pageInfo := common.GetPageQuery(c)

	tokens, total, err := model.SearchUserTokens(userId, keyword, token, pageInfo.GetStartIdx(), pageInfo.GetPageSize())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(buildMaskedTokenResponses(tokens))
	common.ApiSuccess(c, pageInfo)
}

func GetToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, buildMaskedTokenResponse(token))
}

func GetTokenKey(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	token, err := model.GetTokenByIds(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"key": token.GetFullKey(),
	})
}

func GetTokenStatus(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	token, err := model.GetTokenByIds(tokenId, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}
	c.JSON(http.StatusOK, gin.H{
		"object":          "credit_summary",
		"total_granted":   token.RemainQuota,
		"total_used":      0, // not supported currently
		"total_available": token.RemainQuota,
		"expires_at":      expiredAt * 1000,
	})
}

func GetTokenUsage(c *gin.Context) {
	authHeader := c.GetHeader("Authorization")
	if authHeader == "" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "No Authorization header",
		})
		return
	}

	parts := strings.Split(authHeader, " ")
	if len(parts) != 2 || strings.ToLower(parts[0]) != "bearer" {
		c.JSON(http.StatusUnauthorized, gin.H{
			"success": false,
			"message": "Invalid Bearer token",
		})
		return
	}
	tokenKey := parts[1]

	token, err := model.GetTokenByKey(strings.TrimPrefix(tokenKey, "sk-"), false)
	if err != nil {
		common.SysError("failed to get token by key: " + err.Error())
		common.ApiErrorI18n(c, i18n.MsgTokenGetInfoFailed)
		return
	}

	expiredAt := token.ExpiredTime
	if expiredAt == -1 {
		expiredAt = 0
	}

	c.JSON(http.StatusOK, gin.H{
		"code":    true,
		"message": "ok",
		"data": gin.H{
			"object":               "token_usage",
			"name":                 token.Name,
			"total_granted":        token.RemainQuota + token.UsedQuota,
			"total_used":           token.UsedQuota,
			"total_available":      token.RemainQuota,
			"unlimited_quota":      token.UnlimitedQuota,
			"model_limits":         token.GetModelLimitsMap(),
			"model_limits_enabled": token.ModelLimitsEnabled,
			"expires_at":           expiredAt,
		},
	})
}

type tokenQuotaEdit struct {
	RemainQuota            *int  `json:"remain_quota"`
	UnlimitedQuota         *bool `json:"unlimited_quota"`
	ExpectedRemainQuota    *int  `json:"expected_remain_quota"`
	ExpectedUnlimitedQuota *bool `json:"expected_unlimited_quota"`
}

type tokenMutationRequest struct {
	model.Token
	UpstreamTimeout  *int            `json:"upstream_timeout"`
	FirstByteTimeout *int            `json:"first_byte_timeout"`
	FirstBytePresent bool            `json:"-"`
	Routing          *string         `json:"routing"`
	QuotaUpdate      *tokenQuotaEdit `json:"quota_update"`
	fields           map[string]json.RawMessage
}

func (r *tokenMutationRequest) UnmarshalJSON(data []byte) error {
	type alias tokenMutationRequest
	var decoded alias
	if err := common.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*r = tokenMutationRequest(decoded)
	if err := common.Unmarshal(data, &r.fields); err != nil {
		return err
	}
	_, r.FirstBytePresent = r.fields["first_byte_timeout"]
	return nil
}

func normalizeTokenRouting(raw string, userID int) (string, error) {
	route, err := model.ParseTokenRouting(raw)
	if err != nil || route == nil {
		return "", err
	}
	userGroup, err := model.GetUserGroup(userID, false)
	if err != nil {
		return "", err
	}
	if len(route.Groups) > 0 && len(service.TokenRoutingGroups(userGroup, route.Groups)) != len(route.Groups) {
		return "", fmt.Errorf("路由包含无权使用或已停用的分组")
	}
	if len(route.ExcludedGroups) > 0 && len(service.TokenRoutingGroups(userGroup, route.ExcludedGroups)) != len(route.ExcludedGroups) {
		return "", fmt.Errorf("路由包含无权使用或已停用的排除分组")
	}
	allowedGroups := service.ResolveTokenRoutingGroups(userGroup, route)
	if len(allowedGroups) == 0 {
		return "", fmt.Errorf("至少保留一个可用路由分组")
	}
	if len(route.Providers) > 0 {
		publishedProviders, err := model.PublishedTokenRoutingProviders(allowedGroups)
		if err != nil {
			return "", err
		}
		for _, provider := range route.Providers {
			if !slices.Contains(publishedProviders, provider) {
				return "", fmt.Errorf("路由包含所选分组中不可用的指定提供商")
			}
		}
	}
	encoded, err := common.Marshal(route)
	return string(encoded), err
}

func parseRoutingGroupQuery(values ...[]string) []string {
	var groups []string
	seen := make(map[string]bool)
	for _, list := range values {
		for _, raw := range list {
			for _, part := range strings.Split(raw, ",") {
				group := strings.TrimSpace(part)
				if group != "" && !seen[group] {
					seen[group] = true
					groups = append(groups, group)
				}
			}
		}
	}
	return groups
}

func GetTokenRoutingProviders(c *gin.Context) {
	userGroup, err := model.GetUserGroup(c.GetInt("id"), false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	query := c.Request.URL.Query()
	route := model.TokenRouting{Mode: model.TokenRouteModeAuto, Groups: parseRoutingGroupQuery(query["groups"], query["group"])}
	if len(route.Groups) == 0 && (query.Has("groups") || query.Has("group")) {
		// Keep the legacy behavior of an explicitly empty filter.
		common.ApiSuccess(c, []string{})
		return
	}
	if query.Get("scope") == "auto" {
		route.ExcludedGroups = parseRoutingGroupQuery(query["excluded_groups"])
	}
	providers, err := model.PublishedTokenRoutingProviders(service.ResolveTokenRoutingGroups(userGroup, &route))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, providers)
}

func AddToken(c *gin.Context) {
	request := tokenMutationRequest{}
	err := c.ShouldBindJSON(&request)
	token := request.Token
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if request.Routing != nil {
		token.Routing, err = normalizeTokenRouting(*request.Routing, c.GetInt("id"))
		if err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if len(token.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	if request.UpstreamTimeout == nil {
		token.UpstreamTimeout = model.DefaultTokenUpstreamTimeout
	} else {
		token.UpstreamTimeout = *request.UpstreamTimeout
	}
	if request.FirstBytePresent {
		if request.FirstByteTimeout != nil {
			if err := model.ValidateTokenFirstByteTimeout(*request.FirstByteTimeout); err != nil {
				common.ApiError(c, err)
				return
			}
		}
		token.FirstByteTimeout = request.FirstByteTimeout
	}
	if err := model.ValidateTokenUpstreamTimeout(token.UpstreamTimeout); err != nil {
		common.ApiError(c, err)
		return
	}
	if token.NonStreamUpstreamTimeout == nil {
		// Older API clients only know upstream_timeout. Mirroring it on create
		// preserves their historical non-stream behavior while new clients send
		// the dedicated field explicitly.
		fallback := model.DefaultTokenNonStreamUpstreamTimeout
		if request.UpstreamTimeout != nil {
			fallback = *request.UpstreamTimeout
		}
		token.NonStreamUpstreamTimeout = common.GetPointer(fallback)
	}
	if err := model.ValidateTokenUpstreamTimeout(*token.NonStreamUpstreamTimeout); err != nil {
		common.ApiError(c, err)
		return
	}
	// 非无限额度时，检查额度值是否超出有效范围
	if !token.UnlimitedQuota {
		if token.RemainQuota < 0 {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaNegative)
			return
		}
		maxQuotaValue := int((1000000000 * common.QuotaPerUnit))
		if token.RemainQuota > maxQuotaValue {
			common.ApiErrorI18n(c, i18n.MsgTokenQuotaExceedMax, map[string]any{"Max": maxQuotaValue})
			return
		}
	}
	// 检查用户令牌数量是否已达上限
	maxTokens := operation_setting.GetMaxUserTokens()
	count, err := model.CountUserTokens(c.GetInt("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if int(count) >= maxTokens {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": fmt.Sprintf("已达到最大令牌数量限制 (%d)", maxTokens),
		})
		return
	}
	key, err := common.GenerateKey()
	if err != nil {
		common.ApiErrorI18n(c, i18n.MsgTokenGenerateFailed)
		common.SysLog("failed to generate token key: " + err.Error())
		return
	}
	cleanToken := model.Token{
		UserId:                      c.GetInt("id"),
		Name:                        token.Name,
		Key:                         key,
		CreatedTime:                 common.GetTimestamp(),
		AccessedTime:                common.GetTimestamp(),
		ExpiredTime:                 token.ExpiredTime,
		RemainQuota:                 token.RemainQuota,
		UnlimitedQuota:              token.UnlimitedQuota,
		ModelLimitsEnabled:          token.ModelLimitsEnabled,
		ModelLimits:                 token.ModelLimits,
		AllowIps:                    token.AllowIps,
		Group:                       token.Group,
		CrossGroupRetry:             token.CrossGroupRetry,
		UpstreamTimeout:             token.UpstreamTimeout,
		FirstByteTimeout:            token.FirstByteTimeout,
		NonStreamUpstreamTimeout:    token.NonStreamUpstreamTimeout,
		RequestCompatibilityEnabled: common.GetPointer(token.IsRequestCompatibilityEnabled()),
		Routing:                     token.Routing,
	}
	if request.UpstreamTimeout != nil && *request.UpstreamTimeout == 0 {
		err = cleanToken.InsertWithExplicitUnlimitedTimeout()
	} else {
		err = cleanToken.Insert()
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func DeleteToken(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	userId := c.GetInt("id")
	err := model.DeleteTokenById(id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
	})
}

func UpdateToken(c *gin.Context) {
	userId := c.GetInt("id")
	statusOnly := c.Query("status_only")
	request := tokenMutationRequest{}
	err := c.ShouldBindJSON(&request)
	token := request.Token
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(token.Name) > 50 {
		common.ApiErrorI18n(c, i18n.MsgTokenNameTooLong)
		return
	}
	if request.UpstreamTimeout != nil {
		token.UpstreamTimeout = *request.UpstreamTimeout
		if err := model.ValidateTokenUpstreamTimeout(token.UpstreamTimeout); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if token.NonStreamUpstreamTimeout != nil {
		if err := model.ValidateTokenUpstreamTimeout(*token.NonStreamUpstreamTimeout); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if request.FirstBytePresent && request.FirstByteTimeout != nil {
		if err := model.ValidateTokenFirstByteTimeout(*request.FirstByteTimeout); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	cleanToken, err := model.GetTokenByIds(token.Id, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if statusOnly != "" {
		if token.Status == common.TokenStatusEnabled {
			if cleanToken.Status == common.TokenStatusExpired && cleanToken.ExpiredTime <= common.GetTimestamp() && cleanToken.ExpiredTime != -1 {
				common.ApiErrorI18n(c, i18n.MsgTokenExpiredCannotEnable)
				return
			}
			if cleanToken.Status == common.TokenStatusExhausted && cleanToken.RemainQuota <= 0 && !cleanToken.UnlimitedQuota {
				common.ApiErrorI18n(c, i18n.MsgTokenExhaustedCannotEable)
				return
			}
		}
		cleanToken.Status = token.Status
		err = cleanToken.UpdateStatus()
	} else {
		fields := make(map[string]any)
		for key, value := range map[string]any{
			"name": token.Name, "expired_time": token.ExpiredTime,
			"model_limits_enabled": token.ModelLimitsEnabled, "model_limits": token.ModelLimits,
			"allow_ips": token.AllowIps, "group": token.Group, "cross_group_retry": token.CrossGroupRetry,
		} {
			if _, supplied := request.fields[key]; supplied {
				fields[key] = value
			}
		}
		if request.Routing != nil {
			routing, err := normalizeTokenRouting(*request.Routing, userId)
			if err != nil {
				common.ApiError(c, err)
				return
			}
			fields["routing"] = routing
		}
		if token.RequestCompatibilityEnabled != nil {
			fields["request_compatibility_enabled"] = *token.RequestCompatibilityEnabled
		}
		if request.UpstreamTimeout != nil {
			fields["upstream_timeout"] = token.UpstreamTimeout
		}
		if request.FirstBytePresent {
			fields["first_byte_timeout"] = request.FirstByteTimeout
		}
		if token.NonStreamUpstreamTimeout != nil {
			fields["non_stream_upstream_timeout"] = *token.NonStreamUpstreamTimeout
		}
		var expected *model.TokenQuotaSnapshot
		var remain *int
		var unlimited *bool
		if edit := request.QuotaUpdate; edit != nil {
			if edit.ExpectedRemainQuota == nil || edit.ExpectedUnlimitedQuota == nil || (edit.RemainQuota == nil && edit.UnlimitedQuota == nil) {
				common.ApiErrorMsg(c, "修改 API Key 额度时，请提供修改前的额度和额度模式")
				return
			}
			expected = &model.TokenQuotaSnapshot{RemainQuota: *edit.ExpectedRemainQuota, UnlimitedQuota: *edit.ExpectedUnlimitedQuota}
			remain, unlimited = edit.RemainQuota, edit.UnlimitedQuota
			if unlimited != nil && !*unlimited && expected.UnlimitedQuota && remain == nil {
				common.ApiErrorMsg(c, "切换到有限额度时，请填写剩余额度")
				return
			}
		} else if _, includesRouting := request.fields["routing"]; !includesRouting && len(fields) == 0 {
			// An old full editor always echoed its quota snapshot, even if
			// the user only touched another setting. Only quota-only legacy
			// calls can use these fields without an explicit snapshot.
			if raw, supplied := request.fields["remain_quota"]; supplied && string(raw) != "null" {
				remain = &token.RemainQuota
			}
			if raw, supplied := request.fields["unlimited_quota"]; supplied && string(raw) != "null" {
				unlimited = &token.UnlimitedQuota
			}
		}
		unlimitedMode := cleanToken.UnlimitedQuota
		if expected != nil {
			unlimitedMode = expected.UnlimitedQuota
		}
		if unlimited != nil {
			unlimitedMode = *unlimited
		}
		if remain != nil && !unlimitedMode {
			if *remain < 0 {
				common.ApiErrorI18n(c, i18n.MsgTokenQuotaNegative)
				return
			}
			maxQuotaValue := int(1000000000 * common.QuotaPerUnit)
			if *remain > maxQuotaValue {
				common.ApiErrorI18n(c, i18n.MsgTokenQuotaExceedMax, map[string]any{"Max": maxQuotaValue})
				return
			}
		}
		if remain != nil && (expected == nil || *remain != expected.RemainQuota) {
			fields["remain_quota"] = *remain
		}
		if unlimited != nil && (expected == nil || *unlimited != expected.UnlimitedQuota) {
			fields["unlimited_quota"] = *unlimited
		}
		if _, writesRemain := fields["remain_quota"]; !writesRemain {
			if _, writesMode := fields["unlimited_quota"]; !writesMode {
				expected = nil
			}
		}
		err = cleanToken.UpdateSettings(fields, expected)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    buildMaskedTokenResponse(cleanToken),
	})
}

type TokenBatch struct {
	Ids []int `json:"ids"`
}

func DeleteTokenBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil || len(tokenBatch.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	userId := c.GetInt("id")
	count, err := model.BatchDeleteTokens(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    count,
	})
}

func GetTokenKeysBatch(c *gin.Context) {
	tokenBatch := TokenBatch{}
	if err := c.ShouldBindJSON(&tokenBatch); err != nil || len(tokenBatch.Ids) == 0 {
		common.ApiErrorI18n(c, i18n.MsgInvalidParams)
		return
	}
	if len(tokenBatch.Ids) > 100 {
		common.ApiErrorI18n(c, i18n.MsgBatchTooMany, map[string]any{"Max": 100})
		return
	}
	userId := c.GetInt("id")
	tokens, err := model.GetTokenKeysByIds(tokenBatch.Ids, userId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	keysMap := make(map[int]string)
	for _, t := range tokens {
		keysMap[t.Id] = t.GetFullKey()
	}
	common.ApiSuccess(c, gin.H{"keys": keysMap})
}
