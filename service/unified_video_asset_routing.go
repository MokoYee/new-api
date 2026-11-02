package service

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// getRoutedUnifiedVideoAsset 在完成 Token、项目和逻辑组授权后按实时路由查询渠道绑定。
// WARNING: 主记录只表示当前已激活的绑定；它不能替代当前分组的路由及权限检查。
func getRoutedUnifiedVideoAsset(c *gin.Context, source *model.VideoAsset, group *model.VideoAssetGroup) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	if err := preservePrimaryVideoAssetBinding(c.Request.Context(), source); err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The source asset binding could not be saved. Please try again later.", err)
	}
	candidates, selectionErr := selectUnifiedVideoMaterialCandidates(c, "", "")
	if selectionErr != nil {
		// 原渠道已下线也能结束历史首次创建的超时状态，不发送上游请求。
		if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(c.Request.Context(), source); timeoutErr != nil {
			return nil, timeoutErr
		} else if timedOut || source.ErrorCode == model.VideoAssetErrorPollTimeout {
			return &UnifiedVideoAssetRecord{Asset: source, Group: group}, nil
		}
		if selectionErr.Code == "asset_channel_not_configured" || selectionErr.Code == "asset_channel_unavailable" {
			if channel, err := model.GetChannelById(source.ChannelID, false); err == nil && channel != nil {
				c.Set("channel_name", channel.Name)
			}
			return nil, newUnifiedVideoMaterialError("asset_channel_binding_unavailable", "No accessible asset channel is available for the current group.", http.StatusServiceUnavailable, selectionErr)
		}
		return nil, selectionErr
	}
	selected := candidates[0]
	pending, err := model.ListPendingVideoAssetBindings(source.PublicAssetID, source.TokenID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
	}
	// 已发起的候选先续查，不能因优先级变化丢弃写入结果；禁用、移组或换凭证后不再访问它。
