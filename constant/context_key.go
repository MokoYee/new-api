package constant

type ContextKey string

const (
	ContextKeyTokenCountMeta  ContextKey = "token_count_meta"
	ContextKeyPromptTokens    ContextKey = "prompt_tokens"
	ContextKeyEstimatedTokens ContextKey = "estimated_tokens"

	ContextKeyOriginalModel    ContextKey = "original_model"
	ContextKeyRequestStartTime ContextKey = "request_start_time"

	/* token related keys */
	ContextKeyTokenUnlimited         ContextKey = "token_unlimited_quota"
	ContextKeyTokenKey               ContextKey = "token_key"
	ContextKeyTokenId                ContextKey = "token_id"
	ContextKeyTokenGroup             ContextKey = "token_group"
	ContextKeyTokenSpecificChannelId ContextKey = "specific_channel_id"
	ContextKeyOriginTasks            ContextKey = "origin_tasks"
	ContextKeyChannelConstraints     ContextKey = "channel_constraints"
	ContextKeyTokenModelLimitEnabled ContextKey = "token_model_limit_enabled"
	ContextKeyTokenModelLimit        ContextKey = "token_model_limit"
	ContextKeyTokenCrossGroupRetry   ContextKey = "token_cross_group_retry"
	ContextKeyTokenAutoGroups        ContextKey = "token_auto_groups"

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
	// ContextKeyProviderPlugin holds the jsplugin.PinnedPlugin whose relay
	// routes serve this request on a task plugin channel.
	ContextKeyProviderPlugin ContextKey = "provider_plugin"

	// ContextKeyPluginRouteFallback 指向公共插件分发器使用的请求级回退标记。
	// 原生插件路由声明了模型但没有匹配的插件渠道时设置该标记，
	// 让共享主路由继续执行正常的渠道分发。
	ContextKeyPluginRouteFallback        ContextKey = "plugin_route_fallback"
	// ContextKeyPluginRouteFallbackAllowed 标记当前插件入口是否存在主路由回退。
	// 插件专属前缀路径没有主路由回退，不能把插件错误交给普通中转。
	ContextKeyPluginRouteFallbackAllowed ContextKey = "plugin_route_fallback_allowed"

	// ContextKeyUpstreamRequestOrigin is the scheme and host of the last upstream
	// request, which differs from the base URL for absolute Advanced Custom routes
	// and for adaptors that build official endpoints themselves.
	ContextKeyUpstreamRequestOrigin ContextKey = "upstream_request_origin"

	// 制品访问日志保留真实回源结果，匿名响应仍使用统一错误信息。
	ContextKeyTaskArtifactUpstreamStatus ContextKey = "task_artifact_upstream_status"
	ContextKeyTaskArtifactErrorCode      ContextKey = "task_artifact_error_code"

	ContextKeyAutoGroup           ContextKey = "auto_group"
	ContextKeyAutoGroupIndex      ContextKey = "auto_group_index"
	ContextKeyAutoGroupRetryIndex ContextKey = "auto_group_retry_index"

	/* user related keys */
	ContextKeyUserId           ContextKey = "id"
	ContextKeyUserSetting      ContextKey = "user_setting"
	ContextKeyUserQuota        ContextKey = "user_quota"
	ContextKeyUserStatus       ContextKey = "user_status"
	ContextKeyUserEmail        ContextKey = "user_email"
	ContextKeyUserGroup        ContextKey = "user_group"
	ContextKeyUsingGroup       ContextKey = "group"
	ContextKeyUserName         ContextKey = "username"
	ContextKeyVideoMaterialRPM ContextKey = "video_material_rpm"

	ContextKeyLocalCountTokens ContextKey = "local_count_tokens"

	ContextKeySystemPromptOverride ContextKey = "system_prompt_override"
	ContextKeyUnifiedVideoMaterial ContextKey = "unified_video_material"
	ContextKeyVolcArkVideoMaterial ContextKey = "volc_ark_video_material"
	// ContextKeyVideoMaterialRequestRegion 保存客户端 AK/SK 中的 Region，
	// 仅用于本地渠道路由，禁止作为上游请求字段或请求头透传。
	ContextKeyVideoMaterialRequestRegion      ContextKey = "video_material_request_region"
	ContextKeyVideoMaterialIdempotencyLogInfo ContextKey = "video_material_idempotency_log_info"
	// ContextKeyVideoMaterialPendingAssetID 保存创建占位或本次查询的公开素材 ID，供失败日志关联。
	ContextKeyVideoMaterialPendingAssetID ContextKey = "video_material_pending_asset_id"

	// ContextKeyFileSourcesToCleanup stores file sources that need cleanup when request ends
	ContextKeyFileSourcesToCleanup ContextKey = "file_sources_to_cleanup"

	// ContextKeyAdminRejectReason stores an admin-only reject/block reason extracted from upstream responses.
	// It is not returned to end users, but can be persisted into consume/error logs for debugging.
	ContextKeyAdminRejectReason ContextKey = "admin_reject_reason"

	// ContextKeyLanguage stores the user's language preference for i18n
	ContextKeyLanguage             ContextKey = "language"
	ContextKeyIsStream             ContextKey = "is_stream"
	ContextKeyResponseStreamStatus ContextKey = "response_stream_status"
	// ContextKeyConsumeLog holds the *model.RecordConsumeLogParams of the
	// request's last consume log, which request plugin report hooks read.
	ContextKeyConsumeLog ContextKey = "consume_log"

	// ContextKeyAuditLogged marks that the current request has already recorded
	// a manage/operation audit log inside the handler. When set, the admin-audit
	// fallback in authHelper (finishAdminAudit) skips its record to avoid
	// duplicate entries.
	ContextKeyAuditLogged ContextKey = "audit_logged"

	// ContextKeyTokenAuditParams contains only the API token operation's safe metadata.
	ContextKeyTokenAuditParams ContextKey = "token_audit_params"
	// ContextKeyTokenAuditSucceeded disambiguates token responses that exceed the audit buffer.
	ContextKeyTokenAuditSucceeded ContextKey = "token_audit_succeeded"
)
