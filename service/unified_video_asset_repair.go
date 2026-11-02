package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const (
	// UnifiedVideoAssetPreparationTimeout 限制一次任务素材准备的同步预算，主记录修复与跨渠道重传共同使用。
	UnifiedVideoAssetPreparationTimeout = 30 * time.Second

	unifiedVideoAssetRepairLeaseDuration = 60 * time.Second
	unifiedVideoAssetRepairCreateTimeout = 45 * time.Second
	unifiedVideoAssetRepairLookupTimeout = 45 * time.Second
	unifiedVideoAssetRepairWaitTimeout   = UnifiedVideoAssetPreparationTimeout
	unifiedVideoAssetRepairPollTimeout   = UnifiedVideoAssetPreparationTimeout
	unifiedVideoAssetRepairPollInterval  = 300 * time.Millisecond
	unifiedVideoAssetProcessingTimeout   = 30 * time.Minute
	// 官方单个任务最多支持 30 个素材；平台为渠道切换和自动重传保留余量，统一上限设为 50。
	maxUnifiedVideoAssetRepairsPerTask = 50
	legacyTurboGroupRepairFailure      = "upstream asset repair failed"
	legacyTurboGroupRepairRetryFailure = "upstream asset repair failed after group recovery retry"
)

type unifiedVideoAssetRepairLog struct {
	Event           string `json:"event"`
	RequestID       string `json:"request_id,omitempty"`
	TokenID         int    `json:"token_id"`
	SourceChannelID int    `json:"source_channel_id"`
	TargetChannelID int    `json:"target_channel_id"`
	PublicAssetID   string `json:"public_asset_id"`
	OldAssetID      string `json:"old_upstream_asset_id,omitempty"`
	NewAssetID      string `json:"new_upstream_asset_id,omitempty"`
	Result          string `json:"result"`
	Error           string `json:"error,omitempty"`
}

