package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const (
	videoAssetGroupCleanupGroupBatch = 5
	videoAssetGroupCleanupAssetBatch = 20
	videoAssetGroupCleanupRetryBase  = 15 * time.Second
	videoAssetGroupCleanupRetryMax   = 15 * time.Minute
)

type VideoAssetGroupCleanupSummary struct {
	GroupsScanned   int `json:"groups_scanned"`
	GroupsCompleted int `json:"groups_completed"`
	GroupsDeferred  int `json:"groups_deferred"`
	AssetsDeleted   int `json:"assets_deleted"`
}

// RunVideoAssetGroupCleanupOnce 执行一轮持久化级联删除。
// 上游调用全部位于数据库事务外；每个状态变更均使用 CAS，迟到轮询不能恢复已删除素材。
func RunVideoAssetGroupCleanupOnce(ctx context.Context) (VideoAssetGroupCleanupSummary, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	summary := VideoAssetGroupCleanupSummary{}
	groups, err := model.ListDueVideoAssetGroupCascadeDeletions(common.GetTimestamp(), videoAssetGroupCleanupGroupBatch)
	if err != nil {
		return summary, err
	}
	for _, group := range groups {
		if ctx.Err() != nil {
			return summary, ctx.Err()
		}
		summary.GroupsScanned++
		deleted, completed, cleanupErr := cleanupVideoAssetGroup(ctx, group)
		summary.AssetsDeleted += deleted
		if completed {
			summary.GroupsCompleted++
			continue
		}
		summary.GroupsDeferred++
		if cleanupErr != nil {
			logCtx := ctx
			if requestID := strings.TrimSpace(group.DeleteRequestID); requestID != "" {
				logCtx = context.WithValue(logCtx, common.RequestIdKey, requestID)
			}
			logger.LogWarn(logCtx, fmt.Sprintf(
				"video_asset_group_cleanup group_id=%q channel_id=%d provider=%q result=%q error=%q",
				group.PublicGroupID, group.ChannelID, group.Provider, "deferred", cleanupErr.Error(),
			))
		}
	}
	return summary, nil
}

func cleanupVideoAssetGroup(parent context.Context, group *model.VideoAssetGroup) (int, bool, error) {
	if group == nil || group.ID <= 0 || group.TokenID <= 0 {
		return 0, false, fmt.Errorf("video asset group cleanup state is invalid")
	}
	ctx := parent
	if requestID := strings.TrimSpace(group.DeleteRequestID); requestID != "" {
		ctx = context.WithValue(ctx, common.RequestIdKey, requestID)
	}
	ctx = WithUnifiedVideoMaterialUpstreamLogging(ctx, "DeleteAssetGroupCleanup")

	now := common.GetTimestamp()
	assets, err := model.ListVideoAssetsForGroupCleanup(group.TokenID, group.ID, now, videoAssetGroupCleanupAssetBatch)
	if err != nil {
		return 0, false, scheduleVideoAssetGroupCleanupRetry(group, err)
	}
	deletedCount := 0
	var firstErr error
	for _, listedAsset := range assets {
		if ctx.Err() != nil {
			return deletedCount, false, ctx.Err()
		}
		asset, ready, claimErr := model.ClaimVideoAssetDeletionForGroupCleanup(group.TokenID, listedAsset.PublicAssetID, common.GetTimestamp())
		if claimErr != nil {
			if firstErr == nil {
				firstErr = claimErr
			}
			continue
		}
		if !ready || asset == nil {
			continue
		}
		deleted, completeErr := model.CompleteVideoAssetDeletion(asset.TokenID, asset.PublicAssetID)
		if completeErr != nil || !deleted {
			if completeErr == nil {
				completeErr = fmt.Errorf("asset delete completion CAS was not applied")
			}
			if firstErr == nil {
				firstErr = completeErr
			}
			continue
		}
		deletedCount++
		deleteVideoAssetUpstreamBindings(ctx, asset)
	}

	remaining, err := model.CountVideoAssetsPendingGroupCleanup(group.TokenID, group.ID)
	if err != nil {
		return deletedCount, false, scheduleVideoAssetGroupCleanupRetry(group, err)
	}
	if remaining > 0 {
		if firstErr != nil {
			return deletedCount, false, scheduleVideoAssetGroupCleanupRetry(group, firstErr)
		}
		// pending 创建或有效修复租约尚未产出可删除 ID，等待原状态机完成后再接管。
		nextDeleteAt := common.GetTimestamp() + int64(videoAssetGroupCleanupRetryBase/time.Second)
		if err := model.ScheduleVideoAssetGroupCascadeDeletion(group.ID, group.DeleteAttempts, nextDeleteAt, ""); err != nil {
			return deletedCount, false, err
		}
		return deletedCount, false, nil
	}

	completed, err := model.CompleteVideoAssetGroupDeletion(group.TokenID, group.PublicGroupID)
	if err != nil || !completed {
		if err == nil {
			err = fmt.Errorf("asset group delete completion CAS was not applied")
		}
		return deletedCount, false, scheduleVideoAssetGroupCleanupRetry(group, err)
	}
	deleteVideoAssetGroupUpstream(ctx, group)
	logger.LogInfo(ctx, fmt.Sprintf(
		"video_asset_group_cleanup group_id=%q channel_id=%d provider=%q result=%q assets_deleted=%d",
		group.PublicGroupID, group.ChannelID, group.Provider, "completed", deletedCount,
	))
	return deletedCount, true, nil
}

