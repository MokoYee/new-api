package controller

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaychannel "github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type videoAssetRewrite struct {
	Asset              *model.VideoAsset
	TaskTransferNeeded bool
}

func resolveVideoAssetsForTask(c *gin.Context, info *relaycommon.RelayInfo) *dto.TaskError {
	if c.Request.Method != http.MethodPost || !strings.HasPrefix(c.Request.Header.Get("Content-Type"), "application/json") {
		return nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "read_request_body_failed", http.StatusBadRequest)
	}
	body, err := storage.Bytes()
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "read_request_body_failed", http.StatusBadRequest)
	}

	var payload any
	if err := common.Unmarshal(body, &payload); err != nil {
		resetVideoAssetRequestBody(c, storage)
		return nil
	}
	prepareSeedanceTaskRequestAssetIDs(c, body, payload)

	officialVideoTask := relayconstant.IsOfficialVideoTaskCollectionPath(c.Request.URL.Path)
	strictAssetMapping := officialVideoTask
	if !strictAssetMapping {
		strictAssetMapping, err = requireVVDanceAssetMapping(c, info.OriginModelName)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusInternalServerError)
		}
	}
	rewrites := make([]videoAssetRewrite, 0)
	publicAssetIDs := make(map[string]struct{})
	publicAssetParams := make(map[string]string)
	if err := rewriteVideoAssetValueForTaskWithPublicAssetsAndParams(c.GetInt("id"), c.GetInt("token_id"), strictAssetMapping, officialVideoTask, &payload, &rewrites, publicAssetIDs, publicAssetParams); err != nil {
		return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
	}
	c.Set("video_asset_params", publicAssetParams)
	if len(rewrites) == 0 && len(publicAssetIDs) == 0 {
		resetVideoAssetRequestBody(c, storage)
		return nil
	}
	publicAssetIDList := make([]string, 0, len(publicAssetIDs))
	for assetID := range publicAssetIDs {
		publicAssetIDList = append(publicAssetIDList, assetID)
	}
	if officialVideoTask {
		if _, ok := relay.GetTaskAdaptor(relay.GetTaskPlatform(c)).(relaychannel.VideoAssetURLResolver); ok {
			return resolveVideoAssetURLsForTask(c, info, body, rewrites, publicAssetIDList)
		}
	}
	if len(rewrites) == 0 {
		channel, _, allowedGroup, selectionErr := service.SelectUnifiedVideoTaskChannel(c, info.OriginModelName, false)
		if selectionErr != nil {
			return service.TaskErrorWrapperLocal(selectionErr, selectionErr.Code, selectionErr.StatusCode)
		}
		if !service.TokenCanUseModel(c, info.OriginModelName) {
			return service.TaskErrorWrapperLocal(fmt.Errorf("token is not allowed to use model %s", info.OriginModelName), "model_forbidden", http.StatusForbidden)
		}
		if validationErr := service.ValidateSeedancePublicAssetsForTaskWithParams(c.Request.Context(), channel, publicAssetIDList, publicAssetParams, c.GetString(common.RequestIdKey)); validationErr != nil {
			return service.TaskErrorWrapperLocal(validationErr, validationErr.Code, validationErr.StatusCode)
		}
		if info.TaskRelayInfo == nil {
			info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
		}
		info.TaskRelayInfo.VideoAssetRepairOriginalBody = nil
		info.TaskRelayInfo.VideoAssetRepairBindings = nil
		info.TaskRelayInfo.VideoAssetRepairCachedBindings = nil
		info.TaskRelayInfo.VideoAssetRepairTargetChannel = 0
		info.TaskRelayInfo.VideoAssetRepairTargetProvider = ""
		resetVideoAssetRequestBody(c, storage)
		return lockUnifiedVideoTaskChannel(c, info, channel, allowedGroup)
	}
	prepareSeedanceTaskRequestSnapshot(c, body, rewrites)
	appendSeedanceTaskRequestPublicAssetIDs(c, publicAssetIDList)
	crossTokenTransferSources := collectTaskTransferSources(rewrites)
	requiresTaskTransfer := len(crossTokenTransferSources) > 0
	repairBindings := make(map[string]string)
	for _, rewrite := range rewrites {
		status := strings.TrimSpace(rewrite.Asset.Status)
		if officialVideoTask && service.IsUnifiedVideoMaterialProvider(rewrite.Asset.Provider) {
			// 主记录是上一次使用的渠道状态；当前目标库是否就绪必须在选路后判断。
			// WARNING: 不能先查询旧渠道，也不能让旧库 pending/failed 阻断新库的有效绑定。
			switch status {
			case model.VideoAssetStatusCompleted, model.VideoAssetBindingStatusPending, model.VideoAssetBindingStatusFailed:
				continue
			case model.VideoAssetStatusStale:
				// VVDance 容量回收会把本地映射直接标记为 stale，需要在本次任务前同步修复。
				// 其它统一适配器继续沿用目标绑定和提交失败后的延迟修复语义。
				if rewrite.Asset.Provider != model.VideoAssetProviderVVDance {
					continue
				}
			}
		}
		if !strings.EqualFold(status, model.VideoAssetStatusCompleted) {
			if officialVideoTask &&
				(strings.EqualFold(status, model.VideoAssetStatusRepairFailed) || strings.EqualFold(status, model.VideoAssetStatusRepairUnknown)) {
				return service.TaskErrorWrapperLocal(fmt.Errorf("asset must be uploaded again"), "asset_reupload_required", http.StatusConflict)
			}
			if strings.EqualFold(status, model.VideoAssetStatusStale) {
				if shouldRepairStaleVideoAsset(officialVideoTask, rewrite.Asset.Provider) {
					repairBindings[rewrite.Asset.PublicAssetID] = rewrite.Asset.UpstreamAssetID
					continue
				}
				// Turbo 专属兼容接口保留既有延迟确认语义；统一接口一律进入注册表驱动的修复编排。
				if rewrite.Asset.Provider == model.VideoAssetProviderTurboVideo {
					continue
				}
			}
			if officialVideoTask &&
				strings.EqualFold(status, model.VideoAssetStatusRepairing) &&
				(rewrite.Asset.TokenID == c.GetInt("token_id") || rewrite.Asset.RepairLeaseUntil <= common.GetTimestamp()) {
				// 有效写租约仍允许查询已保存候选，不能在素材准备入口直接拒绝本次任务。
				// 主记录修复保持当前 Token 隔离，不借此接管其它 Token 正在执行的写入。
				repairBindings[rewrite.Asset.PublicAssetID] = rewrite.Asset.UpstreamAssetID
				continue
			}
			return service.TaskErrorWrapperLocal(fmt.Errorf("asset %s is not completed", rewrite.Asset.PublicAssetID), "asset_not_ready", http.StatusTooManyRequests)
		}
	}

	sourceChannelID := rewrites[0].Asset.ChannelID
	sourceProvider := rewrites[0].Asset.Provider
	sameSourceBinding := true
	for _, rewrite := range rewrites[1:] {
		if rewrite.Asset.ChannelID != sourceChannelID || rewrite.Asset.Provider != sourceProvider {
			sameSourceBinding = false
			break
		}
	}

	var channel *model.Channel
	provider := sourceProvider
	allowedGroup := ""
	var sourceBindingErr *dto.TaskError
	if officialVideoTask {
		// 统一请求先按模型选路，源素材只决定是否需要目标库快照，不能覆盖正常渠道选择。
		selectedChannel, selectedProvider, selectedGroup, selectionErr := service.SelectUnifiedVideoTaskChannel(c, info.OriginModelName, false)
		if selectionErr != nil {
			return service.TaskErrorWrapperLocal(selectionErr, selectionErr.Code, selectionErr.StatusCode)
		}
		channel, provider, allowedGroup = selectedChannel, selectedProvider, selectedGroup
	} else if !requiresTaskTransfer && sameSourceBinding {
		channel, err = model.GetChannelById(sourceChannelID, true)
		switch {
		case err != nil:
			sourceBindingErr = service.TaskErrorWrapperLocal(err, "asset_channel_not_found", http.StatusConflict)
			channel = nil
		case channel.Status != common.ChannelStatusEnabled:
			sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("asset channel is currently unavailable"), "asset_channel_unavailable", http.StatusConflict)
			channel = nil
		default:
			providerChanged := false
			if service.IsUnifiedVideoMaterialProvider(sourceProvider) {
				currentProvider, registered := service.UnifiedVideoMaterialProviderForChannel(channel)
				providerChanged = !registered || currentProvider != sourceProvider
			}
			if channel.ChannelInfo.IsMultiKey || providerChanged {
				sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("asset channel binding has changed; please upload the asset again"), "asset_channel_unavailable", http.StatusConflict)
				channel = nil
			}
		}
		if channel != nil {
			if specificChannel, exists := c.Get(string(constant.ContextKeyTokenSpecificChannelId)); exists && strings.TrimSpace(fmt.Sprint(specificChannel)) != fmt.Sprint(sourceChannelID) {
				sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("asset is no longer available for the current token; please upload it again"), "asset_channel_forbidden", http.StatusForbidden)
				channel = nil
			}
		}
		if channel != nil {
			allowedGroup = videoAssetAllowedGroup(c, info.OriginModelName, channel.Id)
			if allowedGroup == "" {
				sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("asset is no longer available for the current group; please upload it again"), "asset_channel_forbidden", http.StatusForbidden)
				channel = nil
			}
		}
	} else {
		sourceBindingErr = service.TaskErrorWrapperLocal(fmt.Errorf("assets belong to different channels"), "assets_channel_mismatch", http.StatusBadRequest)
	}

	if channel == nil {
		return sourceBindingErr
	}
	if !service.TokenCanUseModel(c, info.OriginModelName) {
		return service.TaskErrorWrapperLocal(fmt.Errorf("token is not allowed to use model %s", info.OriginModelName), "model_forbidden", http.StatusForbidden)
	}
	// 同一 Token 的目标素材库出现未知写入结果时，不能把旧主记录当成可重传素材。
	// 跨 Token 或跨渠道场景仍交给任务转移状态机处理，避免重复创建远端素材。
	if officialVideoTask {
		for _, rewrite := range rewrites {
			asset := rewrite.Asset
			if asset == nil || asset.TokenID != c.GetInt("token_id") || asset.ChannelID != channel.Id || asset.Provider != provider || asset.MaterialLibraryKey == "" {
				continue
			}
			binding, found, bindingErr := model.GetVideoAssetBinding(asset.PublicAssetID, asset.TokenID, asset.MaterialLibraryKey)
			if bindingErr != nil {
				return service.TaskErrorWrapperLocal(bindingErr, "asset_repair_state_lookup_failed", http.StatusInternalServerError)
			}
			if found && binding.Status == model.VideoAssetBindingStatusUnknown {
				return service.TaskErrorWrapperLocal(fmt.Errorf("asset binding result is unknown"), "asset_repair_result_unknown", http.StatusBadGateway)
			}
			if asset.GroupID <= 0 {
				continue
			}
			groupBinding, groupFound, groupErr := model.GetVideoAssetGroupMaterialBinding(asset.GroupID, asset.MaterialLibraryKey)
			if groupErr != nil {
				return service.TaskErrorWrapperLocal(groupErr, "asset_repair_state_lookup_failed", http.StatusInternalServerError)
			}
			if groupFound && groupBinding.Status == model.VideoAssetGroupBindingStatusUnknown {
				return service.TaskErrorWrapperLocal(fmt.Errorf("asset group binding result is unknown"), "asset_repair_result_unknown", http.StatusBadGateway)
			}
		}
	}
	if len(publicAssetIDList) > 0 {
		if validationErr := service.ValidateSeedancePublicAssetsForTaskWithParams(c.Request.Context(), channel, publicAssetIDList, publicAssetParams, c.GetString(common.RequestIdKey)); validationErr != nil {
			return service.TaskErrorWrapperLocal(validationErr, validationErr.Code, validationErr.StatusCode)
		}
	}
	taskTransferSources := collectTaskTransferSourcesForTarget(rewrites, channel.Id, provider, officialVideoTask)
	requiresTaskTransfer = len(taskTransferSources) > 0
	directAssets := make([]*model.VideoAsset, 0, len(rewrites)-len(taskTransferSources))
	transferIDs := make(map[int]struct{}, len(taskTransferSources))
	for _, source := range taskTransferSources {
		transferIDs[source.ID] = struct{}{}
	}
	for _, rewrite := range rewrites {
		if rewrite.Asset == nil {
			continue
		}
		if _, transferred := transferIDs[rewrite.Asset.ID]; !transferred {
			directAssets = append(directAssets, rewrite.Asset)
		}
	}
	if touchErr := service.TouchUnifiedVideoAssetsForTask(c.Request.Context(), channel.Id, directAssets); touchErr != nil {
		return service.TaskErrorWrapperLocal(touchErr, touchErr.Code, touchErr.StatusCode)
	}
	if requiresTaskTransfer {
		for _, source := range taskTransferSources {
			delete(repairBindings, source.PublicAssetID)
		}
	}
	// 同一任务可能同时恢复历史主记录和其它渠道绑定，两段等待不能分别占用 30 秒。
	preparationCtx, cancelPreparation := context.WithTimeout(c.Request.Context(), service.UnifiedVideoAssetPreparationTimeout)
	defer cancelPreparation()
	if len(repairBindings) > 0 {
		repaired, repairErr := service.RepairUnifiedVideoAssets(
			preparationCtx, c.GetInt("token_id"), channel.Id, provider,
			repairBindings, repairBindings, c.GetString(common.RequestIdKey),
		)
		if repairErr != nil {
			taskErr := service.TaskErrorWrapperLocal(repairErr, repairErr.Code, repairErr.StatusCode)
			taskErr.UsageErrorLogged = recordUnifiedVideoAssetReuploadFailureLog(c, info, channel, repairErr, false)
			return taskErr
		}
		if !repaired {
			return service.TaskErrorWrapperLocal(fmt.Errorf("asset repair did not complete"), "asset_repair_in_progress", http.StatusTooManyRequests)
		}

		var refreshedPayload any
		if err := common.Unmarshal(body, &refreshedPayload); err != nil {
			return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
		}
		refreshedRewrites := make([]videoAssetRewrite, 0, len(rewrites))
		if err := rewriteVideoAssetValueForTaskWithPublicAssets(c.GetInt("id"), c.GetInt("token_id"), strictAssetMapping, officialVideoTask, &refreshedPayload, &refreshedRewrites, make(map[string]struct{})); err != nil {
			return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
		}
		if len(refreshedRewrites) != len(rewrites) {
			return service.TaskErrorWrapperLocal(fmt.Errorf("asset repair mapping changed unexpectedly"), "asset_repair_state_changed", http.StatusTooManyRequests)
		}
		for _, rewrite := range refreshedRewrites {
			_, repairedBinding := repairBindings[rewrite.Asset.PublicAssetID]
			if !repairedBinding {
				continue
			}
			status := strings.TrimSpace(rewrite.Asset.Status)
			if !strings.EqualFold(status, model.VideoAssetStatusCompleted) {
				return service.TaskErrorWrapperLocal(fmt.Errorf("asset %s is not completed", rewrite.Asset.PublicAssetID), "asset_not_ready", http.StatusTooManyRequests)
			}
			if rewrite.Asset.ChannelID != channel.Id || rewrite.Asset.Provider != provider {
				return service.TaskErrorWrapperLocal(fmt.Errorf("asset binding changed during repair"), "asset_repair_state_changed", http.StatusTooManyRequests)
			}
		}
		payload = refreshedPayload
		rewrites = refreshedRewrites
		taskTransferSources = collectTaskTransferSourcesForTarget(rewrites, channel.Id, provider, officialVideoTask)
		if len(taskTransferSources) > 0 {
			filteredTransferSources := taskTransferSources[:0]
			for _, source := range taskTransferSources {
				if _, repaired := repairBindings[model.NormalizeVideoAssetID(source.PublicAssetID)]; repaired {
					continue
				}
				filteredTransferSources = append(filteredTransferSources, source)
			}
			taskTransferSources = filteredTransferSources
		}
		requiresTaskTransfer = len(taskTransferSources) > 0
	}
	transferReplacements := make(map[string]string)
	if requiresTaskTransfer {
		var transferErr *service.UnifiedVideoMaterialError
		transferReplacements, transferErr = service.ReuploadUnifiedVideoAssetsForTask(
			preparationCtx, c.GetInt("id"), c.GetInt("token_id"), channel.Id,
			taskTransferSources, c.GetString(common.RequestIdKey),
		)
		if transferErr != nil {
			taskErr := taskVideoAssetError(c, transferErr)
			taskErr.UsageErrorLogged = recordUnifiedVideoAssetReuploadFailureLog(c, info, channel, transferErr, true)
			return taskErr
		}
		rewrittenTransferReplacements := make(map[string]string, len(transferReplacements)*2)
		transferSourcesByID := make(map[string]*model.VideoAsset, len(taskTransferSources))
		for _, source := range taskTransferSources {
			transferSourcesByID[model.NormalizeVideoAssetID(source.PublicAssetID)] = source
		}
		for publicAssetID, upstreamURL := range transferReplacements {
			rewrittenTransferReplacements[publicAssetID] = upstreamURL
			rewrittenTransferReplacements[model.VideoAssetURLPrefix+publicAssetID] = upstreamURL
			if source := transferSourcesByID[publicAssetID]; source != nil && !officialVideoTask {
				if oldURL := strings.TrimSpace(videoAssetUpstreamURL(source)); oldURL != "" {
					rewrittenTransferReplacements[oldURL] = upstreamURL
				}
				if oldID := model.NormalizeVideoAssetID(source.UpstreamAssetID); oldID != "" {
					rewrittenTransferReplacements[model.VideoAssetURLPrefix+oldID] = upstreamURL
				}
			}
		}
		rewriteVideoAssetBindingValues(&payload, rewrittenTransferReplacements)
		if info.TaskRelayInfo == nil {
			info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
		}
		info.TaskRelayInfo.VideoAssetRepairCachedBindings = make(map[string]bool, len(transferReplacements))
		for publicAssetID := range transferReplacements {
			info.TaskRelayInfo.VideoAssetRepairCachedBindings[publicAssetID] = true
		}
	}
	// 统一任务在确定目标渠道后，目标渠道已有的历史素材也必须落成上游地址。
	// 前面的公开 ID 只用于完成跨渠道绑定解析，不能直接提交给上游。
	finalReplacements := make(map[string]string, len(rewrites)*2)
	for publicAssetID, upstreamURL := range transferReplacements {
		finalReplacements[publicAssetID] = upstreamURL
		finalReplacements[model.VideoAssetURLPrefix+publicAssetID] = upstreamURL
	}
	for _, rewrite := range rewrites {
		asset := rewrite.Asset
		if asset == nil || asset.ChannelID != channel.Id || asset.Provider != provider {
			continue
		}
		publicAssetID := model.NormalizeVideoAssetID(asset.PublicAssetID)
		if publicAssetID == "" {
			continue
		}
		if _, transferred := transferReplacements[publicAssetID]; transferred {
			continue
		}
		if upstreamURL := strings.TrimSpace(videoAssetUpstreamURL(asset)); upstreamURL != "" {
			finalReplacements[publicAssetID] = upstreamURL
			finalReplacements[model.VideoAssetURLPrefix+publicAssetID] = upstreamURL
		}
	}
	rewriteVideoAssetBindingValues(&payload, finalReplacements)

	updated, err := common.Marshal(payload)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "marshal_rewritten_video_asset_body_failed", http.StatusInternalServerError)
	}
	if err := replaceVideoAssetRequestBody(c, updated); err != nil {
		return service.TaskErrorWrapperLocal(err, "replace_request_body_failed", http.StatusInternalServerError)
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	repairEnabled := officialVideoTask || service.IsUnifiedVideoMaterialProvider(provider)
	if repairEnabled {
		originalBody, bindings := buildVideoAssetRepairContext(body, rewrites)
		for publicAssetID, cached := range info.TaskRelayInfo.VideoAssetRepairCachedBindings {
			if !cached {
				continue
			}
			if replacement, ok := transferReplacements[publicAssetID]; ok {
				bindings[publicAssetID] = model.NormalizeVideoAssetID(replacement)
			}
		}
		info.TaskRelayInfo.VideoAssetRepairOriginalBody = originalBody
		info.TaskRelayInfo.VideoAssetRepairBindings = bindings
		info.TaskRelayInfo.VideoAssetRepairTargetChannel = channel.Id
		info.TaskRelayInfo.VideoAssetRepairTargetProvider = provider
	} else {
		info.TaskRelayInfo.VideoAssetRepairOriginalBody = nil
		info.TaskRelayInfo.VideoAssetRepairBindings = nil
		info.TaskRelayInfo.VideoAssetRepairCachedBindings = nil
		info.TaskRelayInfo.VideoAssetRepairTargetChannel = 0
		info.TaskRelayInfo.VideoAssetRepairTargetProvider = ""
	}
	return lockUnifiedVideoTaskChannel(c, info, channel, allowedGroup)
}