// ConfirmMissingUnifiedVideoAssetBindingsForTask 只读核查本次已经解析、授权并提交的目标库绑定。
// 查询错误或不完整响应会阻断恢复，只有适配器确认 NotFound 的绑定才进入既有租约修复流程。
func ConfirmMissingUnifiedVideoAssetBindingsForTask(ctx context.Context, targetChannelID int, expectedProvider string, bindings map[string]string, requestID string) (map[string]string, *UnifiedVideoMaterialError) {
	if targetChannelID <= 0 || expectedProvider == "" || len(bindings) == 0 || len(bindings) > maxUnifiedVideoAssetRepairsPerTask {
		return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid task asset lookup request"))
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if requestIDFromContext(ctx) == "" && requestID != "" {
		ctx = context.WithValue(ctx, common.RequestIdKey, requestID)
	}
	ctx, cancel := context.WithTimeout(ctx, unifiedVideoAssetRepairLookupTimeout)
	defer cancel()
	ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "CheckAsset")
	channel, err := model.GetChannelById(targetChannelID, true)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled || channel.ChannelInfo.IsMultiKey {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil || adapter.Provider() != expectedProvider {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel configuration has changed.", http.StatusConflict, nil)
	}
	if err := adapter.ValidateChannel(channel); err != nil {
		return nil, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	missing := make(map[string]string)
	for publicID, upstreamID := range bindings {
		if model.NormalizeVideoAssetID(publicID) == "" || model.NormalizeVideoAssetID(upstreamID) == "" {
			return nil, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid task asset lookup binding"))
		}
		binding, adapterErr := refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, &model.VideoAsset{UpstreamAssetID: upstreamID}, false)
		if adapterErr != nil {
			if !adapterErr.NotFound || adapterErr.OutcomeUnknown {
				return nil, newUnifiedVideoMaterialError("asset_repair_check_failed", "The asset state could not be confirmed. Please try again later.", http.StatusBadGateway, adapterErr)
			}
			missing[publicID] = upstreamID
			continue
		}
		if binding == nil || model.NormalizeVideoAssetID(binding.UpstreamAssetID) != model.NormalizeVideoAssetID(upstreamID) {
			return nil, newUnifiedVideoMaterialError("asset_repair_check_failed", "The asset state could not be confirmed. Please try again later.", http.StatusBadGateway, fmt.Errorf("upstream asset lookup returned an invalid binding"))
		}
	}
	return missing, nil
}

// RepairUnifiedVideoAssets 在任务适配器确认具体素材失效后，将已登记的平台素材按需修复到目标渠道。
// expectedBindings 的键是平台素材 ID，值是本次任务首次提交时使用的上游素材 ID。
// 权限始终以 tokenID 为边界；运营路由只决定目标渠道，不改变素材归属。
func RepairUnifiedVideoAssets(ctx context.Context, tokenID, targetChannelID int, expectedTargetProvider string, expectedBindings, confirmedMissing map[string]string, requestID string) (bool, *UnifiedVideoMaterialError) {
	if ctx == nil {
		ctx = context.Background()
	}
	// 整批素材共用同步等待预算，补组、创建和续查不能逐层重新获得 30 秒。
	ctx, cancel := context.WithTimeout(ctx, unifiedVideoAssetRepairPollTimeout)
	defer cancel()
	if strings.TrimSpace(requestIDFromContext(ctx)) == "" && strings.TrimSpace(requestID) != "" {
		ctx = context.WithValue(ctx, common.RequestIdKey, strings.TrimSpace(requestID))
	}
	ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "RepairAsset")
	expectedTargetProvider = strings.TrimSpace(expectedTargetProvider)
	if tokenID <= 0 || targetChannelID <= 0 || expectedTargetProvider == "" || len(expectedBindings) == 0 || len(expectedBindings) > maxUnifiedVideoAssetRepairsPerTask || len(confirmedMissing) == 0 {
		return false, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid video asset repair request"))
	}
	targetChannel, err := model.GetChannelById(targetChannelID, true)
	if err != nil || targetChannel == nil || targetChannel.Status != common.ChannelStatusEnabled || targetChannel.ChannelInfo.IsMultiKey {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	targetAdapter := videoMaterialAdapterForChannel(targetChannel)
	if targetAdapter == nil {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, nil)
	}
	if err := targetAdapter.ValidateChannel(targetChannel); err != nil {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	targetProvider := targetAdapter.Provider()
	if targetProvider != expectedTargetProvider {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel configuration has changed.", http.StatusConflict, nil)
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
	normalizedMissing := make(map[string]string, len(confirmedMissing))
	for publicAssetID, upstreamAssetID := range confirmedMissing {
		publicAssetID = model.NormalizeVideoAssetID(publicAssetID)
		upstreamAssetID = model.NormalizeVideoAssetID(upstreamAssetID)
		if publicAssetID == "" || upstreamAssetID == "" || normalizedExpected[publicAssetID] != upstreamAssetID {
			return false, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid confirmed video asset repair binding"))
		}
		normalizedMissing[publicAssetID] = upstreamAssetID
	}

	assets, err := model.GetRepairableUnifiedVideoAssetsByTokenAndPublicIDs(tokenID, publicAssetIDs, registeredVideoMaterialProviders())
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_repair_lookup_failed", "The asset could not be restored. Please try again later.", err)
	}
	if len(assets) != len(publicAssetIDs) {
		return false, unifiedVideoMaterialNotFound("One or more assets do not exist or are not accessible.")
	}
	assetsByID := make(map[string]*model.VideoAsset, len(assets))
	repairAssetIDs := make([]string, 0, len(assets))
	groupIDs := make([]int, 0, len(assets))
	seenGroupIDs := make(map[int]struct{}, len(assets))
	for _, asset := range assets {
		assetsByID[asset.PublicAssetID] = asset
		_, explicitlyMissing := normalizedMissing[asset.PublicAssetID]
		if !explicitlyMissing && asset.ChannelID == targetChannelID && asset.Provider == targetProvider {
			continue
		}
		repairAssetIDs = append(repairAssetIDs, asset.PublicAssetID)
		// 素材本身可能仍绑定旧渠道，而它的平台素材组已经完成惰性换绑。
		// 因此组查询不能按素材旧绑定过滤，否则跨渠道重传会错误退化为未归组上传。
		if asset.GroupID > 0 {
			if _, exists := seenGroupIDs[asset.GroupID]; exists {
				continue
			}
			seenGroupIDs[asset.GroupID] = struct{}{}
			groupIDs = append(groupIDs, asset.GroupID)
		}
	}
	sort.Strings(repairAssetIDs)

	groups, err := model.GetVideoAssetGroupsByTokenAndIDs(tokenID, groupIDs)
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_repair_group_lookup_failed", "The asset could not be restored. Please try again later.", err)
	}
	groupsByID := make(map[int]*model.VideoAssetGroup, len(groups))
	for _, group := range groups {
		groupsByID[group.ID] = group
	}

	leaseOwner := strings.TrimSpace(requestID) + ":" + strings.ToLower(common.GetRandomString(12))
	if len(leaseOwner) > 128 {
		leaseOwner = leaseOwner[len(leaseOwner)-128:]
	}
	repaired := false
	for _, publicAssetID := range repairAssetIDs {
		asset := assetsByID[publicAssetID]
		if asset.GroupID > 0 && groupsByID[asset.GroupID] == nil {
			return false, unifiedVideoMaterialNotFound("The asset group does not exist or is not accessible.")
		}
		expectedUpstreamAssetID := normalizedExpected[publicAssetID]
		currentUpstreamAssetID := model.NormalizeVideoAssetID(asset.UpstreamAssetID)
		if currentUpstreamAssetID != expectedUpstreamAssetID {
			if asset.Status == model.VideoAssetStatusCompleted && currentUpstreamAssetID != "" &&
				asset.ChannelID == targetChannelID && asset.Provider == targetProvider {
				repaired = true
				continue
			}
			return false, newUnifiedVideoMaterialError("asset_repair_state_changed", "The asset state has changed. Please retry the video task.", http.StatusTooManyRequests, nil)
		}
		legacyGroupRecoveryRetry := false
		if asset.Status == model.VideoAssetStatusRepairFailed && strings.TrimSpace(asset.Error) == legacyTurboGroupRepairFailure {
			requeued, requeueErr := model.RequeueFailedVideoAssetRepair(asset.TokenID, asset.PublicAssetID, asset.ChannelID, asset.Provider, expectedUpstreamAssetID, asset.BindingVersion, legacyTurboGroupRepairFailure)
			if requeueErr != nil {
				return false, unifiedVideoMaterialStorageError("asset_repair_claim_failed", "The asset could not be restored. Please try again later.", requeueErr)
			}
			if requeued {
				asset.Status = model.VideoAssetStatusStale
				asset.Error = ""
			} else {
				latest, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
				if lookupErr != nil {
					return false, unifiedVideoMaterialStorageError("asset_repair_lookup_failed", "The asset could not be restored. Please try again later.", lookupErr)
				}
				if !found {
					return false, unifiedVideoMaterialNotFound("The asset does not exist or is not accessible.")
				}
				latestUpstreamAssetID := model.NormalizeVideoAssetID(latest.UpstreamAssetID)
				if latestUpstreamAssetID != expectedUpstreamAssetID {
					if latest.Status == model.VideoAssetStatusCompleted && latestUpstreamAssetID != "" {
						repaired = true
						continue
					}
					return false, newUnifiedVideoMaterialError("asset_repair_state_changed", "The asset state has changed. Please retry the video task.", http.StatusTooManyRequests, nil)
				}
				asset = latest
				assetsByID[publicAssetID] = latest
			}
			legacyGroupRecoveryRetry = true
		}
		if asset.Status == model.VideoAssetStatusRepairFailed || asset.Status == model.VideoAssetStatusRepairUnknown {
			return false, newUnifiedVideoMaterialError("asset_reupload_required", "The asset could not be restored. Please upload it again.", http.StatusConflict, nil)
		}
		if asset.Status != model.VideoAssetStatusRepairing && targetProvider == model.VideoAssetProviderTurboVideo &&
			asset.ChannelID == targetChannelID && asset.Provider == targetProvider {
			binding, adapterErr := refreshUnifiedVideoMaterialAssetWithRetry(ctx, targetAdapter, targetChannel, asset, false)
			if adapterErr != nil && !adapterErr.NotFound {
				return false, newUnifiedVideoMaterialError("asset_repair_check_failed", "The asset state could not be confirmed. Please try again later.", http.StatusBadGateway, adapterErr)
			}
			if adapterErr == nil && binding == nil {
				return false, newUnifiedVideoMaterialError("asset_repair_check_failed", "The asset state could not be confirmed. Please try again later.", http.StatusBadGateway, fmt.Errorf("upstream asset lookup returned an empty binding"))
			}
		}

		// 任务创建接口已经用精确素材 ID确认该绑定不可用于生成。素材详情接口可能仍返回陈旧的 Active，
		// 因此 GET 仅用于排除网络/服务端不确定性，不能反向否决任务端的明确失效结论。
		assetRepaired, repairErr := repairUnifiedVideoAsset(ctx, targetChannel, targetAdapter, groupsByID[asset.GroupID], asset, expectedUpstreamAssetID, leaseOwner, requestID, legacyGroupRecoveryRetry)
		if repairErr != nil {
			return false, repairErr
		}
		repaired = repaired || assetRepaired
	}
	return repaired, nil
}