// deleteVideoAssetUpstreamBindings 尽力清理当前及修复候选绑定，上游错误不阻塞本地删除。
func deleteVideoAssetUpstreamBindings(ctx context.Context, asset *model.VideoAsset) {
	if asset == nil {
		return
	}
	type binding struct {
		channelID        int
		provider         string
		upstreamRecordID string
		upstreamAssetID  string
		upstreamAssetURL string
	}
	bindings := make([]binding, 0, 2)
	if candidateID := model.NormalizeVideoAssetID(asset.RepairUpstreamAssetID); candidateID != "" {
		candidateChannelID := asset.RepairTargetChannelID
		if candidateChannelID <= 0 {
			candidateChannelID = asset.ChannelID
		}
		candidateProvider := strings.TrimSpace(asset.RepairTargetProvider)
		if candidateProvider == "" {
			candidateProvider = asset.Provider
		}
		bindings = append(bindings, binding{
			channelID:        candidateChannelID,
			provider:         candidateProvider,
			upstreamRecordID: asset.RepairUpstreamRecordID,
			upstreamAssetID:  candidateID,
			upstreamAssetURL: asset.RepairUpstreamAssetURL,
		})
	}
	currentID := model.NormalizeVideoAssetID(asset.UpstreamAssetID)
	if currentID != "" {
		bindings = append(bindings, binding{
			channelID:        asset.ChannelID,
			provider:         asset.Provider,
			upstreamRecordID: asset.UpstreamRecordID,
			upstreamAssetID:  currentID,
			upstreamAssetURL: asset.UpstreamAssetURL,
		})
	}
	seen := make(map[string]struct{}, len(bindings))
	for _, item := range bindings {
		key := fmt.Sprintf("%d:%s:%s", item.channelID, item.provider, item.upstreamAssetID)
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		channel, adapter, err := loadVideoAssetCleanupAdapter(item.channelID, item.provider)
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf(
				"video_asset_upstream_delete asset_id=%q channel_id=%d provider=%q result=%q reason=%q",
				asset.PublicAssetID, item.channelID, item.provider, "skipped", "binding_unavailable",
			))
			continue
		}
		candidate := *asset
		candidate.ChannelID = item.channelID
		candidate.Provider = item.provider
		candidate.UpstreamRecordID = item.upstreamRecordID
		candidate.UpstreamAssetID = item.upstreamAssetID
		candidate.UpstreamAssetURL = item.upstreamAssetURL
		if adapterErr := adapter.DeleteAsset(ctx, channel, &candidate); adapterErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf(
				"video_asset_upstream_delete asset_id=%q channel_id=%d provider=%q result=%q status_code=%d outcome_unknown=%t",
				asset.PublicAssetID, item.channelID, item.provider, "failed", adapterErr.StatusCode, adapterErr.OutcomeUnknown,
			))
		}
	}
}

// deleteVideoAssetGroupUpstream 仅执行一次上游清理；本地删除状态不依赖其结果。
func deleteVideoAssetGroupUpstream(ctx context.Context, group *model.VideoAssetGroup) {
	if group == nil || strings.TrimSpace(group.UpstreamGroupID) == "" {
		return
	}
	channel, adapter, err := loadVideoAssetCleanupAdapter(group.ChannelID, group.Provider)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf(
			"video_asset_group_upstream_delete group_id=%q channel_id=%d provider=%q result=%q reason=%q",
			group.PublicGroupID, group.ChannelID, group.Provider, "skipped", "binding_unavailable",
		))
		return
	}
	if adapterErr := adapter.DeleteGroup(ctx, channel, group.UpstreamGroupID); adapterErr != nil {
		logger.LogWarn(ctx, fmt.Sprintf(
			"video_asset_group_upstream_delete group_id=%q channel_id=%d provider=%q result=%q status_code=%d outcome_unknown=%t",
			group.PublicGroupID, group.ChannelID, group.Provider, "failed", adapterErr.StatusCode, adapterErr.OutcomeUnknown,
		))
	}
}

func loadVideoAssetCleanupAdapter(channelID int, provider string) (*model.Channel, videoMaterialAdapter, error) {
	channel, adapter, err := loadVideoMaterialChannelBinding(channelID, provider)
	if err != nil {
		return nil, nil, fmt.Errorf("load video asset cleanup binding: %w", err)
	}
	return channel, adapter, nil
}

func scheduleVideoAssetGroupCleanupRetry(group *model.VideoAssetGroup, cause error) error {
	if group == nil {
		return cause
	}
	attempts := group.DeleteAttempts + 1
	exponent := attempts - 1
	if exponent > 6 {
		exponent = 6
	}
	delay := videoAssetGroupCleanupRetryBase * time.Duration(1<<exponent)
	if delay > videoAssetGroupCleanupRetryMax {
		delay = videoAssetGroupCleanupRetryMax
	}
	nextDeleteAt := common.GetTimestamp() + int64(delay/time.Second)
	message := ""
	if cause != nil {
		message = cause.Error()
	}
	if err := model.ScheduleVideoAssetGroupCascadeDeletion(group.ID, attempts, nextDeleteAt, message); err != nil {
		return fmt.Errorf("schedule video asset group cleanup retry: %w", err)
	}
	return cause
}
