package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

var resolvedVideoMaterialLibraryCache sync.Map
var videoMaterialLibraryRegionCache sync.Map
var videoMaterialLibraryChannelCache sync.Map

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
	// 同一凭证拆出的不同渠道仍保留独立绑定；渠道切换必须建立目标快照，不能复用旧上游 ID。
	identityKey, err := materialLibraryIdentity(adapter.Provider(), fmt.Sprint(channel.Id), compatibilityKey)
	if err != nil {
		return nil, err
	}
	cacheKey := fmt.Sprintf("%d:%s:%s:%s", channel.Id, adapter.Provider(), identityKey, compatibilityKey)
	if cached, ok := resolvedVideoMaterialLibraryCache.Load(cacheKey); ok {
		if library, valid := cached.(*resolvedVideoMaterialLibrary); valid && library != nil && library.record != nil {
			if err := ensureVideoMaterialLibraryChannel(library.record.ID, channel.Id, adapter.Provider(), cacheKey); err != nil {
				return nil, err
			}
			return library, nil
		}
	}
	region := ""
	if provider, ok := adapter.(videoMaterialRegionProvider); ok {
		region = strings.TrimSpace(provider.MaterialRegion(channel))
	}
	record, err := model.EnsureMaterialLibrary(identityKey, compatibilityKey, adapter.Provider(), region, channel.Id)
	if err != nil {
		return nil, err
	}
	if record.Region != "" {
		videoMaterialLibraryRegionCache.Store(identityKey, record.Region)
	}
	if err := ensureVideoMaterialLibraryChannel(record.ID, channel.Id, adapter.Provider(), cacheKey); err != nil {
		return nil, err
	}
	resolved := &resolvedVideoMaterialLibrary{record: record, key: identityKey}
	resolvedVideoMaterialLibraryCache.Store(cacheKey, resolved)
	return resolved, nil
}

func ensureVideoMaterialLibraryChannel(materialLibraryID, channelID int, provider, cacheKey string) error {
	key := fmt.Sprintf("%p:%s", model.DB, cacheKey)
	if _, exists := videoMaterialLibraryChannelCache.Load(key); exists {
		return nil
	}
	if err := model.EnsureMaterialLibraryChannel(materialLibraryID, channelID, provider); err != nil {
		return err
	}
	videoMaterialLibraryChannelCache.Store(key, struct{}{})
	return nil
}

// getVideoAssetBindingForLibrary 兼容升级前的共享库标识；仅迁移同渠道、同凭证命名空间的绑定。
// WARNING: 迁移必须保留 pending/unknown 和租约，不能用主记录的旧 Active 覆盖它们或跨渠道复用。
func getVideoAssetBindingForLibrary(sourceAssetID string, targetTokenID int, channel *model.Channel, adapter videoMaterialAdapter, library *resolvedVideoMaterialLibrary) (*model.VideoAssetBinding, bool, error) {
	binding, found, err := model.GetVideoAssetBinding(sourceAssetID, targetTokenID, library.key)
	if err != nil || found {
		return binding, found, err
	}
	legacyKey, err := materialLibraryIdentity(adapter.Provider(), "physical", library.record.CompatibilityHash)
	if err != nil {
		return nil, false, err
	}
	legacy, found, err := model.GetVideoAssetBinding(sourceAssetID, targetTokenID, legacyKey)
	if err != nil || !found {
		return nil, false, err
	}
	if legacy.TargetChannelID != channel.Id || legacy.Provider != adapter.Provider() {
		return nil, false, nil
	}
	migrateErr := model.MigrateVideoAssetBindingLibrary(legacy, library.record.ID, library.key)
	binding, found, err = model.GetVideoAssetBinding(sourceAssetID, targetTokenID, library.key)
	if err != nil || found {
		return binding, found, err
	}
	if migrateErr != nil {
		return nil, false, migrateErr
	}
	// 并发状态推进导致迁移 CAS 未命中时，不能把历史绑定误判成不存在并创建新素材。
	return nil, false, model.ErrVideoAssetBindingConflict
}

func videoMaterialLibraryChannelIDs(library *resolvedVideoMaterialLibrary, current *model.Channel) ([]int, error) {
	if library == nil || library.record == nil || current == nil {
		return nil, fmt.Errorf("material library is invalid")
	}
	return model.ListMaterialLibraryChannelIDs(library.record.ID, library.record.Provider, current.Id)
}