// RepairUnifiedTurboVideoAssets 保留既有 Turbo 修复调用契约，内部复用统一编排。
func RepairUnifiedTurboVideoAssets(ctx context.Context, tokenID, channelID int, expectedBindings map[string]string, requestID string) (bool, *UnifiedVideoMaterialError) {
	return RepairUnifiedVideoAssets(ctx, tokenID, channelID, model.VideoAssetProviderTurboVideo, expectedBindings, expectedBindings, requestID)
}

func repairUnifiedVideoAsset(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, group *model.VideoAssetGroup, snapshot *model.VideoAsset, expectedUpstreamAssetID, leaseOwner, requestID string, legacyGroupRecoveryRetry bool) (repaired bool, materialErr *UnifiedVideoMaterialError) {
	var asset *model.VideoAsset
	for {
		leaseUntil := common.GetTimestamp() + int64(unifiedVideoAssetRepairLeaseDuration/time.Second)
		var claimed bool
		var err error
		asset, claimed, err = model.ClaimVideoAssetRepairToChannel(
			snapshot.TokenID, snapshot.PublicAssetID, snapshot.ChannelID, snapshot.Provider,
			expectedUpstreamAssetID, snapshot.BindingVersion, channel.Id, adapter.Provider(), leaseOwner, leaseUntil,
		)
		if err != nil {
			return false, unifiedVideoMaterialStorageError("asset_repair_claim_failed", "The asset could not be restored. Please try again later.", err)
		}
		if claimed {
			break
		}
		latest, waitErr := waitForUnifiedVideoAssetRepair(ctx, channel, adapter, snapshot, requestID)
		if waitErr != nil {
			return false, waitErr
		}
		if latest != nil && latest.BindingVersion > snapshot.BindingVersion && latest.Status == model.VideoAssetStatusCompleted &&
			latest.ChannelID == channel.Id && latest.Provider == adapter.Provider() && model.NormalizeVideoAssetID(latest.UpstreamAssetID) != "" {
			return true, nil
		}
		if latest != nil && latest.Status == model.VideoAssetStatusRepairUnknown {
			return false, newUnifiedVideoMaterialError("asset_reupload_required", "The asset restoration result is unknown. Please upload it again.", http.StatusConflict, nil)
		}
		if latest != nil && latest.Status == model.VideoAssetStatusRepairFailed {
			return false, newUnifiedVideoMaterialError("asset_reupload_required", "The asset could not be restored. Please upload it again.", http.StatusConflict, nil)
		}
		if latest != nil && latest.Status == model.VideoAssetStatusRepairing && latest.RepairLeaseUntil <= common.GetTimestamp() && ctx.Err() == nil {
			// 等待中原请求已释放或耗尽租约，沿用同一预算接管，候选 ID 仍由模型层保留。
			snapshot = latest
			expectedUpstreamAssetID = latest.UpstreamAssetID
			continue
		}
		return false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored. Please retry the video task later.", http.StatusTooManyRequests, nil)
	}
	if asset.RepairTargetChannelID != channel.Id || asset.RepairTargetProvider != adapter.Provider() {
		return false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset channel is being switched. Please retry the video task later.", http.StatusTooManyRequests, nil)
	}
	// 已取得修复租约，后续补组、源地址检查和候选续查失败都属于本次自动重传。
	defer func() {
		if materialErr != nil {
			materialErr.AutomaticReupload = true
			if materialErr.Code == model.VideoAssetErrorPollTimeout {
				// 超时的状态转换已经单独记录一次，不能再补一条普通重传失败日志。
				return
			}
		}
		logTaskVideoAssetTransferMaterialLog(ctx, snapshot, snapshot.TokenID, channel, materialErr)
	}()

	logUnifiedVideoAssetRepair(ctx, unifiedVideoAssetRepairLog{
		Event:           "video_asset_repair",
		RequestID:       requestID,
		TokenID:         snapshot.TokenID,
		SourceChannelID: snapshot.ChannelID,
		TargetChannelID: channel.Id,
		PublicAssetID:   snapshot.PublicAssetID,
		OldAssetID:      expectedUpstreamAssetID,
		Result:          "claimed",
	})

	binding, repairErr := resumeOrCreateUnifiedVideoAsset(ctx, channel, adapter, group, asset, leaseOwner, legacyGroupRecoveryRetry)
	if repairErr != nil {
		if repairErr.Code == "asset_repair_save_failed" || repairErr.Code == "asset_repair_in_progress" {
			// 另一查询者可能已确认同一候选激活。原持有者的迟到保存不能把成功重新报成失败。
			latest, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(snapshot.TokenID, snapshot.PublicAssetID)
			if lookupErr == nil && found && latest.BindingVersion > snapshot.BindingVersion && latest.Status == model.VideoAssetStatusCompleted &&
				latest.ChannelID == channel.Id && latest.Provider == adapter.Provider() && latest.UpstreamAssetID == asset.RepairUpstreamAssetID {
				return true, nil
			}
		}
		result := "failed"
		if repairErr.Code == "asset_repair_in_progress" {
			result = "in_progress"
		}
		logUnifiedVideoAssetRepair(ctx, unifiedVideoAssetRepairLog{
			Event:           "video_asset_repair",
			RequestID:       requestID,
			TokenID:         snapshot.TokenID,
			SourceChannelID: snapshot.ChannelID,
			TargetChannelID: channel.Id,
			PublicAssetID:   snapshot.PublicAssetID,
			OldAssetID:      expectedUpstreamAssetID,
			NewAssetID:      model.NormalizeVideoAssetID(asset.RepairUpstreamAssetID),
			Result:          result,
			Error:           repairErr.Code,
		})
		return false, repairErr
	}
	return completeUnifiedVideoAssetRepair(ctx, channel, adapter, snapshot, binding, leaseOwner, requestID)
}

