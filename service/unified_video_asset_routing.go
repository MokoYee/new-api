package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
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
	// 当前分组和优先级决定目标库；其它库的候选保留，切回时继续查询，不能反向锁住路由。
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
		return processingUnifiedVideoAssetRecord(source, group), nil
	}
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
	}
	if found && cached.BindingLeaseUntil > common.GetTimestamp() &&
		(cached.Status == model.VideoAssetBindingStatusCreating || cached.Status == model.VideoAssetBindingStatusPending || cached.Status == model.VideoAssetBindingStatusActive) {
		return readLeasedUnifiedVideoAsset(c, source, group, cached)
	}
	timedOutCandidate := found && model.IsVideoAssetBindingTimedOutCandidate(cached)
	if found && (cached.Status == model.VideoAssetBindingStatusActive || cached.Status == model.VideoAssetBindingStatusPending || timedOutCandidate) {
		probe := taskVideoAssetBindingProbe(source, channel, adapter.Provider(), taskVideoAssetBindingFromModel(cached))
		var refreshed *videoMaterialAssetBinding
		var adapterErr *videoMaterialAdapterError
		if model.IsVideoAssetBindingCandidate(cached) {
			refreshed, adapterErr = adapter.RefreshAsset(ctx, channel, probe)
			if (cached.Status == model.VideoAssetBindingStatusActive || timedOutCandidate) && adapterErr != nil && adapterErr.NotFound && !adapterErr.OutcomeUnknown {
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
			return processingUnifiedVideoAssetRecord(latest, group), nil
		}
		if !timedOutCandidate && !taskVideoAssetBindingReady(refreshed) && (refreshed == nil || !taskVideoAssetBindingFailed(refreshed)) {
			if timedOut, timeoutErr := expireVideoAssetBindingProcessing(ctx, source, channel, cached, ""); timeoutErr != nil {
				return nil, timeoutErr
			} else if timedOut {
				return routedVideoAssetRecord(source, group, channel, cached)
			}
		}
		if adapterErr != nil {
			if (cached.Status == model.VideoAssetBindingStatusActive || timedOutCandidate) && adapterErr.NotFound && !adapterErr.OutcomeUnknown {
				updated, updateErr := model.MarkVideoAssetBindingStale(cached.ID, cached.UpstreamAssetID, adapterErr.UpstreamCode, adapterErr.UpstreamMessage, cached.BindingVersion)
				if updateErr != nil {
					return nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", updateErr)
				}
				if !updated {
					return processingUnifiedVideoAssetRecord(source, group), nil
				}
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
			if timedOutCandidate && status == model.VideoAssetBindingStatusPending {
				// 对外反映本次真实查询结果，历史超时及候选 ID 保留，后续查询仍可收敛到 Active。
				return processingUnifiedVideoAssetRecord(source, group), nil
			}
			updated, updateErr := model.UpdateVideoAssetBindingVerification(cached.ID, channel.Id, adapter.Provider(), cached.UpstreamAssetID,
				refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, status, refreshed.RawResponse, refreshed.ErrorCode, refreshed.Error, refreshed.NextPollAt, cached.BindingVersion)
			if updateErr != nil {
				return nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", updateErr)
			}
			if !updated {
				return processingUnifiedVideoAssetRecord(source, group), nil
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
			return processingUnifiedVideoAssetRecord(source, group), nil
		}
	}
	if found && cached.Status == model.VideoAssetBindingStatusFailed && !timedOutCandidate &&
		!taskVideoAssetBindingCanRetryCreate(cached) &&
		!isRecoverableVideoMaterialProcessingFailure(cached.ErrorCode, cached.Error) {
		return routedVideoAssetRecord(source, group, channel, cached)
	}
	// 仅目标库没有绑定或已明确失效时创建。并发查询与视频任务共同争抢同一绑定租约。
	_, _, transferErr := transferOneUnifiedVideoAssetForTask(ctx, channel, adapter, source, source.TokenID, library, requestIDFromContext(ctx), false)
	if transferErr != nil && !transferErr.AssetRejected && transferErr.Code != model.VideoAssetErrorPollTimeout && transferErr.Code != "asset_repair_in_progress" {
		return nil, transferErr
	}
	if transferErr != nil && transferErr.Code == "asset_repair_in_progress" {
		var adapterErr *videoMaterialAdapterError
		if errors.As(transferErr.Cause, &adapterErr) && !errors.Is(adapterErr.Cause, context.DeadlineExceeded) && !errors.Is(adapterErr.Cause, context.Canceled) {
			return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
		}
	}
	cached, stateErr := reloadVideoAssetBinding(source.PublicAssetID, source.TokenID, library.key)
	if stateErr != nil {
		return nil, stateErr
	}
	if transferErr != nil && transferErr.Code == "asset_repair_in_progress" && !model.IsVideoAssetBindingCandidate(cached) {
		// 视频提交超时返回 429；素材查询投影为处理中，不能把未知状态误报成终态失败。
		return processingUnifiedVideoAssetRecord(source, group), nil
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
		return processingUnifiedVideoAssetRecord(source, group), nil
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

// processingUnifiedVideoAssetRecord 只投影逻辑素材的处理中状态，不能泄露旧渠道下载地址或误报 Active。
func processingUnifiedVideoAssetRecord(source *model.VideoAsset, group *model.VideoAssetGroup) *UnifiedVideoAssetRecord {
	probe := *source
	probe.Status, probe.ErrorCode, probe.Error = "pending", "", ""
	probe.UpstreamAssetURL, probe.RawResponse = "", ""
	return &UnifiedVideoAssetRecord{Asset: &probe, Group: group}
}

// readLeasedUnifiedVideoAsset 在其他请求持有写租约时读取已保存的候选。
// WARNING: 不抢租约、不发送 CreateAsset；确认激活只允许按原候选和版本收敛，不能替换候选。
func readLeasedUnifiedVideoAsset(c *gin.Context, source *model.VideoAsset, group *model.VideoAssetGroup, cached *model.VideoAssetBinding) (*UnifiedVideoAssetRecord, *UnifiedVideoMaterialError) {
	targetID, provider := source.RepairTargetChannelID, source.RepairTargetProvider
	if targetID == 0 {
		targetID, provider = source.ChannelID, source.Provider
	}
	binding := &videoMaterialAssetBinding{
		UpstreamRecordID: source.RepairUpstreamRecordID, UpstreamAssetID: source.RepairUpstreamAssetID,
		UpstreamAssetURL: source.RepairUpstreamAssetURL, Status: "pending",
	}
	if cached != nil {
		targetID, provider = cached.TargetChannelID, cached.Provider
		binding = taskVideoAssetBindingFromModel(cached)
	}
	if strings.TrimSpace(binding.UpstreamRecordID) == "" && model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "" {
		// 首次创建尚未返回 ID，无从查询；也不能拿旧 ID 查询后伪装成本次重传结果。
		if cached == nil {
			if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(c.Request.Context(), source); timeoutErr != nil {
				return nil, timeoutErr
			} else if timedOut {
				return &UnifiedVideoAssetRecord{Asset: source, Group: group}, nil
			}
		}
		return processingUnifiedVideoAssetRecord(source, group), nil
	}
	channel, adapter, channelErr := loadUnifiedVideoMaterialChannel(c, targetID, provider, true)
	if channelErr != nil {
		if channelErr.StatusCode == http.StatusConflict {
			channelErr.StatusCode = http.StatusServiceUnavailable
		}
		return nil, channelErr
	}
	probe := taskVideoAssetBindingProbe(source, channel, provider, binding)
	ctx, cancel := context.WithTimeout(c.Request.Context(), unifiedVideoAssetRepairPollTimeout)
	defer cancel()
	refreshed, adapterErr := refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, probe, false)
	latest, found, err := model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
	}
	if !found || latest.Status == model.VideoAssetStatusDeleting || latest.Status == model.VideoAssetStatusDeleted {
		return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
	}
	if latest.BindingVersion != source.BindingVersion {
		return processingUnifiedVideoAssetRecord(latest, group), nil
	}
	if cached == nil {
		if latest.Status != model.VideoAssetStatusRepairing || latest.RepairLeaseOwner != source.RepairLeaseOwner ||
			latest.RepairUpstreamAssetID != source.RepairUpstreamAssetID || latest.RepairUpstreamRecordID != source.RepairUpstreamRecordID {
			return processingUnifiedVideoAssetRecord(latest, group), nil
		}
	} else {
		current, exists, lookupErr := model.GetVideoAssetBinding(source.PublicAssetID, source.TokenID, cached.LibraryKey)
		if lookupErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", lookupErr)
		}
		if !exists || current.BindingVersion != cached.BindingVersion || current.Status != cached.Status ||
			current.UpstreamAssetID != cached.UpstreamAssetID || current.UpstreamRecordID != cached.UpstreamRecordID || current.BindingLeaseOwner != cached.BindingLeaseOwner {
			return processingUnifiedVideoAssetRecord(latest, group), nil
		}
	}
	if !taskVideoAssetBindingReady(refreshed) && cached == nil {
		if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(c.Request.Context(), latest); timeoutErr != nil {
			return nil, timeoutErr
		} else if timedOut {
			return &UnifiedVideoAssetRecord{Asset: latest, Group: group}, nil
		}
	}
	if adapterErr != nil {
		return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
	}
	if refreshed == nil {
		return nil, newUnifiedVideoMaterialError("asset_get_failed", "The asset could not be queried. Please try again later.", http.StatusBadGateway, nil)
	}
	if candidateID := model.NormalizeVideoAssetID(binding.UpstreamAssetID); candidateID != "" && candidateID != model.NormalizeVideoAssetID(refreshed.UpstreamAssetID) {
		return nil, newUnifiedVideoMaterialError("asset_get_failed", "The asset could not be queried. Please try again later.", http.StatusBadGateway, nil)
	}
	if taskVideoAssetBindingReady(refreshed) {
		// 首次确认 Active 就结束本轮创建并记录激活时间；后续 GetAsset 仍会查询上游。
		if cached == nil {
			_, completeErr := completeUnifiedVideoAssetRepair(ctx, channel, adapter, latest, refreshed, latest.RepairLeaseOwner, c.GetString(common.RequestIdKey))
			if completeErr != nil {
				if completeErr.Code == "asset_repair_in_progress" {
					return processingUnifiedVideoAssetRecord(latest, group), nil
				}
				return nil, completeErr
			}
			current, exists, lookupErr := model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
			if lookupErr != nil {
				return nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", lookupErr)
			}
			if !exists || current.Status == model.VideoAssetStatusDeleting || current.Status == model.VideoAssetStatusDeleted {
				return nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
			}
			if current.Status != model.VideoAssetStatusCompleted {
				return processingUnifiedVideoAssetRecord(current, group), nil
			}
			return &UnifiedVideoAssetRecord{Asset: current, Group: group}, nil
		}
		completed, completeErr := model.CompleteVideoAssetBinding(cached.ID, cached.BindingLeaseOwner,
			refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, refreshed.RawResponse,
			refreshed.ErrorCode, refreshed.Error, cached.BindingVersion)
		if completeErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", completeErr)
		}
		if !completed {
			return processingUnifiedVideoAssetRecord(latest, group), nil
		}
		current, stateErr := reloadVideoAssetBinding(source.PublicAssetID, source.TokenID, cached.LibraryKey)
		if stateErr != nil {
			return nil, stateErr
		}
		return routedVideoAssetRecord(latest, group, channel, current)
	}
	probe = taskVideoAssetBindingProbe(source, channel, provider, refreshed)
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