candidateLoop:
	for _, binding := range pending {
		if binding.IsPrimary || binding.Status == model.VideoAssetBindingStatusUnknown || !model.IsVideoAssetBindingCandidate(binding) {
			// 没有可查询候选的未知写入不能锁住其它正常路由；它留在原库并继续禁止自动重放。
			continue
		}
		for _, candidate := range candidates {
			if candidate.channel.Id != binding.TargetChannelID {
				continue
			}
			adapter := videoMaterialAdapterForChannel(candidate.channel)
			library, libraryErr := resolveVideoMaterialLibrary(candidate.channel, adapter)
			if libraryErr != nil {
				return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", libraryErr)
			}
			legacyKey, _ := materialLibraryIdentity(adapter.Provider(), "physical", library.record.CompatibilityHash)
			if library.key == binding.LibraryKey || legacyKey == binding.LibraryKey {
				selected = candidate
				break candidateLoop
			}
		}
	}
	channel := selected.channel
	adapter := videoMaterialAdapterForChannel(channel)
	applyUnifiedVideoMaterialChannelContext(c, channel, adapter)
	logUnifiedVideoMaterialChannelSelection(c, candidates, selected)
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
	}
	applyUnifiedVideoMaterialLibraryRegions(c.Request.Context(), []int{library.record.ID})
	ctx := c.Request.Context()
	if requestID := c.GetString(common.RequestIdKey); requestID != "" {
		ctx = context.WithValue(ctx, common.RequestIdKey, requestID)
	}
	cached, found, err := getVideoAssetBindingForLibrary(source.PublicAssetID, source.TokenID, channel, adapter, library)
	if errors.Is(err, model.ErrVideoAssetBindingConflict) {
		return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusConflict, nil)
	}
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
	}
	if found && (cached.Status == model.VideoAssetBindingStatusActive || cached.Status == model.VideoAssetBindingStatusPending) {
		if cached.BindingLeaseUntil > common.GetTimestamp() {
			return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored. Please retry the query later.", http.StatusConflict, nil)
		}
		probe := taskVideoAssetBindingProbe(source, channel, adapter.Provider(), taskVideoAssetBindingFromModel(cached))
		var refreshed *videoMaterialAssetBinding
		var adapterErr *videoMaterialAdapterError
		if model.IsVideoAssetBindingCandidate(cached) {
			refreshed, adapterErr = adapter.RefreshAsset(ctx, channel, probe)
			if cached.Status == model.VideoAssetBindingStatusActive && adapterErr != nil && adapterErr.NotFound && !adapterErr.OutcomeUnknown {
				// 普通失败立即返回，只有明确缺失才再次确认后进入修复。
				refreshed, adapterErr = refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, probe, false)
			}
		}
		// 上游请求期间可能完成旧租约修复或删除，先确认主记录版本，不能回写迟到响应。
		latest, exists, lookupErr := model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
		if lookupErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", lookupErr)
		}
		if !exists || latest.Status == model.VideoAssetStatusDeleting || latest.Status == model.VideoAssetStatusDeleted {
			return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
		}
		if latest.BindingVersion != source.BindingVersion {
			if latest.ChannelID == channel.Id && latest.Status == model.VideoAssetStatusCompleted {
				return &UnifiedVideoAssetRecord{Asset: latest, Group: group}, nil
			}
			return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry the query later.", http.StatusConflict, nil)
		}
		if !taskVideoAssetBindingReady(refreshed) && (refreshed == nil || !taskVideoAssetBindingFailed(refreshed)) {
			if timedOut, timeoutErr := expireVideoAssetBindingProcessing(ctx, source, channel, cached, ""); timeoutErr != nil {
				return nil, timeoutErr
			} else if timedOut {
				return routedVideoAssetRecord(source, group, channel, cached)
			}
		}
		if adapterErr != nil {
			if cached.Status == model.VideoAssetBindingStatusActive && adapterErr.NotFound && !adapterErr.OutcomeUnknown {
				updated, updateErr := model.MarkVideoAssetBindingStale(cached.ID, cached.UpstreamAssetID, adapterErr.UpstreamCode, adapterErr.UpstreamMessage, cached.BindingVersion)
				if updateErr != nil {
					return nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", updateErr)
				}
				if !updated {
					return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry the query later.", http.StatusConflict, nil)
				}
			} else if cached.Status == model.VideoAssetBindingStatusPending {
				return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is still being confirmed. Please retry the query later.", http.StatusConflict, adapterErr)
			} else {
				return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
			}
		} else if refreshed != nil && model.NormalizeVideoAssetID(refreshed.UpstreamAssetID) != "" {
			refreshed = mergeTaskVideoAssetBinding(cached, refreshed)
			status := model.VideoAssetBindingStatusPending
			if taskVideoAssetBindingReady(refreshed) {
				status = model.VideoAssetBindingStatusActive
			} else if taskVideoAssetBindingFailed(refreshed) {
				status = model.VideoAssetBindingStatusFailed
			}
			updated, updateErr := model.UpdateVideoAssetBindingVerification(cached.ID, channel.Id, adapter.Provider(), cached.UpstreamAssetID,
				refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, status, refreshed.RawResponse, refreshed.ErrorCode, refreshed.Error, refreshed.NextPollAt, cached.BindingVersion)
			if updateErr != nil {
				return nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", updateErr)
			}
			if !updated {
				return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry the query later.", http.StatusConflict, nil)
			}
			if status == model.VideoAssetBindingStatusFailed && cached.IsPrimary && source.Status == model.VideoAssetBindingStatusPending {
				markVideoMaterialCreateFailure(ctx, source.TokenID, source.PublicAssetID, refreshed.ErrorCode, refreshed.Error)
			}
			cached, materialErr := reloadVideoAssetBinding(source.PublicAssetID, source.TokenID, library.key)
			if materialErr != nil {
				return nil, materialErr
			}
			return routedVideoAssetRecord(source, group, channel, cached)
		} else {
			// 没有 ID 或详情为空不能视为确认不存在，更不能重放已有创建。
			return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is still being confirmed. Please retry the query later.", http.StatusConflict, nil)
		}
	}
	if found && cached.Status == model.VideoAssetBindingStatusFailed && !taskVideoAssetBindingCanRetryCreate(cached) {
		return routedVideoAssetRecord(source, group, channel, cached)
	}
	// 仅目标库没有绑定或已明确失效时创建。并发查询与视频任务共同争抢同一绑定租约。
	_, _, transferErr := transferOneUnifiedVideoAssetForTask(ctx, channel, adapter, source, source.TokenID, library, requestIDFromContext(ctx))
	if transferErr != nil && transferErr.Code != model.VideoAssetErrorPollTimeout {
		return nil, transferErr
	}
	cached, stateErr := reloadVideoAssetBinding(source.PublicAssetID, source.TokenID, library.key)
	if stateErr != nil {
		return nil, stateErr
	}
	// 任务通道可能已完成主绑定切换，使用新版本确认结果，避免把正常竞争误报为失败。
	source, found, err = model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
	}
	if !found {
		return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
	}
	return routedVideoAssetRecord(source, group, channel, cached)
}

