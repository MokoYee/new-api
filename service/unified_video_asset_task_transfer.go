/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
	"golang.org/x/sync/errgroup"
)

const (
	taskVideoAssetTransferConcurrency    = 4
	taskVideoAssetTransferPollTimeout    = unifiedVideoAssetRepairPollTimeout
	taskVideoAssetTransferPollInterval   = 300 * time.Millisecond
	taskVideoAssetTransferRetryDelay     = 500 * time.Millisecond
	videoMaterialAssetInitialVerifyDelay = time.Second
	videoMaterialAssetRetryBaseDelay     = time.Second
	videoMaterialAssetRefreshAttempts    = 3
	// 12 小时内已确认 Active 的绑定优先复用，避免每次提交任务都被上游瞬时状态反向阻断。
	videoMaterialAssetBindingFreshness = 12 * time.Hour
)

type unifiedVideoAssetTransferStateKey struct{}

type unifiedVideoAssetTransferState struct {
	mu         sync.Mutex
	reuploaded bool
}

func withUnifiedVideoAssetTransferState(ctx context.Context) (context.Context, *unifiedVideoAssetTransferState) {
	state := &unifiedVideoAssetTransferState{}
	return context.WithValue(ctx, unifiedVideoAssetTransferStateKey{}, state), state
}

func markUnifiedVideoAssetReuploadStarted(ctx context.Context) {
	state, ok := ctx.Value(unifiedVideoAssetTransferStateKey{}).(*unifiedVideoAssetTransferState)
	if !ok || state == nil {
		return
	}
	state.mu.Lock()
	state.reuploaded = true
	state.mu.Unlock()
}

func unifiedVideoAssetReuploadStarted(state *unifiedVideoAssetTransferState) bool {
	if state == nil {
		return false
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.reuploaded
}

// ReuploadUnifiedVideoAssetsForTask 将同一用户其他 Token 的素材按需绑定到目标渠道。
// 源素材仍由原 Token 持有，目标上游绑定保存到内部缓存，避免每次任务重复上传。
func ReuploadUnifiedVideoAssetsForTask(ctx context.Context, userID, tokenID, targetChannelID int, sources []*model.VideoAsset, requestID string) (map[string]string, *UnifiedVideoMaterialError) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 并发批次共用 30 秒预算，避免 50 个素材按每批重新计时拖住客户端。
	ctx, cancel := context.WithTimeout(ctx, taskVideoAssetTransferPollTimeout)
	defer cancel()
	if userID <= 0 || tokenID <= 0 || targetChannelID <= 0 || len(sources) == 0 || len(sources) > maxUnifiedVideoAssetRepairsPerTask {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid task asset transfer request"))
	}
	uniqueSources := make([]*model.VideoAsset, 0, len(sources))
	seen := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		if source == nil {
			return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("task asset transfer source is missing"))
		}
		publicAssetID := model.NormalizeVideoAssetID(source.PublicAssetID)
		if publicAssetID == "" || source.UserID != userID || !IsUnifiedVideoMaterialProvider(source.Provider) {
			return nil, newUnifiedVideoMaterialError("asset_not_found", "The asset does not exist or is not accessible.", http.StatusNotFound, nil)
		}
		if _, exists := seen[publicAssetID]; exists {
			continue
		}
		seen[publicAssetID] = struct{}{}
		uniqueSources = append(uniqueSources, source)
	}
	if len(uniqueSources) == 0 {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("task asset transfer source is empty"))
	}
	targetChannel, err := model.GetChannelById(targetChannelID, true)
	if err != nil || targetChannel == nil || targetChannel.Status != common.ChannelStatusEnabled || targetChannel.ChannelInfo.IsMultiKey {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	targetAdapter := videoMaterialAdapterForChannel(targetChannel)
	if targetAdapter == nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, nil)
	}
	if err := targetAdapter.ValidateChannel(targetChannel); err != nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	library, err := resolveVideoMaterialLibrary(targetChannel, targetAdapter)
	if err != nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}

	requestID = strings.TrimSpace(requestID)
	if requestID != "" {
		ctx = context.WithValue(ctx, common.RequestIdKey, requestID)
	}
	transferContext := WithUnifiedVideoMaterialUpstreamLogging(ctx, "TaskAssetTransfer")
	results := make(map[string]string, len(uniqueSources))
	var resultMu sync.Mutex
	var firstErr *UnifiedVideoMaterialError
	var group errgroup.Group
	group.SetLimit(taskVideoAssetTransferConcurrency)
	for _, source := range uniqueSources {
		source := source
		group.Go(func() error {
			binding, _, transferErr := transferOneUnifiedVideoAssetForTask(transferContext, targetChannel, targetAdapter, source, tokenID, library, requestID, true)
			if transferErr != nil {
				resultMu.Lock()
				if firstErr == nil || firstErr.Code == "asset_repair_in_progress" ||
					transferErr.AssetRejected && !firstErr.AssetRejected ||
					transferErr.Code == "asset_reupload_required" && firstErr.StatusCode >= http.StatusInternalServerError {
					firstErr = transferErr
				}
				resultMu.Unlock()
				return nil
			}
			publicAssetID := model.NormalizeVideoAssetID(source.PublicAssetID)
			upstreamURL := taskVideoAssetUpstreamURL(binding)
			if upstreamURL == "" {
				resultMu.Lock()
				if firstErr == nil || firstErr.Code == "asset_repair_in_progress" {
					firstErr = newUnifiedVideoMaterialError("asset_repair_result_unknown", "The transferred asset identity is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
				}
				resultMu.Unlock()
				return nil
			}
			resultMu.Lock()
			results[publicAssetID] = upstreamURL
			resultMu.Unlock()
			return nil
		})
	}
	_ = group.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	return results, nil
}

func transferOneUnifiedVideoAssetForTask(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, source *model.VideoAsset, targetTokenID int, library *resolvedVideoMaterialLibrary, requestID string, waitForConcurrentBinding bool) (*videoMaterialAssetBinding, *model.VideoAsset, *UnifiedVideoMaterialError) {
	// GetAsset 也会直接进入此编排；创建和就绪确认必须共享预算，不能在 POST 后重新计时。
	ctx, cancel := context.WithTimeout(ctx, taskVideoAssetTransferPollTimeout)
	defer cancel()
	logTaskVideoAssetTransfer(ctx, source, targetTokenID, channel, "started", "", "")
	transferContext, transferState := withUnifiedVideoAssetTransferState(ctx)
	if source.ID > 0 {
		current, found, err := model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
		if err != nil {
			return nil, nil, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
		}
		if !found {
			return nil, nil, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
		}
		source = current
		if err := model.TouchVideoAsset(source.ID); err != nil {
			return nil, nil, unifiedVideoMaterialStorageError("asset_binding_touch_failed", "The source asset binding could not be updated. Please try again later.", err)
		}
		if err := preservePrimaryVideoAssetBinding(ctx, source); err != nil {
			return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The source asset binding could not be saved. Please try again later.", err)
		}
	}
	if strings.EqualFold(strings.TrimSpace(source.Status), model.VideoAssetStatusDeleting) ||
		strings.EqualFold(strings.TrimSpace(source.Status), model.VideoAssetStatusDeleted) {
		return nil, nil, newUnifiedVideoMaterialError("asset_not_ready", "The source asset is not completed and cannot be transferred.", http.StatusConflict, nil)
	}
	if source.Status == model.VideoAssetStatusRepairing || source.Status == model.VideoAssetStatusRepairUnknown {
		// 存量修复仍由主记录租约协调，不能同时启动第二套缓存创建。
		return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The source asset restoration is still being confirmed. Please retry later.", http.StatusTooManyRequests, nil)
	}
	var binding *videoMaterialAssetBinding
	var probe *model.VideoAsset
	var transferErr *UnifiedVideoMaterialError
	failureLogged := false
	reconfirming := false
	waitingForConcurrentBinding := false
	for {
		if source.ID > 0 && (reconfirming || waitingForConcurrentBinding) {
			latest, found, err := model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
			if err != nil {
				transferErr = unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
				break
			}
			if !found || latest.Status == model.VideoAssetStatusDeleting || latest.Status == model.VideoAssetStatusDeleted {
				transferErr = unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
				break
			}
			source = latest
		}
		if source.Status == model.VideoAssetStatusRepairing || source.Status == model.VideoAssetStatusRepairUnknown {
			// 重新确认期间不能绕过另一个请求取得的主记录修复租约。
			transferErr = newUnifiedVideoMaterialError("asset_repair_in_progress", "The source asset restoration is still being confirmed. Please retry later.", http.StatusTooManyRequests, nil)
		} else {
			binding, probe, transferErr = getOrCreateTaskVideoAssetBinding(transferContext, channel, adapter, source, targetTokenID, library, videoMaterialAssetInput{
				Name: source.DisplayName, URL: source.SourceURL, AssetType: source.AssetType,
			}, requestID, reconfirming)
		}
		if transferErr == nil && source.ID > 0 && source.TokenID == targetTokenID {
			var confirmed bool
			previousVersion := source.BindingVersion
			source, confirmed, transferErr = confirmTaskVideoAssetPrimaryBinding(source, library.key, binding.UpstreamAssetID)
			if transferErr == nil && !confirmed {
				// WARNING: 版本变化不等于素材未就绪；在原请求预算内重新读取并确认，不能立即返回 429。
				reconfirming = true
				logger.LogInfo(ctx, fmt.Sprintf("video_asset_binding_reconfirm public_asset_id=%q target_channel_id=%d previous_version=%d current_version=%d upstream_asset_id=%q",
					source.PublicAssetID, channel.Id, previousVersion, source.BindingVersion, binding.UpstreamAssetID))
				transferErr = newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry the video task later.", http.StatusTooManyRequests, nil)
			}
		}
		if transferErr == nil {
			break
		}
		var adapterErr *videoMaterialAdapterError
		transientUpstream := errors.As(transferErr.Cause, &adapterErr) && (adapterErr.OutcomeUnknown || adapterErr.StatusCode >= http.StatusInternalServerError)
		unknownResult := transferErr.Code == "asset_repair_result_unknown"
		bindingConflict := errors.Is(transferErr.Cause, model.ErrVideoAssetBindingConflict)
		concurrentBinding := waitForConcurrentBinding && bindingConflict
		preparing := transferErr.Code == "asset_repair_in_progress" && (transferErr.Cause == nil || bindingConflict) &&
			(reconfirming || waitingForConcurrentBinding || unifiedVideoAssetReuploadStarted(transferState))
		if !transientUpstream && !unknownResult && !preparing && !concurrentBinding {
			break
		}
		delay := videoMaterialAssetRetryBaseDelay
		if concurrentBinding {
			// 本地版本冲突可能已经由并发请求解决，先续查最新绑定，再决定是否需要访问上游。
			if !waitingForConcurrentBinding {
				logger.LogInfo(ctx, fmt.Sprintf("video_asset_binding_wait public_asset_id=%q target_channel_id=%d reason=binding_conflict",
					source.PublicAssetID, channel.Id))
			}
			waitingForConcurrentBinding = true
			delay = taskVideoAssetTransferPollInterval
		}
		if transientUpstream || unknownResult {
			failure := transferErr
			if adapterErr != nil {
				failure = taskVideoAssetTransferAdapterError(adapterErr)
			}
			// 真实素材失败逐次保留；视频请求最终只返回准备中，不能用 429 覆盖上游的 502 审计。
			logTaskVideoAssetTransferMaterialLog(ctx, source, targetTokenID, channel, failure)
			failureLogged = true
		}
		if waitErr := waitUnifiedVideoMaterialAssetRefresh(ctx, delay); waitErr != nil {
			transferErr = newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is still being restored. Please retry the video task later.", http.StatusTooManyRequests, waitErr)
			break
		}
	}
	if transferErr != nil {
		result := "failed"
		if transferErr.Code == "asset_repair_in_progress" {
			result = "in_progress"
		}
		logTaskVideoAssetTransfer(ctx, source, targetTokenID, channel, result, "", transferErr.Code)
		if unifiedVideoAssetReuploadStarted(transferState) {
			transferErr.AutomaticReupload = true
			if !failureLogged || transferErr.Code != "asset_repair_in_progress" {
				logTaskVideoAssetTransferMaterialLog(ctx, source, targetTokenID, channel, transferErr)
			}
		}
		return nil, probe, transferErr
	}
	if unifiedVideoAssetReuploadStarted(transferState) {
		logTaskVideoAssetTransferMaterialLog(ctx, source, targetTokenID, channel, nil)
	}
	logTaskVideoAssetTransfer(ctx, source, targetTokenID, channel, "completed", binding.UpstreamAssetID, "")
	return binding, probe, nil
}

