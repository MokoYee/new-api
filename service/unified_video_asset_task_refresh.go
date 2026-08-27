package service

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"golang.org/x/sync/errgroup"
)

const videoMaterialTaskRefreshConcurrency = 4

type videoMaterialTaskRefreshTarget struct {
	asset      *model.VideoAsset
	references []*model.VideoAsset
	channel    *model.Channel
	adapter    videoMaterialAdapter
}

type videoMaterialTaskRefreshChannel struct {
	channel *model.Channel
	adapter videoMaterialAdapter
}

// RefreshPendingUnifiedVideoAssetsForTask 在统一视频任务提交前按适配器能力刷新 pending 素材。
// 每个公开素材 ID 在单次任务中最多查询一次，并限制并发，避免多素材任务串行放大延迟。
func RefreshPendingUnifiedVideoAssetsForTask(ctx context.Context, assets []*model.VideoAsset) *UnifiedVideoMaterialError {
	if ctx == nil {
		ctx = context.Background()
	}
	targets := make(map[string]*videoMaterialTaskRefreshTarget)
	channels := make(map[string]videoMaterialTaskRefreshChannel)
	for _, asset := range assets {
		if asset == nil || !strings.EqualFold(strings.TrimSpace(asset.Status), "pending") {
			continue
		}
		adapter := videoMaterialAdapterForProvider(asset.Provider)
		if adapter == nil {
			continue
		}
		if _, enabled := adapter.(videoMaterialTaskSubmitRefresher); !enabled {
			continue
		}
		publicAssetID := model.NormalizeVideoAssetID(asset.PublicAssetID)
		if publicAssetID == "" {
			continue
		}
		if existing := targets[publicAssetID]; existing != nil {
			existing.references = append(existing.references, asset)
			continue
		}

		channelKey := fmt.Sprintf("%d:%s", asset.ChannelID, asset.Provider)
		channelBinding, exists := channels[channelKey]
		if !exists {
			channel, err := model.GetChannelById(asset.ChannelID, true)
			// 渠道被禁用只代表停止接收新请求；这里是已登记素材的只读状态查询，
			// 仍需使用原渠道确认 pending 素材，之后再由任务迁移到新渠道。
			if err != nil || channel == nil || channel.ChannelInfo.IsMultiKey {
				return newUnifiedVideoMaterialError(
					"asset_channel_unavailable",
					"The asset channel is temporarily unavailable.",
					http.StatusConflict,
					err,
				)
			}
			channelAdapter := videoMaterialAdapterForChannel(channel)
			if channelAdapter == nil || channelAdapter.Provider() != asset.Provider {
				return newUnifiedVideoMaterialError(
					"asset_channel_unavailable",
					"The asset channel is temporarily unavailable.",
					http.StatusConflict,
					nil,
				)
			}
			if err := channelAdapter.ValidateChannel(channel); err != nil {
				return newUnifiedVideoMaterialError(
					"asset_channel_unavailable",
					"The asset channel is temporarily unavailable.",
					http.StatusConflict,
					err,
				)
			}
			channelBinding = videoMaterialTaskRefreshChannel{channel: channel, adapter: channelAdapter}
			channels[channelKey] = channelBinding
		}
		targets[publicAssetID] = &videoMaterialTaskRefreshTarget{
			asset: asset, references: []*model.VideoAsset{asset}, channel: channelBinding.channel, adapter: channelBinding.adapter,
		}
	}

	var group errgroup.Group
	group.SetLimit(videoMaterialTaskRefreshConcurrency)
	for _, target := range targets {
		target := target
		group.Go(func() error {
			return refreshPendingUnifiedVideoAssetForTask(ctx, target)
		})
	}
	if err := group.Wait(); err != nil {
		if materialErr, ok := err.(*UnifiedVideoMaterialError); ok {
			return materialErr
		}
		return unifiedVideoMaterialStorageError(
			"asset_state_refresh_failed",
			"The asset status could not be refreshed. Please try again later.",
			err,
		)
	}
	return nil
}

func refreshPendingUnifiedVideoAssetForTask(ctx context.Context, target *videoMaterialTaskRefreshTarget) *UnifiedVideoMaterialError {
	if target == nil || target.asset == nil || target.channel == nil || target.adapter == nil {
		return unifiedVideoMaterialStorageError(
			"asset_state_refresh_failed",
			"The asset status could not be refreshed. Please try again later.",
			fmt.Errorf("asset refresh target is incomplete"),
		)
	}
	asset := target.asset
	binding, adapterErr := target.adapter.RefreshAsset(ctx, target.channel, asset)
	if adapterErr != nil && !adapterErr.NotFound {
		return unifiedVideoMaterialUpstreamError(
			"asset_status_refresh_failed",
			"The asset status could not be refreshed. Please try again later.",
			adapterErr,
		)
	}

	expectedStatus := asset.Status
	update := model.VideoAssetUpdate{RequireStatus: common.GetPointer(expectedStatus)}
	if adapterErr != nil && adapterErr.NotFound {
		update.Status = common.GetPointer(model.VideoAssetStatusStale)
		update.ErrorCode = common.GetPointer("")
		update.Error = common.GetPointer("upstream asset is not available")
	} else if binding != nil {
		status := strings.TrimSpace(binding.Status)
		if status == "" {
			status = "pending"
		}
		update.UpstreamRecordID = common.GetPointer(binding.UpstreamRecordID)
		update.UpstreamAssetID = common.GetPointer(binding.UpstreamAssetID)
		update.UpstreamAssetURL = common.GetPointer(binding.UpstreamAssetURL)
		update.Status = common.GetPointer(status)
		update.RawResponse = common.GetPointer(binding.RawResponse)
		update.ErrorCode = common.GetPointer(binding.ErrorCode)
		update.Error = common.GetPointer(binding.Error)
		update.NextPollAt = common.GetPointer(binding.NextPollAt)
	} else {
		return nil
	}

	updated, err := model.UpdateVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID, update)
	if err != nil {
		return unifiedVideoMaterialStorageError(
			"asset_state_refresh_failed",
			"The asset status could not be refreshed. Please try again later.",
			err,
		)
	}
	latest := asset
	if updated {
		if adapterErr != nil && adapterErr.NotFound {
			asset.Status = model.VideoAssetStatusStale
			asset.ErrorCode = ""
			asset.Error = "upstream asset is not available"
		} else {
			asset.UpstreamRecordID = binding.UpstreamRecordID
			asset.UpstreamAssetID = binding.UpstreamAssetID
			asset.UpstreamAssetURL = binding.UpstreamAssetURL
			asset.Status = *update.Status
			asset.RawResponse = binding.RawResponse
			asset.ErrorCode = binding.ErrorCode
			asset.Error = binding.Error
			asset.NextPollAt = binding.NextPollAt
		}
	} else {
		var found bool
		latest, found, err = model.GetVideoAssetByTokenAndPublicID(asset.TokenID, asset.PublicAssetID)
		if err != nil || !found || latest == nil {
			if err == nil {
				err = fmt.Errorf("asset disappeared while refreshing status")
			}
			return unifiedVideoMaterialStorageError(
				"asset_state_refresh_failed",
				"The asset status could not be refreshed. Please try again later.",
				err,
			)
		}
	}
	if latest != nil && strings.EqualFold(strings.TrimSpace(latest.Status), "failed") {
		markVideoMaterialCreateFailure(ctx, latest.TokenID, latest.PublicAssetID, latest.ErrorCode, latest.Error)
	}
	for _, reference := range target.references {
		if reference != nil {
			*reference = *latest
		}
	}
	return nil
}