// resolveVideoAssetURLsForTask 为声明 URL 素材能力的任务适配器准备本次请求。
// WARNING：只使用前置所有权校验得到的本地映射，禁止猜测公开素材地址或建立目标库绑定。
func resolveVideoAssetURLsForTask(c *gin.Context, info *relaycommon.RelayInfo, body []byte, rewrites []videoAssetRewrite, publicAssetIDs []string) *dto.TaskError {
	if len(publicAssetIDs) > 0 {
		return service.TaskErrorWrapperLocal(fmt.Errorf("asset does not exist or cannot be resolved to an HTTPS URL"), "resolve_video_assets_failed", http.StatusBadRequest)
	}
	channel, _, allowedGroup, selectionErr := service.SelectUnifiedVideoTaskChannel(c, info.OriginModelName, true)
	if selectionErr != nil {
		return service.TaskErrorWrapperLocal(selectionErr, selectionErr.Code, selectionErr.StatusCode)
	}
	// 按实际选中渠道再次确认能力，避免配置变化时把 URL 转换应用到其它适配器。
	resolver, ok := relay.GetTaskAdaptor(constant.TaskPlatform(fmt.Sprint(channel.Type))).(relaychannel.VideoAssetURLResolver)
	if !ok {
		return service.TaskErrorWrapperLocal(fmt.Errorf("selected video channel cannot resolve asset URLs"), "asset_channel_unavailable", http.StatusServiceUnavailable)
	}
	if !service.TokenCanUseModel(c, info.OriginModelName) {
		return service.TaskErrorWrapperLocal(fmt.Errorf("token is not allowed to use model %s", info.OriginModelName), "model_forbidden", http.StatusForbidden)
	}
	for _, rewrite := range rewrites {
		switch strings.TrimSpace(rewrite.Asset.Status) {
		case model.VideoAssetStatusCompleted, model.VideoAssetStatusStale:
		default:
			return service.TaskErrorWrapperLocal(fmt.Errorf("asset %s is not completed", rewrite.Asset.PublicAssetID), "asset_not_ready", http.StatusTooManyRequests)
		}
	}
	prepareSeedanceTaskRequestSnapshot(c, body, rewrites)
	ctx := context.WithValue(c.Request.Context(), common.RequestIdKey, c.GetString(common.RequestIdKey))
	ctx = service.WithUnifiedVideoMaterialUpstreamLogging(ctx, "TaskAssetURL")
	replacements := make(map[string]string, len(rewrites))
	for _, rewrite := range rewrites {
		assetURL := rewrite.Asset.PublicAssetURL()
		if _, exists := replacements[assetURL]; exists {
			continue
		}
		mediaURL, err := resolver.ResolveVideoAssetURL(ctx, rewrite.Asset)
		if err != nil {
			return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
		}
		replacements[assetURL] = mediaURL
	}
	// 从原报文替换公开素材引用，保留 role、音频开关等字段，不使用中间的私有 ID 改写结果。
	var payload any
	if err := common.Unmarshal(body, &payload); err != nil {
		return service.TaskErrorWrapperLocal(err, "resolve_video_assets_failed", http.StatusBadRequest)
	}
	rewriteVideoAssetBindingValues(&payload, replacements)
	updated, err := common.Marshal(payload)
	if err != nil {
		return service.TaskErrorWrapperLocal(err, "marshal_rewritten_video_asset_body_failed", http.StatusInternalServerError)
	}
	if err := replaceVideoAssetRequestBody(c, updated); err != nil {
		return service.TaskErrorWrapperLocal(err, "replace_request_body_failed", http.StatusInternalServerError)
	}
	return lockUnifiedVideoTaskChannel(c, info, channel, allowedGroup)
}