// confirmTaskVideoAssetPrimaryBinding 收敛本次上游确认与并发主绑定切换。
// 只有同一目标已激活时才认可并发完成；真实换绑必须交回调用方重新确认上游。
func confirmTaskVideoAssetPrimaryBinding(source *model.VideoAsset, libraryKey, confirmedAssetID string) (*model.VideoAsset, bool, *UnifiedVideoMaterialError) {
	cached, stateErr := reloadVideoAssetBinding(source.PublicAssetID, source.TokenID, libraryKey)
	if stateErr != nil {
		return source, false, stateErr
	}
	latest, found, err := model.GetVideoAssetByTokenAndPublicID(source.TokenID, source.PublicAssetID)
	if err != nil {
		return source, false, unifiedVideoMaterialStorageError("asset_get_failed", "The asset could not be queried. Please try again later.", err)
	}
	if !found || latest.Status == model.VideoAssetStatusDeleting || latest.Status == model.VideoAssetStatusDeleted {
		return source, false, unifiedVideoMaterialAssetNotFound("The asset does not exist or is not accessible.")
	}
	if cached.Status != model.VideoAssetBindingStatusActive || cached.UpstreamAssetID != confirmedAssetID {
		return latest, false, nil
	}
	if latest.BindingVersion != source.BindingVersion && !(latest.Status == model.VideoAssetStatusCompleted &&
		latest.ChannelID == cached.TargetChannelID && latest.Provider == cached.Provider &&
		latest.MaterialLibraryKey == cached.LibraryKey && latest.UpstreamAssetID == cached.UpstreamAssetID) {
		return latest, false, nil
	}
	// 保留模型层的版本、候选和租约条件；不能用重新读取到的旧快照覆盖并发失败或删除。
	synced, err := model.SyncVideoAssetPrimaryBinding(latest, cached)
	if err != nil {
		return latest, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The current asset binding could not be saved. Please try again later.", err)
	}
	return latest, synced, nil
}