// completeUnifiedVideoAssetRepair 收敛已确认激活的候选；查询者只能确认完全匹配的候选，不能创建或替换候选。
// WARNING: 模型层同时校验持有者、绑定版本、目标渠道和候选 ID，任何一项改变都不能提交迟到结果。
func completeUnifiedVideoAssetRepair(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, snapshot *model.VideoAsset, binding *videoMaterialAssetBinding, leaseOwner, requestID string) (bool, *UnifiedVideoMaterialError) {
	library, libraryErr := resolveVideoMaterialLibrary(channel, adapter)
	if libraryErr != nil {
		return false, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", libraryErr)
	}
	completed, err := model.CompleteVideoAssetRepair(snapshot.TokenID, snapshot.PublicAssetID, leaseOwner, snapshot.BindingVersion, model.VideoAssetRepairBinding{
		ChannelID:          channel.Id,
		Provider:           adapter.Provider(),
		MaterialLibraryID:  library.record.ID,
		MaterialLibraryKey: library.key,
		UpstreamRecordID:   binding.UpstreamRecordID,
		UpstreamAssetID:    binding.UpstreamAssetID,
		UpstreamAssetURL:   binding.UpstreamAssetURL,
		Status:             binding.Status,
		RawResponse:        binding.RawResponse,
		Error:              binding.Error,
	})
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", err)
	}
	if !completed {
		latest, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(snapshot.TokenID, snapshot.PublicAssetID)
		if lookupErr != nil {
			return false, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", lookupErr)
		}
		if found && latest.BindingVersion > snapshot.BindingVersion && latest.Status == model.VideoAssetStatusCompleted &&
			latest.ChannelID == channel.Id && latest.Provider == adapter.Provider() {
			return true, nil
		}
		return false, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset binding changed. Please retry the video task later.", http.StatusTooManyRequests, nil)
	}

	// 主绑定确认完成后补齐目标库快照。快照补写失败只记录告警，不让已成功恢复的素材重新失败。
	latest, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(snapshot.TokenID, snapshot.PublicAssetID)
	if lookupErr != nil {
		logger.LogWarn(ctx, fmt.Sprintf("load repaired material for snapshot failed token_id=%d asset_id=%s err=%v", snapshot.TokenID, snapshot.PublicAssetID, lookupErr))
	} else if found && latest.ChannelID == channel.Id && latest.Provider == adapter.Provider() {
		// 存量主记录修复已通过版本 CAS，允许同步原主快照；普通惰性登记仍只插入、不覆盖。
		if _, snapshotErr := model.EnsureActiveVideoAssetBinding(latest, latest.TokenID, latest.MaterialLibraryID, latest.MaterialLibraryKey, channel.Id, adapter.Provider(), true); snapshotErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("register repaired material snapshot failed token_id=%d asset_id=%s err=%v", snapshot.TokenID, snapshot.PublicAssetID, snapshotErr))
		}
	}

	logUnifiedVideoAssetRepair(ctx, unifiedVideoAssetRepairLog{
		Event:           "video_asset_repair",
		RequestID:       requestID,
		TokenID:         snapshot.TokenID,
		SourceChannelID: snapshot.ChannelID,
		TargetChannelID: channel.Id,
		PublicAssetID:   snapshot.PublicAssetID,
		OldAssetID:      snapshot.UpstreamAssetID,
		NewAssetID:      model.NormalizeVideoAssetID(binding.UpstreamAssetID),
		Result:          "completed",
	})
	return true, nil
}

