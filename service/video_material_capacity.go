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

const videoMaterialCapacityUseProtection = 2 * time.Minute

func reclaimVideoMaterialLibraryCapacity(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter) bool {
	if channel == nil || adapter == nil {
		return false
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("asset capacity library resolution failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	channelIDs, err := videoMaterialLibraryChannelIDs(library, channel)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("asset capacity channel scope resolution failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	leaseName := "asset-capacity:" + library.key[:48]
	leaseOwner := requestIDFromContext(ctx) + ":" + strings.ToLower(common.GetRandomString(12))
	locked, err := model.AcquireNamedLease(ctx, leaseName, leaseOwner, time.Minute)
	if err != nil || !locked {
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("asset capacity library lease failed channel_id=%d err=%v", channel.Id, err))
		}
		return false
	}
	defer func() {
		if releaseErr := model.ReleaseNamedLease(context.WithoutCancel(ctx), leaseName, leaseOwner); releaseErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("asset capacity library lease release failed channel_id=%d err=%v", channel.Id, releaseErr))
		}
	}()

	protectedAfter := common.GetTimestamp() - int64(videoMaterialCapacityUseProtection/time.Second)
	cacheBinding, cacheFound, err := model.FindOldestEvictableVideoAssetBinding(ctx, library.key, channelIDs, adapter.Provider(), protectedAfter)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("asset cache binding capacity candidate lookup failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	primary, primaryFound, err := model.FindOldestEvictableVideoAssetForChannels(ctx, library.key, channelIDs, adapter.Provider(), protectedAfter)
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("asset primary capacity candidate lookup failed channel_id=%d err=%v", channel.Id, err))
		return false
	}
	if !cacheFound && !primaryFound {
		logger.LogWarn(ctx, fmt.Sprintf("asset capacity cleanup found no safe candidate channel_id=%d", channel.Id))
		return false
	}
	var probe *model.VideoAsset
	if cacheFound && (!primaryFound || videoAssetBindingOlderThanPrimary(cacheBinding, primary)) {
		probe = &model.VideoAsset{
			PublicAssetID: cacheBinding.SourceAssetID, TokenID: cacheBinding.TargetTokenID,
			ChannelID: channel.Id, Provider: adapter.Provider(), UpstreamRecordID: cacheBinding.UpstreamRecordID,
			UpstreamAssetID: cacheBinding.UpstreamAssetID, UpstreamAssetURL: cacheBinding.UpstreamAssetURL,
		}
	} else {
		probe = primary
	}
	return reclaimVideoAssetCapacityResource(ctx, channel, channelIDs, adapter, library.key, probe, protectedAfter)
}

func videoAssetBindingOlderThanPrimary(binding *model.VideoAssetBinding, primary *model.VideoAsset) bool {
	if binding == nil {
		return false
	}
	if primary == nil {
		return true
	}
	bindingTime := binding.LastUsedAt
	if bindingTime == 0 {
		bindingTime = binding.CreatedAt
	}
	primaryTime := primary.LastUsedAt
	if primaryTime == 0 {
		primaryTime = primary.CreatedAt
	}
	if bindingTime != primaryTime {
		return bindingTime < primaryTime
	}
	return binding.ID < primary.ID
}

func reclaimVideoAssetCapacityResource(ctx context.Context, channel *model.Channel, channelIDs []int, adapter videoMaterialAdapter, libraryKey string, probe *model.VideoAsset, protectedAfter int64) bool {
	if probe == nil || model.NormalizeVideoAssetID(probe.UpstreamAssetID) == "" {
		return false
	}
	claim, claimed, err := model.ClaimVideoAssetCapacityResource(
		ctx, libraryKey, channelIDs, adapter.Provider(), probe.UpstreamAssetID, protectedAfter,
	)
	if err != nil || !claimed {
		if err != nil {
			logger.LogWarn(ctx, fmt.Sprintf("asset capacity resource claim failed channel_id=%d upstream_asset_id=%s err=%v", channel.Id, probe.UpstreamAssetID, err))
		}
		return false
	}
	probe.ChannelID = channel.Id
	cleanupCtx := withUnifiedVideoMaterialUpstreamStage(ctx, "CapacityCleanup")
	if deleteErr := deleteVideoMaterialAssetForCapacity(cleanupCtx, channel, adapter, probe); deleteErr != nil {
		if stateErr := model.RestoreVideoAssetCapacityResource(claim, deleteErr.Error(), deleteErr.OutcomeUnknown); stateErr != nil {
			logger.LogWarn(ctx, fmt.Sprintf("asset capacity resource restore failed channel_id=%d upstream_asset_id=%s err=%v", channel.Id, probe.UpstreamAssetID, stateErr))
		}
		logger.LogWarn(ctx, fmt.Sprintf("asset capacity resource cleanup failed channel_id=%d upstream_asset_id=%s err=%v", channel.Id, probe.UpstreamAssetID, deleteErr))
		return false
	}
	if err := model.CompleteVideoAssetCapacityResource(claim); err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("asset capacity resource completion failed channel_id=%d upstream_asset_id=%s err=%v", channel.Id, probe.UpstreamAssetID, err))
		return false
	}
	return true
}

func deleteVideoMaterialAssetForCapacity(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, asset *model.VideoAsset) *videoMaterialAdapterError {
	if deleter, ok := adapter.(videoMaterialCapacityAssetDeleter); ok {
		return deleter.deleteAssetForCapacity(ctx, channel, asset)
	}
	return adapter.DeleteAsset(ctx, channel, asset)
}
