package service

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const (
	unifiedVideoAssetRepairLeaseDuration = 60 * time.Second
	unifiedVideoAssetRepairCreateTimeout = 45 * time.Second
	unifiedVideoAssetRepairWaitTimeout   = 10 * time.Second
	unifiedVideoAssetRepairPollTimeout   = 15 * time.Second
	unifiedVideoAssetRepairPollInterval  = 300 * time.Millisecond
	maxUnifiedVideoAssetRepairsPerTask   = 16
	legacyTurboGroupRepairFailure        = "upstream asset repair failed"
	legacyTurboGroupRepairRetryFailure   = "upstream asset repair failed after group recovery retry"
)

type unifiedVideoAssetRepairLog struct {
	Event         string `json:"event"`
	RequestID     string `json:"request_id,omitempty"`
	TokenID       int    `json:"token_id"`
	ChannelID     int    `json:"channel_id"`
	PublicAssetID string `json:"public_asset_id"`
	OldAssetID    string `json:"old_upstream_asset_id,omitempty"`
	NewAssetID    string `json:"new_upstream_asset_id,omitempty"`
	Result        string `json:"result"`
	Error         string `json:"error,omitempty"`
}

// RepairUnifiedTurboVideoAssets 在统一任务入口收到明确的素材失效错误后修复 Turbo 素材绑定。
// 仅处理当前 Token 通过统一 Action 或历史素材门面实际上传并登记过的素材。
// expectedBindings 的键是平台素材 ID，值是本次任务首次提交时使用的上游素材 ID。
func RepairUnifiedTurboVideoAssets(ctx context.Context, tokenID, channelID int, expectedBindings map[string]string, requestID string) (bool, *UnifiedVideoMaterialError) {
	if ctx == nil {
		ctx = context.Background()
	}
	if strings.TrimSpace(requestIDFromContext(ctx)) == "" && strings.TrimSpace(requestID) != "" {
		ctx = context.WithValue(ctx, common.RequestIdKey, strings.TrimSpace(requestID))
	}
	ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "RepairAsset")
	if tokenID <= 0 || channelID <= 0 || len(expectedBindings) == 0 || len(expectedBindings) > maxUnifiedVideoAssetRepairsPerTask {
		return false, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid video asset repair request"))
	}

	publicAssetIDs := make([]string, 0, len(expectedBindings))
	normalizedExpected := make(map[string]string, len(expectedBindings))
	for publicAssetID, upstreamAssetID := range expectedBindings {
		publicAssetID = model.NormalizeVideoAssetID(publicAssetID)
		upstreamAssetID = model.NormalizeVideoAssetID(upstreamAssetID)
		if publicAssetID == "" || upstreamAssetID == "" {
			return false, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid video asset repair binding"))
		}
		if _, exists := normalizedExpected[publicAssetID]; exists {
			continue
		}
		normalizedExpected[publicAssetID] = upstreamAssetID
		publicAssetIDs = append(publicAssetIDs, publicAssetID)
	}
	sort.Strings(publicAssetIDs)

	assets, err := model.GetRepairableTurboVideoAssetsByTokenAndPublicIDs(tokenID, publicAssetIDs)
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_repair_lookup_failed", "素材恢复失败，请稍后重试。", err)
	}
	if len(assets) != len(publicAssetIDs) {
		return false, unifiedVideoMaterialNotFound("一个或多个素材不存在或无权访问。")
	}
	assetsByID := make(map[string]*model.VideoAsset, len(assets))
	groupIDs := make([]int, 0, len(assets))
	seenGroupIDs := make(map[int]struct{}, len(assets))
	for _, asset := range assets {
		if asset.ChannelID != channelID || asset.Provider != model.VideoAssetProviderTurboVideo {
			return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "素材绑定的渠道已发生变化，请重新上传素材。", http.StatusConflict, nil)
		}
		assetsByID[asset.PublicAssetID] = asset
		if asset.GroupID > 0 {
			if _, exists := seenGroupIDs[asset.GroupID]; exists {
				continue
			}
			seenGroupIDs[asset.GroupID] = struct{}{}
			groupIDs = append(groupIDs, asset.GroupID)
		}
	}

	groups, err := model.GetVideoAssetGroupsByTokenAndIDs(tokenID, groupIDs)
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_repair_group_lookup_failed", "素材恢复失败，请稍后重试。", err)
	}
	groupsByID := make(map[int]*model.VideoAssetGroup, len(groups))
	for _, group := range groups {
		if group.ChannelID == channelID && group.Provider == model.VideoAssetProviderTurboVideo && group.Status == model.VideoAssetGroupStatusActive {
			groupsByID[group.ID] = group
		}
	}
	if len(groupsByID) != len(groupIDs) {
		return false, newUnifiedVideoMaterialError("asset_group_not_active", "素材组当前不可用，请重新创建素材组和素材。", http.StatusConflict, nil)
	}

	channel, err := model.GetChannelById(channelID, true)
	if err != nil || channel.Status != common.ChannelStatusEnabled || channel.Type != constant.ChannelTypeTurboVideo {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "素材绑定的渠道当前不可用，请联系平台运营。", http.StatusConflict, err)
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "素材绑定的渠道当前不可用，请联系平台运营。", http.StatusConflict, nil)
	}
	if err := adapter.ValidateChannel(channel); err != nil {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "素材绑定的渠道当前不可用，请联系平台运营。", http.StatusConflict, err)
	}

	leaseOwner := strings.TrimSpace(requestID) + ":" + strings.ToLower(common.GetRandomString(12))
	if len(leaseOwner) > 128 {
		leaseOwner = leaseOwner[len(leaseOwner)-128:]
	}
	repaired := false
	for _, publicAssetID := range publicAssetIDs {
		asset := assetsByID[publicAssetID]
		expectedUpstreamAssetID := normalizedExpected[publicAssetID]
		currentUpstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID)
		if currentUpstreamAssetID != expectedUpstreamAssetID {
			if asset.Status == model.VideoAssetStatusCompleted && currentUpstreamAssetID != "" {
				repaired = true
				continue
			}
			return false, newUnifiedVideoMaterialError("asset_repair_state_changed", "素材状态已发生变化，请重试视频任务。", http.StatusConflict, nil)
		}
		legacyGroupRecoveryRetry := false
		if asset.Status == model.VideoAssetStatusRepairFailed && strings.TrimSpace(asset.Error) == legacyTurboGroupRepairFailure {
			requeued, requeueErr := model.RequeueFailedVideoAssetRepair(asset.TokenID, asset.PublicAssetID, asset.ChannelID, asset.Provider, expectedUpstreamAssetID, asset.BindingVersion, legacyTurboGroupRepairFailure)
			if requeueErr != nil {
				return false, unifiedVideoMaterialStorageError("asset_repair_claim_failed", "素材恢复失败，请稍后重试。", requeueErr)
			}
			if requeued {
				asset.Status = model.VideoAssetStatusStale
				asset.Error = ""
			} else {
				latest, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
				if lookupErr != nil {
					return false, unifiedVideoMaterialStorageError("asset_repair_lookup_failed", "素材恢复失败，请稍后重试。", lookupErr)
				}
				if !found {
					return false, unifiedVideoMaterialNotFound("素材不存在或无权访问。")
				}
				latestUpstreamAssetID := model.NormalizeVideoAssetID(latest.UpstreamAssetID)
				if latestUpstreamAssetID != expectedUpstreamAssetID {
					if latest.Status == model.VideoAssetStatusCompleted && latestUpstreamAssetID != "" {
						repaired = true
						continue
					}
					return false, newUnifiedVideoMaterialError("asset_repair_state_changed", "素材状态已发生变化，请重试视频任务。", http.StatusConflict, nil)
				}
				asset = latest
				assetsByID[publicAssetID] = latest
			}
			legacyGroupRecoveryRetry = true
		}
		if asset.Status == model.VideoAssetStatusRepairFailed || asset.Status == model.VideoAssetStatusRepairUnknown {
			return false, newUnifiedVideoMaterialError("asset_reupload_required", "素材恢复失败，请重新上传素材。", http.StatusConflict, nil)
		}

		if asset.Status != model.VideoAssetStatusRepairing {
			binding, adapterErr := adapter.RefreshAsset(ctx, channel, asset)
			if adapterErr != nil && !adapterErr.NotFound {
				return false, newUnifiedVideoMaterialError("asset_repair_check_failed", "素材状态确认失败，请稍后重试。", http.StatusBadGateway, adapterErr)
			}
			if adapterErr == nil && binding == nil {
				return false, newUnifiedVideoMaterialError("asset_repair_check_failed", "素材状态确认失败，请稍后重试。", http.StatusBadGateway, fmt.Errorf("upstream asset lookup returned an empty binding"))
			}
		}

		// 任务创建接口已经用精确素材 ID确认该绑定不可用于生成。素材详情接口可能仍返回陈旧的 Active，
		// 因此 GET 仅用于排除网络/服务端不确定性，不能反向否决任务端的明确失效结论。
		assetRepaired, repairErr := repairUnifiedTurboVideoAsset(ctx, channel, adapter, groupsByID[asset.GroupID], asset, expectedUpstreamAssetID, leaseOwner, requestID, legacyGroupRecoveryRetry)
		if repairErr != nil {
			return false, repairErr
		}
		repaired = repaired || assetRepaired
	}
	return repaired, nil
}