func resumeOrCreateUnifiedVideoAsset(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, group *model.VideoAssetGroup, asset *model.VideoAsset, leaseOwner string, legacyGroupRecoveryRetry bool) (*videoMaterialAssetBinding, *UnifiedVideoMaterialError) {
	var binding *videoMaterialAssetBinding
	candidateID := model.NormalizeVideoAssetID(asset.RepairUpstreamAssetID)
	candidateRecordID := strings.TrimSpace(asset.RepairUpstreamRecordID)
	if candidateID != "" || candidateRecordID != "" {
		binding = &videoMaterialAssetBinding{
			UpstreamRecordID: candidateRecordID,
			UpstreamAssetID:  candidateID,
			UpstreamAssetURL: asset.RepairUpstreamAssetURL,
			Status:           "pending",
		}
	}
	if binding != nil {
		// 候选 ID 必须先落库，再做最终一致性查询。进程在查询窗口内退出时，
		// 后续节点只能继续查询这个 ID，不能因为本地状态尚未保存而重复 CreateAsset。
		if saved, saveErr := saveUnifiedVideoAssetRepairCandidate(asset, leaseOwner, binding); saveErr != nil || !saved {
			if saveErr == nil {
				// 真正的版本竞争只需重新读取；同值更新已由模型层做幂等确认。
				return nil, pauseUnifiedVideoAssetRepair(ctx, asset, leaseOwner, nil)
			}
			// 候选已经存在，保存失败也应释放本请求的租约，避免后续查询被本地锁继续阻断。
			if _, expireErr := model.ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion); expireErr != nil {
				logger.LogWarn(ctx, fmt.Sprintf("video_asset_repair_release_failed asset_id=%q error=%q", asset.PublicAssetID, expireErr.Error()))
			}
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", saveErr)
		}
	}

	if binding == nil {
		sourceURL, err := validateUnifiedVideoMaterialURL(asset.SourceURL)
		if err != nil {
			if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairFailed, "source URL is unavailable", true); stateErr != nil {
				return nil, stateErr
			}
			return nil, newUnifiedVideoMaterialError("asset_reupload_required", "The asset source URL is no longer valid. Please upload the asset again.", http.StatusConflict, err)
		}
		var adapterErr *videoMaterialAdapterError
		upstreamGroupID := ""
		var groupForSync *model.VideoAssetGroup
		if group != nil {
			if group.ChannelID == channel.Id && group.Provider == adapter.Provider() {
				groupForSync = group
			}
			library, libraryErr := resolveVideoMaterialLibrary(channel, adapter)
			if libraryErr != nil {
				if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusStale, "asset group binding is temporarily unavailable", true); stateErr != nil {
					return nil, stateErr
				}
				return nil, unifiedVideoMaterialStorageError("asset_group_binding_lookup_failed", "The asset group binding could not be queried. Please try again later.", libraryErr)
			}
			var groupErr *UnifiedVideoMaterialError
			group, groupErr = selectVideoAssetGroupMaterialBinding(ctx, group, channel, adapter, library, requestIDFromContext(ctx))
			if groupErr != nil {
				if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusStale, "asset group binding is temporarily unavailable", true); stateErr != nil {
					return nil, stateErr
				}
				return nil, groupErr
			}
			upstreamGroupID = group.UpstreamGroupID
		}
		assetInput, fallbackGroupErr := ensureVideoMaterialFallbackAssetGroup(ctx, adapter, channel, asset.TokenID, videoMaterialAssetInput{
			UpstreamGroupID: upstreamGroupID,
			Name:            asset.DisplayName,
			URL:             sourceURL,
			AssetType:       asset.AssetType,
		})
		if fallbackGroupErr != nil {
			if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusStale, "fallback asset group is temporarily unavailable", true); stateErr != nil {
				return nil, stateErr
			}
			return nil, fallbackGroupErr
		}
		// WARNING: 组协调和兜底建组完成后才标记素材写入，避免未调用 CreateAsset 却进入结果未知状态。
		library, libraryErr := resolveVideoMaterialLibrary(channel, adapter)
		if libraryErr != nil {
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", libraryErr)
		}
		creation := &model.VideoAssetCreationAttempt{
			PublicAssetID: asset.PublicAssetID, SourceVideoAssetID: asset.ID, TargetTokenID: asset.TokenID,
			MaterialLibraryID: library.record.ID, ChannelID: channel.Id, Provider: adapter.Provider(),
			Operation: model.VideoAssetCreationOperationRepair, RequestID: requestIDFromContext(ctx),
		}
		createMarked, markErr := model.StartVideoAssetCreationAttempt(creation, leaseOwner, asset.BindingVersion)
		if markErr != nil || !createMarked {
			if markErr == nil {
				markErr = fmt.Errorf("repair create stage CAS was not applied")
			}
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", markErr)
		}
		asset.CreationAttemptID = creation.ID
		asset.RepairCreateStartedAt = creation.CreateStartedAt
		// CreateAsset 不是天然幂等操作，调用上限必须短于修复租约，避免请求仍在执行时被其他实例接管。
		createCtx, cancelCreate := context.WithTimeout(ctx, unifiedVideoAssetRepairCreateTimeout)
		binding, adapterErr = createVideoMaterialAssetWithRetry(createCtx, adapter, channel, assetInput, &videoAssetCreationRetry{attempt: creation, owner: leaseOwner, bindingVersion: asset.BindingVersion})
		asset.CreationAttemptID = creation.ID
		asset.RepairCreateStartedAt = creation.CreateStartedAt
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
			if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, status, failureMessage, clearCandidate); stateErr != nil {
				return nil, stateErr
			}
			if adapterErr.CapacityExhausted {
				return nil, newUnifiedVideoMaterialError("asset_capacity_unavailable", "Asset library capacity is temporarily unavailable. Please try again later.", http.StatusServiceUnavailable, adapterErr)
			}
			if adapterErr.OutcomeUnknown {
				return nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The asset restoration result is unknown. Please upload it again.", http.StatusBadGateway, adapterErr)
			}
			if adapterErr.StatusCode == http.StatusBadRequest || adapterErr.StatusCode == http.StatusNotFound || adapterErr.StatusCode == http.StatusUnprocessableEntity {
				return nil, newUnifiedVideoMaterialError("asset_reupload_required", "The asset source URL is no longer valid. Please upload the asset again.", http.StatusConflict, adapterErr)
			}
			return nil, newUnifiedVideoMaterialError("asset_repair_failed", "The asset could not be restored. Please try again later.", http.StatusBadGateway, adapterErr)
		}
		if binding == nil || (strings.TrimSpace(binding.UpstreamRecordID) == "" && model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "") {
			if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairUnknown, "upstream asset identity is missing", false); stateErr != nil {
				return nil, stateErr
			}
			return nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The asset restoration result is unknown. Please upload it again.", http.StatusBadGateway, nil)
		}
		createdUpstreamGroupID := strings.TrimSpace(binding.UpstreamGroupID)
		// group 已经是目标素材库的选择结果；主组是否同步由这里的原始 asset 绑定判断。
		if saved, saveErr := saveUnifiedVideoAssetRepairCandidate(asset, leaseOwner, binding); saveErr != nil || !saved {
			if saveErr == nil {
				saveErr = fmt.Errorf("repair candidate CAS was not applied")
			}
			if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairUnknown, "upstream asset was created but its binding could not be saved", false); stateErr != nil {
				return nil, stateErr
			}
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", saveErr)
		}
		candidate := *asset
		candidate.UpstreamRecordID = binding.UpstreamRecordID
		candidate.UpstreamAssetID = binding.UpstreamAssetID
		candidate.UpstreamAssetURL = binding.UpstreamAssetURL
		candidate.Status = "pending"
		binding, adapterErr = refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, &candidate, true)
		if adapterErr != nil {
			if adapterErr.NotFound && !adapterErr.OutcomeUnknown {
				if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairFailed, "upstream replacement asset was not found", true); stateErr != nil {
					return nil, stateErr
				}
				return nil, newUnifiedVideoMaterialError("asset_reupload_required", "The asset could not be restored. Please upload it again.", http.StatusConflict, adapterErr)
			}
			// 5xx、429 或网络错误只表示本次查询窗口未确认结果；释放租约并保留候选 ID，
			// 后续请求继续查询，严禁再次 CreateAsset。
			return nil, pauseUnifiedVideoAssetRepair(ctx, asset, leaseOwner, adapterErr)
		}
		if taskVideoAssetBindingFailed(binding) {
			if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairFailed, "upstream replacement asset is unavailable", true); stateErr != nil {
				return nil, stateErr
			}
			return nil, newUnifiedVideoMaterialError("asset_reupload_required", "The asset could not be restored. Please upload it again.", http.StatusConflict, nil)
		}
		if strings.TrimSpace(binding.UpstreamGroupID) == "" {
			// Turbo 详情响应不携带组 ID，沿用 CreateAsset 实际使用的组，
			// 这样上游组重建后才能回写逻辑组绑定。
			binding.UpstreamGroupID = createdUpstreamGroupID
		}
		if saved, saveErr := saveUnifiedVideoAssetRepairCandidate(asset, leaseOwner, binding); saveErr != nil || !saved {
			if saveErr == nil {
				saveErr = fmt.Errorf("repair candidate CAS was not applied")
			}
			if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairUnknown, "upstream asset was created but its binding could not be saved", false); stateErr != nil {
				return nil, stateErr
			}
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", saveErr)
		}
		if groupErr := syncUnifiedVideoMaterialGroupBinding(ctx, groupForSync, binding); groupErr != nil {
			// 已知上游素材 ID先保存；组元数据暂时失败时下次继续查询候选，不重复创建素材。
			if _, expireErr := model.ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion); expireErr != nil {
				return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", expireErr)
			}
			return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", groupErr)
		}
	}

	return pollUnifiedVideoAssetRepair(ctx, channel, adapter, asset, binding, leaseOwner)
}