func getOrCreateTaskVideoAssetBinding(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, source *model.VideoAsset, targetTokenID int, library *resolvedVideoMaterialLibrary, input videoMaterialAssetInput, requestID string, forceRefresh bool) (*videoMaterialAssetBinding, *model.VideoAsset, *UnifiedVideoMaterialError) {
	if library == nil || library.record == nil {
		return nil, nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, nil)
	}
	publicAssetID := model.NormalizeVideoAssetID(source.PublicAssetID)
	cached, found, err := getVideoAssetBindingForLibrary(publicAssetID, targetTokenID, channel, adapter, library)
	var bindingErr *UnifiedVideoMaterialError
	if errors.Is(err, model.ErrVideoAssetBindingConflict) {
		return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusTooManyRequests, err)
	}
	if err != nil {
		return nil, nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
	}
	// 同 Token 的主快照已在入口补齐；跨 Token 仅可复用原库身份一致的已完成素材。
	if !found && source.TokenID != targetTokenID && source.Status == model.VideoAssetStatusCompleted &&
		source.MaterialLibraryKey == library.key && source.ChannelID == channel.Id {
		cached, err = model.EnsureActiveVideoAssetBinding(source, targetTokenID, library.record.ID, library.key, channel.Id, adapter.Provider(), false)
		if err != nil && !errors.Is(err, model.ErrVideoAssetBindingConflict) {
			return nil, nil, unifiedVideoMaterialStorageError("asset_binding_create_failed", "The target asset binding could not be saved. Please try again later.", err)
		}
		cached, found, err = model.GetVideoAssetBinding(publicAssetID, targetTokenID, library.key)
		if err != nil {
			return nil, nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
		}
	}
	if !found {
		cached = &model.VideoAssetBinding{
			SourceAssetID:     publicAssetID,
			TargetTokenID:     targetTokenID,
			LibraryKey:        library.key,
			MaterialLibraryID: library.record.ID,
			TargetChannelID:   channel.Id,
			Provider:          adapter.Provider(),
			Status:            model.VideoAssetBindingStatusCreating,
		}
		if insertErr := model.InsertVideoAssetBinding(cached); insertErr != nil {
			cached, found, err = model.GetVideoAssetBinding(publicAssetID, targetTokenID, library.key)
			if err != nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
			}
			if !found || cached == nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_create_failed", "The target asset binding could not be saved. Please try again later.", insertErr)
			}
		}
	}
	// 最近一次已确认 Active 的上游 ID在短窗口内可直接复用；过期、异常或换库绑定仍走完整查询/重传流程。
	if !forceRefresh && cached.Status == model.VideoAssetBindingStatusActive && model.IsVideoAssetBindingCandidate(cached) &&
		isFreshTaskVideoAssetBinding(cached) {
		touched, touchErr := model.TouchVideoAssetBinding(cached.ID, cached.BindingVersion)
		if touchErr != nil {
			return nil, nil, unifiedVideoMaterialStorageError("asset_binding_touch_failed", "The target asset binding could not be updated. Please try again later.", touchErr)
		}
		if !touched {
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusTooManyRequests, model.ErrVideoAssetBindingConflict)
		}
		logTaskVideoAssetTransfer(ctx, source, targetTokenID, channel, "cache_reused", cached.UpstreamAssetID, "recent_active")
		return taskVideoAssetBindingFromModel(cached), source, nil
	}

	owner := strings.TrimSpace(requestID)
	if owner == "" {
		owner = "task-asset-binding"
	}
	owner += ":" + strings.ToLower(common.GetRandomString(12))
	if len(owner) > 128 {
		owner = owner[len(owner)-128:]
	}
	deadline := time.Now().Add(taskVideoAssetTransferPollTimeout)
	sourceURLFallbackAttempted := false
	processingFailureRetryAttempted := false
	for {
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being confirmed. Please retry later.", http.StatusTooManyRequests, ctx.Err())
		}
		timedOutCandidate := model.IsVideoAssetBindingTimedOutCandidate(cached)
		refreshFailedSource := taskVideoAssetBindingCanRefreshSource(cached)
		if cached.Status == model.VideoAssetBindingStatusFailed && !timedOutCandidate {
			if refreshFailedSource && sourceURLFallbackAttempted {
				return nil, nil, taskVideoAssetReuploadRequired(source.PublicAssetID)
			}
			if isRecoverableVideoMaterialProcessingFailure(cached.ErrorCode, cached.Error) {
				if processingFailureRetryAttempted {
					return nil, nil, taskVideoAssetSourceURLFallbackExhausted()
				}
				reset, resetErr := model.PrepareFailedVideoAssetBindingRetry(cached)
				if resetErr != nil {
					return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", resetErr)
				}
				if !reset {
					cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
					if bindingErr != nil {
						return nil, nil, bindingErr
					}
					continue
				}
				processingFailureRetryAttempted = true
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			if !refreshFailedSource && !taskVideoAssetBindingCanRetryCreate(cached) {
				return nil, nil, taskVideoAssetBindingFailure(adapter, taskVideoAssetBindingFromModel(cached), source.PublicAssetID)
			}
		}
		if cached.Status == model.VideoAssetBindingStatusPending && !model.IsVideoAssetBindingCandidate(cached) {
			// 首次 POST 仍在执行或结果未知时保留占位，按原创建时间累计超时，禁止当成重传重新创建。
			if timedOut, timeoutErr := expireVideoAssetBindingProcessing(ctx, source, channel, cached, ""); timeoutErr != nil {
				return nil, nil, timeoutErr
			} else if timedOut {
				return nil, nil, newUnifiedVideoMaterialError(model.VideoAssetErrorPollTimeout, cached.Error, http.StatusGatewayTimeout, nil)
			}
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The initial asset creation is still being confirmed. Please retry later.", http.StatusTooManyRequests, nil)
		}
		if cached.Status == model.VideoAssetBindingStatusDeleting {
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset binding is being updated. Please retry later.", http.StatusTooManyRequests, nil)
		}
		if cached.Status == model.VideoAssetBindingStatusUnknown {
			recovered, recoverErr := model.RecoverUnknownVideoAssetBinding(cached)
			if recoverErr != nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", recoverErr)
			}
			if recovered {
				logTaskVideoAssetTransfer(ctx, source, targetTokenID, channel, "recovered", "", "unknown_result")
			}
			cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
			if bindingErr != nil {
				return nil, nil, bindingErr
			}
			if cached.Status == model.VideoAssetBindingStatusUnknown {
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The previous asset creation result is being confirmed. Please retry later.", http.StatusTooManyRequests, nil)
			}
			continue
		}
		if (cached.Status == model.VideoAssetBindingStatusCreating || cached.Status == model.VideoAssetBindingStatusPending) &&
			cached.BindingLeaseUntil > common.GetTimestamp() && model.IsVideoAssetBindingCandidate(cached) {
			// 写租约只保护创建，不阻断候选查询；Active 只能按原候选、持有者和版本条件确认。
			probe := taskVideoAssetBindingProbe(source, channel, adapter.Provider(), taskVideoAssetBindingFromModel(cached))
			refreshed, adapterErr := refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, probe, false)
			current, stateErr := reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
			if stateErr != nil {
				return nil, probe, stateErr
			}
			if current.BindingVersion != cached.BindingVersion || current.BindingLeaseOwner != cached.BindingLeaseOwner ||
				current.UpstreamAssetID != cached.UpstreamAssetID || current.Status != cached.Status {
				cached = current
				continue
			}
			if adapterErr != nil {
				if ctx.Err() != nil {
					return nil, probe, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being confirmed. Please retry later.", http.StatusTooManyRequests, ctx.Err())
				}
				return nil, probe, taskVideoAssetTransferAdapterError(adapterErr)
			}
			if refreshed == nil || model.NormalizeVideoAssetID(refreshed.UpstreamAssetID) != cached.UpstreamAssetID {
				return nil, probe, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset binding result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			if taskVideoAssetBindingReady(refreshed) {
				completed, completeErr := model.CompleteVideoAssetBinding(cached.ID, cached.BindingLeaseOwner,
					refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, refreshed.RawResponse,
					refreshed.ErrorCode, refreshed.Error, cached.BindingVersion)
				if completeErr != nil {
					return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", completeErr)
				}
				if completed {
					return refreshed, probe, nil
				}
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
				if bindingErr != nil {
					return nil, probe, bindingErr
				}
				continue
			}
			if taskVideoAssetBindingFailed(refreshed) {
				return nil, probe, taskVideoAssetBindingFailure(adapter, refreshed, source.PublicAssetID)
			}
			// Pending 保留原租约，下面共用等待间隔；超时后下次请求仍续查这个 ID。
		}
		if (cached.Status == model.VideoAssetBindingStatusActive || timedOutCandidate) && model.IsVideoAssetBindingCandidate(cached) {
			probe := taskVideoAssetBindingProbe(source, channel, adapter.Provider(), taskVideoAssetBindingFromModel(cached))
			refreshed, adapterErr := refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, probe, false)
			if adapterErr != nil {
				// 旧缓存绑定只有在三次确认均为 NotFound 时才淘汰；
				// 其它错误保留绑定并把真实上游错误返回给任务调用方。
				if adapterErr.NotFound && !adapterErr.OutcomeUnknown {
					if _, staleErr := model.MarkVideoAssetBindingStale(cached.ID, cached.UpstreamAssetID, adapterErr.UpstreamCode, adapterErr.UpstreamMessage, cached.BindingVersion); staleErr != nil {
						return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", staleErr)
					}
					cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
					if bindingErr != nil {
						return nil, nil, bindingErr
					}
					continue
				}
				return nil, probe, taskVideoAssetTransferAdapterError(adapterErr)
			}
			if refreshed == nil || model.NormalizeVideoAssetID(refreshed.UpstreamAssetID) == "" {
				return nil, probe, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset binding result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			refreshed = mergeTaskVideoAssetBinding(cached, refreshed)
			if taskVideoAssetBindingFailed(refreshed) {
				if isRecoverableVideoMaterialProcessingFailure(refreshed.ErrorCode, refreshed.Error) {
					marked, markErr := model.MarkVideoAssetBindingStale(cached.ID, cached.UpstreamAssetID, refreshed.ErrorCode, refreshed.Error, cached.BindingVersion)
					if markErr != nil {
						return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", markErr)
					}
					if !marked {
						cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
						if bindingErr != nil {
							return nil, nil, bindingErr
						}
						continue
					}
					processingFailureRetryAttempted = true
					cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
					if bindingErr != nil {
						return nil, nil, bindingErr
					}
					continue
				}
				updated, updateErr := model.UpdateVideoAssetBindingVerification(cached.ID, channel.Id, adapter.Provider(), cached.UpstreamAssetID, refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, model.VideoAssetBindingStatusFailed, refreshed.RawResponse, refreshed.ErrorCode, refreshed.Error, 0, cached.BindingVersion)
				if updateErr != nil {
					return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", updateErr)
				}
				if !updated {
					cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
					if bindingErr != nil {
						return nil, probe, bindingErr
					}
					continue
				}
				return nil, probe, taskVideoAssetBindingFailure(adapter, refreshed, source.PublicAssetID)
			}
			if taskVideoAssetBindingReady(refreshed) {
				updated, updateErr := model.UpdateVideoAssetBindingVerification(cached.ID, channel.Id, adapter.Provider(), cached.UpstreamAssetID, refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, model.VideoAssetBindingStatusActive, refreshed.RawResponse, refreshed.ErrorCode, refreshed.Error, 0, cached.BindingVersion)
				if updateErr != nil {
					return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", updateErr)
				}
				if updated {
					return refreshed, probe, nil
				}
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			if timedOutCandidate {
				// 超时历史已经落库；继续查询同一 ID，不重开创建计时，也不反复写入超时日志。
				if waitErr := waitUnifiedVideoMaterialAssetRefresh(ctx, taskVideoAssetTransferPollInterval); waitErr != nil {
					return nil, probe, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being confirmed. Please retry later.", http.StatusTooManyRequests, waitErr)
				}
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
				if bindingErr != nil {
					return nil, probe, bindingErr
				}
				continue
			}
			updated, updateErr := model.UpdateVideoAssetBindingVerification(cached.ID, channel.Id, adapter.Provider(), cached.UpstreamAssetID, refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL, model.VideoAssetBindingStatusPending, refreshed.RawResponse, refreshed.ErrorCode, refreshed.Error, refreshed.NextPollAt, cached.BindingVersion)
			if updateErr != nil {
				return nil, probe, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", updateErr)
			}
			if !updated {
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
			if bindingErr != nil {
				return nil, nil, bindingErr
			}
			continue
		}

		claimed, claimedOK, claimErr := model.ClaimVideoAssetBinding(cached.ID, channel.Id, adapter.Provider(), owner, common.GetTimestamp()+int64(unifiedVideoAssetRepairLeaseDuration/time.Second), cached.BindingVersion)
		if claimErr != nil {
			return nil, nil, unifiedVideoMaterialStorageError("asset_binding_claim_failed", "The target asset binding could not be claimed. Please try again later.", claimErr)
		}
		if claimedOK {
			if model.IsVideoAssetBindingCandidate(claimed) {
				binding := taskVideoAssetBindingFromModel(claimed)
				candidateProbe := taskVideoAssetBindingProbe(source, channel, adapter.Provider(), binding)
				completed, recreate, waitErr := waitAndPersistTaskVideoAssetBinding(ctx, channel, adapter, claimed, owner, source, binding)
				if waitErr != nil {
					if waitErr.Code == model.VideoAssetErrorPollTimeout {
						// 累计超时只结束创建历史；当前请求在剩余预算内仍可续查，不能返回 504 卡住后续提交。
						cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
						if bindingErr != nil {
							return nil, candidateProbe, bindingErr
						}
						continue
					}
					return nil, candidateProbe, waitErr
				}
				if recreate {
					cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
					if bindingErr != nil {
						return nil, nil, bindingErr
					}
					if isRecoverableVideoMaterialProcessingFailure(cached.ErrorCode, cached.Error) {
						if processingFailureRetryAttempted {
							return nil, nil, taskVideoAssetSourceURLFallbackExhausted()
						}
						// 续查旧候选后恢复同样消耗一次预算，避免重建失败后再次创建。
						processingFailureRetryAttempted = true
					}
					continue
				}
				return completed, taskVideoAssetBindingProbe(source, channel, adapter.Provider(), completed), nil
			}

			if source.Status == model.VideoAssetBindingStatusPending && model.NormalizeVideoAssetID(source.UpstreamAssetID) == "" &&
				source.ChannelID == channel.Id && source.Provider == adapter.Provider() {
				legacyKey, _ := materialLibraryIdentity(adapter.Provider(), "physical", library.record.CompatibilityHash)
				if source.MaterialLibraryKey == "" || source.MaterialLibraryKey == library.key || source.MaterialLibraryKey == legacyKey {
					// 同用户另一 Token 也不能绕过原库首次创建的未知结果；其它库已有绑定仍按原流程复用。
					if _, err := model.ReleaseVideoAssetBindingLease(claimed.ID, owner); err != nil {
						return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", err)
					}
					return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The initial asset creation is still being confirmed. Please retry later.", http.StatusTooManyRequests, nil)
				}
			}

			// 取得创建租约后即进入重传编排，源地址校验等本地失败也需要留下重传失败记录。
			markUnifiedVideoAssetReuploadStarted(ctx)
			sourceURL, sourceErr := validateUnifiedVideoMaterialURL(input.URL)
			if refreshFailedSource || sourceErr != nil {
				// 已确认的历史下载拒绝直接刷新来源，避免再次向目标提交旧地址。
				sourceURLFallbackAttempted = true
				fallbackURL, fallbackErr := refreshTaskVideoAssetSourceURL(ctx, source, channel.Id)
				if fallbackErr != nil {
					logTaskVideoAssetSourceURLFallback(ctx, source, targetTokenID, channel, false, "source_detail_refresh_failed")
					errorCode, message := cached.ErrorCode, cached.Error
					if !refreshFailedSource {
						errorCode, message = "source_url_unavailable", sourceErr.Error()
					}
					if _, saveErr := model.FailVideoAssetBinding(claimed.ID, owner, model.VideoAssetBindingStatusFailed, errorCode, message, true); saveErr != nil {
						return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
					}
					return nil, nil, fallbackErr
				}
				sourceURL = fallbackURL
				logTaskVideoAssetSourceURLFallback(ctx, source, targetTokenID, channel, true, "source_detail_url")
			}
			input.URL = sourceURL
			var selectedGroup *model.VideoAssetGroup
			if source.GroupID > 0 {
				group, groupFound, groupLookupErr := model.GetVideoAssetGroupByTokenAndID(source.TokenID, source.GroupID)
				if groupLookupErr != nil {
					_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
					return nil, nil, unifiedVideoMaterialStorageError("asset_group_get_failed", "The asset group could not be queried. Please try again later.", groupLookupErr)
				}
				if !groupFound {
					_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
					return nil, nil, unifiedVideoMaterialNotFound("The asset group does not exist or is not accessible.")
				}
				// 目标组换绑可能触发上游建组，这是自动重传流程的一部分；
				// 在进入该编排前标记，确保建组失败也会留下重传素材日志和任务错误日志。
				markUnifiedVideoAssetReuploadStarted(ctx)
				var groupErr *UnifiedVideoMaterialError
				selectedGroup, groupErr = selectVideoAssetGroupMaterialBinding(ctx, group, channel, adapter, library, requestID)
				if groupErr != nil {
					_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
					return nil, nil, groupErr
				}
				input.UpstreamGroupID = selectedGroup.UpstreamGroupID
			}
			if source.GroupID <= 0 {
				// 无平台组时，兜底组可能由适配器创建；即使最终 CreateAsset 尚未执行，
				// 这仍属于任务触发的自动重传过程。
				markUnifiedVideoAssetReuploadStarted(ctx)
			}
			resolvedInput, fallbackErr := ensureVideoMaterialFallbackAssetGroup(ctx, adapter, channel, targetTokenID, input)
			if fallbackErr != nil {
				_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
				return nil, nil, fallbackErr
			}
			renewed, renewErr := model.RenewVideoAssetBindingLease(claimed.ID, owner, common.GetTimestamp()+int64(unifiedVideoAssetRepairLeaseDuration/time.Second))
			if renewErr != nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", renewErr)
			}
			if !renewed {
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusTooManyRequests, nil)
			}
			creation := &model.VideoAssetCreationAttempt{
				PublicAssetID: source.PublicAssetID, SourceVideoAssetID: source.ID, BindingID: claimed.ID,
				TargetTokenID: targetTokenID, MaterialLibraryID: library.record.ID, ChannelID: channel.Id,
				Provider: adapter.Provider(), Operation: model.VideoAssetCreationOperationTransfer, RequestID: requestID,
			}
			started, startErr := model.StartVideoAssetCreationAttempt(creation, owner, 0)
			if startErr != nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", startErr)
			}
			if !started {
				_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			claimed.CreationAttemptID = creation.ID
			claimed.CreateStartedAt = creation.CreateStartedAt
			retry := &videoAssetCreationRetry{attempt: creation, owner: owner}
			// 创建及其有限重试共享短于租约的时间上限，防止慢 POST 尚在执行时被另一请求接管。
			createCtx, cancelCreate := context.WithTimeout(ctx, unifiedVideoAssetRepairCreateTimeout)
			created, adapterErr := createVideoMaterialAssetWithRetry(createCtx, adapter, channel, resolvedInput, retry)
			var sourceRefreshErr *UnifiedVideoMaterialError
			if adapterErr != nil && !adapterErr.OutcomeUnknown && !retry.replayed && adapterErr.SourceURLDownloadFailed && !sourceURLFallbackAttempted {
				sourceURLFallbackAttempted = true
				var fallbackURL string
				fallbackURL, sourceRefreshErr = refreshTaskVideoAssetSourceURL(createCtx, source, channel.Id)
				if sourceRefreshErr == nil {
					input.URL = fallbackURL
					resolvedInput.URL = fallbackURL
					logTaskVideoAssetSourceURLFallback(ctx, source, targetTokenID, channel, true, "source_detail_url")
					// 这是基于上游明确拒绝的单次重传；结果未知时仍由
					// adapter.CreateAsset 的统一状态机处理，禁止再次盲目创建。
					if restartErr := retry.restart(adapterErr); restartErr != nil {
						adapterErr = restartErr
					} else {
						created, adapterErr = adapter.CreateAsset(withUnifiedVideoMaterialReplayLogging(createCtx), channel, resolvedInput)
					}
				} else {
					logTaskVideoAssetSourceURLFallback(ctx, source, targetTokenID, channel, false, "source_detail_refresh_failed")
				}
			}
			if adapterErr != nil && !retry.replayed && isTaskVideoAssetTransferRateLimit(adapterErr) {
				logTaskVideoAssetTransfer(ctx, source, targetTokenID, channel, "retry", adapterErr.UpstreamCode, "rate_limited")
				if retryErr := waitTaskVideoAssetTransferRetry(createCtx); retryErr != nil {
					cancelCreate()
					// 上游已明确拒绝，等待重试被取消不能遗留 creating 并在下一次变成未知写入。
					if _, saveErr := model.FailVideoAssetBinding(claimed.ID, owner, model.VideoAssetBindingStatusStale, adapterErr.UpstreamCode, adapterErr.Error(), true); saveErr != nil {
						return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
					}
					return nil, nil, taskVideoAssetTransferAdapterError(adapterErr)
				}
				if restartErr := retry.restart(adapterErr); restartErr != nil {
					adapterErr = restartErr
				} else {
					created, adapterErr = adapter.CreateAsset(withUnifiedVideoMaterialReplayLogging(createCtx), channel, resolvedInput)
				}
			}
			cancelCreate()
			claimed.CreationAttemptID = creation.ID
			claimed.CreateStartedAt = creation.CreateStartedAt
			if adapterErr != nil {
				status := model.VideoAssetBindingStatusFailed
				clearCandidate := true
				if adapterErr.OutcomeUnknown {
					status = model.VideoAssetBindingStatusUnknown
					clearCandidate = false
				} else if isTaskVideoAssetTransferRateLimit(adapterErr) || adapterErr.CapacityExhausted || adapterErr.RetryableCreate {
					// 已明确拒绝的瞬时失败只结束本次尝试，后续请求仍可争抢租约重试。
					status = model.VideoAssetBindingStatusStale
				}
				if _, saveErr := model.FailVideoAssetBinding(claimed.ID, owner, status, adapterErr.UpstreamCode, adapterErr.Error(), clearCandidate); saveErr != nil {
					return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
				}
				if !adapterErr.OutcomeUnknown && adapterErr.SourceURLDownloadFailed {
					if sourceRefreshErr != nil {
						return nil, nil, sourceRefreshErr
					}
					return nil, nil, taskVideoAssetReuploadRequired(source.PublicAssetID)
				}
				return nil, nil, taskVideoAssetTransferAdapterError(adapterErr)
			}
			if created == nil || model.NormalizeVideoAssetID(created.UpstreamAssetID) == "" {
				_, _ = model.FailVideoAssetBinding(claimed.ID, owner, model.VideoAssetBindingStatusUnknown, "", "upstream asset identity is missing", false)
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			created = mergeTaskVideoAssetBinding(claimed, created)
			saved, saveErr := model.SaveVideoAssetBindingCandidate(claimed.ID, owner, created.UpstreamRecordID, created.UpstreamAssetID, created.UpstreamAssetURL, created.RawResponse, created.ErrorCode, created.Error, created.NextPollAt)
			if saveErr != nil {
				return nil, nil, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
			}
			if !saved {
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
			}
			renewed, renewErr = model.RenewVideoAssetBindingLease(claimed.ID, owner, common.GetTimestamp()+int64(unifiedVideoAssetRepairLeaseDuration/time.Second))
			if renewErr != nil {
				return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is still being confirmed. Please retry later.", http.StatusTooManyRequests, renewErr)
			}
			if !renewed {
				// 候选可能已被并发查询确认；回读收敛，不能把正常完成误报成写入失败。
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				continue
			}
			if groupSyncErr := syncUnifiedVideoMaterialGroupBinding(ctx, selectedGroup, created); groupSyncErr != nil {
				_, _ = model.ReleaseVideoAssetBindingLease(claimed.ID, owner)
				return nil, nil, unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", groupSyncErr)
			}
			completed, recreate, waitErr := waitAndPersistTaskVideoAssetBinding(ctx, channel, adapter, claimed, owner, source, created)
			if waitErr != nil {
				return nil, taskVideoAssetBindingProbe(source, channel, adapter.Provider(), created), waitErr
			}
			if recreate {
				cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
				if bindingErr != nil {
					return nil, nil, bindingErr
				}
				if retry.replayed || sourceURLFallbackAttempted {
					// 限流、容量与下载地址兜底共享一次重放预算。
					if sourceURLFallbackAttempted || isVideoMaterialSourceURLDownloadFailed(cached.ErrorCode) {
						return nil, nil, taskVideoAssetReuploadRequired(source.PublicAssetID)
					}
					return nil, nil, taskVideoAssetSourceURLFallbackExhausted()
				}
				if isRecoverableVideoMaterialProcessingFailure(cached.ErrorCode, cached.Error) {
					if processingFailureRetryAttempted {
						return nil, nil, taskVideoAssetSourceURLFallbackExhausted()
					}
					processingFailureRetryAttempted = true
				}
				continue
			}
			return completed, taskVideoAssetBindingProbe(source, channel, adapter.Provider(), completed), nil
		}

		if !time.Now().Before(deadline) {
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being restored. Please retry the video task later.", http.StatusTooManyRequests, nil)
		}
		timer := time.NewTimer(taskVideoAssetTransferPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, nil, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being restored. Please retry the video task later.", http.StatusTooManyRequests, ctx.Err())
		case <-timer.C:
		}
		cached, bindingErr = reloadVideoAssetBinding(publicAssetID, targetTokenID, library.key)
		if bindingErr != nil {
			return nil, nil, bindingErr
		}
	}
}