func repairUnifiedTurboVideoAsset(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, group *model.VideoAssetGroup, snapshot *model.VideoAsset, expectedUpstreamAssetID, leaseOwner, requestID string, legacyGroupRecoveryRetry bool) (bool, *UnifiedVideoMaterialError) {
	leaseUntil := common.GetTimestamp() + int64(unifiedVideoAssetRepairLeaseDuration/time.Second)
	asset, claimed, err := model.ClaimVideoAssetRepair(snapshot.TokenID, snapshot.PublicAssetID, snapshot.ChannelID, snapshot.Provider, expectedUpstreamAssetID, snapshot.BindingVersion, leaseOwner, leaseUntil)
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_repair_claim_failed", "素材恢复失败，请稍后重试。", err)
	}
	if !claimed {
		latest, waitErr := waitForUnifiedVideoAssetRepair(ctx, snapshot.TokenID, snapshot.PublicAssetID, snapshot.BindingVersion)
		if waitErr != nil {
			return false, waitErr
		}
		if latest != nil && latest.BindingVersion > snapshot.BindingVersion && latest.Status == model.VideoAssetStatusCompleted && model.NormalizeVideoAssetID(latest.UpstreamAssetID) != "" {
			return true, nil
		}
		if latest != nil && latest.Status == model.VideoAssetStatusRepairUnknown {
			return false, newUnifiedVideoMaterialError("asset_reupload_required", "素材恢复结果未知，请重新上传素材。", http.StatusConflict, nil)
		}
		if latest != nil && latest.Status == model.VideoAssetStatusRepairFailed {
			return false, newUnifiedVideoMaterialError("asset_reupload_required", "素材恢复失败，请重新上传素材。", http.StatusConflict, nil)
		}
		return false, newUnifiedVideoMaterialError("asset_repair_in_progress", "素材正在恢复，请稍后重试视频任务。", http.StatusConflict, nil)
	}

	logUnifiedVideoAssetRepair(ctx, unifiedVideoAssetRepairLog{
		Event:         "video_asset_repair",
		RequestID:     requestID,
		TokenID:       snapshot.TokenID,
		ChannelID:     snapshot.ChannelID,
		PublicAssetID: snapshot.PublicAssetID,
		OldAssetID:    expectedUpstreamAssetID,
		Result:        "claimed",
	})

	binding, repairErr := resumeOrCreateUnifiedTurboVideoAsset(ctx, channel, adapter, group, asset, leaseOwner, legacyGroupRecoveryRetry)
	if repairErr != nil {
		logUnifiedVideoAssetRepair(ctx, unifiedVideoAssetRepairLog{
			Event:         "video_asset_repair",
			RequestID:     requestID,
			TokenID:       snapshot.TokenID,
			ChannelID:     snapshot.ChannelID,
			PublicAssetID: snapshot.PublicAssetID,
			OldAssetID:    expectedUpstreamAssetID,
			Result:        "failed",
			Error:         repairErr.Code,
		})
		return false, repairErr
	}

	completed, err := model.CompleteVideoAssetRepair(snapshot.TokenID, snapshot.PublicAssetID, leaseOwner, snapshot.BindingVersion, model.VideoAssetRepairBinding{
		UpstreamRecordID: binding.UpstreamRecordID,
		UpstreamAssetID:  binding.UpstreamAssetID,
		UpstreamAssetURL: binding.UpstreamAssetURL,
		Status:           binding.Status,
		RawResponse:      binding.RawResponse,
		Error:            binding.Error,
	})
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", err)
	}
	if !completed {
		latest, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(snapshot.TokenID, snapshot.PublicAssetID)
		if lookupErr != nil {
			return false, unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", lookupErr)
		}
		if found && latest.BindingVersion > snapshot.BindingVersion && latest.Status == model.VideoAssetStatusCompleted {
			return true, nil
		}
		return false, unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", fmt.Errorf("asset repair binding CAS was not applied"))
	}

	logUnifiedVideoAssetRepair(ctx, unifiedVideoAssetRepairLog{
		Event:         "video_asset_repair",
		RequestID:     requestID,
		TokenID:       snapshot.TokenID,
		ChannelID:     snapshot.ChannelID,
		PublicAssetID: snapshot.PublicAssetID,
		OldAssetID:    expectedUpstreamAssetID,
		NewAssetID:    model.NormalizeVideoAssetID(binding.UpstreamAssetID),
		Result:        "completed",
	})
	return true, nil
}