// taskVideoAssetError 将素材业务错误关联到请求字段，响应与使用日志复用同一位置。
func taskVideoAssetError(c *gin.Context, materialErr *service.UnifiedVideoMaterialError) *dto.TaskError {
	taskErr := service.TaskErrorWrapperLocal(materialErr, materialErr.Code, materialErr.StatusCode)
	if materialErr.AssetRejected {
		// 审核原因已由素材适配器过滤凭证，保留其中便于排查的源地址和请求标识。
		taskErr.Message = materialErr.Message
	}
	if materialErr.PublicAssetID != "" {
		taskErr.ArkParam = c.GetStringMapString("video_asset_params")[model.NormalizeVideoAssetID(materialErr.PublicAssetID)]
	}
	return taskErr
}

// recordUnifiedVideoAssetReuploadFailureLog 将自动修复或跨渠道重传失败关联到当前任务请求。
// 素材编排错误按本地错误返回，不经过通用渠道错误日志，因此在调用处补记。
func recordUnifiedVideoAssetReuploadFailureLog(c *gin.Context, info *relaycommon.RelayInfo, channel *model.Channel, materialErr *service.UnifiedVideoMaterialError, sourceAssetTransfer bool) bool {
	if !constant.ErrorLogEnabled || model.LOG_DB == nil || c == nil || c.Request == nil || info == nil || materialErr == nil || !materialErr.AutomaticReupload {
		return false
	}
	if channel == nil {
		channel = &model.Channel{Id: info.ChannelId, Name: common.GetContextKeyString(c, constant.ContextKeyChannelName)}
	}
	taskErr := taskVideoAssetError(c, materialErr)
	taskErr = publicVideoTaskAssetError(taskErr, info)
	content, publicCode, err := taskSubmissionErrorLogContent(c, taskErr)
	if err != nil {
		logger.LogError(c, "encode video asset reupload usage error log: "+err.Error())
		return false
	}
	other := model.NewLogOther()
	other.SetPublic("request_path", c.Request.URL.Path)
	other.SetPublic("error_type", "video_asset_reupload")
	other.SetPublic("error_code", publicCode)
	other.SetPublic("status_code", materialErr.StatusCode)
	// 使用日志正文对应客户端最终响应；原重传原因只供管理员关联素材日志排查。
	other.SetAdmin("internal_code", materialErr.Code)
	other.SetAdmin("reupload_error_message", common.MaskSensitiveInfo(materialErr.Message))
	other.SetAdmin("local_error", true)
	other.SetAdmin("automatic_reupload", true)
	other.SetAdmin("source_asset_transfer", sourceAssetTransfer)
	other.SetAdmin("channel_id", channel.Id)
	other.SetAdmin("channel_name", channel.Name)
	startedAt := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	useTimeSeconds := int(time.Since(startedAt).Seconds())
	if useTimeSeconds < 0 {
		useTimeSeconds = 0
	}
	model.RecordErrorLog(
		c,
		c.GetInt("id"),
		channel.Id,
		info.OriginModelName,
		c.GetString("token_name"),
		content,
		c.GetInt("token_id"),
		useTimeSeconds,
		common.GetContextKeyBool(c, constant.ContextKeyIsStream),
		c.GetString("group"),
		other,
	)
	return true
}