func pollUnifiedVideoAssetRepair(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, asset *model.VideoAsset, binding *videoMaterialAssetBinding, leaseOwner string) (*videoMaterialAssetBinding, *UnifiedVideoMaterialError) {
	// 同步窗口也约束单次慢查询；窗口结束只暂停续查，候选与累计 30 分钟期限仍持久化保留。
	ctx, cancel := context.WithTimeout(ctx, unifiedVideoAssetRepairPollTimeout)
	defer cancel()
	deadline := time.Now().Add(unifiedVideoAssetRepairPollTimeout)
	// 新建素材已经在 resumeOrCreateUnifiedVideoAsset 中完成了首次确认；
	// 只有从持久化候选恢复时，才需要在轮询入口再次执行这次确认。
	initialVerify := binding != nil &&
		(strings.TrimSpace(binding.UpstreamRecordID) != "" || model.NormalizeVideoAssetID(binding.UpstreamAssetID) != "") &&
		!taskVideoAssetBindingReady(binding)
	for {
		if initialVerify {
			candidate := *asset
			candidate.UpstreamRecordID = binding.UpstreamRecordID
			candidate.UpstreamAssetID = binding.UpstreamAssetID
			candidate.UpstreamAssetURL = binding.UpstreamAssetURL
			candidate.Status = "pending"
			refreshed, adapterErr := refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, &candidate, true)
			if adapterErr != nil {
				if adapterErr.NotFound && !adapterErr.OutcomeUnknown {
					return nil, failUnifiedVideoAssetRepair(asset, leaseOwner, "upstream replacement asset was not found", adapterErr)
				}
				return nil, pauseUnifiedVideoAssetRepair(ctx, asset, leaseOwner, adapterErr)
			}
			if refreshed != nil {
				binding = refreshed
				if taskVideoAssetBindingFailed(binding) {
					return nil, failUnifiedVideoAssetRepair(asset, leaseOwner, "upstream replacement asset is unavailable", nil)
				}
				if saved, saveErr := saveUnifiedVideoAssetRepairCandidate(asset, leaseOwner, binding); saveErr != nil || !saved {
					if saveErr == nil {
						saveErr = fmt.Errorf("repair candidate refresh CAS was not applied")
					}
					return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", saveErr)
				}
			}
			initialVerify = false
			continue
		}
		if binding != nil {
			switch strings.TrimSpace(binding.Status) {
			case model.VideoAssetStatusCompleted:
				return binding, nil
			case "failed", model.VideoAssetStatusStale:
				return nil, failUnifiedVideoAssetRepair(asset, leaseOwner, "upstream replacement asset is unavailable", nil)
			}
		}
		if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(ctx, asset); timeoutErr != nil {
			return nil, timeoutErr
		} else if timedOut {
			return nil, newUnifiedVideoMaterialError(model.VideoAssetErrorPollTimeout, asset.Error, http.StatusGatewayTimeout, nil)
		}
		if !time.Now().Before(deadline) {
			return nil, pauseUnifiedVideoAssetRepair(ctx, asset, leaseOwner, nil)
		}

		if binding == nil || (strings.TrimSpace(binding.UpstreamRecordID) == "" && model.NormalizeVideoAssetID(binding.UpstreamAssetID) == "") {
			if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairUnknown, "upstream replacement asset identity is missing", false); stateErr != nil {
				return nil, stateErr
			}
			return nil, newUnifiedVideoMaterialError("asset_repair_result_unknown", "The asset restoration result is unknown. Please upload it again.", http.StatusBadGateway, nil)
		}
		candidate := *asset
		candidate.UpstreamRecordID = binding.UpstreamRecordID
		candidate.UpstreamAssetID = binding.UpstreamAssetID
		candidate.UpstreamAssetURL = binding.UpstreamAssetURL
		candidate.Status = "pending"
		refreshed, adapterErr := adapter.RefreshAsset(ctx, channel, &candidate)
		if adapterErr != nil {
			return nil, pauseUnifiedVideoAssetRepair(ctx, asset, leaseOwner, adapterErr)
		}
		if refreshed != nil {
			binding = refreshed
			if strings.TrimSpace(binding.UpstreamRecordID) != strings.TrimSpace(asset.RepairUpstreamRecordID) ||
				model.NormalizeVideoAssetID(binding.UpstreamAssetID) != model.NormalizeVideoAssetID(asset.RepairUpstreamAssetID) ||
				strings.TrimSpace(binding.UpstreamAssetURL) != strings.TrimSpace(asset.RepairUpstreamAssetURL) {
				saved, saveErr := saveUnifiedVideoAssetRepairCandidate(asset, leaseOwner, binding)
				if saveErr != nil || !saved {
					_, _ = model.ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion)
					if saveErr == nil {
						saveErr = fmt.Errorf("repair candidate refresh CAS was not applied")
					}
					return nil, unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", saveErr)
				}
			}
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
			return nil, pauseUnifiedVideoAssetRepair(ctx, asset, leaseOwner, ctx.Err())
		case <-timer.C:
		}
	}
}