func resumeOrCreateUnifiedTurboVideoAsset(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, group *model.VideoAssetGroup, asset *model.VideoAsset, leaseOwner string, legacyGroupRecoveryRetry bool) (*videoMaterialAssetBinding, *UnifiedVideoMaterialError) {
	var binding *videoMaterialAssetBinding
	if candidateID := model.NormalizeVideoAssetID(asset.RepairUpstreamAssetID); candidateID != "" {
		binding = &videoMaterialAssetBinding{
			UpstreamRecordID: asset.RepairUpstreamRecordID,
			UpstreamAssetID:  candidateID,
			UpstreamAssetURL: asset.RepairUpstreamAssetURL,
			Status:           "pending",
		}
		candidate := *asset
		candidate.UpstreamRecordID = asset.RepairUpstreamRecordID
		candidate.UpstreamAssetID = candidateID
		candidate.UpstreamAssetURL = asset.RepairUpstreamAssetURL
		refreshed, adapterErr := adapter.RefreshAsset(ctx, channel, &candidate)
		if adapterErr != nil {
			if adapterErr.NotFound {
				return nil, failUnifiedTurboVideoAssetRepair(asset, leaseOwner, "upstream replacement asset was not found", adapterErr)
			}
			return nil, pauseUnifiedTurboVideoAssetRepair(asset, leaseOwner, adapterErr)
		}
		if refreshed != nil {
			binding = refreshed
		}
		if binding != nil && (binding.Status == "failed" || binding.Status == model.VideoAssetStatusStale) {
			return nil, failUnifiedTurboVideoAssetRepair(asset, leaseOwner, "upstream replacement asset is unavailable", nil)
		}
	}

	if binding == nil {
		sourceURL, err := validateUnifiedVideoMaterialURL(asset.SourceURL)
		if err != nil {
			if stateErr := saveUnifiedTurboVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairFailed, "source URL is unavailable", true); stateErr != nil {
				return nil, stateErr
			}
			return nil, newUnifiedVideoMaterialError("asset_reupload_required", "素材源地址已失效，请重新上传素材。", http.StatusConflict, err)
		}
		createMarked, markErr := model.MarkVideoAssetRepairCreateStarted(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion)
		if markErr != nil || !createMarked {
			if markErr == nil {
				markErr = fmt.Errorf("repair create stage CAS was not applied")
			}
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", markErr)
		}
		var adapterErr *videoMaterialAdapterError
		upstreamGroupID := ""
		if group != nil {
			upstreamGroupID = group.UpstreamGroupID
		}
		// CreateAsset 不是天然幂等操作，调用上限必须短于修复租约，避免请求仍在执行时被其他实例接管。
		createCtx, cancelCreate := context.WithTimeout(ctx, unifiedVideoAssetRepairCreateTimeout)
		binding, adapterErr = adapter.CreateAsset(createCtx, channel, videoMaterialAssetInput{
			UpstreamGroupID: upstreamGroupID,
			Name:            asset.DisplayName,
			URL:             sourceURL,
			AssetType:       asset.AssetType,
		})
		cancelCreate()
		if adapterErr != nil {
			status := model.VideoAssetStatusStale
			clearCandidate := true
			if adapterErr.OutcomeUnknown {
				status = model.VideoAssetStatusRepairUnknown
				clearCandidate = false
			} else if adapterErr.StatusCode == http.StatusBadRequest || adapterErr.StatusCode == http.StatusNotFound || adapterErr.StatusCode == http.StatusUnprocessableEntity {
				status = model.VideoAssetStatusRepairFailed
			}
			failureMessage := legacyTurboGroupRepairFailure
			if legacyGroupRecoveryRetry {
				failureMessage = legacyTurboGroupRepairRetryFailure
			}
			if stateErr := saveUnifiedTurboVideoAssetRepairFailure(asset, leaseOwner, status, failureMessage, clearCandidate); stateErr != nil {
				return nil, stateErr
			}
			if adapterErr.CapacityExhausted {
				return nil, newUnifiedVideoMaterialError("asset_capacity_unavailable", "素材库容量暂时不可用，请稍后重试。", http.StatusServiceUnavailable, adapterErr)
			}
			if adapterErr.OutcomeUnknown {
				return nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "素材恢复结果未知，请重新上传素材。", http.StatusBadGateway, adapterErr)
			}
			if adapterErr.StatusCode == http.StatusBadRequest || adapterErr.StatusCode == http.StatusNotFound || adapterErr.StatusCode == http.StatusUnprocessableEntity {
				return nil, newUnifiedVideoMaterialError("asset_reupload_required", "素材源地址已失效，请重新上传素材。", http.StatusConflict, adapterErr)
			}
			return nil, newUnifiedVideoMaterialError("asset_repair_failed", "素材恢复失败，请稍后重试。", http.StatusBadGateway, adapterErr)
		}
		if binding == nil || model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "" {
			if stateErr := saveUnifiedTurboVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairUnknown, "upstream asset identity is missing", false); stateErr != nil {
				return nil, stateErr
			}
			return nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "素材恢复结果未知，请重新上传素材。", http.StatusBadGateway, nil)
		}
		if groupErr := syncUnifiedTurboVideoMaterialGroupBinding(group, binding); groupErr != nil {
			if stateErr := saveUnifiedTurboVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairUnknown, "replacement upstream group binding could not be saved", false); stateErr != nil {
				return nil, stateErr
			}
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", groupErr)
		}
		saved, saveErr := model.SaveVideoAssetRepairCandidate(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion, binding.UpstreamRecordID, binding.UpstreamAssetID, binding.UpstreamAssetURL)
		if saveErr != nil || !saved {
			if stateErr := saveUnifiedTurboVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairUnknown, "upstream asset was created but its binding could not be saved", false); stateErr != nil {
				return nil, stateErr
			}
			if saveErr == nil {
				saveErr = fmt.Errorf("repair candidate CAS was not applied")
			}
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", saveErr)
		}
	}

	return pollUnifiedTurboVideoAssetRepair(ctx, channel, adapter, asset, binding, leaseOwner)
}