func shouldRepairStaleVideoAsset(officialVideoTask bool, provider string) bool {
	return officialVideoTask && service.IsUnifiedVideoMaterialProvider(provider)
}

func lockUnifiedVideoTaskChannel(c *gin.Context, info *relaycommon.RelayInfo, channel *model.Channel, allowedGroup string) *dto.TaskError {
	if channel == nil {
		return service.TaskErrorWrapperLocal(fmt.Errorf("video channel is unavailable"), "video_channel_unavailable", http.StatusConflict)
	}
	if common.GetContextKeyString(c, constant.ContextKeyUsingGroup) == "auto" && allowedGroup != "" {
		common.SetContextKey(c, constant.ContextKeyAutoGroup, allowedGroup)
	}
	if setupErr := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName); setupErr != nil {
		return service.TaskErrorWrapperLocal(setupErr.Err, "setup_asset_channel_failed", http.StatusInternalServerError)
	}
	if info.TaskRelayInfo == nil {
		info.TaskRelayInfo = &relaycommon.TaskRelayInfo{}
	}
	info.LockedChannel = channel
	info.ChannelMeta = nil
	return nil
}

func buildVideoAssetRepairContext(body []byte, rewrites []videoAssetRewrite) ([]byte, map[string]string) {
	bindings := make(map[string]string)
	replacements := make(map[string]string)
	for _, rewrite := range rewrites {
		asset := rewrite.Asset
		if asset == nil {
			return nil, nil
		}
		publicAssetID := model.NormalizeVideoAssetID(asset.PublicAssetID)
		upstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID)
		if publicAssetID == "" || upstreamAssetID == "" {
			return nil, nil
		}
		bindings[publicAssetID] = upstreamAssetID
		publicAssetURL := model.VideoAssetURLPrefix + publicAssetID
		replacements[publicAssetURL] = publicAssetURL
		replacements[model.VideoAssetURLPrefix+upstreamAssetID] = publicAssetURL
	}
	if len(bindings) == 0 {
		return nil, nil
	}
	var payload any
	if err := common.Unmarshal(body, &payload); err != nil {
		return nil, nil
	}
	rewriteVideoAssetBindingValues(&payload, replacements)
	canonicalBody, err := common.Marshal(payload)
	if err != nil {
		return nil, nil
	}
	return canonicalBody, bindings
}