// refreshTaskVideoAssetSourceURL 在原始源地址已明确失效后，从最近成功确认的历史绑定恢复下载地址。
// 本次只查询一个历史渠道，避免一次重传触发多个上游素材详情请求。
func refreshTaskVideoAssetSourceURL(ctx context.Context, source *model.VideoAsset, targetChannelID int) (string, *UnifiedVideoMaterialError) {
	var historyErr error
	if ctx.Err() == nil {
		var refreshedURL string
		refreshedURL, historyErr = refreshHistoricalVideoAssetSourceURL(ctx, source, targetChannelID)
		if historyErr == nil && refreshedURL != "" && refreshedURL != strings.TrimSpace(source.SourceURL) && ctx.Err() == nil {
			return refreshedURL, nil
		}
	}
	if ctx.Err() != nil || isTaskVideoAssetSourceQueryPending(historyErr) {
		return "", newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset source is still being checked. Please retry later.",
			http.StatusTooManyRequests, errVideoAssetSourcePending)
	}
	return "", taskVideoAssetReuploadRequired(source.PublicAssetID)
}

// refreshHistoricalVideoAssetSourceURL 批量检查本地候选配置，只向首个兼容的历史渠道发起详情查询。
func refreshHistoricalVideoAssetSourceURL(ctx context.Context, source *model.VideoAsset, targetChannelID int) (string, error) {
	bindings, err := model.ListVideoAssetRecoveryBindings(ctx, source, targetChannelID)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("video_asset_source_history_lookup_failed public_asset_id=%q target_channel_id=%d step=bindings", source.PublicAssetID, targetChannelID))
		return "", errVideoAssetSourcePending
	}
	if len(bindings) == 0 {
		return "", nil
	}
	channelIDs := make([]int, 0, len(bindings))
	for _, binding := range bindings {
		channelIDs = append(channelIDs, binding.TargetChannelID)
	}
	channels, err := model.GetChannelsByIdsContext(ctx, channelIDs)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("video_asset_source_history_lookup_failed public_asset_id=%q target_channel_id=%d step=channels", source.PublicAssetID, targetChannelID))
		return "", errVideoAssetSourcePending
	}
	channelsByID := make(map[int]*model.Channel, len(channels))
	for _, channel := range channels {
		channelsByID[channel.Id] = channel
	}
	for _, binding := range bindings {
		channel := channelsByID[binding.TargetChannelID]
		if channel == nil || channel.Status != common.ChannelStatusEnabled || model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "" {
			continue
		}
		adapter, err := resolveBoundVideoMaterialAdapter(channel, binding.Provider)
		if err != nil || binding.LibraryKey == "" || validateVideoAssetSourceLibrary(channel, adapter, binding.LibraryKey) != nil {
			continue
		}
		// 使用历史渠道自己的上游 ID，保留源 Token 与分组供适配器判断素材类型。
		probe := *source
		probe.ChannelID, probe.Provider = channel.Id, binding.Provider
		probe.MaterialLibraryKey = binding.LibraryKey
		probe.UpstreamRecordID, probe.UpstreamAssetID = binding.UpstreamRecordID, binding.UpstreamAssetID
		probe.UpstreamAssetURL, probe.RawResponse = "", ""
		logger.LogInfo(ctx, fmt.Sprintf("video_asset_source_history_lookup public_asset_id=%q source_channel_id=%d target_channel_id=%d",
			source.PublicAssetID, channel.Id, targetChannelID))
		refreshed, adapterErr := adapter.RefreshAsset(ctx, channel, &probe)
		if adapterErr != nil {
			return "", adapterErr
		}
		if refreshed == nil || model.NormalizeVideoAssetID(refreshed.UpstreamAssetID) != model.NormalizeVideoAssetID(binding.UpstreamAssetID) {
			return "", errVideoAssetSourcePending
		}
		if taskVideoAssetBindingFailed(refreshed) {
			// 历史素材已被上游明确标记失败时，当前候选不能恢复源地址，交给最终业务错误处理。
			return "", nil
		}
		if !taskVideoAssetBindingReady(refreshed) {
			return "", errVideoAssetSourcePending
		}
		refreshed = mergeTaskVideoAssetBinding(&binding, refreshed)
		refreshedAsset := *source
		refreshedAsset.ChannelID = channel.Id
		refreshedAsset.Provider = binding.Provider
		refreshedAsset.UpstreamRecordID = refreshed.UpstreamRecordID
		refreshedAsset.UpstreamAssetID = refreshed.UpstreamAssetID
		refreshedAsset.UpstreamAssetURL = refreshed.UpstreamAssetURL
		refreshedAsset.RawResponse = refreshed.RawResponse
		refreshedURL := strings.TrimSpace(UnifiedVideoMaterialAssetPublicURL(&refreshedAsset))
		if refreshedURL, err = validateUnifiedVideoMaterialURL(refreshedURL); err != nil {
			return "", err
		}
		updated, updateErr := model.UpdateVideoAssetBindingVerification(
			binding.ID, binding.TargetChannelID, binding.Provider, binding.UpstreamAssetID,
			refreshed.UpstreamRecordID, refreshed.UpstreamAssetID, refreshed.UpstreamAssetURL,
			model.VideoAssetBindingStatusActive, refreshed.RawResponse, refreshed.ErrorCode, refreshed.Error,
			0, binding.BindingVersion,
		)
		if updateErr != nil {
			return "", updateErr
		}
		if !updated {
			return "", errVideoAssetSourcePending
		}
		return refreshedURL, nil
	}
	return "", nil
}

