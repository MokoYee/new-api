package service

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/model"
)

var resolvedVideoMaterialLibraryCache sync.Map

type resolvedVideoMaterialLibrary struct {
	record *model.MaterialLibrary
	key    string
}

func resolveVideoMaterialLibrary(channel *model.Channel, adapter videoMaterialAdapter) (*resolvedVideoMaterialLibrary, error) {
	if channel == nil || channel.Id <= 0 || adapter == nil {
		return nil, fmt.Errorf("material library channel is invalid")
	}
	compatibilityKey, err := adapter.MaterialLibraryIdentity(channel)
	if err != nil {
		return nil, err
	}
	identityKey, err := materialLibraryIdentity(adapter.Provider(), "channel", strconv.Itoa(channel.Id), compatibilityKey)
	if err != nil {
		return nil, err
	}
	cacheKey := fmt.Sprintf("%d:%s:%s:%s", channel.Id, adapter.Provider(), identityKey, compatibilityKey)
	if cached, ok := resolvedVideoMaterialLibraryCache.Load(cacheKey); ok {
		if library, valid := cached.(*resolvedVideoMaterialLibrary); valid && library != nil && library.record != nil {
			return library, nil
		}
	}
	record, err := model.EnsureMaterialLibrary(identityKey, compatibilityKey, adapter.Provider(), channel.Id)
	if err != nil {
		return nil, err
	}
	resolved := &resolvedVideoMaterialLibrary{record: record, key: identityKey}
	resolvedVideoMaterialLibraryCache.Store(cacheKey, resolved)
	return resolved, nil
}

func videoMaterialLibraryChannelIDs(library *resolvedVideoMaterialLibrary, current *model.Channel) ([]int, error) {
	if library == nil || library.record == nil || current == nil {
		return nil, fmt.Errorf("material library is invalid")
	}
	return []int{current.Id}, nil
}

func registerPrimaryVideoAssetGroupBinding(channel *model.Channel, adapter videoMaterialAdapter, group *model.VideoAssetGroup) (*model.VideoAssetGroupMaterialBinding, error) {
	if group == nil || strings.TrimSpace(group.UpstreamGroupID) == "" {
		return nil, nil
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil {
		return nil, err
	}
	return model.EnsureActiveVideoAssetGroupMaterialBinding(
		group, library.record.ID, library.key, channel.Id, adapter.Provider(), group.UpstreamGroupID,
	)
}

func registerPrimaryVideoAssetBinding(channel *model.Channel, adapter videoMaterialAdapter, asset *model.VideoAsset) (*model.VideoAssetBinding, error) {
	if asset == nil || !strings.EqualFold(strings.TrimSpace(asset.Status), model.VideoAssetStatusCompleted) ||
		model.NormalizeVideoAssetID(asset.UpstreamAssetID) == "" {
		return nil, nil
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil {
		return nil, err
	}
	if err := model.UpdateVideoAssetMaterialLibrary(asset.ID, library.record.ID, library.key); err != nil {
		return nil, err
	}
	return model.EnsureActiveVideoAssetBinding(
		asset, asset.TokenID, library.record.ID, library.key, channel.Id, adapter.Provider(), true,
	)
}

// TouchUnifiedVideoAssetsForTask 保护本次任务使用的主绑定，并为存量单绑定惰性补齐多绑定快照。
func TouchUnifiedVideoAssetsForTask(ctx context.Context, channelID int, assets []*model.VideoAsset) *UnifiedVideoMaterialError {
	if len(assets) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return newUnifiedVideoMaterialError("asset_binding_touch_failed", "The asset binding could not be updated. Please try again later.", http.StatusRequestTimeout, err)
	}
	eligible := make([]*model.VideoAsset, 0, len(assets))
	ids := make([]int, 0, len(assets))
	for _, asset := range assets {
		if asset == nil || !IsUnifiedVideoMaterialProvider(asset.Provider) {
			continue
		}
		eligible = append(eligible, asset)
		ids = append(ids, asset.ID)
	}
	if len(eligible) == 0 {
		return nil
	}
	if err := model.TouchVideoAssets(ids); err != nil {
		return unifiedVideoMaterialStorageError("asset_binding_touch_failed", "The asset binding could not be updated. Please try again later.", err)
	}
	channel, err := model.GetChannelById(channelID, true)
	if err != nil {
		return unifiedVideoMaterialStorageError("asset_channel_lookup_failed", "The asset channel could not be queried. Please try again later.", err)
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if adapter == nil || adapter.ValidateChannel(channel) != nil {
		// 历史素材可能来自已经下线或配置不完整的渠道；主绑定仍可继续提交，延后惰性回填。
		return nil
	}
	groups := make(map[int]*model.VideoAssetGroup)
	for _, asset := range eligible {
		if asset == nil || asset.ChannelID != channelID || asset.Provider != adapter.Provider() {
			continue
		}
		if _, err := registerPrimaryVideoAssetBinding(channel, adapter, asset); err != nil {
			return unifiedVideoMaterialStorageError("asset_binding_save_failed", "The asset binding could not be saved. Please try again later.", err)
		}
		if asset.GroupID > 0 {
			if _, exists := groups[asset.GroupID]; !exists {
				group, found, groupErr := model.GetVideoAssetGroupByTokenAndID(asset.TokenID, asset.GroupID)
				if groupErr != nil {
					return unifiedVideoMaterialStorageError("asset_group_get_failed", "The asset group could not be queried. Please try again later.", groupErr)
				}
				if found && group != nil {
					groups[asset.GroupID] = group
				}
			}
		}
	}
	for _, group := range groups {
		if _, err := registerPrimaryVideoAssetGroupBinding(channel, adapter, group); err != nil {
			return unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", err)
		}
	}
	return nil
}