type videoTaskMediaURLField struct {
	object map[string]any
	path   string
}

// videoTaskMediaURLFields 统一素材解析、绑定替换和日志快照的地址范围。
// WARNING: 不能递归扫描任意字符串，否则提示词和样片任务可能被误当成素材引用。
func videoTaskMediaURLFields(value any) []videoTaskMediaURLField {
	payload, ok := value.(map[string]any)
	if !ok {
		return nil
	}
	content, ok := payload["content"].([]any)
	if !ok {
		return nil
	}
	var fields []videoTaskMediaURLField
	for index, rawItem := range content {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		contentType, _ := item["type"].(string)
		switch contentType {
		case "image_url", "video_url", "audio_url":
		default:
			continue
		}
		media, ok := item[contentType].(map[string]any)
		if !ok {
			continue
		}
		if _, ok := media["url"].(string); !ok {
			continue
		}
		fields = append(fields, videoTaskMediaURLField{
			object: media,
			path:   fmt.Sprintf("content[%d].%s.url", index, contentType),
		})
	}
	return fields
}

func rewriteVideoAssetBindingValues(value *any, replacements map[string]string) {
	for _, field := range videoTaskMediaURLFields(*value) {
		url := field.object["url"].(string)
		if replacement, found := replacements[strings.TrimSpace(url)]; found {
			field.object["url"] = replacement
		}
	}
}