// expireUnifiedVideoAssetProcessing 只在请求内判断累计处理时长，不创建后台轮询任务。
// 首次创建与本轮修复分别计时，续查和租约接管不能重置这两个持久化时间。
func expireUnifiedVideoAssetProcessing(ctx context.Context, asset *model.VideoAsset) (bool, *UnifiedVideoMaterialError) {
	startedAt := asset.CreatedAt
	if asset.Status == model.VideoAssetStatusRepairing {
		startedAt = asset.RepairCreateStartedAt
	} else if asset.Status != "pending" {
		return false, nil
	}
	if startedAt <= 0 || common.GetTimestamp()-startedAt < int64(unifiedVideoAssetProcessingTimeout/time.Second) {
		return false, nil
	}
	const message = "Asset processing timed out after 30 minutes. Please upload the asset again."
	wasRepairing := asset.Status == model.VideoAssetStatusRepairing
	updated, err := model.FailVideoAssetProcessingTimeout(asset, message)
	if err != nil {
		return false, unifiedVideoMaterialStorageError("asset_state_save_failed", "The asset state could not be saved. Please try again later.", err)
	}
	if !updated {
		return false, nil
	}
	asset.Status = "failed"
	if wasRepairing {
		asset.Status = model.VideoAssetStatusRepairFailed
	}
	asset.ErrorCode, asset.Error = model.VideoAssetErrorPollTimeout, message
	asset.RepairLeaseOwner, asset.RepairLeaseUntil = "", 0
	asset.NextPollAt = 0
	asset.UpdatedAt = common.GetTimestamp()
	// 只有状态转换成功的请求新增一条超时操作日志，原创建日志保持原样。
	channelID := asset.ChannelID
	if wasRepairing && asset.RepairTargetChannelID > 0 {
		channelID = asset.RepairTargetChannelID
	}
	channel, channelErr := model.GetChannelById(channelID, true)
	if channelErr != nil || channel == nil {
		channel = &model.Channel{Id: channelID}
	}
	logVideoAssetMaterialLog(ctx, asset, asset.TokenID, channel, "AssetPollTimeout",
		newUnifiedVideoMaterialError(model.VideoAssetErrorPollTimeout, message, http.StatusGatewayTimeout, nil))
	return true, nil
}

func saveUnifiedVideoAssetRepairCandidate(asset *model.VideoAsset, leaseOwner string, binding *videoMaterialAssetBinding) (bool, error) {
	if asset == nil || binding == nil {
		return false, fmt.Errorf("asset repair candidate is missing")
	}
	recordID := strings.TrimSpace(binding.UpstreamRecordID)
	assetID := model.NormalizeVideoAssetID(binding.UpstreamAssetID)
	assetURL := strings.TrimSpace(binding.UpstreamAssetURL)
	saved, err := model.SaveVideoAssetRepairCandidate(
		asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion,
		recordID, assetID, assetURL,
	)
	if err != nil || !saved {
		return saved, err
	}
	asset.RepairUpstreamRecordID = recordID
	asset.RepairUpstreamAssetID = assetID
	asset.RepairUpstreamAssetURL = assetURL
	return true, nil
}

func pauseUnifiedVideoAssetRepair(ctx context.Context, asset *model.VideoAsset, leaseOwner string, cause error) *UnifiedVideoMaterialError {
	if asset == nil {
		return unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", fmt.Errorf("asset repair state is missing"))
	}
	if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(ctx, asset); timeoutErr != nil {
		return timeoutErr
	} else if timedOut {
		return newUnifiedVideoMaterialError(model.VideoAssetErrorPollTimeout, asset.Error, http.StatusGatewayTimeout, cause)
	}
	expired, err := model.ExpireVideoAssetRepairLease(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion)
	if err != nil {
		return unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", err)
	}
	if !expired {
		latest, found, lookupErr := model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
		if lookupErr != nil {
			return unifiedVideoMaterialStorageError("asset_repair_lookup_failed", "The asset restoration state could not be confirmed. Please try again later.", lookupErr)
		}
		if !found || latest == nil {
			return unifiedVideoMaterialNotFound("The asset does not exist or is not accessible.")
		}
		switch latest.Status {
		case model.VideoAssetStatusCompleted:
			// 其它节点可能已经完成修复；当前请求无需把已收敛状态误报为内部错误。
			return newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset restoration completed concurrently. Please retry the video task.", http.StatusTooManyRequests, cause)
		case model.VideoAssetStatusRepairFailed, model.VideoAssetStatusRepairUnknown:
			return newUnifiedVideoMaterialError("asset_reupload_required", "The asset could not be restored. Please upload it again.", http.StatusConflict, cause)
		default:
			// 租约已被其它节点接管或状态仍在迁移，交给下一次请求继续观察。
			return newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored. Please retry the video task later.", http.StatusTooManyRequests, cause)
		}
	}
	return newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored. Please retry the video task later.", http.StatusTooManyRequests, cause)
}

func failUnifiedVideoAssetRepair(asset *model.VideoAsset, leaseOwner, message string, cause error) *UnifiedVideoMaterialError {
	if stateErr := saveUnifiedVideoAssetRepairFailure(asset, leaseOwner, model.VideoAssetStatusRepairFailed, message, true); stateErr != nil {
		return stateErr
	}
	return newUnifiedVideoMaterialError("asset_reupload_required", "The asset could not be restored. Please upload it again.", http.StatusConflict, cause)
}

