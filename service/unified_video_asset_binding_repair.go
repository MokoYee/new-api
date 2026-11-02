package service

import (
	"context"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// RepairUnifiedVideoAssetBindingsForTask 修复任务实际使用的目标库；同 Token 激活后更新主绑定，跨 Token 保持源记录不变。
func RepairUnifiedVideoAssetBindingsForTask(ctx context.Context, userID, tokenID, targetChannelID int, missingBindings map[string]string, requestID string) (bool, *UnifiedVideoMaterialError) {
	if userID <= 0 || tokenID <= 0 || targetChannelID <= 0 || len(missingBindings) == 0 || len(missingBindings) > maxUnifiedVideoAssetRepairsPerTask {
		return false, invalidUnifiedVideoMaterialRequest(fmt.Errorf("invalid task asset binding repair request"))
	}
	channel, err := model.GetChannelById(targetChannelID, true)
	if err != nil || channel == nil || channel.Status != common.ChannelStatusEnabled || channel.ChannelInfo.IsMultiKey {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, nil)
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil {
		return false, newUnifiedVideoMaterialError("asset_channel_unavailable", "The target asset channel is currently unavailable.", http.StatusConflict, err)
	}
	sources := make([]*model.VideoAsset, 0, len(missingBindings))
	for publicAssetID, expectedUpstreamID := range missingBindings {
		source, found, lookupErr := model.GetVideoAssetByPublicID(userID, publicAssetID)
		if lookupErr != nil {
			return false, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", lookupErr)
		}
		if !found || source == nil {
			return false, newUnifiedVideoMaterialError("asset_not_found", "The asset does not exist or is not accessible.", http.StatusNotFound, nil)
		}
		binding, bindingFound, bindingErr := model.GetVideoAssetBinding(publicAssetID, tokenID, library.key)
		if bindingErr != nil {
			return false, unifiedVideoMaterialStorageError("asset_binding_lookup_failed", "The target asset binding could not be queried. Please try again later.", bindingErr)
		}
		if bindingFound && binding != nil && binding.Status == model.VideoAssetBindingStatusActive &&
			model.NormalizeVideoAssetID(binding.UpstreamAssetID) == model.NormalizeVideoAssetID(expectedUpstreamID) {
			if _, staleErr := model.MarkVideoAssetBindingStale(binding.ID, binding.UpstreamAssetID, "NotFound", "upstream task confirmed the material binding is missing", binding.BindingVersion); staleErr != nil {
				return false, unifiedVideoMaterialStorageError("asset_binding_state_save_failed", "The target asset binding could not be updated. Please try again later.", staleErr)
			}
		}
		sources = append(sources, source)
	}
	replacements, repairErr := ReuploadUnifiedVideoAssetsForTask(ctx, userID, tokenID, targetChannelID, sources, requestID)
	if repairErr != nil {
		return false, repairErr
	}
	return len(replacements) == len(missingBindings), nil
}