func rewriteVideoAssetValue(userID, tokenID int, strict bool, value *any, rewrites *[]videoAssetRewrite) error {
	return rewriteVideoAssetValueForTask(userID, tokenID, strict, false, value, rewrites)
}

func rewriteVideoAssetValueForTask(userID, tokenID int, strict, allowSameUserTaskTransfer bool, value *any, rewrites *[]videoAssetRewrite) error {
	return rewriteVideoAssetValueForTaskWithPublicAssets(userID, tokenID, strict, allowSameUserTaskTransfer, value, rewrites, nil)
}

func rewriteVideoAssetValueForTaskWithPublicAssets(userID, tokenID int, strict, allowSameUserTaskTransfer bool, value *any, rewrites *[]videoAssetRewrite, publicAssetIDs map[string]struct{}) error {
	return rewriteVideoAssetValueForTaskWithPublicAssetsAndParams(userID, tokenID, strict, allowSameUserTaskTransfer, value, rewrites, publicAssetIDs, nil)
}

func rewriteVideoAssetValueForTaskWithPublicAssetsAndParams(userID, tokenID int, strict, allowSameUserTaskTransfer bool, value *any, rewrites *[]videoAssetRewrite, publicAssetIDs map[string]struct{}, publicAssetParams map[string]string) error {
	for _, field := range videoTaskMediaURLFields(*value) {
		url := field.object["url"].(string)
		if !strings.HasPrefix(strings.TrimSpace(url), model.VideoAssetURLPrefix) {
			continue
		}
		asset, found, taskTransferNeeded, err := getVideoAssetForTask(userID, tokenID, url, strict, allowSameUserTaskTransfer)
		if err != nil {
			return err
		}
		if found {
			if publicAssetParams != nil {
				if _, exists := publicAssetParams[asset.PublicAssetID]; !exists {
					publicAssetParams[asset.PublicAssetID] = field.path
				}
			}
			// 统一任务保留公开 ID 到目标库确认后再替换，避免不同渠道的相同上游 ID 串素材。
			if !taskTransferNeeded && (!allowSameUserTaskTransfer || !service.IsUnifiedVideoMaterialProvider(asset.Provider)) {
				field.object["url"] = videoAssetUpstreamURL(asset)
			}
			*rewrites = append(*rewrites, videoAssetRewrite{Asset: asset, TaskTransferNeeded: taskTransferNeeded})
			continue
		}
		if strict {
			if allowSameUserTaskTransfer && publicAssetIDs != nil {
				// 官方公共素材可能没有本地映射：按选中渠道验证上游 Active 后放行，不创建私有绑定。
				// 已登记的其它用户私有素材仍由公共素材验证器拦截，不能借此绕过所有权。
				if assetID := model.NormalizeSeedancePublicAssetID(url); assetID != "" {
					publicAssetIDs[assetID] = struct{}{}
					if publicAssetParams != nil {
						if _, exists := publicAssetParams[assetID]; !exists {
							publicAssetParams[assetID] = field.path
						}
					}
					continue
				}
			}
			return fmt.Errorf("asset does not exist or is not accessible")
		}
	}
	return nil
}