var errVideoAssetSourcePending = errors.New("source asset detail status is pending")

func isTaskVideoAssetSourceQueryPending(err error) bool {
	if errors.Is(err, errVideoAssetSourcePending) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var adapterErr *videoMaterialAdapterError
	return errors.As(err, &adapterErr) && (adapterErr.OutcomeUnknown || adapterErr.QueryRetriesExhausted || adapterErr.StatusCode == http.StatusTooManyRequests || adapterErr.StatusCode >= http.StatusInternalServerError ||
		errors.Is(adapterErr.Cause, context.DeadlineExceeded) || errors.Is(adapterErr.Cause, context.Canceled))
}

// RefreshUnifiedVideoAssetURL 只读查询已授权素材的原渠道详情，不重传或更新素材映射。
// 调用方必须先校验素材访问权限；缺少可下载 URL 时由任务适配器决定是否使用源地址。
func RefreshUnifiedVideoAssetURL(ctx context.Context, source *model.VideoAsset) (string, error) {
	return refreshUnifiedVideoAssetURL(ctx, source, false)
}

func refreshUnifiedVideoAssetURL(ctx context.Context, source *model.VideoAsset, requireActive bool) (string, error) {
	if source == nil || source.ChannelID <= 0 || strings.TrimSpace(source.Provider) == "" ||
		model.NormalizeVideoAssetID(source.UpstreamAssetID) == "" {
		return "", fmt.Errorf("source asset upstream binding is incomplete")
	}
	sourceChannel, sourceAdapter, err := loadVideoMaterialChannelBinding(source.ChannelID, source.Provider)
	if err != nil {
		return "", err
	}
	if sourceChannel.Status != common.ChannelStatusEnabled || sourceChannel.ChannelInfo.IsMultiKey {
		return "", fmt.Errorf("source material channel is unavailable")
	}
	if err := validateVideoAssetSourceLibrary(sourceChannel, sourceAdapter, source.MaterialLibraryKey); err != nil {
		return "", err
	}
	return refreshVideoAssetDetailURL(ctx, source, sourceChannel, sourceAdapter, requireActive)
}

// validateVideoAssetSourceLibrary 禁止用更换后的渠道凭证查询旧素材 ID，兼容同凭证的旧库标识。
func validateVideoAssetSourceLibrary(channel *model.Channel, adapter videoMaterialAdapter, storedKey string) error {
	if storedKey == "" {
		return nil
	}
	compatibilityKey, err := adapter.MaterialLibraryIdentity(channel)
	if err != nil {
		return err
	}
	libraryKey, err := materialLibraryIdentity(adapter.Provider(), fmt.Sprint(channel.Id), compatibilityKey)
	if err != nil {
		return err
	}
	legacyKey, _ := materialLibraryIdentity(adapter.Provider(), "physical", compatibilityKey)
	if storedKey != libraryKey && storedKey != legacyKey {
		return fmt.Errorf("source material library has changed")
	}
	return nil
}

func refreshVideoAssetDetailURL(ctx context.Context, source *model.VideoAsset, channel *model.Channel, adapter videoMaterialAdapter, requireActive bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	binding, adapterErr := adapter.RefreshAsset(ctx, channel, source)
	if adapterErr != nil {
		return "", adapterErr
	}
	if binding == nil {
		return "", fmt.Errorf("source asset detail is empty")
	}
	if requireActive {
		if model.NormalizeVideoAssetID(binding.UpstreamAssetID) != model.NormalizeVideoAssetID(source.UpstreamAssetID) {
			return "", fmt.Errorf("source asset detail did not confirm the original asset ID")
		}
		if binding.Status == model.VideoAssetBindingStatusPending {
			return "", errVideoAssetSourcePending
		}
		if !taskVideoAssetBindingReady(binding) {
			return "", fmt.Errorf("source asset detail did not confirm the original active asset")
		}
	}
	refreshed := *source
	refreshed.UpstreamRecordID = binding.UpstreamRecordID
	refreshed.UpstreamAssetID = binding.UpstreamAssetID
	refreshed.UpstreamAssetURL = binding.UpstreamAssetURL
	refreshed.RawResponse = binding.RawResponse
	refreshed.Status = binding.Status
	refreshed.ErrorCode = binding.ErrorCode
	refreshed.Error = binding.Error
	refreshedURL := strings.TrimSpace(UnifiedVideoMaterialAssetPublicURL(&refreshed))
	refreshedURL, err := validateUnifiedVideoMaterialURL(refreshedURL)
	if err != nil {
		return "", fmt.Errorf("source asset detail does not contain a downloadable URL: %w", err)
	}
	return refreshedURL, nil
}