func saveUnifiedVideoAssetRepairFailure(asset *model.VideoAsset, leaseOwner, status, message string, clearCandidate bool) *UnifiedVideoMaterialError {
	if asset == nil {
		return unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", fmt.Errorf("asset repair state is missing"))
	}
	saved, err := model.FailVideoAssetRepair(asset.TokenID, asset.PublicAssetID, leaseOwner, asset.BindingVersion, status, message, clearCandidate)
	if err != nil || !saved {
		if err == nil {
			err = fmt.Errorf("asset repair failure CAS was not applied")
		}
		return unifiedVideoMaterialStorageError("asset_repair_save_failed", "The asset restoration state could not be saved. Please try again later.", err)
	}
	return nil
}

// waitForUnifiedVideoAssetRepair 等待已有写入并查询它的候选，不夺取有效租约，也不重复创建。
func waitForUnifiedVideoAssetRepair(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, snapshot *model.VideoAsset, requestID string) (*model.VideoAsset, *UnifiedVideoMaterialError) {
	ctx, cancel := context.WithTimeout(ctx, unifiedVideoAssetRepairWaitTimeout)
	defer cancel()
	for {
		asset, found, err := model.GetVideoAssetByTokenAndPublicID(snapshot.TokenID, snapshot.PublicAssetID)
		if err != nil {
			return nil, unifiedVideoMaterialStorageError("asset_repair_lookup_failed", "The asset could not be restored. Please try again later.", err)
		}
		if !found || asset.Status == model.VideoAssetStatusDeleting || asset.Status == model.VideoAssetStatusDeleted {
			return nil, unifiedVideoMaterialNotFound("The asset does not exist or is not accessible.")
		}
		if asset.BindingVersion != snapshot.BindingVersion || asset.Status != model.VideoAssetStatusRepairing || asset.RepairLeaseUntil <= common.GetTimestamp() {
			return asset, nil
		}
		if ctx.Err() != nil {
			return asset, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored. Please retry the video task later.", http.StatusTooManyRequests, ctx.Err())
		}
		if asset.RepairTargetChannelID == channel.Id && asset.RepairTargetProvider == adapter.Provider() &&
			(strings.TrimSpace(asset.RepairUpstreamRecordID) != "" || model.NormalizeVideoAssetID(asset.RepairUpstreamAssetID) != "") {
			candidate := taskVideoAssetBindingProbe(asset, channel, adapter.Provider(), &videoMaterialAssetBinding{
				UpstreamRecordID: asset.RepairUpstreamRecordID, UpstreamAssetID: asset.RepairUpstreamAssetID,
				UpstreamAssetURL: asset.RepairUpstreamAssetURL, Status: "pending",
			})
			binding, adapterErr := refreshUnifiedVideoMaterialAssetWithRetry(ctx, adapter, channel, candidate, false)
			if adapterErr != nil {
				if ctx.Err() != nil || errors.Is(adapterErr.Cause, context.DeadlineExceeded) || errors.Is(adapterErr.Cause, context.Canceled) {
					return asset, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored. Please retry the video task later.", http.StatusTooManyRequests, adapterErr)
				}
				return nil, unifiedVideoMaterialUpstreamError("asset_get_failed", "The asset could not be queried. Please try again later.", adapterErr)
			}
			if taskVideoAssetBindingReady(binding) && model.NormalizeVideoAssetID(asset.RepairUpstreamAssetID) != "" {
				if model.NormalizeVideoAssetID(binding.UpstreamAssetID) != model.NormalizeVideoAssetID(asset.RepairUpstreamAssetID) {
					return nil, newUnifiedVideoMaterialError("asset_get_failed", "The asset could not be queried. Please try again later.", http.StatusBadGateway, nil)
				}
				// 候选已经落库且确认为 Active，允许条件确认终态；原请求的迟到写入会因版本变化失效。
				_, completeErr := completeUnifiedVideoAssetRepair(ctx, channel, adapter, asset, binding, asset.RepairLeaseOwner, requestID)
				if completeErr != nil && completeErr.Code != "asset_repair_in_progress" {
					return nil, completeErr
				}
				continue
			}
			if taskVideoAssetBindingFailed(binding) {
				return nil, newUnifiedVideoMaterialError("asset_reupload_required", "The asset could not be restored. Please upload it again.", http.StatusUnprocessableEntity, nil)
			}
		}
		if timedOut, timeoutErr := expireUnifiedVideoAssetProcessing(ctx, asset); timeoutErr != nil {
			return nil, timeoutErr
		} else if timedOut {
			return nil, newUnifiedVideoMaterialError(model.VideoAssetErrorPollTimeout, asset.Error, http.StatusGatewayTimeout, nil)
		}
		timer := time.NewTimer(unifiedVideoAssetRepairPollInterval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return asset, newUnifiedVideoMaterialError("asset_repair_in_progress", "The asset is being restored. Please retry the video task later.", http.StatusTooManyRequests, ctx.Err())
		case <-timer.C:
		}
	}
}

func logUnifiedVideoAssetRepair(ctx context.Context, entry unifiedVideoAssetRepairLog) {
	// SAE 的结构化解析以首个空格前的单词作为 event；直接输出 JSON 会导致
	// event 为空、整段 JSON 被放进 detail，影响自愈重传日志检索和告警聚合。
	message := fmt.Sprintf(
		"%s request_id=%q token_id=%d source_channel_id=%d target_channel_id=%d public_asset_id=%q old_upstream_asset_id=%q new_upstream_asset_id=%q result=%q",
		strings.TrimSpace(entry.Event), entry.RequestID, entry.TokenID, entry.SourceChannelID,
		entry.TargetChannelID, entry.PublicAssetID, entry.OldAssetID, entry.NewAssetID, entry.Result,
	)
	if strings.TrimSpace(entry.Error) != "" {
		message += fmt.Sprintf(" error=%q", entry.Error)
	}
	logger.LogInfo(ctx, message)
}