func getVideoAssetForTask(userID, tokenID int, assetID string, strict, allowSameUserTaskTransfer bool) (*model.VideoAsset, bool, bool, error) {
	asset, found, err := getVideoAssetForToken(userID, tokenID, assetID, strict)
	if err != nil || found || !allowSameUserTaskTransfer {
		return asset, found, false, err
	}
	asset, found, err = model.GetVideoAssetByPublicID(userID, assetID)
	if err != nil || !found || asset == nil || asset.TokenID == tokenID || !service.IsUnifiedVideoMaterialProvider(asset.Provider) {
		return asset, false, false, err
	}
	return asset, true, true, nil
}

func collectTaskTransferSources(rewrites []videoAssetRewrite) []*model.VideoAsset {
	sources := make([]*model.VideoAsset, 0, len(rewrites))
	seen := make(map[string]struct{}, len(rewrites))
	for _, rewrite := range rewrites {
		if !rewrite.TaskTransferNeeded || rewrite.Asset == nil {
			continue
		}
		publicAssetID := model.NormalizeVideoAssetID(rewrite.Asset.PublicAssetID)
		if publicAssetID == "" {
			continue
		}
		if _, exists := seen[publicAssetID]; exists {
			continue
		}
		seen[publicAssetID] = struct{}{}
		sources = append(sources, rewrite.Asset)
	}
	return sources
}