// routedVideoAssetRecord 仅投影目标渠道字段，平台 ID、所有权、逻辑组和原始创建时间保持稳定。
func routedVideoAssetRecord(source *model.VideoAsset, group *model.VideoAssetGroup, channel *model.Channel, binding *model.VideoAssetBinding) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	synced, err := model.SyncVideoAssetPrimaryBinding(source, binding)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The current asset binding could not be saved. Please try again later.", err)
	}
	if binding.Status == model.VideoAssetBindingStatusActive && !synced {
		return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry the query later.", http.StatusConflict, nil)
	}
	if binding.Status == model.VideoAssetBindingStatusPending && !binding.IsPrimary {
		return nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is still being restored. Please retry the query later.", http.StatusConflict, nil)
	}
	probe := taskVideoAssetBindingProbe(source, channel, binding.Provider, taskVideoAssetBindingFromModel(binding))
	probe.MaterialLibraryID, probe.MaterialLibraryKey, probe.CreationAttemptID = binding.MaterialLibraryID, binding.LibraryKey, binding.CreationAttemptID
	probe.UpdatedAt = binding.UpdatedAt
	if binding.Status == model.VideoAssetBindingStatusActive {
		probe.Status = model.VideoAssetStatusCompleted
		if source.ChannelID != binding.TargetChannelID || source.MaterialLibraryKey != binding.LibraryKey || source.UpstreamAssetID != binding.UpstreamAssetID {
			probe.BindingVersion++
		}
	}
	return &UnifiedVideoAssetRecord{Asset: probe, Group: group}, nil
}

// expireVideoAssetBindingProcessing 由查询请求推进累计超时，不启动后台任务，也不改动其它渠道绑定。
func expireVideoAssetBindingProcessing(ctx context.Context, source *model.VideoAsset, channel *model.Channel, binding *model.VideoAssetBinding, owner string) (bool, *UnifiedVideoMaterialError) {
	const message = "Asset processing timed out after 30 minutes. Please upload the asset again."
	updated, err := model.FailVideoAssetBindingProcessingTimeout(binding, owner, common.GetTimestamp()-int64(unifiedVideoAssetProcessingTimeout/time.Second), message)
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", err)
	}
	if !updated {
		return false, nil
	}
	binding.Status, binding.ErrorCode, binding.Error = model.VideoAssetBindingStatusFailed, model.VideoAssetErrorPollTimeout, message
	binding.BindingLeaseOwner, binding.BindingLeaseUntil, binding.NextPollAt = "", 0, 0
	binding.BindingVersion++
	binding.UpdatedAt = common.GetTimestamp()
	logVideoAssetMaterialLog(ctx, source, binding.TargetTokenID, channel, "AssetPollTimeout",
		newUnifiedVideoMaterialError(model.VideoAssetErrorPollTimeout, message, http.StatusGatewayTimeout, nil))
	return true, nil
}