func registerPrimaryVideoAssetGroupBinding(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, group *model.VideoAssetGroup) (*model.VideoAssetGroupMaterialBinding, error) {
	// WARNING: 子素材可以创建在另一素材库，不能将逻辑组的原始上游 ID登记到子素材渠道。
	if group == nil || group.ChannelID != channel.Id || group.Provider != adapter.Provider() {
		return nil, nil
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil {
		return nil, err
	}
	current, found, err := model.GetVideoAssetGroupMaterialBinding(group.ID, library.key)
	if err != nil {
		return nil, err
	}
	if found {
		// 已有快照由恢复状态机管理，惰性回填不能覆盖重建结果、租约或未知写入状态。
		return current, nil
	}
	var binding *model.VideoAssetGroupMaterialBinding
	if _, local := adapter.(videoMaterialLocalGroupProvider); local && group.GroupType == model.VideoAssetGroupTypeAIGC {
		binding, err = model.EnsureLocalVideoAssetGroupMaterialBinding(group, library.record.ID, library.key, channel.Id, adapter.Provider())
	} else if strings.TrimSpace(group.UpstreamGroupID) != "" {
		binding, err = model.EnsureActiveVideoAssetGroupMaterialBinding(
			group, library.record.ID, library.key, channel.Id, adapter.Provider(), group.UpstreamGroupID,
		)
	}
	if errors.Is(err, model.ErrVideoAssetGroupBindingConflict) {
		// 主记录已持久化，补快照与另一请求竞争不应阻断创建结果或视频提交。
		logger.LogWarn(ctx, fmt.Sprintf("video material group snapshot deferred token_id=%d group_id=%s channel_id=%d reason=binding_conflict", group.TokenID, group.PublicGroupID, channel.Id))
		return nil, nil
	}
	return binding, err
}

func registerPrimaryVideoAssetBinding(ctx context.Context, channel *model.Channel, adapter videoMaterialAdapter, asset *model.VideoAsset) (*model.VideoAssetBinding, error) {
	if asset == nil || channel == nil || adapter == nil || asset.ChannelID != channel.Id || asset.Provider != adapter.Provider() {
		return nil, nil
	}
	switch asset.Status {
	case model.VideoAssetStatusCompleted, model.VideoAssetBindingStatusPending, model.VideoAssetBindingStatusFailed, model.VideoAssetStatusStale:
	default:
		return nil, nil
	}
	library, err := resolveVideoMaterialLibrary(channel, adapter)
	if err != nil {
		return nil, err
	}
	// 已登记的库身份不能被新凭证的惰性回填覆盖；合法修复已在完成 CAS 中原子切换目标库。
	if asset.MaterialLibraryKey != "" && asset.MaterialLibraryKey != library.key {
		legacyKey, keyErr := materialLibraryIdentity(adapter.Provider(), "physical", library.record.CompatibilityHash)
		if keyErr != nil || asset.MaterialLibraryKey != legacyKey {
			return nil, model.ErrVideoAssetBindingConflict
		}
	}
	if err := model.UpdateVideoAssetMaterialLibrary(asset.ID, library.record.ID, library.key, asset.BindingVersion); err != nil {
		return nil, err
	}
	asset.MaterialLibraryID, asset.MaterialLibraryKey = library.record.ID, library.key
	binding, err := model.EnsureVideoAssetPrimarySnapshot(asset)
	if errors.Is(err, model.ErrVideoAssetBindingConflict) {
		// 当前主素材已经可用；不得覆盖另一节点租约，也不因可延后的补登记阻断用户。
		logger.LogWarn(ctx, fmt.Sprintf("video material asset snapshot deferred token_id=%d asset_id=%s channel_id=%d reason=binding_conflict", asset.TokenID, asset.PublicAssetID, channel.Id))
		return nil, nil
	}
	return binding, err
}

// preservePrimaryVideoAssetBinding 在切换主绑定前保存原库记录，凭证变化时仍保留旧库身份。
// 历史数据未登记库时只按其原渠道补齐；不访问原渠道上游，也不会将旧 ID 登记进新凭证库。
func preservePrimaryVideoAssetBinding(ctx context.Context, asset *model.VideoAsset) error {
	if asset == nil || asset.ID <= 0 {
		return nil
	}
	switch asset.Status {
	case model.VideoAssetStatusCompleted, model.VideoAssetBindingStatusPending, model.VideoAssetBindingStatusFailed, model.VideoAssetStatusStale:
	default:
		return nil
	}
	if asset.MaterialLibraryID > 0 && asset.MaterialLibraryKey != "" {
		_, err := model.EnsureVideoAssetPrimarySnapshot(asset)
		return err
	}
	channel, err := model.GetChannelById(asset.ChannelID, true)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 渠道已删除的存量记录没有足够信息重建库身份；继续保留主记录，允许迁移到当前可用库。
		return nil
	}
	if err != nil {
		return err
	}
	adapter := videoMaterialAdapterForChannel(channel)
	if channel == nil || channel.ChannelInfo.IsMultiKey || adapter == nil || adapter.Provider() != asset.Provider || adapter.ValidateChannel(channel) != nil {
		return nil
	}
	_, err = registerPrimaryVideoAssetBinding(ctx, channel, adapter, asset)
	return err
}