func collectTaskTransferSourcesForTarget(rewrites []videoAssetRewrite, targetChannelID int, targetProvider string, officialVideoTask bool) []*model.VideoAsset {
	sources := make([]*model.VideoAsset, 0, len(rewrites))
	seen := make(map[string]struct{}, len(rewrites))
	for _, rewrite := range rewrites {
		if rewrite.Asset == nil {
			continue
		}
		if officialVideoTask && rewrite.Asset.Status == model.VideoAssetStatusRepairing {
			// 已发布版本的主记录租约先由原修复流程收敛，不能启动第二套创建。
			continue
		}
		resolveTargetBinding := officialVideoTask && service.IsUnifiedVideoMaterialProvider(rewrite.Asset.Provider)
		if !resolveTargetBinding && !rewrite.TaskTransferNeeded &&
			(rewrite.Asset.ChannelID == targetChannelID && rewrite.Asset.Provider == targetProvider) {
			continue
		}
		// 旧素材记录没有目标素材库标识时，沿用原渠道绑定，等待上游明确返回素材失效后再修复。
		// 这样不会在首次提交前无条件重传，兼容 rc37 期间已存在的素材记录。
		if resolveTargetBinding && !rewrite.TaskTransferNeeded &&
			strings.EqualFold(strings.TrimSpace(rewrite.Asset.Status), model.VideoAssetStatusCompleted) &&
			rewrite.Asset.MaterialLibraryKey == "" &&
			rewrite.Asset.ChannelID == targetChannelID && rewrite.Asset.Provider == targetProvider {
			continue
		}
		publicAssetID := model.NormalizeVideoAssetID(rewrite.Asset.PublicAssetID)
		if publicAssetID == "" {
			continue
		}
		if _, exists := seen[publicAssetID]; exists {
			continue
		}
		seen[publicAssetID] = struct{}{}
		sources = append(sources, rewrite.Asset)
	}
	return sources
}

func collectVideoAssetRepairBindings(rewrites []videoAssetRewrite, officialVideoTask bool) map[string]string {
	bindings := make(map[string]string)
	if !officialVideoTask {
		return bindings
	}
	for _, rewrite := range rewrites {
		asset := rewrite.Asset
		if asset == nil {
			continue
		}
		status := strings.TrimSpace(asset.Status)
		if strings.EqualFold(status, model.VideoAssetStatusStale) && shouldRepairStaleVideoAsset(true, asset.Provider) {
			if upstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID); upstreamAssetID != "" {
				bindings[asset.PublicAssetID] = upstreamAssetID
			}
			continue
		}
		if strings.EqualFold(status, model.VideoAssetStatusRepairing) && asset.RepairLeaseUntil <= common.GetTimestamp() {
			if upstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID); upstreamAssetID != "" {
				bindings[asset.PublicAssetID] = upstreamAssetID
			}
		}
	}
	return bindings
}

func videoAssetUpstreamURL(asset *model.VideoAsset) string {
	if asset == nil {
		return ""
	}
	if asset.Provider == model.VideoAssetProviderTurboVideo {
		if upstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID); upstreamAssetID != "" {
			return model.VideoAssetURLPrefix + upstreamAssetID
		}
	}
	return strings.TrimSpace(asset.UpstreamAssetURL)
}

func getVideoAssetForToken(userID, tokenID int, assetID string, strict bool) (*model.VideoAsset, bool, error) {
	asset, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, assetID)
	if err != nil || found {
		return asset, found, err
	}
	if strict {
		return nil, false, nil
	}
	asset, found, err = model.GetVideoAssetByPublicID(userID, assetID)
	if err != nil || !found {
		return asset, found, err
	}
	// TurboVideo、VVDance 都是有状态素材渠道，即使素材未归组也必须以 Token 为权限边界。
	// 仅历史其它适配器保留用户级兼容。
	if asset.GroupID > 0 || service.IsUnifiedVideoMaterialProvider(asset.Provider) {
		return nil, false, nil
	}
	return asset, true, nil
}

func requireVVDanceAssetMapping(c *gin.Context, modelName string) (bool, error) {
	groups := []string{common.GetContextKeyString(c, constant.ContextKeyUsingGroup)}
	if groups[0] == "" {
		groups[0] = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	if groups[0] == "auto" {
		groups = service.GetRequestAutoGroups(c, common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	}
	for _, group := range groups {
		required, err := model.HasEnabledChannelTypeForGroupModel(group, modelName, constant.ChannelTypeVVDance)
		if err != nil {
			return false, err
		}
		if required {
			return true, nil
		}
	}
	return false, nil
}

func videoAssetAllowedGroup(c *gin.Context, modelName string, channelID int) string {
	usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if usingGroup == "" {
		usingGroup = common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	}
	if usingGroup == "auto" {
		userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
		for _, group := range service.GetRequestAutoGroups(c, userGroup) {
			if model.IsChannelEnabledForGroupModel(group, modelName, channelID) {
				return group
			}
		}
		return ""
	}
	if model.IsChannelEnabledForGroupModel(usingGroup, modelName, channelID) {
		return usingGroup
	}
	return ""
}

func replaceVideoAssetRequestBody(c *gin.Context, body []byte) error {
	storage, err := common.CreateBodyStorage(body)
	if err != nil {
		return err
	}
	var previous common.BodyStorage
	if cached, exists := c.Get(common.KeyBodyStorage); exists {
		previous, _ = cached.(common.BodyStorage)
	}
	c.Set(common.KeyBodyStorage, storage)
	c.Set(common.KeyRequestBody, body)
	resetVideoAssetRequestBody(c, storage)
	c.Request.ContentLength = int64(len(body))
	if previous != nil {
		_ = previous.Close()
	}
	return nil
}

func resetVideoAssetRequestBody(c *gin.Context, storage common.BodyStorage) {
	_, _ = storage.Seek(0, io.SeekStart)
	c.Request.Body = io.NopCloser(storage)
}