func pollUnifiedTurboVideoAssetRepair(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, asset *model.VideoAsset, binding *videoMaterialAssetBinding, leaseOwner string) (*videoMaterialAssetBinding, *UnifiedVideoMaterialError) {
	deadline := time.Now().Add(unifiedVideoAssetRepairPollTimeout)
	for {
		if binding != nil {
			switch strings.TrimSpace(binding.Status) {
			case model.VideoAssetStatusCompleted:
				return binding, nil
			case "failed", model.VideoAssetStatusStale:
				return nil, failUnifiedTurboVideoAssetRepair(asset, leaseOwner, "upstream replacement asset is unavailable", nil)
			}
		}
		if !time.Now().Before(deadline) {
			return nil, pauseUnifiedTurboVideoAssetRepair(asset, leaseOwner, nil)
		}

		if binding == nil || model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "" {
			if stateErr := saveUnifiedTurboVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairUnknown, "upstream replacement asset identity is missing", false); stateErr != nil {
				return nil, stateErr
			}
			return nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "素材恢复结果未知，请重新上传素材。", http.StatusBadGateway, nil)
		}
		candidate := *asset
		candidate.UpstreamRecordID = binding.UpstreamRecordID
		candidate.UpstreamAssetID = binding.UpstreamAssetID
		candidate.UpstreamAssetURL = binding.UpstreamAssetURL
		refreshed, adapterErr := adapter.RefreshAsset(ctx, channel, &candidate)
		if adapterErr != nil {
			if adapterErr.NotFound {
				return nil, failUnifiedTurboVideoAssetRepair(asset, leaseOwner, "upstream replacement asset was not found", adapterErr)
			}
			return nil, pauseUnifiedTurboVideoAssetRepair(asset, leaseOwner, adapterErr)
		}
		if refreshed != nil {
			binding = refreshed
		}
		if binding != nil && binding.Status == model.VideoAssetStatusCompleted {
			return binding, nil
		}

		timer := time.NewTimer(unifiedVideoAssetRepairPollInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return nil, pauseUnifiedTurboVideoAssetRepair(asset, leaseOwner, ctx.Err())
		case <-timer.C:
		}
	}
}