func applyUnifiedVideoMaterialGroupRegions(ctx context.Context, groups []*model.VideoAssetGroup) {
	if ctx == nil || len(groups) == 0 {
		return
	}
	groupIDs := make([]int, 0, len(groups))
	for _, group := range groups {
		if group == nil || group.ID <= 0 {
			return
		}
		groupIDs = append(groupIDs, group.ID)
	}
	bindings, err := model.ListActiveVideoAssetGroupMaterialBindings(groupIDs)
	if err != nil {
		logUnifiedVideoMaterialRegionProjectionError(ctx, err)
		return
	}
	bindingsByGroup := make(map[int][]*model.VideoAssetGroupMaterialBinding, len(groups))
	for _, binding := range bindings {
		if binding != nil {
			bindingsByGroup[binding.GroupID] = append(bindingsByGroup[binding.GroupID], binding)
		}
	}
	libraryIDs := make([]int, 0, len(groups))
	for _, group := range groups {
		matched := false
		for _, binding := range bindingsByGroup[group.ID] {
			if binding.ChannelID != group.ChannelID || binding.Provider != group.Provider ||
				strings.TrimSpace(binding.UpstreamGroupID) != strings.TrimSpace(group.UpstreamGroupID) {
				continue
			}
			libraryIDs = append(libraryIDs, binding.MaterialLibraryID)
			matched = true
		}
		if !matched {
			return
		}
	}
	applyUnifiedVideoMaterialLibraryRegions(ctx, libraryIDs)
}

func applyUnifiedVideoMaterialAssetRegions(ctx context.Context, assets []*model.VideoAsset) {
	if ctx == nil || len(assets) == 0 {
		return
	}
	libraryIDs := make([]int, 0, len(assets))
	for _, asset := range assets {
		if asset == nil || asset.MaterialLibraryID <= 0 {
			return
		}
		libraryIDs = append(libraryIDs, asset.MaterialLibraryID)
	}
	applyUnifiedVideoMaterialLibraryRegions(ctx, libraryIDs)
}

// applyUnifiedVideoMaterialLibraryRegions 只在当前结果全部属于同一已知 Region 时设置响应投影。
// 混合区域、空投影或存量缺失均保持未知，由协议层统一回退兼容值。
func applyUnifiedVideoMaterialLibraryRegions(ctx context.Context, libraryIDs []int) {
	if len(libraryIDs) == 0 {
		return
	}
	regions, err := model.GetMaterialLibraryRegions(libraryIDs)
	if err != nil {
		logUnifiedVideoMaterialRegionProjectionError(ctx, err)
		return
	}
	region := ""
	seenLibraries := make(map[int]struct{}, len(libraryIDs))
	for _, libraryID := range libraryIDs {
		if libraryID <= 0 {
			return
		}
		if _, exists := seenLibraries[libraryID]; exists {
			continue
		}
		seenLibraries[libraryID] = struct{}{}
		current, exists := regions[libraryID]
		current = strings.TrimSpace(current)
		if !exists || current == "" {
			return
		}
		if region == "" {
			region = current
			continue
		}
		if current != region {
			return
		}
	}
	setUnifiedVideoMaterialResponseRegion(ctx, region)
}

func logUnifiedVideoMaterialRegionProjectionError(ctx context.Context, err error) {
	logger.LogWarn(ctx, fmt.Sprintf(
		"material region projection query failed error=%q",
		err.Error(),
	))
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
		if _, err := registerPrimaryVideoAssetBinding(ctx, channel, adapter, asset); err != nil {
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
		if _, err := registerPrimaryVideoAssetGroupBinding(ctx, channel, adapter, group); err != nil {
			return unifiedVideoMaterialStorageError("asset_group_binding_save_failed", "The asset group binding could not be saved. Please try again later.", err)
		}
	}
	return nil
}