func taskVideoAssetSourceURLFallbackExhausted() *UnifiedVideoMaterialError {
	return newUnifiedVideoMaterialError(
		"asset_repair_failed",
		"The source asset could not be transferred to the target channel.",
		http.StatusBadGateway,
		nil,
	)
}

// taskVideoAssetBindingFailure 为明确的下载失败或审核拒绝返回可定位的业务错误。
func taskVideoAssetBindingFailure(adapter videoMaterialAdapter, binding *videoMaterialAssetBinding, publicAssetID string) *UnifiedVideoMaterialError {
	if binding != nil && (isVideoMaterialSourceURLDownloadFailed(binding.ErrorCode) || binding.ErrorCode == "source_url_unavailable") {
		return taskVideoAssetReuploadRequired(publicAssetID)
	}
	if classifier, ok := adapter.(videoMaterialAssetFailureClassifier); ok && binding != nil {
		if rejected := classifier.classifyAssetFailure(binding.ErrorCode, binding.Error); rejected != nil {
			materialErr := unifiedVideoMaterialUpstreamError("asset_repair_failed", "The input asset was rejected by content moderation.", rejected)
			materialErr.AssetRejected = true
			materialErr.PublicAssetID = publicAssetID
			return materialErr
		}
	}
	return taskVideoAssetSourceURLFallbackExhausted()
}

// taskVideoAssetReuploadRequired 只引用平台素材 ID，原始下载错误留在上游日志和创建记录中。
func taskVideoAssetReuploadRequired(publicAssetID string) *UnifiedVideoMaterialError {
	publicAssetID = model.NormalizeVideoAssetID(publicAssetID)
	materialErr := newUnifiedVideoMaterialError("asset_reupload_required",
		fmt.Sprintf("The source file for asset %q could not be downloaded. Please upload the asset again and replace its reference.", publicAssetID),
		http.StatusBadRequest, nil)
	materialErr.PublicAssetID = publicAssetID
	return materialErr
}

func logTaskVideoAssetSourceURLFallback(ctx context.Context, source *model.VideoAsset, targetTokenID int, channel *model.Channel, succeeded bool, reason string) {
	result := "failed"
	if succeeded {
		result = "started"
	}
	logTaskVideoAssetTransfer(ctx, source, targetTokenID, channel, "source_detail_fallback_"+result, "", reason)
}

func ensureTaskVideoAssetGroupBinding(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, group *model.VideoAssetGroup, library *resolvedVideoMaterialLibrary, requestID string) (string, *UnifiedVideoMaterialError) {
	if group == nil {
		return "", nil
	}
	if group.Status != model.VideoAssetGroupStatusActive {
		return "", newUnifiedVideoMaterialError("asset_group_not_active", "The asset group is not active.", http.StatusConflict, nil)
	}
	if library == nil || library.record == nil {
		return "", newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, nil)
	}
	binding, bindingFound, err := model.GetVideoAssetGroupMaterialBinding(group.ID, library.key)
	if err != nil {
		return "", unifiedVideoMaterialStorageError("asset_group_binding_lookup_failed", "The asset group binding could not be queried. Please try again later.", err)
	}
	if _, local := adapter.(videoMaterialLocalGroupProvider); local && group.GroupType == model.VideoAssetGroupTypeAIGC {
		if bindingFound && binding.Status == model.VideoAssetGroupBindingStatusActive && binding.UpstreamGroupID == "" &&
			binding.MaterialLibraryID == library.record.ID && binding.ChannelID == channel.Id && binding.Provider == adapter.Provider() {
			return "", nil
		}
		if _, err := model.EnsureLocalVideoAssetGroupMaterialBinding(group, library.record.ID, library.key, channel.Id, adapter.Provider()); err != nil {
			if errors.Is(err, model.ErrVideoAssetGroupBindingConflict) {
				return "", newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset group is still being restored. Please retry the video task later.", http.StatusTooManyRequests, nil)
			}
			return "", unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", err)
		}
		return "", nil
	}
	if !bindingFound {
		sourceChannel, sourceErr := model.GetChannelById(group.ChannelID, true)
		if sourceErr == nil && sourceChannel != nil {
			sourceAdapter := videoMaterialAdapterForChannel(sourceChannel)
			if sourceAdapter != nil && sourceAdapter.Provider() == group.Provider {
				sourceLibrary, libraryErr := resolveVideoMaterialLibrary(sourceChannel, sourceAdapter)
				if libraryErr == nil && sourceLibrary.key == library.key && strings.TrimSpace(group.UpstreamGroupID) != "" {
					binding, err = model.EnsureActiveVideoAssetGroupMaterialBinding(
						group, library.record.ID, library.key, channel.Id, adapter.Provider(), group.UpstreamGroupID,
					)
					primarySnapshotConflict := errors.Is(err, model.ErrVideoAssetGroupBindingConflict)
					if primarySnapshotConflict {
						// 旧组回填落后于并发重建时，最新目标快照仍是本次请求的正确来源。
						binding, bindingFound, err = model.GetVideoAssetGroupMaterialBinding(group.ID, library.key)
					}
					if err != nil {
						return "", unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", err)
					}
					if !primarySnapshotConflict {
						bindingFound = binding != nil
					}
				}
			}
		}
	}
	if bindingFound && binding.Status == model.VideoAssetGroupBindingStatusActive && strings.TrimSpace(binding.UpstreamGroupID) != "" {
		if binding.MaterialLibraryID != library.record.ID || binding.ChannelID != channel.Id || binding.Provider != adapter.Provider() {
			// 同一物理素材库可能由多个渠道访问，缓存 binding 的渠道投影必须
			// 与本次实际路由一致，否则占位写入会错误地认为组绑定已变化。
			binding, err = model.EnsureActiveVideoAssetGroupMaterialBinding(
				group, library.record.ID, library.key, channel.Id, adapter.Provider(), binding.UpstreamGroupID,
			)
			if errors.Is(err, model.ErrVideoAssetGroupBindingConflict) {
				binding, bindingFound, err = model.GetVideoAssetGroupMaterialBinding(group.ID, library.key)
			}
			if err != nil {
				return "", unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", err)
			}
		}
		if bindingFound && binding.Status == model.VideoAssetGroupBindingStatusActive && strings.TrimSpace(binding.UpstreamGroupID) != "" {
			return strings.TrimSpace(binding.UpstreamGroupID), nil
		}
		// 并发投影已进入恢复状态时继续走租约协调，不把正常 CAS 竞争转成内部 500。
	}
	// WARNING: 真人组必须已有该目标素材库的认证绑定，不能用普通建组伪造认证结果。
	if group.GroupType == model.VideoAssetGroupTypeLivenessFace {
		return "", newUnifiedVideoMaterialError("asset_group_transfer_unsupported", "Liveness face asset groups cannot be transferred without a verified target group binding.", http.StatusConflict, nil)
	}
	if !bindingFound {
		binding = &model.VideoAssetGroupMaterialBinding{
			GroupID: group.ID, LibraryKey: library.key, MaterialLibraryID: library.record.ID,
			ChannelID: channel.Id, Provider: adapter.Provider(), Status: model.VideoAssetGroupBindingStatusCreating,
		}
		if insertErr := model.InsertVideoAssetGroupMaterialBinding(binding); insertErr != nil {
			binding, bindingFound, err = model.GetVideoAssetGroupMaterialBinding(group.ID, library.key)
			if err != nil || !bindingFound || binding == nil {
				if err == nil {
					err = insertErr
				}
				return "", unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", err)
			}
		}
	}

	owner := strings.TrimSpace(requestID)
	if owner == "" {
		owner = "task-asset-group-binding"
	}
	owner += ":" + strings.ToLower(common.GetRandomString(12))
	if len(owner) > 128 {
		owner = owner[len(owner)-128:]
	}
	deadline := time.Now().Add(taskVideoAssetTransferPollTimeout)
	for {
		if binding.Status == model.VideoAssetGroupBindingStatusActive && strings.TrimSpace(binding.UpstreamGroupID) != "" {
			return strings.TrimSpace(binding.UpstreamGroupID), nil
		}
		if binding.Status == model.VideoAssetGroupBindingStatusUnknown {
			if _, recoverErr := model.RecoverUnknownVideoAssetGroupMaterialBinding(binding); recoverErr != nil {
				return "", unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", recoverErr)
			}
			binding, bindingFound, err = model.GetVideoAssetGroupMaterialBinding(group.ID, library.key)
			if err != nil || !bindingFound || binding == nil {
				return "", unifiedVideoMaterialStorageError("asset_group_binding_lookup_failed", "The asset group binding could not be queried. Please try again later.", err)
			}
			if binding.Status == model.VideoAssetGroupBindingStatusUnknown {
				return "", newUnifiedVideoMaterialError("asset_repair_in_progress", "The previous asset group creation result is being confirmed. Please retry later.", http.StatusTooManyRequests, nil)
			}
			continue
		}
		claimed, ok, claimErr := model.ClaimVideoAssetGroupMaterialBinding(
			binding.ID, channel.Id, library.record.ID, adapter.Provider(), owner,
			common.GetTimestamp()+int64(unifiedVideoAssetRepairLeaseDuration/time.Second),
		)
		if claimErr != nil {
			return "", unifiedVideoMaterialStorageError("asset_group_binding_claim_failed", "The target asset group could not be claimed. Please try again later.", claimErr)
		}
		if ok {
			started, startErr := model.MarkVideoAssetGroupMaterialBindingCreateStarted(claimed.ID, owner)
			if startErr != nil || !started {
				if startErr == nil {
					startErr = fmt.Errorf("target group create stage CAS was not applied")
				}
				return "", unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The target asset group could not be saved. Please try again later.", startErr)
			}
			upstreamGroupID, adapterErr := adapter.CreateGroup(ctx, channel, videoMaterialGroupInput{
				Name: group.Name, Description: group.Description, GroupType: group.GroupType,
			})
			if adapterErr != nil {
				status := model.VideoAssetGroupBindingStatusFailed
				if adapterErr.OutcomeUnknown {
					status = model.VideoAssetGroupBindingStatusUnknown
				}
				_, _ = model.FailVideoAssetGroupMaterialBinding(claimed.ID, owner, status, adapterErr.UpstreamCode, adapterErr.Error())
				return "", taskVideoAssetTransferAdapterError(adapterErr)
			}
			completed, completeErr := model.CompleteVideoAssetGroupMaterialBinding(claimed.ID, owner, upstreamGroupID)
			if completeErr != nil || !completed {
				if completeErr == nil {
					completeErr = fmt.Errorf("target group completion CAS was not applied")
				}
				return "", unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The target asset group could not be saved. Please try again later.", completeErr)
			}
			if waitErr := waitUnifiedVideoMaterialAssetRefresh(ctx, videoMaterialAssetInitialVerifyDelay); waitErr != nil {
				return "", newUnifiedVideoMaterialError("asset_group_create_failed", "The target asset group could not be confirmed. Please try again later.", http.StatusBadGateway, waitErr)
			}
			return strings.TrimSpace(upstreamGroupID), nil
		}
		if !time.Now().Before(deadline) {
			return "", newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset group is still being restored. Please retry the video task later.", http.StatusTooManyRequests, nil)
		}
		timer := time.NewTimer(taskVideoAssetTransferPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return "", newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset group is still being restored. Please retry the video task later.", http.StatusTooManyRequests, ctx.Err())
		case <-timer.C:
		}
		binding, bindingFound, err = model.GetVideoAssetGroupMaterialBinding(group.ID, library.key)
		if err != nil || !bindingFound || binding == nil {
			if err == nil {
				err = fmt.Errorf("target asset group binding disappeared")
			}
			return "", unifiedVideoMaterialStorageError("asset_group_binding_lookup_failed", "The asset group binding could not be queried. Please try again later.", err)
		}
	}
}