func pauseUnifiedTurboVideoAssetRepair(asset *model.VideoAsset, leaseOwner string, cause error) *UnifiedVideoMaterialError {
	if asset == nil {
		return unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", fmt.Errorf("asset repair state is missing"))
	}
	expired, err := model.ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion)
	if err != nil || !expired {
		if err == nil {
			err = fmt.Errorf("asset repair lease expiration CAS was not applied")
		}
		return unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", err)
	}
	return newUnifiedVideoMaterialError("asset_repair_in_progress", "素材正在恢复，请稍后重试视频任务。", http.StatusConflict, cause)
}

func failUnifiedTurboVideoAssetRepair(asset *model.VideoAsset, leaseOwner, message string, cause error) *UnifiedVideoMaterialError {
	if stateErr := saveUnifiedTurboVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairFailed, message, true); stateErr != nil {
		return stateErr
	}
	return newUnifiedVideoMaterialError("asset_reupload_required", "素材恢复失败，请重新上传素材。", http.StatusConflict, cause)
}

func saveUnifiedTurboVideoAssetRepairFailure(asset *model.VideoAsset, leaseOwner, status, message string, clearCandidate bool) *UnifiedVideoMaterialError {
	if asset == nil {
		return unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", fmt.Errorf("asset repair state is missing"))
	}
	saved, err := model.FailVideoAssetRepair(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion, status, message, clearCandidate)
	if err != nil || !saved {
		if err == nil {
			err = fmt.Errorf("asset repair failure CAS was not applied")
		}
		return unifiedVideoMaterialStorageError("asset_repair_save_failed", "素材恢复状态保存失败，请联系平台运营。", err)
	}
	return nil
}

