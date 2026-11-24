package constant

type ContextKey string

const (
	ContextKeyTokenCountMeta  ContextKey = "token_count_meta"
	ContextKeyPromptTokens    ContextKey = "prompt_tokens"
	ContextKeyEstimatedTokens ContextKey = "estimated_tokens"

	ContextKeyOriginalModel    ContextKey = "original_model"
	ContextKeyRequestStartTime ContextKey = "request_start_time"

	/* token related keys */
	ContextKeyTokenUnlimited                   ContextKey = "token_unlimited_quota"
	ContextKeyTokenKey                         ContextKey = "token_key"
	ContextKeyTokenId                          ContextKey = "token_id"
	ContextKeyTokenGroup                       ContextKey = "token_group"
	ContextKeyTokenSpecificChannelId           ContextKey = "specific_channel_id"
	ContextKeyTokenModelLimitEnabled           ContextKey = "token_model_limit_enabled"
	ContextKeyTokenModelLimit                  ContextKey = "token_model_limit"
	ContextKeyTokenCrossGroupRetry             ContextKey = "token_cross_group_retry"
	ContextKeyTokenUpstreamTimeout             ContextKey = "token_upstream_timeout"
	ContextKeyTokenNonStreamUpstreamTimeout    ContextKey = "token_non_stream_upstream_timeout"
	ContextKeyTokenRequestCompatibilityEnabled ContextKey = "token_request_compatibility_enabled"
	ContextKeyUpstreamCancel                   ContextKey = "upstream_cancel"
	ContextKeyStreamHedgeWinner                ContextKey = "stream_hedge_winner"

	/* channel related keys */
	ContextKeyChannelId                ContextKey = "channel_id"
	ContextKeyChannelName              ContextKey = "channel_name"
	ContextKeyChannelCreateTime        ContextKey = "channel_create_time"
	ContextKeyChannelBaseUrl           ContextKey = "base_url"
	ContextKeyChannelType              ContextKey = "channel_type"
	ContextKeyChannelSetting           ContextKey = "channel_setting"
	ContextKeyChannelOtherSetting      ContextKey = "channel_other_setting"
	ContextKeyChannelParamOverride     ContextKey = "param_override"
	ContextKeyChannelHeaderOverride    ContextKey = "header_override"
	ContextKeyChannelOrganization      ContextKey = "channel_organization"
	ContextKeyChannelAutoBan           ContextKey = "auto_ban"
	ContextKeyChannelModelMapping      ContextKey = "model_mapping"
	ContextKeyChannelStatusCodeMapping ContextKey = "status_code_mapping"
	ContextKeyChannelIsMultiKey        ContextKey = "channel_is_multi_key"
	ContextKeyChannelMultiKeyIndex     ContextKey = "channel_multi_key_index"
	ContextKeyChannelKey               ContextKey = "channel_key"

	// A specific channel request bypasses normal routing. This records the
	// request's concrete group only when the chosen channel belongs to it.
	ContextKeySpecificChannelRoutingGroup ContextKey = "specific_channel_routing_group"

	ContextKeyAutoGroup           ContextKey = "auto_group"
	ContextKeyAutoGroupIndex      ContextKey = "auto_group_index"
	ContextKeyAutoGroupRetryIndex ContextKey = "auto_group_retry_index"
	ContextKeyAutoGroupVisited    ContextKey = "auto_group_visited"
	ContextKeyFailedChannels      ContextKey = "failed_channels"

	/* user related keys */
	ContextKeyUserId      ContextKey = "id"
	ContextKeyUserSetting ContextKey = "user_setting"
	ContextKeyUserQuota   ContextKey = "user_quota"
	ContextKeyUserStatus  ContextKey = "user_status"
	ContextKeyUserEmail   ContextKey = "user_email"
	ContextKeyUserGroup   ContextKey = "user_group"
	ContextKeyUsingGroup  ContextKey = "group"
	ContextKeyUserName    ContextKey = "username"

	ContextKeyLocalCountTokens ContextKey = "local_count_tokens"

	ContextKeySystemPromptOverride ContextKey = "system_prompt_override"

	// ContextKeyFileSourcesToCleanup stores file sources that need cleanup when request ends
	ContextKeyFileSourcesToCleanup ContextKey = "file_sources_to_cleanup"

	// ContextKeyAdminRejectReason stores an admin-only reject/block reason extracted from upstream responses.
	// It is not returned to end users, but can be persisted into consume/error logs for debugging.
	ContextKeyAdminRejectReason ContextKey = "admin_reject_reason"

	// ContextKeyLanguage stores the user's language preference for i18n
	ContextKeyLanguage ContextKey = "language"
	ContextKeyIsStream ContextKey = "is_stream"

	// ContextKeyZeroReplyAutoRefunded marks that the current request has already
	// been refunded by the qiqi zero-reply auto refund feature. A request may
	// reach a post-consume settle path more than once in theory (retry loops /
	// multiple settle exits), so this flag guarantees at most one refund per
	// client request.
	ContextKeyZeroReplyAutoRefunded ContextKey = "qiqi_zero_reply_auto_refunded"

	// ContextKeyAuditLogged marks that the current request has already recorded
	// a manage/operation audit log inside the handler. When set, the admin-audit
	// fallback in authHelper (finishAdminAudit) skips its record to avoid
	// duplicate entries.
	ContextKeyAuditLogged ContextKey = "audit_logged"
)