func reloadVideoAssetBinding(publicAssetID string, targetTokenID int, libraryKey string) (*model.VideoAssetBinding, *UnifiedVideoMaterialError) {
	binding, found, err := model.GetVideoAssetBinding(publicAssetID, targetTokenID, libraryKey)
	if err != nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", err)
	}
	if !found || binding == nil {
		return nil, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", fmt.Errorf("target asset binding disappeared"))
	}
	return binding, nil
}

func taskVideoAssetBindingFromModel(binding *model.VideoAssetBinding) *videoMaterialAssetBinding {
	if binding == nil {
		return nil
	}
	return &videoMaterialAssetBinding{
		UpstreamRecordID: binding.UpstreamRecordID,
		UpstreamAssetID:  binding.UpstreamAssetID,
		UpstreamAssetURL: binding.UpstreamAssetURL,
		Status:           binding.Status,
		RawResponse:      binding.RawResponse,
		ErrorCode:        binding.ErrorCode,
		Error:            binding.Error,
		NextPollAt:       binding.NextPollAt,
	}
}

func mergeTaskVideoAssetBinding(cached *model.VideoAssetBinding, binding *videoMaterialAssetBinding) *videoMaterialAssetBinding {
	if binding == nil {
		return nil
	}
	merged := *binding
	if strings.TrimSpace(merged.UpstreamRecordID) == "" && cached != nil {
		merged.UpstreamRecordID = cached.UpstreamRecordID
	}
	if strings.TrimSpace(merged.UpstreamAssetURL) == "" && model.NormalizeVideoAssetID(merged.UpstreamAssetID) != "" {
		merged.UpstreamAssetURL = model.VideoAssetURLPrefix + model.NormalizeVideoAssetID(merged.UpstreamAssetID)
	}
	return &merged
}

func taskVideoAssetBindingProbe(source *model.VideoAsset, channel *model.Channel, provider string, binding *videoMaterialAssetBinding) *model.VideoAsset {
	if source == nil || channel == nil || binding == nil {
		return nil
	}
	probe := *source
	// 查询对象仍代表源逻辑素材，其 GroupID只能按源 Token 读取；目标 Token隔离由绑定缓存负责。
	probe.ChannelID = channel.Id
	probe.Provider = provider
	probe.UpstreamRecordID = binding.UpstreamRecordID
	probe.UpstreamAssetID = binding.UpstreamAssetID
	probe.UpstreamAssetURL = binding.UpstreamAssetURL
	// 查询目标绑定时必须读取目标的协议快照，不能沿用源渠道的素材类型与响应。
	probe.RawResponse = binding.RawResponse
	probe.Status = binding.Status
	probe.ErrorCode, probe.Error, probe.NextPollAt = binding.ErrorCode, binding.Error, binding.NextPollAt
	return &probe
}

func waitAndPersistTaskVideoAssetBinding(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, cached *model.VideoAssetBinding, owner string, source *model.VideoAsset, binding *videoMaterialAssetBinding) (*videoMaterialAssetBinding, bool, *UnifiedVideoMaterialError) {
	ctx, cancel := context.WithTimeout(ctx, taskVideoAssetTransferPollTimeout)
	defer cancel()
	deadline := time.Now().Add(taskVideoAssetTransferPollTimeout)
	binding = mergeTaskVideoAssetBinding(cached, binding)
	// 本次创建已明确返回 Active 时可直接完成；从数据库恢复的 pending 候选仍须查询上游。
	initialCandidateCheck := !taskVideoAssetBindingReady(binding) && model.NormalizeVideoAssetID(binding.UpstreamAssetID) != ""
	for {
		if !initialCandidateCheck && taskVideoAssetBindingReady(binding) {
			saved, err := model.CompleteVideoAssetBinding(cached.ID, owner, binding.UpstreamRecordID, binding.UpstreamAssetID, binding.UpstreamAssetURL, binding.RawResponse, binding.ErrorCode, binding.Error, cached.BindingVersion)
			if err != nil {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", err)
			}
			if !saved {
				return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusTooManyRequests, nil)
			}
			binding.Status = model.VideoAssetBindingStatusActive
			return binding, false, nil
		}
		if taskVideoAssetBindingFailed(binding) {
			if isRecoverableVideoMaterialProcessingFailure(binding.ErrorCode, binding.Error) {
				saved, err := model.FailVideoAssetBinding(cached.ID, owner, model.VideoAssetBindingStatusStale, binding.ErrorCode, binding.Error, true)
				if err != nil {
					return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", err)
				}
				if !saved {
					return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusTooManyRequests, nil)
				}
				// 上游已明确返回 Failed 且没有可诊断原因；结束旧尝试并允许当前请求基于原始 URL重建一次。
				return nil, true, nil
			}
			saved, err := model.FailVideoAssetBinding(cached.ID, owner, model.VideoAssetBindingStatusFailed, binding.ErrorCode, binding.Error, isVideoMaterialSourceURLDownloadFailed(binding.ErrorCode))
			if err != nil {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", err)
			}
			if !saved {
				return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusTooManyRequests, nil)
			}
			if isVideoMaterialSourceURLDownloadFailed(binding.ErrorCode) {
				return nil, true, nil
			}
			return nil, false, taskVideoAssetBindingFailure(adapter, binding, source.PublicAssetID)
		}
		if !time.Now().Before(deadline) {
			_, _ = model.ReleaseVideoAssetBindingLease(cached.ID, owner)
			return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being restored. Please retry the video task later.", http.StatusTooManyRequests, nil)
		}

		probe := taskVideoAssetBindingProbe(source, channel, adapter.Provider(), binding)
		var refreshed *videoMaterialAssetBinding
		var adapterErr *videoMaterialAdapterError
		if initialCandidateCheck {
			refreshed, adapterErr = refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, probe, true)
			initialCandidateCheck = false
		} else {
			refreshed, adapterErr = adapter.RefreshAsset(ctx, channel, probe)
		}
		current, stateErr := reloadVideoAssetBinding(cached.SourceAssetID, cached.TargetTokenID, cached.LibraryKey)
		if stateErr != nil {
			return nil, false, stateErr
		}
		if current.BindingVersion != cached.BindingVersion || current.BindingLeaseOwner != owner {
			// 并发请求可确认同一候选；旧持有者收到迟到响应后只采用当前终态，不再写入。
			if current.Status == model.VideoAssetBindingStatusActive && current.UpstreamAssetID == binding.UpstreamAssetID {
				return taskVideoAssetBindingFromModel(current), false, nil
			}
			return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusTooManyRequests, nil)
		}
		if adapterErr != nil {
			// 查询失败不代表已创建素材失效；保留上游 ID和候选状态，避免下一次任务重复上传。
			if timedOut, timeoutErr := expireVideoAssetBindingProcessing(ctx, source, channel, cached, owner); timeoutErr != nil {
				return nil, false, timeoutErr
			} else if timedOut {
				return nil, false, newUnifiedVideoMaterialError(model.VideoAssetErrorPollTimeout, cached.Error, http.StatusGatewayTimeout, nil)
			}
			_, _ = model.ReleaseVideoAssetBindingLease(cached.ID, owner)
			return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being confirmed. Please retry the video task later.", http.StatusTooManyRequests, adapterErr)
		}
		if refreshed != nil {
			binding = mergeTaskVideoAssetBinding(cached, refreshed)
			if !taskVideoAssetBindingReady(binding) && !taskVideoAssetBindingFailed(binding) {
				if timedOut, timeoutErr := expireVideoAssetBindingProcessing(ctx, source, channel, cached, owner); timeoutErr != nil {
					return nil, false, timeoutErr
				} else if timedOut {
					return nil, false, newUnifiedVideoMaterialError(model.VideoAssetErrorPollTimeout, cached.Error, http.StatusGatewayTimeout, nil)
				}
			}
			saved, saveErr := model.SaveVideoAssetBindingCandidate(cached.ID, owner, binding.UpstreamRecordID, binding.UpstreamAssetID, binding.UpstreamAssetURL, binding.RawResponse, binding.ErrorCode, binding.Error, binding.NextPollAt)
			if saveErr != nil {
				return nil, false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be saved. Please try again later.", saveErr)
			}
			if !saved {
				current, stateErr := reloadVideoAssetBinding(cached.SourceAssetID, cached.TargetTokenID, cached.LibraryKey)
				if stateErr != nil {
					return nil, false, stateErr
				}
				if current.Status == model.VideoAssetBindingStatusActive && current.UpstreamAssetID == binding.UpstreamAssetID {
					return taskVideoAssetBindingFromModel(current), false, nil
				}
				return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry later.", http.StatusTooManyRequests, nil)
			}
			if taskVideoAssetBindingReady(binding) || taskVideoAssetBindingFailed(binding) {
				continue
			}
		}
		timer := time.NewTimer(taskVideoAssetTransferPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			_, _ = model.ReleaseVideoAssetBindingLease(cached.ID, owner)
			return nil, false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The target asset is still being restored. Please retry the video task later.", http.StatusTooManyRequests, ctx.Err())
		case <-timer.C:
		}
	}
}