func waitForUnifiedVideoAssetRepair(ctx context.Context, tokenID int, publicAssetID string, bindingVersion int64) (*model.VideoAsset, *UnifiedVideoMaterialError) {
	deadline := time.Now().Add(unifiedVideoAssetRepairWaitTimeout)
	for {
		asset, found, err := model.GetVideoAssetByTokenAndPublicID(tokenID, publicAssetID)
		if err != nil {
			return nil, unifiedVideoMaterialStorageError("asset_repair_lookup_failed", "素材恢复失败，请稍后重试。", err)
		}
		if !found {
			return nil, unifiedVideoMaterialNotFound("素材不存在或无权访问。")
		}
		if asset.BindingVersion > bindingVersion || asset.Status != model.VideoAssetStatusRepairing || asset.RepairLeaseUntil <= common.GetTimestamp() {
			return asset, nil
		}
		if !time.Now().Before(deadline) {
			return asset, nil
		}
		timer := time.NewTimer(unifiedVideoAssetRepairPollInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return asset, newUnifiedVideoMaterialError("asset_repair_in_progress", "素材正在恢复，请稍后重试视频任务。", http.StatusConflict, ctx.Err())
		case <-timer.C:
		}
	}
}

func logUnifiedVideoAssetRepair(ctx context.Context, entry unifiedVideoAssetRepairLog) {
	payload, err := common.Marshal(entry)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("video asset repair log marshal failed: %v", err))
		return
	}
	logger.LogInfo(ctx, string(payload))
}