func taskVideoAssetTransferAdapterError(adapterErr *videoMaterialAdapterError) *UnifiedVideoMaterialError {
	if adapterErr == nil {
		return newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, nil)
	}
	if adapterErr.OutcomeUnknown {
		return newUnifiedVideoMaterialError("asset_repair_result_unknown", "The target asset transfer result is unknown. Please retry the video task later.", http.StatusBadGateway, adapterErr)
	}
	return unifiedVideoMaterialUpstreamError("asset_repair_failed", "The source asset could not be transferred to the target channel.", adapterErr)
}

func taskVideoAssetBindingReady(binding *videoMaterialAssetBinding) bool {
	if binding == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(binding.Status)) {
	case model.VideoAssetStatusCompleted, "active", "success", "succeeded":
		return model.NormalizeVideoAssetID(binding.UpstreamAssetID) != ""
	default:
		return false
	}
}

func taskVideoAssetBindingFailed(binding *videoMaterialAssetBinding) bool {
	if binding == nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(binding.Status)) {
	case "failed", model.VideoAssetStatusStale, model.VideoAssetStatusRepairFailed, model.VideoAssetStatusDeleted:
		return true
	default:
		return false
	}
}

// isRecoverableVideoMaterialProcessingFailure 只放行“上游明确给出 Failed，但没有实际原因”的状态。
// 有明确错误码、源地址下载失败、审核拒绝等业务失败仍按原终态处理，避免无边界重传。
func isRecoverableVideoMaterialProcessingFailure(errorCode, errorMessage string) bool {
	errorCode = strings.ToLower(strings.TrimSpace(errorCode))
	errorMessage = strings.ToLower(strings.TrimSpace(errorMessage))
	if errorCode == "" && errorMessage == "" {
		return true
	}
	return errorCode == "asset_processing_failed" &&
		(errorMessage == "" || errorMessage == "asset processing failed")
}

func isFreshTaskVideoAssetBinding(binding *model.VideoAssetBinding) bool {
	if binding == nil || binding.Status != model.VideoAssetBindingStatusActive ||
		!model.IsVideoAssetBindingCandidate(binding) || binding.LastVerifiedAt <= 0 {
		return false
	}
	age := common.GetTimestamp() - binding.LastVerifiedAt
	return age >= 0 && age <= int64(videoMaterialAssetBindingFreshness/time.Second)
}

func taskVideoAssetUpstreamURL(binding *videoMaterialAssetBinding) string {
	if binding == nil {
		return ""
	}
	if upstreamAssetID := model.NormalizeVideoAssetID(binding.UpstreamAssetID); upstreamAssetID != "" {
		return model.VideoAssetURLPrefix + upstreamAssetID
	}
	return ""
}

// taskVideoAssetBindingCanRetryCreate 兼容历史限流失败；无原因的 processing failed 由单独的恢复分支处理。
// 其它 failed 不能仅凭状态放开，否则会重放超时、审核失败或未知写入。
func taskVideoAssetBindingCanRetryCreate(binding *model.VideoAssetBinding) bool {
	return binding != nil && binding.Status == model.VideoAssetBindingStatusFailed && !binding.IsPrimary &&
		binding.CreateStartedAt == 0 && strings.TrimSpace(binding.UpstreamRecordID) == "" &&
		model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "" &&
		isTaskVideoAssetTransferRateLimit(&videoMaterialAdapterError{UpstreamCode: binding.ErrorCode})
}

// taskVideoAssetBindingCanRefreshSource 只重开已被明确拒绝、没有目标候选的跨渠道创建。
func taskVideoAssetBindingCanRefreshSource(binding *model.VideoAssetBinding) bool {
	return binding.Status == model.VideoAssetBindingStatusFailed && !binding.IsPrimary &&
		binding.CreateStartedAt == 0 && strings.TrimSpace(binding.UpstreamRecordID) == "" &&
		model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "" &&
		(isVideoMaterialSourceURLDownloadFailed(binding.ErrorCode) || binding.ErrorCode == "source_url_unavailable")
}

func isTaskVideoAssetTransferRateLimit(err *videoMaterialAdapterError) bool {
	if err == nil || err.OutcomeUnknown {
		return false
	}
	if err.StatusCode == http.StatusTooManyRequests {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(err.UpstreamCode)) {
	case "quotawriteqpmexceeded", "ratelimitexceeded", "toomanyrequests":
		return true
	default:
		return false
	}
}

func waitTaskVideoAssetTransferRetry(ctx context.Context) error {
	timer := time.NewTimer(taskVideoAssetTransferRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func logTaskVideoAssetTransfer(ctx context.Context, source *model.VideoAsset, targetTokenID int, channel *model.Channel, result, upstreamAssetID, reason string) {
	if source == nil || channel == nil {
		return
	}
	logger.LogInfo(ctx, fmt.Sprintf(
		"video_asset_transfer source_token_id=%d target_token_id=%d public_asset_id=%q source_channel_id=%d target_channel_id=%d result=%q upstream_asset_id=%q reason=%q",
		source.TokenID, targetTokenID, model.NormalizeVideoAssetID(source.PublicAssetID), source.ChannelID, channel.Id, result, model.NormalizeVideoAssetID(upstreamAssetID), reason,
	))
}

func logTaskVideoAssetTransferMaterialLog(ctx context.Context, source *model.VideoAsset, targetTokenID int, channel *model.Channel, transferErr *UnifiedVideoMaterialError) {
	action := "ReuploadAsset"
	if transferErr != nil && transferErr.Code == model.VideoAssetErrorPollTimeout {
		action = "AssetPollTimeout"
	}
	logVideoAssetMaterialLog(ctx, source, targetTokenID, channel, action, transferErr)
}

// logVideoAssetMaterialLog 复用自动重传与查询超时的日志写入，日志故障不影响素材状态。
func logVideoAssetMaterialLog(ctx context.Context, source *model.VideoAsset, targetTokenID int, channel *model.Channel, action string, transferErr *UnifiedVideoMaterialError) {
	if source == nil || channel == nil || targetTokenID <= 0 {
		return
	}
	requestID := requestIDFromContext(ctx)
	if requestID == "" {
		requestID = common.NewRequestId()
	}
	suffix, path := ":reupload:", "/internal/unified/video-assets/reupload"
	if action == "AssetPollTimeout" {
		suffix, path = ":poll-timeout:", "/api/v3/?Action=GetAsset"
	}
	// WARNING: request_id 仍是素材日志主键；同一请求可包含多个素材及操作，内部键必须保持唯一。
	// 服务日志上下文保留原始请求 ID，管理接口将内部唯一键作为 log_id 单独返回。
	logID := requestID + suffix + model.NormalizeVideoAssetID(source.PublicAssetID)
	if action == "ReuploadAsset" && transferErr != nil && transferErr.StatusCode >= http.StatusInternalServerError {
		// 同一视频请求内可能多次重试；每次真实失败需要独立主键，后续成功也不能覆盖失败审计。
		logID += ":" + strings.ToLower(common.GetRandomString(12))
	}
	provider := channelProviderForTransferLog(channel)
	if provider == "" {
		provider = source.Provider
	}
	entry := &model.VideoMaterialLog{
		RequestID:     logID,
		CreatedAt:     time.Now().Unix(),
		UserID:        source.UserID,
		TokenID:       targetTokenID,
		ChannelID:     channel.Id,
		ChannelName:   channel.Name,
		Provider:      provider,
		Mode:          model.VideoMaterialLogModeUnified,
		Action:        action,
		Method:        "POST",
		Path:          path,
		PublicAssetID: model.NormalizeVideoAssetID(source.PublicAssetID),
		StatusCode:    http.StatusOK,
		Outcome:       model.VideoMaterialLogOutcomeSuccess,
		SourceURL:     strings.TrimSpace(source.SourceURL),
	}
	if transferErr != nil {
		entry.StatusCode = transferErr.StatusCode
		if entry.StatusCode == 0 {
			entry.StatusCode = http.StatusBadGateway
		}
		entry.Outcome = model.VideoMaterialLogOutcomeFailure
		entry.ErrorCode = transferErr.Code
		entry.ErrorMessage = transferErr.Message
		var adapterErr *videoMaterialAdapterError
		if errors.As(transferErr.Cause, &adapterErr) && adapterErr.StatusCode >= http.StatusInternalServerError {
			entry.ErrorCode, entry.ErrorMessage = VideoMaterialPublicErrorText(adapterErr.UpstreamCode, adapterErr.UpstreamMessage, entry.ErrorCode, entry.ErrorMessage)
			entry.StatusCode = adapterErr.StatusCode
		}
	}
	gopool.Go(func() {
		logCtx, cancel := context.WithTimeout(context.WithValue(context.Background(), common.RequestIdKey, requestID), 2*time.Second)
		defer cancel()
		// 自动重传只接收普通 context，需补齐用户名，避免运营页面只能显示用户 ID。
		if username, err := model.GetUsernameById(entry.UserID, false); err != nil {
			logger.LogWarn(logCtx, fmt.Sprintf("load automatic video asset reupload username failed user_id=%d err=%v", entry.UserID, err))
		} else {
			entry.Username = username
		}
		if err := model.InsertVideoMaterialLog(logCtx, entry); err != nil {
			logger.LogWarn(logCtx, fmt.Sprintf("record automatic video asset reupload log failed: %v", err))
		}
	})
}

func channelProviderForTransferLog(channel *model.Channel) string {
	if channel == nil {
		return ""
	}
	if provider, ok := UnifiedVideoMaterialProviderForChannel(channel); ok {
		return provider
	}
	return ""
}
